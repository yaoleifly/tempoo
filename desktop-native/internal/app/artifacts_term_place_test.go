package app

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// placeholders is one row of a virtual placement as programs print it: the
// id in the colour, the row on the first cell, the rest going on from it.
func placeholders(sgr string, row, cols int) string {
	return "\x1b[" + sgr + "m" + string(vtPlaceholder) + string(vtPlaceMarks[row]) + string(vtPlaceMarks[0]) +
		strings.Repeat(string(vtPlaceholder), cols-1) + "\x1b[39m"
}

func rowImgs(vt *vtTerm, y int) []artTermImgRun {
	ss := &artTermSession{vt: vt, rows: map[*vtLine]*artTermRow{}}
	return ss.row(vt.buf.lines[y], &artTermMetrics{cw: 10, ch: 20}, artTermThemeFor(true)).imgs
}

func TestTermPlaceMarks(t *testing.T) {
	if vtRuneWidth(vtPlaceholder) != 1 {
		t.Error("a placeholder takes one cell")
	}
	for i, r := range vtPlaceMarks {
		if vtPlaceMark(r) != i {
			t.Errorf("mark %U is %d, want %d", r, vtPlaceMark(r), i)
		}
		if vtRuneWidth(r) != 0 {
			t.Errorf("mark %U takes a cell of its own", r)
		}
	}
	if vtPlaceMark('a') != -1 || vtPlaceMark(0x1d245) != -1 {
		t.Error("not a mark")
	}
}

// What agy sends for an avatar: the picture, a virtual placement of it,
// then text whose cells are the picture's.
func TestTermKittyPlaceholders(t *testing.T) {
	vt := imgVT(20, 6)
	id := 0x12ab07
	sgr := "38;2;18;171;7"
	pix := bytes.Repeat([]byte{0, 0, 255, 255}, 40*40)
	vt.Write([]byte(kittyCmds(fmt.Sprintf("a=t,f=32,s=40,v=40,i=%d,q=2", id), pix)))
	vt.Write([]byte(fmt.Sprintf("\x1b_Ga=p,U=1,i=%d,c=4,r=2,q=2;\x1b\\", id)))
	if x, y, _ := vt.Cursor(); x != 0 || y != 0 || len(vt.reply) != 0 {
		t.Fatalf("a virtual placement moved the cursor to %d,%d or answered %q", x, y, vt.reply)
	}
	vt.Write([]byte("a" + placeholders(sgr, 0, 4) + "b\r\n " + placeholders(sgr, 1, 4) + "c"))
	virt := vt.kittyVirt[id]
	if virt == 0 {
		t.Fatal("no virtual placement")
	}
	for y := range 2 {
		got := rowImgs(vt, y)
		if len(got) != 1 || got[0] != (artTermImgRun{col: 1, n: 4, id: virt, ix: 0, iy: y}) {
			t.Errorf("row %d: %+v", y, got)
		}
	}
	// Copied or searched, they are blanks.
	if got := vt.buf.lines[0].text(0, 20); strings.TrimRight(got, " ") != "a    b" {
		t.Errorf("text %q", got)
	}
	// Placed again as it was: nothing is drawn again. In another size: it is.
	ver := vt.buf.lines[0].Ver
	vt.Write([]byte(fmt.Sprintf("\x1b_Ga=p,U=1,i=%d,c=4,r=2,q=2\x1b\\", id)))
	if vt.kittyVirt[id] != virt || vt.buf.lines[0].Ver != ver {
		t.Error("the same placement made a new picture")
	}
	vt.Write([]byte(fmt.Sprintf("\x1b_Ga=p,U=1,i=%d,c=8,r=4,q=2\x1b\\", id)))
	if vt.kittyVirt[id] == virt || vt.buf.lines[0].Ver == ver || vt.Image(virt) != nil {
		t.Error("another size kept the old picture")
	}
	// An image shown nowhere yet is not swept away.
	vt.sweepImages(0)
	if vt.Image(vt.kittyVirt[id]) == nil {
		t.Error("swept")
	}
	ver = vt.buf.lines[0].Ver
	vt.Write([]byte(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id)))
	if len(vt.kittyVirt) != 0 || len(vt.kittyIDs) != 0 || vt.buf.lines[0].Ver == ver || len(rowImgs(vt, 0)) != 0 {
		t.Error("deleted, it still shows")
	}
}

// The ways a placeholder can name its part of the image.
func TestTermPlaceholderForms(t *testing.T) {
	vt := imgVT(20, 6)
	pix := bytes.Repeat([]byte{0, 0, 255, 255}, 40*40)
	for _, id := range []int{42, 2<<24 | 42} {
		vt.Write([]byte(kittyCmds(fmt.Sprintf("a=T,U=1,f=32,s=40,v=40,i=%d,c=4,r=2,q=2", id), pix)))
	}
	low, high := vt.kittyVirt[42], vt.kittyVirt[2<<24|42]
	if low == 0 || high == 0 || low == high {
		t.Fatalf("placements %d, %d", low, high)
	}
	p, m := string(vtPlaceholder), func(i int) string { return string(vtPlaceMarks[i]) }
	for _, c := range []struct {
		name, in string
		want     []artTermImgRun
	}{
		{"every mark given", p + m(1) + m(2) + p + m(1) + m(3), []artTermImgRun{{0, 2, low, 2, 1}}},
		{"none: the first cell, then on", p + p + p, []artTermImgRun{{0, 3, low, 0, 0}}},
		{"only rows", p + m(1) + p + m(1), []artTermImgRun{{0, 2, low, 0, 1}}},
		{"another row starts over", p + m(0) + p + m(1), []artTermImgRun{{0, 1, low, 0, 0}, {1, 1, low, 0, 1}}},
		{"the id's high byte goes on", p + m(0) + m(0) + m(2) + p + p + m(0) + m(2), []artTermImgRun{{0, 3, high, 0, 0}}},
		{"text between", p + m(0) + m(1) + "x" + p, []artTermImgRun{{0, 1, low, 1, 0}, {2, 1, low, 0, 0}}},
		{"no such image", "\x1b[38;5;43m" + p + p, nil},
	} {
		vt.Write([]byte("\x1b[2J\x1b[H\x1b[38;5;42m" + c.in + "\x1b[0m"))
		if got := rowImgs(vt, 0); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// On the screen: a picture that isn't the box's shape is in its middle,
// whole, and no missing-glyph box is drawn, with or without a picture.
func TestTermPlaceholderShot(t *testing.T) {
	a, _ := liveApp()
	a.sidebarShown = true
	s := a.artS()
	s.lastCurrent = "t1"
	s.wsID, s.threadID = "ws1", "t1"
	s.open, s.contentVisible = true, true
	s.tab = artTabTerminal
	s.term.threadID = "t1"
	ss := &artTermSession{id: "s1", name: "Terminal 1", vt: newVT(100, 24), status: artTermConnected}
	s.term.sessions = []*artTermSession{ss}
	s.term.active = "s1"
	tt := ui.NewTester(a.View, 1280, 760)
	frames := func() {
		for range 4 {
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
	}
	// count is the pixels near a colour, and the box they are in.
	count := func(ok func(color.NRGBA) bool) (n, w, h int) {
		img := tt.Image()
		b := img.Bounds()
		x0, y0, x1, y1 := b.Max.X, b.Max.Y, 0, 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if ok(color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)) {
					n++
					x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
				}
			}
		}
		return n, x1 - x0, y1 - y0
	}
	blue := func(c color.NRGBA) bool { return c.B > 230 && c.R < 30 && c.G < 30 }
	red := func(c color.NRGBA) bool { return c.R > 200 && c.G < 60 && c.B < 60 }
	frames()
	// A 120×60 picture, 16 columns and 8 rows; below it an image that never came.
	var out bytes.Buffer
	out.WriteString(kittyCmds("a=t,f=32,s=120,v=60,i=7,q=2", bytes.Repeat([]byte{0, 0, 255, 255}, 120*60)))
	out.WriteString("\x1b_Ga=p,U=1,i=7,c=16,r=8,q=2\x1b\\")
	for y := range 8 {
		out.WriteString("  " + placeholders("38;2;0;0;7", y, 16) + "  agy\r\n")
	}
	out.WriteString("  " + placeholders("38;2;255;0;0", 0, 16) + "\r\n$ ")
	ss.vt.Write(out.Bytes())
	frames()
	n, w, h := count(blue)
	if dir := os.Getenv("ALMA_TERM_SHOTS"); dir != "" {
		if f, err := os.Create(dir + "/term-placeholders.png"); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
	cw, ch := ss.vt.cellW, ss.vt.cellH
	bw, bh := 16*cw, 8*ch
	k := min(bw/120, bh/60)
	if near := func(a int, b float32) bool { return float32(a) > b-3 && float32(a) < b+3 }; !near(w, 120*k) || !near(h, 60*k) || n < w*h*95/100 {
		t.Errorf("%d pixels in %d×%d, want %.0f×%.0f", n, w, h, 120*k, 60*k)
	}
	if n, _, _ := count(red); n != 0 {
		t.Errorf("an image that never came draws %d pixels", n)
	}
}
