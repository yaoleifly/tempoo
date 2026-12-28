package app

// The workspace picker says where the unread chats are (Discord: Sloan,
// 选择工作区时看不出哪个工作区有未读): All projects, each workspace and
// each project carry the sidebar's sky dot while a chat filed under them
// is unread. Its foot has Mark All as Read, also in the palette, for the
// old marks nobody goes back to that make a new one hard to see (Discord:
// Been, 想要一个全部标记已读).

import "github.com/yetone/alma/desktop-native/internal/i18n"

// luCheckCheck is lucide check-check: the row reads as an action, not a
// checked item like the rows above it.
var luCheckCheck = lucide(`<path d="M18 6 7 17l-5-5"></path><path d="m22 10-7.5 7.5L13 16"></path>`)

func init() {
	palHooks["action:mark-all-read"] = func(a *App) { a.ux42MarkAllRead() }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:mark-all-read", labelKey: "sidebar.contextMenu.markAllRead", label: "Mark All as Read",
			keywords: []string{"unread", "read", "all", "clear", "dot"}, icon: luCheckCheck})
}

// ux42Unread is the projects (sbUncat for no project) holding an unread
// chat that still exists.
func (a *App) ux42Unread() map[string]bool {
	out := map[string]bool{}
	for id, on := range a.unread {
		if !on || !a.threadSets().listed[id] || a.suppressLeadChildUnread(id) {
			continue
		}
		if ws := a.threadProjectWS(id); ws != nil {
			out[ws.ID] = true
		} else {
			out[sbUncat] = true
		}
	}
	return out
}

// ux42SpaceUnread reports whether a project of sp holds an unread chat.
func ux42SpaceUnread(sp ux72Space, unread map[string]bool) bool {
	for _, id := range sp.Projects {
		if unread[id] {
			return true
		}
	}
	return false
}

// ux42MarkAllRead clears every unread mark.
func (a *App) ux42MarkAllRead() {
	ids := make([]string, 0, len(a.unread))
	for id := range a.unread {
		ids = append(ids, id)
	}
	a.ux36SetUnread(ids, false)
}

func ux42MarkAllLabel() string {
	return i18n.T("sidebar.contextMenu.markAllRead", "Mark All as Read")
}
