package herdr

// HerdrService's following of tasks (index.ts): a followed chat that stops
// is looked at once it has held still a moment and handed to the personal
// agent (followTask, taskStopped); one cut off by a dropped connection is
// sent "继续" again first, a little later each time (scheduleTransportRetry,
// sendTransportRetry, logTransportRetry); and one that stopped and sat
// still since is checked on (checkIdle).

import (
	"errors"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TaskFollowOptions are what following tasks needs of the service.
type TaskFollowOptions struct {
	// Watches is the followed chats; Retries their transport retries.
	Watches *TaskWatches
	Retries *TransportRetries
	// OnStop is options.onTaskStopped (nil: tasks are not followed).
	OnStop func(TaskStop)

	// Snapshot is hub.currentSnapshot(); Online is hub.isOnline().
	Snapshot func() any
	Online   func() bool
	// PaneSession is paneSession: the pane in the current snapshot, or nil.
	PaneSession func(paneID string) *jsonx.Object
	// Items is the chat's transcript, readBefore(-1, 60).items; ok=false
	// when it has none or it could not be read.
	Items func(paneID string) (items []any, ok bool)
	// ReadScreen is pane.read of the visible text, in 3 s.
	ReadScreen func(paneID string) (string, error)
	// SendRetry sends the chat "继续" (sendTask with the pane), then kicks
	// the hub.
	SendRetry func(paneID string) error

	// AutoResumeOn reports whether Settings -> General -> "Resume after usage limits" is enabled.
	AutoResumeOn func() bool
	// ScheduledResume returns an active auto-resume timer for paneID, if any.
	ScheduledResume func(paneID string) *ScheduledResume
	// AutoFailover automatically hands a blocked watched pane off to the best
	// available alternate account/agent and transfers its watch. Returns the
	// new pane id on success or ErrNoFailoverCandidate when none is available.
	AutoFailover func(watch *jsonx.Object, sig *FailoverSignal) (newPane string, err error)
	// ListCandidates returns ranked viable and skipped failover candidates for
	// paneID so StopBrief can surface them when automatic failover did not run.
	ListCandidates func(paneID string) (viable, skipped []FailoverCandidate)

	// DataDir holds transport-retries.jsonl ("" for none).
	DataDir string
	// Now is Date.now (nil: the clock); After is setTimeout and gives back
	// its clearTimeout (nil: time.AfterFunc); Log is console.log (nil:
	// log.Printf).
	Now   func() float64
	After func(ms float64, f func()) (cancel func())
	Log   func(format string, args ...any)
}

type followTimer struct{ cancel func() }

// TaskFollow is HerdrService's following of tasks.
type TaskFollow struct {
	o TaskFollowOptions

	mu               sync.Mutex
	stopTimers       map[string]*followTimer
	retryTimers      map[string]*followTimer
	failoverInFlight map[string]bool
}

// NewTaskFollow is the following, with o.
func NewTaskFollow(o TaskFollowOptions) *TaskFollow {
	return &TaskFollow{
		o:                o,
		stopTimers:       map[string]*followTimer{},
		retryTimers:      map[string]*followTimer{},
		failoverInFlight: map[string]bool{},
	}
}

// CancelTimers cancels any pending stop or transport-retry timers for pane.
func (f *TaskFollow) CancelTimers(pane string) {
	if f == nil || pane == "" {
		return
	}
	f.mu.Lock()
	take(f.stopTimers, pane)
	take(f.retryTimers, pane)
	f.mu.Unlock()
}

func (f *TaskFollow) now() float64 {
	if f.o.Now != nil {
		return f.o.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (f *TaskFollow) after(ms float64, fn func()) func() {
	if f.o.After != nil {
		return f.o.After(ms, fn)
	}
	t := time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), fn)
	return func() { t.Stop() }
}

func (f *TaskFollow) log(format string, args ...any) {
	if f.o.Log != nil {
		f.o.Log(format, args...)
		return
	}
	log.Printf(format, args...)
}

// set starts fn after ms as the pane's timer in m, in place of one there;
// fn runs only while it is still the pane's, and takes itself out first.
// The caller holds mu.
func (f *TaskFollow) set(m map[string]*followTimer, pane string, ms float64, fn func()) {
	if t := m[pane]; t != nil {
		t.cancel()
	}
	t := &followTimer{}
	m[pane] = t
	t.cancel = f.after(ms, func() {
		f.mu.Lock()
		if m[pane] != t {
			f.mu.Unlock()
			return
		}
		delete(m, pane)
		f.mu.Unlock()
		fn()
	})
}

// take is the pane's timer in m, cancelled and taken out (false: none).
// The caller holds mu.
func take(m map[string]*followTimer, pane string) bool {
	t := m[pane]
	if t == nil {
		return false
	}
	t.cancel()
	delete(m, pane)
	return true
}

// Follow is followTask: a followed task's chat that stops is looked at once
// it has held still a moment (it flips through states as it answers), then
// handed to the personal agent with what it said and what waits on its
// screen.
func (f *TaskFollow) Follow(change *jsonx.Object) {
	onStop := f.o.OnStop
	pane, _ := change.Val("pane_id").(string)
	if onStop == nil || f.o.Watches.Get(pane) == nil {
		return
	}
	to, _ := change.Val("to").(string)
	from, _ := change.Val("from").(string)
	if to == "working" {
		f.o.Watches.Active(pane)
		// Moved on already (by the user, or a retry sent before): no
		// "继续" on top of it.
		f.mu.Lock()
		had := take(f.retryTimers, pane)
		f.mu.Unlock()
		if had {
			f.logRetry(pane, retryEntry{attempt: f.o.Retries.Attempts(pane), outcome: "cancelled: working again"})
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	take(f.stopTimers, pane)
	if !IsStop(from, to) {
		return
	}
	f.set(f.stopTimers, pane, SettleMS, func() {
		if stop, ok := f.taskStopped(pane, to); ok {
			onStop(stop)
		}
	})
}

// workspaceGone: a followed chat whose working folder was deleted has
// nothing left to check, so its watch ends; true when it did.
func (f *TaskFollow) workspaceGone(pane string) bool {
	var p *jsonx.Object
	if f.o.PaneSession != nil {
		p = f.o.PaneSession(pane)
	}
	cwd := ""
	if p != nil {
		if v := p.Val("foreground_cwd"); jsonx.Truthy(v) {
			cwd = jsonx.ToString(v)
		} else if v := p.Val("cwd"); jsonx.Truthy(v) {
			cwd = jsonx.ToString(v)
		}
	}
	if !folderGone(pane, cwd) {
		return false
	}
	f.log("[HerdrFollow] %s: its folder is gone, no longer followed", pane)
	f.o.Watches.Unwatch(pane)
	return true
}

// folderGone: the folder a chat works in was deleted, as far as this
// computer can say. It can't for a chat on another machine: /home/u/app in
// a WSL distro or over ssh is no folder here, and that is no sign that it
// was deleted. Nor when a look fails for another reason than "not there".
func folderGone(pane, cwd string) bool {
	if MachineOf(fromCoreID(pane)) != "" || !filepath.IsAbs(cwd) {
		return false
	}
	// A WSL folder by its Windows name: its distro may only be stopped.
	if _, _, ok := wslGuestFolder(cwd); ok {
		return false
	}
	_, err := os.Stat(cwd)
	return errors.Is(err, fs.ErrNotExist)
}

// paneStatus is the pane's agent_status in the current snapshot ("unknown"
// when it has none); ok=false when the pane is not in it.
func (f *TaskFollow) paneStatus(pane string) (string, bool) {
	var snap any
	if f.o.Snapshot != nil {
		snap = f.o.Snapshot()
	}
	for _, p := range asAnyList(ccGet(snap, "panes")) {
		if ccGet(p, "pane_id") != pane {
			continue
		}
		if v := ccGet(p, "agent_status"); jsonx.Truthy(v) {
			return jsonx.ToString(v), true
		}
		return "unknown", true
	}
	return "", false
}

func (f *TaskFollow) items(pane string) ([]any, bool) {
	if f.o.Items == nil {
		return nil, false
	}
	return f.o.Items(pane)
}

// lastReplyOf is the chat's final words in its latest turn, "" for none.
func (f *TaskFollow) lastReplyOf(pane string) string {
	items, ok := f.items(pane)
	if !ok {
		return ""
	}
	r, _ := LastReply(items)
	return r
}

// waitsOnItself: its agent is waiting on a background job or a wakeup of
// its own.
func (f *TaskFollow) waitsOnItself(pane string) bool {
	items, ok := f.items(pane)
	return ok && WaitsOnItself(items, f.now())
}

// stopOf is what the personal agent is told of a stop: the chat's last
// words, a question it waits on, the choice on its screen, and any detected
// account/usage failover signal.
func (f *TaskFollow) stopOf(watch *jsonx.Object, status string) TaskStop {
	pane, _ := watch.Val("paneId").(string)
	items, _ := f.items(pane)
	question, _ := PendingQuestion(items)
	reply, _ := LastReply(items)
	var paneObj *jsonx.Object
	if f.o.PaneSession != nil {
		paneObj = f.o.PaneSession(pane)
	}
	var sched *ScheduledResume
	if f.o.ScheduledResume != nil {
		sched = f.o.ScheduledResume(pane)
	}
	var prompt *pendingPrompt
	screen := ""
	if (status == "blocked" || question != "") && f.o.ReadScreen != nil {
		if s, err := f.o.ReadScreen(pane); err == nil {
			screen = s
		}
	}
	if status == "blocked" || question != "" {
		prompt = parsePrompt(screen)
	}
	nowT := time.UnixMilli(int64(f.now()))
	sig := DetectFailoverSignal(paneObj, reply, screen, sched, nowT)
	return TaskStop{Watch: watch, Status: status, LastReply: reply, Question: question, Prompt: prompt, FailoverSignal: sig}
}

func (f *TaskFollow) autoResumeEnabled() bool {
	if f.o.AutoResumeOn == nil {
		return true
	}
	return f.o.AutoResumeOn()
}

// handleFailover evaluates a stop's FailoverSignal. It returns handled=true
// when the pane should stay silent (either waiting on a short auto-resume
// timer or successfully handed off to a backup agent/account). Otherwise it
// enriches stop with candidate details and returns handled=false so OnStop
// notifies the owning Personal Agent or Bot.
func (f *TaskFollow) handleFailover(pane string, watch *jsonx.Object, stop *TaskStop) (handled bool) {
	sig := stop.FailoverSignal
	if sig == nil {
		return false
	}
	nowT := time.UnixMilli(int64(f.now()))
	dec := EvaluateFailover(sig, f.autoResumeEnabled(), nowT)
	switch dec.Action {
	case "wait_resume":
		f.log("[HerdrFollow] %s: %s; waiting instead of handoff", pane, dec.Reason)
		return true
	case "handoff":
		// Local panes with remaining automatic handoff budget fail over silently.
		if f.o.AutoFailover != nil && MachineOf(fromCoreID(pane)) == "" {
			if watchHandoffCount(watch) >= MaxAutoHandoffs {
				stop.AutoFailoverError = "reached the maximum of " + jsonx.FormatNumber(float64(MaxAutoHandoffs)) + " automatic handoffs on this task"
			} else {
				f.mu.Lock()
				busy := f.failoverInFlight[pane]
				if !busy {
					f.failoverInFlight[pane] = true
				}
				f.mu.Unlock()
				if busy {
					return true
				}
				newPane, err := f.o.AutoFailover(watch, sig)
				f.mu.Lock()
				delete(f.failoverInFlight, pane)
				f.mu.Unlock()
				if err == nil && newPane != "" {
					f.CancelTimers(pane)
					f.log("[HerdrFailover] %s: auto-handed off (%s) to %s", pane, dec.Reason, newPane)
					return true
				}
				if err != nil && !errors.Is(err, ErrNoFailoverCandidate) {
					stop.AutoFailoverError = err.Error()
					f.log("[HerdrFailover] %s: auto-handoff failed (%v); escalating to follower", pane, err)
				}
			}
		}
		if f.o.ListCandidates != nil {
			stop.FailoverCandidates, stop.FailoverSkipped = f.o.ListCandidates(pane)
		}
		return false
	}
	return false
}

// taskStopped is taskStopped: the stop to hand on, ok=false for none (the
// chat moved on, closed, lost its folder, is no longer followed, is being
// retried, is waiting on a short auto-resume, or was automatically handed off).
func (f *TaskFollow) taskStopped(pane, status string) (TaskStop, bool) {
	if s, ok := f.paneStatus(pane); !ok || s != status {
		return TaskStop{}, false
	}
	if f.workspaceGone(pane) {
		return TaskStop{}, false
	}
	watch := f.o.Watches.Get(pane)
	if watch == nil {
		return TaskStop{}, false
	}
	// Check for usage-limit / logged-out / banned / billing failures first so
	// short limits wait for auto-resume and long/fatal errors fail over cleanly
	// without counting as ordinary stops or transport retries.
	prelim := f.stopOf(watch, status)
	if prelim.FailoverSignal != nil {
		if f.handleFailover(pane, watch, &prelim) {
			return TaskStop{}, false
		}
		// Auto-failover didn't handle it (no candidate / cap reached / error):
		// count the stop and hand off to the owning agent via StopBrief.
		counted := f.o.Watches.Stopped(pane)
		if counted == nil {
			return TaskStop{}, false
		}
		prelim.Watch = counted
		return prelim, true
	}
	// A turn cut off by a dropped connection is sent "继续" again, a little
	// later each time, before anyone is told: the personal agent hears of
	// it only once the retries are used up.
	var transportError *TransportFailure
	if status != "blocked" {
		step := f.o.Retries.OnStop(pane, prelim.LastReply)
		if step != nil && step.Retry {
			f.scheduleRetry(pane, step.Error, step.Attempt, step.DelayMS)
			return TaskStop{}, false
		}
		if step != nil {
			transportError = &TransportFailure{Error: step.Error, Retries: step.Retries}
			f.logRetry(pane, retryEntry{attempt: step.Retries, err: step.Error, hasErr: true, outcome: "gave up: the user is told"})
		}
	}
	counted := f.o.Watches.Stopped(pane)
	if counted == nil {
		return TaskStop{}, false
	}
	prelim.Watch = counted
	if transportError != nil {
		prelim.TransportError = transportError
	}
	return prelim, true
}

func (f *TaskFollow) scheduleRetry(pane, err string, attempt int, delayMS float64) {
	f.mu.Lock()
	take(f.retryTimers, pane)
	f.mu.Unlock()
	f.logRetry(pane, retryEntry{attempt: attempt, delayMS: delayMS, hasDelay: true, err: err, hasErr: true, outcome: "scheduled"})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(f.retryTimers, pane, delayMS, func() { f.sendRetry(pane, attempt) })
}

// sendRetry sends "继续" to a chat that stopped on a transport error, as
// `alma herdr send --pane <pane> "继续"` does.
func (f *TaskFollow) sendRetry(pane string, attempt int) {
	if f.o.Watches.Get(pane) == nil {
		f.logRetry(pane, retryEntry{attempt: attempt, outcome: "skipped: no longer followed"})
		return
	}
	status, ok := f.paneStatus(pane)
	if !ok || status == "working" || status == "blocked" {
		if status != "working" {
			f.o.Retries.Reset(pane)
		}
		if !ok {
			status = "closed"
		}
		f.logRetry(pane, retryEntry{attempt: attempt, outcome: "skipped: " + status})
		return
	}
	var err error
	if f.o.SendRetry != nil {
		err = f.o.SendRetry(pane)
	}
	if err == nil {
		f.logRetry(pane, retryEntry{attempt: attempt, outcome: "sent"})
		return
	}
	f.logRetry(pane, retryEntry{attempt: attempt, outcome: "send failed: " + err.Error()})
	// Counts as a try: the next one waits longer, and the last hands it on.
	if stop, ok := f.taskStopped(pane, status); ok && f.o.OnStop != nil {
		f.o.OnStop(stop)
	}
}

type retryEntry struct {
	attempt          int
	delayMS          float64
	hasDelay, hasErr bool
	err              string
	outcome          string
}

// logRetry is logTransportRetry: each retry, in the log and in
// transport-retries.jsonl, so how often connections drop can be read later.
func (f *TaskFollow) logRetry(pane string, e retryEntry) {
	var workspace any
	if w := f.o.Watches.Get(pane); w != nil {
		workspace = w.Val("workspace")
	}
	at := time.UnixMilli(int64(f.now())).UTC().Format("2006-01-02T15:04:05.000Z")
	line := obj("at", at, "pane", pane, "workspace", workspace, "attempt", float64(e.attempt))
	in := ""
	if e.hasDelay {
		line.Set("delayMs", e.delayMS)
		in = " in " + jsonx.FormatNumber(e.delayMS/1_000) + "s"
	}
	cause := ""
	if e.hasErr {
		line.Set("error", e.err)
		if e.err != "" {
			head, _ := utf16Prefix(e.err, 120)
			cause = " (" + head + ")"
		}
	}
	line.Set("outcome", e.outcome)
	f.log("[HerdrRetry] %s attempt %d/%d%s: %s%s", pane, e.attempt, MaxTransportRetries, in, e.outcome, cause)
	if f.o.DataDir == "" {
		return
	}
	file, err := os.OpenFile(filepath.Join(f.o.DataDir, "transport-retries.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return // the console line still tells
	}
	_, _ = file.WriteString(jsonx.MarshalString(line) + "\n")
	_ = file.Close()
}

// CheckIdle is checkIdle: followed chats that stopped and sat still since,
// each checked on once per idle stretch.
func (f *TaskFollow) CheckIdle() {
	onStop := f.o.OnStop
	if onStop == nil || f.o.Online == nil || !f.o.Online() || f.o.Snapshot == nil || !jsonx.Truthy(f.o.Snapshot()) {
		return
	}
	for _, w := range f.o.Watches.Idle(StallMS) {
		pane, _ := w.Val("paneId").(string)
		status, ok := f.paneStatus(pane)
		if !ok {
			f.log("[HerdrFollow] %s: closed, no longer followed", pane)
			f.o.Watches.Unwatch(pane)
			continue
		}
		if status == "working" {
			f.o.Watches.Active(pane)
			continue
		}
		if f.workspaceGone(pane) {
			continue
		}
		// Waiting on a background job or a wakeup of its own: it moves
		// itself on.
		if f.waitsOnItself(pane) {
			f.o.Watches.Postpone(pane)
			continue
		}
		since, has := w.Get("activeAt")
		if !has || since == nil {
			since, has = w.Get("startedAt")
		}
		minutes := math.NaN() // Date.now() - undefined
		if has {
			minutes = jsRound((f.now() - jsonx.ToNumber(since)) / 60_000)
		}
		prelim := f.stopOf(w, status)
		if prelim.FailoverSignal != nil {
			if f.handleFailover(pane, w, &prelim) {
				continue
			}
		}
		watch := f.o.Watches.CheckedOn(pane)
		if watch == nil {
			continue
		}
		nudge := float64(StallMS)
		if !nullish(watch, "nudgeMs") {
			nudge = jsonx.ToNumber(watch.Val("nudgeMs"))
		}
		prelim.Watch = watch
		idle := jsMax(minutes, jsRound(nudge/60_000))
		prelim.IdleMinutes = &idle
		onStop(prelim)
	}
}

// jsMax is Math.max(a, b): NaN when either is.
func jsMax(a, b float64) float64 {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.NaN()
	}
	return math.Max(a, b)
}
