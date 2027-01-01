//go:build e2e

package app

// The chat's herdr cards with herdr live (HerdrChatCards.tsx): the
// pane's turn title and how it stands, and a pane gone from a live
// snapshot faded and "Closed", with nothing to open.

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestE2EZ6HerdrCardsLive(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	st := &herdr.State{HerdrOnline: true, Live: true, Connected: true, Snapshot: herdr.Snapshot{Panes: []herdr.Pane{
		{ID: "w1-p2", Agent: "claude", TurnTitle: "Fixing the login redirect", AgentStatus: "working"},
		{ID: "w9-p1", Agent: "codex", AgentStatus: "idle"},
	}}}
	z6CardState = func() *herdr.State { return st }
	defer func() { z6CardState = nil }()
	n3aInject(t, h.base, h.main, "user", n3aText("Fix the login bug and update the docs"))
	tool := func(id, cmd, out string) map[string]any {
		return map[string]any{"type": "tool-Bash", "toolCallId": id, "state": "output-available",
			"input": map[string]any{"command": cmd}, "output": out}
	}
	n3aInject(t, h.base, h.main, "assistant", []any{
		map[string]any{"type": "text", "text": "Handing these to coding agents."},
		tool("c1", "alma herdr new --agent claude", `Herdr chat started: w1-p2 [claude] in "alma"`+"\nPrompt sent."),
		tool("c2", "alma herdr send w3-p1", `Herdr chat continued: w3-p1 [codex] in "docs site"`),
		map[string]any{"type": "text", "text": "Both are on it."},
	})
	mt := h.mt
	n3aOpen(h, "Both are on it.")
	h.until("live cards", 5*time.Second, func() bool {
		return mt.HasText("Fixing the login redirect") && mt.HasText("Working") && mt.HasText("Closed") && mt.HasText("docs site")
	})
	if !mt.HasText("Codex") || mt.HasText("Codex is on it") || mt.HasText("Open Codex in herdr") {
		t.Errorf("a gone pane's row is its agent's name, with nothing to open; texts %q", mt.Texts())
	}
	mt.Move(1200, 300)
	h.shotBoth(mt, "z6-herdr-cards-live", nil)
	// Blocked, then done: the dot follows.
	for _, s := range []herdr.AgentStatus{"blocked", "done"} {
		next := *st
		next.Snapshot.Panes = append([]herdr.Pane{}, st.Snapshot.Panes...)
		next.Snapshot.Panes[0].AgentStatus = s
		st = &next
		want := map[herdr.AgentStatus]string{"blocked": "Needs input", "done": "Done"}[s]
		h.until(string(s), 5*time.Second, func() bool { mt.Frame(); return mt.HasText(want) })
	}
	h.shotBoth(mt, "z6-herdr-cards-done", nil)
}
