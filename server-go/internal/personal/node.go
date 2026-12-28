package personal

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// NodeBridgePath is where Node's GoPersonalAgent (electron/personal/
// goBridge.ts) reaches the agent: the turn hooks, thread events, the
// notification watcher's batches and the cron observer. Node's own side,
// the Host ops, is /__alma_go/personal-host (nodebridge.Personal).
const NodeBridgePath = "/__alma_go/personal-node"

// NodeHost is Host over Node's personal-host endpoint: one narrow op per
// method, answered by the lambdas Node's initializePersonalAgent gave the
// TS agent. Call is nodebridge.Client.Personal (long: no timeout).
type NodeHost struct {
	Call func(ctx context.Context, body any, long bool) (any, error)
	// DB, when set, answers ThreadExists and ThreadMetadata here (Node's
	// lambdas are plain chat_threads reads); ThreadReadsEnv=1 keeps them
	// in Node.
	DB func() *sql.DB
	// CronStep, when set (Go runs the cron scheduler), answers the cron
	// op here (G11); ErrPersonalNode from it, or the kill switch, asks Node.
	CronStep func(step *jsonx.Object) (any, error)
	// GenSmallText, when set, is the smallText lambda's model call in Go
	// (G11); inGo false (a model Go does not build, no database) asks Node.
	GenSmallText func(ctx context.Context, system, prompt, model string) (text string, ok, inGo bool)
	// GoMemories, when set, answers RelatedMemories in Go; ok=false (Go
	// cannot search here) asks Node.
	GoMemories func(ctx context.Context, query string) (memories []string, ok bool)
	// IdleHerdrChats (G22), when set, answers followedHerdrChats() while
	// the lazy Node child is idle; ok=false asks Node.
	IdleHerdrChats func(ctx context.Context) (chats []any, ok bool)
	// GoHerdrAvailable and GoHerdrChats (G143), when set, answer
	// herdrAvailable() and followedHerdrChats() where herdr runs on Go
	// (ok); Node's herdr service does not run then, so it says no and none.
	GoHerdrAvailable func(ctx context.Context) (available, ok bool)
	GoHerdrChats     func(ctx context.Context) (chats []any, ok bool)
	// AutoResumeOn reads Settings → General → "Resume after usage limits"
	// (general.autoResumeUsageLimit, nil: on).
	AutoResumeOn func(ctx context.Context) bool

	// G38: the agent Go attached itself at a lazy boot, before Node's
	// start op. Pending reports that state (Service.Pending). Meanwhile,
	// while Node is Idle, IsGenerating is Busy's answer (Node runs no turn)
	// and HerdrAvailable false where IdleHerdrChats finds herdr offline;
	// StateChanged and Broadcast go out on LocalSync (Node's start answers
	// the snapshot) and OnPendingState sees each snapshot (the server wakes
	// Node for a setting that needs it). Any other op goes to Node, whose
	// bridge call wakes it and waits for its start (awaitHandovers).
	Pending        func() bool
	Idle           func() bool
	Busy           func(threadID string) bool
	GoIsRecovering func(threadID string) bool
	LocalSync      func(typ string, data any)
	OnPendingState func(snapshot *jsonx.Object)
	// OnStateChanged fires on every StateChanged snapshot (Node idle or awake),
	// so event-driven watchers (Linux D-Bus notifications) react immediately.
	OnStateChanged func(snapshot *jsonx.Object)

	// G38b: Go runs the Mac notification watcher; GoPoll and GoOpenAccess,
	// when set, are the pollNotifications and openAccess extras here.
	GoPoll       func(ctx context.Context) *jsonx.Object
	GoOpenAccess func(ctx context.Context) error

	// G167: the agent's notices and the stamps on its rows, written in Go
	// (threadshttp.NoticePost and friends); ok false, nothing written,
	// asks Node.
	GoPostNotice func(ctx context.Context, threadID, text, noticeID string, meta *jsonx.Object, replyTo any) (id string, ok bool)
	GoNoticeMeta func(ctx context.Context, messageID string, meta *jsonx.Object) bool
	GoSetReplyTo func(ctx context.Context, messageID string, replyTo any) bool
	GoHideRepeat func(ctx context.Context, messageID, ofID string) bool
	// G168: repeatOf (repeatedReply over the thread's active path) in Go.
	GoRepeatOf func(ctx context.Context, threadID, messageID string) (ofID string, ok bool)
	// GoReportRepeatOf is the earlier reply a just-posted dispatch report
	// notice restates (cronops.ReportRepeatsEarlier), "" for none; nil or
	// ok=false: not checked, the report stays visible.
	GoReportRepeatOf func(ctx context.Context, threadID, messageID string) (ofID string, ok bool)
	// G169: replyTarget and recentUserText over the active path, in Go.
	GoReplyTarget    func(ctx context.Context, threadID string, opts *jsonx.Object) (replyTo *jsonx.Object, ok bool)
	GoRecentUserText func(ctx context.Context, threadID string) (text string, ok bool)
	// GoBackgroundTasks counts the thread's background Task agents still
	// running (ok false: unknown, taken as none).
	GoBackgroundTasks func(threadID string) (n int, ok bool)
	// G171: pushPhone through Go's push sender; false asks Node.
	GoPushPhone func(ctx context.Context, threadID, title, body string) bool
	// G172: costOf priced in Go; ok false asks Node.
	GoCostOf func(ctx context.Context, model string, usage any) (float64, bool)
	// G173: createThread written in Go; ok false asks Node.
	GoCreateThread func(ctx context.Context, title, model string, meta *jsonx.Object) (id string, ok bool, err error)
	// G174: ackMessage written in Go; a why (G375: a fixed phrase, for the
	// wake reason) asks Node.
	GoAckMessage func(ctx context.Context, messageID, emoji string) (acked bool, why string)
	// G175: attachTask in Go; ok false asks Node.
	GoAttachTask func(ctx context.Context, task, threadID, messageID string) (string, bool)
	// G176: conversationFile written in Go; ok false asks Node.
	GoConversationFile func(ctx context.Context, threadID, name string) (string, bool)
	// G179: startTurn started in Go (Threads.StartTurn), returning when
	// the turn is over; ok false, nothing started, asks Node, and err may
	// then say why (httpx.DeferWhy, G375).
	GoStartTurn func(ctx context.Context, threadID, model, text, source string, meta *jsonx.Object, reasoningEffort string) (ok bool, err error)
	// G181: stopGeneration served in Go while Node is idle (Threads.StopIdle);
	// false asks Node.
	GoStopGeneration func(threadID string) bool

	last atomic.Pointer[jsonx.Object] // the latest snapshot StateChanged was given
}

// AutoResumeUsageLimit reports whether general.autoResumeUsageLimit is on.
func (h *NodeHost) AutoResumeUsageLimit(ctx context.Context) bool {
	if h == nil || h.AutoResumeOn == nil {
		return true
	}
	return h.AutoResumeOn(ctx)
}

func (h *NodeHost) IsRecovering(_ context.Context, threadID string) bool {
	return h != nil && h.GoIsRecovering != nil && h.GoIsRecovering(threadID)
}

func (h *NodeHost) pending() bool { return h.Pending != nil && h.Pending() }

// idleNow: pending, and Node not asked for.
func (h *NodeHost) idleNow() bool { return h.pending() && h.Idle != nil && h.Idle() }

// ThreadReadsEnv is the kill switch for the Go thread reads.
const ThreadReadsEnv = "ALMA_NODE_PERSONAL_THREAD_READS"

// threadRow reads the thread's title and raw metadata; ok false sends the
// op to Node (no DB, the switch, a read error).
func (h *NodeHost) threadRow(ctx context.Context, id string) (found bool, title sql.NullString, meta sql.NullString, ok bool) {
	if h.DB == nil || os.Getenv(ThreadReadsEnv) == "1" {
		return false, title, meta, false
	}
	db := h.DB()
	if db == nil {
		return false, title, meta, false
	}
	err := db.QueryRowContext(ctx, `SELECT title, metadata FROM chat_threads WHERE id = ?`, id).Scan(&title, &meta)
	if errors.Is(err, sql.ErrNoRows) {
		return false, title, meta, true
	}
	if err != nil {
		return false, title, meta, false
	}
	return true, title, meta, true
}

// threadMeta is Node's `{ ...(t.metadata ?? {}), title: t.title }` over
// drizzle's JSON.parse of the column; ok false where the spread is not a
// plain copy (a string or array spreads its indices) or the text is not
// JSON (drizzle throws; Node answers its error).
func threadMeta(title, meta sql.NullString) (*jsonx.Object, bool) {
	out := jsonx.NewObject()
	if meta.Valid {
		v, err := jsonx.Parse([]byte(meta.String))
		if err != nil {
			return nil, false
		}
		switch m := v.(type) {
		case *jsonx.Object:
			for _, k := range m.Keys() {
				out.Set(k, m.Val(k))
			}
		case nil, bool, float64:
		default:
			return nil, false
		}
	}
	if title.Valid {
		out.Set("title", title.String)
	} else {
		out.Set("title", nil)
	}
	return out, true
}

func (h *NodeHost) op(ctx context.Context, name string, long bool, kv ...any) (any, error) {
	body := obj(append([]any{"op", name}, kv...)...)
	v, err := h.Call(ctx, body, long)
	if err != nil {
		log.Printf("[Personal] host op %s failed: %v", name, err)
	}
	return v, err
}

func (h *NodeHost) quick(ctx context.Context, name string, kv ...any) any {
	v, _ := h.op(ctx, name, false, kv...)
	return v
}

func (h *NodeHost) str(ctx context.Context, name string, kv ...any) string {
	s, _ := h.quick(ctx, name, kv...).(string)
	return s
}

func (h *NodeHost) ThreadExists(ctx context.Context, id string) bool {
	if found, _, _, ok := h.threadRow(ctx, id); ok {
		return found
	}
	return h.quick(ctx, "threadExists", "threadId", id) == true
}

func (h *NodeHost) ThreadMetadata(ctx context.Context, id string) *jsonx.Object {
	if found, title, meta, ok := h.threadRow(ctx, id); ok {
		if !found {
			return nil
		}
		if o, ok := threadMeta(title, meta); ok {
			return o
		}
	}
	o, _ := jsonx.AsObject(h.quick(ctx, "threadMetadata", "threadId", id))
	return o
}

// IsGenerating is Go's registry's answer, Node up or not (G255): Node's
// threadBusy reads the same registry (lifecycle slice B), only a write of
// Node's own still in flight answered from its map. The agent polls it
// (waitIdle every 1.5s), and each ask counted as use that kept Node up.
// ALMA_NODE_PERSONAL_GENERATING=1 asks an awake Node again.
func (h *NodeHost) IsGenerating(ctx context.Context, id string) bool {
	if h.idleNow() || (h.Busy != nil && os.Getenv("ALMA_NODE_PERSONAL_GENERATING") != "1") {
		return h.Busy != nil && h.Busy(id)
	}
	return h.quick(ctx, "isGenerating", "threadId", id) == true
}

func (h *NodeHost) ThreadModel(ctx context.Context, id string) string {
	if m, ok := h.threadModelGo(ctx, id); ok {
		return m
	}
	return h.str(ctx, "threadModel", "threadId", id)
}

func (h *NodeHost) DefaultModel(ctx context.Context) string {
	if m, ok := h.defaultModelGo(ctx); ok {
		return m
	}
	return h.str(ctx, "defaultModel")
}

func (h *NodeHost) StartTurn(ctx context.Context, threadID, model, text, source string, meta *jsonx.Object, reasoningEffort string) error {
	why := "Go start off"
	if h.GoStartTurn != nil {
		ok, err := h.GoStartTurn(ctx, threadID, model, text, source, meta, reasoningEffort)
		if ok {
			return err
		}
		why = "start not taken in Go"
		if d := httpx.DeferWhy(err); d != "" {
			why = d
		}
	}
	if reasoningEffort != "" {
		_, err := h.op(httpx.WithDeferWhy(ctx, why), "startTurn", true, "threadId", threadID, "model", model, "text", text, "source", source, "metadata", meta, "reasoningEffort", reasoningEffort)
		return err
	}
	_, err := h.op(httpx.WithDeferWhy(ctx, why), "startTurn", true, "threadId", threadID, "model", model, "text", text, "source", source, "metadata", meta)
	return err
}

func (h *NodeHost) StopGeneration(ctx context.Context, threadID string) {
	if h.GoStopGeneration != nil && h.GoStopGeneration(threadID) {
		return
	}
	h.quick(ctx, "stopGeneration", "threadId", threadID)
}

func (h *NodeHost) PostNotice(ctx context.Context, threadID, text, noticeID string, meta *jsonx.Object, replyTo any) (string, error) {
	if h.GoPostNotice != nil {
		if id, ok := h.GoPostNotice(ctx, threadID, text, noticeID, meta, replyTo); ok {
			return id, nil
		}
	}
	v, err := h.op(ctx, "postNotice", false, "threadId", threadID, "noticeId", noticeID, "text", text, "meta", meta, "replyTo", replyTo)
	s, _ := v.(string)
	return s, err
}

func (h *NodeHost) UpdateNoticeMeta(ctx context.Context, messageID string, meta *jsonx.Object) {
	if h.GoNoticeMeta != nil && h.GoNoticeMeta(ctx, messageID, meta) {
		return
	}
	h.quick(ctx, "updateNoticeMeta", "messageId", messageID, "meta", meta)
}

func (h *NodeHost) CreateThread(ctx context.Context, title, model string, meta *jsonx.Object) (string, error) {
	if h.GoCreateThread != nil {
		explicitEffort, cleanMeta := extractMetaReasoningEffort(meta)
		if id, ok, err := h.GoCreateThread(ctx, title, model, cleanMeta); ok {
			if err == nil && id != "" {
				h.applyPersonalThreadEffort(ctx, id, explicitEffort, cleanMeta)
			}
			return id, err
		}
	}
	v, err := h.op(ctx, "createThread", false, "title", title, "model", model, "metadata", meta)
	if err != nil {
		return "", err
	}
	id, _ := v.(string)
	return id, nil
}

// extractMetaReasoningEffort pulls top-level reasoningEffort out of CreateThread
// metadata so GoCreateThread does not persist it inside chat_threads.metadata.
func extractMetaReasoningEffort(meta *jsonx.Object) (string, *jsonx.Object) {
	if meta == nil {
		return "", nil
	}
	raw, ok := meta.Val("reasoningEffort").(string)
	if !ok && meta.Val("reasoningEffort") == nil {
		return "", meta
	}
	clean := jsonx.NewObject()
	for _, k := range meta.Keys() {
		if k != "reasoningEffort" {
			clean.Set(k, meta.Val(k))
		}
	}
	return strings.TrimSpace(raw), clean
}

// applyPersonalThreadEffort ensures a Personal Agent work thread created via
// GoCreateThread inherits explicit -> project default -> chat.newChatReasoningEffort
// -> parent thread effort -> "medium" (matching Node's createThread lambda).
func (h *NodeHost) applyPersonalThreadEffort(ctx context.Context, threadID, explicitEffort string, meta *jsonx.Object) {
	if h.DB == nil {
		return
	}
	db := h.DB()
	if db == nil {
		return
	}
	var wsID, curEffort sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "workspace_id", "reasoning_effort" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&wsID, &curEffort); err != nil {
		return
	}
	parentID := ""
	if meta != nil {
		if pr, ok := jsonx.AsObject(meta.Val("personalRun")); ok {
			parentID, _ = pr.Val("parentThreadId").(string)
		}
	}
	desired := chanops.ResolvePersonalThreadEffort(ctx, db, explicitEffort, wsID.String, parentID)
	if desired == "" || desired == curEffort.String {
		return
	}
	up := jsonx.NewObject()
	up.Set("reasoningEffort", desired)
	var updated *jsonx.Object
	err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		var uerr error
		updated, uerr = threadshttp.UpdateThread(tx, threadID, up, true)
		return uerr
	})
	if err != nil {
		log.Printf("[Personal] thread %s: reasoning effort %s: %v", threadID, desired, err)
		return
	}
	if updated != nil && (h.Call != nil || h.LocalSync != nil) {
		h.Broadcast("thread_updated", updated)
	}
}

func (h *NodeHost) MessageText(ctx context.Context, messageID string) string {
	if t, ok := h.messageTextGo(ctx, messageID); ok {
		return t
	}
	return h.str(ctx, "messageText", "messageId", messageID)
}

func (h *NodeHost) PushPhone(ctx context.Context, threadID, title, body string) {
	if h.GoPushPhone != nil && h.GoPushPhone(ctx, threadID, title, body) {
		return
	}
	h.quick(ctx, "pushPhone", "threadId", threadID, "title", title, "body", body)
}

func (h *NodeHost) CostOf(ctx context.Context, model string, usage any) float64 {
	if h.GoCostOf != nil {
		if f, ok := h.GoCostOf(ctx, model, usage); ok {
			return f
		}
	}
	f, _ := h.quick(ctx, "costOf", "model", model, "usage", usage).(float64)
	return f
}

// SmallText holds the call open as long as the model takes; ctx carries
// the caller's deadline.
func (h *NodeHost) SmallText(ctx context.Context, system, prompt, model string) string {
	if h.GenSmallText != nil && HostReadsInGo() {
		if text, _, inGo := h.GenSmallText(ctx, system, prompt, model); inGo {
			return text
		}
	}
	v, _ := h.op(ctx, "smallText", true, "system", system, "prompt", prompt, "model?", model)
	s, _ := v.(string)
	return s
}

func (h *NodeHost) RelatedMemories(ctx context.Context, query string) []string {
	if h.GoMemories != nil {
		if ms, ok := h.GoMemories(ctx, query); ok {
			return ms
		}
	}
	v, _ := h.op(ctx, "relatedMemories", true, "query", query)
	var out []string
	if a, ok := v.([]any); ok {
		for _, e := range a {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func (h *NodeHost) RecentThreads(ctx context.Context) []TriageCandidate {
	out, why := h.recentThreadsDB(ctx) // G170: recentthreads.go
	if why == "" {
		return out
	}
	list, _ := h.quick(httpx.WithDeferWhy(ctx, why), "recentThreads").([]any)
	out = make([]TriageCandidate, 0, len(list))
	for _, x := range list {
		if o, ok := jsonx.AsObject(x); ok {
			out = append(out, TriageCandidate{ID: sv(o, "id"), Title: sv(o, "title")})
		}
	}
	return out
}

// Broadcast and StateChanged are fire-and-forget: never on the lock's path.
func (h *NodeHost) Broadcast(typ string, data any) {
	if h.pending() && h.LocalSync != nil {
		go h.LocalSync(typ, data)
		return
	}
	go h.feed("broadcast", "type", typ, "data", data)
}

// feed sends an awake Node the agent's broadcasts and snapshots: what its
// clients get, and a Node woken later gets with the start op (G38). Its own
// caller name tells the parker they are not use (G252e).
func (h *NodeHost) feed(name string, kv ...any) {
	if _, err := h.Call(context.Background(), obj(append([]any{"op", name}, kv...)...), false); err != nil {
		log.Printf("[Personal] host op %s failed: %v", name, err)
	}
}

func (h *NodeHost) StateChanged(snapshot *jsonx.Object) {
	h.last.Store(snapshot)
	if h.OnStateChanged != nil {
		h.OnStateChanged(snapshot)
	}
	if h.pending() {
		// Node's copy comes with its start; the clients refetch now.
		if h.OnPendingState != nil {
			go h.OnPendingState(snapshot)
		}
		if h.LocalSync != nil {
			go h.LocalSync("personal_state_changed", jsonx.NewObject())
		}
		return
	}
	go h.feed("stateChanged", "snapshot", snapshot)
}

// UILanguage is Settings → General → Language, "" when unread.
func (h *NodeHost) UILanguage(ctx context.Context) string {
	if h.DB == nil {
		return ""
	}
	db := h.DB()
	if db == nil {
		return ""
	}
	v, err := toolmodel.Setting(db, "general", "language")
	if err != nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (h *NodeHost) RecentUserText(ctx context.Context, threadID string) string {
	if h.GoRecentUserText != nil {
		if text, ok := h.GoRecentUserText(ctx, threadID); ok {
			return text
		}
	}
	return h.str(ctx, "recentUserText", "threadId", threadID)
}

func (h *NodeHost) ReplyTarget(ctx context.Context, threadID string, opts *jsonx.Object) any {
	if h.GoReplyTarget != nil {
		if r, ok := h.GoReplyTarget(ctx, threadID, opts); ok {
			if r == nil {
				return nil // never a typed nil in the any
			}
			return r
		}
	}
	return h.quick(ctx, "replyTarget", "threadId", threadID, "opts", opts)
}

func (h *NodeHost) SetReplyTo(ctx context.Context, messageID string, replyTo any) {
	if h.GoSetReplyTo != nil && h.GoSetReplyTo(ctx, messageID, replyTo) {
		return
	}
	h.quick(ctx, "setReplyTo", "messageId", messageID, "replyTo", replyTo)
}

func (h *NodeHost) VoiceReply(ctx context.Context, threadID, messageID string) {
	if h.voiceReplySkip(ctx, threadID, messageID) { // G177: voiceskip.go
		return
	}
	h.quick(ctx, "voiceReply", "threadId", threadID, "messageId", messageID)
}

func (h *NodeHost) RepeatOf(ctx context.Context, threadID, messageID string) string {
	if h.GoRepeatOf != nil {
		if id, ok := h.GoRepeatOf(ctx, threadID, messageID); ok {
			return id
		}
	}
	return h.str(ctx, "repeatOf", "threadId", threadID, "messageId", messageID)
}

func (h *NodeHost) HideRepeat(ctx context.Context, messageID, ofID string) {
	if h.GoHideRepeat != nil && h.GoHideRepeat(ctx, messageID, ofID) {
		return
	}
	h.quick(ctx, "hideRepeat", "messageId", messageID, "ofId", ofID)
}

func (h *NodeHost) ConversationFile(ctx context.Context, threadID, name string) string {
	if h.GoConversationFile != nil {
		if file, ok := h.GoConversationFile(ctx, threadID, name); ok {
			return file
		}
	}
	return h.str(ctx, "conversationFile", "threadId", threadID, "name", name)
}

func (h *NodeHost) HerdrAvailable(ctx context.Context) bool {
	if h.GoHerdrAvailable != nil {
		if a, ok := h.GoHerdrAvailable(ctx); ok {
			return a
		}
	}
	if h.idleNow() && h.IdleHerdrChats != nil {
		if _, offline := h.IdleHerdrChats(ctx); offline {
			return false
		}
	}
	return h.quick(ctx, "herdrAvailable") != false
}

func (h *NodeHost) AckMessage(ctx context.Context, messageID, emoji string) bool {
	why := "Go ack off"
	if h.GoAckMessage != nil {
		acked, d := h.GoAckMessage(ctx, messageID, emoji)
		if d == "" {
			return acked
		}
		why = d
	}
	return h.quick(httpx.WithDeferWhy(ctx, why), "ackMessage", "messageId", messageID, "emoji", emoji) == true
}

func (h *NodeHost) HerdrChats(ctx context.Context) ([]any, error) {
	if h.GoHerdrChats != nil {
		if c, ok := h.GoHerdrChats(ctx); ok {
			return c, nil
		}
	}
	if h.IdleHerdrChats != nil {
		if c, ok := h.IdleHerdrChats(ctx); ok {
			return c, nil
		}
	}
	v, err := h.op(ctx, "herdrChats", false)
	if err != nil {
		return nil, err
	}
	list, _ := v.([]any)
	return list, nil
}

func (h *NodeHost) Cron(ctx context.Context, step *jsonx.Object) (any, error) {
	if h.CronStep != nil && HostReadsInGo() {
		v, err := h.CronStep(step)
		if !errors.Is(err, cron.ErrPersonalNode) {
			return v, err
		}
	}
	return h.op(ctx, "cron", true, "step", step)
}

func (h *NodeHost) AttachTask(ctx context.Context, task, threadID, messageID string) string {
	if h.GoAttachTask != nil {
		if out, ok := h.GoAttachTask(ctx, task, threadID, messageID); ok {
			return out
		}
	}
	v, err := h.op(ctx, "attachTask", false, "task", task, "threadId", threadID, "messageId", messageID)
	if s, ok := v.(string); ok && err == nil {
		return s
	}
	return task
}

func (h *NodeHost) PollNotifications(ctx context.Context) *jsonx.Object {
	if h.GoPoll != nil {
		return h.GoPoll(ctx)
	}
	o, _ := jsonx.AsObject(h.quick(ctx, "pollNotifications"))
	return o
}

func (h *NodeHost) OpenAccess(ctx context.Context) error {
	if h.GoOpenAccess != nil {
		return h.GoOpenAccess(ctx)
	}
	_, err := h.op(ctx, "openAccess", false)
	return err
}

// ServeNode answers GoPersonalAgent: {op, ...} → {result} or {error}.
// {op: 'start', dir} loads <dir>/state.json once and attaches the agent;
// every other op before it answers {result: null}.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	out := jsonx.NewObject()
	status := http.StatusOK
	data, err := io.ReadAll(r.Body)
	var in *jsonx.Object
	if err == nil {
		var v any
		if v, err = jsonx.Parse(data); err == nil {
			var ok bool
			if in, ok = jsonx.AsObject(v); !ok {
				err = errBadBody
			}
		}
	}
	if err != nil {
		status = http.StatusBadRequest
		out.Set("error", err.Error())
	} else {
		res, err := s.nodeOp(context.WithoutCancel(r.Context()), in)
		if err != nil {
			out.Set("error", err.Error())
			if pe, ok := err.(*Error); ok {
				out.Set("status", float64(pe.Status))
			}
		} else {
			out.Set("result", res)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(jsonx.Marshal(out))
}

var errBadBody = &Error{400, "bad body"}

func optStr(o *jsonx.Object, k string) *string {
	if s, ok := o.Val(k).(string); ok {
		return &s
	}
	return nil
}

func strOrNil(s string, ok bool) any {
	if !ok {
		return nil
	}
	return s
}

func runOrNil(o *jsonx.Object) any {
	if o == nil {
		return nil
	}
	return o
}

func (s *Service) start(ctx context.Context, dir string) *Agent {
	s.mu.Lock()
	a := s.Agent
	if a == nil {
		a = New(dir, s.Node)
		a.OnRunFinished = s.OnRunFinished
		s.Agent = a
	} else if a.OnRunFinished == nil && s.OnRunFinished != nil {
		a.OnRunFinished = s.OnRunFinished
	}
	s.mu.Unlock()
	a.Attach(ctx)
	return a
}

// AttachIdle (G38) attaches the agent in <dir> with Go's host at a lazy
// boot, Node idle; Node's start op later finds it (bootSnapshot). Nil when
// an agent is already there.
func (s *Service) AttachIdle(ctx context.Context, dir string) *Agent {
	s.mu.Lock()
	if s.Agent != nil || s.Node == nil {
		s.mu.Unlock()
		return nil
	}
	a := New(dir, s.Node)
	a.OnRunFinished = s.OnRunFinished
	s.Agent = a
	s.goBoot.Store(true)
	s.mu.Unlock()
	a.Attach(ctx)
	s.Node.last.Store(a.Snapshot())
	return a
}

// Pending (G38): Go attached the agent and Node's start op has not come.
func (s *Service) Pending() bool { return s.goBoot.Load() && !s.nodeIn.Load() }

// NodeStarted: Node's start op came (or WaitNode gave up on it).
func (s *Service) NodeStarted() bool { return s.nodeIn.Load() }

// WaitNode waits, bounded by ctx, for Node's start op after a wake; false
// when ctx ended first.
func (s *Service) WaitNode(ctx context.Context) bool {
	for s.Pending() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return true
}

// GiveUp stops waiting for a start op that did not come: the host ops go
// to Node as they are (it answers "not ready" without its agent).
func (s *Service) GiveUp() { s.nodeIn.Store(true) }

// Parked (G238): the lazy Node child was parked, so the agent is Go's
// alone again, as after AttachIdle: Pending once more (Go's hub feeds it
// the ends of Go's turns, a reply notification is checked in Go), and the
// next wake's start op finds this agent (bootSnapshot) instead of building
// another. No agent: nothing to hand back. Kill switch
// ALMA_NODE_PARK_REARM=1.
func (s *Service) Parked() {
	if os.Getenv("ALMA_NODE_PARK_REARM") == "1" || s.agent() == nil {
		return
	}
	s.goBoot.Store(true)
	s.nodeIn.Store(false)
}

// bootSnapshotWait bounds start's wait for the agent's lock: an op that
// holds it may be waiting for this very start (Wake), so past it the last
// snapshot answers (its seq orders it before every later one).
var bootSnapshotWait = 2 * time.Second

func (s *Service) bootSnapshot(a *Agent) *jsonx.Object {
	ch := make(chan *jsonx.Object, 1)
	go func() { ch <- a.Snapshot() }()
	select {
	case o := <-ch:
		return o
	case <-time.After(bootSnapshotWait):
		if o := s.Node.last.Load(); o != nil {
			return o
		}
		return <-ch
	}
}

// Op runs one personal-node op in process: the Go cron's run hooks
// (cronBefore, cronStart, cronEnd) without Node in between (G10).
func (s *Service) Op(ctx context.Context, in *jsonx.Object) (any, error) {
	return s.nodeOp(ctx, in)
}

func (s *Service) nodeOp(ctx context.Context, in *jsonx.Object) (any, error) {
	op := sv(in, "op")
	if op == "start" {
		if raw, ok := in.Val("recoveringThreadIds").([]any); ok && s.OnNodeStartRecovery != nil {
			ids := make([]string, 0, len(raw))
			for _, v := range raw {
				if id, ok := v.(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
			s.OnNodeStartRecovery(ctx, ids)
		}
		s.nodeIn.Store(true)
		if a := s.agent(); a != nil && s.goBoot.Load() {
			return s.bootSnapshot(a), nil
		}
		snap := s.start(ctx, sv(in, "dir")).Snapshot()
		if s.Node != nil && s.Node.OnStateChanged != nil {
			s.Node.OnStateChanged(snap)
		}
		return snap, nil
	}
	a := s.agent()
	if a == nil {
		return nil, nil
	}
	switch op {
	case "snapshot":
		return a.Snapshot(), nil
	case "gate":
		msg := a.Gate(ctx, sv(in, "toolName"), in.Val("input"), sv(in, "threadId"), sv(in, "source"))
		return strOrNil(msg, msg != ""), nil
	case "noteToolCall":
		a.NoteToolCall(ctx, sv(in, "threadId"), sv(in, "source"), sv(in, "userMessageId"))
	case "contextFor":
		return strOrNil(a.ContextFor(ctx, sv(in, "threadId"), sv(in, "source"))), nil
	case "sideReplyFor":
		r, ok := a.SideReplyFor(ctx, sv(in, "userMessageId"), sv(in, "text"), sv(in, "context"))
		if !ok {
			return nil, nil
		}
		if r.Same {
			return obj("reply", r.Reply, "work", false, "same", true), nil
		}
		return obj("reply", r.Reply, "work", r.Work), nil
	case "busyDispatchWords":
		return strOrNil(a.BusyDispatchWords(ctx, sv(in, "userMessageId"), sv(in, "text"), sv(in, "sideReply"))), nil
	case "dispatchWhileBusy":
		return runOrNil(a.DispatchWhileBusy(ctx, sv(in, "threadId"), sv(in, "text"), sv(in, "contextFile"), sv(in, "userMessageId"))), nil
	case "herdrStopped":
		wo, _ := jsonx.AsObject(in.Val("watch"))
		if wo == nil {
			wo = jsonx.NewObject()
		}
		hw := HerdrWatch{ThreadID: sv(wo, "threadId"), PaneID: sv(wo, "paneId"), WorkspaceID: sv(wo, "workspaceId"), Workspace: sv(wo, "workspace"), Task: sv(wo, "task"),
			StartedAt: nv(wo, "startedAt"), ProjectID: sv(wo, "projectId")}
		return runOrNil(a.HerdrStopped(ctx, sv(in, "brief"), hw, sv(in, "contextFile"))), nil
	case "threadEvent":
		data, _ := jsonx.AsObject(in.Val("data"))
		if data != nil {
			a.ThreadEvent(ctx, sv(in, "type"), data)
		}
	case "recoveryAborted":
		tid := sv(in, "threadId")
		if s.OnNodeRecoverySettled != nil {
			s.OnNodeRecoverySettled(ctx, tid)
		}
		a.FailUnrecoveredRun(ctx, tid)
	case "recoverySettled":
		if s.OnNodeRecoverySettled != nil {
			s.OnNodeRecoverySettled(ctx, sv(in, "threadId"))
		}
	case "inbound":
		m := InboundMessage{Source: sv(in, "source"), From: sv(in, "from"), Subject: sv(in, "subject"), Text: sv(in, "text"), URL: sv(in, "url"), ThreadKey: sv(in, "threadKey"), Self: sv(in, "self")}
		if m.Source == "" {
			m.Source = "external"
		}
		run, decision, err := a.Inbound(ctx, m)
		if err != nil {
			return nil, err
		}
		return obj("run", run, "decision", decision), nil
	case "onNotifications":
		a.OnNotifications(ctx, NotificationBatch{BundleID: sv(in, "bundleId"), App: sv(in, "app"), Subject: sv(in, "subject"), Text: sv(in, "text"), ThreadKey: sv(in, "threadKey")})
	case "setNotificationInfo":
		if info, ok := jsonx.AsObject(in.Val("info")); ok {
			a.SetNotificationInfo(info)
		}
	case "notifyChanged":
		a.NotifyChanged()
	case "cronBefore":
		return strOrNil(a.BeforeRoutine(ctx)), nil
	case "cronStart":
		job, _ := jsonx.AsObject(in.Val("job"))
		if job == nil {
			job = jsonx.NewObject()
		}
		a.OnRoutineStart(sv(job, "id"), sv(job, "name"), sv(in, "runId"), sv(in, "threadId"))
	case "cronEnd":
		job, _ := jsonx.AsObject(in.Val("job"))
		if job == nil {
			job = jsonx.NewObject()
		}
		a.OnRoutineEnd(ctx, job, sv(in, "runId"), optStr(in, "result"), optStr(in, "error"), sv(in, "threadId"))
	case "attachCron":
		a.AttachCron(ctx)
	default:
		return nil, &Error{400, "unknown op " + op}
	}
	return nil, nil
}

// ReportRepeatOf is the earlier reply the dispatch report notice messageID
// restates (yetone/alma#9); "" for none or when it cannot be checked.
func (h *NodeHost) ReportRepeatOf(ctx context.Context, threadID, messageID string) string {
	if h.GoReportRepeatOf == nil {
		return ""
	}
	id, ok := h.GoReportRepeatOf(ctx, threadID, messageID)
	if !ok {
		return ""
	}
	return id
}
