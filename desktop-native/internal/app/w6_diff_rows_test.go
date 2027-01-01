package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A diff's rows are 18 apart and a line that wraps pushes the next one down
// by as many rows as it takes, short or over w6DiffWrapMax lines, in Latin
// and in Chinese (postmortem 766).
func TestDiffWrappedLinesDoNotOverlap(t *testing.T) {
	for _, n := range []int{12, w6DiffWrapMax + 20} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			a := New()
			defer a.Close()
			lines := make([]string, n)
			for i := range lines {
				lines[i] = fmt.Sprintf("row %d", i)
			}
			lines[2] = "row 2 " + strings.Repeat("wait `timeout` abort ", 14) + "tail2"
			lines[4] = "row 4 " + strings.Repeat("唤醒并中止所有等待中的任务，清理所有定时器与文件句柄。", 6) + "tail4"
			key := fmt.Sprintf("diffrows-%d", n)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Background(paletteLight.Background).Padding(16).Children(func() {
					a.w6DiffView(c, paletteLight, key, "", strings.Join(lines, "\n"), "", 1, true)
				})
			}, 700, 520)
			tt.SetScale(2)
			for range 4 {
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
			}
			if st := w6Diffs[key]; n > w6DiffWrapMax {
				if x1DiffWraps[st] == nil {
					t.Fatal("the long diff is not drawn by x1DiffWrapped")
				}
				st.scroll.Y = 0 // it follows the end
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
				tt.Frame()
			}
			artThumbShot(t, tt, "diff-rows-"+fmt.Sprint(n))
			at := func(s string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(s)
				if !ok {
					t.Fatalf("%q is not drawn: %.300q", s, tt.Texts())
				}
				return r
			}
			if a, b := at(lines[0]), at(lines[1]); b.Y-a.Y != w6DiffRow {
				t.Errorf("rows are %.1f apart, not %d", b.Y-a.Y, w6DiffRow)
			}
			for _, i := range []int{2, 4} {
				r, next := at(lines[i]), at(lines[i+1])
				if r.H < 2*w6DiffRow {
					t.Errorf("line %d did not wrap: %.1f high", i, r.H)
				}
				if r.Y+r.H > next.Y+.5 {
					t.Errorf("line %d ends at %.1f, over the next one's top at %.1f", i, r.Y+r.H, next.Y)
				}
				// The words themselves, not only the box the row gives them.
				l := ui.ShapeText(lines[i], w6DiffFont(), r.W)
				if _, h := l.Size(); h > next.Y-r.Y+.5 {
					t.Errorf("line %d's words are %.1f high in a row of %.1f", i, h, next.Y-r.Y)
				}
			}
		})
	}
}
