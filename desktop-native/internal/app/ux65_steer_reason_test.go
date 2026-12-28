package app

// A queued message that fails to steer says why it failed (after T3Code
// #31283), and is back in the queue.

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestSteerFailureSaysWhy(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m"
	id := a.current
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	tt := ui.NewTester(a.View, 1100, 760)
	a.cmp.queue[id] = []*cmpQueued{{id: "q1", content: "first"}}
	a.generating[id] = true
	a.socket = &api.Socket{} // not connected: the write fails
	tt.Frame()
	a.cmpSteer(id, "q1")
	for range 200 {
		tt.Frame()
		if len(a.toasts) > 0 {
			break
		}
	}
	if len(a.toasts) != 1 {
		t.Fatalf("toasts %d", len(a.toasts))
	}
	if it := a.toasts[0]; it.kind != toastError || it.desc != sendWhy(api.ErrNotConnected) {
		t.Fatalf("toast %q / %q", it.title, it.desc)
	}
	if q := a.cmp.queue[id]; len(q) != 1 || q[0].id != "q1" {
		t.Fatalf("queue %v", q)
	}
}
