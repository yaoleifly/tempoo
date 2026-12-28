package legion

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// watchRig is an operation on its way whose commander's state the test sets.
func watchRig(t *testing.T, orders ...any) (r *rig, opID, squadID string, lead *atomic.Value) {
	t.Helper()
	r = newRig(t)
	lead = &atomic.Value{}
	lead.Store("idle")
	r.lead = lead
	r.svc = r.open("legion.json")
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	squadID = at(s, "id").(string)
	if _, err := r.svc.UpdateSquad(obj("squad", squadID, "orders", obj(append([]any{"confirmBrief", false}, orders...)...))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(context.Background(), obj("squad", squadID, "task", "Ship it. Never touch the billing code."))
	return r, at(must(t, v, err), "op.id").(string), squadID, lead
}

// pass lets n minutes go by, a tick every one.
func (r *rig) pass(n int) {
	for range n {
		r.tick()
		r.svc.FlushTells(context.Background())
	}
}

func (r *rig) tells(sub string) (n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.told {
		if strings.Contains(x[1], sub) {
			n++
		}
	}
	return n
}

const standsStill = "The operation stands still"

func TestStandingStillCommanderIsToldThenTheUser(t *testing.T) {
	r, opID, _, lead := watchRig(t)
	r.pass(2)
	if n := r.tells(standsStill); n != 0 {
		t.Fatal("told too early", n)
	}
	r.pass(3)
	if n := r.tells(standsStill); n != 1 {
		t.Fatal("not told", r.told)
	}
	for _, want := range []string{"stands still", "alma legion spawn", "alma legion ask me", "Nobody pushes to main", "Bravo not started"} {
		if !strings.Contains(r.lastTold(), want) {
			t.Fatalf("lacks %q: %s", want, r.lastTold())
		}
	}
	r.pass(12)
	if n := r.tells(standsStill); n != 3 {
		t.Fatal("want three messages", n)
	}
	r.pass(8)
	ask := find(at(r.op(opID), "op.asks"), "kind", "stall")
	if ask == nil || at(ask, "answeredAt") != nil || r.tells(standsStill) != 3 {
		t.Fatal("the user is told after the third", ask, r.tells(standsStill))
	}
	if n := len(r.pushes); n != 1 {
		t.Fatal("pushes", r.pushes)
	}
	r.pass(60)
	if len(r.pushes) != 1 || r.tells(standsStill) != 3 {
		t.Fatal("told again and again", r.pushes)
	}
	// Back at work by itself: the question is over.
	lead.Store("working")
	r.pass(2)
	if ask := find(at(r.op(opID), "op.asks"), "kind", "stall"); at(ask, "answeredAt") == nil {
		t.Fatal("still open", ask)
	}
	if _, err := r.svc.Spawn(context.Background(), obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.setChild(0, "done", strp("done"))
	lead.Store("idle")
	r.pass(6)
	if r.tells(standsStill) != 4 || !strings.Contains(r.lastTold(), "Bravo done") {
		t.Fatal("a new standstill counts anew", r.tells(standsStill), r.lastTold())
	}
}

func TestStandstillAnswerReachesTheCommander(t *testing.T) {
	r, opID, _, _ := watchRig(t)
	r.pass(30)
	ask := find(at(r.op(opID), "op.asks"), "kind", "stall")
	if _, err := r.svc.Answer(context.Background(), obj("op", opID, "ask", at(ask, "id"), "answer", "leave the docs out")); err != nil {
		t.Fatal(err)
	}
	r.svc.FlushTells(context.Background())
	if !strings.Contains(r.lastTold(), "From the user: leave the docs out") {
		t.Fatal(r.lastTold())
	}
}

func TestStandstillLeavesTheseAlone(t *testing.T) {
	ctx := context.Background()
	for name, set := range map[string]func(r *rig, opID string, lead *atomic.Value) error{
		"working":   func(_ *rig, _ string, l *atomic.Value) error { l.Store("working"); return nil },
		"needs you": func(_ *rig, _ string, l *atomic.Value) error { l.Store("needs_you"); return nil },
		"unknown":   func(_ *rig, _ string, l *atomic.Value) error { l.Store(""); return nil },
		"paused": func(r *rig, op string, _ *atomic.Value) error {
			_, err := r.svc.Pause(obj("op", op, "paused", true))
			return err
		},
		"asks the user": func(r *rig, op string, _ *atomic.Value) error {
			_, err := r.svc.Ask(obj("op", op, "callsign", "me", "text", "Which one?"))
			return err
		},
		"a member at work": func(r *rig, op string, _ *atomic.Value) error {
			_, err := r.svc.Spawn(ctx, obj("op", op, "callsign", "bravo", "text", "work"))
			r.setChild(0, "working", nil)
			return err
		},
		"left for days": func(r *rig, _ string, _ *atomic.Value) error { r.now.Add(3 * 24 * 3600_000); return nil },
	} {
		r, opID, _, lead := watchRig(t)
		if err := set(r, opID, lead); err != nil {
			t.Fatal(name, err)
		}
		r.pass(25)
		if n := r.tells(standsStill); n != 0 {
			t.Errorf("%s: told %d times", name, n)
		}
		if find(at(r.op(opID), "op.asks"), "kind", "stall") != nil {
			t.Errorf("%s: the user was asked", name)
		}
	}
}

func TestStoppedCommanderIsTheUsersToWake(t *testing.T) {
	for state, want := range map[string]string{"stopped": "has stopped", "missing": "chat is gone"} {
		r, opID, _, lead := watchRig(t)
		lead.Store(state)
		r.pass(10)
		ask := find(at(r.op(opID), "op.asks"), "kind", "stall")
		if text, _ := at(ask, "text").(string); r.tells(standsStill) != 0 || !strings.Contains(text, want) {
			t.Fatal(state, r.told, at(r.op(opID), "op.asks"))
		}
	}
}

func TestQuietMemberIsToldOnce(t *testing.T) {
	r, opID, _, _ := watchRig(t)
	if _, err := r.svc.Spawn(context.Background(), obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.pass(4)
	if r.tells("has not") != 0 {
		t.Fatal(r.told)
	}
	r.pass(4)
	if r.tells("was asked to start") != 1 || r.tells("alma lead read 1") != 1 {
		t.Fatal(r.told)
	}
	r.setChild(0, "working", nil)
	r.pass(15)
	if r.tells("without a word") != 0 {
		t.Fatal(r.told)
	}
	r.pass(60)
	if r.tells("without a word") != 1 {
		t.Fatal(r.tells("without a word"), r.told)
	}
}

func TestMessagesOutliveARestart(t *testing.T) {
	r, opID, _, _ := watchRig(t)
	r.busy.Store(true)
	if _, err := r.svc.Pause(obj("op", opID, "paused", true)); err != nil {
		t.Fatal(err)
	}
	r.svc.Stop()
	again := r.open("legion.json")
	if n := len(again.PendingTells("alma:T1")); n != 1 {
		t.Fatal("lost", n)
	}
	r.busy.Store(false)
	again.FlushTells(context.Background())
	if r.tells("paused by the user") != 1 {
		t.Fatal(r.told)
	}
	if n := len(r.open("legion.json").PendingTells("alma:T1")); n != 0 {
		t.Fatal("told twice after the next start", n)
	}
}

func TestBudgetPauseSaysWhyAndIsLifted(t *testing.T) {
	r, opID, squadID, _ := watchRig(t, "budget", 1.0)
	ctx := context.Background()
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.costs["herdr:p1"] = 9
	r.mu.Unlock()
	r.pass(1)
	if r.tells("has cost $9.00, over its budget of $1") != 1 || r.tells("paused by the user") != 0 {
		t.Fatal(r.told)
	}
	r.busy.Store(true) // the first change waits, and the second makes it out of date
	if _, err := r.svc.UpdateSquad(obj("squad", squadID, "orders", obj("budget", 5.0))); err != nil {
		t.Fatal(err)
	}
	if at(r.op(opID), "op.paused") != true {
		t.Fatal("still over the budget")
	}
	if _, err := r.svc.UpdateSquad(obj("squad", squadID, "orders", obj("budget", 30.0))); err != nil {
		t.Fatal(err)
	}
	o := r.op(opID)
	if at(o, "op.paused") == true || at(find(at(o, "op.asks"), "kind", "budget"), "answeredAt") == nil {
		t.Fatal("a budget that covers the cost lifts the pause", at(o, "op.paused"))
	}
	r.busy.Store(false)
	r.pass(2)
	if r.tells("set the budget to $30: carry on") != 1 || r.tells("Budget about $30") != 1 || r.tells("Budget about $5") != 0 || at(r.op(opID), "op.paused") == true {
		t.Fatal(r.told)
	}
}

func TestOrdersGoWithTheConversationAndTheMembers(t *testing.T) {
	r, opID, squadID, _ := watchRig(t)
	got := r.svc.OrdersFor("alma:T1")
	for _, want := range []string{"Never touch the billing code", "Nobody pushes to main; you have a member merge", "alma legion debrief"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q: %s", want, got)
		}
	}
	if r.svc.OrdersFor("alma:T2") != "" {
		t.Fatal("only its commander")
	}
	if _, err := r.svc.Spawn(context.Background(), obj("op", opID, "callsign", "bravo", "text", "the API")); err != nil {
		t.Fatal(err)
	}
	brief, _ := r.spawned[0].Val("brief").(string)
	for _, want := range []string{"the API", "Never touch the billing code", "legion/bravo", "Never push to main"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("the member's brief lacks %q: %s", want, brief)
		}
	}
	if _, err := r.svc.UpdateSquad(obj("squad", squadID, "orders", obj("noPushMain", false))); err != nil {
		t.Fatal(err)
	}
	r.svc.FlushTells(context.Background())
	if r.tells("The user changed the standing orders") != 1 || strings.Contains(r.lastTold(), "pushes to main") {
		t.Fatal(r.lastTold())
	}
}

func TestAnswerAMemberDidNotGetStaysOpen(t *testing.T) {
	r, opID, _, _ := watchRig(t)
	ctx := context.Background()
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.children[0].State, r.children[0].LastReply = "needs_you", strp("Which port?")
	r.mu.Unlock()
	r.pass(1)
	asks := list(at(r.op(opID), "op.asks"))
	if len(asks) != 1 {
		t.Skip("the rig's member raises no question")
	}
	r.sendErr.Store(true)
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", at(asks[0], "id"), "answer", "8080")); err == nil {
		t.Fatal("want the error")
	}
	if at(list(at(r.op(opID), "op.asks"))[0], "answeredAt") != nil {
		t.Fatal("answered though nobody got it")
	}
	r.sendErr.Store(false)
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", at(asks[0], "id"), "answer", "8080")); err != nil {
		t.Fatal(err)
	}
	if at(list(at(r.op(opID), "op.asks"))[0], "answeredAt") == nil || len(r.sentTo) != 1 {
		t.Fatal(r.sentTo)
	}
}

func TestPlanKeepsTheWholePiece(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("Read the guide first. ", 60))
	raw, err := jsonx.Parse([]byte(`{"rounds":[{"tasks":[{"callsign":"bravo","what":"API","brief":"` + long + `"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePlan(raw, []string{"bravo"})
	if err != nil || p.Rounds[0].Tasks[0].Brief != long {
		t.Fatal(err, p)
	}
}

func TestQuestionAnsweredInTheConversation(t *testing.T) {
	r, opID, _, _ := watchRig(t)
	ctx := context.Background()
	out, err := r.svc.Ask(obj("op", opID, "callsign", "me", "text", "Which database?"))
	if err != nil {
		t.Fatal(err)
	}
	id := at(out, "ask").(string)
	if o := r.svc.OrdersFor("alma:T1"); !strings.Contains(o, id+": Which database?") || !strings.Contains(o, "alma legion answered") {
		t.Fatal("the commander is not told what is still open", o)
	}
	told := len(r.told)
	if _, err := r.svc.Answered(obj("op", opID, "ask", id, "text", "SQLite")); err != nil {
		t.Fatal(err)
	}
	if a := find(at(r.op(opID), "op.asks"), "id", id); at(a, "answer") != "SQLite" || at(a, "answeredAt") == nil {
		t.Fatal("still open", a)
	}
	r.svc.FlushTells(ctx)
	if len(r.told) != told || strings.Contains(r.svc.OrdersFor("alma:T1"), "still open") {
		t.Fatal("the commander closed it itself", r.told)
	}
	// Too late: a phone that still showed it changes nothing.
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", id, "answer", "Postgres")); err != nil {
		t.Fatal(err)
	}
	if a := find(at(r.op(opID), "op.asks"), "id", id); at(a, "answer") != "SQLite" {
		t.Fatal("answered twice", a)
	}
	if _, err := r.svc.Answered(obj("op", opID, "ask", "nope")); err == nil {
		t.Fatal("an unknown question")
	}
}

func TestQuestionClosedByTheUser(t *testing.T) {
	r, opID, _, _ := watchRig(t, "budget", 1.0)
	ctx := context.Background()
	out, err := r.svc.Ask(obj("op", opID, "callsign", "bravo", "text", "Keep the old API?", "options", []any{"Yes", "No"}))
	if err != nil {
		t.Fatal(err)
	}
	id := at(out, "ask")
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", id, "dismiss", true)); err != nil {
		t.Fatal(err)
	}
	if a := find(at(r.op(opID), "op.asks"), "id", id); at(a, "answeredAt") == nil {
		t.Fatal("still open", a)
	}
	r.svc.FlushTells(ctx)
	if !strings.Contains(r.lastTold(), "closed the question \"Keep the old API?\"") {
		t.Fatal(r.lastTold())
	}
	// The budget needs one of its answers, from the user.
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.costs["herdr:p1"] = 9
	r.mu.Unlock()
	r.pass(1)
	id = at(find(at(r.op(opID), "op.asks"), "kind", "budget"), "id")
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", id, "dismiss", true)); err == nil {
		t.Fatal("closed the budget question")
	}
	if _, err := r.svc.Answered(obj("op", opID, "ask", id, "text", "go on")); err == nil {
		t.Fatal("the commander answered the budget question")
	}
}
