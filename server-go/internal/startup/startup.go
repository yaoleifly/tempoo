// Package startup is G18c: the database half of Node's post-listen startup
// steps (runStartupSteps in electron/server.ts, Node 0842fcb64), run by Go
// on the migrated database before the Node child starts. In Node's order:
//
//   - references: backfillReferenceLinks, when no message holds a token
//     (it only records the migration); otherwise left to Node.
//   - cleanupStaleToolStates: interrupted tool / reasoning parts of recent
//     messages become output-error / done (updateMessageContent).
//   - resetStuckGenerations: isGenerating threads are reset. Which ones
//     were generating, and their updatedAt before the reset, is handed to
//     Node (ResetEnv names the file) so its resume pass still finds them.
//   - staleOpTraces: finalizeStaleAgentOpTraces, op traces a previous
//     process left 'running' become error (an error was recorded) or
//     aborted, ended at their last write.
//   - activitySnapshotIndex: ensureActivitySnapshotTierTimeIndex.
//   - nullMessageFields: fixNullMessageFieldsOnce.
//
// Node's own steps still run and find nothing left to do. A row Go cannot
// handle as Node does is left as it is, for Node's run. The rest of the
// startup steps (apiSpec, reindexObjectBodies, hashline, services, the
// legacy image sweep, resuming interrupted turns) stay in Node.
//
// Kill switch: ALMA_NODE_GEN_STARTUP=1 (or ALMA_NODE_GEN_OWNER /
// _REGISTRY): Go runs none of them.
package startup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgindex"
)

// ResetEnv is the Node child's variable naming the handoff file of
// resetStuckGenerations (Node reads it once and removes it).
const ResetEnv = "ALMA_GO_STARTUP_RESET"

// ResetFile is the handoff file's name in the data directory.
const ResetFile = ".go-startup-reset.json"

// InGo reports whether Go runs the startup steps.
func InGo() bool {
	return os.Getenv("ALMA_NODE_GEN_STARTUP") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// Reset is one thread resetStuckGenerations reset: what Node's resume pass
// read from it before the reset.
type Reset struct {
	ID        string  `json:"id"`
	Title     *string `json:"title"`
	Model     *string `json:"model"`
	UpdatedAt *string `json:"updatedAt"`
}

// Result is what a Run did and left.
type Result struct {
	Resets []Reset
	// Left names the steps (or rows) left to Node's own run.
	Left []string
	// Why is why the first of Left was (G468): a fixed phrase of the code.
	Why string
}

// Options are what Run takes from the server.
type Options struct {
	// Images is updateMessageContent's row and gallery-row write for a
	// message with gallery images (turns.RewriteImageRow), in tx; ok=false:
	// a row Go leaves to Node, before a write. nil: Node's.
	Images func(ctx context.Context, tx *sql.Tx, threadID, id string, msg *jsonx.Object, updatedAt string) (ok bool, err error)
}

// Run runs the steps on db, in Node's order. now is Date.now().
func Run(ctx context.Context, db *sql.DB, now time.Time) Result {
	return RunWith(ctx, db, now, Options{})
}

// RunWith is Run with the server's Options.
func RunWith(ctx context.Context, db *sql.DB, now time.Time, opts Options) Result {
	var res Result
	// A step left to Node leaves the ones after it too: Node then runs
	// them in its order (cleanupStaleToolStates' reindex after the
	// backfill, say).
	step := func(name string, f func() error) {
		if len(res.Left) > 0 {
			res.Left = append(res.Left, name)
			return
		}
		if err := f(); err != nil {
			res.Left = append(res.Left, name)
			if errors.Is(err, errLeave) {
				res.Why = leaveWhyOf(err)
				log.Printf("[startup] %s left to Node (%s)", name, res.Why)
				return
			}
			res.Why = "failed"
			log.Printf("[startup] %s failed: %v (Node's run does it)", name, err)
		}
	}
	step("references", func() error { return backfillReferenceLinks(ctx, db, now) })
	step("cleanupStaleToolStates", func() error { return cleanupStaleToolStates(ctx, db, now, opts) })
	step("resetStuckGenerations", func() error {
		r, err := resetStuckGenerations(ctx, db, now)
		res.Resets = r
		return err
	})
	step("staleOpTraces", func() error { return finalizeStaleOpTraces(ctx, db, now) })
	step("activitySnapshotIndex", func() error {
		_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_activity_snapshots_tier_time ON activity_snapshots(storage_tier, timestamp)`)
		return err
	})
	step("nullMessageFields", func() error { return fixNullMessageFieldsOnce(ctx, db, now) })
	return res
}

// WriteResets writes the handoff file (removing it when there is nothing
// to hand over).
func WriteResets(path string, resets []Reset) error {
	if len(resets) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(resets)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

var errLeave = errors.New("left to Node")

// jsISO is Date.prototype.toISOString.
func jsISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func hasMigrationRun(ctx context.Context, db *sql.DB, name string) bool {
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM migrations WHERE name = ?`, name).Scan(&one) == nil
}

func markMigrationComplete(ctx context.Context, db *sql.DB, name string, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO migrations (name, executed_at) VALUES (?, ?)`, name, jsISO(now))
	return err
}

// backfillReferenceLinks: with no message holding a token Node indexes
// nothing and records the migration. Messages with tokens: Node's.
// Walks chat_messages in bounded rowid slices so an unmigrated multi-hundred-MB
// table doesn't block with one ~511 ms scan. Rollback: ALMA_NO_BATCH_LEGACY_PROBES=1.
func backfillReferenceLinks(ctx context.Context, db *sql.DB, now time.Time) error {
	const name = "reference_links_backfill_v1"
	if hasMigrationRun(ctx, db, name) {
		return nil
	}
	if os.Getenv("ALMA_NO_BATCH_LEGACY_PROBES") == "1" {
		var one int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM chat_messages WHERE message LIKE '%](alma://%' LIMIT 1`).Scan(&one)
		if err == nil {
			return leave("reference tokens")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return markMigrationComplete(ctx, db, name, now)
	}
	const batch = int64(2000)
	var minID, maxID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MIN(rowid), 0), COALESCE(MAX(rowid), 0) FROM chat_messages`).Scan(&minID, &maxID); err != nil {
		return err
	}
	for lo := minID; maxID > 0 && lo <= maxID; lo += batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		hi := min(maxID, lo+batch-1)
		var one int
		err := db.QueryRowContext(ctx,
			`SELECT 1 FROM chat_messages WHERE rowid BETWEEN ? AND ? AND message LIKE '%](alma://%' LIMIT 1`,
			lo, hi).Scan(&one)
		if err == nil {
			return leave("reference tokens")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		runtime.Gosched()
	}
	return markMigrationComplete(ctx, db, name, now)
}

// unfinishedPartSQL: a message with a tool, reasoning or text part still
// marked as being made (a text in the conversation has its quotes escaped).
const unfinishedPartSQL = `(m.message LIKE '%"state":"input-available"%'
                        OR m.message LIKE '%"state":"input-streaming"%'
                        OR m.message LIKE '%"state":"streaming"%')`

// staleRowsSQL picks the messages cleanupStaleToolStates looks at (one ?,
// the cutoff, twice): recent ones, and those of a thread still marked
// generating however old they are. A reply's row is created when its turn
// starts, and a turn can run for hours: by age alone, a turn of 2 h 40 min
// cut off by a crash kept its last text and tools "in progress" for good
// (#652). They come first, so 100 recent rows can't push them out.
// CROSS JOIN: SQLite goes through the few generating threads, not through
// every message.
const staleRowsSQL = `SELECT id, message, thread_id FROM (
                     SELECT m.id, m.message, m.thread_id, m.created_at, 0 AS place FROM chat_threads t CROSS JOIN chat_messages m ON m.thread_id = t.id
                        WHERE t.is_generating = 1 AND m.created_at <= ? AND ` + unfinishedPartSQL + `
                     UNION ALL
                     SELECT m.id, m.message, m.thread_id, m.created_at, 1 FROM chat_messages m
                        WHERE m.created_at > ? AND ` + unfinishedPartSQL + `)
                     ORDER BY place, created_at DESC LIMIT 100`

// cleanupStaleToolStates mirrors Node's: the newest 100 recent messages
// that may hold a stuck part, and those of a turn that was cut off
// (staleRowsSQL), fixed one by one. Go
// stops (leaving that row and the rest to Node) at the first row Node's
// write would do more with than Go does here (not an assistant message,
// one that may produce gallery rows, text Go cannot index) or where
// Node's loop throws.
func cleanupStaleToolStates(ctx context.Context, db *sql.DB, now time.Time, opts Options) error {
	cutoff := jsISO(now.Add(-30 * time.Minute))
	rows, err := db.QueryContext(ctx, staleRowsSQL, cutoff, cutoff)
	if err != nil {
		return err
	}
	type row struct{ id, message, threadID string }
	var list []row
	for rows.Next() {
		var id, msg, threadID sql.NullString
		if err := rows.Scan(&id, &msg, &threadID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, row{id.String, msg.String, threadID.String})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	fixed := 0
	for _, r := range list {
		out, changed, err := fixStaleParts(r.message)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		if err := updateMessageContent(ctx, db, r.threadID, r.id, out, now, opts); err != nil {
			return err
		}
		fixed++
	}
	if fixed > 0 {
		log.Printf("[startup] fixed %d messages with stale tool/reasoning states", fixed)
	}
	return nil
}

// fixStaleParts is the loop body: the updated message (as Node's object
// would be stored) and whether a part changed. errLeave where Node's row
// is not Go's to write.
func fixStaleParts(raw string) (*jsonx.Object, bool, error) {
	if msgindexSurrogate(raw) {
		return nil, false, leave("lone surrogate")
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, false, leave("not JSON") // JSON.parse throws: Node's loop ends
	}
	msg, isObj := jsonx.AsObject(v)
	if !isObj {
		if v == nil {
			return nil, false, leave("null message") // msg.parts of null throws
		}
		return nil, false, nil // a primitive: msg.parts is undefined
	}
	partsV := msg.Val("parts")
	if !jsonx.Truthy(partsV) {
		return nil, false, nil
	}
	parts, isArr := partsV.([]any)
	if !isArr {
		return nil, false, leave("parts not an array") // .map is not a function
	}
	updated := false
	out := make([]any, len(parts))
	for i, pv := range parts {
		out[i] = pv
		if pv == nil {
			return nil, false, leave("null part") // part.type of null throws
		}
		part, isObj := jsonx.AsObject(pv)
		if !isObj {
			continue
		}
		typ, isStr := part.Val("type").(string)
		if !isStr {
			continue
		}
		state, _ := part.Val("state").(string)
		if (strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool") && (state == "input-streaming" || state == "input-available") {
			p := part.Clone()
			p.Set("state", "output-error")
			p.Set("errorText", "Interrupted (app restarted)")
			out[i] = p
			updated = true
			continue
		}
		if (typ == "reasoning" || typ == "text") && state == "streaming" {
			p := part.Clone()
			p.Set("state", "done")
			out[i] = p
			updated = true
		}
	}
	if !updated {
		return nil, false, nil
	}
	m := msg.Clone()
	m.Set("parts", out)
	return m, true, nil
}

func msgindexSurrogate(s string) bool {
	s = strings.ToLower(s)
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// updateMessageContent is databaseService.updateMessageContent for an
// assistant message: the row, the gallery rows (syncGalleryImagesForMessage:
// with no gallery image only its DELETE; with one, opts.Images, G468), the
// FTS row and the reference links. Anything else is errLeave, before a
// write.
func updateMessageContent(ctx context.Context, db *sql.DB, threadID, id string, msg *jsonx.Object, now time.Time, opts Options) error {
	if msg.Val("role") != "assistant" {
		return leave("not assistant") // a user message also gets its time clues indexed
	}
	if _, ok := msgindex.Tokenize(msgindex.Text(msg)); !ok {
		return leave("text not indexable")
	}
	stored := jsonx.MarshalString(msg)
	if strings.Contains(stored, `"type":"file"`) || strings.Contains(stored, `"image_base64"`) || strings.Contains(stored, `"image_cache_file"`) {
		// gallery rows: Node decodes the images, or Go's row-image code.
		if opts.Images == nil || threadID == "" {
			return leave("gallery images")
		}
		return updateImageRow(ctx, db, threadID, id, msg, now, opts)
	}
	res, err := db.ExecContext(ctx, `UPDATE chat_messages SET message = ?, updated_at = ? WHERE id = ?`, stored, jsISO(now), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
		return err
	}
	if err := msgindex.Reindex(ctx, db, id, now); err != nil {
		return fmt.Errorf("reindex %s: %w", id, err)
	}
	return nil
}

// The resume windows of resetStuckGenerations (STUCK_GENERATION_WINDOW_MS,
// INTERRUPTED_TOOL_WINDOW_MS) are Node's: it decides from the handoff.

// resetStuckGenerations is the reset half of Node's: every listed thread
// (getThreadListItems: no prompt-app threads) with isGenerating set gets
// updateThread(id, { isGenerating: false }), updatedAt included.
func resetStuckGenerations(ctx context.Context, db *sql.DB, now time.Time) ([]Reset, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, title, model, updated_at FROM chat_threads WHERE prompt_app_id IS NULL AND is_generating = 1
		ORDER BY is_favorited DESC, is_favorite_pinned DESC, favorite_pinned_order DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	var resets []Reset
	for rows.Next() {
		var r Reset
		var title, model, updated sql.NullString
		if err := rows.Scan(&r.ID, &title, &model, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		if title.Valid {
			r.Title = &title.String
		}
		if model.Valid {
			r.Model = &model.String
		}
		if updated.Valid {
			r.UpdatedAt = &updated.String
		}
		resets = append(resets, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	stamp := jsISO(now)
	for i, r := range resets {
		if _, err := db.ExecContext(ctx, `UPDATE chat_threads SET is_generating = 0, updated_at = ? WHERE id = ?`, stamp, r.ID); err != nil {
			return resets[:i], err
		}
		title := ""
		if r.Title != nil {
			title = *r.Title
		}
		log.Printf("[startup] reset stuck generation for thread: %s (%q)", r.ID, title)
	}
	if len(resets) > 0 {
		log.Printf("[startup] reset %d stuck generation(s)", len(resets))
	}
	return resets, nil
}

// StaleOpTracesSQL is databaseService.finalizeStaleAgentOpTraces: an
// op's row is born 'running' and only its turn's hooks stamp it, so a
// turn the process died in (a crash, a quit mid-reply) kept it 'running'
// for good (field report: 182 such rows, all over a day old; X:
// @ajia1206). Rows started before this process are stamped as finalize
// would have: error when an error was recorded, else aborted; ended at
// their last write; a reason no step recorded becomes unrecorded with the
// status' source.
const StaleOpTracesSQL = `UPDATE agent_op_traces SET
	status = CASE WHEN error_name IS NOT NULL THEN 'error' ELSE 'aborted' END,
	ended_at = COALESCE(ended_at, updated_at),
	duration_ms = MAX(duration_ms, COALESCE(CAST(ROUND((julianday(updated_at) - julianday(started_at)) * 86400000) AS INTEGER), 0)),
	turn_end_reason = CASE WHEN turn_end_reason_source = 'step' THEN turn_end_reason ELSE 'unrecorded' END,
	turn_end_reason_source = CASE WHEN turn_end_reason_source = 'step' THEN 'step'
		WHEN error_name IS NOT NULL THEN 'error' ELSE 'abort' END,
	error_message = CASE WHEN error_name IS NOT NULL THEN error_message ELSE COALESCE(error_message, 'Interrupted (app restarted)') END,
	updated_at = ?
	WHERE status = 'running' AND started_at < ?`

func finalizeStaleOpTraces(ctx context.Context, db *sql.DB, now time.Time) error {
	stamp := jsISO(now)
	r, err := db.ExecContext(ctx, StaleOpTracesSQL, stamp, stamp)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil
		}
		return err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		log.Printf("[startup] finalized %d stale op trace(s)", n)
	}
	return nil
}

// fixNullMessageFieldsOnce: once per database, NULL metadata becomes '{}'
// and NULL updated_at the row's created_at.
func fixNullMessageFieldsOnce(ctx context.Context, db *sql.DB, now time.Time) error {
	const name = "chat_messages_null_metadata_updated_at_v1"
	if hasMigrationRun(ctx, db, name) {
		return nil
	}
	a, err := db.ExecContext(ctx, `UPDATE chat_messages SET metadata = '{}' WHERE metadata IS NULL`)
	if err != nil {
		return err
	}
	b, err := db.ExecContext(ctx, `UPDATE chat_messages SET updated_at = created_at WHERE updated_at IS NULL`)
	if err != nil {
		return err
	}
	if err := markMigrationComplete(ctx, db, name, now); err != nil {
		return err
	}
	na, _ := a.RowsAffected()
	nb, _ := b.RowsAffected()
	log.Printf("[startup] chat_messages NULL fields: %d row update(s)", na+nb)
	return nil
}
