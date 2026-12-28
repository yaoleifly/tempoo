package app

import (
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// bigDeltaApply applies a message_delta as sfDelta does and times what runs
// on the socket's goroutine and what runs on the UI thread.
func bigDeltaApply(a *App, ev api.Event) (sock, ui time.Duration) {
	t0 := time.Now()
	ev.Read()
	_ = a.sfOnScreen(ev.ThreadID())
	t1 := time.Now()
	a.handleEvent(ev)
	return t1.Sub(t0), time.Since(t1)
}
