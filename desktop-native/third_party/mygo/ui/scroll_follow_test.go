package ui

import (
	"fmt"
	"testing"
	"time"
)

// followRig is a chat of rows of a height each, kept at its end, over a
// foot of its own height (alma patch, ScrollState.FollowAnimation).
type followRig struct {
	tt   *Tester
	sc   ScrollState
	keys []string
	h    map[string]float32
	foot float32
	pin  bool
	tail bool
	tops map[string]float32
}

func newFollowRig(n int) *followRig {
	r := &followRig{h: map[string]float32{}, tops: map[string]float32{}, pin: true, foot: 50}
	for i := range n {
		r.keys = append(r.keys, string(rune('a'+i)))
	}
	follow := Animation{Duration: 300 * time.Millisecond, Ease: EaseOut}
	r.tt = NewTester(func(c *Context) {
		r.sc.FollowAnimation, r.sc.FollowTail = &follow, r.tail
		if r.pin {
			r.sc.Y = 1e9
		}
		Column(c).FillWidth().FillHeight().Children(func() {
			Scroll(c.Key("s")).TrackScroll(&r.sc).Grow(1).MinHeight(0).FillWidth().Children(func() {
				Column(c.Key("rows")).FillWidth().Gap(10).Padding(10).Children(func() {
					for _, k := range r.keys {
						h := r.h[k]
						if h == 0 {
							h = 60
						}
						Column(c.Key(k)).Height(h).FillWidth().Justify(SpaceBetween).Children(func() {
							Text(c, "row "+k)
							Text(c, "end "+k)
						})
					}
				})
			})
			Box(c.Key("foot")).Height(r.foot).FillWidth().Shrink(0)
		})
	}, 300, 400)
	r.tt.Frame()
	r.tt.Advance(time.Second)
	return r
}

func (r *followRig) top(t *testing.T, k string) float32 {
	t.Helper()
	b, ok := r.tt.Find("row " + k)
	if !ok {
		return 1e6
	}
	return b.Y
}

// frames plays n frames and returns where row k was in each.
func (r *followRig) frames(t *testing.T, k string, n int) []float32 {
	t.Helper()
	var ys []float32
	for range n {
		r.tt.Advance(16 * time.Millisecond)
		ys = append(ys, r.top(t, k))
	}
	return ys
}

func near(a, b, by float32) bool { return a-b <= by && b-a <= by }

// A row put in below: those above glide up to their place, none of it at
// once, while the offset is at the end all along.
func TestScrollFollowGlides(t *testing.T) {
	r := newFollowRig(8)
	was := r.top(t, "h")
	r.keys = append(r.keys, "i")
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was, 1) {
		t.Fatalf("the frame the row came the one above it stood at %v, was at %v", y, was)
	}
	if r.sc.Y != r.sc.MaxY {
		t.Fatalf("offset %v of %v, want the end", r.sc.Y, r.sc.MaxY)
	}
	last := was
	for i, y := range r.frames(t, "h", 25) {
		if y > last+.5 {
			t.Fatalf("frame %d went back: %v after %v", i, y, last)
		}
		if last-y > 25 {
			t.Fatalf("frame %d jumped %v", i, last-y)
		}
		last = y
	}
	if !near(last, was-70, 1) {
		t.Fatalf("came to rest at %v, want %v", last, was-70)
	}
	if r.sc.Lag() != 0 {
		t.Fatalf("lag %v at rest", r.sc.Lag())
	}
}

// A row in the middle growing leaves the ones under it where they are, and
// so does the first row going: only what changes below moves them.
func TestScrollFollowKeepsTheEnd(t *testing.T) {
	r := newFollowRig(8)
	was := r.top(t, "h")
	r.h["f"] = 140
	r.tt.Invalidate()
	r.tt.Frame()
	for i, y := range append([]float32{r.top(t, "h")}, r.frames(t, "h", 10)...) {
		if !near(y, was, 1) {
			t.Fatalf("frame %d: the last row at %v, was at %v", i, y, was)
		}
	}
	r.keys = r.keys[1:]
	r.tt.Invalidate()
	r.tt.Frame()
	for i, y := range append([]float32{r.top(t, "h")}, r.frames(t, "h", 10)...) {
		if !near(y, was, 1) {
			t.Fatalf("frame %d after the first went: the last row at %v, was at %v", i, y, was)
		}
	}
}

// The last row going: the others come down to the end in a glide too.
func TestScrollFollowShrinks(t *testing.T) {
	r := newFollowRig(9)
	was := r.top(t, "h")
	r.keys = r.keys[:8]
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was, 1) {
		t.Fatalf("at once at %v, was at %v", y, was)
	}
	ys := r.frames(t, "h", 25)
	if y := ys[len(ys)-1]; !near(y, was+70, 1) {
		t.Fatalf("came to rest at %v, want %v", y, was+70)
	}
}

// What is below the container moves its rows with it, at once: it moves by
// itself.
func TestScrollFollowKeepsUpWithItsHeight(t *testing.T) {
	r := newFollowRig(8)
	was := r.top(t, "h")
	r.foot = 90
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was-40, 1) {
		t.Fatalf("the foot grew 40: row at %v, was at %v", y, was)
	}
	// Both in one frame: only the row's share glides.
	r.foot = 50
	r.keys = append(r.keys, "i")
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was, 1) {
		t.Fatalf("the foot shrank and a row came: %v, want %v", y, was)
	}
}

// Rows that leave room in the container stay where they are, however tall
// it is; once they no longer fit, only what is over goes up.
func TestScrollFollowLeavesShortRows(t *testing.T) {
	r := newFollowRig(3) // 220 of 350
	was := r.top(t, "c")
	still := func(what string) {
		t.Helper()
		for i, y := range append([]float32{r.top(t, "c")}, r.frames(t, "c", 25)...) {
			if !near(y, was, .5) {
				t.Fatalf("%s, frame %d: the row at %v, was at %v", what, i, y, was)
			}
		}
	}
	for _, foot := range []float32{60, 75, 95, 120, 50} { // a bar opening over some frames, and closed
		r.foot = foot
		r.tt.Invalidate()
		r.tt.Frame()
		still(fmt.Sprintf("foot %v", foot))
	}
	r.keys = append(r.keys, "d") // 290 of 350
	r.tt.Invalidate()
	r.tt.Frame()
	still("a row more")
	r.foot = 130 // 290 of 270: over by 20, and as its height moved it, at once
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "c"); !near(y, was-20, 1) {
		t.Fatalf("over by 20: the row at %v, was at %v", y, was)
	}
}

// Rows that fill the container for the first time: those that no longer
// fit go up in a glide as well.
func TestScrollFollowFromShort(t *testing.T) {
	r := newFollowRig(4)
	was := r.top(t, "d")
	r.keys = append(r.keys, "e", "f")
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "d"); !near(y, was, 1) {
		t.Fatalf("at once at %v, was at %v", y, was)
	}
	ys := r.frames(t, "d", 25)
	if y := ys[len(ys)-1]; y >= was {
		t.Fatalf("never went up: %v, was %v", y, was)
	}
}

// A last row that stands on its lower edge: one going out of it as another
// comes in over it leaves its foot where it is, and those above go up.
func TestScrollFollowTail(t *testing.T) {
	r := newFollowRig(8)
	foot := func() float32 {
		b, ok := r.tt.Find("end q")
		if !ok {
			return 1e6
		}
		return b.Y
	}
	r.keys, r.h["q"], r.tail = append(r.keys, "q"), 100, true
	r.tt.Invalidate()
	r.tt.Frame()
	// It comes from below with the others, and stays with them.
	gap := r.top(t, "q") - r.top(t, "h")
	for i := range 25 {
		r.tt.Advance(16 * time.Millisecond)
		if d := r.top(t, "q") - r.top(t, "h"); !near(d, gap, 1) {
			t.Fatalf("frame %d: %v from the row above, was %v", i, d, gap)
		}
	}
	was, end := r.top(t, "h"), foot()
	r.keys = append(r.keys[:8:8], "i", "q")
	r.h["q"] = 60
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was, 1) {
		t.Fatalf("the row above it at %v at once, was at %v", y, was)
	}
	if y := foot(); !near(y, end, 1) {
		t.Fatalf("its foot at %v at once, was at %v", y, end)
	}
	last := was
	for i := range 25 {
		r.tt.Advance(16 * time.Millisecond)
		if y := foot(); !near(y, end, 1) {
			t.Fatalf("frame %d: its foot at %v, was at %v", i, y, end)
		}
		y := r.top(t, "h")
		if y > last+.5 || last-y > 25 {
			t.Fatalf("frame %d: the row above it at %v after %v", i, y, last)
		}
		last = y
	}
	if !near(last, was-30, 1) {
		t.Fatalf("came to rest at %v, want %v", last, was-30)
	}
	// The bounds say what shows.
	r.h["q"] = 120
	r.tt.Invalidate()
	r.tt.Frame()
	if y := foot(); !near(y, end, 1) {
		t.Fatalf("grown, its foot at %v, was at %v", y, end)
	}
	if y := r.top(t, "h"); !near(y, last, 1) {
		t.Fatalf("grown, the row above it at %v at once, was at %v", y, last)
	}
}

// A reader who scrolled away is left alone, and one who scrolls during the
// glide goes on from what is on screen.
func TestScrollFollowLeavesTheReader(t *testing.T) {
	r := newFollowRig(12)
	r.pin = false
	r.tt.Scroll(150, 200, 0, -120)
	r.tt.Advance(time.Second)
	if r.sc.Y >= r.sc.MaxY {
		t.Fatalf("still at the end: %v of %v", r.sc.Y, r.sc.MaxY)
	}
	was := r.top(t, "h")
	r.keys = append(r.keys, "y")
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was, .5) || r.sc.Lag() != 0 {
		t.Fatalf("moved from %v to %v, lag %v", was, y, r.sc.Lag())
	}
}

// Less motion: at once, as without the animation.
func TestScrollFollowReducedMotion(t *testing.T) {
	r := newFollowRig(8)
	r.tt.SetPreferences(Preferences{ReduceMotion: true})
	r.tt.Frame()
	was := r.top(t, "h")
	r.keys = append(r.keys, "i")
	r.tt.Invalidate()
	r.tt.Frame()
	if y := r.top(t, "h"); !near(y, was-70, 1) {
		t.Fatalf("row at %v, want %v", y, was-70)
	}
}
