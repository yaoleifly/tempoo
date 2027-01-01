package app

// VirtualizedMessageList's scrollToMessage: Virtuoso's scrollToIndex with
// behavior 'smooth', align 'start'. The glide steps the list with
// ListState.ScrollBy, toward the row as far as ListState.RowOffset puts it
// from the list's place, retargeted each frame as the rows on the way are
// measured, then anchors the list at the row with ListState.ScrollTo.
// While it runs, the timeline shows the target as its current turn
// (Chat.tsx's setVisibleMessageId right after the scroll starts).
//
// It used to track a ScrollState heading for the row's offset from the
// top. Those offsets come from the heights known, and the estimate for the
// rows not measured yet changes as more are: a list following its end sat
// hundreds of DIPs from where the offset said, so the first frame of a
// glide jumped, a row already on screen slid down the list, and the end
// snapped it to the top (Discord: Wakkana).

import (
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// czGlide is one smooth scroll of a thread's message list to a row.
type czGlide struct {
	ts       *threadState
	row      int
	started  bool
	start    time.Time
	dur      time.Duration
	total    float64 // the distance the glide covers, retargeted
	moved    float64 // how far it has stepped the list
	deadline time.Time
}

var (
	czGlidesMu sync.Mutex
	czGlides   = map[*App]*czGlide{}
)

// czEase is the glide's curve: moving on screen, a strong ease-in-out.
var czEase = ui.CubicBezier(.77, 0, .175, 1)

func (a *App) czGlideOf(ts *threadState) *czGlide {
	czGlidesMu.Lock()
	defer czGlidesMu.Unlock()
	if g := czGlides[a]; g != nil && g.ts == ts {
		return g
	}
	return nil
}

// czGliding tells whether a glide is on its way in a's window.
func (a *App) czGliding() bool {
	czGlidesMu.Lock()
	defer czGlidesMu.Unlock()
	return czGlides[a] != nil
}

func (a *App) czGlideEnd() {
	czGlidesMu.Lock()
	delete(czGlides, a)
	czGlidesMu.Unlock()
}

// czScrollToRow smooth-scrolls ts's list so that row is at its top.
func (a *App) czScrollToRow(ts *threadState, row int) {
	czGlidesMu.Lock()
	czGlides[a] = &czGlide{ts: ts, row: row, deadline: time.Now().Add(2500 * time.Millisecond)}
	czGlidesMu.Unlock()
	a.update(func() {})
}

// czJumpRow is the row a glide of ts heads for, or -1. chatList calls it
// before building the list.
func (a *App) czJumpRow(ts *threadState) int {
	if g := a.czGlideOf(ts); g != nil {
		return g.row
	}
	return -1
}

// czJumpPinned is the row the timeline shows as current while a glide is
// on its way, or -1.
func (a *App) czJumpPinned(ts *threadState) int {
	if g := a.czGlideOf(ts); g != nil && g.started {
		return g.row
	}
	return -1
}

// czJumpList runs the glide for ts's list, built this frame: it starts,
// retargets and ends it, stepping the list toward the row.
func (a *App) czJumpList(c *ui.Context, ts *threadState) {
	g := a.czGlideOf(ts)
	if g == nil {
		return
	}
	n := 0
	if ts.data != nil {
		n = len(a.shownMsgs(ts))
	}
	ls := a.chatListState(ts)
	if g.row < 0 || g.row >= n || time.Now().After(g.deadline) {
		if g.row >= 0 && g.row < n {
			ls.ScrollTo(g.row, ui.Start)
		}
		a.czGlideEnd()
		return
	}
	// What is left from the list's place, as far as the content lets it
	// go: a row near the end stops where the end comes up.
	off, content, view := ls.Metrics()
	left := max(-off, min(ls.RowOffset(g.row), max(0, content-view)-off))
	now := c.Now()
	if !g.started {
		g.started, g.start = true, now
		g.total, g.moved = left, 0
		g.dur = czGlideDuration(left)
	} else {
		g.total = g.moved + left
	}
	t := float32(now.Sub(g.start)) / float32(max(g.dur, time.Millisecond))
	if t >= 1 || math.Abs(left) < .5 {
		// There: anchor the list at the row, as ScrollTo leaves it.
		ls.ScrollTo(g.row, ui.Start)
		a.czGlideEnd()
		return
	}
	want := g.total * float64(czEase(t))
	ls.ScrollBy(want - g.moved)
	g.moved = want
	c.AnimationFrame()
}

// czGlideDuration is how long a glide over d DIPs takes, as Chromium's
// programmatic smooth scroll does: longer for longer distances.
func czGlideDuration(d float64) time.Duration {
	return time.Duration(min(700, max(150, 12*math.Sqrt(math.Abs(d))))) * time.Millisecond
}

func czAbs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
