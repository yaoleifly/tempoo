package ui

import (
	"testing"
	"time"
)

// dragText drags from the left of a to the middle of b.
func dragText(t *testing.T, tt *Tester, a, b string) {
	t.Helper()
	ra, ok := tt.Find(a)
	rb, ok2 := tt.Find(b)
	if !ok || !ok2 {
		t.Fatalf("no %q or %q in %q", a, b, tt.Texts())
	}
	tt.Press(ra.X+1, ra.Y+ra.H/2)
	tt.Move(rb.X+rb.W/2, rb.Y+rb.H/2)
	tt.Release(rb.X+rb.W/2, rb.Y+rb.H/2)
	tt.Frame()
	tt.Frame()
}

func TestCopyOnSelect(t *testing.T) {
	on := false
	text := "field"
	tt := NewTester(func(c *Context) {
		c.CopyOnSelect(on)
		Column(c).Width(400).Children(func() {
			Column(c).Selectable().Children(func() {
				Text(c, "one paragraph")
				Text(c, "two paragraph")
			})
			TextInput(c, &text).Label("the input")
		})
	}, 400, 200)
	tt.Frame()
	tt.SetClipboard("before")
	dragText(t, tt, "one paragraph", "two paragraph")
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("copied with the setting off: %q", got)
	}
	on = true
	tt.Frame()
	dragText(t, tt, "one paragraph", "two paragraph")
	got := tt.Clipboard()
	if got == "before" || got == "" {
		t.Fatalf("a drag did not copy: %q", got)
	}
	// What ⌘C copies of the same selection.
	tt.SetClipboard("")
	tt.Key(Cmd, KeyC)
	tt.Frame()
	if k := tt.Clipboard(); k != got {
		t.Fatalf("a drag copied %q, the key %q", got, k)
	}
	// A click selects nothing, and copies nothing.
	tt.SetClipboard("before")
	tt.Advance(time.Second) // no double click with the drag
	r, _ := tt.Find("one paragraph")
	tt.ClickAt(r.X+4, r.Y+r.H/2)
	tt.Frame()
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("a click copied %q", got)
	}
	// A double click copies its word.
	tt.Press(r.X+4, r.Y+r.H/2)
	tt.Release(r.X+4, r.Y+r.H/2)
	tt.Frame()
	if got := tt.Clipboard(); got != "one" {
		t.Fatalf("a double click copied %q, want its word", got)
	}
	// A selection in a text input is not copied.
	tt.SetClipboard("before")
	dragText(t, tt, "the input", "the input")
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("a text input's selection was copied: %q", got)
	}
}

func TestSelectThrough(t *testing.T) {
	clicks, dropped := 0, 0
	drop, disabled := false, false
	tt := NewTester(func(c *Context) {
		c.CopyOnSelect(true)
		Column(c).Selectable().Width(400).Children(func() {
			RichText(c, Span{Text: "see "}).Children(func() {
				e := RichText(c, Span{Text: "some code"}).SelectThrough().Disabled(disabled)
				if e.Clicked() {
					clicks++
					if drop {
						e.DropClick()
					}
				}
				if e.Clicked() {
					dropped++
				}
				RichText(c, Span{Text: " and more"})
			})
		})
	}, 400, 200)
	tt.Frame()
	code, ok := tt.Find("some code")
	if !ok {
		t.Fatalf("no code in %q", tt.Texts())
	}
	x, y := code.X+3, code.Y+code.H/2
	tt.SetClipboard("before")
	tt.ClickAt(x, y)
	tt.Frame()
	if clicks != 1 || dropped != 1 || tt.Clipboard() != "before" {
		t.Fatalf("a click: %d clicks, %d after, clipboard %q", clicks, dropped, tt.Clipboard())
	}
	// Dragged from the code, its text is selected, and it is no click.
	tt.Advance(2e9)
	tt.Press(x, y)
	tt.Move(code.X+code.W-1, y)
	tt.Release(code.X+code.W-1, y)
	tt.Frame()
	if clicks != 1 || tt.Clipboard() != "some code" {
		t.Fatalf("a drag from the code: %d clicks, clipboard %q", clicks, tt.Clipboard())
	}
	// Let go elsewhere with nothing selected, it is no click either; and a
	// dropped click is no longer there to be asked for.
	tt.Advance(2e9)
	drop = true
	tt.ClickAt(x, y)
	tt.Frame()
	if clicks != 2 || dropped != 1 {
		t.Fatalf("a dropped click: %d clicks, %d after", clicks, dropped)
	}
	// A double click selects the word, after the first click's.
	tt.Advance(2e9)
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	tt.Frame()
	if clicks != 3 || tt.Clipboard() != "some" {
		t.Fatalf("a double click: %d clicks, clipboard %q", clicks, tt.Clipboard())
	}
	disabled = true
	tt.Frame()
	tt.Advance(2e9)
	tt.ClickAt(x, y)
	tt.Frame()
	if clicks != 3 {
		t.Fatal("a disabled element was clicked")
	}
}
