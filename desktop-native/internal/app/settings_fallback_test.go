package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func fallbackTestModels() []api.Model {
	return []api.Model{
		{ProviderID: "oa", ProviderName: "OpenAI", ProviderType: "openai", ID: "gpt-5.2", Name: "GPT-5.2"},
		{ProviderID: "oa", ProviderName: "OpenAI", ProviderType: "openai", ID: "gpt-5.2-mini", Name: "GPT-5.2 mini"},
		{ProviderID: "ds", ProviderName: "DeepSeek", ProviderType: "deepseek", ID: "deepseek-chat", Name: "DeepSeek Chat"},
		{ProviderID: "cc", ProviderName: "Claude Code", ProviderType: "acp", ID: "agent-only", Name: "Agent"},
		{ProviderID: "plugin:codex", ProviderName: "Codex", ProviderType: "plugin", ID: "plugin-only", Name: "Plugin"},
	}
}

func TestFallbackModelList(t *testing.T) {
	a := New()
	s := &a.sw
	s.local = map[string]any{"chat": map[string]any{"fallbackModels": []any{" oa:gpt-5.2 ", "", 3.0, "oa:gpt-5.2", "ds:deepseek-chat"}}}
	if got := fallbackModelList(s); !slices.Equal(got, []string{"oa:gpt-5.2", "ds:deepseek-chat"}) {
		t.Fatalf("list = %q", got)
	}
	var keys []string
	for _, m := range fallbackChoices(fallbackTestModels(), []string{"oa:gpt-5.2"}) {
		keys = append(keys, m.Key())
	}
	if !slices.Equal(keys, []string{"oa:gpt-5.2-mini", "ds:deepseek-chat", "cc:agent-only"}) {
		t.Fatalf("choices = %q: agents too, no plugin, nothing twice", keys)
	}
}

// Chat → Advanced → Backup models: add from the picker, move, remove.
func TestFallbackModelsRow(t *testing.T) {
	sAdvOpen = map[string]bool{"chat": true}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "chat", 2600)
	sh.a.models = fallbackTestModels()
	s := &sh.a.sw
	sh.frames(20)
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, sh.tt.Image())
			_ = os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644)
		}
	}
	want := func(step string, list ...string) {
		t.Helper()
		sh.frames(5)
		if got := fallbackModelList(s); !slices.Equal(got, list) {
			t.Fatalf("%s: list = %q, want %q", step, got, list)
		}
	}
	add := func(model string) {
		t.Helper()
		sh.click(t, "Add model")
		sh.frames(40)
		if _, ok := sh.tt.Find("plugin-only"); ok {
			t.Fatal("the picker offers a plugin's model")
		}
		shot("fallback-pick-" + model)
		sh.click(t, model)
		sh.frames(40)
	}
	if _, ok := sh.tt.Find("Move up"); ok {
		t.Fatal("an empty list has rows")
	}
	add("gpt-5.2")
	want("first", "oa:gpt-5.2")
	add("deepseek-chat")
	add("gpt-5.2-mini")
	want("three", "oa:gpt-5.2", "ds:deepseek-chat", "oa:gpt-5.2-mini")

	at := func(label string, i int) {
		t.Helper()
		rs := sh.tt.FindAll(label)
		if len(rs) <= i {
			t.Fatalf("%d × %q", len(rs), label)
		}
		sh.tt.ClickAt(rs[i].X+rs[i].W/2, rs[i].Y+rs[i].H/2)
		sh.frames(5)
	}
	at("Move up", 0) // the first stays first
	want("first up", "oa:gpt-5.2", "ds:deepseek-chat", "oa:gpt-5.2-mini")
	at("Move up", 2)
	want("last up", "oa:gpt-5.2", "oa:gpt-5.2-mini", "ds:deepseek-chat")
	at("Move down", 0)
	want("first down", "oa:gpt-5.2-mini", "oa:gpt-5.2", "ds:deepseek-chat")
	at("Remove", 1)
	want("removed", "oa:gpt-5.2-mini", "ds:deepseek-chat")

	// One that is switched off stays listed, and can still be removed.
	sh.a.models = sh.a.models[:1]
	sh.frames(5)
	if _, ok := sh.tt.Find("deepseek-chat"); !ok {
		t.Fatal("a model that is off left the list")
	}
	sh.a.models = fallbackTestModels()
	i18n.SetLanguage("zh")
	sh.frames(20)
	shot("fallback-zh")
}
