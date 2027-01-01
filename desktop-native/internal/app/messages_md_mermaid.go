package app

// Mermaid in the assistant's prose, as mermaid-block.tsx shows it: the
// diagram drawn in the reply's colors (beautiful-mermaid's look: 13px/500
// node text, 1px strokes, orthogonal edges, 28px between nodes and 48px
// between layers), in a rounded-xl bordered box that drags to pan, with
// the hover toolbar's zoom (25%–400%), reset and copy. The diagram is laid
// out natively: flowcharts (graph / flowchart, any direction, the usual
// node shapes, labelled solid, dotted and thick links) and sequence
// diagrams (participants, actors, messages, notes, loop / alt / opt
// frames). Other kinds, and source that does not parse, show as their
// code, as a diagram still streaming in does before its first render.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// merScale maps the web's px to DIPs (16px rem → 13).
const merScale = 1

// merDiagram is a laid out diagram, w×h px, drawn at (x, y).
type merDiagram struct {
	w, h float32
	draw func(p *ui.Painter, x, y float32)
}

// merColors are beautiful-mermaid's, from the reply's palette.
type merColors struct {
	fg, muted, line, arrow, fill, stroke, bg ui.Color
	accent                                   ui.Color // xychart's first series (pol_mermaid_xy.go)
}

func merPalette(p *theme.Palette) merColors {
	return merColors{
		fg: p.Foreground, muted: p.MutedForeground, line: p.Foreground.Mix(p.Background, 0.5), arrow: p.Primary, // --_arrow: var(--accent) = --primary
		fill: p.Background.Mix(p.Foreground, 0.03), stroke: p.Border, bg: p.Background,
		accent: p.Primary,
	}
}

// merText is a label's lines, shaped.
type merText struct {
	lines [][]ui.Glyph
	ws    []float32
	w, h  float32
	size  float32
}

func merShape(s string, size float32, weight int) merText {
	s = strings.NewReplacer("<br/>", "\n", "<br />", "\n", "<br>", "\n", "\\n", "\n").Replace(s)
	t := merText{size: size}
	for _, l := range strings.Split(s, "\n") {
		g := ui.Shape(strings.TrimSpace(l), ui.Font{Size: size, Weight: weight})
		w := float32(0)
		if n := len(g); n > 0 {
			w = g[n-1].X + g[n-1].Advance
		}
		t.lines = append(t.lines, g)
		t.ws = append(t.ws, w)
		t.w = max(t.w, w)
	}
	t.h = float32(len(t.lines)) * size * 1.25
	return t
}

// draw draws t centered on (cx, cy).
func (t merText) draw(p *ui.Painter, cx, cy float32, c ui.Color) {
	y := cy - t.h/2
	lh := t.size * 1.25
	for i, g := range t.lines {
		p.Glyphs(g, cx-t.ws[i]/2, y+lh*0.5+t.size*0.36, c)
		y += lh
	}
}

func merArrowHead(p *ui.Painter, x, y, dx, dy float32, c ui.Color) {
	// 8×5, its tip at (x, y), pointing along (dx, dy).
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l == 0 {
		return
	}
	ux, uy := dx/l, dy/l
	bx, by := x-ux*8, y-uy*8
	var pa ui.Path
	pa.MoveTo(x, y).LineTo(bx-uy*2.5, by+ux*2.5).LineTo(bx+uy*2.5, by-ux*2.5).Close()
	p.FillPath(&pa, c)
}

func merUnquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	return strings.ReplaceAll(s, "#quot;", "\"")
}

// merParse lays out mermaid source, or reports false.
func merParse(src string, col merColors) (*merDiagram, bool) {
	lines := merLines(src)
	if len(lines) == 0 {
		return nil, false
	}
	head := strings.Fields(lines[0])
	switch head[0] {
	case "graph", "flowchart":
		dir := "TD"
		if len(head) > 1 {
			dir = strings.ToUpper(head[1])
		}
		return merFlowchart(lines[1:], dir, col)
	case "sequenceDiagram":
		return merSequence(lines[1:], col)
	case "stateDiagram", "stateDiagram-v2", "classDiagram", "erDiagram", "xychart-beta", "xychart":
		return polMerParse(head, lines, col)
	case "timeline":
		return mmTimeline(lines[1:], col) // mm_mermaid_more.go
	case "pie":
		return mmPie(head, lines[1:], col)
	case "mindmap":
		return mmMindmap(src, col)
	}
	return nil, false
}

// merLines are the source's statements: comments, front matter and
// directives dropped, `;` splitting.
func merLines(src string) []string {
	var out []string
	inFront := false
	for i, l := range strings.Split(src, "\n") {
		t := strings.TrimSpace(l)
		if i == 0 && t == "---" {
			inFront = true
			continue
		}
		if inFront {
			if t == "---" {
				inFront = false
			}
			continue
		}
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		for _, s := range strings.Split(t, ";") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// ---- flowchart ----

type merNode struct {
	id, shape string
	text      merText
	w, h      float32
	layer     int
	order     float32
	x, y      float32 // center
	defined   bool
	pol       *polMerBox // state/class/ER looks (pol_mermaid.go)
}

type merEdge struct {
	from, to      *merNode
	label         merText
	hasLabel      bool
	dotted, thick bool
	head, tail    bool
	lane          float32 // a detour's line across the flow, or 0

	pol *polMerEdgeInfo // class/ER end markers (pol_mermaid.go)
	mz  *mzElkRoute     // ELK-style route (mz_mermaid_elk.go)
}

type merFlow struct {
	nodes map[string]*merNode
	list  []*merNode
	edges []*merEdge
}

func (f *merFlow) node(id string) *merNode {
	if n := f.nodes[id]; n != nil {
		return n
	}
	n := &merNode{id: id, shape: "rect"}
	f.nodes[id] = n
	f.list = append(f.list, n)
	return n
}

func merIDRune(r byte) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r >= 0x80
}

// merShapes are a node's brackets, the longest first.
var merShapes = []struct{ open, close, shape string }{
	{"(((", ")))", "circle"}, {"((", "))", "circle"}, {"([", "])", "stadium"}, {"[[", "]]", "subroutine"},
	{"[(", ")]", "cylinder"}, {"{{", "}}", "hexagon"}, {"[/", "/]", "rect"}, {"[\\", "\\]", "rect"},
	{"[/", "\\]", "rect"}, {"[\\", "/]", "rect"}, {"[", "]", "rect"}, {"(", ")", "round"}, {"{", "}", "diamond"}, {">", "]", "flag"},
}

// parseNode reads a node at s[i:]: its id and shape, returning where it ends.
func (f *merFlow) parseNode(s string, i int) (*merNode, int, bool) {
	j := i
	for j < len(s) && merIDRune(s[j]) {
		j++
	}
	// An id may hold a "-" not starting a link.
	for j < len(s) && s[j] == '-' && j+1 < len(s) && merIDRune(s[j+1]) {
		j++
		for j < len(s) && merIDRune(s[j]) {
			j++
		}
	}
	if j == i {
		return nil, i, false
	}
	n := f.node(s[i:j])
	for _, sh := range merShapes {
		if !strings.HasPrefix(s[j:], sh.open) {
			continue
		}
		rest := s[j+len(sh.open):]
		end := -1
		if strings.HasPrefix(strings.TrimSpace(rest), "\"") {
			q := strings.IndexByte(rest, '"')
			if k := strings.IndexByte(rest[q+1:], '"'); k >= 0 {
				if e := strings.Index(rest[q+1+k+1:], sh.close); e >= 0 {
					end = q + 1 + k + 1 + e
				}
			}
		} else {
			end = strings.Index(rest, sh.close)
		}
		if end < 0 {
			return nil, i, false
		}
		n.text = merShape(merUnquote(rest[:end]), 13, 500)
		n.shape, n.defined = sh.shape, true
		j += len(sh.open) + end + len(sh.close)
		break
	}
	if strings.HasPrefix(s[j:], ":::") {
		j += 3
		for j < len(s) && merIDRune(s[j]) {
			j++
		}
	}
	return n, j, true
}

func merSkipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

// parseLink reads a link at s[i:].
func (f *merFlow) parseLink(s string, i int) (*merEdge, int, bool) {
	e := &merEdge{}
	j := i
	if j < len(s) && (s[j] == '<' || s[j] == 'x' || s[j] == 'o') && j+1 < len(s) && (s[j+1] == '-' || s[j+1] == '=') {
		e.tail = s[j] == '<'
		j++
	}
	k := j
	for k < len(s) && (s[k] == '-' || s[k] == '=' || s[k] == '.') {
		k++
	}
	run := s[j:k]
	if len(run) < 2 && !(len(run) == 1 && k < len(s) && s[k] == '>') {
		return nil, i, false
	}
	if k < len(s) && (s[k] == '>' || s[k] == 'x' || s[k] == 'o') && (k+1 >= len(s) || !merIDRune(s[k+1]) || s[k] == '>') {
		e.head = true
		k++
	} else if k < len(s) && s[k] == ' ' && (run == "--" || run == "==" || run == "-.") {
		// "-- text -->": the label, then the rest of the link.
		rest := s[k:]
		best, bl := -1, 0
		for _, op := range []string{"-->", "---", "==>", "===", ".->", ".-"} {
			if p := strings.Index(rest, op); p >= 0 && (best < 0 || p < best) {
				best, bl = p, len(op)
			}
		}
		if best < 0 {
			return nil, i, false
		}
		e.label, e.hasLabel = merShape(merUnquote(rest[:best]), 11, 400), true
		end := k + best + bl
		for end < len(s) && (s[end] == '-' || s[end] == '=' || s[end] == '.') {
			end++
		}
		op := s[k+best : end]
		if end < len(s) && s[end] == '>' {
			end++
			op += ">"
		}
		e.head = strings.HasSuffix(op, ">")
		run += op
		k = end
	}
	e.dotted, e.thick = strings.Contains(run, "."), strings.Contains(run, "=")
	k = merSkipSpace(s, k)
	if k < len(s) && s[k] == '|' {
		end := strings.IndexByte(s[k+1:], '|')
		if end < 0 {
			return nil, i, false
		}
		e.label, e.hasLabel = merShape(merUnquote(s[k+1:k+1+end]), 11, 400), true
		k += end + 2
	}
	return e, k, true
}

func merFlowchart(lines []string, dir string, col merColors) (*merDiagram, bool) {
	f := &merFlow{nodes: map[string]*merNode{}}
	for _, l := range lines {
		w := strings.Fields(l)[0]
		switch w {
		case "classDef", "class", "style", "linkStyle", "click", "direction", "end", "accTitle", "accDescr":
			continue
		case "subgraph":
			continue
		}
		i := 0
		var prev []*merNode
		for i < len(l) {
			i = merSkipSpace(l, i)
			var group []*merNode
			for {
				n, j, ok := f.parseNode(l, i)
				if !ok {
					return nil, false
				}
				group = append(group, n)
				i = merSkipSpace(l, j)
				if i < len(l) && l[i] == '&' {
					i = merSkipSpace(l, i+1)
					continue
				}
				break
			}
			if prev != nil {
				e := f.edges[len(f.edges)-1]
				f.edges = f.edges[:len(f.edges)-1]
				for _, a := range prev {
					for _, b := range group {
						ne := *e
						ne.from, ne.to = a, b
						f.edges = append(f.edges, &ne)
					}
				}
			}
			if i >= len(l) {
				break
			}
			e, j, ok := f.parseLink(l, i)
			if !ok {
				return nil, false
			}
			f.edges = append(f.edges, e)
			prev = group
			i = j
			if merSkipSpace(l, i) >= len(l) {
				return nil, false // a link to nothing: still streaming
			}
		}
	}
	if len(f.list) == 0 {
		return nil, false
	}
	polMerPost(f)
	for _, n := range f.list {
		if !n.defined {
			n.text = merShape(n.id, 13, 500)
		}
		n.w, n.h = n.text.w+40, n.text.h+20
		switch n.shape {
		case "diamond":
			s := max(n.text.w, n.text.h) + 34
			n.w, n.h = s*1.25, s*0.85
		case "circle":
			d := max(n.text.w, n.text.h) + 28
			n.w, n.h = d, d
		case "hexagon":
			n.w += 20
		case "cylinder":
			n.h += 10
		}
		polMerSize(n)
		mzElkSize(n) // mz_mermaid_elk.go
	}
	azMerSplitLabels(f)
	horiz := dir == "LR" || dir == "RL"
	merLayers(f)
	// Positions: layers along the flow, nodes across it.
	maxLayer := 0
	for _, n := range f.list {
		maxLayer = max(maxLayer, n.layer)
	}
	layers := make([][]*merNode, maxLayer+1)
	for _, n := range f.list {
		layers[n.layer] = append(layers[n.layer], n)
	}
	merOrder(f, layers)
	along := func(n *merNode) float32 {
		if horiz {
			return n.w
		}
		return n.h
	}
	across := func(n *merNode) float32 {
		if horiz {
			return n.h
		}
		return n.w
	}
	// Room for edge labels between layers.
	gapAfter := make([]float32, len(layers))
	for i := range gapAfter {
		gapAfter[i] = 48
	}
	for _, e := range f.edges {
		if e.hasLabel && e.to.layer > e.from.layer {
			l := e.label.h + 16
			if horiz {
				l = e.label.w + 24
			}
			gapAfter[e.from.layer] = max(gapAfter[e.from.layer], l)
		}
	}
	var pos float32
	var spanAcross float32
	widths := make([]float32, len(layers))
	for i, ls := range layers {
		var thick, wsum float32
		for k, n := range ls {
			thick = max(thick, along(n))
			if k > 0 {
				wsum += 28
			}
			wsum += across(n)
		}
		widths[i] = wsum
		spanAcross = max(spanAcross, wsum)
		for _, n := range ls {
			if horiz {
				n.x = pos + thick/2
			} else {
				n.y = pos + thick/2
			}
		}
		pos += thick + gapAfter[i]
	}
	spanAlong := pos - gapAfter[len(layers)-1]
	for i, ls := range layers {
		c := (spanAcross - widths[i]) / 2
		for _, n := range ls {
			if horiz {
				n.y = c + n.h/2
				c += n.h + 28
			} else {
				n.x = c + n.w/2
				c += n.w + 28
			}
		}
	}
	spanAcross = mzElkPlace(f, layers, horiz, dir == "BT" || dir == "RL", spanAcross) // mz_mermaid_elk.go
	w, h := spanAcross, spanAlong
	if horiz {
		w, h = spanAlong, spanAcross
	}
	// Back edges loop around the right (or the bottom) side, and so do
	// long edges a node between their ends would hide.
	var extra float32
	for _, e := range f.edges {
		if e.mz != nil { // routed by mz_mermaid_elk.go
			continue
		}
		if e.to.layer <= e.from.layer && e.to != e.from {
			extra = max(extra, 24)
			if e.hasLabel { // its box straddles the side lane
				extra = max(extra, 8+(e.label.w+2*azMerLabelPad)/2)
			}
		}
		if e.to.layer <= e.from.layer+1 {
			continue
		}
		lane, blocked := float32(0), false
		for _, n := range f.list {
			if n.layer <= e.from.layer || n.layer >= e.to.layer {
				continue
			}
			if horiz {
				lane = max(lane, n.y+n.h/2)
				blocked = blocked || n.y-n.h/2 < max(e.from.y, e.to.y) && n.y+n.h/2 > min(e.from.y, e.to.y)
			} else {
				lane = max(lane, n.x+n.w/2)
				blocked = blocked || n.x-n.w/2 < max(e.from.x, e.to.x) && n.x+n.w/2 > min(e.from.x, e.to.x)
			}
		}
		if blocked {
			if horiz {
				lane = max(lane, e.from.y+e.from.h/2, e.to.y+e.to.h/2)
			} else {
				lane = max(lane, e.from.x+e.from.w/2, e.to.x+e.to.w/2)
			}
			e.lane = lane + 20
			extra = max(extra, e.lane+8-spanAcross)
		}
	}
	if horiz {
		h += extra
	} else {
		w += extra
	}
	if dir == "BT" || dir == "RL" {
		for _, n := range f.list {
			if horiz {
				n.x = w - n.x
			} else {
				n.y = h - n.y
			}
		}
	}
	const pad = 24 // mermaidRender's padding
	w, h = w+2*pad, h+2*pad
	for _, n := range f.list {
		n.x += pad
		n.y += pad
	}
	for _, e := range f.edges {
		if e.lane > 0 {
			e.lane += pad
		}
	}
	d := &merDiagram{w: w * merScale, h: h * merScale}
	d.draw = func(p *ui.Painter, x0, y0 float32) {
		p.Transform(ui.Scaling(merScale, merScale), x0, y0, func() {
			for _, e := range f.edges {
				merDrawEdge(p, x0, y0, e, horiz, dir, w-pad, h-pad, col)
			}
			for _, n := range f.list {
				merDrawNode(p, x0+n.x, y0+n.y, n, col)
			}
		})
	}
	return d, true
}

// merLayers puts each node a layer below its sources: the longest path,
// back edges (of cycles) left out.
func merLayers(f *merFlow) {
	state := map[*merNode]int{}
	back := map[*merEdge]bool{}
	out := map[*merNode][]*merEdge{}
	for _, e := range f.edges {
		out[e.from] = append(out[e.from], e)
	}
	var visit func(n *merNode)
	visit = func(n *merNode) {
		state[n] = 1
		for _, e := range out[n] {
			switch state[e.to] {
			case 0:
				visit(e.to)
			case 1:
				back[e] = true
			}
		}
		state[n] = 2
	}
	for _, n := range f.list {
		if state[n] == 0 {
			visit(n)
		}
	}
	for range f.list {
		changed := false
		for _, e := range f.edges {
			if back[e] || e.from == e.to {
				continue
			}
			if e.to.layer < e.from.layer+1 {
				e.to.layer = e.from.layer + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
}

// merOrder orders each layer by its nodes' neighbours above (barycenters).
func merOrder(f *merFlow, layers [][]*merNode) {
	for _, ls := range layers {
		for i, n := range ls {
			n.order = float32(i)
		}
	}
	for pass := 0; pass < 4; pass++ {
		for li := 1; li < len(layers); li++ {
			for _, n := range layers[li] {
				var sum float32
				cnt := 0
				for _, e := range f.edges {
					if e.to == n && e.from.layer == li-1 {
						sum += e.from.order
						cnt++
					}
				}
				if cnt > 0 {
					n.order = sum / float32(cnt)
				}
			}
			sort.SliceStable(layers[li], func(a, b int) bool { return layers[li][a].order < layers[li][b].order })
			for i, n := range layers[li] {
				n.order = float32(i)
			}
		}
	}
}

func merDrawNode(p *ui.Painter, cx, cy float32, n *merNode, col merColors) {
	if polMerDrawNode(p, cx, cy, n, col) {
		return
	}
	if azMerLabelNode(p, cx, cy, n, col) {
		return
	}
	r := ui.Rect{X: cx - n.w/2, Y: cy - n.h/2, W: n.w, H: n.h}
	switch n.shape {
	case "round":
		p.Fill(r, col.fill, 6)
		p.Stroke(r, col.stroke, 6, 1)
	case "stadium":
		p.Fill(r, col.fill, n.h/2)
		p.Stroke(r, col.stroke, n.h/2, 1)
	case "circle":
		p.Fill(r, col.fill, n.w/2)
		p.Stroke(r, col.stroke, n.w/2, 1)
	case "diamond", "hexagon", "flag":
		var pa ui.Path
		switch n.shape {
		case "diamond":
			pa.MoveTo(cx, r.Y).LineTo(r.X+r.W, cy).LineTo(cx, r.Y+r.H).LineTo(r.X, cy).Close()
		case "hexagon":
			pa.MoveTo(r.X+12, r.Y).LineTo(r.X+r.W-12, r.Y).LineTo(r.X+r.W, cy).LineTo(r.X+r.W-12, r.Y+r.H).LineTo(r.X+12, r.Y+r.H).LineTo(r.X, cy).Close()
		default:
			pa.MoveTo(r.X, r.Y).LineTo(r.X+r.W, r.Y).LineTo(r.X+r.W, r.Y+r.H).LineTo(r.X, r.Y+r.H).LineTo(r.X+12, cy).Close()
		}
		p.FillPath(&pa, col.fill)
		p.StrokePath(&pa, 1, col.stroke)
	case "cylinder":
		p.Fill(r, col.fill, 0)
		var pa ui.Path
		ry := float32(6)
		pa.MoveTo(r.X, r.Y+ry).LineTo(r.X, r.Y+r.H-ry).CubeTo(r.X, r.Y+r.H+ry/3, r.X+r.W, r.Y+r.H+ry/3, r.X+r.W, r.Y+r.H-ry).LineTo(r.X+r.W, r.Y+ry)
		p.StrokePath(&pa, 1, col.stroke)
		var top ui.Path
		top.MoveTo(r.X, r.Y+ry).CubeTo(r.X, r.Y-ry/3, r.X+r.W, r.Y-ry/3, r.X+r.W, r.Y+ry).CubeTo(r.X+r.W, r.Y+ry*2.3, r.X, r.Y+ry*2.3, r.X, r.Y+ry)
		p.StrokePath(&top, 1, col.stroke)
	case "subroutine":
		p.Fill(r, col.fill, 0)
		p.Stroke(r, col.stroke, 0, 1)
		p.Line(r.X+6, r.Y, r.X+6, r.Y+r.H, 0.75, col.stroke)
		p.Line(r.X+r.W-6, r.Y, r.X+r.W-6, r.Y+r.H, 0.75, col.stroke)
	default:
		p.Fill(r, col.fill, 0)
		p.Stroke(r, col.stroke, 0, 1)
	}
	n.text.draw(p, cx, cy, col.fg)
}

// merDrawEdge draws an edge, orthogonally: out of the source's side
// toward the flow, across halfway, into the target's.
func merDrawEdge(p *ui.Painter, x0, y0 float32, e *merEdge, horiz bool, dir string, w, h float32, col merColors) {
	a, b := e.from, e.to
	width := float32(1)
	if e.thick {
		width = 2
	}
	var pts []float32
	rev := dir == "BT" || dir == "RL"
	sign := float32(1)
	if rev {
		sign = -1
	}
	switch {
	case a == b: // a loop on its side
		if horiz {
			pts = []float32{a.x + a.w/4, a.y - a.h/2, a.x + a.w/4, a.y - a.h/2 - 16, a.x - a.w/4, a.y - a.h/2 - 16, a.x - a.w/4, a.y - a.h/2}
		} else {
			pts = []float32{a.x + a.w/2, a.y - a.h/4, a.x + a.w/2 + 16, a.y - a.h/4, a.x + a.w/2 + 16, a.y + a.h/4, a.x + a.w/2, a.y + a.h/4}
		}
	case b.layer <= a.layer: // back: around the far side
		if horiz {
			side := h + 8
			pts = []float32{a.x, a.y + a.h/2, a.x, side, b.x, side, b.x, b.y + b.h/2}
		} else {
			side := w + 8
			pts = []float32{a.x + a.w/2, a.y, side, a.y, side, b.y, b.x + b.w/2, b.y}
		}
	case e.lane > 0 && horiz:
		pts = []float32{a.x, a.y + a.h/2, a.x, e.lane, b.x, e.lane, b.x, b.y + b.h/2}
	case e.lane > 0:
		pts = []float32{a.x + a.w/2, a.y, e.lane, a.y, e.lane, b.y, b.x + b.w/2, b.y}
	case horiz:
		sx, tx := a.x+sign*a.w/2, b.x-sign*b.w/2
		mx := tx - sign*24
		if b.layer == a.layer+1 {
			mx = (sx + tx) / 2
		}
		pts = []float32{sx, a.y, mx, a.y, mx, b.y, tx, b.y}
	default:
		sy, ty := a.y+sign*a.h/2, b.y-sign*b.h/2
		my := ty - sign*24
		if b.layer == a.layer+1 {
			my = (sy + ty) / 2
		}
		pts = []float32{a.x, sy, a.x, my, b.x, my, b.x, ty}
	}
	if q := mzElkPts(e); q != nil { // mz_mermaid_elk.go
		pts = q
	}
	// Drop zero-length legs.
	var pl []ui.Point
	for i := 0; i+1 < len(pts); i += 2 {
		pt := ui.Point{X: x0 + pts[i], Y: y0 + pts[i+1]}
		if n := len(pl); n > 0 && pl[n-1] == pt {
			continue
		}
		pl = append(pl, pt)
	}
	if len(pl) < 2 {
		return
	}
	var pa ui.Path
	pa.MoveTo(pl[0].X, pl[0].Y)
	for _, q := range pl[1:] {
		pa.LineTo(q.X, q.Y)
	}
	if e.dotted {
		pa.Dash(0, 3, 3)
	}
	p.StrokePath(&pa, width, col.line)
	polMerEdgeEnds(p, e, pl, col)
	if e.head {
		n := len(pl)
		merArrowHead(p, pl[n-1].X, pl[n-1].Y, pl[n-1].X-pl[n-2].X, pl[n-1].Y-pl[n-2].Y, col.arrow)
	}
	if e.tail {
		merArrowHead(p, pl[0].X, pl[0].Y, pl[0].X-pl[1].X, pl[0].Y-pl[1].Y, col.arrow)
	}
	if e.hasLabel {
		// On the middle leg, over a background box.
		m := len(pl) / 2
		lx, ly := (pl[m-1].X+pl[m].X)/2, (pl[m-1].Y+pl[m].Y)/2
		azMerDrawLabel(p, lx, ly, e.label, azMerEdgeStyle(e), col)
	}
}

// ---- sequence diagrams ----

type merActor struct {
	id    string
	text  merText
	actor bool
	x, w  float32
}

type merSeqItem struct {
	kind     string // msg, note, open, else, end
	from, to *merActor
	text     merText
	dotted   bool
	head     string // arrow, open, cross, async
	notePos  string
	label    string
}

func merSequence(lines []string, col merColors) (*merDiagram, bool) {
	actors := map[string]*merActor{}
	var order []*merActor
	actor := func(id string) *merActor {
		id = strings.TrimSpace(id)
		if a := actors[id]; a != nil {
			return a
		}
		a := &merActor{id: id, text: merShape(id, 13, 500)}
		actors[id] = a
		order = append(order, a)
		return a
	}
	var items []merSeqItem
	arrows := []struct {
		op            string
		dotted        bool
		head          string
		bidirectional bool
	}{
		{"<<-->>", true, "arrow", true}, {"<<->>", false, "arrow", true},
		{"-->>", true, "arrow", false}, {"->>", false, "arrow", false}, {"--x", true, "cross", false}, {"-x", false, "cross", false},
		{"--)", true, "async", false}, {"-)", false, "async", false}, {"-->", true, "open", false}, {"->", false, "open", false},
	}
	for _, l := range lines {
		f := strings.Fields(l)
		switch kw := f[0]; kw {
		case "participant", "actor":
			rest := strings.TrimSpace(strings.TrimPrefix(l, kw))
			id, alias, has := strings.Cut(rest, " as ")
			a := actor(id)
			a.actor = kw == "actor"
			if has {
				a.text = merShape(strings.TrimSpace(alias), 13, 500)
			}
			continue
		case "autonumber", "activate", "deactivate", "title", "box", "create", "destroy", "links", "link", "rect":
			continue
		case "loop", "alt", "opt", "par", "critical", "break", "else", "and", "option":
			label := strings.TrimSpace(strings.TrimPrefix(l, kw))
			k := "open"
			if kw == "else" || kw == "and" || kw == "option" {
				k = "else"
			}
			items = append(items, merSeqItem{kind: k, label: kw, text: merShape(label, 11, 400)})
			continue
		case "end":
			items = append(items, merSeqItem{kind: "end"})
			continue
		}
		if strings.HasPrefix(strings.ToLower(f[0]), "note") {
			rest := strings.TrimSpace(l[4:])
			head, text, ok := strings.Cut(rest, ":")
			if !ok {
				return nil, false
			}
			hf := strings.Fields(head)
			if len(hf) < 2 {
				return nil, false
			}
			pos := strings.ToLower(hf[0])
			who := strings.Join(hf[1:], " ")
			if pos != "over" && len(hf) >= 3 { // right of A, left of A
				who = strings.Join(hf[2:], " ")
			}
			parts := strings.Split(who, ",")
			it := merSeqItem{kind: "note", notePos: pos, from: actor(parts[0]), text: merShape(strings.TrimSpace(text), 11, 400)}
			it.to = it.from
			if len(parts) > 1 {
				it.to = actor(parts[1])
			}
			items = append(items, it)
			continue
		}
		head, text, _ := strings.Cut(l, ":")
		found := false
		for _, ar := range arrows {
			i := strings.Index(head, ar.op)
			if i < 0 {
				continue
			}
			from := strings.TrimSpace(head[:i])
			to := strings.TrimLeft(strings.TrimSpace(head[i+len(ar.op):]), "+-")
			if from == "" || to == "" {
				return nil, false
			}
			items = append(items, merSeqItem{kind: "msg", from: actor(from), to: actor(to), text: merShape(strings.TrimSpace(text), 11, 400), dotted: ar.dotted, head: ar.head})
			found = true
			break
		}
		if !found {
			return nil, false
		}
	}
	if len(order) == 0 {
		return nil, false
	}
	// Columns: wide enough for the actors and the messages between them.
	for _, a := range order {
		a.w = max(a.text.w+40, 90)
	}
	idx := map[*merActor]int{}
	for i, a := range order {
		idx[a] = i
	}
	gaps := make([]float32, len(order))
	for i := range gaps {
		gaps[i] = 50
	}
	for _, it := range items {
		if it.kind != "msg" || it.from == it.to {
			continue
		}
		i, j := idx[it.from], idx[it.to]
		if i > j {
			i, j = j, i
		}
		need := it.text.w + 24
		span := float32(0)
		for k := i; k < j; k++ {
			span += order[k].w/2 + order[k+1].w/2 + gaps[k]
		}
		if need > span {
			gaps[i] += need - span
		}
	}
	x := float32(10)
	for i, a := range order {
		a.x = x + a.w/2
		x += a.w + gaps[i]
	}
	w := x - gaps[len(order)-1] + 10
	const boxH = 38
	y := float32(boxH + 30)
	type placed struct {
		it      merSeqItem
		y, h    float32
		x0, x1  float32
		frameAt int
	}
	var ps []placed
	type frame struct {
		start int
		y     float32
		label string
		text  merText
		elses []float32
		etext []merText
	}
	var frames []frame
	type frameBox struct {
		x0, x1, y0, y1 float32
		label          string
		text           merText
		elses          []float32
		etext          []merText
	}
	var boxes []frameBox
	for _, it := range items {
		switch it.kind {
		case "open":
			frames = append(frames, frame{y: y - 8, label: it.label, text: it.text})
			y += 22
		case "else":
			if n := len(frames); n > 0 {
				frames[n-1].elses = append(frames[n-1].elses, y-4)
				frames[n-1].etext = append(frames[n-1].etext, it.text)
			}
			y += 20
		case "end":
			if n := len(frames); n > 0 {
				fr := frames[n-1]
				frames = frames[:n-1]
				boxes = append(boxes, frameBox{x0: 4, x1: w - 4, y0: fr.y, y1: y, label: fr.label, text: fr.text, elses: fr.elses, etext: fr.etext})
				y += 12
			}
		case "msg":
			h := it.text.h + 16
			if it.from == it.to {
				h += 20
			}
			ps = append(ps, placed{it: it, y: y + it.text.h + 6, h: h})
			y += h + 6
		case "note":
			h := it.text.h + 14
			x0, x1 := it.from.x, it.to.x
			if x0 > x1 {
				x0, x1 = x1, x0
			}
			nw := max(it.text.w+20, 80)
			switch it.notePos {
			case "right":
				x0, x1 = it.from.x+10, it.from.x+10+nw
			case "left":
				x0, x1 = it.from.x-10-nw, it.from.x-10
			default:
				x0, x1 = min(x0-it.from.w/2+10, (x0+x1)/2-nw/2), max(x1+it.to.w/2-10, (x0+x1)/2+nw/2)
			}
			ps = append(ps, placed{it: it, y: y, h: h, x0: x0, x1: x1})
			if x1+10 > w {
				w = x1 + 10
			}
			y += h + 10
		}
	}
	for _, fr := range frames { // left open while streaming
		boxes = append(boxes, frameBox{x0: 4, x1: w - 4, y0: fr.y, y1: y, label: fr.label, text: fr.text})
	}
	bottom := y + 10
	h := bottom + boxH
	d := &merDiagram{w: w * merScale, h: h * merScale}
	d.draw = func(p *ui.Painter, x0, y0 float32) {
		p.Transform(ui.Scaling(merScale, merScale), x0, y0, func() {
			for _, a := range order {
				var pa ui.Path
				pa.MoveTo(x0+a.x, y0+boxH).LineTo(x0+a.x, y0+bottom).Dash(0, 4, 4)
				p.StrokePath(&pa, 1, col.line)
				for _, by := range []float32{0, bottom} {
					r := ui.Rect{X: x0 + a.x - a.w/2, Y: y0 + by, W: a.w, H: boxH}
					p.Fill(r, col.fill, 0)
					p.Stroke(r, col.stroke, 0, 1)
					a.text.draw(p, x0+a.x, y0+by+boxH/2, col.fg)
				}
			}
			for _, b := range boxes {
				r := ui.Rect{X: x0 + b.x0, Y: y0 + b.y0, W: b.x1 - b.x0, H: b.y1 - b.y0}
				p.Stroke(r, col.stroke, 0, 1)
				tag := merShape(b.label, 11, 600)
				tr := ui.Rect{X: r.X, Y: r.Y, W: tag.w + 14, H: 18}
				p.Fill(tr, col.fill, 0)
				p.Stroke(tr, col.stroke, 0, 1)
				tag.draw(p, tr.X+tr.W/2, tr.Y+9, col.fg)
				if b.text.w > 0 {
					b.text.draw(p, r.X+tr.W+8+b.text.w/2, r.Y+9, col.muted)
				}
				for i, ey := range b.elses {
					var pa ui.Path
					pa.MoveTo(r.X, y0+ey).LineTo(r.X+r.W, y0+ey).Dash(0, 3, 3)
					p.StrokePath(&pa, 1, col.stroke)
					if i < len(b.etext) && b.etext[i].w > 0 {
						b.etext[i].draw(p, r.X+r.W/2, y0+ey+9, col.muted)
					}
				}
			}
			for _, pl := range ps {
				it := pl.it
				if it.kind == "note" {
					r := ui.Rect{X: x0 + pl.x0, Y: y0 + pl.y, W: pl.x1 - pl.x0, H: pl.h}
					p.Fill(r, col.fill.Mix(col.arrow, 0.06), 0)
					p.Stroke(r, col.stroke, 0, 1)
					it.text.draw(p, r.X+r.W/2, r.Y+r.H/2, col.fg)
					continue
				}
				ax, bx := x0+it.from.x, x0+it.to.x
				ly := y0 + pl.y
				var pa ui.Path
				if it.from == it.to {
					pa.MoveTo(ax, ly).LineTo(ax+30, ly).LineTo(ax+30, ly+20).LineTo(ax+1, ly+20)
				} else {
					pa.MoveTo(ax, ly).LineTo(bx, ly)
				}
				if it.dotted {
					pa.Dash(0, 4, 3)
				}
				p.StrokePath(&pa, 1, col.line)
				tx, ty, dx := bx, ly, bx-ax
				if it.from == it.to {
					tx, ty, dx = ax, ly+20, -1
				}
				switch it.head {
				case "arrow":
					merArrowHead(p, tx, ty, dx, 0, col.arrow)
				case "cross":
					s := float32(4)
					cx := tx - sign32(dx)*6
					p.Line(cx-s, ty-s, cx+s, ty+s, 1.25, col.arrow)
					p.Line(cx-s, ty+s, cx+s, ty-s, 1.25, col.arrow)
				case "async":
					var ah ui.Path
					ah.MoveTo(tx-sign32(dx)*8, ty-5).LineTo(tx, ty)
					p.StrokePath(&ah, 1, col.arrow)
				}
				mid := (ax + bx) / 2
				if it.from == it.to {
					mid = ax + 15 + it.text.w/2
				}
				it.text.draw(p, mid, ly-6-it.text.h/2, col.fg)
			}
		})
	}
	return d, true
}

func sign32(v float32) float32 {
	if v < 0 {
		return -1
	}
	return 1
}

// ---- the block ----

// msgMermaidBlock is MermaidBlock.
func (a *App) msgMermaidBlock(dark bool) func(c *ui.Context, b *markdown.CodeBlockView) {
	return func(c *ui.Context, b *markdown.CodeBlockView) {
		p := paletteLight
		if dark {
			p = paletteDark
		}
		code := b.Code()
		// Keep one stable state key across the open -> closed transition so
		// st.mer survives fence close and w5MerMorph smoothly morphs instead of
		// dropping the diagram back to raw code.
		st := mdBlockState("mermaid:"+map[bool]string{true: "d", false: "l"}[dark]+":"+strconv.Itoa(b.Index), "mermaid")
		// Lay out again when the code changed: at most every 260ms while
		// streaming, as the renderer's throttle.
		if (st.merCode != code || m2BmStale(st.mer, code, b.Open)) && (!b.Open || st.mer == nil || c.Now().Sub(st.merAt) >= 260*time.Millisecond) {
			if d, ok := a.m2MerParse(code, merPalette(p), b.Open); ok { // m2: beautiful-mermaid's render (m2_bm.go)
				st.mer = d
			} else if !b.Open {
				st.mer = nil
			}
			st.merCode, st.merAt = code, c.Now()
		}
		if b.Open && st.merCode != code {
			c.After(260 * time.Millisecond)
		}
		d := a.w5MerMorph(c, st, st.mer) // w5_mermaid_morph.go: streaming renders morph
		if d == nil {
			a.codeBlock(c, b)
			return
		}
		box := ui.Column(c).AlignSelf(ui.Stretch).MinHeight(97.5).Background(p.Background).Border(1, p.Border).
			Radius(radiusXl).Clip().Justify(ui.Center).AlignItems(ui.Stretch).Unselectable()
		azZoomInput(box, &st.zoom, 0.25, 4, 0.25, true)
		if open, _ := st.pointer(box); open {
			a.apExpandMermaid(code)
		}
		hover := box.Hovered()
		box.Children(func() {
			ui.Row(c).Padding(13).Justify(ui.Center).Children(func() {
				ui.Box(c).Width(azMerFitW(c, d)).Shrink(1).MinWidth(0).AspectRatio(d.w / d.h).Draw(func(pt *ui.Painter, r ui.Rect) {
					r = m2SnapOrigin(pt, r) // m2: the svg's origin on whole device pixels, as Chromium paints a replaced element
					s := r.W / d.w
					view := ui.Scaling(s*st.zoom, s*st.zoom).Then(ui.Translation(st.panX, st.panY))
					pt.Transform(view, r.X+r.W/2, r.Y+r.H/2, func() {
						// d draws at (x, y) unscaled: center it in r.
						d.draw(pt, r.X+r.W/2-d.w/2, r.Y+r.H/2-d.h/2)
					})
				})
			})
			// The hover toolbar: top-2 right-2, bg-background/80, border,
			// rounded-md, p-0.5, gap-0.5.
			bar := ui.Row(c).Absolute().Top(6.5).Right(6.5).Gap(1.625).Padding(1.625).AlignItems(ui.Center).
				Background(p.Background.Alpha(0.8)).Border(1, p.Border).Radius(radiusMd).BackdropBlur(2)
			if !hover {
				bar.Opacity(0)
			}
			bar.Children(func() {
				const minZ, maxZ = 0.25, 4
				if merToolBtn(c, p, mdIcZoomOut, i18n.T("infographic.zoomOut", "Zoom out"), st.zoom <= minZ) {
					st.zoom = max(minZ, st.zoom-0.25)
				}
				ui.Text(c, strconv.Itoa(int(math.Round(float64(st.zoom*100))))+"%").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					MinWidth(32.5).TextAlign(ui.Center).Unselectable()
				if merToolBtn(c, p, mdIcZoomIn, i18n.T("infographic.zoomIn", "Zoom in"), st.zoom >= maxZ) {
					st.zoom = min(maxZ, st.zoom+0.25)
				}
				if merToolBtn(c, p, msgIcRotateCcw, i18n.T("infographic.resetView", "Reset view"), st.zoom == 1 && st.panX == 0 && st.panY == 0) {
					st.zoom, st.panX, st.panY = 1, 0, 0
				}
				mdDivider(c, p, 1.625)
				icon, label := msgIcCopy, i18n.T("codeBlock.copyCode", "Copy code")
				if mdCopied(c, st) {
					icon, label = msgIcCheck, i18n.T("codeBlock.copied", "Copied")
				}
				if merToolBtn(c, p, icon, label, false) {
					mdCopy(c, st, code)
				}
				a.polMerToolbar(c, p, d, code)
			})
		})
	}
}

// merToolBtn is the toolbar's size-6 rounded buttons, size-3.5 icons.
func merToolBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) bool {
	b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(3.25).Label(label).Tooltip(label).Disabled(disabled).Justify(ui.Center).AlignItems(ui.Center)
	fg := p.MutedForeground
	if b.Hovered() && !disabled {
		fg = p.Foreground
	}
	if disabled {
		b.Opacity(0.4)
	}
	b.Children(func() { ui.Icon(c, icon).Size(11.375, 11.375).TextColor(fg) })
	return b.Clicked() && !disabled
}
