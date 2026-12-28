package ui

import "time"

// alma patch: drawings of content that changes from outside the view, as a
// terminal's screen: what changed is painted without building the view.

// Live has the drawing painted again, the view not built, when
// Services.Repaint asks. Call it in every painting of a Draw callback that
// reads what it draws as it paints, rather than as the view was built.
func (p *Painter) Live() { p.asks() }

// Repaint has the drawings that called Painter.Live painted again without
// building the view, once what they draw changed and nothing else in the
// view did. A frame built anew that already waits paints them too. It runs
// on the UI thread, outside of a frame (Window.Post).
func (s Services) Repaint() {
	if rt := s.owner.Value(); rt != nil && !rt.closed {
		rt.repaintLive()
	}
}

func (rt *engine) repaintLive() {
	switch f := &rt.follow; {
	case rt.inFrame:
		rt.host.invalidate()
	case f.quiet || rt.redraw:
		// No frame waits, or one that only paints again, as a caret's next
		// blink or the next of a drawing that moves at a pace of its own:
		// it comes now, and the drawings ask for their next as they paint.
		f.quiet, f.due = false, time.Time{}
		rt.redraw, rt.repaintDue, rt.pacedAt = true, time.Time{}, time.Time{}
		rt.host.repaintTimer(time.Time{})
		rt.host.requestFrame()
	case rt.pacedBuild || !rt.repaintDue.IsZero():
		// One built anew comes, but later.
		rt.changed()
	}
}

// Occluded reports whether nothing of the window shows on screen, so that
// it draws no frame when asked for one (holdFrame). It runs on the UI
// thread.
func (s Services) Occluded() bool {
	rt := s.owner.Value()
	return rt != nil && !rt.closed && rt.host.occluded()
}
