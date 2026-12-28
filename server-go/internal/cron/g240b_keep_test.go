package cron

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G240b (Discord: Ian): a Node parked and woken again sends op start once
// more. KeepForNext at the park lets that start adopt the running scheduler
// (the interval is not re-armed, runs.json is not reloaded) instead of
// Start's reset, which took the run in flight for one a restart cut off.
func TestKeepForNextAdoptsTheWokenNodesStart(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"g240b","scheduleType":"every","schedule":"5m","executionMode":"main","payload":{"threadId":"current-thread"}}`)
	k := mapKey(job.Val("id"))
	interval := func() (*jsTimer, float64) {
		var j timerJob
		var next float64
		h.do(func(*task) {
			j, _ = h.s.activeJobs[k].(timerJob)
			next = h.s.live[k].nextTickAt
		})
		if j.t == nil {
			t.Fatal("no active interval timer")
		}
		return j.t, next
	}
	start := func() {
		b := jsonx.NewObject()
		b.Set("op", "start")
		b.Set("dir", h.dir)
		b.Set("timezone", "UTC")
		h.s.nodeOp("start", b)
	}
	before, due := interval()
	h.s.KeepForNext()
	h.advance(1000)
	start()
	if timer, next := interval(); timer != before || next != due {
		t.Fatalf("adopt: timer %p, due %v; want original timer %p, due %v", timer, next, before, due)
	}
	// Without a park in between, a second op start is Start's reset, as before.
	h.advance(1000)
	start()
	if timer, next := interval(); timer == before || next != due {
		t.Fatalf("reset: timer %p, due %v; want a new timer, still due %v", timer, next, due)
	}
}

func TestKeepForNextNeedsAStartedScheduler(t *testing.T) {
	h := newHarness(t)
	h.s.Stop()
	h.s.KeepForNext()
	if h.s.adopts(h.dir, "UTC") {
		t.Fatal("a stopped scheduler is adopted")
	}
}
