package herdr

import (
	"slices"
	"strconv"
	"strings"
)

// Reflow is raw as the pane drew it at paneColumns, laid out at width.
func Reflow(raw string, paneColumns, width int) string {
	var r Reflower
	return strings.Join(r.Lines(strings.Split(raw, "\n"), paneColumns, width), "\n")
}

// Reflower lays a screen's lines out at another width and keeps the
// paragraphs: a screen that comes again with one row changed costs the
// paragraph that row is in (postmortem 649). The zero value is ready.
type Reflower struct {
	rows  map[reflowKey]*reflowRow
	pass  uint64
	in    []*reflowRow
	fresh []*reflowRow
}

// reflowKey is a line and what the lines above left on: a background,
// reverse video.
type reflowKey struct {
	line        string
	bg, reverse bool
}

type reflowRow struct {
	raw         string // with its painted spaces marked
	read        *line  // raw read, while a pass needs it
	bg, reverse bool   // after it
	seen        uint64

	boxy, blank, endsWide, firstWide    bool
	width, indent, textStart, firstWord int

	// The paragraph this row last started, and how it was laid out.
	para []*reflowRow
	at   reflowAt
	laid []string
}

type reflowAt struct{ columns, wrapAt, width int }

// Lines are the lines as the pane drew them at paneColumns, laid out at
// width.
func (f *Reflower) Lines(lines []string, paneColumns, width int) []string {
	if width < 8 {
		return lines
	}
	f.read(lines)
	rows := f.in
	// A TUI often wraps a little short of the pane's edge: the widest
	// written line says where.
	written, seen := 0, false
	for _, r := range rows {
		if !r.boxy {
			written = max(written, r.width)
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
	at := reflowAt{paneColumns, max(1, min(paneColumns, wa)), width}

	out := make([]string, 0, len(lines)+8)
	for i := 0; i < len(rows); {
		n := reflowParagraph(rows[i:], at)
		first := rows[i]
		if first.laid == nil || first.at != at || !slices.Equal(first.para, rows[i:i+n]) {
			first.at, first.para = at, append(first.para[:0], rows[i:i+n]...)
			first.laid = f.lay(first.para, at)
		}
		out = append(out, first.laid...)
		i += n
	}
	for _, r := range f.fresh {
		r.read = nil
	}
	clear(f.fresh)
	f.fresh = f.fresh[:0]
	return out
}

// read makes f.in of the lines.
func (f *Reflower) read(lines []string) {
	if f.rows == nil {
		f.rows = make(map[reflowKey]*reflowRow, len(lines)+8)
	}
	f.pass++
	f.in = f.in[:0]
	bg, reverse := false, false
	for _, ln := range lines {
		r := f.rows[reflowKey{ln, bg, reverse}]
		if r == nil {
			ln = strings.Clone(ln) // not the whole screen's text with it
			r = &reflowRow{}
			r.raw, r.bg, r.reverse = paintingSpaces(ln, bg, reverse)
			l := f.line(r)
			r.boxy, r.blank, r.endsWide = l.isBoxy(), l.isBlank(), l.endsWide()
			r.width, r.indent, r.textStart = l.width(), l.indent(), l.textStart()
			r.firstWord, r.firstWide = l.firstWord()
			f.rows[reflowKey{ln, bg, reverse}] = r
		}
		r.seen = f.pass
		f.in = append(f.in, r)
		bg, reverse = r.bg, r.reverse
	}
	if len(f.rows) > 2*len(lines)+32 {
		for k, r := range f.rows {
			if f.pass-r.seen >= ansiScreenKeep {
				delete(f.rows, k)
			}
		}
	}
}

// line is r read, until the pass is over.
func (f *Reflower) line(r *reflowRow) line {
	if r.read == nil {
		l := parseLine(r.raw)
		r.read = &l
		f.fresh = append(f.fresh, r)
	}
	return *r.read
}

const reflowSlack = 3

// reflowJoins says whether next goes on with the paragraph row is the last
// line of, whose text starts at hang; soft is the terminal's own wrap: the
// row filled the pane, and the rest went on the next row from its first
// column.
func reflowJoins(row, next *reflowRow, hang int, at reflowAt) (joins, soft bool) {
	if next.blank || next.boxy {
		return false, false
	}
	if row.width >= at.columns && next.indent == 0 {
		return true, true
	}
	// A TUI's wrap: what follows lines up under the text, is no new list
	// item, and its first word didn't fit.
	if next.indent != hang || next.textStart != next.indent {
		return false, false
	}
	need := next.firstWord
	if !(next.firstWide || row.endsWide) {
		need++
	}
	return row.width+need > at.wrapAt-reflowSlack, false
}

// reflowParagraph is how many of the rows the first one's paragraph takes.
func reflowParagraph(rows []*reflowRow, at reflowAt) int {
	n := 1
	if rows[0].boxy {
		return n
	}
	hang := rows[0].textStart
	for ; n < len(rows); n++ {
		joins, soft := reflowJoins(rows[n-1], rows[n], hang, at)
		if !joins {
			break
		}
		if soft {
			hang = 0
		}
	}
	return n
}

// lay lays a paragraph out.
func (f *Reflower) lay(para []*reflowRow, at reflowAt) []string {
	ln := f.line(para[0])
	if para[0].boxy {
		return wrap(fitBox(ln, at.width), 0, at.width)
	}
	hang := para[0].textStart
	for k, next := range para[1:] {
		row := para[k]
		var tokens []token
		if _, soft := reflowJoins(row, next, hang, at); soft {
			hang = 0
			tokens = append(tokens, ln.tokens...)
		} else {
			tokens = append(tokens, ln.trimmingTrailingSpaces().tokens...)
			if !(next.firstWide || row.endsWide) {
				tokens = append(tokens, spaceTok)
			}
		}
		ln = line{append(tokens, f.line(next).droppingIndent(hang)...)}
	}
	return wrap(ln.trimmingTrailingSpaces(), min(hang, at.width/3), at.width)
}

// paintingSpaces is a line with each space drawn on a background (or in
// reverse video) made painted. bg and reverse are what the lines above left
// on, and what this one does.
func paintingSpaces(raw string, bg, reverse bool) (string, bool, bool) {
	if !bg && !reverse && !strings.Contains(raw, "\x1b[") {
		return raw, false, false
	}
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
	return b.String(), bg, reverse
}
