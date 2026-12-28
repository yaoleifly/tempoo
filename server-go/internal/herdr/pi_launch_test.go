package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func wordsOf(argv []string) []any {
	out := make([]any, len(argv))
	for i, a := range argv {
		out[i] = a
	}
	return out
}

// What a pi was told of its sessions is read from the command its terminal
// was started with.
func TestPiCommandOfATerminal(t *testing.T) {
	const home = "/Users/me"
	for _, c := range []struct {
		argv   []string
		want   piOptions
		prompt string
	}{
		{[]string{"pi", "--session-dir", "/s", "fix it"}, piOptions{sessionDir: "/s"}, "fix it"},
		{[]string{"/opt/bin/pi", "--agent-dir=/a", "-ne", "fix it"}, piOptions{agentDir: "/a"}, "fix it"},
		{[]string{"pi", "--model", "--session-dir", "--no-session", "fix it"}, piOptions{noSession: true}, "fix it"},
		{[]string{"pi", "--session", "/s/x.jsonl"}, piOptions{session: "/s/x.jsonl"}, ""},
		{[]string{"env", "PI_CODING_AGENT_DIR=/a", "PI_CODING_AGENT_SESSION_DIR=/s", "pi", "fix it"}, piOptions{agentDir: "/a", sessionDir: "/s"}, "fix it"},
		{[]string{"node", "/x/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "--no-session"}, piOptions{noSession: true}, ""},
		{[]string{"npx", "-y", "@earendil-works/pi-coding-agent@1.11.0", "--agent-dir", "/a"}, piOptions{agentDir: "/a"}, ""},
		{[]string{"omp", "--session-dir", "/s"}, piOptions{sessionDir: "/s"}, ""},
		// A script of the person's own that hands its words to pi.
		{[]string{"mypi", "--session-dir", "/s", "fix it"}, piOptions{sessionDir: "/s"}, "fix it"},
		{[]string{"zsh", "-c", `pi --session-dir /s "fix it"; true`}, piOptions{sessionDir: "/s"}, "fix it"},
		{[]string{"/bin/bash", "-lc", `cd /w && exec pi --agent-dir "$HOME/a b" 'fix it'`}, piOptions{agentDir: "/Users/me/a b"}, "fix it"},
		{[]string{"zsh", "-l", "-i", "-c", "PI_CODING_AGENT_DIR=~/a pi 'fix it'"}, piOptions{agentDir: "~/a"}, "fix it"},
		{[]string{"zsh", "-c", "if true; then pi --no-session; fi"}, piOptions{noSession: true}, ""},
		// What only the shell knew, or several pis: nothing is said.
		{[]string{"zsh", "-c", "pi --session-dir $DIR --no-session"}, piOptions{noSession: true}, ""},
		{[]string{"zsh", "-c", "pi --session-dir $(mktemp -d)"}, piOptions{}, ""},
		{[]string{"zsh", "-c", "pi --session-dir /s one; pi two"}, piOptions{}, ""},
		{[]string{"zsh", "-c", "echo pi --session-dir /s"}, piOptions{}, ""},
		{[]string{"zsh", "-i"}, piOptions{}, ""},
		{[]string{"zsh", "run.sh", "--session-dir", "/s"}, piOptions{}, ""},
		{nil, piOptions{}, ""},
	} {
		term := obj("address", "t1", "argv", wordsOf(c.argv))
		if got := piLaunchOptions(term, []string{"pi", "", ""}, home); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.argv, got, c.want)
		}
		if got := piLaunchPrompt(term, home); got != c.prompt {
			t.Errorf("%q: prompt %q, want %q", c.argv, got, c.prompt)
		}
	}
	// omp keeps its own words, and they are of the omp that runs now.
	term := obj("address", "t1", "argv", wordsOf([]string{"omp", "--session-dir", "/old"}))
	if got := piLaunchOptions(term, []string{"omp", "--session-dir", "/new"}, home); got.sessionDir != "/new" {
		t.Errorf("own words: %+v", got)
	}
}

func TestRunsScript(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want bool
	}{
		{[]string{"zsh", "-c", "pi; true"}, true},
		{[]string{"/bin/bash", "-lc", "pi"}, true},
		{[]string{"bash", "-o", "pipefail", "-c", "pi"}, true},
		{[]string{"sh", "start.sh"}, true},
		{[]string{"zsh"}, false},
		{[]string{"-zsh"}, false},
		{[]string{"zsh", "-l"}, false},
		{[]string{"zsh", "-i", "-l"}, false},
		{[]string{"bash", "--rcfile", "/x", "-i"}, false},
		{[]string{"bash", "-s", "x"}, false},
		{[]string{"pi", "-c", "x"}, false},
		{nil, false},
	} {
		if got := runsScript(obj("argv", wordsOf(c.argv))); got != c.want {
			t.Errorf("%q: %v", c.argv, got)
		}
	}
}

func TestPiPath(t *testing.T) {
	for _, c := range [][2]string{
		{"", ""}, {"~", "/h"}, {"~/a/", "/h/a"}, {"/s/../r", "/r"}, {"s", "/w/s"}, {"../s", "/s"}, {"file:///a%20b", "/a b"},
	} {
		if got := piPath(c[0], "/h", "/w"); filepath.ToSlash(got) != c[1] && os.PathSeparator == '/' {
			t.Errorf("%q: %q, want %q", c[0], got, c[1])
		}
	}
	if got := piPath("s", "/h", ""); got != "" {
		t.Errorf("no folder to go from: %q", got)
	}
}

// piLaunchRig is a CoreSessions over sessions written by hand.
type piLaunchRig struct {
	t         *testing.T
	home, cwd string
	base, now float64
	claude    *CoreClaude
	sess      *CoreSessions
	env       map[int]map[string]string
	envReads  int
}

func newPiLaunchRig(t *testing.T) *piLaunchRig {
	r := &piLaunchRig{t: t, home: t.TempDir(), cwd: "/work/proj", env: map[int]map[string]string{}}
	r.base = float64(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli())
	r.now = r.base + 60_000
	r.claude = NewCoreClaude(CoreClaudeDeps{Home: r.home, Now: func() float64 { return r.now }})
	r.sess = NewCoreSessions(CoreSessionsDeps{Home: r.home, Claude: r.claude,
		PidAlive: func(float64) bool { return true },
		ProcessEnv: func(pid int, names ...string) map[string]string {
			r.envReads++
			return r.env[pid]
		},
		Now: func() float64 { return r.now }})
	return r
}

func (r *piLaunchRig) write(dir, id, cwd, ask string, at float64) string {
	r.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	file := filepath.Join(dir, time.UnixMilli(int64(at)).UTC().Format("2006-01-02T15-04-05-000Z")+"_"+id+".jsonl")
	lines := `{"type":"session","id":"` + id + `","cwd":"` + cwd + "\"}\n" +
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"` + ask + `"}]}}` + "\n"
	if err := os.WriteFile(file, []byte(lines), 0o644); err != nil {
		r.t.Fatal(err)
	}
	mt := time.UnixMilli(int64(at + 5_000))
	if err := os.Chtimes(file, mt, mt); err != nil {
		r.t.Fatal(err)
	}
	return file
}

// term is a terminal a pi was started in as argv; pi wiped its own words.
func (r *piLaunchRig) term(addr string, pid float64, argv ...string) *jsonx.Object {
	return obj("address", addr, "cwd", r.cwd, "state", "live", "created_ms", r.base, "pid", pid, "argv", wordsOf(argv),
		"foreground", obj("pid", pid, "name", "pi", "argv", []any{"pi", ""}, "cwd", r.cwd))
}

func (r *piLaunchRig) procs(pids ...int) {
	list := &Processes{}
	for _, pid := range pids {
		list.set(pid, ProcessInfo{PPID: 1, Start: r.base, Command: "pi"})
	}
	r.claude.SetProcesses(list)
}

func (r *piLaunchRig) finds(what string, term *jsonx.Object, id, file string) {
	r.t.Helper()
	r.sess.FindSessions([]*jsonx.Object{term})
	want := ""
	if id != "" {
		want = "pi:id:" + id
	}
	if got, _ := labelOf(term, SessionLabel); got != want {
		r.t.Errorf("%s: session %q, want %q", what, got, want)
	}
	if file != "" {
		if got := herdrtranscript.FindPiTranscript("id", id, r.home); got != file {
			r.t.Errorf("%s: file %q, want %q", what, got, file)
		}
	}
}

// @shenggxhz (X): a pi another agent started with a folder of its own said
// "Alma can't tell which pi session this pane is": only pi's usual folder was
// looked in.
func TestPiSessionInAFolderOfItsOwn(t *testing.T) {
	t.Run("--session-dir", func(t *testing.T) {
		r := newPiLaunchRig(t)
		dir := t.TempDir()
		r.procs(10)
		// The folder is shared by every project.
		r.write(dir, "b2", "/work/elsewhere", "fix it", r.base+1_000)
		file := r.write(dir, "a1", r.cwd, "fix it", r.base+2_000)
		r.finds("flag", r.term("t1", 10, "pi", "--session-dir", dir, "fix it"), "a1", file)
	})
	t.Run("--agent-dir", func(t *testing.T) {
		r := newPiLaunchRig(t)
		dir := t.TempDir()
		r.procs(10)
		file := r.write(filepath.Join(dir, "sessions", herdrtranscript.PiSessionDirName(r.cwd)), "a1", r.cwd, "fix it", r.base+2_000)
		r.finds("flag", r.term("t1", 10, "zsh", "-c", "exec pi --agent-dir "+dir+" 'fix it'"), "a1", file)
	})
	t.Run("the environment", func(t *testing.T) {
		r := newPiLaunchRig(t)
		dir := t.TempDir()
		r.procs(10)
		r.env[10] = map[string]string{piAgentDirEnv: dir}
		file := r.write(filepath.Join(dir, "sessions", herdrtranscript.PiSessionDirName(r.cwd)), "a1", r.cwd, "fix it", r.base+2_000)
		term := r.term("t1", 10, "mypi", "fix it")
		r.finds("variable", term, "a1", file)
		r.finds("again", term, "a1", file)
		if r.envReads != 1 {
			t.Errorf("read the environment %d times", r.envReads)
		}
	})
	t.Run("the settings", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		dir := filepath.Join(r.home, "kept")
		if err := os.MkdirAll(filepath.Join(r.home, ".pi", "agent"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.home, ".pi", "agent", "settings.json"), []byte(`{"sessionDir":"~/kept"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		file := r.write(dir, "a1", r.cwd, "fix it", r.base+2_000)
		r.finds("setting", r.term("t1", 10, "pi", "fix it"), "a1", file)
	})
	// Two pis in one project, each with sessions of its own, neither with
	// words to know it by: each is alone in its folder.
	t.Run("two pis apart", func(t *testing.T) {
		r := newPiLaunchRig(t)
		a, b := t.TempDir(), t.TempDir()
		r.procs(10, 11)
		r.write(a, "aa", r.cwd, "one", r.base+2_000)
		r.write(b, "bb", r.cwd, "two", r.base+2_100)
		ta, tb := r.term("ta", 10, "pi", "--session-dir", a), r.term("tb", 11, "pi", "--session-dir", b)
		for range 2 {
			r.sess.FindSessions([]*jsonx.Object{ta, tb})
			r.now += 3_000
		}
		if got, _ := labelOf(ta, SessionLabel); got != "pi:id:aa" {
			t.Errorf("ta: %q", got)
		}
		if got, _ := labelOf(tb, SessionLabel); got != "pi:id:bb" {
			t.Errorf("tb: %q", got)
		}
	})
	// The usual folder's session isn't one of a pi told to look elsewhere.
	t.Run("not the usual folder's", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		r.write(filepath.Join(r.home, ".pi", "agent", "sessions", herdrtranscript.PiSessionDirName(r.cwd)), "cc", r.cwd, "fix it", r.base+2_000)
		r.finds("empty folder", r.term("t1", 10, "pi", "--session-dir", t.TempDir(), "fix it"), "", "")
	})
}

// A pi a script runs keeps its place in the list: hc names the script's
// shell all the while, which looked like a shell its agent had left.
func TestAgentRunByAScriptStays(t *testing.T) {
	r := newPiLaunchRig(t)
	status := NewCoreStatus(CoreStatusDeps{Home: r.home, Claude: r.claude, Sessions: r.sess, Now: func() float64 { return r.now }})
	file := r.write(filepath.Join(r.home, ".pi", "agent", "sessions", herdrtranscript.PiSessionDirName(r.cwd)), "a1", r.cwd, "fix it", r.base+2_000)
	list := func(running bool) {
		procs := &Processes{}
		procs.set(20, ProcessInfo{PPID: 1, Start: r.base, Command: "zsh -c pi 'fix it'; true"})
		if running {
			procs.set(21, ProcessInfo{PPID: 20, Start: r.base, Command: "pi"})
		}
		r.claude.SetProcesses(procs)
	}
	term := func(argv ...string) *jsonx.Object {
		return obj("address", "t1", "cwd", r.cwd, "state", "live", "created_ms", r.base, "pid", 20.0, "argv", wordsOf(argv),
			"status", obj("app", "pi", "state", "done"),
			"foreground", obj("pid", 20.0, "name", "zsh", "argv", wordsOf(argv), "cwd", r.cwd))
	}
	script := []string{"zsh", "-c", "pi 'fix it'; true"}

	list(true)
	running := term(script...)
	status.DropLeftStatus([]*jsonx.Object{running})
	if got := r.claude.AgentOf(running); got != "pi" {
		t.Fatalf("agent %q, want pi", got)
	}
	r.finds("under the script", running, "a1", file)

	// A shell the person types into has none once its agent is gone, and so
	// has a script that went on without it.
	typed := term("zsh", "-i")
	status.DropLeftStatus([]*jsonx.Object{typed})
	if got := r.claude.AgentOf(typed); got != "" {
		t.Errorf("a bare shell: agent %q", got)
	}
	list(false)
	left := term(script...)
	status.DropLeftStatus([]*jsonx.Object{left})
	if got := r.claude.AgentOf(left); got != "" {
		t.Errorf("the script alone: agent %q", got)
	}
}

func TestShellHome(t *testing.T) {
	for in, want := range map[string]string{
		"/a": "/a", "$HOME/a": "/h/a", "${HOME}/a": "/h/a", "$X/a": "", "$(pwd)": "", "`pwd`": "",
	} {
		if got := shellHome(in, "/h"); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if !strings.HasPrefix(shellHome("$HOME", "/h"), "/h") {
		t.Error("$HOME alone")
	}
}

// `pi --no-session` keeps its conversation in memory: the chat says so
// instead of "can't tell which session yet", which it never will.
func TestPiThatSavesNothingSaysSo(t *testing.T) {
	code := func(r *piLaunchRig, term *jsonx.Object, session string) string {
		r.t.Helper()
		r.sess.FindSessions([]*jsonx.Object{term})
		pane := obj("pane_id", CorePrefix+"t1", "agent", "pi")
		if session != "" {
			pane.Set("agent_session", obj("agent", "pi", "kind", "id", "value", session))
		}
		return NewPaneTranscripts(PaneTranscriptsOptions{
			PaneSession: func(string) *jsonx.Object { return pane },
			Remote:      func(string) string { return "" },
			Core:        &CoreSource{Sessions: r.sess},
			Home:        r.home,
			Getenv:      func(string) string { return "" },
		}).For(CorePrefix + "t1").Code
	}
	// report is what alma-live.ts writes for the pi with pid 10.
	report := func(r *piLaunchRig, id, file string) {
		r.t.Helper()
		dir := filepath.Join(r.home, ".cache", "alma", "pi-sessions")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			r.t.Fatal(err)
		}
		said := obj("pid", 10.0, "sessionId", id, "sessionFile", file, "cwd", r.cwd, "terminalId", "t1", "at", r.now)
		if err := os.WriteFile(filepath.Join(dir, "10.json"), jsonx.Marshal(said), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	t.Run("the flag", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		if got := code(r, r.term("t1", 10, "pi", "--no-session", "fix it"), ""); got != "session_not_saved" {
			t.Errorf("code %q", got)
		}
		// Another pi in the same terminal, which saves.
		if got := code(r, r.term("t1", 11, "pi", "fix it"), ""); got != "no_agent_session" {
			t.Errorf("the next pi: code %q", got)
		}
	})
	t.Run("typed into a shell, said by the extension", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		report(r, "a1", "")
		if got := code(r, r.term("t1", 10, "zsh", "-i"), "a1"); got != "session_not_saved" {
			t.Errorf("code %q", got)
		}
	})
	t.Run("saved, nothing written yet", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		report(r, "a1", filepath.Join(r.home, "s", "2026-12-01T10-00-00-000Z_a1.jsonl"))
		if got := code(r, r.term("t1", 10, "zsh", "-i"), "a1"); got != "transcript_not_found" {
			t.Errorf("code %q", got)
		}
	})
	t.Run("a saved chat opened in it", func(t *testing.T) {
		r := newPiLaunchRig(t)
		r.procs(10)
		r.write(filepath.Join(r.home, ".pi", "agent", "sessions", herdrtranscript.PiSessionDirName(r.cwd)), "a1", r.cwd, "fix it", r.base+2_000)
		if got := code(r, r.term("t1", 10, "pi", "--no-session"), "a1"); got != "" {
			t.Errorf("code %q", got)
		}
	})
}
