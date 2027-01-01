package ui

// RenderSVG's shadows, effects and rich text spans (vector.go).

import (
	"image"
	"strconv"

	"github.com/egoist/mygo/internal/scene"
)

// fa3Rich tells whether the text it noted is rich: runs of spans, each
// with its own color.
func fa3Rich(it *vectorItem) bool {
	for _, l := range it.lines {
		if l.hasColor {
			return true
		}
	}
	return false
}

// fa3Run writes a run of one span of rich text as SVG text, in the
// span's color and font, falling back to the text's.
func (w *svgWriter) fa3Run(it *vectorItem, l vectorLine, tr string) {
	if l.color.A == 0 || l.text == "" {
		return
	}
	family, weight, italic := it.family, it.weight, it.italic || l.italic
	if l.family != "" {
		family = l.family
	}
	if l.weight > 0 {
		weight = l.weight
	}
	if family == "" {
		family = "system-ui, -apple-system, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif"
	}
	style := ` font-family="` + svgEsc(family) + `"`
	if weight > 0 && weight != 400 {
		style += ` font-weight="` + strconv.Itoa(weight) + `"`
	}
	if italic {
		style += ` font-style="italic"`
	}
	w.b.WriteString(`<text x="` + svgNum(l.x) + `" y="` + svgNum(l.y) + `" font-size="` + svgNum(l.size) + `"` + style + ` ` +
		svgPaint("fill", l.color.scene(), 0) + ` xml:space="preserve"` + tr + `>` + svgEsc(l.text) + `</text>`)
}

func fa3Grow(r scene.Rect, d float32) scene.Rect {
	return scene.Rect{X: r.X - d, Y: r.Y - d, W: r.W + 2*d, H: r.H + 2*d}
}

func fa3Union(a, b scene.Rect) scene.Rect {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	x0, y0 := min(a.X, b.X), min(a.Y, b.Y)
	x1, y1 := max(a.X+a.W, b.X+b.W), max(a.Y+a.H, b.Y+b.H)
	return scene.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// fa3Shadow writes an OpShadow as its shape blurred by an SVG Gaussian
// blur of the same deviation the rasterizer takes (Blur/2): an outer
// shadow clipped to outside the box casting it, an inner one to inside
// that box, less the hole it leaves.
func (w *svgWriter) fa3Shadow(op *scene.Op) {
	if op.Color.A == 0 {
		return
	}
	sigma := op.Blur / 2
	ext := 3*sigma + 1
	tr := svgTransform(op.Transform)
	fill := svgPaint("fill", op.Color, op.Opacity)
	var shape, clip string
	var region scene.Rect
	if op.Inset {
		if op.Cast.Empty() {
			return
		}
		outer := fa3Grow(fa3Union(op.Cast, op.Rect), ext)
		shape = svgRRect(outer, [4]float32{})
		if !op.Rect.Empty() {
			shape += svgRRect(op.Rect, op.Radii)
		}
		clip = svgRRect(op.Cast, op.CastRadii)
		region = fa3Grow(outer, ext)
	} else {
		if op.Rect.Empty() {
			return
		}
		region = fa3Grow(op.Rect, ext)
		shape = svgRRect(op.Rect, op.Radii)
		if !op.Cast.Empty() {
			all := fa3Grow(fa3Union(region, op.Cast), 1)
			clip = svgRRect(all, [4]float32{}) + svgRRect(op.Cast, op.CastRadii)
		}
	}
	w.b.WriteString(`<g` + tr + `>`)
	if clip != "" {
		w.clips++
		id := "c" + strconv.Itoa(w.clips)
		w.b.WriteString(`<clipPath id="` + id + `"><path d="` + clip + `" clip-rule="evenodd"/></clipPath><g clip-path="url(#` + id + `)">`)
	}
	filter := ""
	if sigma >= 0.5 {
		w.grads++
		id := "f" + strconv.Itoa(w.grads)
		w.b.WriteString(`<filter id="` + id + `" filterUnits="userSpaceOnUse" x="` + svgNum(region.X) + `" y="` + svgNum(region.Y) +
			`" width="` + svgNum(region.W) + `" height="` + svgNum(region.H) + `"><feGaussianBlur stdDeviation="` + svgNum(sigma) + `"/></filter>`)
		filter = ` filter="url(#` + id + `)"`
	}
	w.b.WriteString(`<path d="` + shape + `" fill-rule="evenodd" ` + fill + filter + `/>`)
	if clip != "" {
		w.b.WriteString(`</g>`)
	}
	w.b.WriteString(`</g>`)
}

// fa3Pixels writes what SVG has no form for, an effect or a blurred
// image, as the frame's pixels where the i-th op painted, as they were
// when it had, clipped to its rounded rectangle.
func (w *svgWriter) fa3Pixels(i int, op *scene.Op) {
	b := op.Transform.Bounds(op.Rect)
	m := fa3RasterUpTo(w.s, i)
	x0, y0 := max(int(b.X), 0), max(int(b.Y), 0)
	x1, y1 := min(int(b.X+b.W+0.999), m.W), min(int(b.Y+b.H+0.999), m.H)
	if x1 <= x0 || y1 <= y0 {
		return
	}
	full := &image.RGBA{Pix: m.RGBA(), Stride: 4 * m.W, Rect: image.Rect(0, 0, m.W, m.H)}
	href := svgPNG(full.SubImage(image.Rect(x0, y0, x1, y1)))
	if href == "" {
		return
	}
	w.clips++
	id := "c" + strconv.Itoa(w.clips)
	w.b.WriteString(`<clipPath id="` + id + `"><path d="` + svgRRect(op.Rect, op.Radii) + `"` + svgTransform(op.Transform) + `/></clipPath><g clip-path="url(#` + id + `)">`)
	w.imageAt(scene.Rect{X: float32(x0), Y: float32(y0), W: float32(x1 - x0), H: float32(y1 - y0)}, href, "", 0)
	w.b.WriteString(`</g>`)
}

// fa3PaintSpans is e.paintSpans, but while RenderSVG draws it gives the
// spans of a rich text that only sets fonts too, so that its SVG text
// keeps each span's family, size, weight and slant. Their paint is the
// text's own, as without them.
func (p *Painter) fa3PaintSpans(e *node, sp *spanPaint) *spanPaint {
	if s := e.paintSpans(sp); s != nil || p.rt.vector == nil || e.spans == nil {
		return s
	}
	*sp = spanPaint{spans: e.spans, ends: e.spanStyles().ends}
	return sp
}
