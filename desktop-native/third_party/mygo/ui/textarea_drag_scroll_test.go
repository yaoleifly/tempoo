package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// dragScrollArea is a text area of 60 short lines, 200 DIPs down a window
// of 400×400, 8 lines high.
type dragScrollArea struct {
	*Tester
	t *testing.T
	e *node
	v string
}

const dragScrollFrame = time.Second / 60

func newDragScrollArea(t *testing.T) *dragScrollArea {
	a := &dragScrollArea{t: t}
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d", i)
	}
	a.v = strings.Join(lines, "\n")
	a.Tester = NewTester(func(c *Context) {
		Box(c.Key("above")).Height(150)
		a.e = TextAreaBase(c, &a.v).Lines(2, 8).FontSize(13).Width(300).Padding(10).node()
	}, 400, 400)
	a.Frame()
	if a.maxScroll() < 300 {
		t.Fatalf("the text overflows by %v DIPs only", a.maxScroll())
	}
	return a
}

func (a *dragScrollArea) st() *state         { return a.e.st }
func (a *dragScrollArea) ed() *editor        { return a.e.st.editor }
func (a *dragScrollArea) maxScroll() float64 { return a.st().contentH - float64(a.st().h) }
func (a *dragScrollArea) top() float32       { return a.st().y + a.ed().originY }
func (a *dragScrollArea) bottom() float32    { return a.top() + a.ed().area.viewH }

// scrollTo scrolls the text to y, as the scroll bar does.
func (a *dragScrollArea) scrollTo(y float64) {
	a.st().scrollTo(0, y)
	a.Frame()
	if a.st().scrollY != y {
		a.t.Fatalf("scrolled to %v, want %v", a.st().scrollY, y)
	}
}

// still checks that the text stays where it is for half a second, with no
// frame asked for.
func (a *dragScrollArea) still(when string) {
	a.t.Helper()
	y, s, e := a.st().scrollY, a.ed().anchor, a.ed().caret
	if a.rt.animating || a.FramePending() {
		a.t.Errorf("%s: still asks for frames", when)
	}
	a.Advance(500 * time.Millisecond)
	if a.st().scrollY != y {
		a.t.Errorf("%s: scrolled on from %v to %v", when, y, a.st().scrollY)
	}
	if a.ed().anchor != s || a.ed().caret != e {
		a.t.Errorf("%s: the selection went from %d-%d to %d-%d", when, s, e, a.ed().anchor, a.ed().caret)
	}
	if !a.ed().dragScrollAt.IsZero() {
		a.t.Errorf("%s: the drag's clock still runs", when)
	}
}

// scrolls holds the pointer still for n frames and checks that each one
// scrolls the text the way of dir and takes the selection no way back.
func (a *dragScrollArea) scrolls(n int, dir float64) {
	a.t.Helper()
	for i := range n {
		y, caret := a.st().scrollY, a.ed().caret
		a.Advance(dragScrollFrame)
		if (a.st().scrollY-y)*dir <= 0 {
			a.t.Fatalf("frame %d with the pointer still: scrolled from %v to %v", i, y, a.st().scrollY)
		}
		if float64(a.ed().caret-caret)*dir < 0 {
			a.t.Fatalf("frame %d: the caret went back from %d to %d", i, caret, a.ed().caret)
		}
	}
}

// Held still below the text area, a drag scrolls on and selects to the end
// of the text, where it stops asking for frames.
func TestTextAreaDragScrollDown(t *testing.T) {
	a := newDragScrollArea(t)
	a.scrollTo(0)
	a.Press(a.st().x+10, a.top()+2)
	a.Move(a.st().x+290, a.bottom()+40)
	a.Advance(dragScrollFrame)
	caret := a.ed().caret
	a.scrolls(30, 1)
	if a.ed().caret <= caret {
		t.Fatalf("scrolled without selecting further than %d", caret)
	}
	a.Advance(10 * time.Second)
	if d := a.maxScroll() - a.st().scrollY; d > 0.5 {
		t.Fatalf("stopped %v DIPs before the end", d)
	}
	if s, e := a.ed().selection(); s != 0 || e != a.ed().buf.n {
		t.Fatalf("selected %d-%d, want 0-%d", s, e, a.ed().buf.n)
	}
	a.still("at the end")
}

// Held still above it, a drag scrolls up and selects to the start.
func TestTextAreaDragScrollUp(t *testing.T) {
	a := newDragScrollArea(t)
	a.scrollTo(a.maxScroll())
	a.Press(a.st().x+290, a.bottom()-2)
	a.Move(a.st().x+2, a.top()-40)
	a.Advance(dragScrollFrame)
	a.scrolls(30, -1)
	a.Advance(10 * time.Second)
	if a.st().scrollY != 0 {
		t.Fatalf("stopped at %v", a.st().scrollY)
	}
	if s, e := a.ed().selection(); s != 0 || e != a.ed().buf.n {
		t.Fatalf("selected %d-%d, want 0-%d", s, e, a.ed().buf.n)
	}
	a.still("at the start")
}

// The text scrolls as fast at any refresh rate, and faster farther out.
func TestTextAreaDragScrollSpeed(t *testing.T) {
	scrolled := func(hz, past float32) float64 {
		a := newDragScrollArea(t)
		a.h.hz = hz
		a.scrollTo(0)
		a.Press(a.st().x+10, a.top()+2)
		a.Move(a.st().x+100, a.bottom()+past)
		a.Advance(time.Second)
		return a.st().scrollY
	}
	slow, fast, far := scrolled(60, 10), scrolled(240, 10), scrolled(60, 60)
	// 10 DIPs out is 160 DIPs a second, less the first frame.
	if slow < 145 || slow > 165 {
		t.Errorf("a second scrolled %v 10 DIPs out, want about 160", slow)
	}
	if d := slow - fast; d > 8 || d < -8 {
		t.Errorf("a second scrolled %v at 60 Hz, %v at 240 Hz", slow, fast)
	}
	if far < 1.5*slow {
		t.Errorf("a second scrolled %v 60 DIPs out, %v 10 out", far, slow)
	}
}

// Back inside, the drag selects to the pointer and scrolls no more; out
// again, it goes on without a jump.
func TestTextAreaDragScrollBackInside(t *testing.T) {
	a := newDragScrollArea(t)
	a.scrollTo(0)
	a.Press(a.st().x+10, a.top()+2)
	a.Move(a.st().x+100, a.bottom()+40)
	a.Advance(300 * time.Millisecond)
	if a.st().scrollY == 0 {
		t.Fatal("did not scroll")
	}
	a.Move(a.st().x+100, (a.top()+a.bottom())/2)
	a.still("back inside")
	y := a.st().scrollY
	a.Move(a.st().x+100, a.bottom()+40)
	if a.st().scrollY != y {
		t.Fatalf("going out again jumped from %v to %v", y, a.st().scrollY)
	}
	a.Advance(dragScrollFrame)
	a.scrolls(5, 1)
}

// Letting go, and the window losing the keyboard, end it.
func TestTextAreaDragScrollEnds(t *testing.T) {
	for _, end := range []string{"release", "blur"} {
		t.Run(end, func(t *testing.T) {
			a := newDragScrollArea(t)
			a.scrollTo(0)
			a.Press(a.st().x+10, a.top()+2)
			x, y := a.st().x+100, a.bottom()+40
			a.Move(x, y)
			a.Advance(300 * time.Millisecond)
			if a.st().scrollY == 0 {
				t.Fatal("did not scroll")
			}
			if end == "release" {
				a.Release(x, y)
			} else {
				a.SetFocused(false)
			}
			if a.rt.pressed != nil || a.ed().dragging {
				t.Error("the drag goes on")
			}
			a.still("after the " + end)
		})
	}
}

// A drag after a triple click selects no further, so it scrolls nothing.
func TestTextAreaDragScrollTripleClick(t *testing.T) {
	a := newDragScrollArea(t)
	a.scrollTo(0)
	x, y := a.st().x+20, a.top()+2
	a.ClickAt(x, y)
	a.ClickAt(x, y)
	a.Press(x, y)
	if a.ed().dragUnit != 3 {
		t.Fatalf("drag unit %d after three presses", a.ed().dragUnit)
	}
	s, e := a.ed().selection()
	a.Move(x, a.bottom()+40)
	a.still("after a triple click")
	if a.st().scrollY != 0 {
		t.Errorf("scrolled to %v", a.st().scrollY)
	}
	if s2, e2 := a.ed().selection(); s2 != s || e2 != e {
		t.Errorf("selection went from %d-%d to %d-%d", s, e, s2, e2)
	}
}

// A press in the padding, past the view's edge already, is a click there:
// held, or moved by a hair, it neither selects nor scrolls on.
func TestTextAreaDragScrollPaddingClick(t *testing.T) {
	a := newDragScrollArea(t)
	a.scrollTo(0)
	x, y := a.st().x+100, a.bottom()+5
	a.Press(x, y)
	if s, e := a.ed().selection(); s != e {
		t.Errorf("a press in the padding selected %d-%d", s, e)
	}
	a.still("pressed in the padding")
	a.Move(x, y+1)
	a.still("moved by a hair")
}
