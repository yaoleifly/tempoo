package ui

import "testing"

// SelectionWithin tells a selection in an element from one in an overlay
// that element's own children opened, wherever the two are on screen.
func TestSelectionWithin(t *testing.T) {
	var list, box uint64
	var inList, inBox bool
	tt := NewTester(func(c *Context) {
		l := Column(c.Key("list"))
		l.Width(400).Height(300).Children(func() {
			Column(c).Selectable().Children(func() { Text(c, "in the list") })
			Overlay(c, func() {
				b := Column(c.Key("box")).Selectable().Absolute().Top(100).Left(0)
				b.Children(func() { Text(c, "in the dialog") })
				box = b.ID()
			})
		})
		list = l.ID()
		inList, inBox = c.SelectionWithin(list), c.SelectionWithin(box)
	}, 400, 300)
	tt.Frame()
	tt.Frame()
	if inList || inBox {
		t.Fatal("within something with nothing selected")
	}
	drag := func(s string) {
		t.Helper()
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
		tt.Press(r.X+1, r.Y+r.H/2)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Release(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Frame()
	}
	drag("in the list")
	if !inList || inBox {
		t.Fatalf("text of the list: in the list %v, in the dialog %v", inList, inBox)
	}
	drag("in the dialog")
	if inList || !inBox {
		t.Fatalf("text of the dialog: in the list %v, in the dialog %v", inList, inBox)
	}
}
