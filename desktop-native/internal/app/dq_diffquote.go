package app

// Quote from a git diff: lines selected in the Commit panel's file diff
// or a commit's diff and let go offer the file preview's Quote popup
// (tk_quote.go): Quote selection, Add as reference and the quick actions,
// into Alma's composer or, in a herdr chat's dock, its pane's (hd_quote.go).
// What the diff shows is the file after the change, so a selection of
// added and unchanged lines quotes those lines of the file by their new
// line numbers; one that takes in removed lines quotes the diff itself,
// each line with its +, - or space, since those lines are in no file.

import (
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// dqLine is a diff row's place: the file, its order in the diff, the kind
// and its line in the old and the new file (0 where it has none).
type dqLine struct {
	path       string
	ord        int
	kind       artGLineKind
	oldN, newN int
	at         int // the new file's line it stands at: a removed line, the one after it
	text       string
}

var dqHunk = lazyre.New(`^@@ -(\d+)(?:,\d+)? \+(\d+)`)

// dqHunkStart is a hunk header's first old and new line.
func dqHunkStart(header string) (int, int) {
	m := dqHunk.FindStringSubmatch(header)
	if m == nil {
		return 0, 0
	}
	o, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	return o, n
}

// dqNumber gives each line of chunks its old and new line number.
func dqNumber(path string, chunks []artGChunk) [][]dqLine {
	out := make([][]dqLine, len(chunks))
	ord := 0
	for ci, ch := range chunks {
		o, n := dqHunkStart(ch.header)
		out[ci] = make([]dqLine, len(ch.lines))
		for li, l := range ch.lines {
			d := dqLine{path: path, ord: ord, kind: l.kind, text: l.text}
			ord++
			switch l.kind {
			case artGAdd:
				d.newN = n
				n++
			case artGDel:
				d.oldN, d.at = o, n
				o++
			default:
				d.oldN, d.newN = o, n
				o++
				n++
			}
			if d.newN > 0 {
				d.at = d.newN
			}
			out[ci][li] = d
		}
	}
	return out
}

// dqRow notes that element e draws diff line d.
func (a *App) dqRow(e ui.Element, d dqLine) {
	if a.tk.qDiff == nil {
		a.tk.qDiff = map[uint64]dqLine{}
	}
	a.tk.qDiff[e.ID()] = d
}

// dqForget drops the rows noted once there are very many, but the ends of
// the text selection, which say what is built (artGSelected).
func (a *App) dqForget(c *ui.Context) {
	if len(a.tk.qDiff) <= 50000 {
		return
	}
	was := a.tk.qDiff
	a.tk.qDiff = map[uint64]dqLine{}
	_, from, to := c.TextSelectionEnds()
	for _, id := range []uint64{from, to} {
		if d, ok := was[id]; ok {
			a.tk.qDiff[id] = d
		}
	}
}

// dqOwns: sel begins in a diff row drawn by the git panel.
func (a *App) dqOwns(sel ui.TextSelection) bool {
	for _, pt := range sel.Parts {
		if _, ok := a.tk.qDiff[pt.ID]; ok {
			return true
		}
	}
	return false
}

// dqSelected is the file and the passage sel takes: the lines of the
// first file it is in, in order, each once.
func (a *App) dqSelected(sel ui.TextSelection) []dqLine {
	seen := map[int]bool{}
	var out []dqLine
	path := ""
	for _, pt := range sel.Parts {
		d, ok := a.tk.qDiff[pt.ID]
		if !ok {
			continue
		}
		if path == "" {
			path = d.path
		}
		if d.path != path || seen[d.ord] {
			continue
		}
		seen[d.ord] = true
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ord < out[j].ord })
	return out
}

// dqQuoteOf is the quote for lines: the new file's lines, or the diff's
// when a removed line is among them, at the new file's lines it spans.
func dqQuoteOf(lines []dqLine) (text string, start, end int, diff bool) {
	for _, d := range lines {
		if d.kind == artGDel {
			diff = true
		}
	}
	var b []string
	for _, d := range lines {
		if !diff {
			b = append(b, d.text)
			continue
		}
		sign := " "
		switch d.kind {
		case artGAdd:
			sign = "+"
		case artGDel:
			sign = "-"
		}
		b = append(b, sign+d.text)
	}
	text = strings.TrimRight(strings.Join(b, "\n"), " \t\n")
	if !diff {
		text = strings.TrimLeft(text, "\n")
	}
	start, end = lines[0].at, lines[len(lines)-1].at
	if start == 0 {
		start = 1
	}
	return text, start, max(start, end), diff
}

// dqDiffQuote runs after the git panel drew a diff in area (window DIPs):
// a selection in it let go opens the Quote popup, as tkFileQuote does
// for the file preview.
func (a *App) dqDiffQuote(c *ui.Context, p *theme.Palette, s *artState, view string, area ui.Rect) {
	q := &a.tk.qPop
	if q.lastKind != "diff" || q.lastPath != view {
		q.open, q.lastKind, q.lastPath = false, "diff", view
	}
	a.tk.qArea = area
	sel, ok := c.TextSelection()
	if !ok {
		if q.open && a.x1QuoteHeld(c) {
			a.tkQuotePopupView(c, p, s)
			return
		}
		q.open, q.dismissed = false, ""
		return
	}
	sig := msgSelSig(sel)
	if q.open && sig != q.sig && !(sel.Dragging && a.x1QuoteHeld(c)) {
		q.open = false
	}
	if !q.open && !sel.Dragging && sig != q.dismissed && sig != q.sig {
		own := a.dqOwns(sel)
		if own && qsExpandClick(c, sel) { // a triple click takes the line (qs_select.go)
			q.dismissed, q.sig = "", ""
			return
		}
		q.sig = sig
		if own {
			a.dqEvaluate(sel, area)
		}
	}
	if q.open {
		a.tkQuotePopupView(c, p, s)
	}
}

// dqEvaluate opens the popup for sel at the pointer that let it go.
func (a *App) dqEvaluate(sel ui.TextSelection, area ui.Rect) {
	q := &a.tk.qPop
	lines := a.dqSelected(sel)
	if len(lines) == 0 {
		return
	}
	text, start, end, diff := dqQuoteOf(lines)
	if strings.TrimSpace(text) == "" {
		return
	}
	r := sel.Rect
	ex, ey := min(r.X+r.W, area.X+area.W), r.Y+r.H-artCodeRow/2
	if px, py, ok := czQuotePointer(sel, area); ok {
		ex, ey = px, py
	}
	if ex < area.X || ex > area.X+area.W+8 || ey < area.Y || ey > area.Y+area.H {
		return
	}
	ey -= 8
	*q = tkQuotePopup{open: true, sig: q.sig, text: text, start: start, end: end,
		x: ex, y: ey, below: ey-area.Y < tkPopupReach, w: q.w, h: q.h,
		path: lines[0].path, code: true, diff: diff, lastKind: q.lastKind, lastPath: q.lastPath}
	a.czQuoteEvaluated(sel, q.sig, "diff", lines[0].path, text) // no 「翻译」 for a diff (cz_quote.go)
}
