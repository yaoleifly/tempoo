package app

// xychart-beta, as beautiful-mermaid's xychart (layout.ts, renderer.ts):
// a 600×340 plot, a dot grid on the ticks, rounded bars with a tinted
// fill, natural-spline lines with a soft shadow and dots when sparse,
// labels without axis lines, a legend when there is more than one series,
// and the horizontal variant.

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

type polXYSeries struct {
	bar  bool
	data []float64
}

type polXYChart struct {
	title              string
	horizontal         bool
	xTitle, yTitle     string
	cats               []string
	xMin, xMax         float64
	hasXRange          bool
	yMin, yMax         float64
	hasYRange          bool
	series             []polXYSeries
	cTitle, cXT, cYT   merText
	labels             []merText
	ticks              []float64
	tickT              []merText
	legend             []merText
	totalW, totalH     float32
	left, top          float32
	plotW, plotH       float32
	colors             []ui.Color
	titleBox, legendCY float32
}

var (
	polXYTitle  = lazyre.New(`^title\s+"([^"]+)"`)
	polXYXCat   = lazyre.New(`^x-axis\s+(?:"([^"]*)"\s*)?\[([^\]]+)\]`)
	polXYXRange = lazyre.New(`^x-axis\s+(?:"([^"]*)"\s+)?(-?\d+(?:\.\d+)?)\s*-->\s*(-?\d+(?:\.\d+)?)`)
	polXYYRange = lazyre.New(`^y-axis\s+(?:"([^"]*)"\s+)?(-?\d+(?:\.\d+)?)\s*-->\s*(-?\d+(?:\.\d+)?)`)
	polXYYTitle = lazyre.New(`^y-axis\s+"([^"]+)"\s*$`)
	polXYBar    = lazyre.New(`^bar\s+\[([^\]]+)\]`)
	polXYLine   = lazyre.New(`^line\s+\[([^\]]+)\]`)
	polXYHead   = lazyre.New(`(?i)^xychart(-beta)?\b`)
	polXYHoriz  = lazyre.New(`(?i)\bhorizontal\b`)
)

const (
	polXYPad       = 22
	polXYTitleH    = 42
	polXYXLabelH   = 38
	polXYYLabelW   = 58
	polXYYLabelGap = 18
	polXYTitlePad  = 30
	polXYLegendH   = 28
)

func polXYNums(s string) []float64 {
	var out []float64
	for _, f := range strings.Split(s, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
		if err != nil {
			v = math.NaN()
		}
		out = append(out, v)
	}
	return out
}

// polXYTicks is niceTickValues.
func polXYTicks(lo, hi float64) []float64 {
	r := hi - lo
	if r <= 0 {
		return []float64{lo}
	}
	raw := r / 6
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	res := raw / mag
	step := 10 * mag
	switch {
	case res <= 1.5:
		step = mag
	case res <= 3:
		step = 2 * mag
	case res <= 7:
		step = 5 * mag
	}
	var out []float64
	for v := math.Ceil(lo/step) * step; v <= hi+step*0.001; v += step {
		out = append(out, math.Round(v*1e10)/1e10)
	}
	return out
}

// polXYFmt is formatTickValue.
func polXYFmt(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	if math.Abs(v) < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

// polXYSeriesColor is getSeriesColor.
func polXYSeriesColor(i int, accent, bg ui.Color) ui.Color {
	if i == 0 {
		return accent
	}
	h, s, _ := polRGBToHSL(accent)
	s = math.Max(55, math.Min(85, s))
	tier := float64((i + 1) / 2)
	odd := i%2 == 1
	_, _, bl := polRGBToHSL(bg)
	dark := odd
	if bl < 50 {
		dark = !odd
	}
	l := math.Min(78, 55+tier*11)
	shift := 12 * tier
	if dark {
		l = math.Max(25, 48-tier*13)
		shift = -8 * tier
	}
	h = math.Mod(math.Mod(h+shift, 360)+360, 360)
	return polHSLToRGB(h, s, l)
}

func polRGBToHSL(c ui.Color) (float64, float64, float64) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l := (mx + mn) / 2
	if mx == mn {
		return 0, 0, l * 100
	}
	d := mx - mn
	s := d / (mx + mn)
	if l > 0.5 {
		s = d / (2 - mx - mn)
	}
	var h float64
	switch mx {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h / 6 * 360, s * 100, l * 100
}

func polHSLToRGB(h, s, l float64) ui.Color {
	s, l = s/100, l/100
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	to := func(v float64) uint8 { return uint8(math.Round((v + m) * 255)) }
	return ui.RGB(to(r), to(g), to(b))
}

// polMerXY parses and lays out an xychart.
func polMerXY(lines []string, col merColors) (*merDiagram, bool) {
	ch := &polXYChart{}
	for _, l := range lines {
		if polXYHead.MatchString(l) {
			ch.horizontal = polXYHoriz.MatchString(l)
			continue
		}
		if m := polXYTitle.FindStringSubmatch(l); m != nil {
			ch.title = m[1]
		} else if m := polXYXCat.FindStringSubmatch(l); m != nil {
			if m[1] != "" {
				ch.xTitle = m[1]
			}
			ch.cats = nil
			for _, s := range strings.Split(m[2], ",") {
				ch.cats = append(ch.cats, strings.Trim(strings.TrimSpace(s), `"`))
			}
		} else if m := polXYXRange.FindStringSubmatch(l); m != nil {
			if m[1] != "" {
				ch.xTitle = m[1]
			}
			ch.xMin, _ = strconv.ParseFloat(m[2], 64)
			ch.xMax, _ = strconv.ParseFloat(m[3], 64)
			ch.hasXRange = true
		} else if m := polXYYRange.FindStringSubmatch(l); m != nil {
			if m[1] != "" {
				ch.yTitle = m[1]
			}
			ch.yMin, _ = strconv.ParseFloat(m[2], 64)
			ch.yMax, _ = strconv.ParseFloat(m[3], 64)
			ch.hasYRange = true
		} else if m := polXYYTitle.FindStringSubmatch(l); m != nil {
			ch.yTitle = m[1]
		} else if m := polXYBar.FindStringSubmatch(l); m != nil {
			ch.series = append(ch.series, polXYSeries{bar: true, data: polXYNums(m[1])})
		} else if m := polXYLine.FindStringSubmatch(l); m != nil {
			ch.series = append(ch.series, polXYSeries{data: polXYNums(m[1])})
		}
	}
	if len(ch.series) == 0 {
		return nil, false
	}
	if !ch.hasYRange {
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, s := range ch.series {
			for _, v := range s.data {
				if !math.IsNaN(v) {
					lo, hi = math.Min(lo, v), math.Max(hi, v)
				}
			}
		}
		if math.IsInf(lo, 0) {
			lo, hi = 0, 100
		}
		span := hi - lo
		if span == 0 {
			span = 1
		}
		lo, hi = lo-span*0.1, hi+span*0.1
		if lo > 0 && lo < span*0.5 {
			lo = 0
		}
		ch.yMin, ch.yMax = lo, hi
	}
	// Categories.
	count := len(ch.cats)
	if count == 0 {
		count = 1
		for _, s := range ch.series {
			if len(s.data) > 0 {
				count = len(s.data)
				break
			}
		}
	}
	cats := ch.cats
	if len(cats) == 0 {
		cats = make([]string, count)
		for i := range cats {
			if ch.hasXRange {
				step := 0.0
				if count > 1 {
					step = (ch.xMax - ch.xMin) / float64(count-1)
				}
				cats[i] = polXYFmt(ch.xMin + step*float64(i))
			} else {
				cats[i] = strconv.Itoa(i + 1)
			}
		}
	}
	label := func(s string) merText { return polShape(s, 14, 400, "", false) }
	for _, s := range cats {
		ch.labels = append(ch.labels, label(s))
	}
	ch.ticks = polXYTicks(ch.yMin, ch.yMax)
	for _, v := range ch.ticks {
		ch.tickT = append(ch.tickT, label(polXYFmt(v)))
	}
	if ch.title != "" {
		ch.cTitle = polShape(ch.title, 18, 600, "", false)
	}
	if ch.xTitle != "" {
		ch.cXT = polShape(ch.xTitle, 15, 500, "", false)
	}
	if ch.yTitle != "" {
		ch.cYT = polShape(ch.yTitle, 15, 500, "", false)
	}
	bars, linesN := 0, 0
	for i, s := range ch.series {
		ch.colors = append(ch.colors, polXYSeriesColor(i, col.accent, col.bg))
		if len(ch.series) > 1 {
			name := "Line " + strconv.Itoa(linesN+1)
			if s.bar {
				name = "Bar " + strconv.Itoa(bars+1)
			}
			ch.legend = append(ch.legend, polShape(name, 14, 400, "", false))
		}
		if s.bar {
			bars++
		} else {
			linesN++
		}
	}
	// Frame.
	ch.plotW, ch.plotH = 600, 340
	ch.top = polXYPad
	if ch.title != "" {
		ch.top += polXYTitleH
	}
	ch.legendCY = ch.top + polXYLegendH/2
	if len(ch.legend) > 0 {
		ch.top += polXYLegendH
	}
	bottom := float32(polXYPad + polXYXLabelH)
	labelW := float32(polXYYLabelW)
	var sideTitle, botTitle bool
	if ch.horizontal {
		labelW = 40
		for _, t := range ch.labels {
			labelW = max(labelW, t.w)
		}
		sideTitle, botTitle = ch.xTitle != "", ch.yTitle != ""
	} else {
		for _, t := range ch.tickT {
			labelW = max(labelW, t.w)
		}
		sideTitle, botTitle = ch.yTitle != "", ch.xTitle != ""
	}
	if botTitle {
		bottom += polXYTitlePad
	}
	ch.left = polXYPad + labelW + polXYYLabelGap
	if sideTitle {
		ch.left += polXYTitlePad
	}
	ch.totalW = ch.left + ch.plotW + polXYPad
	ch.totalH = ch.top + ch.plotH + bottom
	d := &merDiagram{w: ch.totalW * merScale, h: ch.totalH * merScale}
	d.draw = func(p *ui.Painter, x0, y0 float32) {
		p.Transform(ui.Scaling(merScale, merScale), x0, y0, func() { ch.draw(p, x0, y0, col) })
	}
	return d, true
}

func (ch *polXYChart) draw(p *ui.Painter, x0, y0 float32, col merColors) {
	sec := col.fg.Mix(col.bg, 0.4)
	inner := col.bg.Mix(col.fg, 0.12).Alpha(0.65)
	left, top, pw, ph := x0+ch.left, y0+ch.top, ch.plotW, ch.plotH
	n := len(ch.labels)
	band := pw / float32(n)
	if ch.horizontal {
		band = ph / float32(n)
	}
	span := ch.yMax - ch.yMin
	if span == 0 {
		span = 1
	}
	val := func(v float64) float32 { // value → px along the value axis
		t := float32((v - ch.yMin) / span)
		if ch.horizontal {
			return left + t*pw
		}
		return top + ph - t*ph
	}
	cat := func(i int) float32 {
		if ch.horizontal {
			return top + (float32(i)+0.5)*band
		}
		return left + (float32(i)+0.5)*band
	}
	// Dot grid, aligned to the ticks.
	var xs, ys []float32
	for i := range ch.labels {
		if ch.horizontal {
			ys = append(ys, cat(i))
		} else {
			xs = append(xs, cat(i))
		}
	}
	for _, v := range ch.ticks {
		if ch.horizontal {
			xs = append(xs, val(v))
		} else {
			ys = append(ys, val(v))
		}
	}
	gap := func(vs []float32, size float32) (float32, float32) {
		base := size / 6
		if len(vs) > 1 {
			base = float32(math.Abs(float64(vs[1] - vs[0])))
		}
		g := base / float32(max(1, math.Round(float64(base/20))))
		return g, base
	}
	xGap, _ := gap(xs, pw)
	yGap, _ := gap(ys, ph)
	xa, ya := left, top
	if len(xs) > 0 {
		xa = xs[0]
	}
	if len(ys) > 0 {
		ya = ys[0]
	}
	if xGap > 0 && yGap > 0 {
		xStart := xa - float32(math.Ceil(float64((xa-left)/xGap)))*xGap
		yStart := ya - float32(math.Ceil(float64((ya-top)/yGap)))*yGap
		for y := yStart; y <= top+ph+0.5; y += yGap {
			for x := xStart; x <= left+pw+0.5; x += xGap {
				p.Fill(ui.Rect{X: x - 1.5, Y: y - 1.5, W: 3, H: 3}, inner, 1.5)
			}
		}
	}
	// Bars.
	nb := 0
	for _, s := range ch.series {
		if s.bar {
			nb++
		}
	}
	if nb > 0 {
		usable := band * 0.8
		bw := min(usable/float32(nb), 40)
		group := bw * float32(nb)
		bi := 0
		for si, s := range ch.series {
			if !s.bar {
				continue
			}
			c := ch.colors[si]
			fill := col.bg.Mix(c, 0.25)
			for i, v := range s.data {
				if i >= n || math.IsNaN(v) {
					continue
				}
				off := cat(i) - group/2 + float32(bi)*bw
				vp := val(math.Max(v, ch.yMin))
				base := val(math.Max(0, ch.yMin))
				var r ui.Rect
				if ch.horizontal {
					r = ui.Rect{X: min(base, vp), Y: off, W: float32(math.Abs(float64(vp - base))), H: bw}
				} else {
					r = ui.Rect{X: off, Y: min(base, vp), W: bw, H: float32(math.Abs(float64(base - vp)))}
				}
				rr := min(8, r.W/2, r.H/2)
				p.Fill(r, fill, rr)
				p.Stroke(r, c, rr, 1.5)
			}
			bi++
		}
	}
	// Lines.
	maxPts := 0
	for si, s := range ch.series {
		if s.bar {
			continue
		}
		var pts []ui.Point
		for i, v := range s.data {
			if i >= n || math.IsNaN(v) {
				continue
			}
			if ch.horizontal {
				pts = append(pts, ui.Point{X: val(v), Y: cat(i)})
			} else {
				pts = append(pts, ui.Point{X: cat(i), Y: val(v)})
			}
		}
		maxPts = max(maxPts, len(pts))
		if len(pts) == 0 {
			continue
		}
		c := ch.colors[si]
		shadow := polXYSpline(pts, 2)
		shadow.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(shadow, 5, c.Alpha(0.12))
		main := polXYSpline(pts, 0)
		main.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(main, 2.5, c)
	}
	if maxPts > 0 && maxPts <= 12 {
		for si, s := range ch.series {
			if s.bar {
				continue
			}
			for i, v := range s.data {
				if i >= n || math.IsNaN(v) {
					continue
				}
				x, y := cat(i), val(v)
				if ch.horizontal {
					x, y = val(v), cat(i)
				}
				p.Fill(ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}, col.bg, 6)
				p.Fill(ui.Rect{X: x - 5, Y: y - 5, W: 10, H: 10}, ch.colors[si], 5)
			}
		}
	}
	// Labels: categories and values, no axis lines.
	for i, t := range ch.labels {
		if ch.horizontal {
			polTextAt(p, t, left-polXYYLabelGap-t.w, cat(i), col.muted)
		} else {
			t.draw(p, cat(i), top+ph+18, col.muted)
		}
	}
	for i, t := range ch.tickT {
		v := ch.ticks[i]
		if ch.horizontal {
			t.draw(p, val(v), top+ph+18, col.muted)
		} else {
			polTextAt(p, t, left-polXYYLabelGap-t.w, val(v), col.muted)
		}
	}
	// Axis titles: the bottom one centred under the plot, the side one
	// rotated -90°.
	bot, side := ch.cXT, ch.cYT
	if ch.horizontal {
		bot, side = ch.cYT, ch.cXT
	}
	if bot.w > 0 {
		bot.draw(p, left+pw/2, y0+ch.totalH-polXYPad, sec)
	}
	if side.w > 0 {
		cx, cy := x0+polXYPad+4, top+ph/2
		p.Transform(ui.Rotation(-90), cx, cy, func() { side.draw(p, cx, cy, sec) })
	}
	if ch.cTitle.w > 0 {
		ch.cTitle.draw(p, x0+ch.totalW/2, y0+polXYPad+18, col.fg)
	}
	if len(ch.legend) > 0 {
		total := float32(0)
		for i, t := range ch.legend {
			if i > 0 {
				total += 16
			}
			total += 14 + 6 + t.w
		}
		x := x0 + ch.totalW/2 - total/2
		cy := y0 + ch.legendCY
		for i, t := range ch.legend {
			c := ch.colors[i]
			r := ui.Rect{X: x, Y: cy - 7, W: 14, H: 14}
			if ch.series[i].bar {
				p.Fill(r, col.bg.Mix(c, 0.25), 3)
				p.Stroke(r, c, 3, 1.5)
			} else {
				p.Line(x, cy, x+14, cy, 2.5, c)
				p.Fill(ui.Rect{X: x + 4, Y: cy - 3, W: 6, H: 6}, c, 3)
			}
			polTextAt(p, t, x+20, cy, col.muted)
			x += 14 + 6 + t.w + 16
		}
	}
}

// polXYSpline is smoothCurvePath: a natural cubic spline through pts
// (in x), as cubic Béziers, shifted down by dy.
func polXYSpline(pts []ui.Point, dy float32) *ui.Path {
	var pa ui.Path
	n := len(pts)
	pa.MoveTo(pts[0].X, pts[0].Y+dy)
	if n == 1 {
		pa.LineTo(pts[0].X, pts[0].Y+dy)
		return &pa
	}
	if n == 2 {
		pa.LineTo(pts[1].X, pts[1].Y+dy)
		return &pa
	}
	h := make([]float64, n-1)
	del := make([]float64, n-1)
	for i := 0; i < n-1; i++ {
		h[i] = float64(pts[i+1].X - pts[i].X)
		if h[i] != 0 {
			del[i] = float64(pts[i+1].Y-pts[i].Y) / h[i]
		}
	}
	// Second derivatives, natural ends (Thomas algorithm).
	m := make([]float64, n)
	cp := make([]float64, n)
	dp := make([]float64, n)
	for i := 1; i < n-1; i++ {
		a, b, c := h[i-1], 2*(h[i-1]+h[i]), h[i]
		d := 6 * (del[i] - del[i-1])
		den := b - a*cp[i-1]
		if den == 0 {
			den = 1
		}
		cp[i] = c / den
		dp[i] = (d - a*dp[i-1]) / den
	}
	for i := n - 2; i >= 1; i-- {
		m[i] = dp[i] - cp[i]*m[i+1]
	}
	for i := 0; i < n-1; i++ {
		hi := h[i]
		d0 := del[i] - hi*(2*m[i]+m[i+1])/6
		d1 := del[i] + hi*(m[i]+2*m[i+1])/6
		x0, y0 := float64(pts[i].X), float64(pts[i].Y)
		x1, y1 := float64(pts[i+1].X), float64(pts[i+1].Y)
		pa.CubeTo(float32(x0+hi/3), float32(y0+d0*hi/3)+dy, float32(x1-hi/3), float32(y1-d1*hi/3)+dy, float32(x1), float32(y1)+dy)
	}
	return &pa
}
