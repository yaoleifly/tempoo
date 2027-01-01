package app

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// gd1TestRow stands in for the settings row of a client-only computer; ""
// is no row.
type gd1TestRow struct {
	mu   sync.Mutex
	js   string
	pump func() // runs what the App posted to the UI thread
}

func (r *gd1TestRow) wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	waitFor(t, what, func() bool { r.pump(); return ok() })
}

// gd1Frames draws until the page has faded in.
func gd1Frames(tt *ui.Tester) {
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

func (r *gd1TestRow) tree() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal([]byte(r.js), &m)
	return m
}

// gd1ClientApp is this computer's App in client-only mode over row, and
// the App of the computer "pc" it is in.
func gd1ClientApp(t *testing.T, js string) (*App, *App, *gd1TestRow) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	i18n.SetLanguage("en")
	row := &gd1TestRow{js: js}
	prevRead, prevMerge, prevAlert := gd1ReadDirect, gd1MergeDirect, a2NoAlert
	gd1ReadDirect = func() string { row.mu.Lock(); defer row.mu.Unlock(); return row.js }
	gd1MergeDirect = func(p map[string]any) (bool, error) {
		row.mu.Lock()
		defer row.mu.Unlock()
		if row.js == "" {
			return false, nil
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(row.js), &m)
		b, _ := json.Marshal(gd1Merge(m, p))
		row.js = string(b)
		return true, nil
	}
	a2NoAlert = true
	t.Cleanup(func() {
		gd1ReadDirect, gd1MergeDirect, a2NoAlert = prevRead, prevMerge, prevAlert
		fxNetSetProxy(nil)
		fxNetSetRoutes(nil)
	})
	ch := make(chan func(), 256)
	row.pump = func() {
		for {
			select {
			case fn := <-ch:
				fn()
			default:
				return
			}
		}
	}
	r := New()
	r.post = func(fn func()) { ch <- fn }
	r.gd1.clientOnly = true
	r.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", rcFakeRemote{[]herdr.RemoteHost{{ID: "pc", Label: "hq"}}}, hdsPrefs{})
	r.hds.reg.Refresh()
	r.rc.loaded = true
	r.Gd1LaunchTheme(js)
	k := New()
	k.post = r.post
	k.rc.parent, k.rc.host = r, "pc"
	k.client = api.NewClient("http://127.0.0.1:1")
	k.rc.settings = map[string]any{}
	r.rc.kids = map[string]*App{"pc": k}
	k.rcSync()
	return r, k, row
}

func gd1Shot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_ = png.Encode(f, tt.Image())
}

const gd1TestSettings = `{"general":{"theme":"dark","language":"en"},"themeConfig":{"darkTheme":"nord"},"ui":{"fontSize":16,"sidebarWidth":300},"keybindings":{"sendMessage":"mod+enter"},"network":{"proxy":{"enabled":false}}}`

// A computer that is only a client has its own Settings: what works
// without a backend, read from its settings row and written back to it.
// The window used to load for ever (Discord: Kayphoon).
func TestClientOnlySettings(t *testing.T) {
	r, k, row := gd1ClientApp(t, gd1TestSettings)

	var tabs []string
	for _, tab := range settingsTabs {
		if r.swTabShown(tab.id) {
			tabs = append(tabs, tab.id)
		}
	}
	slices.Sort(tabs)
	if want := []string{"about", "general", "keybindings", "network", "themeConfig", "ui"}; !slices.Equal(tabs, want) {
		t.Fatalf("sections %q, want %q", tabs, want)
	}
	for tab, text := range map[string]string{
		"general": "Run Alma on this computer", "ui": "Font size", "themeConfig": "Dark themes",
		"keybindings": "Send message", "network": "Remote computers", "about": "Version",
	} {
		r.sw = settingsWindow{}
		r.showSettings(tab, "")
		tt := ui.NewTester(r.SettingsView, 980, 740)
		gd1Frames(tt)
		if tt.HasText("Loading settings…") || !tt.HasText(text) {
			t.Errorf("%s: no %q in %q", tab, text, tt.Texts())
		}
		if tt.HasText("More") || tt.HasText("Official support") || tt.HasText("Test proxy") || tt.HasText("Create theme") || tt.HasText("Providers") {
			t.Errorf("%s shows what needs a backend: %q", tab, tt.Texts())
		}
		gd1Shot(t, tt, "client-only-"+tab)
	}

	// An edit goes to the row, the rest of it kept, and to the chats of the
	// computer this one is in; the app still knows it has no backend.
	r.sw = settingsWindow{}
	r.showSettings("ui", "")
	tt := ui.NewTester(r.SettingsView, 980, 740)
	tt.Frame()
	r.sw.set("ui.fontSize", float64(18))
	r.saveSettings()
	row.wait(t, "the row's font size", func() bool {
		u, _ := row.tree()["ui"].(map[string]any)
		return u["fontSize"] == float64(18) && u["sidebarWidth"] == float64(300)
	})
	row.wait(t, "the save to be applied", func() bool { return !r.sw.saving })
	if r.settingsTree != nil {
		t.Fatal("a client-only save made a backend's settings tree")
	}
	k.rcSync()
	if v := k.settingAt("ui.fontSize"); v != float64(18) {
		t.Fatalf("the remote chat's font size %v, want 18", v)
	}
	if v, _ := k.settingAt("keybindings.sendMessage").(string); v != "mod+enter" {
		t.Fatalf("the remote chat's send key %q", v)
	}
	if g, _ := row.tree()["general"].(map[string]any); g["theme"] != "dark" {
		t.Fatalf("the row lost its other settings: %v", row.tree())
	}

	// So do the theme, the language and a fold of the sidebar.
	r.a2PutTheme("light")
	k.setUILanguage("en")
	r.sbSaveLocalUI(map[string]any{"botsOpen": true})
	row.wait(t, "theme and sidebar in the row", func() bool {
		m := row.tree()
		g, _ := m["general"].(map[string]any)
		u, _ := m["ui"].(map[string]any)
		return g["theme"] == "light" && g["language"] == "en" && u["botsOpen"] == true && u["fontSize"] == float64(18)
	})
}

// Without a settings row there is nothing to edit: the window says so and
// reads again on Retry, instead of loading for ever.
func TestClientOnlySettingsWithoutARow(t *testing.T) {
	r, _, row := gd1ClientApp(t, "")
	r.showSettings("general", "")
	tt := ui.NewTester(r.SettingsView, 980, 740)
	gd1Frames(tt)
	if !tt.HasText("Failed to load settings") {
		t.Fatalf("no error: %q", tt.Texts())
	}
	gd1Shot(t, tt, "client-only-no-row")
	row.mu.Lock()
	row.js = gd1TestSettings
	row.mu.Unlock()
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	row.wait(t, "the row", func() bool { gd1Frames(tt); return tt.HasText("Run Alma on this computer") })
}

// The row's writes keep their order, and one made while another runs goes
// out with the next.
func TestGd1WritesKeepOrder(t *testing.T) {
	r, _, row := gd1ClientApp(t, `{}`)
	var wg sync.WaitGroup
	for i := range 40 {
		w := r.settingsWrite(map[string]any{"ui": map[string]any{"n": float64(i)}})
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if u, _ := row.tree()["ui"].(map[string]any); u["n"] != float64(39) {
		t.Fatalf("the last write is not the row's: %v", row.tree())
	}
}

// Another computer's Settings lists this computer's own sections last,
// under its name: they open this computer's Settings. A search finds them.
func TestRemoteSettingsListThisComputersSections(t *testing.T) {
	for _, clientOnly := range []bool{false, true} {
		r, k, _ := gd1ClientApp(t, gd1TestSettings)
		if !clientOnly {
			r.gd1.clientOnly = false
			r.settingsTree = map[string]any{}
			k.rcSync()
		}
		k.showSettings("general", "")
		tt := ui.NewTester(k.SettingsView, 980, 900)
		gd1Frames(tt)
		name := hdsHostName(nil)
		if !tt.HasText(name) || !tt.HasText("Keyboard shortcuts") && !tt.HasText("Keybindings") || !tt.HasText("Projects") {
			t.Fatalf("client-only %v: this computer's sections are missing: %q", clientOnly, tt.Texts())
		}
		if got, want := k.swMineTab("whisper"), !clientOnly; got != want {
			t.Fatalf("client-only %v: Voice listed %v", clientOnly, got)
		}
		gd1Shot(t, tt, map[bool]string{false: "remote", true: "remote-client-only"}[clientOnly])

		var hit *settingsHit
		for _, h := range k.settingsSearch("proxy") {
			if h.anchor == "settings-network-proxy" {
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Fatalf("client-only %v: the search has no proxy", clientOnly)
		}
		k.settingsJump(*hit)
		if !r.settingsOpen || r.sw.tab != "network" || r.settingsAnchor != "settings-network-proxy" {
			t.Fatalf("client-only %v: the hit opened tab %q anchor %q open %v", clientOnly, r.sw.tab, r.settingsAnchor, r.settingsOpen)
		}
		if clientOnly && slices.ContainsFunc(k.settingsSearch("timeout"), func(h settingsHit) bool { return h.anchor == "settings-network-parameters" }) {
			t.Fatal("the search has a card this computer doesn't show")
		}

		r.settingsOpen = false
		tab, _ := settingsTabByID("ui")
		if err := tt.Click(tab.name()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !r.settingsOpen || r.sw.tab != "ui" {
			t.Fatalf("client-only %v: the row opened tab %q open %v", clientOnly, r.sw.tab, r.settingsOpen)
		}
	}
}
