package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A board card offers the agents installed where it runs (Discord: jym);
// unknown or none of them lists all four, and the one chosen stays.
func TestBdBoardKinds(t *testing.T) {
	kinds := func(installed []herdr.AgentKind, cur string) []string {
		var out []string
		for _, k := range bdBoardKinds(installed, cur) {
			out = append(out, string(k.Kind))
		}
		return out
	}
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}
	// Nil or unknown-only installed list falls back to all supported Herdr coding agents.
	all := kinds(nil, "")
	if len(all) < 4 {
		t.Fatalf("expected all coding agents, got %v", all)
	}
	eq(kinds([]herdr.AgentKind{"unknown-tool"}, ""), all...)
	eq(kinds([]herdr.AgentKind{"codex", "amp"}, ""), "codex", "amp")
	eq(kinds([]herdr.AgentKind{"codex"}, "claude"), "claude", "codex")
	eq(kinds([]herdr.AgentKind{"claude", "agy"}, ""), "claude", "agy")
}
