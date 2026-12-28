package app

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestUx38ArchiveHides(t *testing.T) {
	a := &App{unread: map[string]bool{}, states: map[string]*threadState{}, generating: map[string]bool{}}
	meta, _ := json.Marshal(map[string]any{"gtdStatus": "next"})
	a.threads = []api.Thread{{ID: "x", Title: "X", Metadata: meta}, {ID: "y", Title: "Y"}}
	a.ux38Archive("x")
	if !ux38Archived(a.threadByID("x")) {
		t.Fatal("not archived")
	}
	a.sidebarMode = "chrono"
	if v := a.sbVisible(); len(v) != 1 || a.threads[v[0]].ID != "y" {
		t.Fatalf("visible %v", v)
	}
	if l := a.ux38List(); len(l) != 1 || l[0].ID != "x" {
		t.Fatalf("list %v", l)
	}
	a.sidebarMode = "gtd"
	if v := a.sbVisible(); len(v) != 2 {
		t.Fatalf("gtd keeps archived: %v", v)
	}
	a.ux38Revive("x")
	if got := sbThreadMeta(a.threadByID("x")).GtdStatus; got != "next" {
		t.Fatalf("restored to %q", got)
	}
	a.generating["y"] = true
	a.ux38Archive("y")
	if ux38Archived(a.threadByID("y")) {
		t.Fatal("a running thread was archived")
	}
}

// A row's hover Archive archives it in one click, beside Snooze and
// Delete, in the list and in the project sidebar (Discord: xiaoyumuxi).
func TestUx38RowArchiveButton(t *testing.T) {
	for _, mode := range []string{"chrono", "project", "gtd"} {
		a, _ := liveApp()
		a.sidebarMode = mode
		now := time.Now().UTC().Format(time.RFC3339)
		a.threads = append(a.threads, api.Thread{ID: "t2", Title: "Second thread", UpdatedAt: now})
		a.goneThreads = map[string]bool{}
		if mode == "gtd" {
			a.sbInit()
			for _, st := range sbGtdStatuses {
				a.sb.gtdOpen[st.id] = true
			}
		}
		tt := ui.NewTester(a.View, 1100, 760)
		frames := func() {
			for i := 0; i < 20; i++ {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		frames()
		r := tt.FindAll("Second thread")
		if len(r) == 0 {
			t.Fatalf("%s: no row; texts %v", mode, tt.Texts())
		}
		tt.Move(r[0].X+r[0].W/2, r[0].Y+r[0].H/2)
		frames()
		if h := tt.FindAll("Second thread")[0]; h.H != r[0].H || h.Y != r[0].Y {
			t.Fatalf("%s: row shifted", mode)
		}
		b := tt.FindAll("Archive")
		if len(b) != 1 {
			t.Fatalf("%s: %d Archive buttons under the pointer", mode, len(b))
		}
		tt.ClickAt(b[0].X+b[0].W/2, b[0].Y+b[0].H/2)
		frames()
		if !ux38Archived(a.threadByID("t2")) {
			t.Fatalf("%s: the row's Archive did not archive it", mode)
		}
		if a.current == "t2" {
			t.Fatalf("%s: the click opened the thread too", mode)
		}
	}
}

// sbRowsOf is one rect for each row titled title: FindAll gives a row twice,
// by its text and by its label.
func sbRowsOf(tt *ui.Tester, title string) []ui.Rect {
	rows := tt.FindAll(title)
	mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	slices.SortFunc(rows, func(x, y ui.Rect) int { return cmp.Compare(mid(x), mid(y)) })
	return slices.CompactFunc(rows, func(x, y ui.Rect) bool { return abs32f(mid(y)-mid(x)) < 4 })
}

// A Lead whose chats still work is not archived, alone or in a batch: the
// chats it leads would go with it.
func TestUx38WorkingLeadStays(t *testing.T) {
	a, tt := sbStatusApp(t)
	h := a.leadHub()
	h.all = map[string]api.LeadSummary{"alma:c5": {Ref: "alma:c5", Active: true, Counts: api.LeadCounts{Working: 1}}}
	h.allVer++
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Running"); !ok {
		t.Fatal("the Lead is not under Running")
	}
	rows := sbRowsOf(tt, "Chat 5")
	if len(rows) != 2 {
		t.Fatalf("%d rows of the Lead, want one under Running and one in its project", len(rows))
	}
	for i, r := range rows {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		sbStatusFrames(tt)
		if b := tt.FindAll("Archive"); len(b) != 0 {
			t.Errorf("row %d offers Archive", i)
		}
	}
	if n := a.ux38ArchiveMany([]string{"c5", "c6"}); n != 1 || ux38Archived(a.threadByID("c5")) || !ux38Archived(a.threadByID("c6")) {
		t.Errorf("the batch archived %d, the Lead %v", n, ux38Archived(a.threadByID("c5")))
	}

	// Nor by its menu, the shortcut or the batch menu; nor is the Lead of
	// that Lead, which takes every level below it along.
	a.ux38Unarchive("c6")
	a.toasts = nil
	a.threadByID("c5").Metadata = json.RawMessage(`{"leadParentId":"c4"}`)
	a.sbTouch()
	sbStatusFrames(tt)
	menu := func(title string) {
		t.Helper()
		r := sbRowsOf(tt, title)
		tt.RightClickAt(r[len(r)-1].X+40, r[len(r)-1].Y+r[len(r)-1].H/2)
		sbStatusFrames(tt)
	}
	for id, title := range map[string]string{"c4": "Chat 4", "c5": "Chat 5"} {
		menu(title)
		if !tt.HasText("Select Mode") || tt.HasText("Archive") {
			t.Errorf("%s: menu %q", id, tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		a.ux38Archive(id)
		a.sbSetStatus([]string{id}, "archived")
		if ux38Archived(a.threadByID(id)) {
			t.Errorf("%s was archived over a working chat", id)
		}
		sbStatusFrames(tt)
	}
	a.sbEnterSelect("c5", nil)
	sbStatusFrames(tt)
	menu("Chat 5")
	if !tt.HasText("Delete Selected") || tt.HasText("Archive Selected") {
		t.Errorf("batch menu %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	a.sbSetStatus([]string{"c5", "c7"}, "archived")
	if ux38Archived(a.threadByID("c5")) || !ux38Archived(a.threadByID("c7")) {
		t.Error("the Archived status is for the idle chats of a batch only")
	}
	h.all = map[string]api.LeadSummary{}
	h.allVer++
	if a.ux38Archive("c4"); !ux38Archived(a.threadByID("c4")) {
		t.Error("an idle Lead was not archived")
	}
}

func TestUx38BusyChildHoldsEveryLead(t *testing.T) {
	a, _ := liveApp()
	a.threads = []api.Thread{
		{ID: "top"}, {ID: "lead", Metadata: json.RawMessage(`{"leadParentId":"top"}`)},
		{ID: "kid"}, {ID: "idle"},
	}
	h := a.leadHub()
	h.all = map[string]api.LeadSummary{"alma:lead": {
		Ref: "alma:lead", Children: []string{"alma:kid"}, Counts: api.LeadCounts{Total: 1, NeedsYou: 1},
	}}
	h.allVer++
	a.handleEvent(ev("thread_generating", map[string]any{"id": "kid", "isGenerating": true}))
	family := []string{"top", "lead", "kid"}
	if a.ux38CanArchiveAny(family) || !a.ux38AllWorking(family) {
		t.Error("the menu offers Archive while the child waits for input")
	}
	a.ux38Archive("top")
	a.sbSetStatus([]string{"lead", "top"}, "archived")
	if n := a.ux38ArchiveMany([]string{"lead", "idle", "top"}); n != 1 || !ux38Archived(a.threadByID("idle")) {
		t.Errorf("mixed batch archived %d chats, want only idle", n)
	}
	for _, id := range family {
		if ux38Archived(a.threadByID(id)) {
			t.Errorf("archived %s over a running turn", id)
		}
	}
	// A failed CI check can still need attention after the turn ends.
	summary := h.all["alma:lead"]
	summary.ChildItems = []api.LeadSummaryChild{{Ref: "alma:kid", State: "idle", Phase: "ci_failed"}}
	h.all["alma:lead"] = summary
	h.allVer++
	a.handleEvent(ev("thread_generating", map[string]any{"id": "kid", "isGenerating": false}))
	a.ux38Archive("top")
	for _, id := range family {
		if !ux38Archived(a.threadByID(id)) {
			t.Errorf("idle %s did not archive", id)
		}
	}
}

// The Lead a chat was saved with and the one leading it now can differ:
// both, and the Leads above them, wait for its turn to end.
func TestUx38BusyChildHoldsBothItsLeads(t *testing.T) {
	a, _ := liveApp()
	a.threads = []api.Thread{
		{ID: "top"}, {ID: "saved", Metadata: json.RawMessage(`{"leadParentId":"top"}`)},
		{ID: "live"}, {ID: "kid", Metadata: json.RawMessage(`{"leadParentId":"saved"}`)},
	}
	h := a.leadHub()
	h.all = map[string]api.LeadSummary{"alma:live": {
		Ref: "alma:live", Children: []string{"alma:kid"}, Counts: api.LeadCounts{Total: 1, NeedsYou: 1},
	}}
	h.allVer++
	leads := []string{"top", "saved", "live"}
	a.handleEvent(ev("thread_generating", map[string]any{"id": "kid", "isGenerating": true}))
	a.ux38ArchiveMany(leads)
	for _, id := range leads {
		if ux38Archived(a.threadByID(id)) {
			t.Errorf("archived %s over a running turn", id)
		}
	}
	a.handleEvent(ev("thread_generating", map[string]any{"id": "kid", "isGenerating": false}))
	a.ux38ArchiveMany(leads)
	for _, id := range leads {
		if !ux38Archived(a.threadByID(id)) {
			t.Errorf("idle %s did not archive", id)
		}
	}
}

// Select Mode hides the rows above the projects: a chat picked there shows
// its tick in its project, which opens when it was closed, as do the chat
// group and the Leads the chat is under.
func TestSbSelectShowsThePickedRow(t *testing.T) {
	for name, fold := range map[string]func(*App){
		"project": func(a *App) { a.sb.projCollapsed = map[string]bool{"p2": true} },
		"group": func(a *App) {
			a.threadByID("c5").Metadata = json.RawMessage(`{"threadGroup":{"id":"g1","name":"Drafts"}}`)
			a.sb.collapsedGroups = map[string]bool{"g1": true}
		},
		"lead": func(a *App) {
			a.threadByID("c5").Metadata = json.RawMessage(`{"leadParentId":"c6"}`)
			a.threadByID("c6").Metadata = json.RawMessage(`{"leadParentId":"c7"}`)
			a.leadHub().nest.folded = map[string]bool{"c6": true, "c7": true}
			slot := 1 // a Lead's chat is not listed under Unread
			a.threadByID("c5").SidebarPinSlot = &slot
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, tt := sbStatusApp(t)
			fold(a)
			a.unread = map[string]bool{"c5": true}
			a.sbTouch()
			sbStatusFrames(tt)
			r := sbRowsOf(tt, "Chat 5")
			if len(r) != 1 {
				t.Fatalf("%d rows of Chat 5 while folded away, want the one above the projects", len(r))
			}
			tt.ClickAtWith(ui.Cmd, r[0].X+r[0].W/2, r[0].Y+r[0].H/2)
			sbStatusFrames(tt)
			if !a.selectMode || !a.selected["c5"] || a.current != "c0" {
				t.Fatalf("select %v, picked %v, open %s", a.selectMode, a.selected, a.current)
			}
			if n := len(sbRowsOf(tt, "Chat 5")); n != 1 {
				t.Errorf("%d rows of the picked chat in sight, want 1", n)
			}
		})
	}
}

func TestUx38BatchSelectTopRowsUnreadAndLeadTree(t *testing.T) {
	ok := func(b bool, msg string) {
		t.Helper()
		if !b {
			t.Fatal(msg)
		}
	}
	picked := func(a *App) string { return strings.Join(slices.Sorted(maps.Keys(a.selected)), "") }
	for _, pin := range []bool{false, true} {
		a, tt := sbStatusApp(t)
		slot := 1
		if pin {
			a.threadByID("c5").SidebarPinSlot = &slot
		} else {
			a.unread = map[string]bool{"c5": true}
		}
		a.sbTouch()
		sbStatusFrames(tt)
		r := slices.MinFunc(tt.FindAll("Chat 5"), func(x, y ui.Rect) int { return cmp.Compare(x.Y, y.Y) })
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		sbStatusFrames(tt)
		b := tt.FindAll("Archive")
		ok(len(b) == 1, "top archive btn")
		tt.ClickAt(b[0].X+b[0].W/2, b[0].Y+b[0].H/2)
		tt.Move(900, 700)
		sbStatusFrames(tt)
		ok(ux38Archived(a.threadByID("c5")) && a.current == "c0" && len(tt.FindAll("Chat 5")) == 0, "top hover")
		a.ux38Unarchive("c5")
		sbStatusFrames(tt)
		tt.ClickAtWith(ui.Cmd, r.X+r.W/2, r.Y+r.H/2)
		sbStatusFrames(tt)
		ok(a.selectMode && picked(a) == "c5" && a.current == "c0", "top cmd")
	}
	a, _ := liveApp()
	a.sidebarMode, a.sb.projFilter, a.goneThreads, a.threads, a.current = "chrono", map[string]uint8{}, map[string]bool{}, nil, ""
	a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "p2", Name: "Backend"}}
	now, ws1, ws2 := time.Now().UTC(), "p1", "p2"
	for i, id := range []string{"A", "B", "C", "D", "E"} {
		ws, meta := &ws1, `{"gtdStatus":"inbox"}`
		if i%2 == 1 {
			ws, meta = &ws2, `{"gtdStatus":"done"}`
		}
		a.threads = append(a.threads, api.Thread{ID: id, Title: "Row " + id, WorkspaceID: ws, Metadata: json.RawMessage(meta), UpdatedAt: now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)})
	}
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 800)
	mvFrames(tt, 20)
	at := func(s string) (float32, float32) {
		for _, r := range tt.FindAll(s) {
			if r.Y > topBarH {
				return r.X + r.W/2, r.Y + r.H/2
			}
		}
		return 0, 0
	}
	hit := func(mod ui.Modifiers, s string, n int) {
		x, y := at(s)
		tt.HoldModifiers(mod)
		tt.ClickAtWith(mod, x, y)
		tt.HoldModifiers(0)
		mvFrames(tt, n)
	}
	x, y := at("Row C")
	tt.ClickAtWith(ui.Cmd, x, y)
	mvFrames(tt, 6)
	tt.ClickAtWith(ui.Cmd, x, y)
	mvFrames(tt, 2)
	ok(picked(a) == "C" && a.renaming == "", "cmd dblclick")
	hit(ui.Cmd, "Row E", 2)
	ok(picked(a) == "CE", "second pick")
	a.sbLeaveSelect()
	mvFrames(tt, 20)
	hit(ui.Cmd, "Row A", 40)
	d := a.threads[3]
	d.UpdatedAt = now.Add(time.Minute).Format(time.RFC3339)
	a.threads = append([]api.Thread{d}, slices.Delete(a.threads, 3, 4)...)
	a.sbTouch()
	mvFrames(tt, 60)
	hit(ui.Shift, "Row E", 0)
	ok(picked(a) == "ABCE", "moved shift")
	a.sbLeaveSelect()
	a.sidebarMode = "gtd"
	for _, st := range sbGtdStatuses {
		a.sb.gtdOpen[st.id] = true
	}
	a.sbTouch()
	mvFrames(tt, 20)
	hit(ui.Cmd, "Row A", 20)
	hit(0, "Row B", 20)
	tt.RightClickAt(at("Row B"))
	mvFrames(tt, 20)
	hit(0, "Archive Selected", 20)
	ok(ux38Archived(a.threadByID("A")) && ux38Archived(a.threadByID("B")) && !ux38Archived(a.threadByID("C")) && !a.selectMode, "gtd archive sel")
	hit(0, "Undo", 10)
	ok(sbThreadMeta(a.threadByID("A")).GtdStatus == "inbox" && sbThreadMeta(a.threadByID("B")).GtdStatus == "done", "gtd undo")
	a.ux38Archive("A")
	a.sbEnterSelect("A", nil)
	mvFrames(tt, 40)
	tt.RightClickAt(at("Row A"))
	mvFrames(tt, 20)
	ok(!tt.HasText("Archive Selected"), "nothing to archive")
	tt.Key(0, ui.KeyEscape)
	mvFrames(tt, 4)
	tt.Key(0, ui.KeyEscape)
	mvFrames(tt, 16)
	hit(0, "Row E", 0)
	ok(!a.selectMode && a.current == "E", "click after escape")
	a.ux38Unarchive("A")
	a.threadsReady = true
	dot := func(u bool) []byte {
		a.unread = map[string]bool{"A": u}
		a.sbTouch()
		tt.Move(900, 700)
		mvFrames(tt, 40)
		_, ry := at("Row A")
		for _, r := range tt.FindAll("Website") {
			if r.Y < ry && ry < r.Y+r.H {
				return slices.Clone(tt.Image().Pix[tt.Image().PixOffset(int(r.X), int(ry)):tt.Image().PixOffset(int(r.X+r.W)+16, int(ry))])
			}
		}
		return nil
	}
	ok(!slices.Equal(dot(true), dot(false)), "gtd dot active")
	a.unread = map[string]bool{"A": true}
	ok(a.hasAnyUnread() && a.hdsAlmaUnread() > 0 && len(a.ux42Unread()) > 0, "unread before")
	a.ux38Archive("A")
	ok(!a.hasAnyUnread() && a.hdsAlmaUnread() == 0 && len(a.ux42Unread()) == 0 && slices.Equal(dot(true), dot(false)), "archived unread")
	a.toasts, a.threads = nil, []api.Thread{
		{ID: "g", UpdatedAt: now.Format(time.RFC3339), Metadata: json.RawMessage(`{"gtdStatus":"todo","leadParentId":"k"}`)},
		{ID: "k", UpdatedAt: now.Format(time.RFC3339), Metadata: json.RawMessage(`{"gtdStatus":"inbox","leadParentId":"l"}`)},
		{ID: "l", UpdatedAt: now.Format(time.RFC3339), Metadata: json.RawMessage(`{"gtdStatus":"inbox"}`)},
		{ID: "c", UpdatedAt: now.Format(time.RFC3339), Metadata: json.RawMessage(`{"gtdStatus":"inbox","isCron":true}`)},
	}
	ok(a.ux38ArchiveMany([]string{"g", "l", "c"}) == 2 && !ux38Archived(a.threadByID("c")) && a.toasts[0].title == "Archived 2 conversations", "lead tree + cron")
	a.ux38Unarchive("l")
	ok(sbThreadMeta(a.threadByID("l")).GtdStatus == "inbox" && sbThreadMeta(a.threadByID("k")).GtdStatus == "inbox" && sbThreadMeta(a.threadByID("g")).GtdStatus == "todo", "lead undo")
}
