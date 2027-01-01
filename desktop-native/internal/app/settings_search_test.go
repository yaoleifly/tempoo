package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// settingsHarness is a Settings window against a stand-in server that
// records each PUT /api/settings.
type settingsHarness struct {
	a  *App
	tt *ui.Tester
	ch chan func()

	mu   sync.Mutex
	puts []map[string]any
}

func newSettingsHarness(t *testing.T, tab string, h int) *settingsHarness {
	t.Helper()
	return newSettingsHarnessWith(t, tab, h, nil)
}

// newSettingsHarnessWith is newSettingsHarness whose server asks serve
// first: a request it answers (true) goes no further.
func newSettingsHarnessWith(t *testing.T, tab string, h int, serve func(w http.ResponseWriter, r *http.Request) bool) *settingsHarness {
	t.Helper()
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	// Its own prefs file: More's open state is kept there.
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	sh := &settingsHarness{ch: make(chan func(), 256)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serve != nil && serve(w, r) {
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/api/settings" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sh.mu.Lock()
			sh.puts = append(sh.puts, body)
			sh.mu.Unlock()
		}
		if r.URL.Path == "/api/herdr/archive" { // Put idle agents to sleep (hds_sleep_setting.go)
			w.Write([]byte(`{"settings":{"sleep_enabled":true,"sleep_minutes":30,"reap_enabled":true,"reap_minutes":10},"chats":[]}`))
			return
		}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	a := New()
	a.client = api.NewClient(srv.URL)
	a.post = func(fn func()) { sh.ch <- fn }
	a.settingsTree = map[string]any{"general": map[string]any{"theme": "light"}}
	a.showSettings(tab, "")
	sh.a = a
	sh.tt = ui.NewTester(a.SettingsView, 980, h)
	return sh
}

// frames runs n frames 8ms apart, taking the posted callbacks between.
func (sh *settingsHarness) frames(n int) {
	for i := 0; i < n; i++ {
		for drained := false; !drained; {
			select {
			case fn := <-sh.ch:
				fn()
			default:
				drained = true
			}
		}
		time.Sleep(2 * time.Millisecond)
		sh.tt.Advance(8 * time.Millisecond)
		sh.tt.Frame()
	}
}

func (sh *settingsHarness) putCount() int {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return len(sh.puts)
}

// waitPut runs frames until the server has had n saves.
func (sh *settingsHarness) waitPut(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < 300 && sh.putCount() < n; i++ {
		sh.frames(1)
	}
	if got := sh.putCount(); got < n {
		t.Fatalf("server had %d saves, want %d", got, n)
	}
}

func (sh *settingsHarness) click(t *testing.T, text string) {
	t.Helper()
	r, ok := sh.tt.Find(text)
	if !ok {
		t.Fatalf("no %q on screen: %q", text, sh.tt.Texts())
	}
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

// clickSwitch clicks the switch of the row titled title: the last element
// showing or labeled it.
func (sh *settingsHarness) clickSwitch(t *testing.T, title string) {
	t.Helper()
	rs := sh.tt.FindAll(title)
	if len(rs) < 2 {
		t.Fatalf("no switch for %q: %q", title, sh.tt.Texts())
	}
	r := rs[len(rs)-1]
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

// A click on a setting is written without Save, once, and the window has
// no Save bar or unsaved marker left.
func TestSettingsAutosave(t *testing.T) {
	sh := newSettingsHarness(t, "general", 2400)
	sh.frames(30)
	for _, gone := range []string{"Save", "Unsaved changes", "All changes saved"} {
		if sh.tt.HasText(gone) {
			t.Errorf("%q is still on screen", gone)
		}
	}
	sh.clickSwitch(t, "Close to tray")
	sh.waitPut(t, 1)
	sh.frames(60)
	sh.mu.Lock()
	puts := append([]map[string]any(nil), sh.puts...)
	sh.mu.Unlock()
	if len(puts) != 1 {
		t.Fatalf("%d saves for one click: %v", len(puts), puts)
	}
	g, _ := puts[0]["general"].(map[string]any)
	if g["closeToTray"] != true {
		t.Fatalf("saved %v, want general.closeToTray true", puts[0])
	}
	if sh.a.sw.dirty() {
		t.Fatal("the window is still dirty after the save")
	}
	if v, _ := sh.a.settingsTree["general"].(map[string]any); v["closeToTray"] != true {
		t.Fatalf("main window's settings = %v", sh.a.settingsTree["general"])
	}

	// A change made in code (no text field focused) goes the next frame.
	sh.a.sw.set("chat.maxTurnMinutes", 5.0)
	sh.waitPut(t, 2)
	sh.mu.Lock()
	last := sh.puts[len(sh.puts)-1]
	sh.mu.Unlock()
	if _, ok := last["general"]; ok {
		t.Errorf("the second save sent the unchanged general section again: %v", last)
	}
}

// / focuses the search box; typing finds a setting by its title with its
// section under it; Enter opens that section on the setting's card.
func TestSettingsSearchJumps(t *testing.T) {
	sh := newSettingsHarness(t, "general", 1200)
	sh.frames(20)
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type("proxy")
	sh.frames(10)
	if sh.a.sw.search != "proxy" {
		t.Fatalf("search = %q after / and typing", sh.a.sw.search)
	}
	if !sh.tt.HasText("Proxy Settings") || !sh.tt.HasText("Network") {
		t.Fatalf("no Proxy Settings result under Network: %q", sh.tt.Texts())
	}
	if got := sh.a.sw.srch.hits[0].title; got != "Proxy Settings" {
		t.Fatalf("first hit %q", got)
	}
	sh.tt.Key(0, ui.KeyEnter)
	sh.frames(3)
	if sh.a.sw.tab != "network" {
		t.Fatalf("tab = %q, want network", sh.a.sw.tab)
	}
	if a2Anc.id != "settings-network-proxy" || sh.a.settingsAnchor != "" {
		t.Fatalf("anchor = %q (pending %q)", a2Anc.id, sh.a.settingsAnchor)
	}
	// The results stay (Discord: Ian): another hit is one click away, and
	// the one opened is the row marked.
	if sh.a.sw.search != "proxy" || !sh.tt.HasText("Proxy Settings") {
		t.Fatalf("the results went after opening a hit: search %q, %q", sh.a.sw.search, sh.tt.Texts())
	}
	if len(sh.a.sw.srch.hits) > 1 {
		second := sh.a.sw.srch.hits[1]
		sh.a.settingsJump(second)
		sh.frames(3)
		if sh.a.sw.tab != second.tab || sh.a.sw.srch.sel != 1 || sh.a.sw.search != "proxy" {
			t.Fatalf("second hit: tab %q (want %q), sel %d, search %q", sh.a.sw.tab, second.tab, sh.a.sw.srch.sel, sh.a.sw.search)
		}
	}
	// Esc ends the search.
	sh.tt.Key(0, ui.KeyEscape)
	sh.frames(3)
	if sh.a.sw.search != "" {
		t.Fatalf("search still %q after Esc", sh.a.sw.search)
	}

	// Down moves the selection; a query with no match says so.
	sh.a.sw.search = "tray"
	sh.frames(3)
	if !sh.tt.HasText("Minimize to tray") {
		t.Fatalf("no Minimize to tray for tray: %q", sh.tt.Texts())
	}
	sh.a.sw.search = "zzzqqq"
	sh.frames(3)
	if !sh.tt.HasText("No settings found") {
		t.Fatalf("no empty state: %q", sh.tt.Texts())
	}
}

// The section list sits under its group headings, every section once.
func TestSettingsSidebarGroups(t *testing.T) {
	seen := map[string]int{}
	for _, g := range settingsNavGroups {
		for _, id := range g.ids {
			seen[id]++
		}
	}
	for _, tab := range settingsTabs {
		if seen[tab.id] != 1 {
			t.Errorf("section %q is in %d groups", tab.id, seen[tab.id])
		}
		delete(seen, tab.id)
	}
	for id := range seen {
		t.Errorf("group names unknown section %q", id)
	}

	sh := newSettingsHarness(t, "general", 2400)
	sh.frames(20)
	// Closed at first: the sections people use often, then More.
	sh.inOrder(t, "General", "Chat", "Voice", "Providers", "MCP servers", "Channels", "Remote access", "About", "More")
	for _, folded := range []string{"AI", "Prompts", "Computer", "Activity recorder", "Connect", "People", "System", "Git", "Network", "Usage"} {
		if sh.navHas(folded) {
			t.Errorf("%q in the sidebar while More is closed", folded)
		}
	}
	sh.clickNav(t, "More")
	sh.frames(3)
	firstComputer := "Computer use" // macOS-only (settingsMacOnlyTabs)
	if runtime.GOOS != "darwin" {
		firstComputer = "Activity recorder"
		for _, gone := range []string{"Computer use", "Appshots"} {
			if sh.navHas(gone) {
				t.Errorf("%q in the sidebar off macOS", gone)
			}
		}
	}
	sh.inOrder(t, "About", "More", "AI", "Prompts", "Computer", firstComputer, "Connect", "People", "System", "Git", "Network", "Usage")
	if !artPrefBool(settingsFoldPref, false) {
		t.Error("More's click was not kept")
	}
	sh.clickNav(t, "More")
	sh.frames(3)
	if sh.navHas("Network") || artPrefBool(settingsFoldPref, true) {
		t.Errorf("More did not close (pref %v): %q", artPrefBool(settingsFoldPref, true), sh.tt.Texts())
	}
}

// navHas: a sidebar row (or heading) shows text.
func (sh *settingsHarness) navHas(text string) bool {
	_, ok := sh.navFind(text)
	return ok
}

func (sh *settingsHarness) navFind(text string) (ui.Rect, bool) {
	for _, r := range sh.tt.FindAll(text) {
		if r.X < swSidebarW && r.H > 0 {
			return r, true
		}
	}
	return ui.Rect{}, false
}

func (sh *settingsHarness) clickNav(t *testing.T, text string) {
	t.Helper()
	r, ok := sh.navFind(text)
	if !ok {
		t.Fatalf("no %q in the sidebar: %q", text, sh.tt.Texts())
	}
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

// inOrder: each text is in the sidebar, below the one before.
func (sh *settingsHarness) inOrder(t *testing.T, texts ...string) {
	t.Helper()
	prev := float32(-1)
	for _, s := range texts {
		r, ok := sh.navFind(s)
		if !ok {
			t.Fatalf("no %q in the sidebar: %q", s, sh.tt.Texts())
		}
		if r.Y <= prev {
			t.Errorf("%q at y=%v is not below the row before (y=%v)", s, r.Y, prev)
		}
		prev = r.Y
	}
}

// A section under More opened from elsewhere opens More for this window
// and keeps the stored state; a search reaches a section under More.
func TestSettingsSidebarMoreOpensForItsSection(t *testing.T) {
	sh := newSettingsHarness(t, "network", 2400) // a deep link (showSettings)
	sh.frames(20)
	if !sh.a.sw.foldOpen || !sh.navHas("Network") || !sh.navHas("Usage") {
		t.Fatalf("More closed with Network open: %q", sh.tt.Texts())
	}
	if artPrefBool(settingsFoldPref, false) {
		t.Error("opening Network stored More as open")
	}

	sh = newSettingsHarness(t, "general", 2400)
	sh.frames(20)
	if sh.a.sw.foldOpen || sh.navHas("Network") {
		t.Fatalf("More open on General: %q", sh.tt.Texts())
	}
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type("proxy")
	sh.frames(10)
	if r, ok := sh.navFind("Proxy Settings"); !ok {
		t.Fatalf("search found no Proxy Settings: %q", sh.tt.Texts())
	} else {
		sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	sh.frames(5)
	if sh.a.sw.tab != "network" {
		t.Fatalf("the hit opened tab %q", sh.a.sw.tab)
	}
	sh.a.sw.search = "" // the results stay after a hit is opened: end the search
	sh.frames(5)
	if sh.a.sw.tab != "network" || !sh.a.sw.foldOpen || !sh.navHas("Network") {
		t.Fatalf("tab %q, More open %v: %q", sh.a.sw.tab, sh.a.sw.foldOpen, sh.tt.Texts())
	}
	// A visible section afterwards leaves More as it is.
	sh.clickNav(t, "Chat")
	sh.frames(3)
	if sh.a.sw.tab != "chat" || !sh.a.sw.foldOpen {
		t.Fatalf("tab %q, More open %v", sh.a.sw.tab, sh.a.sw.foldOpen)
	}
}
