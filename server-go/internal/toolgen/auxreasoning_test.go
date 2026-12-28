package toolgen

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// X: @Xezn_w — gpt-6-luna as the tool model thought at its default effort,
// so the picks missed the 2 s head start on every send.
func TestAuxReasoningIDs(t *testing.T) {
	for _, id := range []string{"gpt-6-luna", "gpt-5.6-luna", "openai/gpt-6-luna", "gpt-5-mini", "o4-mini", "o3"} {
		if !isOpenAIReasoningModelID(id) {
			t.Error("want reasoning:", id)
		}
	}
	for _, id := range []string{"gpt-4o-mini", "gpt-5-chat-latest", "claude-haiku-4-5", "gemini-2.5-flash"} {
		if isOpenAIReasoningModelID(id) {
			t.Error("want non-reasoning:", id)
		}
	}
}

func optsJSON(t *testing.T, po provider.ProviderOptions) string {
	t.Helper()
	if po == nil {
		return "null"
	}
	b, err := json.Marshal(po)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAuxReasoningOptions(t *testing.T) {
	cases := []struct {
		typ, name, model string
		entry            *modelEntry
		want             string
	}{
		{"openai", "OpenAI", "gpt-6-luna", nil, `{"openai":{"reasoningEffort":"low","reasoningSummary":null,"forceReasoning":true,"systemMessageMode":"system"}}`},
		{"openai", "OpenAI", "gpt-5.5", nil, `{"openai":{"reasoningEffort":"low","reasoningSummary":null}}`},
		{"openai", "OpenAI", "gpt-5.1-codex-mini", &modelEntry{reasoning: true, levels: []string{"medium", "high"}}, `{"openai":{"reasoningEffort":"medium","reasoningSummary":null}}`},
		{"openai", "OpenAI", "gpt-4o-mini", nil, `null`},
		{"custom", "relay.example", "qwen3-max", &modelEntry{reasoning: true}, `{"openai":{"reasoningEffort":"none","reasoningSummary":null,"forceReasoning":true,"systemMessageMode":"system"},"relay":{"enable_thinking":false}}`},
		{"custom", "relay", "kimi-k3", &modelEntry{reasoning: true}, `{"openai":{"reasoningEffort":"low","reasoningSummary":null},"relay":{"reasoningEffort":"low"}}`},
		{"openai", "OpenAI", "deepseek-v4.1-flash", &modelEntry{reasoning: true}, `{"openai":{"reasoningEffort":"none","reasoningSummary":null,"forceReasoning":true,"systemMessageMode":"system"}}`},
		{"custom", "relay", "qwen3-max", nil, `null`},
		{"anthropic", "Anthropic", "claude-sonnet-4-5", &modelEntry{reasoning: true}, `null`},
		{"moonshot", "Moonshot", "kimi-k2-thinking", &modelEntry{reasoning: true}, `null`},
		{"google", "Google", "gemini-3-flash", &modelEntry{reasoning: true}, `{"google":{"thinkingConfig":{"thinkingLevel":"low","includeThoughts":false}}}`},
		{"google", "Google", "gemini-2.0-flash", &modelEntry{reasoning: true}, `null`},
		{"deepseek", "DeepSeek", "deepseek-reasoner", &modelEntry{reasoning: true}, `{"deepseek":{"thinking":{"type":"disabled"}}}`},
		{"deepseek", "DeepSeek", "deepseek-chat", nil, `null`},
		{"openrouter", "OpenRouter", "openai/o4-mini", nil, `{"openrouter":{"reasoning":{"effort":"low","exclude":true}}}`},
		{"openrouter", "OpenRouter", "anthropic/claude-sonnet-4.5", &modelEntry{reasoning: true}, `null`},
	}
	for _, c := range cases {
		if got := optsJSON(t, auxReasoningOptions(c.typ, c.name, c.model, c.entry, "")); got != c.want {
			t.Errorf("%s %s:\n got %s\nwant %s", c.typ, c.model, got, c.want)
		}
	}
}

func TestAddAuxReasoningKeepsCallerChoice(t *testing.T) {
	aux := provider.ProviderOptions{"openai": jsjson.Obj("reasoningEffort", "low", "forceReasoning", true)}
	own := provider.ProviderOptions{"openai": jsjson.Obj("reasoningEffort", "high")}
	if got := optsJSON(t, addAuxReasoning(own, aux)); got != `{"openai":{"reasoningEffort":"high"}}` {
		t.Error(got)
	}
	store := provider.ProviderOptions{"openai": jsjson.Obj("store", false)}
	if got := optsJSON(t, addAuxReasoning(store, aux)); got != `{"openai":{"reasoningEffort":"low","forceReasoning":true,"store":false}}` {
		t.Error(got)
	}
	if got := optsJSON(t, store); got != `{"openai":{"store":false}}` {
		t.Error("caller's options mutated:", got)
	}
}

// The wire: gpt-6-luna gets reasoning.effort low only when the call asks for
// the least reasoning; other calls are left as they were.
func TestMinReasoningOnTheWire(t *testing.T) {
	srv, got := upstream(t, func(string, string) (string, string, int) {
		return "application/json", `{"id":"r","created_at":1,"model":"m","output":[{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":"oa","annotations":[]}]}],"usage":{"input_tokens":4,"output_tokens":1}}`, 200
	})
	s, db := newService(t)
	add(t, db, "oa", "openai", "sk", srv.URL+"/v1", nil, "")
	ctx := context.Background()

	if _, _, err := s.Text(ctx, "oa", "gpt-6-luna", "S", "q", Usage{MinReasoning: true}); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatal(err)
	}
	if r, _ := json.Marshal(body["reasoning"]); string(r) != `{"effort":"low"}` {
		t.Errorf("reasoning = %s (body %s)", r, got.body)
	}
	if !strings.Contains(got.body, `"role":"system"`) {
		t.Errorf("system prompt role changed: %s", got.body)
	}

	if _, _, err := s.Text(ctx, "oa", "gpt-6-luna", "S", "q", Usage{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.body, `"reasoning"`) {
		t.Errorf("a plain call gained reasoning: %s", got.body)
	}
}

// settings.toolModel.thinking picks the effort (Discord: tangcuyu).
func TestToolModelThinkingSetting(t *testing.T) {
	srv, got := upstream(t, func(string, string) (string, string, int) {
		return "application/json", `{"id":"r","created_at":1,"model":"m","output":[{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":"oa","annotations":[]}]}],"usage":{"input_tokens":4,"output_tokens":1}}`, 200
	})
	s, db := newService(t)
	add(t, db, "oa", "openai", "sk", srv.URL+"/v1", nil, "")
	ctx := context.Background()
	for _, c := range []struct{ setting, want string }{
		{`{"toolModel":{"thinking":"high"}}`, `{"effort":"high"}`},
		{`{"toolModel":{"thinking":"medium"}}`, `{"effort":"medium"}`},
		{`{"toolModel":{"thinking":"bogus"}}`, `{"effort":"low"}`},
		{`{"toolModel":{"thinking":"model"}}`, `null`},
	} {
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, c.setting); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Text(ctx, "oa", "gpt-6-luna", "S", "q", Usage{MinReasoning: true}); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(got.body), &body); err != nil {
			t.Fatal(err)
		}
		if r, _ := json.Marshal(body["reasoning"]); string(r) != c.want {
			t.Errorf("%s: reasoning = %s", c.setting, r)
		}
	}
	for _, c := range []struct{ typ, model, thinking, want string }{
		{"deepseek", "deepseek-reasoner", "medium", `null`},
		{"google", "gemini-2.5-flash", "high", `null`},
		{"custom", "deepseek-v4.1-flash", "medium", `{"custom":{"reasoningEffort":"medium"},"openai":{"reasoningEffort":"medium","reasoningSummary":null}}`},
		{"deepseek", "deepseek-reasoner", "least", `{"deepseek":{"thinking":{"type":"disabled"}}}`},
	} {
		if got := optsJSON(t, auxReasoningOptions(c.typ, c.typ, c.model, &modelEntry{reasoning: true}, c.thinking)); got != c.want {
			t.Errorf("%s %s %s: %s", c.typ, c.model, c.thinking, got)
		}
	}
}

func TestStoredReasoningCapabilities(t *testing.T) {
	models, ok := parseAvailableModels(sql.NullString{Valid: true, String: `[{"id":"a","capabilities":{"reasoning":true,"reasoningLevels":["medium","high"]}},{"id":"b","capabilities":{"reasoning":true},"capabilityOverrides":{"reasoning":false}},{"id":"c"}]`})
	if !ok || len(models) != 3 {
		t.Fatal(models, ok)
	}
	if !models[0].reasoning || strings.Join(models[0].levels, ",") != "medium,high" {
		t.Error("a", models[0])
	}
	if models[1].reasoning {
		t.Error("b: the override wins")
	}
	if models[2].reasoning || models[2].levels != nil {
		t.Error("c", models[2])
	}
}
