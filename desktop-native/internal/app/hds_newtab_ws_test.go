package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Where a new chat starts, for the pen, its menu and ⌘N alike. With every
// workspace shown it is the open chat's (a WSL one's lists the agents
// installed there, not Windows': Discord: jym), one not sent yet and one
// just opened included; with none open the one last open, and only then the
// list's first.
func TestHdsNewTabWs(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	sel := hdsSel{Host: &herdr.Host{ID: herdr.LocalHostID, Label: "This computer"}, State: herdr.State{Connected: true, HerdrOnline: true, Snapshot: herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w1", Label: "win"}, {ID: "w2", Label: "wsl"}, {ID: "w3", Label: "docs"}},
		Panes:      []herdr.Pane{{ID: "p1", WorkspaceID: "w1"}, {ID: "p2", WorkspaceID: "w2"}, {ID: "p3", WorkspaceID: "w3"}},
	}}}
	snap := sel.State.Snapshot
	open := func(pane string) { a.navigate(herdr.PaneRoute(herdr.LocalHostID, pane)) }
	want := func(when, id string) {
		t.Helper()
		if w := a.hdsNewTabWs(sel); w == nil || w.ID != id {
			t.Errorf("%s: %+v, want %s", when, w, id)
		}
	}

	open("gone")
	want("nothing opened yet", a.hdsSortedSpaces(sel)[0].ID)
	open("p2")
	want("a chat in w2 open", "w2")

	// Not sent yet, so not in the snapshot: a second new chat goes beside
	// the first, not to the list's first workspace.
	a.hds.creating = &hdsCreating{id: "new-1", host: herdr.LocalHostID, ws: snap.Workspaces[2], lazy: true}
	open("new-1")
	want("a new chat in w3, not sent", "w3")
	a.hds.creating = nil

	a.hds.fresh, a.hds.freshHost, a.hds.freshUntil = herdr.Pane{ID: "p9", WorkspaceID: "w3"}, herdr.LocalHostID, time.Now().Add(time.Minute)
	open("p9")
	want("a tab just opened in w3", "w3")

	a.hdsNoteShown(herdr.LocalHostID, snap, &snap.Panes[1])
	open("gone")
	want("none open, w2 the last", "w2")

	if w := a.hdsNewTabWs(hdsSel{Host: sel.Host}); w != nil {
		t.Errorf("no workspaces: %v", w)
	}
}

func TestHdsRecentFoldersPrefersWorkspaceRoot(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{
			{ID: "hc:sp1", Label: "project", Folder: "/Users/me/project"},
			{ID: "w-legacy", Label: "legacy"},
		},
		Panes: []herdr.Pane{
			{ID: "hc:p1", WorkspaceID: "hc:sp1", Cwd: "/Users/me/project/output"},
			{ID: "p-leg", WorkspaceID: "w-legacy", Cwd: "/Users/me/legacy"},
		},
	}
	got := hdsRecentFolders(snap)
	if len(got) != 2 || got[0] != "/Users/me/legacy" || got[1] != "/Users/me/project" {
		t.Fatalf("recent folders = %v, want [/Users/me/legacy /Users/me/project]", got)
	}
}

// Creating a new terminal or agent tab uses the workspace's configured folder
// instead of a child process's transient pane cwd, and follows an explicit
// workspace folder edit (Discord: humorce).
func TestHdsNewTabUsesAnchoredWorkspaceFolder(t *testing.T) {
	gotCwd := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Method == "tab.create" {
			cwd, _ := body.Params["cwd"].(string)
			gotCwd <- cwd
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"tab":{"tab_id":"hc:tb2"},"root_pane":{"pane_id":"hc:p2"}}}`))
	}))
	defer srv.Close()

	a := New()
	a.ctx = context.Background()
	st := herdr.NewStore(herdr.BackendFor(herdr.LocalHostID, srv.URL, ""))
	host := &herdr.Host{ID: herdr.LocalHostID, Label: "This computer"}
	makeSel := func(folder string) hdsSel {
		snap := herdr.Snapshot{
			Workspaces: []herdr.Workspace{{ID: "hc:sp1", Label: "project", Folder: folder}},
			Tabs:       []herdr.Tab{{ID: "hc:tb1", WorkspaceID: "hc:sp1", Number: 1}},
			Panes:      []herdr.Pane{{ID: "hc:p1", TabID: "hc:tb1", WorkspaceID: "hc:sp1", Cwd: "/Users/me/project/output"}},
		}
		return hdsSel{Host: host, Store: st, State: herdr.State{Connected: true, HerdrOnline: true, Snapshot: snap}}
	}

	// 1. Agent tab defaults to /Users/me/project (not drifted /Users/me/project/output).
	sel := makeSel("/Users/me/project")
	a.hdsNewTab(sel, sel.State.Snapshot.Workspaces[0], herdr.AgentKind("claude"))
	if a.hds.creating == nil || a.hds.creating.cwd != "/Users/me/project" {
		t.Fatalf("agent tab creating cwd = %+v, want /Users/me/project", a.hds.creating)
	}
	a.hds.creating = nil

	// 2. Terminal tab sends tab.create with cwd=/Users/me/project.
	a.hdsNewTab(sel, sel.State.Snapshot.Workspaces[0], "")
	select {
	case cwd := <-gotCwd:
		if cwd != "/Users/me/project" {
			t.Fatalf("terminal tab.create cwd = %q, want /Users/me/project", cwd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for terminal tab.create")
	}
	a.hds.starting = false

	// 3. After editing the workspace's folder explicitly, both agent and terminal tabs follow it.
	edited := makeSel("/Users/me/project-v2")
	a.hdsNewTab(edited, edited.State.Snapshot.Workspaces[0], herdr.AgentKind("claude"))
	if a.hds.creating == nil || a.hds.creating.cwd != "/Users/me/project-v2" {
		t.Fatalf("edited agent tab creating cwd = %+v, want /Users/me/project-v2", a.hds.creating)
	}
	a.hds.creating = nil

	a.hdsNewTab(edited, edited.State.Snapshot.Workspaces[0], "")
	select {
	case cwd := <-gotCwd:
		if cwd != "/Users/me/project-v2" {
			t.Fatalf("edited terminal tab.create cwd = %q, want /Users/me/project-v2", cwd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for edited terminal tab.create")
	}
}

// Settings opens this computer's when the herdr side shows it, or the
// window isn't on the herdr side.
func TestSettingsAppLocal(t *testing.T) {
	a := New()
	if a.settingsApp() != a {
		t.Error("no herdr side: not this computer's Settings")
	}
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	a.navigate("/agents")
	if a.settingsApp() != a {
		t.Error("herdr side on this computer: not this computer's Settings")
	}
}
