package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A file's code is drawn a few lines to a text, and says what it said.
func TestCodeBlocksKeepEveryLine(t *testing.T) {
	code := strings.Repeat("func f() {\n\treturn // x\n\n}\n", 60)
	tt := ui.NewTester(func(c *ui.Context) {
		box := ui.Column(c)
		blocks := hdcCodeBlocks(box, code, "go", false)
		var b strings.Builder
		n := 0
		for i, k := range blocks {
			if i > 0 {
				b.WriteByte('\n')
			}
			for _, s := range k.spans {
				b.WriteString(s.Text)
			}
			n += k.lines
		}
		lines := strings.Split(code, "\n")
		for i := range lines {
			lines[i] = artExpandTabs(lines[i]) // as the colouring does
		}
		want := strings.Join(lines, "\n")
		if got := b.String(); strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
			t.Errorf("the blocks hold other text: %d bytes, want %d", len(got), len(want))
		}
		if len(blocks) != (n+hdcBlockLines-1)/hdcBlockLines {
			t.Errorf("%d lines in %d blocks", n, len(blocks))
		}
	}, 400, 400)
	tt.Frame()
}

// Neighbours with the same mark share a text; the numbers stay each line's own.
func TestDiffRunsKeepEveryLine(t *testing.T) {
	old := "a\nb\nc\n" + strings.Repeat("same\n", 150)
	now := "a\nB\n\nc\n" + strings.Repeat("same\n", 150)
	runs := hdcDiffRunsOf(msgLineDiff(old, now))
	var text, nums []string
	for _, r := range runs {
		if r.lines > hdcBlockLines {
			t.Errorf("%d lines in one run", r.lines)
		}
		a, b := strings.Split(r.text, "\n"), strings.Split(r.nums, "\n")
		if len(a) != r.lines || len(b) != r.lines {
			t.Fatalf("a run of %d lines holds %d texts and %d numbers", r.lines, len(a), len(b))
		}
		text, nums = append(text, a...), append(nums, b...)
	}
	lines := msgLineDiff(old, now)
	if len(text) != len(lines) {
		t.Fatalf("%d lines, want %d", len(text), len(lines))
	}
	for i, l := range lines {
		if text[i] != l.text {
			t.Errorf("line %d is %q, want %q", i, text[i], l.text)
		}
	}
	if got, want := strings.Join(nums[:6], "|"), "1  |2 -|2 +|3 +|4  |5  "; got != want {
		t.Errorf("numbers %q, want %q", got, want)
	}
}

// Comparing the two texts takes a table of their lines: once, not per frame.
func TestDiffComparedOnce(t *testing.T) {
	old, now := "a\nb\n", "a\nc\n"
	var first, again []hdcDiffRun
	tt := ui.NewTester(func(c *ui.Context) {
		first, again = again, hdcDiffRuns(ui.Column(c), old, now)
	}, 100, 100)
	tt.Frame()
	tt.Frame()
	if len(first) == 0 || &first[0] != &again[0] {
		t.Error("compared again though nothing changed")
	}
	now = "a\nd\n"
	tt.Frame()
	if &first[0] == &again[0] || again[len(again)-1].text != "d" && again[len(again)-2].text != "d" {
		t.Errorf("the change is not shown: %+v", again)
	}
}

// The counts kept for a change are the ones comparing its texts gives.
func TestLineCountsKept(t *testing.T) {
	for _, c := range []struct {
		old, now       string
		add, del, line int
	}{
		{"a\nb\nc", "a\nB\nB2\nc", 2, 1, 2},
		{"a\nb\nc", "a\nc", 0, 1, 0},
		{"same", "same", 0, 0, 0},
	} {
		want := hdcCounts{c.add, c.del, c.line}
		for range 2 {
			if got := hdcLineCounts(c.old, c.now); got != want {
				t.Errorf("%q → %q: %+v, want %+v", c.old, c.now, got, want)
			}
		}
	}
	h := hdcChanges{}
	h.diff("f", "a\nb", "a\nB")
	h.diff("f", "x", "y\nz")
	if f := h.files[0]; f.add != 3 || f.del != 2 || f.line != 2 {
		t.Errorf("two changes to one file: +%d −%d from line %d", f.add, f.del, f.line)
	}
}
