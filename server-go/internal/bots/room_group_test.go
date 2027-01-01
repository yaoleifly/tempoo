package bots

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// fastRoomTiming shrinks the room's waits so a test runs in milliseconds.
func fastRoomTiming(t *testing.T, o *Orchestrator) {
	t.Helper()
	d, bw, pw, tt, rt := roomWakeDebounce, roomLaneBusyWait, roomPreemptWait, roomTriageTimeout, roomRouteTimeout
	hb, sy, sj, ss, sm, sp, sl := roomHeldBackoff, roomSpokenYield, roomSpokenYieldJitter, roomSpokenYieldStep, roomSpokenYieldMax, roomSpokenDeferPoll, roomSpokenYieldLimit
	roomWakeDebounce, roomLaneBusyWait, roomPreemptWait = 5*time.Millisecond, time.Second, time.Second
	roomTriageTimeout, roomRouteTimeout = time.Second, time.Second
	roomHeldBackoff, roomSpokenYield, roomSpokenYieldJitter = time.Millisecond, 2*time.Millisecond, 2*time.Millisecond
	roomSpokenYieldStep, roomSpokenYieldMax, roomSpokenDeferPoll = time.Millisecond, 8*time.Millisecond, time.Millisecond
	roomSpokenYieldLimit = time.Second
	rw, rp, li, fr := roomRestartWithin, roomRoutedPoll, roomLaneIdle, roomFailedRetry
	roomRoutedPoll, roomFailedRetry = time.Millisecond, 5*time.Millisecond
	lp, lsa, lag, lse, lr, lrc := roomLanePoll, roomLaneStopAfter, roomLaneStopAgain, roomLaneSettle, roomLaneRetry, roomLaneRetryCap
	roomLanePoll, roomLaneStopAfter, roomLaneStopAgain, roomLaneSettle = 2*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond, 10*time.Millisecond
	roomLaneRetry, roomLaneRetryCap = 10*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() {
		// The bots still running read these: stop them and wait until they
		// are gone before putting the timing back.
		o.mu.Lock()
		var ids []string
		for id := range o.rooms {
			ids = append(ids, id)
		}
		o.mu.Unlock()
		for _, id := range ids {
			o.StopRoom(id)
		}
		if !roomsIdle(o, 5*time.Second) {
			t.Errorf("room bots still running after the test")
		}
		roomWakeDebounce, roomLaneBusyWait, roomPreemptWait, roomTriageTimeout, roomRouteTimeout = d, bw, pw, tt, rt
		roomHeldBackoff, roomSpokenYield, roomSpokenYieldJitter, roomSpokenYieldStep, roomSpokenYieldMax, roomSpokenDeferPoll = hb, sy, sj, ss, sm, sp
		roomSpokenYieldLimit = sl
		roomRestartWithin, roomRoutedPoll, roomLaneIdle, roomFailedRetry = rw, rp, li, fr
		roomLanePoll, roomLaneStopAfter, roomLaneStopAgain, roomLaneSettle, roomLaneRetry, roomLaneRetryCap = lp, lsa, lag, lse, lr, lrc
	})
	o.pacer = newAdaptivePacer(time.Millisecond, 8*time.Millisecond)
}

// roomsIdle waits until no member of any room is waiting, triaging or
// thinking.
func roomsIdle(o *Orchestrator, within time.Duration) bool {
	idle := func() bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, st := range o.rooms {
			for _, r := range st.runners {
				if r.busy || r.timer != nil {
					return false
				}
			}
		}
		return true
	}
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if idle() {
			return true
		}
	}
	return idle()
}

func TestGroupRoomTitle(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"Iris"}, "Iris"},
		{[]string{"Iris", "Bram"}, "Iris & Bram"},
		{[]string{"Iris", "Bram", "Nova"}, "Iris, Bram & Nova"},
		{[]string{"Iris", "Bram", "Nova", "Kai"}, "Iris, Bram & 2 more"},
		{[]string{" ", "Iris", "Bram"}, "Iris & Bram"},
	}
	for _, c := range cases {
		if got := GroupRoomTitle(c.in); got != c.want {
			t.Errorf("GroupRoomTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseRoomTriage(t *testing.T) {
	if tr := parseRoomTriage(`sure: {"actionable": true, "reason": "asked", "promptNote": "answer the API question"}`); tr == nil || !tr.Actionable || tr.PromptNote != "answer the API question" {
		t.Fatalf("parse actionable = %+v", tr)
	}
	if tr := parseRoomTriage(`{"actionable": false, "reason": "ack"}`); tr == nil || tr.Actionable {
		t.Fatalf("parse not actionable = %+v", tr)
	}
	for _, raw := range []string{"", "yes", `{"reason":"x"}`, `{"actionable":"yes"}`} {
		if tr := parseRoomTriage(raw); tr != nil {
			t.Fatalf("parseRoomTriage(%q) = %+v, want nil", raw, tr)
		}
	}
}

type groupFixture struct {
	ctx  context.Context
	orch *Orchestrator
	host *fakeHost
	room *BotRoomSummary
	des  *BotProfile
	dev  *BotProfile
}

func newGroupFixture(t *testing.T) *groupFixture {
	t.Helper()
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "")
	des, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := reg.CreateBotFromTemplate(ctx, "developer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{db: db, msgTexts: map[string]string{}}
	orch := NewOrchestrator(reg)
	host.orch = orch
	fastRoomTiming(t, orch)
	orch.Attach(host)
	room, err := orch.CreateRoom(ctx, CreateRoomInput{MemberBotIDs: []string{DefaultBotID, des.ID, dev.ID}})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	t.Cleanup(func() { orch.cancelRoomLanes(room.ThreadID) })
	return &groupFixture{ctx: ctx, orch: orch, host: host, room: room, des: des, dev: dev}
}

// started is the bot of every turn started, in order.
func (g *groupFixture) started() []string {
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	out := make([]string, len(g.host.startedTurns))
	for i, s := range g.host.startedTurns {
		out[i] = s.BotID
	}
	return out
}

func (g *groupFixture) turns() []StartBotTurnOpts {
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	return append([]StartBotTurnOpts(nil), g.host.startedTurns...)
}

func (g *groupFixture) waitTurns(t *testing.T, n int) []string {
	t.Helper()
	waitForCondition(t, 2*time.Second, func() bool { return len(g.started()) >= n })
	return g.started()
}

// owner posts text as the owner and hands it to the room.
func (g *groupFixture) owner(t *testing.T, text string) {
	t.Helper()
	g.host.human(text)
	if err := g.orch.OnUserMessage(g.ctx, g.room.ThreadID, "", text); err != nil {
		t.Fatal(err)
	}
}

// posts is what the bots posted to the room, in order.
func (g *groupFixture) posts() []postedMsg {
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	var out []postedMsg
	for _, p := range g.host.posted {
		if p.threadID == g.room.ThreadID && p.source == "bot-room" {
			out = append(out, p)
		}
	}
	return out
}

func postTexts(ps []postedMsg) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.text
	}
	return out
}

func (g *groupFixture) thinking() []string {
	r, _ := g.orch.GetRoom(g.ctx, g.room.ThreadID)
	if r == nil {
		return nil
	}
	return r.Runtime.ThinkingBotIDs
}

// settle waits until no bot is thinking or due to run, and stays so.
func (g *groupFixture) settle(t *testing.T) {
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
	deadline := time.Now().Add(5 * time.Second)
	for calm := 0; calm < 5; {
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

func (g *groupFixture) slugOf(botID string) string {
	switch botID {
	case g.des.ID:
		return g.des.Slug
	case g.dev.ID:
		return g.dev.Slug
	}
	return "alma"
}

// gateFn answers the router with route and every triage with triage.
func gateFn(route, triage string) func(prompt, model string) string {
	return func(prompt, _ string) string {
		if strings.HasPrefix(prompt, "Named agents:") {
			return route
		}
		return triage
	}
}

// counter is a bot that counts: it posts the number after the highest it
// was shown (or posted itself), and stays silent past target.
func counter(f *fakeHost, target int, delay func(botID string) time.Duration) func(StartBotTurnOpts, <-chan struct{}) (string, string) {
	return func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if d := delay(opts.BotID); d > 0 {
			select {
			case <-time.After(d):
			case <-stop:
				return "", ""
			}
		}
		f.mu.Lock()
		texts := append([]string(nil), f.laneTexts[opts.ThreadID]...)
		hi := 0
		for _, p := range f.posted {
			if p.botID == opts.BotID {
				if n, err := strconv.Atoi(p.text); err == nil {
					hi = max(hi, n)
				}
			}
		}
		f.mu.Unlock()
		for _, t := range texts {
			for _, line := range strings.Split(t, "\n") {
				if i := strings.LastIndex(line, "]: "); i >= 0 {
					if n, err := strconv.Atoi(strings.TrimSpace(line[i+3:])); err == nil {
						hi = max(hi, n)
					}
				}
			}
		}
		if hi >= target {
			return "(no output)", ""
		}
		return strconv.Itoa(hi + 1), ""
	}
}

func TestCreateRoomIsGroupWithAutoTitle(t *testing.T) {
	g := newGroupFixture(t)
	if g.room.Mode != "group" {
		t.Fatalf("mode = %q, want group", g.room.Mode)
	}
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	// Named in the order the members were picked.
	names := []string{alma.Name, g.des.Name, g.dev.Name}
	if want := GroupRoomTitle(names); g.room.Title != want || !strings.Contains(g.room.Title, ", ") || !strings.Contains(g.room.Title, " & ") {
		t.Fatalf("title = %q, want %q", g.room.Title, want)
	}
}

func TestRoomRestates(t *testing.T) {
	alma := "别 逗 你 爻 光 姐 笑 了\n\n还真按顺序来了 😄"
	for _, c := range []struct {
		peer, reply string
		want        bool
	}{
		{alma, "别、逗、你、爻、光、姐、笑、了——这样对吗？😄", true},
		{alma, "逗", false},
		{"别", "逗", false},
		{"We should ship the waitlist page first, then the teaser.", "Agreed on the waitlist. I'd add a referral bonus so people share it.", false},
		{"Tagline: Ship calm software.", "How about: Ship calm software, sleep well.", true},
	} {
		if got := roomRestates(c.peer, c.reply); got != c.want {
			t.Errorf("roomRestates(%q, %q) = %v, want %v", c.peer, c.reply, got, c.want)
		}
	}
}

// The live case: Designer's whole-sentence reply after Alma's is dropped.
func TestRoomRepeatsDropsRestatedRelay(t *testing.T) {
	log := []RoomLine{
		{ID: "h", Kind: "human", Text: "挨个说出：别逗你爻光姐笑了"},
		{ID: "a", Kind: "bot", BotID: "alma", Text: "别 逗 你 爻 光 姐 笑 了\n\n还真按顺序来了 😄"},
		{ID: "d", Kind: "bot", BotID: "designer", Text: "别、逗、你、爻、光、姐、笑、了——这样对吗？😄"},
	}
	if got := roomRepeats(log, "designer", "d", log[2].Text); got != "a" {
		t.Fatalf("roomRepeats = %q, want a", got)
	}
}

// A group chat has no lead, in new rooms and in ones 0.4.2855 made.
func TestGroupRoomHasNoLead(t *testing.T) {
	g := newGroupFixture(t)
	if g.room.LeadBotID != nil {
		t.Fatalf("lead = %v, want none", *g.room.LeadBotID)
	}
	for _, m := range g.room.Members {
		if m.Role != "member" {
			t.Fatalf("%s role = %q, want member", m.Slug, m.Role)
		}
	}
	// Asking for a lead in a group room still makes a member.
	room, err := g.orch.AddMember(g.ctx, g.room.ThreadID, g.des.ID, "lead")
	if err != nil {
		t.Fatal(err)
	}
	if room.LeadBotID != nil {
		t.Fatalf("AddMember lead set lead_bot_id %v", *room.LeadBotID)
	}
	// A room saved with a lead by 0.4.2855 loses it on the next start.
	db, _ := g.orch.Registry.db(g.ctx)
	_, _ = db.Exec(`UPDATE bot_rooms SET lead_bot_id = ? WHERE thread_id = ?`, DefaultBotID, g.room.ThreadID)
	_, _ = db.Exec(`UPDATE bot_room_members SET role = 'lead' WHERE room_thread_id = ? AND bot_id = ?`, g.room.ThreadID, DefaultBotID)
	if err := EnsureTables(g.ctx, db); err != nil {
		t.Fatal(err)
	}
	room, _ = g.orch.GetRoom(g.ctx, g.room.ThreadID)
	if room.LeadBotID != nil {
		t.Fatal("migration kept the lead")
	}
	for _, m := range room.Members {
		if m.Role == "lead" {
			t.Fatalf("migration kept %s as lead", m.Slug)
		}
	}
}

func TestRoomSinceOwnerMarksOwnPostsAndSkipsSystem(t *testing.T) {
	log := []RoomLine{
		{ID: "h0", Kind: "human", Text: "old"},
		{ID: "b0", Kind: "bot", BotID: "x", Name: "X", Slug: "x", Text: "old step"},
		{ID: "h1", Kind: "human", Text: "go"},
		{ID: "b1", Kind: "bot", BotID: "me", Name: "Me", Slug: "me", Text: "a\n b"},
		{ID: "s1", Kind: "system", Text: "Me skipped"},
		{ID: "b2", Kind: "bot", BotID: "x", Name: "X", Slug: "x", Text: "c"},
	}
	got := roomSinceOwner(log, "me")
	for _, want := range []string{"1. Me (@me) — you: a b", "2. X (@x): c"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "old step") || strings.Contains(got, "skipped") {
		t.Fatalf("lists an earlier round or a system line:\n%s", got)
	}
	if roomSinceOwner(log[1:2], "me") != "" {
		t.Fatal("a window without the owner got a block")
	}
}

func TestRoomForwardsImagesToEveryLane(t *testing.T) {
	g := newGroupFixture(t)
	g.host.turnFn = func(StartBotTurnOpts, <-chan struct{}) (string, string) { return "(no output)", "" }
	for i, caption := range []string{"look at this", ""} {
		image := jsonx.NewObject()
		image.Set("type", "file")
		image.Set("mediaType", "image/png")
		image.Set("url", fmt.Sprintf("http://localhost:23001/api/gallery/cache/%d.png", i))
		g.host.human(cmpOr(caption, "[attachment]"))
		g.host.mu.Lock()
		g.host.log[len(g.host.log)-1].FileParts = []any{image}
		g.host.mu.Unlock()
		if err := g.orch.OnUserMessage(g.ctx, g.room.ThreadID, "", caption); err != nil {
			t.Fatal(err)
		}
		g.waitTurns(t, 3*(i+1))
		g.settle(t)
		for _, turn := range g.turns()[3*i:] {
			if !strings.Contains(turn.UserText, cmpOr(caption, "[attachment]")) || len(turn.FileParts) != 1 || turn.FileParts[0] != image {
				t.Fatalf("%s got %q with files %v", turn.BotID, turn.UserText, turn.FileParts)
			}
		}
	}
}

// yetone, 6-bot room, 2026-12-23: "为什么每次消息顺序都是一样的？你不会用了轮询吧？"
// Every member wakes on the owner's message at once, each in its own lane,
// with nobody's turn waiting for another's.
func TestRoomWakesEveryMemberAtOnce(t *testing.T) {
	g := newGroupFixture(t)
	release := make(chan struct{})
	g.host.mu.Lock()
	g.host.turnFn = func(_ StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case <-release:
		case <-stop:
		}
		return "(no output)", ""
	}
	g.host.mu.Unlock()

	g.owner(t, "大家好，今天聊聊发布计划")
	g.waitTurns(t, 3)
	turns := g.turns()
	lanes := map[string]bool{}
	for _, tr := range turns {
		if tr.ThreadID == g.room.ThreadID || tr.RoomThreadID != g.room.ThreadID {
			t.Fatalf("turn ran in %q (room %q), want its own lane of the room", tr.ThreadID, tr.RoomThreadID)
		}
		if !strings.Contains(tr.UserText, "大家好，今天聊聊发布计划") || !strings.HasPrefix(tr.UserText, "[") {
			t.Fatalf("lane message lacks the owner's words:\n%s", tr.UserText)
		}
		lanes[tr.ThreadID] = true
	}
	if len(lanes) != 3 {
		t.Fatalf("lanes = %v, want one per member", lanes)
	}
	if got := g.thinking(); len(got) != 3 {
		t.Fatalf("thinking = %v, want all three at once", got)
	}
	// Clients are told who is thinking with the change itself.
	waitForCondition(t, 2*time.Second, func() bool {
		g.host.evMu.Lock()
		defer g.host.evMu.Unlock()
		for _, e := range g.host.events {
			if m, ok := e.data.(map[string]any); ok && e.typ == "room_state_changed" && m["threadId"] == g.room.ThreadID {
				if ids, _ := m["thinkingBotIds"].([]string); len(ids) == 3 {
					return true
				}
			}
		}
		return false
	})
	g.host.mu.Lock()
	calls := g.host.smallCalls
	g.host.mu.Unlock()
	if calls != 0 {
		t.Fatalf("an owner's message to the group asked the small model %d time(s)", calls)
	}
	close(release)
	g.settle(t)
	if got := g.thinking(); len(got) != 0 {
		t.Fatalf("still thinking: %v", got)
	}
	if p := g.posts(); len(p) != 0 {
		t.Fatalf("(no output) was posted: %q", postTexts(p))
	}
}

// The order of a round is who finished thinking first, not who joined first.
func TestRoomFastestBotSpeaksFirst(t *testing.T) {
	g := newGroupFixture(t)
	delay := map[string]time.Duration{g.dev.ID: 0, g.des.ID: 40 * time.Millisecond, DefaultBotID: 80 * time.Millisecond}
	// Three different things to say: replies that share most of their
	// letters are restatements, and the commit gate drops those.
	greet := map[string]string{g.dev.ID: "build is green", g.des.ID: "the mockup is ready", DefaultBotID: "morning everyone"}
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "chatter"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if !strings.Contains(opts.UserText, "HELD") {
			select {
			case <-time.After(delay[opts.BotID]):
			case <-stop:
				return "", ""
			}
		}
		return greet[opts.BotID], ""
	}
	g.host.mu.Unlock()

	g.owner(t, "say hi")
	g.settle(t)
	got := postTexts(g.posts())
	want := []string{greet[g.dev.ID], greet[g.des.ID], greet[DefaultBotID]}
	if !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// "从 1 往上数数" in a room of three: everyone starts on 1 at once, the
// commit gate lets one through and HOLDs the rest with what they missed,
// and the count goes up one by one with no number twice and none skipped.
func TestRoomCountsUpWithNoDuplicateOrGap(t *testing.T) {
	for run := 0; run < 5; run++ {
		t.Run(strconv.Itoa(run), func(t *testing.T) {
			g := newGroupFixture(t)
			jitter := func(botID string) time.Duration {
				return time.Duration((len(botID)*7+run*13)%9) * time.Millisecond
			}
			g.host.mu.Lock()
			g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true, "reason": "count", "promptNote": "post the next number"}`)
			g.host.turnFn = counter(g.host, 8, jitter)
			g.host.mu.Unlock()

			g.owner(t, "从 1 往上数数，数到 8")
			g.settle(t)
			got := postTexts(g.posts())
			want := []string{"1", "2", "3", "4", "5", "6", "7", "8"}
			if !slices.Equal(got, want) {
				t.Fatalf("posts = %q, want %q", got, want)
			}
			held := 0
			g.host.mu.Lock()
			for _, texts := range g.host.laneTexts {
				for _, s := range texts {
					if strings.HasPrefix(s, "[Room] HELD — your reply was NOT posted.") {
						held++
					}
				}
			}
			g.host.mu.Unlock()
			if held == 0 {
				t.Fatal("three bots started on 1 at once and none was HELD")
			}
		})
	}
}

// yetone's relay, room "all": 别逗你爻光姐笑了, one character a post.
func TestRoomRelayPostsEveryCharacterOnce(t *testing.T) {
	g := newGroupFixture(t)
	phrase := []rune("别逗你爻光姐笑了")
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true, "reason": "relay"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		g.host.mu.Lock()
		texts := append([]string(nil), g.host.laneTexts[opts.ThreadID]...)
		next := 0
		for _, p := range g.host.posted {
			if p.botID == opts.BotID {
				if i := slices.Index(phrase, []rune(p.text)[0]); i >= next {
					next = i + 1
				}
			}
		}
		g.host.mu.Unlock()
		for _, s := range texts {
			for _, line := range strings.Split(s, "\n") {
				if i := strings.LastIndex(line, "]: "); i >= 0 && !strings.Contains(line, "Owner") {
					if r := []rune(strings.TrimSpace(line[i+3:])); len(r) == 1 {
						if j := slices.Index(phrase, r[0]); j >= next {
							next = j + 1
						}
					}
				}
			}
		}
		if next >= len(phrase) {
			return "(no output)", ""
		}
		return string(phrase[next]), ""
	}
	g.host.mu.Unlock()

	g.owner(t, "挨个说出：别逗你爻光姐笑了 这句话的每一个字，要求必须按照顺序一个个说出来")
	g.settle(t)
	if got := strings.Join(postTexts(g.posts()), ""); got != string(phrase) {
		t.Fatalf("relay = %q, want %q", got, string(phrase))
	}
}

// Everyone writes the same thing at once: one copy reaches the room.
func TestRoomIdenticalRepliesPostOnce(t *testing.T) {
	g := newGroupFixture(t)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "acks"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if strings.Contains(opts.UserText, "HELD — your reply repeats") {
			return "(no output)", ""
		}
		return "收到", "" // even after a freshness HOLD showed a teammate said it
	}
	g.host.mu.Unlock()

	g.owner(t, "明天十点开会，收到请回复")
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"收到"}) {
		t.Fatalf("posts = %q, want one 收到", got)
	}
	repeats := 0
	g.host.mu.Lock()
	for _, texts := range g.host.laneTexts {
		for _, s := range texts {
			if strings.HasPrefix(s, "[Room] HELD — your reply repeats a teammate's post:") {
				repeats++
			}
		}
	}
	g.host.mu.Unlock()
	if repeats != 2 {
		t.Fatalf("repeat HOLDs = %d, want one for each of the two late bots", repeats)
	}
}

// A bot the room keeps moving under is HELD, and told to stop re-deciding
// from the third HOLD on. Past the ceiling the answer the owner asked for
// goes out as it is, instead of nothing.
func TestRoomHeldBudgetConverges(t *testing.T) {
	g := newGroupFixture(t)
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
		// A teammate posts while this one is writing, every time.
		g.host.say(fmt.Sprintf("peer_%d", k), "peer", "peer", fmt.Sprintf("update %d", k))
		return fmt.Sprintf("draft %d", k), ""
	}
	g.host.mu.Unlock()

	g.owner(t, "@developer 你看下这个")
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{fmt.Sprintf("draft %d", 1+roomHeldCeiling)}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	var devTexts []string
	for _, tr := range g.turns() {
		if tr.BotID == g.dev.ID {
			devTexts = append(devTexts, tr.UserText)
		}
	}
	if len(devTexts) != 1+roomHeldCeiling {
		t.Fatalf("developer thought %d times, want %d (one turn plus a HOLD ceiling of follow-ups)", len(devTexts), 1+roomHeldCeiling)
	}
	for i, s := range devTexts[1:] {
		held := i + 1
		if !strings.HasPrefix(s, "[Room] HELD — your reply was NOT posted.") {
			t.Fatalf("follow-up %d is not a HOLD:\n%s", held, s)
		}
		if esc := strings.Contains(s, "This is HELD #"); esc != (held >= roomHeldEscalateAt) {
			t.Fatalf("HOLD #%d escalation = %v:\n%s", held, esc, s)
		}
	}
}

// "@developer 你看下" is for Developer: the router says so and the others
// stay asleep, even after Developer answers.
func TestRoomNamedBotAloneAnswers(t *testing.T) {
	g := newGroupFixture(t)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false, "reason": "addressed to developer"}`)
	g.host.turnFn = func(StartBotTurnOpts, <-chan struct{}) (string, string) { return "看了，没问题", "" }
	g.host.mu.Unlock()

	g.owner(t, "@developer 你看下这个报错")
	g.settle(t)
	for _, b := range g.started() {
		if b != g.dev.ID {
			t.Fatalf("turns = %v, want Developer's only", g.started())
		}
	}
	if p := g.posts(); len(p) != 1 || p[0].botID != g.dev.ID {
		t.Fatalf("posts = %+v, want Developer's answer", p)
	}
}

// The router never narrows @all, and an answer it cannot read wakes all when
// the words are for the room.
func TestRoomRouterFailsOpen(t *testing.T) {
	g := newGroupFixture(t)
	members := g.orch.memberProfiles(g.ctx, g.room)
	g.host.mu.Lock()
	g.host.smallFn = func(string, string) string { return `{"responseMode":"me"}` }
	g.host.mu.Unlock()
	if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, "@all @developer 看下", RoomLine{}); only != nil {
		t.Fatalf("@all narrowed to %v", only)
	}
	if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, "大家看下", RoomLine{}); only != nil {
		t.Fatalf("a message naming nobody narrowed to %v", only)
	}
	g.host.mu.Lock()
	calls := g.host.smallCalls
	g.host.smallFn = func(string, string) string { return "not json" }
	g.host.mu.Unlock()
	if calls != 0 {
		t.Fatalf("router asked %d time(s) for @all / no names", calls)
	}
	if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, "大家看下 @developer 的方案", RoomLine{}); only != nil {
		t.Fatalf("unreadable route narrowed to %v", only)
	}
	g.host.mu.Lock()
	g.host.smallFn = func(string, string) string { return `{"responseMode":"me"}` }
	g.host.mu.Unlock()
	if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, "@developer 看下", RoomLine{}); !slices.Equal(only, []string{g.dev.ID}) {
		t.Fatalf("route = %v, want developer", only)
	}
}

// The owner speaking stops every bot still thinking — their drafts answer a
// room that moved on — and wakes them all again on the new message.
func TestRoomOwnerCancelsEveryThinkingBot(t *testing.T) {
	g := newGroupFixture(t)
	release := make(chan struct{})
	g.host.mu.Lock()
	g.host.turnFn = func(_ StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case <-release:
			return "(no output)", ""
		case <-stop:
			return "stale draft", ""
		}
	}
	g.host.mu.Unlock()

	g.owner(t, "写一首关于秋天的诗")
	g.waitTurns(t, 3)
	g.owner(t, "算了，换个话题：今天吃什么")
	waitForCondition(t, 2*time.Second, func() bool {
		g.host.mu.Lock()
		defer g.host.mu.Unlock()
		return g.host.laneStopN == 3
	})
	g.waitTurns(t, 6)
	for _, tr := range g.turns()[3:] {
		if !strings.Contains(tr.UserText, "今天吃什么") {
			t.Fatalf("a bot woke again without the new message:\n%s", tr.UserText)
		}
	}
	if got := g.thinking(); len(got) != 3 {
		t.Fatalf("thinking = %v, want all three on the new message", got)
	}
	close(release)
	g.settle(t)
	if p := g.posts(); len(p) != 0 {
		t.Fatalf("posts = %q, want none (stale drafts are dropped)", postTexts(p))
	}
}

// The room's stop button stops every thinking bot.
func TestRoomStopStopsEveryLane(t *testing.T) {
	g := newGroupFixture(t)
	g.host.mu.Lock()
	g.host.turnFn = func(_ StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		<-stop
		return "stale", ""
	}
	g.host.mu.Unlock()
	g.owner(t, "开始吧")
	g.waitTurns(t, 3)
	if n := g.orch.StopRoom(g.room.ThreadID); n != 3 {
		t.Fatalf("StopRoom stopped %d, want 3", n)
	}
	g.settle(t)
	if got := g.thinking(); len(got) != 0 {
		t.Fatalf("thinking after stop = %v", got)
	}
	if p := g.posts(); len(p) != 0 {
		t.Fatalf("posts after stop = %q", postTexts(p))
	}
}

// A member who is away (bot switched off) never wakes; the others finish
// the task without it and are not told it is there.
func TestRoomAbsentMemberIsCoveredByTheOthers(t *testing.T) {
	g := newGroupFixture(t)
	off := false
	if _, err := g.orch.Registry.UpdateBot(g.ctx, g.dev.ID, UpdateBotInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true, "reason": "count"}`)
	g.host.turnFn = counter(g.host, 5, func(string) time.Duration { return 0 })
	g.host.mu.Unlock()

	g.owner(t, "从 1 数到 5，每人报一个")
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"1", "2", "3", "4", "5"}) {
		t.Fatalf("posts = %q", got)
	}
	for _, tr := range g.turns() {
		if tr.BotID == g.dev.ID {
			t.Fatal("a switched-off member was woken")
		}
		if strings.Contains(tr.EphemeralContext, "@"+g.dev.Slug+")") {
			t.Fatalf("the roster lists the absent member:\n%s", tr.EphemeralContext)
		}
	}
}

type noModelHost struct {
	*fakeHost
	broadcasts []string
}

func (h *noModelHost) ThreadModel(context.Context, string) string { return "" }
func (h *noModelHost) DefaultModel(context.Context) string        { return "" }
func (h *noModelHost) Broadcast(_ context.Context, typ string, _ any) {
	h.mu.Lock()
	h.broadcasts = append(h.broadcasts, typ)
	h.mu.Unlock()
}

func TestRoomWithoutModelReportsError(t *testing.T) {
	g := newGroupFixture(t)
	h := &noModelHost{fakeHost: g.host}
	g.orch.Attach(h)
	g.owner(t, "Hello")
	waitForCondition(t, 2*time.Second, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return containsStr(h.broadcasts, "thread_generating") && containsStr(h.broadcasts, "generation_error")
	})
	if n := len(g.started()); n != 0 {
		t.Fatalf("started %d turns without a model", n)
	}
}

// The members think in their own lanes; the room thread says it is
// generating for as long as any of them is at it, so a client shows the
// stop button and who is typing. The false at the end is a finished round
// only when somebody posted; a round that came to nothing is a reset.
func TestRoomThreadGeneratingFollowsTheRound(t *testing.T) {
	g := newGroupFixture(t)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "chatter"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if opts.BotID == g.dev.ID && !strings.Contains(opts.UserText, "HELD") && !strings.Contains(opts.UserText, "never mind") {
			return "on it", ""
		}
		return "(no output)", ""
	}
	g.host.mu.Unlock()

	round := func(text string) []map[string]any {
		t.Helper()
		g.host.clearEvents()
		g.owner(t, text)
		g.settle(t)
		waitForCondition(t, 2*time.Second, func() bool {
			ev := g.host.roomGenerating(g.room.ThreadID)
			return len(ev) > 0 && ev[len(ev)-1]["isGenerating"] == false
		})
		ev := g.host.roomGenerating(g.room.ThreadID)
		if ev[0]["isGenerating"] != true {
			t.Fatalf("%q: first thread_generating = %v, want true", text, ev[0])
		}
		for _, e := range ev[:len(ev)-1] {
			if e["isGenerating"] != true {
				t.Fatalf("%q: generating went off mid-round: %v", text, ev)
			}
		}
		return ev
	}

	ev := round("anyone?")
	if last := ev[len(ev)-1]; last["reason"] != nil {
		t.Fatalf("a round with a post ended as %v, want a plain false", last)
	}
	authored := false
	for _, e := range ev {
		if a, ok := e["botAuthor"].(map[string]any); ok && a["slug"] != "" {
			authored = true
		}
	}
	if !authored {
		t.Fatalf("no thread_generating named the bot thinking: %v", ev)
	}
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"on it"}) {
		t.Fatalf("posts = %q", got)
	}

	ev = round("never mind")
	if last := ev[len(ev)-1]; last["reason"] != "reset" {
		t.Fatalf("a round that posted nothing ended as %v, want reason reset", last)
	}
}

// The prompt is a group chat's, not a queue's: it never hands out turns.
func TestRoomPromptHasNoTurnOrder(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	eph := g.orch.buildRoomPromptContext(g.ctx, g.room, alma, "", nil)
	for _, want := range []string{"same instant", "POST OPTIMISTICALLY", "DO NOT CLAIM A CHAT TURN", "(no output)", "WITHOUT @-ING THEM", "the TASK's items"} {
		if !strings.Contains(eph, want) {
			t.Fatalf("room prompt lacks %q:\n%s", want, eph)
		}
	}
	for _, bad := range []string{"your turn comes", "speaking order", "queue", "after @"} {
		if strings.Contains(strings.ToLower(eph), bad) {
			t.Fatalf("room prompt exposes an order (%q):\n%s", bad, eph)
		}
	}
}

// Stale numbers of an earlier round are not this round's: the context
// counts only what was posted since the owner's newest message.
func TestRoomContextCountsOnlyPostsSinceTheOwnersNewestMessage(t *testing.T) {
	g := newGroupFixture(t)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": true, "reason": "relay"}`)
	g.host.mu.Unlock()
	task := "挨个说出：别逗你爻光姐笑了 这句话的每一个字，要求必须按照顺序一个个说出来。"
	// An earlier round, left in the room.
	g.host.human(task)
	g.host.say("old1", DefaultBotID, "alma", "别")
	g.host.say("old2", g.dev.ID, g.dev.Slug, "逗")

	g.owner(t, task)
	g.waitTurns(t, 3)
	for _, tr := range g.turns() {
		if !strings.Contains(tr.EphemeralContext, "Posted since the owner's newest message") || !strings.Contains(tr.EphemeralContext, "- nothing yet") || strings.Contains(tr.EphemeralContext, "逗") {
			t.Fatalf("%s's first turn context:\n%s", tr.BotID, tr.EphemeralContext)
		}
	}
	if !g.host.finishLane(g.room.ThreadID, DefaultBotID, "别") {
		t.Fatal("alma's lane is not running")
	}
	waitForCondition(t, 2*time.Second, func() bool { return len(g.posts()) == 1 })
	g.host.finishLane(g.room.ThreadID, g.des.ID, "(no output)")
	g.host.finishLane(g.room.ThreadID, g.dev.ID, "(no output)")

	g.waitTurns(t, 5)
	for _, tr := range g.turns()[3:] {
		if !strings.Contains(tr.EphemeralContext, "1. alma (@alma): 别") || strings.Contains(tr.EphemeralContext, "2. ") || strings.Contains(tr.EphemeralContext, "逗") {
			t.Fatalf("%s's turn context counts an earlier round:\n%s", tr.BotID, tr.EphemeralContext)
		}
		if !strings.Contains(tr.EphemeralContext, "belong to an earlier round") {
			t.Fatalf("no earlier-round rule:\n%s", tr.EphemeralContext)
		}
		if !strings.Contains(tr.UserText, "别") || strings.Contains(tr.UserText, task) {
			t.Fatalf("%s's follow-up should be just the new post:\n%s", tr.BotID, tr.UserText)
		}
	}
}

func TestRoomContextPointsToTheWholeHistoryForWhenItIsNeeded(t *testing.T) {
	g := newGroupFixture(t)
	g.owner(t, "之前谁说过预算是多少？")
	g.waitTurns(t, 1)
	eph := g.turns()[0].EphemeralContext
	for _, want := range []string{
		"alma room history " + g.room.ThreadID + ` --grep "<words>"`,
		"alma room history " + g.room.ThreadID + " --limit 30 --before <messageId>",
		"Do not read the history otherwise.",
	} {
		if !strings.Contains(eph, want) {
			t.Fatalf("room context lacks %q:\n%s", want, eph)
		}
	}
}

// A wake whose timer has fired and only waits for the lock can't be stopped
// through the timer any more. Taken away by a Stop, it must not run.
func TestRoomStopTakesAFiredWakeAway(t *testing.T) {
	g := newGroupFixture(t)
	room, bot := g.room.ThreadID, DefaultBotID
	roomWakeDebounce = time.Hour // the timer's own call never comes: the test makes it
	runner := func() *roomRunner {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		return g.orch.runnerLocked(room, bot)
	}
	busy := func(r *roomRunner) bool {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		return r.busy || r.timer != nil
	}

	g.orch.wakeRunner(room, bot)
	r := runner()
	g.orch.StopRoom(room)
	ran := r.ranAt
	g.orch.runRunner(room, bot)
	if !r.ranAt.Equal(ran) || busy(r) {
		t.Fatal("the bot ran after the room was stopped")
	}

	// A put-off wake is the same.
	g.orch.mu.Lock()
	r.retry = time.AfterFunc(time.Hour, func() {})
	g.orch.mu.Unlock()
	g.orch.StopRoom(room)
	g.orch.retryWake(r)
	if busy(r) {
		t.Fatal("a put-off wake came back after the room was stopped")
	}

	// One nobody took away still runs.
	g.orch.wakeRunner(room, bot)
	g.orch.runRunner(room, bot)
	if r.ranAt.Equal(ran) {
		t.Fatal("a wake nobody stopped must run")
	}
}

// ── The triage gate ─────────────────────────────────────────────────────

func TestRoomTriageGateRules(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	now := time.Now()
	old := now.Add(-time.Hour)
	human := RoomLine{ID: "h", Kind: "human", Text: "大家好", Seq: 1, At: now}
	oldHuman := RoomLine{ID: "h", Kind: "human", Text: "大家好", Seq: 1, At: old}
	sys := RoomLine{ID: "s", Kind: "system", Text: "Room budget reached", Seq: 2, At: now}
	bot := func(seq int64, id string) RoomLine {
		return RoomLine{ID: fmt.Sprintf("b%d", seq), Kind: "bot", BotID: id, Slug: id, Name: id, Text: fmt.Sprintf("post %d", seq), Seq: seq, At: now}
	}
	calls := func() int {
		g.host.mu.Lock()
		defer g.host.mu.Unlock()
		return g.host.smallCalls
	}
	set := func(reply string) {
		g.host.mu.Lock()
		g.host.smallFn = nil
		g.host.smallReply = reply
		g.host.smallByModel = nil
		g.host.mu.Unlock()
	}
	gate := func(log, unread []RoomLine, directed map[string][]string, humanAt time.Time) (bool, string) {
		ok, _, why := g.orch.roomTriageGate(g.ctx, g.host, g.room, alma, log, unread, directed, humanAt, "")
		return ok, why
	}

	set(`{"actionable": true, "reason": "x"}`)
	if ok, why := gate([]RoomLine{human}, nil, nil, now); ok || why != "empty-inbox" {
		t.Fatalf("empty inbox: %v %q", ok, why)
	}
	if ok, why := gate([]RoomLine{human, sys}, []RoomLine{sys}, nil, now); ok || why != "system-only" {
		t.Fatalf("system-only: %v %q", ok, why)
	}
	if ok, why := gate([]RoomLine{human}, []RoomLine{human}, nil, now); !ok || why != "human" {
		t.Fatalf("human: %v %q", ok, why)
	}
	if n := calls(); n != 0 {
		t.Fatalf("deterministic rules asked the model %d time(s)", n)
	}

	// A human line routed to someone else is context, not a wake.
	if ok, _ := gate([]RoomLine{human}, []RoomLine{human}, map[string][]string{"h": {g.dev.ID}}, now); ok {
		t.Fatal("a message routed to Developer woke Alma")
	}

	// Bot-only news, owner gone quiet, nothing claimed: one lap and stop.
	lap := []RoomLine{oldHuman, bot(2, g.des.ID), bot(3, g.dev.ID), bot(4, g.des.ID)}
	if ok, why := gate(lap, lap[3:], nil, time.Time{}); ok || why != "loop-cap (lapped)" {
		t.Fatalf("lapped: %v %q", ok, why)
	}
	// The owner is watching: the hard cap of 20 applies instead.
	if ok, why := gate(lap, lap[3:], nil, now); !ok || !strings.HasPrefix(why, "triage: ") {
		t.Fatalf("watching, under the cap: %v %q", ok, why)
	}
	long := []RoomLine{human}
	for i := range roomHardLoopCap {
		long = append(long, bot(int64(i+2), []string{g.des.ID, g.dev.ID}[i%2]))
	}
	if ok, why := gate(long, long[len(long)-1:], nil, now); ok || why != "loop-cap" {
		t.Fatalf("hard cap: %v %q", ok, why)
	}
	// No verdict on bot-only news fails closed.
	set("")
	if ok, why := gate(lap, lap[3:], nil, now); ok || !strings.HasPrefix(why, "no verdict") {
		t.Fatalf("no verdict: %v %q", ok, why)
	}
	g.host.mu.Lock()
	session := g.host.smallSession
	g.host.mu.Unlock()
	if session != g.room.ThreadID {
		t.Fatalf("triage billed to %q, want the room", session)
	}
}

func TestRoomGateTriageFallsBackToTurnModel(t *testing.T) {
	g := newGroupFixture(t)
	alma, _ := g.orch.Registry.GetBot(g.ctx, DefaultBotID)
	now := time.Now()
	task := RoomLine{ID: "h", Kind: "human", Text: "挨个说出：别逗你爻光姐笑了 这句话的每一个字，按顺序一个个说", Seq: 1, At: now}
	mine := RoomLine{ID: "a", Kind: "bot", BotID: DefaultBotID, Slug: "alma", Name: "Alma", Text: "别", Seq: 2, At: now}
	pm := RoomLine{ID: "p", Kind: "bot", BotID: g.des.ID, Slug: g.des.Slug, Name: g.des.Name, Text: "逗", Seq: 3, At: now}
	log := []RoomLine{task, mine, pm}

	g.host.mu.Lock()
	g.host.smallReply = "" // no tool model
	g.host.smallByModel = map[string]string{"p:turn": `{"actionable": true, "reason": "relay", "promptNote": "next step: 你"}`}
	g.host.smallModels = nil
	g.host.mu.Unlock()

	ok, note, _ := g.orch.roomTriageGate(g.ctx, g.host, g.room, alma, log, []RoomLine{pm}, nil, now, "p:turn")
	if !ok || note != "next step: 你" {
		t.Fatalf("fallback triage did not wake: ok=%v note=%q", ok, note)
	}
	g.host.mu.Lock()
	models := append([]string(nil), g.host.smallModels...)
	g.host.mu.Unlock()
	if len(models) != 2 || models[0] != "" || models[1] != "p:turn" {
		t.Fatalf("triage should try the tool model, then the turn model: %q", models)
	}

	// A verdict from the tool model is final: no second call.
	g.host.mu.Lock()
	g.host.smallReply = `{"actionable": false, "reason": "all steps posted"}`
	g.host.smallModels = nil
	g.host.mu.Unlock()
	if ok, _, _ := g.orch.roomTriageGate(g.ctx, g.host, g.room, alma, log, []RoomLine{pm}, nil, now, "p:turn"); ok {
		t.Fatal("tool model's 'no' was overridden")
	}
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	if len(g.host.smallModels) != 1 {
		t.Fatalf("asked the turn model despite a verdict: %q", g.host.smallModels)
	}
}

// ── Pieces ──────────────────────────────────────────────────────────────

func TestRoomHeldEnvelopesEscalate(t *testing.T) {
	newer := []RoomLine{{Kind: "bot", Slug: "designer", Name: "Designer", Text: "3"}}
	posted := []string{"1. Alma (@alma) — you: 1", "2. Developer (@developer): 2", "3. Designer (@designer): 3"}
	s := roomHeldFresh(newer, posted, 2)
	if !strings.Contains(s, "[Designer (@designer)]: 3") || strings.Contains(s, "This is HELD #") {
		t.Fatalf("HOLD #2:\n%s", s)
	}
	// The whole run since the owner, numbered, so the next item is read
	// off the list instead of pieced together from the newest lines.
	if !strings.Contains(s, "Posted since the owner's newest message, in order:\n1. Alma (@alma) — you: 1\n2. Developer (@developer): 2\n3. Designer (@designer): 3") {
		t.Fatalf("HOLD without the posted list:\n%s", s)
	}
	// A teammate posting the item you drafted is not the end of the task:
	// in yetone's relay a designer HELD on 逗 read "a teammate already
	// delivered what you were about to" as done, and kept quiet with 了
	// still to come.
	if strings.Contains(s, "already delivered what you were about to") || !strings.Contains(s, "the one right after the LAST is yours to post now") || !strings.Contains(s, "only when the task's last item is already posted") {
		t.Fatalf("HOLD reads a lost item as the end of the task:\n%s", s)
	}
	esc := roomHeldFresh(newer, posted, roomHeldEscalateAt)
	if !strings.Contains(esc, fmt.Sprintf("This is HELD #%d", roomHeldEscalateAt)) || !strings.Contains(esc, `reply "(no output)" and let a teammate take it`) {
		t.Fatalf("HOLD #%d does not escalate:\n%s", roomHeldEscalateAt, esc)
	}
	// No pressure to post something, anything: ccc skipped 笑 right after
	// "STOP RE-DECIDING … Pick ONE and act" (yetone's 8-member relay).
	if strings.Contains(esc, "STOP RE-DECIDING") || strings.Contains(esc, "Pick ONE and act") {
		t.Fatalf("escalation still pushes to act:\n%s", esc)
	}
	rep := roomHeldRepeat(newer[0], nil, posted, 1)
	if strings.Contains(rep, "different angle") || !strings.Contains(rep, `Reply "(no output)"`) || !strings.Contains(rep, "3. Designer (@designer): 3") {
		t.Fatalf("repeat HOLD should default to silence and show the list:\n%s", rep)
	}
	if s := roomHeldRepeat(newer[0], nil, posted, roomHeldEscalateAt); !strings.Contains(s, "can never pass") || strings.Contains(s, "different angle") {
		t.Fatalf("repeat HOLD escalation:\n%s", s)
	}
	// No owner message in the window: no list.
	if s := roomHeldFresh(newer, nil, 1); strings.Contains(s, "Posted since the owner") {
		t.Fatalf("list without an owner message:\n%s", s)
	}
}

func TestRoomHeldFollowIncludesOnlyShownFiles(t *testing.T) {
	o := &Orchestrator{}
	bot := &BotProfile{ID: "a"}
	r := &roomRunner{seen: 1}
	hold := &roomHold{newer: []RoomLine{{Seq: 1, Kind: "bot", Text: "old", FileParts: []any{"old"}}}}
	var log []RoomLine
	for i := 0; i < roomHeldShown; i++ {
		log = append(log, RoomLine{Seq: int64(i + 2), Kind: "bot", BotID: "b", Text: "new", FileParts: []any{i}})
	}
	text, files := o.roomHeldFollow(r, bot, hold, log)
	if strings.Contains(text, "]: old") || len(files) != roomHeldShown || files[0] != 0 || files[len(files)-1] != roomHeldShown-1 {
		t.Fatalf("held follow-up got %q with files %v", text, files)
	}
}

func TestRoomDeltaShowsOnlyWhatIsNew(t *testing.T) {
	room := &BotRoomSummary{ThreadID: "room", Title: "All"}
	me := &BotProfile{ID: "a", Slug: "alma", Name: "Alma"}
	log := []RoomLine{
		{ID: "1", Kind: "human", Text: "数数", Seq: 1, FileParts: []any{"seen"}},
		{ID: "2", Kind: "bot", BotID: "a", Slug: "alma", Name: "Alma", Text: "1", Seq: 2, FileParts: []any{"own"}},
		{ID: "3", Kind: "bot", BotID: "d", Slug: "designer", Name: "Designer", Text: "2", Seq: 3, FileParts: []any{"new"}},
	}
	fresh, newest, _ := roomDelta(room, me, log, 0, true)
	if newest != 3 || !strings.HasPrefix(fresh, `[Room "All" — the latest messages`) || !strings.Contains(fresh, "[Alma (@alma) — you]: 1") {
		t.Fatalf("fresh delta (%d):\n%s", newest, fresh)
	}
	delta, _, files := roomDelta(room, me, log, 1, false)
	if !slices.Equal(files, []any{"new"}) {
		t.Fatalf("delta files = %v, want only the teammate's new file", files)
	}
	if strings.Contains(delta, "数数") || strings.Contains(delta, "]: 1") || !strings.Contains(delta, "[Designer (@designer)]: 2") {
		t.Fatalf("delta:\n%s", delta)
	}
	if d, _, _ := roomDelta(room, me, log, 3, false); d != "" {
		t.Fatalf("nothing new, got:\n%s", d)
	}
}

func TestAdaptivePacerBacksOffAndRecovers(t *testing.T) {
	p := newAdaptivePacer(500*time.Millisecond, 8*time.Second)
	for range 6 {
		p.onRateLimited()
	}
	if s := p.spacing(); s != 8*time.Second {
		t.Fatalf("after six rate limits spacing = %v, want the 8s ceiling", s)
	}
	for range 4 {
		p.onOk()
	}
	if s := p.spacing(); s != 8*time.Second {
		t.Fatalf("four ok turns already halved: %v", s)
	}
	p.onOk()
	if s := p.spacing(); s != 4*time.Second {
		t.Fatalf("five ok turns: %v, want 4s", s)
	}
	for range 50 {
		p.onOk()
	}
	if s := p.spacing(); s != 500*time.Millisecond {
		t.Fatalf("recovered spacing = %v, want the 500ms base", s)
	}
}

func TestRoomErrorClass(t *testing.T) {
	for msg, want := range map[string]string{
		"429 Too Many Requests":       "rate",
		"rate_limit_error: slow down": "rate",
		"Invalid API key":             "operator",
		"credit balance is too low":   "operator",
		"connection reset by peer":    "",
	} {
		if got := roomErrorClass(msg); got != want {
			t.Fatalf("roomErrorClass(%q) = %q, want %q", msg, got, want)
		}
	}
}

// A member's turn is paid for whether it posts or not. Members who all stay
// silent still spend the room's budget, and the room pauses once it is spent
// instead of waiting for a post that never comes. The budget used to be
// checked only after a post, so a room whose replies were held, dropped or
// silent ran on past it (under load the launch-room test lost that race).
func TestRoomSilentTurnsSpendTheBudget(t *testing.T) {
	g := newGroupFixture(t)
	budget := 0.5
	if _, err := g.orch.UpdateRoom(g.ctx, g.room.ThreadID, UpdateRoomInput{BudgetUsd: &budget}); err != nil {
		t.Fatal(err)
	}
	g.host.mu.Lock()
	g.host.nextCost = 0.25
	g.host.turnFn = func(StartBotTurnOpts, <-chan struct{}) (string, string) { return "(no output)", "" }
	g.host.mu.Unlock()

	g.owner(t, "大家好")
	waitForCondition(t, 5*time.Second, func() bool {
		r, _ := g.orch.GetRoom(g.ctx, g.room.ThreadID)
		return r != nil && r.Paused
	})
	if !roomsIdle(g.orch, 5*time.Second) {
		t.Fatal("members still thinking after the room paused")
	}
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	notices := 0
	for _, p := range g.host.posted {
		if p.source == "room-system" && strings.Contains(p.text, "Room budget") {
			notices++
		} else if p.source != "room-system" {
			t.Fatalf("a silent member posted %q", p.text)
		}
	}
	if notices != 1 {
		t.Fatalf("budget notices = %d, want exactly one", notices)
	}
}

// Every member of a room reads the room at the same moment, so no read on
// that path may hold one connection while it waits for another: a room of
// four or more members took all of store.Open's four connections, each
// holding one and waiting for a second, and every request in the server
// waited behind them (0.4.3004, a six-member room froze the whole server).
// With a pool of one connection such a read hangs on its own, every time.
func TestGetRoomReadsOnOneConnection(t *testing.T) {
	g := newGroupFixture(t)
	g.host.db.SetMaxOpenConns(1)
	done := make(chan *BotRoomSummary, 1)
	go func() {
		r, _ := g.orch.GetRoom(g.ctx, g.room.ThreadID)
		done <- r
	}()
	select {
	case r := <-done:
		if r == nil || len(r.Members) != 3 {
			t.Fatalf("GetRoom = %+v, want the room with its three members", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("GetRoom needs a second connection while holding the first")
	}
}

// The whole round, every member thinking at once, runs on a single
// connection too: a path that needs two connections at a time deadlocks the
// pool as soon as enough members are on it together.
func TestRoomRoundRunsOnOneConnection(t *testing.T) {
	g := newGroupFixture(t)
	g.host.db.SetMaxOpenConns(1)
	g.host.mu.Lock()
	g.host.turnFn = func(StartBotTurnOpts, <-chan struct{}) (string, string) {
		return "(no output)", ""
	}
	g.host.mu.Unlock()
	g.owner(t, "大家好")
	g.waitTurns(t, 3)
	if !roomsIdle(g.orch, 10*time.Second) {
		t.Fatal("the round never finished on one connection")
	}
}
