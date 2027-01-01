package server

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// Codex keeps every conversation of its own under ~/.codex/sessions, next to
// the ones the user has in the Codex CLI. For a chat Alma holds, that is a
// second copy, and a scheduled task left a new one each run. Codex can keep a
// session in memory only (acp.Settings.Ephemeral); the user picks where.

// codexEphemeral is whether the thread's Codex sessions are not saved: the
// switch of the thread's scene, scheduled runs or chats. It goes by the
// thread and not by the turn, so that a reply typed into a scheduled run's
// chat stays in the session that has its context. False for another agent.
// electron/codex-ephemeral.ts is its twin.
func codexEphemeral(ctx context.Context, db *sql.DB, threadID string, row *jsonx.Object) bool {
	if db == nil || !providers.IsCodexACP(row) {
		return false
	}
	var raw string
	if db.QueryRowContext(ctx, `SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default'`).Scan(&raw) != nil {
		return false
	}
	chats, scheduled := acpsession.EphemeralFromSettings([]byte(raw))
	if chats == scheduled {
		return chats
	}
	if scheduledThread(ctx, db, threadID, []byte(raw)) {
		return scheduled
	}
	return chats
}

// scheduledThread is whether Alma starts the thread's turns on a schedule: a
// scheduled task's run (a bot's routine is one too), or the heartbeat's
// thread.
func scheduledThread(ctx context.Context, db *sql.DB, threadID string, settings []byte) bool {
	var hb struct {
		Heartbeat struct {
			ThreadID any `json:"threadId"`
		} `json:"heartbeat"`
	}
	if json.Unmarshal(settings, &hb) == nil && threadID != "" && hb.Heartbeat.ThreadID == threadID {
		return true
	}
	var title, meta sql.NullString
	if db.QueryRowContext(ctx, `SELECT "title", "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&title, &meta) != nil {
		return false
	}
	t := jsonx.NewObject()
	t.Set("title", title.String)
	if v, err := jsonx.Parse([]byte(meta.String)); err == nil {
		t.Set("metadata", v)
	}
	cron, err := threadshttp.IsCronThread(t)
	return err == nil && cron
}
