package ui

import (
	"slices"
	"testing"
)

// The content ends a composition itself when something other than the input
// method changes the text or the selection. The text stays, once, where it
// was composed, and the host learns that nothing is composed any more, to
// have the input method give it up too.
func TestCompositionEnds(t *testing.T) {
	for _, c := range []struct {
		name   string
		act    func(tt *Tester, value *string, sel *[]int)
		want   string
		remain bool
	}{
		{"Command+Shift+Left", func(tt *Tester, _ *string, _ *[]int) { tt.Key(Cmd|Shift, KeyLeft) }, "안녕", false},
		{"Select All", func(tt *Tester, _ *string, _ *[]int) { tt.Command("selectAll") }, "안녕", false},
		{"Paste", func(tt *Tester, _ *string, _ *[]int) { tt.Command("paste") }, "안녕!", false},
		{"a click", func(tt *Tester, _ *string, _ *[]int) { _ = tt.Click("field") }, "안녕", false},
		{"the app moves the caret", func(tt *Tester, _ *string, sel *[]int) { *sel = []int{0, 0} }, "안녕", false},
		{"the app leaves the caret", func(tt *Tester, _ *string, sel *[]int) { *sel = []int{1, 1} }, "안", true},
		{"the app sets the text", func(tt *Tester, value *string, _ *[]int) { *value = "x" }, "x", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			value, sel := "", []int(nil)
			tt := NewTester(func(c *Context) {
				in := TextInput(c, &value).Label("field").Width(200)
				if sel != nil {
					in.SetTextSelection(sel[0], sel[1])
				}
			}, 400, 300)
			tt.SetClipboard("!")
			tt.Frame()
			if err := tt.Click("field"); err != nil {
				t.Fatal(err)
			}
			tt.Type("안")
			tt.Compose("녕", 1)
			tt.Frame()
			if !tt.h.ime.Composing {
				t.Fatal("the host was not told of the composition")
			}
			c.act(tt, &value, &sel)
			tt.Frame()
			tt.Frame()
			if value != c.want || tt.h.ime.Composing != c.remain {
				t.Fatalf("left %q composing %v, want %q composing %v", value, tt.h.ime.Composing, c.want, c.remain)
			}
		})
	}
}

// An element that takes text without a client gets what was composed in it
// as typed before a command, and as it loses the keyboard.
func TestCompositionEndsInHandler(t *testing.T) {
	var got []string
	value := ""
	tt := NewTester(func(c *Context) {
		Column(c).Children(func() {
			Box(c.Key("screen")).Label("screen").Size(200, 50).Focusable().TextCaret(Rect{W: 1, H: 20}).HandleInput(func(ev InputEvent) bool {
				switch ev.Kind {
				case InputText:
					got = append(got, "text "+ev.Text)
				case InputCompose:
					got = append(got, "compose "+ev.Text)
				case InputCommand:
					got = append(got, "command "+ev.Text)
				default:
					return false
				}
				return true
			})
			TextInput(c.Key("field"), &value).Label("field").Width(200)
		})
	}, 400, 300)
	tt.Frame()
	for _, c := range []struct {
		name string
		end  func()
		want []string
	}{
		{"a paste", func() { tt.Command("paste") }, []string{"compose 안", "text 안", "command paste"}},
		{"the input method, and then a paste", func() { tt.Type("안"); tt.Command("paste") }, []string{"compose 안", "text 안", "command paste"}},
		{"a click elsewhere", func() { _ = tt.Click("field") }, []string{"compose 안", "text 안"}},
	} {
		if err := tt.Click("screen"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		got = nil
		tt.Compose("안", 1)
		if !tt.h.ime.Composing {
			t.Fatalf("%s: the host was not told of the composition", c.name)
		}
		c.end()
		if !slices.Equal(got, c.want) || tt.h.ime.Composing || value != "" {
			t.Fatalf("%s: got %q, composing %v, field %q, want %q", c.name, got, tt.h.ime.Composing, value, c.want)
		}
	}
}

// An input method that takes back a composition it has not begun leaves the
// selection.
func TestEmptyCompositionKeepsSelection(t *testing.T) {
	value := "안녕"
	tt := NewTester(func(c *Context) { TextInput(c, &value).Label("field").Width(200) }, 400, 300)
	tt.Frame()
	if err := tt.Click("field"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Compose("", 0)
	tt.Frame()
	if value != "안녕" {
		t.Fatalf("left %q", value)
	}
}
