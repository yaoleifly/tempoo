package app

// ga1: origin 72b45f7d's terminal view refinements (herdr/ScreenView.tsx).
//
//   - rowPitch.ts (36779397): rows sit a whole number of device pixels apart
//     and a run's background (and the cursor cell) paints the full height of
//     its row, so a painted screen at a fractional scale has no stripes
//     between rows.
//   - screenFollow.ts (cfaa0def): the redraw that answers a key press is
//     followed — the cursor's row when the app shows one, else the rows that
//     changed (a /resume picker that just opened, from its top; the selection
//     the arrow keys move) — instead of staying pinned to the bottom of a pane
//     taller than the view.

import (
	"math"
	"slices"
	"time"
)

// ga1LineHeight is LINE_HEIGHT: a row's height per point of font size.
const ga1LineHeight = 1.25

// ga1FollowInput is FOLLOW_INPUT_MS: how long after a key press a redraw
// counts as its answer.
const ga1FollowInput = 1500 * time.Millisecond

// ga1RowPitch is rowPitch: the row pitch in DIPs for a font size,
// ga1LineHeight of it rounded to whole device pixels (never under one).
func ga1RowPitch(size, dpr float32) float32 {
	scale := float64(dpr)
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1
	}
	return float32(math.Max(1, math.Round(float64(size)*ga1LineHeight*scale)) / scale)
}

// ga1ChangedRows is changedRows: the first and last rows that differ
// between two frames; ok is false when none do.
func ga1ChangedRows(prev, next []string) (first, last int, ok bool) {
	first, last = -1, -1
	n := max(len(prev), len(next))
	for i := 0; i < n; i++ {
		var a, b string
		pa, pb := i < len(prev), i < len(next)
		if pa {
			a = prev[i]
		}
		if pb {
			b = next[i]
		}
		if pa != pb || a != b {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return first, last, first >= 0
}

// ga1ScrollToShow is scrollToShow: the scroll that brings top..bottom (in
// the content) into a view height tall now scrolled to scrollTop, moving as
// little as it can; its top when it is taller than the view. ok is false
// when it is in view already.
func ga1ScrollToShow(top, bottom, scrollTop, height, margin float32) (float32, bool) {
	if top >= scrollTop && bottom <= scrollTop+height {
		return 0, false
	}
	if bottom-top+2*margin > height || top < scrollTop {
		return max(0, top-margin), true
	}
	return max(0, bottom-height+margin), true
}

// ga1ScreenX is a screen's follow state.
type ga1ScreenX struct {
	lastInput time.Time // when a key last went to the app
	drawn     []string  // the rows drawn last
	drawnLine float32
	// follow is set by a redraw (new rows or pitch) that may answer a key:
	// the rows that changed, for hdtScreen's scroll to follow.
	follow   bool
	from, to int
}

// ga1Input notes a key going to the app (send's lastInput).
func (st *hdtScreenState) ga1Input() { st.ga1.lastInput = time.Now() }

// ga1Drawn notes the lines a layout drew (rows, at pitch line) and whether
// the redraw is one to follow: the effect on [raw, line] of origin.
func (st *hdtScreenState) ga1Drawn(rows []string, line float32) {
	x := &st.ga1
	if x.drawn != nil && line == x.drawnLine && slices.Equal(rows, x.drawn) {
		return
	}
	before := x.drawn
	x.drawn, x.drawnLine = rows, line
	x.follow = false
	if st.history != nil || x.lastInput.IsZero() || time.Since(x.lastInput) >= ga1FollowInput {
		return
	}
	first, last, ok := ga1ChangedRows(before, rows)
	x.follow, x.from, x.to = true, -1, -1
	if ok {
		x.from, x.to = first, last
	}
}

// ga1Follow is followAnswer, run where origin's layout effect runs: it
// scrolls so what the key changed is in view (the cursor's row when the
// app shows one) and says whether it did; the view is pinned again when
// that leaves it at the bottom.
func (st *hdtScreenState) ga1Follow(viewH float32) bool {
	x := &st.ga1
	if !x.follow {
		return false
	}
	x.follow = false
	if st.history != nil {
		return false
	}
	first, last := -1, -1
	for i, r := range st.rows {
		if r == st.n3b.curRow && r != nil {
			first, last = i, i
			break
		}
	}
	if first < 0 {
		if x.from < 0 || x.from >= len(st.rows) {
			return false
		}
		first, last = x.from, min(x.to, len(st.rows)-1)
	}
	lh := st.metrics.lh
	top := st.top + float32(first)*lh
	bottom := st.top + float32(last+1)*lh
	if to, ok := ga1ScrollToShow(top, bottom, st.scrollY, viewH, lh); ok {
		st.scrollY = hdtClamp(to, 0, st.maxY)
	}
	st.pinned = st.contentH-st.scrollY-viewH < hdtPinSlack
	return true
}
