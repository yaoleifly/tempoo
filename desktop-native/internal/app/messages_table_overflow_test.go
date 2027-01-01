package app

import (
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tableFrameRight is the right edge, in DIPs, of the red table frame the
// image shows on row y: the rightmost red pixel there, or -1.
func tableFrameRight(img *image.RGBA, y int) int {
	right := -1
	b := img.Bounds()
	for x := b.Min.X; x < b.Max.X; x++ {
		c := img.RGBAAt(x, y)
		if c.R > 200 && c.G < 90 && c.B < 90 {
			right = x
		}
	}
	return right
}

func tableSettle(tt *ui.Tester) {
	for range 8 {
		tt.Advance(30 * time.Millisecond)
		tt.Frame()
	}
}

func tableOverflowTester(src string, w int) *ui.Tester {
	th := markdown.Theme{}
	msgProseTheme(&th, theme.Light())
	// The reply's table has no frame: draw one, red, to measure by.
	th.TableBorder, th.TableNoFrame = ui.Hex("#ff0000"), false
	opts := &markdown.Options{Theme: &th}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Background(ui.Hex("#ffffff")).Grow(1).Padding(20, 16).Children(func() {
			markdown.View(c, src, opts)
		})
	}, w, 600)
	tt.Frame()
	tableSettle(tt)
	return tt
}

// TestTableRowsStayInFrame: a chat table's rows are as wide as its frame.
// Cells wrap their words to fit the column, and where even their longest
// words do not fit, the frame and the rows scroll sideways together; a
// row's text never runs past the frame (Discord: 最新版渲染的表格存在内容行
// 横向溢出表格). The rows' columns line up as they shrink.
func TestTableRowsStayInFrame(t *testing.T) {
	const w = 420
	t.Run("wraps", func(t *testing.T) {
		long := "a fairly long sentence of ordinary words that is far wider than this narrow window on one line"
		tt := tableOverflowTester("| Name | Description |\n|---|---|\n| alpha | "+long+" |\n", w)
		r, ok := tt.Find(long)
		if !ok {
			t.Fatalf("no cell text in %q", tt.Texts())
		}
		img := tt.Image()
		frame := tableFrameRight(img, int(r.Y+r.H/2))
		if frame < 0 {
			t.Fatal("no table frame on the row")
		}
		if frame > w-16 {
			t.Errorf("frame ends at %d, past the column (%d)", frame, w-16)
		}
		if got := r.X + r.W; got > float32(frame)+0.5 {
			t.Errorf("row text ends at %.1f, past the table frame at %d", got, frame)
		}
		if r.H < 30 {
			t.Errorf("long cell did not wrap: %.1f high", r.H)
		}
	})
	t.Run("CJK last column wraps", func(t *testing.T) {
		// The reported table: Chinese with no spaces in its last column.
		why := "「知识库」是业务方在说的词；「切块/混合召回」是能干活的人说的词"
		src := "| 原来 | 改成 | 为什么 |\n|---|---|---|\n" +
			"| RAG 检索 | **知识库构建**（文档切块、向量与关键词混合召回） | " + why + " |\n" +
			"| Text-to-SQL | **Text-to-SQL 取数** | 加「取数」二字，直接对上你的岗位语言 |\n"
		tt := tableOverflowTester(src, 640)
		r, ok := tt.Find(why)
		if !ok {
			t.Fatalf("no cell text in %q", tt.Texts())
		}
		frame := tableFrameRight(tt.Image(), int(r.Y+r.H/2))
		if frame < 0 || frame > 640-16 {
			t.Fatalf("table frame ends at %d, want within the column (%d)", frame, 640-16)
		}
		if got := r.X + r.W; got > float32(frame)+0.5 {
			t.Errorf("row text ends at %.1f, past the table frame at %d", got, frame)
		}
		if r.H < 30 {
			t.Errorf("the CJK cell did not wrap: %.1f high", r.H)
		}
	})
	t.Run("fills the text's width", func(t *testing.T) {
		// A small table is as wide as the text around it, and its first
		// column starts where that text does.
		tt := tableOverflowTester("Before\n\n| Key | Value |\n|---|---|\n| alpha | 1 |\n", w)
		text, _ := tt.Find("Before")
		r, ok := tt.Find("alpha")
		if !ok {
			t.Fatalf("no cell text in %q", tt.Texts())
		}
		frame := tableFrameRight(tt.Image(), int(r.Y+r.H/2))
		if frame < w-16-2 || frame > w-16 {
			t.Errorf("table frame ends at %d, want the column's end (%d)", frame, w-16)
		}
		if d := r.X - text.X; d < 0 || d > 1.5 { // the frame's own line
			t.Errorf("the first column starts at %.1f, the text at %.1f", r.X, text.X)
		}
	})
	t.Run("scrolls together", func(t *testing.T) {
		token := strings.Repeat("x", 120)
		long := "a fairly long sentence of ordinary words that wraps"
		tt := tableOverflowTester("| Name | Description | Value |\n|---|---|---|\n| alpha | "+long+" | 1 |\n| beta | short | "+token+" |\n", w)
		r0, ok := tt.Find(token)
		if !ok {
			t.Fatalf("no cell text in %q", tt.Texts())
		}
		// The columns line up: each row's cells start where the header's do.
		for _, col := range [][]string{{"Description", long, "short"}, {"Value", "1", token}} {
			h, _ := tt.Find(col[0])
			for _, cell := range col[1:] {
				if r, _ := tt.Find(cell); r.X < h.X-0.5 || r.X > h.X+0.5 {
					t.Errorf("%q starts at %.1f, its column (%q) at %.1f", cell, r.X, col[0], h.X)
				}
			}
		}
		y := r0.Y + r0.H/2
		tt.Scroll(w/2, y, 5000, 0)
		tableSettle(tt)
		r, _ := tt.Find(token)
		if r.X >= r0.X {
			t.Fatalf("the table did not scroll sideways: text at %.1f, was %.1f", r.X, r0.X)
		}
		img := tt.Image()
		frame := tableFrameRight(img, int(y))
		if frame < 0 {
			t.Fatal("no table frame on the row once scrolled to its end")
		}
		if got := r.X + r.W; got > float32(frame)+0.5 {
			t.Errorf("row text ends at %.1f, past the table frame at %d", got, frame)
		}
	})
}
