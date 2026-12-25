package app

import (
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The main window's title leads with the open thread's state and name, as
// T3Code's does (#34697): the Window menu, Mission Control, the taskbar and
// a screen reader moving between windows then say which chat it is and
// whether it waits on the user, where every window read "Alma".

// ux22WindowTitle is the title for the open thread, "Alma" for none.
func (a *App) ux22WindowTitle() string {
	t := a.threadByID(a.current)
	if a.current == "" || t == nil {
		return "Tempoo"
	}
	title := a.threadName(t)
	if !a.persThread(t.ID) {
		title += " — Tempoo"
	}
	switch {
	case a.ux22NeedsInput(a.current):
		return i18n.T("chat.windowTitleNeedsInput", "Needs input") + " · " + title
	case a.generating[a.current]:
		return i18n.T("chat.windowTitleWorking", "Working") + " · " + title
	}
	return title
}

// ux22NeedsInput reports whether the thread waits on an approval or an
// answer to the agent's question.
func (a *App) ux22NeedsInput(id string) bool {
	s := a.msgPending()
	for _, r := range s.approvals {
		if r.ThreadID == id {
			return true
		}
	}
	for _, q := range s.questions {
		if q.ThreadID == id && len(q.Questions) > 0 {
			return true
		}
	}
	return false
}

// ux22SyncTitle sets the window's title when it changed.
func (a *App) ux22SyncTitle() {
	if a.win == nil || a.rc.parent != nil {
		return
	}
	if s := a.ux22WindowTitle(); s != a.titleShown {
		a.titleShown = s
		a.win.SetTitle(s)
	}
}
