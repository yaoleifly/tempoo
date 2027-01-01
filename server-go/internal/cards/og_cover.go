package cards

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	// OGCoverWidth is the standard Open Graph social preview width.
	OGCoverWidth = 1200
	// OGCoverHeight is the standard Open Graph social preview height.
	OGCoverHeight = 630
	// OGCoverAssetName is the synthetic cover asset filename attached to
	// multipart share uploads when a card has no raster image of its own.
	OGCoverAssetName = "og-cover.png"
)

var (
	ogFontsOnce  sync.Once
	ogBoldFont   *sfnt.Font
	ogMediumFont *sfnt.Font
	ogRegFont    *sfnt.Font
	ogCJKFont    *sfnt.Font
)

func loadOGFonts() {
	ogFontsOnce.Do(func() {
		ogBoldFont, _ = opentype.Parse(gobold.TTF)
		ogMediumFont, _ = opentype.Parse(gomedium.TTF)
		ogRegFont, _ = opentype.Parse(goregular.TTF)
		ogCJKFont = loadSystemCJKFont()
	})
}

func loadSystemCJKFont() *sfnt.Font {
	candidates := []string{
		"/System/Library/Fonts/Hiragino Sans GB.ttc",
		"/System/Library/Fonts/PingFang.ttc",
		"/System/Library/Fonts/STHeiti Medium.ttc",
		"/Library/Fonts/Arial Unicode.ttf",
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Windows\Fonts\simhei.ttf`,
	}
	var buf sfnt.Buffer
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil || len(data) == 0 {
			continue
		}
		if col, err := opentype.ParseCollection(data); err == nil && col.NumFonts() > 0 {
			for i := 0; i < col.NumFonts(); i++ {
				f, err := col.Font(i)
				if err != nil {
					continue
				}
				if idx, err := f.GlyphIndex(&buf, '中'); err == nil && idx != 0 {
					return f
				}
			}
			continue
		}
		if f, err := opentype.Parse(data); err == nil {
			if idx, err := f.GlyphIndex(&buf, '中'); err == nil && idx != 0 {
				return f
			}
		}
	}
	return nil
}

type ogTextFace struct {
	primaryFont  *sfnt.Font
	primaryFace  font.Face
	fallbackFont *sfnt.Font
	fallbackFace font.Face
	buf          sfnt.Buffer
	ascent       int
	lineHeight   int
}

func newOGTextFace(primary *sfnt.Font, size float64) *ogTextFace {
	opts := &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull}
	pf, _ := opentype.NewFace(primary, opts)
	var ff font.Face
	if ogCJKFont != nil {
		ff, _ = opentype.NewFace(ogCJKFont, opts)
	}
	ascent := int(math.Ceil(size * 0.85))
	lineH := int(math.Ceil(size * 1.32))
	if pf != nil {
		m := pf.Metrics()
		ascent = m.Ascent.Ceil()
		if h := m.Height.Ceil(); h > lineH {
			lineH = h
		}
	}
	return &ogTextFace{
		primaryFont:  primary,
		primaryFace:  pf,
		fallbackFont: ogCJKFont,
		fallbackFace: ff,
		ascent:       ascent,
		lineHeight:   lineH,
	}
}

func (tf *ogTextFace) close() {
	if tf.primaryFace != nil {
		_ = tf.primaryFace.Close()
	}
	if tf.fallbackFace != nil {
		_ = tf.fallbackFace.Close()
	}
}

func (tf *ogTextFace) pick(r rune) (font.Face, *sfnt.Font) {
	if tf.primaryFont != nil && tf.primaryFace != nil {
		if idx, err := tf.primaryFont.GlyphIndex(&tf.buf, r); err == nil && idx != 0 {
			return tf.primaryFace, tf.primaryFont
		}
	}
	if tf.fallbackFont != nil && tf.fallbackFace != nil {
		if idx, err := tf.fallbackFont.GlyphIndex(&tf.buf, r); err == nil && idx != 0 {
			return tf.fallbackFace, tf.fallbackFont
		}
	}
	return nil, nil
}

func (tf *ogTextFace) measure(s string) fixed.Int26_6 {
	var total fixed.Int26_6
	var prevR rune
	var prevFont *sfnt.Font
	for _, r := range s {
		face, f := tf.pick(r)
		if face == nil {
			prevR, prevFont = 0, nil
			continue
		}
		if prevFont != nil && prevFont == f {
			total += face.Kern(prevR, r)
		}
		if adv, ok := face.GlyphAdvance(r); ok {
			total += adv
		}
		prevR, prevFont = r, f
	}
	return total
}

func (tf *ogTextFace) draw(dst *image.RGBA, x, baselineY int, text string, col color.NRGBA) {
	dot := fixed.Point26_6{X: fixed.I(x), Y: fixed.I(baselineY)}
	src := image.NewUniform(col)
	var prevR rune
	var prevFont *sfnt.Font
	for _, r := range text {
		face, f := tf.pick(r)
		if face == nil {
			prevR, prevFont = 0, nil
			continue
		}
		if prevFont != nil && prevFont == f {
			dot.X += face.Kern(prevR, r)
		}
		dr, mask, maskp, adv, ok := face.Glyph(dot, r)
		if ok {
			draw.DrawMask(dst, dr, src, image.Point{}, mask, maskp, draw.Over)
			dot.X += adv
		}
		prevR, prevFont = r, f
	}
}

func (tf *ogTextFace) filterRenderable(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if face, _ := tf.pick(r); face != nil {
			b.WriteRune(r)
			lastSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func (tf *ogTextFace) wrap(text string, maxWidthPx, maxLines int) []string {
	clean := tf.filterRenderable(text)
	if clean == "" || maxLines <= 0 {
		return nil
	}
	maxW := fixed.I(maxWidthPx)
	ellipsis := "..."
	if f, _ := tf.pick('…'); f != nil {
		ellipsis = "…"
	}
	ellipsisW := tf.measure(ellipsis)

	runes := []rune(clean)
	lines := make([]string, 0, maxLines)
	pos := 0
	for pos < len(runes) && len(lines) < maxLines {
		// Skip leading spaces on wrapped lines.
		for pos < len(runes) && runes[pos] == ' ' {
			pos++
		}
		if pos >= len(runes) {
			break
		}
		isLast := len(lines) == maxLines-1
		end := pos
		lastBreak := -1
		for end < len(runes) {
			cand := string(runes[pos : end+1])
			w := tf.measure(cand)
			if w > maxW {
				break
			}
			if runes[end] == ' ' || isCJKBreakable(runes[end]) {
				lastBreak = end + 1
			}
			end++
		}
		if end == len(runes) {
			lines = append(lines, strings.TrimSpace(string(runes[pos:end])))
			pos = end
			break
		}
		if isLast {
			// Truncate cleanly with ellipsis on the final allowed line.
			cut := end
			for cut > pos {
				cand := strings.TrimRight(string(runes[pos:cut]), " ")
				if tf.measure(cand)+ellipsisW <= maxW {
					lines = append(lines, cand+ellipsis)
					pos = len(runes)
					break
				}
				cut--
			}
			if pos < len(runes) {
				lines = append(lines, ellipsis)
				pos = len(runes)
			}
			break
		}
		if lastBreak > pos && lastBreak < end {
			end = lastBreak
		}
		if end == pos {
			end = pos + 1
		}
		lines = append(lines, strings.TrimSpace(string(runes[pos:end])))
		pos = end
	}
	return lines
}

func isCJKBreakable(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// RenderOGCoverPNG renders a crisp 1200x630 Open Graph preview PNG in pure Go
// for image-less artifact cards, using Alma branding, card title, description,
// and a light or dark aesthetic gradient.
func RenderOGCoverPNG(title, description string, dark bool) ([]byte, error) {
	loadOGFonts()

	img := image.NewRGBA(image.Rect(0, 0, OGCoverWidth, OGCoverHeight))

	type palette struct {
		bgTL, bgBR        [3]float64
		glow1, glow2      [3]float64
		glow1A, glow2A    float64
		dotColor          color.NRGBA
		shadowColor       [3]float64
		shadowAlpha       float64
		cardFill          color.NRGBA
		cardBorder        color.NRGBA
		brandText         color.NRGBA
		badgeFill         color.NRGBA
		badgeBorder       color.NRGBA
		badgeText         color.NRGBA
		titleText         color.NRGBA
		descText          color.NRGBA
		divider           color.NRGBA
		footerText        color.NRGBA
		accentDot         color.NRGBA
		motifMuted        color.NRGBA
		motifAccent       color.NRGBA
	}

	var pal palette
	if dark {
		pal = palette{
			bgTL:        [3]float64{13, 17, 26},
			bgBR:        [3]float64{24, 30, 46},
			glow1:       [3]float64{59, 130, 246},
			glow2:       [3]float64{129, 140, 248},
			glow1A:      0.24,
			glow2A:      0.18,
			dotColor:    color.NRGBA{255, 255, 255, 18},
			shadowColor: [3]float64{0, 0, 0},
			shadowAlpha: 0.42,
			cardFill:    color.NRGBA{25, 31, 44, 232},
			cardBorder:  color.NRGBA{255, 255, 255, 28},
			brandText:   color.NRGBA{248, 250, 252, 255},
			badgeFill:   color.NRGBA{59, 130, 246, 36},
			badgeBorder: color.NRGBA{96, 165, 250, 72},
			badgeText:   color.NRGBA{147, 197, 253, 255},
			titleText:   color.NRGBA{248, 250, 252, 255},
			descText:    color.NRGBA{156, 169, 191, 255},
			divider:     color.NRGBA{255, 255, 255, 20},
			footerText:  color.NRGBA{148, 163, 184, 255},
			accentDot:   color.NRGBA{96, 165, 250, 255},
			motifMuted:  color.NRGBA{255, 255, 255, 30},
			motifAccent: color.NRGBA{96, 165, 250, 140},
		}
	} else {
		pal = palette{
			bgTL:        [3]float64{246, 249, 255},
			bgBR:        [3]float64{233, 240, 254},
			glow1:       [3]float64{96, 165, 250},
			glow2:       [3]float64{165, 180, 252},
			glow1A:      0.22,
			glow2A:      0.20,
			dotColor:    color.NRGBA{30, 41, 59, 18},
			shadowColor: [3]float64{15, 23, 42},
			shadowAlpha: 0.09,
			cardFill:    color.NRGBA{255, 255, 255, 245},
			cardBorder:  color.NRGBA{203, 213, 225, 210},
			brandText:   color.NRGBA{15, 23, 42, 255},
			badgeFill:   color.NRGBA{239, 246, 255, 255},
			badgeBorder: color.NRGBA{191, 219, 254, 255},
			badgeText:   color.NRGBA{37, 99, 235, 255},
			titleText:   color.NRGBA{15, 23, 42, 255},
			descText:    color.NRGBA{71, 85, 105, 255},
			divider:     color.NRGBA{226, 232, 240, 255},
			footerText:  color.NRGBA{100, 116, 139, 255},
			accentDot:   color.NRGBA{59, 130, 246, 255},
			motifMuted:  color.NRGBA{148, 163, 184, 90},
			motifAccent: color.NRGBA{59, 130, 246, 170},
		}
	}

	// 1. Background diagonal gradient + ambient radial glows.
	wF := float64(OGCoverWidth)
	hF := float64(OGCoverHeight)
	for y := 0; y < OGCoverHeight; y++ {
		yf := float64(y)
		ny := yf / hF
		for x := 0; x < OGCoverWidth; x++ {
			xf := float64(x)
			nx := xf / wF
			t := 0.55*nx + 0.45*ny
			r := pal.bgTL[0]*(1-t) + pal.bgBR[0]*t
			g := pal.bgTL[1]*(1-t) + pal.bgBR[1]*t
			b := pal.bgTL[2]*(1-t) + pal.bgBR[2]*t

			// Top-right radial aurora glow.
			dx1 := (xf - 1030) / 480
			dy1 := (yf - 90) / 360
			g1 := math.Exp(-(dx1*dx1 + dy1*dy1)) * pal.glow1A
			r = r*(1-g1) + pal.glow1[0]*g1
			g = g*(1-g1) + pal.glow1[1]*g1
			b = b*(1-g1) + pal.glow1[2]*g1

			// Bottom-left radial aurora glow.
			dx2 := (xf - 170) / 500
			dy2 := (yf - 560) / 360
			g2 := math.Exp(-(dx2*dx2 + dy2*dy2)) * pal.glow2A
			r = r*(1-g2) + pal.glow2[0]*g2
			g = g*(1-g2) + pal.glow2[1]*g2
			b = b*(1-g2) + pal.glow2[2]*g2

			off := y*img.Stride + x*4
			img.Pix[off+0] = clampU8(r)
			img.Pix[off+1] = clampU8(g)
			img.Pix[off+2] = clampU8(b)
			img.Pix[off+3] = 255
		}
	}

	// 2. Subtle architectural dot grid outside/around the frame.
	for gy := 24; gy < OGCoverHeight; gy += 32 {
		for gx := 24; gx < OGCoverWidth; gx += 32 {
			drawCircleAA(img, float64(gx), float64(gy), 1.4, pal.dotColor)
		}
	}

	// 3. Soft drop shadow + inner elevated card container.
	const (
		cardX = 68.0
		cardY = 62.0
		cardW = 1064.0
		cardH = 506.0
		cardR = 28.0
	)
	drawRoundedShadow(img, cardX, cardY+10, cardW, cardH, cardR, 28, pal.shadowColor, pal.shadowAlpha)
	drawRoundedRectAA(img, cardX, cardY, cardW, cardH, cardR, pal.cardFill, pal.cardBorder, 1.5)

	// 4. Alma geometric emblem (48x48 rounded gradient tile + crisp white "A" mark).
	const (
		logoX = 124.0
		logoY = 116.0
		logoS = 48.0
		logoR = 13.0
	)
	drawGradientRoundedTile(img, logoX, logoY, logoS, logoS, logoR, [3]float64{37, 99, 235}, [3]float64{99, 102, 241})
	drawAlmaMark(img, logoX, logoY, logoS)

	// Brand wordmark "Alma".
	brandFace := newOGTextFace(ogBoldFont, 27)
	defer brandFace.close()
	brandFace.draw(img, int(logoX+logoS+16), int(logoY+33), "Alma", pal.brandText)

	// Top-right pill badge ("Interactive Card").
	badgeFace := newOGTextFace(ogMediumFont, 16)
	defer badgeFace.close()
	const badgeLabel = "Interactive Card"
	badgeTextW := badgeFace.measure(badgeLabel).Ceil()
	badgeW := float64(badgeTextW + 36)
	badgeH := 36.0
	badgeX := cardX + cardW - 56 - badgeW
	badgeY := logoY + 6
	drawRoundedRectAA(img, badgeX, badgeY, badgeW, badgeH, badgeH/2, pal.badgeFill, pal.badgeBorder, 1.0)
	badgeFace.draw(img, int(badgeX)+18, int(badgeY)+23, badgeLabel, pal.badgeText)

	// 5. Title & Description typography.
	displayTitle := strings.TrimSpace(title)
	if displayTitle == "" {
		displayTitle = "Alma Card"
	}
	displayDesc := strings.TrimSpace(description)
	if displayDesc == "" {
		displayDesc = "Interactive web card created with Alma"
	}

	const textX = 124
	const textMaxW = 952

	titleSize := 54.0
	if len([]rune(displayTitle)) > 36 {
		titleSize = 44.0
	}
	titleFace := newOGTextFace(ogBoldFont, titleSize)
	defer titleFace.close()
	titleLines := titleFace.wrap(displayTitle, textMaxW, 3)
	if len(titleLines) == 0 {
		titleLines = []string{"Alma Card"}
	}

	descFace := newOGTextFace(ogRegFont, 25)
	defer descFace.close()
	maxDescLines := 2
	if len(titleLines) >= 3 {
		maxDescLines = 1
	}
	descLines := descFace.wrap(displayDesc, textMaxW, maxDescLines)

	// Vertically center the title+description block inside the middle zone (y=190..468).
	titleBlockH := len(titleLines) * titleFace.lineHeight
	descGap := 18
	descBlockH := len(descLines) * descFace.lineHeight
	totalBlockH := titleBlockH
	if len(descLines) > 0 {
		totalBlockH += descGap + descBlockH
	}
	startY := 196 + (266-totalBlockH)/2
	if startY < 196 {
		startY = 196
	}

	curY := startY + titleFace.ascent
	for _, line := range titleLines {
		titleFace.draw(img, textX, curY, line, pal.titleText)
		curY += titleFace.lineHeight
	}
	if len(descLines) > 0 {
		curY = startY + titleBlockH + descGap + descFace.ascent
		for _, line := range descLines {
			descFace.draw(img, textX, curY, line, pal.descText)
			curY += descFace.lineHeight
		}
	}

	// 6. Footer hairline divider + share.alma.now label + subtle decorative window dots.
	const divY = 486
	drawHLine(img, int(cardX)+56, int(cardX+cardW)-56, divY, pal.divider)

	drawCircleAA(img, float64(textX+6), float64(divY+42), 5.5, pal.accentDot)
	footerFace := newOGTextFace(ogMediumFont, 19)
	defer footerFace.close()
	footerFace.draw(img, textX+22, divY+49, "share.alma.now", pal.footerText)

	rightX := cardX + cardW - 56
	drawCircleAA(img, rightX-44, float64(divY+42), 4.5, pal.motifMuted)
	drawCircleAA(img, rightX-24, float64(divY+42), 4.5, pal.motifMuted)
	drawCircleAA(img, rightX-4, float64(divY+42), 4.5, pal.motifAccent)

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func clampU8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func blendOver(img *image.RGBA, x, y int, c color.NRGBA, cov float64) {
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() || cov <= 0 {
		return
	}
	a := (float64(c.A) / 255.0) * cov
	if a <= 0 {
		return
	}
	if a > 1 {
		a = 1
	}
	inv := 1 - a
	off := y*img.Stride + x*4
	img.Pix[off+0] = clampU8(float64(img.Pix[off+0])*inv + float64(c.R)*a)
	img.Pix[off+1] = clampU8(float64(img.Pix[off+1])*inv + float64(c.G)*a)
	img.Pix[off+2] = clampU8(float64(img.Pix[off+2])*inv + float64(c.B)*a)
	img.Pix[off+3] = 255
}

func sdfRoundedRect(px, py, cx, cy, hx, hy, r float64) float64 {
	qx := math.Abs(px-cx) - (hx - r)
	qy := math.Abs(py-cy) - (hy - r)
	ox := math.Max(qx, 0)
	oy := math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

func drawRoundedShadow(img *image.RGBA, x, y, w, h, r, spread float64, rgb [3]float64, maxAlpha float64) {
	cx, cy := x+w/2, y+h/2
	hx, hy := w/2, h/2
	x0 := int(math.Max(0, math.Floor(x-spread)))
	y0 := int(math.Max(0, math.Floor(y-spread)))
	x1 := int(math.Min(float64(img.Bounds().Dx()), math.Ceil(x+w+spread)))
	y1 := int(math.Min(float64(img.Bounds().Dy()), math.Ceil(y+h+spread)))
	c := color.NRGBA{clampU8(rgb[0]), clampU8(rgb[1]), clampU8(rgb[2]), 255}
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := sdfRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hx, hy, r)
			if d <= 0 || d >= spread {
				continue
			}
			t := 1 - d/spread
			blendOver(img, px, py, c, t*t*maxAlpha)
		}
	}
}

func drawRoundedRectAA(img *image.RGBA, x, y, w, h, r float64, fill, border color.NRGBA, borderW float64) {
	cx, cy := x+w/2, y+h/2
	hx, hy := w/2, h/2
	x0 := int(math.Max(0, math.Floor(x-2)))
	y0 := int(math.Max(0, math.Floor(y-2)))
	x1 := int(math.Min(float64(img.Bounds().Dx()), math.Ceil(x+w+2)))
	y1 := int(math.Min(float64(img.Bounds().Dy()), math.Ceil(y+h+2)))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := sdfRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hx, hy, r)
			if d > 1 {
				continue
			}
			cov := clamp01(0.5 - d)
			if cov > 0 && fill.A > 0 {
				blendOver(img, px, py, fill, cov)
			}
			if border.A > 0 && borderW > 0 {
				inner := clamp01(0.5 - (d + borderW))
				ring := cov - inner
				if ring > 0 {
					blendOver(img, px, py, border, ring)
				}
			}
		}
	}
}

func drawGradientRoundedTile(img *image.RGBA, x, y, w, h, r float64, c1, c2 [3]float64) {
	cx, cy := x+w/2, y+h/2
	hx, hy := w/2, h/2
	x0 := int(math.Max(0, math.Floor(x-2)))
	y0 := int(math.Max(0, math.Floor(y-2)))
	x1 := int(math.Min(float64(img.Bounds().Dx()), math.Ceil(x+w+2)))
	y1 := int(math.Min(float64(img.Bounds().Dy()), math.Ceil(y+h+2)))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := sdfRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hx, hy, r)
			cov := clamp01(0.5 - d)
			if cov <= 0 {
				continue
			}
			t := clamp01(((float64(px)-x)/w + (float64(py)-y)/h) * 0.5)
			col := color.NRGBA{
				R: clampU8(c1[0]*(1-t) + c2[0]*t),
				G: clampU8(c1[1]*(1-t) + c2[1]*t),
				B: clampU8(c1[2]*(1-t) + c2[2]*t),
				A: 255,
			}
			blendOver(img, px, py, col, cov)
		}
	}
}

// drawAlmaMark draws a crisp anti-aliased geometric "A" emblem inside the logo tile.
func drawAlmaMark(img *image.RGBA, x, y, s float64) {
	white := color.NRGBA{255, 255, 255, 255}
	topX, topY := x+s*0.50, y+s*0.24
	leftX, leftY := x+s*0.28, y+s*0.76
	rightX, rightY := x+s*0.72, y+s*0.76
	barY := y + s*0.60
	barL := x + s*0.36
	barR := x + s*0.64
	stroke := s * 0.095
	drawSegmentAA(img, topX, topY, leftX, leftY, stroke, white)
	drawSegmentAA(img, topX, topY, rightX, rightY, stroke, white)
	drawSegmentAA(img, barL, barY, barR, barY, stroke*0.85, white)
}

func drawSegmentAA(img *image.RGBA, ax, ay, bx, by, width float64, c color.NRGBA) {
	half := width / 2
	x0 := int(math.Max(0, math.Floor(math.Min(ax, bx)-half-2)))
	y0 := int(math.Max(0, math.Floor(math.Min(ay, by)-half-2)))
	x1 := int(math.Min(float64(img.Bounds().Dx()), math.Ceil(math.Max(ax, bx)+half+2)))
	y1 := int(math.Min(float64(img.Bounds().Dy()), math.Ceil(math.Max(ay, by)+half+2)))
	abx, aby := bx-ax, by-ay
	ab2 := abx*abx + aby*aby
	if ab2 == 0 {
		drawCircleAA(img, ax, ay, half, c)
		return
	}
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			apx, apy := float64(px)+0.5-ax, float64(py)+0.5-ay
			t := clamp01((apx*abx + apy*aby) / ab2)
			dx, dy := apx-abx*t, apy-aby*t
			d := math.Hypot(dx, dy) - half
			if cov := clamp01(0.5 - d); cov > 0 {
				blendOver(img, px, py, c, cov)
			}
		}
	}
}

func drawCircleAA(img *image.RGBA, cx, cy, r float64, c color.NRGBA) {
	x0 := int(math.Max(0, math.Floor(cx-r-2)))
	y0 := int(math.Max(0, math.Floor(cy-r-2)))
	x1 := int(math.Min(float64(img.Bounds().Dx()), math.Ceil(cx+r+2)))
	y1 := int(math.Min(float64(img.Bounds().Dy()), math.Ceil(cy+r+2)))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			d := math.Hypot(float64(px)+0.5-cx, float64(py)+0.5-cy) - r
			if cov := clamp01(0.5 - d); cov > 0 {
				blendOver(img, px, py, c, cov)
			}
		}
	}
}

func drawHLine(img *image.RGBA, x0, x1, y int, c color.NRGBA) {
	if y < 0 || y >= img.Bounds().Dy() {
		return
	}
	if x0 < 0 {
		x0 = 0
	}
	if x1 > img.Bounds().Dx() {
		x1 = img.Bounds().Dx()
	}
	for x := x0; x < x1; x++ {
		blendOver(img, x, y, c, 1)
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
