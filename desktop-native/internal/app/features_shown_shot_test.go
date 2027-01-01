package app

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func featShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	for i := 0; i < 40; i++ {
		time.Sleep(time.Millisecond)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	dir := os.Getenv("ALMA_FEAT_SHOTS")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The row in Settings → General opens its checks, a click on one hides that
// feature, and the row counts it ($ALMA_FEAT_SHOTS saves the window in each
// language, for design review).
func TestFeaturesRowHidesAFeature(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	t.Cleanup(func() { delete(sAdvOpen, "features") }) // the open row pushes the ones below it out of later tests' windows
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	for _, lang := range []string{"en", "zh", "zh-TW", "ja", "ru", "ko"} {
		i18n.SetLanguage(lang)
		mode := map[bool]string{true: "dark", false: "light"}[lang == "zh"]
		a := New()
		a.client = api.NewClient(srv.URL)
		a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
		a.themeSetting = mode
		a.showSettings("general", "")
		tt := ui.NewTester(a.SettingsView, 980, 1300) // the open row, whole
		tt.SetScale(2)
		tt.SetDark(mode == "dark")
		delete(sAdvOpen, "features")
		featShot(t, tt, "row-"+lang)
		T := i18n.T
		if err := tt.Click(T("settings.features.title", "") + ", " + T("settings.features.all", "")); err != nil {
			t.Fatalf("%s: %v in %v", lang, err, tt.Texts())
		}
		featShot(t, tt, "open-"+lang)
		for _, g := range featGroups {
			for _, it := range g.items {
				if !tt.HasText(T(it.key, "")) {
					t.Errorf("%s: no check for %s", lang, it.id)
				}
			}
		}
		for _, key := range []string{"gallery.title", "legion.title"} {
			if err := tt.Click(T(key, "")); err != nil {
				t.Fatal(err)
			}
		}
		featShot(t, tt, "two-"+lang)
		if n := featHiddenCount(a.sw.hiddenFeatures()); n != 2 {
			t.Fatalf("%s: %d hidden after two clicks: %v", lang, n, a.sw.hiddenFeatures())
		}
		if want := T("settings.features.hidden", "", "count", 2); !tt.HasText(want) {
			t.Errorf("%s: the row does not say %q", lang, want)
		}
	}
}

// What the choice does to the whole window: the More menu and the side panel
// with everything shown, and with most of it hidden.
func TestFeaturesHiddenFromTheWindow(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a, tt := narrowApp(t, 1280, false)
	menu := []string{"Gallery", "Live Coding", "Capture Window", "Time clues", "References"}
	see := func(name string, shown bool) {
		t.Helper()
		a.pmOpen()
		featShot(t, tt, name+"-more")
		for _, s := range menu {
			if tt.HasText(s) != shown {
				t.Errorf("%s: More menu: %s shown %v, want %v", name, s, !shown, shown)
			}
		}
		if !tt.HasText("Settings") {
			t.Errorf("%s: Settings is not in the More menu", name)
		}
		a.pmClose()
		a.artToggle()
		featShot(t, tt, name+"-dock")
		for _, s := range []string{"Terminal", "Browser"} {
			if tt.HasText(s) != shown {
				t.Errorf("%s: side panel: %s shown %v, want %v", name, s, !shown, shown)
			}
		}
		a.artToggle()
		featShot(t, tt, name+"-main")
	}
	see("all", true)
	g, _ := a.settingsTree["general"].(map[string]any)
	if g == nil {
		g = map[string]any{}
		if a.settingsTree == nil {
			a.settingsTree = map[string]any{}
		}
		a.settingsTree["general"] = g
	}
	var off []any
	for _, grp := range featGroups {
		for _, it := range grp.items {
			off = append(off, it.id)
		}
	}
	g["hiddenFeatures"] = off
	see("hidden", false)
}
