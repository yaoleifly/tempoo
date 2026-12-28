package herdr

import "strings"

// AnsiRow is one line of a screen, parsed once for as long as it is shown.
type AnsiRow struct {
	Spans []AnsiSpan
	// Width is the cells it fills.
	Width int
	// Look is what the view made of it.
	Look any

	after AnsiStyle
	open  bool
	seen  uint64
}

// AnsiScreen reads a screen line by line and keeps the lines: a screen that
// comes again with one row changed (a spinner's step, a typed letter) costs
// one row (postmortem 649). The zero value is ready.
type AnsiScreen struct {
	rows map[ansiRowKey]*AnsiRow
	pass uint64
	out  []*AnsiRow
}

// ansiRowKey is a line and the style the lines above left it in.
type ansiRowKey struct {
	style AnsiStyle
	line  string
}

// ansiScreenKeep is how many reads ago a line may last have been shown and
// still be kept, once there are more kept than shown.
const ansiScreenKeep = 4

// Rows are the lines, as AnsiLines of them joined; the slice is good until
// the next call. ok is false for lines that can't be read one by one: an
// escape goes on past the end of one.
func (a *AnsiScreen) Rows(lines []string) (rows []*AnsiRow, ok bool) {
	if a.rows == nil {
		a.rows = make(map[ansiRowKey]*AnsiRow, len(lines)+8)
	}
	a.pass++
	a.out = a.out[:0]
	var style AnsiStyle
	for k, line := range lines {
		r := a.rows[ansiRowKey{style, line}]
		if r == nil {
			line = strings.Clone(line) // not the whole screen's text with it
			r = &AnsiRow{}
			r.Spans, r.after, r.open = parseAnsi(line, style)
			r.Width = TextWidth(spansText(r.Spans))
			a.rows[ansiRowKey{style, line}] = r
		}
		r.seen = a.pass
		if r.open && k < len(lines)-1 {
			return nil, false
		}
		a.out = append(a.out, r)
		style = r.after
	}
	if len(a.rows) > 2*len(lines)+32 {
		for k, r := range a.rows {
			if a.pass-r.seen >= ansiScreenKeep {
				delete(a.rows, k)
			}
		}
	}
	return a.out, true
}

func spansText(spans []AnsiSpan) string {
	if len(spans) == 1 {
		return spans[0].Text
	}
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// FittingRule is a line of width cells with its rules shortened to columns,
// as FittingRules.
func FittingRule(line string, width, columns int) string {
	return fittingRule(line, width-columns)
}

// ScreenPatched is the text a patch of the pushed screen makes of the one
// before: a string is a new row, [start, n] are n rows of before from start.
// ok is false for a patch that doesn't fit it.
func ScreenPatched(before string, patch []any) (text string, ok bool) {
	old := strings.Split(before, "\n")
	out := make([]string, 0, len(old)+len(patch))
	for _, p := range patch {
		switch p := p.(type) {
		case string:
			out = append(out, p)
		case []any:
			if len(p) != 2 {
				return "", false
			}
			start, okS := p[0].(float64)
			n, okN := p[1].(float64)
			if !okS || !okN || start < 0 || n < 0 || int(start)+int(n) > len(old) {
				return "", false
			}
			out = append(out, old[int(start):int(start)+int(n)]...)
		default:
			return "", false
		}
	}
	return strings.Join(out, "\n"), true
}
