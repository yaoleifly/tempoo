package bots

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// These tests are about an owner who asks and hears nothing at all: every
// member the owner speaks to answers, or the room says why not (@Fghvayxs).

// devTurns makes Developer's n-th turn (from 1) answer turn(n, …); the
// others have nothing to say.
func (g *groupFixture) devTurns(triage string, turn func(n int, opts StartBotTurnOpts, stop <-chan struct{}) (string, string)) *atomic.Int32 {
	n := new(atomic.Int32)
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"me"}`, triage)
		h.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
			if opts.BotID != g.dev.ID {
				return "(no output)", ""
			}
			return turn(int(n.Add(1)), opts, stop)
		}
	})
	return n
}

// notices is what the room itself said about members that can't reply.
func (g *groupFixture) notices() []string {
	g.host.mu.Lock()
	defer g.host.mu.Unlock()
	var out []string
	for _, p := range g.host.posted {
		if p.source == "room-system" {
			out = append(out, p.text)
		}
	}
	return out
}

// The owner sends one command after the other, and a faster teammate
// answers each of them: the slow member still gets its word in, and reads
// the rest after it.
func TestRoomSlowBotAnswersBetweenFastTeammates(t *testing.T) {
	g := newGroupFixture(t)
	roomRestartWithin = 0
	const commands = 8
	n := g.devTurns(`{"actionable": false}`, func(k int, _ StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if k <= commands {
			g.host.say(fmt.Sprintf("peer_%d", k), "peer", "peer", fmt.Sprintf("update %d", k))
			g.owner(t, fmt.Sprintf("@developer command %d", k+1))
		}
		return fmt.Sprintf("answer %d", k), ""
	})
	g.owner(t, "@developer command 1")
	g.settle(t)
	got := postTexts(g.posts())
	if len(got) < 3 || got[0] != fmt.Sprintf("answer %d", 1+roomOwnerWaits) {
		t.Fatalf("posts = %q after %d turns, want the first after %d HOLDs", got, n.Load(), roomOwnerWaits)
	}
	if last := fmt.Sprintf("answer %d", n.Load()); got[len(got)-1] != last {
		t.Fatalf("posts = %q, want the last command answered (%s)", got, last)
	}
}

// Nobody waits for a member woken by a teammate's post: its draft is still
// dropped past the ceiling.
func TestRoomHeldDraftNobodyAskedForIsDropped(t *testing.T) {
	g := newGroupFixture(t)
	n := g.devTurns(`{"actionable": true}`, func(k int, _ StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if k == 1 {
			return "the owner's answer", ""
		}
		g.host.say(fmt.Sprintf("peer_%d", k), "peer", "peer", fmt.Sprintf("update %d", k))
		return fmt.Sprintf("draft %d", k), ""
	})
	g.owner(t, "@developer 你看下这个")
	g.settle(t)
	g.host.say("peer_0", "peer", "peer", "one more thing")
	g.orch.wakeRunner(g.room.ThreadID, g.dev.ID)
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"the owner's answer"}) {
		t.Fatalf("posts = %q, want the owner's answer alone", got)
	}
	if k := n.Load(); k != 2+roomHeldCeiling {
		t.Fatalf("developer thought %d times, want %d", k, 2+roomHeldCeiling)
	}
}

// Twenty posts of its teammates since the owner's word don't take the
// answer away from a member that has not spoken yet.
func TestRoomLateAnswerPassesTheLoopCap(t *testing.T) {
	g := newGroupFixture(t)
	g.devTurns(`{"actionable": false}`, func(k int, _ StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if k == 1 {
			for i := range roomHardLoopCap + 2 {
				g.host.say(fmt.Sprintf("peer_%d", i), "peer", "peer", fmt.Sprintf("update %d", i))
			}
		}
		return "here is the report", ""
	})
	g.owner(t, "@developer write the report")
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"here is the report"}) {
		t.Fatalf("posts = %q", got)
	}
}

// A turn that fails while the owner waits is tried once more.
func TestRoomFailedTurnIsTriedAgain(t *testing.T) {
	g := newGroupFixture(t)
	n := g.devTurns(`{"actionable": false}`, func(k int, opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
		if k == 1 {
			return "", "socket hang up"
		}
		if !strings.Contains(opts.UserText, "check the build") {
			return "what was the question?", ""
		}
		return "the build is fine", ""
	})
	g.owner(t, "@developer check the build")
	g.settle(t)
	waitForCondition(t, 2*time.Second, func() bool { return n.Load() == 2 })
	g.settle(t)
	if got := postTexts(g.posts()); !slices.Equal(got, []string{"the build is fine"}) {
		t.Fatalf("posts = %q", got)
	}
	if ns := g.notices(); len(ns) != 0 {
		t.Fatalf("notices = %q", ns)
	}
}

// Failing twice, the room says so; failing on a teammate's post, it is the
// log's business alone. The second try may come before the first has ended.
func TestRoomFailedTurnIsSaid(t *testing.T) {
	for _, retry := range []time.Duration{0, 30 * time.Millisecond} {
		t.Run(retry.String(), func(t *testing.T) {
			g := newGroupFixture(t)
			roomFailedRetry = retry
			n := g.devTurns(`{"actionable": true}`, func(int, StartBotTurnOpts, <-chan struct{}) (string, string) {
				return "", "socket hang up"
			})
			g.host.say("peer_0", "peer", "peer", "anyone?")
			g.orch.wakeRunner(g.room.ThreadID, g.dev.ID)
			waitForCondition(t, 10*time.Second, func() bool { return n.Load() == 1 })
			g.settle(t)
			time.Sleep(100 * time.Millisecond)
			if k, ns := n.Load(), g.notices(); k != 1 || len(ns) != 0 {
				t.Fatalf("nobody waits: %d turns, notices %q", k, ns)
			}
			n.Store(0)
			g.orch.mu.Lock()
			for _, r := range g.orch.rooms[g.room.ThreadID].runners {
				r.failed = 0
			}
			g.orch.mu.Unlock()

			g.owner(t, "@developer check the build")
			waitForCondition(t, 10*time.Second, func() bool { return len(g.notices()) == 1 })
			g.settle(t)
			time.Sleep(100 * time.Millisecond)
			if ns := g.notices(); len(ns) != 1 || !strings.Contains(ns[0], "can't reply: socket hang up") {
				t.Fatalf("notices = %q", ns)
			}
			if k := n.Load(); k != 2 {
				t.Fatalf("%d turns, want 2", k)
			}
		})
	}
}

// A long turn at work is waited for, however long it takes; one that shows
// no sign of life is ended, and the room says so.
func TestRoomLongTurnIsNotCutOff(t *testing.T) {
	for _, working := range []bool{true, false} {
		t.Run(fmt.Sprintf("working=%v", working), func(t *testing.T) {
			g := newGroupFixture(t)
			roomLaneIdle = 250 * time.Millisecond
			g.devTurns(`{"actionable": false}`, func(_ int, opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
				for range 40 {
					select {
					case <-time.After(20 * time.Millisecond):
					case <-stop:
						return "cut off", ""
					}
					if working {
						f, _ := json.Marshal(map[string]any{"type": "message_delta", "data": map[string]any{"threadId": opts.ThreadID}})
						g.orch.ObserveThreadEvent(f)
					}
				}
				return "the long job is done", ""
			})
			g.owner(t, "@developer do the long job")
			if working {
				waitForCondition(t, 10*time.Second, func() bool { return len(g.posts()) == 1 })
				if got := postTexts(g.posts()); got[0] != "the long job is done" || len(g.notices()) != 0 {
					t.Fatalf("posts = %q, notices %q", got, g.notices())
				}
				return
			}
			waitForCondition(t, 10*time.Second, func() bool { return len(g.notices()) == 1 })
			g.settle(t)
			if got, ns := postTexts(g.posts()), g.notices(); len(got) != 0 || !strings.Contains(ns[0], "timed out") {
				t.Fatalf("posts = %q, notices %q", got, ns)
			}
		})
	}
}
