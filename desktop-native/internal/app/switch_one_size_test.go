package app

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Every switch in the desktop app is one switch: settings, the composer's
// popovers, the herdr worktree dialog and chip, the workspace list. They
// were three sizes (32×19, 28×16 and a 0.75 scale) and the dense ones
// skipped the retro themes (user, 2026-12-11: 对齐样式).
func TestEverySwitchIsOneSize(t *testing.T) {
	for _, p := range []*theme.Palette{theme.Light(), theme.Dark()} {
		kinds := []struct {
			name string
			draw func(c *ui.Context, on bool)
		}{
			{"sSwitch", func(c *ui.Context, on bool) { sSwitch(c, p, "s", on) }},
			{"cmpSwitch", func(c *ui.Context, on bool) { cmpSwitch(c, p, "cmp", on, false) }},
			{"cmpWsSwitch", func(c *ui.Context, on bool) { cmpWsSwitch(c, p, "ws", on, false) }},
			{"hdsSmallSwitch", func(c *ui.Context, on bool) { hdsSmallSwitch(c, p, on) }},
		}
		sizes := map[string]ui.Rect{}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Padding(16).Gap(12).Width(240).Background(p.Background).Children(func() {
				for _, k := range kinds {
					ui.Row(c.Key(k.name)).Gap(12).Children(func() {
						for _, on := range []bool{false, true} {
							box := ui.Row(c.Key(on)).Shrink(0)
							box.Children(func() { k.draw(c, on) })
							if on { // last frame's layout
								sizes[k.name] = box.Bounds()
							}
						}
					})
				}
			})
		}, 240, 220)
		tt.SetScale(2)
		for i := 0; i < 40; i++ {
			tt.Frame()
		}
		for _, k := range kinds {
			got := sizes[k.name]
			if got.W != mgSwitchW || got.H != mgSwitchH {
				t.Errorf("dark=%v: %s is %.2f×%.2f, not the switch's %d×%d", p.Dark, k.name, got.W, got.H, mgSwitchW, mgSwitchH)
			}
		}
		if dir := os.Getenv("ALMA_SWITCH_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			name := "switches-light.png"
			if p.Dark {
				name = "switches-dark.png"
			}
			_ = os.WriteFile(dir+"/"+name, b.Bytes(), 0o644)
		}
	}
}

// A switch that is on slides its knob all the way to the right end (symmetric
// with the off position's left inset), even inside a visually scaled wrapper,
// and cmpMCPRow uses the same unscaled switch as everywhere else (Discord: WHJXHC).
func TestSwitchKnobReachesRightEnd(t *testing.T) {
	p := theme.Dark()
	a := New()
	defer a.Close()

	// Measure the knob's horizontal extent inside a rendered switch track by
	// scanning its horizontal midline for dark knob pixels (p.Background) inside
	// the bright track (p.Foreground).
	knobBounds := func(tt *ui.Tester, track ui.Rect) (leftGap, rightGap float64) {
		img := tt.Image()
		scale := 2.0
		y := int(math.Round((float64(track.Y) + float64(track.H)/2) * scale))
		x0 := int(math.Round(float64(track.X) * scale))
		x1 := int(math.Round(float64(track.X+track.W) * scale))
		minX, maxX := -1, -1
		for x := x0 + 1; x < x1-1; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			lum := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 65535.0
			if lum < 0.35 {
				if minX < 0 {
					minX = x
				}
				maxX = x
			}
		}
		if minX < 0 {
			t.Fatalf("no dark knob pixels found on midline y=%d in track %+v", y, track)
		}
		return float64(minX-x0) / scale, float64(x1-1-maxX) / scale
	}

	var scaledTrack, mcpTrack ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(16).Gap(16).Width(240).Background(p.Background).Children(func() {
			ui.Box(c.Key("scaled")).Scale(0.75, 0.75).Children(func() {
				b := ui.ButtonBase(c).Label("scaled-on").Shrink(0)
				switchIn(c, p, b, true)
				scaledTrack = b.Bounds()
			})
			a.cmpMCPRow(c.Key("mcp-row"), p, "", api.MCServer{ID: "m1", Name: "magpie-memory", Enabled: true, Status: "connected"}, true, false)
		})
	}, 240, 140)
	tt.SetScale(2)
	tt.SetDark(true)
	for range 80 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	var ok bool
	if mcpTrack, ok = tt.Find("magpie-memory"); !ok {
		t.Fatal("mcp switch not found")
	}
	if mcpTrack.W != mgSwitchW || mcpTrack.H != mgSwitchH {
		t.Fatalf("cmpMCPRow switch is %.2f×%.2f, want %d×%d", mcpTrack.W, mcpTrack.H, mgSwitchW, mgSwitchH)
	}
	for _, tc := range []struct {
		name  string
		track ui.Rect
		inset float64
	}{
		{"scaled-0.75", scaledTrack, 2 * 0.75},
		{"cmpMCPRow", mcpTrack, 2},
	} {
		leftGap, rightGap := knobBounds(tt, tc.track)
		if math.Abs(rightGap-tc.inset) > 1.5 {
			t.Errorf("%s: knob right gap %.2f DIP (left gap %.2f DIP), want ~%.2f DIP", tc.name, rightGap, leftGap, tc.inset)
		}
		if leftGap <= rightGap+3 {
			t.Errorf("%s: knob did not travel past centre (left %.2f, right %.2f)", tc.name, leftGap, rightGap)
		}
	}
}
