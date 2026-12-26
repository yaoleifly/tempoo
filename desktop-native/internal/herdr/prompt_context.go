package herdr

import (
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var rePromptQueueSuffix = lazyre.New(`^(.+?)(\s+)(\d+)\s+of\s+(\d+)$`)

// splitPromptQueue extracts Claude Code's right-aligned queue counter ("5 of 16")
// from the panel's title row before unwrap runs. Requiring either a multi-space
// gap or reaching the panel's right edge avoids false positives on titles like
// "Step 2 of 5" while handling tight narrow terminals where gap is 1 column.
func splitPromptQueue(line string, cells, width int) (string, string) {
	m := rePromptQueueSuffix.FindStringSubmatch(line)
	if m == nil {
		return line, ""
	}
	title := strings.TrimSpace(m[1])
	if title == "" {
		return line, ""
	}
	n, err1 := strconv.Atoi(m[3])
	total, err2 := strconv.Atoi(m[4])
	if err1 != nil || err2 != nil || n < 1 || total < 2 || n > total {
		return line, ""
	}
	if len(m[2]) < 2 && (width <= 0 || cells < width-2) {
		return line, ""
	}
	return title, m[3] + " of " + m[4]
}

// promptQueueIndex returns N from "N of M", or 0 when absent or malformed.
func promptQueueIndex(queue string) int {
	before, after, ok := strings.Cut(strings.TrimSpace(queue), " of ")
	if !ok {
		return 0
	}
	n, err1 := strconv.Atoi(strings.TrimSpace(before))
	total, err2 := strconv.Atoi(strings.TrimSpace(after))
	if err1 != nil || err2 != nil || n < 1 || total < 2 || n > total {
		return 0
	}
	return n
}

// stripPromptQueueFromRaw removes the extracted right-aligned queue counter
// from the first line of a Raw context so total-count growth ("5 of 16" ->
// "5 of 21") still compares equal while position changes are caught by QueuePos.
func stripPromptQueueFromRaw(raw, queue string) string {
	if queue == "" {
		return raw
	}
	first, rest, hasNL := strings.Cut(raw, "\n")
	trimmed := strings.TrimRight(first, " ")
	if before, ok := strings.CutSuffix(trimmed, queue); ok {
		first = strings.TrimRight(before, " ")
	}
	if !hasNL {
		return first
	}
	return first + "\n" + rest
}

// promptContext reads what the question at row q is about from the rows
// above it, by their shape rather than their count: up to the rule that
// opens the panel (─ or ╭), or to the top of the screen when the panel is
// taller than it (Clipped). In it, blocks part at blank and dashed (╌) rows,
// and a block's rows are either quoted (│) or not. Claude Code's panel:
//
//	─────────────
//	 Bash command                       title, then detail rows
//	 Run the build
//	╌╌╌╌╌╌╌╌╌╌╌╌╌
//	 │ make build                       the command: the first quoted block
//	╌╌╌╌╌╌╌╌╌╌╌╌╌
//	 │ Dangerous rm operation …         notes: whatever follows it
//
// An older one boxes it (╭) with the command indented. When none of this
// fits, Raw keeps the rows as the screen shows them. raw has no escapes.
func promptContext(raw []string, q int) *PromptContext {
	i := q - 1
	for i >= 0 {
		t := strings.TrimSpace(raw[i])
		if t != "" && allIn(t, "─━═╭╮") {
			break
		}
		i--
	}
	clipped := i < 0
	region := raw[i+1 : q]
	boxed := !clipped && strings.HasPrefix(strings.TrimSpace(raw[i]), "╭")
	if clipped {
		// A box whose top is off the screen: its rows end in │ too.
		boxed = len(region) > 0
		seen := false
		for _, l := range region {
			t := strings.TrimSpace(l)
			if t == "" {
				continue
			}
			seen = true
			if !strings.HasPrefix(t, "│") || !strings.HasSuffix(t, "│") || len([]rune(t)) < 2 {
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
		if t := strings.TrimSpace(l); t != "" && allIn(t, "─━═╭╮╌┄┈╍") {
			width = max(width, cellsOf(strings.TrimRight(l, " ")))
		}
	}
	if width == 0 {
		width = screenWidth(raw)
	}
	width--

	type row struct {
		text  string // the row's words, frame and quote bar gone
		cells int    // where its words end on screen, in cells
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
		indented := reIndented3.MatchString(line)
		if boxed {
			lead := len(line) - len(strings.TrimLeft(line, " "))
			line = line[lead:]
			line = strings.TrimPrefix(line, "│")
			if strings.HasSuffix(line, "│") {
				line = strings.TrimSuffix(line, "│")
				edge = width - 2
			}
			indented = reIndented3.MatchString(line)
			line = strings.Repeat(" ", lead+1) + strings.TrimRight(line, " ")
		}
		t := strings.TrimSpace(line)
		if t == "" || allIn(t, "╌┄┈╍") {
			open = false
			continue
		}
		quoted := strings.HasPrefix(t, "│")
		text := t
		if quoted {
			// The bar and the one space after it; the rest is the text's
			// own indent (a heredoc's, a script's).
			text = strings.TrimPrefix(strings.TrimPrefix(t, "│"), " ")
		}
		r := row{text: text, cells: cellsOf(line) + (width - edge)}
		if open && len(blocks) > 0 && blocks[len(blocks)-1].quoted == quoted {
			last := blocks[len(blocks)-1]
			last.rows = append(last.rows, r)
		} else {
			blocks = append(blocks, &block{quoted, indented, []row{r}})
			open = true
		}
	}
	// unwrap joins rows the terminal wrapped and keeps the line breaks the
	// text has: a row ends where the text did when the next row's first word
	// would have fit after it. A word too long for a row is cut at the edge
	// (a path, a run of CJK): it goes back together without a space.
	unwrap := func(rows []row) []string {
		var out []string
		for k, r := range rows {
			if k > 0 {
				prev := rows[k-1]
				if prev.cells+1+firstWordCells(r.text) > width {
					sep := " "
					full := prev.cells+cellsOf(firstGrapheme(r.text)) > width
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
			parts[k] = strings.TrimSpace(r.text)
		}
		return strings.Join(parts, " ")
	}
	rawText := func() *PromptContext {
		text := screenText(region)
		if text == "" {
			return nil
		}
		queue := ""
		if !clipped && len(blocks) > 0 && len(blocks[0].rows) > 0 {
			_, queue = splitPromptQueue(blocks[0].rows[0].text, blocks[0].rows[0].cells, width)
		}
		return &PromptContext{Detail: []string{}, Notes: []string{}, Queue: queue, Clipped: clipped, Raw: &text}
	}
	if len(blocks) == 0 {
		return nil
	}
	ctx := &PromptContext{Detail: []string{}, Notes: []string{}, Clipped: clipped}
	rest := blocks
	if !clipped || !blocks[0].quoted && !(boxed && blocks[0].indented) {
		if blocks[0].quoted {
			return rawText()
		}
		if clipped {
			// The top of the screen is part of something taller: no title.
			ctx.Detail = append(ctx.Detail, unwrap(blocks[0].rows)...)
		} else {
			title, queue := splitPromptQueue(blocks[0].rows[0].text, blocks[0].rows[0].cells, width)
			if queue != "" {
				// Claude Code renders the right-aligned queue aside ("5 of 16")
				// only when title + source + aside fit on a single row, so row 0
				// never wraps onto row 1.
				ctx.Title = title
				ctx.Queue = queue
				if len(blocks[0].rows) > 1 {
					ctx.Detail = append(ctx.Detail, unwrap(blocks[0].rows[1:])...)
				}
			} else {
				head := unwrap(blocks[0].rows)
				ctx.Title = head[0]
				ctx.Detail = append(ctx.Detail, head[1:]...)
			}
		}
		rest = blocks[1:]
	}
	c := -1
	for k, b := range rest {
		if b.quoted {
			c = k
			break
		}
	}
	switch {
	case c >= 0:
		cmd := lines(rest[c])
		ctx.Command = &cmd
		for _, b := range rest[:c] {
			ctx.Detail = append(ctx.Detail, prose(b))
		}
		for _, b := range rest[c+1:] {
			ctx.Notes = append(ctx.Notes, prose(b))
		}
	case boxed && len(rest) > 0 && rest[0].indented:
		cmd := rest[0].rows[0].text
		if clipped {
			// The box's top is gone, and with it where the command began.
			cmd = lines(rest[0])
		} else {
			for _, r := range rest[0].rows[1:] {
				ctx.Detail = append(ctx.Detail, r.text)
			}
		}
		ctx.Command = &cmd
		for _, b := range rest[1:] {
			ctx.Notes = append(ctx.Notes, prose(b))
		}
	default:
		return rawText()
	}
	return ctx
}

// screenWidth is the screen's width in cells: its widest row.
func screenWidth(raw []string) int {
	w := 0
	for _, l := range raw {
		w = max(w, cellsOf(strings.TrimRight(l, " ")))
	}
	return w
}

func cellsOf(s string) int {
	n := 0
	for _, g := range promptGraphemes(s) {
		n += promptCellWidth(g)
	}
	return n
}

// firstWordCells is how wide s's first word is, up to a space: the unit the
// terminal's word wrap moves to the next row (a run of CJK is one too).
func firstWordCells(s string) int {
	n := 0
	for _, g := range promptGraphemes(s) {
		if strings.TrimSpace(g) == "" {
			break
		}
		n += promptCellWidth(g)
	}
	return n
}

func firstGrapheme(s string) string {
	if g := promptGraphemes(s); len(g) > 0 {
		return g[0]
	}
	return ""
}

// lastWordCells is how wide s's last word is.
func lastWordCells(s string) int {
	g := promptGraphemes(s)
	n := 0
	for k := len(g) - 1; k >= 0 && strings.TrimSpace(g[k]) != ""; k-- {
		n += promptCellWidth(g[k])
	}
	return n
}

// screenText is rows as the screen shows them, less the indent they share
// and the blank rows around them.
func screenText(rows []string) string {
	lo, hi := 0, len(rows)
	for lo < hi && strings.TrimSpace(rows[lo]) == "" {
		lo++
	}
	for hi > lo && strings.TrimSpace(rows[hi-1]) == "" {
		hi--
	}
	if lo == hi {
		return ""
	}
	indent := -1
	for _, l := range rows[lo:hi] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " "))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	out := make([]string, 0, hi-lo)
	for _, l := range rows[lo:hi] {
		l = strings.TrimRight(l, " ")
		if len(l) >= indent {
			l = l[indent:]
		} else {
			l = ""
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// CellsOf is how many terminal cells s takes.
func CellsOf(s string) int { return cellsOf(s) }
