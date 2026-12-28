package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The runtime's sweep is the SleepSweep over its own parts: the archive's
// settings, the follows, the panes in use, the restarts, and the
// question and loop checks read from the pane's chat.
func TestRuntimeSleepSweep(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	conf := filepath.Join(home, ".claude")
	transcript := filepath.Join(conf, "projects", "-w", rtSession+".jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	const asked = `{"type":"user","uuid":"u1","timestamp":"2027-01-15T08:00:00.000Z","cwd":"/w","message":{"role":"user","content":"pick one"}}
{"type":"assistant","uuid":"a1","timestamp":"2027-01-15T08:00:01.000Z","cwd":"/w","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"AskUserQuestion","input":{"questions":[]}}]}}
`
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(transcript, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(asked)
	snap := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w1:p3","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w3"}]}`)
	old := &rbOld{fakeBackend: snapsClient(snap)}
	old.answer = func(string, any) (any, error) { return obj("ok", true), nil }
	const now = 1_800_000_000_000
	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             old,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return now },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) { t.Error("killed") }
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()
	w := r.Sweeper
	if w == nil || w.Calls != r.Calls || w.SpawnedFile != filepath.Join(dir, "spawned-chats.json") {
		t.Fatal("no sweep on the runtime")
	}

	// The archive's settings.
	if p := w.Prefs(); p != (SleepPrefs{SleepEnabled: true, SleepMinutes: 30, ReapEnabled: true, ReapMinutes: 10}) {
		t.Fatal(p)
	}
	r.Archive.SetSettings(obj("sleep_enabled", false, "reap_minutes", 5.0))
	if p := w.Prefs(); p.SleepEnabled || p.ReapMinutes != 5 {
		t.Fatal(p)
	}

	// The follows: when one began and last moved.
	if w.Follow("w1:p1") != nil {
		t.Fatal("followed")
	}
	r.Watches.Watch(obj("paneId", "w1:p1", "threadId", "th", "task", "x", "workspace", "w", "workspaceId", "w1", "agent", "claude"))
	if f := w.Follow("w1:p1"); f == nil || f.StartedAt != now || f.ActiveAt == nil || *f.ActiveAt != now {
		t.Fatal(f)
	}

	// The panes in use.
	if w.Restarting("w1:p1") || w.Viewed("w1:p1") || w.Closing("w1:p1") || w.AtTerminal("w1:p1") {
		t.Fatal("in use")
	}
	r.setRestarting("w1:p1", true)
	leave := r.Use.Viewing("w1:p1")
	r.Use.SetClosing("w1:p1", true)
	r.Use.Typed("w1:p1")
	if !w.Restarting("w1:p1") || !w.Viewed("w1:p1") || !w.Closing("w1:p1") || !w.AtTerminal("w1:p1") {
		t.Fatal("not in use")
	}
	leave()
	r.Use.SetClosing("w1:p1", false)
	r.setRestarting("w1:p1", false)
	st, _ := os.Stat(transcript)
	if at, ok := w.LastActive(jobj(t, `{"pane_id":"w1:p1","agent":"claude"}`)); !ok || at < float64(st.ModTime().UnixMilli()) {
		t.Fatal(at, ok)
	}

	// Its own transcript settles it while that is new. Once it is old, only
	// the files its subagents write beside it say whether it is in use.
	p1 := jobj(t, `{"pane_id":"w1:p1","agent":"claude"}`)
	r.Use.ForgetUse("w1:p1")
	wrote := func(file string, minutesAgo int64) {
		t.Helper()
		at := time.UnixMilli(now - minutesAgo*60_000)
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-1.jsonl")
	os.MkdirAll(filepath.Dir(sub), 0o755)
	os.WriteFile(sub, []byte("{}\n"), 0o644)
	wrote(sub, 2)
	wrote(transcript, 10)
	if !w.UsedWithin(p1, 30*60_000) || w.UsedWithin(p1, 5*60_000) {
		t.Fatal("used within, by its transcript")
	}
	if at, ok := w.LastActive(p1); !ok || at != now-2*60_000 {
		t.Fatal("last active, by its subagent", at, ok)
	}
	r.Use.Viewing("w1:p1")()
	if !w.UsedWithin(p1, 5*60_000) {
		t.Fatal("used within, just looked at")
	}
	if w.UsedWithin(jobj(t, `{"pane_id":"w9:p9","agent":"claude"}`), 30*60_000) {
		t.Fatal("used within, with no transcript")
	}

	// A question still open keeps the agent; answered, it doesn't.
	if !w.WaitsOnAnswer("w1:p1") || w.WaitsOnAnswer("w1:p3") || w.WaitsOnAnswer("w9:p9") {
		t.Fatal("waits on answer")
	}
	write(asked + `{"type":"user","uuid":"u2","timestamp":"2027-01-15T08:00:02.000Z","cwd":"/w","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"A"}]}}
`)
	if w.WaitsOnAnswer("w1:p1") {
		t.Fatal("still waits once answered")
	}
	if w.GoesOn("w1:p1") || w.GoesOn("w1:p3") {
		t.Fatal("goes on with no loop or goal")
	}

	// The sweep's switch: off, nothing.
	r.Archive.SetSettings(obj("sleep_enabled", false, "reap_enabled", false))
	if n := w.Sweep(); n != 0 {
		t.Fatal(n)
	}
	if n := w.NoteExits(); n != 0 {
		t.Fatal(n)
	}
	for _, c := range old.calls() {
		if !strings.HasPrefix(c, "pane.") {
			t.Error("called", c)
		}
	}
}

// A session's server sweeps nothing (its herdr is another Alma's), and
// ALMA_HERDR_SLEEP=0 turns the sweep off (the restore and the move of
// settled chats stay).
func TestRuntimeSleepIntervals(t *testing.T) {
	for _, c := range []struct {
		session, env string
		want         int
	}{{"", "", 4}, {"", "0", 2}, {"s1", "", 0}} {
		timers := &runtimeTimers{}
		r := NewRuntime(RuntimeOptions{
			DataDir:         t.TempDir(),
			Old:             &rbOld{fakeBackend: snapsClient(jobj(t, `{"panes":[]}`))},
			NoCore:          true,
			Session:         c.session,
			Hub:             HerdrHubOptions{Present: func(string) bool { return false }, Home: t.TempDir(), Clock: newFakeClock()},
			After:           timers.after,
			Every:           timers.everyMs,
			Getenv:          func(k string) string { return map[string]string{"ALMA_HERDR_SLEEP": c.env}[k] },
			Home:            t.TempDir(),
			Lsof:            noLsof,
			ClaudeProcesses: noClaudes,
			ClaudeDirs:      func() []string { return nil },
			CodexHomes:      func() []string { return nil },
			Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
		})
		r.Start()
		timers.mu.Lock()
		got := len(timers.every)
		timers.mu.Unlock()
		r.Stop()
		if got != c.want {
			t.Errorf("%+v: %d intervals", c, got)
		}
	}
}

func TestRuntimeSleepNodeSource(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"if (!session && process.env.ALMA_HERDR_SLEEP !== '0') setInterval(() => void this.sweepSleep(), 60_000).unref();",
		"this.exits = new AgentExits(session ? null : path.join(options.dataDir, 'agents-seen.json'));",
		"if (!session && process.env.ALMA_HERDR_SLEEP !== '0') setInterval(() => void this.noteAgentExits(), 5_000).unref();",
		"this.spawnedFile = path.join(options.dataDir, SPAWNED_FILE);",
		"return waitsOnAnswer(found.transcript.readBefore(-1, 60).items);",
		"followed: (id: string) => !!this.watches.get(id),",
		"lastActive: p => this.lastActive(p),",
		"void svc.sweepSleep();",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}
