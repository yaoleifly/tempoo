package app

import (
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Streamed deltas redraw only the chats on screen. Every frame builds,
// lays out and paints the whole window, and each message_delta asked for
// one: replies streaming into chats out of sight (the sidebar's other
// threads, a model's chunks every 50 ms each) kept the window at the
// display's rate with nothing on it changing, several streams at once
// 25–30% CPU on an M5 Pro (X: @stlomib). A delta for a chat the last
// frame did not draw is applied without a frame; what else shows of it
// (the sidebar, the Dock badge) catches up at sfQuietEvery.

// sfStreamFPS is the frames a second a reply streaming on screen draws
// at most: its words fading in (markdown.Reveal), its blocks appearing
// (m1_mdappear.go) and the chat's end gliding (ListState.FollowFrameRate)
// asked for one at every refresh, each frame the whole window built anew.
// It was 60; a streaming frame costs about 2 ms of CPU, well inside the
// 8.3 ms of a ProMotion refresh, so a reply now moves at 120 there too. A
// 60 Hz display draws at each refresh either way.
var sfStreamFPS float32 = 120 // streambench sets it (BenchStreamFPS)

// sfQuietEvery is how often deltas for chats out of sight redraw.
const sfQuietEvery = 500 * time.Millisecond

type sfState struct {
	frame uint64          // the frame that last drew a chat (ui.Context.Frame)
	drawn map[string]bool // the chats it drew
	quiet atomic.Bool     // a redraw for chats out of sight is due
}

// sfDrawn notes that this frame draws the chat of thread id (a.chat).
func (a *App) sfDrawn(c *ui.Context, id string) {
	s := &a.sf
	if f := c.Frame(); f != s.frame || s.drawn == nil {
		s.frame = f
		if s.drawn == nil {
			s.drawn = map[string]bool{}
		}
		clear(s.drawn)
	}
	s.drawn[id] = true
}

// sfOnScreen is whether the last frame that drew a chat drew thread id's.
// Frames that draw none (Settings in the window, a herdr page) keep the
// last set: a delta for it redraws, as every delta did.
func (a *App) sfOnScreen(id string) bool {
	return a.sf.drawn == nil || a.sf.drawn[id]
}

// sfDelta applies a message_delta, from the socket's goroutine, and asks
// for a frame only when its chat is on screen.
func (a *App) sfDelta(ev api.Event) {
	d, _ := ev.Delta()
	win := a.win
	win.Post(func() {
		a.handleEvent(ev)
		a.ux22AwakeSync()
		if d.ThreadID == "" || a.sfOnScreen(d.ThreadID) {
			win.Invalidate()
			return
		}
		if a.sf.quiet.CompareAndSwap(false, true) {
			time.AfterFunc(sfQuietEvery, func() {
				a.sf.quiet.Store(false)
				win.Invalidate()
			})
		}
	})
}
