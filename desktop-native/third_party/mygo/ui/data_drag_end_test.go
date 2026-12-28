package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/transfer"
)

func dragOverAt(tt *Tester, x, y float64) {
	tt.send(platform.SurfaceEvent{Kind: platform.DataDragOver, X: x, Y: y, Drag: &platform.DataDragEvent{
		Offer: transfer.Offer{Formats: []transfer.Format{transfer.Text}, Operations: transfer.Copy}}})
}

// A drag from outside whose end the system never told is over once the plain
// pointer moves: left behind, it scrolled whatever the pointer came near the
// edge of until the app was restarted.
func TestDragFromOutsideEndsWithoutALeave(t *testing.T) {
	var ss ScrollState
	tt := autoscrollTester(&ss, nil)
	dragOverAt(tt, 200, 290)
	tt.Advance(300 * time.Millisecond)
	if ss.Y == 0 {
		t.Fatal("a drag from outside near the edge does not scroll")
	}
	for name, end := range map[string]func(){
		"a move":  func() { tt.Move(200, 291) },
		"a press": func() { tt.send(platform.SurfaceEvent{Kind: platform.PointerDown, X: 200, Y: 291}) },
		"a leave": func() { tt.send(platform.SurfaceEvent{Kind: platform.DataDragLeave}) },
	} {
		dragOverAt(tt, 200, 290)
		if tt.rt.incoming == nil {
			t.Fatalf("%s: no drag to end", name)
		}
		end()
		if tt.rt.incoming != nil || tt.rt.dataOver != 0 {
			t.Fatalf("the drag goes on after %s", name)
		}
		at := ss.Y
		tt.Advance(500 * time.Millisecond)
		if ss.Y != at {
			t.Fatalf("scrolls on by itself after %s: %v to %v", name, at, ss.Y)
		}
		tt.send(platform.SurfaceEvent{Kind: platform.PointerUp, X: 200, Y: 291})
	}
}

// The window's own drag through the system keeps its place over it while the
// source is told of the pointer's moves.
func TestOwnSystemDragKeepsItsPlace(t *testing.T) {
	var ss ScrollState
	tt := autoscrollTester(&ss, nil)
	tt.rt.drag = &valueDrag{native: true}
	dragOverAt(tt, 200, 150)
	tt.Move(200, 151)
	if tt.rt.incoming == nil {
		t.Fatal("a move ended the window's own drag")
	}
	tt.rt.drag = nil
}
