package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestLgFoldersIn(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{
			{ID: "w1", Label: "shop", Folder: "/x/shop"},
			{ID: "w2", Label: "api", Folder: "/x/shop/api"}, // inside a project
			{ID: "w3", Label: "blog", Folder: "/x/blog"},
			{ID: "w4", Label: "blog again", Folder: "/x/blog"},
			{ID: "w5", Label: "home", Folder: "/Users/me"},
			{ID: "w6", Label: "root", Folder: "/"},
			{ID: "w7", Label: "a branch", Folder: "/x/blog-wt", WorktreeOf: "w3"},
			{ID: "w8", Label: "elsewhere", Folder: "/x/far", Machine: "mac2"},
			{ID: "w9", Label: "by its chats"},
			{ID: "w10", Label: "chats all over"},
			{ID: "w11", Label: "drive", Folder: `C:\`},
		},
		Panes: []herdr.Pane{
			{ID: "p1", WorkspaceID: "w9", Cwd: "/x/notes"}, {ID: "p2", WorkspaceID: "w9", Cwd: "/x/notes"},
			{ID: "p3", WorkspaceID: "w10", Cwd: "/x/a"}, {ID: "p4", WorkspaceID: "w10", Cwd: "/x/b"},
		},
	}
	var got []string
	for _, w := range lgFoldersIn(snap, []api.Workspace{{ID: "p1", Path: "/x/shop", Name: "shop"}}) {
		if dir, ok := lgFolderOf(w.ID); !ok || dir != w.Path {
			t.Errorf("%q is not the place of %q", w.ID, w.Path)
		}
		got = append(got, w.Name+"="+w.Path)
	}
	if g := strings.Join(got, " | "); g != "blog=/x/blog | by its chats=/x/notes" {
		t.Fatal(g)
	}
}

// lgPlacesServer has one project, and agents at work in a folder that is
// none.
type lgPlacesServer struct {
	mu     sync.Mutex
	calls  []string // the POSTs, in order
	bodies map[string]map[string]any
	ws     []api.Workspace
	squads []map[string]any
	known  bool // the folder is a project the list leaves out
}

func (f *lgPlacesServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws/herdr" {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for _, v := range []any{map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": map[string]any{
			"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "blog", "folder": "/x/blog"}},
			"tabs":       []any{map[string]any{"tab_id": "t1", "workspace_id": "w1"}},
			"panes":      []any{map[string]any{"pane_id": "p1", "tab_id": "t1", "workspace_id": "w1", "cwd": "/x/blog/posts", "agent": "claude"}},
		}}} {
			b, _ := json.Marshal(v)
			_ = c.Write(r.Context(), websocket.MessageText, b)
		}
		_, _, _ = c.Read(r.Context())
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.calls = append(f.calls, r.URL.Path)
		f.bodies[r.URL.Path] = body
	}
	switch r.URL.Path {
	case "/api/herdr/info":
		_, _ = w.Write([]byte(`{"online":true}`))
	case "/api/workspaces":
		if r.Method != http.MethodPost {
			_ = json.NewEncoder(w).Encode(f.ws)
			return
		}
		if f.known {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"Workspace with this path already exists"}`))
			return
		}
		ws := api.Workspace{ID: "p2", Path: body["path"].(string), Name: body["name"].(string)}
		f.ws = append(f.ws, ws)
		_ = json.NewEncoder(w).Encode(ws)
	case "/api/legion/squads":
		_ = json.NewEncoder(w).Encode(map[string]any{"squads": f.squads})
	case "/api/legion/roster":
		_, _ = w.Write([]byte(`{"units":[]}`))
	case "/api/legion/scaffold":
		var s map[string]any
		_ = json.Unmarshal([]byte(lgFakeSquad), &s)
		s["name"], s["cwd"], s["projectId"] = "blog", "/x/blog", body["projectId"]
		f.squads = []map[string]any{s}
		_ = json.NewEncoder(w).Encode(s)
	default:
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

// TestLegionAtAnAgentsWorkspace: a workspace made on the agents' side is no
// project. The page opened from a chat in it is for its folder, not for some
// other project, and assembling adds the folder as a project first (X:
// @Gordo_Cheung).
func TestLegionAtAnAgentsWorkspace(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		fs := &lgPlacesServer{bodies: map[string]map[string]any{}, known: known, ws: []api.Workspace{{ID: "p1", Path: "/x/shop", Name: "shop"}}}
		srv := httptest.NewServer(fs)
		defer srv.Close()
		a := New()
		defer a.cancel()
		posted := make(chan func(), 128)
		a.post = func(fn func()) { posted <- fn }
		a.client = api.NewClient(srv.URL)
		a.sb.workspaces = fs.ws[:1:1]
		reg := herdr.NewRegistry(srv.URL, nil, nil)
		reg.Refresh()
		defer reg.Close()
		a.hds.reg, a.hds.watched = reg, map[string]bool{}
		reg.Store(herdr.LocalHostID).Start()

		p := theme.Light()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Width(900).Height(900).Background(p.Background).Children(func() { a.lgPage(c, p) })
		}, 900, 900)
		a.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p1"))
		lgRunUntil(t, tt, posted, "the agents", func() bool { return len(a.lgFolders()) == 1 })
		a.lgOpen()
		if st := a.lg(); st.place != lgFolderID+"/x/blog" {
			t.Fatalf("opened at %q", st.place)
		}
		lgRunUntil(t, tt, posted, "the empty page", func() bool { return tt.HasText("Assemble a squad") })
		if !tt.HasText("blog") || tt.HasText("shop") {
			t.Fatalf("not at the agents' folder:\n%s", strings.Join(tt.Texts(), "\n"))
		}
		// Both are to be had, and another can be added.
		if err := tt.Click("Project"); err != nil {
			t.Fatal(err)
		}
		lgRunUntil(t, tt, posted, "the places", func() bool { return tt.HasText("shop") && tt.HasText("Add Project") })
		artThumbShot(t, tt, "legion-places")
		if err := tt.Click("shop"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(400 * time.Millisecond) // the menu is gone
		if tt.Frame(); a.lgPlace().ID != "p1" {
			t.Fatalf("picked %q", a.lgPlace().ID)
		}
		a.lg().place = lgFolderID + "/x/blog"
		tt.Frame()
		if err := tt.Click("Assemble"); err != nil {
			t.Fatal(err)
		}
		lgRunUntil(t, tt, posted, "the squad", func() bool { return a.lg().squadID == "sq1" })
		fs.mu.Lock()
		calls, sent, made := strings.Join(fs.calls, " "), fs.bodies["/api/legion/scaffold"], fs.bodies["/api/workspaces"]
		fs.mu.Unlock()
		if calls != "/api/workspaces /api/legion/scaffold" || made["path"] != "/x/blog" || made["name"] != "blog" {
			t.Fatalf("known %v: calls %s, project %v", known, calls, made)
		}
		if known && (sent["cwd"] != "/x/blog" || sent["projectId"] != nil) {
			t.Fatalf("a folder known there: %v", sent)
		}
		if !known && (sent["projectId"] != "p2" || a.lg().place != "p2") {
			t.Fatalf("scaffold %v, place %q", sent, a.lg().place)
		}
	}
}
