package server

import (
	"context"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
)

// A model chosen on the bot's page is the one its chat goes on with; a
// change of anything else leaves the chat's own (Discord: aike888).
func TestBotModelToChat(t *testing.T) {
	ctx := context.Background()
	s, db, sent := botChatServer(t)
	str := func(v string) *string { return &v }
	bot, err := s.Bots.Registry.CreateBot(ctx, bots.CreateBotInput{Name: "Designer", Slug: "designer", Model: str("openai:gpt-5")})
	if err != nil {
		t.Fatal(err)
	}
	edit := func(in bots.UpdateBotInput) {
		t.Helper()
		before, err := s.Bots.Registry.GetBot(ctx, bot.ID)
		if err != nil {
			t.Fatal(err)
		}
		after, err := s.Bots.Registry.UpdateBot(ctx, bot.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		s.botModelToChat(ctx, before, after)
	}
	edit(bots.UpdateBotInput{Model: str("openai:gpt-5.5")}) // no chat yet
	chat, _, _, err := s.newBotChat(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}
	is := func(model, effort string) {
		t.Helper()
		var m, e string
		if err := db.QueryRow(`SELECT COALESCE(model, ''), COALESCE(reasoning_effort, '') FROM chat_threads WHERE id = ?`, chat).Scan(&m, &e); err != nil {
			t.Fatal(err)
		}
		if m != model || e != effort {
			t.Fatalf("the chat is on %q %q, want %q %q", m, e, model, effort)
		}
	}

	*sent = nil
	edit(bots.UpdateBotInput{Model: str("anthropic:opus")})
	is("anthropic:opus", "medium") // the effort it was made with
	if got := strings.Join(*sent, ","); got != "thread_updated "+chat {
		t.Fatal("told the clients:", got)
	}

	// Another one chosen in the chat stays while the bot's does.
	if _, err := db.Exec(`UPDATE chat_threads SET model = 'openai:mini', reasoning_effort = 'low' WHERE id = ?`, chat); err != nil {
		t.Fatal(err)
	}
	*sent = nil
	edit(bots.UpdateBotInput{Name: str("Painter"), Model: str("anthropic:opus")})
	is("openai:mini", "low")
	if len(*sent) != 0 {
		t.Fatal("told the clients:", *sent)
	}

	edit(bots.UpdateBotInput{Model: str("openai:gpt-6"), ReasoningEffort: str("high")})
	is("openai:gpt-6", "high")
}
