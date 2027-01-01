package app

import (
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Discord (Alex): one new-chat button, the window's, on either side — on
// Herdr it is New tab, and the header's own pen is gone. The computer, the
// outer choice, is in the foot on both sides, out of the tabs' way.
func TestAlexSidebarHead(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a, _ := liveApp()
		a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
		tt := ui.NewTester(a.View, 1200, 760)
		tt.SetDark(dark)
		settle := func() {
			for range 4 {
				tt.Advance(200 * time.Millisecond)
				tt.Frame()
			}
		}
		settle()
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		check := func(side, seg, pen string) {
			t.Helper()
			host, ok := tt.Find(hdsHostName(nil))
			if !ok {
				t.Fatalf("%s %s: no computer picker; texts %q", scheme, side, tt.Texts())
			}
			sw, ok := tt.Find(seg)
			if !ok {
				t.Fatalf("%s %s: no %s segment", scheme, side, seg)
			}
			if sw.Y > 80 || host.Y < 700 {
				t.Fatalf("%s %s: the toggle at y %v, want it under the strip; the computer at y %v, want it in the foot", scheme, side, sw.Y, host.Y)
			}
			if n := len(tt.FindAll(pen)); n != 1 {
				t.Fatalf("%s %s: %d %q buttons, want 1", scheme, side, n, pen)
			}
			// One cluster after the traffic lights, as Amp's: the toggle,
			// back and forward, search, the pen, on one line.
			var xs []float32
			var y0 float32
			for i, l := range []string{"Collapse Sidebar", a.cvNavLabel(true), a.cvNavLabel(false), "Search", pen} {
				r, ok := tt.Find(l)
				if !ok {
					t.Fatalf("%s %s: no %q in the cluster", scheme, side, l)
				}
				if i == 0 {
					y0 = r.Y
				} else if d := r.Y - y0; d > 1 || d < -1 {
					t.Fatalf("%s %s: %q at y %v, the toggle at %v", scheme, side, l, r.Y, y0)
				}
				if len(xs) > 0 && r.X <= xs[len(xs)-1] {
					t.Fatalf("%s %s: %q (x %v) is not after %v", scheme, side, l, r.X, xs)
				}
				xs = append(xs, r.X)
			}
			if gwmGOOS == "darwin" && xs[0] > 120 {
				t.Fatalf("%s %s: the cluster starts at x %v, not after the traffic lights", scheme, side, xs[0])
			}
			if dir := os.Getenv("ALMA_ALEX_SHOTS"); dir != "" {
				if f, err := os.Create(dir + "/alex-" + scheme + "-" + side + ".png"); err == nil {
					_ = png.Encode(f, tt.Image())
					f.Close()
				}
			}
		}
		check("alma", "Alma", "New Chat")
		a.navigate("/agents")
		settle()
		if !herdr.IsAgentsPath(a.cvRoute()) {
			t.Fatalf("not on the Herdr side: %q", a.cvRoute())
		}
		check("herdr", "Herdr", "New tab")
		if _, ok := tt.Find("New Chat"); ok {
			t.Fatalf("%s herdr: the window's button still says New Chat", scheme)
		}
		// Closed, the cluster stays where it was.
		a.sidebarShown = false
		settle()
		if r, ok := tt.Find("Expand Sidebar"); !ok || (gwmGOOS == "darwin" && r.X > 120) {
			t.Fatalf("%s closed: the toggle at %v (%v)", scheme, r, ok)
		}
		if dir := os.Getenv("ALMA_ALEX_SHOTS"); dir != "" {
			if f, err := os.Create(dir + "/alex-" + scheme + "-closed.png"); err == nil {
				_ = png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
}
