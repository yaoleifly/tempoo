package app

import (
	"net/http"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// TestHdtLookAsksOnce: a terminal that stands still has the window built
// once more, not every five seconds, and stays open; one whose page is left
// closes; and one in a window no one can see closes.
func TestHdtLookAsksOnce(t *testing.T) {
	a := New()
	defer a.Close()
	pane := &hdtPane{ID: "p1", HostID: "h", Backend: &herdr.Backend{HostID: "h", Base: "http://127.0.0.1:1", HTTP: http.DefaultClient}}
	shown := true
	tt := ui.NewTester(func(c *ui.Context) {
		a.looksBuilt(c)
		if shown {
			a.hdtScreenFor(pane)
		}
	}, 200, 100)
	open := func() bool { return len(a.hdt().screens) > 0 }
	// look is a turn of the sweep, with the build it asks for.
	look := func(covered bool) (asked bool) {
		n := a.looks.updates.Load()
		a.hdtLook(false)
		if asked = a.looks.updates.Load() != n; asked && !covered {
			tt.Invalidate()
			tt.Frame()
		}
		return asked
	}
	asks := func(turns int) (n int) {
		for range turns {
			if look(false) {
				n++
			}
		}
		return n
	}

	for range 3 {
		tt.Invalidate()
		tt.Frame()
	}
	if n := asks(10); n != 1 || !open() {
		t.Fatalf("standing still: %d builds asked for in 10 turns (want 1), open %v", n, open())
	}
	// It is left, and the window has nothing else to build.
	shown = false
	tt.Invalidate()
	tt.Frame()
	if n := asks(3); n > 1 || open() {
		t.Fatalf("left: %d builds asked for in 3 turns (want ≤ 1), open %v", n, open())
	}
	// It is left with the very build a turn asks for.
	shown = true
	tt.Invalidate()
	tt.Frame()
	if a.hdtLook(false); !open() {
		t.Fatal("closed while it shows")
	}
	shown = false
	tt.Invalidate()
	tt.Frame()
	if asks(1); open() {
		t.Fatal("left with the build asked for, and still open")
	}
	// The window builds all the time, as while an answer comes in.
	shown = true
	for range 6 {
		tt.Invalidate()
		tt.Frame()
		tt.Invalidate()
		tt.Frame()
		if a.hdtLook(false); !open() {
			t.Fatal("closed while it shows in a window that builds all the time")
		}
	}
	shown = false
	for range 3 {
		tt.Invalidate()
		tt.Frame()
		tt.Invalidate()
		tt.Frame()
		a.hdtLook(false)
	}
	if open() {
		t.Fatal("left in a window that builds all the time, and still open")
	}
	// Covered by other windows, it builds nothing when asked.
	shown = true
	tt.Invalidate()
	tt.Frame()
	asks(3)
	tt.SetOccluded(true)
	for range 3 {
		look(true)
	}
	if open() {
		t.Fatal("still open in a window no one can see")
	}
}

// TestStirred: what the polls ask before they wake the UI thread is
// another number after an update and after a build, of a computer's chat in
// this window too, and the same after a look that changed nothing.
func TestStirred(t *testing.T) {
	a := New()
	defer a.Close()
	kid := New()
	defer kid.Close()
	kid.rc.parent = a
	c := &ui.Context{}
	at, kidAt := a.stirred(), kid.stirred()
	moved := func() (bool, bool) {
		x, y := a.stirred() != at, kid.stirred() != kidAt
		at, kidAt = a.stirred(), kid.stirred()
		return x, y
	}
	a.onUI(func() {})
	if x, y := moved(); x || y {
		t.Error("a look stirred")
	}
	a.update(func() {})
	if x, _ := moved(); !x {
		t.Error("an update did not stir")
	}
	a.redrawAll()
	if x, _ := moved(); !x {
		t.Error("redrawAll did not stir")
	}
	a.updateMainOnly(func() {})
	if x, _ := moved(); !x {
		t.Error("updateMainOnly did not stir")
	}
	n := uiBuilds.Load()
	a.looksBuilt(c)
	if x, y := moved(); !x || !y {
		t.Errorf("a build stirred this computer's %v, the other's %v", x, y)
	}
	kid.looksBuilt(c)
	if x, y := moved(); x || y || uiBuilds.Load() < n+1 {
		t.Error("the window's build counted twice")
	}
	kid.update(func() {})
	if _, y := moved(); !y {
		t.Error("the other computer's update did not stir its own")
	}
}
