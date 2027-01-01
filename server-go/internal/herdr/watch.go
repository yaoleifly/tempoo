package herdr

// Coding tasks the personal agent handed to herdr, watched until they are
// really over (watch.ts). A herdr chat that stops is not always finished:
// it may have stopped to ask a question (a permission prompt, an
// AskUserQuestion, or a turn that ends on "should I …?"). Each time a
// watched chat stops, the personal agent is told how it stopped and what
// it said (StopBrief), and decides: report the result, answer for the
// user, or ask the user.
//
// A watch is kept as the object watch.ts keeps, a *jsonx.Object in the
// key order JavaScript gives it, so the file it is saved in reads the
// same whichever server wrote it.

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// What a turn that ended on an error starts with (Claude Code, codex, pi).
var transportErrorLead = lazyre.New(`(?i)^(?:api error\b|error\b|stream (?:disconnected|error)\b|request failed\b|connection (?:dropped|lost|reset|refused|error|closed)\b|network error\b|fetch failed\b)`)

var transportErrorWords = lazyre.New(`(?i)\b(?:ECONNRESET|ECONNREFUSED|ECONNABORTED|ETIMEDOUT|EPIPE|ENOTFOUND|EAI_AGAIN|ENETUNREACH|EHOSTUNREACH|UND_ERR_\w+)\b|socket hang up|connection (?:dropped|lost|reset|refused|error|closed)|stopped arriving|server error mid-response|stream disconnected|\b(?:HTTP(?:` + jsSpaceClass + `|\n)*)?(?:500|502|503|504|529)\b|bad gateway|service unavailable|gateway time-?out|timed? ?out|overloaded|network error|fetch failed`)

// A retry can't fix these: limits, logins, a refused account or region, a bad request.
var notTransport = lazyre.New(`(?i)\blimit\b|/login|log ?in\b|logged in|\b40[0-4]\b|\b413\b|\b429\b|account|credits?\b|blocked|region|prompt is too long|invalid|not allowed|model\b`)

// foldSafe hides the two letters Go's (?i) folds onto ASCII ones (K, the
// Kelvin sign, and ſ, the long s) and a JavaScript regexp without the u
// flag does not.
var foldSafe = strings.NewReplacer("K", "�", "ſ", "�")

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// utf16Suffix is s.slice(-n) (a cut inside a surrogate pair drops its
// half).
func utf16Suffix(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	u = u[len(u)-n:]
	if utf16.IsSurrogate(rune(u[0])) && u[0] >= 0xdc00 {
		u = u[1:]
	}
	return string(utf16.Decode(u))
}

// RetryableTransportError is retryableTransportError: a chat that stopped
// on a dropped connection, not on anything it decided. The error's text
// when the last reply is such an error; ok=false otherwise. Limits, logins,
// a refused account and other errors a retry can't fix are not transport
// errors.
func RetryableTransportError(reply string) (string, bool) {
	t := jsonx.TrimJS(reply)
	if t == "" || utf16Len(t) > 400 {
		return "", false
	}
	m := foldSafe.Replace(t)
	if !transportErrorLead.MatchString(m) {
		return "", false
	}
	if !transportErrorWords.MatchString(m) || notTransport.MatchString(m) {
		return "", false
	}
	return t, true
}

// transportRetryDelaysMS is TRANSPORT_RETRY_DELAYS_MS: the waits before
// each "继续" sent to a chat that stopped on a transport error; after the
// last, the user is told.
var transportRetryDelaysMS = []float64{2_000, 5_000, 15_000, 30_000, 60_000}

// MaxTransportRetries is MAX_TRANSPORT_RETRIES.
var MaxTransportRetries = len(transportRetryDelaysMS)

// TransportRetries is HerdrTransportRetries: retries per chat of a turn
// that stopped on a transport error. They count up until the chat stops
// on anything else (the retry took), which starts the count again.
type TransportRetries struct {
	mu    sync.Mutex
	tries map[string]int
}

// TransportStep is what onStop answers: Retry (send "继续" after DelayMS,
// the Attempt-th time) or GiveUp (tell the user, with Error, after Retries).
type TransportStep struct {
	Retry   bool
	Attempt int
	DelayMS float64
	GiveUp  bool
	Retries int
	Error   string
}

// JS is the step as onStop returns it.
func (s *TransportStep) JS() *jsonx.Object {
	if s == nil {
		return nil
	}
	if s.Retry {
		return obj("retry", obj("attempt", float64(s.Attempt), "delayMs", s.DelayMS, "error", s.Error))
	}
	return obj("giveUp", obj("error", s.Error, "retries", float64(s.Retries)))
}

// Next is next: the next retry for a chat that just stopped on a transport
// error; ok=false when they are used up.
func (r *TransportRetries) Next(pane string) (attempt int, delayMS float64, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.next(pane)
}

func (r *TransportRetries) next(pane string) (int, float64, bool) {
	if r.tries == nil {
		r.tries = map[string]int{}
	}
	attempts := r.tries[pane]
	if attempts >= MaxTransportRetries {
		return 0, 0, false
	}
	r.tries[pane] = attempts + 1
	return attempts + 1, transportRetryDelaysMS[attempts], true
}

// OnStop is onStop: what to do with a followed chat that just stopped
// with reply as its last words ("" for none): retry it, give up on it, or
// nil, an ordinary stop.
func (r *TransportRetries) OnStop(pane, reply string) *TransportStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	err, ok := RetryableTransportError(reply)
	if !ok {
		delete(r.tries, pane)
		return nil
	}
	if attempt, delay, ok := r.next(pane); ok {
		return &TransportStep{Retry: true, Attempt: attempt, DelayMS: delay, Error: err}
	}
	delete(r.tries, pane)
	return &TransportStep{GiveUp: true, Retries: MaxTransportRetries, Error: err}
}

// Attempts is attempts.
func (r *TransportRetries) Attempts(pane string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tries[pane]
}

// Reset is reset.
func (r *TransportRetries) Reset(pane string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tries, pane)
}

const (
	// MaxStops is MAX_STOPS: a watch gives up after this many stops, or
	// maxWatchAgeMS without activity, so a chat can't keep the agent
	// talking forever.
	MaxStops      = 20
	maxWatchAgeMS = 3 * 24 * 60 * 60 * 1000
	// StallMS is STALL_MS: a followed chat that sat stopped this long,
	// with nobody moving it on, is checked on once.
	StallMS = 30 * 60 * 1000
	// A task's text as kept: its start (what was asked) and its latest
	// additions.
	taskHead = 3_000
	taskTail = 3_000
	// SettleMS is SETTLE_MS: a status must hold this long to count, since
	// a chat flips through states as it answers.
	SettleMS = 4_000
	// OwnWaitMS is OWN_WAIT_MS: a background job, or a wakeup the agent
	// scheduled, counts as still coming this long at most.
	OwnWaitMS = 6 * 60 * 60 * 1000
	// A scheduled wakeup that is this late has not come.
	wakeupSlackMS = 10 * 60 * 1000
)

// IsStop is isStop: whether a status change ends a stretch of work, work
// that ended or anything that now waits on the user.
func IsStop(from, to string) bool {
	if to == "blocked" {
		return from != "blocked"
	}
	return from == "working" && (to == "done" || to == "idle" || to == "blocked")
}

func keepTask(task string) string {
	t := jsonx.TrimJS(task)
	if utf16Len(t) > taskHead+taskTail {
		head, _ := utf16Prefix(t, taskHead)
		return head + "\n…\n" + utf16Suffix(t, taskTail)
	}
	return t
}

// optGet is `v?.[k]` with undefined told apart from null: ok=false when
// v is no object or has no k.
func optGet(v any, k string) (any, bool) {
	o, isObj := v.(*jsonx.Object)
	if !isObj {
		return nil, false
	}
	return o.Get(k)
}

// numOf is Number(o[k]) the way arithmetic coerces it: NaN for undefined.
func numOf(o *jsonx.Object, k string) float64 {
	v, ok := o.Get(k)
	if !ok {
		return math.NaN()
	}
	return jsonx.ToNumber(v)
}

// nullish is `o[k] == null`.
func nullish(o *jsonx.Object, k string) bool {
	v, ok := o.Get(k)
	return !ok || v == nil
}

// jsPrimitive is ToPrimitive for a JSON value: arrays and objects become
// their strings.
func jsPrimitive(v any) any {
	switch v.(type) {
	case []any, *jsonx.Object:
		return jsonx.ToString(v)
	}
	return v
}

// jsLess is `a < b` (undefined is NaN).
func jsLess(a, b any, aOK, bOK bool) bool {
	if !aOK || !bOK {
		return false
	}
	pa, pb := jsPrimitive(a), jsPrimitive(b)
	sa, aStr := pa.(string)
	sb, bStr := pb.(string)
	if aStr && bStr {
		return slicesCompareUTF16(sa, sb) < 0
	}
	x, y := jsonx.ToNumber(pa), jsonx.ToNumber(pb)
	return x < y
}

func slicesCompareUTF16(a, b string) int {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			if ua[i] < ub[i] {
				return -1
			}
			return 1
		}
	}
	return len(ua) - len(ub)
}

// jsPlusOne is `(v ?? 0) + 1`: a string gains a "1".
func jsPlusOne(v any, ok bool) any {
	if !ok || v == nil {
		return 1.0
	}
	switch p := jsPrimitive(v).(type) {
	case string:
		return p + "1"
	default:
		return jsonx.ToNumber(p) + 1
	}
}

// strictEq is `a === b` for JSON values (objects only equal themselves).
func strictEq(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case *jsonx.Object:
		y, ok := b.(*jsonx.Object)
		return ok && x == y
	}
	return false
}

// watchKey is a JavaScript Map's key for a value: a string is itself, and
// anything else (a paneId a hand-edited file left a number) a key no
// string matches.
func watchKey(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("\x00%T:%s", v, jsonx.MarshalString(v))
}

// TaskWatches is HerdrTaskWatches: the followed chats, by pane, kept in
// file ("" for none). onChange runs (after the call, never under its lock)
// each time which chats are followed, or how far one is, changed.
type TaskWatches struct {
	mu       sync.Mutex
	file     string
	now      func() float64
	onChange func()
	keys     []string
	byKey    map[string]*jsonx.Object
	changes  int
}

// NewTaskWatches is the constructor: it loads file, if any.
func NewTaskWatches(file string, now func() float64, onChange func()) *TaskWatches {
	ws := &TaskWatches{file: file, now: now, onChange: onChange, byKey: map[string]*jsonx.Object{}}
	if file == "" {
		return ws
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ws
	}
	saved, err := jsonx.Parse(raw)
	if err != nil {
		return ws
	}
	list, ok := saved.([]any)
	if !ok {
		return ws
	}
	for _, item := range list {
		w, ok := item.(*jsonx.Object)
		if !ok || !jsonx.Truthy(w.Val("paneId")) || !jsonx.Truthy(w.Val("threadId")) {
			continue
		}
		ws.set(watchKey(w.Val("paneId")), w)
	}
	ws.sweep()
	ws.flush()
	return ws
}

func (ws *TaskWatches) set(k string, w *jsonx.Object) {
	if _, ok := ws.byKey[k]; !ok {
		ws.keys = append(ws.keys, k)
	}
	ws.byKey[k] = w
}

func (ws *TaskWatches) delete(k string) bool {
	if _, ok := ws.byKey[k]; !ok {
		return false
	}
	delete(ws.byKey, k)
	for i, key := range ws.keys {
		if key == k {
			ws.keys = append(ws.keys[:i:i], ws.keys[i+1:]...)
			break
		}
	}
	return true
}

// lastAt is `w.activeAt ?? w.startedAt`, as a number.
func lastAt(w *jsonx.Object) float64 {
	if !nullish(w, "activeAt") {
		return jsonx.ToNumber(w.Val("activeAt"))
	}
	return numOf(w, "startedAt")
}

func (ws *TaskWatches) sweep() {
	now := ws.now()
	changed := false
	for _, k := range append([]string(nil), ws.keys...) {
		if now-lastAt(ws.byKey[k]) > maxWatchAgeMS {
			changed = ws.delete(k) || changed
		}
	}
	if changed {
		ws.changes++
	}
}

func (ws *TaskWatches) save() {
	ws.changes++
	if ws.file == "" {
		return
	}
	list := make([]any, len(ws.keys))
	for i, k := range ws.keys {
		list[i] = ws.byKey[k]
	}
	// A lost watch only means no follow-up.
	_ = os.WriteFile(ws.file, []byte(jsonx.MarshalString(list)), 0o644)
}

// flush runs onChange once for each change counted so far (the
// constructor's, before anyone else can call).
func (ws *TaskWatches) flush() {
	n := ws.changes
	ws.changes = 0
	ws.notify(n)
}

func (ws *TaskWatches) notify(n int) {
	if ws.onChange == nil {
		return
	}
	for ; n > 0; n-- {
		ws.onChange()
	}
}

// unlock lets the lock go, then runs onChange for the changes made under
// it: the count is taken while still held.
func (ws *TaskWatches) unlock() {
	n := ws.changes
	ws.changes = 0
	ws.mu.Unlock()
	ws.notify(n)
}

func (ws *TaskWatches) get(pane string) *jsonx.Object {
	ws.sweep()
	return ws.byKey[pane]
}

func cloneWatch(w *jsonx.Object) *jsonx.Object {
	if w == nil {
		return nil
	}
	return w.Clone()
}

// Watch is watch: watches a chat for a task just sent to it. w has
// paneId, threadId, task, workspace, workspaceId, agent and the options
// (nudgeMs, maxNudges, projectId). More sent to a chat already followed
// (an answer, the next step) adds to its task: what it was first asked
// still says what "done" means.
func (ws *TaskWatches) Watch(w *jsonx.Object) {
	ws.mu.Lock()
	defer ws.unlock()
	now := ws.now()
	pane := jsonx.ToString(w.Val("paneId"))
	task := jsonx.ToString(w.Val("task"))
	if prev := ws.get(pane); prev != nil && strictEq(prev.Val("threadId"), w.Val("threadId")) {
		was := jsonx.ToString(prev.Val("task"))
		if jsonx.TrimJS(was) != jsonx.TrimJS(task) {
			prev.Set("task", keepTask(was+"\n\n[Later sent to it:]\n"+task))
			prev.Set("activeAt", now)
			prev.Set("stalled", false)
		}
		// Options given again (a later follow) replace the ones it had.
		for _, k := range []string{"nudgeMs", "maxNudges", "projectId", "botId", "roomThreadId", "account"} {
			if v, ok := w.Get(k); ok {
				prev.Set(k, v)
			}
		}
	} else {
		n := w.Clone()
		n.Set("task", keepTask(task))
		n.Set("stops", 0.0)
		n.Set("startedAt", now)
		n.Set("activeAt", now)
		ws.set(pane, n)
	}
	ws.save()
}

// watchFailedTargets returns the deduplicated list of failed (agent[:account])
// keys recorded on watch w.
func watchFailedTargets(w *jsonx.Object) []string {
	if w == nil {
		return nil
	}
	arr, ok := w.Val("failedTargets").([]any)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			s = strings.ToLower(strings.TrimSpace(s))
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// watchHandoffCount returns how many times watch w has been handed off.
func watchHandoffCount(w *jsonx.Object) int {
	if w == nil {
		return 0
	}
	n := numOf(w, "handoffCount")
	if math.IsNaN(n) || n < 0 {
		return 0
	}
	return int(n)
}

// Transfer atomically migrates a watch from oldPane to newPane after a
// failover handoff, preserving the original task, follower thread, bot/room
// ownership, and options while recording the failed target and handoff history.
// Returns the new cloned watch, or nil if oldPane is not watched.
func (ws *TaskWatches) Transfer(oldPane, newPane, newAgent, newAccount, newWorkspace, newWorkspaceID, fromAgent, fromAccount, reason string) *jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	prev := ws.get(oldPane)
	if prev == nil || newPane == "" {
		return nil
	}
	now := ws.now()
	n := prev.Clone()
	n.Set("paneId", newPane)
	if newAgent != "" {
		n.Set("agent", newAgent)
	}
	if newAccount != "" {
		n.Set("account", newAccount)
	} else {
		n.Delete("account")
	}
	if newWorkspace != "" {
		n.Set("workspace", newWorkspace)
	}
	if newWorkspaceID != "" {
		n.Set("workspaceId", newWorkspaceID)
	}
	n.Set("stops", 0.0)
	n.Set("stalled", false)
	n.Set("activeAt", now)
	n.Set("handoffCount", float64(watchHandoffCount(prev)+1))

	failed := watchFailedTargets(prev)
	if fk := TargetKey(fromAgent, fromAccount); fk != "" {
		found := false
		for _, x := range failed {
			if x == fk {
				found = true
				break
			}
		}
		if !found {
			failed = append(failed, fk)
		}
	}
	if len(failed) > 0 {
		fa := make([]any, len(failed))
		for i, x := range failed {
			fa[i] = x
		}
		n.Set("failedTargets", fa)
	}

	hist, _ := n.Val("handoffHistory").([]any)
	entry := obj("fromPane", oldPane, "fromAgent", fromAgent, "toPane", newPane, "toAgent", newAgent, "reason", reason, "at", now)
	if fromAccount != "" {
		entry.Set("fromAccount", fromAccount)
	}
	if newAccount != "" {
		entry.Set("toAccount", newAccount)
	}
	hist = append(hist, entry)
	if len(hist) > 10 {
		hist = hist[len(hist)-10:]
	}
	n.Set("handoffHistory", hist)

	ws.delete(oldPane)
	ws.set(newPane, n)
	ws.save()
	return cloneWatch(n)
}

// All is all: every watch, in the order they were made.
func (ws *TaskWatches) All() []*jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	return ws.all()
}

func (ws *TaskWatches) all() []*jsonx.Object {
	ws.sweep()
	out := make([]*jsonx.Object, len(ws.keys))
	for i, k := range ws.keys {
		out[i] = ws.byKey[k].Clone()
	}
	return out
}

// Active is active: the chat is working again, a new stretch of work,
// checked on afresh when it next sits idle.
func (ws *TaskWatches) Active(pane string) {
	ws.mu.Lock()
	defer ws.unlock()
	w := ws.byKey[pane]
	if w == nil {
		return
	}
	was := jsonx.Truthy(w.Val("stalled"))
	w.Set("activeAt", ws.now())
	w.Set("stalled", false)
	if was {
		ws.save()
	}
}

// Idle is idle: followed chats that stopped and then sat still for their
// nudge interval (idleMS by default), not yet checked on, with check-ons
// left.
func (ws *TaskWatches) Idle(idleMS float64) []*jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	now := ws.now()
	var out []*jsonx.Object
	for _, w := range ws.all() {
		if jsonx.Truthy(w.Val("stalled")) {
			continue
		}
		if mx, ok := w.Get("maxNudges"); ok {
			n, nOK := w.Get("nudges")
			if !nOK || n == nil {
				n, nOK = 0.0, true
			}
			if !jsLess(n, mx, nOK, true) {
				continue
			}
		}
		after := idleMS
		if !nullish(w, "nudgeMs") {
			after = jsonx.ToNumber(w.Val("nudgeMs"))
		}
		if now-lastAt(w) >= after {
			out = append(out, w)
		}
	}
	return out
}

// Postpone is postpone: not checked on now, since its agent is waiting on
// work of its own that wakes it by itself. The idle stretch starts again.
func (ws *TaskWatches) Postpone(pane string) {
	ws.mu.Lock()
	defer ws.unlock()
	w := ws.byKey[pane]
	if w == nil {
		return
	}
	w.Set("activeAt", ws.now())
	ws.save()
}

// CheckedOn is checkedOn: counts a check-on of an idle chat, once per idle
// stretch; the watch, or nil.
func (ws *TaskWatches) CheckedOn(pane string) *jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	w := ws.get(pane)
	if w == nil {
		return nil
	}
	w.Set("stalled", true)
	n, ok := w.Get("nudges")
	w.Set("nudges", jsPlusOne(n, ok))
	ws.countStop(pane, w)
	ws.save()
	return cloneWatch(w)
}

func (ws *TaskWatches) countStop(pane string, w *jsonx.Object) {
	stops := numOf(w, "stops") + 1
	w.Set("stops", stops)
	if stops >= MaxStops {
		ws.delete(pane)
	}
}

// Get is get: the watch on pane, or nil.
func (ws *TaskWatches) Get(pane string) *jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	return cloneWatch(ws.get(pane))
}

// Stopped is stopped: counts a stop; the watch for it, or nil when the
// pane isn't watched (or no longer).
func (ws *TaskWatches) Stopped(pane string) *jsonx.Object {
	ws.mu.Lock()
	defer ws.unlock()
	w := ws.get(pane)
	if w == nil {
		return nil
	}
	stops := numOf(w, "stops") + 1
	w.Set("stops", stops)
	w.Set("activeAt", ws.now())
	w.Set("stalled", false)
	if stops >= MaxStops {
		ws.delete(pane)
	}
	ws.save()
	return cloneWatch(w)
}

// Unwatch is unwatch.
func (ws *TaskWatches) Unwatch(pane string) {
	ws.mu.Lock()
	defer ws.unlock()
	if ws.delete(pane) {
		ws.save()
	}
}

// KeepOnly is keepOnly: drops watches on panes that closed.
func (ws *TaskWatches) KeepOnly(panes map[string]bool) {
	ws.mu.Lock()
	defer ws.unlock()
	changed := false
	for _, k := range append([]string(nil), ws.keys...) {
		if !panes[k] {
			changed = ws.delete(k) || changed
		}
	}
	if changed {
		ws.save()
	}
}

// jsDateMS is `new Date(v).getTime()` for what a watch keeps: ok=false for
// a string Date.parse would have to read, or a value that makes no date.
func jsDateMS(v any) (float64, bool) {
	switch x := v.(type) {
	case nil, bool, float64:
		return jsonx.ToNumber(x), true
	case string:
		return cron.DateParseISO(x)
	}
	return 0, false
}

// FollowedChats is followedChats: the followed chats still open, newest
// activity first, as the running-tasks list shows them. Without a live
// herdr there is nothing to say how they are doing, so none are listed; a
// chat missing from the snapshot closed. An error is a time
// toISOString throws on.
func FollowedChats(watches []*jsonx.Object, snapshot any, online bool) ([]*jsonx.Object, error) {
	out := []*jsonx.Object{}
	panesV := ccGet(snapshot, "panes")
	if !online || !jsonx.Truthy(panesV) {
		return out, nil
	}
	panes := map[string]any{}
	for _, p := range asAnyList(panesV) {
		panes[watchKey(ccGet(p, "pane_id"))] = p
	}
	labels := map[string]any{}
	for _, w := range asAnyList(ccGet(snapshot, "workspaces")) {
		v, _ := optGet(w, "label")
		labels[watchKey(ccGet(w, "workspace_id"))] = v
	}
	var active []string
	for _, w := range watches {
		p, ok := panes[watchKey(w.Val("paneId"))]
		if !ok {
			continue
		}
		var title any = ""
		for _, k := range []string{"turn_title", "terminal_title_stripped"} {
			if v := ccGet(p, k); jsonx.Truthy(v) {
				title = v
				break
			}
		}
		t := jsonx.TrimJS(jsonx.ToString(title))
		// `(p.workspace_id && labels.get(p.workspace_id)) || w.workspace`;
		// an undefined one stays out of the JSON.
		var workspace any
		hasWorkspace := true
		if id := ccGet(p, "workspace_id"); jsonx.Truthy(id) {
			workspace = labels[watchKey(id)]
		}
		if !jsonx.Truthy(workspace) {
			workspace, hasWorkspace = w.Get("workspace")
		}
		agent, hasAgent := ccGet(p, "agent"), true
		if !jsonx.Truthy(agent) {
			agent, hasAgent = w.Get("agent")
		}
		task := ""
		for _, l := range strings.Split(jsonx.ToString(w.Val("task")), "\n") {
			if jsonx.TrimJS(l) != "" {
				task = jsonx.TrimJS(l)
				break
			}
		}
		status := ccGet(p, "agent_status")
		if !jsonx.Truthy(status) {
			status = "unknown"
		}
		cwd := ccGet(p, "cwd")
		if !jsonx.Truthy(cwd) {
			cwd = nil
		}
		startMS, ok := jsDateMS(w.Val("startedAt"))
		if !ok {
			return nil, fmt.Errorf("herdr: a watch's startedAt is no date")
		}
		started, err := cron.ISOString(startMS)
		if err != nil {
			return nil, err
		}
		at := w.Val("startedAt")
		if !nullish(w, "activeAt") {
			at = w.Val("activeAt")
		}
		atMS, ok := jsDateMS(at)
		if !ok {
			return nil, fmt.Errorf("herdr: a watch's activeAt is no date")
		}
		activeAt, err := cron.ISOString(atMS)
		if err != nil {
			return nil, err
		}
		o := obj("paneId", w.Val("paneId"))
		if hasWorkspace {
			o.Set("workspace", workspace)
		}
		if hasAgent {
			o.Set("agent", agent)
		}
		if t == "" {
			o.Set("title", nil)
		} else {
			o.Set("title", t)
		}
		o.Set("task", clipUTF16(task, 140))
		o.Set("status", status)
		o.Set("cwd", cwd)
		o.Set("startedAt", started)
		o.Set("activeAt", activeAt)
		out = append(out, o)
		active = append(active, activeAt)
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return active[idx[a]] > active[idx[b]] })
	sorted := make([]*jsonx.Object, len(out))
	for i, j := range idx {
		sorted[i] = out[j]
	}
	return sorted, nil
}

func itemKind(it any) string { s, _ := ccGet(it, "kind").(string); return s }

// itemText is it.text, or empty when nullish, as a string.
func itemText(it any) string {
	v := ccGet(it, "text")
	if v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

var taskNotification = lazyre.New(`<task-notification>`)

// WaitsOnItself is waitsOnItself: whether the chat's agent stopped to wait
// on work of its own that wakes it by itself: a background shell,
// subagent or monitor it started since the user's last message and whose
// end it has not yet been told of, or a ScheduleWakeup still to come.
// Checking on it then only interrupts it. items are HerdrChatItems as JSON.
func WaitsOnItself(items []any, now float64) bool {
	started, ended := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		kind := itemKind(it)
		if kind == "user" && !jsonx.Truthy(ccGet(it, "queued")) {
			break
		}
		at := math.NaN()
		if tv := ccGet(it, "time"); jsonx.Truthy(tv) {
			if s, ok := tv.(string); ok {
				if ms, ok := cron.DateParseISO(s); ok {
					at = ms
				}
			}
		}
		finite := !math.IsNaN(at) && !math.IsInf(at, 0)
		recent := !finite || now-at <= OwnWaitMS
		t := ccGet(it, "tool")
		if kind == "notice" && (jsonx.Truthy(t) || taskNotification.MatchString(itemText(it))) {
			ended++
		}
		if kind != "tool" || !jsonx.Truthy(t) {
			continue
		}
		name := ccGet(t, "name")
		isErr := ccGet(t, "is_error") == true
		input := ccGet(t, "input")
		if name == "ScheduleWakeup" && !isErr {
			delay := math.NaN()
			if v, ok := optGet(input, "delaySeconds"); ok {
				delay = jsonx.ToNumber(v)
			}
			// The last call says when: a later one moved it.
			if finite && !math.IsNaN(delay) && !math.IsInf(delay, 0) && started == 0 && ended == 0 {
				return now < at+math.Min(delay*1000, OwnWaitMS)+wakeupSlackMS
			}
		}
		bg, _ := optGet(input, "run_in_background")
		background := ccGet(t, "background") == true || bg == true || name == "Monitor"
		finished := jsonx.Truthy(ccGet(t, "background")) && jsonx.Truthy(ccGet(t, "done"))
		if background && !isErr && recent && !finished {
			started++
		}
	}
	return started > ended
}

// LastReply is lastReply: the text of the chat's final assistant message
// after the last user message; ok=false for none.
func LastReply(items []any) (string, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		kind := itemKind(it)
		if kind == "user" && !jsonx.Truthy(ccGet(it, "queued")) {
			return "", false
		}
		if kind == "assistant" {
			if s, ok := ccGet(it, "text").(string); ok {
				if t := jsonx.TrimJS(s); t != "" {
					return t, true
				}
			}
		}
	}
	return "", false
}

// WaitsOnAnswer is waitsOnAnswer: whether the chat ends on a question to
// the person still unanswered, Claude Code's AskUserQuestion or pi's and
// omp's `ask`. Such an agent sits idle, but it is waiting on someone.
func WaitsOnAnswer(items []any) bool {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		kind := itemKind(it)
		if kind == "user" && !jsonx.Truthy(ccGet(it, "queued")) {
			return false
		}
		t := ccGet(it, "tool")
		if kind != "tool" || !jsonx.Truthy(t) {
			continue
		}
		name := ccGet(t, "name")
		_, hasResult := optGet(t, "result")
		return (name == "AskUserQuestion" || name == "ask_user_question" || name == "ask") && !jsonx.Truthy(ccGet(t, "done")) && !hasResult
	}
	return false
}

// tmpl is a template's v, empty when nullish.
func tmpl(v any, ok bool) string {
	if !ok || v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

// PendingQuestion is pendingQuestion: an AskUserQuestion still waiting for
// its answer at the end of the chat, as text; ok=false for none.
func PendingQuestion(items []any) (string, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		kind := itemKind(it)
		if kind == "user" {
			return "", false
		}
		t := ccGet(it, "tool")
		if kind != "tool" || !jsonx.Truthy(t) {
			continue
		}
		name := ccGet(t, "name")
		if name != "AskUserQuestion" && name != "ask_user_question" {
			return "", false
		}
		if _, ok := optGet(t, "result"); ok {
			return "", false
		}
		qs := asAnyList(ccGet(ccGet(t, "input"), "questions"))
		var lines []string
		for n, q := range qs {
			num := ""
			if len(qs) > 1 {
				num = jsonx.FormatNumber(float64(n+1)) + ". "
			}
			pick := ""
			if jsonx.Truthy(ccGet(q, "multiSelect")) {
				pick = " (pick any)"
			}
			lines = append(lines, num+tmpl(optGet(q, "question"))+pick)
			for _, o := range asAnyList(ccGet(q, "options")) {
				desc := ""
				if d := ccGet(o, "description"); jsonx.Truthy(d) {
					desc = " — " + jsonx.ToString(d)
				}
				lines = append(lines, "   - "+tmpl(optGet(o, "label"))+desc)
			}
		}
		if s := jsonx.TrimJS(strings.Join(lines, "\n")); s != "" {
			return s, true
		}
		return "", false
	}
	return "", false
}

// promptText is promptText: the choice on screen as the follow-up reads
// it, numbered options with the cursor's one marked.
func promptText(p *pendingPrompt) string {
	q := "(no question line)"
	if p.question != nil {
		q = *p.question
	}
	lines := []string{q}
	if p.context != nil && p.context.command != nil && *p.context.command != "" {
		lines = append(lines, "Command: "+*p.context.command)
	}
	for _, o := range p.options {
		box := ""
		if o.checked != nil {
			box = "[ ] "
			if *o.checked {
				box = "[x] "
			}
		}
		cursor := ""
		if o.selected {
			cursor = "   ← cursor"
		}
		lines = append(lines, o.number+". "+box+o.label+cursor)
	}
	if p.submit != nil {
		lines = append(lines, "(then "+p.submit.label+")")
	}
	return strings.Join(lines, "\n")
}

// DoneMeans is DONE_MEANS: what finished means, the way the user counts it.
// A chat that says "done, committed on a branch" or "PR opened" has not
// finished the user's task.
const DoneMeans = "Done means done the way the user counts it, not the way the chat says it. For code: the change is committed and merged into the main branch (a PR it opened is merged by it, not left open; a branch is not the end), and, when the user ships their work (they may have said so, e.g. \"收尾就是合并、发版、验证发版成功\") or the task said so, released and the release checked to have worked. Follow any rule the user gave in the conversation about what finishing means."

// TaskStop is HerdrTaskStop: a watched chat that stopped, or sat idle
// after a stop.
type TaskStop struct {
	Watch *jsonx.Object
	// Status: blocked, waiting on a prompt on screen; done or idle, the
	// turn ended.
	Status string
	// LastReply is the chat's last words ("" is null).
	LastReply string
	// Question is an AskUserQuestion it is waiting on, as text ("" is null).
	Question string
	// Prompt is the choice on screen, when it waits on one.
	Prompt *pendingPrompt
	// IdleMinutes is set when nothing happened this long after it stopped:
	// a check-in, not a fresh stop.
	IdleMinutes *float64
	// TransportError: it stopped on a network error that was retried this
	// many times, and still failed.
	TransportError *TransportFailure
	// FailoverSignal is set when the chat stopped because of a usage limit,
	// logout/auth failure, account ban/suspension, or billing exhaustion.
	FailoverSignal *FailoverSignal
	// FailoverCandidates are viable alternate (agent, account) targets right now.
	FailoverCandidates []FailoverCandidate
	// FailoverSkipped are excluded targets (e.g. exhausted quota, already failed).
	FailoverSkipped []FailoverCandidate
	// AutoFailoverError notes why automatic server-side handoff did not run or failed.
	AutoFailoverError string
}

// TransportFailure is a stop's transportError.
type TransportFailure struct {
	Error   string
	Retries int
}

// tmplField is `${w.k}`: "undefined" when w has no k.
func tmplField(w *jsonx.Object, k string) string {
	v, ok := w.Get(k)
	if !ok {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// StopBrief is stopBrief: what the personal agent is asked each time a
// watched chat stops, or sits idle after a stop.
func StopBrief(stop TaskStop) string {
	w := stop.Watch
	pane := tmplField(w, "paneId")
	waits := stop.Status == "blocked" || stop.Question != "" || stop.Prompt != nil
	idle := stop.IdleMinutes != nil
	head := "[A herdr chat you handed a coding task to has stopped. Decide what it needs; nobody but you has looked at it yet.]"
	if idle {
		head = "[A herdr chat you are following for the user has sat still for " + jsonx.ToString(*stop.IdleMinutes) + " minutes since it last stopped. Check on it: nobody else is moving it on.]"
	}
	waiting := ""
	if waits {
		waiting = " (waiting on an answer)"
	}
	nudges := ""
	if w.Has("maxNudges") {
		n, ok := w.Get("nudges")
		if !ok || n == nil {
			n = 0.0
		}
		nudges = "; check-ons " + jsonx.ToString(n) + " of " + tmplField(w, "maxNudges")
	}
	task := ""
	if !nullish(w, "task") {
		task = jsonx.ToString(w.Val("task"))
	}
	lines := []string{
		head,
		"",
		"Chat: " + pane + " [" + tmplField(w, "agent") + "] in \"" + tmplField(w, "workspace") + "\". Status now: " + stop.Status + waiting + ". Stops so far: " + tmplField(w, "stops") + " of " + jsonx.FormatNumber(MaxStops) + nudges + ".",
		"",
		"The task it was given:",
		task,
	}
	if stop.LastReply != "" {
		lines = append(lines, "", "Its last reply:", clipUTF16(stop.LastReply, 6_000))
	}
	if e := stop.TransportError; e != nil {
		delays := make([]string, len(transportRetryDelaysMS))
		for i, ms := range transportRetryDelaysMS {
			delays[i] = jsonx.FormatNumber(ms/1_000) + "s"
		}
		lines = append(lines, "", "It stopped on a network error, and was already sent \"继续\" "+jsonx.FormatNumber(float64(e.Retries))+" times, a little longer apart each time ("+strings.Join(delays, ", ")+"); it failed every time. Do not send it \"继续\" again. Tell the user (4): the chat "+pane+" keeps losing its connection, with the last error: "+e.Error)
	}
	if stop.Question != "" {
		lines = append(lines, "", "It asked (AskUserQuestion, still unanswered):", stop.Question)
	}
	if stop.Prompt != nil {
		lines = append(lines, "", "On its screen, waiting for a choice:", promptText(stop.Prompt))
	}
	if hist, ok := w.Val("handoffHistory").([]any); ok && len(hist) > 0 {
		var steps []string
		for _, raw := range hist {
			if h, ok := raw.(*jsonx.Object); ok {
				fromA, _ := h.Val("fromAgent").(string)
				toA, _ := h.Val("toAgent").(string)
				why, _ := h.Val("reason").(string)
				steps = append(steps, fmt.Sprintf("%s -> %s (%s)", fromA, toA, why))
			}
		}
		if len(steps) > 0 {
			lines = append(lines, "", "Automatic handoff history on this task: "+strings.Join(steps, "; ")+". The chat card posted with any user-facing reply now opens "+pane+".")
		}
	}
	if sig := stop.FailoverSignal; sig != nil {
		kindDesc := "hit a usage limit"
		switch sig.Kind {
		case AccountErrorLoggedOut:
			kindDesc = "was logged out / failed authentication"
		case AccountErrorBanned:
			kindDesc = "was blocked / suspended / banned"
		case AccountErrorBilling:
			kindDesc = "ran out of billing credits"
		}
		detail := "This coding agent " + kindDesc
		if sig.UsageLimit != nil && sig.UsageLimit.ResetText != "" {
			detail += " (resets " + sig.UsageLimit.ResetText + ")"
		}
		if sig.Message != "" {
			detail += ": " + clipUTF16(sig.Message, 280)
		}
		lines = append(lines, "", detail)
		if stop.AutoFailoverError != "" {
			lines = append(lines, "Automatic handoff could not complete: "+stop.AutoFailoverError)
		}
		if len(stop.FailoverCandidates) > 0 {
			var opts []string
			for i, c := range stop.FailoverCandidates {
				if i >= 5 {
					break
				}
				opts = append(opts, "  - "+formatCandidateLabel(c)+": `"+formatCandidateCmd(pane, c)+"`")
			}
			lines = append(lines, "Available backup coding agents/accounts on this computer (ranked):", strings.Join(opts, "\n"))
		} else {
			none := "No other healthy coding agent or account is currently available to hand off to."
			if len(stop.FailoverSkipped) > 0 {
				var why []string
				for i, c := range stop.FailoverSkipped {
					if i >= 5 {
						break
					}
					why = append(why, formatCandidateLabel(c)+" ("+c.ExcludedReason+")")
				}
				none += " Checked: " + strings.Join(why, "; ") + "."
			}
			lines = append(lines, none)
		}
	}
	lines = append(lines,
		"",
		DoneMeans,
		"",
		"Decide which of these it is, and act:",
		"1. It finished the whole task, by that measure (or gave up for good and nothing can move it on). Run `alma herdr follow --pane "+pane+" --stop`, then reply with what came of it, for the user, in 1–3 short lines in their language: the outcome (merged, released as vX, checked), not a report about the chat. That reply is texted to them.",
		"2. It stopped short of that: it reports its part done but the rest is not (committed but not merged, a PR open, merged but not released, released but not checked), or it stopped mid-way. Do NOT tell the user it is done. Send it the next step: `alma herdr send --pane "+pane+" \"<the next step, e.g. merge the PR, then release and check the release worked>\"`. Then reply exactly \"(no output)\": you will hear from this chat again when it next stops.",
		"3. It stopped to ask something or wait for a go-ahead (\"should I…?\", \"which one?\", a permission prompt, a plan to approve). Answer it yourself, the way the user would, from the task, the conversation and sensible defaults: pick the option that keeps the task moving toward done. Answer a choice on screen with `alma herdr answer --pane "+pane+" --option <n>` (add `--text \"<words>\"` for a \"Type something\" row); answer a question in its reply with `alma herdr send --pane "+pane+" \"<answer>\"`. Then reply exactly \"(no output)\".",
		"4. It asks something only the user can decide: their taste or a real choice between outcomes, credentials or accounts, money, anything destructive or hard to undo (deleting data, force-pushing), or the task is ambiguous enough that guessing would waste the work. Merging, releasing and checking a release are not such questions when the user counts them as part of done. Then reply with the question to the user, short, in their language, with the options if there are any. That reply is texted to them.",
	)
	if stop.FailoverSignal != nil {
		if len(stop.FailoverCandidates) > 0 {
			lines = append(lines,
				"5. The current coding agent cannot continue (quota exhausted, logged out, banned, or billing depleted) and a backup agent/account is listed above. Hand off immediately so the task finishes instead of stalling: run `"+formatCandidateCmd(pane, stop.FailoverCandidates[0])+"` (or another listed backup). That transfers the watch to the new chat automatically. Then reply exactly \"(no output)\" — do not bother the user while the backup finishes the work.",
			)
		} else {
			lines = append(lines,
				"5. Because this coding agent is blocked on quota/login/account and NO backup coding agent or account is available right now, tell the user (4) in 1–2 short lines in their language what failed and that no backup coding agent is available, so they can log in, switch accounts, or top up.",
			)
		}
	}
	lines = append(lines,
		"",
		"A reply you text the user (1 or 4) is posted with this chat's card under it, which opens "+pane+": name the chat in words (what it worked on, its workspace), not by its pane id.",
		"",
		"Check before you act: `alma herdr chats` shows its status now; if it is already working again, someone moved it on, so reply \"(no output)\".",
	)
	if idle {
		lines = append(lines, "It has been idle a while: if you already asked the user about it and they have not answered (see the conversation), reply \"(no output)\"; if it finished and you already told the user, run the --stop command and reply \"(no output)\". Otherwise move it on (2 or 3), or ask the user (4).")
	}
	if numOf(w, "stops") >= MaxStops-1 {
		lines = append(lines, "", "This chat has stopped many times; unless the next step is obvious, ask the user (4) instead.")
	}
	return strings.Join(lines, "\n")
}
