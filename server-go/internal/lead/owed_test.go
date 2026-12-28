package lead

import (
	"errors"
	"strings"
	"testing"
)

func (f *fake) OrdersFor(string) string { return f.orders }

func (f *fake) setLead(busy bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leadBusy, f.leadErr = busy, err
}

func leadWithDoneChild(t *testing.T) *rig {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	child := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","title":"A","brief":"a"}`)))
	r.svc.Sweep(r.ctx)
	r.f.setThread(str(at(child, "open.threadId")), "done", strp("All in."))
	return r
}

func TestReportOutlivesARestart(t *testing.T) {
	r := leadWithDoneChild(t)
	r.f.setLead(true, nil)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 0 {
		t.Fatal("told a busy lead", n)
	}
	r.svc.Stop()
	r.f.setLead(false, nil)
	again := r.open(Options{})
	t.Cleanup(again.Stop)
	again.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "All in.") {
		t.Fatalf("the report is lost: %+v", ts)
	}
	again.Sweep(r.ctx)
	again.Stop()
	third := r.open(Options{})
	t.Cleanup(third.Stop)
	third.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatal("told again after the next start", n)
	}
}

func TestTurnThatDoesNotStartIsTriedAgain(t *testing.T) {
	r := leadWithDoneChild(t)
	r.f.setLead(false, errors.New("the provider is down"))
	for range 5 {
		r.svc.Sweep(r.ctx)
		r.now.Add(60_000)
	}
	r.f.setLead(false, nil)
	r.svc.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "All in.") {
		t.Fatalf("dropped after a failed try: %+v", ts)
	}
}

func TestTurnThatNeverStartsIsDropped(t *testing.T) {
	r := leadWithDoneChild(t)
	r.f.setLead(false, errors.New("the provider is gone"))
	for range 14 {
		r.svc.Sweep(r.ctx)
		r.now.Add(60_000)
	}
	r.f.setLead(false, nil)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 0 {
		t.Fatal("still tried after ten minutes", n)
	}
}

func TestStateOf(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		state string
		reply *string
		want  string
	}{
		{"running", nil, "starting"}, {"running", strp("so far"), "working"}, {"done", strp("ok"), "done"}, {"error", nil, "error"}, {"stopped", nil, "stopped"},
	} {
		r.f.setThread("lead1", c.state, c.reply)
		if got, ok := r.svc.StateOf(r.ctx, "alma:lead1"); !ok || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.state, got, ok, c.want)
		}
	}
	if got, ok := r.svc.StateOf(r.ctx, "alma:nobody"); !ok || got != "missing" {
		t.Error("a deleted chat", got, ok)
	}
	if _, ok := r.svc.StateOf(r.ctx, "nonsense"); ok {
		t.Error("no such ref")
	}
}

func TestOrdersAreInTheContextAtEveryTurn(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	if c, _ := r.svc.ContextFor("lead1"); strings.Contains(c, "legion-orders") {
		t.Fatal(c)
	}
	r.f.orders = "<legion-orders>\nNobody pushes to main.\n</legion-orders>"
	if c, _ := r.svc.ContextFor("lead1"); !strings.Contains(c, "Nobody pushes to main.") {
		t.Fatal(c)
	}
}
