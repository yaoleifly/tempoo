package bots

import (
	"fmt"
	stdlog "log"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// yetone's 8-member room, 0.4.3017: 「别逗你爻光姐笑了」 came out of order
// with 笑 skipped, bbb, ddd and PM were HELD six times each and dropped,
// and after the last character the room chatted on (收尾核对, 复盘挑刺, a
// second round nobody asked for) until the loop cap of 20 stopped it.

// ── The rules the models are given ──────────────────────────────────────

func relayLog(now time.Time, items ...string) []RoomLine {
	log := []RoomLine{{ID: "h", Kind: "human", Text: "挨个说出：别逗你爻光姐笑了 这句话的每一个字，按顺序", Seq: 1, At: now}}
	who := []string{"alma", "designer", "aaa", "bbb", "ccc", "ddd", "eee", "pm"}
	for i, it := range items {
		w := who[i%len(who)]
		log = append(log, RoomLine{ID: fmt.Sprintf("b%d", i), Kind: "bot", BotID: w, Slug: w, Name: w, Text: it, Seq: int64(i + 2), At: now})
	}
	return log
}

func TestRoomTriageDoesNotCallTheOwnerWatching(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	log := relayLog(time.Now(), "别", "逗", "你", "爻", "光", "姐", "笑", "了", "齐了 ✅")
	in := g.orch.roomTriageInput(g.ctx, g.room, alma, log, log[len(log)-1:], nil, false, 9)
	// Every triage that let a wrap-up through said "the owner is watching":
	// the line told it so whenever the owner had spoken in the last 10
	// minutes, which in Alma is every task.
	for _, bad := range []string{"actively watching", "human-supervised"} {
		if strings.Contains(in, bad) {
			t.Fatalf("triage input says %q:\n%s", bad, in)
		}
	}
	for _, want := range []string{
		"Task progress — the owner's newest message, then everything posted since it, in order:",
		"[Owner (User)]: 挨个说出：别逗你爻光姐笑了",
		"8. pm (@pm): 了",
		"9. alma (@alma) — you: 齐了 ✅",
		"no human message is unread",
		"When the task progress above shows the owner's task complete, it is over",
	} {
		if !strings.Contains(in, want) {
			t.Fatalf("triage input lacks %q:\n%s", want, in)
		}
	}
	if strings.Contains(in, "(no human attention in view)") {
		t.Fatalf("the owner's message is in view:\n%s", in)
	}
	in = g.orch.roomTriageInput(g.ctx, g.room, alma, log[1:], log[len(log)-1:], nil, false, 9)
	if !strings.Contains(in, "(no human attention in view)") || strings.Contains(in, "Task progress") {
		t.Fatalf("no owner message in the window:\n%s", in)
	}

	rules := roomTriageInstructions("Alma")
	for _, want := range []string{"A FINISHED TASK IS OVER", "a recount or check of the result", "an agent proposing to redo / restart / run another round → actionable=false", "even right after the owner spoke", "Only the owner restarts"} {
		if !strings.Contains(rules, want) {
			t.Fatalf("triage rules lack %q:\n%s", want, rules)
		}
	}
}

func TestRoomPromptSaysTheRoomGoesQuietWhenDone(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	eph := g.orch.buildRoomPromptContext(g.ctx, g.room, alma, "", relayLog(time.Now(), "别", "逗"))
	for _, want := range []string{
		"WHEN THE TASK IS DONE, THE ROOM GOES QUIET",
		"No wrap-up or summary, no celebration",
		"no recount or check of what was posted, no critique or correction of the result, no apology",
		"Never restart, redo, extend or start another round of a task on your own — only the owner can",
		"Once the task's last item is in this list, the task is over.",
	} {
		if !strings.Contains(eph, want) {
			t.Fatalf("standing prompt lacks %q:\n%s", want, eph)
		}
	}
}

func TestRoomDeltaListsTheWholeRunSinceTheOwner(t *testing.T) {
	room := &BotRoomSummary{ThreadID: "room", Title: "All"}
	me := &BotProfile{ID: "aaa", Slug: "aaa", Name: "aaa"}
	log := relayLog(time.Now(), "别", "逗", "你", "爻")
	// aaa posted 你 (seq 4) and was shown everything up to it.
	delta, _, _ := roomDelta(room, me, log, 4, false)
	if !strings.Contains(delta, "[bbb (@bbb)]: 爻") {
		t.Fatalf("delta:\n%s", delta)
	}
	if !strings.Contains(delta, "Everything posted since the owner's newest message, in order:\n1. alma (@alma): 别\n2. designer (@designer): 逗\n3. aaa (@aaa) — you: 你\n4. bbb (@bbb): 爻") {
		t.Fatalf("delta without the numbered run:\n%s", delta)
	}
	// The delta that carries the owner's message already shows the run.
	if d, _, _ := roomDelta(room, me, log, 0, false); strings.Contains(d, "Everything posted since") {
		t.Fatalf("delta from the owner's message on repeats the run:\n%s", d)
	}
}

// ── HELD ────────────────────────────────────────────────────────────────

// A draft dropped at the HOLD ceiling was never shown the lines it was held
// for: its next wake must still read them as new, or a pending rerun finds
// an empty inbox and the member never takes part again.
func TestRoomDroppedDraftKeepsItsUnread(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	g.host.human("数数")
	g.host.say("d1", g.des.ID, g.des.Slug, "1")
	g.orch.mu.Lock()
	r := g.orch.runnerLocked(g.room.ThreadID, alma.ID)
	r.seen = 1
	r.held = roomHeldCeiling
	g.orch.mu.Unlock()
	if hold := g.orch.commitLane(g.ctx, g.host, r, g.room, alma, "1", "p:m"); hold != nil {
		t.Fatalf("past the ceiling it should drop, got a hold %+v", hold)
	}
	g.orch.mu.Lock()
	seen := r.seen
	g.orch.mu.Unlock()
	if seen != 1 {
		t.Fatalf("dropped draft moved seen to %d: Designer's 1 would never reach Alma", seen)
	}
	if un := roomUnreadSince(g.host.RoomLog(g.ctx, g.room.ThreadID, roomLogWindow), alma.ID, seen); len(un) != 1 {
		t.Fatalf("unread after the drop = %v", un)
	}

	// Under the ceiling the hold shows them, so seen moves.
	g.orch.mu.Lock()
	r.held = 0
	g.orch.mu.Unlock()
	if hold := g.orch.commitLane(g.ctx, g.host, r, g.room, alma, "1", "p:m"); hold == nil || len(hold.newer) != 1 {
		t.Fatalf("want a fresh hold for Designer's 1, got %+v", hold)
	}
	g.orch.mu.Lock()
	seen = r.seen
	g.orch.mu.Unlock()
	if seen != 2 {
		t.Fatalf("held draft: seen = %d, want 2", seen)
	}
}

// A HELD bot gives its slot up and waits before thinking again, and what
// was posted while it waited is in the HELD reply: it is not HELD again
// for it.
func TestRoomHeldRethinkWaitsAndReadsWhatCameIn(t *testing.T) {
	g := newGroupFixture(t)
	roomHeldBackoff = 40 * time.Millisecond
	var mu sync.Mutex
	n := 0
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false}`)
	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if opts.BotID != g.dev.ID {
			return "(no output)", ""
		}
		mu.Lock()
		n++
		k := n
		mu.Unlock()
		switch k {
		case 1:
			// A teammate posts while Developer writes: HELD.
			g.host.say("p1", "peer", "peer", "我先看了第一段")
			go func() {
				// …and another while Developer backs off.
				time.Sleep(10 * time.Millisecond)
				g.host.say("p2", "peer", "peer", "第二段也看了")
			}()
			time.Sleep(time.Millisecond)
			return "我来看第一段", ""
		default:
			return "第三段我看", ""
		}
	}
	g.host.mu.Unlock()

	g.owner(t, "@developer 你看下这个")
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"第三段我看"}) {
		t.Fatalf("posts = %q", got)
	}
	var dev []StartBotTurnOpts
	for _, tr := range g.turns() {
		if tr.BotID == g.dev.ID {
			dev = append(dev, tr)
		}
	}
	if len(dev) != 2 {
		t.Fatalf("developer thought %d times, want 2 (one HOLD, then through)", len(dev))
	}
	follow := dev[1].UserText
	if !strings.HasPrefix(follow, "[Room] HELD — your reply was NOT posted. 2 newer message(s)") ||
		!strings.Contains(follow, "我先看了第一段") || !strings.Contains(follow, "第二段也看了") {
		t.Fatalf("the HELD reply should carry both teammate posts:\n%s", follow)
	}
}

func TestRoomHeldWaitBacksOffAndYields(t *testing.T) {
	g := newGroupFixture(t)
	roomHeldBackoff, roomSpokenYield, roomSpokenYieldJitter, roomSpokenYieldMax = 100*time.Millisecond, time.Second, 0, 4*time.Second
	g.orch.mu.Lock()
	st := g.orch.roomStateLocked(g.room.ThreadID)
	r := g.orch.runnerLocked(g.room.ThreadID, DefaultBotID)
	other := g.orch.runnerLocked(g.room.ThreadID, g.des.ID)
	g.orch.mu.Unlock()
	for held, lo := range map[int]time.Duration{1: 100, 2: 200, 3: 300, 6: 300} {
		d := g.orch.roomHeldWait(r, held)
		if d < lo*time.Millisecond || d >= (lo+100)*time.Millisecond {
			t.Fatalf("HELD #%d waits %s, want [%dms, %dms)", held, d, lo, lo+100)
		}
	}
	// Alma has spoken; Designer, who has not, is thinking: Alma waits longer.
	g.orch.mu.Lock()
	st.spoke = map[string]int{DefaultBotID: 1}
	other.busy = true
	g.orch.mu.Unlock()
	if d := g.orch.roomHeldWait(r, 1); d < 1100*time.Millisecond {
		t.Fatalf("a spoken member held while an unspoken one thinks waits %s", d)
	}
	// Everyone has spoken (a small room on its second lap): no yield.
	g.orch.mu.Lock()
	st.spoke[g.des.ID] = 1
	g.orch.mu.Unlock()
	if d := g.orch.roomHeldWait(r, 1); d >= 200*time.Millisecond {
		t.Fatalf("no one left to yield to, still waits %s", d)
	}
	// As often, but Designer has been HELD three times in its turn: it goes
	// first; Alma, HELD more often still, does not wait for it.
	g.orch.mu.Lock()
	other.held = roomHeldEscalateAt
	g.orch.mu.Unlock()
	if d := g.orch.roomHeldWait(r, 1); d < 1100*time.Millisecond {
		t.Fatalf("a member HELD %d times is at work, Alma waits only %s", roomHeldEscalateAt, d)
	}
	g.orch.mu.Lock()
	r.held = roomHeldEscalateAt + 1
	g.orch.mu.Unlock()
	if d := g.orch.roomHeldWait(r, 1); d >= 200*time.Millisecond {
		t.Fatalf("Alma was HELD more often, still waits %s", d)
	}
	g.orch.mu.Lock()
	other.busy, other.held, r.held = false, 0, 0
	g.orch.mu.Unlock()
}

// HELD bots rethink one after another: one that ranks with a teammate in a
// model call waits for it, then claims the next call itself; a bot that
// goes before it does not wait; and nobody waits past roomSpokenYieldMax.
func TestRoomHeldRethinksOneAtATime(t *testing.T) {
	g := newGroupFixture(t)
	roomHeldBackoff, roomSpokenYield, roomSpokenYieldJitter = time.Millisecond, 0, 0
	roomSpokenYieldMax, roomSpokenDeferPoll = 300*time.Millisecond, 2*time.Millisecond
	g.orch.mu.Lock()
	st := g.orch.roomStateLocked(g.room.ThreadID)
	a := g.orch.runnerLocked(g.room.ThreadID, DefaultBotID)
	d := g.orch.runnerLocked(g.room.ThreadID, g.des.ID)
	g.orch.mu.Unlock()
	pause := func(r *roomRunner) time.Duration {
		t.Helper()
		start := time.Now()
		if err := g.orch.roomHeldPause(g.ctx, r, 1); err != nil {
			t.Fatal(err)
		}
		g.orch.mu.Lock()
		claimed := r.inCall
		g.orch.mu.Unlock()
		if !claimed {
			t.Fatal("the pause did not claim the next call")
		}
		return time.Since(start)
	}

	g.orch.setInCall(d, true)
	time.AfterFunc(60*time.Millisecond, func() { g.orch.setInCall(d, false) })
	if el := pause(a); el < 60*time.Millisecond || el >= 250*time.Millisecond {
		t.Fatalf("Alma rethought %s after the HOLD; Designer's call ended at 60ms", el)
	}
	// Alma has the call now: Designer, HELD too, waits for it.
	time.AfterFunc(40*time.Millisecond, func() { g.orch.setInCall(a, false) })
	if el := pause(d); el < 40*time.Millisecond || el >= 250*time.Millisecond {
		t.Fatalf("Designer rethought %s after the HOLD; Alma's call ended at 40ms", el)
	}
	// Designer has spoken and Alma has not: Alma goes first, no wait.
	g.orch.mu.Lock()
	st.spoke = map[string]int{g.des.ID: 1}
	a.inCall, d.inCall = false, true
	g.orch.mu.Unlock()
	if el := pause(a); el >= 30*time.Millisecond {
		t.Fatalf("unspoken Alma waited %s for spoken Designer", el)
	}
	// Designer's call never ends: Alma goes at the cap.
	g.orch.mu.Lock()
	st.spoke = nil
	a.inCall = false
	g.orch.mu.Unlock()
	if el := pause(a); el < 300*time.Millisecond || el >= 600*time.Millisecond {
		t.Fatalf("Alma rethought %s after the HOLD, want the 300ms cap", el)
	}
	g.orch.mu.Lock()
	a.inCall, d.inCall = false, false
	g.orch.mu.Unlock()
}

// ── Fairness ────────────────────────────────────────────────────────────

// A member that already spoke, woken while one that has not is at work,
// lets that one go first: it runs once the other is done, or after
// roomSpokenYieldMax at most, and at the debounce when no one has spoken
// less.
func TestRoomSpokenMemberLetsTheOthersGoFirst(t *testing.T) {
	g := newGroupFixture(t)
	roomSpokenYield, roomSpokenYieldJitter = 100*time.Millisecond, 0
	roomSpokenYieldStep, roomSpokenYieldMax = 10*time.Millisecond, 400*time.Millisecond
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true}`)
	g.host.turnFn = func(StartBotTurnOpts, <-chan struct{}) (string, string) { return "(no output)", "" }
	g.host.mu.Unlock()
	g.host.human("接龙")
	g.host.say("a1", DefaultBotID, "alma", "别")

	g.orch.mu.Lock()
	st := g.orch.roomStateLocked(g.room.ThreadID)
	st.spoke = map[string]int{DefaultBotID: 1}
	des := g.orch.runnerLocked(g.room.ThreadID, g.des.ID)
	des.busy = true // Designer, who has not spoken, is thinking
	g.orch.mu.Unlock()
	setBusy := func(v bool) {
		g.orch.mu.Lock()
		des.busy = v
		g.orch.mu.Unlock()
	}
	almaRan := func(after int) func() bool {
		return func() bool {
			n := 0
			for _, tr := range g.turns() {
				if tr.BotID == DefaultBotID {
					n++
				}
			}
			return n > after
		}
	}

	// Designer stays busy: Alma waits the whole roomSpokenYieldMax.
	start := time.Now()
	g.orch.wakeRunner(g.room.ThreadID, DefaultBotID)
	waitForCondition(t, 3*time.Second, almaRan(0))
	if d := time.Since(start); d < 400*time.Millisecond {
		t.Fatalf("spoken Alma ran after %s, while Designer was still at work", d)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		r := g.orch.rooms[g.room.ThreadID].runners[DefaultBotID]
		return !r.busy && r.timer == nil
	})

	// Designer finishes 150ms in, after the first yield: Alma runs soon
	// after, not at the cap.
	g.host.say("a2", g.dev.ID, g.dev.Slug, "逗")
	start = time.Now()
	g.orch.wakeRunner(g.room.ThreadID, DefaultBotID)
	time.AfterFunc(150*time.Millisecond, func() { setBusy(false) })
	waitForCondition(t, 3*time.Second, almaRan(1))
	if d := time.Since(start); d < 150*time.Millisecond || d >= 320*time.Millisecond {
		t.Fatalf("Alma ran %s after the wake; Designer was done at 150ms", d)
	}

	// Everyone has spoken as often: a wake runs at the debounce.
	g.settle(t)
	g.orch.mu.Lock()
	st.spoke[g.des.ID] = 1
	st.spoke[g.dev.ID] = 1
	g.orch.mu.Unlock()
	setBusy(true)
	defer setBusy(false)
	g.host.say("d1", g.des.ID, g.des.Slug, "你")
	start = time.Now()
	g.orch.wakeRunner(g.room.ThreadID, DefaultBotID)
	waitForCondition(t, 2*time.Second, almaRan(2))
	if d := time.Since(start); d >= 90*time.Millisecond {
		t.Fatalf("no one has spoken less, but Alma waited %s", d)
	}
}

// A spoken member's finished draft waits while one that has not spoken is
// at work: when that one posts first, the draft is HELD against it; when
// it never finishes, the draft goes out after roomSpokenYieldMax.
func TestRoomSpokenDraftWaitsForTheOthers(t *testing.T) {
	g := newGroupFixture(t)
	roomSpokenYield, roomSpokenYieldJitter = 0, 0
	roomSpokenYieldMax, roomSpokenDeferPoll = 200*time.Millisecond, 2*time.Millisecond
	var mu sync.Mutex
	var drafted time.Time
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true}`)
	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if opts.BotID != DefaultBotID {
			return "(no output)", ""
		}
		mu.Lock()
		defer mu.Unlock()
		if drafted.IsZero() {
			drafted = time.Now()
			return "逗", ""
		}
		return "你", ""
	}
	g.host.mu.Unlock()
	g.host.human("接龙")
	g.host.say("a1", DefaultBotID, "alma", "别")
	g.orch.mu.Lock()
	st := g.orch.roomStateLocked(g.room.ThreadID)
	st.spoke = map[string]int{DefaultBotID: 1}
	des := g.orch.runnerLocked(g.room.ThreadID, g.des.ID)
	des.busy = true // Designer, who has not spoken, is thinking
	g.orch.mu.Unlock()

	g.orch.wakeRunner(g.room.ThreadID, DefaultBotID)
	waitForCondition(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return !drafted.IsZero()
	})
	time.Sleep(40 * time.Millisecond)
	if got := postTexts(g.posts()); len(got) != 0 {
		t.Fatalf("Alma's draft went out while Designer was at work: %q", got)
	}
	// Designer posts 逗 first.
	g.host.say("d1", g.des.ID, g.des.Slug, "逗")
	g.orch.mu.Lock()
	st.spoke[g.des.ID]++
	st.posts++
	des.busy = false
	g.orch.mu.Unlock()
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"你"}) {
		t.Fatalf("posts = %q, want Alma's 你 after Designer's 逗", got)
	}
	var alma []StartBotTurnOpts
	for _, tr := range g.turns() {
		if tr.BotID == DefaultBotID {
			alma = append(alma, tr)
		}
	}
	if len(alma) != 2 || !strings.HasPrefix(alma[1].UserText, "[Room] HELD — your reply was NOT posted. 1 newer message(s)") || !strings.Contains(alma[1].UserText, "逗") {
		t.Fatalf("Alma's stale 逗 should have been HELD against Designer's: %d turns, %+v", len(alma), alma)
	}

	// Developer, who has not spoken either, never finishes: Alma's next
	// draft goes out after the cap all the same.
	dev := (*roomRunner)(nil)
	g.orch.mu.Lock()
	dev = g.orch.runnerLocked(g.room.ThreadID, g.dev.ID)
	dev.busy = true
	g.orch.mu.Unlock()
	defer func() {
		g.orch.mu.Lock()
		dev.busy = false
		g.orch.mu.Unlock()
	}()
	g.host.mu.Lock()
	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if opts.BotID != DefaultBotID {
			return "(no output)", ""
		}
		return "爻", ""
	}
	g.host.mu.Unlock()
	g.host.say("d2", g.des.ID, g.des.Slug, "光?")
	start := time.Now()
	g.orch.wakeRunner(g.room.ThreadID, DefaultBotID)
	waitForCondition(t, 3*time.Second, func() bool { return len(g.posts()) == 2 })
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Fatalf("Alma's draft went out %s after the wake, before the cap, while Developer was at work", d)
	}
}

// ── The whole room ──────────────────────────────────────────────────────

// bigRoom makes a room of n members (Alma, Designer, Developer and more),
// the first disabled of them switched off.
func bigRoom(t *testing.T, g *groupFixture, n, disabled int) []string {
	t.Helper()
	ids := []string{DefaultBotID, g.des.ID, g.dev.ID}
	for i := 0; len(ids) < n; i++ {
		slug := strings.Repeat(string(rune('a'+i)), 3)
		b, err := g.orch.Registry.CreateBot(g.ctx, CreateBotInput{Name: slug, Slug: slug, Description: "teammate " + slug})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
	}
	room, err := g.orch.CreateRoom(g.ctx, CreateRoomInput{MemberBotIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	g.room = room
	off := false
	for _, id := range ids[len(ids)-disabled:] {
		if _, err := g.orch.Registry.UpdateBot(g.ctx, id, UpdateBotInput{Enabled: &off}); err != nil {
			t.Fatal(err)
		}
	}
	return ids[:len(ids)-disabled]
}

// realisticTiming is the room's real timing scaled down 25×: a 500ms wake
// debounce is 20ms, a model reply of about 1–3s is 40–120ms.
func realisticTiming(o *Orchestrator) {
	const x = roomTestScale
	roomWakeDebounce = 20 * time.Millisecond * x
	roomHeldBackoff = 12 * time.Millisecond * x
	roomSpokenYield, roomSpokenYieldJitter = 40*time.Millisecond*x, 40*time.Millisecond*x
	roomSpokenYieldStep, roomSpokenYieldMax, roomSpokenDeferPoll = 20*time.Millisecond*x, 160*time.Millisecond*x, 4*time.Millisecond*x
	roomSpokenYieldLimit = 600 * time.Millisecond * x
	o.pacer = newAdaptivePacer(20*time.Millisecond*x, 320*time.Millisecond*x)
}

// thinkTimes gives each member its own speed (some are always slower, as
// a longer role or a slower model makes them) with ±35% per reply.
func thinkTimes(ids []string, seed uint64) func(string) time.Duration {
	rng := rand.New(rand.NewPCG(seed, seed*7+1))
	base := map[string]time.Duration{}
	for i, id := range ids {
		base[id] = (40*time.Millisecond + time.Duration(i)*80*time.Millisecond/time.Duration(len(ids))) * roomTestScale
	}
	var mu sync.Mutex
	return func(id string) time.Duration {
		mu.Lock()
		defer mu.Unlock()
		b := base[id]
		return b + time.Duration((rng.Float64()*0.7-0.35)*float64(b))
	}
}

// itemBot answers a one-item-at-a-time task from what it was SHOWN when the
// turn began (its deltas and HELD replies, as a model reads its prompt):
// the item after the highest one seen, or silence once all are posted.
func itemBot(f *fakeHost, items []string, think func(string) time.Duration) func(StartBotTurnOpts, <-chan struct{}) (string, string) {
	return func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		f.mu.Lock()
		texts := append([]string(nil), f.laneTexts[opts.ThreadID]...)
		next := 0
		for _, p := range f.posted {
			if p.botID == opts.BotID {
				if i := slices.Index(items, p.text); i >= next {
					next = i + 1
				}
			}
		}
		f.mu.Unlock()
		for _, s := range texts {
			for _, line := range strings.Split(s, "\n") {
				if i := strings.LastIndex(line, "]: "); i >= 0 && !strings.Contains(line, "Owner") {
					if j := slices.Index(items, strings.TrimSpace(line[i+3:])); j >= next {
						next = j + 1
					}
				}
			}
		}
		select {
		case <-time.After(think(opts.BotID)):
		case <-stop:
			return "", ""
		}
		if next >= len(items) {
			return "(no output)", ""
		}
		return items[next], ""
	}
}

// roomLogTap collects the [Room] log lines while a test runs.
type roomLogTap struct {
	mu    sync.Mutex
	lines []string
}

func (w *roomLogTap) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.lines = append(w.lines, strings.Split(strings.TrimSpace(string(p)), "\n")...)
	w.mu.Unlock()
	if os.Getenv("ROOM_TRACE") != "" {
		return os.Stderr.Write(p)
	}
	return len(p), nil
}

func (w *roomLogTap) count(sub string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, l := range w.lines {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

func (w *roomLogTap) maxHeld() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, l := range w.lines {
		var k int
		if i := strings.Index(l, ": HELD #"); i >= 0 {
			if _, err := fmt.Sscanf(l[i+len(": HELD #"):], "%d", &k); err == nil {
				n = max(n, k)
			}
		}
	}
	return n
}

func tapRoomLog(t *testing.T) *roomLogTap {
	tap := &roomLogTap{}
	prev, flags := stdlog.Writer(), stdlog.Flags()
	stdlog.SetOutput(tap)
	t.Cleanup(func() { stdlog.SetOutput(prev); stdlog.SetFlags(flags) })
	return tap
}

func (g *groupFixture) settleWithin(t *testing.T, d time.Duration) {
	t.Helper()
	quiet := func() bool {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		st := g.orch.rooms[g.room.ThreadID]
		if st == nil {
			return true
		}
		for _, r := range st.runners {
			if r.busy || r.pending || r.timer != nil {
				return false
			}
		}
		return true
	}
	deadline := time.Now().Add(d)
	for calm := 0; calm < 10; {
		if time.Now().After(deadline) {
			t.Fatalf("room never settled; posts so far: %q", postTexts(g.posts()))
		}
		if quiet() {
			calm++
		} else {
			calm = 0
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type roomRun struct {
	posters []string
	held    int // HOLDs in the run
	maxHeld int // the most HOLDs one turn took
}

// runItemTask runs one owner task in a fresh room of n members (disabled
// of them away) and checks what every run must hold: each item exactly
// once and in order, every draft either posted or quiet (none dropped at
// the HOLD ceiling, the loop cap never hit), and nothing after the last
// item.
func runItemTask(t *testing.T, n, disabled int, seed uint64, task string, items []string, pool1 bool) roomRun {
	t.Helper()
	tap := tapRoomLog(t)
	g := newGroupFixture(t)
	if pool1 {
		g.host.db.SetMaxOpenConns(1)
	}
	ids := bigRoom(t, g, n, disabled)
	realisticTiming(g.orch)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true, "reason": "the owner's task is still going"}`)
	g.host.turnFn = itemBot(g.host, items, thinkTimes(ids, seed))
	g.host.mu.Unlock()

	g.owner(t, task)
	g.settleWithin(t, 30*time.Second)
	ps := g.posts()
	if got := postTexts(ps); !slices.Equal(got, items) {
		t.Fatalf("seed %d: posts = %q, want %q", seed, got, items)
	}
	if k := tap.count("draft dropped"); k != 0 {
		t.Fatalf("seed %d: %d draft(s) dropped (HOLD ceiling or loop cap)", seed, k)
	}
	if k := tap.count("loop-cap"); k != 0 {
		t.Fatalf("seed %d: the loop cap stopped the room %d time(s)", seed, k)
	}
	run := roomRun{held: tap.count(": HELD #"), maxHeld: tap.maxHeld()}
	slugs := map[string]string{}
	for _, id := range ids {
		b, _ := g.orch.Registry.GetBot(g.ctx, id)
		slugs[id] = b.Slug
	}
	for _, p := range ps {
		run.posters = append(run.posters, slugs[p.botID])
	}
	return run
}

func checkRuns(t *testing.T, runs []roomRun, items, members, minDistinct int) {
	t.Helper()
	orders := map[string]bool{}
	held := 0
	for i, r := range runs {
		distinct := map[string]bool{}
		for _, p := range r.posters {
			distinct[p] = true
		}
		t.Logf("run %d: %s (HELD %d, at most #%d in a turn)", i, strings.Join(r.posters, " → "), r.held, r.maxHeld)
		if r.maxHeld > 3 {
			t.Errorf("run %d: a turn was HELD %d times", i, r.maxHeld)
		}
		if len(distinct) < minDistinct {
			t.Errorf("run %d: only %d of %d members took part: %v", i, len(distinct), members, r.posters)
		}
		orders[strings.Join(r.posters, ",")] = true
		held += r.held
	}
	if len(runs) > 2 && len(orders) < 2 {
		t.Errorf("every run had the same speaking order: a fixed rotation")
	}
	// Everyone starts on the first item at once, so a few HOLDs are how the
	// room settles who goes; a storm is many per item. (With the backoff
	// but HELD members still rethinking at once, 8 members made about 3
	// per item here, up to #6 a turn.)
	if per := float64(held) / float64(len(runs)*items); per > 1.5 {
		t.Errorf("%.1f HOLDs per item across %d runs: a HELD storm", per, len(runs))
	}
}

var relayItems = strings.Split("别 逗 你 爻 光 姐 笑 了", " ")

func TestRoomEightMemberRelay(t *testing.T) {
	var runs []roomRun
	for seed := uint64(1); seed <= 5; seed++ {
		runs = append(runs, runItemTask(t, 8, 0, seed, "挨个说出：别逗你爻光姐笑了 这句话的每一个字，要求必须按照顺序一个个说出来", relayItems, false))
	}
	checkRuns(t, runs, len(relayItems), 8, 6)
}

func TestRoomEightMemberCountToTen(t *testing.T) {
	items := strings.Split("1 2 3 4 5 6 7 8 9 10", " ")
	var runs []roomRun
	for seed := uint64(11); seed <= 14; seed++ {
		runs = append(runs, runItemTask(t, 8, 0, seed, "从 1 数到 10，每人报一个", items, seed%2 == 0))
	}
	checkRuns(t, runs, len(items), 8, 7)
}

// Three members, eight characters: they lap, and finish.
func TestRoomSmallRoomLapsToTheEnd(t *testing.T) {
	var runs []roomRun
	sameOrder := func() bool {
		for _, r := range runs {
			if !slices.Equal(r.posters, runs[0].posters) {
				return false
			}
		}
		return true
	}
	// Three members can fall into one order by chance in a few runs, so
	// more seeds are tried before it is called a fixed rotation.
	for seed := uint64(21); seed <= 23 || seed <= 28 && sameOrder(); seed++ {
		runs = append(runs, runItemTask(t, 3, 0, seed, "挨个说出：别逗你爻光姐笑了 这句话的每一个字", relayItems, false))
	}
	checkRuns(t, runs, len(relayItems), 3, 3)
}

// Eight members, three away: the five here cover the relay.
func TestRoomAbsentMembersStillFinishTheRelay(t *testing.T) {
	var runs []roomRun
	for seed := uint64(31); seed <= 33; seed++ {
		runs = append(runs, runItemTask(t, 8, 3, seed, "挨个说出：别逗你爻光姐笑了 这句话的每一个字", relayItems, seed == 32))
	}
	checkRuns(t, runs, len(relayItems), 5, 5)
}

// A room post names the model the turn ended on, which a backup model may
// have changed, and the one it was asked with when the end does not say.
func TestRoomPostNamesItsModel(t *testing.T) {
	g := newGroupFixture(t)
	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if opts.BotID == g.des.ID {
			return "here", ""
		}
		return "", ""
	}
	g.owner(t, "@designer are you there?")
	if !roomsIdle(g.orch, 5*time.Second) {
		t.Fatal("the room never settled")
	}
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	if len(g.host.posted) != 1 || g.host.posted[0].model != "p:m" {
		t.Fatalf("posted %+v", g.host.posted)
	}
	if got := (laneOutcome{}).model("a:asked"); got != "a:asked" {
		t.Fatalf("an end that says nothing: %q", got)
	}
}
