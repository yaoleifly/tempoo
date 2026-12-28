package telegrambridge

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

// NO_REPLY is Alma choosing not to speak; a group got it as a message.
func TestSilentReplyIsNotSent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rec := &sendRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":77}}`), nil }}
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY);`)
	s := New(Config{Logf: func(string, ...any) {}, Send: rec.send, RT: (&rtLog{}).rt, DB: func() *sql.DB { return db }})
	b := newBot(s, "br")
	t.Cleanup(b.cancel)
	for _, c := range []struct {
		text, early string
		sent        bool
	}{
		{"NO_REPLY", "", false},
		{"**NO_REPLY**\n", "", false},
		{"Let me see.NO_REPLY", "Let me see.", false},
		{"NO_REPLY is the word it uses.", "", true},
	} {
		if err := b.deliverResponse(&gen{chatID: -100, threadID: "t1", accumulatedText: c.text, earlySentText: c.early}, "t1", ""); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(rec.take(), "\n"); (got != "") != c.sent {
			t.Errorf("%q sent %q", c.text, got)
		}
	}
}

// Several outputs of one turn arrive as parts of one reply: the group got
// "NO_REPLYNO_REPLYNO_REPLY", and an answer with NO_REPLY stuck to it
// (Discord: doraemon).
func TestSilentPartsAreNotSent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rec := &sendRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":77}}`), nil }}
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY);`)
	s := New(Config{Logf: func(string, ...any) {}, Send: rec.send, RT: (&rtLog{}).rt, DB: func() *sql.DB { return db }})
	b := newBot(s, "br")
	t.Cleanup(b.cancel)
	for _, c := range []struct {
		parts []string
		want  string
	}{
		{[]string{"NO_REPLY", "NO_REPLY", "NO_REPLY"}, ""},
		{[]string{"NO_REPLY", "Here it is."}, "Here it is."},
		// Not the words above: the same text is not sent twice within 30 s.
		{[]string{"That is all.", "NO_REPLY"}, "That is all."},
	} {
		g := &gen{chatID: -100, threadID: "t1"}
		for i, p := range c.parts {
			g.addDeltaText([]string{"m1", "m2", "m3"}[i], p, true)
		}
		if err := b.deliverResponse(g, "t1", ""); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(rec.take(), "\n")
		if c.want == "" && got != "" || !strings.Contains(got, c.want) || strings.Contains(got, "NO_REPLY") {
			t.Errorf("%q sent %q", c.parts, got)
		}
	}
}
