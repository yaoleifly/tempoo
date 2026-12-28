package startup

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// FixtureMarker is the migrations row the fixture leaves: its executed_at
// is the fixture's clock, which DataDump uses to tell a timestamp a
// startup step wrote from a seeded one.
const FixtureMarker = "ct_startup_fixture"

// Fixture seeds a migrated database with what the startup steps (and the
// existing-data schema steps) act on: recent messages with stuck tool /
// reasoning parts (assistant ones Go fixes; a user one, one with an image
// file part and a stale one it leaves), threads stuck generating (recent
// and old, one a prompt-app thread), NULL metadata (updated_at is NOT
// NULL in today's table), providers
// whose available_models need normalizing, messages for an FTS rebuild
// (the FTS version forgotten), a candidate for the gallery rebuild that
// yields no image, the NULL-fix migration forgotten, and op traces a dead
// process left running (one with an error recorded, one with a step's
// reason) beside a finished one.
func Fixture(ctx context.Context, db *sql.DB, now time.Time) error {
	ts := func(d time.Duration) string { return jsISO(now.Add(-d)) }
	msg := func(id, thread string, age time.Duration, body string) []any {
		return []any{`INSERT INTO chat_messages (id, thread_id, message, timestamp, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, '{}', ?, ?)`, id, thread, body, ts(age), ts(age), ts(age)}
	}
	thread := func(id, title string, generating int, age time.Duration) []any {
		return []any{`INSERT INTO chat_threads (id, title, model, is_generating, created_at, updated_at) VALUES (?, ?, 'p:m', ?, ?, ?)`, id, title, generating, ts(age), ts(age)}
	}
	stmts := [][]any{
		{`INSERT INTO migrations (name, executed_at) VALUES (?, ?)`, FixtureMarker, jsISO(now)},
		{`DELETE FROM migrations WHERE name = 'chat_messages_null_metadata_updated_at_v1'`},
		{`INSERT OR IGNORE INTO migrations (name, executed_at) VALUES ('reference_links_backfill_v1', ?)`, ts(time.Hour)},
		{`DELETE FROM fts_metadata WHERE key = 'version'`},
		{`INSERT INTO prompt_apps (id, name, prompt_template, created_at, updated_at) VALUES ('pa', 'App', '', ?, ?)`, ts(time.Hour), ts(time.Hour)},
		thread("t-gen-recent", "Recent stuck", 1, time.Minute),
		thread("t-gen-old", "Old stuck", 1, 72*time.Hour),
		thread("t-idle", "Idle", 0, 2*time.Minute),
		thread("t-pa", "Prompt app", 1, time.Minute),
		{`UPDATE chat_threads SET prompt_app_id = 'pa' WHERE id = 't-pa'`},
		msg("m-user", "t-gen-recent", 6*time.Minute, `{"id":"m-user","role":"user","parts":[{"type":"text","text":"hello 你好 world"}]}`),
		msg("m-tool", "t-gen-recent", 5*time.Minute, `{"id":"m-tool","role":"assistant","parts":[{"type":"text","text":"running"},{"type":"tool-Bash","toolCallId":"c1","state":"input-available","input":{"command":"ls"}},{"type":"dynamic-tool","toolName":"x","toolCallId":"c2","state":"input-streaming","errorText":"old"},{"type":"tool-Read","toolCallId":"c3","state":"output-available","output":"ok"}],"metadata":{"model":"p:m"}}`),
		msg("m-reason", "t-idle", 4*time.Minute, `{"role":"assistant","id":"m-reason","parts":[{"state":"streaming","type":"reasoning","text":"think"},{"type":"text","text":"see @[x](alma://thread/t-idle)"}]}`),
		msg("m-stale-old", "t-gen-old", 2*time.Hour, `{"id":"m-stale-old","role":"assistant","parts":[{"type":"tool-Bash","toolCallId":"c9","state":"input-available"},{"type":"text","text":"still at","state":"streaming"}]}`),
		msg("m-idle-old", "t-idle", 2*time.Hour, `{"id":"m-idle-old","role":"assistant","parts":[{"type":"tool-Bash","toolCallId":"c8","state":"input-available"}]}`),
		msg("m-pdf", "t-idle", 3*time.Minute, `{"id":"m-pdf","role":"assistant","parts":[{"type":"file","mediaType":"application/pdf","url":"file:///x.pdf"},{"type":"text","text":"a pdf"}]}`),
		msg("m-plain", "t-idle", 2*time.Minute, `{"id":"m-plain","role":"assistant","parts":[{"type":"text","text":"plain 1e2 \u00e9"}]}`),
		{`UPDATE chat_messages SET metadata = NULL WHERE id = 'm-plain'`},
		{`INSERT INTO providers (id, name, type, api_key, models, available_models, enabled, created_at, updated_at) VALUES
			('p-ids', 'A', 'openai', '', '["a","b",""]', '[{"id":"a","name":"A"},{"name":"no id"},"junk"]', 1, '', ''),
			('p-old', 'B', 'openai', '', '[{"id":"o1","name":"Old","capabilities":{"vision":true}},{"id":"o2","capabilityOverrides":null},{"id":""}]', '[]', 1, '', ''),
			('p-cache', 'C', 'openai', '', '["c2"]', '', 1, '', ''),
			('p-ok', 'D', 'openai', '', '["d"]', '[{"id":"d","name":"D","x":1.50}]', 1, '', '')`},
		{`INSERT INTO agent_op_traces (id, message_id, thread_id, status, turn_end_reason, turn_end_reason_source, error_name, error_message, duration_ms, started_at, ended_at, created_at, updated_at) VALUES
			('op_t-gen-old--a', 't-gen-old--a', 't-gen-old', 'running', 'unrecorded', 'pending', NULL, NULL, 0, ?, NULL, ?, ?),
			('op_t-idle--a', 't-idle--a', 't-idle', 'running', 'unrecorded', 'pending', 'AI_APICallError', 'User not found. (HTTP 401)', 0, ?, NULL, ?, ?),
			('op_t-idle--b', 't-idle--b', 't-idle', 'running', 'end_turn', 'step', NULL, NULL, 0, ?, NULL, ?, ?),
			('op_t-idle--c', 't-idle--c', 't-idle', 'completed', 'stop', 'finish', NULL, NULL, 900, ?, ?, ?, ?)`,
			ts(72 * time.Hour), ts(72 * time.Hour), ts(72*time.Hour - 1500*time.Millisecond),
			ts(time.Hour), ts(time.Hour), ts(time.Hour - 1200*time.Millisecond),
			ts(time.Minute), ts(time.Minute), ts(time.Minute - 40*time.Second),
			ts(time.Hour), ts(time.Hour - 900*time.Millisecond), ts(time.Hour), ts(time.Hour - 900*time.Millisecond)},
		{`INSERT INTO provider_models_cache (id, provider_id, models, fetched_at, created_at, updated_at) VALUES ('pc', 'p-cache', '[{"id":"c1","name":"C1","n":1.0}]', ?, ?, ?)`, ts(time.Hour), ts(time.Hour), ts(time.Hour)},
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s[0].(string), s[1:]...); err != nil {
			return fmt.Errorf("%s: %w", firstWords(s[0].(string)), err)
		}
	}
	return nil
}

func firstWords(q string) string {
	f := strings.Fields(q)
	if len(f) > 4 {
		f = f[:4]
	}
	return strings.Join(f, " ")
}

var isoRe = lazyre.New(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)

// DataDump prints the rows the startup steps touch, with every timestamp
// later than the fixture's clock shown as <now> (when a step ran differs
// from run to run; whether it wrote one does not).
func DataDump(ctx context.Context, db *sql.DB) (string, error) {
	var at string
	if err := db.QueryRowContext(ctx, `SELECT executed_at FROM migrations WHERE name = ?`, FixtureMarker).Scan(&at); err != nil {
		return "", fmt.Errorf("no fixture marker: %w", err)
	}
	norm := func(s string) string {
		return isoRe.ReplaceAllStringFunc(s, func(t string) string {
			if t > at {
				return "<now>"
			}
			return t
		})
	}
	var b strings.Builder
	for _, q := range []string{
		`SELECT id, title, is_generating, updated_at FROM chat_threads ORDER BY id`,
		`SELECT id, message, metadata, updated_at FROM chat_messages ORDER BY id`,
		`SELECT message_id, thread_id, content FROM messages_fts ORDER BY message_id`,
		`SELECT from_uri, to_uri, to_kind, label, thread_id, message_id, slot_id, role, source, created_at FROM reference_links ORDER BY from_uri, to_uri`,
		`SELECT id, models, available_models FROM providers ORDER BY id`,
		`SELECT id, message_id FROM gallery_images ORDER BY id`,
		`SELECT key, value FROM gallery_cache_meta ORDER BY key`,
		`SELECT key, value FROM fts_metadata ORDER BY key`,
		`SELECT name, executed_at FROM migrations WHERE name IN ('reference_links_backfill_v1', 'chat_messages_null_metadata_updated_at_v1') ORDER BY name`,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'activity_snapshots' ORDER BY name`,
		`SELECT id, status, turn_end_reason, turn_end_reason_source, error_name, error_message, duration_ms, ended_at, updated_at FROM agent_op_traces ORDER BY id`,
	} {
		fmt.Fprintf(&b, "## %s\n", q)
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			return "", err
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return "", err
			}
			cells := make([]string, len(vals))
			for i, v := range vals {
				if !v.Valid {
					cells[i] = "NULL"
				} else {
					cells[i] = norm(v.String)
				}
			}
			b.WriteString(strings.Join(cells, " | ") + "\n")
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
