package app

import (
	"sync"
)

// polState is the chat-view polish area's per-App state, kept in a side
// map (like pj_kit.go) so app.go needs no new field.
type polState struct {
	// Timeline multi-select (ConversationTimeline.tsx selectedIds).
	tlThread string
	tlSel    map[string]bool

	// Streaming sound effects (response.tsx char counter).
	synth polSynthState

	// Inline Strudel playback (strudel-block.tsx).
	strudel polStrudelState

	// Mermaid annotate in progress (per block key).
	merBusy map[string]bool
}

var (
	polStatesMu sync.Mutex
	polStates   = map[*App]*polState{}
)

func (a *App) pol() *polState {
	polStatesMu.Lock()
	defer polStatesMu.Unlock()
	st := polStates[a]
	if st == nil {
		st = &polState{tlSel: map[string]bool{}, merBusy: map[string]bool{}}
		polStates[a] = st
	}
	return st
}

// polSetting reads a dotted key ("chat.soundEffects.enabled") from the
// decoded settings tree.
func (a *App) polSetting(path ...string) any {
	var cur any = a.settingsTree
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}
