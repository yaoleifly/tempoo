package herdr

// B88: the choice waiting on an agent's screen (parsePrompt in
// shared/lib/herdr/prompt.ts, with graphemes and cellWidth from
// shared/lib/herdr/terminal.ts), the keys that answer it (answerSteps in
// electron/herdr/watch.ts) and the "trust this folder?" screen
// (trustPrompt in electron/herdr/prompt.ts). JavaScript's \s, ., trim and
// /i are spelled out: Go's differ.

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// jsS is JavaScript's \s; jsDot is its . without the s flag.
const (
	jsS   = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	jsDot = `[^\n\r\x{2028}\x{2029}]`
)

var (
	optionRe  = lazyre.New(`^([❯›>]` + jsS + `*)?([0-9]{1,2})[.)](?:` + jsS + `+(` + jsDot + `+))?$`)
	closingRe = lazyre.New(`^([❯›>]` + jsS + `*)?(Submit|Next)(` + jsS + `{3,}` + jsDot + `*)?$`)
	boxRe     = lazyre.New(`^\[([ xX✓✔☒])\]` + jsS + `+`)
	// A row that starts inside the first column's frame, or ends at one.
	promptInsetRe = lazyre.New(`^(?:` + jsS + `|[│┃║])`)
	promptWallRe  = lazyre.New(`[│┃║]` + jsS + `*$`)
	// hintRe is HINT: the keys line under a dialog's choices.
	hintRe = lazyre.New(`(\b(` + ci("enter") + `|` + ci("return") + `)\b|⏎|↵)` + jsS + `*(` + ci("to") + jsS + `+)?(` +
		ci("select") + `|` + ci("confirm") + `|` + ci("continue") + `|` + ci("submit") + `|` + ci("choose") + `|` + ci("toggle") + `)\b|\b` +
		ci("esc") + `(` + ci("ape") + `)?\b` + jsS + `*(` + ci("to") + jsS + `+)?(` + ci("cancel") + `|` + ci("go back") + `|` + ci("back") + `|` +
		ci("close") + `|` + ci("dismiss") + `|` + ci("exit") + `|` + ci("skip") + `)\b`)
	parenRe = lazyre.New(`\([^()]*\)`)
)

// ci spells out JavaScript's /i (without u) for an ASCII word: Go's (?i)
// also folds ſ and K into s and k.
func ci(word string) string {
	var b strings.Builder
	for _, r := range word {
		if r >= 'a' && r <= 'z' {
			b.WriteString("[" + string(r) + string(r-32) + "]")
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func jsTrim(s string) string { return jsonx.TrimJS(s) }

func hasNonSpace(s string) bool {
	for _, r := range s {
		if !jsonx.IsJSSpace(r) {
			return true
		}
	}
	return false
}

func allIn(s, set string) bool {
	for _, r := range s {
		if !strings.ContainsRune(set, r) {
			return false
		}
	}
	return true
}

// asciiLower lowers A–Z only: JavaScript's /i without the u flag never
// folds a character outside ASCII onto one inside it.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

type promptOption struct {
	number   string
	label    string
	selected bool
	checked  *bool
	keys     [][]string
}

type promptContext struct {
	title   string
	detail  []string
	command *string
	notes   []string
	// clipped: the panel runs past the top of the screen.
	clipped bool
	// raw: the rows above the question as the screen shows them, when they
	// read as no panel.
	raw *string
}

type promptSubmit struct {
	label string
	row   int
}

type pendingPrompt struct {
	question *string
	options  []promptOption
	context  *promptContext
	submit   *promptSubmit
	cursor   *int
	// hints is the keys line under the choices ("Esc to cancel · Tab to amend").
	hints *string
}

func strs(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// json is the prompt as JSON.stringify writes it.
func (p *pendingPrompt) json() *jsonx.Object {
	o := jsonx.NewObject()
	if p.question != nil {
		o.Set("question", *p.question)
	} else {
		o.Set("question", nil)
	}
	opts := make([]any, len(p.options))
	for i, op := range p.options {
		x := jsonx.NewObject()
		x.Set("number", op.number)
		x.Set("label", op.label)
		x.Set("selected", op.selected)
		if op.checked != nil {
			x.Set("checked", *op.checked)
		} else {
			x.Set("checked", nil)
		}
		if len(op.keys) > 0 {
			ks := make([]any, len(op.keys))
			for j, grp := range op.keys {
				ks[j] = strs(grp)
			}
			x.Set("keys", ks)
		}
		opts[i] = x
	}
	o.Set("options", opts)
	if c := p.context; c != nil {
		x := jsonx.NewObject()
		x.Set("title", c.title)
		x.Set("detail", strs(c.detail))
		if c.command != nil {
			x.Set("command", *c.command)
		} else {
			x.Set("command", nil)
		}
		x.Set("notes", strs(c.notes))
		if c.clipped {
			x.Set("clipped", true)
		}
		if c.raw != nil {
			x.Set("raw", *c.raw)
		}
		o.Set("context", x)
	} else {
		o.Set("context", nil)
	}
	if p.submit != nil {
		x := jsonx.NewObject()
		x.Set("label", p.submit.label)
		x.Set("row", float64(p.submit.row))
		o.Set("submit", x)
	} else {
		o.Set("submit", nil)
	}
	if p.cursor != nil {
		o.Set("cursor", float64(*p.cursor))
	} else {
		o.Set("cursor", nil)
	}
	if p.hints != nil {
		o.Set("hints", *p.hints)
	}
	return o
}

func rowOfOption(p *pendingPrompt, i int) int {
	if p.submit != nil && i >= p.submit.row {
		return i + 1
	}
	return i
}

func stepsTo(p *pendingPrompt, row int) (int, bool) {
	if p.cursor == nil {
		return 0, false
	}
	return row - *p.cursor, true
}

// writeInOpen is what agy's write-in field says while it is empty: the row
// is "Write-in..." until Enter, or its number, opens the field.
const writeInOpen = "Write-in reply"

// isWriteIn: agy's own row for the user's words. Claude Code's "Type
// something" takes them as soon as the cursor is on it; here Enter opens a
// field first, and until then letters are dropped and a digit picks a row.
func isWriteIn(label string) bool {
	return label == "Write-in..." || label == "Write-in…" || strings.HasPrefix(label, writeInOpen)
}

func isFreeText(p *pendingPrompt, i int) bool {
	option := p.options[i]
	if strings.HasPrefix(option.label, "Type something") || isWriteIn(option.label) {
		return true
	}
	if p.submit == nil || option.checked == nil {
		return false
	}
	last := -1
	for k, o := range p.options {
		if o.checked != nil {
			last = k
		}
	}
	return i == last
}

func moveKeys(n int) []string {
	k := "down"
	if n < 0 {
		k, n = "up", -n
	}
	out := make([]string, n)
	for i := range out {
		out[i] = k
	}
	return out
}

func isFrame(r rune) bool { return r == '│' || r == '┃' || r == '║' || jsonx.IsJSSpace(r) }

// promptHard reports a screen whose grapheme clusters this port does not
// split the way Intl.Segmenter does (ZWJ sequences, conjoining jamo, the
// Indic conjuncts, Prepend characters) or whose emoji are newer than its
// Emoji_Presentation table. The caller defers when it still can.
func promptHard(screen string) bool {
	for _, r := range screen {
		switch {
		case r == 0x200d, r >= 0x1100 && r <= 0x11ff, r >= 0xa960 && r <= 0xa97f, r >= 0xd7b0 && r <= 0xd7ff,
			r >= 0x0900 && r <= 0x0d7f, r >= 0x1000 && r <= 0x109f, r >= 0x1a20 && r <= 0x1aaf, r >= 0xaa60 && r <= 0xaa7f,
			r >= 0x11700 && r <= 0x1174f, isPrepend(r), r == utf8.RuneError:
			return true
		case r >= 0x1fa70 && r <= 0x1faff && !inRanges(r, emojiPresentation):
			return true
		}
	}
	return false
}

func isPrepend(r rune) bool {
	switch {
	case r >= 0x0600 && r <= 0x0605, r == 0x06dd, r == 0x070f, r == 0x0890, r == 0x0891, r == 0x08e2,
		r == 0x110bd, r == 0x110cd, r == 0x111c2, r == 0x111c3, r == 0x1193f, r == 0x11941, r == 0x11a3a,
		r >= 0x11a84 && r <= 0x11a89, r == 0x11d46, r == 0x11f02:
		return true
	}
	return false
}

func isRI(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// isGraphemeControl is Grapheme_Cluster_Break=Control (CR and LF apart).
func isGraphemeControl(r rune) bool {
	if r == 0x200c || r == 0x200d || (r >= 0xe0020 && r <= 0xe007f) || isPrepend(r) {
		return false
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// joins reports whether r continues the cluster before it (Extend,
// SpacingMark, ZWJ).
func joins(r rune) bool {
	switch {
	case r == 0x200c || r == 0x200d || r == 0xff9e || r == 0xff9f || r == 0x0e33 || r == 0x0eb3:
		return true
	case r >= 0x1f3fb && r <= 0x1f3ff, r >= 0xe0020 && r <= 0xe007f:
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc)
}

// graphemes is Intl.Segmenter's grapheme clusters for the text promptHard
// lets through.
func graphemes(s string) []string {
	var out []string
	start := 0
	var prev rune = -1
	ris := 0
	for i, r := range s {
		if prev >= 0 {
			brk := true
			switch {
			case prev == '\r' && r == '\n':
				brk = false
			case prev == '\r' || prev == '\n' || isGraphemeControl(prev):
			case r == '\r' || r == '\n' || isGraphemeControl(r):
			case joins(r):
				brk = false
			case isRI(prev) && isRI(r) && ris%2 == 1:
				brk = false
			}
			if brk {
				out = append(out, s[start:i])
				start = i
				ris = 0
			}
		}
		if isRI(r) {
			ris++
		} else if !joins(r) {
			ris = 0
		}
		prev = r
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

type runeRange struct{ lo, hi rune }

func inRanges(r rune, rs []runeRange) bool {
	for _, x := range rs {
		if r >= x.lo && r <= x.hi {
			return true
		}
	}
	return false
}

var wideRanges = []runeRange{
	{0x1100, 0x115f}, {0x2e80, 0x303e}, {0x3041, 0x33ff}, {0x3400, 0x4dbf}, {0x4e00, 0x9fff}, {0xa000, 0xa4cf},
	{0xac00, 0xd7a3}, {0xf900, 0xfaff}, {0xfe30, 0xfe4f}, {0xff00, 0xff60}, {0xffe0, 0xffe6}, {0x20000, 0x3fffd},
}

// emojiPresentation is Emoji_Presentation=Yes (Unicode 15.1).
var emojiPresentation = []runeRange{
	{0x231a, 0x231b}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0}, {0x23f3, 0x23f3}, {0x25fd, 0x25fe}, {0x2614, 0x2615},
	{0x2648, 0x2653}, {0x267f, 0x267f}, {0x2693, 0x2693}, {0x26a1, 0x26a1}, {0x26aa, 0x26ab}, {0x26bd, 0x26be},
	{0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea}, {0x26f2, 0x26f3}, {0x26f5, 0x26f5},
	{0x26fa, 0x26fa}, {0x26fd, 0x26fd}, {0x2705, 0x2705}, {0x270a, 0x270b}, {0x2728, 0x2728}, {0x274c, 0x274c},
	{0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797}, {0x27b0, 0x27b0}, {0x27bf, 0x27bf},
	{0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf}, {0x1f18e, 0x1f18e},
	{0x1f191, 0x1f19a}, {0x1f1e6, 0x1f1ff}, {0x1f201, 0x1f201}, {0x1f21a, 0x1f21a}, {0x1f22f, 0x1f22f},
	{0x1f232, 0x1f236}, {0x1f238, 0x1f23a}, {0x1f250, 0x1f251}, {0x1f300, 0x1f320}, {0x1f32d, 0x1f335},
	{0x1f337, 0x1f37c}, {0x1f37e, 0x1f393}, {0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3}, {0x1f3e0, 0x1f3f0},
	{0x1f3f4, 0x1f3f4}, {0x1f3f8, 0x1f43e}, {0x1f440, 0x1f440}, {0x1f442, 0x1f4fc}, {0x1f4ff, 0x1f53d},
	{0x1f54b, 0x1f54e}, {0x1f550, 0x1f567}, {0x1f57a, 0x1f57a}, {0x1f595, 0x1f596}, {0x1f5a4, 0x1f5a4},
	{0x1f5fb, 0x1f64f}, {0x1f680, 0x1f6c5}, {0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2}, {0x1f6d5, 0x1f6d7},
	{0x1f6dc, 0x1f6df}, {0x1f6eb, 0x1f6ec}, {0x1f6f4, 0x1f6fc}, {0x1f7e0, 0x1f7eb}, {0x1f7f0, 0x1f7f0},
	{0x1f90c, 0x1f93a}, {0x1f93c, 0x1f945}, {0x1f947, 0x1f9ff}, {0x1fa70, 0x1fa7c}, {0x1fa80, 0x1fa88},
	{0x1fa90, 0x1fabd}, {0x1fabf, 0x1fac5}, {0x1face, 0x1fadb}, {0x1fae0, 0x1fae8}, {0x1faf0, 0x1faf8},
}

// cellWidth is 2 for East Asian wide characters and emoji, otherwise 1.
func cellWidth(ch string) int {
	ascii := true
	for i := 0; i < len(ch); i++ {
		if ch[i] > 0x7f {
			ascii = false
			break
		}
	}
	if ascii {
		return 1
	}
	first, _ := utf8.DecodeRuneInString(ch)
	if strings.ContainsRune(ch, 0xfe0f) || inRanges(first, emojiPresentation) || inRanges(first, wideRanges) {
		return 2
	}
	return 1
}

// dividerColumn is the display column of a vertical divider most rows
// cross with content on both its left and right; -1 for none.
func dividerColumn(lines []string) int {
	hits := map[int]int{}
	texted := map[int]int{}
	righted := map[int]int{}
	var order []int
	rows := 0
	var pendingBuf [4]int
	for _, line := range lines {
		if !hasNonSpace(line) {
			continue
		}
		rows++
		col := 0
		text := false
		pending := pendingBuf[:0]
		for _, ch := range graphemes(line) {
			if ch == "│" || ch == "┃" || ch == "║" {
				if col > 0 {
					if _, ok := hits[col]; !ok {
						order = append(order, col)
					}
					hits[col]++
					pending = append(pending, col)
				}
				if text {
					texted[col]++
				}
			} else if hasNonSpace(ch) {
				text = true
				for _, pc := range pending {
					righted[pc]++
				}
				pending = pending[:0]
			}
			col += cellWidth(ch)
		}
	}
	top, topN := -1, 0
	for _, c := range order {
		if texted[c] >= 2 && righted[c] >= 2 && (top < 0 || hits[c] > topN || (hits[c] == topN && c < top)) {
			top, topN = c, hits[c]
		}
	}
	if rows < 4 || top < 0 || topN*2 < rows {
		return -1
	}
	return top
}

func prefixColumns(line string, columns int) string {
	col := 0
	var b strings.Builder
	for _, ch := range graphemes(line) {
		col += cellWidth(ch)
		if col > columns {
			break
		}
		b.WriteString(ch)
	}
	return b.String()
}

// promptWraps: a row (raw, and line frame-trimmed) goes on with the choice
// above it. agy draws its choices two columns in and wraps a long one back
// to the first column, or puts it all under the number when it doesn't fit
// beside it (Chinese, X: @blankrezzz). prompt.ts promptWraps.
func promptWraps(raw, line string) bool {
	if line == "" || raw == "" || promptInsetRe.MatchString(raw) || promptWallRe.MatchString(raw) {
		return false
	}
	if optionRe.MatchString(line) || closingRe.MatchString(line) || allIn(line, "─━═╭╮╰╯") {
		return false
	}
	return !hintRe.MatchString(parenRe.ReplaceAllString(line, ""))
}

// promptJoin is a choice's label with the row it wraps onto: a space between
// words, none between Chinese or Japanese characters.
func promptJoin(label, more string) string {
	if label == "" {
		return more
	}
	l := graphemes(label)
	if m := graphemes(more); cellWidth(l[len(l)-1]) == 2 && len(m) > 0 && cellWidth(m[0]) == 2 {
		return label + more
	}
	return label + " " + more
}

// parsePrompt is the last numbered list (1, 2, …) on screen and the line
// above it; nil for none.
func parsePrompt(screen string) *pendingPrompt {
	// The choices are among the last 40 rows; what they are about may reach
	// the top of the screen (a long command), so the whole screen is kept.
	whole := BlankHcNotes(strings.Split(screen, "\n"))
	if p := ompApproval(whole); p != nil {
		return p
	}
	off := max(0, len(whole)-40)
	raw := whole[off:]
	if d := dividerColumn(raw); d >= 0 {
		cut := make([]string, len(whole))
		for i, l := range whole {
			cut[i] = prefixColumns(l, d)
		}
		whole = cut
		raw = whole[off:]
	}
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = strings.TrimFunc(l, isFrame)
	}
	type submitAt struct {
		label    string
		after    int
		selected bool
	}
	type found struct {
		start   int
		end     int
		options []promptOption
		submit  *submitAt
	}
	var best *found
	var current []promptOption
	var submit *submitAt
	start := 0
	wrapAt := -1 // the row a choice ends on, while the next may go on with it
	for i, line := range lines {
		if i == wrapAt+1 && len(current) > 0 && promptWraps(raw[i], line) {
			next := append([]promptOption(nil), current...)
			o := &next[len(next)-1]
			o.label = promptJoin(o.label, line)
			current, wrapAt = next, i
			if len(current) >= 2 {
				best = &found{start, i, current, submit}
			}
			continue
		}
		if m := closingRe.FindStringSubmatchIndex(line); m != nil && len(current) > 0 {
			anyBox := false
			for _, o := range current {
				if o.checked != nil {
					anyBox = true
				}
			}
			if anyBox {
				submit = &submitAt{label: line[m[4]:m[5]], after: len(current), selected: m[2] >= 0}
				if len(current) >= 2 {
					best = &found{start, i, current, submit}
				}
				continue
			}
		}
		m := optionRe.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		n := line[m[4]:m[5]]
		if n == "1" {
			current = nil
			submit = nil
			start = i
		} else if n != strconv.Itoa(len(current)+1) {
			current = nil
			submit = nil
			continue
		}
		label := ""
		if m[6] >= 0 {
			label = line[m[6]:m[7]]
		}
		var checked *bool
		if bm := boxRe.FindStringSubmatchIndex(label); bm != nil {
			c := label[bm[2]:bm[3]] != " "
			checked = &c
			label = label[bm[1]:]
		}
		next := make([]promptOption, len(current), len(current)+1)
		copy(next, current)
		current = append(next, promptOption{number: n, label: label, selected: m[2] >= 0, checked: checked})
		wrapAt = i
		if len(current) >= 2 {
			best = &found{start, i, current, submit}
		}
	}
	if best == nil {
		return trustChoice(lines)
	}
	above := lines[:best.start]
	p := &pendingPrompt{options: best.options}
	for i := len(above) - 1; i >= 0; i-- {
		if l := above[i]; l != "" && !allIn(l, "─━═╭╮╰╯") {
			q := l
			p.question = &q
			break
		}
	}
	if !isMenu(raw, lines, best.start, best.end, best.options, best.submit != nil, p.question) {
		return trustChoice(lines)
	}
	if p.question != nil {
		q := -1
		for i := len(above) - 1; i >= 0; i-- {
			if above[i] == *p.question {
				q = i
				break
			}
		}
		if q >= 0 {
			p.context = promptContextOf(whole, off+q)
		}
	}
	if h := hintRow(raw); h > best.start {
		t := strings.TrimFunc(raw[h], isFrame)
		p.hints = &t
	}
	if best.submit != nil {
		p.submit = &promptSubmit{label: best.submit.label, row: best.submit.after}
	}
	if best.submit != nil && best.submit.selected {
		c := best.submit.after
		p.cursor = &c
	} else {
		for i, o := range best.options {
			if o.selected {
				c := rowOfOption(p, i)
				p.cursor = &c
				break
			}
		}
	}
	return p
}

// questionHeaderRe is QUESTION_HEADER: agy's "Question 1/2: Which color?".
var questionHeaderRe = lazyre.New(`^Question [0-9]+/[0-9]+\b`)

// isMenu is isMenu: whether the numbered list on rows start..end is a menu
// waiting on a key, not a list the agent wrote (X: @Orz_C).
func isMenu(raw, lines []string, start, end int, options []promptOption, submit bool, question *string) bool {
	if inputBoxBelow(lines, end) {
		return false
	}
	if submit {
		return true
	}
	for _, o := range options {
		if o.selected || o.checked != nil {
			return true
		}
	}
	if h := hintRow(raw); h > start && !underInputBox(raw, h) {
		return true
	}
	if question != nil && questionHeaderRe.MatchString(*question) {
		return true
	}
	for _, l := range lines[end+1:] {
		if l != "" && !isRule(l) {
			return false
		}
	}
	return true
}

// isRule: three or more of ─━═ and nothing else.
func isRule(t string) bool { return utf8.RuneCountInString(t) >= 3 && allIn(t, "─━═") }

// isBoxEdge is isBoxEdge: a rule, or a rounded box's top or bottom edge.
func isBoxEdge(t string) bool {
	if isRule(t) {
		return true
	}
	r := []rune(t)
	return len(r) >= 3 && (r[0] == '╭' || r[0] == '╰') && (r[len(r)-1] == '╮' || r[len(r)-1] == '╯') && allIn(string(r[1:len(r)-1]), "─━")
}

var promptRowRe = lazyre.New(`^[>❯›](` + jsS + `|$)`)

// inputBoxBelow is inputBoxBelow: the agent's input box shows below row end.
func inputBoxBelow(lines []string, end int) bool {
	t := make([]string, len(lines))
	for i, l := range lines {
		t[i] = strings.TrimFunc(l, isFrame)
	}
	for i := end + 1; i < len(t); i++ {
		if !isBoxEdge(t[i]) {
			continue
		}
		j := i + 1
		for j < len(t) && t[j] == "" {
			j++
		}
		if j >= len(t) || !promptRowRe.MatchString(t[j]) || optionRe.MatchString(t[j]) {
			continue
		}
		for k := j + 1; k < len(t) && k-i <= 10; k++ {
			if isBoxEdge(t[k]) {
				return true
			}
		}
	}
	return false
}

// agyTaskRe is AGY_TASK: a row of agy's panel under its input box (background
// tasks, subagents, swarm status, or overflow "↓ 1 more").
var agyTaskRe = lazyre.New(`^(?:[●○◉◌•](?:` + jsS + `|\[[0-9]{1,2}:[0-9]{2}(:[0-9]{2})?\]` + jsS + `)|[↑↓]` + jsS + `+[0-9]+` + jsS + `+more\b)`)

// underInputBox is underInputBox: the hint row h is the footer of the
// agent's input box.
func underInputBox(lines []string, h int) bool {
	trim := func(s string) string { return strings.TrimFunc(s, isFrame) }
	bottom := -1
	if strings.HasPrefix(trim(lines[h]), "───") {
		bottom = h
	} else {
		for i, seen := h-1, 0; i >= 0 && seen < 3; i-- {
			t := trim(lines[i])
			if t == "" {
				continue
			}
			seen++
			if isRule(t) {
				bottom = i
				break
			}
		}
	}
	for panels := 0; bottom >= 0 && panels < 3; panels++ {
		top := -1
		for i := bottom - 1; i >= 0 && bottom-i <= 16; i-- {
			if isRule(trim(lines[i])) {
				top = i
				break
			}
		}
		if top < 0 {
			return false
		}
		tasks := false
		for j := top + 1; j < bottom; j++ {
			t := trim(lines[j])
			if t == "" {
				continue
			}
			if agyTaskRe.MatchString(t) {
				tasks = true
				continue
			}
			if tasks {
				return false
			}
			return strings.HasPrefix(t, ">") || strings.HasPrefix(t, "❯") || strings.HasPrefix(t, "›")
		}
		if !tasks {
			return false
		}
		bottom = top
	}
	return false
}

// hintRow is the last line that gives the dialog's keys, among the last six
// with text; -1 for none.
func hintRow(lines []string) int {
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < 6; i-- {
		t := strings.TrimFunc(lines[i], isFrame)
		if t == "" {
			continue
		}
		seen++
		// A hint in brackets belongs to a status line: "⠋ Thinking... (Esc to cancel)".
		if hintRe.MatchString(parenRe.ReplaceAllString(t, "")) {
			return i
		}
	}
	return -1
}

// textWidth is textWidth in terminal.ts: s's width in cells.
func textWidth(s string) int {
	n := 0
	for _, g := range graphemes(s) {
		n += cellWidth(g)
	}
	return n
}

func isBlank(g string) bool { return jsTrim(g) == "" }

// firstWordCells is how wide s's first word is, up to a space: the unit the
// terminal's word wrap moves (a run of CJK is one too).
func firstWordCells(s string) int {
	n := 0
	for _, g := range graphemes(s) {
		if isBlank(g) {
			break
		}
		n += cellWidth(g)
	}
	return n
}

func lastWordCells(s string) int {
	gs := graphemes(s)
	n := 0
	for k := len(gs) - 1; k >= 0 && !isBlank(gs[k]); k-- {
		n += cellWidth(gs[k])
	}
	return n
}

func leadingSpaces(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// sliceUnits is s.slice(n): s less its first n UTF-16 code units.
func sliceUnits(s string, n int) string {
	for i, r := range s {
		if n <= 0 {
			return s[i:]
		}
		if r > 0xffff {
			n -= 2
		} else {
			n--
		}
	}
	return ""
}

// screenText is rows as the screen shows them, less the indent they share
// and the blank rows around them.
func screenText(rows []string) string {
	lo, hi := 0, len(rows)
	for lo < hi && jsTrim(rows[lo]) == "" {
		lo++
	}
	for hi > lo && jsTrim(rows[hi-1]) == "" {
		hi--
	}
	if lo == hi {
		return ""
	}
	indent := -1
	for _, l := range rows[lo:hi] {
		if jsTrim(l) == "" {
			continue
		}
		if n := leadingSpaces(l); indent < 0 || n < indent {
			indent = n
		}
	}
	out := make([]string, 0, hi-lo)
	for _, l := range rows[lo:hi] {
		out = append(out, sliceUnits(strings.TrimRight(l, " "), indent))
	}
	return strings.Join(out, "\n")
}

// promptContextOf is what the question at row q is about, from the rows
// above it, by their shape rather than their count: up to the rule that
// opens the panel (─ or ╭), or to the top of the screen when the panel is
// taller than it (clipped). In it, blocks part at blank and dashed (╌) rows,
// and a block's rows are quoted (│) or not: the title and detail, then the
// command (the first quoted block), then notes. An older panel boxes it (╭)
// with the command indented. When none of this fits, raw keeps the rows as
// the screen shows them.
func promptContextOf(raw []string, q int) *promptContext {
	i := q - 1
	for i >= 0 {
		if t := jsTrim(raw[i]); t != "" && allIn(t, "─━═╭╮") {
			break
		}
		i--
	}
	clipped := i < 0
	region := raw[i+1 : q]
	boxed := !clipped && strings.HasPrefix(jsTrim(raw[i]), "╭")
	if clipped {
		// A box whose top is off the screen: its rows end in │ too.
		seen := false
		boxed = true
		for _, l := range region {
			t := jsTrim(l)
			if t == "" {
				continue
			}
			seen = true
			if !strings.HasPrefix(t, "│") || !strings.HasSuffix(t, "│") || utf8.RuneCountInString(t) < 2 {
				boxed = false
				break
			}
		}
		boxed = boxed && seen
	}
	// Where the panel's rows wrap: a column short of its rules' width (or,
	// with none, the screen's).
	width := 0
	for _, l := range raw[max(i, 0):q] {
		if t := jsTrim(l); t != "" && allIn(t, "─━═╭╮╌┄┈╍") {
			width = max(width, textWidth(strings.TrimRight(l, " ")))
		}
	}
	if width == 0 {
		for _, l := range raw {
			width = max(width, textWidth(strings.TrimRight(l, " ")))
		}
	}
	width--

	type row struct {
		text  string
		cells int
	}
	type block struct {
		quoted, indented bool
		rows             []row
	}
	var blocks []*block
	open := false
	for _, line := range region {
		line = strings.TrimRight(line, " ")
		edge := width
		indented := strings.HasPrefix(line, "   ")
		if boxed {
			lead := leadingSpaces(line)
			line = strings.TrimPrefix(line[lead:], "│")
			if strings.HasSuffix(line, "│") {
				line = strings.TrimSuffix(line, "│")
				edge = width - 2
			}
			indented = strings.HasPrefix(line, "   ")
			line = strings.Repeat(" ", lead+1) + strings.TrimRight(line, " ")
		}
		t := jsTrim(line)
		if t == "" || allIn(t, "╌┄┈╍") {
			open = false
			continue
		}
		quoted := strings.HasPrefix(t, "│")
		text := t
		if quoted {
			// The bar and the one space after it; the rest is the text's own
			// indent (a heredoc's, a script's).
			text = strings.TrimPrefix(strings.TrimPrefix(t, "│"), " ")
		}
		r := row{text: text, cells: textWidth(line) + (width - edge)}
		if n := len(blocks); open && n > 0 && blocks[n-1].quoted == quoted {
			blocks[n-1].rows = append(blocks[n-1].rows, r)
		} else {
			blocks = append(blocks, &block{quoted: quoted, indented: indented, rows: []row{r}})
			open = true
		}
	}
	// Rows the terminal wrapped go back together, the line breaks the text
	// has stay: a row ended where the text did when the next row's first
	// word would have fit after it. A word too long for a row (a path, a run
	// of CJK) was cut at the edge: it goes back together without a space.
	unwrap := func(rows []row) []string {
		var out []string
		for k, r := range rows {
			if k > 0 {
				prev := rows[k-1]
				if prev.cells+1+firstWordCells(r.text) > width {
					first := ""
					if gs := graphemes(r.text); len(gs) > 0 {
						first = gs[0]
					}
					full := prev.cells+cellWidth(first) > width
					sep := " "
					if full && lastWordCells(prev.text)+firstWordCells(r.text) > width-4 {
						sep = ""
					}
					out[len(out)-1] += sep + r.text
					continue
				}
			}
			out = append(out, r.text)
		}
		return out
	}
	lines := func(b *block) string { return strings.Join(unwrap(b.rows), "\n") }
	prose := func(b *block) string {
		parts := make([]string, len(b.rows))
		for k, r := range b.rows {
			parts[k] = jsTrim(r.text)
		}
		return strings.Join(parts, " ")
	}
	rawText := func() *promptContext {
		text := screenText(region)
		if text == "" {
			return nil
		}
		return &promptContext{detail: []string{}, notes: []string{}, clipped: clipped, raw: &text}
	}
	if len(blocks) == 0 {
		return nil
	}
	c := &promptContext{detail: []string{}, notes: []string{}, clipped: clipped}
	rest := blocks
	if !clipped || (!blocks[0].quoted && !(boxed && blocks[0].indented)) {
		if blocks[0].quoted {
			return rawText()
		}
		head := unwrap(blocks[0].rows)
		if clipped {
			// The top of the screen is part of something taller: no title.
			c.detail = append(c.detail, head...)
		} else {
			c.title = head[0]
			c.detail = append(c.detail, head[1:]...)
		}
		rest = blocks[1:]
	}
	cmdAt := -1
	for k, b := range rest {
		if b.quoted {
			cmdAt = k
			break
		}
	}
	switch {
	case cmdAt >= 0:
		cmd := lines(rest[cmdAt])
		c.command = &cmd
		for _, b := range rest[:cmdAt] {
			c.detail = append(c.detail, prose(b))
		}
		for _, b := range rest[cmdAt+1:] {
			c.notes = append(c.notes, prose(b))
		}
	case boxed && len(rest) > 0 && rest[0].indented:
		// With the box's top gone, so is where the command began: all of it
		// is the command.
		cmd := rest[0].rows[0].text
		if clipped {
			cmd = lines(rest[0])
		} else {
			for _, r := range rest[0].rows[1:] {
				c.detail = append(c.detail, r.text)
			}
		}
		c.command = &cmd
		for _, b := range rest[1:] {
			c.notes = append(c.notes, prose(b))
		}
	default:
		return rawText()
	}
	return c
}

// answerStep is {keys}, {text}, or {until}: words the screen must show
// before the steps after it go.
type answerStep struct {
	keys   []string
	text   string
	isText bool
	until  string
}

// answerSteps is the keys that answer a choice on screen; a non-empty
// string is why it can't be answered. option 0 means none given.
func answerSteps(p *pendingPrompt, option int, text *string, submit bool) ([]answerStep, string) {
	const blind = "can't see the cursor on the screen"
	if submit {
		if p.submit == nil {
			return nil, "this choice has no Submit row; pick an option"
		}
		steps, ok := stepsTo(p, p.submit.row)
		if !ok {
			return nil, blind
		}
		return []answerStep{{keys: append(moveKeys(steps), "enter")}}, ""
	}
	n := option
	if n < 1 || n > len(p.options) {
		return nil, "pick an option from 1 to " + strconv.Itoa(len(p.options))
	}
	i := n - 1
	opt := p.options[i]
	if len(opt.keys) > 0 {
		out := make([]answerStep, len(opt.keys))
		for j, ks := range opt.keys {
			out[j] = answerStep{keys: ks}
		}
		return out, ""
	}
	steps, ok := stepsTo(p, rowOfOption(p, i))
	if isFreeText(p, i) {
		words := ""
		if text != nil {
			words = jsTrim(*text)
		}
		if words == "" {
			return nil, "option " + strconv.Itoa(n) + " takes your own words: pass --text"
		}
		if isWriteIn(opt.label) {
			typed := []answerStep{{text: words, isText: true}, {keys: []string{"enter"}}}
			if strings.HasPrefix(opt.label, writeInOpen) {
				return typed, ""
			}
			open := answerStep{text: opt.number, isText: true}
			if ok {
				open = answerStep{keys: append(moveKeys(steps), "enter")}
			}
			return append([]answerStep{open, {until: writeInOpen}}, typed...), ""
		}
		if !ok {
			return nil, blind
		}
		erase := 0
		if !strings.HasPrefix(opt.label, "Type something") {
			erase = utf8.RuneCountInString(opt.label)
		}
		keys := moveKeys(steps)
		for range erase {
			keys = append(keys, "backspace")
		}
		out := []answerStep{{keys: keys}, {text: words, isText: true}}
		if p.submit == nil {
			out = append(out, answerStep{keys: []string{"enter"}})
		}
		return out, ""
	}
	if !ok {
		return []answerStep{{text: opt.number, isText: true}}, ""
	}
	return []answerStep{{keys: append(moveKeys(steps), "enter")}}, ""
}

// inner is the text between a box's side borders, without a side panel.
func inner(line string) string {
	s := strings.TrimLeftFunc(line, jsonx.IsJSSpace)
	if strings.HasPrefix(s, "│") {
		line = s[len("│"):]
	}
	if k := strings.Index(line, "│"); k >= 0 {
		line = line[:k]
	}
	return jsTrim(line)
}

var trustOptionRe = lazyre.New(`^([❯›>]` + jsS + `*)?((?:Yes|No)\b` + jsDot + `*)$`)

// trustChoice is Claude Code's "Do you trust this folder?" screen, whose
// two choices have no numbers ("❯ No, exit" above "Yes, I trust this
// folder"), numbered in screen order; nil unless a question about trusting
// a folder is above, there is a Yes and a No, and the cursor is on one.
func trustChoice(lines []string) *pendingPrompt {
	end := len(lines) - 1
	for end >= 0 && !trustOptionRe.MatchString(lines[end]) {
		end--
	}
	start := end
	for start > 0 && trustOptionRe.MatchString(lines[start-1]) {
		start--
	}
	if end < 0 || end-start < 1 {
		return nil
	}
	var options []promptOption
	yes, no, cursor := false, false, -1
	for i, l := range lines[start : end+1] {
		m := trustOptionRe.FindStringSubmatchIndex(l)
		label := l[m[4]:m[5]]
		yes = yes || strings.HasPrefix(label, "Yes")
		no = no || strings.HasPrefix(label, "No")
		if m[2] >= 0 && cursor < 0 {
			cursor = i
		}
		options = append(options, promptOption{number: strconv.Itoa(i + 1), label: label, selected: m[2] >= 0})
	}
	if !yes || !no || cursor < 0 {
		return nil
	}
	var asks []string
	for _, l := range lines[:start] {
		lr := asciiLower(l)
		if trustWordRe.MatchString(lr) && trustWhatRe.MatchString(lr) {
			asks = append(asks, l)
		}
	}
	if len(asks) == 0 {
		return nil
	}
	q := asks[len(asks)-1]
	for i := len(asks) - 1; i >= 0; i-- {
		if strings.Contains(asks[i], "?") {
			q = asks[i]
			break
		}
	}
	return &pendingPrompt{question: &q, options: options, cursor: &cursor}
}

var (
	trustYesRe  = lazyre.New(`^(?:[❯›>]` + jsS + `*)?1\.` + jsS + `+(?:Yes|Trust folder)\b`)
	trustWordRe = lazyre.New(`\btrust\b`)
	trustWhatRe = lazyre.New(`\b(folder|files|directory|contents|project|workspace)\b`)
)

// trustPrompt is the question of a "do you trust this folder?" screen, ""
// for none. (CodeBuddy's first choice is "1. Trust folder only (blog)".)
func trustPrompt(screen string) string {
	var rows []string
	for _, l := range strings.Split(screen, "\n") {
		l = strings.TrimSuffix(l, "\r")
		rows = append(rows, inner(strings.TrimRightFunc(l, jsonx.IsJSSpace)))
	}
	yes := false
	for _, r := range rows {
		if trustYesRe.MatchString(r) {
			yes = true
			break
		}
	}
	// Unnumbered rows count only as a choice with a cursor on it: a reply's
	// "Yes, …" lines are not one.
	if !yes {
		if p := parsePrompt(screen); p != nil {
			for _, o := range p.options {
				if trustYesLabelRe.MatchString(o.label) {
					yes = true
					break
				}
			}
		}
	}
	if !yes {
		return ""
	}
	var asks []string
	for _, r := range rows {
		lr := asciiLower(r)
		if trustWordRe.MatchString(lr) && trustWhatRe.MatchString(lr) {
			asks = append(asks, r)
		}
	}
	if len(asks) == 0 {
		return ""
	}
	for _, a := range asks {
		if strings.Contains(a, "?") {
			return a
		}
	}
	return asks[0]
}
