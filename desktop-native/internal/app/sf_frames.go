package app

import (
	"sync"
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

type sfPendingDelta struct {
	ev       api.Event
	threadID string
	msgID    string
	deltas   []api.Delta
}

type sfState struct {
	frame   uint64          // the frame that last drew a chat (ui.Context.Frame)
	drawn   map[string]bool // the chats it drew
	quiet   atomic.Bool     // a redraw for chats out of sight is due
	mu      sync.Mutex
	pending []sfPendingDelta
	posted  bool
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

// sfTakePending pops all queued delta batches (safe from UI thread).
func (a *App) sfTakePending() []sfPendingDelta {
	a.sf.mu.Lock()
	if len(a.sf.pending) == 0 {
		a.sf.posted = false
		a.sf.mu.Unlock()
		return nil
	}
	batch := a.sf.pending
	a.sf.pending = nil
	a.sf.posted = false
	a.sf.mu.Unlock()
	return batch
}

// sfApplyBatch runs the message_delta event path for one pre-decoded,
// coalesced batch without re-unmarshaling ev.Data on the UI thread.
func (a *App) sfApplyBatch(b sfPendingDelta) {
	ev := b.ev
	if a.rc.dock && !a.ux34DockWants(ev) {
		return
	}
	n4Ctx.main = true
	defer func() { n4Ctx.main = false }()
	defer a.ux28OnEvent(ev)
	a.cvOnEvent(ev)
	a.cvCrewOnEvent(ev)
	a.pjOnEvent(ev)
	if !a.rc.dock {
		a.qwNtOnEvent(ev)
	}
	a.msgToolOnEvent(ev)
	a.c2OnEvent(ev)
	a.d6OnEvent(ev)
	a.botsOnEvent(ev)
	a.w6OnEvent(ev)
	if !a.rc.dock {
		a.w4OnEvent(ev)
	}
	a.y2OnEvent(ev)
	a.extOnEvent(ev)
	a.bdOnEvent(ev)
	a.cardSharesOnEvent(ev)
	a.memExtractOnEvent(ev)
	a.lgOnEvent(ev)
	a.cronOnEvent(ev)
	a.onDeltas(b.threadID, b.msgID, b.deltas)
}

// sfFlushPending drains any coalesced deltas before a non-delta event runs in
// handleEvent so strict WS FIFO order is always preserved.
func (a *App) sfFlushPending() {
	batch := a.sfTakePending()
	for _, b := range batch {
		a.sfApplyBatch(b)
	}
}

// sfDelta decodes a message_delta once on the socket goroutine, coalesces
// consecutive deltas for the same (threadId, messageId) while the UI thread is
// busy, and requests at most one redraw when an affected chat is on screen.
func (a *App) sfDelta(ev api.Event) {
	d, err := ev.Delta()
	win := a.win
	if err != nil || d.ThreadID == "" || d.MessageID == "" || len(d.Deltas) == 0 {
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
		return
	}
	a.sf.mu.Lock()
	if n := len(a.sf.pending); n > 0 && a.sf.pending[n-1].threadID == d.ThreadID && a.sf.pending[n-1].msgID == d.MessageID {
		a.sf.pending[n-1].deltas = append(a.sf.pending[n-1].deltas, d.Deltas...)
		a.sf.pending[n-1].ev = ev
	} else {
		a.sf.pending = append(a.sf.pending, sfPendingDelta{
			ev:       ev,
			threadID: d.ThreadID,
			msgID:    d.MessageID,
			deltas:   append([]api.Delta(nil), d.Deltas...),
		})
	}
	shouldPost := !a.sf.posted
	a.sf.posted = true
	a.sf.mu.Unlock()
	if !shouldPost {
		return
	}
	win.Post(func() {
		batch := a.sfTakePending()
		if len(batch) == 0 {
			return
		}
		onScreen := false
		for _, b := range batch {
			a.sfApplyBatch(b)
			if b.threadID == "" || a.sfOnScreen(b.threadID) {
				onScreen = true
			}
		}
		a.ux22AwakeSync()
		if onScreen {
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
