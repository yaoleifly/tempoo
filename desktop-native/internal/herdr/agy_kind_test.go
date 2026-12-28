package herdr

import "testing"

// An Antigravity tab can be started from the new-tab menu, and it opens as
// a chat: the server names its conversation from the lock agy holds and
// reads agy's transcript.
func TestAgyOpensAsAChat(t *testing.T) {
	found := false
	for _, k := range AgentKinds {
		if k.Kind == "agy" {
			found = true
		}
	}
	if !found {
		t.Fatal("agy is missing from AgentKinds")
	}
	if !PaneOpensAsChat(Pane{Agent: "agy"}) {
		t.Error("a new agy pane doesn't open as a chat")
	}
	named := Pane{Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: "7b4b53b1-0bb4-4391-b86e-680cea68e587"}
	if !PaneHasChat(named) {
		t.Error("an agy pane with its conversation has no chat")
	}
	if !PaneCanRestart(named) {
		t.Error("an agy pane with its conversation offers no restart (X: @KasakiNeo)")
	}
	if PaneCanRestart(Pane{Agent: "agy"}) {
		t.Error("an agy with no conversation yet offers a restart that would lose it")
	}
	gone := Pane{Disconnected: &PaneDisconnected{Agent: "agy", SessionID: named.SessionID}}
	if !PaneCanRestart(gone) {
		t.Error("an agy that quit can't be opened again")
	}
	cp := ChatPane{Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: named.SessionID}
	if !cp.HasChat() || !cp.OpensAsChat() || !cp.CanRestart() {
		t.Errorf("ChatPane: HasChat=%v OpensAsChat=%v CanRestart=%v", cp.HasChat(), cp.OpensAsChat(), cp.CanRestart())
	}
	if got := PaneAgentName(Pane{Agent: "agy"}); got != "Antigravity" {
		t.Errorf("PaneAgentName = %q", got)
	}
}
