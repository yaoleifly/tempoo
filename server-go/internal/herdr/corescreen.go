package herdr

// G71 (PLAN.md): core-screen.ts in Go. herdr-core reads a terminal as
// plain text only. Its colors come with an attach: the first thing a
// viewer gets is the screen redrawn (modes, then each row with its SGR
// colors, then the cursor), with `history` lines of scrollback above it.
// This plays those bytes onto a grid and writes the grid out the way the
// old herdr's `pane.read` does with `format: "ansi"`: rows joined by `\n`,
// colors as SGR, every other sequence gone. The phone's and the desktop's
// screen views read that and nothing else (a charset switch passed through
// raw shows up as a stray letter). testdata/corescreen-golden.jsonl,
// written by electron/herdr/corescreen.golden.test.ts from the TypeScript
// code, holds it to Node's answers.

import (
	"errors"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type screenWidthRange struct {
	lo, hi rune
	w      int
}

// ScreenCellWidth is core-screen.ts cellWidth: the cells a character
// takes, 0 for marks that join the one before, 2 for wide ones
// (corescreen_width.go, generated from the TS function).
func ScreenCellWidth(cp rune) int {
	if cp < 0x300 {
		return 1
	}
	i := sort.Search(len(screenWidths), func(i int) bool { return screenWidths[i].hi >= cp })
	if i < len(screenWidths) && screenWidths[i].lo <= cp {
		return screenWidths[i].w
	}
	return 1
}

// RepaintMouse is the mouse reports the program asked for (DECSET
// 9/1000/1002/1003, encoded per 1006): `press` reports clicks, `drag`
// motion with a button held too, `any` all motion.
type RepaintMouse struct {
	Tracking string
	SGR      bool
}

// RepaintCursor is where the cursor is left, rows from the top of what
// is returned.
type RepaintCursor struct {
	Row, Col int
	Visible  bool
}

// RepaintScreen is renderRepaintScreen's answer. Cursor is nil when its
// row was cut off, Mouse nil when no reports are on; Alt: a full-screen
// app has the alternate screen, which keeps no history above it.
type RepaintScreen struct {
	Text   string
	Cursor *RepaintCursor
	Mouse  *RepaintMouse
	Alt    bool
}

// JSON is the object renderRepaintScreen returns.
func (s RepaintScreen) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("text", s.Text)
	if s.Cursor != nil {
		c := jsonx.NewObject()
		c.Set("row", float64(s.Cursor.Row))
		c.Set("col", float64(s.Cursor.Col))
		c.Set("visible", s.Cursor.Visible)
		o.Set("cursor", c)
	} else {
		o.Set("cursor", nil)
	}
	if s.Mouse != nil {
		m := jsonx.NewObject()
		m.Set("tracking", s.Mouse.Tracking)
		m.Set("sgr", s.Mouse.SGR)
		o.Set("mouse", m)
	} else {
		o.Set("mouse", nil)
	}
	o.Set("alt", s.Alt)
	return o
}

// ErrRepaint is what renderRepaintScreen throws in Node: a full-screen
// app entered with the cursor restored above the screen leaves it on no
// row, and drawing there is a TypeError.
var ErrRepaint = errors.New("repaint: a row above the grid")

// nextSgr is the SGR parameters after `params` is applied to `current`:
// a reset (0 or empty) starts over.
func nextSgr(current, params string) string {
	out := current
	// Everything after the last reset is what is in effect.
	codes := strings.Split(params, ";")
	last := -1
	for i, c := range codes {
		// 38/48;5;0 and 38/48;2;0;… carry 0 as a value, not a reset.
		if (c == "" || c == "0") && !isColorValue(codes, i) {
			last = i
		}
	}
	if last >= 0 {
		out = ""
	}
	var rest []string
	for _, c := range codes[last+1:] {
		if c != "" {
			rest = append(rest, c)
		}
	}
	if len(rest) > 0 {
		if out != "" {
			out = out + ";" + strings.Join(rest, ";")
		} else {
			out = strings.Join(rest, ";")
		}
	}
	return out
}

// isColorValue: whether codes[i] is part of an extended color (38;5;n or
// 38;2;r;g;b).
func isColorValue(codes []string, i int) bool {
	for k := i - 1; k >= 0 && k >= i-4; k-- {
		if codes[k] != "38" && codes[k] != "48" && codes[k] != "58" {
			continue
		}
		mode := ""
		if k+1 < len(codes) {
			mode = codes[k+1]
		}
		if mode == "5" {
			return i == k+2
		}
		if mode == "2" {
			return i >= k+2 && i <= k+4
		}
	}
	return false
}

// parseInt10 is Number.parseInt(s, 10); ok false for NaN.
func parseInt10(s string) (float64, bool) {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if n == 0 {
		return 0, false
	}
	v := jsonx.StringToNumber(s[:n])
	if neg {
		v = -v
	}
	return v, true
}

// screenInt is a parsed number as a grid index. Past a billion Node runs
// out of memory growing the grid; here it stops there.
func screenInt(f float64) int {
	if f > 1e9 {
		return 1e9
	}
	if f < -1e9 {
		return -1e9
	}
	return int(f)
}

var mouseModes = map[string]string{"9": "press", "1000": "press", "1002": "drag", "1003": "any"}

// RenderRepaint is renderRepaint: the grid `data` leaves on a screen
// `cols` wide, as SGR text. Rows grow as the bytes need them, so history
// above the screen stays; `rows`, when not 0, keeps only the last that
// many.
func RenderRepaint(data string, cols, rows, height int) (string, error) {
	s, err := RenderRepaintScreen(data, cols, rows, height)
	return s.Text, err
}

type repaintThrow struct{}

// RenderRepaintScreen is renderRepaintScreen: RenderRepaint, and where the
// bytes leave the cursor.
//
// `height`: the terminal's rows, for a redraw with history (0 for none).
// herdr-core writes the history, scrolls it off with newlines, then homes
// the cursor and clears the screen (`CSI H`, `CSI 2J`) and draws it:
// positions count from the screen's top and the clear spares what
// scrolled above it, as in a terminal.
func RenderRepaintScreen(data string, cols, rows, height int) (RepaintScreen, error) {
	p := repainters.Get().(*repainter)
	defer repainters.Put(p)
	return p.screen(data, cols, rows, height)
}
