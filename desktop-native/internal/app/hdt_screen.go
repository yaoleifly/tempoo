package app

// A herdr pane's screen (origin herdr/ScreenView.tsx): the terminal's text
// in color, history read when scrolled up past it, the keyboard going to
// the pane, the clipboard both ways and input methods composing where the
// user clicked. Rows are shaped once per change of their text and size and
// drawn from that cache, so a frame of a 200×60 colored screen allocates
// nothing.

import (
	"context"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdtPadX      = 13    // px-4
	hdtPadTop    = 9.75  // pt-3
	hdtPadBottom = 13    // pb-4
	hdtLeading   = 1.25  // leading-[1.25]
	hdtPinSlack  = 24    // pinned within 24px of the bottom
	hdtCellProbe = 10    // the probe's "0000000000"
	hdtViewInset = 32    // clientWidth − 32
	hdtSizeMin   = 8     // setSize's clamp
	hdtSizeMax   = 22    // …and fit's
	hdtFitMin    = 5     // fit's floor
	hdtCtlTop    = 8.125 // top-2.5
)

// hdtRun is a stretch of a row in one style, shaped.
type hdtRun struct {
	glyphs []ui.Glyph
	x, w   float32
	style  herdr.AnsiStyle
	rune0  int
}

// hdtRow is one line of the screen, shaped at one size.
type hdtRow struct {
	runs []hdtRun
	w    float32
	text []rune
	// xs is where each rune starts; xs[len(text)] is the row's end.
	xs   []float32
	seen uint64
}

// hdtMetrics is the mono face at a size.
type hdtMetrics struct {
	size, lh, asc, desc, half float32
}

func hdtMetricsFor(family string, size, dpr float32) hdtMetrics {
	fm := ui.Font{Family: family, Size: size}.Metrics()
	lh := ga1RowPitch(size, dpr) // ga1: whole device pixels a row
	return hdtMetrics{size: size, lh: lh, asc: fm.Ascent, desc: fm.Descent, half: (lh - (fm.Ascent + fm.Descent)) / 2}
}

// hdtCell is one cell's width per point of size in family (the probe).
var hdtCellCache sync.Map

// hdtCellOf is a cell's width by the fonts of a generation of them: a page
// fetches the terminal's after its first rows were measured with another.
type hdtCellOf struct {
	gen  uint64
	cell float32
}

// hdtFontGen is the generation of the fonts, for keys of what was measured
// or shaped with them.
func hdtFontGen() string { return strconv.FormatUint(ui.TextGeneration(), 36) }

func hdtCell(family string) float32 {
	gen := ui.TextGeneration()
	if v, ok := hdtCellCache.Load(family); ok && v.(hdtCellOf).gen == gen {
		return v.(hdtCellOf).cell
	}
	g := ui.Shape(strings.Repeat("0", hdtCellProbe), ui.Font{Family: family, Size: 12})
	w := float32(0)
	for _, x := range g {
		w += x.Advance
	}
	cell := float32(0.6)
	if w > 0 {
		cell = w / hdtCellProbe / 12
	}
	hdtCellCache.Store(family, hdtCellOf{gen, cell})
	return cell
}

// layRows makes st.rows of the screen (or the history) shown and gives the
// lines they are of. Only lines that weren't there a moment ago are read and
// shaped: a program's spinner redraws one row many times a second
// (postmortem 649).
func (st *hdtScreenState) layRows(shown string, fs herdr.ScreenState, mode string, columns, windowColumns int, family string, size float32) []string {
	st.paintOK, st.paintOwn = false, false
	st.rows = st.rows[:0]
	if shown == "" {
		return []string{}
	}
	if face := family + "|" + itoa(int(size*1000)) + "|" + hdtFontGen(); face != st.rowFace {
		st.screen, st.rowFace = herdr.AnsiScreen{}, face
	}
	lines := strings.Split(shown, "\n")
	rows, byLine := st.screen.Rows(lines)
	st.spans = st.spans[:0]
	if byLine {
		for _, r := range rows {
			st.spans = append(st.spans, r.Spans)
		}
	} else {
		st.spans = append(st.spans, herdr.AnsiLines(shown)...)
	}
	// A full-screen app's painted background, carried to the view's edges.
	st.paintBg, st.paintFg, st.paintOK = herdr.ScreenBackground(st.spans)
	if st.paintOK {
		st.paintOwn = herdr.ScreenOwnsDarkText(st.spans, st.paintBg)
	}
	clear(st.spans)

	live := st.history == nil // n3b: the cursor, on the live screen
	reflows := mode == "reflow" && windowColumns < columns
	if !reflows {
		st.reflow = herdr.Reflower{}
	}
	switch {
	case reflows:
		if at, col, ok := n3bCursorAt(shown, live, fs); ok {
			for len(lines) <= at {
				lines = append(lines, "")
			}
			lines[at] = herdr.WithCursor(lines[at], 0, col)
		}
		lines = st.reflow.Lines(lines, columns, windowColumns)
	case !byLine:
		lines = strings.Split(herdr.FittingRules(n3bMarked(shown, live, fs), columns), "\n")
	default:
		at, col, ok := n3bCursorAt(shown, live, fs)
		if ok {
			for len(lines) <= at {
				lines = append(lines, "")
			}
			lines[at] = herdr.FittingRules(herdr.WithCursor(lines[at], 0, col), columns)
		}
		for k, r := range rows {
			if r.Width > columns && !(ok && k == at) {
				lines[k] = herdr.FittingRule(lines[k], r.Width, columns)
			}
		}
	}
	if rows, byLine = st.screen.Rows(lines); !byLine {
		st.rows = hdtRows(st.cache, strings.Join(lines, "\n"), family, size, st.frame, st.rows)
		if len(st.cache) > 4*len(st.rows)+64 {
			for k, r := range st.cache {
				if r.seen != st.frame {
					delete(st.cache, k)
				}
			}
		}
		return lines
	}
	clear(st.cache)
	for _, r := range rows {
		rw, _ := r.Look.(*hdtRow)
		if rw == nil {
			rw = hdtShapeRow(r.Spans, family, size)
			r.Look = rw
		}
		st.rows = append(st.rows, rw)
	}
	return lines
}

// hdtLay is what a screen's rows are laid out for.
type hdtLay struct {
	mode                   string
	columns, windowColumns int
	family                 string
	size, dpr              float32
}

// lay lays the screen (or the history) shown out, unless it is already.
func (st *hdtScreenState) lay(l hdtLay, shown string, fs herdr.ScreenState) {
	key := itoa(int(l.dpr*1000)) + "|" + l.mode + "|" + itoa(l.columns) + "|" + itoa(l.windowColumns) + "|" + itoa(int(l.size*1000)) + "|" + itoa(int(fs.Version)) + "|" + l.family + "|" + hdtFontGen()
	if st.history != nil {
		key += "|h" + itoa(len(*st.history))
	}
	if key == st.layKey {
		return
	}
	st.layKey = key
	st.rawLines = 0
	if fs.Text != "" {
		st.rawLines = strings.Count(fs.Text, "\n") + 1
	}
	st.frame++
	st.metrics = hdtMetricsFor(l.family, l.size, l.dpr)
	lines := st.layRows(shown, fs, l.mode, l.columns, l.windowColumns, l.family, l.size)
	st.n3bCursorRow()
	st.ga1Drawn(lines, st.metrics.lh) // ga1
	st.contentW = 0
	for _, r := range st.rows {
		st.contentW = max(st.contentW, r.w)
	}
}

// hdtBuilt is what the view's last build took of the screen: while a new
// one keeps all of it, only the rows' text changed, and the view needs no
// building to show it (paintNew).
type hdtBuilt struct {
	services       ui.Services
	lay            hdtLay
	fs             herdr.ScreenState
	rows, rawLines int
	contentW       float32
	caret          ui.Rect // cursorCaret's
	atCursor       bool
}

// hdtScreenCame is what st's feed calls when its screen changed: the rows
// are painted again, and the window is built anew only when more than their
// text changed. A program's spinner turns ten times a second and more
// (postmortem 649).
func (a *App) hdtScreenCame(st *hdtScreenState) {
	if a.win == nil {
		a.hdtRedraw()
		return
	}
	a.win.Post(func() {
		if !st.paintNew() {
			a.win.Invalidate()
		}
	})
}

// paintNew has the feed's new screen painted in the view as it was last
// built, and says whether it could.
func (st *hdtScreenState) paintNew() bool {
	was, fs := &st.built, st.feed.State()
	if st.history != nil || was.fs.Text == "" || fs.Text == "" || !was.fs.Arrived ||
		fs.Cols != was.fs.Cols || fs.Rows != was.fs.Rows || fs.Cols <= 0 && fs.Widest != was.fs.Widest || fs.Alt != was.fs.Alt ||
		(fs.Mouse == nil) != (was.fs.Mouse == nil) || fs.Mouse != nil && *fs.Mouse != *was.fs.Mouse {
		return false
	}
	st.lay(was.lay, fs.Text, fs)
	if len(st.rows) != was.rows || st.rawLines != was.rawLines || st.ga1.follow ||
		was.lay.mode == "original" && st.contentW != was.contentW {
		return false
	}
	// The input method follows the cursor of a screen that has the keys.
	if cur, at := st.cursorCaret(st.viewH); st.focused && (cur != was.caret || at != was.atCursor) {
		return false
	}
	was.services.Repaint()
	return true
}

// hdtRows shapes text's lines at size from cache, keyed by each line's
// spans; frame stamps them so the cache can drop the unused.
func hdtRows(cache map[string]*hdtRow, raw, family string, size float32, frame uint64, out []*hdtRow) []*hdtRow {
	out = out[:0]
	if raw == "" {
		return out
	}
	var kb strings.Builder
	for _, spans := range herdr.AnsiLines(raw) {
		kb.Reset()
		n3bRowKeyPrefix(&kb, family, size) // n3b: rows shaped in another face or size are others
		for _, s := range spans {
			st := s.Style
			kb.WriteByte(byte(st.Fg.Kind))
			kb.WriteByte(st.Fg.R)
			kb.WriteByte(st.Fg.G)
			kb.WriteByte(st.Fg.B)
			kb.WriteByte(byte(st.Bg.Kind))
			kb.WriteByte(st.Bg.R)
			kb.WriteByte(st.Bg.G)
			kb.WriteByte(st.Bg.B)
			var f byte
			for i, on := range [...]bool{st.Bold, st.Dim, st.Italic, st.Underline, st.Inverse, st.Cursor} {
				if on {
					f |= 1 << i
				}
			}
			kb.WriteByte(f)
			kb.WriteString(s.Text)
			kb.WriteByte(0)
		}
		key := kb.String()
		rw := cache[key]
		if rw == nil {
			rw = hdtShapeRow(spans, family, size)
			cache[key] = rw
		}
		rw.seen = frame
		out = append(out, rw)
	}
	return out
}

func hdtShapeRow(spans []herdr.AnsiSpan, family string, size float32) *hdtRow {
	rw := &hdtRow{}
	x := float32(0)
	cellW := hdtCell(family) * size
	for _, s := range spans {
		f := ui.Font{Family: family, Size: size, Italic: s.Style.Italic}
		if s.Style.Bold {
			f.Weight = 600
		}
		rs := []rune(s.Text)
		g := ui.Shape(s.Text, f)
		r0 := len(rw.text)
		// On the cell grid, a wide character two cells (hdt_screen_sel.go):
		// at the font's own advances a CJK character or a fallback glyph
		// is rarely two cells wide, and a TUI's table borders drift row
		// by row (Discord: sayagoodbyeplz).
		xs, w := hdtGridSpan(s.Text, g, x, cellW)
		rw.xs = append(rw.xs, xs...)
		rw.text = append(rw.text, rs...)
		rw.runs = append(rw.runs, hdtRun{glyphs: g, x: x, w: w, style: s.Style, rune0: r0})
		x += w
	}
	rw.w = x
	rw.xs = append(rw.xs, x)
	return rw
}

// at is the rune boundary nearest x.
func (rw *hdtRow) at(x float32) int {
	for i := 0; i+1 < len(rw.xs); i++ {
		if x < (rw.xs[i]+rw.xs[i+1])/2 {
			return i
		}
	}
	return len(rw.text)
}

// hdtColorOf resolves an ANSI color against the palette.
func hdtColorOf(p *theme.Palette, c herdr.Color, def ui.Color) (ui.Color, bool) {
	switch c.Kind {
	case herdr.ColorText:
		return p.Foreground, true
	case herdr.ColorSecondary:
		return p.MutedForeground, true
	case herdr.ColorBackground:
		return p.Background, true
	case herdr.ColorRGB:
		return ui.RGB(c.R, c.G, c.B), true
	}
	return def, false
}

// hdtLightPanel is a run's background in a light theme. A program that
// guessed the terminal was dark (codex shades its composer and approval
// panel from the background OSC 11 reports, and herdr reports none, or a
// dark one) paints a dark grey panel under text it leaves in the default
// color, which the light theme draws dark: dark on dark. Such a panel, a
// dark and nearly grey background under text in a theme color, is drawn as
// the light theme's own panel instead (xsw on Discord). The composer that
// is not focused (codex's /btw side chat beside the main one) is the same
// panel with its text dimmed to a mid grey of its own, which reads on the
// light panel too. A dark background under text the program colored
// otherwise (a hue, or near white) is its own choice and stays.
func hdtLightPanel(p *theme.Palette, style herdr.AnsiStyle, bgc herdr.Color, bg ui.Color) ui.Color {
	if p.Dark || bgc.Kind != herdr.ColorRGB || style.Inverse {
		return bg
	}
	if fg := style.Fg; fg.Kind == herdr.ColorRGB {
		fhi, flo := max(fg.R, fg.G, fg.B), min(fg.R, fg.G, fg.B)
		if fhi-flo > 24 || fhi < 96 || fhi > 176 {
			return bg
		}
	}
	hi := max(bgc.R, bgc.G, bgc.B)
	lo := min(bgc.R, bgc.G, bgc.B)
	if hi > 96 || hi-lo > 24 {
		return bg
	}
	return p.Background.Mix(p.Foreground, 0.06)
}

// hdtSel is a selection in rows and runes.
type hdtSel struct {
	on, dragging bool
	a, b         [2]int
}

func (s hdtSel) ordered() (r0, c0, r1, c1 int) {
	a, b := s.a, s.b
	if b[0] < a[0] || (b[0] == a[0] && b[1] < a[1]) {
		a, b = b, a
	}
	return a[0], a[1], b[0], b[1]
}

func (s hdtSel) empty() bool { return !s.on || s.a == s.b }

// hdtPaint draws rows from (x, y), the visible ones of clip.
func hdtPaint(pt *ui.Painter, p *theme.Palette, rows []*hdtRow, m hdtMetrics, x, y float32, clip ui.Rect, sel hdtSel, look n3bLook) {
	hdtPaintOn(pt, p, p.Foreground, rows, m, x, y, clip, sel, look)
}

// hdtPaintOn is hdtPaint with def the text color a run with none of its
// own inherits (a painted screen's, herdr.ScreenBackground).
func hdtPaintOn(pt *ui.Painter, p *theme.Palette, def ui.Color, rows []*hdtRow, m hdtMetrics, x, y float32, clip ui.Rect, sel hdtSel, look n3bLook) {
	if sc := pt.Scale(); sc > 0 {
		x = float32(math.Round(float64(x*sc))) / sc
		y = float32(math.Round(float64(y*sc))) / sc
	}
	first := max(0, int((clip.Y-y)/m.lh))
	last := min(len(rows), int((clip.Y+clip.H-y)/m.lh)+1)
	selBg := p.Primary.Alpha(0.3)
	r0, c0, r1, c1 := sel.ordered()
	for i := first; i < last; i++ {
		rw := rows[i]
		top := y + float32(i)*m.lh
		boxY, boxH := top, m.lh // ga1: a painted run is the full height of its row
		for k := range rw.runs {
			ru := &rw.runs[k]
			_, bgc, op := herdr.SpanColors(ru.style)
			if ru.style.Cursor && look.drawn() {
				pt.Fill(ui.Rect{X: x + ru.x, Y: boxY, W: ru.w, H: boxH}, n3bCellFg(p, ru.style), 0) // n3b: the block
				continue
			}
			if bg, ok := hdtColorOf(p, bgc, ui.Transparent); ok {
				if def == p.Foreground {
					bg = hdtLightPanel(p, ru.style, bgc, bg)
				}
				if op > 0 {
					bg = bg.Alpha(op)
				}
				pt.Fill(ui.Rect{X: x + ru.x, Y: boxY, W: ru.w, H: boxH}, bg, 0)
			}
		}
		if !sel.empty() && i >= r0 && i <= r1 {
			from, to := 0, len(rw.text)
			if i == r0 {
				from = min(c0, to)
			}
			if i == r1 {
				to = min(c1, to)
			}
			x0, x1 := rw.xs[from], rw.xs[max(from, to)]
			if i != r1 {
				x1 += m.size * 0.3 // the line break, selected
			}
			if x1 > x0 {
				pt.Fill(ui.Rect{X: x + x0, Y: top, W: x1 - x0, H: m.lh}, selBg, 0)
			}
		}
		base := top + m.half + m.asc
		for k := range rw.runs {
			ru := &rw.runs[k]
			fgc, _, op := herdr.SpanColors(ru.style)
			fg, _ := hdtColorOf(p, fgc, def)
			if op > 0 {
				fg = fg.Alpha(op)
			}
			if ru.style.Cursor {
				fg = look.cursorText(pt, p, ru.style, def, ui.Rect{X: x + ru.x, Y: boxY, W: ru.w, H: boxH}) // n3b
			}
			if len(ru.glyphs) > 0 {
				pt.Glyphs(ru.glyphs, x, base, fg)
			}
			if ru.style.Underline {
				th := max(1, m.size/12)
				pt.Fill(ui.Rect{X: x + ru.x, Y: base + m.desc*0.45, W: ru.w, H: th}, fg, 0)
			}
		}
	}
}

// MARK: - The screen

// hdtScreenState is one pane's screen while shown.
type hdtScreenState struct {
	feed    *herdr.ScreenFeed
	backend *herdr.Backend
	paneID  string
	working atomic.Bool
	seen    uint64

	history        *string
	historyLines   int    // the lines the history's read asked for
	historyFull    bool   // it came back with all of them: there may be more
	historyVer     uint64 // the screen's Version as the history's read began
	historyAtEnd   bool   // the user scrolled the history to its bottom since
	loadingHistory bool
	keepFromBottom float32 // < 0: none
	overTop        float32 // the scroll past the top (< 0) while the history is read
	pinned         bool
	scrollY        float32
	scrollX        float32
	maxY, maxX     float32
	wheelRest      float32

	qmu     sync.Mutex
	queue   []herdr.TerminalInput
	sending bool

	composing       string
	clickAt         ui.Point
	clicked         bool
	focusReq        bool
	topReached      bool // scrolled to the top: load the history (hdtScreen)
	copyReq         bool
	copyClear       bool // let go of the selection once copied (hdtCtrlCopies)
	pasteReq        bool
	sel             hdtSel
	selMode         hdtSelMode
	selFrom, selTo  [2]int // the word or line a double or triple click took
	barS            hdtBar
	now             time.Time // the last input's time, the frames' clock
	hovered         bool
	viewW, viewH    float32
	focused         bool
	wasAnimating    bool // enclosing chrome (sidebar/dock/lead) was sliding; settle once before SetSize
	hadSize         bool // SetSize has been sent at least once for this feed
	remounted       bool // element remounted after unmount; reclaim pane size once laid out
	cancelHistories context.CancelFunc
	n3b             n3bScreenX // n3b: cursor blink, uploads
	ga1             ga1ScreenX // ga1: the redraw a key press answers is followed
	z6cb            z6cb       // z6: the classic (non-overlay) bar

	// Layout.
	layKey   string
	built    hdtBuilt // what the last build laid out
	rawLines int
	rows     []*hdtRow
	screen   herdr.AnsiScreen   // the lines read, with their shaped rows
	reflow   herdr.Reflower     // the paragraphs laid out at the page's width
	spans    [][]herdr.AnsiSpan // layRows' own
	rowFace  string             // the face and size screen's rows are shaped in
	cache    map[string]*hdtRow // rows of a screen that can't be read line by line
	frame    uint64
	metrics  hdtMetrics
	contentW float32
	contentH float32
	// top is where the first row starts: hdtPadTop, or lower when the
	// rows are fewer than the view holds (hdtScreen).
	top float32
	// The background a full-screen app paints its screen with, carried to
	// the view's edges, and the text color on it (herdr.ScreenBackground);
	// paintOK false: the view's own.
	paintBg, paintFg herdr.Color
	paintOK          bool
	paintOwn         bool
	// The program's mouse (8771d1623): appMouse is the reports it asked
	// for while the view shows its screen cell for cell (not history, not
	// rewrapped), nil otherwise; cellW the shown cell's width, mouseCols
	// and mouseRows the screen's size; mouseHeld that a press went to the
	// program, with the report's button mouseBtn; mouseAt the cell last
	// reported.
	appMouse             *herdr.TerminalMouse
	cellW                float32
	mouseCols, mouseRows int
	mouseHeld            bool
	mouseBtn             int
	mouseAt              [2]int
}

// paintColors are the view's painted background (ok false: none) and the
// text color a run with none of its own inherits.
func (st *hdtScreenState) paintColors(p *theme.Palette) (bg, fg ui.Color, ok bool) {
	fg = p.Foreground
	if !st.paintOK {
		return ui.Transparent, fg, false
	}
	bg, ok = hdtColorOf(p, st.paintBg, ui.Transparent)
	// A dark grey painted under the light theme is the panel codex shades
	// when it guesses the terminal is dark: drawn as the light panel, as the
	// runs on it are, never a whole dark screen around dark text. A full-screen
	// dark TUI that colors its own text (Grok Build, OpenCode) keeps its canvas.
	if !st.paintOwn {
		if panel := hdtLightPanel(p, herdr.AnsiStyle{}, st.paintBg, bg); panel != bg {
			return panel, fg, ok
		}
	}
	if st.paintFg.Set() {
		fg, _ = hdtColorOf(p, st.paintFg, p.Foreground)
	}
	return bg, fg, ok
}

func (st *hdtScreenState) close() {
	st.feed.Close()
	if st.cancelHistories != nil {
		st.cancelHistories()
	}
}

func (a *App) hdtScreenFor(pane *hdtPane) *hdtScreenState {
	s := a.hdt()
	key := pane.HostID + "|" + pane.ID
	st := s.screens[key]
	if st == nil || st.backend != pane.Backend {
		if st != nil {
			st.close()
		}
		st = &hdtScreenState{backend: pane.Backend, paneID: pane.ID, top: hdtPadTop, pinned: true, keepFromBottom: -1, cache: map[string]*hdtRow{}}
		ctx, cancel := context.WithCancel(context.Background())
		_ = ctx
		st.cancelHistories = cancel
		w := &st.working
		st.feed = herdr.NewScreenFeed(pane.Backend, pane.ID, w.Load, func() { a.hdtScreenCame(st) })
		s.screens[key] = st
	}
	st.seen = s.gen
	st.working.Store(pane.working())
	a.hdtStartSweep()
	return st
}

// hdtSend queues input for the pane: like goes with like, one call after
// another in the order pressed.
func (a *App) hdtSend(st *hdtScreenState, next herdr.TerminalInput) {
	st.history = nil
	st.pinned = true
	st.ga1Input() // ga1
	st.sel = hdtSel{}
	st.qmu.Lock()
	if n := len(st.queue); n > 0 {
		last := &st.queue[n-1]
		switch {
		case last.Keys == nil && next.Keys == nil:
			last.Text += next.Text
			next = herdr.TerminalInput{}
		case last.Keys != nil && next.Keys != nil:
			last.Keys = append(last.Keys, next.Keys...)
			next = herdr.TerminalInput{}
		}
	}
	if next.Keys != nil || next.Text != "" {
		st.queue = append(st.queue, next)
	}
	if st.sending {
		st.qmu.Unlock()
		return
	}
	st.sending = true
	st.qmu.Unlock()
	b, id := st.backend, st.paneID
	go func() {
		for {
			st.qmu.Lock()
			if len(st.queue) == 0 {
				st.sending = false
				st.qmu.Unlock()
				return
			}
			item := st.queue[0]
			st.queue = st.queue[1:]
			st.qmu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if item.Keys != nil {
				_ = b.SendKeys(ctx, id, item.Keys)
			} else {
				_ = b.SendText(ctx, id, item.Text)
			}
			cancel()
			st.feed.Wake() // n3b: what was typed shows without the poll's wait
		}
	}()
}

// hdtLoadHistory reads the lines above the screen; at the top of what it
// read, it reads again asking for more, while there is more.
func (a *App) hdtLoadHistory(st *hdtScreenState) {
	if st.loadingHistory {
		return
	}
	lines := herdr.HistoryLines
	if st.history != nil {
		if !st.historyFull {
			return
		}
		if lines = herdr.HistoryNext(st.historyLines); lines == 0 {
			return
		}
	}
	st.loadingHistory = true
	b, id, shown := st.backend, st.paneID, st.rawLines
	ver := st.feed.State().Version
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		text, ok, full := b.ReadHistory(ctx, id, shown, lines)
		cancel()
		a.update(func() {
			st.historyRead(text, ok, full, lines, ver)
		})
	}()
}

// historyRead takes what a read of lines lines gave, the screen at ver as
// it began.
func (st *hdtScreenState) historyRead(text string, ok, full bool, lines int, ver uint64) {
	st.loadingHistory = false
	over := st.overTop
	st.overTop = 0
	if !ok {
		return
	}
	if st.history != nil && len(text) <= len(*st.history) {
		st.historyFull = false // no more came back
		return
	}
	// What was scrolled during the read counts: the view sat at the top
	// through it, a flick's worth lost (Discord: xiaoyumuxi). At most a page
	// of it, so the lines it left stay in sight.
	st.keepFromBottom = st.contentH - st.scrollY - max(over, -0.8*st.viewH)
	if over < 0 {
		st.pinned = false
	}
	st.history = &text
	st.historyLines, st.historyFull, st.historyVer, st.historyAtEnd = lines, full, ver, false
}

func (a *App) hdtSetSize(v float32) {
	s := a.hdt()
	s.size = hdtClamp(float32(math.Round(float64(v))), hdtSizeMin, n3bSizeMax)
	artPrefSet(hdtPrefSize, s.size)
}

// hdtMainAnimating reports whether enclosing window chrome beside the main
// pane is mid-transition, so a screen in main defers PTY resizes until the
// settled width lands instead of emitting a SIGWINCH storm per frame.
func (a *App) hdtMainAnimating() bool {
	return a.paneChromeAnimating()
}

// hdtScreen is the pane's screen in the main area, filling what it is given.
func (a *App) hdtScreen(c *ui.Context, p *theme.Palette, pane *hdtPane) {
	a.hdtScreenIn(c, p, pane, false)
}

// hdtScreenIn is hdtScreen; inDock marks a screen laid out inside the dock's
// fixed settled-width content slot, where outer clip animations do not slide
// the screen's own width frame by frame.
func (a *App) hdtScreenIn(c *ui.Context, p *theme.Palette, pane *hdtPane, inDock bool) {
	s := a.hdt()
	st := a.hdtScreenFor(pane)
	if st.topReached {
		st.topReached = false
		a.hdtLoadHistory(st)
	}
	fs := st.feed.State()
	st.n3bHistoryFollows(fs) // the bottom of the view is the live screen
	ui.Box(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		g := ui.Box(c).Grow(1).Fill().MinWidth(0).MinHeight(0).Focusable().FocusRing(false).Cursor(ui.CursorText).
			Label(i18n.T("herdr.screen.terminalInput", "Terminal input"))
		b := g.LayoutBounds()
		if b.W <= 0 || b.H <= 0 {
			if st.hadSize {
				st.remounted = true
			}
		}
		// The layout follows the last frame's size, as the ResizeObserver;
		// g.Draw invalidates once whenever the newly laid-out box differs so
		// mount, sidebar toggle/drag, and window resizes never leave a stale
		// width or clipped columns behind.
		face := a.n3bFace()
		fontSize := a.n3bSize(s)
		cell := hdtCell(face.family)
		viewport := b.W - hdtViewInset - z6cbGutterW() // z6: the stable gutter
		columns := fs.Cols
		if columns <= 0 {
			columns = max(fs.Widest, 80)
		}
		fitSize := fontSize
		windowColumns := columns
		if viewport > 0 {
			fitSize = hdtClamp(viewport/(float32(columns)*cell), hdtFitMin, hdtSizeMax)
			if wc := hdtGridCols(viewport, fontSize, cell); wc > 0 {
				windowColumns = wc
			} else {
				windowColumns = max(1, int(math.Floor(float64(viewport/(fontSize*cell)))))
			}
		}
		shownSize := fontSize
		if s.mode == "fit" {
			shownSize = fitSize
		}
		// The pane takes the grid this view holds (herdr-core keeps it there
		// while the view is open), so its last row is in view. Wait for
		// sidebar/dock slide animations to settle before sending PTY resizes.
		animating := !inDock && a.hdtMainAnimating()
		switch {
		case animating:
			st.wasAnimating = true
		case st.wasAnimating:
			st.wasAnimating = false
			// b is still the last animating frame's width; request one more
			// frame to read the settled box and send a single clean resize.
			c.Invalidate()
		default:
			if cols, rows := hdtGrid(viewport, b.H, fontSize, cell, c.DeviceScale(), s.mode == "fit"); cols > 0 && rows > 0 {
				st.feed.SetSize(cols, rows)
				if st.remounted {
					st.remounted = false
					st.feed.ClaimSize()
				}
				st.hadSize = true
			}
		}
		shown := fs.Text
		if st.history != nil {
			shown = *st.history
		}
		lay := hdtLay{mode: s.mode, columns: columns, windowColumns: windowColumns, family: face.family, size: shownSize, dpr: c.DeviceScale()} // ga1
		st.lay(lay, shown, fs)
		m := st.metrics
		st.contentH = hdtPadTop + float32(len(st.rows))*m.lh + hdtPadBottom
		st.top = hdtPadTop
		// A pane shorter than the view (the old herdr's panes keep the size
		// of herdr's own window) sits at the bottom, as a terminal's last
		// rows do: the program's input box and status line are where the
		// view ends, the room left over above them. The grid's blank last
		// rows, which the read leaves out, count as rows.
		if len(st.rows) > 0 {
			grid := hdtPadTop + float32(len(st.rows)+max(0, fs.Rows-st.rawLines))*m.lh + hdtPadBottom
			if gap := b.H - grid; gap > 0 {
				st.top += gap
				st.contentH = b.H
			}
		}
		st.maxY = max(0, st.contentH-b.H)
		st.maxX = 0
		if s.mode == "original" {
			st.maxX = max(0, st.contentW+2*hdtPadX-(b.W-z6cbGutterW()))
		}
		switch {
		case st.keepFromBottom >= 0:
			st.scrollY = st.contentH - st.keepFromBottom
			st.keepFromBottom = -1
		case st.ga1Follow(b.H): // ga1: what a key changed, not the bottom
		case st.pinned:
			st.scrollY = st.maxY
		}
		st.n3bClampY() // n3b: a redraw can pin the view, never unpin it
		st.scrollX = hdtClamp(st.scrollX, 0, st.maxX)
		st.viewW, st.viewH = b.W, b.H
		st.z6cbTick(c) // z6: a held arrow or track repeats
		st.hovered = g.Hovered()
		if !st.hovered {
			st.barS.hover = false
		}

		if st.focusReq {
			st.focusReq = false
			g.Focus()
		}
		if st.copyReq {
			st.copyReq = false
			if t := st.selText(); t != "" {
				c.WriteClipboard(t)
			}
			if st.copyClear {
				st.copyClear = false
				st.sel = hdtSel{}
			}
		}
		if st.pasteReq {
			st.pasteReq = false
			// n3b: a pasted file or image goes up, its path pasted.
			if t := c.ReadClipboard(); !a.n3bPasteFiles(c, st) && t != "" {
				a.hdtSend(st, herdr.TerminalInput{Text: herdr.PastedText(t)})
			}
		}
		if g.Focused() && !st.focused {
			st.feed.ClaimSize() // the size is this view's again after another viewer's
		}
		st.focused = g.Focused()
		// The input method composes at the terminal's cursor, where the
		// program puts what is typed: its candidate window and the
		// composing text sat at the view's bottom left, or where it was
		// last clicked, a line or the screen away from the cursor (X:
		// @soidasoidakenvx, a Chinese IME on Windows).
		caret := ui.Rect{X: hdtPadX, Y: b.H - 9.75 - 20, W: 1, H: 20}
		cur, atCursor := st.cursorCaret(b.H)
		switch {
		case atCursor:
			caret = cur
		case st.clicked:
			caret = ui.Rect{X: st.clickAt.X, Y: st.clickAt.Y - m.lh/2, W: 1, H: m.lh}
		}
		g.TextCaret(caret)
		st.built = hdtBuilt{services: c.Services(), lay: lay, fs: fs, rows: len(st.rows), rawLines: st.rawLines, contentW: st.contentW, caret: cur, atCursor: atCursor}
		// Escape is the program's. The window handles a bare Escape as a
		// Shortcut (view.go closes the palette, a menu, a mode with it),
		// and a key the window claims goes to the shortcut before
		// HandleInput sees it, so the focused screen claims Escape as its
		// own shortcut: the innermost element around the focus gets it.
		if g.Shortcut(0, ui.KeyEscape) && st.composing == "" {
			a.hdtSend(st, herdr.TerminalInput{Keys: []string{"esc"}})
		}
		// Ctrl+L, the shell's clear, likewise: the window's Focus Input
		// takes it on Windows and Linux.
		if g.Shortcut(ui.Ctrl, ui.KeyL) && st.composing == "" {
			a.hdtScreenInput(st, pane, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyL, Mods: ui.Ctrl, Time: c.Now()})
		}
		// F5 likewise, which runs a cut-off turn again (retry_key.go).
		if k, ok := a.retryTurnFnKey(); ok && g.Shortcut(0, k) && st.composing == "" {
			a.hdtScreenInput(st, pane, ui.InputEvent{Kind: ui.InputKeyDown, Key: k, Time: c.Now()})
		}
		st.appMouse, st.cellW, st.mouseCols, st.mouseRows = nil, shownSize*cell, columns, fs.Rows
		if st.history == nil && !(s.mode == "reflow" && windowColumns < columns) {
			st.appMouse = fs.Mouse
		}
		g.HandleInput(func(ev ui.InputEvent) bool { return a.hdtScreenInput(st, pane, ev) })
		g.ContextMenu(func(m *ui.Menu) {
			// A program that asked for the mouse (a coding agent's TUI) takes a
			// plain drag, so nothing gets selected and Copy stays off: say how
			// to select, and Select All copies without dragging; Windows and
			// Linux have no Edit menu, and Ctrl+A is the program's (Discord:
			// aicetwo31).
			if st.sel.empty() && st.appMouse != nil {
				m.Item(i18n.T("herdr.screen.shiftDrag", "The program has the mouse: hold Shift and drag to select")).Disabled(true)
			}
			if m.Item(i18n.T("herdr.screen.copy", "Copy")).Disabled(st.sel.empty()).Chosen() {
				st.copyReq, st.copyClear = true, hdtCtrlCopies
			}
			if m.Item(i18n.T("herdr.screen.selectAll", "Select All")).Disabled(len(st.rows) == 0).Chosen() {
				if n := len(st.rows); n > 0 {
					st.sel = hdtSel{on: true, a: [2]int{0, 0}, b: [2]int{n - 1, len(st.rows[n-1].text)}}
				}
			}
			if m.Item(i18n.T("herdr.screen.paste", "Paste")).Chosen() {
				st.pasteReq, st.focusReq = true, true
			}
			m.Separator()
			if m.Item(i18n.T("herdr.screen.rightClickToApp", "Send right-clicks to the program")).Checked(s.rightToApp).Chosen() {
				s.rightToApp = !s.rightToApp
				artPrefSet(hdtPrefRight, s.rightToApp)
			}
		})
		look := a.n3bLookOf(st, face)
		a.n3bDrop(g, st)
		services := c.Services()
		g.Draw(func(pt *ui.Painter, r ui.Rect) {
			if !animating && r.W > 0 && r.H > 0 && (math.Abs(float64(r.W-b.W)) > 0.5 || math.Abs(float64(r.H-b.H)) > 0.5) {
				services.Invalidate()
			}
			pt.Live() // a new screen is painted as it comes (paintNew)
			paintBg, paintFg, painted := st.paintColors(p)
			if painted {
				pt.Fill(r, paintBg, 0) // the scroller's own background: under its padding and gutter too
			}
			pt.Clip(ui.Rect{X: r.X, Y: r.Y, W: r.W - z6cbGutterW(), H: r.H}, 0, func() { // z6: not under the gutter
				hdtPaintOn(pt, p, paintFg, st.rows, st.metrics, r.X+hdtPadX-st.scrollX, r.Y+st.top-st.scrollY, r, st.sel, look.at(pt))
			})
			hdtPaintBar(pt, p, st, r)
		})
		if shown == "" && !fs.Arrived {
			g.Children(func() {
				ui.Text(c, i18n.T("herdr.screen.loading", "Reading the screen…")).FontSize(12.5).LineHeight(1.5).
					TextColor(p.MutedForeground).FillWidth().TextAlign(ui.Center).Margin(32.5, 0, 0, 0)
			})
		}

		a.hdtScreenControls(c, p, s, shownSize)
		a.n3bUploadPill(c, p, st)
		if st.composing != "" {
			x, y := float32(hdtPadX), float32(-1)
			switch {
			case atCursor:
				x, y = cur.X, cur.Y+cur.H+4
			case st.clicked:
				x, y = st.clickAt.X, st.clickAt.Y+m.lh/2+4
			}
			box := ui.Box(c).Absolute().Left(x).MaxWidthPercent(60).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).
				Padding(4, 8)
			if y >= 0 {
				box.Top(y)
			} else {
				box.Bottom(9.75)
			}
			hdtShadowSm(box).Children(func() {
				ui.Text(c, st.composing).Font(theme.FontMono).FontSize(13).LineHeight(20.0 / 13).TextColor(p.Foreground).Underline()
			})
		}
	})
}

// hdtScreenControls is the size and width pill at the top right.
func (a *App) hdtScreenControls(c *ui.Context, p *theme.Palette, s *hdtState, shownSize float32) {
	fit := s.mode == "fit"
	pill := ui.Row(c).Absolute().Top(hdtCtlTop).Right(hdtPadX).AlignItems(ui.Center).Gap(3.25).Radius(999).
		Border(1, p.Border.Alpha(0.7)).Background(p.Background.Alpha(0.9)).Padding(1.625)
	hdtShadowSm(pill).Children(func() {
		if hdtGhost(c, hdtIconMinus, 19.5, 9.75, 999, p.Foreground, p.Foreground, p.Muted, i18n.T("herdr.screen.smaller", "Smaller text"), fit).Clicked() {
			a.hdtSetSize(shownSize - 1)
		}
		// The size as Settings → Terminal gives it, in pixels, on one line: in a
		// wider face "16 pt" broke between its number and its unit.
		ui.Text(c, itoa(int(math.Round(float64(shownSize))))+"px").MinWidth(29.25).Shrink(0).NoWrap().TextAlign(ui.Center).FontSize(11).LineHeight(16.0 / 11).
			FontFeatures("tnum").TextColor(p.MutedForeground)
		if hdtGhost(c, hdtIconPlus, 19.5, 9.75, 999, p.Foreground, p.Foreground, p.Muted, i18n.T("herdr.screen.larger", "Larger text"), fit).Clicked() {
			a.hdtSetSize(shownSize + 1)
		}
		icon := hdtIconWrapText
		switch s.mode {
		case "original":
			icon = hdtIconArrowLeftRight
		case "fit":
			icon = hdtIconShrink
		}
		trig := z6Title(c, p, hdtGhost(c, icon, 19.5, 11.375, 999, p.Foreground, p.Foreground, p.Muted, i18n.T("herdr.screen.width", "Screen width"), false), i18n.T("herdr.screen.width", "Screen width"))
		if trig.Clicked() {
			s.modeOpen = !s.modeOpen
		}
		hdtPopover(c, p, trig, &s.modeOpen, &s.modePres, 156, 3.25, true, func(panel ui.Element) {
			ui.Column(c).FillWidth().Children(func() {
				for _, md := range [...]struct {
					mode  string
					icon  *ui.SVG
					label string
				}{
					{"reflow", hdtIconWrapText, i18n.T("herdr.screen.reflow", "Wrap to window")},
					{"original", hdtIconArrowLeftRight, i18n.T("herdr.screen.original", "Original width")},
					{"fit", hdtIconShrink, i18n.T("herdr.screen.fit", "Shrink to fit")},
				} {
					cur := s.mode == md.mode
					row := hdtMenuRow(c.Key(md.mode), p, md.icon, md.label, func() {
						if cur {
							ui.Box(c).Size(4.875, 4.875).Radius(999).Background(p.Primary).Shrink(0)
						}
					})
					if row.Clicked() {
						s.mode = md.mode
						artPrefSet(hdtPrefMode, md.mode)
					}
				}
			})
		})
	})
}

// selText is the selection's text.
//
// z6: as Chromium copies origin's rows (white-space: pre divs, an empty
// row an empty div; z6-out/copy): the text as drawn, trailing spaces
// kept, and a line break leaving each row unless the last character
// copied is one already (or none was), so a run of empty rows copies
// one "\n": "abc", "", "def" from b to e is "bc\nde".
func (st *hdtScreenState) selText() string {
	if st.sel.empty() {
		return ""
	}
	r0, c0, r1, c1 := st.sel.ordered()
	return z6SelText(st.rows, r0, c0, r1, c1)
}

// pos is the row and rune under a point of the element.
func (st *hdtScreenState) pos(x, y float32) [2]int {
	m := st.metrics
	if len(st.rows) == 0 || m.lh <= 0 {
		return [2]int{0, 0}
	}
	cy := y + st.scrollY - st.top
	r := int(math.Floor(float64(cy / m.lh)))
	if r < 0 {
		return [2]int{0, 0}
	}
	if r >= len(st.rows) {
		return [2]int{len(st.rows) - 1, len(st.rows[len(st.rows)-1].text)}
	}
	return [2]int{r, st.rows[r].at(x + st.scrollX - hdtPadX)}
}

// hdtCtrlCopies has Ctrl take the clipboard keys, as Windows Terminal
// does, on Windows and Linux: Ctrl+C copies a selection, and lets go of
// it, instead of reaching the program (a coding agent clears its input
// with ^C), and is ^C again without one; Ctrl+Shift+C copies and
// Ctrl+Shift+V pastes. On macOS Command+C and Command+V come from the
// Edit menu (InputCommand), and Ctrl+C is always ^C.
var hdtCtrlCopies = runtime.GOOS != "darwin"

// clipKey takes a clipboard key of hdtCtrlCopies.
func (st *hdtScreenState) clipKey(ev ui.InputEvent) bool {
	if !hdtCtrlCopies {
		return false
	}
	key := ev.Key
	if key == ui.KeyUnknown {
		key = ev.PhysicalKey // a non-Latin layout: the key where C and V are
	}
	switch mods := ev.Mods & (ui.Ctrl | ui.Shift | ui.Alt | ui.Super); {
	case key == ui.KeyC && (mods == ui.Ctrl && !st.sel.empty() || mods == ui.Ctrl|ui.Shift):
		if !st.sel.empty() {
			st.copyReq, st.copyClear = true, true
		}
		return true
	case key == ui.KeyV && mods == ui.Ctrl|ui.Shift:
		st.pasteReq = true
		return true
	}
	return false
}

// hdtScreenInput is the screen's keyboard, pointer and wheel.
func (a *App) hdtScreenInput(st *hdtScreenState, pane *hdtPane, ev ui.InputEvent) bool {
	s := a.hdt()
	if !ev.Time.IsZero() {
		st.now = ev.Time
	}
	switch ev.Kind {
	case ui.InputKeyDown:
		mods := ev.Mods
		if mods&ui.Super != 0 && mods&(ui.Ctrl|ui.Alt) == 0 && s.mode != "fit" {
			switch ev.Key {
			case ui.KeyEqual:
				a.hdtSetSize(a.n3bSize(s) + 1)
				return true
			case ui.KeyMinus:
				a.hdtSetSize(a.n3bSize(s) - 1)
				return true
			case ui.Key0:
				a.n3bResetSize() // back to Settings → Terminal's size
				return true
			}
		}
		if st.composing != "" {
			return false
		}
		if st.clipKey(ev) {
			return true
		}
		if a.n3bPageKey(st, pane, ev) {
			return true
		}
		out := herdr.TerminalKeyInput(hdtDOMKey(ev))
		if out == nil {
			return false
		}
		a.hdtSend(st, *out)
		return true
	case ui.InputText:
		st.composing = ""
		if ev.Text == "" {
			return false
		}
		a.hdtSend(st, herdr.TerminalInput{Text: ev.Text})
		return true
	case ui.InputCompose:
		st.composing = ev.Text
		return true
	case ui.InputCommand:
		switch ev.Text {
		case "copy":
			if st.sel.empty() {
				return false
			}
			st.copyReq = true
			return true
		case "paste", "pasteAndMatchStyle":
			st.pasteReq = true
			return true
		case "selectAll":
			if n := len(st.rows); n > 0 {
				st.sel = hdtSel{on: true, a: [2]int{0, 0}, b: [2]int{n - 1, len(st.rows[n-1].text)}}
			}
			return true
		}
		return false
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return a.hdtMouseDown(st, ev)
		}
		if z6Classic() && st.z6cbPress(ev.X, ev.Y) || st.barPress(ev.X, ev.Y) { // z6: the classic bar
			return true
		}
		if a.hdtMouseDown(st, ev) {
			return true
		}
		st.clickAt, st.clicked = ui.Point{X: ev.X, Y: ev.Y}, true
		st.selectAt(ev.X, ev.Y, ev.Clicks)
		return true
	case ui.InputPointerMove:
		st.z6cb.at = ui.Point{X: ev.X, Y: ev.Y} // z6: the classic bar's hover
		if st.barS.dragging {
			st.barDrag(ev.Y)
			return true
		}
		if ev.Button < 0 {
			st.hoverBar(ev.X)
		}
		if a.hdtMouseMove(st, ev) {
			return true
		}
		if !st.sel.dragging {
			return false
		}
		st.selectTo(ev.X, ev.Y)
		return true
	case ui.InputPointerUp:
		if st.z6cbRelease() { // z6
			return true
		}
		if st.barS.dragging {
			st.barS.dragging = false
			st.hoverBar(ev.X)
			return true
		}
		if st.mouseHeld {
			a.hdtMouseReport(st, herdr.MouseRelease, st.mouseBtn, ev, false)
			st.mouseHeld = false
			return true
		}
		if !st.sel.dragging {
			return false
		}
		st.sel.dragging = false
		// A click types into the screen, unless it selected text to copy.
		if st.sel.a == st.sel.b {
			st.sel = hdtSel{}
			st.focusReq = true
		} else if a.copiesOnSelect() {
			st.copyReq, st.copyClear = true, false
		}
		return true
	case ui.InputScroll:
		// A mouse wheel's notch scrolls three lines, as in a terminal
		// (Ghostty, iTerm, mygo's own): its DIPs (40 on macOS, 100 on
		// Windows) made one wheel report to a full-screen agent, a line,
		// so a mouse could hardly scroll Claude Code (Discord: INNOKSADK).
		dy, notch := hdtWheelDY(ev, st.metrics.lh, runtime.GOOS)
		ev.DY = dy
		atTop := st.scrollY <= 0
		atBottom := st.maxY-st.scrollY < 2
		// A program that asked for the mouse with no lines above its screen
		// (a full-screen TUI: agy, vim, htop) takes the wheel as in any
		// terminal, at the pointer's cell; loading history there showed
		// nothing, so a trackpad could not scroll it at all.
		sb := st.scrollback(pane)
		tracked := st.wheelTracked(sb)
		if (tracked || herdr.WheelGoesToApp(pane.Agent, sb)) && st.history == nil {
			edge := (ev.DY < 0 && atTop) || (ev.DY > 0 && atBottom)
			if edge {
				st.wheelRest += notch
				n := int(st.wheelRest / herdr.WheelNotchPx)
				if n != 0 {
					st.wheelRest -= float32(n) * herdr.WheelNotchPx
					if tracked {
						a.hdtWheelReport(st, n, ev)
					} else {
						a.hdtSend(st, herdr.TerminalInput{Text: herdr.WheelInput(n)})
					}
				}
				return true
			}
		} else if ev.DY < 0 && atTop {
			a.hdtLoadHistory(st)
		} else if ev.DY > 0 && st.history != nil && atBottom {
			st.history = nil
			st.pinned = true
			return true
		}
		to := st.scrollY + st.overTop + ev.DY
		st.scrollY = hdtClamp(to, 0, st.maxY)
		st.scrollX = hdtClamp(st.scrollX+ev.DX, 0, st.maxX)
		st.scrolled()
		if st.scrollY <= 0 && ev.DY < 0 {
			a.hdtLoadHistory(st)
		}
		st.overTop = 0
		if st.loadingHistory {
			st.overTop = min(0, to)
		}
		return true
	}
	return false
}

// MARK: - The program's mouse

// hdtMouseButton is the report's button of mygo's (0 primary, 1
// secondary, 2 middle): 0 left, 1 middle, 2 right.
func hdtMouseButton(b int) int {
	switch b {
	case 1:
		return 2
	case 2:
		return 1
	}
	return b
}

// takesMouse says whether the program takes a press with mods: it asked
// for the mouse and neither Shift nor Option is held, which select text
// instead, as in Terminal.app and iTerm2.
func (st *hdtScreenState) takesMouse(mods ui.Modifiers) bool {
	return st.appMouse != nil && mods&(ui.Shift|ui.Alt) == 0
}

// mouseCell is the 1-based cell of the program's screen under x, y.
func (st *hdtScreenState) mouseCell(x, y float32) (col, row int, ok bool) {
	if st.cellW <= 0 || st.metrics.lh <= 0 {
		return 0, 0, false
	}
	col = int(math.Floor(float64((x+st.scrollX-hdtPadX)/st.cellW))) + 1
	row = int(math.Floor(float64((y+st.scrollY-st.top)/st.metrics.lh))) + 1
	if col < 1 || row < 1 {
		return 0, 0, false
	}
	if st.mouseCols > 0 {
		col = min(col, st.mouseCols)
	}
	if st.mouseRows > 0 {
		row = min(row, st.mouseRows)
	}
	return col, row, true
}

// hdtMouseReport sends the program the report of ev; a move within the
// cell last reported sends nothing (dedup).
func (a *App) hdtMouseReport(st *hdtScreenState, kind herdr.MouseEvent, button int, ev ui.InputEvent, dedup bool) {
	if st.appMouse == nil {
		return
	}
	col, row, ok := st.mouseCell(ev.X, ev.Y)
	if !ok {
		return
	}
	at := [2]int{col, row}
	if dedup && at == st.mouseAt {
		return
	}
	st.mouseAt = at
	mods := herdr.MouseMods{Shift: ev.Mods&ui.Shift != 0, Alt: ev.Mods&ui.Alt != 0, Ctrl: ev.Mods&ui.Ctrl != 0}
	if b := herdr.MouseInput(*st.appMouse, kind, button, col, row, mods); b != "" {
		a.hdtSend(st, herdr.TerminalInput{Text: b})
	}
}

// hdtWheelReport sends the program n wheel notches (up for a negative n,
// at most 10) at the pointer's cell, in the encoding it asked for.
func (a *App) hdtWheelReport(st *hdtScreenState, n int, ev ui.InputEvent) {
	if st.appMouse == nil {
		return
	}
	col, row, ok := st.mouseCell(ev.X, ev.Y)
	if !ok { // over the padding: the top-left cell
		col, row = 1, 1
	}
	mods := herdr.MouseMods{Shift: ev.Mods&ui.Shift != 0, Alt: ev.Mods&ui.Alt != 0, Ctrl: ev.Mods&ui.Ctrl != 0}
	if b := hdtWheelText(*st.appMouse, n, col, row, mods); b != "" {
		a.hdtSend(st, herdr.TerminalInput{Text: b})
	}
}

// scrollback is the lines herdr keeps above the pane's screen (nil
// unknown). herdr-core reports none, but says when a full-screen app has
// the alternate screen, which has none above it: without that, omp's and
// pi's wheel over another computer's herdr-core loaded the main screen's
// old history, a page the app's view never shows (X: @Orz_C).
func (st *hdtScreenState) scrollback(pane *hdtPane) *int {
	return hdtScrollback(pane.Scrollback, st.feed != nil && st.feed.State().Alt)
}

func hdtScrollback(reported *int, alt bool) *int {
	if reported == nil && alt {
		zero := 0
		return &zero
	}
	return reported
}

// wheelTracked says whether the wheel goes to the program as mouse
// reports: it asked for the mouse and herdr keeps no lines above its screen.
func (st *hdtScreenState) wheelTracked(scrollback *int) bool {
	return st.appMouse != nil && scrollback != nil && *scrollback == 0
}

// hdtWheelText is n wheel notches (up for a negative n, at most 10) at a
// cell, as m's program asked for them.
func hdtWheelText(m herdr.TerminalMouse, n, col, row int, mods herdr.MouseMods) string {
	btn := 65
	if n < 0 {
		btn, n = 64, -n
	}
	return strings.Repeat(herdr.MouseInput(m, herdr.MousePress, btn, col, row, mods), min(n, 10))
}

// hdtMouseDown gives a press to a program that takes the mouse (a TUI's
// buttons, gitpane's divider): a right one only with "Send right-clicks
// to the program" on, else it opens the menu. True when it took it, with
// the moves and the release that follow.
func (a *App) hdtMouseDown(st *hdtScreenState, ev ui.InputEvent) bool {
	if !st.takesMouse(ev.Mods) || ev.Button == 1 && !a.hdt().rightToApp || ev.Button > 2 {
		return false
	}
	b := hdtMouseButton(ev.Button)
	st.sel = hdtSel{}
	st.focusReq = true
	st.mouseHeld, st.mouseBtn, st.mouseAt = true, b, [2]int{}
	a.hdtMouseReport(st, herdr.MousePress, b, ev, false)
	return true
}

// hdtMouseMove reports a move to the program: a drag with the button the
// program took, or a hover to one that tracks all motion.
func (a *App) hdtMouseMove(st *hdtScreenState, ev ui.InputEvent) bool {
	if st.mouseHeld {
		a.hdtMouseReport(st, herdr.MouseMove, st.mouseBtn, ev, true)
		return true
	}
	if ev.Button < 0 && !st.sel.dragging && st.appMouse != nil && st.appMouse.Tracking == "any" && st.takesMouse(ev.Mods) {
		a.hdtMouseReport(st, herdr.MouseMove, -1, ev, true)
	}
	return false
}

// MARK: - Pieces H2's pane uses

// hdtTerminalTextIn is ANSI text in a face, one row per line
// (origin TerminalText); n3b: in Settings → Terminal's face (n3bTerminalText).
func hdtTerminalTextIn(c *ui.Context, p *theme.Palette, text, family string, size float32) {
	t := hdtTexts.get(text, family, size)
	m := hdtMetricsFor(family, size, c.DeviceScale()) // ga1
	rows := t.rows
	ui.Box(c).Size(t.w, float32(len(rows))*m.lh).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		hdtPaint(pt, p, rows, m, r.X, r.Y, pt.Visible(), hdtSel{}, n3bLook{})
	})
}

// hdtTextCache keeps the shaped rows of static texts.
type hdtTextCache struct {
	mu    sync.Mutex
	frame uint64
	rows  map[string]*hdtRow
	texts map[string]*hdtText
}

type hdtText struct {
	rows []*hdtRow
	w    float32
	seen uint64
}

var hdtTexts = &hdtTextCache{rows: map[string]*hdtRow{}, texts: map[string]*hdtText{}}

func (tc *hdtTextCache) get(text, family string, size float32) *hdtText {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tc.frame++
	key := family + "\x00" + itoa(int(size*100)) + "\x00" + text
	t := tc.texts[key]
	if t == nil {
		t = &hdtText{rows: hdtRows(tc.rows, text, family, size, tc.frame, nil)}
		for _, r := range t.rows {
			t.w = max(t.w, r.w)
		}
		tc.texts[key] = t
	}
	t.seen = tc.frame
	// Forget what has not been shown for a long while.
	if len(tc.texts) > 256 {
		for k, v := range tc.texts {
			if tc.frame-v.seen > 4096 {
				delete(tc.texts, k)
			}
		}
		live := map[*hdtRow]bool{}
		for _, v := range tc.texts {
			for _, r := range v.rows {
				live[r] = true
			}
		}
		for k, r := range tc.rows {
			if !live[r] {
				delete(tc.rows, k)
			}
		}
	}
	return t
}

// hdtKeys are the keys a terminal agent needs that a composer can't type.
var hdtKeys = [...]struct {
	label string
	key   string
}{
	{"esc", "esc"}, {"⌃C", "ctrl+c"}, {"⇧⇥", "shift+tab"}, {"⇥", "tab"}, {"↑", "up"},
	{"↓", "down"}, {"←", "left"}, {"→", "right"}, {"⏎", "enter"}, {"⌫", "backspace"},
}

// hdtKeyStrip is origin KeyStrip: a row of round key buttons.
func hdtKeyStrip(c *ui.Context, p *theme.Palette, send func(keys ...string)) {
	ui.Row(c).Gap(4.875).Padding(1.625).Children(func() {
		for _, k := range hdtKeys {
			b := ui.ButtonBase(c).MinWidth(38).Shrink(0).Radius(999).Border(1, p.Border.Alpha(0.7)).Background(p.Background).
				Padding(3.25, 9.75).Justify(ui.Center).Label(k.label).Key(k.key)
			if b.Hovered() {
				b.Background(p.Muted)
			}
			to := float32(1)
			if b.Pressed() {
				to = 0.94
			}
			sc := b.AnimateWith(hdtPressKey{}, to, hoverDuration, cssEase)
			b.Scale(sc, sc).Transition(colorFade(hoverDuration)).Children(func() {
				ui.Text(c, k.label).Font(theme.FontMono).FontSize(12).FontWeight(500).LineHeight(16.0 / 12).TextColor(p.Foreground)
			})
			if b.Clicked() {
				send(k.key)
			}
		}
	})
}

type hdtPressKey struct{}

// hdtKeysToggle is the round "keys" toggle beside a composer; true when
// clicked.
func hdtKeysToggle(c *ui.Context, p *theme.Palette, on bool) bool {
	return hdtKeysToggleSized(c, p, on, 29.25)
}

// hdtKeysToggleSized is hdtKeysToggle at size (the herdr composer's
// density makes its icon buttons 22.75).
func hdtKeysToggleSized(c *ui.Context, p *theme.Palette, on bool, size float32) bool {
	label := i18n.T("herdr.screen.showKeys", "Show keys")
	if on {
		label = i18n.T("herdr.screen.hideKeys", "Hide keys")
	}
	b := ui.ButtonBase(c).Size(size, size).Radius(999).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(label)
	szTitleTip(c, p, b, label) // z6: title=, the system tooltip
	fg := p.Foreground
	switch {
	case on && b.Hovered():
		b.Background(p.Primary.Alpha(0.9))
		fg = p.PrimaryForeground
	case on:
		b.Background(p.Primary)
		fg = p.PrimaryForeground
	case b.Hovered():
		b.Background(p.Muted)
	}
	b.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Icon(c, hdtIconCommand).Size(13, 13).TextColor(fg)
	})
	return b.Clicked()
}

// hdtWheelLines is the lines a mouse wheel's notch scrolls.
const hdtWheelLines = 3

// hdtWheelDY turns a scroll event's DY into the DIPs the view scrolls and
// the wheel's DIPs toward reports to the app (herdr.WheelNotchPx each): a
// touchpad's as they come and a report for each line of them, as the dock's
// terminal does (one for every 40 DIPs was less than half the way the
// fingers went; Discord: xiaoyumuxi), a mouse's notch three lines and three
// reports.
// A notch is 40 DIPs on macOS, 100 on Windows (its default 3 lines) and
// 53 on Linux, as mygo's terminal reads them.
func hdtWheelDY(ev ui.InputEvent, lineH float32, goos string) (view, notch float32) {
	if lineH <= 0 {
		lineH = 17
	}
	if ev.Precise || ev.DY == 0 {
		return ev.DY, ev.DY / lineH * herdr.WheelNotchPx
	}
	per := float32(40)
	switch goos {
	case "windows":
		per = 100
	case "linux":
		per = 53
	}
	lines := ev.DY / per * hdtWheelLines
	return lines * lineH, lines * herdr.WheelNotchPx
}

// cursorCaret is the terminal cursor's cell in the view's coordinates, for
// the input method: false when the screen shows no cursor (history, a
// program that hides it) or it is scrolled out of a view h tall.
func (st *hdtScreenState) cursorCaret(h float32) (ui.Rect, bool) {
	rw := st.n3b.curRow
	if rw == nil || st.history != nil {
		return ui.Rect{}, false
	}
	m := st.metrics
	for i, r := range st.rows {
		if r != rw {
			continue
		}
		for _, ru := range r.runs {
			if !ru.style.Cursor {
				continue
			}
			y := st.top - st.scrollY + float32(i)*m.lh
			if y+m.lh <= 0 || y >= h {
				return ui.Rect{}, false
			}
			return ui.Rect{X: hdtPadX - st.scrollX + ru.x, Y: y, W: 1, H: m.lh}, true
		}
	}
	return ui.Rect{}, false
}
