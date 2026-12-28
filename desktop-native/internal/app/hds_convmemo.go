package app

import (
	"maps"
	"slices"
	"unsafe"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsConvMemo keeps herdr.Conversations for the snapshots and activity it
// was read from. The agents list reads it every build, and while an agent
// works the window builds up to 30 times a second (its shimmer and clock)
// with the snapshot unchanged: titles, leads and the workspace order were
// worked out again for every tab each time. A snapshot is the store's at a
// Seq, and an activity's maps are replaced, never written, when it changes
// (herdr/activity.go), so the same store, Seq and maps are the same list.
type hdsConvMemo struct {
	ent  [4]hdsConvEnt
	next int
}

type hdsConvEnt struct {
	store       *herdr.Store
	seq         uint64
	times, seen map[string]int64
	done        map[string]int64 // State.DoneTabs: replaced, never written, as well
	base        int64
	pid         string
	list        []herdr.Conversation
	// parents is hdsParentUnder of the snapshot, and marked the list with
	// Under filled in from under (hdsConversations).
	parents     map[string]string
	parentsRead bool
	under       map[string]string
	marked      []herdr.Conversation
}

// sameMap reports whether a and b are the same map, not equal ones.
func sameMap(a, b map[string]int64) bool {
	return *(*unsafe.Pointer)(unsafe.Pointer(&a)) == *(*unsafe.Pointer)(unsafe.Pointer(&b))
}

// view is herdr.Conversations(sel.State.Snapshot, act, pid), the list
// itself: to read and never change. The same inputs give the same slice, so
// what is worked out of it can be kept as well (hds_listmemo.go).
func (m *hdsConvMemo) view(sel hdsSel, act *herdr.ActivityState, pid string) []herdr.Conversation {
	return m.at(sel, act, pid).list
}

// at is the list's entry, good until the next call.
func (m *hdsConvMemo) at(sel hdsSel, act *herdr.ActivityState, pid string) *hdsConvEnt {
	if sel.Store == nil || act == nil {
		return &hdsConvEnt{list: slices.Clip(herdr.Conversations(sel.State.Snapshot, act, pid))}
	}
	for i := range m.ent {
		e := &m.ent[i]
		if e.store == sel.Store && e.seq == sel.State.Seq && e.pid == pid && e.base == act.Baseline &&
			sameMap(e.times, act.Times) && sameMap(e.seen, act.Seen) && sameMap(e.done, sel.State.DoneTabs) {
			return e
		}
	}
	e := &m.ent[m.next]
	m.next = (m.next + 1) % len(m.ent)
	*e = hdsConvEnt{store: sel.Store, seq: sel.State.Seq, times: act.Times, seen: act.Seen, done: sel.State.DoneTabs, base: act.Baseline, pid: pid,
		list: slices.Clip(herdr.Conversations(sel.State.Snapshot, act, pid))}
	if len(e.done) > 0 {
		for i := range e.list {
			if e.done[e.list[i].Tab.ID] > 0 {
				e.list[i].Unread = false // done with is no news (hds_done.go)
			}
		}
	}
	return e
}

// parentUnder is hdsParentUnder(snap), the snapshot the entry was read from.
func (e *hdsConvEnt) parentUnder(snap herdr.Snapshot) map[string]string {
	if !e.parentsRead {
		e.parents, e.parentsRead = hdsParentUnder(snap), true
	}
	return e.parents
}

// underOf is the list with each row marked Under under's tab for its own;
// like view's, to read and never change. under is kept, not to be changed
// either.
func (e *hdsConvEnt) underOf(under map[string]string) []herdr.Conversation {
	if len(under) == 0 {
		return e.list
	}
	if e.marked == nil || !maps.Equal(e.under, under) {
		list := slices.Clip(slices.Clone(e.list))
		for i := range list {
			if list[i].Under = under[list[i].Tab.ID]; e.done[list[i].Under] > 0 {
				list[i].Unread = false
			}
		}
		e.under, e.marked = under, list
	}
	return e.marked
}
