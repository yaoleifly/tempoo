package herdr

// A choice drawn without numbers: Claude Code's own dialogs ("Teach auto mode
// about your environment?"), and the select lists of pi's extensions, mark
// the row under the cursor (❯ Continue) and say under the list which keys
// answer (Enter to continue · Esc to cancel). The agent may not report
// itself blocked while one is up, so the chat looks for them on screen.

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	// The key hints under a dialog, in Claude Code's words and pi's.
	rePromptHint = lazyre.New(`(?i)(\b(enter|return)\b|⏎|↵)\s*(to\s+)?(select|confirm|continue|submit|choose|toggle)\b|\besc(ape)?\b\s*(to\s+)?(cancel|go back|back|close|dismiss|exit|skip)\b`)
	reBareCursor = lazyre.New(`^(\s*)([❯›→▶]|>)\s+(\S.*)$`)
	// The mark on the choice in use, between the cursor and its name.
	reBareMark = lazyre.New(`^[✓✔]\s+`)
	// A search box's row: its prompt alone, or what was typed after it.
	reBareSearch  = lazyre.New(`^[>❯›](\s.*)?$`)
	reSentenceEnd = lazyre.New(`[.?!:;。？！：；…)）]$`)
	// A field's value after its name: "How you use Claude here   ‹ Mixed ›".
	reBareValue = lazyre.New(`^(.*?\S)\s{2,}(‹\s*(.+?)\s*›|\S.*)$`)
	reLeadSpace = lazyre.New(`^\s*`)
	reEsc       = lazyre.New(`(?i)\besc(ape)?\b`)
	// A hint in brackets belongs to a status line, not to a dialog's keys:
	// "⠋ Thinking... (Enter/Esc to cancel)".
	reParen = lazyre.New(`\([^()]*\)`)
	// A row of agy's panel under its input box: background tasks
	// ("● [22:47:17] sleep 40 running"), subagents ("● Agent(...)"),
	// swarm status ("● Swarm(...)"), and overflow ("↓ 1 more").
	reAgyTask = lazyre.New(`^(?:[●○◉◌•](?:\s|\[\d{1,2}:\d{2}(:\d{2})?\]\s)|[↑↓]\s+\d+\s+more\b)`)
	// agy's footer when it gives no keys.
	reAgyFooter = lazyre.New(`^(\? for shortcuts|Press up to edit queued messages)\b`)
	// agy's keys row under a dialog of its own: "Keyboard: ↑/↓ Navigate  enter Select  esc Close".
	reAgyKeys = lazyre.New(`^Keyboard:\s`)
	// agy's title over a dialog of its own: "Antigravity CLI  quota limit reached".
	reAgyDialogTitle = lazyre.New(`^Antigravity CLI\s{2,}\S`)
)

// agyDetailPairs: the rows of a list without numbers are agy's choices
// each with a line under it that says what it does, drawn dim and level
// with the choices (its "Quota limit reached" dialog):
//
//	> Add AI credits
//	  Purchase top-up credits in your browser
//	  Switch model
//	  Continue with another available model (/model)
//
// The plain text tells them apart by shape only: under agy's keys row, an
// even count of rows with the cursor on a first one, and every second one a
// sentence (four words or more) longer than the choice above it. agy's model
// list, the same keys under it, has short names and its Effort row.
func agyDetailPairs(labels []string, cur int, hint string) bool {
	n := len(labels)
	if !reAgyKeys.MatchString(hint) || n < 4 || n%2 != 0 || cur < 0 || cur%2 != 0 {
		return false
	}
	for k := 0; k < n; k += 2 {
		a, b := len(strings.Fields(labels[k])), len(strings.Fields(labels[k+1]))
		if b < 4 || b <= a {
			return false
		}
	}
	return true
}

// ScreenDialog: the screen ends in a choice waiting for a key, by the hints
// under it, and not in the agent's input box: Antigravity (agy) says
// "esc to cancel" under its input box all through a turn, which read as a
// dialog's keys and made the last numbered list of the reply above it, the
// agent's own suggestions, a question pinned over the composer (Discord,
// 2026-11-25).
func ScreenDialog(screen string) bool {
	lines := blankHcNotes(strings.Split(PromptStripAnsi(screen), "\n"))
	if agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0 || ompSwitchSheet(lines) != nil {
		return true
	}
	h := hintRow(lines)
	// Keys above the input box are the transcript's: a dialog takes its place.
	return h >= 0 && !underInputBox(lines, h) && !InputBoxBelow(lines, h)
}

// InputBoxShows: the screen ends in the agent's input box, its keys under
// it ("esc to cancel" while agy works), so no dialog is up: one takes the
// input box's place. An Alma on another computer that predates the agy fix
// still calls agy at work blocked, and the banner came up with nothing to
// answer (X: @Orz_C).
//
// agy's footer is not always keys: "? for shortcuts", or "Press up to edit
// queued messages" while a message waits for the turn to end (agy 1.5.25).
func InputBoxShows(screen string) bool {
	lines := blankHcNotes(strings.Split(PromptStripAnsi(screen), "\n"))
	// agy's and omp's approval panels stand over their input boxes.
	if agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0 {
		return false
	}
	h := hintRow(lines)
	if h < 0 {
		h = agyFooterRow(lines)
	}
	return h >= 0 && underInputBox(lines, h)
}

// agyFooterRow is the last non-empty line when it is agy's footer without
// keys in it, -1 otherwise.
func agyFooterRow(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		t := trimFrame(lines[i])
		if t == "" {
			continue
		}
		if reAgyFooter.MatchString(t) {
			return i
		}
		return -1
	}
	return -1
}

// isRule: a line of a box's horizontal edge, nothing else.
func isRule(t string) bool {
	return utf8.RuneCountInString(t) >= 3 && allIn(t, "─━═")
}

// underInputBox: the hint row h is the footer of the agent's input box, a
// prompt (> or ❯) between two rules right above it, or on the box's bottom
// edge itself ("──── esc to cancel"). A dialog takes the input box's place.
func underInputBox(lines []string, h int) bool {
	bottom := -1
	if t := trimFrame(lines[h]); strings.HasPrefix(t, "───") {
		bottom = h
	} else {
		for i, seen := h-1, 0; i >= 0 && seen < 3; i-- {
			t := trimFrame(lines[i])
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
	// agy draws its background tasks, subagents, and swarm status in a panel
	// of their own between the input box and the footer ("● [22:47:17] sleep 40
	// running", "● Agent(...)", "● Swarm(...)", "↓ 1 more"), so the box is the
	// next one up.
	for panels := 0; bottom >= 0 && panels < 3; panels++ {
		top := -1
		for i := bottom - 1; i >= 0 && bottom-i <= 16; i-- {
			if isRule(trimFrame(lines[i])) {
				top = i
				break
			}
		}
		if top < 0 {
			return false
		}
		tasks := false
		for j := top + 1; j < bottom; j++ {
			t := trimFrame(lines[j])
			if t == "" {
				continue
			}
			if reAgyTask.MatchString(t) {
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

// hintRow is the last line of lines that gives the dialog's keys, -1 for none.
func hintRow(lines []string) int {
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < 6; i-- {
		t := trimFrame(lines[i])
		if t == "" {
			continue
		}
		seen++
		if rePromptHint.MatchString(reParen.ReplaceAllString(t, "")) {
			return i
		}
	}
	return -1
}

// parseBarePrompt reads a list without numbers: the row the cursor marks and
// the rows level with it, up to the key hints. lines are the screen's last
// rows, frames not trimmed.
func parseBarePrompt(raw []string) *PendingPrompt {
	p, _ := parseBareAt(raw)
	return p
}

// parseBareAt is parseBarePrompt and the row its list starts on.
//
// pi's /model list marks the model in use with a ✓ between the cursor and
// the name, and wraps a row too long for the pane at the left edge:
//
//	→ ✓ qoder/qmodel_38max (Qwen3.8-Max · Qoder) [magpie]
//	    auto/gemini-4-neon (Gemini 4 Neon · routing group) [magpie] ·
//	default
//	  ✓ claude-fable-5 [anthropic]
//
// The names line up past the mark, so a marked row counts as level with
// the rest, and a row at the edge right under one is the rest of it; the
// list read as one row and the chat showed no picker at all.
func parseBareAt(raw []string) (*PendingPrompt, int) {
	h := hintRow(raw)
	// Keys under the agent's own input box are no dialog's: agy's "esc to
	// cancel" all through a turn, with the message sent last ("> 测试…")
	// above the box like a cursor on a list, and what it printed after
	// that as the list (X: @Orz_C).
	if h < 0 || underInputBox(raw, h) || InputBoxBelow(raw, h) {
		return nil, -1
	}
	// The row the cursor is on, the nearest one above the hints.
	cur, col := -1, 0
	for i := h - 1; i >= 0 && h-i <= 24; i-- {
		line := stripFrameLeft(raw[i])
		if m := reBareCursor.FindStringSubmatch(line); m != nil {
			cur = i
			text := m[3]
			if k := reBareMark.FindString(text); k != "" {
				text = text[len(k):]
			}
			col = len([]rune(line)) - len([]rune(text))
			break
		}
	}
	if cur < 0 {
		return nil, -1
	}
	blank := func(i int) bool { return strings.TrimSpace(trimFrame(raw[i])) == "" }
	// rowAt is the choice on row i and whether it is marked in use.
	rowAt := func(i int) (string, bool, bool) {
		line := strings.TrimRight(stripFrameLeft(raw[i]), " │┃║")
		text := ""
		if i == cur {
			text = reBareCursor.FindStringSubmatch(line)[3]
		} else {
			lead := len([]rune(reLeadSpace.FindString(line)))
			text = strings.TrimSpace(line)
			if text == "" {
				return "", false, false
			}
			if k := reBareMark.FindString(text); k != "" && lead+len([]rune(k)) == col {
				return strings.TrimSpace(text[len(k):]), true, true
			}
			if lead != col {
				return "", false, false
			}
		}
		if k := reBareMark.FindString(text); k != "" {
			return strings.TrimSpace(text[len(k):]), true, true
		}
		return strings.TrimSpace(text), false, true
	}
	isRow := func(i int) bool {
		_, _, ok := rowAt(i)
		return ok
	}
	// wrapped: row i is the rest of the row above it, wrapped to the
	// pane's left edge. Never absorb a box border or divider row (├────┤).
	wrapped := func(i int) bool {
		if col < 2 || i == 0 || blank(i) || blank(i-1) {
			return false
		}
		t := trimFrame(raw[i])
		if t == "" || allIn(t, "─━═╭╮╰╯├┤┌┐└┘┬┴┼╌┄┈╍▔▁") {
			return false
		}
		if _, ok := ompApprovalTopTitle(t, false); ok {
			return false
		}
		return len([]rune(reLeadSpace.FindString(stripFrameLeft(raw[i])))) == 0 && !isRow(i)
	}
	// The rows level with the cursor's, blank lines between them allowed.
	first, last := cur, cur
	for i := cur - 1; i >= 0; i-- {
		if blank(i) {
			continue
		}
		if wrapped(i) {
			j := i - 1
			for j > 0 && wrapped(j) {
				j--
			}
			if !isRow(j) {
				break
			}
			i = j
		} else if !isRow(i) {
			break
		}
		first = i
	}
	for i := cur + 1; i < h; i++ {
		if blank(i) {
			continue
		}
		if !isRow(i) && !wrapped(i) {
			break
		}
		last = i
	}
	// A wrapped message above the agent's own input box ("> 选A…\n  一定的…")
	// is chat history, never a menu whose hints sit below the input box.
	if InputBoxBelow(raw, last) {
		return nil, -1
	}
	type bareRow struct {
		i      int
		label  string
		marked bool
	}
	var rows []bareRow
	for i := first; i <= last; i++ {
		if label, marked, ok := rowAt(i); ok {
			rows = append(rows, bareRow{i, label, marked})
		} else if wrapped(i) && len(rows) > 0 {
			rows[len(rows)-1].label += " " + strings.TrimSpace(trimFrame(raw[i]))
		}
	}
	// agy's choices each with what it does under it: the second row of a
	// pair is the first's detail, never a choice the cursor lands on.
	details := map[int]string{}
	labels, at := make([]string, len(rows)), -1
	for k, r := range rows {
		labels[k] = r.label
		if r.i == cur {
			at = k
		}
	}
	if agyDetailPairs(labels, at, trimFrame(raw[h])) {
		kept := rows[:0:0]
		for k := 0; k < len(rows); k += 2 {
			kept = append(kept, rows[k])
			details[rows[k].i] = rows[k+1].label
		}
		rows = kept
	}
	p := &PendingPrompt{Cursor: -1, Bare: true}
	for _, r := range rows {
		i, label := r.i, r.label
		if label == "" {
			continue
		}
		if r.marked {
			label += " ✓"
		}
		o := PromptOption{Number: chatItoa(len(p.Options) + 1), Label: label, Selected: i == cur, Detail: details[i]}
		if m := reBareValue.FindStringSubmatch(label); m != nil {
			v := strings.TrimSpace(m[2])
			switch {
			case strings.HasPrefix(v, "(") && strings.HasSuffix(v, ")"):
				// A note on a choice, agy's "Gemini 4 Neon     (current)":
				// the row still picks, it doesn't turn.
				o.Label = m[1] + " " + v
			case m[3] != "":
				o.Label, o.Value, o.Cycles = m[1], m[3], true
			case strings.HasPrefix(v, "◂") && strings.HasSuffix(v, "▸"):
				// agy's Effort slider under its model list (tovelo, Discord):
				// ←/→ move it from any row, the cursor never lands on it.
				o.Label, o.Value, o.Cycles, o.Free = m[1], sliderLevel(raw[i], raw, i, h), true, true
			default:
				o.Label, o.Value = m[1], v
			}
		}
		if i == cur {
			p.Cursor = len(p.Options)
		}
		p.Options = append(p.Options, o)
	}
	if len(p.Options) < 2 {
		return nil, -1
	}
	// The question: the first sentence of the dialog, under its rule, else
	// the line just above the list; the lines between say what it is about.
	// A titled box top border (╭─ Title ───╮) ends the dialog and supplies its title.
	var above []string
	for i := first - 1; i >= 0 && first-i <= 14; i-- {
		t := trimFrame(raw[i])
		if t != "" && allIn(t, "─━═╭╮╰╯├┤┌┐└┘▔▁") {
			break
		}
		if title, ok := ompApprovalTopTitle(t, false); ok {
			if title != "" {
				above = append([]string{title}, above...)
			}
			break
		}
		above = append([]string{t}, above...)
	}
	for len(above) > 0 && above[0] == "" {
		above = above[1:]
	}
	// agy's title row over a dialog of its own ("Antigravity CLI  quota
	// limit reached") names the program; the question is the row under it.
	if len(above) > 1 && reAgyDialogTitle.MatchString(above[0]) {
		above = above[1:]
	}
	for len(above) > 0 && above[0] == "" {
		above = above[1:]
	}
	for len(above) > 0 && above[len(above)-1] == "" {
		above = above[:len(above)-1]
	}
	above = askingRowFirst(above)
	// A search box over the list (pi's /model: "> " and what was typed)
	// is no part of the question.
	if n := len(above); n > 0 && reBareSearch.MatchString(above[n-1]) {
		above = above[:n-1]
		for len(above) > 0 && above[len(above)-1] == "" {
			above = above[:len(above)-1]
		}
	}
	if len(above) > 0 {
		// A question too long for the pane goes on on the next row: rows
		// join up to one that ends a sentence (pi's "… Use /login to add" /
		// "providers.").
		q, k := above[0], 1
		for k < len(above) && above[k] != "" && !reSentenceEnd.MatchString(q) {
			q += " " + above[k]
			k++
		}
		p.Question = &q
		var detail []string
		para := ""
		for _, l := range above[k:] {
			if l == "" {
				if para != "" {
					detail = append(detail, para)
				}
				para = ""
				continue
			}
			if para != "" {
				para += " "
			}
			para += l
		}
		if para != "" {
			detail = append(detail, para)
		}
		if len(detail) > 0 {
			p.Context = &PromptContext{Title: detail[0], Detail: detail[1:], Notes: []string{}}
		}
	}
	p.Cancel = reEsc.MatchString(trimFrame(raw[h]))
	return p, first
}

// askingRowFirst: agy's trust dialog opens with what it is about
// ("Accessing workspace:" over the folder) and asks under it ("Do you trust
// the contents of this project?"). The asking row is the question; the
// label and its value, joined, head its detail (Discord: HuanCheng Bai).
func askingRowFirst(above []string) []string {
	if len(above) < 3 || !strings.HasSuffix(above[0], ":") {
		return above
	}
	for i := 2; i < len(above); i++ {
		if above[i-1] != "" || !strings.HasSuffix(above[i], "?") {
			continue
		}
		lead := ""
		for _, l := range above[:i] {
			if l != "" {
				lead = strings.TrimSpace(lead + " " + l)
			}
		}
		out := []string{above[i], "", lead}
		return append(out, above[i+1:]...)
	}
	return above
}

// sliderLevel reads a slider's setting: the stop marked ◉ among ●/◉/○,
// named by the word under it on the next row ("low medium high xhigh"),
// else by its place ("3/4").
func sliderLevel(line string, raw []string, i, h int) string {
	stops, at := 0, -1
	for _, r := range line {
		switch r {
		case '◉':
			at = stops
			stops++
		case '●', '○':
			stops++
		}
	}
	if at < 0 {
		return ""
	}
	if i+1 < h {
		if names := strings.Fields(trimFrame(raw[i+1])); len(names) == stops {
			return names[at]
		}
	}
	return chatItoa(at+1) + "/" + chatItoa(stops)
}

// stripFrameLeft drops a box's left edge, keeping the indent inside it.
func stripFrameLeft(s string) string {
	t := strings.TrimLeft(s, " ")
	for _, e := range []string{"│", "┃", "║"} {
		if strings.HasPrefix(t, e) {
			return strings.TrimPrefix(t, e)
		}
	}
	return s
}
