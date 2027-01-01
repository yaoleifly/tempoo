package app

// Focus mode's two pointer rules the floating composer (bp_focus.go)
// lacked: useBottomProximity over the page, and the expanded composer
// settling back into the pill when the person clicks away from it
// (Chat.tsx handleFocusComposerBlur + shouldCollapseComposer).

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	bzRevealSidePad = 64 // FOCUS_REVEAL_SIDE_PAD_PX
	bzRevealPoll    = 50 * time.Millisecond
	bzCollapseDelay = 120 * time.Millisecond // the blur handler's setTimeout
)

// bzReveal is the page side of useBottomProximity. The page swallows
// pointer moves, as Electron's <webview> does; Electron has the main
// process report crossings from the page, here the cursor is polled.
type bzReveal struct {
	running bool
	near    bool
	zone    ui.Rect // the composer's resting neighbourhood, window coordinates
	host    ui.Rect // the floating stack
	winW    float32
	winH    float32
}

// bzFocusNear is pointerNearBottom: what the chrome's probe saw, or the
// polled cursor in the reveal zone or on the floating stack.
func (a *App) bzFocusNear(probeNear bool, winW, winH float32) bool {
	z := a.bzS()
	r := &z.reveal
	bw, cx := a.bpFocusBox(winW, false) // the RESTING width, as focusRevealZone
	r.zone = ui.Rect{X: cx - bw/2 - bzRevealSidePad, Y: winH - bpFcReveal, W: bw + 2*bzRevealSidePad, H: bpFcReveal}
	r.winW, r.winH = winW, winH
	if !r.running && a.win != nil {
		r.running = true
		go a.bzRevealLoop()
	}
	return probeNear || r.near
}

// bzRevealLoop polls the cursor while focus mode is on. Only a cursor that
// came near or left redraws, not each of its twenty looks a second.
func (a *App) bzRevealLoop() {
	tk := time.NewTicker(bzRevealPoll)
	defer tk.Stop()
	for range tk.C {
		pt := mygo.Screen.CursorScreenPoint()
		cb := a.win.ContentBounds()
		stop := make(chan bool, 1)
		a.onUI(func() {
			z := a.bzS()
			r := &z.reveal
			if !a.bpFocusActive() {
				r.running, r.near = false, false
				stop <- true
				return
			}
			x, y := float32(pt.X-cb.X), float32(pt.Y-cb.Y)
			in := x >= 0 && y >= 0 && x < r.winW && y <= r.winH
			near := in && (r.zone.Contains(x, y) || r.host.Contains(x, y))
			if near != r.near {
				r.near = near
				a.redrawAll()
			}
			stop <- false
		})
		select {
		case s := <-stop:
			if s {
				return
			}
		case <-time.After(time.Second):
			// The window is gone or busy: try again next tick.
		}
	}
}

// bzFocusCollapse settles the expanded composer back into the pill on a
// press outside it, the page included, 120ms later, unless the composer
// is still in use: a draft in it, or the pointer on it.
func (a *App) bzFocusCollapse(card ui.Element) {
	b := a.bpS()
	if !b.fcExpanded || !card.PressedOutside() {
		return
	}
	thread := a.current
	time.AfterFunc(bzCollapseDelay, func() {
		a.update(func() {
			if !b.fcExpanded || a.current != thread {
				return
			}
			if strings.TrimSpace(a.bpFcDraft()) != "" {
				return
			}
			if a.bzPointerOnHost() {
				return
			}
			b.fcExpanded = false
		})
	})
}

// bzNoteHost keeps the floating stack's bounds for the next frame's probe.
func (a *App) bzNoteHost(r ui.Rect) { a.bzS().reveal.host = r }

// bzPointerOnHost is host.matches(':hover') from the last polled cursor.
func (a *App) bzPointerOnHost() bool {
	if a.win == nil {
		return false
	}
	z := a.bzS()
	pt := mygo.Screen.CursorScreenPoint()
	cb := a.win.ContentBounds()
	return z.reveal.host.Contains(float32(pt.X-cb.X), float32(pt.Y-cb.Y))
}
