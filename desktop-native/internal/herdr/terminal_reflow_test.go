package herdr

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// reflowPage is a screen of a program that wraps its text itself: lists,
// paragraphs, tables, bars, colors that run on.
func reflowPage(r *rand.Rand) string {
	columns := 20 + r.Intn(60)
	words := []string{"the", "a", "quick", "fox", "你好", "世界，", "jumps", "over", "\x1b[1mbold\x1b[0m", "\x1b[48;5;237mpaint ed", "\x1b[0m", "\x1b[7mrev", "e\u0301", "██████████████", "long-word-that-goes-on"}
	marks := []string{"", "  ", "- ", "⏺ ", "1. ", "  ⎿  ", "    "}
	var rows []string
	for len(rows) < 3+r.Intn(30) {
		switch r.Intn(8) {
		case 0:
			rows = append(rows, "")
		case 1:
			rows = append(rows, "│ "+strings.Repeat("x ", r.Intn(columns/2))+"│")
		case 2:
			rows = append(rows, "╭"+strings.Repeat("─", columns-2)+"╮")
		default:
			mark := marks[r.Intn(len(marks))]
			row, at := mark, TextWidth(mark)
			hang := strings.Repeat(" ", at)
			for range r.Intn(40) {
				w := words[r.Intn(len(words))]
				n := TextWidth(StripAnsi(w))
				if at+1+n > columns {
					rows = append(rows, row)
					row, at = hang, len(hang)
				}
				if row != hang && row != mark && r.Intn(5) > 0 {
					row, at = row+" ", at+1
				}
				row, at = row+w, at+n
			}
			rows = append(rows, row)
		}
	}
	return strings.Join(rows, "\n")
}

// Paragraphs kept from the screens before are what laying the whole screen
// out makes (postmortem 649).
func TestReflowerReadsAsWhole(t *testing.T) {
	r := rand.New(rand.NewSource(51))
	var f Reflower
	last, columns, width := "", 0, 0
	for i := range 20000 {
		s := reflowPage(r)
		if i%4 > 0 { // the same with one line changed, gone or new
			l := strings.Split(last, "\n")
			k := r.Intn(len(l))
			from := strings.Split(s, "\n")
			switch r.Intn(4) {
			case 0:
				l = append(l[:k:k], l[k+1:]...)
			case 1:
				l = append(l, from[r.Intn(len(from))])
			default:
				l[k] = from[r.Intn(len(from))]
			}
			s = strings.Join(l, "\n")
		} else {
			columns, width = 15+r.Intn(80), 6+r.Intn(60)
		}
		last = s
		got := strings.Join(f.Lines(strings.Split(s, "\n"), columns, width), "\n")
		if want := Reflow(s, columns, width); got != want {
			t.Fatalf("screen %d, %d columns at %d\n%q\ngives\n%q\nwant\n%q", i, columns, width, s, got, want)
		}
	}
}

// reflowBench is a screen of 50 rows of 160 columns.
func reflowBench() []string {
	var l []string
	for k := range 50 {
		switch k % 5 {
		case 0:
			l = append(l, "")
		case 1:
			l = append(l, "\x1b[1m⏺\x1b[0m "+strings.Repeat("word ", 30))
		default:
			l = append(l, "  "+strings.Repeat("again ", 25))
		}
	}
	return l
}

// Only the paragraph that changed is laid out, and rows long gone are let
// go.
func TestReflowerKeepsParagraphs(t *testing.T) {
	var f Reflower
	lines := reflowBench()
	f.Lines(lines, 160, 100)
	laid := func() map[*reflowRow]*string {
		m := map[*reflowRow]*string{}
		for _, r := range f.in {
			if len(r.laid) > 0 {
				m[r] = &r.laid[0]
			}
		}
		return m
	}
	before := laid()
	for step := range 500 {
		lines[45] = "Working " + strconv.Itoa(step)
		f.Lines(lines, 160, 100)
		same := 0
		for r, s := range laid() {
			if before[r] == s {
				same++
			}
			if r.read != nil {
				t.Fatal("a row's cells were kept")
			}
		}
		if same < len(before)-1 {
			t.Fatalf("step %d: %d of %d paragraphs kept", step, same, len(before))
		}
	}
	if n := len(f.rows); n > 2*len(lines)+33 {
		t.Fatalf("%d rows kept for a screen of %d", n, len(lines))
	}
}

func BenchmarkReflowerOneRow(b *testing.B) {
	var f Reflower
	lines := reflowBench()
	b.ReportAllocs()
	for i := range b.N {
		lines[45] = "Working " + strconv.Itoa(i%600)
		f.Lines(lines, 160, 100)
	}
}
