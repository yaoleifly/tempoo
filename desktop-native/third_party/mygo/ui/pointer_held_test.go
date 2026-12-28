package ui

import "testing"

// TestPointerHeld presses a row the next frames do not build: the row
// reports nothing any more, and PointerHeld tells of the release.
func TestPointerHeld(t *testing.T) {
	gone, held, frames := false, false, 0
	tt := NewTester(func(c *Context) {
		frames++
		Column(c).Size(200, 100).Children(func() {
			if !gone {
				Box(c.Key("row")).Size(200, 40).Dragged()
			}
		})
		held = c.PointerHeld()
	}, 200, 100)
	want := func(when string, w bool) {
		t.Helper()
		if held != w {
			t.Fatalf("%s: held %v, want %v", when, held, w)
		}
	}
	tt.Frame()
	want("at rest", false)
	tt.Press(20, 20)
	tt.Move(60, 30)
	want("pressed", true)
	gone = true
	tt.Invalidate()
	tt.Frame()
	tt.Move(90, 60)
	want("row gone", true)
	n := frames
	tt.Release(90, 60)
	if frames == n {
		t.Fatal("the release got no frame")
	}
	want("released", false)

	// A press on nothing counts as well, and so does its release.
	tt.Press(20, 90)
	tt.Invalidate()
	tt.Frame()
	want("pressed on nothing", true)
	tt.Release(20, 90)
	tt.Invalidate()
	tt.Frame()
	want("released on nothing", false)
}
