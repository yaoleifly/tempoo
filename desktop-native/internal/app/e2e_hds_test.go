//go:build e2e

package app

// The herdr sidebar and the Alma/Herdr toggle against a faked herdr, the
// same fixture as the Electron references (hds-ref.mjs).

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsFixtureAsleep, set by a test, says which panes of the snapshot sent
// with p4's status are asleep.
var hdsFixtureAsleep func(p4, pane string) bool

func hdsFixture(p4 string) map[string]any {
	pane := func(id, tab, ws, agent, status, title, turn string) map[string]any {
		cwd := "/Users/me/code/herdr"
		if ws == "w1" {
			cwd = "/Users/me/code/alma"
		}
		m := map[string]any{"pane_id": id, "tab_id": tab, "workspace_id": ws, "cwd": cwd, "agent": agent,
			"agent_status": status, "terminal_title_stripped": title, "turn_title": turn,
			"agent_session": map[string]any{"agent": agent, "kind": "session", "value": "s-" + id}}
		if hdsFixtureAsleep != nil && hdsFixtureAsleep(p4, id) {
			m["sleeping"] = true // the server's herdr/sleep.ts overlay
		}
		return m
	}
	tab := func(id, ws string, n int) map[string]any {
		return map[string]any{"tab_id": id, "workspace_id": ws, "number": n, "label": ""}
	}
	return map[string]any{
		"version": "1",
		"workspaces": []any{
			map[string]any{"workspace_id": "w1", "label": "alma", "tab_count": 3},
			map[string]any{"workspace_id": "w2", "label": "herdr", "tab_count": 2},
		},
		"tabs": []any{tab("t1", "w1", 1), tab("t2", "w1", 2), tab("t3", "w1", 3), tab("t4", "w2", 1), tab("t5", "w2", 2)},
		"panes": []any{
			pane("p1", "t1", "w1", "claude", "blocked", "✳ Fix the sidebar toggle", "Match the thumb motion"),
			pane("p2", "t2", "w1", "codex", "working", "Port the store to Go", ""),
			pane("p3", "t3", "w1", "claude", "idle", "Refactor the hosts list", ""),
			pane("p4", "t4", "w2", "claude", p4, "Write the release notes", "Draft the 1.9 notes"),
			pane("p5", "t5", "w2", "pi", "idle", "Look into flaky tests", ""),
		},
	}
}

// hdsFakeDone, set by a test, makes the fake a computer that keeps what is
// Done; without one it answers as an older Alma.
var hdsFakeDone *hdsDoneFake

type hdsDoneFake struct {
	mu          sync.Mutex
	tabs, later map[string]int64
}

func (f *hdsDoneFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mine, other := f.tabs, f.later
	if strings.HasSuffix(r.URL.Path, "/later") {
		mine, other = f.later, f.tabs
	}
	if r.Method == http.MethodPut {
		var in struct {
			Tab         string `json:"tab"`
			Done, Until any
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		delete(mine, in.Tab)
		if v, ok := in.Until.(float64); ok && v > 0 {
			mine[in.Tab] = int64(v)
		}
		switch v := in.Done.(type) {
		case float64:
			mine[in.Tab] = int64(v)
		case bool:
			if v {
				mine[in.Tab] = time.Now().UnixMilli()
			}
		}
		if mine[in.Tab] > 0 {
			delete(other, in.Tab)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"tabs": mine})
}

func (f *hdsDoneFake) at(tab string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tabs[tab]
}

// hdsFakeMutedTabs, set by a test, are the tabs the fake says are muted.
var hdsFakeMutedTabs []string

// hdsFakeHerdr serves the herdr routes of the local server.
func hdsFakeHerdr(t *testing.T) string {
	t.Helper()
	ago := map[string]time.Duration{"p1": 2 * time.Minute, "p2": 5 * time.Minute, "p3": time.Hour, "p4": 3 * time.Minute, "p5": 48 * time.Hour}
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			js(w, map[string]any{"online": true})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			tabs := []any{}
			for _, id := range hdsFakeMutedTabs {
				tabs = append(tabs, id)
			}
			js(w, map[string]any{"workspaces": []any{}, "tabs": tabs})
		case strings.HasSuffix(r.URL.Path, "/rpc"):
			js(w, map[string]any{"result": map[string]any{}})
		case hdsFakeDone != nil && (strings.HasSuffix(r.URL.Path, "/done") || strings.HasSuffix(r.URL.Path, "/later")):
			hdsFakeDone.serve(w, r)
		case strings.HasSuffix(r.URL.Path, "/chat"):
			id := r.URL.Query().Get("pane")
			js(w, map[string]any{"page": map[string]any{"start": 0, "end": 1, "items": []any{map[string]any{
				"id": "i-" + id, "kind": "assistant", "text": "Done.", "images": []any{}, "queued": false,
				"time": time.Now().Add(-ago[id]).UTC().Format(time.RFC3339Nano),
			}}}})
		default:
			js(w, map[string]any{})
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
		send(map[string]any{"type": "herdr", "online": true})
		send(map[string]any{"type": "snapshot", "snapshot": hdsFixture("working")})
		go func() {
			time.Sleep(1500 * time.Millisecond)
			send(map[string]any{"type": "snapshot", "snapshot": hdsFixture("done")})
		}()
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestE2EHdsLight(t *testing.T) { hdsE2E(t, false) }
func TestE2EHdsDark(t *testing.T)  { hdsE2E(t, true) }

func hdsE2E(t *testing.T, dark bool) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	if err := api.NewClient(base).UpdateSettings(context.Background(), map[string]any{
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
	}); err != nil {
		t.Fatal(err)
	}
	fake := hdsFakeHerdr(t)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	// The Electron references group by workspace (hds_attention.go's
	// "Group by workspace"); the attention layout is TestE2EHdsAttention's.
	a.hds.foldedRead, a.hds.byWorkspace = true, true
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	tt.SetDark(dark)
	// The herdr side first, at the fake: Connect's own hdsConnect is then a no-op.
	a.hdsConnect(fake)
	a.Connect(base)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p, base: base}
	e.settle(t, "connect", func() bool { return a.connected && a.threadsReady && a.hds.reg != nil })
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	// m2: the reference shoots 3.9s in, after the fake's "done" snapshot
	// (1.5s): wait for it, so p4's news counts in the Herdr badge.
	e.wait(t, "herdr done", func() bool {
		for _, pn := range a.hdsSelected().State.Snapshot.Panes {
			if pn.ID == "p4" {
				return pn.AgentStatus == herdr.StatusDone
			}
		}
		return false
	})
	// Let the activity times arrive.
	time.Sleep(600 * time.Millisecond)
	away := func() { tt.Move(900, 780) }
	name := func(s string) string { return scheme + "-" + s }
	away()
	e.idle(1200 * time.Millisecond)
	// m2: the home's no-provider block comes with a fetch of its own; the
	// reference's server has none, so wait for it (bounded) before the shot.
	for i := 0; i < 40 && !a.cv.provNone; i++ {
		time.Sleep(50 * time.Millisecond)
		e.idle(100 * time.Millisecond)
	}
	shot(t, tt, name("1-alma"))

	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	click("Herdr")
	e.drain()
	tt.Advance(80 * time.Millisecond)
	e.drain()
	shot(t, tt, name("1m-toggle-80ms"))
	// The second snapshot (p4 done) comes 1.5s after the socket opened.
	e.wait(t, "p4 done", func() bool {
		sel := a.hdsSelected()
		pn := sel.State.Snapshot.FindPane("p4")
		return pn != nil && pn.AgentStatus == herdr.StatusDone
	})
	away()
	e.idle(1500 * time.Millisecond)
	shot(t, tt, name("2-agents"))

	r, ok := tt.Find("Refactor the hosts list")
	if !ok {
		t.Fatal("no row Refactor the hosts list")
	}
	rx, ry := r.X+20, r.Y+r.H/2
	tt.Move(rx, ry)
	e.idle(400 * time.Millisecond)
	shot(t, tt, name("3-hover"))

	tt.RightClickAt(rx, ry)
	e.idle(500 * time.Millisecond)
	shot(t, tt, name("4-ctx"))
	tt.Key(0, ui.KeyEscape)
	e.idle(400 * time.Millisecond)

	for _, m := range []struct{ label, shot string }{{"Filter", "5-more"}, {"New tab", "6-newtab"}, {"This Mac", "7-host"}} {
		click(m.label)
		e.idle(500 * time.Millisecond)
		shot(t, tt, name(m.shot))
		tt.Key(0, ui.KeyEscape)
		e.idle(400 * time.Millisecond)
	}

	// The chip, not the group header of the same name: the chips come first.
	a.post(func() { a.hdsSetWsStyle(hdsWsChips) })
	e.idle(300 * time.Millisecond)
	if all := tt.FindAll("herdr"); len(all) > 0 {
		c := all[0]
		tt.ClickAt(c.X+c.W/2, c.Y+c.H/2)
	} else {
		t.Fatal("no herdr chip")
	}
	e.idle(700 * time.Millisecond)
	away()
	e.idle(100 * time.Millisecond)
	shot(t, tt, name("8-chip"))
	click("All")
	e.idle(700 * time.Millisecond)

	click("Needs you")
	e.idle(800 * time.Millisecond)
	away()
	e.idle(100 * time.Millisecond)
	shot(t, tt, name("9-folded"))
	click("Needs you")
	e.idle(800 * time.Millisecond)

	r, _ = tt.Find("Refactor the hosts list")
	rx, ry = r.X+20, r.Y+r.H/2
	tt.Move(rx, ry)
	// The unfold has settled: the drag moves nothing else in the list.
	below, _ := tt.Find("Look into flaky tests")
	tt.Press(rx, ry)
	for i := 1; i <= 8; i++ {
		tt.Move(rx, ry-float32(i*5))
		e.idle(32 * time.Millisecond)
	}
	e.idle(500 * time.Millisecond)
	// The lifted row stays under the pointer, 40 DIPs up, as Reorder.Item.
	if fr, ok := tt.Find("Refactor the hosts list"); !ok || hdsAbs(fr.Y+fr.H/2-(ry-40)) > 1.5 {
		t.Errorf("lifted row centre %.2f, want %.2f (pressed at %.2f)", fr.Y+fr.H/2, ry-40, ry)
	}
	if b2, _ := tt.Find("Look into flaky tests"); hdsAbs(b2.Y-below.Y) > 0.5 {
		t.Errorf("the list moved under the drag: %.2f -> %.2f", below.Y, b2.Y)
	}
	shot(t, tt, name("10-drag"))
	tt.Release(rx, ry-40)
	e.idle(800 * time.Millisecond)

	click("Alma")
	e.drain()
	tt.Advance(80 * time.Millisecond)
	e.drain()
	shot(t, tt, name("11m-toggle-back-80ms"))
	e.idle(800 * time.Millisecond)
}

func hdsAbs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
