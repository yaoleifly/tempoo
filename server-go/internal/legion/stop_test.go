package legion

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// stopRig is a rig whose host can end turns and hold the commander.
type stopRig struct {
	*rig
	stopped, held []string // under rig.mu
	let           []func(string) bool
}

func (r *stopRig) wire(s *Service) {
	s.stopAgain = 10 * time.Millisecond
	s.host.StopTurn = func(_ context.Context, ref string) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stopped = append(r.stopped, ref)
		for _, c := range r.children {
			if c.Ref == ref {
				c.State = "idle"
			}
		}
		return nil
	}
	s.host.HoldLead = func(ref string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.held = append(r.held, ref)
	}
	s.host.LetLeadGo = func(ref string, known func(string) bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.held = slices.DeleteFunc(r.held, func(x string) bool { return x == ref })
		r.let = append(r.let, known)
	}
}

func (r *stopRig) state(ref, state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.children {
		if c.Ref == ref {
			c.State = state
		}
	}
}

func (r *stopRig) tells() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, x := range r.told {
		out = append(out, x[1])
	}
	return out
}

func (r *stopRig) stops() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(slices.Values(r.stopped))
}

func (r *stopRig) op(id string) *Op {
	r.t.Helper()
	r.svc.mu.Lock()
	defer r.svc.mu.Unlock()
	for _, o := range r.svc.st.Ops {
		if o.ID == id {
			c := *o
			c.Halted = slices.Clone(o.Halted)
			return &c
		}
	}
	r.t.Fatal("no op " + id)
	return nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never: " + what)
}

// battle deploys a light squad and sends two members out, both at work.
func stopBattle(t *testing.T) (*stopRig, string, []string) {
	r := &stopRig{rig: newRig(t)}
	r.wire(r.svc)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	id := at(must(t, v, err), "op.id").(string)
	var refs []string
	for _, m := range r.op(id).Members {
		if m.Role == "cmd" || len(refs) == 2 {
			continue
		}
		if _, err := r.svc.Spawn(ctx, obj("op", id, "callsign", m.Callsign, "text", "do it")); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, r.children[len(r.children)-1].Ref)
	}
	if len(refs) != 2 {
		t.Fatal("two members wanted", refs)
	}
	for _, ref := range refs {
		r.state(ref, "working")
	}
	r.svc.Tick(ctx)
	return r, id, refs
}

// The user's Stop in the commander's conversation stops the members too,
// and nothing in the operation moves until the user lets it go on, a
// restart included.
func TestCommandersStopStopsEverybody(t *testing.T) {
	r, id, refs := stopBattle(t)
	ctx := context.Background()
	r.svc.LeadStopped("alma:other") // commands nothing
	if r.op(id).Paused {
		t.Fatal("another conversation's stop stopped the operation")
	}
	r.svc.LeadStopped("alma:T1")
	eventually(t, "both at rest", func() bool {
		op := r.op(id)
		return len(op.Halted) == 2 && op.Halted[0].Down && op.Halted[1].Down
	})
	if got := r.stops(); !slices.Equal(got, slices.Sorted(slices.Values(refs))) {
		t.Fatalf("stopped %v, want %v: the commander's own turn is over already", got, refs)
	}
	op := r.op(id)
	if !op.Paused || op.PausedWhy != "stop" || op.State != "active" || !slices.Equal(r.held, []string{"alma:T1"}) {
		t.Fatal(op.Paused, op.PausedWhy, op.State, r.held)
	}
	for _, m := range op.Members {
		if slices.Contains(refs, m.Ref) && m.State != "stopped" {
			t.Fatalf("%s reads %s: a step cut short is not done", m.Callsign, m.State)
		}
	}
	_, err := r.svc.Spawn(ctx, obj("op", id, "callsign", op.Members[1].Callsign, "text", "again"))
	wantErr(t, err, "alma legion resume")
	if o := r.svc.OrdersFor("alma:T1"); !strings.Contains(o, "The user stopped the operation") || strings.Contains(o, "is on until") {
		t.Fatal(o)
	}
	// A pause on top of it takes nothing back, and a raised budget neither.
	if _, err := r.svc.Pause(obj("op", id, "paused", true)); err != nil || r.op(id).PausedWhy != "stop" {
		t.Fatal(err, r.op(id).PausedWhy)
	}
	r.svc.mu.Lock()
	r.svc.tell(r.svc.st.Ops[0], "Something the commander would act on.")
	r.svc.mu.Unlock()
	r.svc.FlushTells(ctx)
	// The user's own word gets through.
	if _, err := r.svc.Order(ctx, obj("op", id, "text", "why did it fail?")); err != nil {
		t.Fatal(err)
	}
	r.svc.FlushTells(ctx)
	if told := r.tells(); len(told) != 1 || !strings.Contains(told[0], "why did it fail?") {
		t.Fatal(told)
	}

	// Alma quits and starts again.
	r.svc.Stop()
	r.svc = r.open("legion.json")
	r.wire(r.svc)
	r.svc.Start()
	r.svc.Tick(ctx)
	r.svc.FlushTells(ctx)
	if op := r.op(id); !op.stopped() || len(op.Halted) != 2 {
		t.Fatal("the restart forgot the stop", op.PausedWhy, op.Halted)
	}
	if told := r.tells(); len(told) != 1 {
		t.Fatal("the restart told the commander", told[1:])
	}

	// And goes on when the user says so.
	if _, err := r.svc.Pause(obj("op", id, "paused", false)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the commander hears", func() bool {
		all := strings.Join(r.tells(), "\n")
		return strings.Contains(all, "Something the commander would act on.") && strings.Contains(all, "Stopped in the middle of their step: ")
	})
	if len(r.held) != 0 || len(r.let) != 1 || !r.let[0](refs[0]) || r.let[0]("herdr:else") {
		t.Fatal("the lead is still held, or hears of the stops twice", r.held, len(r.let))
	}
	if op := r.op(id); op.Paused || len(op.Halted) != 2 {
		t.Fatal(op.Paused, op.Halted)
	}
	r.state(refs[0], "working")
	r.svc.Tick(ctx)
	if op := r.op(id); len(op.Halted) != 1 || op.Halted[0].Ref != refs[1] {
		t.Fatal("one works again", op.Halted)
	}
}

// Stop from the operation's page ends the commander's turn as well; one the
// commander runs itself doesn't cut off the turn it is in. The commander's
// `resume` answers in the command, not with another message.
func TestStopFromThePageAndTheCommander(t *testing.T) {
	r, id, refs := stopBattle(t)
	ctx := context.Background()
	if _, err := r.svc.StopOp(ctx, obj("op", id)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "all three stopped", func() bool { return len(r.stops()) == 3 })
	if got := r.stops(); !slices.Contains(got, "alma:T1") {
		t.Fatal(got)
	}
	eventually(t, "both at rest", func() bool { h := r.op(id).Halted; return len(h) == 2 && h[0].Down && h[1].Down })
	v, err := r.svc.Pause(obj("lead", "alma:T1", "self", "alma:T1", "paused", false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.(*OpView).Say, "Stopped in the middle") {
		t.Fatal(v.(*OpView).Say)
	}
	r.svc.FlushTells(ctx)
	if told := r.tells(); len(told) != 0 {
		t.Fatal("told as well", told)
	}
	r.mu.Lock()
	r.stopped = nil
	r.mu.Unlock()
	r.state(refs[0], "working")
	r.svc.Tick(ctx)
	if _, err := r.svc.StopOp(ctx, obj("lead", "alma:T1", "self", "alma:T1")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the one at work stopped", func() bool { return len(r.stops()) > 0 })
	time.Sleep(50 * time.Millisecond)
	if got := r.stops(); !slices.Equal(got, refs[:1]) {
		t.Fatalf("stopped %v, want %v", got, refs[:1])
	}
}

// A thread the commander was starting just as it was stopped is stopped by
// the second look; one the user speaks to after the stop is left alone.
func TestStopLooksAgain(t *testing.T) {
	r, id, refs := stopBattle(t)
	r.svc.stopAgain = 300 * time.Millisecond
	if _, err := r.svc.StopOp(context.Background(), obj("op", id)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first three", func() bool { return len(r.stops()) == 3 })
	r.mu.Lock()
	r.children = append(r.children, &LeadChild{Ref: "herdr:late", N: 9, Title: "Fix the login", State: "starting"})
	r.mu.Unlock()
	r.state(refs[1], "working")
	eventually(t, "the late one", func() bool { return slices.Contains(r.stops(), "herdr:late") })
	if got := r.stops(); len(got) != 4 {
		t.Fatal("the user's own turn was stopped", got)
	}
	if h := r.op(id).halt("herdr:late"); h == nil || h.Who != "#9 Fix the login" {
		t.Fatal(h)
	}
}

// Withdraw ends the member's turn.
func TestWithdrawStopsTheMember(t *testing.T) {
	r, id, refs := stopBattle(t)
	var who string
	for _, m := range r.op(id).Members {
		if m.Ref == refs[0] {
			who = m.Callsign
		}
	}
	if _, err := r.svc.Withdraw(context.Background(), obj("op", id, "callsign", who)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the turn ended", func() bool { return slices.Equal(r.stops(), refs[:1]) })
	if len(r.sentTo) != 0 {
		t.Fatal(r.sentTo)
	}
}

// The user's Go on a briefing stopped while it was planned lets it go on:
// there is nothing else to press.
func TestGoAfterAStop(t *testing.T) {
	r, id, _ := stopBattle(t)
	ctx := context.Background()
	r.svc.mu.Lock()
	for _, op := range r.svc.st.Ops {
		if op.ID == id {
			op.Phase = "briefing"
		}
	}
	r.svc.mu.Unlock()
	if _, err := r.svc.StopOp(ctx, obj("op", id)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both at rest", func() bool { h := r.op(id).Halted; return len(h) == 2 && h[0].Down && h[1].Down })
	v, err := r.svc.Confirm(obj("op", id))
	if err != nil {
		t.Fatal(err)
	}
	if op := v.(*OpView).Op; op.Paused || op.Phase != "battle" {
		t.Fatalf("paused %v, phase %s", op.Paused, op.Phase)
	}
	eventually(t, "the commander told", func() bool {
		told := strings.Join(r.tells(), "\n")
		i, j := strings.Index(told, "Stopped in the middle"), strings.Index(told, "GO: the user confirmed")
		return i >= 0 && j > i
	})
}
