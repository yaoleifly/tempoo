package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

func pluginChatRig(t *testing.T) (*Server, *sql.DB, *bots.BotProfile) {
	t.Helper()
	ctx := context.Background()
	db, dir := openBotsServerTestDB(t)
	get := func() *sql.DB { return db }
	reg := bots.NewRegistry(get, dir)
	s := &Server{cfg: Config{DataDir: dir}, db: db, Bots: bots.NewOrchestrator(reg),
		Settings: &settings.Service{DB: get}, Workspaces: &workspaces.Service{DB: get}}
	if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{"llm", "custom"}, {"agent", "acp"}} {
		mustExec(t, db, `INSERT INTO providers (id, name, type, api_key, base_url, enabled, models, created_at, updated_at) VALUES (?, ?, ?, 'k', 'http://127.0.0.1:9/v1', 1, '[{"id":"m"}]', 'c', 'u')`, p[0], p[0], p[1])
	}
	model := "agent:m"
	b, err := reg.CreateBot(ctx, bots.CreateBotInput{Name: "Helper", Slug: "helper", Model: &model})
	if err != nil {
		t.Fatal(err)
	}
	return s, db, b
}

func pluginTurn(c pluginchannels.Chat) pluginchannels.Turn {
	return pluginchannels.Turn{Channel: "plugin:qq:qq", ChannelName: "QQ", Chat: c, Text: "[From: Ann] hello"}
}

func pluginFrame(t *testing.T, s *Server, model string, b *bots.BotProfile, turn pluginchannels.Turn) *jsonx.Object {
	t.Helper()
	frame, err := s.pluginChatFrame("th1", model, false, b, turn)
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	data, ok := jsonx.AsObject(o.Val("data"))
	if o.Val("type") != "generate_response" || !ok {
		t.Fatalf("frame %v", o)
	}
	return data
}

// A conversation with other people in it carries nothing of the owner's: it is
// isolated and incognito from the start. The owner's own is an ordinary one.
func TestPluginChatThreadOfOthersIsIsolated(t *testing.T) {
	ctx := context.Background()
	s, db, bot := pluginChatRig(t)
	for _, c := range []struct {
		chat  pluginchannels.Chat
		guest bool
	}{
		{pluginchannels.Chat{Key: "1", Name: "Team", Kind: pluginchannels.Group, Bot: bot.ID}, true},
		{pluginchannels.Chat{Key: "2", Name: "Ann", Kind: pluginchannels.Private}, true},
		{pluginchannels.Chat{Key: "4", Name: "Team", Kind: pluginchannels.Group, Mine: true}, true}, // a group is never only the owner's
		{pluginchannels.Chat{Key: "3", Name: "Me", Kind: pluginchannels.Private, Mine: true}, false},
	} {
		id, err := s.pluginChatThread(ctx, pluginTurn(c.chat))
		if err != nil {
			t.Fatalf("%s: %v", c.chat.Name, err)
		}
		var title string
		var incognito int
		if err := db.QueryRow(`SELECT title, is_incognito FROM chat_threads WHERE id = ?`, id).Scan(&title, &incognito); err != nil {
			t.Fatal(err)
		}
		if got := threadIsolated(ctx, db, id); got != c.guest || (incognito == 1) != c.guest {
			t.Errorf("%s: isolated %v, incognito %d, want %v", c.chat.Name, got, incognito, c.guest)
		}
		if title != "QQ · "+c.chat.Name {
			t.Errorf("title %q", title)
		}
	}
}

// The persona, the memory and the workspace of a turn are looked up by its
// thread: the owner's own chat must carry its bot there (#562).
func TestPluginChatConversationIsTheBots(t *testing.T) {
	ctx := context.Background()
	s, db, bot := pluginChatRig(t)
	id, err := s.pluginChatThread(ctx, pluginTurn(pluginchannels.Chat{Key: "3", Name: "Me", Kind: pluginchannels.Private, Mine: true, Bot: bot.ID}))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE chat_threads SET metadata = '{"kept":1}' WHERE id = ?`, id)
	if b, _ := s.resolveTurnBot(ctx, id, "", ""); b != nil && b.ID == bot.ID {
		t.Fatal("the thread has a bot already")
	}
	for range 2 { // the second turn finds it done
		if err := s.pluginChatOwn(ctx, db, id, bot.ID); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := s.resolveTurnBot(ctx, id, "", ""); b == nil || b.ID != bot.ID {
		t.Fatalf("the thread's bot: %+v", b)
	}
	soul, mem, who := s.threadBotPrompt(ctx, id)
	if soul != bot.SoulPath || mem != s.Bots.Registry.MemoryDir(bot) || !strings.Contains(who, "You are Helper (@") {
		t.Errorf("not the bot's persona: %q %q %.200q", soul, mem, who)
	}
	if env := s.botBashEnv(ctx, id); env["ALMA_BOT_ID"] != bot.ID {
		t.Errorf("commands run as %q", env["ALMA_BOT_ID"])
	}
	var meta string
	if err := db.QueryRow(`SELECT metadata FROM chat_threads WHERE id = ?`, id).Scan(&meta); err != nil || !strings.Contains(meta, `"kept":1`) {
		t.Errorf("metadata %s %v", meta, err)
	}
}

func TestPluginChatBotIsTheChosenOne(t *testing.T) {
	ctx := context.Background()
	s, db, bot := pluginChatRig(t)
	if b, err := s.pluginChatBot(ctx, pluginchannels.Chat{}); err != nil || b == nil || !b.IsDefault {
		t.Fatalf("no bot chosen: %+v %v", b, err)
	}
	if b, err := s.pluginChatBot(ctx, pluginchannels.Chat{Bot: bot.ID}); err != nil || b == nil || b.ID != bot.ID {
		t.Fatalf("the chosen bot: %+v %v", b, err)
	}
	// Somebody else's persona must not answer in its place.
	mustExec(t, db, `UPDATE bots SET enabled = 0 WHERE id = ?`, bot.ID)
	if b, err := s.pluginChatBot(ctx, pluginchannels.Chat{Bot: bot.ID}); err == nil {
		t.Fatalf("a bot that is off answers: %+v", b)
	}
	if b, err := s.pluginChatBot(ctx, pluginchannels.Chat{Bot: "gone"}); err == nil {
		t.Fatalf("a deleted bot answers: %+v", b)
	}
}

// Alma cannot take an agent's own tools away, so a chat without tools runs on
// a plain model or not at all.
func TestPluginChatWithoutToolsNeverRunsOnAnAgent(t *testing.T) {
	ctx := context.Background()
	s, db, bot := pluginChatRig(t)
	id, err := s.pluginChatThread(ctx, pluginTurn(pluginchannels.Chat{Key: "1", Name: "Team", Kind: pluginchannels.Group, Bot: bot.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if m, _, err := s.pluginChatModel(ctx, db, id, bot, true); err != nil || m != "agent:m" {
		t.Fatalf("with tools: %q %v", m, err)
	}
	if m, _, err := s.pluginChatModel(ctx, db, id, bot, false); err == nil {
		t.Fatalf("without tools it runs on %q", m)
	} else if !strings.Contains(err.Error(), "agent:m") {
		t.Fatalf("the reason names no model: %v", err)
	}
	mustExec(t, db, `INSERT OR REPLACE INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{"chat":{"defaultModel":"llm:m"}}', 'x', 'x')`)
	if m, _, err := s.pluginChatModel(ctx, db, id, bot, false); err != nil || m != "llm:m" {
		t.Fatalf("with a plain default model: %q %v", m, err)
	}
}

func TestPluginChatFrame(t *testing.T) {
	s, _, bot := pluginChatRig(t)
	others := pluginFrame(t, s, "llm:m", bot, pluginTurn(pluginchannels.Chat{Key: "1", Name: "Team", Kind: pluginchannels.Group}))
	guide, _ := others.Val("ephemeralContext").(string)
	if others.Val("noTools") != true || others.Val("source") != pluginchannels.Source || others.Has("botId") {
		t.Fatalf("a group's turn: %v", string(jsonx.Marshal(others)))
	}
	if !strings.Contains(guide, `"Helper"`) || !strings.Contains(guide, "PRIVACY FIREWALL") {
		t.Fatalf("a group's guide: %s", guide)
	}
	mine := pluginFrame(t, s, "llm:m", bot, pluginTurn(pluginchannels.Chat{Key: "3", Name: "Me", Kind: pluginchannels.Private, Mine: true, Tools: true}))
	guide, _ = mine.Val("ephemeralContext").(string)
	if mine.Has("noTools") || mine.Val("botId") != bot.ID || strings.Contains(guide, "PRIVACY FIREWALL") {
		t.Fatalf("the owner's turn: %v", string(jsonx.Marshal(mine)))
	}
}

// yetone/alma#512: what came with a message goes to the model as file parts,
// and an answer that is only a picture is an answer.
func TestPluginChatFiles(t *testing.T) {
	s, db, bot := pluginChatRig(t)
	pic := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(pic, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	turn := pluginTurn(pluginchannels.Chat{Key: "1", Kind: pluginchannels.Group})
	turn.Files = []pluginchannels.File{{Kind: pluginchannels.Image, Name: "a.png", Mime: "image/png", Path: pic}}
	user, _ := jsonx.AsObject(pluginFrame(t, s, "llm:m", bot, turn).Val("userMessage"))
	parts, _ := user.Val("parts").([]any)
	if len(parts) != 2 {
		t.Fatalf("parts: %s", jsonx.Marshal(user))
	}
	if p, _ := jsonx.AsObject(parts[1]); p.Val("type") != "file" || p.Val("url") != "data:image/png;base64,cG5n" || p.Val("mediaType") != "image/png" || p.Val("filename") != "a.png" {
		t.Errorf("the picture: %s", jsonx.Marshal(p))
	}

	mustExec(t, db, `INSERT OR IGNORE INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES ('th_main', 'Main', '{}', 'c', 'u')`)
	mustExec(t, db, `INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES ('m1', 'th_main', 0, '{"id":"m1","role":"assistant","parts":[{"type":"file","url":"data:image/png;base64,cG5n","mediaType":"image/png"}]}', 't', 'c', 'u')`)
	id, answer, err := lastAnswer(context.Background(), db, "th_main")
	if err != nil || id != "m1" || pluginchannels.AnswerText(answer) != "" {
		t.Fatalf("%q %v %v", id, answer, err)
	}
	files, done := pluginchannels.AnswerFiles(answer, t.TempDir())
	if done != nil {
		defer done()
	}
	if len(files) != 1 || files[0].Kind != pluginchannels.Image {
		t.Errorf("files: %+v", files)
	}
}

// A command the bot runs in a plugin's chat learns that chat's one address.
func TestBashChatIDOfAPluginChat(t *testing.T) {
	_, db, _ := pluginChatRig(t)
	add := func(id, thread, platform, chat string) {
		mustExec(t, db, `INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, 'T', '{}', 'c', 'u')`, thread)
		mustExec(t, db, `INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at) VALUES (?, ?, ?, 'u', ?, 1, 'c', 'u')`, id, platform, chat, thread)
	}
	add("a", "t1", "plugin:onebot:qq", "10001/42")
	add("b", "t2", "telegram", "-100")
	for thread, want := range map[string]string{"t1": "plugin:onebot:qq/10001/42", "t2": "-100", "t3": ""} {
		if got := bashChatID(context.Background(), db, thread); got != want {
			t.Errorf("%s: %q, want %q", thread, got, want)
		}
	}
}
