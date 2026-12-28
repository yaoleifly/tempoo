package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The models Magpie says it embeds with are the ones to pick; OpenAI's own
// names, offered when a provider lists none, are not ones it runs
// (X: @OoopsHh).
func TestMemEmbedOffersWhatMagpieEmbedsWith(t *testing.T) {
	yes := true
	embedder := api.MemoryProviderModel{ID: "voyage/voyage-4", Name: "Voyage 4 · Voyage"}
	embedder.Capabilities.Embedding = &yes
	chat := api.MemoryProviderModel{ID: "codex/gpt-6.2-sol", Name: "GPT-6.2 Sol"}
	picks := func(pr api.MemoryProvider, models ...api.MemoryProviderModel) []string {
		pr.Enabled = true
		e := &memEmbed{providers: []api.MemoryProvider{pr}, provModels: map[string][]api.MemoryProviderModel{pr.ID: models}}
		var out []string
		for _, o := range e.options() {
			out = append(out, o.value)
		}
		return out
	}
	atMagpie := api.MemoryProvider{ID: "oa", Type: "openai", APIKey: "k", BaseURL: "http://127.0.0.1:3425/v1"}
	if got := picks(atMagpie, chat, embedder); len(got) != 1 || got[0] != "oa:voyage/voyage-4" {
		t.Errorf("Magpie's own: %v", got)
	}
	if got := picks(atMagpie, chat); len(got) != 0 {
		t.Errorf("names Magpie does not run: %v", got)
	}
	if got := picks(api.MemoryProvider{ID: "x", Type: "openai", APIKey: "sk-magpie-1", BaseURL: "https://m.example.com/v1"}, chat); len(got) != 0 {
		t.Errorf("another computer's Magpie: %v", got)
	}
	if got := picks(api.MemoryProvider{ID: "o", Type: "openai", APIKey: "k"}, chat); len(got) != len(memOpenAIEmbeds) {
		t.Errorf("OpenAI itself: %v", got)
	}
}
