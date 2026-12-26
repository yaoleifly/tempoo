package herdr

// n3b: origin e8d91cbe / b6f940e6, client side: the terminal's cursor on a
// pane's screen (terminal.ts withCursor / cursorFrom), Page Up / Page Down
// paging the view (terminalKeys.ts pageKeyScrollsView) and the face a
// screen is drawn in (terminalFace.ts).

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// CursorMarkBody is the OSC body that marks the next cell as the cursor's.
const CursorMarkBody = "alma-cursor"

// CursorMark marks the next cell as the cursor's; a string sequence, so
// every reader here passes it through as an escape.
const CursorMark = "\x1b]" + CursorMarkBody + "\x07"

// CursorBlank is a blank cell the cursor sits on: a noncharacter, so no
// reflow takes it for a space to trim or break at.
const CursorBlank = "﷐"

// TerminalCursor is where the terminal's cursor is: row from the top of
// the screen, col in cells, both from 0.
type TerminalCursor struct {
	Row, Col int
	Visible  bool
}

// CursorFrom is a { row, col, visible } a screen push or pane.read carries,
// or nil.
func CursorFrom(v any) *TerminalCursor {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	r, rok := m["row"].(float64)
	c, cok := m["col"].(float64)
	if !rok || !cok || r < 0 || c < 0 {
		return nil
	}
	vis := true
	if b, ok := m["visible"].(bool); ok && !b {
		vis = false
	}
	return &TerminalCursor{Row: int(math.Floor(r)), Col: int(math.Floor(c)), Visible: vis}
}

// WithCursor is raw (the screen, rows from its top) with the cell at
// row/col marked as the cursor's, blank rows and cells added to reach it.
// ParseAnsi draws it as a span with Style.Cursor; Reflow and FittingRules
// carry the mark along with its cell.
func WithCursor(raw string, row, col int) string {
	lines := strings.Split(raw, "\n")
	for len(lines) <= row {
		lines = append(lines, "")
	}
	ln := lines[row]
	it := Graphemes(ln)
	used, k := 0, 0
	for k < len(it) {
		c := it[k]
		if c == "\x1b" {
			// Past the escape, whatever it is.
			j := k + 1
			switch {
			case j < len(it) && it[j] == "[":
				j++
				for j < len(it) && !(len(it[j]) == 1 && it[j][0] >= 0x40 && it[j][0] <= 0x7e) {
					j++
				}
				j++
			case j < len(it) && it[j] == "]":
				for j < len(it) && it[j] != "\x07" && !(it[j] == "\x1b" && j+1 < len(it) && it[j+1] == "\\") {
					j++
				}
				if j < len(it) && it[j] == "\x1b" {
					j += 2
				} else {
					j++
				}
			default:
				j++
			}
			k = min(j, len(it))
			continue
		}
		if c == "\r" {
			k++
			continue
		}
		w := CellWidth(c)
		// On the cell, or on the second half of a wide one.
		if used+w > col {
			cell := c
			if c == " " {
				cell = CursorBlank
			}
			lines[row] = strings.Join(it[:k], "") + CursorMark + cell + strings.Join(it[k+1:], "")
			return strings.Join(lines, "\n")
		}
		used += w
		k++
	}
	// Past the end of what the row has: blanks up to it, in no color.
	reset := ""
	if strings.Contains(ln, "\x1b[") {
		reset = "\x1b[0m"
	}
	lines[row] = ln + reset + strings.Repeat(" ", max(0, col-used)) + CursorMark + CursorBlank
	return strings.Join(lines, "\n")
}

// PageKeyScrollsView is whether Page Up / Page Down pages the view through
// the screen and its history rather than going to the app, and which way
// ("up", "down"); "" sends the key to the app. Shift always pages the view;
// a plain one does while the view is scrolled back or when herdr keeps
// lines above the screen (scrollback > 0); with ⌃, ⌥ or ⌘ it is the app's.
func PageKeyScrollsView(e KeyPress, scrollback *int, scrolledBack bool) string {
	if e.Key != "PageUp" && e.Key != "PageDown" {
		return ""
	}
	if e.Meta || e.Ctrl || e.Alt {
		return ""
	}
	dir := "down"
	if e.Key == "PageUp" {
		dir = "up"
	}
	if e.Shift || scrolledBack {
		return dir
	}
	if scrollback != nil && *scrollback > 0 {
		return dir
	}
	return ""
}

// MARK: - The terminal face

// TerminalFontFamilyDefault and TerminalFontSizeDefault are Settings →
// Terminal's defaults.
const (
	TerminalFontFamilyDefault = `Menlo, Monaco, "Courier New", monospace`
	TerminalFontSizeDefault   = 13
)

// nerdFallbackMax is how many installed Nerd Fonts the stack takes, as
// herdr's window does.
const nerdFallbackMax = 8

var (
	nerdName   = lazyre.New(`(?i)nerd font`)
	nerdNF     = lazyre.New(`\bNF[MP]?\b`)
	nerdMono   = lazyre.New(`(?i)\bmono\b|\bNFM\b`)
	nerdSymbol = lazyre.New(`(?i)^symbols nerd font`)
	wordOnly   = lazyre.New(`^[\w-]+$`)
	// Symbols-only Nerd Fonts, named in case the list misses them.
	nerdSymbols  = []string{"Symbols Nerd Font Mono", "Symbols Nerd Font"}
	fontGenerics = map[string]bool{"monospace": true, "ui-monospace": true, "sans-serif": true, "serif": true, "system-ui": true,
		"cursive": true, "fantasy": true, "emoji": true, "math": true}
	fontTail = []string{"ui-monospace", "SFMono-Regular", "Menlo", "Consolas", `"Liberation Mono"`, `"DejaVu Sans Mono"`}
)

// NerdFallbacks is the installed Nerd Fonts to fall back on: symbols-only
// first, then monospaced ones, then by name.
func NerdFallbacks(installed []string) []string {
	seen := map[string]bool{}
	var nerd []string
	for _, n := range installed {
		if (nerdName.MatchString(n) || nerdNF.MatchString(n)) && !seen[n] {
			seen[n] = true
			nerd = append(nerd, n)
		}
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	sort.SliceStable(nerd, func(i, j int) bool {
		a, b := nerd[i], nerd[j]
		if d := b2i(nerdSymbol.MatchString(b)) - b2i(nerdSymbol.MatchString(a)); d != 0 {
			return d < 0
		}
		if d := b2i(nerdMono.MatchString(b)) - b2i(nerdMono.MatchString(a)); d != 0 {
			return d < 0
		}
		return strings.ToLower(a) < strings.ToLower(b) || (strings.EqualFold(a, b) && a < b)
	})
	if len(nerd) > nerdFallbackMax {
		nerd = nerd[:nerdFallbackMax]
	}
	return nerd
}

func trimQuotes(f string) string {
	f = strings.TrimSpace(f)
	f = strings.TrimPrefix(strings.TrimPrefix(f, `"`), "'")
	return strings.TrimSuffix(strings.TrimSuffix(f, `"`), "'")
}

// TerminalFontStack is a font-family stack: the family set for terminals,
// the installed Nerd Fonts, then monospace whatever is installed.
func TerminalFontStack(set string, installed []string) string {
	if strings.TrimSpace(set) == "" {
		set = TerminalFontFamilyDefault
	}
	var named, generic []string
	for _, f := range strings.Split(set, ",") {
		f = trimQuotes(f)
		switch {
		case f == "":
		case fontGenerics[f]:
			generic = append(generic, f)
		default:
			named = append(named, f)
		}
	}
	seen := map[string]bool{}
	var out []string
	add := func(f string) {
		key := strings.ToLower(trimQuotes(f))
		if seen[key] {
			return
		}
		seen[key] = true
		if !strings.HasPrefix(f, `"`) && !fontGenerics[f] && !wordOnly.MatchString(f) {
			f = `"` + strings.ReplaceAll(f, `"`, "") + `"`
		}
		out = append(out, f)
	}
	for _, f := range named {
		add(f)
	}
	for _, f := range append(NerdFallbacks(installed), nerdSymbols...) {
		add(f)
	}
	for _, f := range fontTail {
		add(f)
	}
	for _, f := range generic {
		add(f)
	}
	add("monospace")
	return strings.Join(out, ", ")
}

// MARK: - Reading the screen with its cursor

// ReadScreen is pane.read of the visible screen in color with the cursor
// (nil from a herdr that doesn't say).
func (b *Backend) ReadScreen(ctx context.Context, paneID string) (string, any, bool, error) {
	s, cur, _, _, ok, err := b.readScreen(ctx, paneID)
	return s, cur, ok, err
}

// readScreen is ReadScreen with the mouse reports the program asked for
// (read.mouse; nil for none).
func (b *Backend) readScreen(ctx context.Context, paneID string) (string, any, any, any, bool, error) {
	r, err := b.RPC(ctx, "pane.read", map[string]any{"pane_id": paneID, "source": "visible", "format": "ansi", "cursor": true})
	if err != nil {
		return "", nil, nil, nil, false, err
	}
	rd, _ := r["read"].(map[string]any)
	s, ok := rd["text"].(string)
	return s, rd["cursor"], rd["mouse"], rd["alt"], ok, nil
}

// Wake ends the polling fallback's wait 40ms from now, so what was typed
// shows without it.
func (f *ScreenFeed) Wake() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// n3bCursorCell is ParseAnsi's hook after an OSC with body: past the
// cursor's mark, the next cell is a run of its own with Style.Cursor (its
// blank drawn as a space). It returns where parsing goes on.
func n3bCursorCell(input string, i int, body string, style AnsiStyle, flush func(), out *[]AnsiSpan) int {
	if body != CursorMarkBody || i >= len(input) {
		return i
	}
	e := graphemeEnd(input, i)
	cell := input[i:e]
	if cell == "" || cell == "\x1b" || cell == "\n" {
		return i
	}
	flush()
	if cell == CursorBlank {
		cell = " "
	}
	st := style
	st.Cursor = true
	*out = append(*out, AnsiSpan{Text: cell, Style: st})
	return e
}

// n3bApplyCursor takes the cursor a read came with (none: an older herdr's,
// which says nothing about it); true when it moved.
func n3bApplyCursor(st *ScreenState, cursor []any) bool {
	var c *TerminalCursor
	if len(cursor) > 0 {
		c = CursorFrom(cursor[0])
	}
	if (c == nil) == (st.Cursor == nil) && (c == nil || *c == *st.Cursor) {
		return false
	}
	st.Cursor = c
	return true
}

// n3bPushCursor is a screen push's cursor: its own, or its read's.
func n3bPushCursor(j map[string]any) any {
	if c, ok := j["cursor"]; ok && c != nil {
		return c
	}
	if rd, ok := j["read"].(map[string]any); ok {
		return rd["cursor"]
	}
	return nil
}

// n3bNap is the polling fallback's wait: d, or 40ms after a Wake that comes
// during it.
func n3bNap(ctx context.Context, d time.Duration, wake chan struct{}) {
	select {
	case <-wake: // one from before the nap is no ask to cut it short
	default:
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return
	case <-t.C:
		return
	case <-wake:
	}
	sleepCtx(ctx, 40*time.Millisecond)
}
