package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A chat another computer's Alma put to sleep opened here as a terminal:
// herdr-core shows only the shell it left, and which agent and session it
// was is in that computer's own sleeping.json.

// farChatsHC is a core with terminals on box, which take what is typed: an
// Enter wakes a resting one's shell, `claude …` runs it.
type farChatsHC struct {
	*machinesHC
	mu    sync.Mutex
	typed []string
}

func (h *farChatsHC) Observe(string, int, time.Duration) (CoreScreenRead, error) {
	return CoreScreenRead{}, nil
}

func (h *farChatsHC) Call(method string, params any, timeout time.Duration) (any, error) {
	if method == "terminal.read" {
		return obj("text", "can@box app % "), nil
	}
	return h.machinesHC.Call(method, params, timeout)
}

func (h *farChatsHC) Type(terminal, data string, _, _ int, _ time.Duration) error {
	h.mu.Lock()
	h.typed = append(h.typed, terminal+"|"+data)
	h.mu.Unlock()
	h.ccallHC.mu.Lock()
	defer h.ccallHC.mu.Unlock()
	t := h.find(terminal)
	if t == nil {
		return errors.New("no terminal " + terminal)
	}
	switch {
	case data == "\r" && IsRestingTerminal(t):
		t.Set("foreground", obj("name", "zsh", "argv", []any{"/bin/zsh", "-l"}, "pid", 42.0))
	case strings.HasPrefix(data, "claude ") || strings.HasPrefix(data, "'claude' "):
		argv := []any{}
		for _, w := range strings.Fields(strings.TrimRight(data, "\r")) {
			argv = append(argv, strings.Trim(w, "'"))
		}
		t.Set("foreground", obj("name", "claude", "argv", argv, "pid", 43.0))
		t.Set("agent", "claude")
		t.Set("status", obj("state", "idle"))
	}
	return nil
}

func (h *farChatsHC) lines() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.typed...)
}

func (h *farChatsHC) setTerminals(ts ...any) {
	h.ccallHC.mu.Lock()
	defer h.ccallHC.mu.Unlock()
	h.terminals = ts
}

func farTerm(address string, argv ...any) *jsonx.Object {
	name, _ := argv[0].(string)
	return obj("address", address, "state", "live", "cwd", "/w/app", "cols", 80.0, "rows", 24.0, "labels", obj(SpaceLabel, "sp1"), "pid", 41.0,
		"foreground", obj("name", programName(name), "argv", argv, "pid", 42.0, "cwd", "/w/app"))
}

const farRest = "/Users/can/.local/state/alma/herdr/alma-rest.sh"

func farEntry(id, session string, args ...any) *jsonx.Object {
	if args == nil {
		args = []any{}
	}
	return obj("pane_id", id, "tab_id", id, "workspace_id", "w", "agent", "claude",
		"agent_session", obj("source", "herdr:claude", "agent", "claude", "kind", "id", "value", session),
		"args", args, "cwd", "/w/app", "terminal_title", "Fix the login page", "slept_at", 5.0, "asleep", true)
}

// writeFarSleeping writes home's sleeping.json, as the Alma there does.
func writeFarSleeping(t *testing.T, home string, entries ...any) {
	t.Helper()
	dir := filepath.Join(home, ".local", "state", "alma", "herdr")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if entries == nil {
		entries = []any{}
	}
	if err := writeWhole(filepath.Join(dir, "sleeping.json"), "1", jsonx.Marshal(obj("panes", entries))); err != nil {
		t.Fatal(err)
	}
}

type farRig struct {
	t     *testing.T
	hc    *farChatsHC
	src   *CoreSource
	r     *Runtime
	mu    sync.Mutex
	at    float64
	execs int
	down  bool
}

func (g *farRig) now() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.at
}

// read is one read of the core, ms on.
func (g *farRig) read(ms float64) {
	g.t.Helper()
	g.mu.Lock()
	g.at += ms
	g.mu.Unlock()
	if !g.r.Hub.Check() {
		g.t.Fatal("the core doesn't answer")
	}
}

// settle waits out the reads of box under way.
func (g *farRig) settle() {
	g.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		f, running := g.src.Far, false
		f.mu.Lock()
		for _, l := range f.machines {
			running = running || l.running
		}
		f.mu.Unlock()
		if !running {
			return
		}
	}
	g.t.Fatal("box's list is still being read")
}

func (g *farRig) asked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.execs
}

func (g *farRig) setDown(down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down = down
}

// asleep is whether the pane shows as a sleeping chat, given a moment to.
func (g *farRig) asleep(id string, want bool) {
	g.t.Helper()
	var p *jsonx.Object
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if p = g.pane(id); (p.Val("sleeping") == true) == want {
			return
		}
	}
	g.t.Fatalf("%s asleep: want %v: %s", id, want, jsonx.MarshalString(p))
}

func (g *farRig) pane(id string) *jsonx.Object {
	g.t.Helper()
	p := g.r.PaneSession(id)
	if p == nil {
		g.t.Fatalf("no pane %s", id)
	}
	return p
}

// newFarRig is an Alma here, joined to box, whose home is home.
func newFarRig(t *testing.T, home string, terminals ...any) *farRig {
	t.Helper()
	g := &farRig{t: t, at: 1_800_000_000_000}
	mh, _ := newMachinesSource(t, home)
	g.hc = &farChatsHC{machinesHC: mh}
	g.hc.setTerminals(terminals...)
	box := farBox(t, home)
	g.src = NewCoreSource(g.hc, CoreSourceOptions{
		Home:             t.TempDir(),
		AppSocket:        filepath.Join(t.TempDir(), "herdr-app.sock"),
		ClaudeConfigDirs: func() []string { return nil },
		Processes:        func() (*Processes, error) { return nil, errors.New("none") },
		AppRunning:       func() bool { return true },
		Now:              g.now,
		Sleep:            func(ms int) { g.mu.Lock(); g.at += float64(ms); g.mu.Unlock() },
		MirrorDir:        t.TempDir(),
		MachineExec: func(machine, line string, timeoutS int) (MachineResult, error) {
			if strings.Contains(line, "sleeping.json") {
				g.mu.Lock()
				g.execs++
				down := g.down
				g.mu.Unlock()
				if machine != "box" {
					t.Error("asked for the sleeping chats of", machine)
				}
				if down {
					return MachineResult{}, errors.New("box is away")
				}
			}
			return box(machine, line, timeoutS)
		},
	})
	client := NewCoreClient(func() []string { return []string{"/run/hc.sock"} }, "")
	g.r = NewRuntime(RuntimeOptions{
		DataDir:         t.TempDir(),
		Old:             &rbOld{fakeBackend: &fakeBackend{}},
		Core:            CoreBackend{Client: client, Source: g.src},
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == "/run/hc.sock" }, Clock: newFakeClock()},
		Now:             g.now,
		Getenv:          func(string) string { return "" },
		Home:            t.TempDir(),
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
	})
	g.r.Calls.Pause = func(int) {}
	g.r.Calls.Logf = func(string, ...any) {}
	g.r.Hub.Start()
	t.Cleanup(g.r.Hub.Stop)
	return g
}

func TestFarSleepingChatIsAChat(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home,
		farEntry("hc:t1", "11111111-1111-4111-8111-111111111111", "--model", "opus"),
		farEntry("hc:t2", "22222222-2222-4222-8222-222222222222"),
		// Not box's own terminals: a chat of the old herdr, one of a third computer.
		farEntry("w1:p1", "33333333-3333-4333-8333-333333333333"),
		farEntry("hc:mini/t9", "44444444-4444-4444-8444-444444444444"),
	)
	g := newFarRig(t, home,
		farTerm("box/t1", "/bin/sh", farRest, "/bin/zsh", "-l"),
		farTerm("box/t2", "/bin/zsh", "-l"),
		farTerm("box/t3", "/bin/zsh", "-l"),
		farTerm("t1", "/bin/zsh", "-l"),
		farTerm("Ubuntu/t1", "/bin/zsh", "-l"),
	)
	g.read(0)
	for id, session := range map[string]string{"hc:box/t1": "11111111-1111-4111-8111-111111111111", "hc:box/t2": "22222222-2222-4222-8222-222222222222"} {
		p := g.pane(id)
		if p.Val("agent") != "claude" || p.Val("sleeping") != true || p.Val("agent_status") != "idle" ||
			routeField(p, "agent_session", "value") != session || p.Val("terminal_title_stripped") != "Fix the login page" {
			t.Errorf("%s opens as a terminal: %s", id, jsonx.MarshalString(p))
		}
	}
	// A plain shell there, and terminals of the same number here and in a
	// distro, are what they were.
	for _, id := range []string{"hc:box/t3", "hc:t1", "hc:Ubuntu/t1"} {
		if p := g.pane(id); jsonx.Truthy(p.Val("agent")) || p.Val("sleeping") == true {
			t.Errorf("%s isn't asleep: %s", id, jsonx.MarshalString(p))
		}
	}
	// They are box's to keep: nothing is filed here.
	if l := g.r.Sleep.List(); len(l) != 0 {
		t.Errorf("filed here: %s", jsonx.MarshalString(l[0]))
	}
}

func TestMessageWakesFarSleepingChat(t *testing.T) {
	home := farHome(t)
	session := "11111111-1111-4111-8111-111111111111"
	writeFarSleeping(t, home, farEntry("hc:t1", session, "--model", "opus"))
	g := newFarRig(t, home, farTerm("box/t1", "/bin/sh", farRest, "/bin/zsh", "-l"))
	g.read(0)
	if err := g.r.Calls.WakePane("hc:box/t1"); err != nil {
		t.Fatal(err)
	}
	lines := g.hc.lines()
	if len(lines) != 2 || lines[0] != "box/t1|\r" || !strings.HasPrefix(lines[1], "box/t1|") ||
		!strings.Contains(lines[1], session) || !strings.Contains(lines[1], "opus") {
		t.Fatalf("typed %q", lines)
	}
	g.read(2_000)
	if p := g.pane("hc:box/t1"); p.Val("agent") != "claude" || p.Val("sleeping") == true {
		t.Fatalf("still asleep: %s", jsonx.MarshalString(p))
	}
}

const farSession = "11111111-1111-4111-8111-111111111111"

func farShell() *jsonx.Object { return farTerm("box/t1", "/bin/zsh", "-l") }

func farClaude() *jsonx.Object {
	c := farTerm("box/t1", "claude", "--resume", farSession)
	c.Set("agent", "claude")
	c.Set("status", obj("state", "idle"))
	return c
}

// The chat opens on what was said in it, read off its computer.
func TestFarSleepingChatShowsItsConversation(t *testing.T) {
	home := farHome(t)
	dir := filepath.Join(home, ".claude", "projects", "-w-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","uuid":"u1","sessionId":"` + farSession + `","cwd":"/w/app","message":{"role":"user","content":"fix the login page"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, farSession+".jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	g := newFarRig(t, home, farShell())
	g.read(0)
	g.r.Transcripts.Prepare("hc:box/t1")
	found := g.r.Transcripts.For("hc:box/t1")
	if found.Code != "" {
		t.Fatalf("no conversation: %s", found.Code)
	}
	if raw, err := os.ReadFile(found.Path); err != nil || string(raw) != line {
		t.Fatalf("read %q, %v", raw, err)
	}
}

// A chat its computer puts to sleep while it is shown here, and wakes again.
func TestFarChatFallsAsleepAndWakesThere(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home)
	g := newFarRig(t, home, farClaude(), farTerm("box/t2", "/bin/zsh", "-l"))
	g.read(0)
	g.asleep("hc:box/t1", false)
	// Written down as asleep before its terminal is seen without the agent:
	// no wake, so it is asleep as soon as the terminal is.
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	g.read(2_000)
	g.settle()
	g.read(100)
	if p := g.pane("hc:box/t1"); p.Val("agent") != "claude" || p.Val("sleeping") == true {
		t.Fatalf("its agent still runs: %s", jsonx.MarshalString(p))
	}
	g.hc.setTerminals(farShell(), farTerm("box/t2", "/bin/zsh", "-l"))
	g.read(100)
	if p := g.pane("hc:box/t1"); p.Val("sleeping") != true {
		t.Fatalf("a terminal for a moment: %s", jsonx.MarshalString(p))
	}
	// Its agent runs again: awake, whatever the list still says.
	g.hc.setTerminals(farClaude(), farTerm("box/t2", "/bin/zsh", "-l"))
	g.read(2_000)
	g.settle()
	g.asleep("hc:box/t1", false)
	// Off the list, the agent quit for good: a terminal.
	writeFarSleeping(t, home)
	g.hc.setTerminals(farShell(), farTerm("box/t2", "/bin/zsh", "-l"))
	g.read(2_000)
	g.settle()
	g.asleep("hc:box/t1", false)
}

// The list is asked for seldom while nothing changes, and soon once a
// terminal does.
func TestFarSleepReadsAreFew(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	g := newFarRig(t, home, farShell())
	run := func(ms float64) int {
		had := g.asked()
		for i := 0.0; i < ms; i += 2_000 {
			g.read(2_000)
			g.settle()
		}
		return g.asked() - had
	}
	g.read(0)
	run(30_000)
	if n := run(120_000); n < 3 || n > 5 {
		t.Errorf("asked %d times in two quiet minutes", n)
	}
	g.hc.setTerminals(farShell(), farTerm("box/t2", "/bin/zsh", "-l"))
	if n := run(2_000); n != 1 {
		t.Errorf("a new terminal: asked %d times", n)
	}
	// No shell there, nothing to ask.
	g.hc.setTerminals(farClaude())
	if n := run(120_000); n != 0 {
		t.Errorf("asked %d times with every agent running", n)
	}
	// Away: less and less often.
	g.setDown(true)
	g.hc.setTerminals(farShell())
	if n := run(600_000); n < 5 || n > 11 {
		t.Errorf("asked a computer that is away %d times in ten minutes", n)
	}
}

func TestFarSleepOutlivesAFailedRead(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	g := newFarRig(t, home, farShell())
	g.read(0)
	g.asleep("hc:box/t1", true)
	g.setDown(true)
	had := g.asked()
	g.read(40_000)
	g.settle()
	if g.asked() == had {
		t.Fatal("not asked again")
	}
	g.read(2_000)
	g.asleep("hc:box/t1", true)
	// The computer gone, its chats are too, and are read again when it is back.
	g.setDown(false)
	g.hc.setTerminals()
	g.read(2_000)
	if l := g.src.Far.List.List(); len(l) != 0 {
		t.Fatalf("still kept: %s", jsonx.MarshalString(l[0]))
	}
	g.hc.setTerminals(farShell())
	g.read(2_000)
	if p := g.pane("hc:box/t1"); p.Val("sleeping") != true {
		t.Fatalf("back as a terminal: %s", jsonx.MarshalString(p))
	}
}

// A permission mode picked for it here lasts until it is woken, and wakes
// it in that mode.
func TestFarSleepingChatKeepsItsPermissionMode(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	g := newFarRig(t, home, farShell())
	g.read(0)
	if ok, err := g.r.SleepOf("hc:box/t1").SetPermissionMode("hc:box/t1", "bypass"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// Another chat's sleep writes the list again.
	writeFarSleeping(t, home, farEntry("hc:t1", farSession), farEntry("hc:t5", "55555555-5555-4555-8555-555555555555"))
	g.read(40_000)
	g.settle()
	g.read(2_000)
	if p := g.pane("hc:box/t1"); p.Val("sleeping") != true || p.Val("permission_mode") != "bypass" {
		t.Fatalf("lost: %s", jsonx.MarshalString(p))
	}
	if err := g.r.Calls.WakePane("hc:box/t1"); err != nil {
		t.Fatal(err)
	}
	if lines := g.hc.lines(); len(lines) != 1 || !strings.Contains(lines[0], "--dangerously-skip-permissions") {
		t.Fatalf("typed %q", lines)
	}
}

// One on another login of that computer can't be started from here.
func TestFarSleepingChatOnAnotherLoginStaysAsleep(t *testing.T) {
	home := farHome(t)
	writeFarSleeping(t, home, farEntry("hc:t1", farSession))
	shell := farShell()
	shell.Set("labels", obj(SpaceLabel, "sp1", AccountLabel, "work"))
	g := newFarRig(t, home, shell)
	g.read(0)
	err := g.r.Calls.WakePane("hc:box/t1")
	if err == nil || !strings.Contains(err.Error(), "box") {
		t.Fatalf("woke: %v", err)
	}
	if lines := g.hc.lines(); len(lines) != 0 {
		t.Fatalf("typed %q", lines)
	}
	g.asleep("hc:box/t1", true)
}
