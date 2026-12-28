package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// palSetApp is an App whose settings are loaded, without a server.
func palSetApp(t *testing.T) (*App, *ui.Tester) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	a.post = func(fn func()) { fn() }
	a.settingsTree = map[string]any{
		"general": map[string]any{"theme": "light"},
		"chat":    map[string]any{"streamResponse": true},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(1100).Height(760).Children(func() { a.commandPalette(c, theme.Light()) })
	}, 1100, 760)
	return a, tt
}

func palSetSearch(a *App, tt *ui.Tester, q string) []string {
	a.closePalette()
	tt.Frame()
	a.openPalette()
	a.pal.query = q
	tt.Frame()
	tt.Advance(palDebounce + 100*time.Millisecond)
	tt.Frame()
	return a.pal.order
}

// Each toggle of the palette stands for a row of the Settings index, so that
// the two are not listed one under the other.
func TestPalToggleAnchors(t *testing.T) {
	a, tt := palSetApp(t)
	defer a.Close()
	tt.Frame()
	for path, anchor := range palToggleAnchor {
		tab, at := palSettingAt(palRow{kind: palToggle, tog: &paletteToggleItem{path: path}})
		if at != anchor || a.settingsCaptureOf(tt, tab)[anchor].control == nil {
			t.Errorf("%s: %s has no row %s", path, tab, anchor)
		}
	}
	for q, want := range map[string]string{"theme": "toggle:general.theme", "stream": "toggle:chat.streamResponse"} {
		rows := palSetSearch(a, tt, q)
		seen := map[string]string{}
		for _, v := range rows {
			_, anchor := palSettingAt(a.pal.rows[v])
			if anchor == "" {
				continue
			}
			if was := seen[anchor]; was != "" {
				t.Errorf("%q: %s and %s are the same setting", q, was, v)
			}
			seen[anchor] = v
		}
		if !slices.Contains(rows, want) {
			t.Errorf("%q does not find %s: %v", q, want, rows)
		}
	}
}

// settingsCaptureOf reads tab's rows in a frame of their own.
func (a *App) settingsCaptureOf(_ *ui.Tester, tab string) (rows map[string]sRowSpec) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() {
			a.sw.begin(a.swTree())
			rows = a.settingsCapture(c, theme.Light(), tab)
		})
	}, 900, 700)
	tt.Frame()
	return rows
}

// The pages the palette reads give their rows: a page rewritten without
// a2Mark over sRowOf would leave the palette with links alone.
func TestPalSettingsCaptured(t *testing.T) {
	a, _ := palSetApp(t)
	defer a.Close()
	for tab := range settingsCapturePages {
		rows := a.settingsCaptureOf(nil, tab)
		if settingsCaptureBad[tab] {
			t.Errorf("%s: its page panics when read", tab)
		}
		n := 0
		for _, r := range rows {
			if r.control != nil || r.below != nil {
				n++
			}
		}
		if n == 0 {
			t.Errorf("%s: no control read", tab)
		}
		t.Logf("%s: %d rows, %d with a control", tab, len(rows), n)
	}
}

// What is wrong with a setting shows under its row here too.
func TestPalSettingAlert(t *testing.T) {
	fxWithLang(t, "en")
	a, tt := palSetApp(t)
	defer a.Close()
	palSetSearch(a, tt, "default base branch")
	if tt.HasText("Not saved") {
		t.Fatalf("a warning before anything is typed: %q", tt.Texts())
	}
	*netSState(&a.sw).draft("git.defaultBaseBranch") = "my branch"
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("Not saved") {
		t.Errorf("no warning: %q", tt.Texts())
	}
}

// Enter on a setting works its control and leaves the palette open; one
// with no control to press goes to its page.
func TestPalSettingEnter(t *testing.T) {
	a, tt := palSetApp(t)
	defer a.Close()
	enter := func(anchor string) {
		t.Helper()
		for _, v := range a.pal.order {
			if _, at := palSettingAt(a.pal.rows[v]); at == anchor {
				a.pal.sel = v
				a.paletteSelect(a.pal.rows[v], false)
				tt.Frame()
				return
			}
		}
		t.Fatalf("no row %s in %v", anchor, a.pal.order)
	}
	palSetSearch(a, tt, "markdown")
	was := a.sw.on("chat.enableMarkdown")
	enter("settings-chat-markdown")
	if a.sw.on("chat.enableMarkdown") == was || !a.pal.open {
		t.Errorf("a switch: %v → %v, palette open %v", was, a.sw.on("chat.enableMarkdown"), a.pal.open)
	}
	palSetSearch(a, tt, "language")
	enter("settings-general-language")
	if a.palMenu() == nil || !a.pal.open {
		t.Errorf("a list: open %v, palette open %v", a.palMenu() != nil, a.pal.open)
	}
	for _, v := range a.pal.order {
		if strings.HasPrefix(v, "setting:kb:") {
			t.Errorf("a shortcut is listed as a setting: %s", v)
		}
	}
}

// A switch in the palette is a word, On or Off, that a click changes; the
// Settings window's own stay switches (X: @IADENS1).
func TestPalSwitchIsAWord(t *testing.T) {
	fxWithLang(t, "zh")
	for _, dark := range []bool{false, true} {
		a, tt := palSetApp(t)
		defer a.Close()
		name, pal := "pal-light", theme.Light()
		if dark {
			name, pal = "pal-dark", theme.Dark()
			tt = ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Width(1100).Height(760).Background(pal.Background).Children(func() { a.commandPalette(c, pal) })
			}, 1100, 760)
			tt.SetDark(true)
		}
		tt.SetScale(2)
		a.openPalette()
		tt.Frame()
		a.pal.sel, a.pal.touched, a.pal.scroll = "toggle:ui.useSystemCaret", true, true
		for range 3 {
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
		on, off := len(tt.FindAll("开")), len(tt.FindAll("关"))
		if on == 0 || off == 0 {
			t.Errorf("%s: %d on, %d off: %q", name, on, off, tt.Texts())
		}
		artThumbShot(t, tt, name)

		palSetSearch(a, tt, "自动")
		artThumbShot(t, tt, name+"-search")
		palSetSearch(a, tt, "markdown")
		was := a.sw.on("chat.enableMarkdown")
		word := map[bool]string{true: "开", false: "关"}
		tt.Click(word[was])
		tt.Frame()
		if now := a.sw.on("chat.enableMarkdown"); now == was || !a.pal.open {
			t.Errorf("%s: a click on %q: %v → %v, palette open %v", name, word[was], was, now, a.pal.open)
		}
		if tt.Frame(); !tt.HasText(word[!was]) {
			t.Errorf("%s: still says %q: %q", name, word[was], tt.Texts())
		}
		if sWords {
			t.Fatal("the switches of other windows would be words too")
		}
	}
}
