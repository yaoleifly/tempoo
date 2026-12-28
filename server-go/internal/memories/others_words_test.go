package memories

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// A chat group's messages reach Alma as notifications, and memory kept them as
// facts about the owner (X: @0x0000001b).
func TestOtherPeoplesWordsAreNotTheOwnersMemory(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())
	toolmodel.SetPluginsEmpty(func() bool { return true })
	t.Cleanup(func() { toolmodel.SetPluginsEmpty(nil) })
	part := func(text string) []any {
		o := jsonx.NewObject()
		o.Set("type", "text")
		o.Set("text", text)
		return []any{o}
	}
	const group = "[Incoming notification from WeChat — Ski club]\n\n小波：我搬到奥斯陆了，下周请大家来家里吃饭"
	routed := TurnMessage{Role: "user", Parts: part(group), Others: true}
	reply := TurnMessage{Role: "assistant", Parts: part("Noted")}
	said := TurnMessage{Role: "user", Parts: part("I keep bees in the garden behind my house")}
	for _, c := range []struct {
		name      string
		turn      []TurnMessage
		kept      string
		has, lack []string
	}{
		{name: "the turn a notification started", turn: []TurnMessage{said, reply, routed, reply}},
		{name: "the owner's own word in that thread", turn: []TurnMessage{routed, reply, said, reply}, kept: "Keeps bees",
			has:  []string{"others: [Incoming notification", "user: I keep bees", `Lines that start with \"others:\"`},
			lack: []string{"user: [Incoming", "The user writes in Chinese"}},
		{name: "a notice before the owner's word", turn: []TurnMessage{{Role: "assistant", Parts: part("**WeChat:** Bo moved"), Others: true}, said, reply}, kept: "Keeps bees",
			has: []string{"others: **WeChat:** Bo moved", `Lines that start with \"others:\"`}},
		{name: "nobody else", turn: []TurnMessage{said, reply}, kept: "Keeps bees", lack: []string{"others:"}},
	} {
		db := routetest.DB(t, g322Schema+`
ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER;
ALTER TABLE chat_threads ADD COLUMN model TEXT;
ALTER TABLE chat_threads ADD COLUMN updated_at TEXT;
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, metadata TEXT);
CREATE TABLE channel_mappings (thread_id TEXT, platform TEXT, external_user_id TEXT, external_chat_id TEXT, is_active INTEGER, attached INTEGER);`)
		llm := mockllm.New()
		t.Cleanup(llm.Close)
		exec(t, db, `INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P', 'custom', 'k', ?, 'c', 'u')`, llm.URL+"/v1")
		exec(t, db, `INSERT OR REPLACE INTO chat_threads (id, model) VALUES ('t1', 'p1:chat')`)
		exec(t, db, `INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"memory":{"toolModel":"p1:tool"}}')`)
		llm.SetDefault(mockllm.Reply{Text: `[{"content":"Keeps bees","operation":"add"}]`})
		dbf := func() *sql.DB { return db }
		s := wordsService(db, &fakeEmbed{noProvider: true})
		s.Gen = &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf}}
		s.Register(router.New(""))
		if _, err := s.AfterTurn(context.Background(), TurnMemory{ThreadID: "t1", MessageID: "a1", HostZone: "UTC", TimeSamples: []string{"4:05:06 AM", "3:04:05 PM"},
			Messages: func(context.Context, string) ([]TurnMessage, error) { return c.turn, nil }}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var kept string
		if err := db.QueryRow(`SELECT COALESCE(GROUP_CONCAT(content, '; '), '') FROM memories`).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept != c.kept {
			t.Errorf("%s: remembered %q, want %q", c.name, kept, c.kept)
		}
		reqs := llm.Requests()
		if c.kept == "" {
			if len(reqs) != 0 {
				t.Errorf("%s: the model was asked %d times", c.name, len(reqs))
			}
			continue
		}
		if len(reqs) == 0 {
			t.Errorf("%s: the model was not asked", c.name)
			continue
		}
		var body string
		for _, r := range reqs {
			body += string(r.Body)
		}
		for _, w := range c.has {
			if !strings.Contains(body, w) {
				t.Errorf("%s: the request lacks %q", c.name, w)
			}
		}
		for _, w := range c.lack {
			if strings.Contains(body, w) {
				t.Errorf("%s: the request has %q", c.name, w)
			}
		}
	}
}
