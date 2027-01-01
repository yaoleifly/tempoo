package app

import (
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// powerline is starship's catppuccin prompt: pastel segments, each arrow
// in the colour of the segment before it on the next one's.
const powerline = "\x1b[38;2;243;139;168m\ue0b6\x1b[48;2;243;139;168m\x1b[38;2;17;17;27m me " +
	"\x1b[48;2;250;179;135m\x1b[38;2;243;139;168m\ue0b0\x1b[38;2;17;17;27m ~/dev " +
	"\x1b[48;2;249;226;175m\x1b[38;2;250;179;135m\ue0b0\x1b[38;2;17;17;27m main " +
	"\x1b[49m\x1b[38;2;249;226;175m\ue0b4\x1b[0m "

// An arrow keeps the colour the program gave it, whatever the contrast;
// the letters beside it are still made readable.
func TestTermSeparatorsKeepTheirColour(t *testing.T) {
	th := artTermThemeFor(false)
	peach, yellow := ui.RGB(250, 179, 135), ui.RGB(249, 226, 175)
	if th.readable(peach, yellow) == peach {
		t.Fatal("the pair is readable as it is: the test shows nothing")
	}
	vt := newVT(40, 3)
	vt.Write([]byte("\x1b[48;2;249;226;175m\x1b[38;2;250;179;135m\ue0b0x█\ue0b0"))
	ss := &artTermSession{vt: vt, rows: map[*vtLine]*artTermRow{}}
	l := vt.buf.lines[0]
	for x, want := range []bool{true, false, true, true} {
		if fg, _, _ := th.cellColors(&l.Cells[x]); (fg == peach) != want {
			t.Errorf("cell %d (%q): %v, kept %v, want %v", x, l.Cells[x].R, fg, fg == peach, want)
		}
	}
	rw := ss.row(l, &artTermMetrics{cw: 10, ch: 20}, th)
	if len(rw.seps) != 2 || rw.seps[0] != (artTermSep{0, 0xE0B0, peach}) || rw.seps[1].col != 3 {
		t.Fatalf("separators %+v", rw.seps)
	}
	if rw = ss.row(l, &artTermMetrics{cw: 10, ch: 20}, artTermThemeFor(true)); len(rw.seps) != 2 {
		t.Fatalf("drawn again: %+v", rw.seps)
	}
	vt.Write([]byte("\r\x1b[2K"))
	if rw = ss.row(l, &artTermMetrics{cw: 10, ch: 20}, th); len(rw.seps) != 0 {
		t.Fatalf("left behind after the line was cleared: %+v", rw.seps)
	}
}

// The arrow fills its cell: at the segment's side the segment's colour
// runs from the row's top to its bottom, and the next one's begins in the
// far corners.
func TestTermSeparatorFillsItsCell(t *testing.T) {
	a, _ := liveApp()
	a.sidebarShown = true
	s := a.artS()
	s.lastCurrent = "t1"
	s.wsID, s.threadID = "ws1", "t1"
	s.open, s.contentVisible = true, true
	s.tab = artTabTerminal
	s.term.threadID = "t1"
	ss := &artTermSession{id: "s1", name: "Terminal 1", vt: newVT(100, 24), status: artTermConnected}
	ss.vt.Write([]byte("\r\n" + powerline + "\r\n" + powerline))
	s.term.sessions = []*artTermSession{ss}
	s.term.active = "s1"
	tt := ui.NewTester(a.View, 1280, 760)
	tt.SetScale(2)
	for range 6 {
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	img := tt.Image()
	if dir := os.Getenv("ALMA_TERM_SHOTS"); dir != "" {
		if f, err := os.Create(dir + "/powerline.png"); err == nil {
			_ = png.Encode(f, img)
			f.Close()
		}
	}
	near := func(c color.Color, r, g, b int) bool {
		cr, cg, cb, _ := c.RGBA()
		d := func(v uint32, w int) int { return max(int(v>>8)-w, w-int(v>>8)) }
		return d(cr, r) < 6 && d(cg, g) < 6 && d(cb, b) < 6
	}
	// Two rows of the prompt meet, so a column inside the first segment is
	// one run of its colour, two rows tall, and so must the first pixels of
	// the arrow after it be; its last ones are the next segment's.
	b := img.Bounds()
	run := func(x, r, g, bl int) (n int) {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if near(img.At(x, y), r, g, bl) {
				n++
			}
		}
		return n
	}
	red := func(x int) int { return run(x, 243, 139, 168) }
	peach := func(x int) int { return run(x, 250, 179, 135) }
	tall, start := 0, 0
	for x := b.Min.X; x < b.Max.X; x++ {
		tall = max(tall, red(x))
	}
	if tall < 40 {
		t.Fatalf("no segment on the picture (%d)", tall)
	}
	for x := b.Min.X; x < b.Max.X; x++ {
		if peach(x) > 0 { // the arrow's cell begins
			start = x
			break
		}
	}
	if got := red(start); got < tall-10 { // its slanted edges are blended
		t.Errorf("the arrow's first column is %d px of the segment's colour, the segment %d", got, tall)
	}
	end := start
	for red(end) > 0 {
		end++
	}
	if w := end - start; w < 8 || w > 40 {
		t.Errorf("the arrow is %d px wide", w)
	}
	if got := peach(end + 1); got < tall-1 {
		t.Errorf("past the arrow the next segment is %d px, want %d", got, tall)
	}
	// No other colour between the two: neither a seam nor the muddy arrow.
	for x := start; x < end; x++ {
		if got := red(x) + peach(x); got < tall-16 {
			t.Errorf("column %d: %d px of the two colours, want about %d", x-start, got, tall)
		}
	}
}
