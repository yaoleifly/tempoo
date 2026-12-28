package threadshttp

// go-bridge(goal): a thread goal's end-of-turn evaluation (server.ts
// evaluateGoalAfterTurn / runGoalEvaluation, electron/goal.ts) runs here.
// Node's turn-end gate in broadcastThreadSync POSTs {op:'turn-end',
// threadId} to GoalNodePath (goalTurnEnd in electron/go-goal.ts) where it
// queued evaluateGoalAfterTurn. Go keeps the in-flight set (one evaluation
// per thread at a time), reads the goal, asks Node whether the thread is
// busy (threads-rt "goal-busy": threadBusy, the genMirror view only Node
// has), builds the transcript and the evaluator prompt, calls the tool
// model, parses the verdict, decides, writes metadata.goal (updateThread's
// merge) and broadcasts goal_updated through broadcastThreadSync. A
// "continue" starts the next turn from Go (go-bridge(goal-continue)): Go's
// registry answers continueGoal's busy check and a generate_response with
// continueGoal's message, source 'goal' and metadata goes to Node's handler
// as a client's send does, under a claim, so the turn streams in Go
// (turn_run) where Node's turn path allows. ALMA_NODE_GOAL_CONTINUE=1, Go
// turns off or a model the WebSocket path would resolve keep it in Node's
// continueGoal (threads-rt "goal-continue").
//
// Node runs the whole evaluation (threads-rt "goal-eval") where Go cannot
// reproduce its read before the model call: a metadata or goal shape Node
// would coerce (a non-number turnsEvaluated or tokensSpent, a lone
// surrogate, bad JSON), a read that repairs or a generating thread
// (readThread's errDefer), a message Node would throw on or String(), a
// 500-unit tool output cut through a surrogate pair, a tool model toolgen
// does not build (plugin, unported type) or a request it does not send.
// Node runs what follows the call (threads-rt "goal-decide": parseVerdict
// on the same text, then decide, write, broadcast, continue) where the
// verdict has a lone-surrogate escape or a cut (reason 200, text 80)
// splits a pair, or Go's write did not commit.
//
// ALMA_NODE_GOAL=1 keeps all of it in Node.

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgtree"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

const (
	// GoalNodePath is where Node's turn-end gate hands a thread over.
	GoalNodePath = "/__alma_go/goal-node"
	// GoalEnv tells the Node child Go evaluates goals.
	GoalEnv = "ALMA_GO_GOAL_URL"
	// GroupGoal is the goal evaluation's kill-switch group.
	GroupGoal = "threads-goal"
	// goalMaxTurns is MAX_GOAL_TURNS.
	goalMaxTurns = 50
	// goalUnavailable is UNAVAILABLE_VERDICT's reason: no verdict at all.
	goalUnavailable = "Evaluator unavailable."
	// goalMaxEvalRetries is MAX_EVAL_RETRIES.
	goalMaxEvalRetries = 3
)

// goalEvalRetryDelay is evalRetryDelayMs: 30 s, 2 min, 8 min.
func goalEvalRetryDelay(attempt int) time.Duration {
	attempt = max(1, min(attempt, goalMaxEvalRetries))
	d := 30 * time.Second
	for range attempt - 1 {
		d *= 4
	}
	return d
}

// GoalContinueEnabled is false under ALMA_NODE_GOAL_CONTINUE=1: Node's
// goal-continue op starts every continuation turn.
func GoalContinueEnabled() bool { return os.Getenv("ALMA_NODE_GOAL_CONTINUE") != "1" }

// GoalEnabled is false under ALMA_NODE_GOAL=1.
func GoalEnabled() bool { return os.Getenv("ALMA_NODE_GOAL") != "1" }

// Goals is the evaluator's state (Node's goalEvaluationsInFlight) and its
// dependencies.
type Goals struct {
	Gen *toolgen.Service
	// NodeLong is a threads-rt op with no deadline of its own: "goal-eval"
	// and "goal-decide" run a whole evaluation (or its tail) in Node, and
	// the thread stays in flight until it ended.
	NodeLong func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	// StartTurn (go-bridge(goal-continue)) sends a generate_response Go
	// started through the threads bridge with a claim taken only while the
	// thread is idle (threads.Service.StartTurn); nil = Node's goal-continue
	// op starts the continuation.
	StartTurn func(threadID string, frame []byte) (claimID string, sent, busy bool)
	// TurnModel is the model a turn that goes on with the chat runs on, and
	// whether it stands in for the chat's own ("" = no answer).
	TurnModel func(ctx context.Context, threadID string) (model string, standIn bool)
	// Now is Date.now() (default time.Now).
	Now func() time.Time

	mu       sync.Mutex
	inFlight map[string]bool
	retries  map[string]*time.Timer
}

// retryLater is finishGoalEvaluation's retry timer: the thread's turn-end
// evaluation again after d, one timer per thread.
func (g *Goals) retryLater(threadID string, d time.Duration, run func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.retries == nil {
		g.retries = map[string]*time.Timer{}
	}
	if t := g.retries[threadID]; t != nil {
		t.Stop()
	}
	g.retries[threadID] = time.AfterFunc(d, func() {
		g.mu.Lock()
		delete(g.retries, threadID)
		g.mu.Unlock()
		run()
	})
}

func (g *Goals) now() float64 {
	if g.Now != nil {
		return float64(g.Now().UnixMilli())
	}
	return float64(time.Now().UnixMilli())
}

// claim is the in-flight check and add; false = an evaluation is running.
func (g *Goals) claim(threadID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inFlight == nil {
		g.inFlight = map[string]bool{}
	}
	if g.inFlight[threadID] {
		return false
	}
	g.inFlight[threadID] = true
	return true
}

func (g *Goals) release(threadID string) {
	g.mu.Lock()
	delete(g.inFlight, threadID)
	g.mu.Unlock()
}

// ServeGoalNode answers Node's POST /__alma_go/goal-node: {op:'turn-end',
// threadId} is the gate's queued evaluateGoalAfterTurn. {"ok":true} = Go
// took it; {"fallback":reason} = nothing ran, Node evaluates itself.
func (s *Service) ServeGoalNode(w http.ResponseWriter, r *http.Request) {
	answer := func(k string, v any) {
		o := jsonx.NewObject()
		o.Set(k, v)
		httpx.JSON(w, r, http.StatusOK, o)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	in, ok := jsonx.AsObject(v)
	if err != nil || !ok || in.Val("op") != "turn-end" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	threadID, ok := in.Val("threadId").(string)
	if !ok || threadID == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if why := s.GoalTurnEnd(context.WithoutCancel(r.Context()), threadID); why != "" {
		answer("fallback", why)
		return
	}
	answer("ok", true)
}

// GoalTurnEnd starts the end-of-turn evaluation of threadID's goal in the
// background; a reason = nothing ran (Node's evaluateGoalAfterTurn would).
// Node's gate reaches it on GoalNodePath, Go's hub (Node idle) directly.
func (s *Service) GoalTurnEnd(ctx context.Context, threadID string) string {
	db, err := s.writeDB()
	if err != nil || s.Goals == nil || s.Goals.Gen == nil || s.Goals.NodeLong == nil || s.Node == nil {
		return "off"
	}
	go s.evaluateGoal(ctx, db, threadID)
	return ""
}

// goalRead is getGoal plus what the port needs of it; node = Node must run
// the evaluation (a shape it would coerce or throw on).
func goalRead(ctx context.Context, db *sql.DB, threadID string) (goal *jsonx.Object, turns, tokens float64, node bool) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !raw.Valid) {
		return nil, 0, 0, false // getThreadById undefined / metadata null: no goal
	}
	if err != nil || loneSurrogate.MatchString(raw.String) {
		return nil, 0, 0, true
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return nil, 0, 0, true
	}
	meta, ok := jsonx.AsObject(v)
	if !ok {
		return nil, 0, 0, false // (metadata || {}).goal of a primitive or an array: undefined
	}
	g, ok := jsonx.AsObject(meta.Val("goal"))
	if !ok {
		return nil, 0, 0, false // a primitive or an array has no string condition
	}
	if _, ok := g.Val("condition").(string); !ok {
		return nil, 0, 0, false
	}
	if jsonx.Truthy(g.Val("achievedAt")) || jsonx.Truthy(g.Val("pausedAt")) {
		return g, 0, 0, false // not running
	}
	turns, ok = g.Val("turnsEvaluated").(float64)
	if !ok {
		return nil, 0, 0, true // NaN / string arithmetic
	}
	switch t := g.Val("tokensSpent").(type) {
	case nil:
	case float64:
		tokens = t
	default:
		return nil, 0, 0, true
	}
	return g, turns, tokens, false
}

// goalRunning is isGoalRunning for a goal goalRead returned.
func goalRunning(g *jsonx.Object) bool {
	return g != nil && !jsonx.Truthy(g.Val("achievedAt")) && !jsonx.Truthy(g.Val("pausedAt"))
}

// goalTranscriptLine is one rows.slice(-12).map(...) entry; ok=false where
// Node would throw, String() a value or keep a lone surrogate half.
func goalTranscriptLine(m *jsonx.Object) (role, text string, ok bool) {
	msg := m.Val("message")
	if _, isStr := msg.(string); isStr {
		return "", "", false // a double-encoded row: JSON.parse again
	}
	o, isObj := jsonx.AsObject(msg)
	if !isObj {
		return "assistant", "", true // msg?.parts / msg?.role of a primitive or array
	}
	switch r := o.Val("role").(type) {
	case nil:
		role = "assistant"
	case string:
		role = r
	case bool:
		role = "false"
		if r {
			role = "true"
		}
	default:
		return "", "", false
	}
	var texts []string
	switch parts := o.Val("parts").(type) {
	case nil:
	case []any:
		for _, p := range parts {
			po, isObj := jsonx.AsObject(p)
			if !isObj {
				continue // part?.type of a primitive is undefined
			}
			text, shown, ok := goalPartText(po)
			if !ok {
				return "", "", false
			}
			if shown {
				texts = append(texts, text)
			}
		}
	default:
		return "", "", false // parts that is not an array
	}
	return role, strings.Join(texts, "\n"), true
}

// goalPartText is one part's line in goalMessageText (electron/goal.ts):
// text, or a finished tool call with what it ran and what came back;
// shown=false for a part the evaluator does not read.
func goalPartText(po *jsonx.Object) (text string, shown, ok bool) {
	typ, _ := po.Val("type").(string)
	orEmpty := func(v any) any {
		if v == nil {
			return ""
		}
		return v
	}
	if typ == "text" || typ == "tool-result" {
		if s, isStr := po.Val("text").(string); isStr {
			return s, true, true
		}
		cut, ok := cutUnits(jsonx.MarshalString(orEmpty(po.Val("output"))), 500)
		return cut, true, ok
	}
	if typ != "dynamic-tool" && !strings.HasPrefix(typ, "tool-") {
		return "", false, true
	}
	state := po.Val("state")
	if state != "output-available" && state != "output-error" {
		return "", false, true
	}
	name := strings.TrimPrefix(typ, "tool-")
	if typ == "dynamic-tool" {
		name = "tool"
		if s, isStr := po.Val("toolName").(string); isStr {
			name = s
		}
	}
	input := ""
	if in := po.Val("input"); in != nil {
		input = " " + clipEnds(jsonx.MarshalString(in), 200, 100)
	}
	verb, result := "returned", ""
	if state == "output-error" {
		verb = "failed"
		result, _ = po.Val("errorText").(string)
	} else {
		result = jsonx.MarshalString(orEmpty(po.Val("output")))
	}
	return "[" + name + input + "] " + verb + ": " + clipEnds(result, 150, 350), true, true
}

// clipEnds is electron/goal.ts clipEnds: s's first head and last tail UTF-16
// units when it is longer than both, never half a surrogate pair.
func clipEnds(s string, head, tail int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= head+tail {
		return s
	}
	start, end := u[:head], u[len(u)-tail:]
	if n := len(start); n > 0 && start[n-1] >= 0xD800 && start[n-1] < 0xDC00 {
		start = start[:n-1]
	}
	if len(end) > 0 && end[0] >= 0xDC00 && end[0] < 0xE000 {
		end = end[1:]
	}
	return string(utf16.Decode(start)) + "…" + string(utf16.Decode(end))
}

// goalTranscript is buildTranscript(lines, 12_000).
func goalTranscript(roles, texts []string) string {
	var lines []string
	used := 0
	for i := len(roles) - 1; i >= 0; i-- {
		line := roles[i] + ": " + texts[i]
		n := u16len(line)
		if used+n > 12000 {
			// The newest message alone can pass the budget (a long turn is one
			// message with all its tool calls): keep its end, or the evaluator
			// would read nothing at all.
			if len(lines) == 0 {
				lines = []string{roles[i] + ": " + clipEnds(texts[i], 0, 12000)}
			}
			lines = append([]string{"[earlier turns omitted]"}, lines...)
			break
		}
		lines = append([]string{line}, lines...)
		used += n
	}
	return strings.Join(lines, "\n\n")
}

// goalEvaluatorPrompt is buildEvaluatorPrompt.
func goalEvaluatorPrompt(condition, transcript string) string {
	return strings.Join([]string{
		"You are judging whether a stated condition has been met, based ONLY on the transcript below.",
		"You cannot run commands, read files, or check anything yourself. If the transcript does not",
		"demonstrate the condition, the answer is no — even if it seems likely to be true.",
		"",
		"CONDITION: " + condition,
		"",
		"TRANSCRIPT:",
		transcript,
		"",
		"Answer with a single line of JSON and nothing else:",
		`{"met": true|false, "reason": "<one sentence, max 200 chars>"}`,
		"",
		"If met is false, the reason is read as guidance for the next turn, so say what is still missing.",
	}, "\n")
}

// goalParseVerdict is parseVerdict; ok=false where JSON.parse would keep
// a lone surrogate or a cut would split a pair (Node parses it then).
// An answer with no verdict in it is unavailable (reason says so).
func goalParseVerdict(raw string) (met bool, reason string, ok bool) {
	text := jsonx.TrimJS(raw)
	// The answer ends at the first '}' that closes it: a reason may hold one too.
	if i := strings.IndexByte(text, '{'); i >= 0 {
		for end := i; ; {
			j := strings.IndexByte(text[end:], '}')
			if j < 0 {
				break
			}
			end += j + 1
			match := text[i:end]
			if surrogateEscape.MatchString(match) {
				return false, "", false
			}
			v, err := jsonx.Parse([]byte(match))
			if err != nil {
				continue
			}
			if o, isObj := jsonx.AsObject(v); isObj {
				if m, isBool := o.Val("met").(bool); isBool {
					reason = "Not met yet."
					if m {
						reason = "Condition met."
					}
					if s, isStr := o.Val("reason").(string); isStr && jsonx.TrimJS(s) != "" {
						reason = jsonx.TrimJS(s)
					}
					cut, ok := cutUnits(reason, 200)
					return m, cut, ok
				}
			}
			break
		}
	}
	head, ok := cutUnits(text, 80)
	if !ok {
		return false, "", false
	}
	if head == "" {
		head = "empty"
	}
	return false, goalNoVerdict + head + ").", true
}

// goalNoVerdict starts parseVerdict's reason for an answer with no verdict.
const goalNoVerdict = "Evaluator gave no usable verdict ("

// goalVerdictUnavailable: the verdict is no verdict (verdict.unavailable).
func goalVerdictUnavailable(met bool, reason string) bool {
	return !met && (reason == goalUnavailable || strings.HasPrefix(reason, goalNoVerdict) || strings.HasPrefix(reason, goalUnavailable[:len(goalUnavailable)-1]+": "))
}

// goalDecision is decideAfterTurn's answer for a running goal.
type goalDecision struct {
	action, reason, guidance string
	attempt                  int // retry
}

// goalDecide is decideAfterTurn(goal, verdict) for a running goal. No
// verdict starts no turn: the evaluator is asked again (retry) up to
// goalMaxEvalRetries times in a row, then the goal pauses (Discord: Fu Hsi).
func goalDecide(g *jsonx.Object, turns float64, met bool, reason string) goalDecision {
	if goalVerdictUnavailable(met, reason) {
		fails, _ := g.Val("evalFailures").(float64)
		attempt := int(fails) + 1
		if attempt > goalMaxEvalRetries {
			return goalDecision{action: "paused", reason: "Paused: the evaluator could not judge the goal after 3 retries (" + reason + ") Resume the goal to check again."}
		}
		return goalDecision{action: "retry", reason: reason, attempt: attempt}
	}
	if met {
		return goalDecision{action: "achieved", reason: reason}
	}
	if turns+1 >= goalMaxTurns {
		return goalDecision{action: "exhausted", reason: "Stopped after 50 goal turns without meeting the condition. Last check: " + reason}
	}
	condition, _ := g.Val("condition").(string)
	return goalDecision{action: "continue", reason: reason, guidance: strings.Join([]string{
		"<system-reminder>",
		"You are working toward this goal: " + condition,
		"A separate evaluator judged the goal not yet met: " + reason,
		"Continue from where you left off. Do not repeat work already done, and make the evidence for the",
		"condition visible in your output so it can be judged.",
		"</system-reminder>",
	}, "\n")}
}

// goalApply is applyDecision(goal, decision) (tokensThisTurn 0): the
// spread keeps every key where it was and appends the new ones in Node's
// order.
func goalApply(g *jsonx.Object, turns, tokens float64, d goalDecision, now float64) *jsonx.Object {
	next := g.Clone()
	switch d.action {
	case "retry": // no turn judged: only the failure is remembered
		next.Set("evalFailures", float64(d.attempt))
		return next
	case "paused":
		next.Set("pausedAt", now)
		next.Set("lastReason", d.reason)
		next.Delete("evalFailures")
		return next
	}
	next.Set("turnsEvaluated", turns+1)
	next.Set("tokensSpent", tokens+0)
	switch d.action {
	case "achieved":
		next.Set("achievedAt", now)
		next.Set("lastReason", d.reason)
	case "continue":
		next.Set("lastReason", d.reason)
	case "exhausted":
		next.Set("lastReason", d.reason)
		next.Set("achievedAt", now)
	}
	next.Delete("evalFailures")
	return next
}

// evaluateGoal is evaluateGoalAfterTurn.
func (s *Service) evaluateGoal(ctx context.Context, db *sql.DB, threadID string) {
	g := s.Goals
	if !g.claim(threadID) {
		return
	}
	defer g.release(threadID)

	goal, turns, tokens, node := goalRead(ctx, db, threadID)
	if node {
		s.goalInNode(ctx, threadID, "goal")
		return
	}
	if !goalRunning(goal) {
		return
	}

	// runGoalEvaluation: threadBusy(threadId, 'goal check') is Node's view;
	// while Node is idle (G27 slice 2) the turns are Go's, and so is the
	// view: the registry (running or claimed; active = running).
	var busy *jsonx.Object
	if s.rtIdle() && s.Busy != nil {
		busy = jsonx.NewObject()
		b := s.Busy(threadID)
		busy.Set("busy", b)
		busy.Set("active", b)
	} else {
		var err error
		if busy, err = s.threadsRT(ctx, "goal-busy", "threadId", threadID, "site", "goal check"); err != nil {
			s.goalInNode(ctx, threadID, "busy check: "+err.Error())
			return
		}
	}
	log.Printf("[Goal] post-turn check on %s: active=true busy=%v turns=%s (Go)", threadID, busy.Val("active") == true, jsonx.MarshalString(turns))
	if busy.Val("busy") == true {
		return
	}

	// getThreadById + getThreadWithMessages(threadId).messages.slice(-12)
	var thread *jsonx.Object
	if err := readTx(ctx, db, func(tx dbtx) error {
		var err error
		thread, err = readThread(tx, threadID)
		return err
	}); err != nil {
		s.goalInNode(ctx, threadID, "thread read")
		return
	}
	if thread == nil {
		return
	}
	rows, _ := thread.Val("messages").([]any)
	if len(rows) > 12 {
		rows = rows[len(rows)-12:]
	}
	roles := make([]string, 0, len(rows))
	texts := make([]string, 0, len(rows))
	for _, v := range rows {
		m, ok := jsonx.AsObject(v)
		if !ok {
			s.goalInNode(ctx, threadID, "message")
			return
		}
		role, text, ok := goalTranscriptLine(m)
		if !ok {
			s.goalInNode(ctx, threadID, "message")
			return
		}
		roles = append(roles, role)
		texts = append(texts, text)
	}
	condition, _ := goal.Val("condition").(string)
	prompt := goalEvaluatorPrompt(condition, goalTranscript(roles, texts))

	// getEffectiveToolModel → parseModelString → getAIModelByProviderId →
	// generateText({ model, prompt })
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		s.goalInNode(ctx, threadID, "tool model")
		return
	}
	var modelStr string
	switch m := res.Val("model").(type) {
	case string:
		modelStr = m
	case nil:
	default:
		s.goalInNode(ctx, threadID, "tool model")
		return
	}
	var raw *string // nil: the default "unavailable" verdict
	unavailable := goalUnavailable
	if pid, mid, ok := embeddings.ParseModelString(modelStr); modelStr != "" && ok {
		lm, err := g.Gen.Model(ctx, pid, mid, toolgen.Usage{})
		if err != nil {
			s.goalInNode(ctx, threadID, "tool model provider")
			return
		}
		if lm != nil {
			// The check names the goal's chat as x-session-id (Magpie groups by it).
			out, err := ai.GenerateText(toolgen.WithSession(ctx, threadID), ai.GenerateTextOptions{
				Model:         lm,
				PromptOptions: ai.PromptOptions{Prompt: &prompt},
				Internal:      g.Gen.Internal,
			})
			switch {
			case errors.Is(err, toolgen.ErrNode):
				s.goalInNode(ctx, threadID, "unported request")
				return
			case err != nil:
				log.Printf("[Goal] evaluator call failed, no verdict: %v", err)
				if head, ok := cutUnits(err.Error(), 120); ok {
					unavailable = "Evaluator unavailable: " + head
				}
			default:
				text := out.Text()
				raw = &text
			}
		}
	}

	met, reason := false, unavailable
	if raw != nil {
		var ok bool
		if met, reason, ok = goalParseVerdict(*raw); !ok {
			s.goalDecideInNode(ctx, threadID, goal, raw, thread.Val("model"), "verdict")
			return
		}
	}
	d := goalDecide(goal, turns, met, reason)
	next := goalApply(goal, turns, tokens, d, g.now())

	// setGoal: updateThread(threadId, { metadata: { goal } }), then goal_updated.
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		return msgtree.UpdateMetadata(ctx, tx, threadID, false, func(*jsonx.Object) (*jsonx.Object, error) {
			upd := jsonx.NewObject()
			upd.Set("goal", next)
			return upd, nil
		})
	}); err != nil {
		s.goalDecideInNode(ctx, threadID, goal, raw, thread.Val("model"), "write")
		return
	}
	ev := jsonx.NewObject()
	ev.Set("threadId", threadID)
	ev.Set("goal", next)
	s.broadcast(ctx, "goal_updated", ev)
	log.Printf("[Goal] thread %s: %s — %s (Go)", threadID, d.action, d.reason)

	if d.action == "retry" {
		delay := goalEvalRetryDelay(d.attempt)
		g.retryLater(threadID, delay, func() {
			if why := s.GoalTurnEnd(context.WithoutCancel(ctx), threadID); why != "" {
				log.Printf("[Goal] thread %s: evaluator retry not run: %s", threadID, why)
			}
		})
		log.Printf("[Goal] thread %s: evaluator retry %d in %s", threadID, d.attempt, delay)
		return
	}
	if d.action != "continue" {
		return
	}
	if s.goalContinueInGo(ctx, threadID, thread.Val("model"), d.guidance, condition) {
		return
	}
	out, err := s.threadsRT(ctx, "goal-continue", "threadId", threadID, "model", thread.Val("model"),
		"guidance", d.guidance, "condition", condition)
	if err != nil {
		log.Printf("[Goal] thread %s: continuation not started: %v", threadID, err)
		return
	}
	if out.Val("started") == true {
		log.Printf("[Goal] thread %s: continuation turn started", threadID)
	}
}

// goalContinueInGo is continueGoal started from Go
// (go-bridge(goal-continue)): the busy check is Go's registry (Node's
// threadBusy 'goal continue' reads it), taken with the send's claim in one
// step; the turn is the generate_response a client's send is, with
// continueGoal's message, source and metadata, so Node's turn path hands it
// to a Go turn (turn_run) where it can. true = handled (started, or
// busy); false = Node's goal-continue op starts it: the kill switch
// (ALMA_NODE_GOAL_CONTINUE=1), Go turns off (no registry), no model or one
// the WebSocket path would resolve (no ':'), or a send Node never got.
func (s *Service) goalContinueInGo(ctx context.Context, threadID string, model any, guidance, condition string) bool {
	g := s.Goals
	if g.StartTurn == nil || !GoalContinueEnabled() {
		return false
	}
	m, isStr := model.(string)
	if !isStr || !strings.Contains(m, ":") {
		return false
	}
	standIn := false
	if g.TurnModel != nil {
		if now, in := g.TurnModel(ctx, threadID); now != "" {
			m, standIn = now, in
		}
	}
	meta := jsonx.NewObject()
	meta.Set("almaGoalTurn", true)
	meta.Set("goalCondition", condition)
	claim, sent, busy := g.StartTurn(threadID, goalTurnFrame(threadID, m, standIn, guidance, meta, "goalContinue"))
	switch {
	case busy:
		return true
	case !sent:
		return false
	}
	log.Printf("[Goal] thread %s: continuation turn started from Go (claim %s)", threadID, claim)
	return true
}

// goalTurnFrame is the generate_response a goal turn Go starts sends:
// generateChatResponse's user message (one text part), source 'goal', the
// user message metadata when there is one, and flag (goalContinue or
// goalStart) set, which Node's handler reads to drop the turn when a
// generation it registered before Go saw it holds the thread.
func goalTurnFrame(threadID, model string, standIn bool, text string, meta *jsonx.Object, flag string) []byte {
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	um := jsonx.NewObject()
	um.Set("role", "user")
	um.Set("parts", []any{part})
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	if standIn {
		data.Set("standInModel", true)
	}
	data.Set("userMessage", um)
	data.Set("source", "goal")
	if meta != nil {
		data.Set("userMessageMetadata", meta)
	}
	data.Set(flag, true)
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	return jsonx.Marshal(frame)
}

// GoalStartEnabled is false under ALMA_NODE_GOAL_START=1: Node's
// startGoalTurn (threads-rt goal-written) starts a new goal's opening turn.
func GoalStartEnabled() bool { return os.Getenv("ALMA_NODE_GOAL_START") != "1" }

// goalOpeningModel is startGoalTurn's model, `body?.model || thread.model`,
// when Go can start the opening turn with it (go-bridge(goal-start)): a
// string with a provider prefix, as goalContinueInGo takes. "" = Node
// starts it (the kill switch, no StartTurn, no model or one the WebSocket
// path would resolve, a model value Go does not reproduce).
func (s *Service) goalOpeningModel(ctx context.Context, db *sql.DB, threadID string, in *jsonx.Object) string {
	if s.Goals == nil || s.Goals.StartTurn == nil || !GoalStartEnabled() {
		return ""
	}
	v := in.Val("model")
	if !jsonx.Truthy(v) {
		var m sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT model FROM chat_threads WHERE id = ?`, threadID).Scan(&m); err != nil || !m.Valid {
			return ""
		}
		v = m.String
	}
	m, isStr := v.(string)
	if !isStr || !strings.Contains(m, ":") {
		return ""
	}
	return m
}

// goalStartInGo sends a new goal's opening turn (startGoalTurn's message,
// source 'goal', no metadata) from Go, under a claim taken only while the
// thread is idle; started as startGoalTurn returns it. ok=false: the send
// never reached Node, and Node's startGoalTurn must decide (threads-rt
// goal-start).
func (s *Service) goalStartInGo(threadID, model, condition string) (started, ok bool) {
	claim, sent, busy := s.Goals.StartTurn(threadID, goalTurnFrame(threadID, model, false, "Work toward this goal until it holds:\n\n"+condition, nil, "goalStart"))
	switch {
	case busy:
		log.Printf("[Goal] thread %s: opening turn not started, busy in Go", threadID)
		return false, true
	case !sent:
		return false, false
	}
	log.Printf("[Goal] thread %s: opening turn started from Go (claim %s)", threadID, claim)
	return true, true
}

// goalInNode runs the whole evaluation in Node (threads-rt "goal-eval").
func (s *Service) goalInNode(ctx context.Context, threadID, why string) {
	b := jsonx.NewObject()
	b.Set("op", "goal-eval")
	b.Set("threadId", threadID)
	if _, err := s.Goals.NodeLong(ctx, b); err != nil {
		log.Printf("[Goal] thread %s: Node evaluation (%s): %v", threadID, why, err)
		return
	}
	log.Printf("[Goal] thread %s: evaluated in Node (%s)", threadID, why)
}

// goalDecideInNode runs what follows the evaluator call in Node
// (threads-rt "goal-decide"): text is the model's answer (nil for the
// "unavailable" verdict), goal the state read before the call.
func (s *Service) goalDecideInNode(ctx context.Context, threadID string, goal *jsonx.Object, text *string, model any, why string) {
	b := jsonx.NewObject()
	b.Set("op", "goal-decide")
	b.Set("threadId", threadID)
	b.Set("goal", goal)
	if text != nil {
		b.Set("text", *text)
	} else {
		b.Set("text", nil)
	}
	b.Set("model", model)
	if _, err := s.Goals.NodeLong(ctx, b); err != nil {
		log.Printf("[Goal] thread %s: Node decision (%s): %v", threadID, why, err)
		return
	}
	log.Printf("[Goal] thread %s: decided in Node (%s)", threadID, why)
}
