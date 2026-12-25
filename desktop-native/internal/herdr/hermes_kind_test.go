package herdr

import "testing"

// Hermes can be started from the new-tab menu, and its pane is named as
// Hermes (X: @0x0000001b). Alma reads no transcript of it, so it opens as its
// terminal.
func TestHermesOpensAsItsTerminal(t *testing.T) {
	found := false
	for _, k := range AgentKinds {
		if k.Kind == "hermes" && k.Title == "Hermes" {
			found = true
		}
	}
	if !found {
		t.Fatal("hermes is missing from AgentKinds")
	}
	if PaneOpensAsChat(Pane{Agent: "hermes"}) {
		t.Error("a new Hermes pane opens as a chat Alma can't fill")
	}
	if got := PaneAgentName(Pane{Agent: "hermes"}); got != "Hermes" {
		t.Errorf("PaneAgentName = %q", got)
	}
}
