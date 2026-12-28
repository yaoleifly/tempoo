package bots

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// While a member thinks the room is on the list a joining client is given,
// and it is off again when the last one is done (Discord: LagunAPaTa).
func TestGeneratingRooms(t *testing.T) {
	g := newGroupFixture(t)
	release := make(chan struct{})
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "chatter"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case <-release:
		case <-stop:
		}
		return "(no output)", ""
	}
	g.host.mu.Unlock()

	if got := g.orch.GeneratingRooms(); len(got) != 0 {
		t.Fatalf("an idle room is listed: %v", got)
	}
	g.owner(t, "anyone?")
	waitForCondition(t, 2*time.Second, func() bool { return len(g.started()) > 0 })
	if got := g.orch.GeneratingRooms(); !slices.Equal(got, []string{g.room.ThreadID}) {
		t.Fatalf("rooms at work = %v, want [%s]", got, g.room.ThreadID)
	}
	close(release)
	g.settle(t)
	waitForCondition(t, 2*time.Second, func() bool { return len(g.orch.GeneratingRooms()) == 0 })
}

// halfModelHost has no model for one bot, and one for the others.
type halfModelHost struct{ *fakeHost }

func (h *halfModelHost) ThreadModel(context.Context, string) string { return "" }
func (h *halfModelHost) DefaultModel(context.Context) string        { return "" }

// A member without a model says so; it does not turn the room off for the
// teammate still thinking.
func TestMemberWithoutModelLeavesTheRoomAtWork(t *testing.T) {
	g := newGroupFixture(t)
	model := "p:m"
	if _, err := g.orch.Registry.UpdateBot(g.ctx, g.dev.ID, UpdateBotInput{Model: &model}); err != nil {
		t.Fatal(err)
	}
	g.orch.Attach(&halfModelHost{g.host})
	release := make(chan struct{})
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "chatter"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case <-release:
		case <-stop:
		}
		return "(no output)", ""
	}
	g.host.mu.Unlock()
	g.host.clearEvents()
	g.owner(t, "anyone?")

	failed := func() bool {
		g.host.evMu.Lock()
		defer g.host.evMu.Unlock()
		for _, e := range g.host.events {
			if m, ok := e.data.(map[string]any); ok && e.typ == "generation_error" {
				s, _ := m["error"].(string)
				return strings.HasPrefix(s, "No model configured")
			}
		}
		return false
	}
	waitForCondition(t, 2*time.Second, func() bool { return failed() && len(g.started()) > 0 })
	for _, e := range g.host.roomGenerating(g.room.ThreadID) {
		if e["isGenerating"] != true {
			t.Fatalf("the room went off while a member thinks: %v", e)
		}
	}
	close(release)
	g.settle(t)
	waitForCondition(t, 2*time.Second, func() bool {
		ev := g.host.roomGenerating(g.room.ThreadID)
		return len(ev) > 0 && ev[len(ev)-1]["isGenerating"] == false
	})
}
