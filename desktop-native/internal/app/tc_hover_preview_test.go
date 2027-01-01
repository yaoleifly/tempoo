package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Resting the pointer on a theme card previews it in every window; moving
// off goes back to the saved theme, a click keeps it (Discord: Lifesign).
func TestThemeHoverPreview(t *testing.T) {
	fxWithLang(t, "en")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/custom-themes":
			w.Write([]byte(`[{"id":"t1","name":"midnight","displayName":"Midnight Ink","type":"dark","base30":{"black":"#101820","white":"#e0e6f0","blue":"#5aa0ff","green":"#7fd18b","red":"#ff6b6b","purple":"#c792ea"},"base16":{}},
{"id":"t2","name":"paper","displayName":"Paper Day","type":"light","base30":{"black":"#fbf7ef","white":"#333333","blue":"#2266cc","green":"#228833","red":"#cc3333","purple":"#8844aa"},"base16":{}}]`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("themeConfig", "")
	tt := ui.NewTester(a.SettingsView, 1000, 1400)
	tt.SetDark(true)
	frames := func(d time.Duration) {
		for end := tt.Now().Add(d); tt.Now().Before(end); {
			time.Sleep(2 * time.Millisecond)
			tt.Advance(10 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(300 * time.Millisecond)
	d := a.tcStore()
	hover := func() string {
		if d.hover == nil {
			return "<none>"
		}
		return *d.hover
	}
	on := func(s string) {
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	list := func(mode string) { // the appearance whose themes are listed
		r, ok := tt.Find(mode)
		if !ok {
			t.Fatalf("no %q: %q", mode, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		frames(100 * time.Millisecond)
	}

	on("Midnight Ink")
	frames(60 * time.Millisecond)
	if d.hover != nil {
		t.Fatalf("previewed before the dwell: %s", hover())
	}
	frames(200 * time.Millisecond)
	if hover() != "custom:midnight" {
		t.Fatalf("hover %s, want custom:midnight", hover())
	}
	if pal, _ := a.tcPalette(true); pal == nil || pal.Primary != tcC("#5aa0ff") {
		t.Fatalf("the windows do not take the hovered theme's colors: %+v", pal)
	}

	// A light theme does not show in dark mode, so it is not previewed.
	list("Light")
	on("Paper Day")
	frames(300 * time.Millisecond)
	if d.hover != nil {
		t.Fatalf("a light theme previewed in dark mode: %s", hover())
	}

	// A built-in dark theme.
	list("Dark")
	bi := tcThemesOf("dark")[0]
	on(bi.displayName)
	frames(300 * time.Millisecond)
	if hover() != bi.name {
		t.Fatalf("hover %s, want %s", hover(), bi.name)
	}

	// Off the cards: back at once.
	tt.Move(2, 2)
	frames(20 * time.Millisecond)
	if d.hover != nil {
		t.Fatalf("still previewing after the pointer left: %s", hover())
	}
	if pal, _ := a.tcPalette(true); pal != nil {
		t.Fatalf("the saved (built-in) theme is not back")
	}

	// Leaving the page drops a preview too.
	on("Midnight Ink")
	frames(300 * time.Millisecond)
	a.showSettings("cron", "")
	frames(50 * time.Millisecond)
	if d.hover != nil {
		t.Fatalf("the preview outlived the theme page: %s", hover())
	}
}

// A plugin's theme previews on hover too, its full colors fetched while
// the pointer rests (Discord: Lifesign).
func TestThemeHoverPreviewPlugin(t *testing.T) {
	fxWithLang(t, "en")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin-themes":
			w.Write([]byte(`{"themes":[],"darkThemes":[{"id":"p1","pluginId":"cat","name":"mocha","displayName":"Plugin Mocha","type":"dark","previewColors":["#1e1e2e","#cba6f7"]}],
"lightThemes":[{"id":"p2","pluginId":"cat","name":"latte","displayName":"Plugin Latte","type":"light","previewColors":["#eff1f5","#8839ef"]}],"currentThemeId":null}`))
		case "/api/plugin-themes/p1":
			w.Write([]byte(`{"id":"p1","pluginId":"cat","name":"mocha","displayName":"Plugin Mocha","type":"dark","previewColors":[],"colors":{"background":"#1e1e2e","primary":"#cba6f7"}}`))
		case "/api/plugin-themes/p2":
			w.Write([]byte(`{"id":"p2","pluginId":"cat","name":"latte","displayName":"Plugin Latte","type":"light","previewColors":[],"colors":{"background":"#eff1f5","primary":"#8839ef"}}`))
		case "/api/custom-themes":
			w.Write([]byte(`[]`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("themeConfig", "")
	tt := ui.NewTester(a.SettingsView, 1000, 1400)
	tt.SetDark(true)
	frames := func(d time.Duration) {
		for end := tt.Now().Add(d); tt.Now().Before(end); {
			time.Sleep(2 * time.Millisecond)
			tt.Advance(10 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(300 * time.Millisecond)
	d := a.tcStore()
	on := func(s string) {
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	list := func(mode string) { // the appearance whose themes are listed
		r, ok := tt.Find(mode)
		if !ok {
			t.Fatalf("no %q: %q", mode, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		frames(100 * time.Millisecond)
	}

	on("Plugin Mocha")
	frames(300 * time.Millisecond)
	if d.hover == nil || *d.hover != tcPluginHover+"p1" {
		t.Fatalf("hover %v, want the plugin theme p1", d.hover)
	}
	if pal, _ := a.tcPalette(true); pal == nil || pal.Primary != tcC("#cba6f7") {
		t.Fatalf("the windows do not take the hovered plugin theme's colors: %+v", pal)
	}

	// A light plugin theme in dark mode is not previewed.
	list("Light")
	on("Plugin Latte")
	frames(300 * time.Millisecond)
	if d.hover != nil {
		t.Fatalf("a light plugin theme previewed in dark mode: %s", *d.hover)
	}

	tt.Move(2, 2)
	frames(20 * time.Millisecond)
	if pal, _ := a.tcPalette(true); d.hover != nil || pal != nil {
		t.Fatalf("still previewing after the pointer left")
	}
}
