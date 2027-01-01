package ui

import (
	"image"
	"testing"
)

// edgeInk is how much the darkness of img changes from pixel to pixel along
// its rows: sharp letters change more than soft ones.
func edgeInk(img image.Image) (sum int) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		was := -1
		for x := b.Min.X; x < b.Max.X; x++ {
			r, _, _, _ := img.At(x, y).RGBA()
			if v := int(r >> 8); was < 0 {
				was = v
			} else {
				sum += (v - was) * (v - was)
				was = v
			}
		}
	}
	return sum
}

// Glyphs drawn under a transform that enlarges, as the labels of a diagram
// shown larger, are as sharp as the same text at that size: they were read
// small and stretched. alma patch
func TestGlyphsSharpWhenEnlarged(t *testing.T) {
	const text = "Merge illwill 0142"
	draw := func(size, grow float32) *Tester {
		glyphs := Shape(text, Font{Size: size})
		tt := NewTester(func(c *Context) {
			Box(c).Fill().Background(RGB(255, 255, 255)).Draw(func(p *Painter, r Rect) {
				paint := func() { p.Glyphs(glyphs, 10/grow, 40/grow, RGB(0, 0, 0)) }
				if grow == 1 {
					paint()
					return
				}
				p.Transform(Scaling(grow, grow), 0, 0, paint)
			})
		}, 420, 70)
		tt.Frame()
		return tt
	}
	for _, grow := range []float32{1.3, 2, 2.9} {
		size := 26 / grow
		whole := edgeInk(draw(26, 1).Image())
		grown := edgeInk(draw(size, grow).Image())
		if whole == 0 || float64(grown) < 0.8*float64(whole) { // 0.55, 0.27, 0.14 when stretched
			t.Errorf("×%v: the edges measure %d, %d at that size", grow, grown, whole)
		}
	}
}

// Nothing changes for glyphs that aren't enlarged.
func TestGlyphGrowth(t *testing.T) {
	for _, c := range []struct {
		m    Transform
		want float32
	}{{Transform{}, 1}, {Scaling(1.05, 1.05), 1}, {Scaling(0.5, 0.5), 1}, {Scaling(1, 2), 1}, {Translation(5, 7), 1}, {Scaling(1.5, 1.5), 1.5}, {Scaling(1.51, 1.51), 1.51}, {Scaling(9, 9), 4}} {
		p := &Painter{scale: 2, transform: c.m.m}
		if got := p.glyphGrowth(); got != c.want {
			t.Errorf("%+v: %v, want %v", c.m, got, c.want)
		}
	}
}

// A diagram being zoomed is drawn at a new size every frame: the letters of
// the last one are there and sharp, however many sizes came before.
func TestGlyphsThroughAZoom(t *testing.T) {
	glyphs := Shape("Merge illwill 0142 the quick brown fox", Font{Size: 13})
	grow := float32(1.1)
	tt := NewTester(func(c *Context) {
		Box(c).Fill().Background(RGB(255, 255, 255)).Draw(func(p *Painter, r Rect) {
			p.Transform(Scaling(grow, grow), 0, 0, func() { p.Glyphs(glyphs, 5, 20, RGB(0, 0, 0)) })
		})
	}, 1000, 100)
	first := 0
	for i := range 400 {
		grow = 1.1 + 2.8*float32(i)/400
		tt.Invalidate()
		tt.Frame()
		if i == 0 {
			first = edgeInk(tt.Image())
		}
	}
	if last := edgeInk(tt.Image()); first == 0 || last < first {
		t.Errorf("the edges measure %d after the zoom, %d before it", last, first)
	}
}
