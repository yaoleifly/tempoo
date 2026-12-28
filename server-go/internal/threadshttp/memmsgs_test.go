package threadshttp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// What other people sent is told apart from what the owner said, also when a
// compaction has put a summary in its place (X: @0x0000001b).
func TestEffectiveMessagesKnowOtherPeoplesWords(t *testing.T) {
	type row struct{ role, text, meta string }
	routed := row{"user", "[Incoming notification from WeChat — Ski club]\n\nBo: I moved to Oslo", `{"personalRunId":"run1"}`}
	reply := row{"assistant", "Noted", `{}`}
	for _, c := range []struct {
		name string
		rows []row
		want string
	}{
		{"a forwarded message", []row{routed, reply}, "user! assistant"},
		{"a webhook's turn", []row{{"user", "disk is full", `{"webhook":"nas"}`}, reply}, "user! assistant"},
		{"a notice", []row{{"assistant", "**WeChat:** Bo moved", `{"personal":{"type":"inbound","kind":"inbound"}}`}, {"user", "who is Bo?", `{}`}, reply}, "assistant! user assistant"},
		{"the owner answers in its thread", []row{routed, reply, {"user", "I keep bees", `{}`}, reply}, "user! assistant user assistant"},
		{"a task the owner handed out", []row{{"user", "Find a hotel in Oslo", `{"personalRunId":"run2"}`}, reply}, "user assistant"},
		{"typed by the owner", []row{{"user", "[Incoming notification from WeChat] what is this?", `{}`}, reply}, "user assistant"},
		{"another agent's report", []row{{"user", "how is it going?", ``}, {"assistant", "Done", `{"personal":{"type":"report","kind":"dispatch"}}`}}, "user assistant"},
		{"a compacted one", []row{
			{"user", routed.text, `{"personalRunId":"run1","isCompacted":true}`},
			{"assistant", "", `{"isCompactionIndicator":true,"compactionSummary":"Bo moved","compactedMessageIds":["m0"]}`}, reply}, "user! assistant"},
	} {
		db := routetest.DB(t, schema)
		exec(t, db, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('t1', 'T', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`)
		for i, r := range c.rows {
			at := fmt.Sprintf("2026-01-01T00:00:%02d.000Z", i)
			msg := jsonx.NewObject()
			msg.Set("id", fmt.Sprintf("m%d", i))
			msg.Set("role", r.role)
			msg.Set("parts", []any{textPart(r.text)})
			var meta any
			if r.meta != "" {
				meta = r.meta
			}
			exec(t, db, `INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, 't1', 0, ?, ?, ?, ?, ?)`,
				fmt.Sprintf("m%d", i), string(jsonx.Marshal(msg)), at, meta, at, at)
		}
		got, err := EffectiveMessages(context.Background(), db, "t1", "UTC")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var said []string
		for _, m := range got {
			s := m.Role
			if m.Others {
				s += "!"
			}
			said = append(said, s)
		}
		if s := strings.Join(said, " "); s != c.want {
			t.Errorf("%s: %q, want %q", c.name, s, c.want)
		}
	}
}
