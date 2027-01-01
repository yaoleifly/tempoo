package markdown

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

type codeClickRec struct {
	code, dest string
	mods       ui.Modifiers
}

func samePixels(a, b image.Image) bool {
	if a.Bounds() != b.Bounds() {
		return false
	}
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			if a.At(x, y) != b.At(x, y) {
				return false
			}
		}
	}
	return true
}

// Options.CodeClick has the clicks of inline code, plain and linked, and
// what it leaves goes to the link; switched while the text shows, and
// without a change to how the code looks.
func TestCodeClick(t *testing.T) {
	on := false
	var got []codeClickRec
	var opened []codeClickRec
	o := &Options{
		CodeLink: func(code string) (string, string) {
			if strings.HasPrefix(code, "/") {
				return "file:" + code, ""
			}
			return "", ""
		},
		OnLinkClick: func(url string, mods ui.Modifiers) bool {
			opened = append(opened, codeClickRec{dest: url, mods: mods})
			return true
		},
	}
	o.CodeClick = func() func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool) {
		if !on {
			return nil
		}
		return func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool) {
			got = append(got, codeClickRec{code, dest, mods})
			return mods &^ ui.Cmd, mods&ui.Cmd == 0
		}
	}
	src := "Run `npm test` on `/w/a.go`, see [`docs`](https://example.com/x) and [the words](https://example.com/y)."
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.Hex("#ffffff")).Selectable().Children(func() { View(c, src, o) })
	}, 700, 120)
	tt.Frame()
	tt.Move(690, 110)
	tt.Frame()
	click := func(s string, mods ui.Modifiers) {
		t.Helper()
		tt.Advance(2e9)
		if !tt.HasText(s) {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
		tt.ClickWith(mods, s)
		tt.Frame()
		tt.Move(690, 110)
		tt.Frame()
	}
	off := tt.Image()
	click("/w/a.go", 0)
	if len(got) != 0 || len(opened) != 1 || opened[0].dest != "file:/w/a.go" {
		t.Fatalf("off: %v, opened %v", got, opened)
	}
	opened = nil
	on = true
	tt.Frame()
	tt.Frame()
	if !samePixels(off, tt.Image()) {
		t.Error("the code looks different when it takes clicks")
	}
	click("npm test", 0)
	click("/w/a.go", 0)
	click("docs", 0)
	if len(got) != 3 || got[0].code != "npm test" || got[0].dest != "" ||
		got[1].code != "/w/a.go" || got[1].dest != "file:/w/a.go" ||
		got[2].code != "docs" || got[2].dest != "https://example.com/x" || len(opened) != 0 {
		t.Fatalf("on: %+v, opened %+v", got, opened)
	}
	// What it leaves opens, with the modifiers it gives back.
	got = nil
	click("/w/a.go", ui.Cmd)
	if len(got) != 1 || len(opened) != 1 || opened[0].dest != "file:/w/a.go" || opened[0].mods != 0 {
		t.Fatalf("left to the link: %+v, opened %+v", got, opened)
	}
	// A link of words is not asked about.
	got, opened = nil, nil
	click("the words", 0)
	if len(got) != 0 || len(opened) != 1 || opened[0].dest != "https://example.com/y" {
		t.Fatalf("a link of words: %+v, opened %+v", got, opened)
	}
	// And off again, with the options kept.
	on, opened = false, nil
	tt.Frame()
	click("/w/a.go", 0)
	if len(got) != 0 || len(opened) != 1 {
		t.Fatalf("off again: %+v, opened %+v", got, opened)
	}
}

// Selecting over inline code that takes clicks works as without it, from
// the code itself too, and is no click.
func TestCodeClickSelects(t *testing.T) {
	clicks := 0
	o := &Options{
		OnLinkClick: func(string, ui.Modifiers) bool { clicks++; return true },
		CodeLink:    func(code string) (string, string) { return "file:" + code, "" },
		CodeClick: func() func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool) {
			return func(_ *ui.Context, _, _ string, mods ui.Modifiers) (ui.Modifiers, bool) { clicks++; return mods, true }
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.CopyOnSelect(true)
		ui.Column(c).Selectable().Children(func() { View(c, "See `a_file.go` for more.", o) })
	}, 500, 80)
	tt.Frame()
	r, ok := tt.Find("a_file.go")
	if !ok {
		t.Fatalf("no code in %q", tt.Texts())
	}
	tt.Press(r.X+r.W/2, r.Y+r.H/2)
	tt.Move(490, r.Y+r.H/2)
	tt.Release(490, r.Y+r.H/2)
	tt.Frame()
	tt.Frame()
	if got := tt.Clipboard(); clicks != 0 || !strings.HasSuffix(got, "for more.") || !strings.Contains(got, ".go") {
		t.Fatalf("a drag from the code copied %q, %d clicks", got, clicks)
	}
}
