package app

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func vtRowText(l *vtLine) string {
	var b strings.Builder
	for _, c := range l.Cells {
		if c.R == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.R)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func vtRows(ls []*vtLine) string {
	var out []string
	for _, l := range ls {
		out = append(out, vtRowText(l))
	}
	return strings.Join(out, "|")
}

// ConPTY adds rows at the bottom of its screen and writes by row number, so
// the emulator must not take rows back out of the scrollback for it.
func TestVTConPTYKeepsItsFirstRow(t *testing.T) {
	const six = "L1\r\nL2\r\nL3\r\nL4\r\nL5\r\nL6"
	for _, c := range []struct {
		name       string
		conpty     bool
		cols, rows int
		write      string
		sb, screen string
		cy         int
	}{
		{"taller", true, 20, 8, "", "L1|L2", "L3|L4|L5|L6||||", 3},
		{"taller, elsewhere", false, 20, 8, "", "", "L1|L2|L3|L4|L5|L6||", 5},
		{"taller and wider", true, 30, 6, "", "L1|L2", "L3|L4|L5|L6||", 3},
		{"shorter", true, 20, 2, "", "L1|L2|L3|L4", "L5|L6", 1},
		{"then writes by row", true, 20, 8, "\x1b[5;1Hnext\x1b[7;1Hlast", "L1|L2", "L3|L4|L5|L6|next||last|", 6},
	} {
		v := newVT(20, 4)
		v.conpty = c.conpty
		v.Write([]byte(six))
		v.Resize(c.cols, c.rows)
		v.Write([]byte(c.write))
		if sb, scr := vtRows(v.sb), vtRows(v.main.lines); sb != c.sb || scr != c.screen || v.main.cy != c.cy {
			t.Errorf("%s: scrollback %q, screen %q, cursor row %d; want %q, %q, %d", c.name, sb, scr, v.main.cy, c.sb, c.screen, c.cy)
		}
	}
}

// A real Git Bash in Windows' ConPTY running git status, with the window
// made taller or shorter in between: everything it printed is there once,
// in order, both live and when the terminal is opened again later.
func TestArtTermConPTYKeepsAllOutput(t *testing.T) {
	f, err := os.Open("testdata/conpty_git_bash.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	recs := map[string][]api.ArtTermMsg{}
	last := map[string][2]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Fields(sc.Text())
		m := api.ArtTermMsg{Type: "terminal_output"}
		if p[1] == "size" {
			m.Type = "terminal_resize"
			fmt.Sscanf(p[2], "%dx%d", &m.Cols, &m.Rows)
			last[p[0]] = [2]int{m.Cols, m.Rows}
		} else {
			b, _ := base64.StdEncoding.DecodeString(p[2])
			m.Data = string(b)
		}
		recs[p[0]] = append(recs[p[0]], m)
	}
	check := func(name string, ss *artTermSession, wantRuns int) {
		t.Helper()
		all := vtRows(ss.vt.sb) + "|" + vtRows(ss.vt.main.lines)
		runs := strings.Count(all, "$ git status")
		if runs != wantRuns {
			t.Errorf("%s: %d runs of git status, want %d\n%s", name, runs, wantRuns, strings.ReplaceAll(all, "|", "\n"))
		}
		for _, part := range strings.Split(all, "$ git status")[1:] {
			at := 0
			for _, w := range []string{"On branch master", "No commits yet", "Untracked files:", "file0.txt", "file1.txt", "file2.txt", "file3.txt", "file4.txt", "file5.txt", "nothing added to commit"} {
				i := strings.Index(part[at:], w)
				if i < 0 {
					t.Errorf("%s: a run of git status lost %q\n%s", name, w, strings.ReplaceAll(all, "|", "\n"))
					return
				}
				at += i
			}
		}
	}
	for name, runs := range map[string]int{"taller": 4} {
		end := last[name]
		live := &artTermSession{vt: newVT(recs[name][0].Cols, recs[name][0].Rows)}
		live.take(api.ArtTermMsg{Type: "terminal_resize", Cols: recs[name][0].Cols, Rows: recs[name][0].Rows, Pty: "conpty"})
		for _, m := range recs[name] {
			if m.Type == "terminal_output" {
				live.write([]byte(m.Data))
			} else {
				live.take(m)
			}
		}
		check(name+", live", live, runs)

		again := &artTermSession{vt: newVT(end[0], end[1]), fitCols: end[0], fitRows: end[1]}
		again.take(api.ArtTermMsg{Type: "terminal_resize", Cols: end[0], Rows: end[1], Pty: "conpty"})
		var at api.ArtTermMsg
		for _, m := range recs[name] {
			if m.Type == "terminal_resize" {
				at = m
				continue
			}
			m.Cols, m.Rows = at.Cols, at.Rows
			again.take(m)
		}
		again.take(api.ArtTermMsg{Type: "terminal_resize", Cols: end[0], Rows: end[1]})
		check(name+", opened again", again, runs)
		if a, b := vtRows(live.vt.sb)+"/"+vtRows(live.vt.main.lines), vtRows(again.vt.sb)+"/"+vtRows(again.vt.main.lines); a != b {
			t.Errorf("%s: opened again it differs\nlive  %s\nagain %s", name, a, b)
		}
	}
}
