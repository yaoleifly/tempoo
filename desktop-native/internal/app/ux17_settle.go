package app

import (
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Settle, after T3Code's thread.settle: ⌘⇧S marks the open thread Done
// and opens the next thread that isn't, so a pile of finished threads is
// gone through one key at a time. The toast's Undo, or ⌘⇧S on a Done
// thread, puts it back where it was.

// ux17Settle is ⌘⇧S on the open thread.
func (a *App) ux17Settle() {
	id := a.current
	t := a.threadByID(id)
	if t == nil {
		return
	}
	from := sbThreadMeta(t).GtdStatus
	if from == "done" {
		back := a.ux17SettledFrom[id]
		if back == "" || back == "done" {
			back = "inbox"
		}
		delete(a.ux17SettledFrom, id)
		a.sbSetStatus([]string{id}, back)
		a.showToast(i18n.T("chat.unsettled", "Moved back to {{status}}", "status", ux17StatusName(back)))
		return
	}
	if a.ux17SettledFrom == nil {
		a.ux17SettledFrom = map[string]string{}
	}
	a.ux17SettledFrom[id] = from
	// Mark Done first so any Lead child threads cascaded to Done are skipped
	// when choosing the next open conversation (X: @CaptainXTop).
	a.sbSetStatus([]string{id}, "done")
	next := a.ux17NextOpen(id)
	if next != "" {
		a.navigate(next)
	}
	undoFn := func() {
		if tt := a.threadByID(id); tt == nil || sbThreadMeta(tt).GtdStatus != "done" {
			return
		}
		delete(a.ux17SettledFrom, id)
		a.sbSetStatus([]string{id}, from)
		a.navigate(id)
	}
	a.sbPushUndo(false, i18n.T("sidebar.undo.done", "Done"), undoFn)
	it := a.pushToast(toastSuccess, i18n.T("chat.settled", "Marked as Done"), "")
	it.action = i18n.T("common.undo", "Undo")
	it.onAction = undoFn
}

// ux17NextOpen is the thread after id, in the list's order and around,
// that is neither Done nor Archived; "" when there is none.
func (a *App) ux17NextOpen(id string) string {
	ts := a.threads
	i := -1
	for j := range ts {
		if ts[j].ID == id {
			i = j
			break
		}
	}
	for k := 1; k < len(ts); k++ {
		t := &ts[(i+k+len(ts))%len(ts)]
		if t.ID == id || a.goneThreads[t.ID] || ux28Snoozed(t, time.Now()) {
			continue
		}
		if s := sbThreadMeta(t).GtdStatus; s != "done" && s != "archived" {
			return t.ID
		}
	}
	return ""
}

func ux17StatusName(id string) string {
	for _, st := range sbGtdStatuses {
		if st.id == id {
			return i18n.T(st.key, st.en)
		}
	}
	return id
}
