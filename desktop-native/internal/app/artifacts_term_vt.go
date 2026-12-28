package app

// The terminal's VT emulator: a parser and a screen with scrollback, as
// xterm.js keeps them for the shell output TerminalContainer shows. It is
// pure (no UI): artifacts_term_view.go draws it.

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// vtColor is a cell color: 0 the default, 1..256 a palette index + 1, or an
// RGB value with vtTrue set.
type vtColor uint32

const vtTrue vtColor = 1 << 24

func vtIndex(i int) vtColor          { return vtColor(i + 1) }
func vtRGB(r, g, b uint8) vtColor    { return vtTrue | vtColor(r)<<16 | vtColor(g)<<8 | vtColor(b) }
func (c vtColor) isIndex() bool      { return c != 0 && c&vtTrue == 0 }
func (c vtColor) index() int         { return int(c) - 1 }
func (c vtColor) rgb() (r, g, b int) { return int(c>>16) & 0xff, int(c>>8) & 0xff, int(c) & 0xff }

// Cell attributes.
const (
	vtBold uint16 = 1 << iota
	vtDim
	vtItalic
	vtUnderline
	vtBlink
	vtInverse
	vtInvisible
	vtStrike
	vtOverline
)

// vtCell is one grid cell. W is 1, 2 for the left half of a wide
// character, or 0 for its right half. R is 0 for a blank.
type vtCell struct {
	R      rune
	Comb   string // combining marks after R
	W      uint8
	At     uint16
	Fg, Bg vtColor
	// Img is the image (vtTerm.Image) the cell shows a part of, the part
	// at column IX and row IY of its cells; 0 for none.
	Img    uint32
	IX, IY uint16
}

// vtStyle is the pen: what printed and erased cells take.
type vtStyle struct {
	At     uint16
	Fg, Bg vtColor
}

// vtLine is one row of cells. Wrapped marks a row the next one continues
// (autowrap), for reflow and copying. Ver changes whenever it does.
type vtLine struct {
	Cells   []vtCell
	Wrapped bool
	Ver     uint32
}

func (l *vtLine) touch() { l.Ver++ }

// text returns the row's text, trailing blanks dropped.
func (l *vtLine) text(from, to int) string {
	if to > len(l.Cells) {
		to = len(l.Cells)
	}
	b := make([]rune, 0, to-from)
	end := 0
	for i := from; i < to; i++ {
		c := l.Cells[i]
		if c.W == 0 {
			continue
		}
		if c.R == 0 || c.R == vtPlaceholder {
			b = append(b, ' ')
			continue
		}
		b = append(b, c.R)
		b = append(b, []rune(c.Comb)...)
		end = len(b)
	}
	if !l.Wrapped || to < len(l.Cells) {
		b = b[:end]
	}
	return string(b)
}

func (l *vtLine) blank() bool {
	for _, c := range l.Cells {
		if c.R != 0 || c.Bg != 0 || c.At&vtInverse != 0 || c.Img != 0 {
			return false
		}
	}
	return true
}

// vtBuffer is a screen: the main one with scrollback, or the alternate one.
type vtBuffer struct {
	lines  []*vtLine // rows
	cx, cy int
	wrap   bool // the cursor sits past the last column (pending wrap)
	saved  vtSaved
	top    int // scroll region, inclusive
	bottom int
}

type vtSaved struct {
	x, y    int
	style   vtStyle
	origin  bool
	charset [2]bool
	gl      int
	valid   bool
}

// Parser states.
const (
	vtGround = iota
	vtEsc
	vtEscInter
	vtCSI
	vtOSC
	vtOSCEsc
	vtDCS
	vtDCSEsc
	vtDCSParam // a DCS's parameters, before its final byte
	vtSixelState
	vtSixelEscState
	vtAPC
	vtAPCEsc
)

// vtMaxScrollback is xterm.js's default scrollback.
const vtMaxScrollback = 1000

// vtTerm is the emulator.
type vtTerm struct {
	cols, rows int

	main, alt *vtBuffer
	buf       *vtBuffer
	sb        []*vtLine // the main buffer's scrollback, oldest first
	evicted   int       // scrollback lines dropped off the top, for absolute line numbers
	scroll    int       // the viewport: lines scrolled back from the bottom

	style   vtStyle
	tabs    []bool
	charset [2]bool // G0/G1 is DEC special graphics
	gl      int     // 0 = G0, 1 = G1

	// modes
	autowrap    bool
	origin      bool
	insert      bool
	lnm         bool
	appCursor   bool
	appKeypad   bool
	bracketed   bool
	cursorShown bool
	cursorStyle int // DECSCUSR: 0/1 blinking block, 2 steady block, 3/4 underline, 5/6 bar
	mouse       int // 0 or the tracking mode asked for (1000/1002/1003)
	sgrMouse    bool
	focusEvents bool
	title       string

	// parser
	state     int
	utf       [4]byte
	utfN      int
	params    [32]int32
	colon     [32]bool // param i joins i-1 with ':'
	nparam    int
	cur       int32
	hasCur    bool
	priv      byte // '?', '>', '<', '=' or 0
	inter     byte // intermediate byte
	escInter  byte
	osc       []byte
	lastPrint rune

	// reply is what the terminal answers (DA, DSR), for the app to send.
	reply []byte
	// colorOf answers color queries (OSC 4/10/11/12) with the colors the
	// view draws in: code 10 the foreground, 11 the background, 12 the
	// cursor, 4 palette color index. nil: the queries go unanswered.
	colorOf func(code, index int) (r, g, b uint8, ok bool)
	// changed counts every change to what shows, for the view.
	changed uint32
	// bell rang since the view last looked.
	bell bool
	// conpty: what draws here is Windows' console (see reflowMain).
	conpty bool

	// images (artifacts_term_img.go): the cell's size the view gives, in
	// points, and the screen's pixels to a point; the images the cells
	// show, and those Kitty keeps by its ids; the image coming.
	cellW, cellH, pxScale float32
	imgs                  map[uint32]*vtImage
	imgSeq                uint32
	imgOrder              []uint32
	imgBytes              int
	kittyIDs              map[int]uint32
	kittyVirt             map[int]uint32 // virtual placements, by Kitty id
	kittyPend             *vtKittyCmd
	six                   *vtSixel
	itermPart             *vtITermFile
	apc                   []byte
	dcsInter              bool
}

func newVT(cols, rows int) *vtTerm {
	cols, rows = max(cols, 2), max(rows, 1)
	t := &vtTerm{cols: cols, rows: rows, autowrap: true, cursorShown: true}
	t.main = t.newBuffer()
	t.alt = t.newBuffer()
	t.buf = t.main
	t.resetTabs()
	return t
}

func (t *vtTerm) newBuffer() *vtBuffer {
	b := &vtBuffer{bottom: t.rows - 1}
	b.lines = make([]*vtLine, t.rows)
	for i := range b.lines {
		b.lines[i] = t.newLine()
	}
	return b
}

func (t *vtTerm) newLine() *vtLine { return t.blankLine() }

func (t *vtTerm) blankCell() vtCell {
	return vtCell{W: 1, Bg: t.style.Bg}
}

func (t *vtTerm) resetTabs() {
	t.tabs = make([]bool, t.cols)
	for i := 8; i < t.cols; i += 8 {
		t.tabs[i] = true
	}
}

// Alt reports whether the alternate screen shows.
func (t *vtTerm) Alt() bool { return t.buf == t.alt }

// Write feeds output from the pty.
func (t *vtTerm) Write(b []byte) {
	for i := 0; i < len(b); i++ {
		c := b[i]
		if t.utfN > 0 {
			if c&0xc0 == 0x80 {
				t.utf[t.utfN] = c
				t.utfN++
				if need := vtUTFLen(t.utf[0]); t.utfN == need {
					r, _ := utf8.DecodeRune(t.utf[:t.utfN])
					t.utfN = 0
					t.rune(r)
				}
				continue
			}
			t.utfN = 0
			t.rune(utf8.RuneError)
		}
		if c >= 0xc0 && c < 0xf8 && !t.inString() {
			t.utf[0] = c
			t.utfN = 1
			continue
		}
		if c >= 0x80 && !t.inString() {
			t.rune(utf8.RuneError)
			continue
		}
		t.byte(c)
	}
	t.changed++
}

// inString reports whether the parser is in a string (OSC, DCS, APC),
// whose bytes are not text.
func (t *vtTerm) inString() bool {
	switch t.state {
	case vtOSC, vtDCS, vtDCSParam, vtSixelState, vtAPC:
		return true
	}
	return false
}

func vtUTFLen(c byte) int {
	switch {
	case c >= 0xf0:
		return 4
	case c >= 0xe0:
		return 3
	default:
		return 2
	}
}

// rune takes a decoded non-ASCII rune.
func (t *vtTerm) rune(r rune) {
	switch t.state {
	case vtGround:
		t.print(r)
	case vtOSC:
		t.osc = utf8.AppendRune(t.osc, r)
	}
}

func (t *vtTerm) byte(c byte) {
	// C0 controls act in every state but strings.
	if c < 0x20 || c == 0x7f {
		switch t.state {
		case vtOSC:
			if c == 0x07 {
				t.oscDone(true)
				t.state = vtGround
			} else if c == 0x1b {
				t.state = vtOSCEsc
			}
			return
		case vtDCS, vtDCSEsc, vtDCSParam:
			if c == 0x1b {
				t.state = vtDCSEsc
			} else if c == 0x18 || c == 0x1a {
				t.state = vtGround
			}
			return
		case vtSixelState, vtSixelEscState:
			if c == 0x1b {
				t.state = vtSixelEscState
			} else if c == 0x18 || c == 0x1a {
				t.six, t.state = nil, vtGround
			}
			return
		case vtAPC, vtAPCEsc:
			if c == 0x1b {
				t.state = vtAPCEsc
			} else if c == 0x18 || c == 0x1a {
				t.state = vtGround
			}
			return
		}
		if c == 0x1b {
			t.state = vtEsc
			t.escInter = 0
			return
		}
		if c == 0x18 || c == 0x1a {
			t.state = vtGround
			return
		}
		t.control(c)
		return
	}
	switch t.state {
	case vtGround:
		t.print(rune(c))
	case vtEsc:
		t.esc(c)
	case vtEscInter:
		t.escDesignate(c)
	case vtCSI:
		t.csiByte(c)
	case vtOSC:
		if len(t.osc) < vtImageMaxData*4/3+64 {
			t.osc = append(t.osc, c)
		}
	case vtOSCEsc:
		t.oscDone(false)
		t.state = vtGround
		if c != '\\' {
			t.esc(c)
		}
	case vtDCS:
	case vtDCSEsc:
		if c == '\\' {
			t.state = vtGround
		} else {
			t.state = vtDCS
		}
	case vtDCSParam:
		switch {
		case c >= 0x20 && c <= 0x2f:
			t.dcsInter = true
		case c >= 0x40 && c <= 0x7e:
			// DCS P1;P2;P3 q: a Sixel image.
			if c == 'q' && !t.dcsInter {
				t.six, t.state = newVTSixel(), vtSixelState
			} else {
				t.state = vtDCS
			}
		}
	case vtSixelState:
		if t.six != nil {
			t.six.put(c)
		}
	case vtSixelEscState:
		// ST ends the image, as does any other sequence some programs end
		// it with.
		t.state = vtGround
		t.endSixel()
		if c != '\\' {
			t.esc(c)
		}
	case vtAPC:
		if len(t.apc) < 1<<20 {
			t.apc = append(t.apc, c)
		}
	case vtAPCEsc:
		t.state = vtGround
		if c == '\\' {
			t.apcDone()
		} else {
			t.esc(c)
		}
	}
}

func (t *vtTerm) control(c byte) {
	b := t.buf
	switch c {
	case 0x07:
		t.bell = true
	case 0x08:
		if b.wrap {
			b.wrap = false
		} else if b.cx > 0 {
			b.cx--
		}
	case 0x09:
		t.tab(1)
	case 0x0a, 0x0b, 0x0c:
		t.lineFeed()
		if t.lnm {
			b.cx = 0
		}
	case 0x0d:
		b.cx, b.wrap = 0, false
	case 0x0e:
		t.gl = 1
	case 0x0f:
		t.gl = 0
	}
}

func (t *vtTerm) esc(c byte) {
	t.state = vtGround
	b := t.buf
	switch c {
	case '[':
		t.state = vtCSI
		t.nparam, t.cur, t.hasCur, t.priv, t.inter = 0, 0, false, 0, 0
	case ']':
		t.state = vtOSC
		t.osc = t.osc[:0]
	case 'P':
		t.state, t.dcsInter = vtDCSParam, false
	case '_':
		t.state, t.apc = vtAPC, t.apc[:0]
	case '^', 'X':
		t.state = vtDCS
	case '(', ')', '*', '+', '#', '%', ' ':
		t.escInter = c
		t.state = vtEscInter
	case '7':
		t.saveCursor()
	case '8':
		t.restoreCursor()
	case 'D':
		t.lineFeed()
	case 'E':
		t.lineFeed()
		b.cx = 0
	case 'M':
		t.reverseIndex()
	case 'H':
		if b.cx < t.cols {
			t.tabs[b.cx] = true
		}
	case 'c':
		t.reset()
	case '=':
		t.appKeypad = true
	case '>':
		t.appKeypad = false
	}
}

func (t *vtTerm) escDesignate(c byte) {
	t.state = vtGround
	switch t.escInter {
	case '(':
		t.charset[0] = c == '0'
	case ')':
		t.charset[1] = c == '0'
	case '#':
		if c == '8' {
			// DECALN: fill with E.
			for _, l := range t.buf.lines {
				for i := range l.Cells {
					l.Cells[i] = vtCell{R: 'E', W: 1}
				}
				l.touch()
			}
		}
	}
}

func (t *vtTerm) reset() {
	cols, rows := t.cols, t.rows
	*t = vtTerm{cols: cols, rows: rows, autowrap: true, cursorShown: true, sb: t.sb[:0], evicted: t.evicted + len(t.sb), changed: t.changed + 1, reply: t.reply, colorOf: t.colorOf, cellW: t.cellW, cellH: t.cellH, pxScale: t.pxScale}
	t.main = t.newBuffer()
	t.alt = t.newBuffer()
	t.buf = t.main
	t.resetTabs()
}

func (t *vtTerm) oscDone(bel bool) {
	s := string(t.osc)
	if t.osc1337(s) {
		return
	}
	if len(s) > 2 && (s[:2] == "0;" || s[:2] == "2;") {
		t.title = s[2:]
	}
	t.oscColorQuery(s, bel)
}

// oscColorQuery answers OSC 10/11/12 (foreground, background, cursor) and
// OSC 4 (palette) queries as xterm.js does, ending the answer the way the
// query ended. Programs such as kiro-cli pick a light or a dark palette by
// the background they are told; unanswered, kiro took the terminal for a
// dark one and drew its pale colors on the light theme's white, around
// typed text that came out black (X: @_lsmurfs_).
func (t *vtTerm) oscColorQuery(s string, bel bool) {
	if t.colorOf == nil {
		return
	}
	num, rest, ok := strings.Cut(s, ";")
	if !ok {
		return
	}
	end := "\x1b\\"
	if bel {
		end = "\x07"
	}
	put := func(code string, c, i int) {
		r, g, b, ok := t.colorOf(c, i)
		if ok {
			t.reply = fmt.Appendf(t.reply, "\x1b]%s;rgb:%02x%02x/%02x%02x/%02x%02x%s", code, r, r, g, g, b, b, end)
		}
	}
	switch num {
	case "10", "11", "12":
		// Each further parameter is the next dynamic color: 10;?;? asks
		// for the foreground and the background.
		n, _ := strconv.Atoi(num)
		for _, q := range strings.Split(rest, ";") {
			if n > 12 {
				break
			}
			if q == "?" {
				put(strconv.Itoa(n), n, 0)
			}
			n++
		}
	case "4":
		parts := strings.Split(rest, ";")
		for k := 0; k+1 < len(parts); k += 2 {
			i, err := strconv.Atoi(parts[k])
			if err != nil || i < 0 || i > 255 || parts[k+1] != "?" {
				continue
			}
			put("4;"+parts[k], 4, i)
		}
	}
}

// ---- CSI ----

func (t *vtTerm) csiByte(c byte) {
	switch {
	case c >= '0' && c <= '9':
		t.cur = min(t.cur*10+int32(c-'0'), 99999)
		t.hasCur = true
	case c == ';' || c == ':':
		t.pushParam()
		if c == ':' && t.nparam < len(t.colon) {
			t.colon[t.nparam] = true
		}
	case c >= '<' && c <= '?':
		t.priv = c
	case c >= 0x20 && c <= 0x2f:
		t.inter = c
	case c >= 0x40 && c <= 0x7e:
		if t.hasCur || t.nparam > 0 {
			t.pushParam()
		}
		t.state = vtGround
		t.csi(c)
		for i := range t.colon[:min(t.nparam+1, len(t.colon))] {
			t.colon[i] = false
		}
	default:
		t.state = vtGround
	}
}

func (t *vtTerm) pushParam() {
	v := t.cur
	if !t.hasCur {
		v = -1
	}
	if t.nparam < len(t.params) {
		t.params[t.nparam] = v
		t.nparam++
	}
	t.cur, t.hasCur = 0, false
}

// p returns param i, or def when it is missing or 0.
func (t *vtTerm) p(i, def int) int {
	if i >= t.nparam || t.params[i] <= 0 {
		return def
	}
	return int(t.params[i])
}

// p0 returns param i, or def when it is missing (0 stays 0).
func (t *vtTerm) p0(i, def int) int {
	if i >= t.nparam || t.params[i] < 0 {
		return def
	}
	return int(t.params[i])
}

func (t *vtTerm) csi(f byte) {
	b := t.buf
	if t.priv == 0 && t.inter == 0 {
		switch f {
		case '@':
			t.insertChars(t.p(0, 1))
		case 'A':
			t.moveTo(b.cx, max(b.cy-t.p(0, 1), t.scrollTopFor(b.cy)))
		case 'B', 'e':
			t.moveTo(b.cx, min(b.cy+t.p(0, 1), t.scrollBottomFor(b.cy)))
		case 'C', 'a':
			t.moveTo(b.cx+t.p(0, 1), b.cy)
		case 'D':
			t.moveTo(b.cx-t.p(0, 1), b.cy)
		case 'E':
			t.moveTo(0, min(b.cy+t.p(0, 1), t.scrollBottomFor(b.cy)))
		case 'F':
			t.moveTo(0, max(b.cy-t.p(0, 1), t.scrollTopFor(b.cy)))
		case 'G', '`':
			t.moveTo(t.p(0, 1)-1, b.cy)
		case 'H', 'f':
			t.cup(t.p(0, 1)-1, t.p(1, 1)-1)
		case 'I':
			t.tab(t.p(0, 1))
		case 'J':
			t.eraseDisplay(t.p0(0, 0))
		case 'K':
			t.eraseLine(t.p0(0, 0))
		case 'L':
			t.insertLines(t.p(0, 1))
		case 'M':
			t.deleteLines(t.p(0, 1))
		case 'P':
			t.deleteChars(t.p(0, 1))
		case 'S':
			for n := t.p(0, 1); n > 0; n-- {
				t.scrollUp(b.top, b.bottom)
			}
		case 'T':
			for n := t.p(0, 1); n > 0; n-- {
				t.scrollDown(b.top, b.bottom)
			}
		case 'X':
			t.eraseChars(t.p(0, 1))
		case 'Z':
			t.backTab(t.p(0, 1))
		case 'b':
			if t.lastPrint != 0 {
				for n := min(t.p(0, 1), 65535); n > 0; n-- {
					t.print(t.lastPrint)
				}
			}
		case 'c':
			// 4: Sixel, which programs look for before they send it.
			t.reply = append(t.reply, "\x1b[?1;2;4c"...)
		case 'd':
			t.cup(t.p(0, 1)-1, b.cx)
			if t.origin {
				t.moveTo(b.cx, b.top+t.p(0, 1)-1)
			}
		case 'g':
			switch t.p0(0, 0) {
			case 0:
				if b.cx < t.cols {
					t.tabs[b.cx] = false
				}
			case 3:
				for i := range t.tabs {
					t.tabs[i] = false
				}
			}
		case 'h', 'l':
			for i := 0; i < t.nparam; i++ {
				switch t.params[i] {
				case 4:
					t.insert = f == 'h'
				case 20:
					t.lnm = f == 'h'
				}
			}
		case 'm':
			t.sgr()
		case 'n':
			switch t.p0(0, 0) {
			case 5:
				t.reply = append(t.reply, "\x1b[0n"...)
			case 6:
				y := b.cy
				if t.origin {
					y -= b.top
				}
				t.reply = append(t.reply, "\x1b["...)
				t.reply = strconv.AppendInt(t.reply, int64(y+1), 10)
				t.reply = append(t.reply, ';')
				t.reply = strconv.AppendInt(t.reply, int64(min(b.cx, t.cols-1)+1), 10)
				t.reply = append(t.reply, 'R')
			}
		case 't':
			// The sizes image programs (chafa, timg, yazi) size their
			// pictures by: the text area's (14) and a cell's (16) in
			// pixels, the grid's (18).
			cw, ch := t.cellPx()
			switch t.p0(0, 0) {
			case 14:
				t.reply = fmt.Appendf(t.reply, "\x1b[4;%d;%dt", int(ch*float32(t.rows)+0.5), int(cw*float32(t.cols)+0.5))
			case 16:
				t.reply = fmt.Appendf(t.reply, "\x1b[6;%d;%dt", int(ch+0.5), int(cw+0.5))
			case 18:
				t.reply = fmt.Appendf(t.reply, "\x1b[8;%d;%dt", t.rows, t.cols)
			}
		case 'r':
			top, bot := t.p(0, 1)-1, t.p(1, t.rows)-1
			if bot > t.rows-1 {
				bot = t.rows - 1
			}
			if top < bot {
				b.top, b.bottom = top, bot
				t.cup(0, 0)
			}
		case 's':
			t.saveCursor()
		case 'u':
			t.restoreCursor()
		}
		return
	}
	if t.priv == '?' && t.inter == 0 {
		switch f {
		case 'h', 'l':
			for i := 0; i < t.nparam; i++ {
				t.decMode(int(t.params[i]), f == 'h')
			}
		case 'J':
			t.eraseDisplay(t.p0(0, 0))
		case 'K':
			t.eraseLine(t.p0(0, 0))
		case 'n':
			if t.p0(0, 0) == 6 {
				t.reply = append(t.reply, "\x1b[?"...)
				t.reply = strconv.AppendInt(t.reply, int64(b.cy+1), 10)
				t.reply = append(t.reply, ';')
				t.reply = strconv.AppendInt(t.reply, int64(min(b.cx, t.cols-1)+1), 10)
				t.reply = append(t.reply, 'R')
			}
		}
		return
	}
	if t.priv == '>' && f == 'c' {
		t.reply = append(t.reply, "\x1b[>0;276;0c"...)
		return
	}
	if t.inter == ' ' && f == 'q' {
		t.cursorStyle = t.p0(0, 0)
		return
	}
	if t.inter == '!' && f == 'p' {
		// DECSTR soft reset.
		t.style = vtStyle{}
		t.insert, t.origin, t.appCursor, t.cursorShown, t.autowrap = false, false, false, true, true
		b.top, b.bottom = 0, t.rows-1
		b.saved = vtSaved{}
	}
}

func (t *vtTerm) decMode(m int, on bool) {
	b := t.buf
	switch m {
	case 1:
		t.appCursor = on
	case 6:
		t.origin = on
		t.cup(0, 0)
	case 7:
		t.autowrap = on
	case 25:
		t.cursorShown = on
	case 47, 1047:
		t.switchAlt(on, false)
	case 1048:
		if on {
			t.saveCursor()
		} else {
			t.restoreCursor()
		}
	case 1049:
		if on {
			t.saveCursor()
			t.switchAlt(true, true)
		} else {
			t.switchAlt(false, false)
			t.restoreCursor()
		}
	case 1000, 1002, 1003:
		if on {
			t.mouse = m
		} else {
			t.mouse = 0
		}
	case 1006:
		t.sgrMouse = on
	case 1004:
		t.focusEvents = on
	case 2004:
		t.bracketed = on
	}
	_ = b
}

func (t *vtTerm) switchAlt(on, clear bool) {
	if on == (t.buf == t.alt) {
		if on && clear {
			t.clearBuffer(t.alt)
		}
		return
	}
	if on {
		if clear {
			t.clearBuffer(t.alt)
		}
		t.alt.cx, t.alt.cy, t.alt.wrap = t.main.cx, t.main.cy, false
		t.alt.top, t.alt.bottom = 0, t.rows-1
		t.buf = t.alt
	} else {
		t.buf = t.main
	}
	t.scroll = 0
	for _, l := range t.buf.lines {
		l.touch()
	}
}

func (t *vtTerm) clearBuffer(b *vtBuffer) {
	for _, l := range b.lines {
		for i := range l.Cells {
			l.Cells[i] = vtCell{W: 1}
		}
		l.Wrapped = false
		l.touch()
	}
}

// ---- SGR ----

func (t *vtTerm) sgr() {
	if t.nparam == 0 {
		t.style = vtStyle{}
		return
	}
	s := &t.style
	for i := 0; i < t.nparam; i++ {
		v := int(t.params[i])
		// Subparameters of a parameter that takes none are skipped.
		sub := func() int {
			n := 0
			for i+1 < t.nparam && t.colon[i+1] {
				i++
				n++
			}
			return n
		}
		switch {
		case v <= 0:
			*s = vtStyle{}
		case v == 1:
			s.At |= vtBold
		case v == 2:
			s.At |= vtDim
		case v == 3:
			s.At |= vtItalic
		case v == 4:
			if i+1 < t.nparam && t.colon[i+1] {
				i++
				if t.params[i] == 0 {
					s.At &^= vtUnderline
				} else {
					s.At |= vtUnderline
				}
				sub()
				continue
			}
			s.At |= vtUnderline
		case v == 5 || v == 6:
			s.At |= vtBlink
		case v == 7:
			s.At |= vtInverse
		case v == 8:
			s.At |= vtInvisible
		case v == 9:
			s.At |= vtStrike
		case v == 21:
			s.At |= vtUnderline
		case v == 22:
			s.At &^= vtBold | vtDim
		case v == 23:
			s.At &^= vtItalic
		case v == 24:
			s.At &^= vtUnderline
		case v == 25:
			s.At &^= vtBlink
		case v == 27:
			s.At &^= vtInverse
		case v == 28:
			s.At &^= vtInvisible
		case v == 29:
			s.At &^= vtStrike
		case v >= 30 && v <= 37:
			s.Fg = vtIndex(v - 30)
		case v == 38, v == 48, v == 58:
			c, n := t.extColor(i)
			i += n
			if v == 38 {
				s.Fg = c
			} else if v == 48 {
				s.Bg = c
			}
			continue
		case v == 39:
			s.Fg = 0
		case v >= 40 && v <= 47:
			s.Bg = vtIndex(v - 40)
		case v == 49:
			s.Bg = 0
		case v == 53:
			s.At |= vtOverline
		case v == 55:
			s.At &^= vtOverline
		case v >= 90 && v <= 97:
			s.Fg = vtIndex(v - 90 + 8)
		case v >= 100 && v <= 107:
			s.Bg = vtIndex(v - 100 + 8)
		}
		sub()
	}
}

// extColor reads the 5;n or 2;r;g;b after param i (38/48/58), with ';' or
// ':' separators, and returns the color and how many params it took.
func (t *vtTerm) extColor(i int) (vtColor, int) {
	at := func(j int) int {
		if j >= t.nparam || t.params[j] < 0 {
			return 0
		}
		return int(t.params[j])
	}
	if i+1 >= t.nparam {
		return 0, 0
	}
	colon := t.colon[i+1]
	switch at(i + 1) {
	case 5:
		return vtIndex(min(at(i+2), 255)), 2
	case 2:
		// ITU form 38:2:<colorspace>:r:g:b has six values.
		n := 0
		for j := i + 1; j < t.nparam && t.colon[j]; j++ {
			n++
		}
		off := 2
		if colon && n >= 5 {
			off = 3
		}
		r, g, b := at(i+off), at(i+off+1), at(i+off+2)
		took := off + 2
		if colon {
			took = n
		}
		return vtRGB(uint8(min(r, 255)), uint8(min(g, 255)), uint8(min(b, 255))), took
	}
	if colon {
		n := 0
		for j := i + 1; j < t.nparam && t.colon[j]; j++ {
			n++
		}
		return 0, n
	}
	return 0, 1
}

// ---- printing ----

var vtDECGraphics = map[rune]rune{
	'`': '◆', 'a': '▒', 'b': '␉', 'c': '␌', 'd': '␍', 'e': '␊', 'f': '°', 'g': '±',
	'h': '␤', 'i': '␋', 'j': '┘', 'k': '┐', 'l': '┌', 'm': '└', 'n': '┼', 'o': '⎺',
	'p': '⎻', 'q': '─', 'r': '⎼', 's': '⎽', 't': '├', 'u': '┤', 'v': '┴', 'w': '┬',
	'x': '│', 'y': '≤', 'z': '≥', '{': 'π', '|': '≠', '}': '£', '~': '·',
}

func (t *vtTerm) print(r rune) {
	b := t.buf
	if t.charset[t.gl] && r < 0x80 {
		if g, ok := vtDECGraphics[r]; ok {
			r = g
		}
	}
	w := vtRuneWidth(r)
	if w == 0 {
		// A combining mark joins the cell before the cursor.
		x, y := b.cx-1, b.cy
		if b.wrap {
			x = b.cx
		}
		if x >= 0 && x < t.cols {
			l := b.lines[y]
			if l.Cells[x].W == 0 && x > 0 {
				x--
			}
			if l.Cells[x].R != 0 {
				l.Cells[x].Comb += string(r)
				l.touch()
			}
		}
		return
	}
	if b.wrap || (w == 2 && b.cx == t.cols-1) {
		if t.autowrap {
			if w == 2 && !b.wrap && b.cx == t.cols-1 {
				// xterm leaves the last cell blank when a wide character
				// does not fit.
				b.lines[b.cy].Cells[b.cx] = t.blankCell()
			}
			b.lines[b.cy].Wrapped = true
			b.lines[b.cy].touch()
			t.lineFeed()
			b.cx = 0
		} else if w == 2 {
			b.cx = t.cols - 2
		}
		b.wrap = false
	}
	l := b.lines[b.cy]
	if t.insert {
		t.shiftRight(l, b.cx, w)
	}
	t.clearWide(l, b.cx)
	if w == 2 {
		t.clearWide(l, b.cx+1)
	}
	l.Cells[b.cx] = vtCell{R: r, W: uint8(w), At: t.style.At, Fg: t.style.Fg, Bg: t.style.Bg}
	if w == 2 {
		l.Cells[b.cx+1] = vtCell{W: 0, At: t.style.At, Fg: t.style.Fg, Bg: t.style.Bg}
	}
	l.touch()
	t.lastPrint = r
	b.cx += w
	if b.cx >= t.cols {
		b.cx = t.cols - 1
		b.wrap = true
	}
}

// clearWide blanks the other half of a wide character that cell x splits.
func (t *vtTerm) clearWide(l *vtLine, x int) {
	if x < 0 || x >= len(l.Cells) {
		return
	}
	c := l.Cells[x]
	if c.W == 2 && x+1 < len(l.Cells) {
		l.Cells[x+1] = vtCell{W: 1, Bg: c.Bg}
	} else if c.W == 0 && x > 0 {
		l.Cells[x-1] = vtCell{W: 1, Bg: l.Cells[x-1].Bg}
	}
}

func (t *vtTerm) shiftRight(l *vtLine, x, n int) {
	if n <= 0 || x >= t.cols {
		return
	}
	n = min(n, t.cols-x)
	copy(l.Cells[x+n:], l.Cells[x:t.cols-n])
	for i := x; i < x+n; i++ {
		l.Cells[i] = t.blankCell()
	}
	if c := l.Cells[t.cols-1]; c.W == 2 {
		l.Cells[t.cols-1] = t.blankCell()
	}
}

// ---- cursor and scrolling ----

func (t *vtTerm) scrollTopFor(y int) int {
	if y >= t.buf.top && y <= t.buf.bottom {
		return t.buf.top
	}
	return 0
}

func (t *vtTerm) scrollBottomFor(y int) int {
	if y >= t.buf.top && y <= t.buf.bottom {
		return t.buf.bottom
	}
	return t.rows - 1
}

func (t *vtTerm) moveTo(x, y int) {
	b := t.buf
	b.cx = max(0, min(x, t.cols-1))
	b.cy = max(0, min(y, t.rows-1))
	b.wrap = false
}

func (t *vtTerm) cup(y, x int) {
	b := t.buf
	if t.origin {
		y = min(y+b.top, b.bottom)
	}
	t.moveTo(x, y)
}

func (t *vtTerm) tab(n int) {
	b := t.buf
	for ; n > 0 && b.cx < t.cols-1; n-- {
		b.cx++
		for b.cx < t.cols-1 && !t.tabs[b.cx] {
			b.cx++
		}
	}
	b.wrap = false
}

func (t *vtTerm) backTab(n int) {
	b := t.buf
	for ; n > 0 && b.cx > 0; n-- {
		b.cx--
		for b.cx > 0 && !t.tabs[b.cx] {
			b.cx--
		}
	}
	b.wrap = false
}

func (t *vtTerm) lineFeed() {
	b := t.buf
	b.wrap = false
	if b.cy == b.bottom {
		t.scrollUp(b.top, b.bottom)
	} else if b.cy < t.rows-1 {
		b.cy++
	}
}

func (t *vtTerm) reverseIndex() {
	b := t.buf
	b.wrap = false
	if b.cy == b.top {
		t.scrollDown(b.top, b.bottom)
	} else if b.cy > 0 {
		b.cy--
	}
}

// scrollUp moves rows top..bottom up a row; the main screen's top row goes
// to the scrollback when the region starts at the top.
func (t *vtTerm) scrollUp(top, bottom int) {
	b := t.buf
	gone := b.lines[top]
	copy(b.lines[top:bottom], b.lines[top+1:bottom+1])
	if b == t.main && top == 0 {
		t.pushScrollback(gone)
		gone = t.newLine()
	}
	for i := range gone.Cells {
		gone.Cells[i] = t.blankCell()
	}
	gone.Wrapped = false
	gone.touch()
	b.lines[bottom] = gone
	t.changed++ // lines moved; only the recycled one's content changed
}

func (t *vtTerm) pushScrollback(l *vtLine) {
	if len(t.sb) >= vtMaxScrollback {
		copy(t.sb, t.sb[1:])
		t.sb = t.sb[:len(t.sb)-1]
		t.evicted++
	}
	t.sb = append(t.sb, l)
	if t.scroll > 0 {
		// A viewport scrolled back stays on its lines.
		t.scroll = min(t.scroll+1, len(t.sb))
	}
}

func (t *vtTerm) scrollDown(top, bottom int) {
	b := t.buf
	l := b.lines[bottom]
	copy(b.lines[top+1:bottom+1], b.lines[top:bottom])
	for i := range l.Cells {
		l.Cells[i] = t.blankCell()
	}
	l.Wrapped = false
	l.touch()
	b.lines[top] = l
	t.changed++
}

func (t *vtTerm) saveCursor() {
	b := t.buf
	b.saved = vtSaved{x: b.cx, y: b.cy, style: t.style, origin: t.origin, charset: t.charset, gl: t.gl, valid: true}
	if b.wrap {
		b.saved.x = t.cols
	}
}

func (t *vtTerm) restoreCursor() {
	b := t.buf
	s := b.saved
	if !s.valid {
		t.moveTo(0, 0)
		t.style = vtStyle{}
		return
	}
	t.style, t.origin, t.charset, t.gl = s.style, s.origin, s.charset, s.gl
	if s.x >= t.cols {
		t.moveTo(t.cols-1, s.y)
		b.wrap = true
	} else {
		t.moveTo(s.x, s.y)
	}
}

// ---- erasing and editing ----

func (t *vtTerm) eraseRange(l *vtLine, from, to int) {
	from, to = max(from, 0), min(to, len(l.Cells))
	if from >= to {
		return
	}
	t.clearWide(l, from)
	t.clearWide(l, to-1)
	bl := t.blankCell()
	for i := from; i < to; i++ {
		l.Cells[i] = bl
	}
	l.touch()
}

func (t *vtTerm) eraseDisplay(m int) {
	b := t.buf
	switch m {
	case 0:
		t.eraseRange(b.lines[b.cy], b.cx, t.cols)
		b.lines[b.cy].Wrapped = false
		for y := b.cy + 1; y < t.rows; y++ {
			t.eraseRange(b.lines[y], 0, t.cols)
			b.lines[y].Wrapped = false
		}
	case 1:
		for y := 0; y < b.cy; y++ {
			t.eraseRange(b.lines[y], 0, t.cols)
			b.lines[y].Wrapped = false
		}
		t.eraseRange(b.lines[b.cy], 0, b.cx+1)
	case 2:
		for y := 0; y < t.rows; y++ {
			t.eraseRange(b.lines[y], 0, t.cols)
			b.lines[y].Wrapped = false
		}
	case 3:
		if b == t.main {
			t.evicted += len(t.sb)
			t.sb = t.sb[:0]
			t.scroll = 0
		}
	}
}

func (t *vtTerm) eraseLine(m int) {
	b := t.buf
	l := b.lines[b.cy]
	switch m {
	case 0:
		t.eraseRange(l, b.cx, t.cols)
		l.Wrapped = false
	case 1:
		t.eraseRange(l, 0, b.cx+1)
	case 2:
		t.eraseRange(l, 0, t.cols)
		l.Wrapped = false
	}
}

func (t *vtTerm) eraseChars(n int) {
	b := t.buf
	t.eraseRange(b.lines[b.cy], b.cx, b.cx+n)
}

func (t *vtTerm) insertChars(n int) {
	b := t.buf
	l := b.lines[b.cy]
	t.clearWide(l, b.cx)
	t.shiftRight(l, b.cx, n)
	l.touch()
	b.wrap = false
}

func (t *vtTerm) deleteChars(n int) {
	b := t.buf
	l := b.lines[b.cy]
	x := b.cx
	n = min(n, t.cols-x)
	t.clearWide(l, x)
	t.clearWide(l, x+n-1)
	copy(l.Cells[x:], l.Cells[x+n:])
	for i := t.cols - n; i < t.cols; i++ {
		l.Cells[i] = t.blankCell()
	}
	l.touch()
	b.wrap = false
}

func (t *vtTerm) insertLines(n int) {
	b := t.buf
	if b.cy < b.top || b.cy > b.bottom {
		return
	}
	for ; n > 0; n-- {
		t.scrollDown(b.cy, b.bottom)
	}
	b.cx, b.wrap = 0, false
}

func (t *vtTerm) deleteLines(n int) {
	b := t.buf
	if b.cy < b.top || b.cy > b.bottom {
		return
	}
	for ; n > 0; n-- {
		// Not into the scrollback: the region starts at the cursor.
		l := b.lines[b.cy]
		copy(b.lines[b.cy:b.bottom], b.lines[b.cy+1:b.bottom+1])
		for i := range l.Cells {
			l.Cells[i] = t.blankCell()
		}
		l.Wrapped = false
		l.touch()
		b.lines[b.bottom] = l
	}
	t.changed++
	b.cx, b.wrap = 0, false
}

// ---- the viewport ----

// ScrollBy moves the viewport n lines back (positive) or forward.
func (t *vtTerm) ScrollBy(n int) {
	if t.buf != t.main {
		return
	}
	s := max(0, min(t.scroll+n, len(t.sb)))
	if s != t.scroll {
		t.scroll = s
		t.changed++
	}
}

// ViewLine returns the line at viewport row y.
func (t *vtTerm) ViewLine(y int) *vtLine {
	if t.buf == t.main && t.scroll > 0 {
		i := len(t.sb) - t.scroll + y
		if i < len(t.sb) {
			return t.sb[i]
		}
		return t.main.lines[i-len(t.sb)]
	}
	return t.buf.lines[y]
}

// ViewTop is the absolute line number of viewport row 0.
func (t *vtTerm) ViewTop() int {
	if t.buf != t.main {
		return t.evicted + len(t.sb)
	}
	return t.evicted + len(t.sb) - t.scroll
}

// AbsLine returns absolute line n of the active buffer, or nil.
func (t *vtTerm) AbsLine(n int) *vtLine {
	if t.buf != t.main {
		i := n - t.evicted - len(t.sb)
		if i < 0 || i >= t.rows {
			return nil
		}
		return t.alt.lines[i]
	}
	i := n - t.evicted
	if i < 0 {
		return nil
	}
	if i < len(t.sb) {
		return t.sb[i]
	}
	if i -= len(t.sb); i < t.rows {
		return t.main.lines[i]
	}
	return nil
}

// Cursor returns the cursor's viewport position and whether it shows there.
func (t *vtTerm) Cursor() (x, y int, shown bool) {
	b := t.buf
	y = b.cy
	if t.buf == t.main {
		y += t.scroll
	}
	return b.cx, y, t.cursorShown && y < t.rows
}

// Text returns absolute lines from..to (exclusive cols at the ends), lines
// joined with newlines unless wrapped, for copying.
func (t *vtTerm) Text(l0, c0, l1, c1 int) string {
	var out []byte
	for n := l0; n <= l1; n++ {
		l := t.AbsLine(n)
		if l == nil {
			continue
		}
		from, to := 0, t.cols
		if n == l0 {
			from = c0
		}
		if n == l1 {
			to = c1
		}
		out = append(out, l.text(from, to)...)
		if n != l1 && !l.Wrapped {
			out = append(out, '\n')
		}
	}
	return string(out)
}

// ---- resize ----

// Resize changes the grid, reflowing the main screen's wrapped lines as
// xterm.js does.
func (t *vtTerm) Resize(cols, rows int) {
	cols, rows = max(cols, 2), max(rows, 1)
	if cols == t.cols && rows == t.rows {
		return
	}
	oldCols := t.cols
	t.cols, t.rows = cols, rows
	t.reflowMain(oldCols)
	t.resizeAlt()
	t.resetTabs()
	t.scroll = 0
	t.changed++
}

func (t *vtTerm) resizeLine(l *vtLine) {
	if len(l.Cells) == t.cols {
		return
	}
	if len(l.Cells) > t.cols {
		l.Cells = l.Cells[:t.cols]
		if c := l.Cells[t.cols-1]; c.W == 2 {
			l.Cells[t.cols-1] = vtCell{W: 1, Bg: c.Bg}
		}
	} else {
		for len(l.Cells) < t.cols {
			l.Cells = append(l.Cells, vtCell{W: 1})
		}
	}
	l.touch()
}

func (t *vtTerm) resizeAlt() {
	b := t.alt
	for _, l := range b.lines {
		t.resizeLine(l)
	}
	for len(b.lines) > t.rows {
		b.lines = b.lines[1:]
		b.cy--
	}
	for len(b.lines) < t.rows {
		b.lines = append(b.lines, t.newLine())
	}
	b.cx, b.cy = max(0, min(b.cx, t.cols-1)), max(0, min(b.cy, t.rows-1))
	b.top, b.bottom = 0, t.rows-1
	b.wrap = false
}

// reflowMain rewraps the scrollback and the main screen to t.cols, keeping
// the cursor on its character.
func (t *vtTerm) reflowMain(oldCols int) {
	b := t.main
	all := make([]*vtLine, 0, len(t.sb)+len(b.lines))
	all = append(all, t.sb...)
	all = append(all, b.lines...)
	curAbs, curX := len(t.sb)+b.cy, b.cx
	if b.wrap {
		curX = oldCols
	}
	// The screen's blank rows below the cursor go: they come back as rows
	// are added.
	last := len(all) - 1
	for last > curAbs && all[last].blank() {
		last--
	}
	all = all[:last+1]

	var out []*vtLine
	newCur, newX, newTop := 0, 0, 0
	for i := 0; i < len(all); {
		// One logical line: rows joined by Wrapped.
		j := i
		for j < len(all)-1 && all[j].Wrapped {
			j++
		}
		var cells []vtCell
		curOff, topOff := -1, -1
		for k := i; k <= j; k++ {
			if k == curAbs {
				curOff = len(cells) + curX
			}
			if k == len(t.sb) {
				topOff = len(cells)
			}
			cs := all[k].Cells
			if k < j {
				cells = append(cells, cs...)
				continue
			}
			// The last row: drop trailing blanks.
			n := len(cs)
			for n > 0 && cs[n-1].R == 0 && cs[n-1].Bg == 0 && cs[n-1].At == 0 && cs[n-1].W == 1 && cs[n-1].Img == 0 {
				n--
			}
			cells = append(cells, cs[:n]...)
		}
		// A row of an image is cut at the width, not wrapped: its parts
		// wrapped would draw it in pieces down the screen.
		if i == j && len(cells) > t.cols {
			for x := range cells {
				if cells[x].Img != 0 {
					cells = cells[:t.cols]
					break
				}
			}
		}
		start := len(out)
		for len(cells) > 0 || len(out) == start {
			n := min(len(cells), t.cols)
			if n < len(cells) && n > 0 && cells[n-1].W == 2 {
				n-- // keep the wide character whole on the next row
			}
			l := &vtLine{Cells: make([]vtCell, t.cols)}
			for x := range l.Cells {
				l.Cells[x] = vtCell{W: 1}
			}
			copy(l.Cells, cells[:n])
			cells = cells[n:]
			l.Wrapped = len(cells) > 0
			out = append(out, l)
			if n == 0 {
				break
			}
		}
		if curOff >= 0 {
			row := min(curOff/t.cols, len(out)-start-1)
			newCur = start + row
			newX = curOff - row*t.cols
		}
		if topOff >= 0 {
			newTop = start + min(topOff/t.cols, len(out)-start-1)
		}
		i = j + 1
	}
	for len(out) <= newCur {
		out = append(out, t.blankLine())
	}
	// ConPTY keeps its screen's first row where it is and adds rows at the
	// bottom, and then writes by row number: a row taken back out of the
	// scrollback would put all it writes one row off.
	if t.conpty {
		for len(out) < min(newTop, newCur)+t.rows {
			out = append(out, t.blankLine())
		}
	}
	wrapAfter := newX == t.cols
	newX = min(newX, t.cols-1)
	// The screen is the last rows ending at the cursor's row or below it.
	end := len(out)
	if end < t.rows {
		for len(out) < t.rows {
			out = append(out, t.blankLine())
		}
		end = len(out)
	}
	scr := out[end-t.rows:]
	sb := out[:end-t.rows]
	if len(sb) > vtMaxScrollback {
		t.evicted += len(sb) - vtMaxScrollback
		sb = sb[len(sb)-vtMaxScrollback:]
	}
	t.sb = append(t.sb[:0:0], sb...)
	b.lines = append([]*vtLine(nil), scr...)
	b.cy = newCur - (end - t.rows)
	if b.cy < 0 {
		b.cy = 0
	}
	b.cx, b.wrap = newX, wrapAfter
	b.top, b.bottom = 0, t.rows-1
	if b.saved.valid {
		b.saved.x = min(b.saved.x, t.cols-1)
		b.saved.y = min(b.saved.y, t.rows-1)
	}
	for _, l := range b.lines {
		l.touch()
	}
}

func (t *vtTerm) blankLine() *vtLine {
	l := &vtLine{Cells: make([]vtCell, t.cols)}
	for x := range l.Cells {
		l.Cells[x] = vtCell{W: 1}
	}
	return l
}

// ---- character width (Unicode 11, as xterm's unicode11 addon) ----

var vtWide = [][2]rune{
	{0x1100, 0x115f}, {0x231a, 0x231b}, {0x2329, 0x232a}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0}, {0x23f3, 0x23f3},
	{0x25fd, 0x25fe}, {0x2614, 0x2615}, {0x2648, 0x2653}, {0x267f, 0x267f}, {0x2693, 0x2693}, {0x26a1, 0x26a1},
	{0x26aa, 0x26ab}, {0x26bd, 0x26be}, {0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea},
	{0x26f2, 0x26f3}, {0x26f5, 0x26f5}, {0x26fa, 0x26fa}, {0x26fd, 0x26fd}, {0x2705, 0x2705}, {0x270a, 0x270b},
	{0x2728, 0x2728}, {0x274c, 0x274c}, {0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27b0, 0x27b0}, {0x27bf, 0x27bf}, {0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55}, {0x2e80, 0x303e},
	{0x3041, 0x33ff}, {0x3400, 0x4dbf}, {0x4e00, 0x9fff}, {0xa000, 0xa4cf}, {0xa960, 0xa97f}, {0xac00, 0xd7a3},
	{0xf900, 0xfaff}, {0xfe10, 0xfe19}, {0xfe30, 0xfe6f}, {0xff00, 0xff60}, {0xffe0, 0xffe6},
	{0x16fe0, 0x16fe4}, {0x17000, 0x18aff}, {0x1b000, 0x1b16f}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf},
	{0x1f18e, 0x1f18e}, {0x1f191, 0x1f19a}, {0x1f200, 0x1f202}, {0x1f210, 0x1f23b}, {0x1f240, 0x1f248},
	{0x1f250, 0x1f251}, {0x1f260, 0x1f265}, {0x1f300, 0x1f320}, {0x1f32d, 0x1f335}, {0x1f337, 0x1f37c},
	{0x1f37e, 0x1f393}, {0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3}, {0x1f3e0, 0x1f3f0}, {0x1f3f4, 0x1f3f4},
	{0x1f3f8, 0x1f43e}, {0x1f440, 0x1f440}, {0x1f442, 0x1f4fc}, {0x1f4ff, 0x1f53d}, {0x1f54b, 0x1f54e},
	{0x1f550, 0x1f567}, {0x1f57a, 0x1f57a}, {0x1f595, 0x1f596}, {0x1f5a4, 0x1f5a4}, {0x1f5fb, 0x1f64f},
	{0x1f680, 0x1f6c5}, {0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2}, {0x1f6eb, 0x1f6ec}, {0x1f6f4, 0x1f6f9},
	{0x1f910, 0x1f93e}, {0x1f940, 0x1f970}, {0x1f973, 0x1f976}, {0x1f97a, 0x1f97a}, {0x1f97c, 0x1f9a2},
	{0x1f9b0, 0x1f9b9}, {0x1f9c0, 0x1f9c2}, {0x1f9d0, 0x1f9ff}, {0x20000, 0x2fffd}, {0x30000, 0x3fffd},
}

// vtRuneWidth is the cells r takes: 0 for combining marks and zero-width
// characters, 2 for East Asian wide ones and emoji.
func vtRuneWidth(r rune) int {
	if r < 0x300 {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return 0
		}
		return 1
	}
	if r == 0x200b || r == 0x200c || r == 0x200d || r == 0x2060 || r == 0xfeff || (r >= 0xfe00 && r <= 0xfe0f) ||
		(r >= 0xe0100 && r <= 0xe01ef) || unicode.In(r, unicode.Mn, unicode.Me) || (r >= 0x1160 && r <= 0x11ff) {
		return 0
	}
	if r < 0x1100 {
		return 1
	}
	lo, hi := 0, len(vtWide)-1
	for lo <= hi {
		m := (lo + hi) / 2
		switch {
		case r < vtWide[m][0]:
			hi = m - 1
		case r > vtWide[m][1]:
			lo = m + 1
		default:
			return 2
		}
	}
	return 1
}
