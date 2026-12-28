package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

// move sends a pointer move as a window does: without the frame the
// Tester's own Move runs after every event.
func move(tt *Tester, x, y float32) {
	tt.rt.event(platform.SurfaceEvent{Kind: platform.PointerMove, X: float64(x), Y: float64(y)})
}

// A drawing following the pointer is painted again as the pointer moves
// anywhere over the window, without the view building again, and reads
// where the pointer is in its own box.
func TestFollowPointerRepaintsWithoutBuilding(t *testing.T) {
	builds, draws := 0, 0
	var gotX, gotY float32
	var gotIn bool
	tt := NewTester(func(c *Context) {
		builds++
		Box(c.Key("root")).Width(400).Height(300).Children(func() {
			Box(c.Key("eyes")).Size(20, 20).Margin(40).PassThrough().Draw(func(p *Painter, r Rect) {
				draws++
				p.FollowPointer()
				gotX, gotY, gotIn = p.Pointer()
				gotX -= r.X
				gotY -= r.Y
			})
		})
	}, 400, 300)
	tt.Move(1, 1)
	tt.Advance(100 * time.Millisecond)
	b0, d0 := builds, draws
	move(tt, 300, 250)
	tt.Advance(100 * time.Millisecond)
	if draws == d0 {
		t.Fatal("the pointer moved, but the drawing following it was not painted again")
	}
	if builds != b0 {
		t.Fatalf("the pointer moving over nothing built the view %d more times", builds-b0)
	}
	if !gotIn || gotX != 260 || gotY != 210 {
		t.Fatalf("Pointer() = %v, %v, %v; want 260, 210 in the box's space, over the window", gotX, gotY, gotIn)
	}
	// Many moves within a few frames' time paint it at most at followRate,
	// and never build.
	b1, d1 := builds, draws
	for i := range 20 {
		move(tt, 300-float32(i), 250)
		tt.Advance(time.Millisecond)
	}
	tt.Advance(100 * time.Millisecond)
	if n := draws - d1; n == 0 || n > 3 {
		t.Fatalf("20 moves in 20ms painted the drawing %d times, want 1 to 3", n)
	}
	if builds != b1 {
		t.Fatalf("moves built the view %d times", builds-b1)
	}
	if gotX != 241 {
		t.Fatalf("the last paint read the pointer at %v, want 241", gotX)
	}
}

// A drawing that stops asking stops being painted for the pointer.
func TestFollowPointerStops(t *testing.T) {
	follow, draws := true, 0
	tt := NewTester(func(c *Context) {
		Box(c.Key("eyes")).Size(20, 20).PassThrough().Draw(func(p *Painter, r Rect) {
			draws++
			if follow {
				p.FollowPointer()
			}
		})
	}, 400, 300)
	tt.Move(1, 1)
	tt.Advance(100 * time.Millisecond)
	follow = false
	move(tt, 100, 100)
	tt.Advance(100 * time.Millisecond)
	d := draws
	move(tt, 200, 200)
	tt.Advance(100 * time.Millisecond)
	if draws != d {
		t.Fatalf("painted %d more times after it stopped following the pointer", draws-d)
	}
}

// The pointer coming over an element that looks different under it has the
// view built, a drawing following the pointer in it or not.
func TestFollowPointerKeepsHover(t *testing.T) {
	hovered := false
	tt := NewTester(func(c *Context) {
		Box(c.Key("root")).Width(400).Height(300).Children(func() {
			Box(c.Key("eyes")).Size(20, 20).PassThrough().Draw(func(p *Painter, r Rect) { p.FollowPointer() })
			hovered = Box(c.Key("row")).Size(400, 100).Hovered()
		})
	}, 400, 300)
	tt.Move(1, 1)
	tt.Advance(100 * time.Millisecond)
	move(tt, 50, 60)
	tt.Advance(100 * time.Millisecond)
	if !hovered {
		t.Fatal("the row under the pointer does not hover")
	}
}
