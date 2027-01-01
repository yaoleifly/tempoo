package app

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ux6RecentMax is how many threads an empty palette offers.
const ux6RecentMax = 5

// ux6RecentThreads is T3Code's empty command palette: the threads opened
// most recently (newest first, from the back stack), then the sidebar's
// newest, never the open one — ⌘K, ↵ goes back to where you just were.
func (a *App) ux6RecentThreads() []palThreadResult {
	seen := map[string]bool{a.current: true, "": true}
	var out []palThreadResult
	add := func(id string) {
		if len(out) >= ux6RecentMax || seen[id] || strings.HasPrefix(id, "/") {
			return
		}
		seen[id] = true
		if t := a.threadByID(id); t != nil {
			out = append(out, palThreadResult{id: id, title: a.threadName(t)})
		}
	}
	for i := len(a.navBack) - 1; i >= 0; i-- {
		add(a.navBack[i])
	}
	for i := range a.threads {
		add(a.threads[i].ID)
	}
	return out
}

// ux6RecentRows are those threads as palette rows.
func (a *App) ux6RecentRows() []palRow {
	a.pal.recentThreads = a.ux6RecentThreads()
	rows := make([]palRow, 0, len(a.pal.recentThreads))
	for i := range a.pal.recentThreads {
		r := &a.pal.recentThreads[i]
		rows = append(rows, palRow{value: "thread:" + r.id, kind: palThread, thread: r})
	}
	return rows
}

func ux6RecentHeading() string {
	return i18n.T("commandPalette.group.recentThreads", "Recent threads")
}
