package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestBotsSidebarAlignsWithProjects: Bots, Rooms and their rows sit on the
// projects list's grid — the header's title where a project's name is, at
// its size; a bot's capsule as a chat's under its project; the empty
// projects fold's words where Add Project's are (Discord: WuSix).
func TestBotsSidebarAlignsWithProjects(t *testing.T) {
	a, _ := mvSeed(t)
	a.sidebarMode = "project"
	old := time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	a.sb.workspaces = append(a.sb.workspaces,
		api.Workspace{ID: "ws-e1", Name: "Empty1", CreatedAt: old, UpdatedAt: old},
		api.Workspace{ID: "ws-e2", Name: "Empty2", CreatedAt: old, UpdatedAt: old},
	)
	dm := a.current
	a.bots.loaded = true
	a.bots.bots = []api.BotProfile{{ID: "b1", Slug: "alma", Name: "Alma", Color: "#888", IsDefault: true, Enabled: true, DmThreadID: &dm}}
	a.bots.rooms = []api.BotRoom{{ThreadID: "room1", Title: "Design room"}}
	a.rcRoot().settingsTree = map[string]any{"ui": map[string]any{sbBotsUIKey: map[string]any{"bots": true, "rooms": true}}}
	a.sbTouch()
	tt := ui.NewTester(a.View, 1200, 800)
	mvFrames(tt, 10)

	// FindAll lists the labelled row, then the text inside it.
	find := func(s string) (row, text ui.Rect) {
		t.Helper()
		rs := tt.FindAll(s)
		if len(rs) < 2 {
			t.Fatalf("%q: %d matches", s, len(rs))
		}
		return rs[0], rs[1]
	}
	near := func(what string, got, want float32) {
		t.Helper()
		if math.Abs(float64(got-want)) > 0.6 {
			t.Errorf("%s: %.1f, want %.1f", what, got, want)
		}
	}
	_, proj := find("Lantern")
	_, bots := find("Bots")
	_, rooms := find("Rooms")
	near("Bots title x", bots.X, proj.X)
	near("Rooms title x", rooms.X, proj.X)
	near("Bots title height", bots.H, proj.H)
	_, manage := find("Manage")
	if manage.H < proj.H-1.5 {
		t.Errorf("Manage text %.1f tall, project name %.1f", manage.H, proj.H)
	}
	chat, _ := find("Hello")
	bot, _ := find("Alma")
	room, _ := find("Design room")
	for _, r := range []struct {
		n string
		r ui.Rect
	}{{"bot", bot}, {"room", room}} {
		near(r.n+" capsule x", r.r.X, chat.X)
		near(r.n+" capsule w", r.r.W, chat.W)
		near(r.n+" capsule h", r.r.H, chat.H)
	}
	_, add := find("Add project")
	_, idle := find("2 empty projects")
	near("empty projects text x", idle.X, add.X)
	mvShot(t, tt, "bots-sidebar-aligned")
}
