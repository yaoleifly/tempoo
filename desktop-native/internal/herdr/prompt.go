package herdr

// Port of origin shared/lib/herdr/prompt.ts: the numbered choices of a prompt
// waiting on an agent's screen, read from the text the pane shows.

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// PromptOption is one numbered choice.
type PromptOption struct {
	Number   string `json:"number"`
	Label    string `json:"label"`
	Selected bool   `json:"selected"`
	// Checked: nil for a plain choice; ticked or not in a multiple choice.
	Checked *bool `json:"checked"`
	// Value: a field's setting beside its name, changed with ←/→ (Cycles:
	// drawn as ‹ Mixed ›). Only in a list without numbers.
	Value  string `json:"value,omitempty"`
	Cycles bool   `json:"cycles,omitempty"`
	// Free: ←/→ turn it wherever the cursor is, which never lands on its
	// row (agy's Effort slider under its model list).
	Free bool `json:"free,omitempty"`
	// Detail: what the choice means, from the agent's transcript (an
	// AskUserQuestion option's description; AlignPrompt).
	Detail string `json:"detail,omitempty"`
	// Keys: what answers it in place of its number, groups of keys with a
	// pause between them (agy's approval panel; AgyApprovalOptions).
	Keys [][]string `json:"keys,omitempty"`
}

// PromptContext is what the question is about.
type PromptContext struct {
	Title   string   `json:"title"`
	Detail  []string `json:"detail"`
	Command *string  `json:"command"`
	Notes   []string `json:"notes"`
	// Queue: the right-aligned queue counter on the panel's title row ("5 of 16").
	Queue string `json:"queue,omitempty"`
	// Clipped: the panel runs past the top of the screen, so its title and
	// the start of its command aren't on it (a command taller than the pane).
	Clipped bool `json:"clipped,omitempty"`
	// Raw: what the screen shows above the question, as it shows it, when
	// it reads as none of the above. The user still sees what they answer.
	Raw *string `json:"raw,omitempty"`
	// FromCall: the command is the transcript's (AlignPrompt), not the
	// screen's.
	FromCall bool `json:"-"`
}

// PromptSubmit is a multiple-choice question's closing row.
type PromptSubmit struct {
	Label string
	Row   int
}

// PendingPrompt is a prompt on screen.
type PendingPrompt struct {
	Question *string
	Options  []PromptOption
	Context  *PromptContext
	// Header: the short tag over the question (an AskUserQuestion's header).
	Header *string
	Submit *PromptSubmit
	// Cursor: the row the cursor is on, -1 when unknown.
	Cursor int
	// Bare: the choices carry no numbers on screen (theirs are made up), so
	// an answer moves the cursor; Cancel: Esc dismisses it.
	Bare   bool
	Cancel bool
	// Hints: the keys line under the choices ("Esc to cancel · Tab to amend").
	Hints *string
	// FromCall: built from the transcript's question alone (PromptFromCall),
	// the screen not read or making no sense; its rows go by their numbers.
	FromCall bool
	// SpaceToggles: Space ticks a box and Enter answers the question from
	// any row, as the keys under it say ("space Toggle · enter Submit",
	// agy's multiple choice). Enter on a box there skipped the question with
	// nothing ticked (Discord: BigXiaXia).
	SpaceToggles bool
	// MoreAbove, MoreBelow: rows of the list the terminal scrolled out of
	// sight. Claude Code's /model shows ten of its models, an ↑/↓ on the
	// edge rows and "… +5 models" under them; its numbers count from the
	// top of the whole list (MergeScrolled).
	MoreAbove int
	MoreBelow int
}

// ToggleKey is the key that ticks the box under the cursor.
func (p *PendingPrompt) ToggleKey() string {
	if p.SpaceToggles {
		return "space"
	}
	return "enter"
}

// SubmitsByEnter: no Submit row, Enter answers a multiple choice as it is.
func (p *PendingPrompt) SubmitsByEnter() bool {
	return p.Submit == nil && p.SpaceToggles
}

// RowOfOption is rowOfOption.
func (p *PendingPrompt) RowOfOption(i int) int {
	if p.Submit != nil && i >= p.Submit.Row {
		return i + 1
	}
	return i
}

// StepsTo is stepsTo; ok false when the cursor is unknown.
func (p *PendingPrompt) StepsTo(row int) (int, bool) {
	if p.Cursor < 0 {
		return 0, false
	}
	return row - p.Cursor, true
}

// writeInOpen is what agy's write-in field says while it is empty: the row
// is "Write-in..." until Enter, or its number, opens the field.
const writeInOpen = "Write-in reply"

// IsWriteIn: agy's own row for the user's words. Claude Code's "Type
// something" takes them as soon as the cursor is on it; here Enter opens a
// field first, and until then letters are dropped and a digit picks a row.
func (o PromptOption) IsWriteIn() bool {
	return o.Label == "Write-in..." || o.Label == "Write-in…" || o.WriteInOpen()
}

// WriteInOpen: the write-in field is open and empty.
func (o PromptOption) WriteInOpen() bool { return strings.HasPrefix(o.Label, writeInOpen) }

// WriteInOpenOn: screen shows an open, empty write-in field.
func WriteInOpenOn(screen string) bool {
	return strings.Contains(PromptStripAnsi(screen), writeInOpen)
}

// NoWordsYet: a free text row that shows its own name, not what was typed.
func (o PromptOption) NoWordsYet() bool {
	return strings.HasPrefix(o.Label, "Type something") || o.IsWriteIn()
}

// IsFreeText is isFreeText.
func (p *PendingPrompt) IsFreeText(i int) bool {
	o := p.Options[i]
	if o.NoWordsYet() {
		return true
	}
	if p.Submit == nil || o.Checked == nil {
		return false
	}
	last := -1
	for k, x := range p.Options {
		if x.Checked != nil {
			last = k
		}
	}
	return i == last
}

func promptOptionKey(p *PendingPrompt) string {
	var b strings.Builder
	for _, o := range p.Options {
		c := "-"
		if o.Checked != nil {
			if *o.Checked {
				c = "true"
			} else {
				c = "false"
			}
		}
		b.WriteString(o.Number + "\x00" + o.Label + "\x00" + c + "\x01")
	}
	return b.String()
}

func strPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// IsSameQuestion is isSameQuestion.
func IsSameQuestion(a, b *PendingPrompt) bool {
	sa, sb := PromptSubmit{Row: -1}, PromptSubmit{Row: -1}
	if a.Submit != nil {
		sa = *a.Submit
	}
	if b.Submit != nil {
		sb = *b.Submit
	}
	return strPtrEq(a.Question, b.Question) && sa == sb && promptOptionKey(a) == promptOptionKey(b)
}

// QueuePos returns the 1-based queue position (N in "N of M") from the
// prompt's panel header, or 0 when no queue counter is shown.
func (p *PendingPrompt) QueuePos() int {
	if p == nil || p.Context == nil {
		return 0
	}
	return promptQueueIndex(p.Context.Queue)
}

func trimPromptEllipsis(s string) string {
	return strings.TrimSuffix(strings.TrimSuffix(s, "…"), "...")
}

// IsSameSubject reports whether a and b ask about the same underlying action:
// background agents ask in turn the same question with the same choices
// ("Do you want to proceed?" Yes / No), often sharing a `cd` prefix into one
// worktree. Commands are compared whole without spaces; substring / token
// matching applies only when the two reads differ in shape (a clipped screen
// vs a full one, or screen vs transcript-aligned). Queue position N in
// "N of M" separates consecutive agents asking the exact same command while
// tolerating total growth (5 of 16 -> 5 of 17) and first-prompt queue onset
// (unnumbered -> 1 of 2).
func IsSameSubject(a, b *PendingPrompt) bool {
	if a == nil || b == nil {
		return a == b
	}
	ca, cb := a.Context, b.Context
	pa, pb := a.QueuePos(), b.QueuePos()
	if pa > 0 && pb > 0 && pa != pb {
		return false
	}
	clipped := (ca != nil && ca.Clipped) || (cb != nil && cb.Clipped)
	if !clipped && ((pa == 0 && pb > 1) || (pb == 0 && pa > 1)) {
		return false
	}
	if ca == nil || cb == nil {
		if ca == cb {
			return true
		}
		if ca != nil && ca.Command != nil && alignBare(*ca.Command) != "" {
			return false
		}
		if cb != nil && cb.Command != nil && alignBare(*cb.Command) != "" {
			return false
		}
		return true
	}
	sa, sb := "", ""
	if ca.Command != nil {
		sa = alignBare(*ca.Command)
	}
	if cb.Command != nil {
		sb = alignBare(*cb.Command)
	}
	if sa != "" || sb != "" {
		if sa == "" || sb == "" {
			return false
		}
		endOnly := func(c *PromptContext) bool { return c.Clipped && !c.FromCall }
		if endOnly(ca) || endOnly(cb) || ca.FromCall != cb.FromCall {
			ta, tb := trimPromptEllipsis(sa), trimPromptEllipsis(sb)
			if ta == "" || tb == "" {
				return false
			}
			if strings.Contains(ta, tb) || strings.Contains(tb, ta) {
				return true
			}
			if ca.FromCall && !cb.FromCall && !cb.Clipped && alignCommandMatches(*cb.Command, sa) {
				return true
			}
			if cb.FromCall && !ca.FromCall && !ca.Clipped && alignCommandMatches(*ca.Command, sb) {
				return true
			}
			return false
		}
		return sa == sb
	}
	if ca.Raw != nil || cb.Raw != nil {
		if ca.Raw == nil || cb.Raw == nil {
			return false
		}
		return alignBare(stripPromptQueueFromRaw(*ca.Raw, ca.Queue)) == alignBare(stripPromptQueueFromRaw(*cb.Raw, cb.Queue))
	}
	return alignBare(ca.Title) == alignBare(cb.Title) &&
		alignBare(strings.Join(ca.Detail, "\n")) == alignBare(strings.Join(cb.Detail, "\n"))
}

// IsSameAsk reports whether a and b are the same question about the same
// subject, with checkbox ticks left out so a second click on a multi-select
// box before the screen re-reads still lands on the same ask (ftrybe on
// Discord), while queued permissions with identical "Do you want to proceed?"
// choices are told apart by their subject.
func IsSameAsk(a, b *PendingPrompt) bool {
	if a == nil || b == nil {
		return a == b
	}
	strip := func(p *PendingPrompt) *PendingPrompt {
		q := *p
		q.Options = make([]PromptOption, len(p.Options))
		for i, o := range p.Options {
			o.Checked = nil
			q.Options[i] = o
		}
		return &q
	}
	return (IsSameQuestion(strip(a), strip(b)) || SameScrolledList(a, b)) && IsSameSubject(a, b)
}

// SamePrompt is samePrompt.
func SamePrompt(a, b *PendingPrompt) bool {
	if a == nil || b == nil {
		return a == b
	}
	ja, _ := json.Marshal(a.Context)
	jb, _ := json.Marshal(b.Context)
	oa, _ := json.Marshal(a.Options)
	ob, _ := json.Marshal(b.Options)
	return IsSameQuestion(a, b) && a.Cursor == b.Cursor && a.FromCall == b.FromCall && strPtrEq(a.Header, b.Header) && strPtrEq(a.Hints, b.Hints) && string(ja) == string(jb) && string(oa) == string(ob)
}

// MoveKeys is moveKeys.
func MoveKeys(n int) []string {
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

var (
	// A choice's text may start on the row under its number (agy wraps a
	// long one there): the number alone is a row of it too.
	rePromptOption  = lazyre.New(`^([❯›>]\s*)?([↑↓]\s*)?(\d{1,3})[.)](?:\s+(.+))?$`)
	rePromptMore    = lazyre.New(`^… \+(\d+) \S+$`)
	rePromptClosing = lazyre.New(`^([❯›>]\s*)?(Submit|Next)(\s{3,}.*)?$`)
	rePromptBox     = lazyre.New(`^\[([ xX✓✔☒])\]\s+`)
	reIndented3     = lazyre.New(`^ {3}`)
)

func trimFrame(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r == '│' || r == '┃' || r == '║' || unicode.IsSpace(r) })
}

func allIn(s, set string) bool {
	for _, r := range s {
		if !strings.ContainsRune(set, r) {
			return false
		}
	}
	return true
}

// ParsePrompt is parsePrompt: the last numbered list on screen and the line
// above it. screen has no escapes.
func ParsePrompt(screen string) *PendingPrompt {
	// The choices are among the last 40 rows; what they are about may reach
	// the top of the screen (a long command), so the whole screen is kept.
	whole := blankHcNotes(strings.Split(screen, "\n"))
	if p := agyApproval(whole); p != nil {
		return p
	}
	if p := ompApproval(whole); p != nil {
		return p
	}
	if p := ompSwitchSheet(whole); p != nil {
		return p
	}
	off := max(0, len(whole)-40)
	raw := whole[off:]
	d, ok := DividerColumn(raw)
	if !ok {
		d, ok = PanelColumn(raw)
	}
	if ok {
		cut := make([]string, len(whole))
		for i, l := range whole {
			cut[i] = prefixColumns(l, d)
		}
		whole = cut
		raw = whole[off:]
	}
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = trimFrame(l)
	}
	type submitT struct {
		label    string
		after    int
		selected bool
	}
	type bestT struct {
		start   int
		end     int
		options []PromptOption
		submit  *submitT
		base    int // the first row's number
		more    int // "… +N models" under the rows
	}
	var best *bestT
	var current []PromptOption
	var submit *submitT
	start, base := 0, 1
	anyChecked := func() bool {
		for _, o := range current {
			if o.Checked != nil {
				return true
			}
		}
		return false
	}
	wrapAt := -1 // the row a choice ends on, while the next may go on with it
	for i, line := range lines {
		if c := rePromptMore.FindStringSubmatch(line); c != nil && best != nil && best.start == start && len(current) == len(best.options) {
			best.more, _ = strconv.Atoi(c[1])
			continue
		}
		if i == wrapAt+1 && len(current) > 0 && promptWraps(raw[i], line) {
			o := &current[len(current)-1]
			o.Label = promptJoin(o.Label, line)
			wrapAt = i
			if len(current) >= 2 {
				best = &bestT{start, i, current, submit, base, 0}
			}
			continue
		}
		if c := rePromptClosing.FindStringSubmatch(line); c != nil && len(current) > 0 && anyChecked() {
			submit = &submitT{label: c[2], after: len(current), selected: c[1] != ""}
			if len(current) >= 2 {
				best = &bestT{start, i, current, submit, base, 0}
			}
			continue
		}
		m := rePromptOption.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n := m[3]
		if n == "1" || (m[2] != "" && strings.HasPrefix(m[2], "↑") && n != "0") {
			// The list's first row, or the first in sight of one scrolled
			// down (↑ on it).
			current = nil
			submit = nil
			start = i
			base, _ = strconv.Atoi(n)
		} else if n != chatItoa(base+len(current)) {
			current = nil
			submit = nil
			base = 1
			continue
		}
		label := m[4]
		var checked *bool
		if box := rePromptBox.FindStringSubmatch(label); box != nil {
			v := box[1] != " "
			checked = &v
			label = label[len(box[0]):]
		}
		next := make([]PromptOption, len(current), len(current)+1)
		copy(next, current)
		current = append(next, PromptOption{Number: n, Label: label, Selected: m[1] != "", Checked: checked})
		wrapAt = i
		if len(current) >= 2 {
			best = &bestT{start, i, current, submit, base, 0}
		}
	}
	if best == nil {
		if p := parseBarePrompt(raw); p != nil {
			return p
		}
		return grokHotkeyPrompt(whole)
	}
	// A list without numbers under the numbered one is the question; the
	// numbered one is the reply above it (pi's /model under a numbered
	// summary).
	if bare, first := parseBareAt(raw); bare != nil && first > best.end {
		return bare
	}
	above := lines[:best.start]
	p := &PendingPrompt{Options: best.options, Cursor: -1, MoreAbove: best.base - 1, MoreBelow: best.more}
	q := -1
	for k := len(above) - 1; k >= 0; k-- {
		if above[k] != "" && !allIn(above[k], "─━═╭╮╰╯") {
			s := above[k]
			p.Question = &s
			q = k
			break
		}
	}
	if !isMenu(raw, lines, best.start, best.end, best.options, best.submit != nil, p.Question) {
		if p := parseBarePrompt(raw); p != nil {
			return p
		}
		return grokHotkeyPrompt(whole)
	}
	if q >= 0 {
		p.Context = promptContext(whole, off+q)
	}
	if best.submit != nil {
		p.Submit = &PromptSubmit{Label: best.submit.label, Row: best.submit.after}
	}
	// Esc dismisses it when the keys under it say so: the banner's ×.
	if h := hintRow(raw); h >= 0 {
		p.Cancel = reEsc.MatchString(reParen.ReplaceAllString(trimFrame(raw[h]), ""))
		if h > best.start {
			// The keys line right under the choices, not the status row
			// at the bottom (agy's "esc to cancel … Gemini 4 Neon · high").
			if k := keysRowAfter(raw, best.end, h); k >= 0 {
				h = k
			}
			hints := trimFrame(raw[h])
			p.Hints = &hints
			p.SpaceToggles = reSpaceToggle.MatchString(hints)
		}
	}
	if best.submit != nil && best.submit.selected {
		p.Cursor = best.submit.after
	} else {
		for i, o := range best.options {
			if o.Selected {
				p.Cursor = p.RowOfOption(i)
				break
			}
		}
	}
	return p
}

// promptWraps: row (raw, and line trimmed) goes on with the choice above
// it. agy draws its choices two columns in and wraps a long one back to the
// first column, or puts it all under the number when it doesn't fit beside
// it (Chinese, X: @blankrezzz); the choice read only its first row, or
// nothing. A row level with the choices, an indented description (Claude
// Code's), a framed row, the keys under them or a rule is not the choice's.
func promptWraps(raw, line string) bool {
	if line == "" || raw == "" || raw[0] == ' ' || raw[0] == '\t' || trimFrame(raw) != strings.TrimSpace(raw) {
		return false
	}
	if rePromptOption.MatchString(line) || rePromptClosing.MatchString(line) || isRule(line) || allIn(line, "─━═╭╮╰╯") {
		return false
	}
	return !rePromptHint.MatchString(reParen.ReplaceAllString(line, ""))
}

// promptJoin is a choice's label with the row it wraps onto: a space between
// words, none between Chinese or Japanese characters.
func promptJoin(label, more string) string {
	if label == "" {
		return more
	}
	l, m := []rune(label), []rune(more)
	if promptCellWidth(string(l[len(l)-1])) == 2 && promptCellWidth(string(m[0])) == 2 {
		return label + more
	}
	return label + " " + more
}

// reSpaceToggle: the keys line says Space ticks a box.
var reSpaceToggle = lazyre.New(`(?i)\bspace\s+(to\s+)?toggle\b`)

// keysRowAfter is the first keys line between the choices (ending on row start)
// and row end, -1 when there is none.
func keysRowAfter(raw []string, start, end int) int {
	for i := start + 1; i < end && i < len(raw); i++ {
		t := trimFrame(raw[i])
		if t != "" && rePromptHint.MatchString(reParen.ReplaceAllString(t, "")) {
			return i
		}
	}
	return -1
}

// reQuestionHeader is agy's header over its question's choices: "Question
// 1/2: Which color?".
var reQuestionHeader = lazyre.New(`^Question \d+/\d+\b`)

// isMenu: the numbered list on rows start..end is a menu waiting on a key,
// not a list the agent wrote. A list above the agent's own input box is the
// transcript's, whatever else it shows: a dialog takes the input box's
// place, and agy's answer that ended in "1. … 2. …" over its idle input box
// read as a question (X: @Orz_C). Else it needs what only a menu has: a
// cursor on a row, boxes to tick or a Submit row, the keys it takes under
// it, a question header ("Question 1/1: …"), or nothing under it at all (it
// holds the bottom of the screen, where the input box was). raw are the
// rows as shown, lines the same frame-trimmed. As shared/lib/herdr/prompt.ts
// isMenu.
func isMenu(raw, lines []string, start, end int, options []PromptOption, submit bool, question *string) bool {
	if InputBoxBelow(lines, end) {
		return false
	}
	if submit {
		return true
	}
	for _, o := range options {
		if o.Selected || o.Checked != nil {
			return true
		}
	}
	if h := hintRow(raw); h > start && !underInputBox(raw, h) {
		return true
	}
	if question != nil && reQuestionHeader.MatchString(*question) {
		return true
	}
	for _, l := range lines[end+1:] {
		if t := trimFrame(l); t != "" && !isRule(t) {
			return false
		}
	}
	return true
}

// isBoxEdge: a box's top or bottom edge, a rule or a rounded one.
func isBoxEdge(t string) bool {
	if isRule(t) {
		return true
	}
	r := []rune(t)
	return len(r) >= 3 && (r[0] == '╭' || r[0] == '╰') && (r[len(r)-1] == '╮' || r[len(r)-1] == '╯') && allIn(string(r[1:len(r)-1]), "─━")
}

// InputBoxBelow: the agent's input box shows below row end, a prompt row
// (>, ❯, ›, empty or holding a placeholder or a draft) between two edges,
// the bottom one within ten rows. A message sent earlier sits under a rule
// too ("────\n> 帮我…"), but its text runs on with no rule closing it
// before the next turn's, so only a prompt row with no numbered option on
// it counts. As shared/lib/herdr/prompt.ts inputBoxBelow.
func InputBoxBelow(lines []string, end int) bool {
	t := make([]string, len(lines))
	for i, l := range lines {
		t[i] = trimFrame(l)
	}
	for i := end + 1; i < len(t); i++ {
		if !isBoxEdge(t[i]) {
			continue
		}
		j := i + 1
		for j < len(t) && t[j] == "" {
			j++
		}
		if j >= len(t) || !isPromptRow(t[j]) || rePromptOption.MatchString(t[j]) {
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

// isPromptRow: a row an input box's prompt starts, ">" or "❯" or "›" alone
// or before a space.
func isPromptRow(t string) bool {
	for _, p := range []string{">", "❯", "›"} {
		if rest, ok := strings.CutPrefix(t, p); ok {
			r, _ := utf8.DecodeRuneInString(rest)
			return rest == "" || unicode.IsSpace(r)
		}
	}
	return false
}

func chatItoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// DividerColumn is dividerColumn: a vertical divider with content on both its
// left and right (a side panel's edge), never a box's right border or scroll bar.
func DividerColumn(lines []string) (int, bool) {
	hits := map[int]int{}
	texted := map[int]int{}
	righted := map[int]int{}
	order := []int{}
	rows := 0
	var pendingBuf [4]int
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rows++
		col := 0
		text := false
		pending := pendingBuf[:0]
		for _, ch := range promptGraphemes(line) {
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
			} else if strings.TrimSpace(ch) != "" {
				text = true
				for _, pc := range pending {
					righted[pc]++
				}
				pending = pending[:0]
			}
			col += promptCellWidth(ch)
		}
	}
	top, topN := -1, 0
	for _, c := range order {
		if texted[c] >= 2 && righted[c] >= 2 && (hits[c] > topN || hits[c] == topN && c < top) {
			top, topN = c, hits[c]
		}
	}
	if rows < 4 || top < 0 || topN*2 < rows {
		return 0, false
	}
	return top, true
}

// PanelColumn is where a panel beside the main column starts when it is
// drawn by its background alone, with no edge for DividerColumn: Claude
// Code's /diff panel. Its rows start their text at one column, past a gap,
// down most of the screen; prose and the main column's own rows don't line
// up there.
func PanelColumn(lines []string) (int, bool) {
	hits := map[int]int{}
	rows := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rows++
		col, gap := 0, 0
		for _, ch := range promptGraphemes(line) {
			if strings.TrimSpace(ch) == "" {
				gap++
			} else {
				// A word after one space in a line of prose doesn't count;
				// two spaces, or a row blank up to it, do.
				if col >= panelMinColumn && (gap >= 2 || gap == col) {
					hits[col]++
				}
				gap = 0
			}
			col += promptCellWidth(ch)
		}
	}
	top, topN, second := -1, 0, 0
	for c, n := range hits {
		if n > topN || n == topN && c < top {
			top, topN = c, n
		}
	}
	for c, n := range hits {
		if (c < top-1 || c > top+1) && n > second {
			second = n
		}
	}
	if top < 0 || topN < 6 || topN*4 < rows || topN < second*2 {
		return 0, false
	}
	return top, true
}

// panelMinColumn: a panel beside the main column starts past this.
const panelMinColumn = 40

func prefixColumns(line string, columns int) string {
	col := 0
	var b strings.Builder
	for _, ch := range promptGraphemes(line) {
		col += promptCellWidth(ch)
		if col > columns {
			break
		}
		b.WriteString(ch)
	}
	return b.String()
}

// promptGraphemes splits s into rough grapheme clusters: a rune with the
// combining marks, variation selectors and ZWJ sequences after it.
func promptGraphemes(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		_, n := utf8.DecodeRuneInString(s[i:])
		j := i + n
		for j < len(s) {
			r, m := utf8.DecodeRuneInString(s[j:])
			if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x1F3FB && r <= 0x1F3FF) {
				j += m
				continue
			}
			if r == 0x200D && j+m < len(s) {
				_, k := utf8.DecodeRuneInString(s[j+m:])
				j += m + k
				continue
			}
			break
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

var promptWide = [][2]rune{{0x1100, 0x115f}, {0x2e80, 0x303e}, {0x3041, 0x33ff}, {0x3400, 0x4dbf}, {0x4e00, 0x9fff}, {0xa000, 0xa4cf}, {0xac00, 0xd7a3}, {0xf900, 0xfaff}, {0xfe30, 0xfe4f}, {0xff00, 0xff60}, {0xffe0, 0xffe6}, {0x20000, 0x3fffd}}

// promptCellWidth: 2 for East Asian wide characters and emoji, else 1.
func promptCellWidth(ch string) int {
	r, _ := utf8.DecodeRuneInString(ch)
	if r < 0x80 && len(ch) == 1 {
		return 1
	}
	if strings.ContainsRune(ch, 0xFE0F) || (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF && strings.ContainsRune(ch, 0xFE0F)) {
		return 2
	}
	for _, w := range promptWide {
		if r >= w[0] && r <= w[1] {
			return 2
		}
	}
	return 1
}

// PromptStripAnsi removes CSI / OSC escapes (terminal.ts stripAnsi, for
// parsePrompt's input).
func PromptStripAnsi(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != 0x1b {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
		case ']', 'P', '_', '^', 'X':
			j := i + 2
			for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
				j++
			}
			if j < len(s) && s[j] == 0x1b {
				j++
			}
			i = j
		default:
			i++
		}
	}
	return b.String()
}
