package app

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// layScreens are n colored screens of 160×50 with a spinner's row changing.
func layScreens(n int) []string {
	words := strings.Fields("func the agent reads a file and writes 你好 its answer — into one screen of the terminal │ while it works")
	base := make([]string, 50)
	for r := range base {
		var b strings.Builder
		for k, w := 0, 0; w < 140; k++ {
			s := words[(r*7+k*3)%len(words)]
			fmt.Fprintf(&b, "\x1b[0m\x1b[38;2;%d;%d;%dm%s\x1b[0m ", 80+(r*13+k*31)%170, 90+(k*17)%150, 120, s)
			w += herdr.TextWidth(s) + 1
		}
		base[r] = b.String()
	}
	base[46] = "\x1b[38;2;90;90;90m" + strings.Repeat("─", 160) + "\x1b[0m"
	out := make([]string, n)
	for i := range out {
		base[44] = fmt.Sprintf("\x1b[38;2;200;120;60m%c Working...\x1b[0m (%ds)", []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[i%10], i)
		out[i] = strings.Join(base, "\r\n")
	}
	return out
}

// Laying out only the rows that changed gives the page that laying out the
// whole screen gives (postmortem 649).
func TestHdtLayRowsAsWhole(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	in := layScreens(40)
	st := &hdtScreenState{cache: map[string]*hdtRow{}}
	cache := map[string]*hdtRow{}
	var want []*hdtRow
	pieces := []string{"a", "你", "──────────", "\x1b[0m", "\x1b[48;2;20;20;20m", "\x1b[38;2;200;20;20m", "\x1b[7m", " ", "e\u0301", "\r", "\x1b[1m"}
	for i := range 600 {
		s := in[r.Intn(len(in))]
		if i%2 == 1 {
			l := strings.Split(s, "\n")[:3+r.Intn(30)]
			for range 4 {
				var b strings.Builder
				for range r.Intn(12) {
					b.WriteString(pieces[r.Intn(len(pieces))])
				}
				l[r.Intn(len(l))] = b.String()
			}
			if r.Intn(6) == 0 { // an escape over a line's end: read whole
				l[0] = "\x1b]0;x"
			}
			if r.Intn(3) == 0 {
				for k := range l {
					l[k] = "\x1b[48;2;20;20;20m" + l[k]
				}
			}
			s = strings.Join(l, "\n")
		}
		fs := herdr.ScreenState{Text: s, Rows: 50, Cursor: &herdr.TerminalCursor{Row: r.Intn(52), Col: r.Intn(100), Visible: r.Intn(5) > 0}}
		mode, columns, window := "original", 20+r.Intn(150), 100
		if r.Intn(4) == 0 {
			mode, window = "reflow", 30+r.Intn(60)
		}
		shown := s
		st.history = nil
		if r.Intn(4) == 0 {
			shown = "h1\nh2\x1b[1m\n" + s
			st.history = &shown
		}
		raw := n3bMarked(shown, st.history == nil, fs)
		if mode == "reflow" && window < columns {
			raw = herdr.Reflow(raw, columns, window)
		} else {
			raw = herdr.FittingRules(raw, columns)
		}
		want = hdtRows(cache, raw, "", 12, uint64(i+1), want)
		bg, fg, painted := herdr.ScreenBackground(herdr.AnsiLines(shown))

		st.frame++
		if got := strings.Join(st.layRows(shown, fs, mode, columns, window, "", 12), "\n"); got != raw {
			t.Fatalf("screen %d\n%q\nwant\n%q", i, got, raw)
		}
		if st.paintOK != painted || st.paintBg != bg || st.paintFg != fg {
			t.Fatalf("screen %d: another ground", i)
		}
		if len(st.rows) != len(want) {
			t.Fatalf("screen %d: %d rows, want %d", i, len(st.rows), len(want))
		}
		for k, a := range want {
			b := st.rows[k]
			if string(a.text) != string(b.text) || a.w != b.w || !reflect.DeepEqual(a.xs, b.xs) || len(a.runs) != len(b.runs) {
				t.Fatalf("screen %d: row %d differs", i, k)
			}
			for j := range a.runs {
				if a.runs[j].style != b.runs[j].style {
					t.Fatalf("screen %d: row %d, run %d differs", i, k, j)
				}
			}
		}
	}
}

func BenchmarkHdtLayRows(b *testing.B) {
	in := layScreens(100)
	st := &hdtScreenState{cache: map[string]*hdtRow{}}
	fs := herdr.ScreenState{Rows: 50, Cursor: &herdr.TerminalCursor{Row: 47, Col: 3, Visible: true}}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		st.frame++
		st.layRows(in[i%100], fs, "original", 160, 160, "", 12)
	}
}
