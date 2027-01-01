package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

type mvPut struct {
	id   string
	body map[string]any
}

// mvSeed is liveApp with three projects (Harbor used most recently) and a
// server that records each thread PUT.
func mvSeed(t *testing.T) (*App, chan mvPut) {
	t.Helper()
	puts := make(chan mvPut, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/threads/") {
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			puts <- mvPut{strings.TrimPrefix(r.URL.Path, "/api/threads/"), m}
			_, _ = w.Write([]byte(`{"id":"x"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	sp := func(s string) *string { return &s }
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	a.sb.workspaces = []api.Workspace{
		{ID: "ws-lantern", Name: "Lantern", UpdatedAt: at(48 * time.Hour)},
		{ID: "ws-harbor", Name: "Harbor", UpdatedAt: at(72 * time.Hour)},
		{ID: "ws-old", Name: "Attic", UpdatedAt: at(24 * time.Hour), ArchivedAt: sp(at(time.Hour))},
		{ID: "ws-tmp", Name: "Temp", IsTemporary: true},
		{ID: "ws-wt", Name: "wt", IsWorktree: true, ParentWorkspaceID: sp("ws-lantern")},
	}
	a.threads[0].WorkspaceID = sp("ws-wt") // files under Lantern
	a.threads[0].UpdatedAt = at(time.Hour)
	a.threads = append(a.threads,
		api.Thread{ID: "t2", Title: "Harbor notes", WorkspaceID: sp("ws-harbor"), UpdatedAt: at(time.Minute)},
		api.Thread{ID: "t3", Title: "Loose chat", UpdatedAt: at(2 * time.Minute)},
	)
	a.sbTouch()
	return a, puts
}

func mvFrames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

func mvShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_MOVE_SHOTS")
	if dir == "" {
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mvWait(t *testing.T, puts chan mvPut) mvPut {
	t.Helper()
	select {
	case p := <-puts:
		return p
	case <-time.After(5 * time.Second):
		t.Fatal("no PUT reached the server")
	}
	return mvPut{}
}

func TestMoveToProjectList(t *testing.T) {
	a, _ := mvSeed(t)
	var names []string
	for _, ws := range a.mvProjects() {
		names = append(names, ws.Name)
	}
	// Harbor has the newest thread; no archived, temporary or worktree.
	if got := strings.Join(names, ","); got != "Harbor,Lantern" {
		t.Fatalf("projects %q", got)
	}
	if cur := a.mvCurrent(a.threadByID("t1")); cur != "ws-lantern" {
		t.Fatalf("a worktree's thread files under %q", cur)
	}
	a.generating["t3"] = true
	if !a.mvBusy(a.threadByID("t3")) {
		t.Fatal("not dimmed while a turn runs")
	}
}

// TestMoveToProjectWhileRunning (Discord: xiaoyumuxi): a running chat's
// menu still has Move to project, dimmed; it opens no submenu, and a
// click says why. Once the turn ends it opens as usual.
func TestMoveToProjectWhileRunning(t *testing.T) {
	a, _ := mvSeed(t)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	mvFrames(tt, 3)
	r, ok := tt.Find("Loose chat")
	if !ok {
		t.Fatalf("row not found: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	mvFrames(tt, 20)
	// The turn starts with the menu up (a running chat's row moves to
	// Working); the menu follows the thread, not the row.
	a.generating["t3"] = true
	defer func() { inbox = inboxState{} }() // a stopped chat stays folded in Working a while
	mvFrames(tt, 4)
	m, ok := tt.Find("Move to project")
	if !ok {
		t.Fatalf("Move to project hidden while running: %q", tt.Texts())
	}
	tt.Move(m.X+m.W/2, m.Y+m.H/2)
	mvFrames(tt, 20)
	if a.sb.subOpen == "move" {
		t.Fatal("the submenu opened while a turn runs")
	}
	a.toasts = nil
	tt.ClickAt(m.X+m.W/2, m.Y+m.H/2)
	mvFrames(tt, 4)
	said := false
	for _, it := range a.toasts {
		if strings.Contains(it.title, "once the reply ends") {
			said = true
		}
	}
	if !said {
		t.Fatalf("no reason given; toasts=%d", len(a.toasts))
	}
	mvShot(t, tt, "move-to-project-running")
}

// TestMoveToProjectNoProjects: with no project yet, Move to project is
// still there, holding New project….
func TestMoveToProjectNoProjects(t *testing.T) {
	a, _ := mvSeed(t)
	a.sb.workspaces = nil
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	mvFrames(tt, 3)
	sub := mvOpenSub(t, tt, a, "Loose chat")
	sub("New project…")
}

// TestMoveToProjectMenu: right-click a row, Move to project, pick one:
// the thread moves here and the server gets the CLI's PUT.
func TestMoveToProjectMenu(t *testing.T) {
	a, puts := mvSeed(t)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	mvFrames(tt, 3)
	sub := mvOpenSub(t, tt, a, "Loose chat")
	if a.sb.subOpen != "move" {
		t.Fatalf("submenu %q", a.sb.subOpen)
	}
	h, l := sub("Harbor"), sub("Lantern")
	a.toasts = nil // the stub server's thread-list 404
	mvFrames(tt, 2)
	mvShot(t, tt, "move-to-project-menu")
	if h.Y >= l.Y {
		t.Fatalf("the most recent project is not first: Harbor %v, Lantern %v", h, l)
	}
	tt.Move(l.X+l.W/2, l.Y+l.H/2)
	mvFrames(tt, 2)
	tt.ClickAt(l.X+l.W/2, l.Y+l.H/2)
	mvFrames(tt, 3)
	got := mvWait(t, puts)
	if got.id != "t3" || got.body["workspaceId"] != "ws-lantern" {
		t.Fatalf("PUT %s %v", got.id, got.body)
	}
	if th := a.threadByID("t3"); th.WorkspaceID == nil || *th.WorkspaceID != "ws-lantern" {
		t.Fatal("the thread did not move here")
	}
	if a.sb.menu != nil {
		t.Fatal("the menu stayed open")
	}
	mvFrames(tt, 10)
	mvShot(t, tt, "move-to-project-done")
}

// TestMoveToProjectCurrent: the thread's own project is checked and a
// click on it moves nothing.
func TestMoveToProjectCurrent(t *testing.T) {
	a, puts := mvSeed(t)
	a.mvMove([]string{"t2"}, "ws-harbor")
	select {
	case p := <-puts:
		t.Fatalf("moved into its own project: %v", p)
	case <-time.After(200 * time.Millisecond):
	}
}

// mvOpenSub right-clicks row title, opens Move to project and returns a
// lookup of a project's item in the submenu (the rows carry the project
// names too: the submenu's are right of its trigger).
func mvOpenSub(t *testing.T, tt *ui.Tester, a *App, title string) func(string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(title)
	if !ok {
		t.Fatalf("row %q not found: %q", title, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	mvFrames(tt, 20)
	m, ok := tt.Find("Move to project")
	if !ok {
		t.Fatalf("no Move to project: %q", tt.Texts())
	}
	tt.Move(m.X+m.W/2, m.Y+m.H/2)
	mvFrames(tt, 20)
	return func(name string) ui.Rect {
		for _, r := range tt.FindAll(name) {
			if r.X > m.X+m.W-8 && r.Y > topBarH { // not the title strip's breadcrumb
				return r
			}
		}
		t.Fatalf("%q not in the submenu (%q): %q", name, a.sb.subOpen, tt.Texts())
		return ui.Rect{}
	}
}

// TestMoveToProjectSelection: in Select Mode a picked row's menu moves
// every picked thread and leaves Select Mode, in the flat list and in
// the project list.
func TestMoveToProjectSelection(t *testing.T) {
	for _, mode := range []string{"", "project"} {
		a, puts := mvSeed(t)
		if mode != "" {
			a.sidebarMode = mode
		}
		a.selectMode = true
		a.selected = map[string]bool{"t1": true}
		tt := ui.NewTester(a.View, 1200, 800)
		tt.SetScale(2)
		mvFrames(tt, 3)
		sub := mvOpenSub(t, tt, a, "Loose chat") // unpicked: the right-click picks it
		if a.sb.subOpen != "bmove" {
			t.Fatalf("%s: submenu %q", mode, a.sb.subOpen)
		}
		h := sub("Harbor")
		a.toasts = nil
		mvFrames(tt, 2)
		mvShot(t, tt, "move-to-project-selection"+mode)
		tt.Move(h.X+h.W/2, h.Y+h.H/2)
		mvFrames(tt, 2)
		tt.ClickAt(h.X+h.W/2, h.Y+h.H/2)
		seen := map[string]bool{}
		for i := 0; i < 2; i++ {
			p := mvWait(t, puts)
			if p.body["workspaceId"] != "ws-harbor" {
				t.Fatalf("%s: PUT %v", mode, p.body)
			}
			seen[p.id] = true
		}
		if !seen["t1"] || !seen["t3"] {
			t.Fatalf("%s: moved %v", mode, seen)
		}
		if a.selectMode {
			t.Fatalf("%s: still in Select Mode", mode)
		}
	}
}

// TestMoveToUncategorizedMenu (Lifesign): a thread in a project leaves it
// from Move to project's Uncategorized — PUT {workspaceId: null} — and a
// thread in no project is not offered it.
func TestMoveToUncategorizedMenu(t *testing.T) {
	a, puts := mvSeed(t)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	mvFrames(tt, 3)
	sub := mvOpenSub(t, tt, a, "Harbor notes")
	u := sub("Chats")
	if l := sub("Lantern"); u.Y <= l.Y {
		t.Fatalf("Uncategorized %v is not below the projects (Lantern %v)", u, l)
	}
	a.toasts = nil
	mvFrames(tt, 2)
	mvShot(t, tt, "move-to-uncategorized-menu")
	tt.Move(u.X+u.W/2, u.Y+u.H/2)
	mvFrames(tt, 2)
	tt.ClickAt(u.X+u.W/2, u.Y+u.H/2)
	mvFrames(tt, 3)
	got := mvWait(t, puts)
	if v, has := got.body["workspaceId"]; got.id != "t2" || !has || v != nil {
		t.Fatalf("PUT %s %v", got.id, got.body)
	}
	if th := a.threadByID("t2"); th.WorkspaceID != nil {
		t.Fatalf("the thread is still in %q", *th.WorkspaceID)
	}
	if a.sb.menu != nil {
		t.Fatal("the menu stayed open")
	}

	// Loose chat is in no project: its submenu has only the projects.
	a.sb.menu, a.sb.subOpen = nil, ""
	mvFrames(tt, 10)
	mvOpenSub(t, tt, a, "Loose chat")
	m, _ := tt.Find("Move to project")
	for _, r := range tt.FindAll("Chats") {
		if r.X > m.X+m.W-8 {
			t.Fatal("Uncategorized offered to a thread in no project")
		}
	}
}

// TestMoveToUncategorizedSelection: a selection's Uncategorized takes the
// picked threads that are in a project out of it, and leaves the others.
func TestMoveToUncategorizedSelection(t *testing.T) {
	for _, mode := range []string{"", "project"} {
		a, puts := mvSeed(t)
		if mode != "" {
			a.sidebarMode = mode
		}
		a.selectMode = true
		a.selected = map[string]bool{"t1": true}
		tt := ui.NewTester(a.View, 1200, 800)
		tt.SetScale(2)
		mvFrames(tt, 3)
		sub := mvOpenSub(t, tt, a, "Loose chat")
		if a.sb.subOpen != "bmove" {
			t.Fatalf("%s: submenu %q", mode, a.sb.subOpen)
		}
		u := sub("Chats")
		a.toasts = nil
		mvFrames(tt, 2)
		mvShot(t, tt, "move-to-uncategorized-selection"+mode)
		tt.Move(u.X+u.W/2, u.Y+u.H/2)
		mvFrames(tt, 2)
		tt.ClickAt(u.X+u.W/2, u.Y+u.H/2)
		p := mvWait(t, puts)
		if v, has := p.body["workspaceId"]; p.id != "t1" || !has || v != nil {
			t.Fatalf("%s: PUT %s %v", mode, p.id, p.body)
		}
		select {
		case p := <-puts:
			t.Fatalf("%s: moved a thread in no project: %v", mode, p)
		case <-time.After(200 * time.Millisecond):
		}
		if a.threadByID("t1").WorkspaceID != nil || a.selectMode {
			t.Fatalf("%s: t1 %v, Select Mode %v", mode, a.threadByID("t1").WorkspaceID, a.selectMode)
		}
	}
}
