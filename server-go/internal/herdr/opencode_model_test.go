package herdr

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const ocTwoList = `{"location":{"directory":"/w"},"data":[
{"id":"fake-a","providerID":"fake","name":"Fake A","enabled":true,"settings":{"apiKey":"sk-SECRET"},"variants":[{"id":"high"},{"id":"low"},{"id":"default"},{"id":"low"}]},
{"id":"team/fake-b","providerID":"fake","name":" ","variants":[{"id":"high"}]},
{"id":"off","providerID":"fake","name":"Off","enabled":false,"variants":[]},
{"id":"fake-a","providerID":"fake","name":"Again","enabled":true},
{"id":"plain","providerID":"other","name":"Plain","enabled":true},
{"id":"","providerID":"other"}]}`

func TestOpencodeListedModels(t *testing.T) {
	want := []AgentModel{
		{ID: "fake/fake-a", Label: "Fake A", Group: "fake", Efforts: []string{"low", "high"}, HasEfforts: true},
		{ID: "fake/team/fake-b", Label: "team/fake-b", Group: "fake", Efforts: []string{"high"}, HasEfforts: true},
		{ID: "other/plain", Label: "Plain", Group: "other", Efforts: []string{}, HasEfforts: true},
	}
	if got := OpencodeListedModels(ocTwoList); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	one := []AgentModel{{ID: "opencode/big-pickle", Label: "big-pickle", Group: "opencode"}, {ID: "openrouter/z-ai/glm-5", Label: "z-ai/glm-5", Group: "openrouter"}}
	if got := OpencodeListedModels("Loading models\nopencode/big-pickle\nopenrouter/z-ai/glm-5\r\nopencode/big-pickle\n"); !reflect.DeepEqual(got, one) {
		t.Fatalf("%+v", got)
	}
	for _, bad := range []string{"", "{", `{"message":"no"}`, "nope"} {
		if got := OpencodeListedModels(bad); got == nil || len(got) != 0 {
			t.Fatalf("%q: %+v", bad, got)
		}
	}
	if !opencodeSwitches(want) || opencodeSwitches(one) || opencodeSwitches(nil) {
		t.Fatal("opencodeSwitches")
	}
}

func TestOpencodeListAsksByVersion(t *testing.T) {
	for _, c := range []struct{ version, asks string }{
		{"opencode v2.5.1", "api GET /api/model?location%5Bdirectory%5D=%2Fw+x%2Fp"},
		{"1.18.3", "models"},
		{"0.9.1", "models"},
		{"opencode v11.0.0", "api GET /api/model?location%5Bdirectory%5D=%2Fw+x%2Fp"},
	} {
		var asked []string
		out, err := opencodeList(func(args ...string) (string, error) {
			if args[0] == "--version" {
				return c.version + "\n", nil
			}
			asked = append(asked, strings.Join(args, " "))
			return ocTwoList, nil
		}, "/w x/p")
		if err != nil || out != ocTwoList || !reflect.DeepEqual(asked, []string{c.asks}) {
			t.Errorf("%s: %q %v %v", c.version, asked, out, err)
		}
	}
	// An error's text isn't a list.
	out, err := opencodeList(func(args ...string) (string, error) {
		if args[0] == "--version" {
			return "opencode v2.5.1", nil
		}
		return `{"message":"broken"}`, errors.New("exit status 1")
	}, "/w")
	if out != "" || err == nil {
		t.Fatal(out, err)
	}
}

func TestOpencodeModelsDir(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(p ...string) string {
		d := filepath.Join(append([]string{home}, p...)...)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	own := mk("own")
	mk("own", ".git")
	os.WriteFile(filepath.Join(own, "opencode.jsonc"), []byte("{}"), 0o644)
	dot := mk("dot")
	mk("dot", ".opencode")
	plain := mk("plain")
	mk("plain", ".git")
	// Its repository's root ends the search: what is above isn't the project's.
	mk("up", ".opencode")
	mk("up", "repo", ".git")
	for cwd, want := range map[string]string{
		own: own, mk("own", "a", "b"): own, mk("dot", "x"): dot,
		plain: home, mk("plain", "a"): home, mk("up", "repo", "a"): home,
		home: home, "": home, "rel": home, filepath.Join(home, "gone"): home,
	} {
		if got := opencodeModelsDir(cwd, home); got != want {
			t.Errorf("%q: %q, want %q", cwd, got, want)
		}
	}
}

// The route says OpenCode's models, how a chat is started on one, and that
// a running one can be switched; one project's own list isn't saved.
func TestOpencodeModelsRoute(t *testing.T) {
	dir := t.TempDir()
	home, proj := filepath.Join(dir, "home"), filepath.Join(dir, "proj")
	for _, d := range []string{home, filepath.Join(proj, ".opencode")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	none := ""
	s := &Service{}
	cache := filepath.Join(dir, "models.json")
	s.models.cachePath = func() string { return cache }
	s.models.roots = func(cwd string) AgentConfigRoots {
		return AgentConfigRoots{Env: map[string]string{}, Home: home, Cwd: cwd, Managed: &none}
	}
	list := ocTwoList
	var asked []string
	s.models.list = func(name string, args ...string) (string, error) {
		asked = append(asked, strings.Join(append([]string{name}, args...), " "))
		return list, nil
	}
	get := func(q string) string {
		w := httptest.NewRecorder()
		if err := s.agentModelsRoute(w, httptest.NewRequest("GET", "/api/herdr/models"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}
	models := `{"models":[{"id":"fake/fake-a","label":"Fake A","group":"fake","efforts":["low","high"]},{"id":"fake/team/fake-b","label":"team/fake-b","group":"fake","efforts":["high"]},{"id":"other/plain","label":"Plain","group":"other","efforts":[]}],"efforts":[],"launch":`
	want := models + `{"model":["--model","{model}"],"effort":["--variant","{effort}"]},"switch":true}`
	if got := get("?agent=opencode"); got != want {
		t.Fatal(got)
	}
	if got := get("?agent=opencode&cwd=" + proj); got != want {
		t.Fatal(got)
	}
	if want := []string{"opencode models", "opencode models " + proj}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("%q", asked)
	}
	var saved []byte // written after the answer
	for end := time.Now().Add(5 * time.Second); len(saved) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		saved, _ = os.ReadFile(cache)
	}
	if !strings.Contains(string(saved), "fake/fake-a") || strings.Contains(string(saved), proj) || strings.Contains(string(saved), "SECRET") {
		t.Fatalf("saved: %s", saved)
	}
	// OpenCode 1: its window takes a model, and can't be switched.
	roots, lister := s.models.roots, s.models.list
	s = &Service{}
	s.models.roots, s.models.list = roots, lister
	s.models.cachePath = func() string { return "" }
	list = "opencode/big-pickle\n"
	if got := get("?agent=opencode"); got != `{"models":[{"id":"opencode/big-pickle","label":"big-pickle","group":"opencode"}],"efforts":[],"launch":{"model":["--model","{model}"]}}` {
		t.Fatal(got)
	}
}

// ocRig is a call router with a fake OpenCode.
type ocRig struct {
	r       *CallRouter
	ran     []string // what the opencode command was run with
	sent    []string // what herdr was asked
	lines   []string // what other machines ran
	answers map[string]string
	fails   map[string]string
	models  []AgentModel
	fresh   []AgentModel
	remote  string
	argv    []any
}

// ocNoPause drops the waits between asks, and counts them.
func ocNoPause(t *testing.T) *int {
	was, n := opencodePause, new(int)
	opencodePause = func(time.Duration) { *n++ }
	t.Cleanup(func() { opencodePause = was })
	return n
}

// A folder OpenCode has only just been told of has no models at first, and
// no default: both are asked for again until it has loaded them.
func TestOpencodeWaitsForAFolderToLoad(t *testing.T) {
	paused := ocNoPause(t)
	asks, loadedAt := 0, 3
	run := func(args ...string) (string, error) {
		if args[0] == "--version" {
			return "opencode v2.5.1", nil
		}
		if asks++; asks < loadedAt {
			return `{"location":{"directory":"/w"},"data":[]}`, nil
		}
		return ocTwoList, nil
	}
	out, err := opencodeList(run, "/w")
	if err != nil || len(OpencodeListedModels(out)) != 3 || asks != 3 || *paused != 2 {
		t.Fatalf("%v asks=%d pauses=%d %s", err, asks, *paused, out)
	}
	// One with none at all ends too.
	asks, loadedAt, *paused = 0, 1000, 0
	if out, err := opencodeList(run, "/w"); err != nil || len(OpencodeListedModels(out)) != 0 || asks != 6 || *paused != 5 {
		t.Fatalf("%v asks=%d pauses=%d", err, asks, *paused)
	}
	n := 0
	o := &OpencodeModels{Run: func(string, ...string) (string, error) {
		if n++; n < 2 {
			return `{"data":null}`, nil
		}
		return `{"data":{"id":"fake-a","providerID":"fake"}}`, nil
	}}
	if id, err := o.defaultModel("/w"); err != nil || id != "fake/fake-a" || n != 2 {
		t.Fatal(id, err, n)
	}
}

func newOcRig(t *testing.T, panes ...any) *ocRig {
	ocNoPause(t)
	g := &ocRig{models: OpencodeListedModels(ocTwoList), answers: map[string]string{}, fails: map[string]string{}}
	g.r = NewCallRouter(t.TempDir(),
		func(method string, params any, _ time.Duration) (any, error) {
			if method == "pane.process_info" {
				return obj("process_info", obj("foreground_processes", []any{obj("argv", g.argv)})), nil
			}
			g.sent = append(g.sent, method+" "+jsonx.MarshalString(params))
			return obj("ok", true), nil
		},
		ocCore{g}, func() (bool, bool) { return true, true },
		func() *jsonx.Object { return obj("workspaces", []any{}, "panes", panes) }, func() {})
	g.r.Home = func() string { return "/home/u" }
	g.r.Sleep = func(int) {}
	g.r.Opencode = &OpencodeModels{
		Models: func(dir string, again bool) []AgentModel {
			if again {
				g.ran = append(g.ran, "relist "+dir)
				return g.fresh
			}
			return g.models
		},
		Run: func(dir string, args ...string) (string, error) {
			line := strings.Join(args, " ")
			g.ran = append(g.ran, dir+"$ "+line)
			for k, v := range g.fails {
				if strings.HasPrefix(line, k) {
					return v, errors.New("exit status 1")
				}
			}
			for k, v := range g.answers {
				if strings.HasPrefix(line, k) {
					return v, nil
				}
			}
			return "", nil
		},
	}
	return g
}

// ocCore is Herdr Core with another machine.
type ocCore struct{ g *ocRig }

func (c ocCore) Call(method string, params *jsonx.Object, _ time.Duration) (any, error) {
	c.g.sent = append(c.g.sent, "core "+method+" "+jsonx.MarshalString(params))
	return obj("ok", true), nil
}
func (c ocCore) HasAgent(string) bool { return true }
func (c ocCore) MachineExec() MachineExec {
	return func(machine, line string, _ int) (MachineResult, error) {
		c.g.lines = append(c.g.lines, machine+"$ "+line)
		return MachineResult{Stdout: []byte(c.g.remote)}, nil
	}
}

func (g *ocRig) start(args ...string) (string, error) {
	g.ran, g.sent, g.lines = nil, nil, nil
	_, err := g.r.CallDirect("agent.start", obj("pane_id", "p1", "kind", "opencode", "args", strs(args)), time.Second)
	return strings.Join(g.sent, "\n"), err
}

func (g *ocRig) prompt(target, text string) (any, error) {
	g.ran, g.sent, g.lines = nil, nil, nil
	return g.r.CallDirect("agent.prompt", obj("target", target, "text", text), time.Second)
}

func ocPane(id, session string) *jsonx.Object {
	p := obj("pane_id", id, "agent", "opencode", "cwd", "/w")
	if session != "" {
		p.Set("agent_session", obj("value", session))
	}
	return p
}

func sentArgs(args string) string {
	return `agent.start {"pane_id":"p1","kind":"opencode","args":[` + args + `]}`
}

func TestOpencodeStartsOnAModel(t *testing.T) {
	g := newOcRig(t, ocPane("p1", ""))
	g.answers["api POST /api/session"] = `{"data":{"id":"ses_New1"}}`
	// OpenCode 2: a session on the model, opened by its window.
	got, err := g.start("--model", "fake/team/fake-b", "--variant", "high", "--auto")
	if err != nil || got != sentArgs(`"--session","ses_New1","--auto"`) {
		t.Fatal(got, err)
	}
	if want := []string{`/w$ api POST /api/session -d {"location":{"directory":"/w"},"model":{"id":"team/fake-b","providerID":"fake","variant":"high"}}`}; !reflect.DeepEqual(g.ran, want) {
		t.Fatalf("%q", g.ran)
	}
	// Only a level: on the folder's default model.
	g.answers["api GET /api/model/default"] = `{"data":{"id":"fake-a","providerID":"fake"}}`
	if got, err := g.start("--variant=low"); err != nil || got != sentArgs(`"--session","ses_New1"`) || !strings.Contains(g.ran[1], `"id":"fake-a","providerID":"fake","variant":"low"`) {
		t.Fatal(got, err, g.ran)
	}
	g.answers["api GET /api/model/default"] = `{"data":null}`
	if _, err := g.start("--variant=low"); err == nil || err.Error() != "Choose a model first" {
		t.Fatal(err)
	}
	// A chat opened again goes on in its session.
	if got, err := g.start("--session", "ses_Old", "-m", "fake/fake-a"); err != nil || got != sentArgs(`"--session","ses_Old"`) ||
		!strings.HasPrefix(g.ran[0], `/w$ api POST /api/session/ses_Old/model -d {"model":`) {
		t.Fatal(got, err, g.ran)
	}
	// Nothing chosen: as it came, with nothing asked.
	if got, err := g.start("--auto"); err != nil || got != sentArgs(`"--auto"`) || len(g.ran) != 0 {
		t.Fatal(got, err, g.ran)
	}
	// What OpenCode doesn't have starts nothing.
	for args, want := range map[string]string{
		"--model fake/gone":                 "OpenCode has no model fake/gone",
		"--model fake/fake-a --variant max": "fake/fake-a has no variant max",
	} {
		if got, err := g.start(strings.Fields(args)...); err == nil || err.Error() != want || got != "" {
			t.Errorf("%s: %v %s", args, err, got)
		}
	}
	// No list at all: with what OpenCode said of it.
	why := ""
	none := &OpencodeModels{Models: func(string, bool) []AgentModel { return nil }, Problem: func(string) string { return why }}
	for said, want := range map[string]string{"": "OpenCode didn't list its models", "port 49374 is in use": "OpenCode didn't list its models: port 49374 is in use"} {
		why = said
		if _, _, err := none.find("/w", "fake/fake-a"); err == nil || err.Error() != want {
			t.Errorf("no list: %v, want %s", err, want)
		}
	}
	// One it has only just been given is found by asking again.
	g.fresh = []AgentModel{{ID: "new/one", HasEfforts: true}}
	if got, err := g.start("--model", "new/one"); err != nil || got != sentArgs(`"--session","ses_New1"`) {
		t.Fatal(got, err)
	}
	g.fails["api POST /api/session"] = `{"_tag":"BadRequest","message":"no such folder"}`
	if got, err := g.start("--model", "fake/fake-a"); err == nil || err.Error() != "OpenCode: no such folder" || got != "" {
		t.Fatal(got, err)
	}
	// OpenCode 1's window takes the model itself.
	g.models, g.fresh = OpencodeListedModels("opencode/big-pickle\n"), nil
	if got, err := g.start("--model", "opencode/big-pickle", "--variant", "high", "--auto"); err != nil || got != sentArgs(`"--model","opencode/big-pickle","--auto"`) || len(g.ran) != 0 {
		t.Fatal(got, err, g.ran)
	}
	// Another agent's arguments are its own.
	if _, err := g.r.CallDirect("agent.start", obj("pane_id", "p1", "kind", "pi", "args", strs([]string{"--model", "x/y"})), time.Second); err != nil || !strings.HasSuffix(g.sent[len(g.sent)-1], `"args":["--model","x/y"]}`) {
		t.Fatal(g.sent, err)
	}
}

func TestOpencodeStartsOnAnotherMachine(t *testing.T) {
	id := CorePrefix + "mini/w1:p1"
	if MachineOf(fromCoreID(id)) != "mini" {
		t.Fatalf("the id's machine: %q", MachineOf(fromCoreID(id)))
	}
	g := newOcRig(t, ocPane(id, ""))
	start := func() (string, error) {
		g.ran, g.sent, g.lines = nil, nil, nil
		_, err := g.r.CallDirect("agent.start", obj("pane_id", id, "kind", "opencode", "args", strs([]string{"--model", "it's/x", "--variant", "low", "--auto"})), time.Second)
		return strings.Join(g.sent, "\n"), err
	}
	for remote, want := range map[string]string{
		`{"data":{"id":"ses_R"}}`: `"args":["--session","ses_R","--auto"]`,
		"alma:one\n":              `"args":["--model","it's/x","--auto"]`,
	} {
		g.remote = remote
		if got, err := start(); err != nil || !strings.Contains(got, want) || len(g.ran) != 0 {
			t.Errorf("%q: %s %v %q", remote, got, err, g.ran)
		}
	}
	if len(g.lines) != 1 || !strings.HasPrefix(g.lines[0], "mini$ cd '/w' && ") || !strings.Contains(g.lines[0], `grep -qxF 'it'\''s/x'`) {
		t.Fatalf("%q", g.lines)
	}
	for remote, want := range map[string]string{
		"alma:none":  "OpenCode isn't installed on mini",
		"alma:model": "OpenCode on mini has no model it's/x",
		"":           "OpenCode on mini made no session",
	} {
		g.remote = remote
		if got, err := start(); err == nil || err.Error() != want || got != "" {
			t.Errorf("%q: %v %s", remote, err, got)
		}
	}
	// A running one isn't switched from here, and says so.
	if _, err := g.prompt(id, "/model fake/fake-a"); err == nil || !strings.Contains(err.Error(), "can't be switched here on mini") || len(g.sent) != 0 {
		t.Fatal(err, g.sent)
	}
}

func TestOpencodeSwitchesARunningChat(t *testing.T) {
	g := newOcRig(t, ocPane("p1", "ses_A"), ocPane("p2", ""), obj("pane_id", "p3", "agent", "pi", "cwd", "/w"))
	g.answers["api GET /api/session/ses_A"] = `{"data":{"id":"ses_A","model":{"id":"fake-a","providerID":"fake","variant":"high"}}}`
	last := func() string {
		if len(g.ran) == 0 {
			return ""
		}
		return g.ran[len(g.ran)-1]
	}
	post := func(model string) string { return `/w$ api POST /api/session/ses_A/model -d {"model":` + model + `}` }
	for text, want := range map[string]string{
		"/model fake/team/fake-b": post(`{"id":"team/fake-b","providerID":"fake","variant":"high"}`), // it has the level: kept
		"/model other/plain":      post(`{"id":"plain","providerID":"other"}`),                       // it doesn't: dropped
		"/effort low":             post(`{"id":"fake-a","providerID":"fake","variant":"low"}`),
		"/effort default":         post(`{"id":"fake-a","providerID":"fake"}`),
	} {
		res, err := g.prompt("p1", text)
		if err != nil || jsonx.MarshalString(res) != `{"typed":true}` || last() != want || len(g.sent) != 0 {
			t.Errorf("%s: %v %v %q %q", text, jsonx.MarshalString(res), err, g.ran, g.sent)
		}
	}
	for text, want := range map[string]string{
		"/model fake/gone": "OpenCode has no model fake/gone",
		"/effort max":      "fake/fake-a has no variant max",
	} {
		if _, err := g.prompt("p1", text); err == nil || err.Error() != want || strings.Contains(strings.Join(g.ran, "\n"), "POST") || len(g.sent) != 0 {
			t.Errorf("%s: %v %q %q", text, err, g.ran, g.sent)
		}
	}
	// Words that only look like it, and other agents' commands, are typed.
	for _, c := range [][2]string{{"p1", "/model"}, {"p1", "/models"}, {"p1", "/model is a word"}, {"p1", "use /model x/y"}, {"p3", "/model fake/fake-a"}} {
		if _, err := g.prompt(c[0], c[1]); err != nil || len(g.sent) == 0 || len(g.ran) != 0 {
			t.Errorf("%v: %v %q %q", c, err, g.sent, g.ran)
		}
	}
	// A chat with no message yet has its session in its arguments, or none.
	g.argv = []any{"opencode", "--session", "ses_Args"}
	if _, err := g.prompt("p2", "/model fake/fake-a"); err != nil || !strings.Contains(last(), "/api/session/ses_Args/model") {
		t.Fatal(err, g.ran)
	}
	g.argv = []any{"opencode"}
	if _, err := g.prompt("p2", "/model fake/fake-a"); err == nil || !strings.Contains(err.Error(), "Send OpenCode a message first") {
		t.Fatal(err)
	}
	// On a server of its own, the service's switch wouldn't reach it.
	for _, a := range []string{"--standalone", "--server=http://x"} {
		g.argv = []any{"opencode", a}
		if _, err := g.prompt("p1", "/model fake/fake-a"); err == nil || !strings.Contains(err.Error(), "a server of its own") || len(g.ran) != 0 {
			t.Fatal(a, err, g.ran)
		}
	}
	// OpenCode 1 can't be switched from outside: its own window gets the words.
	g.argv, g.models = nil, OpencodeListedModels("opencode/big-pickle\n")
	if _, err := g.prompt("p1", "/model opencode/big-pickle"); err != nil || len(g.sent) == 0 {
		t.Fatal(err, g.sent)
	}
}
