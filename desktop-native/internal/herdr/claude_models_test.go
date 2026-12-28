package herdr

import "testing"

func TestModelChoicesThirdPartyProvider(t *testing.T) {
	// Claude Code routed to DeepSeek (Discord: edc): the model in use is an
	// ID no alias names, so it is its own checked entry.
	s := ParseAgentSettings(map[string]any{"model": "group/deepseek", "effort": "high",
		"models": map[string]any{"aliases": map[string]any{"sonnet": "glm-4.6"}, "configured": []any{"kimi-k2", "glm-4.6"}}})
	got := s.ModelChoices()
	want := []ModelChoice{
		{"fable", "Fable", false}, {"opus", "Opus", false}, {"sonnet", "Sonnet → glm-4.6", false}, {"haiku", "Haiku", false},
		{"group/deepseek", "group/deepseek", true}, {"kimi-k2", "kimi-k2", false},
	}
	if len(got) != len(want) {
		t.Fatalf("choices = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("choice %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// OpenCode's transcript names the provider beside the model.
func TestParseAgentSettingsProvider(t *testing.T) {
	if s := ParseAgentSettings(map[string]any{"model": "fake-a", "modelProvider": "fake"}); s.Model != "fake-a" || s.ModelProvider != "fake" {
		t.Errorf("%+v", s)
	}
}

func TestModelChoicesClaudeFamily(t *testing.T) {
	s := &AgentSettings{Model: "claude-opus-5-5"}
	got := s.ModelChoices()
	if len(got) != 4 || !got[1].Checked || got[1].Name != "Opus 5.5" || got[1].Argument != "opus" {
		t.Fatalf("choices = %+v", got)
	}
}

func TestModelChoicesAliasTarget(t *testing.T) {
	s := &AgentSettings{Model: "GLM-4.6", Aliases: map[string]string{"sonnet": "glm-4.6"}}
	got := s.ModelChoices()
	if len(got) != 4 || !got[2].Checked {
		t.Fatalf("choices = %+v", got)
	}
}
