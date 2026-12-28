package app

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestLeadChildUnreadHiddenByDefaultAndOptIn(t *testing.T) {
	ws := "ws-1"
	a := &App{
		unread:       map[string]bool{},
		generating:   map[string]bool{},
		settingsTree: map[string]any{},
		threads: []api.Thread{
			{ID: "lead-main", Title: "Lead Main", WorkspaceID: &ws},
			{ID: "lead-kid", Title: "Lead Subtask", WorkspaceID: &ws, Metadata: json.RawMessage(`{"leadParentId":"lead-main"}`)},
			{ID: "live-kid", Title: "Live Subtask", WorkspaceID: &ws},
			{ID: "regular", Title: "Regular Chat", WorkspaceID: &ws},
		},
		threadsReady: true,
	}
	a.leadHub().all["alma:lead-main"] = api.LeadSummary{
		Ref:      "alma:lead-main",
		Children: []string{"alma:live-kid"},
	}
	a.leadHub().allVer++

	complete := func(id string) {
		a.w8OnCompleted(api.Event{
			Type: "generation_completed",
			Data: json.RawMessage(`{"threadId":"` + id + `"}`),
		})
	}

	// Default (ui.showLeadChildrenInUnread unset / false):
	// Lead main + regular chats enter unread; Lead child sessions (metadata or live leadHub) do not.
	complete("lead-main")
	complete("lead-kid")
	complete("live-kid")
	complete("regular")

	if !a.threadUnread("lead-main") {
		t.Fatal("Lead main thread should be marked unread on completion")
	}
	if !a.threadUnread("regular") {
		t.Fatal("Regular thread should be marked unread on completion")
	}
	if a.unread["lead-kid"] || a.threadUnread("lead-kid") {
		t.Fatal("Lead child (metadata.leadParentId) should not enter unread by default")
	}
	if a.unread["live-kid"] || a.threadUnread("live-kid") {
		t.Fatal("Lead child (live leadHub) should not enter unread by default")
	}
	if got := a.hdsAlmaUnread(); got != 2 {
		t.Fatalf("hdsAlmaUnread = %d, want 2 (lead-main + regular)", got)
	}

	// Legacy persisted localStorage entries for Lead children get pruned cleanly.
	a.unread["lead-kid"] = true
	a.unread["live-kid"] = true
	a.pruneLeadChildUnread()
	if a.unread["lead-kid"] || a.unread["live-kid"] {
		t.Fatalf("pruneLeadChildUnread failed to drop stale Lead children: %+v", a.unread)
	}
	if !a.unread["lead-main"] || !a.unread["regular"] {
		t.Fatalf("pruneLeadChildUnread dropped non-child threads: %+v", a.unread)
	}

	// Approval / question on a Lead child ALWAYS surfaces in Needs You regardless of toggle.
	a.msgPend = &msgPendState{
		approvals: []api.ApprovalRequest{{RequestID: "ap-1", ThreadID: "lead-kid", Title: "Allow Bash?"}},
		questions: []api.QuestionRequest{{RequestID: "q-1", ThreadID: "live-kid"}},
	}
	rows := a.sbStatusRows()
	var needsIDs, unreadIDs []string
	for _, r := range rows {
		switch r.kind {
		case sbStNeeds:
			needsIDs = append(needsIDs, r.t.ID)
		case sbStUnread:
			unreadIDs = append(unreadIDs, r.t.ID)
		}
	}
	if len(needsIDs) != 2 || needsIDs[0] != "lead-kid" || needsIDs[1] != "live-kid" {
		t.Fatalf("sbStatusRows needs = %v, want [lead-kid live-kid]", needsIDs)
	}
	if len(unreadIDs) != 2 || unreadIDs[0] != "lead-main" || unreadIDs[1] != "regular" {
		t.Fatalf("sbStatusRows unread = %v, want [lead-main regular]", unreadIDs)
	}

	// Manual Mark as Unread on a Lead child is respected even when toggle is off.
	a.ux36SetUnread([]string{"lead-kid"}, true)
	if !a.threadUnread("lead-kid") {
		t.Fatal("manual Mark as Unread on Lead child should be respected")
	}
	a.pruneLeadChildUnread()
	if !a.threadUnread("lead-kid") {
		t.Fatal("pruneLeadChildUnread must preserve manually marked unread Lead child")
	}
	a.ux36SetUnread([]string{"lead-kid"}, false)
	if a.threadUnread("lead-kid") {
		t.Fatal("Mark as Read should clear manual unread on Lead child")
	}

	// Opt-in: enabling ui.showLeadChildrenInUnread includes completed Lead children in unread.
	a.settingsTree = map[string]any{"ui": map[string]any{"showLeadChildrenInUnread": true}}
	complete("lead-kid")
	complete("live-kid")
	if !a.threadUnread("lead-kid") || !a.threadUnread("live-kid") {
		t.Fatalf("Lead children should enter unread when showLeadChildrenInUnread=true: %+v", a.unread)
	}
	if got := a.hdsAlmaUnread(); got != 4 {
		t.Fatalf("hdsAlmaUnread with opt-in = %d, want 4", got)
	}
	if !a.sbFilterMatch(&a.threads[1], sbFUnread) {
		t.Fatal("sbFilterMatch(sbFUnread) should match Lead child when opt-in is enabled")
	}

	// Turning the setting back off hides and prunes non-manual Lead children immediately.
	a.settingsTree = map[string]any{"ui": map[string]any{"showLeadChildrenInUnread": false}}
	if a.threadUnread("lead-kid") || a.sbFilterMatch(&a.threads[1], sbFUnread) {
		t.Fatal("Lead child should be suppressed again once showLeadChildrenInUnread=false")
	}
	a.pruneLeadChildUnread()
	if a.unread["lead-kid"] || a.unread["live-kid"] {
		t.Fatalf("pruneLeadChildUnread should clear Lead children after toggle off: %+v", a.unread)
	}
}

func TestLeadChildDesktopNotificationSuppressedByDefault(t *testing.T) {
	a := &App{
		unread:       map[string]bool{},
		generating:   map[string]bool{},
		settingsTree: map[string]any{},
		threads: []api.Thread{
			{ID: "lead-main", Title: "Lead Main"},
			{ID: "lead-kid", Title: "Lead Subtask", Metadata: json.RawMessage(`{"leadParentId":"lead-main"}`)},
		},
		threadsReady: true,
	}
	// Clean held timers before/after. An App another test left behind may
	// still own the notifications (qwNtClaim).
	owner := qwNt.owner
	qwNt.owner = nil
	qwNtDropHeld("lead-main")
	qwNtDropHeld("lead-kid")
	defer func() {
		qwNt.owner = owner
		qwNtDropHeld("lead-main")
		qwNtDropHeld("lead-kid")
	}()

	fire := func(id string) {
		a.qwNtOnEvent(api.Event{
			Type: "generation_completed",
			Data: json.RawMessage(`{"threadId":"` + id + `","assistantMessageId":"m1"}`),
		})
	}

	// Default off: Lead child does not schedule a reply notification; Lead main does.
	fire("lead-kid")
	if qwNtHeld["lead-kid"] != nil {
		t.Fatal("Lead child reply toast should be suppressed by default")
	}
	fire("lead-main")
	if qwNtHeld["lead-main"] == nil {
		t.Fatal("Lead main reply toast should still be scheduled")
	}

	// Showing children in Unread is not about notifications (lead_mute.go).
	a.settingsTree = map[string]any{"ui": map[string]any{"showLeadChildrenInUnread": true}}
	fire("lead-kid")
	if qwNtHeld["lead-kid"] != nil {
		t.Fatal("Lead child reply toast should follow ui.muteLeadChildNotifications, not showLeadChildrenInUnread")
	}

	// Mute off: Lead child schedules its reply notification.
	a.settingsTree = map[string]any{"ui": map[string]any{"muteLeadChildNotifications": false}}
	fire("lead-kid")
	if qwNtHeld["lead-kid"] == nil {
		t.Fatal("Lead child reply toast should schedule when muteLeadChildNotifications=false")
	}
}

// A chat a Lead put away, a Legion's soldier the Lead's list doesn't name and
// a child whose run failed are none of them a new reply; one the user marked
// unread is (Discord: jym).
func TestLeadThreadSetsPutAwayAndSoldiers(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	a.threadsReady = true
	a.threads = []api.Thread{{ID: "cmd"}, {ID: "old"}, {ID: "soldier"}, {ID: "kid"}, {ID: "own"}}
	h := a.leadHub()
	h.all["alma:cmd"] = api.LeadSummary{Ref: "alma:cmd", Children: []string{"alma:kid"}}
	h.childThreads = []string{"old", "kid"}
	h.legionOps = map[string]api.LegionOp{"alma:cmd": {ID: "op", Lead: "alma:cmd", State: "won",
		Members: []api.LegionMember{{Ref: "alma:cmd"}, {Ref: "alma:soldier"}, {Ref: "herdr:p1"}, {}}}}
	h.allVer++
	for _, id := range []string{"cmd", "old", "soldier", "own"} {
		a.unread[id] = true
	}
	a.ux26OnError("kid")
	shown := func() (out []string) {
		for i := range a.threads {
			if a.threadUnread(a.threads[i].ID) {
				out = append(out, a.threads[i].ID)
			}
		}
		return out
	}
	if got := fmt.Sprint(shown()); got != "[cmd own]" {
		t.Errorf("unread %s, want [cmd own]", got)
	}
	a.w8().manualUnread = map[string]bool{"old": true}
	if got := fmt.Sprint(shown()); got != "[cmd old own]" {
		t.Errorf("after marking one unread: %s, want [cmd old own]", got)
	}
}

// The sets the unread marks ask follow the list and the Leads' links.
func TestLeadThreadSetsFollowChanges(t *testing.T) {
	a := &App{
		unread:     map[string]bool{"a": true, "b": true, "gone": true},
		generating: map[string]bool{},
		threads:    []api.Thread{{ID: "a"}, {ID: "b"}, {ID: "lead"}},
	}
	a.threadsReady = true
	count := func(want int, when string) {
		t.Helper()
		if got := a.hdsAlmaUnread(); got != want {
			t.Errorf("%s: %d unread, want %d", when, got, want)
		}
	}
	count(2, "at first")
	a.mergeThreadMeta(api.Thread{ID: "a", Metadata: json.RawMessage(`{"leadParentId":"lead"}`)})
	count(1, "after one became a Lead's child")
	h := a.leadHub()
	h.all["herdr:p1"] = api.LeadSummary{Ref: "herdr:p1", Children: []string{"alma:b"}}
	h.allVer++
	count(0, "after a herdr Lead's child")
	delete(h.all, "herdr:p1")
	h.refs["herdr:p1"] = &leadRef{links: &api.LeadLinks{Ref: "herdr:p1", Children: []api.LeadChild{{Ref: "alma:b"}}}}
	h.allVer++
	count(0, "from the open Lead's links")
	h.refs["herdr:p1"].links = &api.LeadLinks{Ref: "herdr:p1", Children: []api.LeadChild{{Ref: "alma:b", Archived: true}}}
	h.allVer++
	count(1, "after the child was archived")
	a.mergeThreadMeta(api.Thread{ID: "gone"})
	count(2, "after a thread came back")
}
