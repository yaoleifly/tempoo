package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The first quick reply suggestion is the empty composer's placeholder,
// and Tab puts it in the field (Discord: JoeyBase).
func TestSuggestionGhostTabFillsComposer(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m"
	id := a.current
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	reply := mustMsg("m2", "assistant", "Done. Want me to run the tests?", 1)
	reply.Metadata.Extra = map[string]json.RawMessage{"suggestions": json.RawMessage(`["Run the **tests**","Push it"]`)}
	a.handleEvent(ev("message_added", reply))
	tt := ui.NewTester(a.View, 1100, 760)
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	if g := a.sgGhost(id, ""); g != "Run the tests" {
		t.Fatalf("ghost = %q, want the first suggestion without its marks", g)
	}
	if ph := a.sgPlaceholder("x", id); !strings.HasPrefix(ph, "Run the tests") {
		t.Fatalf("placeholder = %q", ph)
	}
	if g := a.sgGhost(id, "typed"); g != "" {
		t.Fatalf("typed text has no ghost, got %q", g)
	}
	// The box's is no chip as well, before a letter is typed and after;
	// with a file attached the box offers nothing and the chip is back.
	chips := func(when string, first bool) {
		t.Helper()
		for i := 0; i < 3; i++ {
			tt.Frame()
		}
		if got := tt.HasText("Run the tests"); got != first || !tt.HasText("Push it") {
			t.Fatalf("%s: first chip %v, want %v, in %q", when, got, first, tt.Texts())
		}
	}
	chips("empty box", false)
	a.draft[id] = "x"
	chips("typed", false)
	a.draft[id] = ""
	a.cmp.atts = map[string][]*cmpAtt{id: {{}}}
	chips("a file attached", true)
	a.cmp.atts = nil
	chips("empty again", false)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := a.draft[id]; got != "Run the tests" {
		t.Fatalf("Tab left the draft %q", got)
	}
	// Words in the field now: Tab is the field's again.
	if a.sgGhost(id, a.draft[id]) != "" {
		t.Fatal("a filled field offers no ghost")
	}

	// Suggestions switched off: no ghost.
	a.draft[id] = ""
	a.settingsTree = map[string]any{"chat": map[string]any{"autoSuggestions": map[string]any{"enabled": false}}}
	if g := a.sgGhost(id, ""); g != "" {
		t.Fatalf("suggestions off still offered %q", g)
	}
}
