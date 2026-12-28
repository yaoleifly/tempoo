package app

import (
	"fmt"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// A sidebar row's end buttons stand at the row's end, whatever the
// sidebar's width: dragged narrow, a title with a long first word and a
// long project name kept their min-content width, so the hover × and the
// armed Delete pushed past the row's end and were cut off; in Projects the
// × lay over the title. The × and the armed Delete must keep one distance
// from the row's right edge at every width and on every frame of the drag,
// the title must end before them, and the row keeps its height.
func TestSbRowEndButtonsPinned(t *testing.T) {
	defer func(g string) { gwmGOOS = g }(gwmGOOS)
	dir := os.Getenv("SBROW_SHOTS")
	shot := func(tt *ui.Tester, name string) {
		if dir == "" {
			return
		}
		f, err := os.Create(dir + "/" + name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	frames := func(tt *ui.Tester, n int) {
		for i := 0; i < n; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	const target = "Internationalization checklist for the sidebar"
	titles := []string{"35新加坡元汇率换算", target, "短", "Ship pricing page"}
	for _, goos := range []string{"darwin", "windows"} {
		for _, mode := range []string{"simple", "project"} {
			gwmGOOS = goos
			name := goos[:3] + "-" + mode
			a, _ := liveApp()
			a.settingsTree = map[string]any{}
			a.sidebarMode = mode
			a.sbInit()
			a.sb.width, a.sb.widthSaved = 256, 256
			a.sb.projFilter = map[string]uint8{}
			ws := "p1"
			a.sb.workspaces = []api.Workspace{{ID: ws, Name: "alma-desktop-native-mygo", Path: "/src/alma-desktop-native-mygo", ShowInList: true}}
			a.threads = nil
			for i, ti := range titles {
				a.threads = append(a.threads, api.Thread{ID: "t" + itoa(i+1), Title: ti, WorkspaceID: &ws,
					UpdatedAt: time.Now().UTC().Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)})
			}
			a.current = "t1"
			a.state("t1").data = &api.ThreadWithMessages{Thread: a.threads[0]}
			tt := ui.NewTester(a.View, 1000, 700)
			tt.SetScale(2)
			frames(tt, 30)

			// rects: the row (the widest element named by the title), its
			// title text (the narrowest), and the end button by label.
			rects := func(label string) (row, text, btn ui.Rect, ok bool) {
				for _, r := range tt.FindAll(target) {
					if r.W > row.W {
						row = r
					}
					if text.W == 0 || r.W < text.W {
						text = r
					}
				}
				btn, ok = tt.Find(label)
				return row, text, btn, ok && row.W > 0
			}
			gaps := map[string]float32{}
			var idleH float32
			check := func(tag, label string) {
				t.Helper()
				row, text, btn, ok := rects(label)
				if !ok {
					t.Errorf("%s %s: no row or no %q", name, tag, label)
					return
				}
				gap := row.X + row.W - (btn.X + btn.W)
				t.Logf("%-11s %-12s w=%5.1f row.right=%6.1f btn=[%6.1f..%6.1f] right-gap=%5.2f title.right=%6.1f", name, tag, a.sb.width, row.X+row.W, btn.X, btn.X+btn.W, gap, text.X+text.W)
				if g, seen := gaps[label]; seen && math.Abs(float64(g-gap)) > 0.5 {
					t.Errorf("%s %s: %q stands %.2f from the row's end, %.2f at another width", name, tag, label, gap, g)
				}
				if _, seen := gaps[label]; !seen {
					gaps[label] = gap
				}
				if gap < 0 {
					t.Errorf("%s %s: %q runs %.2f past the row's end", name, tag, label, -gap)
				}
				if text.X+text.W > btn.X+0.5 {
					t.Errorf("%s %s: the title ends at %.1f, over %q at %.1f", name, tag, text.X+text.W, label, btn.X)
				}
				if idleH > 0 && math.Abs(float64(row.H-idleH)) > 0.5 {
					t.Errorf("%s %s: the row is %.2f tall with %q, %.2f without", name, tag, row.H, label, idleH)
				}
			}
			hover := func() {
				row, _, _, _ := rects("Delete")
				tt.Move(row.X+20, row.Y+row.H/2)
				frames(tt, 20)
			}
			edge := func() float32 { return sidebarMargin + a.sb.width - 1.5 }
			drag := func(to float32, mid func()) {
				x0, dx := edge(), to-a.sb.width
				tt.Press(x0, 400)
				frames(tt, 2)
				for i := 1; i <= 8; i++ {
					tt.Move(x0+dx*float32(i)/8, 400)
					frames(tt, 1)
					if i == 4 && mid != nil {
						mid()
					}
				}
				tt.Release(edge(), 400)
				frames(tt, 10)
			}
			for _, w := range []float32{sbMinW(), 256, 340, 500} {
				drag(w, nil)
				if idleH == 0 {
					for _, r := range tt.FindAll(target) {
						idleH = max(idleH, r.H)
					}
				}
				if a.sb.width != w {
					t.Fatalf("%s: dragged to %.0f, width %.1f", name, w, a.sb.width)
				}
				hover()
				check(fmt.Sprintf("hover@%.0f", w), "Delete")
				shot(tt, fmt.Sprintf("%s-hover-%03.0f", name, w))
				d, _ := tt.Find("Delete")
				tt.Click("Delete")
				frames(tt, 15)
				_ = d
				check(fmt.Sprintf("armed@%.0f", w), "Click again to confirm")
				shot(tt, fmt.Sprintf("%s-armed-%03.0f", name, w))
				a.armedDelete = ""
				tt.Move(600, 400)
				frames(tt, 15)
			}
			// Mid-drag: the armed Delete stays out while the handle moves
			// (armed without the pointer on it: it only leaves when the
			// pointer has been on it and goes).
			a.armedDelete, a.armedAt, a.armedHovered = "t2", tt.Now(), false
			frames(tt, 5)
			for _, w := range []float32{300, sbMinW()} {
				drag(w, func() {
					check(fmt.Sprintf("mid-drag→%.0f", w), "Click again to confirm")
					shot(tt, fmt.Sprintf("%s-middrag-%03.0f", name, w))
				})
				a.armedDelete, a.armedAt, a.armedHovered = "t2", tt.Now(), false
				frames(tt, 3)
			}
		}
	}
}
