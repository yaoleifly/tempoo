package terminal

import (
	"fmt"
	"strings"
	"testing"
)

func showParts(b *scrollback) string {
	var out []string
	for _, p := range b.parts() {
		out = append(out, fmt.Sprintf("%vx%v:%s", p.grid.cols, p.grid.rows, p.s))
	}
	return strings.Join(out, " ")
}

func TestScrollbackRemembersItsGrids(t *testing.T) {
	b := &scrollback{marks: []sizeMark{{0, grid{80, 24}}}}
	if got := showParts(b); got != "" {
		t.Fatalf("empty: %q", got)
	}
	b.sized(grid{90, 48}) // nothing was written at 80x24
	b.append("ab😀")
	b.sized(grid{90, 50})
	b.sized(grid{90, 20}) // the step in between wrote nothing
	b.append("cd")
	b.sized(grid{90, 20})
	b.append("e")
	b.sized(grid{100, 20})
	if got, want := showParts(b), "90x48:ab😀 90x20:cde"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	b.sized(grid{90, 20}) // and back, with nothing written meanwhile
	b.append("f")
	if got, want := showParts(b), "90x48:ab😀 90x20:cdef"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestScrollbackGridsWhenItsHeadIsCut(t *testing.T) {
	b := &scrollback{marks: []sizeMark{{0, grid{80, 24}}}}
	b.append(strings.Repeat("a", 10))
	b.sized(grid{90, 30})
	b.append(strings.Repeat("b", 10))
	b.sized(grid{100, 40})
	b.append(strings.Repeat("c", scrollbackMax-15))
	p := b.parts()
	if len(p) != 3 || len(p[0].s) != 5 || len(p[1].s) != 10 || len(p[2].s) != scrollbackMax-15 {
		t.Fatalf("%d parts", len(p))
	}
	b.append(strings.Repeat("c", 8))
	p = b.parts()
	if len(p) != 2 || p[0].s != strings.Repeat("b", 7) || p[0].grid != (grid{90, 30}) || p[1].grid != (grid{100, 40}) {
		t.Fatalf("%d parts, first %+v", len(p), p[0])
	}
}

func TestScrollbackKeepsFewGrids(t *testing.T) {
	b := &scrollback{marks: []sizeMark{{0, grid{80, 24}}}}
	want := ""
	for i := range 3 * maxSizeMarks {
		b.sized(grid{float64(100 + i), 24})
		b.append("x")
		want += "x"
	}
	got := ""
	for _, p := range b.parts() {
		got += p.s
	}
	if len(b.marks) != maxSizeMarks || got != want {
		t.Fatalf("%d marks, %d of %d units", len(b.marks), len(got), len(want))
	}
}

// What a client is sent first: from ConPTY the history with the grid each
// stretch was written at, elsewhere in one piece as Node sends it.
func TestAttachReplaysAtTheGridsOfThen(t *testing.T) {
	for _, c := range []struct {
		pty  string
		grow bool
		want string
	}{
		{"", true, `{"type":"terminal_resize","cols":90,"rows":48} {"type":"terminal_output","data":"onetwo"}`},
		{"conpty", true, `{"type":"terminal_resize","cols":90,"rows":48,"pty":"conpty"} {"type":"terminal_output","data":"one","cols":90,"rows":24} {"type":"terminal_output","data":"two","cols":90,"rows":48} {"type":"terminal_resize","cols":90,"rows":48}`},
		{"conpty", false, `{"type":"terminal_resize","cols":90,"rows":24,"pty":"conpty"} {"type":"terminal_output","data":"onetwo"}`},
	} {
		m := NewManager(nil)
		m.pty = c.pty
		s := &session{m: m, id: "s1", cols: 90, rows: 24, clients: map[*wsClient]bool{}, sizes: map[*wsClient]grid{}}
		s.sb.marks = []sizeMark{{0, grid{90, 24}}}
		m.byID[s.id] = s
		s.sb.append("one")
		if c.grow {
			s.cols, s.rows = 90, 48
			s.sb.sized(grid{90, 48})
		}
		s.sb.append("two")
		q := queueClient()
		m.attach(s.id, q)
		var got []string
		for _, b := range q.queue {
			got = append(got, string(b))
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("pty %q, grown %v:\n got %s\nwant %s", c.pty, c.grow, g, c.want)
		}
	}
}
