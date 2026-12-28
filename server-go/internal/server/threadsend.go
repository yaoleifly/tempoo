package server

// G27 slice 5: POST /api/threads/:threadId/send (`alma thread send`,
// Node's threadSendCore, electron/server.ts at 65da901a6) while Node is
// idle. A send to an idle thread starts a thread-send turn through
// StartTurn, which the idle driver runs Node-less (idledrive.go); a send
// to a thread whose Node-less turn runs is steered into it (SteerSend).
// What Go does not decide as Node does goes to Node, before anything is
// written: a body that is not a JSON object, a plugin that may register a
// provider (its models are in Node's enabled list), a model pick that
// reads something this port leaves to Node, a steer Go does not serve.
//
// Kill switch: ALMA_NODE_GEN_LAZY_THREADSEND=1.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/router"
)

// threadSendMaxLength is THREAD_SEND_MAX_LENGTH (UTF-16 units).
const threadSendMaxLength = 100000

// threadSendDefaultTools are the file tools `alma run` gives a headless
// turn: a send with no remembered or saved selection gets them.
var threadSendDefaultTools = []string{"Bash", "BashOutput", "KillShell", "Read", "Write", "Edit", "Glob", "Grep"}

// threadSendInput is ThreadSendInput.
type threadSendInput struct {
	text, model, fromThreadID string
	// effort is this turn's reasoning effort, over the one the tool
	// settings carry ("" for theirs).
	effort string
}

var threadSendEfforts = []string{"off", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

// parseThreadSend is threadFanout.ts parseThreadSend; status != 0 is its
// ThreadSendError.
func parseThreadSend(b *jsonx.Object, target string) (in threadSendInput, status int, msg string) {
	str := func(k string) string {
		s, _ := b.Val(k).(string)
		return jsonx.TrimJS(s)
	}
	in.text = str("text")
	if in.text == "" {
		return in, http.StatusBadRequest, "text required"
	}
	if htmlmd.UTF16Len(in.text) > threadSendMaxLength {
		return in, http.StatusBadRequest, "text must be at most " + strconv.Itoa(threadSendMaxLength) + " characters"
	}
	in.model, in.fromThreadID = str("model"), str("fromThreadId")
	if in.fromThreadID != "" && in.fromThreadID == target {
		return in, http.StatusBadRequest, "cannot send to the calling thread itself"
	}
	if e := str("reasoningEffort"); e != "" {
		if !slices.Contains(threadSendEfforts, e) {
			return in, http.StatusBadRequest, "reasoningEffort is " + strings.Join(threadSendEfforts, ", ")
		}
		in.effort = e
	}
	return in, 0, ""
}

// threadSendContext is threadFanout.ts threadSendContext for a found
// thread; ok = false: the title's cut would split a surrogate pair.
func threadSendContext(id, title string) (string, bool) {
	t := ""
	if title != "" {
		cut, ok := htmlmd.UTF16Prefix(title, 120)
		if !ok {
			return "", false
		}
		t = ` ("` + cut + `")`
	}
	return "<system-notice>This message was sent by another Alma thread, " + id + t + ", with `alma thread send`: " +
		"that session coordinates this work and reads your final reply when this thread goes idle. " +
		"Do the task as scoped, then end with a short report: what you changed (files, branch/worktree, commits), " +
		"how you verified it, and anything left open.</system-notice>", true
}

// sendsInFlight is threadSendsInFlight: the thread-send turns Go started
// that have not ended (run-status's activity.sending).
type sendsInFlight struct {
	mu sync.Mutex
	m  map[string]int
}

func (c *sendsInFlight) add(threadID string, d int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]int{}
	}
	if n := c.m[threadID] + d; n > 0 {
		c.m[threadID] = n
	} else {
		delete(c.m, threadID)
	}
}

func (c *sendsInFlight) get(threadID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[threadID]
}

// sendTurnPoll and sendTurnCap pace the wait for a started turn's end.
var (
	sendTurnPoll = 200 * time.Millisecond
	sendTurnCap  = 24 * time.Hour
)

// threadSendRow is what threadSendCore reads of a thread.
type threadSendRow struct {
	model    any // NULL: nil
	title    string
	isolated bool
}

// readThreadSendRow: nil = no such thread; ok = false: a row Go leaves to
// Node.
func readThreadSendRow(ctx context.Context, db *sql.DB, id string) (*threadSendRow, bool) {
	var model, title sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "model", "title" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&model, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true
	}
	if err != nil || loneSurrogateEsc.MatchString(model.String) || loneSurrogateEsc.MatchString(title.String) {
		return nil, false
	}
	t := &threadSendRow{title: title.String}
	if model.Valid {
		t.model = model.String
	}
	var meta sql.NullString
	if merr := db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&meta); merr == nil && meta.Valid && meta.String != "" {
		if v, err := jsonx.Parse([]byte(meta.String)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				t.isolated = o.Val("isolated") == true
			}
		}
	}
	return t, true
}

// threadSendIdle is the route while Node is idle, and also steers a live
// Node-less Go turn after Node wakes up (e.g. for a tool shell; Node has no
// activeGenerations entry for a Node-less turn and would return 409, Discord: SongRenShuo).
func (s *Server) threadSendIdle(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	db := s.DB()
	if db == nil || s.Threads == nil || s.Threads.Gen() == nil {
		return httpx.ErrDefer
	}
	threadID := router.Param(r, "threadId")
	steerOnly := !s.idleFor("THREADSEND")
	if steerOnly && !s.Threads.HasNodeLessTurn(threadID) {
		return httpx.ErrDefer
	}
	ctx := r.Context()
	if !steerOnly {
		if dir, ok := pluginspath.Dir(); !ok || !plugins.ReadSet(ctx, db, dir).NoProviders() {
			return httpx.ErrDefer
		}
	}
	body, ok := pipBody(r, b, over)
	if !ok {
		return httpx.ErrDefer
	}
	in, status, msg := parseThreadSend(body, threadID)
	if status != 0 {
		httpx.Error(w, r, status, msg)
		return nil
	}
	thread, ok := readThreadSendRow(ctx, db, threadID)
	if !ok {
		return httpx.ErrDefer
	}
	if thread == nil {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	ephemeral := ""
	if in.fromThreadID != "" {
		from, ok := readThreadSendRow(ctx, db, in.fromThreadID)
		if !ok {
			return httpx.ErrDefer
		}
		if from != nil {
			if !thread.isolated {
				if ephemeral, ok = threadSendContext(in.fromThreadID, from.title); !ok {
					return httpx.ErrDefer
				}
			}
			// If an active Lead dispatches to a brand-new empty thread via `alma thread send`
			// (instead of `alma lead spawn`), link & attach it so it nests under the Lead.
			if s.leads != nil && s.leads.IsLeadThread(in.fromThreadID) {
				var msgCount int
				var curParent sql.NullString
				if db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM "chat_messages" WHERE "thread_id" = ?), CASE WHEN json_valid("metadata") THEN json_extract("metadata", '$.leadParentId') END FROM "chat_threads" WHERE "id" = ?`, threadID, threadID).Scan(&msgCount, &curParent) == nil && msgCount == 0 && curParent.String == "" {
					(&leadHost{s: s}).LinkLeadChild(ctx, threadID, in.fromThreadID)
					s.attachLeadChildAsync(ctx, in.fromThreadID, threadID)
				}
			}
		}
	}
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", in.text)
	userTurn := jsonx.NewObject()
	userTurn.Set("role", "user")
	userTurn.Set("parts", []any{part})
	meta := jsonx.NewObject()
	meta.Set("automated", true)
	if in.fromThreadID != "" {
		meta.Set("fromThreadId", in.fromThreadID)
	}

	gen := s.Threads.Gen()
	if gen.Busy(threadID) || s.threadSends.get(threadID) > 0 {
		data := jsonx.NewObject()
		data.Set("threadId", threadID)
		data.Set("userMessage", userTurn)
		data.Set("userMessageMetadata", meta)
		frame := jsonx.NewObject()
		frame.Set("type", "steer_generation")
		frame.Set("data", data)
		served, live := s.Threads.SteerSend(jsonx.Marshal(frame))
		switch {
		case served:
			httpx.JSON(w, r, http.StatusOK, threadSendSteeredBody(threadID, in.model, in.effort))
			return nil
		case !live:
			httpx.Error(w, r, http.StatusConflict, "Thread is busy")
			return nil
		}
		return httpx.ErrDefer
	}
	if steerOnly {
		return httpx.ErrDefer
	}

	model, standIn, why := s.automatedTurnPick(ctx, db, threadID, "ThreadSend", in.model, thread.model)
	if why != "" {
		log.Printf("[ThreadSend] thread %s: model pick goes to Node (%s)", threadID, why)
		return httpx.ErrDefer
	}
	if model == "" {
		httpx.Error(w, r, http.StatusBadRequest, "No usable model for this thread; pass --model provider:model")
		return nil
	}
	settings, found, why := s.interactiveTurnSettingsFor(ctx, db, threadID)
	if why == "" && !found && in.fromThreadID != "" {
		settings, found, why = s.interactiveTurnSettingsFor(ctx, db, in.fromThreadID)
	}
	if why != "" {
		log.Printf("[ThreadSend] thread %s: tool settings go to Node (%s)", threadID, why)
		return httpx.ErrDefer
	}
	if !found {
		tools := make([]any, len(threadSendDefaultTools))
		for i, t := range threadSendDefaultTools {
			tools[i] = t
		}
		settings = turnSettings{toolKeys: tools}
	}

	data := threadSendFrameData(threadID, model, userTurn, meta, settings, in.effort, ephemeral)
	setStandIn(data, standIn)
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)

	s.threadSends.add(threadID, 1)
	s.Threads.ForgetOutcome(threadID)
	claim, sent, busy := s.Threads.StartTurn(threadID, jsonx.Marshal(frame))
	if !sent {
		s.threadSends.add(threadID, -1)
		if busy {
			httpx.Error(w, r, http.StatusConflict, "Thread is busy")
			return nil
		}
		return httpx.ErrDefer
	}
	log.Printf("[ThreadSend] thread %s: turn started from Go (claim %s, model %s)", threadID, claim, model)
	go func() {
		defer s.threadSends.add(threadID, -1)
		deadline := time.Now().Add(sendTurnCap)
		for time.Now().Before(deadline) {
			time.Sleep(sendTurnPoll)
			if !gen.Busy(threadID) {
				return
			}
		}
	}()
	out := jsonx.NewRecord(4)
	out.Set("ok", true)
	out.Set("threadId", threadID)
	out.Set("started", true)
	out.Set("model", model)
	httpx.JSON(w, r, http.StatusAccepted, out)
	return nil
}

func threadSendSteeredBody(threadID, model, effort string) *jsonx.Object {
	var ignored []any
	var ignoredNames []string
	if model != "" {
		ignored = append(ignored, "model")
		ignoredNames = append(ignoredNames, "model")
	}
	if effort != "" {
		ignored = append(ignored, "reasoningEffort")
		ignoredNames = append(ignoredNames, "reasoningEffort")
	}
	out := jsonx.NewRecord(5)
	out.Set("ok", true)
	out.Set("threadId", threadID)
	out.Set("steered", true)
	if len(ignored) > 0 {
		out.Set("ignored", ignored)
		out.Set("warning", "Thread is mid-turn (steered); "+strings.Join(ignoredNames, " and ")+" ignored for the active turn")
	}
	return out
}

// threadSendFrameData builds the generate_response data payload for a
// thread-send turn. Only the tool surface (tools + MCP servers) is borrowed
// from cached interactive settings; cached reasoningEffort and fastMode are
// never forwarded over the target thread's persisted settings (Discord: youngw).
func threadSendFrameData(threadID, model string, userTurn, meta *jsonx.Object, settings turnSettings, explicitEffort, ephemeral string) *jsonx.Object {
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	data.Set("userMessage", userTurn)
	data.Set("source", "thread-send")
	data.Set("userMessageMetadata", meta)
	data.Set("tools", jsonx.DeepClone(settings.toolKeys))
	if settings.mcp != nil {
		data.Set("enabledMCPServerIds", jsonx.DeepClone(settings.mcp))
	}
	if explicitEffort != "" {
		data.Set("reasoningEffort", explicitEffort)
	}
	if ephemeral != "" {
		data.Set("ephemeralContext", ephemeral)
	}
	return data
}
