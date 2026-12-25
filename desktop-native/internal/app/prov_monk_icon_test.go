package app

import "testing"

func TestMonkIconAndGatewayMatch(t *testing.T) {
	if provMonkIcon == nil {
		t.Fatal("provMonkIcon is nil")
	}
	cases := []struct {
		id   string
		icon string
		base string
		want string
	}{
		{"monk", "", monkGatewayBaseURL, provMonkIconID},
		{"custom-1", "", "https://monk.party/v1", provMonkIconID},
		{"custom-2", "", "https://api.monk.party/v1", provMonkIconID},
		{"custom-3", "OpenAI", "https://monk.party/v1", "OpenAI"},
		{"custom-4", "", "https://notmonk.party/v1", ""},
	}
	for _, c := range cases {
		if got := provIconFor(c.id, c.icon, c.base); got != c.want {
			t.Errorf("provIconFor(%q, %q, %q) = %q, want %q", c.id, c.icon, c.base, got, c.want)
		}
	}
}

func TestMonkQuickSetupGuessAndPick(t *testing.T) {
	if got := frQsGuess("sk-monk-abc123def456"); got != "monk" {
		t.Fatalf("frQsGuess(sk-monk-...) = %q, want monk", got)
	}
	if got := frQsGuess("  sk-monk-xyz  "); got != "monk" {
		t.Fatalf("frQsGuess trimmed = %q, want monk", got)
	}
	if got := frQsGuess("sk-ant-api03-123"); got != "anthropic" {
		t.Fatalf("frQsGuess(sk-ant-...) = %q, want anthropic", got)
	}
	picked := frQsPickModels("monk", []string{"monk-free", "monk-opus", "monk-coding", "monk-fast", "monk"})
	if len(picked) == 0 || picked[0] != "monk" {
		t.Fatalf("frQsPickModels(monk) = %v, want monk first", picked)
	}
	if len(picked) < 2 || picked[1] != "monk-coding" {
		t.Fatalf("frQsPickModels(monk) = %v, want monk-coding second", picked)
	}
}
