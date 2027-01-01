package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Soft Dark forces the dark appearance and draws theme.SoftDark; Dark keeps
// Magpie's darker look; switching between them repaints at once.
func TestSoftDarkTheme(t *testing.T) {
	defer themeSetDarkBase(false)
	if themeOf(themeSoftDark) != themeSoftDark {
		t.Fatalf("themeOf(soft-dark) = %q", themeOf(themeSoftDark))
	}
	if d, f := themeForced(themeSoftDark); !d || !f {
		t.Fatal("soft-dark must force dark")
	}
	if soft, hard := theme.SoftDark(), theme.Dark(); !soft.Dark || soft.Background == hard.Background {
		t.Fatal("SoftDark must be a dark palette of its own")
	}
	a, _ := liveApp()
	tt := ui.NewTester(a.View, 1100, 700)
	tt.SetDark(false) // the system is light: the setting alone makes it dark
	bg := func() ui.Color {
		for i := 0; i < 3; i++ {
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
		}
		tt.Frame()
		r, g, b, _ := tt.Image().At(700, 560).RGBA()
		return ui.Color{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
	}
	same := func(c ui.Color, hex string) bool {
		w := ui.Hex(hex)
		return c.R == w.R && c.G == w.G && c.B == w.B
	}
	for _, step := range []struct{ setting, want string }{
		{themeSoftDark, "#222226"}, {"dark", "#1a1a1e"}, {themeSoftDark, "#222226"}, {"light", "#ffffff"},
	} {
		a.themeSetting = step.setting
		if got := bg(); !same(got, step.want) {
			t.Errorf("%s: chat background %v, want %s", step.setting, got, step.want)
		}
	}
	a.themeSetting = themeSoftDark
	bg()
	if paletteDark != paletteSoftDark {
		t.Error("soft-dark: paletteDark (the views' dark fallback) is not Soft Dark")
	}
	if got := a.WindowBackground(); got != gd1BgSoftDark {
		t.Errorf("soft-dark window background %q, want %q", got, gd1BgSoftDark)
	}
}

// Settings → Theme shows Soft Dark between Light and Dark.
func TestSoftDarkThemePicker(t *testing.T) {
	defer themeSetDarkBase(false)
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{"general": map[string]any{"theme": themeSoftDark}}
	a.themeSetting = themeSoftDark
	a.showSettings("ui", "")
	tt := ui.NewTester(a.SettingsView, 980, 740)
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	var xs []float32
	for _, s := range []string{"Light", "Soft dark", "Dark"} {
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("%q not in the theme picker; texts: %q", s, tt.Texts())
		}
		xs = append(xs, r.X)
	}
	for i := 1; i < len(xs); i++ {
		if xs[i] <= xs[i-1] {
			t.Fatalf("picker order wrong: x %v", xs)
		}
	}
	for i := range paletteToggles {
		if it := &paletteToggles[i]; it.path == "general.theme" {
			if want := []string{"light", "soft-dark", "dark", "system"}; len(it.cycle) != 4 || it.cycle[1] != want[1] {
				t.Errorf("⌘⌥⇧A cycle %v, want %v", it.cycle, want)
			}
		}
	}
}
