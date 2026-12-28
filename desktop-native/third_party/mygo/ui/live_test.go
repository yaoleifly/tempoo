package ui

import (
	"testing"
	"time"
)

// liveView is a view with a drawing of what it reads as it paints, and what
// was built and painted of it.
type liveView struct {
	*Tester
	services     Services
	text         string // what the drawing shows
	built, drawn string // what it was at the last build, and the last painting
	builds       int
	every        func(*Context) // more of the view, in each build
	paint        func(*Painter) // more of the drawing
}

func newLiveView(every func(*Context), paint func(*Painter)) *liveView {
	v := &liveView{text: "a", every: every, paint: paint}
	v.Tester = NewTester(func(c *Context) {
		v.builds++
		v.built, v.services = v.text, c.Services()
		Box(c.Key("root")).Width(400).Height(300).Children(func() {
			Box(c.Key("live")).Size(100, 100).PassThrough().Draw(func(p *Painter, r Rect) {
				p.Live()
				v.drawn = v.text
				if v.paint != nil {
					v.paint(p)
				}
			})
			if v.every != nil {
				v.every(c)
			}
		})
	}, 400, 300)
	v.Advance(100 * time.Millisecond)
	return v
}

// show changes what the drawing shows, as a feed does.
func (v *liveView) show(s string) {
	v.text = s
	v.services.Repaint()
}

// What a live drawing shows is painted anew without building the view.
func TestLiveRepaintsWithoutBuilding(t *testing.T) {
	v := newLiveView(nil, nil)
	n := v.builds
	for _, s := range []string{"b", "c", "d"} {
		v.show(s)
		v.Advance(20 * time.Millisecond)
		if v.drawn != s {
			t.Fatalf("drawn %q, want %q", v.drawn, s)
		}
	}
	if v.builds != n {
		t.Fatalf("built %d more times", v.builds-n)
	}
	// Several before a frame are one.
	v.show("e")
	v.show("f")
	v.Advance(20 * time.Millisecond)
	if v.drawn != "f" || v.builds != n {
		t.Fatalf("drawn %q, built %d more times", v.drawn, v.builds-n)
	}
}

// A frame built anew that waits stays one, whichever was asked first.
func TestLiveKeepsBuildsAskedFor(t *testing.T) {
	v := newLiveView(nil, nil)
	for i, ask := range []func(){
		func() { v.rt.changed(); v.show("b") },
		func() { v.show("c"); v.rt.changed() },
		func() { v.services.Invalidate(); v.show("d") },
		func() { v.show("e"); v.services.Invalidate() },
		func() { v.rt.themeChanged(); v.show("f") },
	} {
		n := v.builds
		ask()
		v.Advance(20 * time.Millisecond)
		if v.builds == n || v.built != v.text || v.drawn != v.text {
			t.Fatalf("case %d: built %d more times, %q built and %q drawn of %q", i, v.builds-n, v.built, v.drawn, v.text)
		}
	}
}

// The pointer coming over an element that looks different under it has the
// view built, though a live drawing is painted meanwhile.
func TestLiveKeepsHover(t *testing.T) {
	hovered := false
	v := newLiveView(func(c *Context) {
		hovered = Box(c.Key("row")).Size(400, 100).Hovered()
	}, nil)
	v.Move(1, 1)
	v.Advance(100 * time.Millisecond)
	if hovered {
		t.Fatal("hovered already")
	}
	move(v.Tester, 50, 150)
	v.show("b")
	v.Advance(20 * time.Millisecond)
	if !hovered || v.drawn != "b" {
		t.Fatalf("hovered %v, drawn %q", hovered, v.drawn)
	}
}

// A drawing whose next frame of its own waits, as a blinking caret's, is
// painted at once, and blinks on.
func TestLiveComesBeforeATimer(t *testing.T) {
	paints := 0
	v := newLiveView(nil, func(p *Painter) { paints++; p.After(500 * time.Millisecond) })
	n := v.builds
	v.show("b")
	v.Advance(20 * time.Millisecond)
	if v.drawn != "b" || v.builds != n {
		t.Fatalf("drawn %q, built %d more times", v.drawn, v.builds-n)
	}
	was := paints
	v.Advance(490 * time.Millisecond)
	if paints != was+1 || v.builds != n {
		t.Fatalf("painted %d times by its own timer, built %d more times", paints-was, v.builds-n)
	}
}

// Beside a drawing that moves at a pace of its own, or a view built at one,
// a live one is painted at the next refresh, not at the pace's.
func TestLiveComesBeforeThePace(t *testing.T) {
	for name, every := range map[string]func(*Context){
		"drawing": func(c *Context) {
			Box(c.Key("orb")).Size(10, 10).Draw(func(p *Painter, r Rect) { p.AnimationFrameRate(5) })
		},
		"view": func(c *Context) { c.AnimationFrameRate(5) },
	} {
		v := newLiveView(every, nil)
		v.SetRefreshRate(120)
		v.SetPaced(true)
		v.Advance(410 * time.Millisecond)
		for _, s := range []string{"b", "c", "d"} {
			v.show(s)
			v.Advance(20 * time.Millisecond)
			if v.drawn != s {
				t.Fatalf("%s: drawn %q 20 ms after %q came", name, v.drawn, s)
			}
		}
	}
}
