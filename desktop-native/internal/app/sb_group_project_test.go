package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sgpSide finds a text of the sidebar.
func sgpSide(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	for _, r := range tt.FindAll(s) {
		if r.X < 400 {
			return r
		}
	}
	t.Fatalf("no %q in the sidebar: %q", s, tt.Texts())
	return ui.Rect{}
}

// sgpDrag drags the row named from onto the one named to, and calls over
// (may be nil) while it is held there.
func sgpDrag(t *testing.T, tt *ui.Tester, from, to string, over func()) {
	t.Helper()
	r := sgpSide(t, tt, from)
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(x, y)
	rfFrames(tt, 1)
	for i := 1; i <= 6; i++ {
		tt.Move(x+float32(i)*2, y+float32(i))
		rfFrames(tt, 1)
	}
	d := sgpSide(t, tt, to)
	tt.Move(d.X+d.W/2, d.Y+d.H/2)
	rfFrames(tt, 4)
	if over != nil {
		over()
	}
	tt.Release(d.X+d.W/2, d.Y+d.H/2)
	rfFrames(tt, 20)
	tt.Advance(time.Second)
	rfFrames(tt, 1)
}

// TestSbChatsAreOneHeading: the chats of no project are listed as plain
// chats with the built-in Default project's, not as a project called
// Uncategorized (X: @LockUrLep).
func TestSbChatsAreOneHeading(t *testing.T) {
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "project"
	a.sidebarShown = true
	sp := func(s string) *string { return &s }
	now := time.Now().UTC()
	at := func(m int) string { return now.Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
	a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "d", Name: "Default", IsDefault: true}}
	a.threads = []api.Thread{
		{ID: "a", Title: "Hero image", WorkspaceID: sp("p1"), UpdatedAt: at(1)},
		{ID: "b", Title: "Trip plan", WorkspaceID: sp("d"), UpdatedAt: at(3)},
		{ID: "c", Title: "Loose thought", UpdatedAt: at(2)},
	}
	a.current = "a"
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 760)
	rfFrames(tt, 30)
	gs := a.sb.proj.groups
	if len(gs) != 2 || gs[0].id != "p1" || gs[1].id != "d" || !gs[1].chats {
		t.Fatalf("groups %+v, want Website and one Chats", gs)
	}
	var ids []string
	for _, ti := range gs[1].threads {
		ids = append(ids, a.sbThread(ti).ID)
	}
	if !slices.Equal(ids, []string{"c", "b"}) {
		t.Fatalf("Chats lists %v, want both, newest first", ids)
	}
	if tt.HasText("Uncategorized") {
		t.Fatal("Uncategorized still shows")
	}
	// FindAll gives a heading's button and its text: one place, one heading.
	var top, bottom float32
	for _, r := range tt.FindAll("Chats") {
		if mid := r.Y + r.H/2; r.X < 400 && r.Y > sgpSide(t, tt, "Website").Y {
			if top == 0 || mid < top {
				top = mid
			}
			bottom = max(bottom, mid)
		}
	}
	if top == 0 || bottom-top > 8 {
		t.Fatalf("want one Chats heading, got them from %.1f to %.1f: %q", top, bottom, tt.Texts())
	}
	if got := a.ux38ProjectThreads("d"); len(got) != 2 {
		t.Fatalf("Archive All of Chats takes %v, want both it lists", got)
	}
	permShot(t, tt, "sidebar-chats")

	// Without the Default project the heading is theirs alone.
	a.sb.workspaces = a.sb.workspaces[:1]
	a.threads[1].WorkspaceID = nil
	a.sbTouch()
	rfFrames(tt, 10)
	gs = a.sb.proj.groups
	if len(gs) != 2 || gs[1].id != sbUncat || !gs[1].chats || gs[1].name != "Chats" || len(gs[1].threads) != 2 {
		t.Fatalf("groups %+v, want Website and Chats", gs)
	}
	// A place given to the old heading holds for the joined one.
	a.sb.workspaces = append(a.sb.workspaces, api.Workspace{ID: "d", Name: "Default", IsDefault: true})
	a.settingsTree = map[string]any{"ui": map[string]any{"projectSidebarOrder": []any{sbUncat, "p1", "d"}}}
	a.sbTouch()
	rfFrames(tt, 10)
	if order := a.sbProjOrder(); len(order) == 0 {
		t.Fatal("the test's order isn't read")
	}
	if gs = a.sb.proj.groups; len(gs) != 2 || gs[0].id != "d" {
		t.Fatalf("groups %+v, want Chats first", gs)
	}
}

// TestSbDropChatOnChatStartsGroup: in the Simple list a chat dropped on
// another one asks for a new group's name and groups the two (X:
// @LockUrLep).
func TestSbDropChatOnChatStartsGroup(t *testing.T) {
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "simple"
	a.sidebarShown = true
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = []api.Thread{
		{ID: "a", Title: "Trip plan", UpdatedAt: now},
		{ID: "b", Title: "Packing list", UpdatedAt: now},
		{ID: "c", Title: "Loose thought", UpdatedAt: now},
	}
	a.current = "c"
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 760)
	rfFrames(tt, 30)
	group := func(id string) string {
		if g := sbGroupOf(a.threadByID(id)); g != nil {
			return g.Name
		}
		return ""
	}
	before := sgpSide(t, tt, "Trip plan")
	sgpDrag(t, tt, "Packing list", "Trip plan", func() {
		if r := sgpSide(t, tt, "Trip plan"); r != before {
			t.Errorf("the row under the dragged chat moved: %v, was %v", r, before)
		}
		permShot(t, tt, "sidebar-pair")
	})
	dlg := a.sb.groupDlg
	if dlg == nil || dlg.text != "Trip plan" || !slices.Equal(dlg.ids, []string{"a", "b"}) {
		t.Fatalf("dialog %+v, want a new group named after Trip plan with both", dlg)
	}
	permShot(t, tt, "sidebar-pair-dialog")
	tt.Key(0, ui.KeyEscape)
	rfFrames(tt, 30)
	if a.sb.groupDlg != nil || group("a") != "" || group("b") != "" {
		t.Fatal("Escape left a group behind")
	}
	sgpDrag(t, tt, "Packing list", "Trip plan", nil)
	tt.Key(0, ui.KeyEnter)
	rfFrames(tt, 30)
	if group("a") != "Trip plan" || group("b") != "Trip plan" || group("c") != "" {
		t.Fatalf("groups %q %q %q", group("a"), group("b"), group("c"))
	}
	// A row of the group takes the third one in, without asking.
	sgpDrag(t, tt, "Loose thought", "Packing list", nil)
	if a.sb.groupDlg != nil || group("c") != "Trip plan" {
		t.Fatalf("dropped into the group: dialog %v, group %q", a.sb.groupDlg, group("c"))
	}
	// Dropped where it came from, nothing happens.
	a.sbSetThreadGroup([]string{"a", "b", "c"}, nil)
	rfFrames(tt, 30)
	sgpDrag(t, tt, "Trip plan", "Trip plan", nil)
	if a.sb.groupDlg != nil {
		t.Fatal("a chat dropped on itself starts a group")
	}
}

// TestSbGroupToProject: a group's menu turns it into a project of its name
// with its chats in, and the group goes (X: @LockUrLep).
func TestSbGroupToProject(t *testing.T) {
	a, _ := mvSeed(t)
	puts := mvNewServer(t, a, a.sb.workspaces)
	pick := ux41Pick
	t.Cleanup(func() { ux41Pick = pick })
	asked := 0
	path := ""
	ux41Pick = func(_ *App, _ string, done func(string), cancel func()) {
		if asked++; path != "" {
			done(path)
		} else if cancel != nil {
			cancel()
		}
	}
	a.settingsTree = map[string]any{}
	a.sidebarMode = "simple"
	a.sidebarShown = true
	g := sbThreadGroup{ID: "grp_trip", Name: "Trip"}
	for _, id := range []string{"t2", "t3"} {
		t2 := a.threadByID(id)
		t2.Metadata = makeGroupedThread(id, "", &g).Metadata
	}
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 800)
	rfFrames(tt, 30)
	item := func() {
		t.Helper()
		if err := tt.RightClick("Trip"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 20)
		if !tt.HasText("Turn into project") {
			t.Fatalf("no Turn into project in the group's menu: %q", tt.Texts())
		}
	}
	item()
	permShot(t, tt, "sidebar-group-menu")
	click := func() {
		t.Helper()
		if err := tt.Click("Turn into project"); err != nil {
			t.Fatal(err)
		}
		rfFrames(tt, 20)
	}

	// While one of its chats answers, the folder can't change.
	a.generating["t2"] = true
	click()
	delete(a.generating, "t2")
	if asked != 0 {
		t.Fatal("asked for a folder with a turn running")
	}
	// No folder picked: nothing changes.
	item()
	click()
	if asked != 1 || a.sb.groupMenu != nil || len(a.sbGroupIDs(g.ID)) != 2 {
		t.Fatalf("asked %d, menu %v, group %v", asked, a.sb.groupMenu, a.sbGroupIDs(g.ID))
	}
	path = "/work/somewhere"
	item()
	click()
	in := map[string]bool{}
	for end := time.Now().Add(5 * time.Second); len(in) < 2; {
		select {
		case p := <-puts:
			if p.body["workspaceId"] == "ws-new" {
				in[p.id] = true
			}
		case <-time.After(20 * time.Millisecond):
			rfFrames(tt, 1)
			if time.Now().After(end) {
				t.Fatalf("moved %v, want t2 and t3", in)
			}
		}
	}
	rfFrames(tt, 10)
	if ws := a.sbWorkspace("ws-new"); ws == nil || ws.Name != "Trip" || ws.Path != path {
		t.Fatalf("the project: %+v", ws)
	}
	for _, id := range []string{"t2", "t3"} {
		th := a.threadByID(id)
		if th.WorkspaceID == nil || *th.WorkspaceID != "ws-new" || sbGroupOf(th) != nil {
			t.Fatalf("%s: workspace %v, group %v", id, th.WorkspaceID, sbGroupOf(th))
		}
	}
}
