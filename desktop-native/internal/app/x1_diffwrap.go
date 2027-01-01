package app

// A wrapped Edit diff (markdown, text) of any length, as EditToolDiff wraps
// every line however many there are. Up to w6DiffWrapMax rows the view
// builds them all (w6_diff.go); a longer diff builds only the rows in and
// near the viewport, each at the offset its wrapped height puts it at.
// Heights are measured once per text and width: a line whose mono advance
// fits is one row (18), a longer one is shaped at the text column's width.

import (
	"math"
	"sort"

	"github.com/egoist/mygo/ui"
)

type x1DiffWrapState struct {
	code  string
	w     float32
	off   []float32 // off[i]: the top of row i; off[n]: the total height
	total float32   // the total height the view last laid out
}

var x1DiffWraps = map[*w6DiffState]*x1DiffWrapState{}

// x1DiffRowH is line text's wrapped height at width w.
func x1DiffRowH(text string, w, adv float32) float32 {
	if w <= 0 {
		return w6DiffRow
	}
	text = artExpandTabs(text)
	wide := false
	n := 0
	for _, r := range text {
		n++
		if r >= 0x1100 {
			wide = true
		}
	}
	if !wide && float32(n)*adv <= w {
		return w6DiffRow
	}
	_, h := ui.ShapeText(text, w6DiffFont(), w).Size()
	rows := max(1, int(math.Round(float64(h/w6DiffRow))))
	return float32(rows) * w6DiffRow
}

// x1DiffOffsets is the rows' offsets for a text column w wide.
func x1DiffOffsets(st *w6DiffState, w, adv float32) []float32 {
	ws := x1DiffWraps[st]
	if ws == nil {
		if len(x1DiffWraps) > 64 {
			clear(x1DiffWraps)
		}
		ws = &x1DiffWrapState{}
		x1DiffWraps[st] = ws
	}
	if ws.off != nil && ws.code == st.code && ws.w == w && len(ws.off) == len(st.lines)+1 {
		return ws.off
	}
	off := make([]float32, len(st.lines)+1)
	var y float32
	for i, l := range st.lines {
		off[i] = y
		y += x1DiffRowH(l.text, w, adv)
	}
	off[len(st.lines)] = y
	ws.code, ws.w, ws.off = st.code, w, off
	return off
}

// x1DiffWrapped draws st's lines wrapped, building only the visible rows.
func x1DiffWrapped(c *ui.Context, st *w6DiffState, gutter float32,
	look func(w6DiffLine) (ui.Color, ui.Color, ui.Color),
	number func(*ui.Context, w6DiffLine, ui.Color) ui.Element,
	spans func(int) []ui.Span,
	mono func(ui.Element) ui.Element) {
	n := len(st.lines)
	sc := ui.Scroll(c.Key("w6-diff-sc")).Height(w6DiffMaxRows * w6DiffRow).FillWidth().TrackScroll(&st.scroll)
	vp := sc.Bounds()
	viewH := vp.H
	if viewH <= 0 {
		viewH = w6DiffMaxRows * w6DiffRow
	}
	textW := max(vp.W-gutter, 1)
	if vp.W <= 0 {
		textW = 0 // first frame: one row each until the width is known
	}
	off := x1DiffOffsets(st, textW, w6DiffAdvance())
	total := off[n]
	if ws := x1DiffWraps[st]; ws.total != total {
		// Rows measured anew (the width known, a resize): a view following
		// the end stays at it, as one whose lines grew does.
		if ws.total != 0 && !st.scrolled {
			st.scroll.Y = math.MaxFloat32
		}
		ws.total = total
	}
	y := max(0, min(st.scroll.Y, total-viewH))
	first := max(0, sort.Search(n, func(i int) bool { return off[i+1] > y })-5)
	last := min(n, sort.Search(n, func(i int) bool { return off[i] >= y+viewH })+5)
	sc.Children(func() {
		body := ui.Box(c.Key("w6-diff-body")).FillWidth().Height(total).Selectable()
		first, last = z5DiffSelRange(c, st, first, last) // z5_diffsel.go: a selection's rows stay
		body.Children(func() {
			for i := first; i < last; i++ {
				l := st.lines[i]
				lc := c.Key(i)
				bg, gut, fg := look(l)
				ui.Row(lc).Absolute().Left(0).Right(0).Top(off[i]).Height(off[i+1] - off[i]).AlignItems(ui.Stretch).Background(bg).Children(func() {
					number(lc, l, fg).Shrink(0).Background(gut)
					t := mono(ui.RichText(lc, spans(i)...)).Grow(1).Shrink(1).MinWidth(0).Selectable()
					z5DiffSelRow(st, i, t)
					if textW > 0 {
						t.Width(textW)
					}
				})
			}
		})
	})
}
