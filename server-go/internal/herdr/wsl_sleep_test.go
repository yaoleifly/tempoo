package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Discord (krin): chats in WSL never went to sleep. A distro is one of hc's
// machines, and "chats on another computer stay awake" took it for another
// computer; the memory its agents hold is this one's.

func wslSleepCalls(t *testing.T, ps string) (*SleepCalls, *[]string) {
	t.Helper()
	wsl, mini := coreID("wsl-ubuntu/t4"), coreID("mini/t2")
	pane := func(id string) any {
		return obj("pane_id", id, "tab_id", id, "workspace_id", "w", "agent", "claude", "agent_status", "idle",
			"agent_session", obj("agent", "claude", "kind", "id", "value", "s1"))
	}
	snap := obj("workspaces", []any{}, "panes", []any{pane(wsl), pane(mini)})
	var asked []string
	quit := false
	core := &wslCore{wsl: map[string]bool{"wsl-ubuntu": true}}
	core.crCore = crCore{c: jsonx.NewObject(), record: func(...any) {}, answer: func(method string) (any, error) {
		asked = append(asked, method)
		switch method {
		case "pane.get":
			p := objOf(pane(wsl))
			if quit {
				p.Set("agent", nil)
			}
			return obj("pane", p), nil
		case "pane.process_info":
			group := 200.0
			if quit {
				group = 100
			}
			return obj("process_info", obj("shell_pid", 100.0, "foreground_process_group_id", group, "foreground_processes",
				[]any{obj("pid", group, "argv", []any{"claude", "--model", "opus"}, "cwd", "/home/me/work")})), nil
		case "pane.send_keys":
			quit = true
		}
		return obj("ok", true), nil
	}}
	r := NewCallRouter(t.TempDir(),
		func(method string, _ any, _ time.Duration) (any, error) {
			return nil, errors.New("the old herdr was asked " + method)
		},
		core,
		func() (bool, bool) { return false, true },
		func() *jsonx.Object { return snap },
		func() {},
	)
	return &SleepCalls{
		Router: r,
		Asleep: NewHerdrSleep(filepath.Join(t.TempDir(), "sleeping.json"), nil),
		Kick:   func() {},
		Now:    func() float64 { return 1e12 },
		Pause:  func(int) {},
		Logf:   func(string, ...any) {},
		Kill:   func(pid float64, sig string) { t.Error("killed", pid, sig) },
		Ps:     func() string { t.Error("this computer's processes were read"); return "" },
		MachinePs: func(machine string) string {
			if machine != "wsl-ubuntu" {
				t.Error("asked", machine)
			}
			return ps
		},
	}, &asked
}

func TestWslChatsSleep(t *testing.T) {
	wsl, mini := coreID("wsl-ubuntu/t4"), coreID("mini/t2")

	s, asked := wslSleepCalls(t, "  200   100      05:00 claude --model opus\n")
	if err := s.SleepPane(mini); err == nil || !strings.Contains(err.Error(), "another computer") {
		t.Fatal("another computer's chat:", err)
	}
	if len(*asked) != 0 {
		t.Fatal("asked", *asked)
	}
	if err := s.SleepPane(wsl); err != nil {
		t.Fatal(err)
	}
	e := s.Asleep.Get(wsl)
	if e == nil || e.Val("asleep") != true || e.Val("cwd") != "/home/me/work" || jsonx.MarshalString(e.Val("args")) != `["--model","opus"]` {
		t.Fatal(jsonx.MarshalString(e))
	}

	// What the agent left running is seen in the distro's own list.
	s, _ = wslSleepCalls(t, "  200   100      05:00 claude --model opus\n  300   200      04:00 node server.js\n")
	if err := s.SleepPane(wsl); err == nil || !strings.Contains(err.Error(), "node server.js") {
		t.Fatal("a chat with a server left running:", err)
	}
	if s.Asleep.Has(wsl) {
		t.Fatal("asleep")
	}
}

// The copy of a WSL chat's transcript only moves on when somebody looks:
// the sweep brings it up to date before it takes the chat for idle.
func TestWslChatIsReadBeforeItIsIdle(t *testing.T) {
	home := t.TempDir()
	wsl, local := coreID("wsl-ubuntu/t4"), coreID("t1")
	snap := obj("panes", []any{obj("pane_id", wsl, "agent", "claude", "agent_status", "idle",
		"agent_session", obj("agent", "claude", "kind", "id", "value", "s1"))})
	now := time.Now()
	r := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(), Old: &rbOld{fakeBackend: snapsClient(snap)}, NoCore: true,
		Hub:    HerdrHubOptions{Present: func(string) bool { return false }, Home: home, Clock: newFakeClock()},
		Now:    func() float64 { return float64(now.UnixMilli()) },
		Getenv: func(string) string { return "" }, Home: home, Lsof: noLsof, ClaudeProcesses: noClaudes,
		ClaudeDirs: func() []string { return nil }, CodexHomes: func() []string { return nil },
		Finders: func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	core := &wslCore{wsl: map[string]bool{"wsl-ubuntu": true}}
	r.Router.Core = core
	copied := filepath.Join(home, "mirror", "s1.jsonl")
	os.MkdirAll(filepath.Dir(copied), 0o755)
	looks, grown := 0, true
	r.Transcripts.o.Remote = r.Router.remoteAddress
	r.Transcripts.o.PaneSession = func(id string) *jsonx.Object {
		if id == wsl {
			return objOf(asAnyList(snap.Val("panes"))[0])
		}
		return nil
	}
	r.Transcripts.o.RemoteTranscript = func(address, agent, session string) (string, string, error) {
		looks++
		if grown {
			os.WriteFile(copied, []byte("{}\n"), 0o644)
			os.Chtimes(copied, now, now)
			grown = false
		}
		return copied, "/home/me", nil
	}
	p := obj("pane_id", wsl, "agent", "claude")
	near := func(at float64, want time.Time) bool {
		return at > float64(want.UnixMilli())-1500 && at < float64(want.UnixMilli())+1500
	}

	// Never looked at: the wait begins with this look.
	if at, ok := r.sweepLastActive(p); !ok || looks != 1 || !near(at, now) {
		t.Fatal(at, ok, looks)
	}
	// Used a moment ago: no need to look again.
	start := now
	now = now.Add(5 * time.Minute)
	if at, ok := r.sweepLastActive(p); !ok || looks != 1 || !near(at, start) {
		t.Fatal(at, ok, looks)
	}
	// Idle for the whole wait, going by the copy: it is brought up to date,
	// and nothing new came.
	now = now.Add(40 * time.Minute)
	if at, ok := r.sweepLastActive(p); !ok || looks != 2 || !near(at, start) {
		t.Fatal(at, ok, looks)
	}
	// It went on in the meantime.
	grown = true
	if at, ok := r.sweepLastActive(p); !ok || looks != 3 || !near(at, now) {
		t.Fatal(at, ok, looks)
	}
	// This computer's own chats are read as before.
	if _, ok := r.sweepLastActive(obj("pane_id", local, "agent", "claude")); ok || looks != 3 {
		t.Fatal(ok, looks)
	}

	// A distro that isn't up shows no pane: its sleeping chats aren't closed.
	other := coreID("wsl-ubuntu/t9")
	if !r.unseenMachine(map[string]bool{local: true})(wsl) {
		t.Error("a distro that isn't up: its chats count as closed")
	}
	if r.unseenMachine(map[string]bool{other: true})(wsl) {
		t.Error("the distro is up without the chat: it is closed")
	}
	if r.unseenMachine(map[string]bool{other: true})(local) {
		t.Error("this computer's chat")
	}
}
