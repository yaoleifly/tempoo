// Package herdr holds the herdr client's pieces that are not UI.
package herdr

// What an agent pane shows on its computer: terminal text with SGR colors,
// the cells each character takes, and the screen laid out again at the
// window's width. A port of origin shared/lib/herdr/terminal.ts (itself a port
// of the iOS client's ANSIText, TerminalCells and TerminalReflow), so every
// client reads a pane the same way.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Graphemes splits s into its characters (grapheme clusters): a base and
// what joins it (combining marks, variation selectors, skin tones, a ZWJ
// and what follows, a regional-indicator pair). Close enough to
// Intl.Segmenter for terminal text.
func Graphemes(s string) []string {
	out := make([]string, 0, len(s))
	return appendGraphemes(out, s)
}

func appendGraphemes(out []string, s string) []string {
	i := 0
	for i < len(s) {
		j := graphemeEnd(s, i)
		out = append(out, s[i:j])
		i = j
	}
	return out
}

// graphemeEnd is where the character starting at i ends.
func graphemeEnd(s string, i int) int {
	r, n := utf8.DecodeRuneInString(s[i:])
	j := i + n
	if r == '\r' && j < len(s) && s[j] == '\n' {
		return j + 1
	}
	if r < 0x80 && j < len(s) && s[j] < 0x80 {
		return j // ASCII followed by ASCII: the common case
	}
	ri := isRegional(r)
	for j < len(s) {
		r2, n2 := utf8.DecodeRuneInString(s[j:])
		switch {
		case isExtend(r2):
			j += n2
		case r2 == 0x200d: // ZWJ: it and the next character join
			j += n2
			if j < len(s) {
				_, n3 := utf8.DecodeRuneInString(s[j:])
				j += n3
			}
		case ri && isRegional(r2):
			j += n2
			ri = false
		default:
			return j
		}
	}
	return j
}

func isRegional(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

func isExtend(r rune) bool {
	switch {
	case r >= 0xfe00 && r <= 0xfe0f, r >= 0x1f3fb && r <= 0x1f3ff, r >= 0xe0020 && r <= 0xe007f, r == 0x20e3:
		return true
	case r < 0x300:
		return false
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc)
}

var wideRanges = [][2]rune{
	{0x1100, 0x115f},
	{0x2e80, 0x303e},
	{0x3041, 0x33ff},
	{0x3400, 0x4dbf},
	{0x4e00, 0x9fff},
	{0xa000, 0xa4cf},
	{0xac00, 0xd7a3},
	{0xf900, 0xfaff},
	{0xfe30, 0xfe4f},
	{0xff00, 0xff60},
	{0xffe0, 0xffe6},
	{0x20000, 0x3fffd},
}

// emojiPresentation is Unicode's Emoji_Presentation property.
var emojiPresentation = [][2]rune{
	{0x231a, 0x231b}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0}, {0x23f3, 0x23f3}, {0x25fd, 0x25fe},
	{0x2614, 0x2615}, {0x2648, 0x2653}, {0x267f, 0x267f}, {0x2693, 0x2693}, {0x26a1, 0x26a1},
	{0x26aa, 0x26ab}, {0x26bd, 0x26be}, {0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4},
	{0x26ea, 0x26ea}, {0x26f2, 0x26f3}, {0x26f5, 0x26f5}, {0x26fa, 0x26fa}, {0x26fd, 0x26fd},
	{0x2705, 0x2705}, {0x270a, 0x270b}, {0x2728, 0x2728}, {0x274c, 0x274c}, {0x274e, 0x274e},
	{0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797}, {0x27b0, 0x27b0}, {0x27bf, 0x27bf},
	{0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf},
	{0x1f18e, 0x1f18e}, {0x1f191, 0x1f19a}, {0x1f1e6, 0x1f1ff}, {0x1f201, 0x1f201}, {0x1f21a, 0x1f21a},
	{0x1f22f, 0x1f22f}, {0x1f232, 0x1f236}, {0x1f238, 0x1f23a}, {0x1f250, 0x1f251}, {0x1f300, 0x1f320},
	{0x1f32d, 0x1f335}, {0x1f337, 0x1f37c}, {0x1f37e, 0x1f393}, {0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3},
	{0x1f3e0, 0x1f3f0}, {0x1f3f4, 0x1f3f4}, {0x1f3f8, 0x1f43e}, {0x1f440, 0x1f440}, {0x1f442, 0x1f4fc},
	{0x1f4ff, 0x1f53d}, {0x1f54b, 0x1f54e}, {0x1f550, 0x1f567}, {0x1f57a, 0x1f57a}, {0x1f595, 0x1f596},
	{0x1f5a4, 0x1f5a4}, {0x1f5fb, 0x1f64f}, {0x1f680, 0x1f6c5}, {0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2},
	{0x1f6d5, 0x1f6d7}, {0x1f6dc, 0x1f6df}, {0x1f6eb, 0x1f6ec}, {0x1f6f4, 0x1f6fc}, {0x1f7e0, 0x1f7eb},
	{0x1f7f0, 0x1f7f0}, {0x1f90c, 0x1f93a}, {0x1f93c, 0x1f945}, {0x1f947, 0x1f9ff}, {0x1fa70, 0x1faff},
}

func inRanges(r rune, rs [][2]rune) bool {
	for _, x := range rs {
		if r >= x[0] && r <= x[1] {
			return true
		}
	}
	return false
}

// CellWidth is 2 for East Asian wide characters and emoji, otherwise 1.
func CellWidth(ch string) int {
	ascii := true
	for k := 0; k < len(ch); k++ {
		if ch[k] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return 1
	}
	first, _ := utf8.DecodeRuneInString(ch)
	if strings.ContainsRune(ch, 0xfe0f) || inRanges(first, emojiPresentation) {
		return 2
	}
	if inRanges(first, wideRanges) {
		return 2
	}
	return 1
}

// TextWidth is the cells s takes.
func TextWidth(s string) int {
	n := 0
	for i := 0; i < len(s); {
		j := graphemeEnd(s, i)
		n += CellWidth(s[i:j])
		i = j
	}
	return n
}

// MARK: - ANSI

// ColorKind says how a Color resolves: from the theme or as given.
type ColorKind uint8

const (
	ColorNone       ColorKind = iota
	ColorText                 // var(--foreground)
	ColorSecondary            // var(--muted-foreground)
	ColorBackground           // var(--background)
	ColorRGB
)

// Color is a run's color; the theme ones follow light and dark so black
// and white text stays readable in both.
type Color struct {
	Kind    ColorKind
	R, G, B uint8
}

func (c Color) Set() bool { return c.Kind != ColorNone }

var (
	themeText       = Color{Kind: ColorText}
	themeSecondary  = Color{Kind: ColorSecondary}
	themeBackground = Color{Kind: ColorBackground}
)

// AnsiStyle is the SGR state a run is drawn in.
type AnsiStyle struct {
	Fg, Bg                                Color
	Bold, Dim, Italic, Underline, Inverse bool
	// Cursor: the terminal's cursor is on this cell (n3b: WithCursor).
	Cursor bool
}

// AnsiSpan is a styled run.
type AnsiSpan struct {
	Text  string
	Style AnsiStyle
}

var palette = [8][3]float64{
	{0.0, 0.0, 0.0},
	{0.8, 0.24, 0.24},
	{0.3, 0.69, 0.31},
	{0.8, 0.65, 0.2},
	{0.25, 0.47, 0.85},
	{0.69, 0.35, 0.78},
	{0.24, 0.66, 0.73},
	{0.8, 0.8, 0.8},
}

var bright = [8][3]float64{
	{0.45, 0.45, 0.45},
	{0.95, 0.4, 0.4},
	{0.45, 0.85, 0.45},
	{0.95, 0.85, 0.4},
	{0.45, 0.65, 0.98},
	{0.85, 0.5, 0.92},
	{0.4, 0.85, 0.9},
	{1.0, 1.0, 1.0},
}

func round255(v float64) uint8 { return uint8(math.Round(v * 255)) }

func rgbf(r, g, b float64) Color {
	return Color{Kind: ColorRGB, R: round255(r), G: round255(g), B: round255(b)}
}

func basic(n int, isBright bool) Color {
	if n == 7 && !isBright {
		return themeText
	}
	if n == 0 && !isBright {
		return themeSecondary
	}
	c := palette[n]
	if isBright {
		c = bright[n]
	}
	return rgbf(c[0], c[1], c[2])
}

func indexed(n int) Color {
	switch {
	case n >= 0 && n < 8:
		return basic(n, false)
	case n >= 8 && n < 16:
		return basic(n-8, true)
	case n >= 16 && n < 232:
		v := n - 16
		steps := [6]uint8{0, 95, 135, 175, 215, 255}
		return Color{Kind: ColorRGB, R: steps[v/36], G: steps[v/6%6], B: steps[v%6]}
	case n >= 232 && n < 256:
		w := uint8(8 + (n-232)*10)
		return Color{Kind: ColorRGB, R: w, G: w, B: w}
	}
	return themeText
}

// jsInt is parseInt(x, 10) || 0: the leading digits, else 0.
func jsInt(s string) int {
	s = strings.TrimLeft(s, " \t\n")
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	n, k := 0, 0
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		n = n*10 + int(s[k]-'0')
		if n > 1<<30 {
			n = 1 << 30
		}
		k++
	}
	if neg {
		n = -n
	}
	return n
}

func clampByte(n int) uint8 {
	// rgb(300 0 0) clamps in CSS.
	return uint8(max(0, min(255, n)))
}

func applySGR(params string, s AnsiStyle) AnsiStyle {
	var codes []int
	if params == "" {
		codes = []int{0}
	} else {
		for _, x := range strings.Split(params, ";") {
			if strings.ContainsRune(x, ':') {
				sub := strings.Split(x, ":")
				c0 := jsInt(sub[0])
				switch {
				case (c0 == 38 || c0 == 48) && len(sub) >= 2:
					mode := jsInt(sub[1])
					if mode == 5 && len(sub) >= 3 {
						codes = append(codes, c0, 5, jsInt(sub[2]))
					} else if mode == 2 && len(sub) >= 6 {
						codes = append(codes, c0, 2, jsInt(sub[3]), jsInt(sub[4]), jsInt(sub[5]))
					} else if mode == 2 && len(sub) == 5 {
						codes = append(codes, c0, 2, jsInt(sub[2]), jsInt(sub[3]), jsInt(sub[4]))
					}
				case c0 == 4 && len(sub) >= 2:
					if jsInt(sub[1]) == 0 {
						codes = append(codes, 24)
					} else {
						codes = append(codes, 4)
					}
				default:
					codes = append(codes, c0)
				}
				continue
			}
			codes = append(codes, jsInt(x))
		}
	}
	out := s
	for k := 0; k < len(codes); k++ {
		c := codes[k]
		switch {
		case c == 0:
			out = AnsiStyle{}
		case c == 1:
			out.Bold = true
		case c == 2:
			out.Dim = true
		case c == 3:
			out.Italic = true
		case c == 4:
			out.Underline = true
		case c == 7:
			out.Inverse = true
		case c == 22:
			out.Bold, out.Dim = false, false
		case c == 23:
			out.Italic = false
		case c == 24:
			out.Underline = false
		case c == 27:
			out.Inverse = false
		case c >= 30 && c <= 37:
			out.Fg = basic(c-30, false)
		case c >= 90 && c <= 97:
			out.Fg = basic(c-90, true)
		case c == 39:
			out.Fg = Color{}
		case c >= 40 && c <= 47:
			out.Bg = basic(c-40, false)
		case c >= 100 && c <= 107:
			out.Bg = basic(c-100, true)
		case c == 49:
			out.Bg = Color{}
		case c == 38 || c == 48:
			var col Color
			if k+2 < len(codes) && codes[k+1] == 5 {
				col = indexed(codes[k+2])
				k += 2
			} else if k+4 < len(codes) && codes[k+1] == 2 {
				col = Color{Kind: ColorRGB, R: clampByte(codes[k+2]), G: clampByte(codes[k+3]), B: clampByte(codes[k+4])}
				k += 4
			}
			if c == 38 {
				out.Fg = col
			} else {
				out.Bg = col
			}
		}
	}
	return out
}

// ParseAnsi is terminal output as styled runs; escapes other than SGR
// (cursor moves, OSC titles) are dropped, and so is \r.
func ParseAnsi(input string) []AnsiSpan {
	var out []AnsiSpan
	var style AnsiStyle
	var run strings.Builder
	flush := func() {
		if run.Len() > 0 {
			out = append(out, AnsiSpan{Text: run.String(), Style: style})
		}
		run.Reset()
	}
	i := 0
	for i < len(input) {
		c := input[i]
		if c == 0x1b && i+1 < len(input) {
			next := input[i+1]
			if next == '[' {
				j := i + 2
				for j < len(input) && !(input[j] >= 0x40 && input[j] <= 0x7e) {
					j++
				}
				if j < len(input) && input[j] == 'm' {
					flush()
					style = applySGR(input[i+2:j], style)
				}
				i = j + 1
				continue
			}
			if next == ']' {
				j := i + 2
				for j < len(input) && input[j] != 0x07 && !(input[j] == 0x1b && j+1 < len(input) && input[j+1] == '\\') {
					j++
				}
				body := input[i+2 : min(j, len(input))]
				if j < len(input) && input[j] == 0x07 {
					i = j + 1
				} else {
					i = j + 2
				}
				i = n3bCursorCell(input, i, body, style, flush, &out)
				continue
			}
			if next == 'P' || next == '_' || next == '^' || next == 'X' {
				j := i + 2
				for j < len(input) && input[j] != 0x07 && !(input[j] == 0x1b && j+1 < len(input) && input[j+1] == '\\') {
					j++
				}
				if j < len(input) && input[j] == 0x07 {
					i = j + 1
				} else {
					i = j + 2
				}
				continue
			}
			// A lone ESC and the character after it; that character may be
			// several bytes.
			_, n := utf8.DecodeRuneInString(input[i+1:])
			i += 1 + n
			continue
		}
		if c == 0xef && strings.HasPrefix(input[i:], CursorBlank) {
			run.WriteByte(' ') // n3b: the cursor's blank cell
			i += len(CursorBlank)
			continue
		}
		if c != '\r' {
			run.WriteByte(c)
		}
		i++
	}
	flush()
	return out
}

// StripAnsi is the text without any escape sequences.
func StripAnsi(input string) string {
	if !strings.ContainsRune(input, 0x1b) && !strings.ContainsRune(input, '\r') {
		return input
	}
	var b strings.Builder
	for _, s := range ParseAnsi(input) {
		b.WriteString(s.Text)
	}
	return b.String()
}

// SpanColors are the colors a run is drawn with, after inverse and dim.
// Opacity 0 means none (fully opaque).
func SpanColors(s AnsiStyle) (fg, bg Color, opacity float32) {
	fg, bg = s.Fg, s.Bg
	if s.Inverse {
		nf, nb := bg, fg
		if !nf.Set() {
			nf = themeBackground
		}
		if !nb.Set() {
			nb = themeText
		}
		fg, bg = nf, nb
	}
	if fg.Set() {
		if s.Dim {
			return fg, bg, 0.6
		}
		return fg, bg, 0
	}
	if s.Dim {
		return themeSecondary, bg, 0
	}
	return Color{}, bg, 0
}

// AnsiLines is styled runs split into lines; a style carries across a
// newline as in a terminal.
func AnsiLines(input string) [][]AnsiSpan {
	lines := [][]AnsiSpan{nil}
	for _, span := range ParseAnsi(input) {
		parts := strings.Split(span.Text, "\n")
		for k, text := range parts {
			if k > 0 {
				lines = append(lines, nil)
			}
			if text != "" {
				lines[len(lines)-1] = append(lines[len(lines)-1], AnsiSpan{Text: text, Style: span.Style})
			}
		}
	}
	return lines
}

// TrimTrailingBlankLines drops the blank lines at the end.
func TrimTrailingBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	for len(lines) > 0 && !strings.Contains(lines[len(lines)-1], CursorMark) && strings.TrimSpace(StripAnsi(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

var ruleRuns = lazyre.New(`[─━═]{4,}`)

// FittingRules shortens runs of rule characters (───) so no line is wider
// than columns. A separator drawn across the pane would otherwise wrap onto
// a second line.
func FittingRules(s string, columns int) string {
	lines := strings.Split(s, "\n")
	for li, line := range lines {
		excess := TextWidth(StripAnsi(line)) - columns
		if excess <= 0 {
			continue
		}
		runs := ruleRuns.FindAllStringIndex(line, -1)
		out := line
		for k := len(runs) - 1; k >= 0 && excess > 0; k-- {
			m := runs[k]
			seg := line[m[0]:m[1]]
			n := utf8.RuneCountInString(seg)
			cut := min(excess, n-1)
			first, _ := utf8.DecodeRuneInString(seg)
			out = out[:m[0]] + strings.Repeat(string(first), n-cut) + out[m[1]:]
			excess -= cut
		}
		lines[li] = out
	}
	return strings.Join(lines, "\n")
}

// MARK: - Reflow

// token is a character and the cells it takes, or an escape (esc != "").
type token struct {
	esc string
	ch  string
	w   int
}

func (t token) isChar() bool { return t.esc == "" }

var spaceTok = token{ch: " ", w: 1}

// painted is a space drawn on a background, such as the empty part of a
// meter or a highlighted tab's padding: it shows, so it is never a place to
// break or a gap to close.
const painted = " "

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, r := range s {
		m[string(r)] = true
	}
	return m
}

var (
	barCells    = setOf("█▉▊▋▌▍▎▏░▒▓" + painted)
	boxLeading  = setOf("│┃║╭╮╰╯├┤┌┐└┘─━═▐▌█" + painted)
	boxTrailing = setOf("│┃║╮╯┐┘┤─━═")
)

type line struct{ tokens []token }

func parseLine(raw string) line {
	it := Graphemes(raw)
	if len(it) > 0 && it[len(it)-1] == "\r" {
		it = it[:len(it)-1]
	}
	var tokens []token
	i := 0
	for i < len(it) {
		c := it[i]
		if c == "\x1b" {
			j := i + 1
			if j < len(it) && it[j] == "[" {
				j++
				for j < len(it) && !(len(it[j]) == 1 && it[j][0] >= 0x40 && it[j][0] <= 0x7e) {
					j++
				}
				j++
			} else if j < len(it) && (it[j] == "]" || it[j] == "P" || it[j] == "_" || it[j] == "^" || it[j] == "X") {
				for j < len(it) && it[j] != "\x07" && !(it[j] == "\x1b" && j+1 < len(it) && it[j+1] == "\\") {
					j++
				}
				if j < len(it) && it[j] == "\x1b" {
					j += 2
				} else {
					j++
				}
			} else {
				j++
			}
			j = min(j, len(it))
			tokens = append(tokens, token{esc: strings.Join(it[i:j], "")})
			i = j
			continue
		}
		if c != "\r" {
			tokens = append(tokens, token{ch: c, w: CellWidth(c)})
		}
		i++
	}
	return line{tokens}
}

func (l line) chars() []token {
	out := make([]token, 0, len(l.tokens))
	for _, t := range l.tokens {
		if t.isChar() {
			out = append(out, t)
		}
	}
	return out
}

func (l line) text() string {
	var b strings.Builder
	for _, t := range l.tokens {
		if t.isChar() {
			b.WriteString(t.ch)
		} else {
			b.WriteString(t.esc)
		}
	}
	return b.String()
}

// width is the cells up to the last character that isn't a space.
func (l line) width() int {
	cs := l.chars()
	last := len(cs) - 1
	for last >= 0 && (cs[last].ch == " " || cs[last].ch == painted) {
		last--
	}
	n := 0
	for k := 0; k <= last; k++ {
		n += cs[k].w
	}
	return n
}

func (l line) isBlank() bool {
	for _, t := range l.tokens {
		if t.isChar() && t.ch != " " {
			return false
		}
	}
	return true
}

func (l line) indent() int {
	n := 0
	for _, c := range l.chars() {
		if c.ch != " " {
			break
		}
		n++
	}
	return n
}

func (l line) isBoxy() bool {
	var cs []string
	for _, c := range l.chars() {
		if c.ch != " " {
			cs = append(cs, c.ch)
		}
	}
	if len(cs) == 0 {
		return false
	}
	return boxLeading[cs[0]] || boxTrailing[cs[len(cs)-1]]
}

var listMarker = lazyre.New(`^(?:\d{1,3}[.)]|[^\p{L}\p{N}]{1,2})$`)

// textStart is where the text starts after a list marker (`⏺ `, `- `,
// `1. `, `⎿  `), so wrapped lines line up under it.
func (l line) textStart() int {
	chs := l.chars()
	start := l.indent()
	end := start
	for end < len(chs) && chs[end].ch != " " {
		end++
	}
	var mk strings.Builder
	for _, c := range chs[start:end] {
		mk.WriteString(c.ch)
	}
	marker := mk.String()
	// [^\p{L}\p{N}]{1,2} counts UTF-16 units in JS; graphemes here, which
	// agree for the markers TUIs draw.
	if end >= len(chs) || marker == "" || !listMarker.MatchString(marker) {
		return start
	}
	text := end
	for text < len(chs) && chs[text].ch == " " {
		text++
	}
	if text < len(chs) {
		return text
	}
	return start
}

// firstWord is the cells the first word takes; a wide (CJK) character is
// a word by itself.
func (l line) firstWord() (width int, wide bool) {
	cs := l.chars()
	k := 0
	for k < len(cs) && cs[k].ch == " " {
		k++
	}
	if k >= len(cs) {
		return 0, false
	}
	if cs[k].w == 2 {
		return 2, true
	}
	n := 0
	for k < len(cs) && cs[k].ch != " " && cs[k].w == 1 {
		n += cs[k].w
		k++
	}
	return n, false
}

func (l line) endsWide() bool {
	cs := l.chars()
	for k := len(cs) - 1; k >= 0; k-- {
		if cs[k].ch != " " {
			return cs[k].w == 2
		}
	}
	return false
}

func (l line) trimmingTrailingSpaces() line {
	t := append([]token(nil), l.tokens...)
	var kept []token
	for len(t) > 0 {
		last := t[len(t)-1]
		if last.isChar() && (last.ch == " " || last.ch == painted) {
			t = t[:len(t)-1]
		} else if !last.isChar() {
			kept = append([]token{last}, kept...)
			t = t[:len(t)-1]
		} else {
			break
		}
	}
	return line{append(t, kept...)}
}

func (l line) droppingIndent(n int) []token {
	left := n
	out := make([]token, 0, len(l.tokens))
	for _, tok := range l.tokens {
		if left > 0 && tok.isChar() && tok.ch == " " {
			left--
			continue
		}
		out = append(out, tok)
	}
	return out
}

// Reflow is raw as the pane drew it at paneColumns, laid out at width.
func Reflow(raw string, paneColumns, width int) string {
	if width < 8 {
		return raw
	}
	var rows []line
	for _, s := range strings.Split(PaintingSpaces(raw), "\n") {
		rows = append(rows, parseLine(s))
	}
	// A TUI often wraps a little short of the pane's edge: the widest
	// written line says where.
	written, seen := 0, false
	for _, r := range rows {
		if !r.isBoxy() {
			written = max(written, r.width())
			seen = true
		}
	}
	if !seen {
		written = paneColumns
	}
	wa := paneColumns
	if written >= paneColumns*3/5 {
		wa = written
	}
	wrapAt := max(1, min(paneColumns, wa))
	const slack = 3

	var out []string
	i := 0
	for i < len(rows) {
		ln := rows[i]
		if ln.isBoxy() {
			out = append(out, wrap(fitBox(ln, width), 0, width)...)
			i++
			continue
		}
		hang := ln.textStart()
		row := ln
		for i+1 < len(rows) {
			next := rows[i+1]
			if next.isBlank() || next.isBoxy() {
				break
			}
			rowWidth := row.width()
			// The terminal's own wrap: the row filled the pane, and the
			// rest went on the next row from its first column.
			soft := rowWidth >= paneColumns && next.indent() == 0
			nw, nwide := next.firstWord()
			if soft {
				hang = 0
			} else {
				// A TUI's wrap: what follows lines up under the text, is no
				// new list item, and its first word didn't fit.
				if next.indent() != hang || next.textStart() != next.indent() {
					break
				}
				need := nw
				if !(nwide || row.endsWide()) {
					need++
				}
				if !(rowWidth+need > wrapAt-slack) {
					break
				}
			}
			var tokens []token
			if soft {
				tokens = append([]token(nil), ln.tokens...)
			} else {
				tokens = append([]token(nil), ln.trimmingTrailingSpaces().tokens...)
			}
			if !soft && !(nwide || row.endsWide()) {
				tokens = append(tokens, spaceTok)
			}
			drop := hang
			if soft {
				drop = 0
			}
			tokens = append(tokens, next.droppingIndent(drop)...)
			ln = line{tokens}
			row = next
			i++
		}
		out = append(out, wrap(ln.trimmingTrailingSpaces(), min(hang, width/3), width)...)
		i++
	}
	return strings.Join(out, "\n")
}

// PaintingSpaces is raw with each space drawn on a background (or in
// reverse video) made painted, the style carried from line to line.
func PaintingSpaces(raw string) string {
	if !strings.Contains(raw, "\x1b[") {
		return raw
	}
	bg, reverse := false, false
	apply := func(params string) {
		ps := strings.Split(params, ";")
		for k := 0; k < len(ps); k++ {
			// `48:5:102` carries its color in one parameter, `48;5;102` in
			// the next ones.
			colon := strings.Contains(ps[k], ":")
			code := 0
			if v, err := strconv.ParseFloat(strings.TrimSpace(strings.Split(ps[k], ":")[0]), 64); err == nil {
				code = int(v)
			}
			skip := 0
			if !colon && k+1 < len(ps) {
				if ps[k+1] == "5" {
					skip = 2
				} else {
					skip = 4
				}
			}
			switch {
			case code == 0:
				bg, reverse = false, false
			case code == 7:
				reverse = true
			case code == 27:
				reverse = false
			case (code >= 40 && code <= 47) || (code >= 100 && code <= 107):
				bg = true
			case code == 49:
				bg = false
			case code == 48:
				bg = true
				k += skip
			case code == 38 || code == 58:
				k += skip
			}
		}
	}
	var b strings.Builder
	b.Grow(len(raw))
	i := 0
	for i < len(raw) {
		c := raw[i]
		if c == ' ' {
			if bg || reverse {
				b.WriteString(painted)
			} else {
				b.WriteByte(' ')
			}
			i++
			continue
		}
		if c == 0x1b && i+1 < len(raw) && raw[i+1] == '[' {
			// \x1b\[([0-9;:?]*)([\x40-\x7e])
			j := i + 2
			for j < len(raw) && (raw[j] >= '0' && raw[j] <= '9' || raw[j] == ';' || raw[j] == ':' || raw[j] == '?') {
				j++
			}
			if j < len(raw) && raw[j] >= 0x40 && raw[j] <= 0x7e {
				if raw[j] == 'm' {
					apply(raw[i+2 : j])
				}
				b.WriteString(raw[i : j+1])
				i = j + 1
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// shrinkingBars is a meter wider than width shrunk to fit, keeping evenly
// spaced cells so it stays as full as it was.
func shrinkingBars(l line, width int) line {
	excess := l.width() - width
	if excess <= 0 {
		return l
	}
	var runs [][]int
	var run []int
	for k, tok := range l.tokens {
		if !tok.isChar() {
			continue
		}
		if barCells[tok.ch] {
			run = append(run, k)
		} else {
			if len(run) >= 10 {
				runs = append(runs, run)
			}
			run = nil
		}
	}
	if len(run) >= 10 {
		runs = append(runs, run)
	}
	drop := map[int]bool{}
	sort.SliceStable(runs, func(a, b int) bool { return len(runs[a]) > len(runs[b]) })
	for _, r := range runs {
		if excess <= 0 {
			break
		}
		keep := max(8, len(r)-excess)
		if keep >= len(r) {
			continue
		}
		kept := map[int]bool{}
		for i := 0; i < keep; i++ {
			kept[r[i*len(r)/keep]] = true
		}
		for _, k := range r {
			if !kept[k] {
				drop[k] = true
			}
		}
		excess -= len(r) - keep
	}
	if len(drop) == 0 {
		return l
	}
	return l.without(drop)
}

func (l line) without(drop map[int]bool) line {
	out := make([]token, 0, len(l.tokens))
	for k, t := range l.tokens {
		if !drop[k] {
			out = append(out, t)
		}
	}
	return line{out}
}

// fitBox is a boxed line made to fit: rules shortened and the padding
// before the right edge taken in.
func fitBox(l line, width int) line {
	fitted := parseLine(FittingRules(l.text(), width)).trimmingTrailingSpaces()
	excess := fitted.width() - width
	edge := -1
	for k := len(fitted.tokens) - 1; k >= 0; k-- {
		t := fitted.tokens[k]
		if t.isChar() && boxTrailing[t.ch] {
			edge = k
			break
		}
	}
	if excess <= 0 || edge < 0 {
		return fitted
	}
	var gap []int
	for k := edge - 1; k >= 0; k-- {
		t := fitted.tokens[k]
		if t.isChar() {
			if t.ch == " " {
				gap = append(gap, k)
			} else {
				break
			}
		}
	}
	tokens := append([]token(nil), fitted.tokens...)
	// Collected right to left, so removing in order never shifts one still
	// to remove.
	if len(gap) > 0 {
		g := gap[:len(gap)-1]
		if len(g) > excess {
			g = g[:excess]
		}
		for _, idx := range g {
			tokens = append(tokens[:idx], tokens[idx+1:]...)
		}
	}
	return line{tokens}
}

// closingGaps closes the widest gaps of a line too wide to two spaces, as
// far as it takes to fit.
func closingGaps(l line, width int) line {
	excess := l.width() - width
	if excess <= 0 {
		return l
	}
	lead := -1
	for k, t := range l.tokens {
		if t.isChar() && t.ch != " " {
			lead = k
			break
		}
	}
	if lead < 0 {
		lead = 0
	}
	var gaps [][]int
	var run []int
	for k, tok := range l.tokens {
		if k < lead || !tok.isChar() {
			continue
		}
		if tok.ch == " " {
			run = append(run, k)
		} else {
			if len(run) >= 4 {
				gaps = append(gaps, run)
			}
			run = nil
		}
	}
	if len(gaps) == 0 {
		return l
	}
	sorted := append([][]int(nil), gaps...)
	sort.SliceStable(sorted, func(a, b int) bool { return len(sorted[a]) > len(sorted[b]) })
	drop := map[int]bool{}
	for _, gap := range sorted {
		if excess <= 0 {
			break
		}
		cut := min(excess, len(gap)-2)
		for _, k := range gap[:max(cut, 0)] {
			drop[k] = true
		}
		excess -= cut
	}
	return l.without(drop)
}

func charWidth(ts []token) int {
	n := 0
	for _, t := range ts {
		if t.isChar() {
			n += t.w
		}
	}
	return n
}

// wrap breaks one logical line into rows of at most width cells, each
// continuation indented by hang.
func wrap(input line, hang, width int) []string {
	ln := closingGaps(shrinkingBars(input, width), width)
	if ln.width() <= width {
		return []string{ln.text()}
	}
	var rows []string
	var current []token
	used := 0
	type brk struct {
		index int
		space bool
	}
	var breakAt *brk
	pad := make([]token, hang)
	for k := range pad {
		pad[k] = spaceTok
	}
	emit := func(index int, dropSpace bool) {
		end := index
		if dropSpace {
			end = index - 1
		}
		rows = append(rows, line{append([]token(nil), current[:end]...)}.trimmingTrailingSpaces().text())
		// Escapes on the row just written still apply to the next one, as
		// the parser carries style across lines.
		rest := current[index:]
		k := 0
		for k < len(rest) && rest[k].isChar() && rest[k].ch == " " {
			k++
		}
		rest = rest[k:]
		next := make([]token, 0, len(pad)+len(rest))
		next = append(next, pad...)
		next = append(next, rest...)
		current = next
		used = charWidth(current)
		breakAt = nil
	}
	for _, tok := range ln.tokens {
		if !tok.isChar() {
			current = append(current, tok)
			continue
		}
		c, w := tok.ch, tok.w
		if used+w > width && used > hang {
			if c == " " {
				emit(len(current), false)
				continue
			}
			// Break at the last space unless that leaves the row mostly
			// empty; a longer word is cut where it is.
			if b := breakAt; b != nil && b.index > hang && (line{current[:b.index]}).width()*2 >= width {
				emit(b.index, b.space)
			} else {
				emit(len(current), false)
			}
		}
		if w == 2 && used > hang {
			breakAt = &brk{len(current), false}
		}
		current = append(current, tok)
		used += w
		if c == " " {
			breakAt = &brk{len(current), true}
		} else if w == 2 {
			breakAt = &brk{len(current), false}
		}
	}
	tail := line{current}.trimmingTrailingSpaces()
	if !tail.isBlank() || len(rows) == 0 {
		rows = append(rows, tail.text())
	}
	return rows
}

// ScreenBackground is the color a full-screen app paints its whole screen
// with, if it does (origin screenBackground). A read of the screen drops each
// row's trailing blank cells and the blank rows, so a screen painted black
// would show the view's own background around its text. When most rows start
// on the same painted color, that is the screen's. fg is the text color left
// in the default color is drawn in on it, readable (Kind ColorNone for a
// theme color, which keeps the view's own); ok is false when the screen
// paints no background of its own.
func ScreenBackground(lines [][]AnsiSpan) (bg, fg Color, ok bool) {
	// Counted in first-seen order, so a tie goes to the first color, as origin's Map.
	var colors []Color
	var counts, firsts []int
	rows := 0
	for _, spans := range lines {
		if len(spans) == 0 {
			continue
		}
		rows++
		_, b, _ := SpanColors(spans[0].Style)
		if !b.Set() {
			continue
		}
		k := 0
		for k < len(colors) && colors[k] != b {
			k++
		}
		if k == len(colors) {
			colors = append(colors, b)
			counts = append(counts, 0)
			firsts = append(firsts, rows-1)
		}
		counts[k]++
	}
	if rows < 3 {
		return Color{}, Color{}, false
	}
	n, first := 0, 0
	for k, c := range counts {
		if c > n {
			bg, n, first = colors[k], c, firsts[k]
		}
	}
	if !bg.Set() || float64(n) < float64(rows)*0.6 {
		return Color{}, Color{}, false
	}
	// A screen painted whole is painted from its top (a title bar of its
	// own color above is allowed). Rows painted only further down are a
	// program's input box (codex's composer, grown taller by each Ctrl+J
	// newline) under a short screen, not the screen's own color: taken for
	// it, it turned the whole view dark (xsw on Discord).
	if first > 1 {
		return Color{}, Color{}, false
	}
	// Text left in the default color stays readable on the painted screen.
	if bg.Kind == ColorRGB {
		if 0.2126*float64(bg.R)+0.7152*float64(bg.G)+0.0722*float64(bg.B) < 128 {
			fg = Color{Kind: ColorRGB, R: 230, G: 230, B: 230}
		} else {
			fg = Color{Kind: ColorRGB, R: 26, G: 26, B: 26}
		}
	}
	return bg, fg, true
}

// ScreenOwnsDarkText reports whether a screen painted with dark grey RGB bg
// paints its own explicit text colors on that canvas (like Grok Build or
// OpenCode on #141414), rather than leaving text in the terminal's default
// color (like Codex shading a panel dark grey).
func ScreenOwnsDarkText(lines [][]AnsiSpan, bg Color) bool {
	if bg.Kind != ColorRGB {
		return false
	}
	hi, lo := max(bg.R, bg.G, bg.B), min(bg.R, bg.G, bg.B)
	if hi > 96 || hi-lo > 24 {
		return false
	}
	own, def := 0, 0
	for _, spans := range lines {
		for _, sp := range spans {
			text := strings.TrimSpace(sp.Text)
			if text == "" {
				continue
			}
			fgc, bgc, _ := SpanColors(sp.Style)
			if bgc != bg {
				continue
			}
			n := utf8.RuneCountInString(text)
			switch fgc.Kind {
			case ColorNone, ColorText:
				def += n
			case ColorRGB:
				fhi, flo := max(fgc.R, fgc.G, fgc.B), min(fgc.R, fgc.G, fgc.B)
				if fhi-flo > 24 || fhi < 96 || fhi > 176 {
					own += n
				}
			}
		}
	}
	return own > 0 && own >= def
}
