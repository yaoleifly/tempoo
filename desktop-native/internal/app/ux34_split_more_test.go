package app

import "testing"

// With a side chat open, the main thread's composer and the side chat's
// each have a More (…) menu. They shared one open state, so opening either
// opened both, and a click in the side chat's menu acted on the main
// thread's (Discord: Blues). The menu is now the composer's whose … was
// clicked.
func TestUx34SplitMoreMenuIsOnePane(t *testing.T) {
	a, tt, frames := ux34SplitSeed(t)
	frames(20)
	hits := tt.FindAll("Add files and more")
	if len(hits) < 2 {
		t.Fatalf("want a More button in each pane, got %d: %q", len(hits), tt.Texts())
	}
	mainB, sideB := hits[0], hits[0]
	for _, h := range hits {
		if h.X > sideB.X {
			sideB = h
		}
		if h.X < mainB.X {
			mainB = h
		}
	}
	// A menu item is found as its row and its text, a few px apart: a menu
	// is a place it shows at, the panes' far apart.
	menus := func() int {
		var at []float32
	next:
		for _, r := range tt.FindAll("Keep this thread working") {
			for _, x := range at {
				if r.X-x < 100 && x-r.X < 100 {
					continue next
				}
			}
			at = append(at, r.X)
		}
		return len(at)
	}
	tt.ClickAt(sideB.X+sideB.W/2, sideB.Y+sideB.H/2)
	frames(20)
	if h := &a.cmp.moreP; !h.open || h.owner != "side" {
		t.Fatalf("the side chat's …: open %v owner %q", h.open, h.owner)
	}
	if n := menus(); n != 1 {
		t.Fatalf("%d More menus shown, want the side chat's alone: %q", n, tt.Texts())
	}
	if m := tt.FindAll("Keep this thread working")[0]; m.X+m.W < sideB.X-300 {
		t.Fatalf("the menu %+v is not by the side chat's … %+v", m, sideB)
	}
	// The main thread's … takes the menu over: one menu, the main one's.
	tt.ClickAt(mainB.X+mainB.W/2, mainB.Y+mainB.H/2)
	frames(20)
	if h := &a.cmp.moreP; !h.open || h.owner != "t1" {
		t.Fatalf("the main thread's …: open %v owner %q", h.open, h.owner)
	}
	if n := menus(); n != 1 {
		t.Fatalf("%d More menus shown after the main …, want 1: %+v (main … %+v, side … %+v)", n, tt.FindAll("Keep this thread working"), mainB, sideB)
	}
	if m := tt.FindAll("Keep this thread working")[0]; m.X > sideB.X-50 {
		t.Fatalf("the menu %+v still hangs from the side chat", m)
	}
	// And its own … closes it.
	tt.ClickAt(mainB.X+mainB.W/2, mainB.Y+mainB.H/2)
	frames(30)
	if a.cmp.moreP.open || menus() != 0 {
		t.Fatalf("the main … did not close its menu: open %v, %d shown", a.cmp.moreP.open, menus())
	}
}
