package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A room's members think at once (server-go/internal/bots/room_lanes.go):
// room_state_changed names them all, the capsule says who as a group chat
// says who is typing, and the room as last read cannot put back an older
// set than the newest event's.
func TestBotRoomEveryThinkerLightsUp(t *testing.T) {
	const thread = "th_room_concurrent"
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Six",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Enabled: true},
			{BotID: "product-manager", Slug: "product-manager", Name: "Product Manager", Color: "#60a5fa", Enabled: true},
		},
	}}
	// The room as read says one thinks; the event that came after says two.
	a.bots.rooms[0].Runtime.ThinkingBotIDs = []string{"alma"}
	a.botsOnEvent(api.Event{Type: "room_state_changed", Data: json.RawMessage(`{"threadId":"` + thread + `","thinkingBotIds":["product-manager","designer"]}`)})
	room := a.botRoomFor(thread)
	if got := a.botRoomThinking(room); len(got) != 2 || got[0] != "product-manager" || got[1] != "designer" {
		t.Fatalf("thinking = %v, want the event's [product-manager designer]", got)
	}

	a.generating[thread] = true
	ux50Since[thread] = time.Now().Add(-4 * time.Second)
	t.Cleanup(func() { delete(ux50Since, thread) })
	p := theme.Light()
	ts := &threadState{id: thread}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botTypingBanner(c, p, ts)
		})
	}, 760, 120)
	tt.Frame()
	if want := i18n.T("bots.thinkingTwo", "", "a", "Product Manager", "b", "Designer"); !tt.HasText(want) {
		t.Errorf("capsule missing %q: %q", want, tt.Texts())
	}

	// The room stops generating: nobody thinks, whatever the room last read.
	a.botsOnEvent(api.Event{Type: "thread_generating", Data: json.RawMessage(`{"id":"` + thread + `","isGenerating":false}`)})
	if got := a.botRoomThinking(room); len(got) != 0 {
		t.Fatalf("thinking after the round = %v, want none", got)
	}

	// No event yet for another room: the room as read is used.
	delete(a.bots.thinking, thread)
	delete(a.bots.thinkingAt, thread)
	if got := a.botRoomThinking(room); len(got) != 1 || got[0] != "alma" {
		t.Fatalf("thinking without an event = %v, want the room's [alma]", got)
	}

	for n, want := range map[int]string{
		1: i18n.T("bots.thinking", "", "name", "A"),
		2: i18n.T("bots.thinkingTwo", "", "a", "A", "b", "B"),
		4: i18n.T("bots.thinkingMore", "", "a", "A", "n", 3),
	} {
		who := []api.BotAuthorMeta{{Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}}[:n]
		if got := botThinkingLine(who); got != want {
			t.Errorf("%d thinking: %q, want %q", n, got, want)
		}
	}
}

// In a room a message goes straight out while its members think: there is
// no one turn to steer or to queue behind.
func TestBotRoomSendsWhileItsMembersThink(t *testing.T) {
	for _, follow := range []string{"steer", "queue"} {
		a := New()
		a.client = api.NewClient("http://127.0.0.1:1")
		a.socket = &api.Socket{}
		a.cmpInit()
		a.botsEnsureMaps()
		a.bots.rooms = []api.BotRoom{{ThreadID: "room1", Mode: "group"}}
		a.current = "room1"
		a.defaultModel = "p:m"
		a.draftModel = "p:m"
		a.settingsTree = map[string]any{"chat": map[string]any{"followUpBehavior": follow}}
		a.generating["room1"] = true
		if !a.cmpSubmit("room1", "and the next one?") {
			t.Fatalf("%s: cmpSubmit returned false", follow)
		}
		if q := a.cmp.queue["room1"]; len(q) != 0 {
			t.Fatalf("%s: queued %d message(s) behind the room's members", follow, len(q))
		}
		ts := a.state("room1")
		if ts.data == nil || len(ts.data.Messages) == 0 {
			t.Fatalf("%s: the message was not sent", follow)
		}
		last := ts.data.Messages[len(ts.data.Messages)-1]
		if _, steer := last.Metadata.Extra["steering"]; steer {
			t.Fatalf("%s: the room message went as a steer", follow)
		}
		a.Close()
	}
}

// A reconnect's generating_snapshot takes the place of all the window knew
// about who is working, and a server from before postmortem 539 names no
// bot room in it. The capsule and its clock stay while members think, and
// go when the round is over (Discord: LagunAPaTa).
func TestBotRoomCapsuleOutlivesASnapshot(t *testing.T) {
	const thread = "th_room_snapshot"
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.bots.rooms = []api.BotRoom{{
		ThreadID: thread,
		Title:    "Two",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Enabled: true},
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Enabled: true},
		},
	}}
	t.Cleanup(func() { delete(ux50Since, thread) })
	delete(ux50Since, thread)
	event := func(typ, data string) { a.handleEvent(api.Event{Type: typ, Data: json.RawMessage(data)}) }

	p := theme.Light()
	ts := &threadState{id: thread}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botTypingBanner(c, p, ts)
		})
	}, 760, 120)
	thinking := i18n.T("bots.thinking", "", "name", "Designer")
	shows := func(want bool, when string) {
		t.Helper()
		tt.Invalidate()
		tt.Frame()
		if got := tt.HasText(thinking); got != want {
			t.Fatalf("%s: capsule shown = %v, want %v: %q", when, got, want, tt.Texts())
		}
		if got := tt.HasText(botRoomClock(0)) || tt.HasText(botRoomClock(1)); got != want {
			t.Fatalf("%s: clock shown = %v, want %v: %q", when, got, want, tt.Texts())
		}
	}

	shows(false, "idle")
	event("thread_generating", `{"id":"`+thread+`","isGenerating":true}`)
	event("room_state_changed", `{"threadId":"`+thread+`","thinkingBotIds":["designer"]}`)
	shows(true, "a member thinks")
	event("generating_snapshot", `{"ids":[],"compacting":[]}`)
	shows(true, "after a snapshot without the room")

	// A window opened in the middle of the round never saw it start.
	delete(ux50Since, thread)
	shows(true, "without a start")

	event("thread_generating", `{"id":"`+thread+`","isGenerating":false,"reason":"reset"}`)
	shows(false, "after the round")
}
