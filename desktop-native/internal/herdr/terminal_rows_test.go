package herdr

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// ansiSoup is n pieces of what a terminal's screen may hold.
func ansiSoup(r *rand.Rand, n int) string {
	pieces := []string{"a", "word ", "你好", "，", "e\u0301", "\u0301", "👩‍👩‍👧", "──────", "━━", "│", " ", "    ", "\r", "\n", "\n", "\n", "\r\n",
		"\x1b[0m", "\x1b[m", "\x1b[1m", "\x1b[38;2;10;20;30m", "\x1b[48;5;200m", "\x1b[4:3m", "\x1b[38:2::1:2:3m", "\x1b[38:5:9m", "\x1b[7m",
		"\x1b[;m", "\x1b[1;x;3m", "\x1b[2K", "\x1b]0;t\x07", "\x1b]0;t\x1b\\", "\x1bP1\x1b\\", "\x1b(B", "\x1b你", CursorBlank, CursorMark + CursorBlank}
	rare := []string{"\x1b[", "\x1b", "\x1b]8;;", "\x1b_x", "\xef", "\xff"}
	var b strings.Builder
	for range n {
		if r.Intn(80) == 0 {
			b.WriteString(rare[r.Intn(len(rare))])
			continue
		}
		b.WriteString(pieces[r.Intn(len(pieces))])
	}
	// WithCursor never marks past the end of a line.
	s := b.String()
	for strings.Contains(s, CursorMark+"\n") {
		s = strings.ReplaceAll(s, CursorMark+"\n", "\n")
	}
	return s
}

// A screen read line by line, most of it kept from the one before, is the
// screen read whole (postmortem 649).
func TestAnsiScreenReadsAsWhole(t *testing.T) {
	r := rand.New(rand.NewSource(51))
	var scr AnsiScreen
	byLine, whole := 0, 0
	last := ""
	for i := range 30000 {
		s := ansiSoup(r, 1+r.Intn(60))
		if last != "" && i%3 > 0 { // the same with one line changed
			l := strings.Split(last, "\n")
			l[r.Intn(len(l))] = ansiSoup(r, r.Intn(8))
			s = strings.Join(l, "\n")
		}
		last = s
		lines := strings.Split(s, "\n")
		rows, ok := scr.Rows(lines)
		if !ok {
			whole++
			continue
		}
		byLine++
		want := AnsiLines(s)
		if len(want) != len(rows) {
			t.Fatalf("%q: %d lines, want %d", s, len(rows), len(want))
		}
		for k := range want {
			if len(want[k]) != len(rows[k].Spans) || len(want[k]) > 0 && !reflect.DeepEqual(want[k], rows[k].Spans) {
				t.Fatalf("line %d of %q\n%+v\nwant\n%+v", k, s, rows[k].Spans, want[k])
			}
			if w := TextWidth(StripAnsi(lines[k])); w != rows[k].Width {
				t.Fatalf("line %d of %q is %d wide, want %d", k, s, rows[k].Width, w)
			}
		}
	}
	if byLine < 10000 || whole < 100 {
		t.Fatalf("%d by line, %d whole: both ways should have come up", byLine, whole)
	}
}

// Only the rows that changed are read, and rows long gone are let go.
func TestAnsiScreenKeepsRows(t *testing.T) {
	lines := make([]string, 50)
	for k := range lines {
		lines[k] = "\x1b[1mrow\x1b[0m " + strings.Repeat("x", k)
	}
	var scr AnsiScreen
	rows, _ := scr.Rows(lines)
	before := append([]*AnsiRow(nil), rows...)
	for step := range 500 {
		lines[44] = strings.Repeat("⠋", step%90) + " Working"
		rows, ok := scr.Rows(lines)
		if !ok {
			t.Fatal("not read by line")
		}
		for k := range rows {
			if k != 44 && rows[k] != before[k] {
				t.Fatalf("step %d read row %d again", step, k)
			}
		}
	}
	if n := len(scr.rows); n > 2*len(lines)+33 {
		t.Fatalf("%d rows kept for a screen of %d", n, len(lines))
	}
}

func TestScreenPatched(t *testing.T) {
	num := func(a, n float64) []any { return []any{a, n} }
	for _, c := range []struct {
		before string
		patch  []any
		want   string
		ok     bool
	}{
		{"a\nb\nc", []any{num(0, 1), "B", num(2, 1)}, "a\nB\nc", true},
		{"a\nb\nc", []any{num(1, 2), "d"}, "b\nc\nd", true}, // scrolled
		{"a\nb\nc", []any{num(0, 1)}, "a", true},
		{"", []any{"a", "b"}, "a\nb", true},
		{"a\nb", []any{num(1, 2)}, "", false},
		{"a\nb", []any{num(-1, 1)}, "", false},
		{"a\nb", []any{[]any{1.0}}, "", false},
		{"a\nb", []any{true}, "", false},
	} {
		if got, ok := ScreenPatched(c.before, c.patch); got != c.want || ok != c.ok {
			t.Errorf("%q with %v: %q %v, want %q %v", c.before, c.patch, got, ok, c.want, c.ok)
		}
	}
}
