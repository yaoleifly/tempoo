package ui

import (
	"math"
	"sync/atomic"

	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/internal/text"
)

// Font is a font for text a Painter draws itself (Shape): a family list
// as Element.Font takes it, a size in DIPs (14 when 0), a weight from 100
// to 900 (400 when 0), italics, and OpenType features as
// Element.FontFeatures takes them, comma separated.
type Font struct {
	Family   string
	Size     float32
	Weight   int
	Italic   bool
	Features string
	// Lang is the language of the text, as for Element.Lang; "" is the
	// language the app shows.
	Lang string
	// LineHeight is the height of a line of text ShapeText and
	// ShapeRichText lay out, as a multiple of Size, as Element.LineHeight
	// takes it: 1.8 gives CJK prose its usual leading. 0 takes the font's
	// own. Metrics and Shape ignore it.
	LineHeight float32
	// Thicken draws the glyphs with a thicker stroke, as Ghostty's
	// font-thicken: on macOS, with Core Text's font smoothing at its
	// strongest, whatever the color and the user's setting. It changes
	// nothing elsewhere.
	Thicken bool
	// Antialiased draws the glyphs without font smoothing, thinner, as
	// browsers draw text styled -webkit-font-smoothing: antialiased on
	// macOS, for drawings that match a web page's. It changes nothing
	// elsewhere.
	Antialiased bool
}

func (f Font) style() text.Style {
	return text.Style{Family: f.Family, Size: f.Size, Weight: f.Weight, Italic: f.Italic, Features: f.Features, Lang: f.Lang, LineHeight: f.LineHeight}
}

// FontMetrics are the vertical metrics of a font, in DIPs: how far its
// glyphs reach above and below the baseline, and the gap it leaves
// between lines.
type FontMetrics struct {
	Ascent, Descent, LineGap float32
}

// Metrics returns the font's metrics.
func (f Font) Metrics() FontMetrics {
	style := f.style()
	style.LineHeight = 0
	a, d, h := text.Shared().Metrics(style)
	return FontMetrics{Ascent: a, Descent: d, LineGap: max(h-a-d, 0)}
}

// Glyph is a glyph of text that Shape placed, which Painter.Glyphs draws.
type Glyph struct {
	// Cluster is the rune of the text the glyph's cluster starts at, and
	// Runes how many runes the cluster holds: a ligature holds several,
	// and so does a character with combining marks, whose glyphs share
	// the cluster.
	Cluster, Runes int
	// X is the left of the glyph's advance from the start of the text,
	// and Advance its width. Move X to draw the glyph elsewhere, as in the
	// cell of a grid.
	X, Advance float32

	font  *text.Font
	id    uint32
	thick bool
	flat  bool

	// of is the text the glyph was shaped with, and at which of its glyphs
	// it is, to find it again once the system let go of its font. alma patch
	at int32
	of *shapedText
}

// shapedText is a text Shape made glyphs of. The system lets go of its
// fonts now and then (text.System.EndFrame), and numbers those it makes
// afterwards from the start: a glyph kept from before would draw with
// another font and another character, or with a font that is gone, which
// crashed. Its text is shaped again instead. alma patch
type shapedText struct {
	text string
	font Font
	n    int    // its glyphs
	gen  uint64 // the text system's as the text was shaped
	// again holds the glyphs shaped since, when the system moved on.
	again atomic.Pointer[shapedGlyphs]
}

// shapedGlyphs are the fonts and numbers of a text's glyphs in one
// generation of the text system. alma patch
type shapedGlyphs struct {
	gen    uint64
	glyphs []glyphRef
}

type glyphRef struct {
	font    *text.Font
	id      uint32
	cluster int
}

// shape shapes the text, and returns the generation its glyphs are of.
// alma patch
func (t *shapedText) shape() (*text.Layout, uint64) {
	sys := text.Shared()
	for {
		gen := sys.Generation()
		l := sys.Shape(text.Params{Text: t.text, Style: t.font.style(), NoWrap: true, KeepSpaces: true})
		if sys.Generation() == gen {
			return l, gen
		}
	}
}

// follow shapes the text again unless its glyphs are of generation gen.
// alma patch
func (t *shapedText) follow(gen uint64) {
	if t.gen == gen {
		return
	}
	if now := t.again.Load(); now != nil && now.gen == gen {
		return
	}
	l, at := t.shape()
	now := &shapedGlyphs{gen: at}
	for _, line := range l.Lines {
		for _, g := range line.Glyphs {
			now.glyphs = append(now.glyphs, glyphRef{g.Font, g.ID, g.Cluster})
		}
	}
	t.again.Store(now)
}

// in returns the font and number g has in generation gen of the text
// system, which its text follows: no font when the text has none for its
// cluster now, as when another font joins it with the one before.
// alma patch
func (g *Glyph) in(gen uint64) (*text.Font, uint32) {
	t := g.of
	if t == nil || t.gen == gen {
		return g.font, g.id
	}
	now := t.again.Load()
	if now == nil || now.gen != gen {
		return nil, 0
	}
	if len(now.glyphs) == t.n {
		r := now.glyphs[g.at]
		return r.font, r.id
	}
	for _, r := range now.glyphs {
		if r.cluster == g.Cluster {
			return r.font, r.id
		}
	}
	return nil, 0
}

// followGlyphs has the texts of glyphs follow the text system, and returns
// its generation. alma patch
func followGlyphs(sys *text.System, glyphs []Glyph) uint64 {
	gen := sys.Generation()
	var last *shapedText
	for i := range glyphs {
		if t := glyphs[i].of; t != nil && t != last {
			t.follow(gen)
			last = t
		}
	}
	return gen
}

// TextGeneration returns a number that changes when the system lets go of
// its fonts or takes others, as those a page fetches: text laid out from
// Shape's advances before may have others now. Glyphs kept draw as they
// should either way. alma patch
func TextGeneration() uint64 { return text.Shared().Generation() }

// Shape shapes s in font f, on one line, for Painter.Glyphs: the
// system's text engine finds the font, falls back to others for what it
// lacks, and applies ligatures and kerning. Unlike the text of elements,
// which ui caches by content, it caches nothing: keep the glyphs of text
// drawn in several frames.
func Shape(s string, f Font) []Glyph {
	of := &shapedText{text: s, font: f}
	l, gen := of.shape()
	n := 0
	for _, line := range l.Lines {
		n += len(line.Glyphs)
	}
	if n == 0 {
		return nil
	}
	of.n, of.gen = n, gen
	out := make([]Glyph, 0, n)
	for _, line := range l.Lines {
		for _, g := range line.Glyphs {
			out = append(out, Glyph{Cluster: g.Cluster, Runes: g.Runes, X: line.X + g.X, Advance: g.Advance, font: g.Font, id: g.ID, thick: f.Thicken, flat: f.Antialiased, at: int32(len(out)), of: of})
		}
	}
	return out
}

// Glyphs draws glyphs that Shape made, from x, on the baseline at y, in
// color c.
func (p *Painter) Glyphs(glyphs []Glyph, x, y float32, c Color) {
	sys := p.rt.text
	s := p.scale
	shade := text.ShadeOf(c.R, c.G, c.B)
	c = c.Alpha(p.opacity)
	color := c.scene()
	// alma patch: under a transform that enlarges, the glyphs are read as
	// large as they land, and the op that draws them is that much smaller.
	k := p.glyphGrowth()
	s *= k
	baseline := sys.Baseline(y * s)
	start := int32(len(p.s.Glyphs))
	left, right := p.clip.X*s, (p.clip.X+p.clip.W)*s
	if sys.JoinsGlyphs() && k == 1 {
		p.joinedGlyphs(glyphs, x, baseline, c, shade)
	} else {
		// alma patch: the line's glyphs read at once.
		var wide uint16
		wideSet := false
		gen := followGlyphs(sys, glyphs)
		r := sys.ReadGlyphs(s, p.opaque)
		for r.Generation() != gen {
			// A font a page fetched came in between.
			r.Close()
			gen = followGlyphs(sys, glyphs)
			r = sys.ReadGlyphs(s, p.opaque)
		}
		for i := range glyphs {
			g := &glyphs[i]
			font, id := g.in(gen)
			if font == nil {
				continue
			}
			pen := (x + g.X) * s
			if !p.transform.Set && (pen > right || pen+(g.Advance+font.Size)*s < left) {
				continue
			}
			gi := r.Glyph(font, id, pen, g.shadeIn(shade))
			if !gi.OK {
				continue
			}
			if !wideSet {
				wide, wideSet = p.glyphWide(c), true
			}
			p.s.Glyphs = append(p.s.Glyphs, scene.Glyph{
				X: float32(math.Floor(float64(pen))) + gi.Left, Y: baseline + gi.Top, W: float32(gi.W), H: float32(gi.H),
				U: gi.X, V: gi.Y, UW: gi.W, VH: gi.H,
				Color: color, Wide: wide, Colored: gi.Colored, Subpixel: gi.Subpixel, Thin: gi.Thin,
			})
		}
		r.Close()
	}
	if end := int32(len(p.s.Glyphs)); end > start {
		saved := p.transform
		if k != 1 {
			p.transform = saved.Mul(scene.Matrix(1/k, 0, 0, 1/k, 0, 0))
		}
		p.add(scene.Op{Kind: scene.OpGlyphs, Start: start, End: end})
		p.transform = saved
	}
}

// glyphGrowth is how many times larger than its size what the painter
// draws lands on the screen, up to four; 1 for what isn't enlarged by a
// tenth. It isn't rounded: glyphs read at nearly the right size are resampled
// by the rest, which softens them again. alma patch
func (p *Painter) glyphGrowth() float32 {
	if m := p.transform; !m.Set || m.G != 0 || m.H != 0 {
		return 1
	}
	kx, ky := p.transformScale()
	k := min(kx, ky)
	if k < 1.1 || max(kx, ky) > k*1.01 {
		return 1
	}
	return min(k, 4)
}

// shadeIn is the shade a glyph takes in text of one. alma patch
func (g *Glyph) shadeIn(shade text.Shade) text.Shade {
	if g.thick {
		return text.Thick
	} else if g.flat {
		return text.Flat
	}
	return shade
}

// joinedGlyphs adds the glyphs to the scene as Glyphs does, for systems
// that join those sharing pixels.
func (p *Painter) joinedGlyphs(glyphs []Glyph, x, baseline float32, c Color, shade text.Shade) {
	sys, s, color := p.rt.text, p.scale, c.scene()
	left, right := p.clip.X*s, (p.clip.X+p.clip.W)*s
	run := &glyphRun{}
	gen := followGlyphs(sys, glyphs)
	for _, g := range glyphs {
		font, id := g.in(gen)
		if font == nil {
			continue
		}
		pen := (x + g.X) * s
		if !p.transform.Set && (pen > right || pen+(g.Advance+font.Size)*s < left) {
			continue
		}
		ix := float32(math.Floor(float64(pen)))
		shade := g.shadeIn(shade)
		gi := sys.Glyph(font, id, s, pen, shade, p.opaque)
		if !gi.OK {
			continue
		}
		run.add(p, text.Glyph{Font: font, ID: id}, gi, pen, scene.Glyph{
			X: ix + gi.Left, Y: baseline + gi.Top, W: float32(gi.W), H: float32(gi.H),
			U: gi.X, V: gi.Y, UW: gi.W, VH: gi.H,
			Color: color, Wide: p.glyphWide(c), Colored: gi.Colored, Subpixel: gi.Subpixel, Thin: gi.Thin,
		}, shade, baseline)
	}
	run.flush(p, baseline)
}

// TextLine paints the glyphs of the first line of l, a layout of this
// module's text system that only its packages make, as package ui/editor
// does, from x, on the baseline at y, each in the color color returns for
// the rune its cluster starts at. Glyphs outside the painter's clip are
// left out.
func (p *Painter) TextLine(l *text.Layout, x, y float32, color func(cluster int) Color) {
	if l == nil || len(l.Lines) == 0 {
		return
	}
	sys := p.rt.text
	s := p.scale
	baseline := sys.Baseline((y + p.textSnap(y)) * s)
	left, right := p.clip.X*s, (p.clip.X+p.clip.W)*s
	start := int32(len(p.s.Glyphs))
	var run *glyphRun
	if sys.JoinsGlyphs() {
		run = &p.rt.glyphRun
		run.ids, run.pens, run.glyphs = run.ids[:0], run.pens[:0], run.glyphs[:0]
	}
	for _, g := range l.Lines[0].Glyphs {
		pen := (x + g.X) * s
		if !p.transform.Set && (pen > right || pen+(g.Advance+g.Size)*s < left) {
			continue
		}
		c := color(g.Cluster)
		shade := text.ShadeOf(c.R, c.G, c.B)
		gi := sys.Glyph(g.Font, g.ID, s, pen, shade, p.opaque)
		if !gi.OK {
			continue
		}
		c = c.Alpha(p.opacity)
		sg := scene.Glyph{
			X: float32(math.Floor(float64(pen))) + gi.Left, Y: baseline + gi.Top, W: float32(gi.W), H: float32(gi.H),
			U: gi.X, V: gi.Y, UW: gi.W, VH: gi.H,
			Color: c.scene(), Wide: p.glyphWide(c), Colored: gi.Colored, Subpixel: gi.Subpixel, Thin: gi.Thin,
		}
		if run != nil {
			run.add(p, text.Glyph{Font: g.Font, ID: g.ID}, gi, pen, sg, shade, baseline)
			continue
		}
		p.s.Glyphs = append(p.s.Glyphs, sg)
	}
	if run != nil {
		run.flush(p, baseline)
	}
	if end := int32(len(p.s.Glyphs)); end > start {
		p.add(scene.Op{Kind: scene.OpGlyphs, Start: start, End: end})
	}
}

// Visible returns what the painter's clip leaves of the window, in DIPs:
// the part of an element's box that shows inside the scroll containers
// and clips around it, as an element taller than the window, showing a
// long document, paints only what falls in it. It is in the coordinates
// the painter draws in: under a transform, an element's or the
// painter's, the clip taken back through it, so an element scaled up
// sees as much less of itself as shows.
func (p *Painter) Visible() Rect {
	if !p.transform.Set {
		return p.clip
	}
	inv, ok := p.transform.Inverse()
	if !ok {
		return p.clip
	}
	return transformRect(inv, p.clip)
}

// Scale returns how many device pixels a DIP is, for drawing that lines
// up with the pixels of the display.
func (p *Painter) Scale() float32 { return p.scale }
