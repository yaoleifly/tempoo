package ui

import "testing"

// TestFontSmoothing (alma patch) checks that FontSmoothing reaches the
// text inside an element, that an element inside may take it back, and
// that the text lays out the same either way.
func TestFontSmoothing(t *testing.T) {
	var in, back, out bool
	off := false
	tt := NewTester(func(c *Context) {
		box := Column(c).AlignItems(Start)
		if off {
			box.FontSmoothing(false)
		}
		box.Children(func() {
			Row(c).Children(func() { in = Text(c, "Thin glyphs").node().resolvedText().flat })
			back = Text(c, "As the system").FontSmoothing(true).node().resolvedText().flat
		})
		out = Text(c, "Outside").node().resolvedText().flat
	}, 300, 200)
	tt.Frame()
	was, _ := tt.Find("Thin glyphs")
	if in {
		t.Error("flat with nothing set")
	}
	off = true
	tt.Frame()
	now, _ := tt.Find("Thin glyphs")
	if was != now {
		t.Errorf("the text moved: %v, then %v", was, now)
	}
	if !in || back || out {
		t.Errorf("flat: %v inside, %v taken back, %v outside; want only the first", in, back, out)
	}
}
