package providers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/modelcaps"
)

// g442Caps answers acpCatalog with a marker naming the model and its
// description.
type g442Caps struct{ fakeCaps }

func (g442Caps) Run(_ context.Context, _ bool, ops []modelcaps.Op) ([]any, error) {
	res := make([]any, len(ops))
	for i, op := range ops {
		o := jsonx.NewObject()
		if op.Fn == "acpCatalog" {
			o.Set("cat", op.ModelID+"|"+op.Description)
		}
		res[i] = o
	}
	return res, nil
}

type g442Said struct{ msg string }

func (e g442Said) Error() string    { return e.msg }
func (g442Said) AcpAgentSaid() bool { return true }

// G442: an ACP provider's model list is fetched in Go: the agent's
// session (configOptions first, else availableModels, the thinking depths
// on the current model), the linked API provider's list for Claude Code
// and Codex, the errors as Node words them, and the stored depths kept.
func TestG442ACPFetch(t *testing.T) {
	r := newRig(t)
	r.svc.Caps = g442Caps{}
	session := `{}`
	var runErr error
	runs := 0
	r.svc.ACPDiscover = func(ctx context.Context, db *sql.DB, row *jsonx.Object) (func() ([]byte, error), bool) {
		return func() ([]byte, error) {
			runs++
			if runErr != nil {
				return nil, runErr
			}
			return []byte(session), nil
		}, true
	}
	t.Setenv("ALMA_NODE_ACP_FETCH", "")

	// configOptions: the model option's string values; the current one
	// carries the effort option's depths and Fast.
	session = `{"sessionId":"s","configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"opus","options":[
			{"value":"opus","name":"Opus","description":"Opus 4.8 with 1M context"},
			{"value":"sonnet","name":"Sonnet"},
			{"value":7,"name":"bad"}]},
		{"id":"effort","category":"thought_level","type":"select","currentValue":"high","options":[
			{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}`
	r.insert(t, map[string]any{"id": "a", "type": "acp", "apiKey": "", "acpCommand": "claude-code-acp",
		"availableModels": `[{"id":"sonnet","name":"Sonnet","capabilities":{"reasoning":true,"reasoningLevels":["medium"],"acpEffortLevels":["medium","max"],"acpFastMode":true}}]`})
	code, o := r.fetchModels(t, "a")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["opus","sonnet"]` {
		t.Fatalf("fetch: %d %s", code, jsonx.MarshalString(o))
	}
	stored := r.stored(t, "a")
	for _, want := range []string{
		`{"id":"opus","name":"Opus","description":"Opus 4.8 with 1M context","capabilities":{"cat":"opus|Opus 4.8 with 1M context","streaming":true,"functionCalling":true`,
		// sonnet's earlier depths and Fast are kept: the session shows the current model's only
		`{"id":"sonnet","name":"Sonnet","capabilities":{"cat":"sonnet|","streaming":true,"functionCalling":true,"reasoning":true,"reasoningLevels":["medium"],"acpEffortLevels":["medium","max"],"acpFastMode":true}`,
	} {
		if !strings.Contains(stored, want) {
			t.Errorf("stored lacks %s in %s", want, stored)
		}
	}
	if !strings.Contains(stored, `"acpEffortLevels":["low","high"]`) {
		t.Errorf("current model lacks the session depths: %s", stored)
	}
	// autoDetectedCapabilities is the fetched list, before the kept depths
	if a := jsonx.MarshalString(o.Val("models")); strings.Contains(a, `"max"`) {
		t.Errorf("answer models carry kept depths: %s", a)
	}

	// legacy availableModels: display names are normalised
	session = `{"sessionId":"s","models":{"currentModelId":"x","availableModels":[
		"Default (recommended)","gpt-5",{"modelId":"gpt-5-codex-low","name":"Low"},{"name":"Opus Plan"},{"id":"m","description":""},{}]}}`
	r.insert(t, map[string]any{"id": "b", "type": "acp", "acpCommand": "gemini"})
	code, o = r.fetchModels(t, "b")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["default","gpt-5","gpt-5-codex-low","opus","m","model-5"]` {
		t.Fatalf("legacy: %d %s", code, jsonx.MarshalString(o))
	}
	for _, want := range []string{`{"id":"default","name":"Default (recommended)"`, `{"id":"gpt-5-codex-low","name":"Low"`, `{"id":"opus","name":"Opus Plan"`, `{"id":"m","name":"m","capabilities"`, `{"id":"model-5","name":"Model 6"`} {
		if s := r.stored(t, "b"); !strings.Contains(s, want) {
			t.Errorf("legacy stored lacks %s in %s", want, s)
		}
	}

	// nothing offered: one default model
	session = `{"sessionId":"s"}`
	r.insert(t, map[string]any{"id": "c", "type": "acp", "acpCommand": "x-acp"})
	code, _ = r.fetchModels(t, "c")
	if s := r.stored(t, "c"); code != 200 || s != `[{"id":"default","name":"Default","capabilities":{"streaming":true,"functionCalling":true}}]` {
		t.Fatalf("default: %d %s", code, s)
	}

	// no command: 400 before anything runs
	r.insert(t, map[string]any{"id": "d", "type": "acp"})
	before := runs
	if code, o = r.fetchModels(t, "d"); code != 400 || o.Val("error") != "ACP command is required for ACP providers" || runs != before {
		t.Fatalf("no command: %d %s", code, jsonx.MarshalString(o))
	}

	// errors
	for _, c := range []struct {
		err           error
		error, detail string
	}{
		{g442Said{`"x-acp" failed to start: no key`}, `"x-acp" failed to start: no key`, ""},
		{errors.New(`Timeout: "x-acp" did not respond. Make sure it is installed and working.`), `Timeout: "x-acp" did not respond. Make sure it is installed and working.`, "Run: "},
		{errors.New("spawn x ENOENT"), `Command "x-acp" not found. Please install it first.`, "Run: "},
		{errors.New("Authentication required"), "Failed to discover ACP models: Authentication required", `Sign in to "x-acp" in a terminal, or enter its API key here`},
		{errors.New("boom"), "Failed to discover ACP models: boom", "Make sure the ACP command is installed and accessible in your PATH"},
	} {
		runErr = c.err
		code, o = r.fetchModels(t, "c")
		d, _ := o.Val("details").(string)
		if code != 500 || o.Val("error") != c.error || !strings.HasPrefix(d, c.detail) || (c.detail == "") != !o.Has("details") {
			t.Errorf("%v: %d %s", c.err, code, jsonx.MarshalString(o))
		}
	}
	runErr = nil

	// the linked provider's list for Claude Code; a failure falls back to the agent
	status := 200
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/models" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(`{"data":[{"id":"claude-vision-x","display_name":"Claude X"},{"name":"named"}]}`))
	}
	r.insert(t, map[string]any{"id": "lk", "type": "anthropic", "apiKey": "lk-k", "baseURL": r.url})
	r.insert(t, map[string]any{"id": "e", "type": "acp", "acpCommand": "claude-code-acp", "acpApiProviderId": "lk"})
	before = runs
	code, o = r.fetchModels(t, "e")
	if code != 200 || runs != before || jsonx.MarshalString(o.Val("data")) != `["claude-vision-x","named"]` {
		t.Fatalf("linked: %d %s (runs %d)", code, jsonx.MarshalString(o), runs-before)
	}
	if s := r.stored(t, "e"); !strings.Contains(s, `{"id":"claude-vision-x","name":"Claude X","capabilities":{"vision":true,"streaming":true,"functionCalling":true}}`) ||
		!strings.Contains(s, `{"id":"named","name":"named","capabilities":{"vision":false,`) {
		t.Errorf("linked stored %s", s)
	}
	q := r.up.take()
	if len(q) != 1 || q[0].Header.Get("x-api-key") != "lk-k" || q[0].Header.Get("anthropic-version") != "2023-06-01" {
		t.Fatalf("linked requests %v", q)
	}
	status = 500
	session = `{"sessionId":"s"}`
	if code, _ = r.fetchModels(t, "e"); code != 200 || runs != before+1 {
		t.Fatalf("linked failure: %d runs %d", code, runs-before)
	}
	r.up.take()

	// Codex: the OpenAI-shaped list, names are the ids
	status = 200
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte(`{"data":[{"id":"gpt-x","name":"GPT"}]}`))
	}
	r.insert(t, map[string]any{"id": "oa", "type": "openai", "apiKey": "oa-k", "baseURL": r.url + "/v1"})
	r.insert(t, map[string]any{"id": "f", "type": "acp", "acpCommand": "codex-acp", "acpApiProviderId": "oa"})
	code, _ = r.fetchModels(t, "f")
	if s := r.stored(t, "f"); code != 200 || s != `[{"id":"gpt-x","name":"gpt-x","capabilities":{"streaming":true,"functionCalling":true}}]` {
		t.Fatalf("codex linked: %d %s", code, s)
	}
	if q := r.up.take(); len(q) != 1 || q[0].URL.Path != "/v1/models" || q[0].Header.Get("Authorization") != "Bearer oa-k" {
		t.Fatalf("codex requests %v", q)
	}

	// odd shapes and the env switch leave it to Node
	session = `{"sessionId":"s","models":{"availableModels":{"a":1}}}`
	if _, err := r.do(t, "POST", "/api/providers/c/models/fetch", ""); httpx.DeferWhy(err) == "" {
		t.Errorf("odd shape answered in Go: %v", err)
	}
	t.Setenv("ALMA_NODE_ACP_FETCH", "1")
	if _, err := r.do(t, "POST", "/api/providers/c/models/fetch", ""); httpx.DeferWhy(err) != "provider type acp" {
		t.Errorf("env switch: %v", err)
	}
	t.Setenv("ALMA_NODE_ACP_FETCH", "")
	r.svc.ACPDiscover = func(context.Context, *sql.DB, *jsonx.Object) (func() ([]byte, error), bool) { return nil, false }
	if _, err := r.do(t, "POST", "/api/providers/c/models/fetch", ""); httpx.DeferWhy(err) != "acp launch" {
		t.Errorf("no launch: %v", err)
	}
}

// G442: keepACPCaps copies the stored depths and Fast only where the
// fetch lacks them.
func TestG442KeepACPCaps(t *testing.T) {
	parse := func(s string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	caps := parse(`{"streaming":true}`)
	if got := keepACPCaps(caps, nil); got != caps {
		t.Error("no stored model")
	}
	ex := parse(`{"capabilities":{"acpEffortLevels":["a"],"acpFastMode":true}}`)
	got := jsonx.MarshalString(keepACPCaps(caps, ex))
	if got != `{"streaming":true,"reasoning":true,"acpEffortLevels":["a"],"acpFastMode":true}` {
		t.Errorf("kept %s", got)
	}
	if jsonx.MarshalString(caps) != `{"streaming":true}` {
		t.Error("caps changed in place")
	}
	own := parse(`{"acpEffortLevels":["b"],"acpFastMode":true}`)
	if got := keepACPCaps(own, ex); got != own {
		t.Error("own depths replaced")
	}
}

// Grouped SessionConfigSelectGroup choices (such as dsh --profile acp with
// Magpie configured as a provider) are flattened instead of falling back to
// a single Default model (X: @CNSA0422).
func TestG442GroupedConfigOptionsDSH(t *testing.T) {
	r := newRig(t)
	r.svc.Caps = g442Caps{}
	var session string
	r.svc.ACPDiscover = func(_ context.Context, _ *sql.DB, _ *jsonx.Object) (func() ([]byte, error), bool) {
		return func() ([]byte, error) {
			return []byte(session), nil
		}, true
	}
	t.Setenv("ALMA_NODE_ACP_FETCH", "")

	// Single provider group (e.g. only Magpie configured in dsh).
	session = `{"sessionId":"s1","configOptions":[
		{"id":"model","name":"Model","category":"model","type":"select","currentValue":"[\"magpie\",\"claude-opus-4-6\"]","options":[
			{"group":"magpie","name":"Magpie","options":[
				{"value":"[\"magpie\",\"claude-opus-4-6\"]","name":"claude-opus-4-6"},
				{"value":"[\"magpie\",\"Gemini 3.1 Pro (High)\"]","name":"Gemini 3.1 Pro (High)","description":"Reasoning"}
			]}
		]},
		{"id":"reasoning","name":"Reasoning effort","category":"thought_level","type":"select","currentValue":"high","options":[
			{"value":"low","name":"Low"},{"value":"high","name":"High"}
		]}
	]}`
	r.insert(t, map[string]any{"id": "dsh-single", "type": "acp", "apiKey": "", "acpCommand": "dsh"})
	code, o := r.fetchModels(t, "dsh-single")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["[\"magpie\",\"claude-opus-4-6\"]","[\"magpie\",\"Gemini 3.1 Pro (High)\"]"]` {
		t.Fatalf("single group fetch: %d %s", code, jsonx.MarshalString(o))
	}
	stored := r.stored(t, "dsh-single")
	if !strings.Contains(stored, `"name":"claude-opus-4-6"`) || !strings.Contains(stored, `"acpEffortLevels":["low","high"]`) {
		t.Fatalf("single group stored unexpected: %s", stored)
	}

	// Multiple provider groups (DeepSeek + Magpie): names disambiguated with group name.
	session = `{"sessionId":"s2","configOptions":[
		{"id":"model","name":"Model","category":"model","type":"select","currentValue":"[\"magpie\",\"deepseek-chat\"]","options":[
			{"group":"deepseek-official","name":"DeepSeek","options":[
				{"value":"[\"deepseek-official\",\"deepseek-chat\"]","name":"deepseek-chat"}
			]},
			{"group":"magpie","name":"Magpie","options":[
				{"value":"[\"magpie\",\"deepseek-chat\"]","name":"deepseek-chat"},
				{"value":"[\"magpie\",\"Magpie Auto\"]","name":"Magpie Auto"}
			]}
		]}
	]}`
	r.insert(t, map[string]any{"id": "dsh-multi", "type": "acp", "apiKey": "", "acpCommand": "dsh"})
	code, o = r.fetchModels(t, "dsh-multi")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["[\"deepseek-official\",\"deepseek-chat\"]","[\"magpie\",\"deepseek-chat\"]","[\"magpie\",\"Magpie Auto\"]"]` {
		t.Fatalf("multi group fetch: %d %s", code, jsonx.MarshalString(o))
	}
	stored = r.stored(t, "dsh-multi")
	for _, want := range []string{
		`"name":"deepseek-chat (DeepSeek)"`,
		`"name":"deepseek-chat (Magpie)"`,
		`"name":"Magpie Auto"`,
	} {
		if !strings.Contains(stored, want) {
			t.Errorf("multi group stored lacks %s: %s", want, stored)
		}
	}
	if strings.Contains(stored, `"Magpie Auto (Magpie)"`) {
		t.Errorf("should not duplicate group name already in model name: %s", stored)
	}
}

// Per-model probed capabilities (_almaModelCaps from DiscoverSession) populate
// acpEffortLevels, reasoningLevels and acpFastMode for non-default models like
// agy acp's gemini-4-hydrogen while keeping models without thought_level clean
// (Discord: tangcuyu).
func TestG442ACPFetchAppliesProbedPerModelCaps(t *testing.T) {
	r := newRig(t)
	r.svc.Caps = g442Caps{}
	t.Setenv("ALMA_NODE_ACP_FETCH", "")
	session := `{"sessionId":"s","configOptions":[
		{"id":"model","category":"model","type":"select","currentValue":"gemini-4-neon","options":[
			{"value":"gemini-4-neon","name":"Gemini 4 Neon"},
			{"value":"gemini-4-hydrogen","name":"Gemini 4 Hydrogen"},
			{"value":"gemini-4-carbon","name":"Gemini 4 Carbon"},
			{"value":"gemini-pro-orchestrator","name":"Orchestrator"},
			{"group":"claude","name":"Claude","options":[{"value":"claude-sonnet-5-5","name":"Claude Sonnet 5.5"}]}]},
		{"id":"thought_level","category":"thought_level","type":"select","currentValue":"high","options":[
			{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]}],
		"_almaModelCaps":{
			"gemini-4-neon":{"effortValues":["low","medium","high","xhigh"]},
			"gemini-4-hydrogen":{"effortValues":["low","medium","high","xhigh"],"fast":true},
			"gemini-4-carbon":{"effortValues":["low","medium","high"]},
			"gemini-pro-orchestrator":{}
		}}`
	r.svc.ACPDiscover = func(context.Context, *sql.DB, *jsonx.Object) (func() ([]byte, error), bool) {
		return func() ([]byte, error) { return []byte(session), nil }, true
	}
	// Pre-seed stale effort/fast on gemini-pro-orchestrator (probed empty -> cleared)
	// and learned effort on claude-sonnet-5-5 (not probed -> kept).
	r.insert(t, map[string]any{
		"id": "agy", "type": "acp", "apiKey": "", "acpCommand": "agy", "acpArgs": `["acp"]`,
		"availableModels": `[
			{"id":"gemini-pro-orchestrator","name":"Orchestrator","capabilities":{"reasoning":true,"reasoningLevels":["low"],"acpEffortLevels":["low"],"acpFastMode":true}},
			{"id":"claude-sonnet-5-5","name":"Claude Sonnet 5.5","capabilities":{"reasoning":true,"reasoningLevels":["high"],"acpEffortLevels":["high"]}}
		]`,
	})
	code, o := r.fetchModels(t, "agy")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["gemini-4-neon","gemini-4-hydrogen","gemini-4-carbon","gemini-pro-orchestrator","claude-sonnet-5-5"]` {
		t.Fatalf("fetch: %d %s", code, jsonx.MarshalString(o))
	}
	stored := r.stored(t, "agy")
	for _, want := range []string{
		`"id":"gemini-4-hydrogen","name":"Gemini 4 Hydrogen","capabilities":{"cat":"gemini-4-hydrogen|","streaming":true,"functionCalling":true,"reasoning":true,"reasoningLevels":["low","medium","high","xhigh"],"acpEffortLevels":["low","medium","high","xhigh"],"acpFastMode":true}`,
		`"id":"gemini-4-carbon","name":"Gemini 4 Carbon","capabilities":{"cat":"gemini-4-carbon|","streaming":true,"functionCalling":true,"reasoning":true,"reasoningLevels":["low","medium","high"],"acpEffortLevels":["low","medium","high"]}`,
		`"id":"gemini-pro-orchestrator","name":"Orchestrator","capabilities":{"cat":"gemini-pro-orchestrator|","streaming":true,"functionCalling":true}`,
		`"id":"claude-sonnet-5-5","name":"Claude Sonnet 5.5","capabilities":{"cat":"claude-sonnet-5-5|","streaming":true,"functionCalling":true,"reasoning":true,"reasoningLevels":["high"],"acpEffortLevels":["high"]}`,
	} {
		if !strings.Contains(stored, want) {
			t.Errorf("stored lacks %s\ngot: %s", want, stored)
		}
	}
}
