//go:build e2e

package app

// `alma herdr card --pane P`: the card of a chat that is mid-turn (send
// refuses it), so the user can still open it from the reply.

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestE2EZ6HerdrCardShown(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	st := &herdr.State{HerdrOnline: true, Live: true, Connected: true, Snapshot: herdr.Snapshot{Panes: []herdr.Pane{
		{ID: "w2-p7", Agent: "claude", TurnTitle: "Fixing the login timeout", AgentStatus: "working"},
	}}}
	z6CardState = func() *herdr.State { return st }
	defer func() { z6CardState = nil }()
	n3aInject(t, h.base, h.main, "user", n3aText("Where is the login fix running?"))
	out := `✅ Herdr chat: w2-p7 [claude] in "alma" — Fix login timeout` + "\nStatus: working — Editing auth.ts\nFolder: ~/workspace/projects/alma\nAlma shows this as a card that opens the chat. Nothing was sent to it.\n" +
		`✅ Herdr chat: w2-p7 [claude] in "alma" — Fix login timeout`
	n3aInject(t, h.base, h.main, "assistant", []any{
		map[string]any{"type": "tool-Bash", "toolCallId": "c1", "state": "output-available",
			"input": map[string]any{"command": "alma herdr card --pane w2-p7"}, "output": out},
		map[string]any{"type": "text", "text": "It's still working, in this chat."},
	})
	mt := h.mt
	n3aOpen(h, "It's still working, in this chat.")
	h.until("shown card", 5*time.Second, func() bool {
		return mt.HasText("Fixing the login timeout") && mt.HasText("Working") && mt.HasText("alma")
	})
	if n := len(d6Uniq(mt, "Fixing the login timeout")); n != 1 {
		t.Errorf("%d cards for one chat; texts %q", n, mt.Texts())
	}
	mt.Move(1200, 300)
	h.shotBoth(mt, "z6-herdr-card-shown", nil)

	// Tapping it opens that chat, busy or not.
	if err := mt.Click("Fixing the login timeout"); err != nil {
		t.Fatal(err)
	}
	want := herdr.PaneRoute(herdr.LocalHostID, "w2-p7")
	h.until("the chat opens", 5*time.Second, func() bool { return h.a.cvRoute() == want })
}
