package app

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The sidebar switcher's capsule track: off by default everywhere (two
// quiet tabs, after Amp), and on when
// ui.sidebarSwitcherTrack says so. With it off, the strip of the capsule
// beside the thumb is the sidebar's own colour.
func TestHdsSwitcherTrack(t *testing.T) {
	if want := false; hdsTrackDefault != want || settingsDefaults["ui.sidebarSwitcherTrack"] != want {
		t.Fatalf("default = %v / %v, want %v", hdsTrackDefault, settingsDefaults["ui.sidebarSwitcherTrack"], want)
	}
	for _, on := range []bool{false, true} {
		for _, dark := range []bool{false, true} {
			t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
			a := New()
			a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
			a.settingsTree = map[string]any{"ui": map[string]any{"sidebarSwitcherTrack": on}}
			if a.hdsTrackOn() != on {
				t.Fatalf("hdsTrackOn = %v, want %v", !on, on)
			}
			var bg ui.Color
			tt := ui.NewTester(func(c *ui.Context) {
				pl := a.palette(c)
				bg = pl.Background
				ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
			}, 260, 60)
			tt.SetScale(2)
			tt.SetDark(dark)
			tt.Frame()
			r, ok := tt.Find("Herdr")
			if !ok {
				t.Fatalf("no Herdr segment; texts %v", tt.Texts())
			}
			img := tt.Image()
			// The column through "Herdr", above its text: only the track
			// (when on) draws there.
			d := func(x, y uint8) int { return max(int(x)-int(y), int(y)-int(x)) }
			x, plain := int((r.X+r.W/2)*2), true
			for y := 0; y < int(r.Y*2)-1; y++ {
				if px := img.RGBAAt(x, y); d(px.R, bg.R) > 1 || d(px.G, bg.G) > 1 || d(px.B, bg.B) > 1 {
					plain = false
				}
			}
			if plain == on {
				t.Errorf("track %v dark %v: column above Herdr plain = %v", on, dark, plain)
			}
			if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
				var buf bytes.Buffer
				_ = png.Encode(&buf, img)
				name := map[bool]string{true: "switcher-track-on", false: "switcher-track-off"}[on] + map[bool]string{true: "-dark", false: "-light"}[dark]
				_ = os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644)
			}
			a.Close()
		}
	}
}

// Without the capsule the tabs hug their words from the left, so the first
// tab's box starts 16pt in — on the line the computer's name, Boards and
// the group labels start on (8 + the header button's 8) — and the thumb
// covers the tab shown, not a third of the width. With the capsule they
// keep sharing the width in thirds.
func TestHdsSwitcherHugsLeft(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
		hdsNoOtherComputer(t)
		a := New()
		a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
		a.settingsTree = map[string]any{"ui": map[string]any{"sidebarSwitcherTrack": on}}
		a.navigate(a.hdsScreenPath()) // shown, its tab stays without a second computer
		tt := ui.NewTester(func(c *ui.Context) {
			pl := a.palette(c)
			ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
		}, 280, 60)
		for range 4 {
			tt.Frame()
		}
		alma, ok1 := tt.Find("Alma")
		herd, ok2 := tt.Find("Herdr")
		desk, ok3 := tt.Find("Desktop")
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("track %v: missing tabs; texts %v", on, tt.Texts())
		}
		if on {
			if d := herd.W - alma.W; d > 1 || d < -1 {
				t.Errorf("track on: tabs not even thirds: Alma %v, Herdr %v", alma, herd)
			}
			a.Close()
			continue
		}
		if alma.X+6 != 16 {
			t.Errorf("track off: Alma's content starts at %v, want 16 (tab %v)", alma.X+6, alma)
		}
		if got := herd.X - (alma.X + alma.W); got != hdsSegGap {
			t.Errorf("track off: gap Alma→Herdr = %v, want %v", got, hdsSegGap)
		}
		if desk.X+desk.W > 280-10+0.5 {
			t.Errorf("track off: Desktop overflows: %v", desk)
		}
		if alma.W >= (280-20)/3 {
			t.Errorf("track off: Alma tab %v still a third of the width", alma)
		}
		a.Close()
	}
}

// hdsNoOtherComputer makes the remembered computers an empty list.
func hdsNoOtherComputer(t *testing.T) {
	s := &hoStore{path: filepath.Join(t.TempDir(), hoHostsFile), sealer: x3FakeSealer{ok: true}, now: time.Now}
	prev := hoStoreFn
	hoStoreFn = func() *hoStore { return s }
	t.Cleanup(func() { hoStoreFn = prev })
}

// Kayphoon: with only this computer, Remote Desktop would show the screen
// you are looking at, so the toggle has no Desktop tab until a second
// computer is added; Herdr off as well, Alma alone has no toggle at all.
func TestHdsDesktopTabNeedsAnotherComputer(t *testing.T) {
	hdsNoOtherComputer(t)
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	a := New()
	defer a.Close()
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	tt := ui.NewTester(func(c *ui.Context) {
		pl := a.palette(c)
		ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
	}, 280, 60)
	for range 4 {
		tt.Frame()
	}
	if _, ok := tt.Find("Herdr"); !ok {
		t.Fatalf("no Herdr tab; texts %v", tt.Texts())
	}
	if _, ok := tt.Find("Desktop"); ok {
		t.Fatal("a Desktop tab with only this computer")
	}
	a.settingsTree = map[string]any{"general": map[string]any{"herdrEnabled": false}}
	for range 4 {
		tt.Frame()
	}
	if _, ok := tt.Find("Alma"); ok {
		t.Fatalf("a toggle with Alma alone; texts %v", tt.Texts())
	}
}

// Alex: with no Desktop tab, Alma and Herdr hugging their words left the
// room the third tab had standing empty. Two tabs share the row in halves,
// each from its left edge, and the thumb covers the half shown.
func TestHdsTwoTabsShareTheRow(t *testing.T) {
	hdsNoOtherComputer(t)
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	a := New()
	defer a.Close()
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	tt := ui.NewTester(func(c *ui.Context) {
		pl := a.palette(c)
		ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
	}, 280, 60)
	for range 4 {
		tt.Frame()
	}
	alma, ok1 := tt.Find("Alma")
	herd, ok2 := tt.Find("Herdr")
	if !ok1 || !ok2 {
		t.Fatalf("missing tabs; texts %v", tt.Texts())
	}
	if alma.X+6 != 16 {
		t.Errorf("Alma's content starts at %v, want 16 (tab %v)", alma.X+6, alma)
	}
	if d := herd.W - alma.W; d > 1 || d < -1 {
		t.Errorf("tabs not even halves: Alma %v, Herdr %v", alma, herd)
	}
	if end := herd.X + herd.W; end < 280-10-28-1 { // 28: the filter icon's room
		t.Errorf("Herdr ends at %v: room left empty on the right", end)
	}
	if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "switcher-two-tabs.png"), buf.Bytes(), 0o644)
	}
}

// Sharing out a default sidebar's row, a tab's picture and word sit in its
// middle: the room of a count that is not there pushed them left, and
// Desktop's monitor touched the fill of the tab beside it.
func TestHdsTabsAreCentred(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	a := New()
	defer a.Close()
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	a.navigate(a.hdsScreenPath())
	tt := ui.NewTester(func(c *ui.Context) {
		pl := a.palette(c)
		ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
	}, 254, 60)
	for range 4 {
		tt.Frame()
	}
	for _, d := range []struct {
		label string
		icon  float32
	}{{"Alma", 18}, {"Herdr", 18}, {"Desktop", 14}} {
		at := tt.FindAll(d.label)
		if len(at) != 2 { // the tab, its word
			t.Fatalf("%s is there %d times; texts %q", d.label, len(at), tt.Texts())
		}
		tab, word := at[0], at[1]
		if tab.W < word.W {
			tab, word = word, tab
		}
		left, right := word.X-6-d.icon-tab.X, tab.X+tab.W-word.X-word.W
		if left < 2 || absf(left-right) > 1 {
			t.Errorf("%s has %.1f before it and %.1f after", d.label, left, right)
		}
	}
}

// With the capsule, a third too narrow for a tab's words (Alma with a
// count, 远程桌面) used to drop them although the row had room for every
// tab's words: the tabs then take the room each needs, and keep thirds
// only while every label fits its third (Discord: Alex).
func TestHdsSwitcherTrackKeepsWords(t *testing.T) {
	segs := []hdsSegDef{
		{hdsSideAlma, "Alma", "Alma", nil, nil, 2},
		{hdsSideHerdr, "Herdr", "Herdr", nil, nil, 0},
		{hdsSideScreen, "Desktop", "远程桌面", nil, hdsIMonitor, 0},
	}
	words := func(avail float32) (n int) {
		bases, tight, ok := hdsSegFit(segs, avail)
		if !ok {
			t.Fatalf("%v wide: not shared out by need", avail)
		}
		sum := float32(0)
		for i, d := range segs {
			sum += bases[i]
			need := hdsSegNeed(d.label, d.iconW(), d.badge)
			if tight {
				need -= hdsSegTight
			}
			if bases[i] >= need-0.01 {
				n++
			}
		}
		if absf(sum-avail) > 0.1 {
			t.Fatalf("%v wide: the tabs take %v", avail, sum)
		}
		return n
	}
	// The row less the filter icon's 28 and the group's 4.
	if n := words(260 - 16 - 28 - 4); n != 3 {
		t.Errorf("the default sidebar shows %d words of 3", n)
	}
	if n := words(232 - 16 - 28 - 4); n != 2 { // Alex's: Desktop keeps its monitor
		t.Errorf("a 232pt sidebar shows %d words, want Alma and Herdr", n)
	}
	for _, w := range []int{240, 300} {
		t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
		a := New()
		a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
		a.settingsTree = map[string]any{"ui": map[string]any{"sidebarSwitcherTrack": true}}
		a.navigate(a.hdsScreenPath())
		tt := ui.NewTester(func(c *ui.Context) {
			pl := a.palette(c)
			ui.Column(c).Fill().Background(pl.Background).Children(func() { a.hdsToggle(c, pl, 8) })
		}, w, 60)
		for range 4 {
			tt.Frame()
		}
		for _, s := range []string{"Alma", "Herdr", "Desktop"} {
			// The tab's accessible name and its drawn label: a bare tab
			// has the name only.
			if got := len(tt.FindAll(s)); got < 2 {
				t.Errorf("width %d: %s lost its label; texts %q", w, s, tt.Texts())
			}
		}
		if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
			var buf bytes.Buffer
			_ = png.Encode(&buf, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("switcher-track-words-%d.png", w)), buf.Bytes(), 0o644)
		}
		a.Close()
	}
}
