package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/internal/raster"
	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/internal/text"
)

// RenderSVG draws a frame of view in a window of width×height DIPs, as
// Render does, and returns it as an SVG document in DIPs: rectangles,
// borders, clips and paths as SVG shapes, text as SVG text, and what has
// no vector form (images, icons, glyphs it did not lay out itself) as
// embedded PNGs at scale device pixels per DIP. Box shadows are blurred
// SVG shapes; effects and blurred images, which SVG has no form for, are
// the frame's pixels where they paint, as PNGs. Rich text keeps each
// span's color, family, size, weight and slant, and its underlines and
// strikes.
func RenderSVG(view func(c *Context), width, height int, scale float32) []byte {
	if scale <= 0 {
		scale = 1
	}
	h := &headless{w: float32(width), h: float32(height), scale: scale}
	t := &Tester{rt: newRuntime(func(c *context) { view(makeContext(c)) }, h), h: h, now: time.Now()}
	t.rt.clock = t.Now
	h.clock = t.Now
	t.rt.collect = true
	t.settle()
	v := &vectorRec{}
	t.rt.vector = v
	t.rt.inkStale = true // a whole frame painted anew, no part repainted
	t.Frame()
	t.rt.vector = nil
	s := h.last
	if s == nil {
		return nil
	}
	return v.svg(s, width, height, scale)
}

// fa3RasterUpTo renders the ops of s up to and including the i-th, the
// clips open there closed, as the frame was when that op had painted.
func fa3RasterUpTo(s *scene.Scene, i int) *raster.Image {
	sc := *s
	sc.Ops = append([]scene.Op(nil), s.Ops[:i+1]...)
	open := 0
	for _, op := range sc.Ops {
		switch op.Kind {
		case scene.OpPushClip:
			open++
		case scene.OpPopClip:
			open--
		}
	}
	for ; open > 0; open-- {
		sc.Ops = append(sc.Ops, scene.Op{Kind: scene.OpPopClip})
	}
	var r raster.Renderer
	r.Render(&sc)
	return &r.Image
}

// vectorRec holds what a frame painted that SVG says better than the
// scene: text and paths, each with the ops it added.
type vectorRec struct {
	items []vectorItem
}

type vectorItem struct {
	from, to int // the ops it added
	// text
	lines  []vectorLine
	family string
	weight int
	italic bool
	// path
	polys  [][][2]float32
	closed []bool
	width  float32
	cap    LineCap
	join   LineJoin
	dash   []float32
	color  Color
	isPath bool
}

type vectorLine struct {
	x, y, size float32
	text       string
	// A rich text's span: its color, already times the opacity, and its
	// font where the span sets it (fa3).
	color    Color
	family   string
	weight   int
	italic   bool
	hasColor bool
}

// text notes the text l painted from (x, y) in DIPs; the returned func
// notes the ops it added.
func (v *vectorRec) text(p *Painter, l *text.Layout, x, y float32, ts textStyle, color Color, sp *spanPaint) func() {
	it := vectorItem{from: len(p.s.Ops), family: ts.family, weight: ts.weight, italic: ts.italic}
	s := p.scale
	for li := range l.Lines {
		line := &l.Lines[li]
		if line.End <= line.Start || line.End > len(l.Runes) || len(line.Glyphs) == 0 {
			continue
		}
		if sp == nil {
			g := line.Glyphs[0]
			it.lines = append(it.lines, vectorLine{x: (x + g.X) * s, y: (y + line.Baseline) * s, size: g.Size * s,
				text: string(l.Runes[line.Start:line.End])})
			continue
		}
		it.lines = append(it.lines, fa3SpanRuns(l, line, sp, x, y, s, color, p.opacity)...)
	}
	return func() {
		it.to = len(p.s.Ops)
		v.items = append(v.items, it)
	}
}

// fa3SpanRuns splits a rich text's line into runs of one span, each
// with the span's color and font, at its first glyph.
func fa3SpanRuns(l *text.Layout, line *text.Line, sp *spanPaint, x, y, s float32, color Color, opacity float32) []vectorLine {
	var out []vectorLine
	gs := line.Glyphs
	for i := 0; i < len(gs); {
		if gs[i].Object {
			i++
			continue
		}
		k := sp.at(gs[i].Cluster)
		lo, hi, ellipsis := len(l.Runes), 0, false
		j := i
		for ; j < len(gs) && !gs[j].Object && sp.at(gs[j].Cluster) == k; j++ {
			g := gs[j]
			if g.Runes == 0 {
				ellipsis = true
				continue
			}
			lo, hi = min(lo, g.Cluster), max(hi, g.Cluster+g.Runes)
		}
		g := gs[i]
		vl := vectorLine{x: (x + g.X) * s, y: (y + g.Y) * s, size: g.Size * s, hasColor: true,
			color: sp.color(k, color).Alpha(opacity)}
		if lo < hi && hi <= len(l.Runes) {
			vl.text = string(l.Runes[lo:hi])
		}
		if ellipsis {
			vl.text += "…"
		}
		if k >= 0 {
			st := &sp.spans[k]
			vl.family, vl.weight, vl.italic = st.Font, st.Weight, st.Italic
		}
		if vl.text != "" {
			out = append(out, vl)
		}
		i = j
	}
	return out
}

// path notes the flattened path f (device pixels), filled when width is
// 0, else stroked width pixels wide.
func (v *vectorRec) path(p *Painter, f *flatPath, width float32, c Color) func() {
	it := vectorItem{from: len(p.s.Ops), width: width, cap: f.cap, join: f.join, color: c.Alpha(p.opacity), isPath: true}
	it.dash = append(it.dash, f.dash...)
	for i := 0; i < f.polys(); i++ {
		it.polys = append(it.polys, append([][2]float32(nil), f.poly(i)...))
		it.closed = append(it.closed, i < len(f.closed) && f.closed[i])
	}
	return func() {
		it.to = len(p.s.Ops)
		v.items = append(v.items, it)
	}
}

type svgWriter struct {
	b     bytes.Buffer
	s     *scene.Scene
	clips int
	grads int
}

func svgNum(f float32) string { return strconv.FormatFloat(float64(f), 'f', -1, 32) }

func svgEsc(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		default:
			if r < 0x20 && r != '\t' {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// paint is a fill or stroke color attribute pair.
func svgPaint(attr string, c scene.Color, opacity float32) string {
	if opacity == 0 {
		opacity = 1
	}
	a := float32(c.A) / 255 * opacity
	out := attr + `="rgb(` + strconv.Itoa(int(c.R)) + `,` + strconv.Itoa(int(c.G)) + `,` + strconv.Itoa(int(c.B)) + `)"`
	if a < 1 {
		out += ` ` + attr + `-opacity="` + svgNum(a) + `"`
	}
	return out
}

func svgTransform(t scene.Affine) string {
	if !t.Set || t == scene.Matrix(1, 0, 0, 1, 0, 0) {
		return ""
	}
	return ` transform="matrix(` + svgNum(t.A) + ` ` + svgNum(t.B) + ` ` + svgNum(t.C) + ` ` + svgNum(t.D) + ` ` + svgNum(t.X) + ` ` + svgNum(t.Y) + `)"`
}

func svgAbs(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

// rrect is the path of r with radii (top-left, top-right, bottom-right,
// bottom-left).
func svgRRect(r scene.Rect, radii [4]float32) string {
	tl, tr, br, bl := svgAbs(radii[0]), svgAbs(radii[1]), svgAbs(radii[2]), svgAbs(radii[3])
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	n := svgNum
	if tl == 0 && tr == 0 && br == 0 && bl == 0 {
		return "M" + n(x0) + " " + n(y0) + "H" + n(x1) + "V" + n(y1) + "H" + n(x0) + "Z"
	}
	return "M" + n(x0+tl) + " " + n(y0) + "H" + n(x1-tr) + "A" + n(tr) + " " + n(tr) + " 0 0 1 " + n(x1) + " " + n(y0+tr) +
		"V" + n(y1-br) + "A" + n(br) + " " + n(br) + " 0 0 1 " + n(x1-br) + " " + n(y1) +
		"H" + n(x0+bl) + "A" + n(bl) + " " + n(bl) + " 0 0 1 " + n(x0) + " " + n(y1-bl) +
		"V" + n(y0+tl) + "A" + n(tl) + " " + n(tl) + " 0 0 1 " + n(x0+tl) + " " + n(y0) + "Z"
}

func (v *vectorRec) svg(s *scene.Scene, width, height int, scale float32) []byte {
	w := &svgWriter{s: s}
	fmt.Fprintf(&w.b, `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="%d" height="%d" viewBox="0 0 %d %d">`, width, height, width, height)
	w.b.WriteString(`<g transform="scale(` + svgNum(1/scale) + `)">`)
	at := map[int]*vectorItem{}
	for i := range v.items {
		it := &v.items[i]
		if it.to > it.from {
			at[it.from] = it
		}
	}
	open := 0
	textEnd := 0 // the end of the text the SVG text draws, whose other ops still draw
	for i := 0; i < len(s.Ops); i++ {
		if it := at[i]; it != nil {
			w.item(it, &s.Ops[i])
			if it.isPath {
				i = it.to - 1
				continue
			}
			textEnd = it.to
		}
		op := &s.Ops[i]
		if i < textEnd && op.Kind == scene.OpGlyphs {
			continue
		}
		switch op.Kind {
		case scene.OpFill:
			w.fill(op)
		case scene.OpShadow:
			w.fa3Shadow(op)
		case scene.OpEffect:
			w.fa3Pixels(i, op)
		case scene.OpImage:
			if op.Blur > 0 {
				w.fa3Pixels(i, op)
				break
			}
			w.image(op)
		case scene.OpGlyphs:
			w.glyphs(op)
		case scene.OpPushClip:
			w.clips++
			id := "c" + strconv.Itoa(w.clips)
			w.b.WriteString(`<clipPath id="` + id + `"><path d="` + svgRRect(op.Rect, op.Radii) + `"` + svgTransform(op.Transform) + `/></clipPath><g clip-path="url(#` + id + `)">`)
			open++
		case scene.OpPopClip:
			if open > 0 {
				w.b.WriteString(`</g>`)
				open--
			}
		}
	}
	for ; open > 0; open-- {
		w.b.WriteString(`</g>`)
	}
	w.b.WriteString(`</g></svg>`)
	return w.b.Bytes()
}

func (w *svgWriter) fill(op *scene.Op) {
	if op.Rect.Empty() {
		return
	}
	tr := svgTransform(op.Transform)
	fill := ""
	switch {
	case op.Paint == scene.PaintSolid || op.BorderPaint:
		if op.Color.A > 0 {
			fill = svgPaint("fill", op.Color, op.Opacity)
		}
	case op.Paint == scene.PaintLinear || op.Paint == scene.PaintOklab || op.Paint == scene.PaintLinearStops || op.Paint == scene.PaintLinearStopsOklab:
		w.grads++
		id := "g" + strconv.Itoa(w.grads)
		g := op.Gradient
		w.b.WriteString(`<linearGradient id="` + id + `" gradientUnits="userSpaceOnUse" x1="` + svgNum(g[0]) + `" y1="` + svgNum(g[1]) + `" x2="` + svgNum(g[2]) + `" y2="` + svgNum(g[3]) + `">`)
		stop := func(c scene.Color, at float32) {
			w.b.WriteString(`<stop offset="` + svgNum(at) + `" ` + strings.Replace(svgPaint("stop-color", c, op.Opacity), "stop-color-opacity", "stop-opacity", 1) + `/>`)
		}
		if op.Paint.HasStops() && op.Stops[1] > op.Stops[0] && int(op.Stops[1]) <= len(w.s.Stops) {
			for _, st := range w.s.Stops[op.Stops[0]:op.Stops[1]] {
				stop(st.Color, st.At)
			}
		} else {
			stop(op.Color, 0)
			stop(op.Color2, 1)
		}
		w.b.WriteString(`</linearGradient>`)
		fill = `fill="url(#` + id + `)"`
	default: // conic, radial, stripes: their first color
		c := op.Color
		if op.Paint.HasStops() && op.Stops[1] > op.Stops[0] && int(op.Stops[0]) < len(w.s.Stops) {
			c = w.s.Stops[op.Stops[0]].Color
		}
		fill = svgPaint("fill", c, op.Opacity)
	}
	if fill != "" {
		w.b.WriteString(`<path d="` + svgRRect(op.Rect, op.Radii) + `" ` + fill + tr + `/>`)
	}
	b := op.Border
	if !scene.HasBorder(b) || op.BorderColor.A == 0 {
		return
	}
	stroke := svgPaint("stroke", op.BorderColor, op.Opacity)
	if b[0] == b[1] && b[1] == b[2] && b[2] == b[3] {
		hw := b[0] / 2
		r := scene.Rect{X: op.Rect.X + hw, Y: op.Rect.Y + hw, W: op.Rect.W - b[0], H: op.Rect.H - b[0]}
		var radii [4]float32
		for i, q := range op.Radii {
			radii[i] = max(svgAbs(q)-hw, 0)
		}
		dash := ""
		if op.Dashed {
			d := b[0] * 3
			if op.Dotted {
				d = b[0]
			}
			dash = ` stroke-dasharray="` + svgNum(d) + ` ` + svgNum(d) + `"`
		}
		w.b.WriteString(`<path d="` + svgRRect(r, radii) + `" fill="none" ` + stroke + ` stroke-width="` + svgNum(b[0]) + `"` + dash + tr + `/>`)
		return
	}
	r := op.Rect
	side := func(x, y, sw, sh float32) {
		if sw > 0 && sh > 0 {
			w.b.WriteString(`<rect x="` + svgNum(x) + `" y="` + svgNum(y) + `" width="` + svgNum(sw) + `" height="` + svgNum(sh) + `" ` + strings.Replace(stroke, "stroke", "fill", 2) + tr + `/>`)
		}
	}
	side(r.X, r.Y, r.W, b[0])
	side(r.X+r.W-b[1], r.Y, b[1], r.H)
	side(r.X, r.Y+r.H-b[2], r.W, b[2])
	side(r.X, r.Y, b[3], r.H)
}

func svgPNG(img image.Image) string {
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (w *svgWriter) imageAt(r scene.Rect, href string, tr string, opacity float32) {
	if href == "" || r.Empty() {
		return
	}
	op := ""
	if opacity > 0 && opacity < 1 {
		op = ` opacity="` + svgNum(opacity) + `"`
	}
	w.b.WriteString(`<image x="` + svgNum(r.X) + `" y="` + svgNum(r.Y) + `" width="` + svgNum(r.W) + `" height="` + svgNum(r.H) + `" preserveAspectRatio="none" href="` + href + `"` + op + tr + `/>`)
}

func (w *svgWriter) image(op *scene.Op) {
	im := op.Image
	if im == nil || im.W <= 0 || im.H <= 0 || len(im.Pix) < im.W*im.H*4 {
		return
	}
	src := op.Src
	x0, y0, x1, y1 := int(src.X), int(src.Y), int(src.X+src.W), int(src.Y+src.H)
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	if src.W == 0 && src.H == 0 {
		x0, y0, x1, y1 = 0, 0, im.W, im.H
	}
	rgba := &image.RGBA{Pix: im.Pix, Stride: im.W * 4, Rect: image.Rect(0, 0, im.W, im.H)}
	w.imageAt(op.Rect, svgPNG(rgba.SubImage(image.Rect(x0, y0, x1, y1))), svgTransform(op.Transform), op.Opacity)
}

// glyphs embeds the glyphs no text noted (icons, mostly) as PNGs cut from
// the atlases.
func (w *svgWriter) glyphs(op *scene.Op) {
	if op.Start < 0 || int(op.End) > len(w.s.Glyphs) {
		return
	}
	tr := svgTransform(op.Transform)
	for _, g := range w.s.Glyphs[op.Start:op.End] {
		at := w.s.MaskAtlas
		if g.Colored || g.Subpixel {
			at = w.s.ColorAtlas
		}
		if at == nil || g.UW == 0 || g.VH == 0 || int(g.U)+int(g.UW) > at.W || int(g.V)+int(g.VH) > at.H {
			continue
		}
		img := image.NewNRGBA(image.Rect(0, 0, int(g.UW), int(g.VH)))
		for y := 0; y < int(g.VH); y++ {
			for x := 0; x < int(g.UW); x++ {
				o := ((int(g.V)+y)*at.W + int(g.U) + x) * at.BPP
				var c color.NRGBA
				switch {
				case at.BPP == 1:
					c = color.NRGBA{g.Color.R, g.Color.G, g.Color.B, uint8(uint16(at.Pix[o]) * uint16(g.Color.A) / 255)}
				case g.Subpixel:
					c = color.NRGBA{g.Color.R, g.Color.G, g.Color.B, uint8(uint16(at.Pix[o+1]) * uint16(g.Color.A) / 255)}
				default:
					a := at.Pix[o+3]
					if a == 0 {
						continue
					}
					c = color.NRGBA{uint8(uint16(at.Pix[o]) * 255 / uint16(a)), uint8(uint16(at.Pix[o+1]) * 255 / uint16(a)), uint8(uint16(at.Pix[o+2]) * 255 / uint16(a)), uint8(uint16(a) * uint16(g.Color.A) / 255)}
				}
				img.SetNRGBA(x, y, c)
			}
		}
		gt := tr
		if g.Transform.Set {
			gt = svgTransform(op.Transform.Mul(g.Transform))
		}
		w.imageAt(scene.Rect{X: g.X, Y: g.Y, W: g.W, H: g.H}, svgPNG(img), gt, op.Opacity)
	}
}

func (w *svgWriter) item(it *vectorItem, first *scene.Op) {
	tr := svgTransform(first.Transform)
	if it.isPath {
		var d strings.Builder
		for i, poly := range it.polys {
			for j, pt := range poly {
				if j == 0 {
					d.WriteString("M")
				} else {
					d.WriteString("L")
				}
				d.WriteString(svgNum(pt[0]) + " " + svgNum(pt[1]))
			}
			if it.closed[i] {
				d.WriteString("Z")
			}
		}
		c := it.color.scene()
		if it.width <= 0 {
			w.b.WriteString(`<path d="` + d.String() + `" ` + svgPaint("fill", c, first.Opacity) + tr + `/>`)
			return
		}
		caps := map[LineCap]string{RoundCap: "round", ButtCap: "butt", SquareCap: "square"}
		joins := map[LineJoin]string{RoundJoin: "round", MiterJoin: "miter", BevelJoin: "bevel"}
		dash := ""
		if len(it.dash) > 0 {
			var parts []string
			for _, x := range it.dash {
				parts = append(parts, svgNum(x))
			}
			dash = ` stroke-dasharray="` + strings.Join(parts, " ") + `"`
		}
		w.b.WriteString(`<path d="` + d.String() + `" fill="none" ` + svgPaint("stroke", c, first.Opacity) + ` stroke-width="` + svgNum(it.width) +
			`" stroke-linecap="` + caps[it.cap] + `" stroke-linejoin="` + joins[it.join] + `"` + dash + tr + `/>`)
		return
	}
	// The text's color is that of its glyphs.
	var c scene.Color
	opacity := float32(0)
	for i := it.from; i < it.to; i++ {
		op := &w.s.Ops[i]
		if op.Kind == scene.OpGlyphs && op.End > op.Start && int(op.Start) < len(w.s.Glyphs) {
			c, opacity = w.s.Glyphs[op.Start].Color, op.Opacity
			break
		}
	}
	if c.A == 0 && !fa3Rich(it) {
		return
	}
	family := it.family
	if family == "" {
		family = "system-ui, -apple-system, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif"
	}
	style := ` font-family="` + svgEsc(family) + `"`
	if it.weight > 0 && it.weight != 400 {
		style += ` font-weight="` + strconv.Itoa(it.weight) + `"`
	}
	if it.italic {
		style += ` font-style="italic"`
	}
	for _, l := range it.lines {
		if l.hasColor {
			w.fa3Run(it, l, tr)
			continue
		}
		w.b.WriteString(`<text x="` + svgNum(l.x) + `" y="` + svgNum(l.y) + `" font-size="` + svgNum(l.size) + `"` + style + ` ` + svgPaint("fill", c, opacity) + ` xml:space="preserve"` + tr + `>` + svgEsc(l.text) + `</text>`)
	}
}
