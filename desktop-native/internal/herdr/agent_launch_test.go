package herdr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// A new chat starts its agent on the model and level picked, with the
// arguments the host says the agent takes them by.
func TestAgentLaunch(t *testing.T) {
	var v any
	json.Unmarshal([]byte(`{"models":[
		{"id":"gpt-6.2-sol","label":"GPT-6.2-Sol","description":"Fast.","efforts":["low","high"],"defaultEffort":"low"},
		{"id":"z-ai/glm-5","group":"openrouter","efforts":[]},
		{"id":"opus[1m]","label":"Opus (1M context)"},
		{"id":"bad id"}],
		"efforts":["low","medium","high","xhigh"],
		"launch":{"model":["-m","{model}"],"effort":["-c","model_reasoning_effort={effort}"]}}`), &v)
	l := ParseAgentLaunch(v)
	if !l.CanPick() || len(l.Models) != 3 {
		t.Fatalf("%+v", l)
	}
	if m := l.Model("gpt-6.2-sol"); m == nil || m.Description != "Fast." || m.DefaultEffort != "low" || !reflect.DeepEqual(m.Efforts, []string{"low", "high"}) {
		t.Fatalf("%+v", m)
	}
	for _, c := range []struct {
		model, effort string
		want          []string
	}{
		{"", "", nil},
		{"", "xhigh", []string{"-c", "model_reasoning_effort=xhigh"}},
		{"gpt-6.2-sol", "high", []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
		{"gpt-6.2-sol", "xhigh", []string{"-m", "gpt-6.2-sol"}}, // not one of its levels
		{"z-ai/glm-5", "high", []string{"-m", "z-ai/glm-5"}},    // doesn't think
		{"custom-model", "medium", []string{"-m", "custom-model", "-c", "model_reasoning_effort=medium"}},
		{"--yolo", "", nil},
		{"two words", "", nil},
	} {
		if got := l.Args(c.model, c.effort); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Args(%q, %q) = %q, want %q", c.model, c.effort, got, c.want)
		}
	}
	if got := l.EffortsFor("z-ai/glm-5"); len(got) != 0 {
		t.Errorf("glm-5 levels %q", got)
	}

	// An older host, or an agent with no flag: no pickers, no arguments.
	json.Unmarshal([]byte(`{"models":[{"id":"opus"}],"efforts":["low"]}`), &v)
	if l := ParseAgentLaunch(v); l.CanPick() || l.Args("opus", "low") != nil || l.EffortsFor("opus") != nil {
		t.Errorf("no launch: %+v", l)
	}
	// A template without its placeholder isn't used.
	json.Unmarshal([]byte(`{"models":[],"efforts":["low"],"launch":{"model":["--model"],"effort":["--effort","{effort}"]}}`), &v)
	if l := ParseAgentLaunch(v); l.CanPick() || l.EffortArgs == nil {
		t.Errorf("bad template: %+v", l)
	}

	// OpenCode: whether a running chat's model can be switched by the host.
	for body, want := range map[string]bool{
		`{"models":[{"id":"a/b"}],"launch":{"model":["--model","{model}"]},"switch":true}`: true,
		`{"models":[{"id":"a/b"}],"launch":{"model":["--model","{model}"]}}`:               false,
	} {
		json.Unmarshal([]byte(body), &v)
		if l := ParseAgentLaunch(v); l.Switch != want || !l.CanPick() {
			t.Errorf("%s: %+v", body, l)
		}
	}
}

func TestShellWords(t *testing.T) {
	if got := ShellWords([]string{"claude", "--model", "opus[1m]", "--effort", "high", "it's"}); got != `claude --model 'opus[1m]' --effort high 'it'\''s'` {
		t.Error(got)
	}
	if got := ShellWords([]string{"pi", ""}); got != "pi ''" {
		t.Error(got)
	}
}

// The answer's current is what the agent starts on with no flags, from its
// own config; the pickers name it instead of "Default". Either half may be
// missing, and an older host sends none.
func TestAgentLaunchCurrent(t *testing.T) {
	var v any
	json.Unmarshal([]byte(`{"models":[
		{"id":"opus","label":"Opus"},
		{"id":"gpt-6-luna","label":"GPT-6-Luna","efforts":["medium","high","xhigh"],"defaultEffort":"high"},
		{"id":"gpt-6.2-sol","label":"GPT-6.2-Sol","efforts":["low","medium"],"defaultEffort":"medium"},
		{"id":"glm","efforts":[]}],
		"efforts":["low","medium","high","xhigh","max"],
		"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},
		"current":{"model":" opus ","effort":"High"}}`), &v)
	l := ParseAgentLaunch(v)
	if l.CurrentModel != "opus" || l.CurrentEffort != "high" {
		t.Fatalf("current %q %q", l.CurrentModel, l.CurrentEffort)
	}
	for _, c := range []struct{ id, want string }{
		{"opus", "Opus"},
		{"OPUS", "Opus"},
		{"claude-opus-5-5", "Opus 5.5"},
		{"sonnet[1m]", "Sonnet (1M)"},
		{"glm", "glm"},
		{"some-model", "some-model"},
	} {
		if got := l.ModelName(c.id); got != c.want {
			t.Errorf("ModelName(%q) = %q, want %q", c.id, got, c.want)
		}
	}
	if l.StartModel("") != "opus" || l.StartModel("gpt-6-luna") != "gpt-6-luna" {
		t.Errorf("StartModel")
	}
	for _, c := range []struct{ model, effort, want string }{
		{"", "", "high"},              // the config's
		{"", "low", "low"},            // a pick wins
		{"gpt-6-luna", "", "high"},    // the config's, which Luna takes
		{"gpt-6.2-sol", "", "medium"}, // Sol doesn't take high: its own default
		{"glm", "", ""},               // doesn't think
		{"custom-model", "", "high"},  // unlisted: the config's
	} {
		if got := l.StartEffort(c.model, c.effort); got != c.want {
			t.Errorf("StartEffort(%q, %q) = %q, want %q", c.model, c.effort, got, c.want)
		}
	}
	if got := l.Levels("gpt-6.2-sol", nil); !reflect.DeepEqual(got, []string{"low", "medium"}) {
		t.Errorf("Sol's levels %q", got)
	}
	if got := l.Levels("opus", nil); len(got) != 5 {
		t.Errorf("Opus' levels %q", got)
	}
	if got := (AgentLaunch{}).Levels("x", CodexEfforts); !reflect.DeepEqual(got, CodexEfforts) {
		t.Errorf("fallback levels %q", got)
	}

	// Only the effort known: the model chip has nothing to name, the
	// effort chip still has.
	json.Unmarshal([]byte(`{"models":[{"id":"gpt-6-luna","efforts":["medium","high"],"defaultEffort":"high"}],"efforts":["low"],
		"launch":{"model":["-m","{model}"]},"current":{"effort":"medium"}}`), &v)
	l = ParseAgentLaunch(v)
	if l.CurrentModel != "" || l.StartEffort("", "") != "medium" || l.StartEffort("gpt-6-luna", "") != "medium" {
		t.Errorf("effort only: %+v", l)
	}
	// An older host: nothing current, and a model's own default still says.
	json.Unmarshal([]byte(`{"models":[{"id":"gpt-6-luna","efforts":["medium","high"],"defaultEffort":"high"}]}`), &v)
	l = ParseAgentLaunch(v)
	if l.CurrentModel != "" || l.CurrentEffort != "" || l.StartEffort("", "") != "" || l.StartEffort("gpt-6-luna", "") != "high" {
		t.Errorf("older host: %+v", l)
	}
	// pi's provider/model default and non-thinking default model: EffortsFor("")
	// follows CurrentModel, so a non-thinking default model offers no effort picker.
	json.Unmarshal([]byte(`{"models":[
		{"id":"magpie/auto/gemini-4-neon","label":"auto/gemini-4-neon","group":"magpie"},
		{"id":"magpie/agy-tui/gemini-pro-orchestrator","label":"agy-tui/gemini-pro-orchestrator","group":"magpie","efforts":[]}],
		"efforts":["off","minimal","low","medium","high","xhigh","max"],
		"launch":{"model":["--model","{model}"],"effort":["--thinking","{effort}"]},
		"current":{"model":"magpie/auto/gemini-4-neon","effort":"xhigh"}}`), &v)
	l = ParseAgentLaunch(v)
	if l.ModelName(l.StartModel("")) != "auto/gemini-4-neon" || l.StartEffort("", "") != "xhigh" || len(l.EffortsFor("")) != 7 {
		t.Errorf("pi thinking default: name=%q effort=%q levels=%v", l.ModelName(l.StartModel("")), l.StartEffort("", ""), l.EffortsFor(""))
	}
	l.CurrentModel = "magpie/agy-tui/gemini-pro-orchestrator"
	if got := l.EffortsFor(""); len(got) != 0 {
		t.Errorf("non-thinking default model efforts: %v", got)
	}
	if got := l.StartEffort("", ""); got != "" {
		t.Errorf("non-thinking default model start effort: %q", got)
	}
	if got := l.Args("", "xhigh"); len(got) != 0 {
		t.Errorf("non-thinking default model args: %v", got)
	}
}

// An empty list says why (Discord: jym); one that came, or that is still on
// its way, has nothing to say.
func TestLaunchProblem(t *testing.T) {
	const why = `"problem":{"code":"failed","command":"omp models --json","detail":"addon is 19.8.6"}`
	for in, want := range map[string]*LaunchProblem{
		`{"models":[],` + why + `}`:                                         {"failed", "omp models --json", "addon is 19.8.6"},
		`{"models":[],"problem":{"code":"missing","command":"agy models"}}`: {"missing", "agy models", ""},
		`{"models":[],"loading":true,` + why + `}`:                          nil,
		`{"models":[{"id":"m"}],` + why + `}`:                               nil,
		`{"models":[],"problem":"no"}`:                                      nil,
		`{"models":[]}`:                                                     nil,
	} {
		var v any
		if err := json.Unmarshal([]byte(in), &v); err != nil {
			t.Fatal(err)
		}
		if got := ParseAgentLaunch(v).Problem; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", in, got)
		}
	}
}

func TestAgentLaunchAccountRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("account") != "work+second" || q.Get("cwd") != "/my project" || q.Get("agent") != "codex" {
			t.Errorf("wrong catalog request %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		if q.Get("fast") == "1" {
			w.Write([]byte(`{"loading":true}`))
			return
		}
		w.Write([]byte(`{"models":[{"id":"demo"}]}`))
	}))
	defer srv.Close()
	b := &ChatBackend{Base: srv.URL, HTTP: srv.Client()}
	if l, ok := b.AgentLaunchOfFast(t.Context(), "codex", "/my project", "work+second"); !ok || !l.Loading {
		t.Fatal("fast request failed")
	}
	if l, ok := b.AgentLaunchOf(t.Context(), "codex", "/my project", "work+second"); !ok || l.Model("demo") == nil {
		t.Fatal("full request failed")
	}
}
