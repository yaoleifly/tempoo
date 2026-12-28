package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestOldHerdrPanePermissionAfterRestart: Alma started again knows no hint of
// what an old herdr's agent was started with, but its command line says so
// (Discord: 尉迟恭).
func TestOldHerdrPanePermissionAfterRestart(t *testing.T) {
	leader := func(argv ...any) *jsonx.Object {
		return obj("shell_pid", 10.0, "foreground_process_group_id", 20.0,
			"foreground_processes", []any{obj("pid", 20.0, "argv", argv), obj("pid", 21.0, "argv", []any{"rg", "--yolo"})})
	}
	clock := 1_000_000.0
	reads := make(chan struct{}, 10)
	var proc *jsonx.Object
	var procErr error
	rt := &Runtime{o: RuntimeOptions{Home: t.TempDir(), Now: func() float64 { return clock }}}
	rt.PaneProcess = func(string) (*jsonx.Object, error) {
		defer func() { reads <- struct{}{} }()
		return proc, procErr
	}
	settled := func(pane string) {
		t.Helper()
		select {
		case <-reads:
		case <-time.After(5 * time.Second):
			t.Fatal("the pane's processes were not asked for")
		}
		for i := 0; ; i++ {
			rt.holdMu.Lock()
			reading := rt.argvPerms[pane].reading
			rt.holdMu.Unlock()
			if !reading {
				return
			}
			if i > 5000 {
				t.Fatal("still reading")
			}
			time.Sleep(time.Millisecond)
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case <-reads:
			t.Fatal("asked for the pane's processes again")
		case <-time.After(30 * time.Millisecond):
		}
	}
	pane := func(agent, session string) *jsonx.Object {
		return obj("pane_id", "w1:p1", "agent", agent, "agent_session", obj("agent", agent, "kind", "id", "value", session))
	}
	mode := func(p *jsonx.Object, want string) {
		t.Helper()
		if got := rt.panePermissionMode("w1:p1", p); got != want {
			t.Fatalf("mode = %q, want %q", got, want)
		}
	}

	proc = leader("agy", "--dangerously-skip-permissions", "--resume", "s1")
	agy := pane("agy", "s1")
	mode(agy, PermissionModeAsk) // never waits for the answer
	settled("w1:p1")
	mode(agy, PermissionModeBypass)
	quiet() // it stands for a while

	// A tool in front, or no answer, says nothing about the agent.
	clock += argvPermTTL
	proc = leader("bash", "-c", "ls")
	mode(agy, PermissionModeBypass)
	settled("w1:p1")
	mode(agy, PermissionModeBypass)
	clock += argvPermTTL
	procErr = errors.New("gone")
	mode(agy, PermissionModeBypass)
	settled("w1:p1")
	mode(agy, PermissionModeBypass)
	procErr = nil

	// Started again by hand without the flag.
	clock += argvPermTTL
	proc = leader("agy", "--resume", "s1")
	mode(agy, PermissionModeBypass)
	settled("w1:p1")
	mode(agy, PermissionModeAsk)

	// Another agent in the pane doesn't take the last one's mode.
	proc = leader("node", "/opt/node/bin/codex", "--dangerously-bypass-approvals-and-sandbox", "resume", "s2")
	codex := pane("codex", "s2")
	mode(codex, PermissionModeAsk)
	settled("w1:p1")
	mode(codex, PermissionModeBypass)

	// A switch just made is what counts.
	rt.SetPanePermHint("w1:p1", PermissionModeAsk)
	mode(codex, PermissionModeAsk)
	quiet()

	// herdr-core's panes are read from its terminal list.
	if got := rt.argvPermissionMode("hc:t1", "codex", codex); got != "" {
		t.Fatalf("core pane: %q", got)
	}
	quiet()
}

// TestWakeKeepsPermissionMode: the sleeping entry holds the mode and is put
// away once the agent is back, so the mode is handed on first.
func TestWakeKeepsPermissionMode(t *testing.T) {
	for _, tc := range []struct{ name, entry, want string }{
		{"stored", `"permission_mode":"bypass","args":["--model","m"]`, PermissionModeBypass},
		{"flags only", `"args":["--dangerously-skip-permissions"]`, PermissionModeBypass},
		{"ask", `"permission_mode":"ask"`, PermissionModeAsk},
		{"nothing said", `"args":["--model","m"]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "sleeping.json")
			entry := `{"panes":[{"pane_id":"p1","agent":"agy","agent_session":{"value":"s1"},"cwd":null,"asleep":true,` + tc.entry + `}]}`
			if err := os.WriteFile(file, []byte(entry), 0o644); err != nil {
				t.Fatal(err)
			}
			r := NewCallRouter(dir,
				func(method string, _ any, _ time.Duration) (any, error) {
					if method == "pane.get" {
						return obj("pane", obj("pane_id", "p1", "agent", nil)), nil
					}
					return obj(), nil
				},
				nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return obj() }, func() {})
			asleep := NewHerdrSleep(file, nil)
			got, heldThen := "", ""
			c := &SleepCalls{Router: r, Asleep: asleep, Pause: func(int) {}, Logf: func(string, ...any) {},
				Woken: func(pane, mode string) { got, heldThen = mode, asleep.PermissionMode(pane) }}
			if err := c.WakePane("p1"); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("handed on %q, want %q", got, tc.want)
			}
			if got != "" && heldThen != got {
				t.Fatalf("the sleeping entry said %q as %q was handed on", heldThen, got)
			}
			if m := asleep.PermissionMode("p1"); m != "" {
				t.Fatalf("still asleep with %q", m)
			}
		})
	}
}

// TestWindowsPermissionAfterSwitch: on Windows hc names the shell whatever
// runs in it, and the agent is in a process list read now and then. Neither
// the shell's command line nor a list from before the switch says what the
// agent runs with (alma-releases#1114).
func TestWindowsPermissionAfterSwitch(t *testing.T) {
	now := 1_800_000_000_000.0
	const codex = `C:\Users\me\AppData\Local\Programs\codex\codex.exe`
	list := ""
	asks := 0
	var queue []func()
	src := NewCoreSource(&ccNoClient{}, CoreSourceOptions{
		Home:    t.TempDir(),
		Windows: true,
		Now:     func() float64 { return now },
		Go:      func(f func()) { queue = append(queue, f) },
		Processes: func() (*Processes, error) {
			asks++
			return ParseWindowsProcesses(list), nil
		},
	})
	// The hook's status names the agent all along.
	read := func(want string) {
		t.Helper()
		pane := obj("address", "t1", "pid", 500.0,
			"argv", []any{"pwsh.exe", "-NoLogo"},
			"foreground", obj("pid", 500.0, "name", "pwsh.exe", "argv", []any{"pwsh.exe", "-NoLogo"}),
			"status", obj("app", "codex", "state", "done"))
		src.notePermissionModes([]*jsonx.Object{pane})
		for len(queue) > 0 { // the process list comes after the read
			f := queue[0]
			queue = queue[1:]
			f()
		}
		if got := src.PermissionMode("hc:t1"); got != want {
			t.Fatalf("mode = %q, want %q", got, want)
		}
	}
	list = "500\t1\t1799999900000\tpwsh.exe -NoLogo\n"
	read("") // no agent in the list: the shell says nothing about one
	list += "600\t500\t1799999990000\t" + codex + " resume abc\n"
	now += 6_000
	read("")
	now += 2_000
	read(PermissionModeAsk)

	// Switched to Full access: Codex is started again with the flag.
	now += 2_000
	src.SetStartedPermissionMode("t1", PermissionModeBypass)
	list = "500\t1\t1799999900000\tpwsh.exe -NoLogo\n" +
		"700\t500\t1800000008000\t" + codex + " --dangerously-bypass-approvals-and-sandbox resume abc\n"
	asks = 0
	now += 100
	read(PermissionModeBypass) // the list in hand still had pid 600
	if asks != 1 {
		t.Fatalf("asked for the processes %d times, want 1", asks)
	}
	for range 30 { // and it stays
		now += 2_000
		read(PermissionModeBypass)
	}

	// Started again by hand without it.
	list = "500\t1\t1799999900000\tpwsh.exe -NoLogo\n" +
		"800\t500\t1800000090000\t" + codex + " resume abc\n"
	now += 6_000
	read(PermissionModeBypass)
	now += 2_000
	read(PermissionModeAsk)
}

type ccNoClient struct{}

func (*ccNoClient) Call(string, any, time.Duration) (any, error) { return nil, errors.New("no hc") }
