package app

// The side panel's terminal tabs from the keyboard, as in Ghostty, iTerm2
// and Windows Terminal (X: @OipsAnthony): while a terminal is being typed
// in, ⌘T opens another, ⌘W closes it and ⌘⇧[ ⌘⇧] go to the one before or
// after. Off macOS Ctrl+T and Ctrl+W are the shell's own (transpose, delete
// the word), so the first two take Shift there.

import "github.com/egoist/mygo/ui"

// artTermNewKey is the new tab's chord, as a binding is stored.
func artTermNewKey() string {
	if hdtCtrlCopies {
		return "Ctrl+Shift+T"
	}
	return "Cmd+T"
}

// artTermTabKeys takes the tab keys pressed in the terminal grid g. The
// grid is the innermost element asking for them, so ⌘⇧[ and ⌘⇧] change
// terminals here and chats everywhere else (ux15Shortcuts); with a single
// terminal they are left to the chats.
func (a *App) artTermTabKeys(g ui.Element, s *artState) {
	mods := ui.Cmd
	if hdtCtrlCopies {
		mods |= ui.Shift
	}
	if g.Shortcut(mods, ui.KeyT) {
		a.artTermCreate(s)
	}
	// On macOS the menu bar's Close Window has ⌘W (menusCloseInWindow).
	if hdtCtrlCopies && g.Shortcut(mods, ui.KeyW) {
		a.artTermAskClose(s, s.term.active)
	}
	if len(s.term.sessions) > 1 {
		if g.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft) {
			s.term.step(-1)
		}
		if g.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight) {
			s.term.step(1)
		}
	}
}

// step makes the terminal by places after the active one the active one,
// round the ends, and gives it the keyboard.
func (st *artTermState) step(by int) {
	n := len(st.sessions)
	for i, ss := range st.sessions {
		if ss.id == st.active {
			st.active = st.sessions[((i+by)%n+n)%n].id
			st.focusReq = true
			return
		}
	}
}

// artTermCloseFocused closes the terminal being typed in, asking first
// when it is running something, as its tab's × does. It reports whether
// there was one.
func (a *App) artTermCloseFocused() bool {
	s := a.artS()
	if !s.open || s.tab != artTabTerminal || !s.term.gridFocused || s.term.find(s.term.active) == nil {
		return false
	}
	a.artTermAskClose(s, s.term.active)
	return true
}
