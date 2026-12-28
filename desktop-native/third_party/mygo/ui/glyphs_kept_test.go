package ui

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

// forgetFonts has the text system let go of its fonts, as it does once a
// session has used many, and with others take fonts and texts of the same
// numbers since.
func forgetFonts(t *testing.T, tt *Tester, others bool) {
	t.Helper()
	gen := TextGeneration()
	for i := range 600 {
		Shape("x", Font{Size: 5 + float32(i)*0.13})
	}
	tt.rt.text.EndFrame()
	if TextGeneration() == gen {
		t.Skip("this system keeps its fonts")
	}
	for i := 0; others && i < 40; i++ {
		Shape("MWMWMWMW@#%", Font{Family: "monospace", Size: 40 + float32(i)})
	}
}

// paintedGlyphs paints the frame, as the runtime does until its glyphs all
// fit, and returns them but for where the atlas has them.
func paintedGlyphs(t *testing.T, tt *Tester) []scene.Glyph {
	t.Helper()
	tt.rt.text.BeginFrame()
	tt.rt.paint(tt.rt.c.root, 500, 100, 2)
	for try := 0; tt.rt.text.Full(); try++ {
		if try == 8 {
			t.Fatal("the glyphs never fit")
		}
		tt.rt.text.MakeRoom()
		tt.rt.paint(tt.rt.c.root, 500, 100, 2)
	}
	out := slices.Clone(tt.rt.scene.Glyphs)
	for i := range out {
		out[i].U, out[i].V = 0, 0
	}
	return out
}

// Glyphs an app keeps, as those of a formula, are drawn again after the
// text system let go of the fonts they were shaped with: they drew other
// characters, in other fonts and over each other, or crashed (Discord:
// alex, formulas in Alma Web).
func TestGlyphsKeptOutliveTheirFonts(t *testing.T) {
	const s = "T_θ(E[23,123), Z50) 漢字 fi"
	font := Font{Size: 17}
	kept := Shape(s, font)
	for i := range kept {
		kept[i].X += 3 // placed by the app
	}
	glyphs := kept
	tt := NewTester(func(c *Context) {
		Box(c).Fill().Draw(func(p *Painter, r Rect) { p.Glyphs(glyphs, r.X+10, r.Y+40, RGB(20, 40, 60)) })
	}, 500, 100)
	tt.Frame()
	before := paintedGlyphs(t, tt)
	if len(before) < 15 {
		t.Fatalf("%d glyphs painted", len(before))
	}
	for round := range 4 {
		forgetFonts(t, tt, round%2 == 1)
		after := paintedGlyphs(t, tt)
		if len(after) != len(before) {
			t.Fatalf("round %d: %d glyphs painted, %d before", round, len(after), len(before))
		}
		for i := range after {
			if after[i] != before[i] {
				t.Fatalf("round %d: glyph %d is %+v, was %+v", round, i, after[i], before[i])
			}
		}
	}
}

// So does text laid out and kept.
func TestTextLayoutKeptOutlivesItsFonts(t *testing.T) {
	kept := ShapeText("Kept text\nof two lines", Font{Size: 17}, 400)
	tt := NewTester(func(c *Context) {
		Box(c).Fill().Draw(func(p *Painter, r Rect) { p.TextLayout(kept, r.X+10, r.Y+10, RGB(20, 40, 60)) })
	}, 500, 100)
	tt.Frame()
	before := paintedGlyphs(t, tt)
	forgetFonts(t, tt, true)
	after := paintedGlyphs(t, tt)
	if len(before) == 0 || len(after) != len(before) {
		t.Fatalf("%d glyphs painted, %d before", len(after), len(before))
	}
	for i := range after {
		if after[i] != before[i] {
			t.Fatalf("glyph %d is %+v, was %+v", i, after[i], before[i])
		}
	}
}
