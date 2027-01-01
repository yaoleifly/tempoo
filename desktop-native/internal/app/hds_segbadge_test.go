package app

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A sidebar tab's count is laid out with its label, so the tab centres the
// two and the count stays in its own tab. It used to hang off the label
// outside the layout, and in a sidebar of the usual width Herdr's "1" sat
// against the Desktop tab's monitor.
func TestHdsSegmentBadgeStaysInItsTab(t *testing.T) {
	for _, sw := range []float32{240, 260, 300, 360} {
		for _, k := range []int{1, 12, -1, -12} { // negative: the tabs hug their words
			n, hug := max(k, -k), k < 0
			t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
			a := New()
			a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
			tt := ui.NewTester(func(c *ui.Context) {
				pl := a.palette(c)
				hdsBitmaps()
				ui.Column(c).Fill().Background(pl.Background).Padding(8, 8.125).Children(func() {
					row := ui.Row(c).FillWidth().Height(22.75)
					tw := (sw - 16.25 - 4) / hdsSides
					if hug {
						row.Gap(hdsSegGap)
						tw = 0
					}
					row.Children(func() {
						a.hdsSegment(c, pl, hdsSideAlma, hdsSideAlma, "Alma", "Alma", hdsAlmaIcon(), nil, 0, tw, hug, false)
						a.hdsSegment(c, pl, hdsSideAlma, hdsSideHerdr, "Herdr", "Herdr", hdsBitmapSource(hdsHerdrBM), nil, n, tw, hug, false)
						a.hdsSegment(c, pl, hdsSideAlma, hdsSideScreen, "Desktop", "Desktop", nil, hdsIMonitor, 0, tw, hug, false)
					})
				})
			}, int(sw), 40)
			tt.SetScale(2)
			for range 30 { // the count's 200ms entrance
				tt.Advance(16e6)
				tt.Frame()
			}
			widest := func(s string) ui.Rect {
				var w ui.Rect
				for _, r := range tt.FindAll(s) {
					if r.W > w.W {
						w = r
					}
				}
				return w
			}
			tab, desk := widest("Herdr"), widest("Desktop")
			count, ok := tt.Find(fmt.Sprint(n))
			if !ok || tab.W == 0 || desk.W == 0 {
				t.Fatalf("width %v: count %v tab %v desktop %v; texts %q", sw, ok, tab, desk, tt.Texts())
			}
			if count.X+count.W > tab.X+tab.W-2 || count.X < tab.X || count.X+count.W > desk.X-2 {
				t.Errorf("width %v count %d hug %v: the count %v leaves its tab %v (Desktop at %v)", sw, n, hug, count, tab, desk)
			}
			if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
				var buf bytes.Buffer
				_ = png.Encode(&buf, tt.Image())
				_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("hds-badge-%v-%d.png", sw, k)), buf.Bytes(), 0o644)
			}
		}
	}
}
