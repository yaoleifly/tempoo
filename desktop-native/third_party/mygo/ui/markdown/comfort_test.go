package markdown

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// lastInk is the column of the rightmost pixel of m that is not the color
// of its top right corner.
func lastInk(m *image.RGBA) int {
	b := m.Bounds()
	bg := m.RGBAAt(b.Max.X-1, b.Min.Y)
	for x := b.Max.X - 1; x >= b.Min.X; x-- {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if m.RGBAAt(x, y) != bg {
				return x
			}
		}
	}
	return -1
}

// Code that CodeLink made a link keeps the room CodePadding makes at its
// sides: the words after it stand where they do after plain code (alma
// patch).
func TestCodeLinkKeepsPadding(t *testing.T) {
	th := DefaultTheme(ui.LightTheme())
	th.CodePadding, th.CodeRadius = [2]float32{.5, .1}, 4
	draw := func(link, pad bool) int {
		th := *th
		if !pad {
			th.CodePadding = [2]float32{}
		}
		o := &Options{Theme: &th}
		if link {
			o.CodeLink = func(code string) (string, string) { return "file:///w/" + code, "" }
		}
		tt := ui.NewTester(func(c *ui.Context) { View(c, "see `a.go` here", o) }, 400, 60)
		tt.Frame()
		if _, ok := tt.Find("a.go"); link && !ok {
			t.Errorf("the linked code is not named by its text: %q", tt.Texts())
		}
		return lastInk(tt.Image())
	}
	plain, linked, bare := draw(false, true), draw(true, true), draw(false, false)
	if plain <= bare {
		t.Fatalf("padding made no room: %d, %d without", plain, bare)
	}
	if d := plain - linked; d < -1 || d > 1 {
		t.Errorf("the text after linked code ends at %d, after plain code at %d", linked, plain)
	}
}

// TableFlush starts a table's first column, and ends its last, at the
// sides of the text around the table (alma patch).
func TestTableFlush(t *testing.T) {
	src := "Text\n\n| One | Two |\n|---|---:|\n| a | b |\n"
	for _, flush := range []bool{false, true} {
		th := DefaultTheme(ui.LightTheme())
		th.TableFill, th.TableNoFrame, th.TableFlush = true, true, flush
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Width(400).Children(func() { View(c, src, &Options{Theme: th}) })
		}, 400, 300)
		tt.Frame()
		text, _ := tt.Find("Text")
		one, ok1 := tt.Find("One")
		two, ok2 := tt.Find("Two")
		if !ok1 || !ok2 {
			t.Fatalf("no cells in %q", tt.Texts())
		}
		// The table is one BlockSpacing under the text, cells' room and all.
		if gap, want := one.Y-(text.Y+text.H), th.BlockSpacing*th.FontSize; flush != (gap < want+1.5) {
			t.Errorf("flush %v: the header is %.1f under the text, %.1f between blocks", flush, gap, want)
		}
		start, end := one.X-text.X, 400-(two.X+two.W)
		if flush && (start > 1.5 || end > 1.5) || !flush && (start < 4 || end < 4) {
			t.Errorf("flush %v: %.1f before the first column, %.1f after the last", flush, start, end)
		}
	}
}

// A number of two digits outside the text stays on one line, however
// narrow ListIndent is (alma patch).
func TestOutsideNumberOneLine(t *testing.T) {
	th := DefaultTheme(ui.LightTheme())
	th.ListIndent = .5
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(400).Children(func() { View(c, "9. Nine\n10. Ten\n", &Options{Theme: th}) })
	}, 400, 300)
	tt.Frame()
	nine, _ := tt.Find("9.")
	ten, ok := tt.Find("10.")
	if !ok || ten.H > nine.H+.5 {
		t.Errorf("10. is %v, 9. %v (%q)", ten, nine, tt.Texts())
	}
}

// The check mark is dark in a light box and white in a dark one (alma
// patch).
func TestTickColor(t *testing.T) {
	if c := tickColor(ui.RGB(228, 228, 231)); c.R > 60 {
		t.Errorf("a light box has the tick %v", c)
	}
	if c := tickColor(ui.RGB(10, 100, 220)); c.R < 200 {
		t.Errorf("a blue box has the tick %v", c)
	}
}

// The markers of a list stand outside its text, and still come with a
// selection over several items; a word of one item, or one item alone, is
// copied as what is selected.
func TestCopyListKeepsMarkers(t *testing.T) {
	src := "Before.\n\n3. First step\n4. Second `go vet` step\n\nThen:\n\n- Alpha\n- Beta\n  - Gamma\n"
	o := &Options{Theme: DefaultTheme(ui.LightTheme())}
	var sel ui.TextSelection
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, src, o)
		if s, ok := c.TextSelection(); ok {
			sel = s
		}
	}, 500, 400)
	tt.Frame()
	drag := func(from, to string, inside bool) (string, string) {
		t.Helper()
		a, ok1 := tt.Find(from)
		b, ok2 := tt.Find(to)
		if !ok1 || !ok2 {
			t.Fatalf("no %q or %q in %q", from, to, tt.Texts())
		}
		x := a.X + 1
		if inside {
			x = a.X + 14 // the box is wider than its text
		}
		tt.Press(x, a.Y+a.H/2)
		tt.Move(b.X+b.W/2, b.Y+b.H/2)
		tt.Move(b.X+b.W-1, b.Y+b.H/2)
		tt.Release(b.X+b.W-1, b.Y+b.H/2)
		tt.Frame()
		tt.Command("copy")
		tt.Frame()
		return tt.Clipboard(), strings.Join(PartsText(sel.Parts), "\n")
	}
	got, quote := drag("First step", "Gamma", false)
	want := "3. First step\n4. Second go vet step\n\nThen:\n\n\u2022 Alpha\n\u2022 Beta\n\u2022 Gamma"
	if got != want {
		t.Errorf("copied %q, want %q", got, want)
	}
	if w := strings.ReplaceAll(want, "\n\n", "\n"); quote != w {
		t.Errorf("quoted %q, want %q", quote, w)
	}
	if got, quote := drag("Alpha", "Alpha", false); got != "Alpha" || quote != "Alpha" {
		t.Errorf("one item: copied %q, quoted %q", got, quote)
	}
	// From the middle of an item its own marker stays behind.
	if got, _ := drag("Alpha", "Beta", true); got == "\n\u2022 Beta" || strings.HasPrefix(got, "\u2022") || !strings.HasSuffix(got, "a\n\u2022 Beta") {
		t.Errorf("from inside an item: copied %q", got)
	}
}
