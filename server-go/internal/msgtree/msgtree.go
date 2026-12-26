// Package msgtree inserts a new chat_messages row the way Node's
// databaseService.addMessage does on its new-row path, in ONE SQLite
// transaction (CLAUDE.md rule 9; PLAN.md "B25 design"):
//
//  1. beginReplaceAtSlot, when replaceAt is set: activePath truncated before
//     the target, the tail saved under savedTails[target] (a target not on
//     the path is a no-op);
//  2. the INSERT;
//  3. for a user participation, the chronology merge (no updated_at);
//  4. the thread's updated_at;
//  5. the activePath append, when asked.
//
// Every metadata write is updateThread's: `{...existing, ...updates}` (an
// existing key keeps its place), then the activePath filter that drops ids
// with no row in the thread, then updated_at unless skipped. No reader ever
// sees the truncated path without the replacement on it.
//
// Insert only does what it can reproduce byte for byte. Anything else — the
// thread missing, metadata that is not a JSON object or carries a lone
// surrogate escape, a savedTails that is not an object, the row already
// existing — rolls back and returns ErrDefer: the caller (Node) runs its own
// addMessage, which throws or takes its update path exactly as before.
package msgtree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ErrDefer means Node must do this write itself.
var ErrDefer = errors.New("msgtree: defer to Node")

// Row is the chat_messages row Node built: the message and metadata are the
// JSON texts Drizzle would store (JSON.stringify of the prepared values).
type Row struct {
	ID               string  `json:"id"`
	Message          string  `json:"message"`
	Metadata         string  `json:"metadata"`
	ParentID         *string `json:"parentId"`
	SlotID           string  `json:"slotId"`
	Depth            float64 `json:"depth"`
	ParentToolCallID *string `json:"parentToolCallId"`
}

// Request is one addMessage new-row call.
type Request struct {
	ThreadID           string `json:"threadId"`
	Row                Row    `json:"row"`
	ReplaceAt          string `json:"replaceAt,omitempty"`
	AppendToActivePath bool   `json:"appendToActivePath"`
	// UserParticipation is isUserParticipation(row), computed by Node.
	UserParticipation bool `json:"userParticipation"`
	// Role is the message's role, for the log line.
	Role string `json:"role,omitempty"`
	// ParentFromPath (B27): the parent and depth are read inside the
	// transaction from the thread's activePath — its last id (null when
	// empty) and its length — instead of Row.ParentID / Row.Depth, which
	// Node read before the write. Only with AppendToActivePath and no
	// ReplaceAt (appendToMainPath / steerActiveGeneration).
	ParentFromPath bool `json:"parentFromPath,omitempty"`
	// KeepDepth (B30), with ParentFromPath: the parent comes from the path
	// but the depth stays Row.Depth (threadNoticeCore passes no depth:
	// addMessage's default 0).
	KeepDepth bool `json:"keepDepth,omitempty"`
	// RequireIdle (B30): the thread's is_generating must be false inside the
	// transaction, else ErrDefer. Node sets it in the same tick as its
	// activeGenerations.set, so a turn Node started is seen here even
	// before its registry frame reaches Go.
	RequireIdle bool `json:"requireIdle,omitempty"`
}

// TxHook, when set (tests), runs inside the transaction after every write
// and before the commit.
var TxHook func()

const isoLayout = "2006-01-02T15:04:05.000Z"

// now is the write time (tests pin it).
var now = func() string { return time.Now().UTC().Format(isoLayout) }

// surrogate matches a \uD800-\uDFFF escape (JSON.parse keeps a lone one,
// Go's decoder would replace it).
var surrogate = lazyre.New(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// Insert runs the transaction. It returns ErrDefer (nothing written) when
// Node must do the write.
func Insert(ctx context.Context, db *sql.DB, req Request) error {
	if !insertable(req) {
		return ErrDefer
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertTx(ctx, tx, req); err != nil {
		return err
	}
	if TxHook != nil {
		TxHook()
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	rep := ""
	if req.ReplaceAt != "" {
		rep = " (replace at " + req.ReplaceAt + ")"
	}
	if req.ParentFromPath {
		rep = " (parent from path)"
	}
	role := req.Role
	if role == "" {
		role = "message"
	}
	log.Printf("[msgtree] thread %s: %s row %s inserted in Go%s", req.ThreadID, role, req.Row.ID, rep)
	return nil
}

// insertable is Insert's request checks.
func insertable(req Request) bool {
	if req.ThreadID == "" || req.Row.ID == "" || req.Row.Message == "" || req.Row.SlotID == "" {
		return false
	}
	if req.Row.Depth != float64(int64(req.Row.Depth)) {
		return false
	}
	return !req.ParentFromPath || (req.AppendToActivePath && req.ReplaceAt == "")
}

// InsertTx is Insert's writes inside the caller's transaction, for a caller
// that writes more in the same one (compaction's persist): no commit, no
// TxHook, no log line. ErrDefer as Insert.
func InsertTx(ctx context.Context, tx *sql.Tx, req Request) error {
	if !insertable(req) {
		return ErrDefer
	}
	return insertTx(ctx, tx, req)
}

type txn struct {
	ctx      context.Context
	tx       *sql.Tx
	threadID string
	now      string
}

func insertTx(ctx context.Context, tx *sql.Tx, req Request) error {
	t := &txn{ctx: ctx, tx: tx, threadID: req.ThreadID, now: now()}

	// The row must not exist (Node's update path) and the thread must.
	var one int
	switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM chat_messages WHERE id = ?`, req.Row.ID).Scan(&one); {
	case err == nil:
		return ErrDefer
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	meta, err := t.metadata()
	if err != nil {
		return err
	}
	if req.RequireIdle {
		var gen sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT is_generating FROM chat_threads WHERE id = ?`, req.ThreadID).Scan(&gen); err != nil {
			return err
		}
		if gen.Valid && gen.Int64 != 0 {
			return fmt.Errorf("%w: thread is generating", ErrDefer)
		}
	}

	// 0. B27: the parent is the path's end as this transaction sees it.
	if req.ParentFromPath {
		path := pathOf(meta)
		req.Row.ParentID = nil
		if n := len(path); n > 0 {
			last, ok := path[n-1].(string)
			if !ok {
				return ErrDefer // a non-string id: addMessage's spread not reproduced
			}
			req.Row.ParentID = &last
		}
		if !req.KeepDepth {
			req.Row.Depth = float64(len(path))
		}
	}

	// 1. beginReplaceAtSlot.
	if req.ReplaceAt != "" {
		path := pathOf(meta)
		idx := -1
		for i, v := range path {
			if s, ok := v.(string); ok && s == req.ReplaceAt {
				idx = i
				break
			}
		}
		if idx != -1 {
			tail := append([]any{}, path[idx+1:]...)
			saved := jsonx.NewObject()
			switch st := meta.Val("savedTails"); {
			case !jsonx.Truthy(st):
			default:
				so, ok := jsonx.AsObject(st)
				if !ok {
					return ErrDefer // {...array}/{...string}: not reproduced
				}
				saved = so.Clone()
			}
			saved.Set(req.ReplaceAt, tail)
			upd := meta.Clone()
			upd.Set("activePath", append([]any{}, path[:idx]...))
			upd.Set("savedTails", saved)
			if err := t.updateMetadata(upd, true); err != nil {
				return err
			}
		}
	}

	// 2. The row.
	if _, err := tx.ExecContext(ctx, `INSERT INTO "chat_messages" ("id", "thread_id", "parent_id", "slot_id", "depth", "parent_tool_call_id", "message", "timestamp", "metadata", "created_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		req.Row.ID, req.ThreadID, nullable(req.Row.ParentID), req.Row.SlotID, int64(req.Row.Depth), nullable(req.Row.ParentToolCallID),
		req.Row.Message, t.now, metaText(req.Row.Metadata), t.now, t.now); err != nil {
		return fmt.Errorf("%w: insert: %v", ErrDefer, err)
	}

	// 3. The chronology of a user participation.
	if req.UserParticipation {
		meta, err := t.metadata()
		if err != nil {
			return err
		}
		prev := meta.Val("chronology")
		pick := func(k, fallback string) any {
			if po, ok := jsonx.AsObject(prev); ok && jsonx.Truthy(po.Val(k)) {
				return po.Val(k)
			}
			return fallback
		}
		chron := jsonx.NewObject()
		chron.Set("firstUserMessageAt", pick("firstUserMessageAt", t.now))
		chron.Set("lastUserMessageAt", t.now)
		chron.Set("coverage", pick("coverage", "observed-since-update"))
		upd := jsonx.NewObject()
		upd.Set("chronology", chron)
		if err := t.mergeMetadata(meta, upd, false); err != nil {
			return err
		}
	}

	// 4. updated_at.
	if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET updated_at = ? WHERE id = ?`, t.now, req.ThreadID); err != nil {
		return err
	}

	// 5. The activePath append.
	if req.AppendToActivePath {
		meta, err := t.metadata()
		if err != nil {
			return err
		}
		path := append(append([]any{}, pathOf(meta)...), req.Row.ID)
		upd := meta.Clone()
		upd.Set("activePath", path)
		if err := t.updateMetadata(upd, true); err != nil {
			return err
		}
	}
	return nil
}

func nullable(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func metaText(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

// pathOf is `Array.isArray(meta.activePath) ? meta.activePath : []`.
func pathOf(meta *jsonx.Object) []any {
	if a, ok := meta.Val("activePath").([]any); ok {
		return a
	}
	return nil
}

// metadata is getThreadById(id).metadata || {} (the thread must exist and
// its metadata be an object or null).
func (t *txn) metadata() (*jsonx.Object, error) {
	var text sql.NullString
	if err := t.tx.QueryRowContext(t.ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, t.threadID).Scan(&text); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDefer // Node throws 'Thread not found' / dereferences undefined
		}
		return nil, err
	}
	if !text.Valid {
		return jsonx.NewObject(), nil
	}
	if surrogate.MatchString(text.String) {
		return nil, ErrDefer
	}
	v, err := jsonx.Parse([]byte(text.String))
	if err != nil {
		return nil, ErrDefer
	}
	switch x := v.(type) {
	case nil:
		return jsonx.NewObject(), nil
	case *jsonx.Object:
		return x, nil
	}
	return nil, ErrDefer // a non-object metadata: spread semantics not reproduced
}

// updateMetadata is updateThread(id, {metadata: upd}): merged over the
// current metadata.
func (t *txn) updateMetadata(upd *jsonx.Object, setUpdatedAt bool) error {
	cur, err := t.metadata()
	if err != nil {
		return err
	}
	return t.mergeMetadata(cur, upd, setUpdatedAt)
}

// mergeMetadata writes {...cur, ...upd} with updateThread's activePath
// filter.
func (t *txn) mergeMetadata(cur, upd *jsonx.Object, setUpdatedAt bool) error {
	merged := cur.Clone()
	for _, k := range upd.Keys() {
		merged.Set(k, upd.Val(k))
	}
	if next, ok := merged.Val("activePath").([]any); ok && len(next) > 0 {
		rows, err := t.tx.QueryContext(t.ctx, `SELECT id FROM chat_messages WHERE thread_id = ?`, t.threadID)
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			known[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		kept := make([]any, 0, len(next))
		var dropped []string
		for _, v := range next {
			if s, ok := v.(string); ok && known[s] {
				kept = append(kept, v)
			} else {
				dropped = append(dropped, fmt.Sprint(v))
			}
		}
		if len(dropped) > 0 {
			log.Printf("[updateThread] Thread %s: refused %d activePath entr%s with no message row (Go)", t.threadID, len(dropped), map[bool]string{true: "y", false: "ies"}[len(dropped) == 1])
			merged.Set("activePath", kept)
		}
	}
	text := string(jsonx.Marshal(merged))
	if setUpdatedAt {
		_, err := t.tx.ExecContext(t.ctx, `UPDATE chat_threads SET metadata = ?, updated_at = ? WHERE id = ?`, text, t.now, t.threadID)
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, `UPDATE chat_threads SET metadata = ? WHERE id = ?`, text, t.threadID)
	return err
}

// UpdateMetadata (B31) is updateThread(id, {metadata: upd}) run inside tx:
// fn computes upd from the metadata this transaction reads, and the merge,
// the activePath filter and updated_at follow Node's updateThread. With
// requireIdle the thread's is_generating must be false in the transaction
// (a turn Node started is busy there in the same tick). ErrDefer (also from
// fn): nothing to write here, Node must do it.
func UpdateMetadata(ctx context.Context, tx *sql.Tx, threadID string, requireIdle bool, fn func(cur *jsonx.Object) (*jsonx.Object, error)) error {
	t := &txn{ctx: ctx, tx: tx, threadID: threadID, now: now()}
	if requireIdle {
		var gen sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT is_generating FROM chat_threads WHERE id = ?`, threadID).Scan(&gen); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrDefer
			}
			return err
		}
		if gen.Valid && gen.Int64 != 0 {
			return fmt.Errorf("%w: thread is generating", ErrDefer)
		}
	}
	cur, err := t.metadata()
	if err != nil {
		return err
	}
	upd, err := fn(cur)
	if err != nil {
		return err
	}
	return t.mergeMetadata(cur, upd, true)
}
