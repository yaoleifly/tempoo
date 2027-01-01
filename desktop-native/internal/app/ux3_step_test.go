package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The rows ⌘⇧] walks are the list's in its order wherever it is scrolled:
// a list with its far rows left empty has the ones built whole has, each
// once.
func TestUx3StepsCulled(t *testing.T) {
	const panes = 110
	whole, culled := newHdsCullList(t, panes, 1e9), newHdsCullList(t, panes, hdsCullMargin)
	steps := func(l *hdsCullList) []ux3Target {
		l.a.sidebarShown = true
		l.do(func(l *hdsCullList) { l.settle(); l.settle() })
		return slices.Clone(l.a.ux3.steps)
	}
	for _, dy := range []float32{0, 900, 2400, -1500} {
		for _, l := range []*hdsCullList{whole, culled} {
			l.do(func(l *hdsCullList) { l.tt.Scroll(140, 400, 0, dy) })
		}
		a, b := steps(whole), steps(culled)
		if culled.a.hds.cull.stubs == 0 {
			t.Fatal("no unit is left empty")
		}
		if len(a) < panes/2 || !slices.Equal(a, b) {
			t.Fatalf("scrolled %.0f: %d rows, %d with the far ones left empty", dy, len(a), len(b))
		}
		seen := map[ux3Target]bool{}
		for _, r := range b {
			if seen[r] {
				t.Fatalf("scrolled %.0f: %+v twice", dy, r)
			}
			seen[r] = true
		}
	}
	// Folded, an agent's helpers are no rows.
	n := len(steps(culled))
	culled.do(func(l *hdsCullList) {
		l.a.hdsToggleParentFolded(herdr.LocalHostID, l.sel.State.Snapshot.Panes[6].TabID)
	})
	if got := len(steps(culled)); got != n-1 {
		t.Fatalf("one helper folded away: %d rows, had %d", got, n)
	}
}

// stepHerdr serves a herdr of three agents, a tab each.
func stepHerdr(t *testing.T) *herdr.Registry {
	t.Helper()
	var tabs, panes []any
	for _, n := range []string{"1", "2", "3"} {
		tabs = append(tabs, map[string]any{"tab_id": "t" + n, "workspace_id": "w1", "number": 1, "label": "tab " + n})
		panes = append(panes, map[string]any{"pane_id": "p" + n, "tab_id": "t" + n, "workspace_id": "w1",
			"agent": "claude", "agent_status": "working"})
	}
	snap, _ := json.Marshal(map[string]any{"type": "snapshot", "snapshot": map[string]any{
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "app", "number": 1}}, "tabs": tabs, "panes": panes}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/ws/herdr") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"online":true}`))
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"herdr","online":true}`))
		_ = c.Write(r.Context(), websocket.MessageText, snap)
		_, _, _ = c.Read(r.Context()) // until the client goes
	}))
	t.Cleanup(srv.Close)
	reg := herdr.NewRegistry(srv.URL, nil, nil)
	t.Cleanup(reg.Close)
	reg.Refresh()
	return reg
}

// ⌘⇧[ and ⌘⇧] go through the agents on Herdr's side, Ctrl+Tab one row a
// press, and ⌘W closes the agent's tab, asking first (X: @OipsAnthony) —
// with the sidebar closed too.
func TestUx3StepHerdr(t *testing.T) {
	hdsNoOtherComputer(t)
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	a, _ := liveApp()
	defer a.Close()
	a.settingsTree = map[string]any{}
	a.hds.reg, a.hds.watched = stepHerdr(t), map[string]bool{}
	st, _ := a.hdsWatch(herdr.LocalHostID)
	for end := time.Now().Add(10 * time.Second); len(st.State().Snapshot.Panes) != 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no snapshot")
		}
	}
	a.sidebarShown = true
	a.navigate("/agents")
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	frames := func() {
		for range 4 {
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if len(a.ux3.steps) != 3 {
		t.Fatalf("rows %+v", a.ux3.steps)
	}
	rows := slices.Clone(a.ux3.steps)
	at := func(what string, i int) {
		t.Helper()
		if _, pane, _ := hdsRouteOf(a.cvRoute()); pane != rows[i].Pane {
			t.Fatalf("%s: %q, not row %d (%s)", what, a.cvRoute(), i, rows[i].Pane)
		}
	}
	press := func(mods ui.Modifiers, key ui.Key) { tt.Key(mods, key); frames() }
	at("the agents' page", 0) // it opens the first
	press(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	at("⌘⇧]", 1)
	press(ui.Ctrl, ui.KeyTab)
	at("Ctrl+Tab", 2)
	press(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	at("⌘⇧] on the last", 0)
	press(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	at("⌘⇧[ on the first", 2)
	if a.artS().open {
		t.Fatal("the panel is open")
	}

	a.sidebarShown = false
	frames()
	press(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	at("the sidebar closed, ⌘⇧[", 1)
	press(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	at("the sidebar closed, ⌘⇧]", 2)

	for _, shown := range []bool{false, true} {
		a.sidebarShown = shown
		frames()
		if !a.menusCloseInWindow() {
			t.Fatalf("⌘W on an agent, sidebar %v: the window closes", shown)
		}
		tt.Invalidate()
		frames()
		if pd := a.hds.pending; pd == nil || pd.tab.ID != "t"+strings.TrimPrefix(rows[2].Pane, "p") {
			t.Fatalf("sidebar %v: asks %+v", shown, pd)
		}
		if n := len(tt.FindAll("Cancel")); n == 0 {
			t.Fatalf("sidebar %v: no dialog", shown)
		}
		if !a.menusCloseInWindow() || a.hds.pending != nil { // again: its Cancel
			t.Fatalf("sidebar %v: ⌘W left the dialog", shown)
		}
		tt.Invalidate()
		frames()
		if n := len(tt.FindAll("Cancel")); n != 0 {
			t.Fatalf("sidebar %v: the dialog stayed", shown)
		}
	}
	a.navigate("elsewhere")
	frames()
	if a.menusCloseInWindow() {
		t.Fatal("⌘W with no agent open closed something")
	}
}

// Merged into Alma's sidebar the agents come first, then its threads; a
// thread the sidebar doesn't list has no place among them.
func TestUx3StepMixed(t *testing.T) {
	a, _ := liveApp()
	defer a.Close()
	now := time.Now().UTC()
	a.threads = append(a.threads, api.Thread{ID: "t2", Title: "Second", UpdatedAt: now.Add(-time.Minute).Format(time.RFC3339)})
	a.settingsTree = map[string]any{"ui": map[string]any{"sidebarMergeAgents": true}}
	a.sidebarShown = true
	if a.ux3Step(1) {
		t.Fatal("no agent listed: the threads' own way")
	}
	a.ux3Begin()
	a.ux3Agent("h", "p1", true)
	a.ux3Row("t1")
	a.ux3Row("t2")
	a.ux3Begin()
	where := func() string {
		if _, pane, _ := hdsRouteOf(a.cvRoute()); pane != "" {
			return pane
		}
		return a.current
	}
	a.current = "t2"
	for i, want := range []string{"p1", "t1", "t2", "p1"} {
		if !a.ux3Step(1) || where() != want {
			t.Fatalf("step %d: %q, want %q", i, where(), want)
		}
	}
	for i, want := range []string{"t2", "t1", "p1"} {
		if !a.ux3Step(-1) || where() != want {
			t.Fatalf("back %d: %q, want %q", i, where(), want)
		}
	}
	a.navigate("elsewhere")
	if a.ux3Step(1) {
		t.Fatalf("a thread not listed: went to %q", where())
	}
}
