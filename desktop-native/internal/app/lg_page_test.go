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
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// lgFakeServer is /api/legion with one project: no squad until Assemble,
// then a scaffold of four; Deploy starts an operation in chat t9.
type lgFakeServer struct {
	mu       sync.Mutex
	squads   []map[string]any
	bodies   map[string]map[string]any
	deployed bool
}

const lgFakeSquad = `{"id":"sq1","name":"alma","cwd":"/x/alma","projectId":"p1","formation":"pincer",
"slots":[
 {"unitId":"u1","area":"","why":"plans and merges","recruit":true,"unit":{"id":"u1","callsign":"ada","role":"cmd","agent":"claude","model":"opus","notes":[],"stats":{"ops":0,"wins":0,"reworks":0,"minutes":0},"rank":0,"rankName":"Recruit","squads":["sq1"],"createdAt":1}},
 {"unitId":"u2","area":"desktop-native","why":"Go, 412 files","recruit":true,"unit":{"id":"u2","callsign":"bolt","role":"eng","agent":"codex","notes":[],"stats":{"ops":3,"wins":3,"reworks":0,"minutes":40},"rank":2,"rankName":"Sergeant","squads":["sq1"],"createdAt":1}},
 {"unitId":"u3","area":"electron","why":"TypeScript, 380 files","recruit":false,"unit":{"id":"u3","callsign":"cleo","role":"eng","agent":"claude","model":"sonnet","notes":[],"stats":{"ops":5,"wins":4,"reworks":1,"minutes":90},"rank":3,"rankName":"Second Lieutenant","squads":["sq1"],"createdAt":1}},
 {"unitId":"u4","area":"","why":"reads every diff","recruit":true,"unit":{"id":"u4","callsign":"dune","role":"rev","agent":"alma","notes":[],"stats":{"ops":0,"wins":0,"reworks":0,"minutes":0},"rank":0,"rankName":"Recruit","squads":["sq1"],"createdAt":1}}],
"orders":{"budget":20,"timeLimit":120,"askOnlyForPermissions":true,"worktrees":true,"noPushMain":true},
"objectives":[{"cmd":"go test ./...","dir":"desktop-native"},{"cmd":"pnpm typecheck","dir":""}],
"scaffold":{"template":"standard","recruits":["u1","u2","u4"],"scan":{"name":"alma","regions":2,"agents":["claude","codex"],"computers":1,"objectives":2}},
"activeOp":null,"lastOp":null,"createdAt":1,"updatedAt":1}`

func (f *lgFakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.bodies[r.URL.Path] = body
	}
	squad := func() map[string]any {
		var s map[string]any
		_ = json.Unmarshal([]byte(lgFakeSquad), &s)
		if f.deployed {
			s["scaffold"] = nil
			s["activeOp"] = map[string]any{"id": "op1", "squadId": "sq1", "task": "Ship offline mode", "lead": "alma:t9", "state": "active",
				"startedAt": time.Now().Add(-3 * time.Minute).UnixMilli(), "debriefs": []any{}, "reworks": map[string]any{}}
		}
		return s
	}
	switch r.URL.Path {
	case "/api/legion/squads":
		_ = json.NewEncoder(w).Encode(map[string]any{"squads": f.squads})
	case "/api/legion/roster":
		units := []any{}
		for _, s := range f.squads {
			for _, sl := range s["slots"].([]any) {
				units = append(units, sl.(map[string]any)["unit"])
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"units": units})
	case "/api/legion/scaffold":
		s := squad()
		f.squads = []map[string]any{s}
		_ = json.NewEncoder(w).Encode(s)
	case "/api/legion/deploy":
		f.deployed = true
		f.squads = []map[string]any{squad()}
		_ = json.NewEncoder(w).Encode(map[string]any{"op": f.squads[0]["activeOp"], "lead": "alma:t9", "threadId": "t9"})
	default:
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

// TestLegionOpensAtTheProjectInView: two projects with a squad each. Opened
// from a chat of the second, the page shows the second's, whatever squad was
// looked at last, and the deploy dialog names its folder (X: @0x0000001b).
func TestLegionOpensAtTheProjectInView(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.cancel()
	a.client = api.NewClient("http://127.0.0.1:1")
	a.sb.workspaces = []api.Workspace{{ID: "p1", Path: "/x/shop", Name: "shop"}, {ID: "p2", Path: "/x/blog", Name: "blog"}, {ID: "p3", Path: "/x/notes", Name: "notes"}}
	p1, p2, p3 := "p1", "p2", "p3"
	a.threads = []api.Thread{{ID: "t1", WorkspaceID: &p1}, {ID: "t2", WorkspaceID: &p2}, {ID: "t3", WorkspaceID: &p3}}
	squads := []api.LegionSquad{{ID: "sq1", Name: "main", Cwd: "/x/shop", ProjectID: &p1}, {ID: "sq2", Name: "main 2", Cwd: "/x/blog"}}
	open := func(chat string) *lgState {
		a.cv.page, a.current = "", chat
		a.lgOpen()
		return a.lg()
	}

	st := open("t1")
	st.squads = squads
	a.lgPickOf(st)
	a.lgSelect("sq1") // looked at last
	if st = open("t2"); st.squadID != "sq2" || st.place != "p2" {
		t.Fatalf("from blog: squad %q, place %q", st.squadID, st.place)
	}
	// The squads come after the page is open.
	st.squads, st.squadID = nil, "sq1"
	if st = open("t2"); st.squadID != "sq1" {
		t.Fatalf("picked %q with no squads read", st.squadID)
	}
	st.squads = squads
	a.lgPickOf(st)
	if st.squadID != "sq2" {
		t.Fatalf("squads read after: %q", st.squadID)
	}
	// A squad picked on the page stays when the list is read again.
	a.lgSelect("sq1")
	a.lgPickOf(st)
	if st.squadID != "sq1" {
		t.Fatalf("the person's pick was taken back: %q", st.squadID)
	}
	// A project with no squad keeps the last one, and says whose it is.
	if st = open("t3"); st.squadID != "sq1" || st.place != "p3" {
		t.Fatalf("from notes: squad %q, place %q", st.squadID, st.place)
	}
	for dir, want := range map[string]bool{"/x/blog": true, "/x/blog/a": true, "/x/blog-old": false, "/x": false, `C:\w\blog`: false} {
		if lgUnder(dir, "/x/blog") != want {
			t.Errorf("lgUnder(%q) = %v", dir, !want)
		}
	}
	if !lgUnder(`C:\w\blog\a`, `C:\w\blog`) || lgUnder("/x", "") {
		t.Error("lgUnder: windows or empty root")
	}
}

// TestLegionAssembleAndDeploy: the empty page assembles the project's
// squad in one click, shows it (scaffold bar, members, objectives,
// orders), and Deploy opens the commander's chat; a
// legion_changed event then shows the operation.
func TestLegionAssembleAndDeploy(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	chIsolateLocal(t)
	fs := &lgFakeServer{bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(fs)
	defer srv.Close()

	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sb.workspaces = []api.Workspace{{ID: "p1", Path: "/x/alma", Name: "alma"}}
	a.lg().place = "p1"
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(1100).Background(p.Background).Children(func() {
			a.lgPage(c, p)
		})
	}, 900, 1100)
	tt.SetScale(2)
	run := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s\n%s", what, strings.Join(tt.Texts(), "\n"))
			case <-time.After(5 * time.Millisecond):
			}
			tt.Frame()
		}
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
		}
	}
	tt.Frame()
	run("the empty page", func() bool { return tt.HasText("Assemble a squad") })
	if !tt.HasText("alma") {
		t.Fatalf("the project is not shown:\n%s", strings.Join(tt.Texts(), "\n"))
	}
	shot("legion-empty.png")

	if err := tt.Click("Assemble"); err != nil {
		t.Fatal(err)
	}
	run("the scaffold", func() bool { return a.lg().squadID == "sq1" && tt.HasText("Ada") && tt.HasText("Standing orders") })
	fs.mu.Lock()
	sb := fs.bodies["/api/legion/scaffold"]
	fs.mu.Unlock()
	if sb["projectId"] != "p1" || sb["template"] != "standard" {
		t.Fatalf("scaffold body = %v", sb)
	}
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"Assembled from alma", "Standard", "Undo", "Pincer", "Commander", "Engineer", "Reviewer",
		"Claude Code · opus", "go test ./...", "desktop-native/", "Budget", "Time limit", "A worktree each", "Formation", "new"} {
		if !strings.Contains(texts, want) {
			t.Errorf("missing %q in\n%s", want, texts)
		}
	}
	shot("legion-squad.png")

	// Deploy: the task, then the commander's chat.
	if err := tt.Click("Deploy"); err != nil {
		t.Fatal(err)
	}
	run("the deploy dialog", func() bool { return a.lg().deploy.open && tt.HasText("Deploy alma") && tt.HasText("/x/alma") })
	// What is written stays through a closed dialog (X: @KoKoQwQ46), for
	// this squad only, and typing goes on at its end.
	st := a.lg()
	draft := func() string { v, _ := cvLocalGet(lgDraftKey(st.host, "sq1")); return v }
	tt.Type("Ship offline")
	tt.Frame()
	if got := draft(); got != "Ship offline" {
		t.Fatalf("kept draft = %q", got)
	}
	tt.Key(0, ui.KeyEscape)
	fade := func() { tt.Frame(); tt.Advance(400 * time.Millisecond); tt.Frame() }
	fade()
	run("the dialog gone", func() bool { return !st.deploy.open && !tt.HasText("Deploy alma") })
	st.lgOpenDeploy("another squad")
	if st.deploy.task != "" {
		t.Fatalf("another squad's dialog opened with %q", st.deploy.task)
	}
	st.deploy.open = false
	fade()
	run("the dialog gone again", func() bool { return !tt.HasText("Deploy alma") })
	if err := tt.Click("Deploy"); err != nil {
		t.Fatal(err)
	}
	run("the draft back", func() bool { return st.deploy.open && st.deploy.task == "Ship offline" })
	tt.Type(" mode")
	tt.Frame()
	if st.deploy.task != "Ship offline mode" || draft() != "Ship offline mode" {
		t.Fatalf("typed on: task %q, kept %q", st.deploy.task, draft())
	}
	shot("legion-deploy.png")
	st.deploy.task = strings.TrimSpace(strings.Repeat("Ship offline mode for the iOS app, with every screen that can be read without a network.\n", 30))
	tt.Frame()
	tt.Frame()
	shot("legion-deploy-long.png")
	if r, ok := tt.Find("Cancel"); !ok || r.Y+r.H > 1100 {
		t.Fatalf("a long task pushed the buttons out: %v %v", r, ok)
	}
	st.deploy.task = "Ship offline mode"
	tt.Frame()
	tt.Frame()
	btns := tt.FindAll("Deploy")
	if len(btns) < 2 {
		t.Fatalf("Deploy buttons: %v", btns)
	}
	r := btns[len(btns)-1]
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	run("the commander's chat", func() bool { return a.cvRoute() == "t9" })
	fs.mu.Lock()
	db := fs.bodies["/api/legion/deploy"]
	fs.mu.Unlock()
	if db["squad"] != "sq1" || db["task"] != "Ship offline mode" {
		t.Fatalf("deploy body = %v", db)
	}
	if got := draft(); got != "" || st.deploy.task != "" {
		t.Fatalf("a sent task is still kept: %q, %q", got, st.deploy.task)
	}

	// Back on the page, an event shows the operation.
	a.navigate(lgRoute)
	a.lgOnEvent(api.Event{Type: "legion_changed"})
	run("the operation", func() bool { return tt.HasText("Open commander") })
	if !tt.HasText("Ship offline mode") || tt.HasText("Undo") {
		t.Fatalf("operation banner:\n%s", strings.Join(tt.Texts(), "\n"))
	}
	shot("legion-op.png")
}

// An older server without /api/legion hides Legion instead of erroring.
func TestLegionUnsupported(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	a := New()
	defer a.cancel()
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.lgFetch()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
	}
	if st := a.lg(); !st.unsupported || st.err != "" {
		t.Fatalf("unsupported=%v err=%q", st.unsupported, st.err)
	}
}

func TestLegionOpenLead(t *testing.T) {
	a := New()
	defer a.cancel()
	a.lgOpenLead("alma:t42")
	if a.cvRoute() != "t42" {
		t.Fatalf("route = %q", a.cvRoute())
	}
}

// With no project yet, the empty page says to add one and gives the button
// for it (Discord: Ray).
func TestLegionNoProjectOffersAddProject(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	srv := httptest.NewServer(&lgFakeServer{bodies: map[string]map[string]any{}})
	defer srv.Close()
	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sb.workspaces = []api.Workspace{{ID: "d", Path: "/x", Name: "Default", IsDefault: true}}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(700).Background(p.Background).Children(func() {
			a.lgPage(c, p)
		})
	}, 900, 700)
	deadline := time.After(5 * time.Second)
	for !tt.HasText("Add a project first; a squad works in its folder.") {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatalf("no empty page:\n%s", strings.Join(tt.Texts(), "\n"))
		case <-time.After(5 * time.Millisecond):
		}
		tt.Frame()
	}
	if !tt.HasText("Add project") {
		t.Fatalf("no Add Project button:\n%s", strings.Join(tt.Texts(), "\n"))
	}
}
