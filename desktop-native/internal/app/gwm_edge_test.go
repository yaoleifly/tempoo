package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestWindowEdgeWhereTheSystemDrawsNone: Windows 10 draws no line around
// Alma's window, so Alma does, all the way round, until it is maximized.
func TestWindowEdgeWhereTheSystemDrawsNone(t *testing.T) {
	was, goos, flags := gwmDrawsEdge, gwmGOOS, gwmNilFlags
	defer func() { gwmDrawsEdge, gwmGOOS, gwmNilFlags = was, goos, flags }()
	gwmGOOS = "windows"
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		edges := func(on, max bool) (n int) {
			gwmDrawsEdge = func() bool { return on }
			gwmNilFlags = gwmWinFlags{maximized: max}
			a, _ := liveApp()
			if dark {
				a.settingsTree = map[string]any{"general": map[string]any{"theme": "dark"}}
			}
			tt := ui.NewTester(a.View, 1200, 760)
			tt.SetDark(dark)
			for range 12 {
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
			}
			tt.Frame()
			if on && !max {
				artThumbShot(t, tt, "window-edge-"+name)
			}
			img := tt.Image()
			b := img.Bounds()
			lum := func(x, y int) int {
				r, g, bl, _ := img.At(x, y).RGBA()
				return int(r+g+bl) / 3 >> 8
			}
			mx, my := b.Dx()*2/3, b.Dy()*2/3
			for _, q := range [][4]int{{mx, 0, mx, 6}, {mx, b.Dy() - 1, mx, b.Dy() - 7}, {0, my, 6, my}, {b.Dx() - 1, my, b.Dx() - 7, my}} {
				if d := lum(q[0], q[1]) - lum(q[2], q[3]); d > 24 || d < -24 {
					n++
				}
			}
			return n
		}
		if n := edges(true, false); n != 4 {
			t.Errorf("%s: %d of 4 edges drawn", name, n)
		}
		if n := edges(true, true); n != 0 {
			t.Errorf("%s: a maximized window shows %d edges", name, n)
		}
		if n := edges(false, false); n != 0 {
			t.Errorf("%s: %d edges where the system draws them", name, n)
		}
	}
}
