package herdr

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// restHC is a herdr-core whose terminals a typed rest line rests and a
// typed Enter wakes, the way the rest script and the shell do.
type restHC struct {
	mu     sync.Mutex
	terms  map[string]*jsonx.Object
	screen map[string]string
	typed  []string
	// stuck: a typed line changes nothing.
	stuck bool
}

func (h *restHC) Call(method string, params any, timeout time.Duration) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	term, _ := strAt(objOf(params), "terminal")
	switch method {
	case "hello":
		return obj("features", []any{}), nil
	case "terminal.get":
		if t := h.terms[term]; t != nil {
			return jsonx.DeepClone(t), nil
		}
		return nil, &RPCError{Code: "not_found", Message: "no terminal " + term}
	case "terminal.read":
		return obj("text", h.screen[term]), nil
	}
	return nil, &RPCError{Code: "method_not_found", Message: method}
}

func (h *restHC) Observe(string, int, time.Duration) (CoreScreenRead, error) {
	return CoreScreenRead{}, nil
}

func (h *restHC) Type(terminal, data string, cols, rows int, timeout time.Duration) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.typed = append(h.typed, terminal+"|"+data)
	t := h.terms[terminal]
	if t == nil || h.stuck {
		return nil
	}
	fg := objOf(t.Val("foreground"))
	if i := strings.Index(data, " --typed "); strings.HasPrefix(data, "\x15 exec /bin/sh ") && i > 0 {
		script := strings.Trim(data[len("\x15 exec /bin/sh "):i], "'")
		t.Set("foreground", obj("name", "sh", "argv", []any{"/bin/sh", script, "--typed", "zsh", "-l"}, "pid", val(fg, "pid")))
	} else if data == "\r" && IsRestingTerminal(t) {
		t.Set("foreground", obj("name", "zsh", "argv", []any{"zsh", "-l"}, "pid", val(fg, "pid")))
	}
	return nil
}

func restTerm(address string, argv ...string) *jsonx.Object {
	a := []any{}
	for _, s := range argv {
		a = append(a, s)
	}
	return obj("address", address, "state", "live", "cols", 80.0, "rows", 24.0,
		"foreground", obj("name", programName(argv[0]), "argv", a, "pid", 42.0))
}

func newRestSource(h *restHC, windows bool) *CoreSource {
	return NewCoreSource(h, CoreSourceOptions{
		Home:      "/nonexistent-home",
		Windows:   windows,
		Sleep:     func(int) {},
		Processes: func() (*Processes, error) { return &Processes{}, nil },
	})
}

func TestRestShellAndResting(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"-zsh"}, "zsh -l"},
		{[]string{"/bin/zsh", "-l"}, "/bin/zsh -l"},
		{[]string{"bash", "--login", "-i"}, "bash --login -i"},
		{[]string{"vim", "x"}, ""},
		{[]string{"/bin/sh", "/x/alma-rest.sh", "--typed", "zsh", "-l"}, "/bin/sh /x/alma-rest.sh --typed zsh -l"},
	}
	for _, c := range cases {
		if got := strings.Join(restShell(restTerm("t", c.argv...)), " "); got != c.want {
			t.Errorf("restShell(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
	if !IsRestingTerminal(restTerm("t", "/bin/sh", "/home/a/.local/state/alma/herdr/alma-rest.sh", "zsh")) {
		t.Error("a terminal running the rest script is resting")
	}
	if IsRestingTerminal(restTerm("t", "-zsh")) || IsRestingTerminal(nil) {
		t.Error("a shell isn't resting")
	}
	// A resting terminal runs sh, which herdr counts as a shell: agent.start
	// has to wake it first (TestRestWakesBeforeAgentStart).
	if !IsShellTerminal(restTerm("t", "/bin/sh", "/x/alma-rest.sh", "zsh")) {
		t.Error("sh is a shell to herdr")
	}
}

func TestEnsureRestScript(t *testing.T) {
	dir := t.TempDir()
	file, err := EnsureRestScript(dir)
	if err != nil {
		t.Fatal(err)
	}
	if file != filepath.Join(dir, RestScriptName) {
		t.Fatalf("file = %s", file)
	}
	os.WriteFile(file, []byte("old"), 0o644)
	if _, err := EnsureRestScript(dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != RestScript {
		t.Fatalf("an old script is written over: %q", b)
	}
}

func TestRestPutsIdleShellToRest(t *testing.T) {
	h := &restHC{terms: map[string]*jsonx.Object{"t1": restTerm("t1", "-zsh")}, screen: map[string]string{"t1": "╭─ ~/work/app  main\n╰─"}}
	src := newRestSource(h, false)
	did, err := src.Rest("t1", "/st dir/alma-rest.sh")
	if err != nil || !did {
		t.Fatalf("Rest = %v, %v", did, err)
	}
	want := "t1|\x15 exec /bin/sh '/st dir/alma-rest.sh' --typed zsh -l\r"
	if len(h.typed) != 1 || h.typed[0] != want {
		t.Fatalf("typed %q, want %q", h.typed, want)
	}
	// Resting already: nothing typed again.
	if did, err := src.Rest("t1", "/st dir/alma-rest.sh"); did || err != nil || len(h.typed) != 1 {
		t.Fatalf("a resting terminal rests again: %v %v %q", did, err, h.typed)
	}
	// Enter brings the shell back.
	if was, err := src.WakeShell("t1"); !was || err != nil {
		t.Fatalf("WakeShell = %v, %v", was, err)
	}
	if h.typed[len(h.typed)-1] != "t1|\r" || IsRestingTerminal(h.terms["t1"]) {
		t.Fatalf("not woken: %q %v", h.typed, h.terms["t1"])
	}
	// A shell that isn't resting isn't typed into.
	n := len(h.typed)
	if was, err := src.WakeShell("t1"); was || err != nil || len(h.typed) != n {
		t.Fatalf("WakeShell on a shell: %v %v %q", was, err, h.typed)
	}
}

func TestRestLeavesBusyOrAskingTerminals(t *testing.T) {
	cases := map[string]struct {
		term    *jsonx.Object
		screen  string
		windows bool
		pane    string
	}{
		"program":  {term: restTerm("t1", "npm", "run", "dev"), screen: "ready"},
		"question": {term: restTerm("t1", "-zsh"), screen: "zsh: correct 'gti' to 'git' [nyae]? "},
		"update":   {term: restTerm("t1", "-zsh"), screen: "[oh-my-zsh] Would you like to update? [Y/n] "},
		"quote":    {term: restTerm("t1", "-zsh"), screen: "$ echo \"a\ndquote> "},
		"bash ps2": {term: restTerm("t1", "bash"), screen: "$ echo \"a\n> "},
		"dead":     {term: restTerm("t1", "-zsh").Clone(), screen: "$ "},
		"windows":  {term: restTerm("t1", "pwsh"), screen: "PS C:\\> ", windows: true},
		"remote":   {term: restTerm("t1", "-zsh"), screen: "$ ", pane: "mac-mini/t1"},
	}
	cases["dead"].term.Set("state", "exited")
	for name, c := range cases {
		h := &restHC{terms: map[string]*jsonx.Object{"t1": c.term}, screen: map[string]string{"t1": c.screen}}
		pane := c.pane
		if pane == "" {
			pane = "t1"
		}
		did, err := newRestSource(h, c.windows).Rest(pane, "/st/alma-rest.sh")
		if did || len(h.typed) != 0 {
			t.Errorf("%s: rested (%v %v), typed %q", name, did, err, h.typed)
		}
	}
	// A line that doesn't take is an error, so the sweep moves on.
	h := &restHC{terms: map[string]*jsonx.Object{"t1": restTerm("t1", "-zsh")}, screen: map[string]string{"t1": "$ "}, stuck: true}
	if did, err := newRestSource(h, false).Rest("t1", "/st/alma-rest.sh"); did || err == nil {
		t.Fatalf("stuck rest = %v, %v", did, err)
	}
}

func TestRestWakesBeforeAgentStart(t *testing.T) {
	h := &restHC{terms: map[string]*jsonx.Object{"t1": restTerm("t1", "/bin/sh", "/st/alma-rest.sh", "--typed", "zsh", "-l")}, screen: map[string]string{"t1": ""}}
	src := newRestSource(h, false)
	if _, err := src.WakeShell("t1"); err != nil {
		t.Fatal(err)
	}
	if len(h.typed) == 0 || h.typed[0] != "t1|\r" {
		t.Fatalf("agent.start's wake typed %q", h.typed)
	}
	src2 := newRestSource(&restHC{terms: map[string]*jsonx.Object{"t1": restTerm("t1", "/bin/sh", "/st/alma-rest.sh", "zsh")}, stuck: true}, false)
	if _, err := src2.WakeShell("t1"); err == nil || !strings.Contains(err.Error(), "not an available shell") {
		t.Fatalf("a shell that doesn't come back: %v", err)
	}
}

// TestRestScriptRuns runs the rest script under sh: it tells herdr-core how
// to start it again (OSC 7577, signed with the terminal's token), waits for
// a line, says it is done and runs the shell.
func TestRestScriptRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /bin/sh")
	}
	dir := t.TempDir()
	script, err := EnsureRestScript(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", script, "--typed", "/bin/echo", "shell back")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "OSC7577_TOKEN=tok")
	cmd.Stdin = strings.NewReader("\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	s := string(out)
	if !strings.HasPrefix(s, "\r\x1b[1A\x1b[2K") || !strings.HasSuffix(s, "shell back\n") {
		t.Fatalf("output %q", s)
	}
	re := regexp.MustCompile(`\x1b\]7577;(pid=\d+:time=(\d+):([^\x1b]*)):mac=([0-9a-f]{64})\x1b\\`)
	ms := re.FindAllStringSubmatch(s, -1)
	if len(ms) != 2 {
		t.Fatalf("reports %q", s)
	}
	for _, m := range ms {
		sum := sha256.Sum256([]byte(m[1] + ":tok"))
		if hex.EncodeToString(sum[:]) != m[4] {
			t.Errorf("mac of %q", m[1])
		}
		at, _ := strconv.ParseInt(m[2], 10, 64)
		if d := time.Now().Unix() - at; d < -60 || d > 60 {
			t.Errorf("time %d", at)
		}
	}
	if ms[1][3] != "clear=1" {
		t.Errorf("second report %q", ms[1][3])
	}
	rest := strings.TrimPrefix(ms[0][3], "argv=")
	argvPart, cwdPart, ok := strings.Cut(rest, ":cwd=")
	if !ok {
		t.Fatalf("report %q", ms[0][3])
	}
	var argv []string
	for _, p := range strings.Split(argvPart, ",") {
		b, err := base64.StdEncoding.Strict().DecodeString(p)
		if err != nil {
			t.Fatal(err)
		}
		argv = append(argv, string(b))
	}
	// Started again with no --typed: there is no line to clear.
	if want := []string{"/bin/sh", script, "/bin/echo", "shell back"}; strings.Join(argv, "|") != strings.Join(want, "|") {
		t.Errorf("argv %q, want %q", argv, want)
	}
	if cwd, _ := base64.StdEncoding.DecodeString(cwdPart); filepath.Clean(string(cwd)) == "" {
		t.Errorf("cwd %q", cwd)
	}
	// No token (an older herdr-core): no reports, the shell still comes back.
	cmd = exec.Command("/bin/sh", script, "/bin/echo", "ok")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader("\n")
	if out, err := cmd.Output(); err != nil || string(out) != "ok\n" {
		t.Fatalf("no token: %q %v", out, err)
	}
	// Ctrl+D at rest brings the shell back too, not a closed tab.
	cmd = exec.Command("/bin/sh", script, "/bin/echo", "ok")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader("")
	if out, err := cmd.Output(); err != nil || string(out) != "ok\n" {
		t.Fatalf("at EOF: %q %v", out, err)
	}
}

// TestSweepRestsSleepingShells: the sleep sweep rests the shells of chats
// asleep and unused for RestIdleMS, RestPerSweep at a time, asks each again
// only after RestRecheckMS, and leaves one someone has open or is typing in.
func TestSweepRestsSleepingShells(t *testing.T) {
	dir := t.TempDir()
	clock := float64(10 * RestIdleMS)
	now := func() float64 { return clock }
	asleep := NewHerdrSleep(filepath.Join(dir, "sleeping.json"), nil)
	asleep.Now = now
	panes := []any{}
	for i := 0; i < 12; i++ {
		id := "hc:t" + strconv.Itoa(i)
		panes = append(panes, obj("pane_id", id, "agent", "claude"))
		asleep.Add(obj("pane_id", id, "asleep", true))
	}
	// awake: in the list, not asleep
	panes = append(panes, obj("pane_id", "hc:awake"))
	asleep.Add(obj("pane_id", "hc:awake", "asleep", false))
	snap := obj("workspaces", []any{}, "panes", panes)
	r := NewCallRouter(dir, nil, nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return snap }, func() {})
	calls := &SleepCalls{Router: r, Asleep: asleep, Now: now, Pause: func(int) {}}
	lastActive := map[string]float64{}
	rested, read := []string{}, []string{}
	w := &SleepSweep{
		Calls:    calls,
		Online:   func() bool { return true },
		MaySweep: func() bool { return true },
		Prefs: func() SleepPrefs {
			return SleepPrefs{SleepEnabled: true, SleepMinutes: 5}
		},
		LastActive: func(p *jsonx.Object) (float64, bool) {
			id, _ := p.Val("pane_id").(string)
			read = append(read, id)
			at, ok := lastActive[id]
			return at, ok
		},
		Viewed:     func(id string) bool { return id == "hc:t0" },
		AtTerminal: func(id string) bool { return id == "hc:t1" },
		Rest: func(id string) (bool, error) {
			rested = append(rested, id)
			return true, nil
		},
	}
	// t2 was used 25 minutes ago: under RestIdleMS though over its sleep time.
	lastActive["hc:t2"] = clock - 25*60_000
	// t3: nothing known of it but now, when first found asleep.
	for i := 4; i < 12; i++ {
		lastActive["hc:t"+strconv.Itoa(i)] = 0
	}
	w.Sweep()
	if got := strings.Join(rested, ","); got != "hc:t4,hc:t5,hc:t6,hc:t7,hc:t8,hc:t9,hc:t10,hc:t11" {
		t.Fatalf("first sweep rested %s", got)
	}
	// t3 went to sleep just now by its own word: no file can say it earlier.
	asleep.Add(obj("pane_id", "hc:t3", "asleep", true, "slept_at", clock))
	rested, read = nil, nil
	clock += 60_000
	w.Sweep()
	if len(rested) != 0 {
		t.Fatalf("asked again within RestRecheckMS: %v", rested)
	}
	// Each sweep runs over every sleeping chat; the files are read only for
	// the one they can still change something for.
	if got := strings.Join(read, ","); got != "hc:t2" {
		t.Fatalf("second sweep read the files of %s", got)
	}
	// Nor for that one while its own transcript says enough.
	read = nil
	w.UsedWithin = func(p *jsonx.Object, idle float64) bool {
		id, _ := p.Val("pane_id").(string)
		at, ok := lastActive[id]
		return ok && clock-at < idle
	}
	w.Sweep()
	if len(rested)+len(read) != 0 {
		t.Fatalf("rested %v, read the files of %v", rested, read)
	}
	clock += 6 * 60_000
	w.Sweep()
	// t2 is idle long enough now, t3 not yet; the others wait for the recheck.
	if got := strings.Join(rested, ","); got != "hc:t2" {
		t.Fatalf("later sweep rested %s", got)
	}
	rested = nil
	clock += RestRecheckMS
	w.Sweep()
	if len(rested) != RestPerSweep {
		t.Fatalf("recheck rested %d, want %d", len(rested), RestPerSweep)
	}
	for _, id := range rested {
		if id == "hc:t0" || id == "hc:t1" || id == "hc:awake" {
			t.Fatalf("rested %s", id)
		}
	}
}
