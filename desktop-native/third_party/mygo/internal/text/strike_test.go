//go:build darwin || windows || linux

package text

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// A glyph found in its font's strike is the one the engine draws there,
// whatever was drawn before it, while the atlases fill, make room and are
// forgotten.
func TestGlyphsOfStrikesAreTheEngines(t *testing.T) {
	s := newSystem()
	r := rand.New(rand.NewPCG(1, 2))
	type drawn struct {
		font *Font
		id   uint32
		size float32
	}
	var glyphs []drawn
	for _, st := range []Style{{Size: 13}, {Size: 13, Weight: 700}, {Size: 14, Family: "monospace"}, {Size: 30}} {
		l := s.Shape(Params{Text: "The quick brown fox jumps over 0123456789 {}[]", Style: st, NoWrap: true})
		for _, line := range l.Lines {
			for _, g := range line.Glyphs {
				if g.Font != nil {
					glyphs = append(glyphs, drawn{g.Font, g.ID, st.Size})
				}
			}
		}
	}
	if len(glyphs) == 0 {
		t.Skip("no fonts here")
	}
	rooms, drew := 0, 0
	for frame := 0; frame < 60; frame++ {
		if frame%23 == 22 {
			s.mu.Lock()
			s.clearGlyphs()
			s.mu.Unlock()
		}
		s.BeginFrame()
		scale := []float32{1, 1.5, 2, 3}[r.IntN(4)]
		from := r.IntN(len(glyphs))
		for i := 0; i < 400; i++ {
			g := glyphs[(from+i%90)%len(glyphs)]
			x, shade, opaque := r.Float32()*500, Shade(r.IntN(3)), r.IntN(4) > 0
			gi := s.Glyph(g.font, g.id, scale, x, shade, opaque)
			if s.Full() {
				s.MakeRoom()
				rooms++
				if gi = s.Glyph(g.font, g.id, scale, x, shade, opaque); s.Full() {
					t.Fatal("no room after making some")
				}
			}
			q, n, carry := s.place(g.font, scale, opaque && s.subpixel, x)
			b := s.engine().glyph(g.font, g.id, scale, float32(q)/float32(n), g.font.shadeFor(shade), opaque && s.subpixel)
			if ok := b.w > 0 && b.h > 0; gi.OK != ok {
				t.Fatalf("frame %d: OK is %v, want %v", frame, gi.OK, ok)
			} else if !ok {
				continue
			}
			drew++
			if int(gi.W) != b.w || int(gi.H) != b.h || gi.Left != float32(b.left)+carry || gi.Top != float32(b.top) || gi.Colored != b.color || gi.Subpixel != b.subpixel {
				t.Fatalf("frame %d: %+v, want a glyph of %dx%d at %d,%d+%v", frame, gi, b.w, b.h, b.left, b.top, carry)
			}
			a := s.MaskAtlas
			if gi.inColor() {
				a = s.ColorAtlas
			}
			for y := 0; y < b.h; y++ {
				at, from := ((int(gi.Y)+y)*a.W+int(gi.X))*a.BPP, y*b.w*a.BPP
				if !bytes.Equal(a.Pix[at:at+b.w*a.BPP], b.pix[from:from+b.w*a.BPP]) {
					t.Fatalf("frame %d: the atlas holds another glyph", frame)
				}
			}
		}
		s.EndFrame()
	}
	if rooms == 0 {
		t.Error("the atlas never filled")
	}
	t.Logf("%d glyphs, made room %d times", drew, rooms)
}

// Room made in a frame leaves no strike of a font nothing draws any more.
func TestStrikesGoWithTheirGlyphs(t *testing.T) {
	s := newSystem()
	l := s.Shape(Params{Text: "Aa", Style: Style{Size: 13}, NoWrap: true})
	g := l.Lines[0].Glyphs[0]
	if g.Font == nil {
		t.Skip("no fonts here")
	}
	s.BeginFrame()
	for _, scale := range []float32{1, 2, 3} {
		s.Glyph(g.Font, g.ID, scale, 0, 0, false)
	}
	s.EndFrame()
	s.BeginFrame()
	s.Glyph(g.Font, g.ID, 2, 0, 0, false)
	s.mu.Lock()
	s.makeRoom(false, 1, s.wantSize[0], false)
	s.mu.Unlock()
	if len(s.strikes) != 1 || s.strike != nil {
		t.Fatalf("%d strikes are left, want the one drawn", len(s.strikes))
	}
}

// A reader's glyphs are those Glyph returns, whatever the order of fonts,
// shades and positions, while atlases fill and are cleared under it.
func TestReaderReadsTheSameGlyphs(t *testing.T) {
	s := newSystem()
	r := rand.New(rand.NewPCG(3, 4))
	var fonts []*Font
	for _, st := range []Style{{Size: 13}, {Size: 13, Weight: 700}, {Family: "monospace", Size: 12}} {
		for _, g := range s.Shape(Params{Text: "Hxg", Style: st, NoWrap: true}).Lines[0].Glyphs {
			fonts = append(fonts, g.Font)
		}
	}
	if len(fonts) == 0 {
		t.Skip("no fonts here")
	}
	type want struct {
		f     *Font
		id    uint32
		x     float32
		shade Shade
	}
	seen := 0
	for round := range 200 {
		s.BeginFrame()
		scale, opaque := float32(1+round%2), round%3 == 0
		var asked []want
		var got []GlyphImage
		rd := s.ReadGlyphs(scale, opaque)
		for range 60 {
			w := want{fonts[r.IntN(len(fonts))], uint32(20 + r.IntN(60)), float32(r.IntN(40)) / 4, Shade(r.IntN(3))}
			asked, got = append(asked, w), append(got, rd.Glyph(w.f, w.id, w.x, w.shade))
		}
		if g := rd.Glyph(nil, 1, 0, 0); g.OK {
			t.Fatal("a glyph of no font")
		}
		rd.Close()
		for i, w := range asked {
			if g := s.Glyph(w.f, w.id, scale, w.x, w.shade, opaque); g != got[i] {
				t.Fatalf("round %d, glyph %d: %+v read, %+v alone", round, i, got[i], g)
			}
			if got[i].OK {
				seen++
			}
		}
		if s.Full() { // as a frame does, which is then painted again
			s.MakeRoom()
		}
		s.EndFrame()
		if round%40 == 39 {
			s.mu.Lock()
			s.clearGlyphs()
			s.mu.Unlock()
		}
	}
	if seen < 1000 {
		t.Fatalf("only %d glyphs drawn", seen)
	}
}
