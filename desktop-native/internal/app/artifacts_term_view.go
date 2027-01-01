package app

// The terminal grid: xterm.js's look (TerminalContainer's theme and
// options), its keyboard, mouse, selection and scrolling. Rows render from
// a cache of shaped runs keyed by line and version, so a frame reshapes
// only the lines that changed.

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	artTermScrollbarW = 14                     // FitAddon reserves the viewport's scrollbar
	artTermBlink      = 600 * time.Millisecond // xterm's blink interval
	artTermFontDef    = `Menlo, Monaco, "Courier New", monospace`
)

// artTermMetrics is the cell geometry of the font.
type artTermMetrics struct {
	key      string
	font     ui.Font
	cw, ch   float32
	baseline float32
}

// artTermTheme is TerminalContainer's xterm theme.
type artTermTheme struct {
	bg, fg, sel ui.Color
	ansi        [16]ui.Color
	contrast    map[[2]ui.Color]ui.Color // readable's memo (term_contrast.go)
}

func artTermThemeFor(dark bool) *artTermTheme {
	h := ui.Hex
	t := &artTermTheme{}
	if dark {
		t.bg, t.fg, t.sel = h("#282c34"), h("#dcdfe4"), h("#3e4451")
		t.ansi = [16]ui.Color{t.bg, h("#e06c75"), h("#98c379"), h("#e5c07b"), h("#61afef"), h("#c678dd"), h("#56b6c2"), t.fg,
			h("#5c6370"), h("#e06c75"), h("#98c379"), h("#e5c07b"), h("#61afef"), h("#c678dd"), h("#56b6c2"), h("#ffffff")}
	} else {
		t.bg, t.fg, t.sel = h("#ffffff"), h("#1a1a1a"), h("#add6ff")
		t.ansi = [16]ui.Color{h("#000000"), h("#e45649"), h("#50a14f"), h("#c18401"), h("#4078f2"), h("#a626a4"), h("#0184bc"), t.fg,
			h("#a0a1a7"), h("#e45649"), h("#50a14f"), h("#c18401"), h("#4078f2"), h("#a626a4"), h("#0184bc"), t.fg}
	}
	return t
}

var artTermThemes = [2]*artTermTheme{artTermThemeFor(false), artTermThemeFor(true)}

// color resolves a cell color: 0 is the default, 16-231 xterm's cube,
// 232-255 its grays.
func (t *artTermTheme) color(c vtColor, def ui.Color) ui.Color {
	switch {
	case c == 0:
		return def
	case c.isIndex():
		i := c.index()
		switch {
		case i < 16:
			return t.ansi[i]
		case i < 232:
			i -= 16
			lv := [6]uint8{0, 95, 135, 175, 215, 255}
			return ui.RGB(lv[i/36], lv[i/6%6], lv[i%6])
		default:
			g := uint8(8 + 10*(i-232))
			return ui.RGB(g, g, g)
		}
	}
	r, g, b := c.rgb()
	return ui.RGB(uint8(r), uint8(g), uint8(b))
}

// colorOf is the vt's answer to a color query (vtTerm.colorOf): the
// colors the grid is drawn in, the cursor in the foreground's.
func (t *artTermTheme) colorOf(code, index int) (r, g, b uint8, ok bool) {
	var c ui.Color
	switch code {
	case 10, 12:
		c = t.fg
	case 11:
		c = t.bg
	case 4:
		c = t.color(vtIndex(index), t.fg)
	default:
		return 0, 0, 0, false
	}
	return c.R, c.G, c.B, true
}

// cellColors is a cell's foreground and background (ok false: the
// default background, unpainted).
func (t *artTermTheme) cellColors(cl *vtCell) (fg, bg ui.Color, hasBg bool) {
	f := cl.Fg
	if cl.At&vtBold != 0 && f.isIndex() && f.index() < 8 {
		f = vtIndex(f.index() + 8) // drawBoldTextInBrightColors
	}
	fg = t.color(f, t.fg)
	bg, hasBg = t.color(cl.Bg, t.bg), cl.Bg != 0
	if cl.At&vtInverse != 0 {
		fg, bg, hasBg = bg, fg, true
	}
	if !artTermIsShape(cl.R) { // artifacts_term_shapes.go
		fg = t.readable(fg, bg)
	}
	if cl.At&vtDim != 0 {
		fg = fg.Alpha(0.5)
	}
	return
}

// artTermRun is a stretch of a row in one style.
type artTermRun struct {
	col, n        int
	fg, bg        ui.Color
	hasBg         bool
	under, strike bool
	over          bool
	glyphs        []ui.Glyph
}

type artTermRow struct {
	ver  uint32
	seen uint32
	runs []artTermRun
	imgs []artTermImgRun
	seps []artTermSep // artifacts_term_shapes.go
}

// artTermImgRun is cells of a row showing one image's parts side by
// side: n of them from col, the first its part ix, iy.
type artTermImgRun struct {
	col, n int
	id     uint32
	ix, iy int
}

// artTermSel is a selection in absolute lines; b is where the drag is.
type artTermSel struct {
	on, dragging bool
	a, b         [2]int // line, col
}

func (s artTermSel) ordered() (l0, c0, l1, c1 int) {
	a, b := s.a, s.b
	if b[0] < a[0] || (b[0] == a[0] && b[1] < a[1]) {
		a, b = b, a
	}
	return a[0], a[1], b[0], b[1]
}

func (s artTermSel) empty() bool { return !s.on || s.a == s.b }

// metrics measures the font (settings.terminal.fontFamily / fontSize).
func (a *App) artTermMetrics(st *artTermState) *artTermMetrics {
	fam, _ := a.artTermSetting("fontFamily").(string)
	if strings.TrimSpace(fam) == "" {
		fam = artTermFontDef
	}
	size := float32(13)
	if v, ok := a.artTermSetting("fontSize").(float64); ok && v > 0 {
		size = float32(v)
	}
	key := fam + "|" + strconv.FormatFloat(float64(size), 'f', 2, 32) + "|" + hdtFontGen()
	m := &st.metrics
	if m.key == key {
		return m
	}
	f := ui.Font{Family: fam, Size: size}
	cw := float32(0)
	if g := ui.Shape("W", f); len(g) > 0 {
		cw = g[0].Advance
	}
	if cw <= 0 {
		cw = size * 0.6
	}
	fm := f.Metrics()
	ch := float32(math.Round(float64(fm.Ascent + fm.Descent + fm.LineGap)))
	if ch <= 0 {
		ch = float32(math.Ceil(float64(size * 1.2)))
	}
	*m = artTermMetrics{key: key, font: f, cw: cw, ch: ch,
		// Chromium sets text half a DIP lower than the centered metrics say
		// (artTermTextNudge); xterm's rows follow it.
		baseline: float32(math.Round(float64((ch-(fm.Ascent+fm.Descent))/2+fm.Ascent))) + artTermTextNudge}
	return m
}

// artTermFit is the grid a w by h box holds (FitAddon).
func artTermFit(w, h float32, m *artTermMetrics) (cols, rows int) {
	return max(int((w-artTermScrollbarW)/m.cw), 2), max(int(h/m.ch), 1)
}

// artTermGrid builds the emulator's element.
func (a *App) artTermGrid(c *ui.Context, p *theme.Palette, s *artState, ss *artTermSession) {
	st := &s.term
	m := a.artTermMetrics(st)
	th := a.e1TermTheme(p)
	if ss.vt != nil {
		ss.vt.colorOf = th.colorOf
	}
	blink := a.artTermSettingBool("cursorBlink", true)
	g := ui.Box(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Focusable().FocusRing(false).Cursor(ui.CursorText).
		Label(artTermName(ss.name))
	// Fit to last frame's box (FitAddon), then send the size when it
	// changed, as fitInstance on open, visibility and container resize;
	// g.Draw invalidates once when the laid-out box changed so the PTY
	// never lags behind a sidebar/dock/window resize.
	b := g.LayoutBounds()
	if b.W > 0 && b.H > 0 {
		cols, rows := artTermFit(b.W, b.H, m)
		if cols != ss.fitCols || rows != ss.fitRows {
			ss.fitCols, ss.fitRows = cols, rows
			ss.applySize()
		}
		if ss.status == artTermConnected && ss.conn != nil && (ss.sentCols != cols || ss.sentRows != rows) {
			ss.sentCols, ss.sentRows = cols, rows
			_ = ss.conn.Resize(cols, rows)
		}
	}
	if st.focusReq {
		st.focusReq = false
		g.Focus()
		ss.blinkFrom = c.Now()
	}
	// The clipboard is the build's: input asks, the next build does it.
	if st.copyReq {
		st.copyReq = false
		if txt := ss.selText(); txt != "" {
			c.WriteClipboard(txt)
		}
		if st.copyClear {
			st.copyClear = false
			ss.sel = artTermSel{}
		}
	}
	if st.pasteReq {
		st.pasteReq = false
		a.artTermPaste(ss, c.ReadClipboard())
	}
	focused := g.Focused()
	st.gridFocused = focused // menusCloseInWindow's
	vt := ss.vt
	if seq := ss.focusReport(focused); seq != "" {
		a.artTermSendRaw(ss, seq)
	}
	if vt != nil {
		cx, cy, _ := vt.Cursor()
		g.TextCaret(ui.Rect{X: float32(cx) * m.cw, Y: float32(cy) * m.ch, W: m.cw, H: m.ch})
	}
	g.HandleInput(func(ev ui.InputEvent) bool { return a.artTermInput(st, ss, m, ev) })
	// Ctrl+L clears the shell's screen: the window's Ctrl+L (Focus Input
	// on Windows and Linux) claims it before HandleInput sees it, so the
	// focused terminal takes it as its own shortcut, the innermost one.
	if g.Shortcut(ui.Ctrl, ui.KeyL) {
		a.artTermInput(st, ss, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyL, Mods: ui.Ctrl, Time: c.Now()})
	}
	// F5 likewise, which runs a cut-off turn again (retry_key.go).
	if k, ok := a.retryTurnFnKey(); ok && g.Shortcut(0, k) {
		a.artTermInput(st, ss, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Time: c.Now()})
	}
	a.artTermTabKeys(g, s) // artifacts_term_keys.go
	g.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("herdr.screen.copy", "Copy")).Disabled(ss.sel.empty()).Chosen() {
			if txt := ss.selText(); txt != "" {
				c.WriteClipboard(txt)
			}
		}
		if m.Item(i18n.T("herdr.screen.paste", "Paste")).Chosen() {
			st.pasteReq, st.focusReq = true, true
		}
		// An error a run printed goes to the chat as a quote: the
		// selection, or with none the screen as it stands (Discord).
		if m.Item(i18n.T("artifactsUi.quoteInChat", "Quote in Chat")).Disabled(vt == nil).Chosen() {
			if q := ss.chatQuote(); q != nil {
				a.tkSetQuote(q)
			}
		}
	})
	w1TermLinkCursor(g, ss) // w1_term_links.go: WebLinksAddon's hover
	// The runs carry their colours: a theme switch (light/dark, or one
	// scheme for another in the same mode) shapes them again.
	key := fmt.Sprintf("%s|%p", m.key, th)
	if ss.cacheKey != key {
		ss.cacheKey, ss.rows = key, nil
	}
	services := c.Services()
	g.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.W > 0 && r.H > 0 && (math.Abs(float64(r.W-b.W)) > 0.5 || math.Abs(float64(r.H-b.H)) > 0.5) {
			services.Invalidate()
		}
		ss.draw(pt, r, m, th, focused, blink)
	})
}

// draw paints the viewport: backgrounds, the selection, the glyphs, the
// cursor.
func (ss *artTermSession) draw(p *ui.Painter, r ui.Rect, m *artTermMetrics, th *artTermTheme, focused, blinkOn bool) {
	vt := ss.vt
	p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H}, th.bg, 0)
	if vt == nil {
		return
	}
	// Cells start on a device pixel, as xterm's do, so runs stay crisp.
	if sc := p.Scale(); sc > 0 {
		r.X = float32(math.Ceil(float64(r.X*sc))) / sc
		r.Y = float32(math.Ceil(float64(r.Y*sc))) / sc
	}
	if ss.rows == nil {
		ss.rows = map[*vtLine]*artTermRow{}
	}
	ss.frame++
	cw, ch := m.cw, m.ch
	vt.SetCellSize(cw, ch, p.Scale())
	rows := min(vt.rows, int(r.H/ch)+1)
	var rowBuf [256]*artTermRow
	cache := rowBuf[:0]
	for y := 0; y < rows; y++ {
		cache = append(cache, ss.row(vt.ViewLine(y), m, th))
	}
	p.Clip(r, 0, func() {
		for y, rw := range cache {
			top := r.Y + float32(y)*ch
			for i := range rw.runs {
				ru := &rw.runs[i]
				if ru.hasBg {
					x0 := r.X + float32(ru.col)*cw
					x1 := r.X + float32(ru.col+ru.n)*cw
					p.Fill(ui.Rect{X: x0, Y: top, W: x1 - x0, H: ch}, ru.bg, 0)
				}
			}
		}
		ss.drawImages(p, r, cache, m)
		if !ss.sel.empty() {
			l0, c0, l1, c1 := ss.sel.ordered()
			vtop := vt.ViewTop()
			for y := range cache {
				ln := vtop + y
				if ln < l0 || ln > l1 {
					continue
				}
				from, to := 0, vt.cols
				if ln == l0 {
					from = c0
				}
				if ln == l1 {
					to = c1
				}
				if to > from {
					p.Fill(ui.Rect{X: r.X + float32(from)*cw, Y: r.Y + float32(y)*ch, W: float32(to-from) * cw, H: ch}, th.sel, 0)
				}
			}
		}
		for y, rw := range cache {
			top := r.Y + float32(y)*ch
			base := top + m.baseline
			for i := range rw.runs {
				ru := &rw.runs[i]
				if len(ru.glyphs) > 0 {
					p.Glyphs(ru.glyphs, r.X, base, ru.fg)
				}
				x0 := r.X + float32(ru.col)*cw
				w := float32(ru.n) * cw
				if ru.under {
					p.Fill(ui.Rect{X: x0, Y: base + 1, W: w, H: 1}, ru.fg, 0)
				}
				if ru.strike {
					p.Fill(ui.Rect{X: x0, Y: top + ch/2, W: w, H: 1}, ru.fg, 0)
				}
				if ru.over {
					p.Fill(ui.Rect{X: x0, Y: top, W: w, H: 1}, ru.fg, 0)
				}
			}
		}
		for y, rw := range cache {
			for _, sp := range rw.seps {
				sp.draw(p, ui.Rect{X: r.X + float32(sp.col)*cw, Y: r.Y + float32(y)*ch, W: cw, H: ch})
			}
		}
		w1TermDrawLink(p, r, m, th, ss) // w1_term_links.go
		ss.drawCursor(p, r, m, th, focused, blinkOn)
	})
	// Drop rows no longer on screen once the cache outgrows the view.
	if len(ss.rows) > 4*vt.rows+64 {
		for l, rw := range ss.rows {
			if rw.seen != ss.frame {
				delete(ss.rows, l)
			}
		}
	}
}

// drawImages draws the parts of images the rows' cells show
// (artifacts_term_img.go), each part the piece of its picture under its
// cells, scaled with them.
func (ss *artTermSession) drawImages(p *ui.Painter, r ui.Rect, rows []*artTermRow, m *artTermMetrics) {
	vt := ss.vt
	for y, rw := range rows {
		for _, ir := range rw.imgs {
			im := vt.Image(ir.id)
			if im == nil {
				continue
			}
			bm := ss.bitmaps[ir.id]
			if bm == nil {
				if ss.bitmaps == nil {
					ss.bitmaps = map[uint32]*ui.Bitmap{}
				}
				bm = ui.NewBitmap(im.img)
				ss.bitmaps[ir.id] = bm
			}
			// The part in the image's own cells, cut to its picture.
			cx, cy := float32(ir.ix)*im.cw-im.offX, float32(ir.iy)*im.ch-im.offY
			x0, x1 := max(cx, 0), min(cx+float32(ir.n)*im.cw, im.dispW)
			y0, y1 := max(cy, 0), min(cy+im.ch, im.dispH)
			if x1 <= x0 || y1 <= y0 {
				continue
			}
			b := im.img.Bounds()
			sx, sy := float32(b.Dx())/im.dispW, float32(b.Dy())/im.dispH
			kx, ky := m.cw/im.cw, m.ch/im.ch
			p.ImageRegion(bm,
				ui.Rect{X: x0 * sx, Y: y0 * sy, W: (x1 - x0) * sx, H: (y1 - y0) * sy},
				ui.Rect{X: r.X + float32(ir.col)*m.cw + (x0-cx)*kx, Y: r.Y + float32(y)*m.ch + (y0-cy)*ky, W: (x1 - x0) * kx, H: (y1 - y0) * ky},
				ui.ImageOptions{})
		}
	}
	// Bitmaps of images the emulator dropped go.
	if len(ss.bitmaps) > 8 {
		for id := range ss.bitmaps {
			if vt.Image(id) == nil {
				delete(ss.bitmaps, id)
			}
		}
	}
}

// drawCursor is xterm's cursor: a block in the foreground with the cell's
// glyph in the background color while focused (blinking every 600ms), an
// outline while not; DECSCUSR's bar and underline.
func (ss *artTermSession) drawCursor(p *ui.Painter, r ui.Rect, m *artTermMetrics, th *artTermTheme, focused, blinkOn bool) {
	vt := ss.vt
	cx, cy, shown := vt.Cursor()
	if !shown || cx >= vt.cols {
		if !shown {
			return
		}
		cx = vt.cols - 1
	}
	style := vt.cursorStyle
	blinks := blinkOn
	switch style {
	case 1, 3, 5:
		blinks = true
	case 2, 4, 6:
		blinks = false
	}
	if focused && blinks {
		el := p.Now().Sub(ss.blinkFrom)
		if el < 0 {
			el = 0
		}
		phase := el / artTermBlink
		p.After(artTermBlink - el%artTermBlink)
		if phase%2 == 1 {
			return
		}
	}
	x := r.X + float32(cx)*m.cw
	y := r.Y + float32(cy)*m.ch
	cell := ui.Rect{X: x, Y: y, W: m.cw, H: m.ch}
	l := vt.ViewLine(cy)
	var cl vtCell
	if cx < len(l.Cells) {
		cl = l.Cells[cx]
		if cl.W == 2 {
			cell.W *= 2
		}
	}
	cur := th.fg
	switch style {
	case 3, 4:
		p.Fill(ui.Rect{X: x, Y: y + m.ch - 1, W: cell.W, H: 1}, cur, 0)
		return
	case 5, 6:
		p.Fill(ui.Rect{X: x, Y: y, W: 1, H: m.ch}, cur, 0)
		return
	}
	if !focused {
		p.Stroke(cell, cur, 0, 1)
		return
	}
	p.Fill(cell, cur, 0)
	if cl.R != 0 && cl.R != ' ' && cl.R != vtPlaceholder && cl.At&vtInvisible == 0 {
		f := m.font
		if cl.At&vtBold != 0 {
			f.Weight = 700
		}
		f.Italic = cl.At&vtItalic != 0
		g := ui.Shape(string(cl.R)+cl.Comb, f)
		for i := range g {
			g[i].X = 0
		}
		p.Glyphs(g, x, y+m.baseline, th.bg)
	}
	// The cell's lines stay, in the cursor's text color (after T3Code
	// #37206): the block was painted over them.
	if cl.At&vtUnderline != 0 {
		p.Fill(ui.Rect{X: x, Y: y + m.baseline + 1, W: cell.W, H: 1}, th.bg, 0)
	}
	if cl.At&vtStrike != 0 {
		p.Fill(ui.Rect{X: x, Y: y + m.ch/2, W: cell.W, H: 1}, th.bg, 0)
	}
	if cl.At&vtOverline != 0 {
		p.Fill(ui.Rect{X: x, Y: y, W: cell.W, H: 1}, th.bg, 0)
	}
}

// focusReport is what a program that asked for focus events (DECSET 1004:
// vim, tmux) is sent as the terminal gains or loses the focus, as xterm.js
// does (after T3Code #37066); "" when nothing changed or none was asked.
func (ss *artTermSession) focusReport(focused bool) string {
	if focused == ss.hadFocus {
		return ""
	}
	ss.hadFocus = focused
	if ss.vt == nil || !ss.vt.focusEvents {
		return ""
	}
	if focused {
		return "\x1b[I"
	}
	return "\x1b[O"
}

// row returns l's runs, shaping it again only when it changed.
func (ss *artTermSession) row(l *vtLine, m *artTermMetrics, th *artTermTheme) *artTermRow {
	rw := ss.rows[l]
	if rw != nil && rw.ver == l.Ver {
		rw.seen = ss.frame
		return rw
	}
	if rw == nil {
		rw = &artTermRow{}
		ss.rows[l] = rw
	}
	rw.ver, rw.seen = l.Ver, ss.frame
	rw.runs = rw.runs[:0]
	rw.imgs = rw.imgs[:0]
	rw.seps = rw.seps[:0]
	var place vtPlace
	var before *vtPlace
	for x := range l.Cells {
		cl := &l.Cells[x]
		id, ix, iy := cl.Img, int(cl.IX), int(cl.IY)
		if cl.R == vtPlaceholder {
			place = cl.placeholder(x, before)
			before = &place
			id, ix, iy = ss.vt.virtual(place), place.col, place.row
		}
		if id == 0 {
			continue
		}
		if k := len(rw.imgs) - 1; k >= 0 {
			if ir := &rw.imgs[k]; ir.id == id && ir.col+ir.n == x && ir.iy == iy && ir.ix+ir.n == ix {
				ir.n++
				continue
			}
		}
		rw.imgs = append(rw.imgs, artTermImgRun{col: x, n: 1, id: id, ix: ix, iy: iy})
	}
	var text []rune
	var cols []int
	flush := func(ru *artTermRun, bold, italic, invisible bool) {
		blank := true
		for _, r := range text {
			if r != ' ' {
				blank = false
				break
			}
		}
		if !blank && !invisible {
			f := m.font
			if bold {
				f.Weight = 700
			}
			f.Italic = italic
			g := ui.Shape(string(text), f)
			for i := range g {
				ci := g[i].Cluster
				if ci >= 0 && ci < len(cols) {
					g[i].X = float32(cols[ci]) * m.cw
				}
			}
			ru.glyphs = g
		}
		rw.runs = append(rw.runs, *ru)
		text, cols = text[:0], cols[:0]
	}
	var cur artTermRun
	var cBold, cItal, cInv, open bool
	for x := 0; x < len(l.Cells); x++ {
		cl := &l.Cells[x]
		if cl.W == 0 {
			if open {
				cur.n++
			}
			continue
		}
		fg, bg, hasBg := th.cellColors(cl)
		bold, ital, inv := cl.At&vtBold != 0, cl.At&vtItalic != 0, cl.At&vtInvisible != 0
		under, strike, over := cl.At&vtUnderline != 0, cl.At&vtStrike != 0, cl.At&vtOverline != 0
		same := open && cur.fg == fg && cur.hasBg == hasBg && (!hasBg || cur.bg == bg) &&
			cBold == bold && cItal == ital && cInv == inv && cur.under == under && cur.strike == strike && cur.over == over
		if !same {
			if open {
				flush(&cur, cBold, cItal, cInv)
			}
			cur = artTermRun{col: x, fg: fg, bg: bg, hasBg: hasBg, under: under, strike: strike, over: over}
			cBold, cItal, cInv, open = bold, ital, inv, true
		}
		cur.n++
		r := cl.R
		if r == 0 || r == vtPlaceholder {
			r = ' '
		}
		if artTermDrawsSep(r) {
			if !inv {
				rw.seps = append(rw.seps, artTermSep{col: x, r: r, fg: fg})
			}
			r = ' '
		}
		text = append(text, r)
		cols = append(cols, x)
		if cl.R == vtPlaceholder {
			continue // its marks only say which part of the image it is
		}
		for _, mk := range cl.Comb {
			text = append(text, mk)
			cols = append(cols, x)
		}
	}
	if open {
		flush(&cur, cBold, cItal, cInv)
	}
	// Trailing default-styled blanks draw nothing.
	for n := len(rw.runs); n > 0; n-- {
		ru := &rw.runs[n-1]
		if ru.hasBg || ru.under || ru.strike || ru.over || len(ru.glyphs) > 0 {
			break
		}
		rw.runs = rw.runs[:n-1]
	}
	return rw
}

// selText is the selection's text, trailing blanks of each line trimmed.
func (ss *artTermSession) selText() string {
	if ss.vt == nil || ss.sel.empty() {
		return ""
	}
	l0, c0, l1, c1 := ss.sel.ordered()
	lines := strings.Split(ss.vt.Text(l0, c0, l1, c1), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// artTermQuoteMax caps a quoted screen: the last lines are the error.
const artTermQuoteMax = 200

// chatQuote is the selection, or the screen without its trailing blank
// lines, as a composer quote named after the session; nil when blank.
func (ss *artTermSession) chatQuote() *tkQuote {
	txt := ss.selText()
	if txt == "" && ss.vt != nil {
		top := ss.vt.ViewTop()
		lines := strings.Split(ss.vt.Text(top, 0, top+ss.vt.rows-1, ss.vt.cols), "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight(l, " ")
		}
		txt = strings.Join(lines, "\n")
	}
	txt = strings.Trim(txt, "\n")
	if strings.TrimSpace(txt) == "" {
		return nil
	}
	lines := strings.Split(txt, "\n")
	if len(lines) > artTermQuoteMax {
		lines = lines[len(lines)-artTermQuoteMax:]
	}
	name := i18n.T("artifactsUi.tabTerminal", "Terminal")
	if n := artTermName(ss.name); strings.HasPrefix(n, name) {
		name = n // "Terminal 2"
	} else if n != "" {
		name += " · " + n
	}
	return &tkQuote{filePath: name, content: strings.Join(lines, "\n"), start: 1, end: len(lines)}
}

// artTermPaste is xterm's paste: newlines as CR, bracketed when the
// program asked for it.
func (a *App) artTermPaste(ss *artTermSession, text string) {
	if text == "" || ss.conn == nil {
		return
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\r"), "\n", "\r")
	if ss.vt != nil && ss.vt.bracketed {
		text = "\x1b[200~" + text + "\x1b[201~"
	}
	a.artTermSend(ss, text)
}

// artTermSend is onData: the input goes to the pty, the view follows the
// cursor and the selection clears.
func (a *App) artTermSend(ss *artTermSession, data string) {
	if ss.conn == nil || ss.status == artTermDisconnected {
		return
	}
	_ = ss.conn.Input(data)
	if ss.vt != nil && ss.vt.scroll != 0 {
		ss.vt.ScrollBy(-ss.vt.scroll)
	}
	ss.sel = artTermSel{}
}

// artTermInput takes the grid's keys, text, edit commands, pointer and
// wheel.
func (a *App) artTermInput(st *artTermState, ss *artTermSession, m *artTermMetrics, ev ui.InputEvent) bool {
	vt := ss.vt
	if vt == nil {
		return false
	}
	switch ev.Kind {
	case ui.InputKeyDown:
		if artTermClipKey(st, ss, ev) {
			return true
		}
		seq, scroll := artTermKey(vt, ev)
		if scroll != 0 {
			vt.ScrollBy(scroll)
			return true
		}
		if seq == "" {
			return false
		}
		ss.blinkFrom = ev.Time
		a.artTermSend(ss, seq)
		return true
	case ui.InputText:
		if ev.Text == "" {
			return false
		}
		ss.blinkFrom = ev.Time
		a.artTermSend(ss, ev.Text)
		return true
	case ui.InputCommand:
		switch ev.Text {
		case "copy":
			if ss.sel.empty() {
				return false
			}
			st.copyReq = true
			return true
		case "paste", "pasteAndMatchStyle":
			st.pasteReq = true
			return true
		case "selectAll":
			first, last := vt.evicted, vt.evicted+len(vt.sb)+vt.rows-1
			if vt.Alt() {
				first, last = vt.ViewTop(), vt.ViewTop()+vt.rows-1
			}
			ss.sel = artTermSel{on: true, a: [2]int{first, 0}, b: [2]int{last, vt.cols}}
			return true
		}
		return false
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove:
		return a.artTermPointer(st, ss, m, ev)
	case ui.InputScroll:
		return a.artTermWheel(ss, m, ev)
	}
	return false
}

// artTermClipKey is the herdr screen's clipKey in this terminal: on
// Windows and Linux (hdtCtrlCopies) Ctrl+Shift+C copies and Ctrl+Shift+V
// pastes, as Windows Terminal and the Linux terminals do, and Ctrl+C
// copies a selection, letting go of it, and is ^C without one. Before,
// only the Edit menu's Copy and Paste reached it, which the window on
// Windows and Linux has not got: Ctrl+Shift+V typed ^V (Discord: tangcuyu).
func artTermClipKey(st *artTermState, ss *artTermSession, ev ui.InputEvent) bool {
	if !hdtCtrlCopies {
		return false
	}
	key := ev.Key
	if key == ui.KeyUnknown {
		key = ev.PhysicalKey // a non-Latin layout: the key where C and V are
	}
	switch mods := ev.Mods & (ui.Ctrl | ui.Shift | ui.Alt | ui.Super); {
	case key == ui.KeyC && (mods == ui.Ctrl && !ss.sel.empty() || mods == ui.Ctrl|ui.Shift):
		if !ss.sel.empty() {
			st.copyReq, st.copyClear = true, true
		}
		return true
	case key == ui.KeyV && mods == ui.Ctrl|ui.Shift:
		st.pasteReq = true
		return true
	}
	return false
}

// artTermPointer is selection by drag, double click (word) and triple
// click (line), or mouse reports when the program tracks the mouse.
func (a *App) artTermPointer(st *artTermState, ss *artTermSession, m *artTermMetrics, ev ui.InputEvent) bool {
	vt := ss.vt
	col := int(ev.X/m.cw + 0.5)
	row := int(ev.Y / m.ch)
	col = max(0, min(col, vt.cols))
	cellX := max(0, min(int(ev.X/m.cw), vt.cols-1))
	cellY := max(0, min(row, vt.rows-1))
	if vt.mouse != 0 && ev.Mods&ui.Shift == 0 {
		switch ev.Kind {
		case ui.InputPointerDown:
			st.focusReq = true
			ss.mouseBtn = ev.Button
			a.artTermMouse(ss, ev.Button, cellX, cellY, true, false)
		case ui.InputPointerUp:
			if ss.mouseBtn >= 0 {
				a.artTermMouse(ss, ss.mouseBtn, cellX, cellY, false, false)
			}
			ss.mouseBtn = -1
		case ui.InputPointerMove:
			if ss.mouseBtn >= 0 && vt.mouse >= 1002 {
				a.artTermMouse(ss, ss.mouseBtn+32, cellX, cellY, true, true)
			} else if ss.mouseBtn < 0 && vt.mouse == 1003 {
				a.artTermMouse(ss, 35, cellX, cellY, true, true)
			}
		}
		return true
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		st.focusReq = true
		ln := vt.ViewTop() + cellY
		switch {
		case ev.Clicks >= 3:
			ss.sel = artTermSel{on: true, a: [2]int{ln, 0}, b: [2]int{ln, vt.cols}}
			st.copyReq = a.copiesOnSelect()
		case ev.Clicks == 2:
			l := vt.AbsLine(ln)
			if l == nil {
				return true
			}
			c0, c1 := artTermWord(l, cellX)
			ss.sel = artTermSel{on: true, a: [2]int{ln, c0}, b: [2]int{ln, c1}}
			st.copyReq = a.copiesOnSelect()
		default:
			ss.sel = artTermSel{on: true, dragging: true, a: [2]int{ln, col}, b: [2]int{ln, col}}
		}
		return true
	case ui.InputPointerMove:
		if !ss.sel.dragging {
			return w1TermHover(ss, vt.ViewTop()+cellY, cellX, true) // w1_term_links.go
		}
		if ev.Y < 0 {
			vt.ScrollBy(1)
		} else if ev.Y > float32(vt.rows)*m.ch {
			vt.ScrollBy(-1)
		}
		ss.sel.b = [2]int{vt.ViewTop() + cellY, col}
		return true
	case ui.InputPointerUp:
		if ss.sel.dragging {
			ss.sel.dragging = false
			if ss.sel.a == ss.sel.b {
				ss.sel = artTermSel{}
				a.artA3TermLinkClick(vt, vt.ViewTop()+cellY, cellX) // artifacts_a3.go: WebLinksAddon
			} else if a.copiesOnSelect() {
				st.copyReq = true
			}
			return true
		}
	}
	return false
}

// artTermWord is the word around col (xterm's wordSeparator).
func artTermWord(l *vtLine, col int) (int, int) {
	sep := func(x int) bool {
		r := l.Cells[x].R
		return r == 0 || strings.ContainsRune(" ()[]{}',\"`", r)
	}
	if col >= len(l.Cells) {
		return col, col
	}
	if sep(col) {
		return col, col + 1
	}
	c0, c1 := col, col+1
	for c0 > 0 && !sep(c0-1) {
		c0--
	}
	for c1 < len(l.Cells) && !sep(c1) {
		c1++
	}
	return c0, c1
}

// artTermMouse sends a mouse report: SGR (1006) or X10's bytes.
func (a *App) artTermMouse(ss *artTermSession, btn, x, y int, press, motion bool) {
	vt := ss.vt
	if vt.sgrMouse {
		f := "M"
		if !press {
			f = "m"
		}
		a.artTermSendRaw(ss, "\x1b[<"+itoa(btn)+";"+itoa(x+1)+";"+itoa(y+1)+f)
		return
	}
	if !press {
		btn = 3
	}
	if vt.mouse == 9 && (motion || !press) {
		return
	}
	// X10 carries each value as one byte, 32 past it, but input goes as
	// text: a byte past 127 would arrive as two of UTF-8, so a click past
	// column or row 95 isn't reported rather than garbled (after T3Code
	// #37223). Programs that need more ask for SGR.
	if btn+32 > 127 || x+1+32 > 127 || y+1+32 > 127 {
		return
	}
	a.artTermSendRaw(ss, "\x1b[M"+string([]byte{byte(btn + 32), byte(x + 1 + 32), byte(y + 1 + 32)}))
}

// artTermSendRaw sends without moving the view or the selection.
func (a *App) artTermSendRaw(ss *artTermSession, data string) {
	if ss.conn != nil && ss.status != artTermDisconnected {
		_ = ss.conn.Input(data)
	}
}

// artTermWheel scrolls the scrollback; the alternate screen gets arrow
// keys and a mouse-tracking program its wheel buttons, as xterm.js.
func (a *App) artTermWheel(ss *artTermSession, m *artTermMetrics, ev ui.InputEvent) bool {
	vt := ss.vt
	ss.scrollAcc += ev.DY / m.ch
	n := int(ss.scrollAcc)
	if n == 0 {
		return true
	}
	ss.scrollAcc -= float32(n)
	switch {
	case vt.mouse != 0:
		btn := 65
		if n < 0 {
			btn = 64
		}
		cx := max(0, min(int(ev.X/m.cw), vt.cols-1))
		cy := max(0, min(int(ev.Y/m.ch), vt.rows-1))
		for i := 0; i < artTermAbs(n); i++ {
			a.artTermMouse(ss, btn, cx, cy, true, false)
		}
	case vt.Alt():
		k := "B"
		if n < 0 {
			k = "A"
		}
		pre := "\x1b["
		if vt.appCursor {
			pre = "\x1bO"
		}
		a.artTermSendRaw(ss, strings.Repeat(pre+k, artTermAbs(n)))
	default:
		vt.ScrollBy(-n)
	}
	return true
}

func artTermAbs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// artTermKey maps a key to what xterm.js sends for it ("" leaves it to
// text input or the menus); scroll is Shift+PageUp/Down's viewport move.
func artTermKey(vt *vtTerm, ev ui.InputEvent) (seq string, scroll int) {
	mods := ev.Mods
	if mods&ui.Super != 0 {
		return "", 0 // Cmd chords are the menus'
	}
	shift, alt, ctrl := mods&ui.Shift != 0, mods&ui.Alt != 0, mods&ui.Ctrl != 0
	mod := 1
	if shift {
		mod++
	}
	if alt {
		mod += 2
	}
	if ctrl {
		mod += 4
	}
	cursor := func(f byte) string {
		if mod > 1 {
			return "\x1b[1;" + itoa(mod) + string(f)
		}
		if vt.appCursor {
			return "\x1bO" + string(f)
		}
		return "\x1b[" + string(f)
	}
	tilde := func(n int) string {
		if mod > 1 {
			return "\x1b[" + itoa(n) + ";" + itoa(mod) + "~"
		}
		return "\x1b[" + itoa(n) + "~"
	}
	meta := func(s string) string {
		if alt {
			return "\x1b" + s
		}
		return s
	}
	k := ev.Key
	switch k {
	case ui.KeyEnter:
		return meta("\r"), 0
	case ui.KeyBackspace:
		if ctrl {
			return meta("\x08"), 0
		}
		return meta("\x7f"), 0
	case ui.KeyTab:
		if ctrl {
			// Ctrl+Tab / Ctrl+Shift+Tab move between threads, as they do
			// everywhere else (T3Code #26433); a shell has no use for them.
			return "", 0
		}
		if shift {
			return "\x1b[Z", 0
		}
		return "\t", 0
	case ui.KeyEscape:
		return meta("\x1b"), 0
	case ui.KeyUp:
		return cursor('A'), 0
	case ui.KeyDown:
		return cursor('B'), 0
	case ui.KeyRight:
		return cursor('C'), 0
	case ui.KeyLeft:
		return cursor('D'), 0
	case ui.KeyHome:
		return cursor('H'), 0
	case ui.KeyEnd:
		return cursor('F'), 0
	case ui.KeyPageUp:
		if shift && !vt.Alt() {
			return "", vt.rows - 1
		}
		return tilde(5), 0
	case ui.KeyPageDown:
		if shift && !vt.Alt() {
			return "", -(vt.rows - 1)
		}
		return tilde(6), 0
	case ui.KeyDelete:
		return tilde(3), 0
	case ui.KeyInsert:
		return tilde(2), 0
	case ui.KeyF1, ui.KeyF2, ui.KeyF3, ui.KeyF4:
		f := "PQRS"[k-ui.KeyF1]
		if mod > 1 {
			return "\x1b[1;" + itoa(mod) + string(f), 0
		}
		return "\x1bO" + string(f), 0
	case ui.KeyF5, ui.KeyF6, ui.KeyF7, ui.KeyF8, ui.KeyF9, ui.KeyF10, ui.KeyF11, ui.KeyF12:
		codes := [...]int{15, 17, 18, 19, 20, 21, 23, 24}
		return tilde(codes[k-ui.KeyF5]), 0
	}
	if !ctrl {
		return "", 0 // printable keys come as text (Option composes, macOptionIsMeta off)
	}
	var b byte
	switch {
	case k >= ui.KeyA && k <= ui.KeyZ:
		b = byte(k-ui.KeyA) + 1
	case k == ui.KeySpace || k == ui.Key2:
		b = 0
	case k == ui.KeyBracketLeft || k == ui.Key3:
		b = 0x1b
	case k == ui.KeyBackslash || k == ui.Key4:
		b = 0x1c
	case k == ui.KeyBracketRight || k == ui.Key5:
		b = 0x1d
	case k == ui.Key6:
		b = 0x1e
	case k == ui.KeyMinus || k == ui.KeySlash || k == ui.Key7:
		b = 0x1f
	case k == ui.Key8:
		b = 0x7f
	default:
		return "", 0
	}
	return meta(string([]byte{b})), 0
}
