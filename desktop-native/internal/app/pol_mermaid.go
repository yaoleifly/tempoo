package app

// More mermaid kinds, as beautiful-mermaid renders them in
// mermaid-block.tsx: state diagrams, class diagrams and ER diagrams are
// translated into a flowchart of generated node ids and laid out by
// merFlowchart (messages_md_mermaid.go); a few hooks there hand each
// generated node and edge its pol box (pseudo-state circles, class
// compartments, entity tables) and its end markers (inheritance
// triangles, diamonds, crow's feet). xychart-beta is drawn directly
// (pol_mermaid_xy.go).

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// polMerBox is a generated node's own look.
type polMerBox struct {
	kind  string // "start", "end", "class", "entity"
	name  merText
	anno  merText // class «annotation»
	attrs []polMerRow
	meths []polMerRow
	inner *merDiagram // a composite state's children (mz_mermaid.go)
}

// polMerRow is a class member (vis + text) or an entity attribute
// (key badge, type, name).
type polMerRow struct {
	vis, text      merText
	key, typ, name merText
	hasKey         bool
}

// polMerEdgeInfo is a generated edge's end markers and end labels.
type polMerEdgeInfo struct {
	startMark, endMark string // "triangle", "diamond", "odiamond", "arrow", ER "one"/"zeroOne"/"many"/"zeroMany"
	startLbl, endLbl   merText
	hasStart, hasEnd   bool
}

// polMerSpec is what a translated diagram adds to its flowchart.
type polMerSpec struct {
	nodes map[string]*polMerNodeSpec
	edges []*polMerEdgeSpec
}

type polMerNodeSpec struct {
	label string
	shape string
	box   *polMerBox
}

type polMerEdgeSpec struct {
	label  string
	dotted bool
	head   bool
	info   *polMerEdgeInfo
}

var (
	polMerSeq   atomic.Int64
	polMerSpecs sync.Map // token → *polMerSpec
)

// polMerParse lays out the kinds merParse does not know itself.
func polMerParse(head []string, lines []string, col merColors) (*merDiagram, bool) {
	switch head[0] {
	case "stateDiagram", "stateDiagram-v2":
		return polMerState(lines[1:], col)
	case "classDiagram":
		return polMerClass(lines[1:], col)
	case "erDiagram":
		return polMerER(lines[1:], col)
	case "xychart-beta", "xychart":
		return polMerXY(lines, col)
	}
	return nil, false
}

// polMerBuilder collects a translated diagram.
type polMerBuilder struct {
	token string
	ids   map[string]string // source id → generated id
	order []string
	spec  *polMerSpec
	links []string
}

func polMerNewBuilder() *polMerBuilder {
	return &polMerBuilder{
		token: "polm" + strconv.FormatInt(polMerSeq.Add(1), 10) + "n",
		ids:   map[string]string{},
		spec:  &polMerSpec{nodes: map[string]*polMerNodeSpec{}},
	}
}

// node returns the generated id of a source id, creating its spec.
func (b *polMerBuilder) node(id string) *polMerNodeSpec {
	g, ok := b.ids[id]
	if !ok {
		g = b.token + strconv.Itoa(len(b.ids))
		b.ids[id] = g
		b.order = append(b.order, g)
		b.spec.nodes[g] = &polMerNodeSpec{label: id, shape: "round"}
	}
	return b.spec.nodes[g]
}

func (b *polMerBuilder) edge(from, to string, es *polMerEdgeSpec) {
	b.node(from)
	b.node(to)
	b.links = append(b.links, b.ids[from]+" --> "+b.ids[to])
	b.spec.edges = append(b.spec.edges, es)
}

// layout runs merFlowchart on the generated text.
func (b *polMerBuilder) layout(dir string, col merColors) (*merDiagram, bool) {
	if len(b.order) == 0 {
		return nil, false
	}
	lines := append([]string{}, b.order...)
	lines = append(lines, b.links...)
	tok := strings.TrimSuffix(b.token, "n")
	polMerSpecs.Store(tok, b.spec)
	defer polMerSpecs.Delete(tok)
	return merFlowchart(lines, dir, col)
}

// polMerPost runs after merFlowchart parsed a generated diagram: it
// gives its nodes and edges their labels, shapes and pol looks.
func polMerPost(f *merFlow) {
	if len(f.list) == 0 || !strings.HasPrefix(f.list[0].id, "polm") {
		return
	}
	id := f.list[0].id
	k := strings.IndexByte(id[4:], 'n')
	if k < 0 {
		return
	}
	v, ok := polMerSpecs.Load(id[:4+k])
	if !ok {
		return
	}
	spec := v.(*polMerSpec)
	for _, n := range f.list {
		ns := spec.nodes[n.id]
		if ns == nil {
			continue
		}
		n.shape, n.defined, n.pol = ns.shape, true, ns.box
		n.text = merShape(ns.label, 13, 500)
	}
	for i, e := range f.edges {
		if i >= len(spec.edges) {
			break
		}
		es := spec.edges[i]
		e.dotted, e.head, e.pol = es.dotted, es.head, es.info
		if es.label != "" {
			e.label, e.hasLabel = merShape(es.label, 11, 400), true
		}
	}
}

// polMerSize sizes a node with a pol look (after the shape's own size).
func polMerSize(n *merNode) {
	bx := n.pol
	if bx == nil {
		return
	}
	switch bx.kind {
	case "start", "end":
		n.w, n.h = 28, 28
	case "class":
		w := bx.name.w
		if bx.anno.w > 0 {
			w = max(w, bx.anno.w)
		}
		for _, r := range append(append([]polMerRow{}, bx.attrs...), bx.meths...) {
			w = max(w, r.vis.w+r.text.w)
		}
		n.w = max(120, w+16)
		h := float32(32)
		if bx.anno.w > 0 {
			h += 16
		}
		sec := func(rs []polMerRow) float32 {
			if len(rs) == 0 {
				return 8
			}
			return float32(len(rs))*20 + 8
		}
		n.h = h + sec(bx.attrs) + sec(bx.meths)
	case "entity":
		w := bx.name.w + 28
		for _, r := range bx.attrs {
			rw := 16 + r.typ.w + 16 + r.name.w
			if r.hasKey {
				rw += r.key.w + 8 + 6
			}
			w = max(w, rw)
		}
		n.w = max(140, w)
		rows := max(1, len(bx.attrs))
		n.h = 34 + float32(rows)*22
	case "group":
		mzGroupSize(n)
	}
}

// polShape shapes a single-line label in a font.
func polShape(s string, size float32, weight int, family string, italic bool) merText {
	t := merText{size: size}
	g := ui.Shape(s, ui.Font{Family: family, Size: size, Weight: weight, Italic: italic})
	w := float32(0)
	if n := len(g); n > 0 {
		w = g[n-1].X + g[n-1].Advance
	}
	t.lines, t.ws, t.w, t.h = [][]ui.Glyph{g}, []float32{w}, w, size*1.25
	return t
}

// polTextAt draws a single-line merText with its left at x, centered on cy.
func polTextAt(p *ui.Painter, t merText, x, cy float32, c ui.Color) {
	if len(t.lines) == 0 {
		return
	}
	p.Glyphs(t.lines[0], x, cy+t.size*0.36, c)
}

// polMerDrawNode draws a node with a pol look; false leaves it to merDrawNode.
func polMerDrawNode(p *ui.Painter, cx, cy float32, n *merNode, col merColors) bool {
	bx := n.pol
	if bx == nil {
		return false
	}
	sec := col.fg.Mix(col.bg, 0.4)
	faint := col.fg.Mix(col.bg, 0.75)
	r := ui.Rect{X: cx - n.w/2, Y: cy - n.h/2, W: n.w, H: n.h}
	switch bx.kind {
	case "start":
		p.Fill(ui.Rect{X: cx - 12, Y: cy - 12, W: 24, H: 24}, col.fg, 12)
	case "end":
		p.Stroke(ui.Rect{X: cx - 12, Y: cy - 12, W: 24, H: 24}, col.fg, 12, 1.5)
		p.Fill(ui.Rect{X: cx - 8, Y: cy - 8, W: 16, H: 16}, col.fg, 8)
	case "class":
		hdr := float32(32)
		if bx.anno.w > 0 {
			hdr += 16
		}
		p.Fill(r, col.fill, 0)
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: hdr}, col.bg.Mix(col.fg, 0.05), 0)
		if bx.anno.w > 0 {
			bx.anno.draw(p, cx, r.Y+14, col.muted)
			bx.name.draw(p, cx, r.Y+hdr-16, col.fg)
		} else {
			bx.name.draw(p, cx, r.Y+hdr/2, col.fg)
		}
		div := col.bg.Mix(col.fg, 0.12)
		y := r.Y + hdr
		p.Line(r.X, y, r.X+r.W, y, 1, div)
		rows := func(rs []polMerRow) {
			y0 := y + 4
			for i, rw := range rs {
				ry := y0 + float32(i)*20 + 10
				polTextAt(p, rw.vis, r.X+8, ry, col.bg.Mix(col.fg, 0.25))
				polTextAt(p, rw.text, r.X+8+rw.vis.w, ry, col.muted)
			}
			if len(rs) == 0 {
				y += 8
			} else {
				y += float32(len(rs))*20 + 8
			}
		}
		rows(bx.attrs)
		p.Line(r.X, y, r.X+r.W, y, 1, div)
		rows(bx.meths)
		p.Stroke(r, col.stroke, 0, 1)
	case "entity":
		p.Fill(r, col.fill, 0)
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 34}, col.bg.Mix(col.fg, 0.05), 0)
		bx.name.draw(p, cx, r.Y+17, col.fg)
		p.Line(r.X, r.Y+34, r.X+r.W, r.Y+34, 1, col.bg.Mix(col.fg, 0.12))
		if len(bx.attrs) == 0 {
			t := polShape("(no attributes)", 11, 400, "", true)
			t.draw(p, cx, r.Y+34+11, faint)
		}
		for i, at := range bx.attrs {
			ry := r.Y + 34 + float32(i)*22 + 11
			x := r.X + 8
			if at.hasKey {
				kw := at.key.w + 8
				p.Fill(ui.Rect{X: r.X + 6, Y: ry - 7, W: kw, H: 14}, col.bg.Mix(col.fg, 0.1), 2)
				at.key.draw(p, r.X+6+kw/2, ry, sec)
				x += kw + 6
			}
			polTextAt(p, at.typ, x, ry, col.muted)
			polTextAt(p, at.name, r.X+r.W-8-at.name.w, ry, sec)
		}
		p.Stroke(r, col.stroke, 0, 1)
	case "group":
		mzGroupDraw(p, r, n, col)
	default:
		return false
	}
	return true
}

// polMerEdgeEnds draws a generated edge's end markers and end labels on
// its points pl (source first).
func polMerEdgeEnds(p *ui.Painter, e *merEdge, pl []ui.Point, col merColors) {
	info := e.pol
	if info == nil || len(pl) < 2 {
		return
	}
	n := len(pl)
	// Directions pointing into each end's node.
	end := func(at, prev ui.Point) (float32, float32) {
		dx, dy := at.X-prev.X, at.Y-prev.Y
		l := float32(math.Hypot(float64(dx), float64(dy)))
		if l == 0 {
			return 0, 1
		}
		return dx / l, dy / l
	}
	sx, sy := end(pl[0], pl[1])
	ex, ey := end(pl[n-1], pl[n-2])
	polMerMark(p, info.startMark, pl[0].X, pl[0].Y, sx, sy, col)
	polMerMark(p, info.endMark, pl[n-1].X, pl[n-1].Y, ex, ey, col)
	lbl := func(t merText, at ui.Point, ux, uy float32) {
		// 14px back along the line, 10px to its side.
		x, y := at.X-ux*18-uy*10, at.Y-uy*18+ux*10
		t.draw(p, x, y, col.muted)
	}
	if info.hasStart {
		lbl(info.startLbl, pl[0], sx, sy)
	}
	if info.hasEnd {
		lbl(info.endLbl, pl[n-1], ex, ey)
	}
}

// polMerMark draws one marker with its tip at (x, y), pointing along
// (ux, uy).
func polMerMark(p *ui.Painter, kind string, x, y, ux, uy float32, col merColors) {
	if kind == "" {
		return
	}
	px, py := -uy, ux // across the line
	at := func(back, side float32) (float32, float32) {
		return x - ux*back + px*side, y - uy*back + py*side
	}
	line := col.line
	switch kind {
	case "triangle":
		var pa ui.Path
		ax, ay := at(12, 5)
		bx, by := at(12, -5)
		pa.MoveTo(x, y).LineTo(ax, ay).LineTo(bx, by).Close()
		p.FillPath(&pa, col.bg)
		p.StrokePath(&pa, 1, line)
	case "diamond", "odiamond":
		var pa ui.Path
		ax, ay := at(7, 5)
		bx, by := at(14, 0)
		cx, cy := at(7, -5)
		pa.MoveTo(x, y).LineTo(ax, ay).LineTo(bx, by).LineTo(cx, cy).Close()
		if kind == "diamond" {
			p.FillPath(&pa, line)
		} else {
			p.FillPath(&pa, col.bg)
		}
		p.StrokePath(&pa, 1, line)
	case "arrow":
		ax, ay := at(8, 3)
		bx, by := at(8, -3)
		var pa ui.Path
		pa.MoveTo(ax, ay).LineTo(x, y).LineTo(bx, by)
		p.StrokePath(&pa, 1, line)
	case "one", "zeroOne", "many", "zeroMany":
		// Crow's foot (er/renderer.ts renderCrowsFoot): the tip 4px back
		// from the box, the back point 16px.
		const sw = 1.25
		tx, ty := at(4, 0)
		many := kind == "many" || kind == "zeroMany"
		if many {
			bx, by := at(16, 0)
			for _, s := range []float32{-7, 0, 7} {
				fx, fy := tx+px*s, ty+py*s
				p.StrokePolyline([][2]float32{{bx, by}, {fx, fy}}, sw, line) // slanted: Line draws only axis-aligned
			}
		} else {
			for _, b := range []float32{4, 8} {
				ax, ay := at(b, 6)
				cx, cy := at(b, -6)
				p.StrokePolyline([][2]float32{{ax, ay}, {cx, cy}}, sw, line)
			}
		}
		if kind == "zeroOne" || kind == "zeroMany" {
			off := float32(12)
			if many {
				off = 20
			}
			ox, oy := at(off, 0)
			r := ui.Rect{X: ox - 4, Y: oy - 4, W: 8, H: 8}
			p.Fill(r, col.bg, 4)
			p.Stroke(r, line, 4, sw)
		}
	}
}

// ---- state diagrams ----

var (
	polStTrans = lazyre.New(`^(\[\*\]|[\w\p{L}-]+)\s*-->\s*(\[\*\]|[\w\p{L}-]+)(?:\s*:\s*(.+))?$`)
	polStAlias = lazyre.New(`^state\s+"([^"]+)"\s+as\s+([\w\p{L}]+)\s*$`)
	polStComp  = lazyre.New(`^state\s+(?:"([^"]+)"\s+as\s+)?([\w\p{L}]+)\s*\{$`)
	polStDesc  = lazyre.New(`^([\w\p{L}-]+)\s*:\s*(.+)$`)
	polStDir   = lazyre.New(`(?i)^direction\s+(TD|TB|LR|BT|RL)\s*$`)
)

// polMerState is stateDiagram(-v2): states, [*] start and end pseudo
// states (one each per occurrence, as beautiful-mermaid), labelled
// transitions. Composite states are groups around their children's own
// layout (mz_mermaid.go); notes are left out, as beautiful-mermaid does.
func polMerState(lines []string, col merColors) (*merDiagram, bool) {
	b := polMerNewBuilder()
	lines, comps, compOrder := mzStateComposites(lines)
	mzStateGroups(b, comps, compOrder, col)
	dir := "TD"
	starts, ends, depth := 0, 0, 0
	inNote := false
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if inNote {
			if strings.HasPrefix(l, "end note") {
				inNote = false
			}
			continue
		}
		switch {
		case strings.HasPrefix(l, "note "):
			if !strings.Contains(l, ":") {
				inNote = true
			}
			continue
		case strings.HasPrefix(l, "classDef ") || strings.HasPrefix(l, "class ") || strings.HasPrefix(l, "style ") || strings.HasPrefix(l, "linkStyle "):
			continue
		}
		if m := polStDir.FindStringSubmatch(l); m != nil {
			if depth == 0 {
				dir = strings.ToUpper(m[1])
				if dir == "TB" {
					dir = "TD"
				}
			}
			continue
		}
		if polStComp.MatchString(l) {
			depth++
			continue
		}
		if l == "}" {
			depth = max(0, depth-1)
			continue
		}
		if m := polStAlias.FindStringSubmatch(l); m != nil {
			b.node(m[2]).label = m[1]
			continue
		}
		if m := polStTrans.FindStringSubmatch(l); m != nil {
			from, to := m[1], m[2]
			if from == "[*]" {
				starts++
				from = "\x00start" + strconv.Itoa(starts)
				ns := b.node(from)
				ns.label, ns.box = "", &polMerBox{kind: "start"}
			}
			if to == "[*]" {
				ends++
				to = "\x00end" + strconv.Itoa(ends)
				ns := b.node(to)
				ns.label, ns.box = "", &polMerBox{kind: "end"}
			}
			b.edge(from, to, &polMerEdgeSpec{label: strings.TrimSpace(m[3]), head: true})
			continue
		}
		if m := polStDesc.FindStringSubmatch(l); m != nil {
			b.node(m[1]).label = strings.TrimSpace(m[2])
			continue
		}
	}
	return b.layout(dir, col)
}

// ---- class diagrams ----

var (
	polClsRel    = lazyre.New(`^([\w\p{L}]+)(?:~[^~]*~)?\s*(?:"([^"]*)"\s*)?(<\|--|--\|>|\*--|--\*|o--|--o|<--|-->|<\.\.|\.\.>|<\|\.\.|\.\.\|>|--|\.\.)\s*(?:"([^"]*)"\s*)?([\w\p{L}]+)(?:~[^~]*~)?(?:\s*:\s*(.+))?$`)
	polClsBlock  = lazyre.New(`^class\s+([\w\p{L}]+)(?:~([^~]*)~)?\s*(\{)?\s*$`)
	polClsMember = lazyre.New(`^([\w\p{L}]+)\s*:\s*(.+)$`)
	polClsAnno   = lazyre.New(`^<<([^>]+)>>\s*([\w\p{L}]+)?$`)
)

type polClsData struct {
	name  string
	anno  string
	attrs []string
	meths []string
}

// polMerClass is classDiagram: classes with annotations and members
// (attributes, then methods), relations with their markers, labels and
// cardinalities.
func polMerClass(lines []string, col merColors) (*merDiagram, bool) {
	b := polMerNewBuilder()
	classes := map[string]*polClsData{}
	cls := func(id string) *polClsData {
		if c := classes[id]; c != nil {
			return c
		}
		c := &polClsData{name: id}
		classes[id] = c
		b.node(id)
		return c
	}
	addMember := func(c *polClsData, m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		if mm := polClsAnno.FindStringSubmatch(m); mm != nil {
			c.anno = mm[1]
			return
		}
		if strings.Contains(m, "(") {
			c.meths = append(c.meths, m)
		} else {
			c.attrs = append(c.attrs, m)
		}
	}
	var open *polClsData
	dir := "TD"
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if open != nil {
			if l == "}" {
				open = nil
				continue
			}
			addMember(open, l)
			continue
		}
		if m := polStDir.FindStringSubmatch(l); m != nil {
			dir = strings.ToUpper(m[1])
			if dir == "TB" {
				dir = "TD"
			}
			continue
		}
		if m := polClsBlock.FindStringSubmatch(l); m != nil {
			c := cls(m[1])
			if m[2] != "" {
				c.name = m[1] + "<" + m[2] + ">"
			}
			if m[3] == "{" {
				open = c
			}
			continue
		}
		if m := polClsAnno.FindStringSubmatch(l); m != nil && m[2] != "" {
			cls(m[2]).anno = m[1]
			continue
		}
		if m := polClsRel.FindStringSubmatch(l); m != nil {
			cls(m[1])
			cls(m[5])
			es := &polMerEdgeSpec{label: strings.TrimSpace(m[6]), info: &polMerEdgeInfo{}}
			op := m[3]
			es.dotted = strings.Contains(op, "..")
			switch op {
			case "<|--", "<|..":
				es.info.startMark = "triangle"
			case "--|>", "..|>":
				es.info.endMark = "triangle"
			case "*--":
				es.info.startMark = "diamond"
			case "--*":
				es.info.endMark = "diamond"
			case "o--":
				es.info.startMark = "odiamond"
			case "--o":
				es.info.endMark = "odiamond"
			case "<--", "<..":
				es.info.startMark = "arrow"
			case "-->", "..>":
				es.info.endMark = "arrow"
			}
			if m[2] != "" {
				es.info.startLbl, es.info.hasStart = polShape(m[2], 11, 400, "", false), true
			}
			if m[4] != "" {
				es.info.endLbl, es.info.hasEnd = polShape(m[4], 11, 400, "", false), true
			}
			b.edge(m[1], m[5], es)
			continue
		}
		if m := polClsMember.FindStringSubmatch(l); m != nil {
			addMember(cls(m[1]), m[2])
			continue
		}
	}
	member := func(s string) polMerRow {
		var r polMerRow
		if s != "" && strings.ContainsRune("+-#~", rune(s[0])) {
			r.vis = polShape(s[:1], 11, 400, theme.FontMono, false)
			s = s[1:]
		}
		r.text = polShape(s, 11, 400, theme.FontMono, false)
		return r
	}
	for id, c := range classes {
		bx := &polMerBox{kind: "class", name: polShape(c.name, 13, 700, "", false)}
		if c.anno != "" {
			bx.anno = polShape("«"+c.anno+"»", 11, 400, "", true)
		}
		for _, s := range c.attrs {
			bx.attrs = append(bx.attrs, member(s))
		}
		for _, s := range c.meths {
			bx.meths = append(bx.meths, member(s))
		}
		ns := b.node(id)
		ns.label, ns.shape, ns.box = c.name, "rect", bx
	}
	return b.layout(dir, col)
}

// ---- ER diagrams ----

var (
	polErRel    = lazyre.New(`^([\w\p{L}-]+|"[^"]+")\s*(\|\||\|o|o\||\}\||\}o|\|\{|o\{)(--|\.\.)(\|\||\|o|o\||\}\||\}o|\|\{|o\{)\s*([\w\p{L}-]+|"[^"]+")\s*:\s*(.+)$`)
	polErBlock  = lazyre.New(`^([\w\p{L}-]+|"[^"]+")\s*\{\s*$`)
	polErAttr   = lazyre.New(`^(\S+)\s+(\S+)(?:\s+((?:PK|FK|UK)(?:\s*,\s*(?:PK|FK|UK))*))?(?:\s+"([^"]*)")?\s*$`)
	polErSingle = lazyre.New(`^([\w\p{L}-]+|"[^"]+")\s*$`)
)

func polErCard(s string) string {
	switch s {
	case "||":
		return "one"
	case "|o", "o|":
		return "zeroOne"
	case "}|", "|{":
		return "many"
	}
	return "zeroMany"
}

// polMerER is erDiagram: entities with attribute rows (keys, type,
// name), relationships with crow's-foot cardinalities and labels; LR.
func polMerER(lines []string, col merColors) (*merDiagram, bool) {
	b := polMerNewBuilder()
	type ent struct {
		rows []polMerRow
	}
	ents := map[string]*ent{}
	get := func(id string) *ent {
		id = strings.Trim(id, `"`)
		if e := ents[id]; e != nil {
			return e
		}
		e := &ent{}
		ents[id] = e
		b.node(id)
		return e
	}
	var open *ent
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if open != nil {
			if l == "}" {
				open = nil
				continue
			}
			if m := polErAttr.FindStringSubmatch(l); m != nil {
				r := polMerRow{
					typ:  polShape(m[1], 11, 400, theme.FontMono, false),
					name: polShape(m[2], 11, 400, theme.FontMono, false),
				}
				if m[3] != "" {
					keys := strings.Join(strings.FieldsFunc(m[3], func(r rune) bool { return r == ',' || r == ' ' }), ",")
					r.key, r.hasKey = polShape(keys, 9, 600, "", false), true
				}
				open.rows = append(open.rows, r)
			}
			continue
		}
		if strings.HasPrefix(l, "direction ") {
			continue
		}
		if m := polErBlock.FindStringSubmatch(l); m != nil {
			open = get(m[1])
			continue
		}
		if m := polErRel.FindStringSubmatch(l); m != nil {
			get(m[1])
			get(m[5])
			es := &polMerEdgeSpec{
				label:  strings.Trim(strings.TrimSpace(m[6]), `"`),
				dotted: m[3] == "..",
				info:   &polMerEdgeInfo{startMark: polErCard(m[2]), endMark: polErCard(m[4])},
			}
			b.edge(strings.Trim(m[1], `"`), strings.Trim(m[5], `"`), es)
			continue
		}
		if m := polErSingle.FindStringSubmatch(l); m != nil {
			get(m[1])
		}
	}
	for id, e := range ents {
		ns := b.node(id)
		ns.label, ns.shape = id, "rect"
		ns.box = &polMerBox{kind: "entity", name: polShape(id, 13, 700, "", false), attrs: e.rows}
	}
	return b.layout("LR", col)
}
