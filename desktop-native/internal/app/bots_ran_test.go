package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestBotRanLabel(t *testing.T) {
	for _, c := range []struct{ bot, harness, model, want string }{
		{"Dev", "Claude Code", "Opus 5.6", "Claude Code · Opus 5.6"},
		{"Dev", "Alma", "Opus 5.6", "Alma · Opus 5.6"},
		{"Alma", "Alma", "Opus 5.6", "Opus 5.6"},
		{"Alma", "Claude Code", "Opus 5.6", "Claude Code · Opus 5.6"},
		{"Dev", "Pi", "Pi", "Pi"},
		{"Dev", "Pi", "", "Pi"},
		{"Dev", "", "Opus 5.6", ""}, // a message from before the server said
	} {
		if got := botRanLabel(c.bot, c.harness, c.model); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestBotHarness(t *testing.T) {
	for _, c := range []struct{ typ, name, want string }{
		{"acp", "Claude Code (ACP)", "Claude Code"},
		{"acp", "My agent", "My agent"},
		{"acp", "", "p"},
		{"claude-subscription", "Claude Subscription", "Alma"},
		{"openai", "OpenAI", "Alma"},
	} {
		if got := botHarness(&api.Model{ProviderID: "p", ProviderType: c.typ, ProviderName: c.name}); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// ranRoom is a room whose three bots run on two harnesses, the last of them
// moved from one to the other between two messages.
func ranRoom(t *testing.T) (*App, *threadState) {
	t.Helper()
	fxWithLang(t, "en")
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	const thread = "th_ran"
	cc, sub, long := "cc:opus", "sub:claude-opus-5-6", "own:qwen"
	a.models = []api.Model{
		{ProviderID: "cc", ProviderType: "acp", ProviderName: "Claude Code (ACP)", ID: "opus", Name: "Opus 5.6"},
		{ProviderID: "sub", ProviderType: "claude-subscription", ProviderName: "Claude Subscription", ID: "claude-opus-5-6", Name: "Claude Opus 5.6"},
		{ProviderID: "own", ProviderType: "acp", ProviderName: "An agent with quite a long name (ACP)", ID: "qwen", Name: "Qwen3 Coder 480B A35B Instruct FP8 Turbo"},
	}
	a.defaultModel = sub
	a.bots.bots = []api.BotProfile{
		{ID: "alma", Slug: "alma", Name: "Alma", Enabled: true, IsDefault: true},
		{ID: "dev", Slug: "dev", Name: "Developer", Model: &cc, Enabled: true},
		{ID: "des", Slug: "designer", Name: "Designer", Model: &sub, Enabled: true},
		{ID: "res", Slug: "researcher", Name: "Researcher", Model: &long, Enabled: true},
	}
	room := api.BotRoom{ThreadID: thread, Title: "Launch", Mode: "group"}
	for i, b := range a.bots.bots {
		room.Members = append(room.Members, api.BotRoomMember{BotID: b.ID, Slug: b.Slug, Name: b.Name, Color: []string{"#d97757", "#60a5fa", "#c084fc", "#4b7f6b"}[i], Role: "member", Enabled: true})
	}
	a.bots.rooms = []api.BotRoom{room}
	at := time.Now().Add(-10 * time.Minute)
	n := 0
	say := func(role, text string, who int, harness, model string) api.Message {
		n++
		m := botIMMsgAt(t, "m"+string(rune('a'+n)), role, at.Add(time.Duration(n)*5*time.Second), map[string]any{"type": "text", "text": text})
		if role == "assistant" {
			b := room.Members[who]
			ba := map[string]any{"botId": b.BotID, "slug": b.Slug, "name": b.Name, "color": b.Color}
			if harness != "" {
				ba["harness"], ba["modelName"] = harness, model
			}
			raw, _ := json.Marshal(ba)
			m.Metadata.Extra = map[string]json.RawMessage{"botAuthor": raw}
		}
		return m
	}
	ts := &threadState{id: thread, data: &api.ThreadWithMessages{Thread: api.Thread{ID: thread}}}
	ts.data.Messages = []api.Message{
		say("user", "Can someone look at the login page?", 0, "", ""),
		say("assistant", "On it.", 1, "Claude Code", "Opus 5.6"),
		say("assistant", "The button was behind the keyboard. Fixed.", 1, "Claude Code", "Opus 5.6"),
		say("assistant", "Ok.", 2, "", ""),
		say("assistant", "The spacing is right now.", 2, "Alma", "Claude Opus 5.6"),
		say("assistant", "Yes.", 3, "An agent with quite a long name", "Qwen3 Coder 480B A35B Instruct FP8 Turbo"),
		say("assistant", "I'll write it up.", 0, "Alma", "Claude Opus 5.6"),
	}
	a.states[thread] = ts
	return a, ts
}

// Each bot's group says what it was written with, once; one whose model
// changed says its name again; a bubble is as wide as its own words.
func TestRoomSaysWhatEachReplyRanOn(t *testing.T) {
	a, ts := ranRoom(t)
	for _, dark := range []bool{false, true} {
		tt := botIMTester(t, a, ts, dark, true, 700)
		botIMPump(tt)
		if n := len(tt.FindAll("Claude Code · Opus 5.6")); n != 1 { // its group, not the room's header
			t.Errorf("Developer's harness is on screen %d times, want 1: %q", n, tt.Texts())
		}
		if n := len(tt.FindAll("Alma · Claude Opus 5.6")); n != 1 {
			t.Errorf("Designer's harness is on screen %d times, want 1: %q", n, tt.Texts())
		}
		if n := len(tt.FindAll("Claude Opus 5.6")); n != 1 { // Alma on Alma: the model alone
			t.Errorf("Alma's model is on screen %d times: %q", n, tt.Texts())
		}
		name := map[bool]string{false: "bots-ran-light.png", true: "bots-ran-dark.png"}[dark]
		botIMShot(t, tt, name)
		// What each one's next turn runs on is in the members popover.
		tt.Click("Members")
		botIMPump(tt)
		for _, s := range []string{"Claude Code · Opus 5.6", "Alma · Claude Opus 5.6", "Claude Opus 5.6"} {
			if n := len(tt.FindAll(s)); n != 2 {
				t.Errorf("with the members open %q is on screen %d times, want 2: %q", s, n, tt.Texts())
			}
		}
		botIMShot(t, tt, strings.Replace(name, "bots-ran-", "bots-ran-members-", 1))
		tt.Click("Members")
		botIMPump(tt)
	}
	rows := a.botIMRows(ts, ts.data.Messages)
	heads := ""
	for _, r := range rows {
		if r.head {
			heads += "1"
		} else {
			heads += "0"
		}
	}
	if heads != "1101111" {
		t.Errorf("group heads %s", heads)
	}
	// The face beside a bubble is the one on the room's bar.
	if seed := botIMSeed(rows[3].s); seed != "designer" {
		t.Errorf("Designer's face is made from %q, on the room's bar from its slug", seed)
	}
}

// The chat view's author line names what wrote the reply, and keeps the
// handle on one from before the server said.
func TestAuthorBadgeSaysWhatWroteIt(t *testing.T) {
	a, ts := ranRoom(t)
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(360).Background(p.Background).Children(func() {
			for i := range ts.data.Messages {
				a.botAuthorBadge(c, p, &ts.data.Messages[i], false, false)
			}
		})
	}, 360, 240)
	tt.SetScale(2)
	botIMPump(tt)
	if !tt.HasText("Claude Code · Opus 5.6") || !tt.HasText("@designer") || tt.HasText("@dev") {
		t.Errorf("author lines: %q", tt.Texts())
	}
	botIMShot(t, tt, "bots-ran-badge.png")
}

// The "@" list says it beside the handle, and what a bot's own chat runs on
// follows its model, its chat's, the default.
func TestBotRunsLabels(t *testing.T) {
	a, _ := ranRoom(t)
	s := a.cmpRefS()
	s.search = ""
	s.analyze()
	a.cmpRefRoomBots(s, "th_ran")
	if len(s.bots) != 4 || s.bots[1].Subtitle != "@dev · Claude Code · Opus 5.6" || s.bots[0].Subtitle != "@alma · Claude Opus 5.6" {
		t.Errorf("the @ list: %+v", s.bots)
	}
	b := a.bots.bots[2]
	if got := a.botRunsLabel(&b); got != "Alma · Claude Opus 5.6" {
		t.Errorf("own: %q", got)
	}
	dm := "th_dm"
	b.Model, b.DmThreadID = nil, &dm
	a.threads = append(a.threads, api.Thread{ID: dm, Model: "cc:opus"})
	if got := a.botRunsLabel(&b); got != "Claude Code · Opus 5.6" {
		t.Errorf("its chat's: %q", got)
	}
	gone := "gone:model"
	b.Model = &gone
	if got := a.botRunsLabel(&b); got != "model" {
		t.Errorf("a model that is not on offer: %q", got)
	}
	bare := "claude-opus-5-6" // saved before the provider was
	b.Model = &bare
	if got := a.botRunsLabel(&b); got != "Alma · Claude Opus 5.6" {
		t.Errorf("a bare id: %q", got)
	}
}
