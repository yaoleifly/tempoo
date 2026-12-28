package app

// A diff's rows near the view (postmortem 634). Every line of a diff was
// a row built, laid out and measured each frame, whatever of it showed: a
// commit of 2,000 lines took some 70 ms a frame to scroll, hover or type
// beside. Now a frame builds the lines near the view, and empty boxes of
// the others' height between them.
//
// Some rows are built wherever the view is: the ends of the text
// selection and what lies between them, as copying takes the text of the
// rows there are; the first and the last, where Select All and a selection
// extended to the end go; and the widest, which says how far the diff
// scrolls sideways.

import (
	"slices"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// The heights of a diff's rows: the words' 15.5 with the padding above and
// below them, and a file block's own parts.
const (
	artGLineH   = 15.5 + 2*1.625         // a line of a diff
	artGHunkH   = 15.5 + 2*3.25          // its @@ header, and a row of a commit's list of files
	artGFileH   = 15.5 + 2*4.875 + 1 + 2 // a file block less its diff: its header, that one's line and the block's border
	artGLargeH  = 2*13 + 15.5 + 6.5 + 26 // artGLargeDiff
	artGFileGap = 13
	artGAhead   = 240 // how far past the view rows are built
)

// artGDiffMin is how many lines a diff builds in full.
var artGDiffMin = 60 // a variable for the tests, which compare with a diff built whole

// artGLinesBuilt counts the lines built, for the tests.
var artGLinesBuilt int

// artGView is the part of a diff in view, from the diff's top.
type artGView struct{ top, h float32 }

// artGSeen is the part of sc's content in view, as the last frame laid it
// out.
func artGSeen(c *ui.Context, sc *ui.ScrollState) artGView {
	h := sc.Bounds(c).H
	if h <= 0 {
		h = 1200
	}
	return artGView{min(sc.Y, sc.MaxY), h}
}

// artGDiffGeo is what a diff's rows need that the diff alone says, found
// once.
type artGDiffGeo struct {
	num  [][]dqLine // each line, for a quote of the selection (dq_diffquote.go)
	ords []int      // each chunk's first line, counted over the file
	n    int        // the lines
	// widest is the longest line, and widestHunk the chunk whose header is
	// longer still, or -1.
	widest, widestHunk int
	// hl is each chunk's coloured words, made when it comes near the view,
	// in the colours of hlGen.
	hl     [][][]ui.Span
	hlGen  int
	hlDark bool
}

func (f *artGDiffFile) geometry(path string) *artGDiffGeo {
	if f.geo != nil {
		return f.geo
	}
	g := &artGDiffGeo{num: dqNumber(path, f.chunks), ords: make([]int, len(f.chunks)), widestHunk: -1}
	var line, hunk float32
	for ci, ch := range f.chunks {
		g.ords[ci] = g.n
		if w := artGCells(artGClipLine(ch.header)); w > hunk {
			hunk, g.widestHunk = w, ci
		}
		for li, l := range ch.lines {
			if w := artGCells(artDiffTabs(artGClipLine(l.text))); w > line {
				line, g.widest = w, g.n+li
			}
		}
		g.n += len(ch.lines)
	}
	if hunk <= line {
		g.widestHunk = -1
	}
	f.geo = g
	return g
}

// artGCells is about how wide s is in the mono font, in its letters: a CJK
// one or an emoji takes one and two thirds.
func artGCells(s string) float32 {
	if n := utf8.RuneCountInString(s); n == len(s) {
		return float32(n)
	}
	var w float32
	for _, r := range s {
		if r >= 0x1100 {
			w += 5.0 / 3
		} else {
			w++
		}
	}
	return w
}

// words is chunk ci's coloured words.
func (g *artGDiffGeo) words(path string, dark bool, chunks []artGChunk, ci int) [][]ui.Span {
	if gen := x2CodeGen(dark); g.hl == nil || g.hlGen != gen || g.hlDark != dark {
		g.hl, g.hlGen, g.hlDark = make([][][]ui.Span, len(chunks)), gen, dark
	}
	if g.hl[ci] == nil {
		g.hl[ci] = artGHighlight(path, dark, chunks[ci].lines)
	}
	return g.hl[ci]
}

// height is how tall the file's diff is.
func (f *artGDiffFile) height() float32 {
	var h float32
	for _, ch := range f.chunks {
		h += artGHunkH + float32(len(ch.lines))*artGLineH
	}
	return h
}

// artGPart is the rows from lo up to hi.
type artGPart struct{ lo, hi int }

// artGParts puts parts in order, within n rows, those that meet as one.
func artGParts(n int, parts ...artGPart) []artGPart {
	out := parts[:0]
	for _, p := range parts {
		p.lo, p.hi = max(p.lo, 0), min(p.hi, n)
		if p.lo < p.hi {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b artGPart) int { return a.lo - b.lo })
	k := 0
	for i := 1; i < len(out); i++ {
		if out[i].lo <= out[k].hi {
			out[k].hi = max(out[k].hi, out[i].hi)
			continue
		}
		k++
		out[k] = out[i]
	}
	return out[:min(k+1, len(out))]
}

// artGSelected is the lines of path between the ends of the text selection
// in scope, an empty one's too: where a click left the caret, Shift and a
// click further down select from.
func (a *App) artGSelected(c *ui.Context, path string, scope uint64) (artGPart, bool) {
	in, from, to := c.TextSelectionEnds()
	if in == 0 || in != scope {
		return artGPart{}, false
	}
	x, ok := a.tk.qDiff[from]
	y, ok2 := a.tk.qDiff[to]
	if !ok || !ok2 || x.path != path || y.path != path {
		return artGPart{}, false
	}
	// One more each way, for the arrow keys.
	return artGPart{min(x.ord, y.ord) - 1, max(x.ord, y.ord) + 2}, true
}

// artGSelectedFile is the file whose diff holds the text selection.
func (a *App) artGSelectedFile(c *ui.Context) (string, bool) {
	in, from, _ := c.TextSelectionEnds()
	d, ok := a.tk.qDiff[from]
	return d.path, ok && in != 0
}

// artGNear is which of the file's lines a frame builds with v in view.
func (a *App) artGNear(c *ui.Context, f *artGDiffFile, path string, scope uint64, v artGView) []artGPart {
	g := f.geometry(path)
	all := artGPart{0, g.n}
	if g.n <= artGDiffMin || c.Accessible() {
		return artGParts(g.n, all)
	}
	from, to := v.top-artGAhead, v.top+v.h+artGAhead
	near := artGPart{g.n, 0}
	var y float32
	for ci, ch := range f.chunks {
		y += artGHunkH
		h := float32(len(ch.lines)) * artGLineH
		if y < to && y+h > from {
			near.lo = min(near.lo, g.ords[ci]+max(0, int((from-y)/artGLineH)))
			near.hi = max(near.hi, g.ords[ci]+min(len(ch.lines), int((to-y)/artGLineH)+1))
		}
		y += h
	}
	parts := []artGPart{near, {0, 1}, {g.n - 1, g.n}, {g.widest, g.widest + 1}}
	if sel, ok := a.artGSelected(c, path, scope); ok {
		parts = append(parts, sel)
	}
	return artGParts(g.n, parts...)
}

// artGGap stands for rows not built, h tall in all. Where the diff is in
// the window is known from the last frame: should something above it have
// changed so much since that a gap comes into view, painting it asks for
// the next frame.
func (a *App) artGGap(c *ui.Context, key string, h float32) {
	services := c.Services()
	ui.Box(c.Key(key)).Height(h).FillWidth().Shrink(0).Draw(func(*ui.Painter, ui.Rect) { services.Invalidate() })
}

// artGNearest is how far a view of h scrolled to y scrolls to show what is
// at top, tall high, as ScrollIntoView does it: as little as shows it.
func artGNearest(y, h, top, tall float32) float32 {
	switch {
	case top < y:
		return top
	case top+tall > y+h:
		return min(top, top+tall-h)
	}
	return y
}
