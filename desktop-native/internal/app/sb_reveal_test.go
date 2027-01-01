package app

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func revealShot(tt *ui.Tester, name string) {
	dir := os.Getenv("REVEAL_SHOTS")
	if dir == "" {
		return
	}
	f, _ := os.Create(dir + "/" + name + ".png")
	png.Encode(f, tt.Image())
	f.Close()
}

// Show in Project from Chats: the sidebar goes to Projects, the chat's
// collapsed project opens past its fold, and the row is on screen and
// selected (Discord: Lifesign).
func TestSbRevealShowInProject(t *testing.T) {
	s := func(v string) *string { return &v }
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "chrono"
	a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "p2", Name: "Backend"}}
	base := time.Now().UTC()
	for i := 0; i < 30; i++ {
		ws := "p1"
		if i%2 == 1 {
			ws = "p2"
		}
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("x%d", i), Title: fmt.Sprintf("Chat number %d", i),
			WorkspaceID: s(ws), UpdatedAt: base.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)})
	}
	tt := ui.NewTester(a.View, 1100, 760)
	tt.SetScale(2)
	frames := func() {
		for i := 0; i < 30; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if a.sb.projCollapsed == nil {
		a.sb.projCollapsed = map[string]bool{}
	}
	a.sb.projCollapsed["p2"] = true
	const target = "x27" // Backend's 14th, past the recent five
	a.sbReveal(target, true)
	frames()
	if a.sidebarMode != "project" || a.current != target {
		t.Fatalf("mode %q current %q", a.sidebarMode, a.current)
	}
	if a.sb.projCollapsed["p2"] || !a.sb.projRevealed["p2"] {
		t.Fatalf("Backend collapsed %v revealed %v", a.sb.projCollapsed["p2"], a.sb.projRevealed["p2"])
	}
	r, ok := tt.Find("Chat number 27")
	if !ok || r.Y < 0 || r.Y+r.H > 760 {
		t.Fatalf("row not on screen: %v %v", ok, r)
	}
	revealShot(tt, "reveal-1")
}

// In Projects, the Archived list keeps the tree: each archived chat under
// its project's header, which folds.
func TestUx38ArchivedGrouped(t *testing.T) {
	s := func(v string) *string { return &v }
	arch, _ := json.Marshal(map[string]any{"gtdStatus": "archived"})
	for _, dark := range []bool{false, true} {
		a, _ := liveApp()
		a.settingsTree = map[string]any{}
		a.sidebarMode = "project"
		a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "p2", Name: "Backend"}}
		now := time.Now().UTC().Format(time.RFC3339)
		a.threads = append(a.threads,
			api.Thread{ID: "y1", Title: "Landing page copy", WorkspaceID: s("p1"), Metadata: arch, UpdatedAt: now},
			api.Thread{ID: "y2", Title: "Rate limiter", WorkspaceID: s("p2"), Metadata: arch, UpdatedAt: now},
			api.Thread{ID: "y3", Title: "Hero image", WorkspaceID: s("p1"), Metadata: arch, UpdatedAt: now},
			api.Thread{ID: "y4", Title: "Loose idea", Metadata: arch, UpdatedAt: now})
		ux38Shelf.open, ux38Shelf.closed = false, nil
		tt := ui.NewTester(a.View, 1100, 760)
		tt.SetScale(2)
		tt.SetDark(dark)
		frames := func() {
			for i := 0; i < 20; i++ {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		frames()
		if err := tt.Click("Archived 4"); err != nil {
			t.Fatalf("no Archived pill: %v", tt.Texts())
		}
		frames()
		g := a.ux38Groups(a.ux38List())
		if len(g) != 3 || g[0].name != "Website" || len(g[0].threads) != 2 || g[1].name != "Backend" || g[2].id != sbUncat {
			t.Fatalf("groups: %+v", g)
		}
		// The popover's Website header: the one just above Hero image, not
		// the sidebar's group header.
		h, ok2 := tt.Find("Hero image")
		var w ui.Rect
		ok1 := false
		for _, r := range tt.FindAll("Website") {
			if ok2 && r.Y < h.Y && r.X > h.X-40 && r.X < h.X+40 && (!ok1 || r.Y > w.Y) {
				w, ok1 = r, true
			}
		}
		if !ok1 || !ok2 || !tt.HasText("Chats") {
			t.Fatalf("grouped list: %v", tt.Texts())
		}
		name := "archived-grouped"
		if dark {
			name += "-dark"
		}
		revealShot(tt, name)
		tt.ClickAt(w.X+w.W/2, w.Y+w.H/2)
		frames()
		if tt.HasText("Hero image") || !tt.HasText("Rate limiter") {
			t.Fatalf("Website did not fold: %v", tt.Texts())
		}
		ux38Shelf.open, ux38Shelf.closed = false, nil
	}
}

// TestUx38ArchivedFilter: a long archived list opens with a filter that
// takes the keys at once (Discord: WuSix).
func TestUx38ArchivedFilter(t *testing.T) {
	arch, _ := json.Marshal(map[string]any{"gtdStatus": "archived"})
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	now := time.Now().UTC().Format(time.RFC3339)
	for i := 0; i < 12; i++ {
		title := "Note " + strconv.Itoa(i)
		if i == 7 {
			title = "Rate limiter"
		}
		a.threads = append(a.threads, api.Thread{ID: "z" + strconv.Itoa(i), Title: title, Metadata: arch, UpdatedAt: now})
	}
	ux38Shelf.open, ux38Shelf.closed, ux38Shelf.q = false, nil, ""
	defer func() { ux38Shelf.open, ux38Shelf.closed, ux38Shelf.q = false, nil, "" }()
	tt := ui.NewTester(a.View, 1100, 760)
	frames := func() {
		for i := 0; i < 20; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if err := tt.Click("Archived 12"); err != nil {
		t.Fatalf("no Archived pill: %v", tt.Texts())
	}
	frames()
	if !tt.HasText("Note 1") {
		t.Fatalf("list: %v", tt.Texts())
	}
	tt.Type("rate")
	frames()
	if ux38Shelf.q != "rate" || !tt.HasText("Rate limiter") || tt.HasText("Note 1") {
		t.Fatalf("filter %q: %v", ux38Shelf.q, tt.Texts())
	}
	revealShot(tt, "archived-filter")
	tt.Type("zzz")
	frames()
	if !tt.HasText("No results found.") {
		t.Fatalf("no-match: %v", tt.Texts())
	}
}
