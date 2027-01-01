package personal

// The turn side of personalAgent.ts: the gate every background tool call
// passes, approvals, the notice queue, dispatch, progress, inbound triage,
// thread events and the cron observer. Every state.json write is here or in
// agent.go; Node only reads a snapshot (StateChanged) and asks.
//
// Lock rule: a.mu is never held across StartTurn, SmallText, whenIdle or
// Cron (round trips that wait on a whole turn, a model or another service).
// Quick host ops (thread lookups, posting a notice) run under it, as the
// synchronous host calls ran inside one JS task.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
)

const (
	inboundPerHour   = 30
	progressEvery    = 15 * time.Second
	milestonesPerRun = 3
	milestoneGap     = 3 * time.Minute
	sideReplyTimeout = 20 * time.Second
	staleAfter       = 6 * time.Hour
	staleSweepEvery  = 30 * time.Minute
	flushRetry       = 4 * time.Second
	flushRetryMax    = time.Minute
	followUpQuiet    = 5 * time.Minute
)

var (
	selfApprovalRE = lazyre.New(`\balma\s+personal\s+(approve|deny|settings|main)\b|/api/personal/(approvals|settings|main)\b`)
	cjkRE          = lazyre.New(`[\x{3040}-\x{30ff}\x{3400}-\x{9fff}\x{ac00}-\x{d7af}]`)
	skippedRE      = lazyre.New(`^\[Skipped\]\s*`)
	deliveryRE     = lazyre.New(`^\[Delivery (Success|Skipped)\]`)
)

// replyingSources are turn sources that answer the user (no source: they typed it).
var replyingSources = map[string]bool{"steering-followup": true, FollowupSource: true}

var sourceNames = map[string]string{
	"sms": "SMS", "imessage": "iMessage", "whatsapp": "WhatsApp",
	"email": "Email", "telegram": "Telegram", "notification": "Notification",
}

// fifoSet is a Set capped at 500 that drops its oldest entry.
type fifoSet struct {
	m     map[string]bool
	order []string
}

func (f *fifoSet) has(k string) bool { return f.m[k] }
func (f *fifoSet) add(k string) {
	if f.m == nil {
		f.m = map[string]bool{}
	}
	if f.m[k] {
		return
	}
	f.m[k] = true
	f.order = append(f.order, k)
	if len(f.order) > 500 {
		delete(f.m, f.order[0])
		f.order = f.order[1:]
	}
}

type turnState struct {
	inboundTimes     []time.Time
	progressAt       map[string]time.Time
	progressTimers   map[string]*time.Timer
	lastDispatchAt   time.Time
	ackTried         fifoSet
	ackDone          fifoSet
	flushTimer       *time.Timer
	flushFails       int // PostNotice calls in a row the host did not answer
	budgetDayNoticed string
	sweeping         bool
	attached         bool
	cronAttached     bool
	checkInMu        sync.Mutex
}

func newTurnState() turnState {
	return turnState{progressAt: map[string]time.Time{}, progressTimers: map[string]*time.Timer{}}
}

func shortID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func sv(o *jsonx.Object, k string) string {
	if o == nil {
		return ""
	}
	s, _ := o.Val(k).(string)
	return s
}

func nv(o *jsonx.Object, k string) float64 {
	f, _ := o.Val(k).(float64)
	return f
}

func sp(s string) *string { return &s }

func sliceUTF16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

func capitalize(s string) string {
	if k, ok := sourceNames[strings.ToLower(s)]; ok {
		return k
	}
	if s == "" {
		return s
	}
	u := utf16.Encode([]rune(s))
	first := strings.ToUpper(string(utf16.Decode(u[:1])))
	return first + string(utf16.Decode(u[1:]))
}

// reportInChatMax: a report posted to the main conversation, whole short of a runaway reply.
const reportInChatMax = 200_000

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == nil {
			continue // undefined
		}
		if o, ok := kv[i+1].(*jsonx.Object); ok && o == nil {
			continue
		}
		if s, ok := kv[i+1].(string); ok && s == "" && strings.HasSuffix(kv[i].(string), "?") {
			continue
		}
		o.Set(strings.TrimSuffix(kv[i].(string), "?"), kv[i+1])
	}
	return o
}

// herdrMeta adds the notice fields naming the herdr chat a run follows up on.
func herdrMeta(meta *jsonx.Object, ref any) *jsonx.Object {
	r, ok := jsonx.AsObject(ref)
	if !ok || !jsonx.Truthy(r.Val("paneId")) {
		return meta
	}
	meta.Set("herdrPaneId", r.Val("paneId"))
	if jsonx.Truthy(r.Val("workspaceId")) {
		meta.Set("herdrWorkspaceId", r.Val("workspaceId"))
	}
	return meta
}

// ── lifecycle ──────────────────────────────────────────────────────────

type recoveryChecker interface {
	IsRecovering(ctx context.Context, threadID string) bool
}

func (a *Agent) isRecovering(ctx context.Context, threadID string) bool {
	if threadID == "" {
		return false
	}
	rc, ok := a.host.(recoveryChecker)
	return ok && rc.IsRecovering(ctx, threadID)
}

func (a *Agent) failSystemRunLocked(ctx context.Context, r *jsonx.Object, errText string) bool {
	if r.Val("status") != "running" {
		return false
	}
	r.Set("status", "failed")
	r.Set("error", errText)
	r.Set("completedAt", a.iso())
	r.Set("resumed", false)
	if cb := a.OnRunFinished; cb != nil {
		snap := r.Clone()
		go cb(context.WithoutCancel(ctx), snap)
	}
	return true
}

// FailUnrecoveredRun ends a startup-recovery-claimed run when recovery could not start a turn.
func (a *Agent) FailUnrecoveredRun(ctx context.Context, threadID string) bool {
	if threadID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host != nil && a.host.IsGenerating(ctx, threadID) {
		return false
	}
	changed := false
	for _, r := range a.st.runs {
		if sv(r, "threadId") != threadID {
			continue
		}
		if a.failSystemRunLocked(ctx, r, "Interrupted (Alma quit while it ran)") {
			changed = true
		}
	}
	if changed {
		a.save()
		a.changedLocked()
	}
	return changed
}

// Attach is attach(host): runs mid-flight when the app quit are failed,
// queued notices retried, and the stale-run sweep started.
func (a *Agent) Attach(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turns.attached {
		return
	}
	a.turns.attached = true
	changed := false
	for _, r := range a.st.runs {
		// Whatever its age, a run no turn carries any more ends now, so the
		// phones' "N running in the background" counts no ghosts after a
		// restart (Discord: SongRenShuo).
		if r.Val("status") != "running" {
			continue
		}
		if th := sv(r, "threadId"); th != "" && (a.host.IsGenerating(ctx, th) || a.isRecovering(ctx, th)) {
			continue
		}
		if a.failSystemRunLocked(ctx, r, "Interrupted (Alma quit while it ran)") {
			changed = true
		}
	}
	if changed {
		a.save()
	}
	if len(a.st.queue) > 0 {
		a.scheduleFlushLocked()
	}
	if !a.turns.sweeping {
		a.turns.sweeping = true
		var tick func()
		tick = func() {
			a.failStaleRuns(context.Background())
			time.AfterFunc(staleSweepEvery, tick)
		}
		time.AfterFunc(staleSweepEvery, tick)
	}
}

func (a *Agent) staleLocked(r *jsonx.Object) bool {
	t, err := parseISO(sv(r, "startedAt"))
	return err == nil && a.now().Sub(t) > staleAfter
}

func (a *Agent) failStaleRuns(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	for _, r := range a.st.runs {
		if r.Val("status") != "running" {
			continue
		}
		if th := sv(r, "threadId"); th != "" && (a.host.IsGenerating(ctx, th) || a.isRecovering(ctx, th)) {
			continue
		}
		if a.staleLocked(r) {
			if a.failSystemRunLocked(ctx, r, "Timed out") {
				changed = true
			}
		}
	}
	if changed {
		a.save()
		a.changedLocked()
	}
}

// NotifyChanged is notifyChanged(): clients refetch.
func (a *Agent) NotifyChanged() { a.changed() }

// ── what a turn is told ────────────────────────────────────────────────

// ContextFor is contextFor; ok false is null.
func (a *Agent) ContextFor(ctx context.Context, threadID, source string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return "", false
	}
	s := a.settingsLocked()
	if s.ThreadID != "" && threadID == s.ThreadID && !IsBackgroundSource(source) {
		var pending []PendingLine
		for _, ap := range a.pendingLocked() {
			pending = append(pending, PendingLine{ID: sv(ap, "id"), Action: sv(ap, "action"), RunTitle: a.runTitleLocked(sv(ap, "runId"))})
		}
		return MainThreadContextText(pending, a.host.HerdrAvailable(ctx)), true
	}
	if a.isBackgroundTurnLocked(ctx, threadID, source) {
		return BackgroundRulesText(s), true
	}
	return "", false
}

func (a *Agent) runTitleLocked(runID string) string {
	if runID != "" {
		if r := a.getRunLocked(runID); r != nil {
			if t := sv(r, "title"); t != "" {
				return t
			}
		}
	}
	return "A background run"
}

func (a *Agent) isBackgroundTurnLocked(ctx context.Context, threadID, source string) bool {
	if IsBackgroundSource(source) {
		return true
	}
	if threadID == "" || source != "background-resume" {
		return false
	}
	return a.isBackgroundThreadLocked(ctx, threadID)
}

func (a *Agent) isBackgroundThreadLocked(ctx context.Context, threadID string) bool {
	m := a.host.ThreadMetadata(ctx, threadID)
	return m != nil && (jsonx.Truthy(m.Val("isCron")) || jsonx.Truthy(m.Val("personalRun")))
}

// ── the gate ───────────────────────────────────────────────────────────

// Gate is gate(): a message for the model when the call must not run, "" when it may.
func (a *Agent) Gate(ctx context.Context, toolName string, input any, threadID, source string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil || threadID == "" {
		return ""
	}
	if c := a.codingGateLocked(ctx, toolName, input, threadID); c != "" {
		return c
	}
	if !a.isBackgroundTurnLocked(ctx, threadID, source) {
		return ""
	}
	a.noteStepLocked(threadID, toolName, input)
	s := a.settingsLocked()
	if OverBudget(a.spentTodayLocked(), s.DailyBudgetUsd) {
		return "[Blocked: daily budget] Background runs have used today's $" + budgetText(s.DailyBudgetUsd) + " budget. Stop now and end your reply with a short summary of where you got to."
	}
	if toolName == "Bash" {
		cmd, _ := StringField(input, "command")
		if selfApprovalRE.MatchString(cmd) {
			return "[Blocked] Background runs cannot approve requests or change the personal agent's rules; only the user can."
		}
	}
	cats := ClassifyToolCall(toolName, input)
	if len(cats) == 0 {
		return ""
	}
	mode, category := Decide(cats, s.Permissions)
	if mode == "allow" || category == "" {
		return ""
	}
	label := labelOf(category)
	if mode == "never" {
		return "[Blocked by the user's rules] Background runs may not " + label + ". Do not look for another way to do it; finish and say what you would have done."
	}
	if a.consumeGrantLocked(threadID, category) {
		return ""
	}
	ap := a.requestApprovalLocked(ctx, threadID, category, DescribeToolCall(toolName, input), SummarizeToolCall(toolName, input))
	return "[Held for the user's approval] This step would " + label + ". Request " + sv(ap, "id") + " was sent to the user. Stop here: end your reply with one line saying what you were about to do. If they approve, this run resumes and you may do it then."
}

func (a *Agent) codingGateLocked(ctx context.Context, toolName string, input any, threadID string) string {
	if toolName != "Bash" || !a.host.HerdrAvailable(ctx) {
		return ""
	}
	s := a.settingsLocked()
	personal := s.ThreadID != "" && threadID == s.ThreadID
	if !personal {
		m := a.host.ThreadMetadata(ctx, threadID)
		personal = m != nil && jsonx.Truthy(m.Val("personalRun"))
	}
	if !personal {
		return ""
	}
	cmd, _ := StringField(input, "command")
	if strings.Contains(cmd, DirectCodingMarker) {
		return ""
	}
	if kind := CodingCommandKind(cmd); kind != "" {
		return CodingWorkBlockText(cmd, kind)
	}
	return ""
}

func (a *Agent) consumeGrantLocked(threadID, category string) bool {
	now := float64(a.now().UnixMilli())
	kept := a.st.grants[:0]
	for _, g := range a.st.grants {
		if nv(g, "expiresAt") > now {
			kept = append(kept, g)
		}
	}
	a.st.grants = kept
	for i, g := range a.st.grants {
		if g.Val("threadId") == threadID && g.Val("category") == category {
			a.st.grants = append(a.st.grants[:i:i], a.st.grants[i+1:]...)
			a.save()
			return true
		}
	}
	return false
}

func (a *Agent) requestApprovalLocked(ctx context.Context, threadID, category, action, summary string) *jsonx.Object {
	run := a.runForThreadLocked(threadID)
	for _, p := range a.pendingLocked() {
		if p.Val("threadId") == threadID && p.Val("category") == category && p.Val("action") == action {
			return p
		}
	}
	var runID any
	if run != nil {
		runID = run.Val("id")
	}
	ap := obj("id", shortID(), "runId", runID, "threadId", threadID, "category", category, "action", action,
		"summary", summary, "status", "pending", "createdAt", a.iso())
	a.st.approvals = append(a.st.approvals, ap)
	if run != nil && run.Val("status") == "running" {
		run.Set("status", "waiting")
	}
	a.save()
	if run != nil {
		a.updateProgressLocked(run, true)
	}
	title := ""
	if run != nil {
		title = jsonx.ToString(run.Val("title"))
	} else if m := a.host.ThreadMetadata(ctx, threadID); m != nil && m.Val("title") != nil {
		title = jsonx.ToString(m.Val("title"))
	} else {
		title = "A background run"
	}
	label := labelOf(category)
	id := sv(ap, "id")
	text := strings.Join([]string{
		"**Needs your OK:** " + title + " wants to " + label + ".",
		"",
		EscapeMarkdown(summary),
		"",
		"Approve or decline here, or just tell me. (request " + id + ") @[Open the run](alma://thread/" + threadID + ")",
	}, "\n")
	var replyTo any
	if run != nil {
		replyTo = run.Val("replyTo")
	}
	a.notifyLocked(ctx, text,
		obj("type", "approval", "approvalId", id, "runId", runID, "threadId", threadID, "category", category, "status", "pending", "title", title, "action", action),
		obj("title", "Needs your OK", "body", title+" wants to "+label), "approval:"+id, replyTo)
	a.changedLocked()
	return ap
}

// ── notices ────────────────────────────────────────────────────────────

// notifyLocked posts into the main conversation now, or once its turn ends.
func (a *Agent) notifyLocked(ctx context.Context, text string, meta, push *jsonx.Object, onPosted string, replyTo any) {
	a.notifyToLocked(ctx, "", text, meta, push, onPosted, replyTo)
}

// notifyToLocked is notifyLocked into another conversation (to), the one a
// run reports to; "" or the main thread is the main conversation. A notice
// that cannot be written there goes to the main conversation instead.
func (a *Agent) notifyToLocked(ctx context.Context, to, text string, meta, push *jsonx.Object, onPosted string, replyTo any) {
	main := a.mainThreadIDLocked(ctx)
	if to == "" && main == "" {
		return
	}
	if to != "" && to == main {
		to = ""
	}
	n := jsonx.NewObject()
	n.Set("noticeId", noticeKey())
	n.Set("text", text)
	n.Set("meta", meta)
	if to != "" {
		n.Set("threadId", to)
	}
	if push != nil {
		n.Set("push", push)
	}
	if onPosted != "" {
		n.Set("onPosted", onPosted)
	}
	if q, ok := jsonx.AsObject(replyTo); ok && ((main != "" && q.Val("threadId") == main) || (to != "" && q.Val("threadId") == to)) {
		n.Set("replyTo", q)
	}
	a.st.queue = append(a.st.queue, n)
	a.save()
	a.flushLocked(ctx)
	if len(a.st.queue) > 0 {
		target := to
		if target == "" {
			target = main
		}
		log.Printf("[Personal] notice for thread %s queued (%d pending); will retry", target, len(a.st.queue))
	}
}

func (a *Agent) flushLocked(ctx context.Context) {
	if a.host == nil {
		return
	}
	main := a.mainThreadIDLocked(ctx)
	failed := false
	for len(a.st.queue) > 0 {
		n := a.st.queue[0]
		to := sv(n, "threadId")
		if to == "" {
			to = main
		}
		if to == "" {
			return
		}
		var replyTo any
		if q, ok := jsonx.AsObject(n.Val("replyTo")); ok && q.Val("threadId") == to {
			replyTo = q
		}
		meta, _ := jsonx.AsObject(n.Val("meta"))
		if meta == nil {
			meta = jsonx.NewObject()
		}
		// The key goes with every retry of this notice: a call that timed
		// out may still have been posted, and Node answers that message
		// again rather than post a copy (Discord: 顺子, 28 identical
		// reports). A notice queued before keys existed gets one now.
		key := sv(n, "noticeId")
		if key == "" {
			key = noticeKey()
			n.Set("noticeId", key)
			a.save()
		}
		id, err := a.host.PostNotice(ctx, to, jsonx.ToString(n.Val("text")), key, meta, replyTo)
		if id == "" && err != nil && to != main && main != "" {
			// The conversation it reports to is gone or refused it: the
			// main conversation still gets it, and the queue moves on.
			log.Printf("[Personal] notice for thread %s failed (%v); posting it to the main thread", to, err)
			n.Delete("threadId")
			a.save()
			continue
		}
		if id == "" {
			if err != nil {
				log.Printf("[Personal] flush notice to main thread %s failed (%d pending): %v", main, len(a.st.queue), err)
			}
			failed = err != nil
			break
		}
		a.st.queue = a.st.queue[1:]
		on := sv(n, "onPosted")
		if strings.HasPrefix(on, "run:") {
			if r := a.getRunLocked(on[4:]); r != nil {
				r.Set("reportMessageId", id)
				r.Set("reportStatus", "delivered")
				r.Delete("reportSkipReason")
			}
		} else if strings.HasPrefix(on, "approval:") {
			for _, x := range a.st.approvals {
				if x.Val("id") == on[9:] {
					x.Set("messageId", id)
					break
				}
			}
		}
		hidden := strings.HasPrefix(on, "run:") && a.hideReportIfRepeatLocked(ctx, to, id, meta)
		if p, ok := jsonx.AsObject(n.Val("push")); ok && !hidden {
			a.host.PushPhone(ctx, to, sv(p, "title"), sv(p, "body"))
		}
	}
	a.save()
	if failed {
		a.turns.flushFails++
	} else {
		a.turns.flushFails = 0
	}
	if len(a.st.queue) > 0 {
		a.scheduleFlushLocked()
	}
}

// hideReportIfRepeatLocked marks a dispatch run's report notice as a repeat
// (metadata.personalDuplicateOf) when the conversation it landed in already
// gave a near-identical visible reply within the duplicate window, so the
// clients render it once and nobody is pushed it twice (yetone/alma#9). The
// row stays in the thread. Reports of other kinds are left as they are.
func (a *Agent) hideReportIfRepeatLocked(ctx context.Context, threadID, id string, meta *jsonx.Object) bool {
	if meta == nil || meta.Val("kind") != "dispatch" || meta.Val("type") != "message" || meta.Val("status") == "progress" {
		return false
	}
	h, ok := a.host.(interface {
		ReportRepeatOf(ctx context.Context, threadID, messageID string) string
	})
	if !ok {
		return false
	}
	of := h.ReportRepeatOf(ctx, threadID, id)
	if of == "" || of == id {
		return false
	}
	a.host.HideRepeat(ctx, id, of)
	log.Printf("[Personal] dispatch report %s repeats reply %s; hidden", id, of)
	return true
}

// noticeKey is a queued notice's idempotency key.
func noticeKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// flushDelay is the wait before the next flush: flushRetry while the
// thread is only mid-turn, doubling up to flushRetryMax while the host
// does not answer at all (a stalled Node is not hammered every 4s).
func flushDelay(fails int) time.Duration {
	d := flushRetry
	for i := 0; i < fails && d < flushRetryMax; i++ {
		d *= 2
	}
	return min(d, flushRetryMax)
}

func (a *Agent) scheduleFlushLocked() {
	if a.turns.flushTimer != nil {
		return
	}
	a.turns.flushTimer = time.AfterFunc(flushDelay(a.turns.flushFails), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.turns.flushTimer = nil
		a.flushLocked(context.Background())
	})
}

// finishRunLocked is finishRun. full, when given, is what the main
// conversation is told in place of the stored summary: a report goes in
// whole, so the client cuts a long one where it draws it and its Open full
// text has the rest (Discord: Taichi94).
func (a *Agent) finishRunLocked(ctx context.Context, run *jsonx.Object, status string, summary, errText *string, report bool, full ...string) {
	run.Set("status", status)
	run.Set("completedAt", a.iso())
	setOrDelete(run, "summary", summary)
	setOrDelete(run, "error", errText)
	run.Set("resumed", false)
	a.save()
	a.updateProgressLocked(run, true)
	a.changedLocked()
	rid := run.Val("id")
	kept := make([]*jsonx.Object, 0, len(a.st.queue))
	for _, n := range a.st.queue {
		m, _ := jsonx.AsObject(n.Val("meta"))
		if m != nil && m.Val("runId") == rid && m.Val("status") == "progress" {
			continue
		}
		kept = append(kept, n)
	}
	a.st.queue = kept
	sum := ""
	if summary != nil {
		sum = *summary
	}
	// A routine run via the agent, or a herdr follow-up watching work the
	// main conversation handed off, always reports back whatever Report
	// results says (Discord: Aice, 南京最清纯).
	alwaysReport := jsonx.Truthy(run.Val("viaAgent")) || jsonx.Truthy(run.Val("herdr"))
	skipReport := func(reason string, logSkip bool) {
		run.Set("reportStatus", "skipped")
		run.Set("reportSkipReason", reason)
		a.save()
		if logSkip {
			log.Printf("[Personal] run %s (%s): skipped report to main thread (%s)", rid, run.Val("kind"), reason)
		}
	}
	if cb := a.OnRunFinished; cb != nil {
		snap := run.Clone()
		go cb(context.WithoutCancel(ctx), snap)
	}
	// Goal task runs bound to a Bot Room post their attributed summary via
	// bots.Orchestrator.OnBackgroundRunFinished instead of the main chat.
	if sv(run, "roomThreadId") != "" && sv(run, "goalTaskId") != "" {
		skipReport("room_goal_task", false)
		return
	}
	if !report {
		reason := "suppressed"
		if status != "failed" && IsQuietRunReply(sum) {
			reason = "quiet"
		}
		skipReport(reason, false)
		return
	}
	if !a.settingsLocked().ReportResults && !alwaysReport {
		skipReport("report_results_off", true)
		return
	}
	reportTo := sv(run, "reportThreadId")
	if reportTo == "" && a.mainThreadIDLocked(ctx) == "" {
		skipReport("no_main_thread", true)
		return
	}
	if status != "failed" && IsQuietRunReply(sum) {
		skipReport("quiet", false)
		return
	}
	run.Set("reportStatus", "queued")
	run.Delete("reportSkipReason")
	title := jsonx.ToString(run.Val("title"))
	said := sum
	if len(full) > 0 && full[0] != "" {
		said = full[0]
	}
	if status == "failed" {
		zh := a.speaksCJKLocked(ctx, title)
		e := ""
		if errText != nil {
			e = *errText
		}
		if zh {
			if errText == nil {
				e = "不知道哪里出了错"
			}
			said = "「" + title + "」没弄成：" + Clip(e, 300)
		} else {
			if errText == nil {
				e = "something went wrong"
			}
			said = "I couldn't finish “" + title + "”: " + Clip(e, 300)
		}
	}
	meta := herdrMeta(obj("type", "message", "runId", rid, "kind", run.Val("kind"), "jobId?", jsonx.ToString(run.Val("jobId")), "botId?", sv(run, "botId"), "status", status, "title", run.Val("title"), "threadId", run.Val("threadId")), run.Val("herdr"))
	pushTitle := sv(run, "botName")
	if pushTitle == "" {
		pushTitle = "Alma"
	}
	// A bot ask or bot herdr follow-up reports back to its own conversation
	// (reportThreadId), not into the main conversation (Discord: jujuxia).
	a.notifyToLocked(ctx, reportTo, said, meta, obj("title", pushTitle, "body", Clip(said, 140)), "run:"+jsonx.ToString(rid), run.Val("replyTo"))
}

// speaksCJKLocked: Settings → General → Language when it names one, else
// the user's latest words, else the hint. An English app whose main chat
// once held a Chinese word, or a task named in Chinese, got "「…」没弄成"
// (Discord: humorce).
func (a *Agent) speaksCJKLocked(ctx context.Context, hint string) bool {
	if h, ok := a.host.(interface{ UILanguage(context.Context) string }); ok {
		if zh, set := uiLanguageIsChinese(h.UILanguage(ctx)); set {
			return zh
		}
	}
	latest := ""
	if main := a.mainThreadIDLocked(ctx); main != "" {
		latest = a.host.RecentUserText(ctx, main)
	}
	if latest == "" {
		latest = hint
	}
	return cjkRE.MatchString(latest)
}

func (a *Agent) budgetNoticeOnceLocked(ctx context.Context) {
	day := LocalDay(a.now())
	if a.turns.budgetDayNoticed == day {
		return
	}
	a.turns.budgetDayNoticed = day
	usd := "$" + budgetText(a.settingsLocked().DailyBudgetUsd)
	said := "Today's " + usd + " background budget is used up, so routines and side jobs are paused until tomorrow. Raise it in Rules if they should keep going."
	if a.speaksCJKLocked(ctx, "") {
		said = "今天 " + usd + " 的后台预算用完了，定时任务和另外在弄的活先停到明天。要继续的话去 Rules 里调高一点。"
	}
	a.notifyLocked(ctx, said, obj("type", "report", "status", "skipped", "title", "Budget"), obj("title", "Alma", "body", Clip(said, 140)), "", nil)
}

func (a *Agent) newRunLocked(fields *jsonx.Object) *jsonx.Object {
	run := obj("id", shortID(), "status", "running", "startedAt", a.iso(), "costUsd", 0.0)
	for _, k := range fields.Keys() {
		run.Set(k, fields.Val(k))
	}
	a.st.runs = append(a.st.runs, run)
	if len(a.st.runs) > maxRuns {
		a.st.runs = a.st.runs[len(a.st.runs)-maxRuns:]
	}
	a.save()
	a.changedLocked()
	return run
}

// ── progress ───────────────────────────────────────────────────────────

func (a *Agent) noteStepLocked(threadID, toolName string, input any) {
	run := a.runForThreadLocked(threadID)
	if run == nil || run.Val("status") != "running" {
		return
	}
	run.Set("steps", nv(run, "steps")+1)
	run.Set("lastStep", Clip(collapseJSSpace(DescribeToolCall(toolName, input)), 120))
	a.updateProgressLocked(run, false)
}

// updateProgressLocked: steps are saved now (a milestone) or at most every 15 s.
func (a *Agent) updateProgressLocked(run *jsonx.Object, now bool) {
	if run.Val("kind") != "dispatch" {
		return
	}
	id := jsonx.ToString(run.Val("id"))
	due := a.turns.progressAt[id].Add(progressEvery)
	if !now && a.now().Before(due) {
		if _, ok := a.turns.progressTimers[id]; !ok {
			a.turns.progressTimers[id] = time.AfterFunc(due.Sub(a.now()), func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				delete(a.turns.progressTimers, id)
				a.updateProgressLocked(run, true)
			})
		}
		return
	}
	if t, ok := a.turns.progressTimers[id]; ok {
		t.Stop()
		delete(a.turns.progressTimers, id)
	}
	a.turns.progressAt[id] = a.now()
	a.save()
}

// ReportProgress is reportProgress: a milestone the run reported itself.
func (a *Agent) ReportProgress(ctx context.Context, threadID, text string) (*jsonx.Object, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	run := a.runForThreadLocked(threadID)
	if run == nil || (run.Val("status") != "running" && run.Val("status") != "waiting") {
		return nil, perr(404, "This thread is not a running background run")
	}
	line := Clip(jsonx.TrimJS(collapseJSSpace(text)), 200)
	if line == "" {
		return nil, perr(400, "text is required")
	}
	run.Set("milestone", line)
	run.Set("milestoneAt", a.iso())
	a.save()
	a.updateProgressLocked(run, true)
	a.tellMilestoneLocked(ctx, run, line)
	a.changedLocked()
	return run.Clone(), nil
}

func (a *Agent) tellMilestoneLocked(ctx context.Context, run *jsonx.Object, line string) {
	if run.Val("kind") != "dispatch" || !a.settingsLocked().ReportResults || a.mainThreadIDLocked(ctx) == "" {
		return
	}
	nowMs := float64(a.now().UnixMilli())
	if nv(run, "told") >= milestonesPerRun || nowMs-nv(run, "toldAt") < float64(milestoneGap.Milliseconds()) {
		return
	}
	run.Set("told", nv(run, "told")+1)
	run.Set("toldAt", nowMs)
	meta := herdrMeta(obj("type", "message", "status", "progress", "runId", run.Val("id"), "kind", run.Val("kind"), "threadId", run.Val("threadId")), run.Val("herdr"))
	a.notifyToLocked(ctx, sv(run, "reportThreadId"), line, meta, nil, "", run.Val("replyTo"))
}

// ── dispatch ───────────────────────────────────────────────────────────

// DispatchInput is dispatch()'s input. ReplyTo nil: worked out here.
type DispatchInput struct {
	Title, Task, Model, ReasoningEffort, SourceThreadID, SourceMessageID string
	Busy, FollowUp                                                       bool
	ReplyTo                                                              any
	Herdr                                                                *jsonx.Object
	// ProjectID is the Alma project the run's thread goes in; the default one when empty.
	ProjectID string
	// Origin, when set, is what started the run instead of the user (a
	// webhook): the run's source, no quote of the main conversation, and
	// Note in place of "Dispatched from the user's main conversation."
	Origin, Note string
	// Multi-bot metadata (optional): binds this background run to a specific
	// bot profile and optionally to a Bot Room Goal Blackboard task.
	BotID, BotName, RoomThreadID, GoalTaskID, ReportThreadID string
}

// Dispatch is dispatch(): a new work thread for a big job.
func (a *Agent) Dispatch(ctx context.Context, in DispatchInput) (*jsonx.Object, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	run, err := a.dispatchLocked(ctx, in)
	if err != nil {
		return nil, err
	}
	return run.Clone(), nil
}

// ReplyTarget is replyTarget(): the quote a row in threadID carries; nil
// for none (G249: the busy main conversation's side replies).
func (a *Agent) ReplyTarget(ctx context.Context, threadID string, opts *jsonx.Object) any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.replyTargetLocked(ctx, threadID, opts)
}

func (a *Agent) replyTargetLocked(ctx context.Context, threadID string, opts *jsonx.Object) any {
	if a.host == nil {
		return nil
	}
	return a.host.ReplyTarget(ctx, threadID, opts)
}

func (a *Agent) dispatchLocked(ctx context.Context, in DispatchInput) (*jsonx.Object, error) {
	host, err := a.need()
	if err != nil {
		return nil, err
	}
	task := jsonx.TrimJS(in.Task)
	if task == "" {
		return nil, perr(400, "task is required")
	}
	effort, err := parsePersonalEffort(in.ReasoningEffort)
	if err != nil {
		return nil, err
	}
	s := a.settingsLocked()
	if OverBudget(a.spentTodayLocked(), s.DailyBudgetUsd) {
		return nil, perr(402, "Daily background budget ($"+budgetText(s.DailyBudgetUsd)+") reached; raise it or wait until tomorrow")
	}
	title := jsonx.TrimJS(in.Title)
	if title == "" {
		title = ConclusionOf(task, 60)
	}
	if title == "" {
		title = "Work"
	}
	title = Clip(title, 80)
	model := in.Model
	if model == "" && s.ThreadID != "" {
		model = host.ThreadModel(ctx, s.ThreadID)
	}
	if model == "" {
		model = host.DefaultModel(ctx)
	}
	if model == "" {
		return nil, perr(400, "No model configured")
	}
	main := a.mainThreadIDLocked(ctx)
	replyTo := in.ReplyTo
	if replyTo == nil && !in.FollowUp && main != "" && in.Origin == "" {
		src := in.SourceThreadID
		if src == "" {
			src = main
		}
		if src == main {
			replyTo = a.replyTargetLocked(ctx, main, obj("before?", in.SourceMessageID, "always", true))
		}
	}
	source0 := "dispatch"
	if in.Origin != "" {
		source0 = in.Origin
	}
	fields := obj("kind", "dispatch", "title", title, "source", source0)
	if replyTo != nil {
		fields.Set("replyTo", replyTo)
	}
	if in.Herdr != nil {
		fields.Set("herdr", in.Herdr)
	}
	if in.BotID != "" {
		fields.Set("botId", in.BotID)
	}
	if in.BotName != "" {
		fields.Set("botName", in.BotName)
	}
	if in.RoomThreadID != "" {
		fields.Set("roomThreadId", in.RoomThreadID)
	}
	if in.GoalTaskID != "" {
		fields.Set("goalTaskId", in.GoalTaskID)
	}
	if in.ReportThreadID != "" {
		fields.Set("reportThreadId", in.ReportThreadID)
	}
	run := a.newRunLocked(fields)
	runID := sv(run, "id")
	var parent any
	if in.SourceThreadID != "" {
		parent = in.SourceThreadID
	} else if s.ThreadID != "" {
		parent = s.ThreadID
	}
	pr := jsonx.NewObject()
	pr.Set("runId", runID)
	pr.Set("kind", "dispatch")
	pr.Set("parentThreadId", parent)
	if in.BotID != "" {
		pr.Set("botId", in.BotID)
	}
	if in.RoomThreadID != "" {
		pr.Set("roomThreadId", in.RoomThreadID)
	}
	if in.GoalTaskID != "" {
		pr.Set("goalTaskId", in.GoalTaskID)
	}
	threadID, err := host.CreateThread(ctx, title, model, obj("personalRun", pr, "projectId?", in.ProjectID, "reasoningEffort?", effort))
	if err != nil {
		return nil, err
	}
	run.Set("threadId", threadID)
	source := in.SourceThreadID
	if source == "" {
		source = s.ThreadID
	}
	if !in.Busy && !in.FollowUp && source != "" {
		if f := host.ConversationFile(ctx, source, source+"-"+runID); f != "" {
			run.Set("contextFile", f)
		}
	}
	a.save()
	text := task
	if !in.FollowUp {
		// The task shows as the user's words; what Alma adds to it is a system note.
		var note []string
		if f := sv(run, "contextFile"); f != "" {
			note = append(note, ConversationFileNote(f, "The conversation this was dispatched from"), "")
		}
		from := "Dispatched from the user's main conversation."
		if in.Note != "" {
			from = in.Note
		}
		note = append(note,
			from+" Work on your own until it is done; nobody is watching this thread.",
			DoneMeans+" Don't stop at a plan, a branch or an open PR when finishing is yours to do. Coding you hand to a herdr chat (`alma herdr new`/`send`) is followed by the main conversation until it is done; say in your conclusion which chat has it.",
			"Only if it runs long and you reach a real milestone the user would want to hear about (found the options, hit a blocker), run `alma personal progress \"<one short line>\"`: it is texted to the user as is, so write it to them, in their language, the way a friend would. At most once or twice; never for routine steps.")
		if in.Origin == "" {
			// Alma's words, not the user's; a webhook's task is neither.
			note = append(note[:len(note)-2], append([]string{WrittenByAlma}, note[len(note)-2:]...)...)
		}
		text = strings.Join([]string{task, "", SystemReminder(note...)}, "\n")
	}
	if !in.Busy {
		a.turns.lastDispatchAt = a.now()
	}
	turnMeta := obj("personalRunId", runID)
	if in.BotID != "" {
		turnMeta.Set("botId", in.BotID)
	}
	if in.RoomThreadID != "" {
		turnMeta.Set("roomThreadId", in.RoomThreadID)
	}
	a.startTurnAsync(threadID, model, text, source0, turnMeta, run, true, effort)
	a.changedLocked()
	return run, nil
}

// parsePersonalEffort validates an optional reasoningEffort for dispatch / send.
func parsePersonalEffort(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch trimmed {
	case "off", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return trimmed, nil
	default:
		return "", perr(400, "reasoningEffort must be one of: off, low, medium, high, xhigh, max, ultra, persistent")
	}
}

// startTurnAsync is `host.startTurn(...).catch(err => finishRun(run, 'failed', …))`.
func (a *Agent) startTurnAsync(threadID, model, text, source string, meta, run *jsonx.Object, report bool, reasoningEffort string) {
	go func() {
		err := a.host.StartTurn(context.Background(), threadID, model, text, source, meta, reasoningEffort)
		if err == nil {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if jsonx.Truthy(run.Val("stopped")) {
			return // stopped from the main conversation: its turn ending is no failure to report
		}
		a.finishRunLocked(context.Background(), run, "failed", nil, sp(err.Error()), report)
	}()
}

// DispatchWhileBusy is dispatchWhileBusy; nil when it is not the main
// conversation or no run could start.
func (a *Agent) DispatchWhileBusy(ctx context.Context, threadID, text, contextFile, userMessageID string) *jsonx.Object {
	a.mu.Lock()
	defer a.mu.Unlock()
	main := a.mainThreadIDLocked(ctx)
	ask := jsonx.TrimJS(text)
	if main == "" || threadID != main || ask == "" {
		return nil
	}
	note := []string{
		"The user sent this in the main conversation while you were busy with something else there, so it runs here on its own. Treat it as the user's request and answer it fully; your conclusion is posted back to them.",
		// Discord: xsw — "可以", then "提个 issue。" 8 s later: the turn and this run each filed one.
		"That turn is still running and does what its latest messages asked. If this message asks for the same thing (repeats or confirms a request made there), do not do it here: check whether it has already been done (an issue, a commit, a message that now exists) and report that instead of doing it a second time.",
	}
	if contextFile != "" {
		note = append(note, "", ConversationFileNote(contextFile, "The main conversation so far"))
	}
	lines := []string{ask, "", SystemReminder(note...)}
	title := ConclusionOf(ask, 60)
	if title == "" {
		title = ask
	}
	run, err := a.dispatchLocked(ctx, DispatchInput{
		Title:          Clip(title, 60),
		Task:           strings.Join(lines, "\n"),
		SourceThreadID: threadID,
		Busy:           true,
		ReplyTo:        a.replyTargetLocked(ctx, threadID, obj("to?", userMessageID, "always", true)),
	})
	if err != nil {
		log.Printf("[Personal] busy dispatch failed: %v", err)
		return nil
	}
	return run.Clone()
}

// ── send and stop: the main conversation talking to a run ──────────────

// SendInput is send()'s input: a message from the main conversation for a
// run that already has a work thread.
type SendInput struct {
	RunID, Text, ReasoningEffort, SourceThreadID, SourceMessageID string
}

func liveRun(r *jsonx.Object) bool {
	return r.Val("status") == "running" || r.Val("status") == "waiting"
}

// Send is send(): the message goes to the run's own work thread. A run
// that is generating takes it into the turn it is on (a steer); a finished
// one picks the job up again with a follow-up turn on the same thread, and
// is tracked again, so its conclusion comes back as a dispatch's does. It
// never makes a new run: one job keeps one thread. steered says which.
func (a *Agent) Send(ctx context.Context, in SendInput) (run *jsonx.Object, steered bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	host, err := a.need()
	if err != nil {
		return nil, false, err
	}
	text := jsonx.TrimJS(in.Text)
	if text == "" {
		return nil, false, perr(400, "text is required")
	}
	effort, err := parsePersonalEffort(in.ReasoningEffort)
	if err != nil {
		return nil, false, err
	}
	r, threadID, err := a.runToTouchLocked(ctx, in.RunID)
	if err != nil {
		return nil, false, err
	}
	if threadID == "" || !host.ThreadExists(ctx, threadID) {
		return nil, false, perr(409, "Run "+sv(r, "id")+" has no work thread left to send to")
	}
	s := a.settingsLocked()
	if OverBudget(a.spentTodayLocked(), s.DailyBudgetUsd) {
		return nil, false, perr(402, "Daily background budget ($"+budgetText(s.DailyBudgetUsd)+") reached; raise it or wait until tomorrow")
	}
	model := host.ThreadModel(ctx, threadID)
	if model == "" {
		model = host.DefaultModel(ctx)
	}
	if model == "" {
		return nil, false, perr(400, "No model configured")
	}
	steered = liveRun(r) && host.IsGenerating(ctx, threadID)
	if !liveRun(r) {
		// Picked up again: the next completion is this run's to report,
		// quoting the message that asked for more. startedAt is this turn's,
		// so the stale sweep does not end it as hours old.
		r.Set("status", "running")
		r.Set("resumed", true)
		r.Set("startedAt", a.iso())
		r.Delete("completedAt")
		r.Delete("summary")
		r.Delete("error")
		r.Delete("stopped")
		r.Delete("reportMessageId")
		r.Delete("reportStatus")
		r.Delete("reportSkipReason")
		if main := a.mainThreadIDLocked(ctx); main != "" && (in.SourceThreadID == "" || in.SourceThreadID == main) {
			if rt := a.replyTargetLocked(ctx, main, obj("before?", in.SourceMessageID, "always", true)); rt != nil {
				r.Set("replyTo", rt)
			}
		}
		a.save()
		a.updateProgressLocked(r, true)
	}
	var turn string
	if steered {
		turn = SystemReminder("From the user's main conversation, about the job you are on. Take it into account and carry on.", WrittenByAlma) + "\n\n" + text
	} else {
		turn = text + "\n\n" + SystemReminder("Sent from the user's main conversation about this job. Do what it asks, building on the work above; your conclusion is posted back to them.", WrittenByAlma)
	}
	source := sv(r, "source")
	if source == "" {
		source = "dispatch"
	}
	// Handing work to a run keeps the main conversation's word, as a dispatch does.
	a.turns.lastDispatchAt = a.now()
	turnEffort := effort
	if steered {
		turnEffort = ""
	}
	a.startTurnAsync(threadID, model, turn, source, obj("personalRunId", r.Val("id")), r, true, turnEffort)
	a.changedLocked()
	return r.Clone(), steered, nil
}

// runToTouchLocked is the run send and stop act on, with its thread: never
// one in the main conversation itself (that would be this very turn).
func (a *Agent) runToTouchLocked(ctx context.Context, id string) (*jsonx.Object, string, error) {
	id = jsonx.TrimJS(id)
	if id == "" {
		return nil, "", perr(400, "run id is required (alma personal runs lists them)")
	}
	r := a.getRunLocked(id)
	if r == nil {
		return nil, "", perr(404, "No such run")
	}
	threadID := sv(r, "threadId")
	if threadID != "" && threadID == a.mainThreadIDLocked(ctx) {
		return nil, "", perr(409, "Run "+sv(r, "id")+" runs in the main conversation itself")
	}
	return r, threadID, nil
}

// Stop is stop(): the runs' turns are aborted and the runs end as stopped,
// with nothing posted back. One run by id, or (all) every running one.
func (a *Agent) Stop(ctx context.Context, runID string, all bool) ([]any, error) {
	a.mu.Lock()
	host, err := a.need()
	if err != nil {
		a.mu.Unlock()
		return nil, err
	}
	var runs []*jsonx.Object
	if all {
		main := a.mainThreadIDLocked(ctx)
		for _, r := range a.st.runs {
			if liveRun(r) && (main == "" || sv(r, "threadId") != main) {
				runs = append(runs, r)
			}
		}
	} else {
		r, _, err := a.runToTouchLocked(ctx, runID)
		if err != nil {
			a.mu.Unlock()
			return nil, err
		}
		if !liveRun(r) {
			a.mu.Unlock()
			return nil, perr(409, "Run "+sv(r, "id")+" is not running (it is "+sv(r, "status")+")")
		}
		runs = append(runs, r)
	}
	out := make([]any, 0, len(runs))
	var threads []string
	for _, r := range runs {
		// Ended first, so the generation_stopped that follows finds it over.
		a.dropApprovalsLocked(ctx, r)
		r.Set("stopped", true)
		a.finishRunLocked(ctx, r, "failed", nil, sp("Stopped"), false)
		out = append(out, r.Clone())
		if th := sv(r, "threadId"); th != "" {
			threads = append(threads, th)
		}
	}
	a.mu.Unlock()
	for _, th := range threads {
		if host.IsGenerating(ctx, th) {
			host.StopGeneration(ctx, th)
		}
	}
	return out, nil
}

// dropApprovalsLocked expires a stopped run's pending requests: approving
// one later must not start it again.
func (a *Agent) dropApprovalsLocked(ctx context.Context, run *jsonx.Object) {
	for _, ap := range a.st.approvals {
		if ap.Val("runId") != run.Val("id") || ap.Val("status") != "pending" {
			continue
		}
		ap.Set("status", "expired")
		ap.Set("decidedAt", a.iso())
		if msg := sv(ap, "messageId"); msg != "" {
			a.host.UpdateNoticeMeta(ctx, msg, obj("type", "approval", "approvalId", ap.Val("id"), "runId", run.Val("id"), "threadId", ap.Val("threadId"),
				"category", ap.Val("category"), "status", "expired", "title", run.Val("title"), "action", ap.Val("action")))
		}
	}
}

// HerdrWatch is the stopped herdr chat (watch.ts HerdrTaskStop.watch).
type HerdrWatch struct {
	ThreadID, PaneID, WorkspaceID, Workspace, Task string
	// StartedAt is when the follow began (ms); ProjectID the project its threads go in.
	StartedAt float64
	ProjectID string
	// Multi-bot ownership (optional): when set, the follow-up runs under BotID
	// (and RoomThreadID for a Bot Room) and reports back to ThreadID instead of
	// the default Personal Agent main thread.
	BotID, BotName, RoomThreadID, Model string
}

// HerdrStopped is herdrStopped; brief is watch.ts stopBrief(stop), made by Node.
func (a *Agent) HerdrStopped(ctx context.Context, brief string, w HerdrWatch, contextFile string) *jsonx.Object {
	a.mu.Lock()
	defer a.mu.Unlock()
	main := a.mainThreadIDLocked(ctx)
	isBotWatch := w.BotID != "" || w.RoomThreadID != ""
	targetThread := main
	if isBotWatch {
		if w.ThreadID == "" || a.host == nil || !a.host.ThreadExists(ctx, w.ThreadID) {
			return nil
		}
		targetThread = w.ThreadID
	} else {
		if main == "" || w.ThreadID != main {
			return nil
		}
	}
	lines := []string{brief}
	if contextFile != "" {
		what := "The main conversation so far"
		if w.RoomThreadID != "" {
			what = "The Bot Room conversation so far"
		} else if w.BotID != "" {
			what = "The conversation so far"
		}
		lines = append(lines, "", ConversationFileNote(contextFile, what))
	}
	herdr := obj("paneId", w.PaneID, "workspaceId?", w.WorkspaceID)
	// All of it is Alma's own brief: the thread shows it as a system note.
	task := SystemReminder(lines...)
	var run *jsonx.Object
	var err error
	// Every stop of one follow is looked at in one thread (Discord: lioders).
	if prev := a.followUpRunLocked(ctx, w, targetThread); prev != nil {
		run, err = a.followUpAgainLocked(ctx, prev, task)
	} else {
		reportTo := ""
		if targetThread != main {
			reportTo = targetThread
		}
		run, err = a.dispatchLocked(ctx, DispatchInput{
			Title:          Clip("herdr · "+w.Workspace, 60),
			Task:           task,
			Model:          w.Model,
			SourceThreadID: targetThread,
			Busy:           true,
			FollowUp:       true,
			Herdr:          herdr,
			ProjectID:      w.ProjectID,
			BotID:          w.BotID,
			BotName:        w.BotName,
			RoomThreadID:   w.RoomThreadID,
			ReportThreadID: reportTo,
		})
	}
	if err == nil {
		return run.Clone()
	}
	log.Printf("[Personal] herdr follow-up failed: %v", err)
	said := "The herdr chat in “" + w.Workspace + "” stopped; it may be waiting on you."
	if a.speaksCJKLocked(ctx, w.Task) {
		said = "「" + w.Workspace + "」里的 herdr 对话停下了，可能在等你回答，去看一眼？"
	}
	pushTitle := w.BotName
	if pushTitle == "" {
		pushTitle = "Alma"
	}
	reportTo := ""
	if targetThread != main {
		reportTo = targetThread
	}
	a.notifyToLocked(ctx, reportTo, said, herdrMeta(obj("type", "message", "status", "progress", "title", w.Workspace, "botId?", w.BotID), herdr), obj("title", pushTitle, "body", Clip(said, 140)), "", nil)
	return nil
}

// followUpRunLocked is the run that looked at an earlier stop of this follow
// (begun since it started), while its thread is still there.
func (a *Agent) followUpRunLocked(ctx context.Context, w HerdrWatch, targetThread string) *jsonx.Object {
	if a.host == nil {
		return nil
	}
	for i := len(a.st.runs) - 1; i >= 0; i-- {
		r := a.st.runs[i]
		h, _ := jsonx.AsObject(r.Val("herdr"))
		if h == nil || sv(h, "paneId") != w.PaneID || sv(h, "workspaceId") != w.WorkspaceID {
			continue
		}
		if sv(r, "botId") != w.BotID || sv(r, "roomThreadId") != w.RoomThreadID {
			continue
		}
		thread := sv(r, "threadId")
		if thread == "" || thread == targetThread || !a.host.ThreadExists(ctx, thread) {
			return nil
		}
		t, err := parseISO(sv(r, "startedAt"))
		if err != nil || float64(t.UnixMilli()) < w.StartedAt {
			return nil
		}
		return r
	}
	return nil
}

// followUpAgainLocked looks at the next stop of a followed chat in the thread
// that looked at the last one.
func (a *Agent) followUpAgainLocked(ctx context.Context, r *jsonx.Object, task string) (*jsonx.Object, error) {
	host, err := a.need()
	if err != nil {
		return nil, err
	}
	threadID := sv(r, "threadId")
	model := host.ThreadModel(ctx, threadID)
	if model == "" {
		model = host.DefaultModel(ctx)
	}
	if model == "" {
		return nil, perr(400, "No model configured")
	}
	if !liveRun(r) {
		r.Set("status", "running")
		r.Set("resumed", true)
		r.Set("startedAt", a.iso())
		r.Delete("completedAt")
		r.Delete("summary")
		r.Delete("error")
		r.Delete("stopped")
		r.Delete("reportMessageId")
		r.Delete("reportStatus")
		r.Delete("reportSkipReason")
		a.save()
		a.updateProgressLocked(r, true)
	}
	source := sv(r, "source")
	if source == "" {
		source = "dispatch"
	}
	a.startTurnAsync(threadID, model, task, source, obj("personalRunId", r.Val("id")), r, true, "")
	a.changedLocked()
	return r, nil
}

// ── side replies and the "on it" ack ───────────────────────────────────

// SideReplyTo is sideReply(): the tool model, then the main model.
func (a *Agent) SideReplyTo(ctx context.Context, text, context_ string) (SideReply, bool) {
	if a.host == nil {
		return SideReply{}, false
	}
	system, prompt := SideReplyPrompt(text, context_)
	main := a.MainThreadID(ctx)
	ctx = llmsession.With(ctx, main)
	mainModel := ""
	if main != "" {
		mainModel = a.host.ThreadModel(ctx, main)
	}
	if mainModel == "" {
		mainModel = a.host.DefaultModel(ctx)
	}
	ask := func(model string, d time.Duration) (SideReply, bool) {
		c, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		return ParseSideReply(a.host.SmallText(c, system, prompt, model))
	}
	if r, ok := ask("", sideReplyTimeout/2); ok {
		return r, true
	}
	log.Printf("[Personal] side reply: the tool model gave nothing usable; asking the main model")
	if mainModel == "" {
		return SideReply{}, false
	}
	return ask(mainModel, sideReplyTimeout)
}

// SideReplyFor is sideReplyFor: work (or no verdict) is acked first.
func (a *Agent) SideReplyFor(ctx context.Context, userMessageID, text, context_ string) (SideReply, bool) {
	r, ok := a.SideReplyTo(ctx, text, context_)
	if !ok || r.Work {
		a.mu.Lock()
		a.ackLocked(ctx, userMessageID)
		a.mu.Unlock()
	}
	return r, ok
}

// BusyDispatchWords is busyDispatchWords; ok false is null.
func (a *Agent) BusyDispatchWords(ctx context.Context, userMessageID, text, sideReply string) (string, bool) {
	if sideReply != "" {
		return sideReply, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turns.ackDone.has(userMessageID) {
		return "", false
	}
	if a.speaksCJKLocked(ctx, text) {
		return "这条我另开了一个后台任务在弄，弄完把结果发你。", true
	}
	return "I've started on this one separately; I'll send you what I find when it's done.", true
}

// NoteToolCall is noteToolCall: the first tool of a turn the user started acks their message.
func (a *Agent) NoteToolCall(ctx context.Context, threadID, source, userMessageID string) {
	if threadID == "" || userMessageID == "" || source != "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if threadID != a.mainThreadIDLocked(ctx) {
		return
	}
	a.ackLocked(ctx, userMessageID)
}

func (a *Agent) ackLocked(ctx context.Context, messageID string) bool {
	emoji := a.settingsLocked().AckReaction
	if a.host == nil || emoji == nil || *emoji == "" || a.turns.ackTried.has(messageID) {
		return false
	}
	a.turns.ackTried.add(messageID)
	done := a.host.AckMessage(ctx, messageID, *emoji)
	if done {
		a.turns.ackDone.add(messageID)
	}
	return done
}

// ── routing ────────────────────────────────────────────────────────────

func decisionJS(d TriageDecision, parsed bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("action", d.Action)
	o.Set("interrupt", d.Interrupt)
	if parsed {
		setOpt(o, "threadId", nilIfEmpty(d.ThreadID))
		setOpt(o, "title", nilIfEmpty(d.Title))
	}
	o.Set("summary", d.Summary)
	o.Set("reason", d.Reason)
	if !parsed {
		setOpt(o, "threadId", nilIfEmpty(d.ThreadID))
	}
	return o
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Inbound is inbound(): triage an external message for the main conversation.
func (a *Agent) Inbound(ctx context.Context, m InboundMessage) (*jsonx.Object, *jsonx.Object, error) {
	a.mu.Lock()
	locked := true
	defer func() {
		if locked {
			a.mu.Unlock()
		}
	}()
	host, err := a.need()
	if err != nil {
		return nil, nil, err
	}
	text := jsonx.TrimJS(m.Text)
	if text == "" && m.Subject == "" {
		return nil, nil, perr(400, "text is required")
	}
	msg := m
	if msg.Source == "" {
		msg.Source = "external"
	}
	msg.Source = sliceUTF16(msg.Source, 40)
	msg.Text = text
	s := a.settingsLocked()
	sender := capitalize(msg.Source)
	if msg.From != "" {
		sender += " from " + msg.From
	}
	if msg.Source == "notification" && msg.From != "" {
		sender = msg.From
	}
	title := jsonx.TrimJS(msg.Subject)
	if title == "" {
		title = sender
	}
	title = Clip(title, 80)
	run := a.newRunLocked(obj("kind", "inbound", "title", title, "source", "routed"))

	now := a.now()
	kept := a.turns.inboundTimes[:0]
	for _, t := range a.turns.inboundTimes {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	a.turns.inboundTimes = append(kept, now)
	flooded := len(a.turns.inboundTimes) > inboundPerHour
	broke := OverBudget(a.spentTodayLocked(), s.DailyBudgetUsd)

	key := InboundKey(msg)
	known := a.routedToLocked(ctx, msg, key)
	var cands []TriageCandidate
	if msg.Source == "notification" {
		cands = a.appThreadsLocked(ctx, msg)
	} else {
		for _, c := range host.RecentThreads(ctx) {
			if s.ThreadID == "" || c.ID != s.ThreadID {
				cands = append(cands, c)
			}
		}
	}
	if known != "" {
		found := false
		for _, c := range cands {
			found = found || c.ID == known
		}
		if !found {
			t := "Earlier conversation"
			if md := host.ThreadMetadata(ctx, known); md != nil && md.Val("title") != nil {
				t = jsonx.ToString(md.Val("title"))
			}
			cands = append([]TriageCandidate{{ID: known, Title: t}}, cands...)
		}
	}

	var d TriageDecision
	parsed := false
	if flooded || broke {
		d = FallbackTriage(msg)
		d.Interrupt = false
		d.Reason = "daily budget reached"
		if flooded {
			d.Reason = "too many messages this hour"
		}
		if d.Action != "ignore" {
			d.Action = "notify"
		}
	} else {
		a.mu.Unlock()
		mems := host.RelatedMemories(ctx, TriageMemoryQuery(msg))
		system, prompt := BuildTriagePrompt(msg, cands, s.Routing.AutoHandle, UserProfile(), mems)
		out := host.SmallText(ctx, system, prompt, "")
		a.mu.Lock()
		if known == "" { // one that came in meanwhile may have opened it
			known = a.routedToLocked(ctx, msg, key)
		}
		if d, parsed = ParseTriage(out, cands, s.Routing.AutoHandle); !parsed {
			d = FallbackTriage(msg)
		}
	}
	// A source stays in its conversation: triage picks one only for a
	// source that has none yet.
	if known != "" && (d.Action == "new_thread" || d.Action == "existing_thread") {
		d.Action = "existing_thread"
		d.ThreadID = known
	}
	run.Set("inbound", obj("source", msg.Source, "from?", msg.From, "subject?", msg.Subject, "action", d.Action, "interrupt", d.Interrupt, "reason", d.Reason))
	summary := d.Summary
	if summary == "" {
		sub := msg.Subject
		if sub == "" {
			sub = ConclusionOf(text, 160)
		}
		summary = Clip(sub, 200)
	}

	if d.Action == "ignore" {
		why := d.Reason
		if why == "" {
			why = summary
		}
		a.finishRunLocked(ctx, run, "done", sp("Ignored: "+why), nil, false)
		if msg.Source == "notification" {
			rs := a.st.runs[:0]
			for _, r := range a.st.runs {
				if r != run {
					rs = append(rs, r)
				}
			}
			a.st.runs = rs
			a.save()
			a.changedLocked()
		}
		return run.Clone(), decisionJS(d, parsed), nil
	}

	workThread := ""
	if d.Action == "new_thread" || d.Action == "existing_thread" {
		model := ""
		if d.ThreadID != "" {
			model = host.ThreadModel(ctx, d.ThreadID)
		}
		if model == "" && s.ThreadID != "" {
			model = host.ThreadModel(ctx, s.ThreadID)
		}
		if model == "" {
			model = host.DefaultModel(ctx)
		}
		if model != "" {
			workThread = d.ThreadID
			if workThread == "" {
				t := d.Title
				if t == "" {
					t = title
				}
				pr := jsonx.NewObject()
				pr.Set("runId", run.Val("id"))
				pr.Set("kind", "inbound")
				pr.Set("parentThreadId", nilIfEmpty(s.ThreadID))
				if workThread, err = host.CreateThread(ctx, t, model, obj("personalRun", pr)); err != nil {
					return nil, nil, err
				}
			}
			a.st.routes.Set(key, workThread)
			run.Set("threadId", workThread)
			head := "[Incoming " + msg.Source
			if msg.From != "" {
				head += " from " + msg.From
			}
			if msg.Self != "" {
				head += " to the user (" + msg.Self + ")"
			}
			if msg.Subject != "" {
				head += " — " + msg.Subject
			}
			link := ""
			if msg.URL != "" {
				link = "Link: " + msg.URL
			}
			raw := []string{head + "]", link, "", Clip(text, 12000), "", "[Routed here by the main conversation. Work out what it needs and do the parts you can; anything that sends a reply as the user needs their OK.]"}
			var lines []string
			for i, l := range raw {
				if l != "" || (i > 0 && raw[i-1] != "") {
					lines = append(lines, l)
				}
			}
			a.save()
			a.mu.Unlock()
			a.whenIdle(ctx, workThread, 2*time.Second)
			a.mu.Lock()
			a.startTurnAsync(workThread, model, strings.Join(lines, "\n"), "routed", obj("personalRunId", run.Val("id")), run, d.Interrupt, "")
		} else {
			d.Action = "notify"
		}
	}

	if d.Action == "notify" || d.Interrupt {
		link := ""
		status := "done"
		if workThread != "" {
			status = "running"
			label := "Handling it here"
			if d.Action == "existing_thread" {
				label = "Continues here"
			}
			link = " @[" + label + "](alma://thread/" + workThread + ")"
		}
		var push *jsonx.Object
		if d.Interrupt {
			push = obj("title", sender, "body", summary)
		}
		a.notifyLocked(ctx, "**"+sender+":** "+summary+link,
			obj("type", "inbound", "runId", run.Val("id"), "kind", "inbound", "status", status, "threadId?", workThread, "title", title),
			push, "run:"+sv(run, "id"), nil)
	}
	if workThread == "" {
		a.finishRunLocked(ctx, run, "done", sp(summary), nil, false)
	}
	a.changedLocked()
	return run.Clone(), decisionJS(d, parsed), nil
}

// routedToLocked is the conversation messages with this key go to, "" for
// none (or one that is gone). A notification's is always one opened for
// notifications: triage used to be able to put one into any recent chat of
// the user's, and the chat was then remembered as that source's (Discord:
// tangcuyu).
func (a *Agent) routedToLocked(ctx context.Context, m InboundMessage, key string) string {
	id := sv(a.st.routes, key)
	if id == "" || !a.host.ThreadExists(ctx, id) {
		return ""
	}
	if m.Source == "notification" {
		if md := a.host.ThreadMetadata(ctx, id); md == nil || !jsonx.Truthy(md.Val("personalRun")) {
			return ""
		}
	}
	return id
}

// appThreadsMax is how many of an app's conversations triage chooses from.
const appThreadsMax = 12

// appThreadsLocked lists the conversations the same app's notifications
// opened, the newest first: what triage may continue for a notification
// whose own source (the app and its title) has none yet.
func (a *Agent) appThreadsLocked(ctx context.Context, m InboundMessage) []TriageCandidate {
	app, _, _ := strings.Cut(m.ThreadKey, ":")
	if app == "" {
		return nil
	}
	prefix := m.Source + ":" + app
	keys := a.st.routes.Keys()
	seen := map[string]bool{}
	var out []TriageCandidate
	for i := len(keys) - 1; i >= 0 && len(out) < appThreadsMax; i-- {
		if keys[i] != prefix && !strings.HasPrefix(keys[i], prefix+":") {
			continue
		}
		id := a.routedToLocked(ctx, m, keys[i])
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		title := "Untitled"
		if md := a.host.ThreadMetadata(ctx, id); md != nil && md.Val("title") != nil {
			title = jsonx.ToString(md.Val("title"))
		}
		out = append(out, TriageCandidate{ID: id, Title: title})
	}
	return out
}

// NotificationBatch is one app's new Mac notifications, from the watcher.
type NotificationBatch struct {
	BundleID, App, Subject, Text, ThreadKey string
}

// OnNotifications is onNotifications.
func (a *Agent) OnNotifications(ctx context.Context, b NotificationBatch) {
	a.mu.Lock()
	ok := a.settingsLocked().Routing.Notifications && a.mainThreadIDLocked(ctx) != ""
	a.mu.Unlock()
	if !ok || (jsonx.TrimJS(b.Text) == "" && b.Subject == "") {
		return
	}
	text := b.Text
	if text == "" {
		text = b.Subject
	}
	if _, _, err := a.Inbound(ctx, InboundMessage{Source: "notification", From: b.App, Subject: b.Subject, ThreadKey: b.ThreadKey, Text: text}); err != nil {
		log.Printf("[Personal] notification routing failed: %v", err)
	}
}

// ── thread events ──────────────────────────────────────────────────────

// ThreadEvent is onThreadEvent: fed every generation broadcast.
func (a *Agent) ThreadEvent(ctx context.Context, typ string, data *jsonx.Object) {
	threadID := sv(data, "threadId")
	if a.host == nil || threadID == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	defer func() {
		// When the main conversation finishes a turn, flush any notices
		// that waited while it was busy without waiting for the retry timer.
		if len(a.st.queue) > 0 && threadID == a.mainThreadIDLocked(ctx) {
			a.flushLocked(ctx)
		}
	}()
	switch typ {
	case "generation_completed":
		a.onCompletedLocked(ctx, data)
		if a.hideIfRepeatLocked(ctx, data) {
			return
		}
		a.tagReplyLocked(ctx, data)
		a.voiceReplyLocked(ctx, data)
		go func() {
			if _, err := a.maybeFollowUp(context.Background(), data); err != nil {
				log.Printf("[Personal] follow-up check failed: %v", err)
			}
		}()
	case "generation_error":
		a.onErrorLocked(ctx, data)
	case "generation_stopped":
		run := a.runForThreadLocked(threadID)
		if run == nil || (run.Val("status") != "running" && run.Val("status") != "waiting") || (run.Val("kind") == "routine" && !jsonx.Truthy(run.Val("resumed"))) {
			return
		}
		a.finishRunLocked(ctx, run, "failed", nil, sp("Stopped"), false)
	}
}

func (a *Agent) hasPendingLocked(runID any) bool {
	for _, ap := range a.st.approvals {
		if ap.Val("runId") == runID && ap.Val("status") == "pending" {
			return true
		}
	}
	return false
}

func (a *Agent) onCompletedLocked(ctx context.Context, data *jsonx.Object) {
	threadID := sv(data, "threadId")
	if !a.isBackgroundTurnLocked(ctx, threadID, sv(data, "source")) && !a.isBackgroundThreadLocked(ctx, threadID) {
		return
	}
	cost := 0.0
	if jsonx.Truthy(data.Val("usage")) && jsonx.Truthy(data.Val("model")) {
		model := jsonx.ToString(data.Val("model"))
		if p := data.Val("providerId"); jsonx.Truthy(p) {
			model = jsonx.ToString(p) + ":" + model
		}
		cost = a.host.CostOf(ctx, model, data.Val("usage"))
	}
	if cost > 0 {
		day := LocalDay(a.now())
		a.st.spend.Set(day, nv(a.st.spend, day)+cost)
		days := a.st.spend.Keys()
		sort.Strings(days)
		if n := len(days) - 40; n > 0 {
			for _, d := range days[:n] {
				a.st.spend.Delete(d)
			}
		}
	}
	run := a.runForThreadLocked(threadID)
	if run != nil {
		run.Set("costUsd", Round(nv(run, "costUsd")+cost))
		run.Delete("snoozedUntil")
		run.Delete("snoozeReason")
		run.Delete("limitRetries")
	}
	a.save()
	if run == nil || (run.Val("kind") == "routine" && !jsonx.Truthy(run.Val("resumed"))) {
		return
	}
	if run.Val("status") != "running" && run.Val("status") != "waiting" {
		return
	}
	if a.hasPendingLocked(run.Val("id")) {
		run.Set("status", "waiting")
		a.save()
		a.changedLocked()
		return
	}
	// A Task agent the turn left running in the background resumes the
	// thread when it ends, and that turn's words are the run's answer: done
	// now, the report would be a draft the correction never reaches
	// (Discord: jujuxia).
	if h, ok := a.host.(interface{ BackgroundTasks(threadID string) int }); ok {
		if n := h.BackgroundTasks(threadID); n > 0 {
			run.Set("awaitingTasks", float64(n))
			a.save()
			a.changedLocked()
			return
		}
	}
	run.Delete("awaitingTasks")
	text := ""
	if id := sv(data, "assistantMessageId"); id != "" {
		text = a.host.MessageText(ctx, id)
	}
	// A turn cut short (a content filter, left on a tool call, the output
	// limit) failed: its words are no conclusion, and it says why.
	reason := sv(data, "turnEndReason")
	completed := false
	if turnEndToolRE.MatchString(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(reason)), "-", "_")) {
		if h, ok := a.host.(interface {
			EndedOnCompletion(ctx context.Context, messageID string) bool
		}); ok && sv(data, "assistantMessageId") != "" {
			completed = h.EndedOnCompletion(ctx, sv(data, "assistantMessageId"))
		}
	}
	if cut := TurnEndFailureOf(reason, a.speaksCJKLocked(ctx, jsonx.ToString(run.Val("title"))), completed); cut != "" {
		var sum *string
		if !IsQuietRunReply(text) {
			sum = sp(ReportOf(text, 1500))
		}
		a.finishRunLocked(ctx, run, "failed", sum, sp(cut), true)
		return
	}
	if IsQuietRunReply(text) {
		a.finishRunLocked(ctx, run, "done", sp("Nothing to report"), nil, false)
		return
	}
	loud := run.Val("kind") != "inbound"
	if in, ok := jsonx.AsObject(run.Val("inbound")); ok && jsonx.Truthy(in.Val("interrupt")) {
		loud = true
	}
	a.finishRunLocked(ctx, run, "done", sp(ReportOf(text, 1500)), nil, loud, ReportOf(text, reportInChatMax))
}

// RepeatOf is repeatOf: the earlier main-conversation reply messageID repeats.
func (a *Agent) repeatOfLocked(ctx context.Context, threadID, messageID string) string {
	main := a.mainThreadIDLocked(ctx)
	if main == "" || threadID != main {
		return ""
	}
	return a.host.RepeatOf(ctx, threadID, messageID)
}

func (a *Agent) hideIfRepeatLocked(ctx context.Context, data *jsonx.Object) bool {
	id := sv(data, "assistantMessageId")
	if id == "" {
		return false
	}
	of := a.repeatOfLocked(ctx, sv(data, "threadId"), id)
	if of == "" {
		return false
	}
	a.host.HideRepeat(ctx, id, of)
	log.Printf("[Personal] reply repeats the one before it; hidden")
	return true
}

func (a *Agent) tagReplyLocked(ctx context.Context, data *jsonx.Object) {
	main := a.mainThreadIDLocked(ctx)
	id := sv(data, "assistantMessageId")
	if main == "" || sv(data, "threadId") != main || id == "" {
		return
	}
	if src := sv(data, "source"); src != "" && !replyingSources[src] {
		return
	}
	if rt := a.replyTargetLocked(ctx, main, obj("before", id, "always", false)); rt != nil {
		a.host.SetReplyTo(ctx, id, rt)
	}
}

// voiceReplyLocked is voiceReply: a reply to the user in the main
// conversation may also be read out as a voice capsule (the host decides
// from the settings).
func (a *Agent) voiceReplyLocked(ctx context.Context, data *jsonx.Object) {
	main := a.mainThreadIDLocked(ctx)
	id := sv(data, "assistantMessageId")
	if main == "" || sv(data, "threadId") != main || id == "" {
		return
	}
	if src := sv(data, "source"); src != "" && !replyingSources[src] {
		return
	}
	a.host.VoiceReply(ctx, main, id)
}

// maybeFollowUp is 说到做到: a reply that promised work gets a turn that does it.
func (a *Agent) maybeFollowUp(ctx context.Context, data *jsonx.Object) (bool, error) {
	a.mu.Lock()
	main := a.mainThreadIDLocked(ctx)
	recent := a.now().Sub(a.turns.lastDispatchAt) < followUpQuiet
	a.mu.Unlock()
	id := sv(data, "assistantMessageId")
	if main == "" || sv(data, "threadId") != main || sv(data, "source") != "" || id == "" || recent {
		return false, nil
	}
	ctx = llmsession.With(ctx, main)
	text := a.host.MessageText(ctx, id)
	if text == "" {
		return false, nil
	}
	if !IsCommitment(a.host.SmallText(ctx, "Reply with only YES or NO.", CommitmentPrompt(text), "")) {
		return false, nil
	}
	a.mu.Lock()
	recent = a.now().Sub(a.turns.lastDispatchAt) < followUpQuiet
	a.mu.Unlock()
	if a.host.IsGenerating(ctx, main) || recent {
		return false, nil
	}
	model := a.host.ThreadModel(ctx, main)
	if model == "" {
		model = a.host.DefaultModel(ctx)
	}
	if model == "" {
		return false, nil
	}
	log.Printf("[Personal] reply promised work it did not do; following up")
	return true, a.host.StartTurn(ctx, main, model, FollowupText, FollowupSource, obj("personalNudge", true), "")
}

func (a *Agent) autoResumeUsageLimitEnabled(ctx context.Context) bool {
	if h, ok := a.host.(interface {
		AutoResumeUsageLimit(context.Context) bool
	}); ok {
		return h.AutoResumeUsageLimit(ctx)
	}
	return true
}

// personalLimitInfo inspects a generation_error payload for a recoverable
// rate/usage limit (matching server/limitresume.go limitInfo).
func personalLimitInfo(data *jsonx.Object) (recoverable bool, resetAt string) {
	if data == nil {
		return false, ""
	}
	d := data
	if det, ok := jsonx.AsObject(data.Val("details")); ok && det != nil {
		d = det
	}
	code := ""
	switch v := d.Val("code").(type) {
	case string:
		code = v
	case float64:
		if v == 429 {
			code = "429"
		}
	}
	typ, _ := d.Val("type").(string)
	k := strings.ToLower(code + " " + typ)
	sc, _ := d.Val("statusCode").(float64)
	limit := sc == 429 || code == "429"
	for _, s := range []string{"rate_limit", "ratelimit", "usage_limit", "insufficient_quota", "quota_exceeded", "resource_exhausted", "too_many_requests"} {
		limit = limit || strings.Contains(k, s)
	}
	if !limit {
		return false, ""
	}
	if s, ok := d.Val("resetAt").(string); ok {
		if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
			resetAt = s
		}
	}
	quota := strings.Contains(k, "insufficient_quota") || strings.Contains(k, "quota_exceeded")
	if quota && resetAt == "" {
		return false, ""
	}
	return true, resetAt
}

func (a *Agent) onErrorLocked(ctx context.Context, data *jsonx.Object) {
	run := a.runForThreadLocked(sv(data, "threadId"))
	if run == nil || (run.Val("status") != "running" && run.Val("status") != "waiting") || (run.Val("kind") == "routine" && !jsonx.Truthy(run.Val("resumed"))) {
		return
	}
	if recoverable, resetAt := personalLimitInfo(data); recoverable && a.autoResumeUsageLimitEnabled(ctx) {
		retries := int(nv(run, "limitRetries"))
		if retries < 4 {
			run.Set("status", "waiting")
			run.Set("limitRetries", float64(retries+1))
			run.Set("snoozeReason", "usage_limit")
			if resetAt != "" {
				run.Set("snoozedUntil", resetAt)
			}
			a.save()
			a.changedLocked()
			log.Printf("[Personal] run %v snoozed on usage limit (attempt %d/4, resetAt=%s)", run.Val("id"), retries+1, resetAt)
			return
		}
	}
	msg := "Generation failed"
	if s, ok := data.Val("error").(string); ok {
		msg = s
	} else if s, ok := data.Val("message").(string); ok {
		msg = s
	}
	loud := run.Val("kind") != "inbound"
	if in, ok := jsonx.AsObject(run.Val("inbound")); ok && jsonx.Truthy(in.Val("interrupt")) {
		loud = true
	}
	a.finishRunLocked(ctx, run, "failed", nil, sp(Clip(msg, 300)), loud)
}

// ── routines (cron) ────────────────────────────────────────────────────

// BeforeRoutine is beforeRoutine; ok true means skip, with that reason.
func (a *Agent) BeforeRoutine(ctx context.Context) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.settingsLocked()
	if !OverBudget(a.spentTodayLocked(), s.DailyBudgetUsd) {
		return "", false
	}
	a.budgetNoticeOnceLocked(ctx)
	return "Daily background budget ($" + budgetText(s.DailyBudgetUsd) + ") reached", true
}

func (a *Agent) runForCronLocked(cronRunID string) *jsonx.Object {
	for _, r := range a.st.runs {
		if r.Val("cronRunId") == cronRunID {
			return r
		}
	}
	return nil
}

// OnRoutineStart is onRoutineStart.
func (a *Agent) OnRoutineStart(jobID, jobName, cronRunID, threadID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.runForCronLocked(cronRunID); r != nil {
		if threadID != "" {
			r.Set("threadId", threadID)
		}
		a.save()
		return
	}
	a.newRunLocked(obj("kind", "routine", "title", jobName, "source", "cron", "jobId", jobID, "cronRunId", cronRunID, "threadId?", threadID))
}

// routineReplyTo is replyTarget.ts routineReplyTo.
func routineReplyTo(payload *jsonx.Object, threadID string) any {
	if payload == nil || jsonx.Truthy(payload.Val("personalCheckIn")) || threadID == "" {
		return nil
	}
	r, ok := jsonx.AsObject(payload.Val("replyTo"))
	if !ok || r.Val("threadId") != threadID {
		return nil
	}
	return r
}

// OnRoutineEnd is onRoutineEnd; job is {id, name, payload}. result and
// errText are nil for null.
func (a *Agent) OnRoutineEnd(ctx context.Context, job *jsonx.Object, cronRunID string, result, errText *string, threadID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	run := a.runForCronLocked(cronRunID)
	if run != nil && jsonx.Truthy(run.Val("stopped")) {
		return // stopped from the main conversation: nothing of it is reported
	}
	if run == nil {
		run = a.newRunLocked(obj("kind", "routine", "title", job.Val("name"), "source", "cron", "jobId", job.Val("id"), "cronRunId", cronRunID, "threadId?", threadID))
	}
	if threadID != "" {
		run.Set("threadId", threadID)
	}
	payload, _ := jsonx.AsObject(job.Val("payload"))
	s := a.settingsLocked()
	if !jsonx.Truthy(run.Val("replyTo")) {
		if rt := routineReplyTo(payload, s.ThreadID); rt != nil {
			run.Set("replyTo", rt)
		}
	}
	e := ""
	if errText != nil {
		e = *errText
	}
	if strings.HasPrefix(e, "[Skipped]") {
		a.finishRunLocked(ctx, run, "skipped", sp(skippedRE.ReplaceAllString(e, "")), nil, false)
		return
	}
	res := ""
	if result != nil {
		res = *result
	}
	nothing := IsQuietRunReply(res) || strings.HasPrefix(e, "[Delivery Skipped]")
	// Cron already delivered this run to its own destination (external channel,
	// another target thread, or the main thread via executeMainSession fallback),
	// so don't copy/double-post it into Alma's main conversation.
	delivered := strings.HasPrefix(e, "[Delivery Success]")
	main := s.ThreadID
	inMain := main != "" && ((sv(run, "threadId") != "" && sv(run, "threadId") == main) || sv(payload, "threadId") == main)
	if a.hasPendingLocked(run.Val("id")) {
		run.Set("status", "waiting")
		a.save()
		a.changedLocked()
		return
	}
	failed := e != "" && !deliveryRE.MatchString(e)
	switch {
	case failed:
		a.finishRunLocked(ctx, run, "failed", nil, sp(e), !inMain)
	case nothing:
		a.finishRunLocked(ctx, run, "done", sp("Nothing to report"), nil, false)
	case payload != nil && jsonx.Truthy(payload.Val("viaAgent")) && !inMain && !delivered && a.host != nil:
		a.digestRoutineLocked(ctx, run, payload, jsonx.ToString(job.Val("name")), res)
	default:
		a.finishRunLocked(ctx, run, "done", sp(ReportOf(res, 1500)), nil, !inMain && !delivered, ReportOf(res, reportInChatMax))
	}
}

// digestRoutineLocked is digestRoutine: a routine run "via the agent" is not
// posted as it came. The agent reads the result with USER.md and what it
// remembers, then stays quiet or tells the user in its own words (Discord:
// Aice). A model that gives nothing back leaves the report as it came.
// a.mu is released around the model and memory calls.
func (a *Agent) digestRoutineLocked(ctx context.Context, run, payload *jsonx.Object, name, res string) {
	run.Set("viaAgent", true)
	host, ended := a.host, run.Val("completedAt")
	ctx = llmsession.With(ctx, a.mainThreadIDLocked(ctx))
	a.mu.Unlock()
	mems := host.RelatedMemories(ctx, RoutineDigestMemoryQuery(name, res))
	system, prompt := BuildRoutineDigestPrompt(name, sv(payload, "agentTurn"), res, UserProfile(), mems)
	out := strings.TrimSpace(host.SmallText(ctx, system, prompt, ""))
	a.mu.Lock()
	if jsonx.Truthy(run.Val("stopped")) || run.Val("completedAt") != ended {
		return // stopped or closed while the agent read it
	}
	switch {
	case out == "":
		a.finishRunLocked(ctx, run, "done", sp(ReportOf(res, 1500)), nil, true, ReportOf(res, reportInChatMax))
	case IsQuietRunReply(out):
		a.finishRunLocked(ctx, run, "done", sp("Nothing to report"), nil, false)
	default:
		a.finishRunLocked(ctx, run, "done", sp(ReportOf(res, 1500)), nil, true, out)
	}
}

// AttachCron is attachCron: the check-in routine is kept from now on.
func (a *Agent) AttachCron(ctx context.Context) {
	a.mu.Lock()
	a.turns.cronAttached = true
	a.mu.Unlock()
	a.SyncCheckIn(ctx)
}

// SyncCheckIn is syncCheckIn (主动开口): while proactive is on, one
// main-session routine checks in a few times a day. Syncs run one at a time.
func (a *Agent) SyncCheckIn(ctx context.Context) {
	a.turns.checkInMu.Lock()
	defer a.turns.checkInMu.Unlock()
	a.mu.Lock()
	if !a.turns.cronAttached || a.host == nil {
		a.mu.Unlock()
		return
	}
	s := a.settingsLocked()
	main := a.mainThreadIDLocked(ctx)
	a.mu.Unlock()
	if err := a.syncCheckIn(ctx, s, main); err != nil {
		log.Printf("[Personal] check-in routine sync failed: %v", err)
	}
}

func (a *Agent) cron(ctx context.Context, kv ...any) (any, error) {
	return a.host.Cron(ctx, obj(kv...))
}

func (a *Agent) syncCheckIn(ctx context.Context, s Settings, main string) error {
	all, err := a.cron(ctx, "op", "listJobs")
	if err != nil {
		return err
	}
	var ours []*jsonx.Object
	for _, j := range objects(all) {
		if p, ok := jsonx.AsObject(j.Val("payload")); ok && jsonx.Truthy(p.Val("personalCheckIn")) {
			ours = append(ours, j)
		}
	}
	if !s.Proactive || main == "" {
		for _, j := range ours {
			if _, err := a.cron(ctx, "op", "removeJob", "id", j.Val("id")); err != nil {
				return err
			}
		}
		a.mu.Lock()
		if !s.Proactive && a.st.checkInJobID != "" {
			a.st.checkInJobID = ""
			a.save()
		}
		a.mu.Unlock()
		return nil
	}
	a.mu.Lock()
	if id := a.st.checkInJobID; id != "" {
		found := false
		for _, j := range ours {
			found = found || j.Val("id") == id
		}
		if !found {
			// The user deleted it: they don't want her texting first.
			a.st.checkInJobID = ""
			s.Proactive = false
			a.st.settings = s.JS()
			a.save()
			a.changedLocked()
			a.mu.Unlock()
			return nil
		}
	}
	a.mu.Unlock()
	if len(ours) > 0 {
		keep := ours[0]
		for _, j := range ours[1:] {
			if _, err := a.cron(ctx, "op", "removeJob", "id", j.Val("id")); err != nil {
				return err
			}
		}
		p, _ := jsonx.AsObject(keep.Val("payload"))
		var patch []any
		if sv(p, "threadId") != main {
			patch = append(patch, "threadId", main)
		}
		if sv(p, "systemEvent") == checkInPromptBefore {
			patch = append(patch, "systemEvent", CheckInPrompt)
		}
		if len(patch) > 0 {
			if _, err := a.cron(ctx, "op", "updateJob", "id", keep.Val("id"), "patch", obj("payload", obj(patch...))); err != nil {
				return err
			}
		}
		a.mu.Lock()
		if id := sv(keep, "id"); a.st.checkInJobID != id {
			a.st.checkInJobID = id
			a.save()
		}
		a.mu.Unlock()
		return nil
	}
	job, err := a.cron(ctx, "op", "addJob", "opts", obj(
		"name", "Check in", "scheduleType", "cron", "schedule", CheckInSchedule, "executionMode", "main",
		"payload", obj("systemEvent", CheckInPrompt, "threadId", main, "personalCheckIn", true), "enabled", true))
	if err != nil {
		return err
	}
	jo, _ := jsonx.AsObject(job)
	a.mu.Lock()
	a.st.checkInJobID = sv(jo, "id")
	a.save()
	a.mu.Unlock()
	return nil
}

// uiLanguageIsChinese reads general.language: set false for "", auto or
// system (follow the words); a Chinese tag is zh, any other tag is not.
func uiLanguageIsChinese(tag string) (zh, set bool) {
	l := strings.ToLower(strings.TrimSpace(tag))
	switch l {
	case "", "auto", "system":
		return false, false
	}
	return l == "zh" || strings.HasPrefix(l, "zh-") || strings.HasPrefix(l, "zh_"), true
}
