package app

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

const chPluginAnswer = `{"channels":[{"key":"plugin:qq-bridge:qq","plugin":"qq-bridge","name":"QQ","waiting":[` +
	`{"chat":"10001/42","name":"Reading club","kind":"group","sender":"Ann","at":"2026-12-27T01:00:00.000Z"},` +
	`{"chat":"10001/7","name":"Ben","kind":"private","sender":"Ben","at":"2026-12-27T00:59:00.000Z"}]}]}`

func chPluginHarness(t *testing.T, answer, look string) *settingsHarness {
	t.Helper()
	sh := newSettingsHarnessWith(t, "channels", 900, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/plugin-channels":
			_, _ = w.Write([]byte(answer))
		case "/api/bots":
			_, _ = w.Write([]byte(`{"bots":[{"id":"b1","name":"Alma","isDefault":true,"enabled":true},{"id":"b2","name":"Librarian","enabled":true}]}`))
		default:
			return false
		}
		return true
	})
	sh.a.settingsTree = map[string]any{"general": map[string]any{"theme": look}}
	sh.tt.SetDark(look == "dark")
	for i := 0; i < 400 && !sh.tt.HasText("Plugins"); i++ {
		sh.frames(1)
	}
	return sh
}

func (sh *settingsHarness) savedChats() []map[string]any { return chPluginChats(&sh.a.sw) }

// The Plugins tab is there once a plugin connects a network: a chat waits
// until it is allowed, and is then answered by the bot and in the way picked
// for it (#382).
func TestPluginChannelChats(t *testing.T) {
	sh := chPluginHarness(t, chPluginAnswer, "light")
	pageState[chState](&sh.a.sw, "channels").tab = chPluginTab
	for i := 0; i < 400 && !sh.a.bots.loaded; i++ {
		sh.frames(1)
	}
	sh.frames(20)
	for _, want := range []string{"QQ", "Waiting for your OK", "Reading club", "Group · Ann · 10001/42", "Ben", "Private chat · 10001/7"} {
		if !sh.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, sh.tt.Texts())
		}
	}
	chShot(sh.tt, "plugin-waiting.png")

	r := sh.tt.FindAll("Allow")
	if len(r) < 2 {
		t.Fatalf("Allow ×%d", len(r))
	}
	sh.tt.ClickAt(r[0].X+r[0].W/2, r[0].Y+r[0].H/2)
	sh.frames(20)
	sh.click(t, "This is me")
	sh.frames(20)
	chats := sh.savedChats()
	if len(chats) != 2 {
		t.Fatalf("allowed %v", chats)
	}
	g, me := chats[0], chats[1]
	if g["channel"] != "plugin:qq-bridge:qq" || g["chat"] != "10001/42" || g["name"] != "Reading club" || g["kind"] != "group" ||
		g["answer"] != "mention" || g["mine"] != false || g["tools"] != false {
		t.Fatalf("the group: %v", g)
	}
	if me["chat"] != "10001/7" || me["mine"] != true || me["tools"] != true {
		t.Fatalf("my own chat: %v", me)
	}
	if sh.tt.HasText("Waiting for your OK") {
		t.Fatal("an allowed chat still waits")
	}

	sh.click(t, "Replies when mentioned")
	sh.frames(40)
	sh.click(t, "Replies to every message")
	sh.frames(60)
	sh.click(t, "Alma")
	sh.frames(40)
	sh.click(t, "Librarian")
	sh.tt.Advance(400 * time.Millisecond)
	sh.frames(40)
	if g = sh.savedChats()[0]; g["answer"] != "always" || g["bot"] != "b2" {
		t.Fatalf("the group: %v", g)
	}
	sh.click(t, "Advanced")
	sh.frames(40)
	chShot(sh.tt, "plugin-allowed.png")
	sh.clickSwitch(t, "Let the bot use tools here")
	sh.frames(20)
	if g = sh.savedChats()[0]; g["tools"] != true {
		t.Fatalf("tools: %v", g)
	}
	sh.click(t, "Remove")
	sh.frames(20)
	if chats = sh.savedChats(); len(chats) != 1 || chats[0]["chat"] != "10001/7" {
		t.Fatalf("after Remove: %v", chats)
	}
	if !sh.tt.HasText("Waiting for your OK") {
		t.Fatal("a chat taken off the list isn't offered again")
	}
}

// Without a plugin that connects something there is no Plugins tab; chats
// allowed before keep it, and say that their plugin isn't running.
func TestPluginChannelsTabOnlyWhenUsed(t *testing.T) {
	sh := chPluginHarness(t, `{"channels":[]}`, "dark")
	st := pageState[chState](&sh.a.sw, "channels")
	if n := len(chTabsNow(&sh.a.sw, st)); n != len(chTabs) {
		t.Fatalf("%d tabs", n)
	}
	sh.a.sw.local = map[string]any{"pluginChannels": map[string]any{"chats": []any{
		map[string]any{"channel": "plugin:qq-bridge:qq", "channelName": "QQ", "chat": "42", "name": "Reading club", "kind": "group", "bot": "gone"}}}}
	if n := len(chTabsNow(&sh.a.sw, st)); n != len(chTabs)+1 {
		t.Fatalf("%d tabs with an allowed chat", n)
	}
	st.tab = chPluginTab
	sh.frames(40)
	for _, want := range []string{"QQ", "The plugin that connects this isn't running", "Reading club", "This bot was deleted. Pick another"} {
		if !sh.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, sh.tt.Texts())
		}
	}
	sh.click(t, "Advanced")
	sh.frames(40)
	chShot(sh.tt, "plugin-off.png")
}

// The bot's own page lists the chats of plugin channels it answers in, and
// takes over or gives back one (#562).
func TestPluginChatsOnTheBotsPage(t *testing.T) {
	sh := newSettingsHarnessWith(t, "bots", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/bots" {
			return false
		}
		_, _ = w.Write([]byte(`{"bots":[{"id":"mira","slug":"mira","name":"Mira","enabled":true},{"id":"alma","slug":"alma","name":"Alma","isDefault":true,"enabled":true}]}`))
		return true
	})
	sh.a.settingsTree = map[string]any{"pluginChannels": map[string]any{"chats": []any{
		map[string]any{"channel": "plugin:qq:qq", "channelName": "QQ", "chat": "1/7", "name": "Ben", "kind": "private", "mine": true, "bot": "mira"},
		map[string]any{"channel": "plugin:qq:qq", "channelName": "QQ", "chat": "1/42", "name": "Reading club", "kind": "group"},
	}}}
	sh.a.botsRefresh()
	for i := 0; i < 400 && !sh.tt.HasText("Ben"); i++ {
		sh.frames(1)
	}
	for _, want := range []string{"Ben", "QQ", "Unbind", "Keeps a conversation of its own"} {
		if !sh.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, sh.tt.Texts())
		}
	}
	// What can be added is the other chat only: Ben's is Mira's already.
	offered := func(want ...string) {
		t.Helper()
		sh.click(t, "Add a chat")
		sh.frames(2)
		if got := sh.tt.Menu(); !slices.Equal(got, want) {
			t.Fatalf("offered %q, want %q", got, want)
		}
	}
	offered("[QQ] Reading club · Alma", "-", "By chat ID…")
	sh.tt.CloseMenu()
	sh.frames(30)
	artThumbShot(t, sh.tt, "bots-plugin-chats")
	bot := func(i int) any { return sh.savedChats()[i]["bot"] }
	offered("[QQ] Reading club · Alma", "-", "By chat ID…")
	if err := sh.tt.ChooseMenuItem("[QQ] Reading club · Alma"); err != nil {
		t.Fatal(err)
	}
	sh.frames(20)
	if bot(0) != "mira" || bot(1) != "mira" {
		t.Fatalf("after taking the group: %v", sh.savedChats())
	}
	sh.click(t, "Unbind")
	sh.frames(20)
	if bot(0) != nil || bot(1) != "mira" || sh.savedChats()[0]["mine"] != true {
		t.Fatalf("after giving Ben's chat back: %v", sh.savedChats())
	}
	offered("[QQ] Ben · Alma", "-", "By chat ID…")
}
