package bots

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// ownerReply posts text as the owner's reply to the quoted messages.
func (g *groupFixture) ownerReply(t *testing.T, text string, quotes ...RoomQuote) {
	t.Helper()
	id := g.host.human(text)
	g.host.mu.Lock()
	g.host.log[len(g.host.log)-1].Quotes = quotes
	g.host.mu.Unlock()
	if err := g.orch.OnUserMessage(g.ctx, g.room.ThreadID, id, text); err != nil {
		t.Fatal(err)
	}
}

func quoteOfBot(b *BotProfile, text string) RoomQuote {
	return RoomQuote{ID: "q_" + b.Slug, Kind: "bot", BotID: b.ID, Name: b.Name, Slug: b.Slug, Text: text}
}

// The owner replied "啥" to Designer's message, and every member read a
// bare "啥": "看不到，我们收到消息时只有发送人和内容".
func TestRoomMembersSeeWhatTheOwnerRepliesTo(t *testing.T) {
	g := newGroupFixture(t)
	g.host.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable":false}`)
	g.ownerReply(t, "啥", quoteOfBot(g.des, "我收回刚才那句"))
	g.waitTurns(t, 3)
	for _, turn := range g.turns() {
		who := g.des.Name + " (@designer)"
		if turn.BotID == g.des.ID {
			who += " — you"
		}
		if want := "[Owner (User), replying to " + who + "]:\n> 我收回刚才那句\n啥"; !strings.Contains(turn.UserText, want) {
			t.Errorf("%s was shown %q, want it to hold %q", g.slugOf(turn.BotID), turn.UserText, want)
		}
		if !strings.HasPrefix(turn.UserText, "[") {
			t.Errorf("%s: a delta must start with [: %q", g.slugOf(turn.BotID), turn.UserText)
		}
		if !strings.Contains(turn.EphemeralContext, "replying to Name (@slug)") {
			t.Errorf("%s is not told how a reply reads", g.slugOf(turn.BotID))
		}
	}
}

func TestRoomReplyIsRoutedToTheQuotedBot(t *testing.T) {
	g := newGroupFixture(t)
	members := g.orch.memberProfiles(g.ctx, g.room)
	var mu sync.Mutex
	var asked []string
	mode := "me"
	g.host.smallFn = func(prompt, _ string) string {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, prompt)
		return `{"responseMode":"` + mode + `"}`
	}
	route := func(text string, quotes ...RoomQuote) []string {
		return g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, text, RoomLine{ID: "h", Kind: "human", Text: text, Quotes: quotes})
	}
	des := quoteOfBot(g.des, "我收回刚才那句")

	if only := route("啥", des); !slices.Equal(only, []string{g.des.ID}) {
		t.Errorf("a reply to Designer wakes %v, want Designer", only)
	}
	if p := asked[0]; !strings.Contains(p, "Named agents: "+g.des.Name+" (@designer)\n") || !strings.Contains(p, "It replies to "+g.des.Name+" (@designer): > 我收回刚才那句") {
		t.Errorf("the router is not told what the message replies to: %q", p)
	}
	if only := route("@developer 你怎么看", des); !slices.Equal(only, []string{g.dev.ID}) {
		t.Errorf("a name in the text wins over the quote: got %v, want Developer", only)
	}
	mode = "each"
	if only := route("你们看不到我回复的是谁吗？", des); only != nil {
		t.Errorf("a question to the room wakes %v, want everyone", only)
	}
	mode, asked = "me", nil
	if only := route("@all 看下", des); only != nil {
		t.Errorf("@all wakes %v, want everyone", only)
	}
	if only := route("啥", RoomQuote{ID: "x", Kind: "human", Text: "我自己说的"}); only != nil {
		t.Errorf("a reply to the owner's own message wakes %v, want everyone", only)
	}
	if only := route("啥", RoomQuote{ID: "x", Kind: "bot", BotID: "gone", Name: "Gone", Slug: "gone"}); only != nil {
		t.Errorf("a reply to a bot that left wakes %v, want everyone", only)
	}
	if len(asked) != 0 {
		t.Errorf("the router was asked with nobody addressed: %q", asked)
	}
}

func TestRoomReplyWakesOnlyTheQuotedBot(t *testing.T) {
	g := newGroupFixture(t)
	g.host.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable":false}`)
	g.ownerReply(t, "啥", quoteOfBot(g.des, "我收回刚才那句"))
	g.waitTurns(t, 1)
	time.Sleep(50 * time.Millisecond)
	if got := g.started(); !slices.Equal(got, []string{g.des.ID}) {
		t.Fatalf("woken: %v, want only Designer", got)
	}
}

func TestRoomLineForms(t *testing.T) {
	des := RoomQuote{Kind: "bot", BotID: "d", Name: "Designer", Slug: "designer", Text: "first"}
	alma := RoomQuote{Kind: "bot", BotID: DefaultBotID, Name: "Alma", Slug: "alma", Text: "second"}
	line := func(text string, quotes ...RoomQuote) RoomLine {
		return RoomLine{Kind: "human", Text: text, Quotes: quotes}
	}
	noted, bare, gone, own := des, des, RoomQuote{Text: "old"}, RoomQuote{Kind: "human", Text: "mine"}
	noted.Note, bare.Text = "why this?", ""
	for _, c := range []struct {
		name        string
		line        RoomLine
		full, brief string
	}{
		{"plain", line("hi"), "[Owner (User)]: hi", "Owner (User)"},
		{"own message of the reader", line("hi", alma), "[Owner (User), replying to Alma (@alma) — you]:\n> second\nhi", `Owner (User), replying to Alma (@alma) — you "second"`},
		{"two passages", line("hi", des, alma), "[Owner (User), quoting 2 passages]:\n> 1. Designer (@designer): first\n> 2. Alma (@alma) — you: second\nhi", `Owner (User), replying to Designer (@designer) "first" and Alma (@alma) — you "second"`},
		{"note", line("see above", noted), "[Owner (User), replying to Designer (@designer)]:\n> first\n(on this passage: why this?)\nsee above", `Owner (User), replying to Designer (@designer) "first"`},
		{"note that is the text", line("1. why this?", noted), "[Owner (User), replying to Designer (@designer)]:\n> first\n1. why this?", `Owner (User), replying to Designer (@designer) "first"`},
		{"no text", line("hi", bare), "[Owner (User), replying to Designer (@designer)]:\n> (no text — an attachment or tool output)\nhi", `Owner (User), replying to Designer (@designer) "(no text — an attachment or tool output)"`},
		{"message gone", line("hi", gone), "[Owner (User), replying to an earlier message]:\n> old\nhi", `Owner (User), replying to an earlier message "old"`},
		{"the owner's own", line("hi", own), "[Owner (User), replying to Owner (User)]:\n> mine\nhi", `Owner (User), replying to Owner (User) "mine"`},
	} {
		if got := roomLineFull(c.line, DefaultBotID, 2000); got != c.full {
			t.Errorf("%s: full = %q, want %q", c.name, got, c.full)
		}
		if got := roomLineBrief(c.line, DefaultBotID); got != c.brief {
			t.Errorf("%s: brief = %q, want %q", c.name, got, c.brief)
		}
	}
	if got := roomHeldLine(line("a\nb", des), 200); got != `  [Owner (User), replying to Designer (@designer) "first"]: a b` {
		t.Errorf("held line = %q", got)
	}
}

func TestRoomTriageSeesTheReply(t *testing.T) {
	g := newGroupFixture(t)
	h := RoomLine{ID: "h", Kind: "human", Text: "啥", Seq: 1, At: time.Now(), Quotes: []RoomQuote{quoteOfBot(g.des, "我收回刚才那句")}}
	peer := RoomLine{ID: "b", Kind: "bot", BotID: g.dev.ID, Name: g.dev.Name, Slug: g.dev.Slug, Text: "嗯", Seq: 2, At: time.Now()}
	in := g.orch.roomTriageInput(g.ctx, g.room, g.des, []RoomLine{h, peer}, []RoomLine{peer}, nil, false, 1)
	want := `[Owner (User), replying to ` + g.des.Name + ` (@designer) — you "我收回刚才那句"]: 啥`
	if n := strings.Count(in, want); n != 2 {
		t.Fatalf("triage shows %q %d times, want 2 (context and task progress):\n%s", want, n, in)
	}
}
