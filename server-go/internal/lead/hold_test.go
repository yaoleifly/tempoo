package lead

import (
	"strings"
	"testing"
)

// X: @GoodMan_Lee: the reports of the threads woke a stopped lead again,
// after a restart too.
func TestHeldLeadIsNotWoken(t *testing.T) {
	r := leadWithDoneChild(t)
	r.svc.Hold("alma:lead1")
	r.svc.Hold("alma:nobody") // leads nothing
	r.svc.Sweep(r.ctx)
	r.now.Add(200_000)
	r.svc.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 0 {
		t.Fatalf("woken: %+v", ts)
	}
	// The turn that was still ending starts nobody and sends nothing; the
	// user, and another conversation, may.
	_, err := r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","self":"alma:lead1","title":"B","brief":"b"}`))
	if status(err) != 409 || !strings.Contains(err.Error(), "alma legion resume") {
		t.Fatal(err)
	}
	r.svc.Stop()
	again := r.open(Options{})
	t.Cleanup(again.Stop)
	if !again.Held("alma:lead1") {
		t.Fatal("a restart forgot the stop")
	}
	again.Sweep(r.ctx)
	r.now.Add(200_000)
	again.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 0 {
		t.Fatalf("woken after a restart: %+v", ts)
	}
	again.LetGo("alma:lead1", func(string) bool { return false })
	r.now.Add(200_000)
	again.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "All in.") {
		t.Fatalf("the report is lost: %+v", ts)
	}
	must(again.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","self":"alma:lead1","title":"B","brief":"b"}`)))
}

// Those the caller names itself aren't reported once more.
func TestLetGoForgetsTheStopsItKnows(t *testing.T) {
	r := leadWithDoneChild(t)
	r.svc.Hold("alma:lead1")
	r.svc.Sweep(r.ctx)
	r.svc.LetGo("alma:lead1", func(string) bool { return true })
	for range 3 {
		r.now.Add(200_000)
		r.svc.Sweep(r.ctx)
	}
	if ts := r.f.turns(); len(ts) != 0 {
		t.Fatalf("told all the same: %+v", ts)
	}
}
