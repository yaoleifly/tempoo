package server

import (
	"context"
	"database/sql"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

func botRanDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db, dir := openBotsServerTestDB(t)
	const at = "2026-12-28T10:00:00.000Z"
	for _, p := range [][4]string{
		{"cc", "Claude Code (ACP)", "acp", `[{"id":"opus","name":"Opus 5.6"}]`},
		{"mine", "My agent", "acp", `[]`},
		{"blank", " (ACP)", "acp", `[]`},
		{"sub", "Claude Subscription", "claude-subscription", `[{"id":"claude-opus-5-6","name":"Claude Opus 5.6"}]`},
		{"oll", "Ollama", "ollama", `[{"id":"qwen3:8b","name":"qwen3:8b"}]`},
	} {
		if _, err := db.Exec(`INSERT INTO "providers" ("id","name","type","models","available_models","api_key","enabled","created_at","updated_at") VALUES (?,?,?,'[]',?,'k',1,?,?)`,
			p[0], p[1], p[2], p[3], at, at); err != nil {
			t.Fatal(err)
		}
	}
	return db, dir
}

// An ACP provider is the harness; everything else runs in Alma's own loop.
func TestBotRan(t *testing.T) {
	db, _ := botRanDB(t)
	for key, want := range map[string][2]string{
		"cc:opus":             {"Claude Code", "Opus 5.6"},
		"cc:gone":             {"Claude Code", "gone"},
		"mine:default":        {"My agent", "default"},
		"blank:x":             {"blank", "x"},
		"sub:claude-opus-5-6": {"Alma", "Claude Opus 5.6"},
		"oll:qwen3:8b":        {"Alma", "qwen3:8b"},
		"plugin.a:big":        {"Alma", "big"},
		"bare":                {"Alma", "bare"},
	} {
		if h, m := botRan(context.Background(), db, key); [2]string{h, m} != want {
			t.Errorf("%s: %s · %s, want %v", key, h, m, want)
		}
	}
}

// A room post keeps what it ran on when the bot and the provider change.
func TestRoomPostKeepsWhatItRanOn(t *testing.T) {
	ctx := context.Background()
	db, dir := botRanDB(t)
	s := &Server{cfg: Config{DataDir: dir}, db: db}
	h := &serverBotHost{s: s, ths: &threadshttp.Service{DB: s.DB}}
	const at = "2026-12-28T10:00:00.000Z"
	if _, err := db.Exec(`INSERT INTO "chat_threads" ("id","title","created_at","updated_at") VALUES ('r','All',?,?)`, at, at); err != nil {
		t.Fatal(err)
	}
	author := func(id string) *jsonx.Object {
		t.Helper()
		var raw string
		if err := db.QueryRow(`SELECT "metadata" FROM "chat_messages" WHERE "id" = ?`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		v, _ := jsonx.Parse([]byte(raw))
		md, _ := jsonx.AsObject(v)
		ba, _ := jsonx.AsObject(md.Val("botAuthor"))
		return ba
	}
	ran := h.PostRoomMessage(ctx, "r", "hello", &bots.BotAuthorMeta{BotID: "b", Slug: "dev", Name: "Dev", Model: "cc:opus"}, nil, "bot-room")
	bare := h.PostRoomMessage(ctx, "r", "typed without its provider", &bots.BotAuthorMeta{BotID: "b", Slug: "dev", Name: "Dev", Model: "qwen3:8b"}, nil, "bot-room")
	posted := h.PostRoomMessage(ctx, "r", "by a command", &bots.BotAuthorMeta{BotID: "b", Slug: "dev", Name: "Dev"}, nil, "room-post")
	if _, err := db.Exec(`DELETE FROM "providers"`); err != nil {
		t.Fatal(err)
	}
	if a := author(ran); a.Val("harness") != "Claude Code" || a.Val("modelName") != "Opus 5.6" || a.Val("model") != "cc:opus" {
		t.Errorf("a turn's post: %s", jsonx.Marshal(a))
	}
	if a := author(bare); a.Val("harness") != "Alma" || a.Val("model") != "oll:qwen3:8b" {
		t.Errorf("a bare model: %s", jsonx.Marshal(a))
	}
	// Not known: nothing is claimed.
	if a := author(posted); a.Val("harness") != nil || a.Val("model") != nil {
		t.Errorf("a post with no turn: %s", jsonx.Marshal(a))
	}
}

// A bot's reply in its own chat says it too, by the model of the attempt
// that wrote it.
func TestBotAuthorNamesTheTurnsModel(t *testing.T) {
	ctx := context.Background()
	db, dir := botRanDB(t)
	reg := bots.NewRegistry(func() *sql.DB { return db }, dir)
	s := &Server{cfg: Config{DataDir: dir}, db: db, Bots: bots.NewOrchestrator(reg)}
	if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}
	des, err := reg.CreateBot(ctx, bots.CreateBotInput{Name: "Designer", Slug: "designer"})
	if err != nil {
		t.Fatal(err)
	}
	send := turnprep.EnteredSend{BotID: des.ID, Model: "cc:opus"}
	s.botPromptOverrides(ctx, "dm", send)
	if a := s.botAuthorForThread(ctx, "dm"); a == nil || a.Val("harness") != "Claude Code" {
		t.Fatalf("first attempt: %s", jsonx.Marshal(a))
	}
	send.Retry = &nodebridge.TurnRetryState{Model: "sub:claude-opus-5-6"}
	s.botPromptOverrides(ctx, "dm", send)
	if a := s.botAuthorForThread(ctx, "dm"); a == nil || a.Val("harness") != "Alma" || a.Val("modelName") != "Claude Opus 5.6" {
		t.Fatalf("the backup: %s", jsonx.Marshal(a))
	}
}
