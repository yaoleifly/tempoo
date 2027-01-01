package ui

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/internal/text"
)

// Span is a run of a RichText with a style of its own. What it leaves
// zero takes the style of the text around it, and Italic, Underline,
// WavyUnderline, DottedUnderline and Strikethrough only turn those on.
type Span struct {
	Text            string
	Font            string // a family, as for Element.Font
	Size            float32
	Weight          int
	Italic          bool
	Color           Color
	Underline       bool
	WavyUnderline   bool
	DottedUnderline bool
	Strikethrough   bool
	// DecorationColor and DecorationThickness are those of the span's
	// underline and strikethrough, as for Element.DecorationColor.
	DecorationColor     Color
	DecorationThickness float32
	// Background highlights the span, as search results are.
	Background Color
	// Radius rounds the corners of the Background, which then hugs the
	// span's glyphs, a little wider than them, rather than filling the
	// line, as code within text shows.
	Radius float32
	// BackgroundPadding, when set with a Background, draws it as CSS
	// draws an inline element's: from the top of the span's font to its
	// bottom (ascent and descent), grown that many DIPs above and below,
	// rounded by Radius, and joined with the backgrounds of the spans
	// next to it on the line that have the same Background, Radius and
	// BackgroundPadding, as inline code with padding objects at its ends
	// shows. It takes no room itself.
	BackgroundPadding float32
	LetterSpacing     float32
	Features          string // as for Element.FontFeatures, comma separated
	Lang              string // the language, as for Element.Lang
	// ObjectWidth and ObjectHeight, when ObjectWidth is set, make each
	// rune of the span, an object replacement character (U+FFFC), an
	// inline object: a box of that size in DIPs standing on the baseline,
	// which lines break around and which draws nothing, where a rich text
	// editor draws an image (TextLayout.Objects) and a text what
	// Element.DrawObjects draws. ObjectDescent extends the box that far
	// below the baseline, as math's subscripts and fractions go: the line
	// makes room for it.
	ObjectWidth, ObjectHeight, ObjectDescent float32
	// BaselineShift raises the span's text, or its objects, that many
	// DIPs above the baseline, or lowers it when negative, as superscripts
	// and subscripts with a smaller Size: footnote references, exponents,
	// chemical formulas. The line makes room for it, and its underline
	// and strikethrough go with it.
	BaselineShift float32
}

// RichText creates a text whose spans differ in style, over the style of
// the text, which its methods and the elements around it set as for Text:
//
//	ui.RichText(c,
//		ui.Span{Text: "Saved "},
//		ui.Span{Text: "report.pdf", Weight: 600},
//		ui.Span{Text: " to "},
//		ui.Span{Text: "Documents", Color: t.Accent, Underline: true},
//	)
//
// The spans wrap together as one paragraph, or several at newlines.
//
// Text elements built in its Children (Text, Link, RichText) continue the
// paragraph after its spans, as HTML's inline elements do: each styles its
// own text over the paragraph's, and keeps its interaction (Clicked,
// Hovered, the focus, a Tooltip, assistive technology) with its words as
// its area. A link in a sentence:
//
//	ui.RichText(c).Children(func() {
//		ui.Text(c, "Read ")
//		ui.Link(c, "the guide", url)
//		ui.Text(c, " to get started.")
//	})
//
// Only text elements go inside a text, and their sizes, padding, borders
// and corners do not apply; a background highlights their text.
func coreRichText(c *context, spans ...Span) *node {
	e := c.newElement(kindText)
	e.text = e.st.spanCache().join(spans)
	e.spans = spans
	return e
}

// textSpans encodes the styles of an element's spans for its layout, once
// a frame, with those of the elements inside it, once it is built.
func (e *node) textSpans() string {
	if e.first != nil && !e.merged {
		e.spans, e.merged = e.inlineSpans(), true
	}
	if e.spans == nil || e.spansKey != "" {
		return e.spansKey
	}
	sc := e.st.spanCache()
	sc.update(e.spans)
	e.spansKey = sc.key
	return e.spansKey
}

// spanCache keeps what a text element made of its spans in the frames that
// built it, for the next frame, which usually builds the same spans: their
// text, the styles of their layout and the rune each ends at. It
// compares rather than copies the spans, so that it keeps no strings of
// theirs alive but those it made.
type spanCache struct {
	// text is the text of the spans RichText was given.
	text string
	// styles and key are the styles of the spans laid out, the elements'
	// inside the text's included, and those encoded for the layout (see
	// text.EncodeSpans); paints tells whether a span has a color, lines
	// or a background, which paint the text in more than its color.
	// ends holds the rune each span ends at, one for every span: styles
	// has fewer, as spans that differ in paint alone are laid out as one,
	// and says nothing of which span painted a rune.
	// byteEnds records each span's end byte offset in text so unchanged
	// RichText spans skip UTF-8 rune counting without retaining caller
	// string backing arrays.
	styles   []text.Span
	ends     []int
	byteEnds []int
	key      string
	paints   bool
	// inline holds the spans of a paragraph with elements inside it, its
	// own and theirs, made again each frame (inlineSpans).
	inline []Span
}

// spanCache returns the element's spanCache, making it the first time.
func (s *state) spanCache() *spanCache {
	if s.spans == nil {
		s.spans = &spanCache{}
	}
	return s.spans
}

// join returns the text of spans, as the last call made it when that
// text is the same.
func (sc *spanCache) join(spans []Span) string {
	if len(spans) == 0 {
		sc.text = ""
		sc.byteEnds = sc.byteEnds[:0]
		return ""
	}
	n := 0
	same := true
	for _, s := range spans {
		end := n + len(s.Text)
		same = same && end <= len(sc.text) && sc.text[n:end] == s.Text
		n = end
	}
	if same && n == len(sc.text) {
		return sc.text
	}
	var b strings.Builder
	b.Grow(n)
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	sc.text = b.String()
	sc.byteEnds = sc.byteEnds[:0]
	return sc.text
}

// update makes the styles of the cache those of spans, unless they are
// already. Adjacent spans that share identical shaping metrics (differing only
// in paint properties like fading Color.A) are coalesced into one text.Span so
// streaming word fade-in never busts heldText or text.System.layouts.
func (sc *spanCache) update(spans []Span) {
	if len(spans) == len(sc.byteEnds) && sc.key != "" {
		pos := 0
		same := true
		paints := false
		for i, s := range spans {
			nextPos := pos + len(s.Text)
			if nextPos != sc.byteEnds[i] || nextPos > len(sc.text) || sc.text[pos:nextPos] != s.Text {
				same = false
				break
			}
			pos = nextPos
			paints = paints || s.Color.A > 0 || s.Underline || s.WavyUnderline || s.DottedUnderline || s.Strikethrough || s.Background.A > 0
		}
		if same && pos == len(sc.text) {
			if coalescedStylesEqual(sc.styles, spans) {
				sc.paints = paints
				return
			}
		}
	}
	pos := 0
	matchesText := true
	paints := false
	for _, s := range spans {
		nextPos := pos + len(s.Text)
		if matchesText && (nextPos > len(sc.text) || sc.text[pos:nextPos] != s.Text) {
			matchesText = false
		}
		pos = nextPos
		paints = paints || s.Color.A > 0 || s.Underline || s.WavyUnderline || s.DottedUnderline || s.Strikethrough || s.Background.A > 0
	}
	sc.paints = paints
	sc.ends = spanEnds(sc.ends[:0], spans)
	if sc.key == "" || !coalescedStylesEqual(sc.styles, spans) {
		sc.styles = buildCoalescedStyles(sc.styles[:0], spans)
		sc.key = text.EncodeSpans(sc.styles)
	}
	sc.byteEnds = sc.byteEnds[:0]
	if matchesText && pos == len(sc.text) {
		pos = 0
		for _, s := range spans {
			pos += len(s.Text)
			sc.byteEnds = append(sc.byteEnds, pos)
		}
	}
}

// spanEnds appends the rune each of spans ends at to dst.
func spanEnds(dst []int, spans []Span) []int {
	end := 0
	for i := range spans {
		end += utf8.RuneCountInString(spans[i].Text)
		dst = append(dst, end)
	}
	return dst
}

// holds reports whether the cache was last updated with spans split as
// these are. Its key alone does not say: spans that differ in paint alone
// share one style.
func (sc *spanCache) holds(spans []Span) bool {
	if len(sc.ends) != len(spans) {
		return false
	}
	if len(sc.byteEnds) != len(spans) {
		return true // of elements inside the text, made again each frame
	}
	pos := 0
	for i := range spans {
		if pos += len(spans[i].Text); pos != sc.byteEnds[i] {
			return false
		}
	}
	return true
}

// sameShapeStyle reports whether two text.Spans have identical shaping metrics
// and can be merged across a paint-only split (e.g. per-word fade alpha).
// Inline objects (non-zero ObjectWidth/ObjectHeight) are never merged.
func sameShapeStyle(a, b text.Span) bool {
	if a.ObjectWidth != 0 || a.ObjectHeight != 0 || b.ObjectWidth != 0 || b.ObjectHeight != 0 {
		return false
	}
	return a.Family == b.Family && a.Size == b.Size && a.Weight == b.Weight &&
		a.Italic == b.Italic && a.LetterSpacing == b.LetterSpacing &&
		a.Features == b.Features && a.Lang == b.Lang &&
		a.ObjectDescent == b.ObjectDescent && a.BaselineShift == b.BaselineShift
}

func buildCoalescedStyles(dst []text.Span, spans []Span) []text.Span {
	end := 0
	for _, s := range spans {
		n := utf8.RuneCountInString(s.Text)
		end += n
		st := spanStyle(s, end)
		if m := len(dst); m > 0 && sameShapeStyle(dst[m-1], st) {
			dst[m-1].End = end
		} else {
			dst = append(dst, st)
		}
	}
	return dst
}

func coalescedStylesEqual(prev []text.Span, spans []Span) bool {
	idx := -1
	end := 0
	var cur text.Span
	for _, s := range spans {
		end += utf8.RuneCountInString(s.Text)
		st := spanStyle(s, end)
		if idx >= 0 && sameShapeStyle(cur, st) {
			cur.End = end
			continue
		}
		if idx >= 0 && (idx >= len(prev) || prev[idx] != cur) {
			return false
		}
		idx++
		cur = st
	}
	if idx >= 0 {
		return idx == len(prev)-1 && prev[idx] == cur
	}
	return len(prev) == 0
}

// spanStyle returns the style of a span ending at rune end, for its
// layout.
func spanStyle(s Span, end int) text.Span {
	return text.Span{End: end, Family: s.Font, Size: s.Size, Weight: s.Weight, Italic: s.Italic, LetterSpacing: s.LetterSpacing, Features: s.Features, Lang: s.Lang,
		ObjectWidth: s.ObjectWidth, ObjectHeight: s.ObjectHeight, ObjectDescent: s.ObjectDescent, BaselineShift: s.BaselineShift}
}

// encodeSpans encodes the styles of spans for a layout.
func encodeSpans(spans []Span) string {
	return text.EncodeSpans(buildCoalescedStyles(make([]text.Span, 0, len(spans)), spans))
}

// richParams returns how to lay out spans over the text style of theme t,
// wrapping lines at width (none for 0).
func (rt *engine) richParams(t *Theme, width float32, spans []Span) text.Params {
	style := text.Style{Family: t.Font, Size: t.FontSize, Lang: rt.lang}
	// Views measure the same spans frame after frame.
	for i := range rt.measured {
		m := &rt.measured[i]
		if m.p.Width == width && m.p.Style == style && m.spans != nil && slices.Equal(m.spans, spans) {
			return m.p
		}
	}
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	p := text.Params{Text: b.String(), Width: width, Style: style, Spans: encodeSpans(spans)}
	m := &rt.measured[rt.nextMeasured]
	rt.nextMeasured = (rt.nextMeasured + 1) % len(rt.measured)
	// Strings do not change: a copy of the spans keeps them.
	m.spans, m.p = append(m.spans[:0], spans...), p
	if m.spans == nil {
		m.spans = []Span{}
	}
	return p
}

// measuredSpans are spans Painter.RichText or MeasureText laid out, and
// how.
type measuredSpans struct {
	spans []Span
	p     text.Params
}

// RichText draws spans of text as RichText shows them, with its top-left
// corner at (x, y), wrapping lines at width DIPs (none for 0), and returns
// the size it takes. What the spans leave zero takes the theme's font,
// FontSize and Text color:
//
//	w, _ := p.MeasureText(0, label)
//	p.RichText(r.X+(r.W-w)/2, r.Y, 0, label)
func (p *Painter) RichText(x, y, width float32, spans ...Span) (w, h float32) {
	t := p.Theme()
	l := p.rt.text.Layout(p.rt.richParams(t, width, spans))
	p.textLayout(l, x, y, t.Text, textStyle{size: t.FontSize}, newSpanPaint(spans))
	return l.Width, l.Height
}

// MeasureText returns the size spans of text take as Painter.RichText draws
// them, wrapping lines at width DIPs (none for 0).
func (p *Painter) MeasureText(width float32, spans ...Span) (w, h float32) {
	l := p.rt.text.Layout(p.rt.richParams(p.Theme(), width, spans))
	return l.Width, l.Height
}

// MeasureText returns the size spans of text take as Painter.RichText draws
// them, wrapping lines at width DIPs (none for 0), to lay out what depends
// on it while building.
func (c *context) MeasureText(width float32, spans ...Span) (w, h float32) {
	l := c.rt.text.Layout(c.rt.richParams(c.theme, width, spans))
	return l.Width, l.Height
}

// spanPaint paints the colors and lines of a rich text's spans: ends
// holds the rune ending each span, one for every span.
type spanPaint struct {
	spans []Span
	ends  []int
}

func newSpanPaint(spans []Span) *spanPaint {
	sc := &spanCache{}
	sc.update(spans)
	if !sc.paints {
		return nil
	}
	return &spanPaint{spans: spans, ends: sc.ends}
}

// paintSpans returns how to paint the spans of the element's text, which
// textSpans cached as it laid it out, or nil when they paint nothing but
// its color.
func (e *node) paintSpans(sp *spanPaint) *spanPaint {
	if e.spans == nil {
		return nil
	}
	sc := e.spanStyles()
	if !sc.paints {
		return nil
	}
	*sp = spanPaint{spans: e.spans, ends: sc.ends}
	return sp
}

// spanStyles returns a spanCache holding the styles and the ends of the
// element's own spans, to paint them by. It is the state's, but for an element that
// shares its state with another (a duplicate key, which only a Tester
// panics for): the one laid out after it left its own spans' styles
// there, which, more than this one's spans, index past them as it paints.
func (e *node) spanStyles() *spanCache {
	sc := e.st.spanCache()
	if e.spansKey == "" {
		// Not laid out by the frame, so not cached yet.
		sc.update(e.spans)
		return sc
	}
	if sc.key != e.spansKey || !sc.holds(e.spans) {
		own := &spanCache{}
		own.update(e.spans)
		return own
	}
	return sc
}

// at returns the index of the span holding rune r, or -1.
func (sp *spanPaint) at(r int) int {
	lo, hi := 0, len(sp.ends)
	for lo < hi {
		m := (lo + hi) / 2
		if sp.ends[m] <= r {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo == len(sp.ends) {
		return -1
	}
	return lo
}

// in reports whether rune r is in span k, -1 being past the spans: as
// at(r) == k, without a search, for runes read in order.
func (sp *spanPaint) in(k, r int) bool {
	if k < 0 {
		return len(sp.ends) == 0 || sp.ends[len(sp.ends)-1] <= r
	}
	return r < sp.ends[k] && (k == 0 || sp.ends[k-1] <= r)
}

// backs reports whether a span has a background.
func (sp *spanPaint) backs() bool {
	for i := range sp.spans {
		if sp.spans[i].Background.A > 0 {
			return true
		}
	}
	return false
}

// color returns the color of span i, or c.
func (sp *spanPaint) color(i int, c Color) Color {
	if i >= 0 && sp.spans[i].Color.A > 0 {
		return sp.spans[i].Color
	}
	return c
}

// runs calls fn with each run of the glyphs of a line in one span: the
// span's index (-1 past the spans), the run's glyphs [i, j), and its left
// and right, in DIPs from the left of the text.
func (sp *spanPaint) runs(line *text.Line, fn func(k, i, j int, x0, x1 float32)) {
	gs := line.Glyphs
	for i := 0; i < len(gs); {
		k := sp.at(gs[i].Cluster)
		x0, x1 := float32(math.MaxFloat32), float32(-math.MaxFloat32)
		j := i
		for ; j < len(gs) && sp.in(k, gs[j].Cluster); j++ {
			x0, x1 = min(x0, gs[j].X), max(x1, gs[j].X+gs[j].Advance)
		}
		fn(k, i, j, x0, x1)
		i = j
	}
}

// backgrounds fills behind the spans of a line that have a background,
// from the top-left of the text at (x, y), in DIPs.
func (sp *spanPaint) backgrounds(p *Painter, line *text.Line, x, y float32, moves bool) {
	sp.runs(line, func(k, i, _ int, x0, x1 float32) {
		if k < 0 || sp.spans[k].Background.A == 0 || sp.spans[k].BackgroundPadding > 0 {
			return
		}
		saved := p.transform
		if moves {
			p.transform = saved.Mul(p.inlineTransform(line.Glyphs[i].Cluster))
		}
		if r := sp.spans[k].Radius; r > 0 {
			size := line.Glyphs[i].Size
			px := min(size*0.22, r)
			base := line.Baseline - sp.spans[k].BaselineShift
			p.Fill(Rect{x + x0 - px, y + base - size*0.98, x1 - x0 + 2*px, size * 1.32}, sp.spans[k].Background, r)
		} else {
			p.Fill(Rect{x + x0, y + line.Y, x1 - x0, line.Height}, sp.spans[k].Background, 0)
		}
		if moves {
			p.transform = saved
		}
	})
	sp.boxes(p, line, x, y, moves)
}

// boxes fills the backgrounds of the spans of a line that have a
// BackgroundPadding, a box for each run of such spans of the same
// background.
func (sp *spanPaint) boxes(p *Painter, line *text.Line, x, y float32, moves bool) {
	type box struct {
		k            int
		x0, x1, t, b float32
		size, shift  float32
		cl           int
		metrics      bool
	}
	var cur box
	cur.k = -1
	flush := func() {
		if cur.k < 0 {
			return
		}
		s := &sp.spans[cur.k]
		if !cur.metrics {
			cur.t, cur.b = cur.size*0.8, cur.size*0.2
		}
		base := line.Baseline - cur.shift
		saved := p.transform
		if moves {
			p.transform = saved.Mul(p.inlineTransform(cur.cl))
		}
		p.Fill(Rect{x + cur.x0, y + base - cur.t - s.BackgroundPadding, cur.x1 - cur.x0, cur.t + cur.b + 2*s.BackgroundPadding}, s.Background, s.Radius)
		if moves {
			p.transform = saved
		}
		cur.k = -1
	}
	sp.runs(line, func(k, i, j int, x0, x1 float32) {
		if k < 0 || sp.spans[k].Background.A == 0 || sp.spans[k].BackgroundPadding <= 0 {
			flush()
			return
		}
		s := &sp.spans[k]
		if cur.k >= 0 {
			c := &sp.spans[cur.k]
			if c.Background != s.Background || c.Radius != s.Radius || c.BackgroundPadding != s.BackgroundPadding || x0 > cur.x1+0.5 || x1 < cur.x0-0.5 {
				flush()
			}
		}
		if cur.k < 0 {
			cur = box{k: k, x0: x0, x1: x1, size: line.Glyphs[i].Size, shift: s.BaselineShift, cl: line.Glyphs[i].Cluster}
		}
		cur.k = k
		cur.x0, cur.x1 = min(cur.x0, x0), max(cur.x1, x1)
		for _, g := range line.Glyphs[i:j] {
			if g.Object || g.Font == nil {
				continue
			}
			cur.t, cur.b = max(cur.t, g.Font.Ascent), max(cur.b, g.Font.Descent)
			cur.metrics = true
		}
	})
	flush()
}

// lines draws the underlines and strikethroughs of the spans of line li
// of l, laid out from (x, y) in DIPs, with the color and thickness of base
// where the spans set none.
func (sp *spanPaint) lines(p *Painter, l *text.Layout, li int, x, y float32, color Color, base decoration, moves bool) {
	sp.runs(&l.Lines[li], func(k, i, j int, _, _ float32) {
		if k < 0 {
			return
		}
		span := &sp.spans[k]
		if span.ObjectWidth > 0 {
			// An object draws itself: a link's underline is not its.
			return
		}
		d := decoration{underline: span.Underline || span.WavyUnderline || span.DottedUnderline, wavy: span.WavyUnderline, dotted: span.DottedUnderline, strike: span.Strikethrough, color: base.color, thick: base.thick}
		if !d.underline && !d.strike {
			return
		}
		if span.DecorationColor.A > 0 {
			d.color = span.DecorationColor
		}
		if span.DecorationThickness > 0 {
			d.thick = span.DecorationThickness
		}
		saved := p.transform
		if moves {
			p.transform = saved.Mul(p.inlineTransform(l.Lines[li].Glyphs[i].Cluster))
		}
		p.decorationRun(l, li, i, j, x, y, d, sp.color(k, color))
		if moves {
			p.transform = saved
		}
	})
}
