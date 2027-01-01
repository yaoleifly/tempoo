package app

import (
	"net/http"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The page lists one appearance's themes at a time: the built-in look, the
// user's own, the plugins', then the schemes, each a tile that looks as
// the theme does. Only the user's own can be edited, while the pointer is
// on it.
func TestThemePageTiles(t *testing.T) {
	sh := newSettingsHarnessWith(t, "themeConfig", 860, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/custom-themes":
			w.Write([]byte(`[{"id":"t2","name":"paper","displayName":"Paper Day","type":"light","basedOn":"github_light","base30":{"black":"#fbf7ef","white":"#333333","blue":"#2266cc","green":"#228833","red":"#cc3333","purple":"#8844aa"},"base16":{}}]`))
		case "/api/plugin-themes":
			w.Write([]byte(`{"themes":[],"darkThemes":[],"lightThemes":[{"id":"p2","pluginId":"cat","name":"latte","displayName":"Plugin Latte","author":"Alma Team","type":"light","previewColors":["#eff1f5","#8839ef","#ea76cb"]}],"currentThemeId":null}`))
		default:
			return false
		}
		return true
	})
	sh.tt.SetScale(2)
	sh.until(t, "the themes are listed", func() bool { return sh.tt.HasText("Paper Day") && sh.tt.HasText("Plugin Latte") })
	sh.frames(40)
	voiceShot(t, sh, "theme-light")
	head, ok := sh.tt.Find("Light themes")
	if tile, found := sh.tt.Find("Default"); !ok || !found || tile.Y <= head.Y {
		t.Fatalf("the light themes are not under their title: %q", sh.tt.Texts())
	}
	at := func(s string) (y float32) {
		r, ok := sh.tt.Find(s)
		if !ok {
			t.Fatalf("no %q in %q", s, sh.tt.Texts())
		}
		sh.tt.Move(r.X+r.W/2, r.Y+r.H/2)
		sh.frames(40)
		return r.Y
	}
	first := tcThemesOf("light")[0].displayName
	if d, o, pl, b := at("Default"), at("Paper Day"), at("Plugin Latte"), at(first); d != o || o != pl || pl != b {
		t.Errorf("the first row is not Default, the user's own, the plugin's and %s: %v %v %v %v", first, d, o, pl, b)
	}
	at("Paper Day")
	voiceShot(t, sh, "theme-light-hover")
	sh.click(t, "Edit")
	sh.frames(60)
	voiceShot(t, sh, "theme-edit")
	if !pageState[tcPageState](&sh.a.sw, "themeConfig").edOpen {
		t.Error("Edit does not open the editor")
	}
	pageState[tcPageState](&sh.a.sw, "themeConfig").edOpen = false
	sh.frames(60)
	sh.click(t, "Dark")
	sh.frames(40)
	if sh.tt.HasText("Paper Day") || !sh.tt.HasText(tcThemesOf("dark")[0].displayName) {
		t.Errorf("Dark lists %q", sh.tt.Texts())
	}
	voiceShot(t, sh, "theme-dark")
	st := pageState[tcPageState](&sh.a.sw, "themeConfig")
	st.search = "zzz"
	sh.frames(40)
	voiceShot(t, sh, "theme-none")
	st.search = ""
	st.delTheme, st.delOpen = api.CustomTheme{ID: "t2", DisplayName: "Paper Day"}, true
	sh.frames(60)
	voiceShot(t, sh, "theme-delete")
}

// The theme editor, a view at a time.
func TestThemeEditorViews(t *testing.T) {
	for _, x := range []struct {
		view string
		on   []string
	}{
		{"simple", []string{"Create theme", "Appearance", "Presets", "Style"}},
		{"base30", []string{"Start from", "Backgrounds"}},
		{"base16", []string{"Start from"}},
		{"import", []string{"Import"}},
	} {
		t.Run(x.view, func(t *testing.T) {
			sh := newSettingsHarness(t, "themeConfig", 900)
			sh.tt.SetScale(2)
			sh.frames(20)
			st := pageState[tcPageState](&sh.a.sw, "themeConfig")
			st.ed.open(nil)
			st.edOpen = true
			st.ed.showView(x.view)
			sh.frames(60)
			voiceShot(t, sh, "theme-ed-"+x.view)
			for _, s := range x.on {
				if !sh.tt.HasText(s) {
					t.Errorf("no %q in %q", s, sh.tt.Texts())
				}
			}
			if x.view == "simple" {
				sh.click(t, "Style")
				sh.frames(40)
				voiceShot(t, sh, "theme-ed-style")
			}
			if x.view == "base30" {
				sh.click(t, "Backgrounds")
				sh.frames(40)
				voiceShot(t, sh, "theme-ed-group")
			}
		})
	}
}
