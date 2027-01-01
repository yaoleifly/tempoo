package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func updRestoreTestEnv(t *testing.T) (setNow func(time.Time)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "ui-prefs.json"))

	prevLocal := cvLocalPath
	cvLocalPath = func() string { return filepath.Join(dir, "native-local-storage.json") }
	cvLocal.mu.Lock()
	cvLocal.loaded, cvLocal.from = false, ""
	cvLocal.mu.Unlock()

	prevNow := updRestoreNow
	prevAuto := updRestoreAuto
	prevTimeout := updRestoreWaitTimeout
	prevArgs := menusArgs
	prevWd := openPathWorkDir
	prevScope, prevScopeLoaded := ux39Scope, ux39Loaded
	prevSpace, prevSpaceLoaded := ux72Active, ux72Loaded

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	updRestoreNow = func() time.Time { return now }
	updRestoreAuto = func() bool { return true }
	updRestoreWaitTimeout = 5 * time.Second
	menusArgs = func() []string { return nil }
	openPathWorkDir = func() (string, error) { return dir, nil }
	ux39Scope, ux39Loaded = "", false
	ux72Active, ux72Loaded = "", false

	t.Cleanup(func() {
		cvLocalPath = prevLocal
		cvLocal.mu.Lock()
		cvLocal.loaded, cvLocal.from = false, ""
		cvLocal.mu.Unlock()
		updRestoreNow = prevNow
		updRestoreAuto = prevAuto
		updRestoreWaitTimeout = prevTimeout
		menusArgs = prevArgs
		openPathWorkDir = prevWd
		ux39Scope, ux39Loaded = prevScope, prevScopeLoaded
		ux72Active, ux72Loaded = prevSpace, prevSpaceLoaded
	})
	return func(next time.Time) { now = next }
}

type updTestRemote struct {
	base  string
	hosts []herdr.RemoteHost
}

func (r updTestRemote) Base() string { return r.base }
func (r updTestRemote) Info() (string, bool, []herdr.RemoteHost, error) {
	return "tok", true, r.hosts, nil
}
func (updTestRemote) Status(string) (herdr.TunnelStatus, error) {
	return herdr.TunnelStatus{State: herdr.TunnelReady, Route: "direct"}, nil
}
func (updTestRemote) Connect(string) error   { return nil }
func (updTestRemote) Reconnect(string) error { return nil }

func updTestHerdrServer(t *testing.T, frames func(path string) []map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ws/herdr") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			for _, msg := range frames(r.URL.Path) {
				b, _ := json.Marshal(msg)
				if err := c.Write(ctx, websocket.MessageText, b); err != nil {
					return
				}
			}
			for {
				if _, _, err := c.Read(ctx); err != nil {
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/api/herdr/info") {
			_, _ = w.Write([]byte(`{"online":true}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func updWaitFor(t *testing.T, what string, drain func(), pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if drain != nil {
			drain()
		}
		if pred() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func updNewQueueApp(t *testing.T) (*App, func()) {
	t.Helper()
	a := New()
	t.Cleanup(a.Close)
	q := make(chan func(), 256)
	a.post = func(fn func()) {
		select {
		case q <- fn:
		default:
		}
	}
	drain := func() {
		for {
			select {
			case fn := <-q:
				fn()
			default:
				return
			}
		}
	}
	return a, drain
}

func TestUpdRestoreAlmaThreadAndPanels(t *testing.T) {
	updRestoreTestEnv(t)

	wsID := "ws-alpha"
	before := New()
	t.Cleanup(before.Close)
	before.sidebarMode = "project"
	before.sidebarShown = false
	before.threads = []api.Thread{{ID: "t1", Title: "First"}, {ID: "t2", Title: "Target", WorkspaceID: &wsID}}
	before.threadsReady = true
	before.sb.workspaces = []api.Workspace{{ID: wsID, Name: "Alpha", Path: "/tmp/alpha"}}
	before.ux39Set(wsID)
	before.cvEnter("t2")
	before.leadHub().panelRef = "alma:t2"
	before.artS().open = true
	before.artS().tab = artTabDiff

	before.updSaveRestore()

	// Fresh launch: restore waits until threads have loaded, then restores
	// thread, sidebar visibility, project scope, collapsed project expansion,
	// Lead panel, and Artifacts dock.
	after, drain := updNewQueueApp(t)
	after.sb.workspaces = []api.Workspace{{ID: wsID, Name: "Alpha", Path: "/tmp/alpha"}}
	after.sb.projCollapsed = map[string]bool{wsID: true}
	after.updRestoreArm()
	drain()

	if after.current != "" {
		t.Fatalf("restored before threadsReady: current=%q", after.current)
	}
	if after.updRestore.pending == nil {
		t.Fatal("expected pending restore while waiting for threads")
	}
	if after.sidebarShown {
		t.Fatal("sidebarShown should be restored from snapshot")
	}
	if after.sidebarMode != "project" {
		t.Fatalf("sidebarMode = %q, want project", after.sidebarMode)
	}

	// Backend delivers threads list.
	after.threads = []api.Thread{{ID: "t1", Title: "First"}, {ID: "t2", Title: "Target", WorkspaceID: &wsID}}
	after.threadsReady = true
	after.updRestoreStep()
	drain()

	if after.current != "t2" {
		t.Fatalf("current = %q, want t2", after.current)
	}
	if after.updRestore.pending != nil {
		t.Fatal("pending restore not cleared after completion")
	}
	if after.sb.projCollapsed[wsID] {
		t.Fatal("collapsed workspace containing restored thread was not expanded")
	}
	if after.leadHub().panelBack != "alma:t2" {
		t.Fatalf("lead panelBack = %q, want alma:t2", after.leadHub().panelBack)
	}
	if s := after.artS(); !s.open || s.tab != artTabDiff {
		t.Fatalf("dock state = open:%v tab:%q, want open:true tab:%q", s.open, s.tab, artTabDiff)
	}
	if scope, _ := after.nwScopeGet(); scope != wsID {
		t.Fatalf("project scope = %q, want %q", scope, wsID)
	}

	// Consume-once: a subsequent launch must NOT restore again.
	third, drain3 := updNewQueueApp(t)
	third.threads = []api.Thread{{ID: "t2", Title: "Target"}}
	third.threadsReady = true
	third.updRestoreArm()
	drain3()
	if third.current != "" {
		t.Fatalf("second launch restored again: current=%q", third.current)
	}
}

func TestUpdRestoreRemoteAlmaThread(t *testing.T) {
	updRestoreTestEnv(t)

	// Capture while viewing a remote computer's Alma thread.
	before := New()
	t.Cleanup(before.Close)
	before.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", updTestRemote{
		base:  "http://127.0.0.1:1",
		hosts: []herdr.RemoteHost{{ID: "mini", Label: "Mac Mini"}},
	}, hdsPrefs{})
	t.Cleanup(before.hds.reg.Close)
	before.hds.reg.Refresh()
	before.rc.loaded = true
	before.rc.sel = "mini"
	kBefore := New()
	t.Cleanup(kBefore.Close)
	kBefore.rc.parent, kBefore.rc.host = before, "mini"
	kBefore.connected, kBefore.threadsReady = true, true
	kBefore.threads = []api.Thread{{ID: "rt-1", Title: "Remote Chat"}}
	kBefore.cvEnter("rt-1")
	before.rc.kids = map[string]*App{"mini": kBefore}

	before.updSaveRestore()

	// Next launch: remote child is not ready at first, then connects and loads threads.
	after, drain := updNewQueueApp(t)
	after.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", updTestRemote{
		base:  "http://127.0.0.1:1",
		hosts: []herdr.RemoteHost{{ID: "mini", Label: "Mac Mini"}},
	}, hdsPrefs{})
	t.Cleanup(after.hds.reg.Close)
	after.hds.reg.Refresh()
	kAfter := New()
	t.Cleanup(kAfter.Close)
	kAfter.rc.parent, kAfter.rc.host = after, "mini"
	after.rc.kids = map[string]*App{"mini": kAfter}

	after.updRestoreArm()
	drain()
	if after.updRestore.pending == nil || kAfter.current != "" {
		t.Fatalf("restored before remote chat became ready: pending=%v current=%q", after.updRestore.pending, kAfter.current)
	}

	kAfter.connected = true
	kAfter.threadsReady = true
	kAfter.threads = []api.Thread{{ID: "rt-1", Title: "Remote Chat"}}
	after.updRestoreStep()
	drain()

	if after.rc.sel != "mini" {
		t.Fatalf("rc.sel = %q, want mini", after.rc.sel)
	}
	if kAfter.current != "rt-1" {
		t.Fatalf("remote child current = %q, want rt-1", kAfter.current)
	}
	if after.updRestore.pending != nil {
		t.Fatal("pending restore not cleared")
	}
}

func TestUpdRestoreHerdrLocalAndRemotePane(t *testing.T) {
	updRestoreTestEnv(t)

	for _, tc := range []struct {
		name   string
		hostID string
		wsID   string
		paneID string
		mode   string
	}{
		{"local", herdr.LocalHostID, "ws-local", "p-local", "screen"},
		{"remote", "mini", "ws-mini", "p-mini", "chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updRestoreTestEnv(t)

			var releaseSnap sync.WaitGroup
			releaseSnap.Add(1)
			var once sync.Once
			release := func() { once.Do(releaseSnap.Done) }
			t.Cleanup(release)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/ws/herdr") {
					c, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer c.CloseNow()
					ctx := r.Context()
					write := func(v any) bool {
						b, _ := json.Marshal(v)
						return c.Write(ctx, websocket.MessageText, b) == nil
					}
					if !write(map[string]any{"type": "herdr", "online": true}) {
						return
					}
					releaseSnap.Wait()
					snap := map[string]any{
						"workspaces": []any{
							map[string]any{"workspace_id": tc.wsID, "label": "Proj", "folder": "/tmp/proj"},
							map[string]any{"workspace_id": "ws-other", "label": "Other", "folder": "/tmp/other"},
						},
						"tabs": []any{
							map[string]any{"tab_id": "tab-1", "workspace_id": tc.wsID, "label": "Work"},
						},
						"panes": []any{
							map[string]any{
								"pane_id": tc.paneID, "tab_id": "tab-1", "workspace_id": tc.wsID,
								"cwd": "/tmp/proj", "agent": "claude", "agent_status": "idle",
							},
						},
					}
					if !write(map[string]any{"type": "snapshot", "snapshot": snap}) {
						return
					}
					for {
						if _, _, err := c.Read(ctx); err != nil {
							return
						}
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/api/herdr/info") {
					_, _ = w.Write([]byte(`{"online":true}`))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			t.Cleanup(srv.Close)

			remote := updTestRemote{
				base:  srv.URL,
				hosts: []herdr.RemoteHost{{ID: "mini", Label: "Mac Mini"}},
			}

			// Capture state before restart.
			before, _ := updNewQueueApp(t)
			before.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
			before.hds.reg = herdr.NewRegistry(srv.URL, remote, hdsPrefs{})
			t.Cleanup(before.hds.reg.Close)
			before.hds.reg.Refresh()
			before.hds.watched = map[string]bool{}
			before.hds.reg.Select(tc.hostID)
			before.hdsSetProject(tc.hostID, tc.wsID)
			before.cvEnter(herdr.PaneRoute(tc.hostID, tc.paneID))
			before.hdcSt().panes[tc.hostID+":"+tc.paneID] = &hdcPaneSt{key: tc.hostID + ":" + tc.paneID, mode: tc.mode}
			leadRef := leadHerdrRef(tc.hostID, tc.hostID != herdr.LocalHostID, tc.paneID)
			before.leadHub().panelRef = leadRef
			before.artS().open = true
			before.artS().tab = artTabTerminal

			before.updSaveRestore()

			// Fresh app after update restart.
			after, drain := updNewQueueApp(t)
			after.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
			after.hds.reg = herdr.NewRegistry(srv.URL, remote, hdsPrefs{})
			t.Cleanup(after.hds.reg.Close)
			after.hds.reg.Refresh()
			after.hds.watched = map[string]bool{}
			after.hds.reg.Subscribe(func() { after.update(func() { after.updRestoreStep() }) })

			after.updRestoreArm()
			drain()

			// Snapshot hasn't been released yet -> stays pending and guards hdsPage auto-open.
			if !after.updRestorePendingHerdr() {
				t.Fatal("expected updRestorePendingHerdr() true while waiting for Herdr snapshot")
			}
			if after.cvRoute() != "" {
				t.Fatalf("navigated before Herdr snapshot arrived: route=%q", after.cvRoute())
			}

			// Release the Herdr snapshot; store subscribe wakes updRestoreStep.
			release()
			wantRoute := herdr.PaneRoute(tc.hostID, tc.paneID)
			updWaitFor(t, "herdr pane restore", drain, func() bool {
				return after.updRestore.pending == nil && after.cvRoute() == wantRoute
			})

			if got := after.hds.reg.State().Selected; got != tc.hostID {
				t.Fatalf("selected host = %q, want %q", got, tc.hostID)
			}
			if got := after.hdsProject(tc.hostID); got != tc.wsID {
				t.Fatalf("herdr workspace filter = %q, want %q", got, tc.wsID)
			}
			if after.leadHub().panelBack != leadRef {
				t.Fatalf("lead panelBack = %q, want %q", after.leadHub().panelBack, leadRef)
			}
			after.hdsFollowRoute() // the page's next frame
			after.artThreadSwitch()
			if s := after.artS(); !s.open || s.tab != artTabTerminal {
				t.Fatalf("herdr dock = open:%v tab:%q, want open:true tab:%q", s.open, s.tab, artTabTerminal)
			}

			// Verify restored chat/terminal mode applies cleanly when hdcSync runs.
			sel := &hdcSel{
				HostID:  tc.hostID,
				Remote:  tc.hostID != herdr.LocalHostID,
				Backend: herdr.ChatBackendOf(herdr.BackendFor(tc.hostID, srv.URL, "tok")),
				Pane:    herdr.ChatPane{ID: tc.paneID, Cwd: "/tmp/proj", Agent: "claude"},
			}
			_, ps := after.hdcSync(sel)
			if ps.mode != tc.mode || ps.shown != tc.mode {
				t.Fatalf("pane mode/shown = %q/%q, want %q", ps.mode, ps.shown, tc.mode)
			}
			if after.hdcSt().restoreModeKey != "" {
				t.Fatal("one-shot restoreModeKey was not cleared after hdcSync")
			}
		})
	}

	// Sleeping Herdr pane: restoring saved "screen" mode gracefully yields to chat
	// when the pane has no live PTY after relaunch.
	t.Run("sleeping-pane-skips-screen-mode", func(t *testing.T) {
		updRestoreTestEnv(t)
		a, _ := updNewQueueApp(t)
		hs := a.hdcSt()
		hs.restoreModeKey = herdr.LocalHostID + ":p-sleep"
		hs.restoreMode = "screen"
		sel := &hdcSel{
			HostID:  herdr.LocalHostID,
			Backend: herdr.ChatBackendOf(herdr.BackendFor(herdr.LocalHostID, "http://127.0.0.1:1", "")),
			Pane:    herdr.ChatPane{ID: "p-sleep", Cwd: "/tmp/proj", Agent: "claude", Sleeping: true},
		}
		_, ps := a.hdcSync(sel)
		if ps.mode != "" || ps.shown != "" {
			t.Fatalf("sleeping pane should not restore screen mode: mode=%q shown=%q", ps.mode, ps.shown)
		}
		if hs.restoreModeKey != "" {
			t.Fatal("restoreModeKey was not cleared for sleeping pane")
		}
	})
}

func TestUpdRestoreTeamBoardsLegionAndScreen(t *testing.T) {
	updRestoreTestEnv(t)

	// 1. Team route + active channel + missing channel cleanup.
	t.Run("team", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("/team")
		before.cvTeam().selected = "ch-eng"
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		if after.cvRoute() != "" || after.updRestore.pending == nil {
			t.Fatalf("restored /team before connected: route=%q", after.cvRoute())
		}
		after.connected = true
		after.updRestoreStep()
		drain()
		if after.cvRoute() != "/team" || after.cvTeam().selected != "ch-eng" {
			t.Fatalf("team restore = route:%q selected:%q", after.cvRoute(), after.cvTeam().selected)
		}
		// If channel still exists on server, keep it; if missing, fall back cleanly.
		st := after.cvTeam()
		st.channels = []api.CVTeamChannel{{ThreadID: "ch-general", Name: "general"}}
		after.updRestoreTeamChannelVerify(st)
		if st.selected != "" {
			t.Fatalf("missing team channel was not cleared: %q", st.selected)
		}
	})

	// 2. Boards & Legion routes with active board/squad IDs.
	t.Run("boards", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter(bdRoute)
		before.bdSt().boardID = "board-7"
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.client = api.NewClient("http://127.0.0.1:1")
		after.updRestoreArm()
		drain()
		if after.cvRoute() != bdRoute || after.bdSt().boardID != "board-7" {
			t.Fatalf("boards restore = route:%q board:%q", after.cvRoute(), after.bdSt().boardID)
		}
	})

	t.Run("legion", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter(lgRoute)
		before.lg().squadID = "squad-4"
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.client = api.NewClient("http://127.0.0.1:1")
		after.updRestoreArm()
		drain()
		if after.cvRoute() != lgRoute || after.lg().squadID != "squad-4" {
			t.Fatalf("legion restore = route:%q squad:%q", after.cvRoute(), after.lg().squadID)
		}
	})

	// 3. Remote Desktop screen route.
	t.Run("screen", func(t *testing.T) {
		updRestoreTestEnv(t)
		remote := updTestRemote{base: "http://127.0.0.1:1", hosts: []herdr.RemoteHost{{ID: "mini", Label: "Mac Mini"}}}
		before := New()
		t.Cleanup(before.Close)
		before.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", remote, hdsPrefs{})
		t.Cleanup(before.hds.reg.Close)
		before.hds.reg.Refresh()
		before.cvEnter(herdr.ScreenRoute("mini"))
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", remote, hdsPrefs{})
		t.Cleanup(after.hds.reg.Close)
		after.hds.reg.Refresh()
		after.updRestoreArm()
		drain()
		if after.cvRoute() != herdr.ScreenRoute("mini") || after.hds.reg.State().Selected != "mini" {
			t.Fatalf("screen restore = route:%q host:%q", after.cvRoute(), after.hds.reg.State().Selected)
		}
	})
}

func TestUpdRestoreExpiryAndConsumeOnce(t *testing.T) {
	setNow := updRestoreTestEnv(t)
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	setNow(base)

	a := New()
	t.Cleanup(a.Close)
	a.cvEnter("t-expire")
	a.updSaveRestore()

	// Expired (>10m): ignored and removed from storage.
	setNow(base.Add(updRestoreMaxAge + time.Second))
	if snap, ok := updTakeRestore(); ok || snap != nil {
		t.Fatalf("expected expired restore to be ignored, got %+v", snap)
	}
	if _, exists := cvLocalGet(updRestoreKey); exists {
		t.Fatal("expired restore key was not deleted")
	}

	// Corrupt JSON: ignored and removed.
	cvLocalSet(updRestoreKey, "{broken")
	if snap, ok := updTakeRestore(); ok || snap != nil {
		t.Fatalf("expected corrupt restore to be ignored, got %+v", snap)
	}
	if _, exists := cvLocalGet(updRestoreKey); exists {
		t.Fatal("corrupt restore key was not deleted")
	}

	// Valid snapshot: consumed exactly once.
	setNow(base)
	a.updSaveRestore()
	setNow(base.Add(2 * time.Minute))
	snap, ok := updTakeRestore()
	if !ok || snap == nil || snap.ThreadID != "t-expire" {
		t.Fatalf("first take = (%+v, %v), want t-expire", snap, ok)
	}
	if snap2, ok2 := updTakeRestore(); ok2 || snap2 != nil {
		t.Fatalf("second take should be empty, got (%+v, %v)", snap2, ok2)
	}
}

func TestUpdRestoreUserNavigationCancelsPending(t *testing.T) {
	updRestoreTestEnv(t)

	// Case 1: User clicks another thread before threadsReady resolves.
	t.Run("navigate-thread", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-saved")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		if after.updRestore.pending == nil {
			t.Fatal("expected pending restore")
		}

		// User manually navigates before threads finish loading.
		after.navigate("t-user")
		if after.updRestore.pending != nil {
			t.Fatal("manual navigate did not cancel pending restore")
		}

		after.threads = []api.Thread{{ID: "t-saved"}, {ID: "t-user"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.current != "t-user" {
			t.Fatalf("user was yanked to %q, want t-user", after.current)
		}
	})

	// Case 2: User switches to Herdr before Alma restore resolves.
	t.Run("navigate-agents", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-saved")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		after.navigate("/agents")
		if after.updRestore.pending != nil {
			t.Fatal("switching to /agents did not cancel pending restore")
		}
		after.threads = []api.Thread{{ID: "t-saved"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.cvRoute() != "/agents" {
			t.Fatalf("user was yanked to %q, want /agents", after.cvRoute())
		}
	})

	// Case 3: User starts typing a draft on Home before restore resolves.
	t.Run("typing-home-draft", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-saved")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		after.draft[""] = "New question"
		after.threads = []api.Thread{{ID: "t-saved"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.current != "" || after.updRestore.pending != nil {
			t.Fatalf("draft on Home did not cancel restore: current=%q pending=%v", after.current, after.updRestore.pending)
		}
	})

	// Case 4: Direct openThread (e.g. from Settings memory or Outputs panel) cancels pending restore.
	t.Run("direct-open-thread", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-saved")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		after.openThread("t-direct")
		if after.updRestore.pending != nil {
			t.Fatal("direct openThread did not cancel pending restore")
		}
		after.threads = []api.Thread{{ID: "t-saved"}, {ID: "t-direct"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.current != "t-direct" {
			t.Fatalf("user was yanked to %q, want t-direct", after.current)
		}
	})

	// Case 5: Pending restore expires cleanly after updRestoreWaitTimeout so late backend loads never yank the user.
	t.Run("wait-timeout", func(t *testing.T) {
		setNow := updRestoreTestEnv(t)
		base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		setNow(base)

		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-saved")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		drain()
		if after.updRestore.pending == nil {
			t.Fatal("expected pending restore before timeout")
		}
		setNow(base.Add(updRestoreWaitTimeout + time.Second))
		after.threads = []api.Thread{{ID: "t-saved"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.current != "" || after.updRestore.pending != nil {
			t.Fatalf("timed-out restore still applied: current=%q pending=%v", after.current, after.updRestore.pending)
		}
	})
}

func TestUpdRestoreMissingTargetFallback(t *testing.T) {
	// 1. Deleted Alma thread falls back cleanly to Home.
	t.Run("deleted-alma-thread", func(t *testing.T) {
		updRestoreTestEnv(t)
		before := New()
		t.Cleanup(before.Close)
		before.cvEnter("t-deleted")
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.updRestoreArm()
		after.threads = []api.Thread{{ID: "t-other"}}
		after.threadsReady = true
		after.updRestoreStep()
		drain()
		if after.current != "" || after.updRestore.pending != nil {
			t.Fatalf("missing thread should fall back to Home: current=%q pending=%v", after.current, after.updRestore.pending)
		}
	})

	// 2. Closed Herdr pane falls back cleanly to /agents (keeping valid workspace), not "Pane closed".
	t.Run("closed-herdr-pane", func(t *testing.T) {
		updRestoreTestEnv(t)
		srv := updTestHerdrServer(t, func(string) []map[string]any {
			return []map[string]any{
				{"type": "herdr", "online": true},
				{"type": "snapshot", "snapshot": map[string]any{
					"workspaces": []any{map[string]any{"workspace_id": "ws-1", "label": "Repo", "folder": "/tmp/repo"}},
					"tabs":       []any{map[string]any{"tab_id": "tab-1", "workspace_id": "ws-1", "label": "Other"}},
					"panes":      []any{map[string]any{"pane_id": "p-alive", "tab_id": "tab-1", "workspace_id": "ws-1", "cwd": "/tmp/repo"}},
				}},
			}
		})

		before := New()
		t.Cleanup(before.Close)
		before.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		before.hdsSetProject(herdr.LocalHostID, "ws-1")
		before.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p-closed"))
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		after.hds.reg = herdr.NewRegistry(srv.URL, nil, hdsPrefs{})
		t.Cleanup(after.hds.reg.Close)
		after.hds.reg.Refresh()
		after.hds.watched = map[string]bool{}
		after.hds.reg.Subscribe(func() { after.update(func() { after.updRestoreStep() }) })

		after.updRestoreArm()
		updWaitFor(t, "herdr fallback", drain, func() bool {
			return after.updRestore.pending == nil && after.cvRoute() == "/agents"
		})
		if got := after.hdsProject(herdr.LocalHostID); got != "ws-1" {
			t.Fatalf("fallback workspace = %q, want ws-1", got)
		}
	})

	// 3. Offline Herdr falls back cleanly to /agents instead of hanging.
	t.Run("offline-herdr", func(t *testing.T) {
		updRestoreTestEnv(t)
		srv := updTestHerdrServer(t, func(string) []map[string]any {
			return []map[string]any{{"type": "herdr", "online": false, "reason": "stopped"}}
		})
		before := New()
		t.Cleanup(before.Close)
		before.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		before.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p-any"))
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		after.hds.reg = herdr.NewRegistry(srv.URL, nil, hdsPrefs{})
		t.Cleanup(after.hds.reg.Close)
		after.hds.reg.Refresh()
		after.hds.watched = map[string]bool{}
		after.hds.reg.Subscribe(func() { after.update(func() { after.updRestoreStep() }) })

		after.updRestoreArm()
		updWaitFor(t, "offline herdr fallback", drain, func() bool {
			return after.updRestore.pending == nil && after.cvRoute() == "/agents"
		})
	})

	// 4. Forgotten remote host falls back cleanly.
	t.Run("missing-remote-host", func(t *testing.T) {
		updRestoreTestEnv(t)
		snap := updRestoreSnapshot{
			SavedAt:  updRestoreNow().UnixMilli(),
			Route:    "rt-gone",
			Side:     "alma",
			HostID:   "gone-host",
			ThreadID: "rt-gone",
		}
		b, _ := json.Marshal(snap)
		cvLocalSet(updRestoreKey, string(b))

		after, drain := updNewQueueApp(t)
		after.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", nil, hdsPrefs{})
		t.Cleanup(after.hds.reg.Close)
		after.hds.reg.Refresh()
		after.updRestoreArm()
		drain()
		if after.updRestore.pending != nil || after.current != "" || after.rc.sel != "" {
			t.Fatalf("missing remote host did not fall back cleanly: pending=%v current=%q sel=%q",
				after.updRestore.pending, after.current, after.rc.sel)
		}
	})

	// 5. Host without Herdr (/api/herdr/info not JSON with bool online -> AvailNo) falls back immediately.
	t.Run("herdr-unavailable", func(t *testing.T) {
		updRestoreTestEnv(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}))
		t.Cleanup(srv.Close)

		before := New()
		t.Cleanup(before.Close)
		before.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		before.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p-old"))
		before.updSaveRestore()

		after, drain := updNewQueueApp(t)
		after.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": true, "almaEnabled": true}}
		after.hds.reg = herdr.NewRegistry(srv.URL, nil, hdsPrefs{})
		t.Cleanup(after.hds.reg.Close)
		after.hds.reg.Refresh()
		after.hds.watched = map[string]bool{}
		after.hds.reg.Subscribe(func() { after.update(func() { after.updRestoreStep() }) })

		after.updRestoreArm()
		updWaitFor(t, "herdr AvailNo fallback", drain, func() bool {
			return after.updRestore.pending == nil && after.cvRoute() == "/agents"
		})
	})
}

func TestUpdRestoreMergedHerdrPaneWaitsForSettings(t *testing.T) {
	updRestoreTestEnv(t)

	srv := updTestHerdrServer(t, func(string) []map[string]any {
		return []map[string]any{
			{"type": "herdr", "online": true},
			{"type": "snapshot", "snapshot": map[string]any{
				"workspaces": []any{map[string]any{"workspace_id": "ws-m", "label": "Merged", "folder": "/tmp/merged"}},
				"tabs":       []any{map[string]any{"tab_id": "tab-m", "workspace_id": "ws-m", "label": "Agent"}},
				"panes":      []any{map[string]any{"pane_id": "p-merged", "tab_id": "tab-m", "workspace_id": "ws-m", "cwd": "/tmp/merged", "agent": "claude"}},
			}},
		}
	})

	before := New()
	t.Cleanup(before.Close)
	before.settingsTree = map[string]any{
		"general": map[string]any{"herdrEnabled": true, "almaEnabled": true},
		"ui":      map[string]any{"sidebarMergeAgents": true},
	}
	before.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p-merged"))
	before.hds.mergeStay = true
	before.updSaveRestore()

	// On relaunch, settingsTree has not loaded yet: restore waits so hdsMergeOn() is known.
	after, drain := updNewQueueApp(t)
	after.hds.reg = herdr.NewRegistry(srv.URL, nil, hdsPrefs{})
	t.Cleanup(after.hds.reg.Close)
	after.hds.reg.Refresh()
	after.hds.watched = map[string]bool{}
	after.hds.reg.Subscribe(func() { after.update(func() { after.updRestoreStep() }) })

	after.updRestoreArm()
	drain()
	if after.cvRoute() != "" || after.updRestore.pending == nil {
		t.Fatalf("merged pane restored before settingsTree loaded: route=%q pending=%v", after.cvRoute(), after.updRestore.pending)
	}

	// Settings arrive with sidebarMergeAgents enabled; Herdr snapshot delivers pane.
	after.settingsTree = map[string]any{
		"general": map[string]any{"herdrEnabled": true, "almaEnabled": true},
		"ui":      map[string]any{"sidebarMergeAgents": true},
	}
	after.updRestoreStep()
	wantRoute := herdr.PaneRoute(herdr.LocalHostID, "p-merged")
	updWaitFor(t, "merged herdr pane restore", drain, func() bool {
		return after.updRestore.pending == nil && after.cvRoute() == wantRoute
	})
	if !after.hds.mergeStay || !after.hdsMergeHeld() {
		t.Fatalf("expected mergeStay/hdsMergeHeld true after restoring merged pane: mergeStay=%v held=%v", after.hds.mergeStay, after.hdsMergeHeld())
	}
}

func TestUpdRestoreLaunchSessionHelper(t *testing.T) {
	updRestoreTestEnv(t)

	before := New()
	t.Cleanup(before.Close)
	before.cvEnter(herdr.PaneRoute("mini", "p1"))
	before.updSaveRestore()

	after := New()
	t.Cleanup(after.Close)
	if active, host, agents := after.updRestoreLaunchSession(); !active || host != "mini" || !agents {
		t.Fatalf("before arm: active=%v host=%q agents=%v, want true mini true", active, host, agents)
	}
	// With explicit deep-link arg, launch session yields to the explicit route.
	menusArgs = func() []string { return []string{"alma://thread/t1"} }
	if active, _, _ := after.updRestoreLaunchSession(); active {
		t.Fatal("expected updRestoreLaunchSession false with deep link arg")
	}
	menusArgs = func() []string { return nil }

	after.updRestoreArm()
	if active, host, agents := after.updRestoreLaunchSession(); !active || host != "mini" || !agents {
		t.Fatalf("after arm: active=%v host=%q agents=%v, want true mini true", active, host, agents)
	}
}

func TestUpdRestoreExplicitLaunchPrecedence(t *testing.T) {
	updRestoreTestEnv(t)

	// Existing local file/dir path argument.
	openDir := t.TempDir()
	openFile := filepath.Join(openDir, "readme.md")
	if err := os.WriteFile(openFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"empty", nil, false},
		{"client-only-flag", []string{"--client-only"}, false},
		{"macos-psn", []string{"-psn_0_123456"}, false},
		{"deep-link-thread", []string{"alma://thread/t9"}, true},
		{"deep-link-team", []string{"alma://team"}, true},
		{"open-flag", []string{"--open", "/tmp/x"}, true},
		{"open-flag-eq", []string{"--open=/tmp/x"}, true},
		{"route-flag", []string{"--route=/team"}, true},
		{"existing-dir", []string{openDir}, true},
		{"existing-file", []string{openFile}, true},
	}
	for _, tc := range cases {
		if got := updRestoreHasExplicitLaunchArg(tc.args, openDir); got != tc.want {
			t.Errorf("%s: updRestoreHasExplicitLaunchArg(%v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}

	// Launching with a deep link skips restoring the saved thread (and clears the marker).
	before := New()
	t.Cleanup(before.Close)
	before.cvEnter("t-saved")
	before.updSaveRestore()

	menusArgs = func() []string { return []string{"alma://thread/t-deeplink"} }
	after, drain := updNewQueueApp(t)
	after.threads = []api.Thread{{ID: "t-saved"}, {ID: "t-deeplink"}}
	after.threadsReady = true
	after.updRestoreArm()
	drain()
	if after.current != "" || after.updRestore.pending != nil {
		t.Fatalf("deep-link launch should skip post-update restore: current=%q pending=%v", after.current, after.updRestore.pending)
	}
	if _, exists := cvLocalGet(updRestoreKey); exists {
		t.Fatal("skipped restore marker was not consumed")
	}

	// Late OS OnOpenURL arriving while async restore is waiting cancels restore.
	menusArgs = func() []string { return nil }
	before.updSaveRestore()
	late, drainLate := updNewQueueApp(t)
	late.updRestoreArm()
	drainLate()
	if late.updRestore.pending == nil {
		t.Fatal("expected pending restore before deep link arrived")
	}
	late.menusDeliverLink("alma://thread/t-deeplink")
	if late.updRestore.pending != nil || !late.updRestore.explicitRoute {
		t.Fatal("menusDeliverLink did not cancel pending restore")
	}
	late.threads = []api.Thread{{ID: "t-saved"}, {ID: "t-deeplink"}}
	late.threadsReady = true
	late.updRestoreStep()
	drainLate()
	if late.current == "t-saved" {
		t.Fatal("pending restore overrode deep link target")
	}
}

func TestUpdRestartEntryPointsSaveRestore(t *testing.T) {
	// 1. Automatic update restart (upd_schedule.go -> updRelaunch).
	t.Run("auto-restart", func(t *testing.T) {
		updRestoreTestEnv(t)
		updFakeFeed(t, nil, nil)
		prevUpd, prevRel, prevIdle, prevCron, prevApp := aboutUpd, updRelaunch, updIdleTime, updCronJobs, updAppIdle
		t.Cleanup(func() {
			aboutUpd, updRelaunch, updIdleTime, updCronJobs, updAppIdle = prevUpd, prevRel, prevIdle, prevCron, prevApp
		})

		a, drain := updNewQueueApp(t)
		a.client = api.NewClient("http://127.0.0.1:1")
		a.settingsTree = map[string]any{"general": map[string]any{"autoRestartUpdates": true}}
		a.cvEnter("t-auto")
		st := a.cvApp()
		now := time.Now()
		st.updSince, st.updLastTry, st.updArmed = now.Add(-time.Hour), now, true
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}
		updIdleTime = func() (time.Duration, bool) { return time.Hour, true }
		updAppIdle = func() time.Duration { return time.Hour }
		updCronJobs = func(context.Context, *api.Client) ([]api.CronJob, error) { return nil, nil }

		var savedBeforeRelaunch string
		var relaunched atomic.Int32
		updRelaunch = func() {
			if snap, ok := updPeekRestore(); ok {
				savedBeforeRelaunch = snap.ThreadID
			}
			relaunched.Add(1)
		}

		a.updTick(now)
		updWaitFor(t, "auto relaunch", drain, func() bool { return relaunched.Load() == 1 })
		if savedBeforeRelaunch != "t-auto" {
			t.Fatalf("auto restart saved thread %q before relaunch, want t-auto", savedBeforeRelaunch)
		}
	})

	// 2. Manual "Restart now" button (chatview_updater.go & settings_about.go -> updRestartUser).
	t.Run("manual-user-button", func(t *testing.T) {
		updRestoreTestEnv(t)
		updFakeFeed(t, nil, nil)
		prevUpd, prevRel := aboutUpd, updManualRelaunch
		t.Cleanup(func() { aboutUpd, updManualRelaunch = prevUpd, prevRel })
		lcp := lcPath
		lcPath = func() string { return filepath.Join(t.TempDir(), "lifecycle.log") }
		t.Cleanup(func() { lcPath = lcp })

		a, drain := updNewQueueApp(t)
		a.cvEnter(herdr.PaneRoute(herdr.LocalHostID, "p-manual"))
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}

		var savedRoute string
		var relaunched atomic.Int32
		updManualRelaunch = func() {
			if snap, ok := updPeekRestore(); ok {
				savedRoute = snap.Route
			}
			relaunched.Add(1)
		}

		a.updRestartUser()
		updWaitFor(t, "manual relaunch", drain, func() bool { return relaunched.Load() == 1 })
		if want := herdr.PaneRoute(herdr.LocalHostID, "p-manual"); savedRoute != want {
			t.Fatalf("manual restart saved route %q before relaunch, want %q", savedRoute, want)
		}
	})

	// 3. CLI / API / Phone update install (k2_update_host.go -> k2UpdInstall -> k2UpdRelaunch).
	t.Run("k2-cli-and-phone", func(t *testing.T) {
		updRestoreTestEnv(t)
		updFakeFeed(t, nil, nil)
		prevUpd, prevRel := aboutUpd, k2UpdRelaunch
		t.Cleanup(func() { aboutUpd, k2UpdRelaunch = prevUpd, prevRel })

		a, drain := updNewQueueApp(t)
		a.cvEnter("/team")
		a.cvTeam().selected = "ch-ops"
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}

		var savedRoute, savedChannel string
		var relaunched atomic.Int32
		k2UpdRelaunch = func() {
			if snap, ok := updPeekRestore(); ok {
				savedRoute, savedChannel = snap.Route, snap.TeamChannel
			}
			relaunched.Add(1)
		}

		a.k2UpdInstall()
		updWaitFor(t, "k2 relaunch", drain, func() bool { return relaunched.Load() == 1 })
		if savedRoute != "/team" || savedChannel != "ch-ops" {
			t.Fatalf("k2 install saved route=%q channel=%q, want /team ch-ops", savedRoute, savedChannel)
		}
	})
}

func TestUpdMaxPerDayBlocksBackgroundDownloadsAndChecks(t *testing.T) {
	updRestoreTestEnv(t)
	prevUpd := aboutUpd
	t.Cleanup(func() { aboutUpd = prevUpd })

	dl := newUpdFakeDownload()
	checks := updFakeFeed(t, func() *pkgUpdate { return dl.update("2.0.0") }, nil)

	a, drain := updNewQueueApp(t)
	now := time.Now()
	a.settingsTree = map[string]any{"general": map[string]any{
		"autoRestartUpdates":  true,
		"autoDownloadUpdates": true,
		"maxUpdatesPerDay":    float64(1),
	}}
	cvLocalSet(updRestartsKey, updDay(now)+" 1")

	// 1. Background cvUpdaterCheck is paused and does not hit the feed or set update-available.
	aboutUpd = aboutUpdate{}
	answered := true
	a.cvUpdaterCheck(func(ok bool) { answered = ok })
	drain()
	if answered || checks.Load() != 0 || aboutUpd.status != "" || dl.installs.Load() != 0 {
		t.Fatalf("cvUpdaterCheck bypassed maxUpdatesPerDay: answered=%v checks=%d status=%q installs=%d",
			answered, checks.Load(), aboutUpd.status, dl.installs.Load())
	}

	// 2. a2AutoDownload (e.g. via a2OnSettings) does not start a download when paused.
	aboutUpd = aboutUpdate{status: "update-available", version: "2.0.0", pending: dl.update("2.0.0")}
	a.a2OnSettings(a.settingsTree)
	drain()
	if aboutUpd.downloading || dl.installs.Load() != 0 {
		t.Fatalf("a2AutoDownload bypassed maxUpdatesPerDay: downloading=%v installs=%d", aboutUpd.downloading, dl.installs.Load())
	}

	// 3. updSupersedeAuto does not download a newer version over a staged update when paused.
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.9.0", pending: &pkgUpdate{Version: "1.9.0"}}
	a.updSupersedeAuto(dl.update("2.0.0"))
	drain()
	if aboutUpd.next != nil || dl.installs.Load() != 0 {
		t.Fatalf("updSupersedeAuto bypassed maxUpdatesPerDay: next=%v installs=%d", aboutUpd.next, dl.installs.Load())
	}

	// 4. updRestartLatest(...) does not download a newer version when updUsedUp is true.
	var relaunched atomic.Int32
	a.updRestartLatest(func() { relaunched.Add(1) })
	updWaitFor(t, "auto restart past cap without supersede", drain, func() bool {
		return relaunched.Load() == 1
	})
	if dl.installs.Load() != 0 {
		t.Fatalf("updRestartLatest downloaded past cap: installs=%d", dl.installs.Load())
	}

	// 5. updTick waits when settingsTree is still nil (startup before settings load).
	boot, drainBoot := updNewQueueApp(t)
	st := boot.cvApp()
	st.updSince = now.Add(-time.Hour)
	aboutUpd = aboutUpdate{}
	checksBefore := checks.Load()
	boot.updTick(now)
	drainBoot()
	if checks.Load() != checksBefore {
		t.Fatalf("updTick ran background check before settingsTree loaded: checks %d -> %d", checksBefore, checks.Load())
	}

	// 6. With autoRestartUpdates OFF, maxUpdatesPerDay does not pause background checks/downloads.
	a.settingsTree = map[string]any{"general": map[string]any{
		"autoRestartUpdates":  false,
		"autoDownloadUpdates": true,
		"maxUpdatesPerDay":    float64(1),
	}}
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "1.9.0", pending: &pkgUpdate{Version: "1.9.0"}}
	a.updSupersedeAuto(dl.update("2.0.0"))
	updWaitFor(t, "supersede download when autoRestart off", drain, func() bool {
		return dl.installs.Load() == 1 && aboutUpd.next != nil
	})
	dl.release <- errors.New("done")
	drain()
}
