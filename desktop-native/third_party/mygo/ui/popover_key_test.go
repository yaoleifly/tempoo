package ui

import (
	"testing"
	"time"
)

// Two popovers with no key of their own: as the first goes, the second keeps
// what it had, such as how far its fade is. The overlay layer is the whole
// window's, so the second stands in the first's place from then on.
func TestPopoverKeepsItsStateAsAnotherCloses(t *testing.T) {
	first, second := true, true
	var fade, wide float32
	tt := NewTester(func(c *Context) {
		Row(c).Children(func() {
			a := ButtonBase(c).Label("a").Size(20, 20)
			b := ButtonBase(c).Label("b").Size(20, 20)
			PopoverBase(c, a, &first, func(panel Element) {
				panel.Jump("fade", 0)
				Text(c, "first")
			})
			PopoverBase(c, b, &second, func(panel Element) {
				fade = panel.Animate("fade", 1, time.Second)
				Text(c, "second")
			})
			PopoverBase(c, b, &second, func(panel Element) { // another of b's
				wide = panel.Animate("fade", 7, time.Second)
			})
		})
	}, 300, 200)
	for range 10 {
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	if fade != 1 || wide != 7 {
		t.Fatalf("settled at %v and %v", fade, wide)
	}
	first = false
	for range 4 {
		tt.Invalidate()
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if fade != 1 || wide != 7 {
			t.Fatalf("as the first closed the second went to %v, its sibling to %v", fade, wide)
		}
	}
	if _, ok := tt.Find("first"); ok {
		t.Fatal("the first did not close")
	}
}
