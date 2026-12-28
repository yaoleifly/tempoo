package herdr

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func modelsOf(t *testing.T, s *Service, q string) string {
	t.Helper()
	w := httptest.NewRecorder()
	if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models"+q, nil), nil, false); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(w.Body.String())
}

// A chat in a folder inside WSL gets the distro's agent's list, whichever
// way the folder is written, and never the Windows agent's; the two are
// kept apart (alma-releases #1087: krin).
func TestWslAgentModels(t *testing.T) {
	var here, there []string
	s := &Service{DataDir: t.TempDir()}
	s.models.cachePath = func() string { return "" } // its write would outlive the test
	s.models.wslFolder = func(p string) string { return `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(p, "/", `\`) }
	s.models.list = func(name string, args ...string) (string, error) {
		here = append(here, name)
		return "gemini-windows\tGemini on Windows\n", nil
	}
	s.models.listWsl = func(distro, name string, args ...string) (string, error) {
		there = append(there, distro+": "+strings.Join(append([]string{name}, args...), " "))
		return "gemini-" + strings.ToLower(distro) + "\tGemini\n", nil
	}
	s.models.roots = func(cwd string) AgentConfigRoots {
		none := ""
		return AgentConfigRoots{Env: map[string]string{}, Home: s.DataDir, Cwd: cwd, Managed: &none}
	}
	for q, id := range map[string]string{
		"/home/u/app":                         "gemini-ubuntu",
		`\\wsl.localhost\Ubuntu\home\u\app`:   "gemini-ubuntu",
		`\\wsl$\Debian\home\u\app`:            "gemini-debian",
		"//wsl.localhost/Debian/home/u/other": "gemini-debian",
		"":                                    "gemini-windows",
		"C:/work":                             "gemini-windows",
		`\\server\share\home\u`:               "gemini-windows",
	} {
		got := modelsOf(t, s, "?agent=agy&cwd="+strings.NewReplacer(`\`, "%5C", "$", "%24", ":", "%3A").Replace(q))
		if !strings.HasPrefix(got, `{"models":[{"id":"`+id+`"`) {
			t.Errorf("%q: %s", q, got)
		}
	}
	slices.Sort(there)
	if want := []string{"Debian: agy models", "Ubuntu: agy models"}; !reflect.DeepEqual(there, want) || !reflect.DeepEqual(here, []string{"agy"}) {
		t.Errorf("asked %q there, %q here", there, here)
	}
	r := s.modelRoots("/home/u/app")
	if r.Wsl != "Ubuntu" || r.Home != `\\wsl.localhost\Ubuntu\home\u` || r.Cwd != `\\wsl.localhost\Ubuntu\home\u\app` ||
		len(r.Env) != 0 || *r.Managed != `\\wsl.localhost\Ubuntu\etc\claude-code\managed-settings.json` {
		t.Errorf("roots %+v, managed %s", r, *r.Managed)
	}
}

// An empty list says why, once per place; a good list later takes it back.
func TestEmptyModelListSaysWhy(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	s.models.cachePath = func() string { return "" } // its write would outlive the test
	s.models.wslFolder = func(p string) string { return `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(p, "/", `\`) }
	out, err := "", error(nil)
	s.models.list = func(string, ...string) (string, error) { return out, err }
	s.models.listWsl = func(string, string, ...string) (string, error) { return "", exec.ErrNotFound }
	exit := func(said string) error { return &exec.ExitError{Stderr: []byte(said)} }
	for _, c := range []struct {
		out  string
		err  error
		want string
	}{
		{"", &exec.Error{Name: "omp", Err: exec.ErrNotFound}, `{"code":"missing","command":"omp models --json"}`},
		{"", &os.PathError{Op: "fork/exec", Path: "/x/omp", Err: os.ErrNotExist}, `{"code":"missing","command":"omp models --json"}`},
		{"", context.DeadlineExceeded, `{"code":"timeout","command":"omp models --json"}`},
		{"", exit("\n\x1b[31merror:\x1b[0m addon is 19.8.6, expected 19.8.11\n  at x\n"), `{"code":"failed","command":"omp models --json","detail":"error: addon is 19.8.6, expected 19.8.11"}`},
		{"", exit("rc noise\n" + wslListMark + "\nnot signed in\n"), `{"code":"failed","command":"omp models --json","detail":"not signed in"}`},
		{"No models available\n", nil, `{"code":"empty","command":"omp models --json","detail":"No models available"}`},
	} {
		out, err = c.out, c.err
		got := modelsOf(t, s, "?agent=omp")
		if !strings.HasPrefix(got, `{"models":[],`) || !strings.HasSuffix(got, `,"problem":`+c.want+"}") {
			t.Errorf("%v: %s", c.err, got)
		}
	}
	if got := modelsOf(t, s, "?agent=omp&cwd=/home/u/app"); !strings.HasSuffix(got, `"problem":{"code":"missing","command":"omp models --json"}}`) {
		t.Errorf("in WSL: %s", got)
	}
	out, err = `{"models":[{"provider":"a","id":"m","selector":"a/m","name":"M"}]}`, nil
	if got := modelsOf(t, s, "?agent=omp"); strings.Contains(got, "problem") || strings.HasPrefix(got, `{"models":[],`) {
		t.Errorf("a good list: %s", got)
	}
}

// OpenCode's answer has each model's API key in it: a list that came to
// nothing never shows what was printed. One folder's own list isn't kept on
// disk, in a distro either.
func TestOpencodeListProblem(t *testing.T) {
	p := listProblemOf("opencode", []string{"models", "/x"}, `{"data":[],"apiKey":"sk-1"}`, nil)
	if *p != (listProblem{Code: "empty", Command: "opencode models"}) {
		t.Errorf("empty: %+v", p)
	}
	p = listProblemOf("opencode", []string{"models"}, `{"apiKey":"sk-1"}`, &exec.ExitError{ProcessState: &os.ProcessState{}})
	if p.Code != "failed" || strings.Contains(p.Detail, "sk-1") {
		t.Errorf("failed: %+v", p)
	}
	for key, own := range map[string]bool{
		"opencode models": false, "opencode models /x": true, "agy models": false,
		wslListKey("Ubuntu", "opencode models"): false, wslListKey("Ubuntu", `opencode models \\wsl$\Ubuntu\x`): true,
	} {
		if opencodeProjectList(key) != own {
			t.Errorf("%q", key)
		}
	}
}

// The line run in the distro, through the login shell's arguments a real sh
// can read: rc chatter is not a model, a missing command and a Windows shim
// say so, and the agent's own exit is kept.
func TestWslListScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	bin := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("agy", `echo "m1	$AGY_CLI_DISABLE_AUTO_UPDATE $*"`+"\n")
	write("omp", "echo half; echo 'not signed in' >&2; exit 3\n")
	write("claude", "cat\n")
	write("opencode", `case "$1" in --version) echo 2.1.0 ;; api) echo '{"data":[{"id":"m","providerID":"p","name":"'"$3"'","variants":[]}]}' ;; *) exit 9 ;; esac`+"\n")
	old := wslListRun
	t.Cleanup(func() { wslListRun = old })
	wslListRun = func(ctx context.Context, stdin string, args ...string) (string, error) {
		if !reflect.DeepEqual(args[:5], []string{"-d", "Ubuntu", "-e", "sh", "-c"}) || len(args) != 7 {
			t.Fatalf("args %q", args)
		}
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "echo rc chatter; echo rc warning >&2\n"+args[6])
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := runWslListCommand("Ubuntu", "agy", "models", "it's"); err != nil || strings.TrimSpace(out) != "m1\ttrue models it's" {
		t.Errorf("agy: %q %v", out, err)
	}
	out, err := runWslListCommand("Ubuntu", "omp", "models", "--json")
	if p := listProblemOf("omp", []string{"models", "--json"}, out, err); strings.TrimSpace(out) != "half" || *p != (listProblem{"failed", "omp models --json", "not signed in"}) {
		t.Errorf("omp: %q %v %+v", out, err, p)
	}
	if out, err := runWslListCommand("Ubuntu", "pi", "--list-models"); out != "" || !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("pi: %q %v", out, err)
	}
	if out, err := runWslListCommand("Ubuntu", "claude", claudeListArgs...); err != nil || strings.TrimSpace(out) != strings.TrimSpace(claudeListRequest) {
		t.Errorf("claude: %q %v", out, err)
	}
	// OpenCode is asked for the folder as the distro names it.
	out, err = runWslListCommand("Ubuntu", "opencode", "models", `\\wsl.localhost\Ubuntu\home\u\app`)
	if got := OpencodeListedModels(out); err != nil || len(got) != 1 || got[0].ID != "p/m" || !strings.HasSuffix(got[0].Label, "=%2Fhome%2Fu%2Fapp") {
		t.Errorf("opencode: %q %v", out, err)
	}
	if s := wslListScript("agy", nil); !strings.Contains(s, "''|/mnt/*)") {
		t.Errorf("a Windows shim counts: %s", s)
	}
}
