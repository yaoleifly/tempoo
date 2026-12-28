package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdsEmptyPageFake(t *testing.T, online bool, snapshot map[string]any) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			_ = json.NewEncoder(w).Encode(map[string]any{"online": online})
		case strings.HasSuffix(r.URL.Path, "/agents"):
			_ = json.NewEncoder(w).Encode(map[string]any{"installed": []any{"claude"}, "installable": []any{"claude"}})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []any{}, "tabs": []any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(v any) {
			b, _ := json.Marshal(v)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		send(map[string]any{"type": "herdr", "online": online})
		if snapshot != nil {
			send(map[string]any{"type": "snapshot", "snapshot": snapshot})
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func hdsEmptyPageApp(t *testing.T, srv *httptest.Server) *App {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	t.Cleanup(a.Close)
	a.settingsTree = map[string]any{}
	reg := herdr.NewRegistry(srv.URL, nil, nil)
	reg.Refresh()
	t.Cleanup(reg.Close)
	a.hds.reg, a.hds.watched = reg, map[string]bool{}
	a.navigate("/agents")
	return a
}

func hdsEmptyWait(t *testing.T, a *App, ok func(hdsSel) bool) hdsSel {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sel := a.hdsSelected(); ok(sel) {
			return sel
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("herdr store did not reach the expected state")
	return hdsSel{}
}

func hdsEmptyRenderPage(a *App) *ui.Tester {
	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.Light()
		ui.Column(c).Fill().Background(p.Background).Children(func() { a.hdsPage(c, p) })
	}, 900, 600)
	tt.Frame()
	return tt
}

func TestHdsPageNoWorkspaces(t *testing.T) {
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version": "1", "workspaces": []any{}, "tabs": []any{}, "panes": []any{},
	})
	a := hdsEmptyPageApp(t, srv)
	hdsEmptyWait(t, a, func(sel hdsSel) bool { return sel.Store != nil && sel.State.Live && sel.State.HerdrOnline })
	tt := hdsEmptyRenderPage(a)
	texts := strings.Join(tt.Texts(), " | ")
	if !tt.HasText("No workspaces yet") || !tt.HasText("Create a workspace for a folder first, then start an agent in it.") {
		t.Fatalf("right pane no-workspace guidance missing: %s", texts)
	}
	if tt.HasText("No agents yet") {
		t.Fatalf("right pane showed no-agents guidance with zero workspaces: %s", texts)
	}
	if _, ok := tt.Find("New workspace…"); !ok {
		t.Fatalf("right pane has no New workspace button: %s", texts)
	}
	if err := tt.Click("New workspace…"); err != nil {
		t.Fatalf("click New workspace: %v", err)
	}
	tt.Frame()
	if !a.hds.newWs {
		t.Fatal("New workspace button did not open the dialog")
	}
}

func TestHdsPageNoAgentsWithWorkspace(t *testing.T) {
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version":    "1",
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "alma", "tab_count": 0}},
		"tabs":       []any{},
		"panes":      []any{},
	})
	a := hdsEmptyPageApp(t, srv)
	hdsEmptyWait(t, a, func(sel hdsSel) bool { return sel.Store != nil && sel.State.Live && sel.State.HerdrOnline })
	tt := hdsEmptyRenderPage(a)
	texts := strings.Join(tt.Texts(), " | ")
	if !tt.HasText("No agents yet") || !tt.HasText("Start one in a workspace with the new-tab button at the top of the sidebar.") {
		t.Fatalf("right pane no-agents guidance missing: %s", texts)
	}
	if tt.HasText("No workspaces yet") {
		t.Fatalf("right pane showed no-workspace guidance with a workspace: %s", texts)
	}
	if _, ok := tt.Find("New workspace…"); ok {
		t.Fatalf("right pane offered New workspace with a workspace present: %s", texts)
	}
}

func TestHdsPageEmptyStatesUnchanged(t *testing.T) {
	t.Run("connecting", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		tt := hdsEmptyRenderPage(a)
		if !tt.HasText("Connecting…") {
			t.Fatalf("connecting state: %v", tt.Texts())
		}
	})

	t.Run("offline", func(t *testing.T) {
		srv := hdsEmptyPageFake(t, false, nil)
		a := hdsEmptyPageApp(t, srv)
		hdsEmptyWait(t, a, func(sel hdsSel) bool {
			return sel.Store != nil && sel.State.Connected && sel.State.Live && !sel.State.HerdrOnline
		})
		tt := hdsEmptyRenderPage(a)
		texts := strings.Join(tt.Texts(), " | ")
		if !tt.HasText("Agents on") || !tt.HasText("Pick an agent in the sidebar to chat with it or see its screen.") {
			t.Fatalf("offline state changed: %s", texts)
		}
		if tt.HasText("No workspaces yet") || tt.HasText("No agents yet") {
			t.Fatalf("offline state showed workspace/agent guidance: %s", texts)
		}
	})

	t.Run("sidebar unreachable", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		sel := hdsSel{
			Host:  &herdr.Host{ID: herdr.LocalHostID, Status: &herdr.TunnelStatus{State: herdr.TunnelError, Error: "connection refused"}},
			State: herdr.State{Available: herdr.AvailUnknown},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			p := theme.Light()
			ui.Column(c).Width(260).Children(func() { a.hdsList(c, p, sel) })
		}, 280, 300)
		tt.Frame()
		if !tt.HasText("Can't reach") || !tt.HasText("connection refused") {
			t.Fatalf("unreachable sidebar state changed: %v", tt.Texts())
		}
	})

	t.Run("sidebar offline", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		sel := hdsSel{
			Host:  &herdr.Host{ID: herdr.LocalHostID},
			Store: herdr.NewStore(herdr.BackendFor(herdr.LocalHostID, "http://127.0.0.1:1", "")),
			State: herdr.State{Available: herdr.AvailYes, HerdrOnline: false, OfflineReason: "stopped"},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			p := theme.Light()
			ui.Column(c).Width(260).Children(func() { a.hdsList(c, p, sel) })
		}, 280, 300)
		tt.Frame()
		if !tt.HasText("herdr isn't running") || !tt.HasText("Start herdr on that computer and its agents show up here. stopped.") {
			t.Fatalf("offline sidebar state changed: %v", tt.Texts())
		}
	})

	t.Run("sidebar no workspaces", func(t *testing.T) {
		t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
		a := New()
		t.Cleanup(a.Close)
		sel := hdsSel{
			Host:  &herdr.Host{ID: herdr.LocalHostID},
			Store: herdr.NewStore(herdr.BackendFor(herdr.LocalHostID, "http://127.0.0.1:1", "")),
			State: herdr.State{Available: herdr.AvailYes, HerdrOnline: true, Live: true},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			p := theme.Light()
			ui.Column(c).Width(260).Children(func() { a.hdsList(c, p, sel) })
		}, 280, 300)
		tt.Frame()
		if !tt.HasText("No workspaces yet") || !tt.HasText("Create a workspace for a folder first, then start an agent in it.") {
			t.Fatalf("sidebar no-workspace guidance: %v", tt.Texts())
		}
		if err := tt.Click("New workspace…"); err != nil {
			t.Fatalf("click sidebar New workspace: %v", err)
		}
		tt.Frame()
		if !a.hds.newWs {
			t.Fatal("sidebar New workspace button did not open the dialog")
		}
	})
}
