package app

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// sbInkLeft is where the first drawn pixel of a row is, from its left
// edge: the icon in it, whatever the row's own box is.
func sbInkLeft(img image.Image, r ui.Rect, sc float32) float32 {
	bx := int(r.X * sc)
	y0, y1 := int((r.Y+2)*sc), int((r.Y+r.H-2)*sc)
	rr, rg, rb, _ := img.At(bx+1, (y0+y1)/2).RGBA()
	d := func(a, b uint32) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	for x := bx + 2; x < int((r.X+60)*sc); x++ {
		for y := y0; y < y1; y++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			if d(cr, rr)+d(cg, rg)+d(cb, rb) > 3*0x3000 {
				return float32(x) / sc
			}
		}
	}
	return -1
}

// Discord (WuSix): the project list sat a few points to the right of the
// Alma/Herdr toggle. Its arrows, and GTD's, stand at the toggle's edge, their
// folders and Add Project's in one column after them.
func TestSbProjectListAligned(t *testing.T) {
	for _, mode := range []string{"project", "gtd"} {
		a, _ := liveApp()
		a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
		a.settingsTree = map[string]any{}
		a.sidebarMode = mode
		ws := "p1"
		a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "p2", Name: "Backend"}}
		a.threads = []api.Thread{{ID: "c1", Title: "Chat one", WorkspaceID: &ws, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}}
		a.sidebarShown = true
		a.sbTouch()
		tt := ui.NewTester(a.View, 1100, 760)
		tt.SetScale(2)
		tt.SetDark(true)
		for range 20 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		img := tt.Image()
		row := func(label string) ui.Rect {
			t.Helper()
			all := tt.FindAll(label)
			if len(all) == 0 {
				t.Fatalf("%s: no %q; texts %q", mode, label, tt.Texts())
			}
			best := all[0]
			for _, r := range all[1:] {
				if r.W > best.W && r.X < 400 {
					best = r
				}
			}
			return best
		}
		seg := row("Alma")
		rows := []string{"Inbox"}
		if mode == "project" {
			rows = []string{"Website", "Backend"}
		}
		icon := float32(-1)
		for _, l := range rows {
			r := row(l)
			lo, hi, ok := shgInk(img, r, seg.X, seg.X+15)
			if mid := (lo + hi) / 2; !ok || mid < seg.X+6 || mid > seg.X+7.5 { // a 12px arrow from the edge
				t.Errorf("%s: %q's arrow is at %v..%v, the toggle starts at %v", mode, l, lo, hi, seg.X)
			}
			lo, _, _ = shgInk(img, r, seg.X+16, seg.X+40)
			if icon < 0 {
				icon = lo
			}
			if lo-icon > 0.6 || icon-lo > 0.6 {
				t.Errorf("%s: %q's icon at x %v, %q's at %v", mode, l, lo, rows[0], icon)
			}
		}
		if mode == "project" {
			if x := sbInkLeft(img, row("Add project"), 2); x-icon > 0.6 || icon-x > 0.6 {
				t.Errorf("Add project's icon at x %v, the projects' at %v", x, icon)
			}
		}
	}
}
