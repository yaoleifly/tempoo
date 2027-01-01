package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The hits of the query before stand for the next while it is asked, but
// only where they still hold.
func TestPalHitsStill(t *testing.T) {
	got := palHitsStill(map[string]string{"p1": "the schema migration ran", "p2": "a migrating bird"}, "migration")
	if len(got) != 1 || got["p1"] == "" {
		t.Fatalf("got %v", got)
	}
}

// A chat not named by the query says what was found, unless its row shows it.
func TestPalAgentWhy(t *testing.T) {
	cv := herdr.Conversation{Title: "Review the parser", Pane: herdr.Pane{TurnTitle: "Fix the lexer", Cwd: "/work/alma"}}
	for q, want := range map[string]string{"lexer": "Fix the lexer", "codex": "", "work": herdr.ShortCwd("/work/alma")} {
		if got := palAgentWhy(q, cv); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

// Without herdr the panel is Alma's alone: no agent groups, nothing asked.
func TestPalAgentsWithoutHerdr(t *testing.T) {
	a := &App{}
	a.pal.query = "review"
	for _, g := range a.paletteGroupsBuild(false) {
		if strings.Contains(g.heading, "Agent chats") {
			t.Fatalf("group %q without herdr", g.heading)
		}
	}
	a.palAskAgents(t.Context(), "review", 1)
	if a.pal.agentAsk.left != 0 {
		t.Fatalf("%d asks without herdr", a.pal.agentAsk.left)
	}
}
