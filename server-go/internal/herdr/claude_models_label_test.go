package herdr

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Claude's aliases are labelled with the models a gateway points them at
// (Discord: jym), as claudeModels in agent-models.ts does.
func TestClaudeModelsLabelAliases(t *testing.T) {
	home := t.TempDir()
	none := ""
	roots := AgentConfigRoots{Env: map[string]string{}, Home: home, Managed: &none}
	if got := ClaudeModels(roots, nil); len(got) != len(claudeModels) || got[0].Label != "Opus" {
		t.Fatalf("nothing configured = %+v", got)
	}
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{
		"ANTHROPIC_BASE_URL":"http://127.0.0.1:38517",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":"magpie/auto/gpt-6.3-astra",
		"ANTHROPIC_DEFAULT_OPUS_MODEL_NAME":"GPT-6.3 Astra",
		"ANTHROPIC_DEFAULT_SONNET_MODEL":"deepseek-v4.1",
		"ANTHROPIC_SMALL_FAST_MODEL":"kimi-k3"}}`), 0o644)
	got := ClaudeModels(roots, nil)
	label := map[string]string{}
	for _, m := range got {
		label[m.ID] = m.Label
	}
	for id, want := range map[string]string{
		"opus": "Opus · GPT-6.3 Astra", "opus[1m]": "Opus (1M context) · GPT-6.3 Astra",
		"sonnet": "Sonnet · deepseek-v4.1", "haiku": "Haiku",
	} {
		if label[id] != want {
			t.Fatalf("%s = %q, want %q (%+v)", id, label[id], want, got)
		}
	}
	if last := got[len(got)-1]; last.ID != "kimi-k3" || last.Label != "" {
		t.Fatalf("configured model = %+v", last)
	}
	if claudeModels[0].Label != "Opus" {
		t.Fatal("the shared alias list was changed in place")
	}
}

// The rows of a `modelPicker` setting (Discord: runtu) are listed as
// Claude Code's own /model lists them.
func TestClaudeModelsPicker(t *testing.T) {
	type row struct{ id, label, desc string }
	builtIn := make([]row, 0, len(claudeModels))
	for _, m := range claudeModels {
		builtIn = append(builtIn, row{m.ID, m.Label, m.Description})
	}
	with := func(rows ...row) []row { return append(slices.Clone(builtIn), rows...) }
	for _, c := range []struct {
		name, user, project, managed string
		want                         []row
	}{
		{
			name: "after the built-in rows, the model alone is enough",
			user: `{"modelPicker":{"options":[
				{"model":"glm-5.2","label":"GLM 5.2","description":"Everyday work"},
				{"model":" qwen-4 "},{"label":"no model"},"text",{"model":""}]}}`,
			want: with(row{"glm-5.2", "GLM 5.2", "Everyday work"}, row{"qwen-4", "", ""}),
		},
		{
			name: "a model already listed is listed once",
			user: `{"modelPicker":{"options":[{"model":"OPUS","label":"Mine"},{"model":"glm-5.2"},{"model":"GLM-5.2","label":"Again"}]}}`,
			want: with(row{"glm-5.2", "", ""}),
		},
		{
			name: "before the other models set up, which keep one row each",
			user: `{"model":"kimi-k3","availableModels":["glm-5.2","kimi-k3"],"modelPicker":{"options":[{"model":"glm-5.2","label":"GLM 5.2"}]}}`,
			want: with(row{"glm-5.2", "GLM 5.2", ""}, row{"kimi-k3", "", ""}),
		},
		{
			name: "alone when they replace the built-in rows",
			user: `{"model":"kimi-k3","modelPicker":{"replaceBuiltInOptions":true,"options":[{"model":"glm-5.2","label":"GLM 5.2"},{"model":"sonnet"}]}}`,
			want: []row{{"glm-5.2", "GLM 5.2", ""}, {"sonnet", "", ""}},
		},
		{
			name: "nothing left to replace them with",
			user: `{"modelPicker":{"replaceBuiltInOptions":true,"options":[{"label":"no model"}]}}`,
			want: with(),
		},
		{
			name:    "the managed setting stands in for the user's, whole",
			user:    `{"modelPicker":{"replaceBuiltInOptions":true,"options":[{"model":"glm-5.2"}]}}`,
			managed: `{"modelPicker":{"options":[{"model":"qwen-4"}]}}`,
			want:    with(row{"qwen-4", "", ""}),
		},
		{
			name:    "a project can't set it",
			project: `{"modelPicker":{"replaceBuiltInOptions":true,"options":[{"model":"glm-5.2"}]}}`,
			want:    with(),
		},
		{name: "not an object", user: `{"modelPicker":["glm-5.2"]}`, want: with()},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			managed := filepath.Join(t.TempDir(), "managed-settings.json")
			for path, text := range map[string]string{
				filepath.Join(home, ".claude", "settings.json"): c.user,
				filepath.Join(cwd, ".claude", "settings.json"):  c.project,
				managed: c.managed,
			} {
				if text == "" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var got []row
			for _, m := range ClaudeModels(AgentConfigRoots{Env: map[string]string{}, Home: home, Managed: &managed, Cwd: cwd}, nil) {
				got = append(got, row{m.ID, m.Label, m.Description})
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	if len(claudeModels) != len(builtIn) || claudeModels[0].Label != "Opus" {
		t.Fatal("the shared alias list was changed in place")
	}
}
