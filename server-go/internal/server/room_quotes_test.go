package server

import (
	"context"
	"fmt"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// RoomLog names whose message each owner message replies to: from the lines
// it read, a hidden one, or one older than them, on one connection.
func TestRoomLogNamesWhoTheOwnerRepliesTo(t *testing.T) {
	ctx := context.Background()
	db, dir := openBotsServerTestDB(t)
	db.SetMaxOpenConns(1)
	s := &Server{cfg: Config{DataDir: dir}, db: db}
	h := &serverBotHost{s: s, ths: &threadshttp.Service{DB: s.DB}}
	const at = "2026-12-26T10:00:00.000Z"
	if _, err := db.Exec(`INSERT INTO "chat_threads" ("id","title","created_at","updated_at") VALUES ('r','All',?,?),('other','x',?,?)`, at, at, at, at); err != nil {
		t.Fatal(err)
	}
	put := func(thread, id, role, text, meta string) {
		t.Helper()
		msg := fmt.Sprintf(`{"id":%q,"role":%q,"parts":[{"type":"text","text":%q}]}`, id, role, text)
		if _, err := db.Exec(`INSERT INTO "chat_messages" ("id","thread_id","message","timestamp","metadata","created_at","updated_at") VALUES (?,?,?,?,?,?,?)`,
			thread+"--"+id, thread, msg, at, meta, at, at); err != nil {
			t.Fatal(err)
		}
	}
	by := func(slug, more string) string {
		return fmt.Sprintf(`{"botAuthor":{"botId":"b-%s","name":%q,"slug":%q}%s}`, slug, slug, slug, more)
	}
	reply := func(id, role string) string {
		return fmt.Sprintf(`{"replyTo":{"messageId":%q,"threadId":"r","role":%q,"excerpt":"quoted"}}`, id, role)
	}
	put("other", "x1", "assistant", "elsewhere", by("dev", ""))
	put("r", "old", "assistant", "an old post", by("designer", ""))
	put("r", "alma", "assistant", "from Alma", `{}`)
	put("r", "dup", "assistant", "from Alma", by("dev", `,"personalDuplicateOf":"alma"`))
	put("r", "h0", "user", "plain", `{}`)
	put("r", "h1", "user", "啥", reply("r--old", "assistant"))
	put("r", "h2", "user", "by the message's own id", reply("alma", "assistant"))
	put("r", "h3", "user", "a hidden repeat", reply("r--dup", "assistant"))
	put("r", "h4", "user", "mine", reply("r--h0", "user"))
	put("r", "h5", "user", "gone", reply("r--deleted", "assistant"))
	put("r", "h6", "user", "another chat's", reply("other--x1", "assistant"))
	put("r", "h7", "user", "1. why?", `{"replyTo":{"messageId":"r--old","role":"assistant","excerpt":"a"},"cites":[{"messageId":"r--old","text":"a","note":"why?"},{"messageId":"r--alma","text":"b"}]}`)

	want := map[string]string{
		"r--h0": "",
		"r--h1": "bot/b-designer/designer/designer quoted ",
		"r--h2": "bot/alma/Alma/alma quoted ",
		"r--h3": "bot/b-dev/dev/dev quoted ",
		"r--h4": "human/// quoted ",
		"r--h5": "/// quoted ",
		"r--h6": "/// quoted ",
		"r--h7": "bot/b-designer/designer/designer a why?|bot/alma/Alma/alma b ",
	}
	if bots.DefaultBotID != "alma" {
		want["r--h2"] = "bot/" + bots.DefaultBotID + "/Alma/alma quoted "
		want["r--h7"] = "bot/b-designer/designer/designer a why?|bot/" + bots.DefaultBotID + "/Alma/alma b "
	}
	// 60: every quoted message is in the window; 8: the older ones are not.
	for _, limit := range []int{60, 8} {
		seen := 0
		for _, l := range h.RoomLog(ctx, "r", limit) {
			w, ok := want[l.ID]
			if !ok {
				continue
			}
			seen++
			got := ""
			for i, q := range l.Quotes {
				if i > 0 {
					got += "|"
				}
				got += fmt.Sprintf("%s/%s/%s/%s %s %s", q.Kind, q.BotID, q.Name, q.Slug, q.Text, q.Note)
			}
			if got != w {
				t.Errorf("limit %d, %s: quotes %q, want %q", limit, l.ID, got, w)
			}
		}
		if seen != len(want) {
			t.Errorf("limit %d: %d of %d owner messages shown", limit, seen, len(want))
		}
	}
}
