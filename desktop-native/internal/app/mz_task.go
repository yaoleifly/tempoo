package app

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// mzTaskScroll is a task card body's scroll (TaskToolView's scrollRef):
// while the subagent streams it stays at the bottom, unless the user has
// scrolled up.
type mzTaskScroll struct {
	st     ui.ScrollState
	y      float32
	pinned bool
}

// mzTaskScrollOf tracks the scroll of the task card body sc under key
// and keeps it at its end while streaming.
func (a *App) mzTaskScrollOf(sc ui.Element, key string, streaming bool) ui.Element {
	s := a.mzS()
	if s.tasks == nil {
		s.tasks = map[string]*mzTaskScroll{}
	}
	e := s.tasks[key]
	if e == nil {
		e = &mzTaskScroll{pinned: true}
		s.tasks[key] = e
	}
	st := &e.st
	// Any move up by the user lets go of the end, however small. Writing
	// the end into the ScrollState every streaming frame took over from a
	// wheel notch before its glide moved a pixel, and "out of the last
	// 48px" snapped a touchpad's small deltas back, so while the subagent
	// streamed only dragging the scroll bar went up (Discord: PaperFly):
	// a wheel up lets go as it arrives (handleWheel), and any other move up
	// (the bar, keys) in the frame it shows. A move up that only follows the
	// content shrinking ends at MaxY and keeps the pin. It pins again moving
	// down into the last 48px.
	switch moved := st.Y - e.y; {
	case moved < -.5 && st.Y < st.MaxY-.5:
		e.pinned = false
	case moved > .5 && st.MaxY-st.Y < 48:
		e.pinned = true
	}
	if streaming && e.pinned {
		st.Y = math.MaxFloat32
	}
	e.y = min(st.Y, st.MaxY)
	return sc.TrackScroll(st).HandleInput(e.handleWheel)
}

// handleWheel lets go of the end on a wheel or touchpad scroll up, before
// the frame that would write the end over it; the scroll goes on.
func (e *mzTaskScroll) handleWheel(ev ui.InputEvent) bool {
	if ev.Kind == ui.InputScroll && ev.DY < 0 && e.st.Y > 0 {
		e.pinned = false
	}
	return false
}

// mzResultMD is RESULT_MARKDOWN_CLASS: the task's result in the prose
// look at text-sm (11.375px over 18.2px).
func (a *App) mzResultMD(md *msgUIState) *markdown.Options {
	s := a.mzS()
	if s.result == nil || s.resultOf != md.prose.Theme {
		o := &markdown.Options{}
		src := &md.prose
		msgCopyOptions(o, src)
		o.Block, o.LinkObject, o.LinkElement = src.Block, src.LinkObject, src.LinkElement
		o.LinkIcon, o.LinkLabel, o.CodeLink = src.LinkIcon, src.LinkLabel, src.CodeLink
		o.CodeLinkRev = src.CodeLinkRev
		th := *src.Theme
		th.FontSize = textSm
		o.Theme = &th
		s.result, s.resultOf = o, src.Theme
	}
	return s.result
}
