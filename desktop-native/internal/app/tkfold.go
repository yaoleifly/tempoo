package app

// Subagent (Task) cards and folding (Discord: kokoro):
//   - Settings → Chat → Tool calls reaches them too: Folded keeps a
//     card folded to its header, which still names the task and shows its
//     state and time; Auto and Expanded keep it open while it runs or has
//     something to read, as before;
//   - the turn's Collapse all / Expand all folds or opens them with the
//     rest of the turn, and a turn folded with Collapse all keeps the cards
//     that start after it folded too, until Expand all.
// A click on a card's header still wins over both.

import "github.com/yetone/alma/desktop-native/internal/api"

// tkTaskDefaultOpen is whether a Task card of m opens before anyone
// toggled it: auto is the card's own rule (running, or has content).
func (a *App) tkTaskDefaultOpen(m *api.Message, auto bool) bool {
	if m != nil && a.msgTools().foldedMsg[m.ID] {
		return false
	}
	if a.ux25ToolExpandMode() == "never" {
		return false
	}
	return auto
}

// tkFoldKeys are the keys of m's Task and TaskOutput cards.
func tkFoldKeys(m *api.Message) []string {
	var keys []string
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if !pt.IsTool() || pt.ToolCallID == "" {
			continue
		}
		switch msgToolName(pt) {
		case "Task":
			keys = append(keys, "task:"+pt.ToolCallID)
		case "TaskOutput":
			keys = append(keys, "taskout:"+pt.ToolCallID)
		}
	}
	return keys
}

// tkFoldAnyOpen is whether any of the cards showed open last frame.
func (a *App) tkFoldAnyOpen(keys []string) bool {
	s := a.msgTools()
	for _, k := range keys {
		if s.taskShown[k] {
			return true
		}
	}
	return false
}

// tkFoldSet opens or folds the cards of message msg at once, and keeps
// the ones still to come folded while the turn is folded.
func (a *App) tkFoldSet(msg string, keys []string, open bool) {
	s := a.msgTools()
	if open {
		delete(s.foldedMsg, msg)
	} else {
		s.foldedMsg[msg] = true
	}
	if a.tk.tsSnap == nil {
		a.tk.tsSnap = map[string]bool{}
	}
	for _, k := range keys {
		s.taskSet[k], s.open[k] = true, open
		s.taskShown[k] = open
		a.tk.tsSnap[k] = true // a dozen cards don't glide at once
	}
}
