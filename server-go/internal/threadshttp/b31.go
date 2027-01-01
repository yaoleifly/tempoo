package threadshttp

// B31: batch delete in Go (PLAN.md "B31 design", step 3). With
// ALMA_GO_TURNS=1 (BeginWrite set) POST /api/threads/batch-delete deletes
// the rows here, thread by thread, each under the registry's write gate:
//
//   - a thread busy in Go (a generation, either owner, or a claimed send)
//     is skipped, as Node's skipGenerating check skips it;
//   - an idle one is deleted in ONE transaction, foreign keys on as on
//     every connection: databaseService.deleteThread (chat_messages, messages_fts,
//     reference_links/snippets, turn_contexts, chat_threads) and
//     deleteThreadDiffStatsCache, in Node's order. Node then runs
//     deleteThreadCore's in-memory half (threads-rt `deleted`: the chat
//     workspace's trash, ACP, terminals, thread_deleted) before the next
//     thread, so the broadcasts keep Node's order;
//   - a thread whose is_generating is 1 although Go holds nothing (a turn
//     Node started whose set has not reached Go yet, or a stale flag), or
//     whose transaction failed, is Node's: threads-rt `delete-one` runs
//     B29's re-check and deleteThreadCore for it.
//
// A body Go does not reproduce (skipGenerating present and falsy, no ids)
// defers to B29's Node op unchanged.
//
// PUT /api/threads/:id/goal (step 4): on a thread idle in Go (BeginWrite)
// and in the database (is_generating 0 inside the transaction) Go writes
// setGoalCore's metadata — pause, edit or a new goal — through
// msgtree.UpdateMetadata (updateThread's merge, activePath filter and
// updated_at in one transaction). Node's half runs after the commit, under
// the gate: threads-rt `goal-written` broadcasts goal_updated and, for a new
// goal, decides and starts the opening turn as setGoalCore does. Anything
// else (busy, a body or metadata Go does not reproduce, a missing thread)
// stays B29's `goal-set`.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgtree"
)

// batchDeleteOK is batchDeleteCore's 200 body, keys in its order.
type batchDeleteOK struct {
	DeletedCount int      `json:"deletedCount"`
	Deleted      []string `json:"deleted"`
	Skipped      []string `json:"skipped"`
}

// likeEscaper is batchDeleteCore's titlePattern.replace(/[\\%_]/g, ch => '\\' + ch).
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// batchDeleteIDs is batchDeleteCore's id set: the string threadIds in
// order, then the title matches, deduplicated in insertion order. ok=false:
// Node answers (skipGenerating falsy: Node aborts busy turns; no ids: its
// 400).
func batchDeleteIDs(ctx context.Context, db *sql.DB, in *jsonx.Object) ([]string, bool) {
	if in.Has("skipGenerating") && !jsonx.Truthy(in.Val("skipGenerating")) {
		return nil, false
	}
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if list, ok := in.Val("threadIds").([]any); ok {
		for _, v := range list {
			if id, ok := v.(string); ok {
				add(id)
			}
		}
	}
	if p, ok := in.Val("titlePattern").(string); ok && jsonx.TrimJS(p) != "" {
		trimmed := jsonx.TrimJS(p)
		likeArg := "%" + likeEscaper.Replace(trimmed) + "%"
		var (
			rows *sql.Rows
			err  error
		)
		if useThreadTitleFts(db, trimmed) {
			rows, err = db.QueryContext(ctx,
				`SELECT t.id FROM chat_threads_title_fts f JOIN chat_threads t ON t.rowid = f.rowid WHERE chat_threads_title_fts MATCH ? AND t.title LIKE ? ESCAPE '\' AND `+botlane.NotLane("t."),
				quoteFtsTrigram(trimmed), likeArg)
		} else {
			rows, err = db.QueryContext(ctx, `SELECT id FROM chat_threads WHERE title LIKE ? ESCAPE '\' AND `+botlane.NotLane(""), likeArg)
		}
		if err != nil {
			return nil, false
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, false
			}
			add(id)
		}
		if rows.Err() != nil {
			return nil, false
		}
	}
	return ids, len(ids) > 0
}

// batchDeleteGo serves the route; false = nothing was done, B29's Node op
// answers.
func (s *Service) batchDeleteGo(w http.ResponseWriter, r *http.Request, in *jsonx.Object) bool {
	if s.BeginWrite == nil {
		return false
	}
	db, err := s.db()
	if err != nil {
		return false
	}
	ctx := r.Context()
	ids, ok := batchDeleteIDs(ctx, db, in)
	if !ok {
		return false
	}
	out := batchDeleteOK{Deleted: []string{}, Skipped: []string{}}
	for _, id := range ids {
		if s.deleteOne(ctx, db, id, false) {
			out.Deleted = append(out.Deleted, id)
		} else {
			out.Skipped = append(out.Skipped, id)
		}
	}
	out.DeletedCount = len(out.Deleted)
	httpx.JSON(w, r, http.StatusOK, out)
	return true
}

// deleteOne is one thread of the loop: true = deleted. permanent skips
// Recently Deleted (the Telegram sweep's deletes).
func (s *Service) deleteOne(ctx context.Context, db *sql.DB, id string, permanent bool) bool {
	end, ok := s.BeginWrite(id)
	if !ok {
		log.Printf("[gen-b31] batch delete thread %s: busy in Go (skipped)", id)
		return false
	}
	// The gate stays open until Node's half answered: a send claimed
	// meanwhile waits for the delete and its broadcast.
	defer end()
	outcome, workspaceID := deleteThreadRows(ctx, db, id, permanent)
	switch outcome {
	case "deleted":
		log.Printf("[gen-b31] batch delete thread %s: Go deleted", id)
		s.deletedEffects(ctx, db, id, workspaceID, "gen-b31")
		return true
	case "missing":
		log.Printf("[gen-b31] batch delete thread %s: not found (skipped)", id)
		return false
	}
	log.Printf("[gen-b31] batch delete thread %s: %s, Node deletes", id, outcome)
	res, err := s.threadsRT(ctx, "delete-one", "threadId", id, "permanent", permanent)
	if err != nil {
		log.Printf("[gen-b31] batch delete thread %s: Node's delete did not answer: %v", id, err)
		return false
	}
	return res.Val("result") == "deleted"
}

// deleteThreadRows deletes the thread's rows in one transaction:
// "deleted" (with the thread's workspace_id), "missing", "generating"
// (is_generating is 1: nothing written) or "transaction failed". Unless
// permanent (or the chat is incognito) the rows are first copied to
// Recently Deleted (trash.go); such a chat keeps its folder, so the
// workspace_id handed back is "".
func deleteThreadRows(ctx context.Context, db *sql.DB, id string, permanent bool) (outcome, workspaceID string) {
	return deleteThreadRowsIf(ctx, db, id, permanent, false)
}

// DeleteThreadForGood deletes a chat whose turns the caller has already
// stopped (a bot room's, a lane's) and skips Recently Deleted. A chat that is
// already gone is no error.
func DeleteThreadForGood(ctx context.Context, db *sql.DB, id string) error {
	if outcome, _ := deleteThreadRowsIf(ctx, db, id, true, true); outcome != "deleted" && outcome != "missing" {
		return fmt.Errorf("the chat could not be deleted: %s", outcome)
	}
	return nil
}

// deleteThreadRowsIf is deleteThreadRows; with busy it also takes a chat that
// is marked as generating.
func deleteThreadRowsIf(ctx context.Context, db *sql.DB, id string, permanent, busy bool) (outcome, workspaceID string) {
	trashed := false
	outcome = "transaction failed"
	err := writeTx(ctx, db, func(tx *sql.Tx) error {
		var gen sql.NullInt64
		var ws sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT "is_generating", "workspace_id" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&gen, &ws)
		if errors.Is(err, sql.ErrNoRows) {
			outcome = "missing"
			return errDefer // rolls back, no log line
		}
		if err != nil {
			return err
		}
		if gen.Valid && gen.Int64 != 0 && !busy {
			outcome = "generating"
			return errDefer // rolls back, no log line
		}
		if !permanent {
			rows, err := rawRows(ctx, tx, `SELECT * FROM "chat_threads" WHERE "id" = ?`, id)
			if err != nil {
				return err
			}
			if len(rows) == 1 {
				if trashed, err = trashThread(ctx, tx, rows[0]); err != nil {
					return err
				}
			}
		}
		// databaseService.deleteThread, in its order.
		if _, err := tx.ExecContext(ctx, `DELETE FROM "chat_messages" WHERE "thread_id" = ?`, id); err != nil {
			return err
		}
		// Use persistent messages_fts_map (when backfilled) for O(log N) rowid
		// deletion (~0.05 ms vs ~90 ms full UNINDEXED messages_fts scan).
		usedFtsMap := false
		var ftsMapReady string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'fts_map_v1'`).Scan(&ftsMapReady); err == nil && ftsMapReady == "1" {
			var clFlag string
			contentless := tx.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'`).Scan(&clFlag) == nil && clFlag == "1"
			var derr error
			if contentless {
				_, derr = tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid IN (SELECT fts_rowid FROM messages_fts_map WHERE thread_id = ?)`, id)
			} else {
				_, derr = tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid IN (SELECT fts_rowid FROM messages_fts_map WHERE thread_id = ?) AND thread_id = ?`, id, id)
			}
			if derr == nil {
				_, _ = tx.ExecContext(ctx, `DELETE FROM messages_fts_map WHERE thread_id = ?`, id)
				usedFtsMap = true
			}
		}
		if !usedFtsMap {
			tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE thread_id = ?`, id) //nolint:errcheck // Node logs and goes on
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM reference_links WHERE thread_id = ?`, id); err == nil {
			tx.ExecContext(ctx, `DELETE FROM reference_snippets WHERE thread_id = ?`, id) //nolint:errcheck // Node's try/catch
		}
		tx.ExecContext(ctx, `DELETE FROM turn_contexts WHERE thread_id = ?`, id) //nolint:errcheck // Node's try/catch
		res, err := tx.ExecContext(ctx, `DELETE FROM "chat_threads" WHERE "id" = ?`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			outcome = "missing"
			return errDefer // rolls back, no log line
		}
		// deleteThreadDiffStatsCache.
		if _, err := tx.ExecContext(ctx, `DELETE FROM "thread_diff_stats_cache" WHERE "id" = ?`, id); err != nil {
			return err
		}
		outcome = "deleted"
		workspaceID = ws.String
		return nil
	})
	if err != nil && outcome == "deleted" {
		outcome = "transaction failed" // the commit failed
	}
	if outcome != "deleted" || trashed {
		workspaceID = ""
	}
	return outcome, workspaceID
}

// goalMaxUnits is MAX_CONDITION_LENGTH (electron/goal.ts), in UTF-16 units.
const goalMaxUnits = 4000

// cutUnits is s.slice(0, n) in UTF-16 units; ok=false when the cut would
// split a surrogate pair (JS keeps the lone half, Go cannot).
func cutUnits(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// goalWrite is setGoalCore's write for one body: the next goal and which
// branch made it ("create", "pause" or "edit"), computed from the metadata
// the transaction read; now is Date.now(). ErrDefer: Node's branch.
func goalWrite(cur *jsonx.Object, in *jsonx.Object, now float64) (next *jsonx.Object, kind string, err error) {
	raw, isStr := in.Val("condition").(string)
	if !isStr || strings.ContainsRune(raw, '\uFFFD') {
		return nil, "", errDefer
	}
	condition := jsonx.TrimJS(raw)
	if condition == "" {
		return nil, "", errDefer // Node's 400
	}
	cut, ok := cutUnits(condition, goalMaxUnits)
	if !ok {
		return nil, "", errDefer
	}
	// getGoal: metadata.goal with a string condition.
	var existing *jsonx.Object
	if v, has := cur.Get("goal"); has && v != nil {
		g, ok := jsonx.AsObject(v)
		if !ok {
			return nil, "", errDefer // a non-object goal: not reproduced
		}
		if _, ok := g.Val("condition").(string); ok {
			existing = g
		}
	}
	active := existing != nil && !jsonx.Truthy(existing.Val("achievedAt"))
	switch {
	case active && in.Has("paused"):
		next = existing.Clone()
		next.Delete("evalFailures") // evalFailures: undefined
		if jsonx.Truthy(in.Val("paused")) {
			next.Set("pausedAt", now)
		} else {
			next.Delete("pausedAt") // undefined: JSON.stringify drops it
		}
		return next, "pause", nil
	case active && jsonx.Truthy(in.Val("edit")):
		next = existing.Clone()
		next.Set("condition", cut)
		return next, "edit", nil
	}
	next = jsonx.NewObject()
	next.Set("condition", cut)
	next.Set("setAt", now)
	next.Set("turnsEvaluated", float64(0))
	return next, "create", nil
}

// goalSetGo serves PUT /api/threads/:id/goal; false = nothing was written,
// B29's Node op answers.
func (s *Service) goalSetGo(w http.ResponseWriter, r *http.Request, threadID string, in *jsonx.Object) bool {
	if s.BeginWrite == nil || threadID == "" {
		return false
	}
	db, err := s.db()
	if err != nil {
		return false
	}
	endWrite, ok := s.BeginWrite(threadID)
	if !ok {
		return false // busy in Go: B29 logs it and asks Node
	}
	ended := false
	end := func() {
		if !ended {
			ended = true
			endWrite()
		}
	}
	defer end()
	ctx := r.Context()
	var next *jsonx.Object
	var kind string
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		return msgtree.UpdateMetadata(ctx, tx, threadID, true, func(cur *jsonx.Object) (*jsonx.Object, error) {
			g, k, err := goalWrite(cur, in, float64(time.Now().UnixMilli()))
			if err != nil {
				return nil, err
			}
			next, kind = g, k
			upd := jsonx.NewObject()
			upd.Set("goal", g)
			return upd, nil
		})
	})
	if err != nil {
		return false
	}
	log.Printf("[gen-b31] goal thread %s: Go wrote goal (%s)", threadID, kind)
	// go-bridge(goal-start): a new goal's opening turn is sent from Go after
	// Node's broadcast (goStarts: Node only broadcasts), so it streams in Go
	// where Node's turn path allows.
	var model string
	if kind == "create" {
		model = s.goalOpeningModel(ctx, db, threadID, in)
	}
	started := false
	res, err := jsonx.NewObject(), error(nil)
	if !s.goalWrittenIdle(ctx, db, threadID, next, in, kind == "create", model != "") { // G23: g23rt.go
		res, err = s.threadsRT(ctx, "goal-written", "threadId", threadID, "goal", next, "body", in, "created", kind == "create", "goStarts", model != "")
	}
	if err != nil {
		log.Printf("[gen-b31] goal thread %s: Node's half did not answer: %v", threadID, err)
	} else {
		started = res.Val("started") == true
	}
	if err == nil && model != "" {
		// The claim must not wait on this request's own write gate.
		end()
		condition, _ := next.Val("condition").(string)
		var sentOK bool
		started, sentOK = s.goalStartInGo(threadID, model, condition)
		if !sentOK {
			res, err := s.threadsRT(ctx, "goal-start", "threadId", threadID, "goal", next, "body", in)
			if err != nil {
				log.Printf("[gen-b31] goal thread %s: Node's goal-start did not answer: %v", threadID, err)
			} else {
				started = res.Val("started") == true
			}
		}
	}
	out := jsonx.NewObject()
	out.Set("goal", next)
	out.Set("started", started)
	httpx.JSON(w, r, http.StatusOK, out)
	return true
}

// deleteMessageFTS mirrors msgindex.DeleteFTS without importing msgindex
// (which imports refs -> threadshttp): uses persistent messages_fts_map when
// backfilled for O(log N) rowid deletion and keeps the map clean so FTS5
// max-rowid reuse cannot cause stale cross-thread collisions. Errors are
// swallowed to match Node when FTS is not set up.
func deleteMessageFTS(ctx context.Context, tx dbtx, id string) {
	var ftsMapReady string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'fts_map_v1'`).Scan(&ftsMapReady); err == nil && ftsMapReady == "1" {
		var clFlag string
		contentless := tx.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'`).Scan(&clFlag) == nil && clFlag == "1"
		var mapped int64
		err := tx.QueryRowContext(ctx, `SELECT fts_rowid FROM messages_fts_map WHERE message_id = ?`, id).Scan(&mapped)
		if err == nil {
			if contentless {
				_, _ = tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ?`, mapped)
				_, _ = tx.ExecContext(ctx, `DELETE FROM messages_fts_map WHERE message_id = ?`, id)
				return
			}
			res, derr := tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ? AND message_id = ?`, mapped, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM messages_fts_map WHERE message_id = ?`, id)
			if derr == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					return
				}
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if contentless {
			return
		}
	}
	tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE message_id = ?`, id) //nolint:errcheck
}
