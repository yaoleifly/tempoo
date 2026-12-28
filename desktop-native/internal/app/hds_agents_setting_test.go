package app

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The list is the agents this computer has and the ones Alma can install,
// in menu order; one neither installed nor installable is left out, and
// nothing shows while the computer can't tell.
func TestHdsAgentsLines(t *testing.T) {
	if l := hdsAgentsLines(herdr.State{}); l != nil {
		t.Fatalf("unknown: %v", l)
	}
	st := herdr.State{
		Installed:   []herdr.AgentKind{"pi", "claude"},
		Installable: []herdr.AgentKind{"claude", "codex", "opencode", "amp", "agy"},
		Setup: herdr.Setup{Agents: []herdr.AgentInstall{
			{Kind: "amp", Phase: "installed"},
			{Kind: "opencode", Phase: "failed", Code: "network"},
		}},
	}
	lines := hdsAgentsLines(st)
	var got []string
	installed := map[herdr.AgentKind]bool{}
	for _, l := range lines {
		got = append(got, string(l.kind))
		installed[l.kind] = l.installed
	}
	if want := []string{"claude", "codex", "pi", "amp", "opencode", "agy"}; !slices.Equal(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	for k, want := range map[herdr.AgentKind]bool{"claude": true, "pi": true, "amp": true, "codex": false, "opencode": false, "agy": false} {
		if installed[k] != want {
			t.Errorf("%s installed = %v, want %v", k, installed[k], want)
		}
	}
	if !hdsAgentsMissing(st) {
		t.Error("codex and agy can be installed: nothing missing")
	}
	// None found: every installable one, none installed.
	if l := hdsAgentsLines(herdr.State{Installable: []herdr.AgentKind{"claude", "agy"}}); len(l) != 2 || l[0].installed || l[1].installed {
		t.Errorf("none installed = %+v", l)
	}
	// An older Alma, which can't install: only what is there.
	all := herdr.State{Installed: []herdr.AgentKind{"claude", "codex"}}
	if l := hdsAgentsLines(all); len(l) != 2 || hdsAgentsMissing(all) {
		t.Errorf("older Alma = %+v", l)
	}
}

// An installed agent shows a check and no Install; one missing shows
// Install, which installs that one; one installing shows its progress and
// one that failed says why with Try again.
func TestHdsAgentsListView(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	st := herdr.State{
		Installed:   []herdr.AgentKind{"claude"},
		Installable: []herdr.AgentKind{"claude", "codex", "opencode", "agy"},
		Setup: herdr.Setup{Agents: []herdr.AgentInstall{
			{Kind: "codex", Phase: "installing", Step: "download", Progress: 0.42},
			{Kind: "opencode", Phase: "failed", Code: "network"},
		}},
	}
	var asked []herdr.AgentKind
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(420).Padding(13).Children(func() {
			hdsAgentsList(c, p, hdsAgentsLines(st), func(herdr.AgentKind) bool { return false }, func(k herdr.AgentKind) { asked = append(asked, k) })
		})
	}, 480, 260)
	tt.Frame()
	for _, s := range []string{"Claude Code", "Codex", "42%", "OpenCode", "Couldn't reach the download server", "Try again", "Antigravity"} {
		if !tt.HasText(s) {
			t.Errorf("no %q in %v", s, tt.Texts())
		}
	}
	rowOf := func(name string) ui.Rect {
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("no %q", name)
		}
		return r
	}
	installs := hdsDistinct(tt.FindAll("Install"))
	if len(installs) != 1 {
		t.Fatalf("Install buttons = %d, want 1 (Antigravity's)", len(installs))
	}
	agy := rowOf("Antigravity")
	if b := installs[0]; b.Y > agy.Y+agy.H || b.Y+b.H < agy.Y {
		t.Fatalf("Install at y=%v, Antigravity's row at y=%v", b.Y, agy.Y)
	}
	if err := tt.Click("Install"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Try again"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if want := []herdr.AgentKind{"agy", "opencode"}; !slices.Equal(asked, want) {
		t.Fatalf("installed %v, want %v", asked, want)
	}
}

// hdsDistinct is rects without the ones inside one before (a button's
// label and its text both show it).
func hdsDistinct(rs []ui.Rect) []ui.Rect {
	var out []ui.Rect
	for _, r := range rs {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		if !slices.ContainsFunc(out, func(o ui.Rect) bool { return cx >= o.X && cx <= o.X+o.W && cy >= o.Y && cy <= o.Y+o.H }) {
			out = append(out, r)
		}
	}
	return out
}

// hdsAgentsFake is this computer's Alma as the agents list sees it:
// Claude Code installed, the rest installable; install records the kind.
type hdsAgentsFake struct {
	mu       sync.Mutex
	installs []string
	asked    int

	second bool // a second workspace, "docs"
}

func (f *hdsAgentsFake) serve(w http.ResponseWriter, r *http.Request) bool {
	js := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/api/herdr/agents":
		f.mu.Lock()
		f.asked++
		f.mu.Unlock()
		js(map[string]any{"installed": []any{"claude"}, "installable": []any{"claude", "codex", "opencode", "amp", "agy"}})
	case "/api/herdr/agents/install":
		var body struct{ Kind string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.installs = append(f.installs, body.Kind)
		f.mu.Unlock()
		js(map[string]any{"ok": true})
	case "/api/herdr/info":
		js(map[string]any{"online": true})
	case "/ws/herdr":
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return true
		}
		defer c.CloseNow()
		ctx := r.Context()
		snap := map[string]any{
			"version":    "1",
			"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "alma", "tab_count": 1}},
			"tabs":       []any{map[string]any{"tab_id": "t1", "workspace_id": "w1", "number": 1, "label": ""}},
			"panes": []any{map[string]any{"pane_id": "p1", "tab_id": "t1", "workspace_id": "w1", "cwd": "/Users/me/code/alma",
				"agent": "claude", "agent_status": "idle", "terminal_title_stripped": "Refactor the hosts list"}},
		}
		if f.second {
			snap["workspaces"] = append(snap["workspaces"].([]any), map[string]any{"workspace_id": "w2", "label": "docs", "tab_count": 1})
			snap["tabs"] = append(snap["tabs"].([]any), map[string]any{"tab_id": "t2", "workspace_id": "w2", "number": 1, "label": ""})
			snap["panes"] = append(snap["panes"].([]any), map[string]any{"pane_id": "p2", "tab_id": "t2", "workspace_id": "w2", "cwd": "/Users/me/code/docs",
				"agent": "claude", "agent_status": "idle", "terminal_title_stripped": "Write the guide"})
		}
		for _, m := range []any{map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": snap}} {
			b, _ := json.Marshal(m)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return true
			}
		}
	default:
		return false
	}
	return true
}

func (f *hdsAgentsFake) installed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.installs...)
}

// hdsAgentsShot writes the tester's frame to ALMA_AGENTS_SHOTS, when set.
func hdsAgentsShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_AGENTS_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// Settings → General lists the coding agents this computer has, asked of
// its Alma, and Install there asks its Alma to install that one
// (X: @heyiwei5).
func TestSettingsGeneralCodingAgents(t *testing.T) {
	for _, dark := range []bool{false, true} {
		f := &hdsAgentsFake{}
		sh := newSettingsHarnessWith(t, "general", 1100, f.serve)
		sh.tt.SetScale(2)
		sh.tt.SetDark(dark)
		sh.a.hds.reg = herdr.NewRegistry(sh.a.client.Base, hdmRemote(), hdsPrefs{})
		sh.a.hds.watched = map[string]bool{}
		t.Cleanup(sh.a.hds.reg.Close)
		deadline := time.Now().Add(5 * time.Second)
		for !sh.tt.HasText("Antigravity") && time.Now().Before(deadline) {
			sh.frames(5)
			time.Sleep(10 * time.Millisecond)
		}
		if !sh.tt.HasText("Coding agents") || !sh.tt.HasText("Claude Code") || !sh.tt.HasText("Antigravity") {
			t.Fatalf("no agents list: %v", sh.tt.Texts())
		}
		// Claude Code is installed: four Install buttons, for the others.
		if n := len(hdsDistinct(sh.tt.FindAll("Install"))); n != 4 {
			t.Fatalf("Install buttons = %d, want 4", n)
		}
		sh.tt.Move(10, 1090)
		sh.frames(10)
		name := "settings-coding-agents-light"
		if dark {
			name = "settings-coding-agents-dark"
		}
		hdsAgentsShot(t, sh.tt, name)
		if !a2AnchorDrawn(sh, hdsAgentsAnchor) {
			t.Fatal("the row carries no anchor")
		}
		// The last Install is Antigravity's.
		btns := hdsDistinct(sh.tt.FindAll("Install"))
		b := btns[len(btns)-1]
		sh.tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
		for time.Now().Before(deadline.Add(5*time.Second)) && len(f.installed()) == 0 {
			sh.frames(2)
			time.Sleep(10 * time.Millisecond)
		}
		if got := f.installed(); !slices.Equal(got, []string{"agy"}) {
			t.Fatalf("installs = %v, want [agy]", got)
		}
	}
}

// a2AnchorDrawn is whether the settings page drew a row under anchor id:
// a search jump to it draws and scrolls to it.
func a2AnchorDrawn(sh *settingsHarness, id string) bool {
	sh.a.settingsAnchor = id
	sh.frames(3)
	return a2Anc.id == id && !a2Anc.reveal
}

// The New Tab menu offers the agents this computer lacks: Install more
// agents… opens Settings on the Coding agents row.
func TestHdsNewTabMenuMoreAgents(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	f := &hdsAgentsFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.serve(w, r) {
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	ch := make(chan func(), 1024)
	a.post = func(fn func()) { ch <- fn }
	a.hdsConnect(srv.URL)
	tt := ui.NewTester(a.View, 1200, 760)
	tt.SetScale(2)
	frames := func(n int) {
		for i := 0; i < n; i++ {
			for drained := false; !drained; {
				select {
				case fn := <-ch:
					fn()
				default:
					drained = true
				}
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(1)
	if a.hds.reg == nil {
		t.Fatal("no herdr registry")
	}
	t.Cleanup(a.hds.reg.Close)
	a.navigate(a.hdsSidePath(true))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for ctx.Err() == nil && !(a.hdsSelected().State.HerdrOnline && a.hdsSelected().State.Installable != nil) {
		frames(5)
		time.Sleep(10 * time.Millisecond)
		if st := a.hdsSelected().Store; st != nil && a.hdsSelected().State.HerdrOnline && a.hdsSelected().State.Installable == nil {
			st.RefreshAgents()
		}
	}
	if !a.hdsSelected().State.HerdrOnline {
		t.Fatal("the fake herdr never came online")
	}
	a.hds.newTabMenu = true
	for ctx.Err() == nil && !tt.HasText("Install more agents…") {
		frames(5)
		time.Sleep(10 * time.Millisecond)
	}
	if !tt.HasText("Install more agents…") {
		t.Fatalf("no Install more agents… in %v", tt.Texts())
	}
	tt.Move(1100, 700)
	frames(40)
	hdsAgentsShot(t, tt, "newtab-menu-more-agents")
	if err := tt.Click("Install more agents…"); err != nil {
		t.Fatal(err)
	}
	frames(3)
	if a.hds.newTabMenu || !a.settingsOpen || a.settingsTab != "general" || a.settingsAnchor != hdsAgentsAnchor {
		t.Fatalf("menu %v, settings open %v on %q at %q", a.hds.newTabMenu, a.settingsOpen, a.settingsTab, a.settingsAnchor)
	}
}
