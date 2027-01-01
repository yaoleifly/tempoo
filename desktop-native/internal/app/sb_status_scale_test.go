package app

import (
	"fmt"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sbScaleApp is a sidebar at the size of a long-used Alma: n chats, a few
// of them at work, unread or waiting, and a session's subagent runs.
func sbScaleApp(n int) *App {
	a := New()
	for i := range n {
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("0f3c9a52-7d1e-4b7a-9c55-%012d", i)})
	}
	id := func(i int) string { return a.threads[i].ID }
	a.generating[id(3)], a.generating[id(40)] = true, true
	a.unread[id(7)], a.unread[id(n-1)] = true, true
	a.msgPend = &msgPendState{approvals: []api.ApprovalRequest{{RequestID: "r", ThreadID: id(9)}}}
	s := a.msgTools()
	s.subSnap[id(11)], s.subSnap[id(12)] = true, false
	for i := range 40 {
		k := fmt.Sprint("run", i)
		s.subs[k] = &msgSubRun{key: k, threadID: id(20 + i), streaming: i%13 == 0}
	}
	h := a.leadHub()
	h.refs["alma:"+id(70)] = &leadRef{links: &api.LeadLinks{Children: []api.LeadChild{{State: "working"}}}}
	h.refs["alma:"+id(71)] = &leadRef{links: &api.LeadLinks{Children: []api.LeadChild{{State: "working", Archived: true}}}}
	h.refs["alma:"+id(72)] = &leadRef{}
	h.all = map[string]api.LeadSummary{
		"alma:" + id(71): {Counts: api.LeadCounts{Working: 1}}, // its full answer says none
		"alma:" + id(72): {Counts: api.LeadCounts{Working: 1}},
		"alma:" + id(73): {},
		"herdr:x":        {Counts: api.LeadCounts{Working: 1}},
	}
	return a
}

// TestSbSubagentChats: the chats worked out once for the list are those
// each chat asked on its own is one of.
func TestSbSubagentChats(t *testing.T) {
	a := sbScaleApp(120)
	sub, n := a.sbSubagentChats(), 0
	for _, th := range a.threads {
		if got, want := sub[th.ID], a.sbHasActiveSubagent(th.ID); got != want {
			t.Errorf("%s: %v in the list, %v asked alone", th.ID, got, want)
		} else if got {
			n++
		}
	}
	if n != 7 || len(sub) != n { // one reported, four streaming, two leads
		t.Errorf("%d chats with a subagent at work, %d listed, want 7", n, len(sub))
	}
	kinds := map[int]int{}
	for _, r := range a.sbStatusRows() {
		kinds[r.kind]++
	}
	if kinds[sbStNeeds] != 1 || kinds[sbStRunning] != 9 || kinds[sbStUnread] != 2 {
		t.Errorf("rows by kind %v, want 1 waiting, 9 running, 2 unread", kinds)
	}
	if (&App{}).sbSubagentChats() != nil {
		t.Error("an app with nothing at work lists chats")
	}
}

// BenchmarkSbStatusRows is the status group of a sidebar with 8,500 chats,
// worked out up to three times a frame.
func BenchmarkSbStatusRows(b *testing.B) {
	a := sbScaleApp(8500)
	b.ReportAllocs()
	for b.Loop() {
		a.sbStatusRows()
	}
}
