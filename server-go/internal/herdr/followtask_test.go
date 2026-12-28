package herdr

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const transportReply = "API Error: Connection dropped (ECONNRESET). Retrying in 5s"

type followFakeTimer struct {
	ms        float64
	fn        func()
	cancelled bool
}

// followRig is a TaskFollow on fakes: a hand-wound clock, its timers, the
// snapshot's statuses and each chat's transcript.
type followRig struct {
	t   *testing.T
	f   *TaskFollow
	dir string
	cwd string

	mu       sync.Mutex
	now      float64
	timers   []*followFakeTimer
	statuses map[string]string
	items    map[string][]any
	screen   string
	reads    int
	sendErr  error
	sent     []string
	stops    []TaskStop
	logs     []string
	online   bool
}

func newFollowRig(t *testing.T) *followRig {
	r := &followRig{t: t, dir: t.TempDir(), now: 1_800_000_000_000, statuses: map[string]string{}, items: map[string][]any{}, online: true}
	r.cwd = filepath.Join(r.dir, "work")
	if err := os.Mkdir(r.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	clock := func() float64 { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	r.f = NewTaskFollow(TaskFollowOptions{
		Watches: NewTaskWatches("", clock, nil),
		Retries: &TransportRetries{},
		OnStop:  func(s TaskStop) { r.mu.Lock(); r.stops = append(r.stops, s); r.mu.Unlock() },
		Snapshot: func() any {
			r.mu.Lock()
			defer r.mu.Unlock()
			var panes []any
			for id, st := range r.statuses {
				p := obj("pane_id", id, "cwd", r.cwd)
				if st != "" {
					p.Set("agent_status", st)
				}
				panes = append(panes, p)
			}
			return obj("panes", panes)
		},
		Online: func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.online },
		PaneSession: func(id string) *jsonx.Object {
			r.mu.Lock()
			defer r.mu.Unlock()
			if _, ok := r.statuses[id]; !ok {
				return nil
			}
			return obj("pane_id", id, "cwd", r.cwd)
		},
		Items: func(id string) ([]any, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			it, ok := r.items[id]
			return it, ok
		},
		ReadScreen: func(string) (string, error) { r.mu.Lock(); defer r.mu.Unlock(); r.reads++; return r.screen, nil },
		SendRetry: func(id string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.sent = append(r.sent, id)
			return r.sendErr
		},
		DataDir: r.dir,
		Now:     clock,
		After: func(ms float64, fn func()) func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			tm := &followFakeTimer{ms: ms, fn: fn}
			r.timers = append(r.timers, tm)
			return func() { r.mu.Lock(); tm.cancelled = true; r.mu.Unlock() }
		},
		Log: func(format string, args ...any) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.logs = append(r.logs, fmt.Sprintf(format, args...))
		},
	})
	return r
}

func (r *followRig) watch(pane string) {
	r.f.o.Watches.Watch(obj("paneId", pane, "threadId", "th", "task", "fix it", "workspace", "ws "+pane, "workspaceId", "w1", "agent", "claude"))
}

func (r *followRig) set(pane, status string, items ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statuses[pane] = status
	r.items[pane] = items
}

func (r *followRig) change(pane, from, to string) {
	r.f.Follow(obj("pane_id", pane, "tab_id", "t", "workspace_id", "w1", "agent", "claude", "title", "x", "from", from, "to", to, "at", r.now))
}

// pending is the timers not yet fired nor cancelled, with their waits.
func (r *followRig) pending() []float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []float64
	for _, tm := range r.timers {
		if !tm.cancelled && tm.fn != nil {
			out = append(out, tm.ms)
		}
	}
	return out
}

// fire runs the oldest pending timer, which must wait ms.
func (r *followRig) fire(ms float64) {
	r.t.Helper()
	r.mu.Lock()
	var tm *followFakeTimer
	for _, x := range r.timers {
		if !x.cancelled && x.fn != nil {
			tm = x
			break
		}
	}
	if tm == nil {
		r.mu.Unlock()
		r.t.Fatalf("no timer to fire (want one of %v ms)", ms)
	}
	fn := tm.fn
	tm.fn = nil
	r.mu.Unlock()
	if tm.ms != ms {
		r.t.Fatalf("timer waits %v ms, want %v", tm.ms, ms)
	}
	fn()
}

func (r *followRig) takeStops() []TaskStop {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stops
	r.stops = nil
	return s
}

func (r *followRig) takeLogs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.logs
	r.logs = nil
	return l
}

func (r *followRig) jsonl() []string {
	b, err := os.ReadFile(filepath.Join(r.dir, "transport-retries.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func assistantSaid(text string) any { return obj("kind", "assistant", "text", text) }

func TestTaskFollowStop(t *testing.T) {
	r := newFollowRig(t)
	r.watch("p1")
	r.set("p1", "done", obj("kind", "user", "text", "go"), assistantSaid("  All set.  "))

	r.change("p2", "working", "done") // not followed
	if p := r.pending(); len(p) != 0 {
		t.Fatalf("an unfollowed chat got timers %v", p)
	}
	r.change("p1", "working", "done")
	r.change("p1", "done", "done") // not a stop: the settle timer goes
	if p := r.pending(); len(p) != 0 {
		t.Fatalf("timers %v after a non-stop", p)
	}
	r.change("p1", "working", "done")
	r.change("p1", "working", "done") // a second stop replaces the first
	if p := r.pending(); len(p) != 1 || p[0] != SettleMS {
		t.Fatalf("pending %v, want one settle", p)
	}
	r.fire(SettleMS)
	stops := r.takeStops()
	if len(stops) != 1 {
		t.Fatalf("stops %d", len(stops))
	}
	s := stops[0]
	if s.Status != "done" || s.LastReply != "All set." || s.Question != "" || s.Prompt != nil || s.TransportError != nil || s.IdleMinutes != nil {
		t.Fatalf("stop %+v", s)
	}
	if got := jsonx.ToNumber(s.Watch.Val("stops")); got != 1 {
		t.Fatalf("stops counted %v", got)
	}
	if r.reads != 0 {
		t.Fatal("the screen was read for a plain stop")
	}
	if l := r.takeLogs(); len(l) != 0 || r.jsonl() != nil {
		t.Fatalf("retry log %v", l)
	}

	// Moved on before it settled: the status no longer matches.
	r.change("p1", "working", "idle")
	r.set("p1", "working")
	r.fire(SettleMS)
	if s := r.takeStops(); len(s) != 0 {
		t.Fatalf("a stale stop was handed on: %+v", s)
	}
	// Working again cancels the settle.
	r.change("p1", "working", "done")
	r.change("p1", "done", "working")
	if p := r.pending(); len(p) != 0 {
		t.Fatalf("timers %v after working again", p)
	}
	// Closed before it settled.
	r.change("p1", "working", "done")
	r.mu.Lock()
	delete(r.statuses, "p1")
	r.mu.Unlock()
	r.fire(SettleMS)
	if s := r.takeStops(); len(s) != 0 {
		t.Fatal("a closed chat's stop was handed on")
	}
}

func TestTaskFollowBlocked(t *testing.T) {
	r := newFollowRig(t)
	r.watch("p1")
	r.screen = " Do you want to proceed?\n ❯ 1. Yes\n   2. Yes, and don't ask again for this command\n   3. No, and tell Claude what to do differently (esc)\n"
	// Blocked is never retried, even on a transport error.
	r.set("p1", "blocked", assistantSaid(transportReply))
	r.change("p1", "working", "blocked")
	r.fire(SettleMS)
	stops := r.takeStops()
	if len(stops) != 1 || stops[0].Status != "blocked" || stops[0].TransportError != nil {
		t.Fatalf("stops %+v", stops)
	}
	want := parsePrompt(r.screen)
	if want == nil || !reflect.DeepEqual(stops[0].Prompt, want) {
		t.Fatalf("prompt %+v, want %+v", stops[0].Prompt, want)
	}
	if r.reads != 1 || len(r.takeLogs()) != 0 {
		t.Fatalf("reads %d", r.reads)
	}
	// Without a transcript the stop still goes, with what the screen says.
	r.mu.Lock()
	delete(r.items, "p1")
	r.mu.Unlock()
	r.change("p1", "blocked", "working")
	r.change("p1", "working", "blocked")
	r.fire(SettleMS)
	if s := r.takeStops(); len(s) != 1 || s[0].LastReply != "" || s[0].Prompt == nil {
		t.Fatalf("stops %+v", s)
	}
}

func TestTaskFollowWorkspaceGone(t *testing.T) {
	r := newFollowRig(t)
	r.watch("p1")
	r.set("p1", "done", assistantSaid("done"))
	if err := os.Remove(r.cwd); err != nil {
		t.Fatal(err)
	}
	r.change("p1", "working", "done")
	r.fire(SettleMS)
	if s := r.takeStops(); len(s) != 0 {
		t.Fatal("a chat whose folder is gone was handed on")
	}
	if r.f.o.Watches.Get("p1") != nil {
		t.Fatal("its watch stayed")
	}
}

// A chat in WSL works in /home/u/app, which Windows doesn't have: its watch
// ended the first time it stopped, and "done" was never told (krin).
func TestTaskFollowFolderOnAnotherMachine(t *testing.T) {
	for _, pane := range []string{"hc:wsl-ubuntu/t1", "hc:devbox/t4"} {
		r := newFollowRig(t)
		r.watch(pane)
		r.set(pane, "done", assistantSaid("All done."))
		if err := os.Remove(r.cwd); err != nil {
			t.Fatal(err)
		}
		r.change(pane, "working", "done")
		r.fire(SettleMS)
		if s := r.takeStops(); len(s) != 1 || s[0].LastReply != "All done." {
			t.Fatalf("%s: stops %+v", pane, s)
		}
		if r.f.o.Watches.Get(pane) == nil {
			t.Fatalf("%s: its watch ended", pane)
		}
	}
}

func TestFolderGone(t *testing.T) {
	here := t.TempDir()
	gone := filepath.Join(here, "gone")
	for _, c := range []struct {
		pane, cwd string
		want      bool
	}{
		{"hc:t1", here, false},
		{"hc:t1", gone, true},
		{"w1:p1", gone, true},
		{"hc:wsl-ubuntu/t1", gone, false},
		{"hc:t1", "", false},
		{"hc:t1", "not/absolute", false},
		{"hc:t1", `\\wsl.localhost\Ubuntu\home\u\app`, false},
	} {
		if got := folderGone(c.pane, c.cwd); got != c.want {
			t.Errorf("folderGone(%q, %q) = %v", c.pane, c.cwd, got)
		}
	}
}

func TestTaskFollowTransportRetries(t *testing.T) {
	r := newFollowRig(t)
	r.watch("p1")
	at := time.UnixMilli(int64(r.now)).UTC().Format("2006-01-02T15:04:05.000Z")
	errJSON := jsonx.MarshalString(transportReply)
	stop := func() {
		r.t.Helper()
		r.set("p1", "done", assistantSaid(transportReply))
		r.change("p1", "working", "done")
		r.fire(SettleMS)
	}

	stop()
	if s := r.takeStops(); len(s) != 0 {
		t.Fatalf("a transport stop was handed on before its retries: %+v", s)
	}
	if l := r.takeLogs(); len(l) != 1 || l[0] != "[HerdrRetry] p1 attempt 1/5 in 2s: scheduled ("+transportReply+")" {
		t.Fatalf("log %q", l)
	}
	if got, want := r.jsonl(), []string{`{"at":"` + at + `","pane":"p1","workspace":"ws p1","attempt":1,"delayMs":2000,"error":` + errJSON + `,"outcome":"scheduled"}`}; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("jsonl\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	r.fire(2_000)
	if len(r.sent) != 1 || r.sent[0] != "p1" {
		t.Fatalf("sent %v", r.sent)
	}
	if l := r.takeLogs(); len(l) != 1 || l[0] != "[HerdrRetry] p1 attempt 1/5: sent" {
		t.Fatalf("log %q", l)
	}
	if l := r.jsonl(); l[1] != `{"at":"`+at+`","pane":"p1","workspace":"ws p1","attempt":1,"outcome":"sent"}` {
		t.Fatalf("jsonl %s", l[1])
	}

	// Each stop after waits longer; working again cancels the one pending.
	r.change("p1", "done", "working")
	stop()
	if p := r.pending(); len(p) != 1 || p[0] != 5_000 {
		t.Fatalf("pending %v", p)
	}
	r.takeLogs()
	r.change("p1", "done", "working")
	if p := r.pending(); len(p) != 0 {
		t.Fatalf("pending %v after working again", p)
	}
	if l := r.takeLogs(); len(l) != 1 || l[0] != "[HerdrRetry] p1 attempt 2/5: cancelled: working again" {
		t.Fatalf("log %q", l)
	}

	// A failed send counts as a try: the next is scheduled at once.
	stop() // attempt 3, 15 s
	r.takeLogs()
	r.sendErr = errors.New("the pane is gone")
	r.fire(15_000)
	if l := r.takeLogs(); len(l) != 2 || l[0] != "[HerdrRetry] p1 attempt 3/5: send failed: the pane is gone" || l[1] != "[HerdrRetry] p1 attempt 4/5 in 30s: scheduled ("+transportReply+")" {
		t.Fatalf("log %q", l)
	}
	r.sendErr = nil
	r.fire(30_000)
	stop() // attempt 5, 60 s
	r.fire(60_000)
	r.takeLogs()
	// Used up: the user is told.
	stop()
	stops := r.takeStops()
	if len(stops) != 1 || stops[0].TransportError == nil || stops[0].TransportError.Retries != 5 || stops[0].TransportError.Error != transportReply {
		t.Fatalf("stops %+v", stops)
	}
	if l := r.takeLogs(); len(l) != 1 || l[0] != "[HerdrRetry] p1 attempt 5/5: gave up: the user is told ("+transportReply+")" {
		t.Fatalf("log %q", l)
	}
	jl := r.jsonl()
	if last := jl[len(jl)-1]; last != `{"at":"`+at+`","pane":"p1","workspace":"ws p1","attempt":5,"error":`+errJSON+`,"outcome":"gave up: the user is told"}` {
		t.Fatalf("jsonl %s", last)
	}
	// The count starts again.
	stop()
	if p := r.pending(); len(p) != 1 || p[0] != 2_000 {
		t.Fatalf("pending %v after giving up", p)
	}
}

func TestTaskFollowRetrySkipped(t *testing.T) {
	r := newFollowRig(t)
	r.watch("p1")
	cases := []struct {
		name  string
		setup func()
		want  string
		reset bool
	}{
		{"blocked", func() { r.set("p1", "blocked") }, "skipped: blocked", true},
		{"working", func() { r.set("p1", "working") }, "skipped: working", false},
		{"closed", func() { r.mu.Lock(); delete(r.statuses, "p1"); r.mu.Unlock() }, "skipped: closed", true},
		{"unfollowed", func() { r.f.o.Watches.Unwatch("p1") }, "skipped: no longer followed", false},
	}
	for _, c := range cases {
		r.watch("p1")
		r.f.o.Retries.Reset("p1")
		r.set("p1", "done", assistantSaid(transportReply))
		r.change("p1", "working", "done")
		r.fire(SettleMS)
		r.takeLogs()
		c.setup()
		r.fire(2_000)
		if l := r.takeLogs(); len(l) != 1 || l[0] != "[HerdrRetry] p1 attempt 1/5: "+c.want {
			t.Fatalf("%s: log %q", c.name, l)
		}
		if got := r.f.o.Retries.Attempts("p1"); (got == 0) != c.reset {
			t.Fatalf("%s: attempts %d after", c.name, got)
		}
		if len(r.sent) != 0 {
			t.Fatalf("%s: sent %v", c.name, r.sent)
		}
	}
	// Unfollowed, the log line has no workspace.
	jl := r.jsonl()
	if last := jl[len(jl)-1]; !strings.Contains(last, `"workspace":null,"attempt":1,"outcome":"skipped: no longer followed"}`) {
		t.Fatalf("jsonl %s", last)
	}
}

func TestTaskFollowCheckIdle(t *testing.T) {
	r := newFollowRig(t)
	for _, p := range []string{"p1", "p2", "p3", "p4"} {
		r.watch(p)
	}
	r.set("p1", "done", assistantSaid("finished"))
	r.set("p2", "working")
	r.set("p4", "idle", assistantSaid("bye"))

	// Offline, or without a snapshot: nothing is checked.
	r.online = false
	r.now += StallMS + 1
	r.f.CheckIdle()
	if len(r.takeStops()) != 0 || r.f.o.Watches.Get("p3") == nil {
		t.Fatal("checked while offline")
	}
	r.online = true

	r.now += 7 * 60_000 // 37 minutes since they were sent
	r.f.CheckIdle()
	stops := r.takeStops()
	if len(stops) != 2 {
		t.Fatalf("stops %+v", stops)
	}
	for _, s := range stops {
		if s.IdleMinutes == nil || *s.IdleMinutes != 37 {
			t.Fatalf("idle %+v", s)
		}
	}
	if stops[0].LastReply != "finished" || stops[1].LastReply != "bye" {
		t.Fatalf("stops %+v", stops)
	}
	if r.f.o.Watches.Get("p3") != nil {
		t.Fatal("a closed chat stayed followed")
	}
	if w := r.f.o.Watches.Get("p2"); w == nil || jsonx.ToNumber(w.Val("activeAt")) != r.now {
		t.Fatalf("a working chat was not marked active: %v", w)
	}
	// Checked on once per idle stretch.
	r.f.CheckIdle()
	if s := r.takeStops(); len(s) != 0 {
		t.Fatalf("checked twice: %+v", s)
	}
	// Math.max keeps a NaN (a watch with no times).
	if got := jsMax(math.NaN(), 3); !math.IsNaN(got) {
		t.Fatal("jsMax keeps NaN")
	}
}

func TestTaskFollowMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"if (!onStop || !this.watches.get(change.pane_id)) return;",
		"this.logTransportRetry(change.pane_id, { attempt: this.transportRetries.attempts(change.pane_id), outcome: 'cancelled: working again' });",
		"if (!isStop(change.from, change.to)) return;",
		"void this.taskStopped(change.pane_id, change.to).then(stop => stop && onStop(stop));",
		"}, SETTLE_MS)",
		"if (this.paneStatus(paneId) !== status) return null;",
		"if (this.workspaceGone(paneId)) return null;",
		"if (status !== 'blocked') {",
		"const step = this.transportRetries.onStop(paneId, await this.lastReplyOf(paneId));",
		"this.logTransportRetry(paneId, { attempt: step.giveUp.retries, error: step.giveUp.error, outcome: 'gave up: the user is told' });",
		"this.logTransportRetry(paneId, { attempt, delayMs, error, outcome: 'scheduled' });",
		"if (!this.watches.get(paneId)) return this.logTransportRetry(paneId, { attempt, outcome: 'skipped: no longer followed' });",
		"if (status === null || status === 'working' || status === 'blocked') {",
		"if (status !== 'working') this.transportRetries.reset(paneId);",
		"return this.logTransportRetry(paneId, { attempt, outcome: `skipped: ${status ?? 'closed'}` });",
		"{ text: '继续', pane: paneId }",
		"this.logTransportRetry(paneId, { attempt, outcome: 'sent' });",
		"void this.taskStopped(paneId, status).then(stop => stop && onStop?.(stop));",
		"const line = { at: new Date().toISOString(), pane: paneId, workspace: watch?.workspace ?? null, ...entry };",
		"`[HerdrRetry] ${paneId} attempt ${entry.attempt}/${MAX_TRANSPORT_RETRIES}${entry.delayMs !== undefined ? ` in ${entry.delayMs / 1_000}s` : ''}: ${entry.outcome}${entry.error ? ` (${entry.error.slice(0, 120)})` : ''}`",
		"fs.appendFileSync(path.join(this.options.dataDir, 'transport-retries.jsonl'), `${JSON.stringify(line)}\\n`);",
		"if (!onStop || !this.hub.isOnline() || !this.hub.currentSnapshot()) return;",
		"for (const w of this.watches.idle()) {",
		"this.watches.unwatch(w.paneId); // the chat closed",
		"if (await this.waitsOnItself(w.paneId)) {",
		"const minutes = Math.round((Date.now() - (w.activeAt ?? w.startedAt)) / 60_000);",
		"onStop({ ...(await this.stopOf(watch, status)), idleMinutes: Math.max(minutes, Math.round((watch.nudgeMs ?? STALL_MS) / 60_000)) });",
		"const cwd = p?.foreground_cwd || p?.cwd;",
		"if (!cwd || machineOf(fromCoreId(paneId)) || !path.isAbsolute(cwd) || /^[\\\\/]{2}wsl(\\.localhost|\\$)[\\\\/]/i.test(cwd)) return false;",
		"if (fs.existsSync(cwd)) return false;",
		"return pane ? pane.agent_status || 'unknown' : null;",
		"if (status === 'blocked' || question) {",
		"const screen = await this.call('pane.read', { pane_id: paneId, source: 'visible', format: 'text' }, 3_000)",
		"return { watch, status, lastReply: lastReply(items), question, prompt };",
		"if (options.onTaskStopped) setInterval(() => void this.checkIdle(), 5 * 60_000).unref();",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}
