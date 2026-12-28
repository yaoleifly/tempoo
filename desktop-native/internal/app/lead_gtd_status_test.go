package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Point 1: Marking a Lead main conversation Done or Archived cascades to its
// Alma Lead child threads (and nested descendants), skips generating/unrelated
// threads, and Undo / Unarchive restores each cascaded child cleanly.
func TestLeadParentChildStatusCascadeAndRestore(t *testing.T) {
	a, _ := liveApp()
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = []api.Thread{
		{ID: "lead", Title: "Main Lead", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
		{ID: "k1", Title: "Child 1", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"lead"}`)},
		{ID: "k2", Title: "Child 2", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"todo","leadParentId":"lead"}`)},
		{ID: "k3", Title: "Child 3", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"archived","leadParentId":"lead"}`)},
		{ID: "gk1", Title: "Grandchild", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"in_progress","leadParentId":"k1"}`)},
		{ID: "fork1", Title: "Fork", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox","branchOf":"lead"}`)},
		{ID: "other", Title: "Other", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
	}
	a.current = "lead"
	a.goneThreads = map[string]bool{}
	status := func(id string) string { return sbThreadMeta(a.threadByID(id)).GtdStatus }

	// 1. ⌘⇧S settle on Lead marks Lead + k1, k2, gk1 Done, leaves k3 archived & fork1/other inbox,
	//    and navigates past the cascaded children straight to fork1 (not k1!).
	a.ux17Settle()
	for _, id := range []string{"lead", "k1", "k2", "gk1"} {
		if got := status(id); got != "done" {
			t.Fatalf("after settle: %s = %q, want done", id, got)
		}
	}
	if status("k3") != "archived" {
		t.Fatalf("already-archived k3 became %q", status("k3"))
	}
	if status("fork1") != "inbox" || status("other") != "inbox" {
		t.Fatalf("unrelated fork/other changed: fork1=%q other=%q", status("fork1"), status("other"))
	}
	if a.current == "k1" || a.current == "k2" || a.current == "gk1" {
		t.Fatalf("settle navigated onto cascaded child %q instead of next open thread", a.current)
	}

	// User manually reopens k2 to in_progress before undoing Lead settle.
	a.sbSetStatus([]string{"k2"}, "in_progress")

	// Undo settle restores lead -> inbox, k1 -> inbox, gk1 -> in_progress, leaves k2 in_progress and k3 archived.
	var undo *toastItem
	for _, it := range a.toasts {
		if it.onAction != nil {
			undo = it
		}
	}
	if undo == nil {
		t.Fatal("expected settle Undo toast")
	}
	undo.onAction()
	if status("lead") != "inbox" || status("k1") != "inbox" || status("gk1") != "in_progress" {
		t.Fatalf("undo statuses: lead=%q k1=%q gk1=%q", status("lead"), status("k1"), status("gk1"))
	}
	if status("k2") != "in_progress" || status("k3") != "archived" {
		t.Fatalf("manual/prior statuses clobbered: k2=%q k3=%q", status("k2"), status("k3"))
	}

	// The action refuses to archive over a generating child even without a Lead summary.
	a.generating["k1"] = true
	a.ux38Archive("lead")
	if status("lead") != "inbox" || status("k1") != "inbox" || status("k2") != "in_progress" || status("gk1") != "in_progress" {
		t.Fatal("the Lead or its children were archived over a running turn")
	}

	// The cascade itself must still skip a child that started after admission.
	a.sbPatchMeta("lead", map[string]any{"gtdStatus": "archived", "archivedFrom": "inbox"})
	if status("lead") != "archived" || status("k2") != "archived" || status("gk1") != "archived" {
		t.Fatalf("archive cascade failed: lead=%q k2=%q gk1=%q", status("lead"), status("k2"), status("gk1"))
	}
	if status("k1") != "inbox" {
		t.Fatalf("generating child k1 was archived: %q", status("k1"))
	}
	a.ux38Unarchive("lead")
	if status("lead") != "inbox" || status("k2") != "in_progress" || status("gk1") != "in_progress" {
		t.Fatalf("unarchive restore failed: lead=%q k2=%q gk1=%q", status("lead"), status("k2"), status("gk1"))
	}
	if status("k3") != "archived" {
		t.Fatalf("previously-archived k3 was unarchived: %q", status("k3"))
	}
}

// Point 2: Persisted metadata.leadParentId keeps Lead sub-sessions nested
// even after stopLead, lead-panel archive, restart (empty leadHub), or across
// pinned favorites and the 20-row GTD fold boundary.
func TestLeadNestSurvivesPersistedMetadataAndGtdEdges(t *testing.T) {
	a := New()
	a.sidebarMode = "gtd"
	a.sbInit()
	now := time.Now().UTC()
	at := func(mins int) string { return now.Add(-time.Duration(mins) * time.Minute).Format(time.RFC3339) }

	// Empty leadHub (e.g. cold launch before /api/lead/all, or after stopLead / lead archive).
	// Lead children carry persisted metadata.leadParentId.
	pinOrder := 10.0
	a.threads = []api.Thread{
		{ID: "k1", Title: "Kid 1", UpdatedAt: at(1), IsFavorited: true, Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"lead"}`)},
		{ID: "k2", Title: "Kid 2", UpdatedAt: at(2), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"lead"}`)},
		{ID: "lead", Title: "Main Lead", UpdatedAt: at(5), IsFavorited: true, IsFavoritePinned: true, FavoritePinnedOrder: &pinOrder, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
	}
	// Even if leadHub marks k1 as archived in the Lead panel, persisted leadParentId keeps it nested!
	h := a.leadHub()
	h.refs["alma:lead"] = &leadRef{
		ref: "alma:lead",
		links: &api.LeadLinks{
			Lead:     &api.LeadInfo{Ref: "alma:lead", Active: false},
			Children: []api.LeadChild{{Ref: "alma:k1", Archived: true}},
		},
	}
	h.allVer++
	a.sb.gtdOpen["inbox"] = true
	a.sb.gtdOpen["favorites"] = true
	a.sbGtdBuild()

	var inboxRows, favRows []string
	for _, it := range a.sb.gtdItems {
		if it.kind == sbGKRow {
			entry := fmt.Sprintf("%s:%d", a.threads[it.ti].ID, it.nest.depth)
			if it.sec == "status-inbox" {
				inboxRows = append(inboxRows, entry)
			} else if it.sec == "favorites" {
				favRows = append(favRows, entry)
			}
		}
	}
	if got, want := strings.Join(inboxRows, ","), "lead:0,k1:1,k2:1"; got != want {
		t.Fatalf("GTD inbox rows = %q, want %q", got, want)
	}
	if got, want := strings.Join(favRows, ","), "lead:0,k1:1"; got != want {
		t.Fatalf("GTD favorites rows (pinned parent + unpinned kid) = %q, want %q", got, want)
	}

	// Top-level sbGtdMaxRows (20) must never slice a Lead tree in half, and must
	// keep a Lead tree containing a.current visible past 20 top-level threads.
	a.threads = nil
	for i := 0; i < 22; i++ {
		a.threads = append(a.threads, api.Thread{
			ID:        fmt.Sprintf("top%02d", i),
			Title:     fmt.Sprintf("Top %02d", i),
			UpdatedAt: at(i),
			Metadata:  json.RawMessage(`{"gtdStatus":"inbox"}`),
		})
	}
	// Put a Lead at index 19 (the 20th top-level slot) with 3 children, plus a
	// Lead at index 21 holding the currently open child.
	a.threads = append(a.threads,
		api.Thread{ID: "c1", Title: "C1", UpdatedAt: at(1), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"top19"}`)},
		api.Thread{ID: "c2", Title: "C2", UpdatedAt: at(2), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"top19"}`)},
		api.Thread{ID: "c3", Title: "C3", UpdatedAt: at(3), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"top19"}`)},
		api.Thread{ID: "curKid", Title: "CurKid", UpdatedAt: at(4), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"top21"}`)},
	)
	a.current = "curKid"
	a.sbTouch()
	a.sbGtdBuild()
	shown := map[string]bool{}
	for _, it := range a.sb.gtdItems {
		if it.kind == sbGKRow && it.sec == "status-inbox" {
			shown[a.threads[it.ti].ID] = true
		}
	}
	for _, want := range []string{"top19", "c1", "c2", "c3", "top21", "curKid"} {
		if !shown[want] {
			t.Fatalf("expected %q visible in GTD inbox without slicing Lead tree", want)
		}
	}
	if shown["top20"] {
		t.Fatalf("expected unrelated top20 past 20 top-level limit to stay folded")
	}
}

// Point 2 race fix: leadRefreshAll called while leadFetchAll is in flight marks
// allDirty so the refresh is not dropped for 20s when the stale fetch finishes.
func TestLeadRefreshAllWhileBusyMarksDirty(t *testing.T) {
	a := New()
	h := a.leadHub()
	h.allBusy = true
	h.allAt = time.Now()
	a.leadRefreshAll()
	if !h.allDirty || !h.allAt.IsZero() {
		t.Fatalf("expected allDirty=true and zero allAt, got dirty=%v at=%v", h.allDirty, h.allAt)
	}
}

// Point 3: Running conversations and active Lead sessions (with their inbox
// Lead children) surface together under GTD "In Progress" (auto-opened unless
// explicitly collapsed), while explicit statuses (todo/done/archived) stay put.
func TestGtdInProgressSurfacingForRunningAndActiveLead(t *testing.T) {
	a := New()
	a.sidebarMode = "gtd"
	a.sbInit()
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = []api.Thread{
		{ID: "run1", Title: "Generating chat", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
		{ID: "lead1", Title: "Active Lead", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
		{ID: "kid1", Title: "Lead Child", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"lead1"}`)},
		{ID: "kidTodo", Title: "Child Todo", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"todo","leadParentId":"lead1"}`)},
		{ID: "idle1", Title: "Idle Inbox", UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
	}
	a.generating["run1"] = true
	h := a.leadHub()
	h.all["alma:lead1"] = api.LeadSummary{Ref: "alma:lead1", Active: true, Children: []string{"alma:kid1", "alma:kidTodo"}}
	h.allVer++
	a.sb.gtdOpen["inbox"] = true
	a.sb.gtdOpen["todo"] = true
	// Note: gtdOpen["in_progress"] intentionally NOT set -> should auto-open while live!
	a.sbGtdBuild()

	bySec := map[string][]string{}
	for _, it := range a.sb.gtdItems {
		if it.kind == sbGKRow {
			bySec[it.sec] = append(bySec[it.sec], fmt.Sprintf("%s:%d", a.threads[it.ti].ID, it.nest.depth))
		}
	}
	if got, want := strings.Join(bySec["status-in_progress"], ","), "run1:0,lead1:0,kid1:1"; got != want {
		t.Fatalf("status-in_progress = %q, want %q", got, want)
	}
	if got, want := strings.Join(bySec["status-inbox"], ","), "idle1:0"; got != want {
		t.Fatalf("status-inbox = %q, want %q", got, want)
	}
	if got, want := strings.Join(bySec["status-todo"], ","), "kidTodo:0"; got != want {
		t.Fatalf("status-todo = %q, want %q", got, want)
	}

	// Explicit collapse via sbGtdToggle closes in_progress on the first click and keeps it closed.
	a.sbGtdToggle("status-in_progress")
	if a.sbGtdOpen("status-in_progress") {
		t.Fatal("first click on auto-opened in_progress header did not collapse it")
	}

	// Stopping generation returns run1 to Inbox; stopping Lead returns lead1 + kid1 to Inbox.
	delete(a.generating, "run1")
	h.all["alma:lead1"] = api.LeadSummary{Ref: "alma:lead1", Active: false, Children: []string{"alma:kid1", "alma:kidTodo"}}
	h.allVer++
	a.sb.gtdRev++
	a.sbGtdBuild()
	for _, it := range a.sb.gtdItems {
		if it.sec == "status-in_progress" {
			t.Fatalf("unexpected status-in_progress item after work stopped: %+v", it)
		}
	}

	// Auto-settle leaves an active Lead and its child alone while active, and settles idle inbox threads.
	old := time.Now().Add(-10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	a.threadsReady = true
	a.settingsTree = map[string]any{"chat": map[string]any{"autoSettleDays": float64(7)}}
	for i := range a.threads {
		a.threads[i].UpdatedAt = old
	}
	h.all["alma:lead1"] = api.LeadSummary{Ref: "alma:lead1", Active: true, Children: []string{"alma:kid1", "alma:kidTodo"}}
	h.allVer++
	settled := a.ux25AutoSettle(time.Now())
	if got := strings.Join(settled, ","); got != "run1,idle1" {
		t.Fatalf("ux25AutoSettle settled %q, want %q", got, "run1,idle1")
	}
}
