package herdr

import (
	"slices"
	"testing"
)

// CodeBuddy Code is in the new-tab menu, and its pane opens as a chat, read
// from its own session file (X: @0xKafki); it can be started again on the
// session it has, and its permission mode can be switched.
func TestCodeBuddyPaneOpensAsChat(t *testing.T) {
	if !slices.ContainsFunc(AgentKinds, func(k AgentKindInfo) bool { return k.Kind == "codebuddy" && k.Title == "CodeBuddy Code" }) {
		t.Fatal("codebuddy is missing from AgentKinds")
	}
	p := Pane{Agent: "codebuddy", SessionAgent: "codebuddy", SessionKind: "id", SessionID: "01a19751-b6a2-7172-b233-ebb9aaac02ba"}
	cp := ChatPane{Agent: "codebuddy", SessionAgent: "codebuddy", SessionKind: "id"}
	if !PaneHasChat(p) || !cp.HasChat() {
		t.Error("a CodeBuddy pane with its session shows no chat")
	}
	if !PaneOpensAsChat(Pane{Agent: "codebuddy"}) || !(ChatPane{Agent: "codebuddy"}).OpensAsChat() {
		t.Error("a new CodeBuddy pane opens as its terminal")
	}
	if !PaneCanRestart(p) {
		t.Error("CodeBuddy doesn't offer Restart")
	}
	if !SupportsPermissionMode("codebuddy") {
		t.Error("CodeBuddy offers no permission mode")
	}
	if got := PaneAgentName(Pane{Agent: "codebuddy"}); got != "CodeBuddy" {
		t.Errorf("PaneAgentName = %q", got)
	}
	if got := (ChatPane{Agent: "codebuddy"}).AgentName(); got != "CodeBuddy" {
		t.Errorf("AgentName = %q", got)
	}
	// The server can't put one to sleep, archive it or branch it yet.
	if BranchableAgent("codebuddy") {
		t.Error("CodeBuddy offers a branch")
	}
}
