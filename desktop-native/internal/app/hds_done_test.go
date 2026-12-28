package app

import (
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func hdsDoneRow(tab, pane string, st herdr.AgentStatus) herdr.Conversation {
	return herdr.Conversation{Tab: herdr.Tab{ID: tab}, Pane: herdr.Pane{ID: pane, TabID: tab, Agent: "claude", AgentStatus: st}}
}

func hdsDoneIDs(list []herdr.Conversation) (out []string) {
	for _, cv := range list {
		out = append(out, cv.Pane.ID)
	}
	return out
}

func TestHdsSplitDone(t *testing.T) {
	kid := hdsDoneRow("t2", "p2-kid", herdr.StatusIdle)
	kid.Key = "t2/p2-kid"
	under := hdsDoneRow("t5", "p5", herdr.StatusIdle)
	under.Under = "t2"
	list := []herdr.Conversation{
		hdsDoneRow("t1", "p1", herdr.StatusWorking),
		hdsDoneRow("t2", "p2", herdr.StatusIdle), kid, under,
		hdsDoneRow("t3", "p3", herdr.StatusIdle),
		hdsDoneRow("t4", "p4", herdr.StatusIdle),
	}
	done, rest := hdsSplitDone(map[string]int64{"t2": 100, "t4": 200, "gone": 300, "t5": 400}, list)
	// The last marked first, a chat with the ones under it; a mark on a chat
	// under another says nothing of its own.
	if got := hdsDoneIDs(done); !slices.Equal(got, []string{"p4", "p2", "p2-kid", "p5"}) {
		t.Fatalf("done = %v", got)
	}
	if got := hdsDoneIDs(rest); !slices.Equal(got, []string{"p1", "p3"}) {
		t.Fatalf("rest = %v", got)
	}
	// Nothing Done: the same list, not a copy.
	if d, r := hdsSplitDone(map[string]int64{"gone": 1}, list); d != nil || &r[0] != &list[0] || len(r) != len(list) {
		t.Fatalf("nothing done: %v %v", hdsDoneIDs(d), hdsDoneIDs(r))
	}
}

// The memo gives a new split when the marks change, and one mark counts in
// one place: off, then done.
func TestHdsSplitMemoDone(t *testing.T) {
	list := []herdr.Conversation{hdsDoneRow("t1", "p1", herdr.StatusIdle), hdsDoneRow("t2", "p2", herdr.StatusIdle), hdsDoneRow("t3", "p3", herdr.StatusIdle)}
	var m hdsSplitMemo
	const now = 1000
	check := func(later, done map[string]int64, wantLater, wantDone, wantRest []string) {
		t.Helper()
		s := m.ofPutAway(list, later, done, now)
		if !slices.Equal(hdsDoneIDs(s.laterRows), wantLater) || !slices.Equal(hdsDoneIDs(s.doneRows), wantDone) || !slices.Equal(hdsDoneIDs(s.rest), wantRest) {
			t.Fatalf("later %v done %v rest %v", hdsDoneIDs(s.laterRows), hdsDoneIDs(s.doneRows), hdsDoneIDs(s.rest))
		}
	}
	check(nil, nil, nil, nil, []string{"p1", "p2", "p3"})
	check(nil, map[string]int64{"t2": 5}, nil, []string{"p2"}, []string{"p1", "p3"})
	check(map[string]int64{"t1": 2000}, map[string]int64{"t2": 5}, []string{"p1"}, []string{"p2"}, []string{"p3"})
	check(map[string]int64{"t1": 2000}, map[string]int64{"t1": 5}, []string{"p1"}, nil, []string{"p2", "p3"})
	check(nil, map[string]int64{}, nil, nil, []string{"p1", "p2", "p3"})
}

func TestHdsMergeOrderLeavesDoneOut(t *testing.T) {
	list := []herdr.Conversation{hdsDoneRow("t1", "p1", herdr.StatusIdle), hdsDoneRow("t2", "p2", herdr.StatusBlocked), hdsDoneRow("t3", "p3", herdr.StatusIdle)}
	units := hdsMergeOrderPutAway(list, nil, nil, map[string]int64{"t1": 5})
	var got []string
	for _, u := range units {
		got = append(got, u.Lead.Pane.ID)
	}
	if !slices.Equal(got, []string{"p2", "p3"}) {
		t.Fatalf("merge order = %v", got)
	}
}

func TestHdsCanDone(t *testing.T) {
	sel := func(done map[string]int64, panes ...herdr.Pane) hdsSel {
		return hdsSel{State: herdr.State{DoneTabs: done, Snapshot: herdr.Snapshot{Panes: panes}}}
	}
	keeps := map[string]int64{}
	idle, worker := hdsDoneRow("t1", "p1", herdr.StatusIdle), hdsDoneRow("t1", "p2", herdr.StatusWorking)
	worker.Key = "t1/p2"
	under := idle
	under.Under = "t9"
	limited := hdsDoneRow("t1", "p1", herdr.StatusBlocked)
	limited.Pane.UsageLimit = &herdr.PaneUsageLimit{}
	for _, tc := range []struct {
		name string
		sel  hdsSel
		cv   herdr.Conversation
		want bool
	}{
		{"finished", sel(keeps, idle.Pane), idle, true},
		{"an older computer", sel(nil, idle.Pane), idle, false},
		{"another agent of the tab works", sel(keeps, idle.Pane, worker.Pane), idle, false},
		{"a pane beside the main one", sel(keeps, idle.Pane), worker, false},
		{"a chat under another", sel(keeps, idle.Pane), under, false},
		{"asks", sel(keeps, hdsDoneRow("t1", "p1", herdr.StatusBlocked).Pane), idle, false},
		{"out of quota", sel(keeps, limited.Pane), limited, true},
	} {
		if got := hdsCanDone(tc.sel, tc.cv); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
