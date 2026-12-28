package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func nrTestBots() []api.BotProfile {
	return []api.BotProfile{
		{ID: "alma", Slug: "alma", Name: "Alma", Color: "#7c6cf2", IsDefault: true, Enabled: true},
		{ID: "b-designer", Slug: "designer", Name: "Designer", Color: "#e0805a", Enabled: true},
		{ID: "b-pm", Slug: "pm", Name: "Product Manager", Color: "#3fa37a", Enabled: true},
		{ID: "b-off", Slug: "off", Name: "Sleeper", Color: "#888888", Enabled: false},
	}
}

// nrApp is an app whose sidebar shows three bots, talking to a fake
// alma-server that records the rooms created; its updates run when the
// test pumps them.
// nrRoomMembers is the room as 0.4.2855 stored it: the first member a lead.
func nrRoomMembers() []map[string]any {
	return []map[string]any{
		{"botId": "b-designer", "slug": "designer", "name": "Designer", "role": "lead", "enabled": true},
		{"botId": "b-pm", "slug": "pm", "name": "Product Manager", "role": "member", "enabled": true},
	}
}

func nrApp(t *testing.T) (*App, *ui.Tester, func(cond func() bool), func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var created []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/rooms":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			created = append(created, body)
			mu.Unlock()
			title, _ := body["title"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"threadId": "room-1", "title": title, "mode": "group", "maxConsecutiveTurns": 8,
				"members": nrRoomMembers(),
			})
		case r.URL.Path == "/api/bots":
			_ = json.NewEncoder(w).Encode(map[string]any{"bots": nrTestBots(), "proposals": []any{}})
		case r.URL.Path == "/api/rooms":
			mu.Lock()
			n := len(created)
			mu.Unlock()
			rooms := []map[string]any{}
			if n > 0 {
				rooms = append(rooms, map[string]any{"threadId": "room-1", "title": "Designer & Product Manager", "mode": "group", "members": nrRoomMembers()})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"rooms": rooms})
		case r.URL.Path == "/api/threads":
			now := time.Now().UTC().Format(time.RFC3339)
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "t1", "title": "Hello", "updatedAt": now}, {"id": "room-1", "title": "Designer & Product Manager", "updatedAt": now}})
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	a, _ := liveApp()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sidebarShown = true
	a.bots.bots = nrTestBots()
	a.bots.loaded = true
	a.settingsTree = map[string]any{"ui": map[string]any{sbBotsUIKey: map[string]any{"bots": true, "rooms": true}}}
	a.sbTouch()
	tt := ui.NewTester(a.View, 1100, 760)
	settle := func() {
		for i := 0; i < 30; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	settle()
	pump := func(cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
				tt.Frame()
			case <-deadline:
				t.Fatal("timed out")
			}
		}
		settle()
	}
	got := func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), created...)
	}
	return a, tt, pump, got
}

// nrClickLast clicks the last element showing s: the popover's, drawn
// after the sidebar's row of the same name.
func nrClickLast(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	all := tt.FindAll(s)
	if len(all) == 0 {
		t.Fatalf("no %q: %v", s, tt.Texts())
	}
	r := all[len(all)-1]
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	for i := 0; i < 4; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// A room is a group chat: one bot is enough (the user is in it too), a
// blank name is its members' names, and nothing about turns is sent.
func TestBotsNewRoomBody(t *testing.T) {
	a := New()
	a.bots.bots = nrTestBots()
	a.botsNewRoomOpen("bots", "")
	if _, ok := a.botsNewRoomBody(); ok {
		t.Fatal("a room with no bot can be created")
	}
	a.botsNewRoomToggle("b-off") // disabled bots don't count
	if _, ok := a.botsNewRoomBody(); ok {
		t.Fatal("a disabled bot counted")
	}
	a.botsNewRoomToggle("b-off")
	a.botsNewRoomOpen("bots", "b-designer")
	if got := a.bots.newRoom.members; len(got) != 1 || got[0] != "b-designer" {
		t.Fatalf("preselected %v", got)
	}
	body, ok := a.botsNewRoomBody()
	if !ok || body["title"] != "Designer" {
		t.Fatalf("one bot: %v %v", ok, body)
	}
	a.botsNewRoomToggle("b-pm")
	body, _ = a.botsNewRoomBody()
	if body["title"] != "Designer & Product Manager" {
		t.Fatalf("body %v", body)
	}
	for _, k := range []string{"mode", "maxConsecutiveTurns", "budgetUsd"} {
		if _, ok := body[k]; ok {
			t.Fatalf("%s went in: %v", k, body)
		}
	}
	if ids := body["memberBotIds"].([]string); strings.Join(ids, ",") != "b-designer,b-pm" {
		t.Fatalf("members %v", ids)
	}
	a.bots.newRoom.title = "  Launch Squad "
	body, _ = a.botsNewRoomBody()
	if body["title"] != "Launch Squad" {
		t.Fatalf("body %v", body)
	}
	a.botsNewRoomToggle("b-designer")
	if got := a.bots.newRoom.members; len(got) != 1 || got[0] != "b-pm" {
		t.Fatalf("after unpicking %v", got)
	}
	// Rooms' + drops from Bots while there is no Rooms header.
	a.botsNewRoomOpen("rooms", "")
	if a.bots.newRoom.anchor != "bots" || len(a.bots.newRoom.members) != 0 || a.bots.newRoom.title != "" {
		t.Fatalf("reopened %+v", a.bots.newRoom)
	}
}

func TestBotsNewRoomAutoTitle(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	for _, c := range []struct {
		names []string
		want  string
	}{
		{nil, ""},
		{[]string{"Ada"}, "Ada"},
		{[]string{"Ada", "Bo"}, "Ada & Bo"},
		{[]string{"Ada", "Bo", "Cy"}, "Ada, Bo & Cy"},
		{[]string{"Ada", "Bo", "Cy", "Di", "Ed"}, "Ada, Bo & 3 more"},
	} {
		if got := botsNewRoomAutoTitle(c.names); got != c.want {
			t.Errorf("%v: %q, want %q", c.names, got, c.want)
		}
	}
}

// Bots' + opens New room under its header: a name and the bots, nothing
// else. Picking bots names it; Create room makes the room, opens its conversation and lists it under Rooms.
func TestSidebarNewRoomCreate(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a, tt, pump, created := nrApp(t)

	hdr, ok := tt.Find("Bots")
	if !ok {
		t.Fatalf("no Bots header: %v", tt.Texts())
	}
	if err := tt.Click("New room"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !a.bots.newRoom.open || a.bots.newRoom.anchor != "bots" {
		t.Fatalf("popover state %+v", a.bots.newRoom)
	}
	name, ok := tt.Find("Cancel")
	if !ok {
		t.Fatalf("no popover: %v", tt.Texts())
	}
	if name.Y <= hdr.Y {
		t.Fatalf("the popover (y %.1f) is not under the header (y %.1f)", name.Y, hdr.Y)
	}
	if tt.HasText("Sleeper") {
		t.Fatal("a disabled bot is offered")
	}
	for _, gone := range []string{"Lead", "Roundtable", "Manual", "Max turns", "Budget $"} {
		if tt.HasText(gone) {
			t.Fatalf("%q is in New room: %v", gone, tt.Texts())
		}
	}

	tt.Key(0, ui.KeyEnter) // no bot: Enter does nothing
	tt.Frame()
	if len(created()) != 0 {
		t.Fatal("a room without bots was created")
	}
	nrClickLast(t, tt, "Designer")
	nrClickLast(t, tt, "Product Manager")
	tt.Frame()
	if got := a.botsNewRoomPlaceholder(); got != "Designer & Product Manager" {
		t.Fatalf("the name field offers %q", got)
	}

	if err := tt.Click("Create room"); err != nil {
		t.Fatal(err)
	}
	pump(func() bool { return !a.bots.newRoom.open })
	got := created()
	if len(got) != 1 {
		t.Fatalf("%d rooms created", len(got))
	}
	b := got[0]
	if b["title"] != "Designer & Product Manager" || b["mode"] != nil || b["maxConsecutiveTurns"] != nil {
		t.Fatalf("body %v", b)
	}
	if a.current != "room-1" {
		t.Fatalf("opened %q, not the room", a.current)
	}
	if _, ok := tt.Find("Rooms"); !ok {
		t.Fatalf("no Rooms group: %v", tt.Texts())
	}
	if len(tt.FindAll("Designer & Product Manager")) == 0 {
		t.Fatalf("no room row: %v", tt.Texts())
	}
	// The header lists the members by name; a group chat shows no roles,
	// even for a member 0.4.2855 stored as lead.
	pump(func() bool { return tt.HasText("Members") })
	for _, s := range tt.Texts() {
		if strings.Contains(s, "· Lead") || strings.Contains(s, "· Member") || strings.Contains(s, "· Rev") {
			t.Fatalf("role chip %q in a group room", s)
		}
	}
	if dir := os.Getenv("ALMA_SIDEBAR_SHOTS"); dir != "" {
		tt.SetScale(2)
		tt.Frame()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "newroom-created.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A bot's "New room with @slug" opens New room with it picked; Escape
// closes it, as a press outside does.
func TestSidebarNewRoomFromBotMenu(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a, tt, pump, created := nrApp(t)
	if err := tt.RightClick("Designer"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("New room with @designer"); err != nil {
		t.Fatalf("%v (menu %v)", err, tt.Menu())
	}
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if got := a.bots.newRoom.members; !a.bots.newRoom.open || len(got) != 1 || got[0] != "b-designer" {
		t.Fatalf("popover %+v", a.bots.newRoom)
	}
	if !tt.HasText("Create room") {
		t.Fatalf("texts %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	for i := 0; i < 30; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if a.bots.newRoom.open || tt.HasText("Cancel") {
		t.Fatal("Escape left the popover open")
	}

	// Reopened, a press outside closes it too.
	a.botsNewRoomOpen("bots", "")
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("Cancel") {
		t.Fatal("reopened popover not drawn")
	}
	tt.ClickAt(900, 600)
	tt.Frame()
	if a.bots.newRoom.open {
		t.Fatal("a press outside left it open")
	}
	if len(created()) != 0 {
		t.Fatal("closing created a room")
	}

	// Enter creates the room, whatever was clicked last.
	a.botsNewRoomOpen("bots", "b-designer")
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	nrClickLast(t, tt, "Product Manager")
	tt.Key(0, ui.KeyEnter)
	pump(func() bool { return !a.bots.newRoom.open })
	if got := created(); len(got) != 1 || got[0]["title"] != "Designer & Product Manager" || got[0]["mode"] != nil {
		t.Fatalf("Enter created %v", got)
	}
	if a.current != "room-1" {
		t.Fatalf("opened %q", a.current)
	}
}

// TestSidebarNewRoomShots writes the popover, light and dark, into
// $ALMA_SIDEBAR_SHOTS for design review; without it the test only draws.
func TestSidebarNewRoomShots(t *testing.T) {
	dir := os.Getenv("ALMA_SIDEBAR_SHOTS")
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	for _, th := range []string{"light", "dark"} {
		a, _ := liveApp()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
		defer srv.Close()
		a.client = api.NewClient(srv.URL)
		a.post = func(func()) {}
		a.sidebarShown = true
		a.bots.bots = nrTestBots()
		a.bots.loaded = true
		a.settingsTree = map[string]any{"general": map[string]any{"theme": th}, "ui": map[string]any{sbBotsUIKey: map[string]any{"bots": true}}}
		a.themeSetting = th
		a.sbTouch()
		a.botsNewRoomOpen("bots", "b-designer")
		a.botsNewRoomToggle("b-pm")
		tt := ui.NewTester(a.View, 1100, 720)
		tt.SetScale(2)
		tt.SetDark(th == "dark")
		for i := 0; i < 60; i++ {
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
		if !tt.HasText("Create room") {
			t.Fatalf("%s: popover not drawn: %v", th, tt.Texts())
		}
		if dir == "" {
			continue
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "newroom-"+th+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// yetone, 2026-12-20: a group room's header showed "Alma · Lead" — a group
// chat has no roles. Old lead rooms keep their labels.
func TestBotRoomRoleSuffix(t *testing.T) {
	for _, c := range []struct{ mode, role, want string }{
		{"group", "lead", ""},
		{"group", "reviewer", ""},
		{"group", "member", ""},
		{"lead", "lead", " · Lead"},
		{"roundtable", "reviewer", " · Rev"},
		{"lead", "member", ""},
	} {
		if got := botRoomRoleSuffix(c.mode, c.role); got != c.want {
			t.Errorf("botRoomRoleSuffix(%q, %q) = %q, want %q", c.mode, c.role, got, c.want)
		}
	}
}
