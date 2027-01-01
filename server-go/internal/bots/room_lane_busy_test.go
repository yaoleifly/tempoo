package bots

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/recovery"
)

// set changes the fake host under its lock.
func (g *groupFixture) set(f func(h *fakeHost)) {
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	f(g.host)
}

// replies answers every turn with text(n), n counting the bot's own turns
// from 1; "" blocks until the turn is stopped.
func replies(f *fakeHost, text func(bot string, n int) string) func(StartBotTurnOpts, <-chan struct{}) (string, string) {
	return func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		n := 0
		f.mu.Lock()
		for _, s := range f.startedTurns {
			if s.BotID == opts.BotID {
				n++
			}
		}
		f.mu.Unlock()
		if t := text(opts.BotID, n); t != "" {
			return t, ""
		}
		<-stop
		return "", ""
	}
}

// soloFixture is a room where only the designer has anything to say.
func soloFixture(t *testing.T) *groupFixture {
	t.Helper()
	g := newGroupFixture(t)
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "-"}`)
	})
	return g
}

// designs makes fn the designer's turns; the others' end with no output.
func (g *groupFixture) designs(h *fakeHost, fn func(StartBotTurnOpts, <-chan struct{}) (string, string)) {
	h.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if opts.BotID != g.des.ID {
			return "(no output)", ""
		}
		return fn(opts, stop)
	}
}

// waitDesigns waits for the designer's nth turn.
func (g *groupFixture) waitDesigns(t *testing.T, n int) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool { return len(g.turnsOf(g.des.ID)) >= n })
}

// turnsOf is the user message of each of botID's turns.
func (g *groupFixture) turnsOf(botID string) []string {
	var out []string
	for _, tr := range g.turns() {
		if tr.BotID == botID {
			out = append(out, tr.UserText)
		}
	}
	return out
}

func (g *groupFixture) postsOf(botID string) []string {
	var out []string
	for _, p := range g.posts() {
		if p.botID == botID {
			out = append(out, p.text)
		}
	}
	return out
}

// A stop that does not end the lane's turn (Node had it, and the stop never
// got there) used to leave the lane "busy" for minutes, and everything said
// to the bot meanwhile was dropped. The next wake now asks again, until the
// lane is free, and answers.
func TestRoomLeftoverTurnIsStoppedForTheNextWake(t *testing.T) {
	g := soloFixture(t)
	roomPreemptWait = 10 * time.Millisecond // gives the turn up as a leftover
	g.set(func(h *fakeHost) {
		h.stopFn = func(_ string, n int) bool { return n >= 4 }
		g.designs(h, replies(h, func(_ string, n int) string {
			if n == 1 {
				return ""
			}
			return "蓝色"
		}))
	})
	g.owner(t, "@"+g.des.Slug+" 画一个图标")
	g.waitDesigns(t, 1)
	g.owner(t, "@"+g.des.Slug+" 用什么颜色？")
	g.settle(t)
	turns := g.turnsOf(g.des.ID)
	if len(turns) != 2 || !strings.Contains(turns[1], "用什么颜色") {
		t.Fatalf("turns = %q", turns)
	}
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"蓝色"}) {
		t.Fatalf("posts = %q", got)
	}
}

// What a leftover turn ends up saying answers a room that moved on: its end
// frees the lane and is never read as the end of the turn that waits for it.
func TestRoomLeftoverAnswerIsNotTheNextTurns(t *testing.T) {
	g := soloFixture(t)
	roomPreemptWait = 10 * time.Millisecond
	late := make(chan struct{})
	g.set(func(h *fakeHost) {
		h.stopFn = func(string, int) bool { return false }
		g.designs(h, func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			if strings.Contains(opts.UserText, "用什么颜色") {
				return "蓝色", ""
			}
			<-late
			return "旧的回答", ""
		})
	})
	g.owner(t, "@"+g.des.Slug+" 画一个图标")
	g.waitDesigns(t, 1)
	g.owner(t, "@"+g.des.Slug+" 用什么颜色？")
	time.Sleep(40 * time.Millisecond) // the new wake is waiting for the lane
	if n := len(g.turnsOf(g.des.ID)); n != 1 {
		t.Fatalf("%d turns with the lane still held", n)
	}
	close(late)
	g.settle(t)
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"蓝色"}) {
		t.Fatalf("posts = %q", got)
	}
}

// A lane whose turn will not end at all is given up for a new one, which is
// shown the room from the start; nothing said meanwhile is lost, and the old
// turn's end changes nothing.
func TestRoomStuckLaneIsReplaced(t *testing.T) {
	g := soloFixture(t)
	roomPreemptWait, roomLaneBusyWait = 10*time.Millisecond, 40*time.Millisecond
	late := make(chan struct{})
	g.set(func(h *fakeHost) {
		h.stopFn = func(string, int) bool { return false }
		g.designs(h, func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			if strings.Contains(opts.UserText, "用什么颜色") {
				return "蓝色", ""
			}
			<-late
			return "旧的回答", ""
		})
	})
	g.owner(t, "@"+g.des.Slug+" 画一个图标")
	g.waitDesigns(t, 1)
	old := g.host.laneOf(g.room.ThreadID, g.des.ID)
	g.owner(t, "@"+g.des.Slug+" 用什么颜色？")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.postsOf(g.des.ID)) == 1 })
	if lane := g.host.laneOf(g.room.ThreadID, g.des.ID); lane == old || lane == "" {
		t.Fatalf("lane %q, the stuck one was %q", lane, old)
	}
	last := g.turnsOf(g.des.ID)
	if tx := last[len(last)-1]; !strings.Contains(tx, "画一个图标") || !strings.Contains(tx, "用什么颜色") {
		t.Fatalf("the new lane was shown\n%s", tx)
	}
	close(late)
	g.settle(t)
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"蓝色"}) {
		t.Fatalf("posts = %q", got)
	}
}

// A turn that could not be started is tried again with what was said, and
// the owner's Stop calls the tries off.
func TestRoomUnstartedTurnIsTriedAgain(t *testing.T) {
	g := soloFixture(t)
	fails := 0
	g.set(func(h *fakeHost) {
		h.startErr = func(lane string) error {
			if h.lanes[lane][1] != g.des.ID {
				return nil
			}
			if fails++; fails <= 3 {
				return fmt.Errorf("failed to start bot turn on thread %s", lane)
			}
			return nil
		}
		g.designs(h, replies(h, func(string, int) string { return "好的" }))
	})
	g.owner(t, "@"+g.des.Slug+" 画一个图标")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.postsOf(g.des.ID)) == 1 })
	if turns := g.turnsOf(g.des.ID); len(turns) != 1 || !strings.Contains(turns[0], "画一个图标") {
		t.Fatalf("turns = %q", turns)
	}
	g.settle(t)

	roomLaneRetry, roomLaneRetryCap = 600*time.Millisecond, 600*time.Millisecond
	asked := func() (n int) {
		g.set(func(*fakeHost) { n = fails })
		return n
	}
	g.set(func(*fakeHost) { fails = 0 })
	g.owner(t, "@"+g.des.Slug+" 再画一个")
	waitForCondition(t, 2*time.Second, func() bool { return asked() == 1 })
	g.settle(t)
	g.orch.StopRoom(g.room.ThreadID)
	time.Sleep(800 * time.Millisecond)
	if n := asked(); n != 1 {
		t.Fatalf("%d starts, want none after Stop", n)
	}
}

// A turn stopped before its message was in the lane told the bot nothing:
// the next one says it all, however often the owner speaks.
func TestRoomTurnStoppedBeforeItsMessageLosesNothing(t *testing.T) {
	g := soloFixture(t)
	g.set(func(h *fakeHost) {
		h.unstored = true
		g.designs(h, replies(h, func(_ string, n int) string {
			if n < 3 {
				return ""
			}
			return "好的"
		}))
	})
	for i, say := range []string{"画一个图标", "要圆角", "用蓝色"} {
		g.owner(t, "@"+g.des.Slug+" "+say)
		g.waitDesigns(t, i+1)
	}
	g.settle(t)
	turns := g.turnsOf(g.des.ID)
	last := turns[len(turns)-1]
	for _, say := range []string{"画一个图标", "要圆角", "用蓝色"} {
		if !strings.Contains(last, say) {
			t.Fatalf("%q is missing from the turn that answered:\n%s", say, last)
		}
	}
}

// A member whose turn a restart cut off carries on in its lane, told so, and
// its answer reaches the room. One that already works is left alone.
func TestRoomMemberResumesAfterRestart(t *testing.T) {
	g := soloFixture(t)
	lane, err := g.host.CreateRoomLane(g.ctx, g.room.ThreadID, g.des.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	g.set(func(h *fakeHost) {
		h.laneTexts = map[string][]string{lane: {"[Room …]"}}
		g.designs(h, replies(h, func(string, int) string { return "图标画好了" }))
	})
	g.host.human("@" + g.des.Slug + " 画一个图标")
	if !g.orch.ResumeMember(g.room.ThreadID, g.des.ID) {
		t.Fatal("not resumed")
	}
	g.settle(t)
	turns := g.turnsOf(g.des.ID)
	if len(turns) != 1 || !strings.HasPrefix(turns[0], roomResumeNote) || !strings.Contains(turns[0], "画一个图标") {
		t.Fatalf("turns = %q", turns)
	}
	if !recovery.Text(turns[0]) {
		t.Fatal("the crash-loop guard would not count this turn")
	}
	for _, tr := range g.turns() {
		if tr.BotID == g.des.ID && tr.ThreadID != lane {
			t.Fatalf("resumed in %s, want its lane %s", tr.ThreadID, lane)
		}
	}
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"图标画好了"}) {
		t.Fatalf("posts = %q", got)
	}
	if g.orch.ResumeMember(g.room.ThreadID, g.des.ID) {
		t.Fatal("resumed again after it answered")
	}
	// The next message is an ordinary one.
	g.owner(t, "@"+g.des.Slug+" 谢谢")
	g.settle(t)
	if turns = g.turnsOf(g.des.ID); len(turns) != 2 || strings.Contains(turns[1], "restarted") {
		t.Fatalf("turns = %q", turns)
	}
}
