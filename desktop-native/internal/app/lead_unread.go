package app

import (
	"strings"
	"unsafe"
)

// Lead child unread policy (Discord: jujuxia): completed Lead child sessions
// stay nested under their Lead parent and remain expandable/viewable, but by
// default they do not enter unread lists, unread dots, or reply notifications
// so the Lead main summary stays easy to find. Users can opt back in via
// Settings → Appearance → Sidebar → "Show lead child chats in Unread"
// (ui.showLeadChildrenInUnread). Tool approvals and user questions always
// surface separately under Needs you and desktop/mobile alerts.

const leadUnreadPath = "ui.showLeadChildrenInUnread"

// showLeadChildrenInUnread reports whether settings.ui.showLeadChildrenInUnread
// is explicitly turned on (default false).
func (a *App) showLeadChildrenInUnread() bool {
	return truthy(a.settingAt(leadUnreadPath))
}

// isLeadChildThread reports whether thread id is an Alma child belonging to a
// Lead session, using persisted metadata.leadParentId and live leadHub links.
func (a *App) isLeadChildThread(id string) bool {
	return id != "" && a.threadSets().kids[id]
}

// leadThreadSets is what the unread marks ask of each thread: whether it is
// in the list and whether it is a Lead's child. Every frame asks it of every
// unread thread, and looking each up in the whole list took longer than the
// rest of the sidebar with hundreds of them unread.
type leadThreadSets struct {
	built  bool
	key    sbForkKey
	listed map[string]bool // the threads in a.threads
	kids   map[string]bool // the Leads' children
	// parents is every Alma Lead a thread is under, without forks: the one it
	// was saved with and the one leading it now can differ, and archiving
	// either takes the thread along.
	parents map[string][]string
}

// threadSets is the sets as of now, made anew after the list or the Leads'
// links change (the sidebar's own nesting keeps the same key: sbNestParents).
func (a *App) threadSets() *leadThreadSets {
	h := a.leadHub()
	s := &h.nest.sets
	k := sbForkKey{n: len(a.threads), ver: a.sb.ver, leadVer: h.allVer}
	if len(a.threads) > 0 {
		k.ptr = unsafe.Pointer(&a.threads[0])
	}
	if s.built && s.key == k {
		return s
	}
	if !s.built {
		s.listed, s.kids = map[string]bool{}, map[string]bool{}
		s.parents = map[string][]string{}
	}
	s.built, s.key = true, k
	clear(s.listed)
	clear(s.kids)
	clear(s.parents)
	for i := range a.threads {
		t := &a.threads[i]
		if !ux38Archived(t) {
			s.listed[t.ID] = true
		}
		if parent := sbLeadParentOf(t); parent != "" {
			s.parents[t.ID] = append(s.parents[t.ID], parent)
			s.kids[t.ID] = true
		}
	}
	for id, lead := range a.leadNestParents(h) {
		if lead != "" {
			s.parents[id] = append(s.parents[id], lead)
			s.kids[id] = true
		}
	}
	// Also cover Alma children spawned by non-Alma (e.g. Herdr) leads.
	add := func(ref string) {
		if id, ok := strings.CutPrefix(ref, "alma:"); ok {
			s.kids[id] = true
		}
	}
	for ref, l := range h.all {
		if !strings.HasPrefix(ref, "alma:") {
			for _, cr := range l.Children {
				add(cr)
			}
		}
	}
	// And the ones a lead has put away, handed over or whose lead is no longer
	// at work: all doesn't name those, and each of their replies came up as a
	// new one (Discord: jym).
	for _, id := range h.childThreads {
		s.kids[id] = true
	}
	for ref, r := range h.refs {
		if strings.HasPrefix(ref, "alma:") || r.links == nil {
			continue
		}
		for _, ch := range r.links.Children {
			if !ch.Archived {
				add(ch.Ref)
			}
		}
	}
	return s
}

// suppressLeadChildUnread reports whether id's unread state should be hidden:
// true only for Lead child threads when showLeadChildrenInUnread is off and the
// user did not manually mark it unread. A failed run counts as finished here:
// its lead is told and takes it from there.
func (a *App) suppressLeadChildUnread(id string) bool {
	if id == "" || a.showLeadChildrenInUnread() {
		return false
	}
	if st := w8States[a]; st != nil && st.manualUnread[id] {
		return false
	}
	return a.isLeadChildThread(id)
}

// threadUnread reports whether id should appear as unread in lists, dots, and
// badges.
func (a *App) threadUnread(id string) bool {
	return a.unread[id] && !a.suppressLeadChildUnread(id)
}

// hasAnyUnread reports whether any visible thread currently has an unread
// mark. One kept for a thread the list doesn't have (a room lane's, from
// before the server hid them) is nothing to read, as in hdsAlmaUnread.
func (a *App) hasAnyUnread() bool {
	for id, on := range a.unread {
		if on && (!a.threadsReady || a.threadSets().listed[id]) && !a.suppressLeadChildUnread(id) {
			return true
		}
	}
	return false
}

// pruneLeadChildUnread removes suppressed Lead child IDs from a.unread (which
// w8Unread then persists to alma.unreadThreadIds, cleaning up stale entries
// from earlier versions as well as live changes when the setting is off).
func (a *App) pruneLeadChildUnread() {
	if a.showLeadChildrenInUnread() || len(a.unread) == 0 {
		return
	}
	for id, on := range a.unread {
		if on && a.suppressLeadChildUnread(id) {
			delete(a.unread, id)
		}
	}
}
