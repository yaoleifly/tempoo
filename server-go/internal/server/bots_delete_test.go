package server

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
)

// Deleting a bot room takes what was stored under its chat along: its
// pictures could stay in the gallery, and its words in the search index.
func TestBotDeleteThreadTakesItsRowsAlong(t *testing.T) {
	ctx := context.Background()
	db, dir := openBotsServerTestDB(t)
	s := &Server{cfg: Config{DataDir: dir}, db: db, Bots: bots.NewOrchestrator(bots.NewRegistry(func() *sql.DB { return db }, dir))}
	h := &serverBotHost{s: s}

	const now = "2026-12-29T00:00:00.000Z"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	for _, id := range []string{"th_room", "th_other"} {
		exec(`INSERT INTO chat_threads (id, title, is_generating, created_at, updated_at) VALUES (?, 'Room', 1, ?, ?)`, id, now, now)
		exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, ?, '{}', ?, ?, ?)`, "m_"+id, id, now, now, now)
		exec(`INSERT INTO gallery_images (id, message_id, thread_id, thread_title, part_index, media_type, file_path, created_at) VALUES (?, ?, ?, 'Room', 0, 'image/png', '/x.png', ?)`, "g_"+id, "m_"+id, id, now)
		exec(`INSERT INTO messages_fts (message_id, thread_id, content) VALUES (?, ?, 'lighthouse')`, "m_"+id, id)
		exec(`INSERT INTO usage_records (id, message_id, thread_id, model, date, total_tokens, timestamp, created_at) VALUES (?, ?, ?, 'gpt', '2026-12-29', 10, ?, ?)`, "u_"+id, "m_"+id, id, now, now)
		exec(`INSERT INTO agent_missions (id, thread_id, root_message_id, title, objective, status, created_at, updated_at) VALUES (?, ?, ?, 'x', 'x', 'done', ?, ?)`, "am_"+id, id, "m_"+id, now, now)
	}
	count := func(table, id string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE thread_id = ?`, id).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return n
	}
	tables := []string{"chat_messages", "gallery_images", "messages_fts", "agent_missions", "usage_records"}
	counts := func(id string) (out []int) {
		for _, table := range tables {
			out = append(out, count(table, id))
		}
		return out
	}
	if err := h.DeleteThread(ctx, "th_room"); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if got := counts("th_room"); !slices.Equal(got, []int{0, 0, 0, 0, 0}) {
		t.Errorf("left of the deleted room %v: %v", tables, got)
	}
	if got := counts("th_other"); !slices.Equal(got, []int{1, 1, 1, 1, 1}) {
		t.Errorf("the other room %v: %v", tables, got)
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE id = 'th_room'`).Scan(&left); err != nil || left != 0 {
		t.Errorf("the thread is still there: %d %v", left, err)
	}
	if err := h.DeleteThread(ctx, "th_room"); err != nil {
		t.Errorf("deleting it again: %v", err)
	}

	// The connections go back to the pool as they came: whoever deletes next
	// takes the children along too.
	var conns []*sql.Conn
	for range db.Stats().MaxOpenConnections {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		var on int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
			t.Errorf("foreign_keys on a pooled connection: %d %v", on, err)
		}
	}
	for _, c := range conns {
		_ = c.Close()
	}
}
