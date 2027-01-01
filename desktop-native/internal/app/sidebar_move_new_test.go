package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// mvNewServer is a server that creates projects (a path already one gets
// the 409), lists them and records each thread PUT.
func mvNewServer(t *testing.T, a *App, existing []api.Workspace) chan mvPut {
	t.Helper()
	puts := make(chan mvPut, 16)
	list := append([]api.Workspace(nil), existing...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/workspaces":
			var m map[string]string
			_ = json.NewDecoder(r.Body).Decode(&m)
			for _, ws := range list {
				if ws.Path == m["path"] {
					w.WriteHeader(409)
					_, _ = w.Write([]byte(`{"error":"Workspace with this path already exists"}`))
					return
				}
			}
			ws := api.Workspace{ID: "ws-new", Path: m["path"], Name: m["name"], ShowInList: true}
			list = append(list, ws)
			_ = json.NewEncoder(w).Encode(ws)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces":
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/threads/"):
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			puts <- mvPut{strings.TrimPrefix(r.URL.Path, "/api/threads/"), m}
			_, _ = w.Write([]byte(`{"id":"x"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	a.client = api.NewClient(srv.URL)
	return puts
}

// TestMoveToNewProject: New project… is in the submenu of a thread in no
// project, and the folder picked becomes a project the thread moves into
// (Lifesign).
func TestMoveToNewProject(t *testing.T) {
	a, _ := mvSeed(t)
	puts := mvNewServer(t, a, a.sb.workspaces)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	mvFrames(tt, 3)
	sub := mvOpenSub(t, tt, a, "Loose chat")
	if r := sub("New project…"); r.H == 0 {
		t.Fatal("no New project… in the submenu")
	}
	a.sb.menu = nil
	a.mvCreateAndMove([]string{"t3"}, "/work/Kiln", "", nil)
	got := mvWait(t, puts)
	if got.id != "t3" || got.body["workspaceId"] != "ws-new" {
		t.Fatalf("PUT %s %v", got.id, got.body)
	}
	if th := a.threadByID("t3"); th.WorkspaceID == nil || *th.WorkspaceID != "ws-new" {
		t.Fatal("the thread did not move here")
	}
	if ws := a.sbWorkspace("ws-new"); ws == nil || ws.Name != "Kiln" {
		t.Fatalf("the new project is not listed: %+v", ws)
	}
}

// TestMoveToNewProjectExisting: a folder that already is a project takes
// the thread as it is.
func TestMoveToNewProjectExisting(t *testing.T) {
	a, _ := mvSeed(t)
	for i := range a.sb.workspaces {
		a.sb.workspaces[i].Path = "/work/" + a.sb.workspaces[i].Name
	}
	puts := mvNewServer(t, a, a.sb.workspaces)
	a.mvCreateAndMove([]string{"t3"}, "/work/Harbor", "", nil)
	got := mvWait(t, puts)
	if got.id != "t3" || got.body["workspaceId"] != "ws-harbor" {
		t.Fatalf("PUT %s %v", got.id, got.body)
	}
	select {
	case p := <-puts:
		t.Fatalf("a second PUT: %v", p)
	case <-time.After(100 * time.Millisecond):
	}
}
