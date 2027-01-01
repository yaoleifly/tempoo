package threadshttp

// G23: Recently Deleted's own routes in Go, so the list, a restore and a
// purge do not wake a lazy Node:
//
//   - GET /api/trash/threads (listTrashedThreads): the entries, newest
//     first, each with expiresAt = deleted_at + 30 days;
//   - POST /api/trash/threads/:id/restore (restoreTrashedThread): the
//     payload's rows back in one transaction (columns the schema no longer
//     has dropped, a workspace or prompt app deleted meanwhile detached),
//     then, after the commit, each message's FTS entry, reference links
//     (role 'user': Node indexes the stored string) and gallery rows
//     (deleted; an assistant message that may carry an image is Node's,
//     which decodes it), and thread_created;
//   - DELETE /api/trash/threads/:id (purgeTrashedThread): the entry, then
//     the chat's own folder (trashOrphanedChat), as the delete does;
//   - the 30-day sweep (purgeExpiredThreadTrash), which Node runs when it
//     starts and daily: Go runs it at start-up and daily while a lazy Node
//     is idle (RunTrashSweep).
//
// Anything Go does not read as Node would (a payload that is not the shape
// snapshotThreadToTrash writes, a lone surrogate escape, a write that
// fails, a folder to trash where Go has no trash) is Node's, before any
// write. Kill switches, one per step: ALMA_NODE_TRASH_LIST=1,
// ALMA_NODE_TRASH_RESTORE=1, ALMA_NODE_TRASH_PURGE=1 and
// ALMA_NODE_TRASH_SWEEP=1; the group (TrashGroup) turns all three routes
// off.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/trash"
)

// TrashGroup is the Recently Deleted routes' group (kill switch).
const TrashGroup = "threads-trash"

// threadTrashRetention is THREAD_TRASH_RETENTION_DAYS.
const threadTrashRetention = 30 * 24 * time.Hour

// trashSupported is whether internal/trash can move a folder here (tests
// replace it).
var trashSupported = trash.Supported

// trashStepOff is a step's kill switch (ALMA_NODE_TRASH_<step>=1).
func trashStepOff(step string) bool { return os.Getenv("ALMA_NODE_TRASH_"+step) == "1" }

func registerTrash(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/trash/threads", TrashGroup, false, s.listTrash)
	r.Handle(http.MethodPost, "/api/trash/threads/:id/restore", TrashGroup, false, s.restoreTrash)
	r.Handle(http.MethodDelete, "/api/trash/threads/:id", TrashGroup, false, s.purgeTrash)
}

const isoMillis = "2006-01-02T15:04:05.000Z"

// trashExpiry is trashExpiry (database-sqlite.ts) for a deleted_at Go
// parses as Date.parse does; false = Node's (NaN, or a date Go would read
// differently).
func trashExpiry(deletedAt any) (string, bool) {
	s, ok := deletedAt.(string)
	if !ok || !strictISO.MatchString(s) {
		return "", false
	}
	t, err := time.Parse(isoMillis, s)
	if err != nil {
		return "", false
	}
	x := t.Add(threadTrashRetention)
	if x.Year() > 9999 {
		return "", false // toISOString's +YYYYYY form
	}
	return x.Format(isoMillis), true
}

func (s *Service) listTrash(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if trashStepOff("LIST") {
		return errDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	var rows []*jsonx.Object
	if err := readTx(r.Context(), db, func(tx dbtx) error {
		rows, err = rawRows(r.Context(), tx, `SELECT thread_id, title, message_count, deleted_at FROM thread_trash ORDER BY deleted_at DESC`)
		return err
	}); err != nil {
		return err
	}
	list := make([]any, 0, len(rows))
	for _, row := range rows {
		exp, ok := trashExpiry(row.Val("deleted_at"))
		if !ok {
			return errDefer
		}
		e := jsonx.NewRecord(5)
		e.Set("id", row.Val("thread_id"))
		e.Set("title", row.Val("title"))
		e.Set("messageCount", row.Val("message_count"))
		e.Set("deletedAt", row.Val("deleted_at"))
		e.Set("expiresAt", exp)
		list = append(list, e)
	}
	out := jsonx.NewObject()
	out.Set("threads", list)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// trashSurrogate reports a lone-surrogate escape, which JSON.parse keeps
// and Go's decoder turns into U+FFFD.
func trashSurrogate(s string) bool {
	s = strings.ToLower(s)
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// trashTable is payload.tables[name] ?? []; false = not an array of
// objects (Node's filter would throw or read it its own way).
func trashTable(tables *jsonx.Object, name string) ([]*jsonx.Object, bool) {
	v := tables.Val(name)
	if v == nil {
		return nil, true
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]*jsonx.Object, 0, len(arr))
	for _, e := range arr {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return nil, false
		}
		out = append(out, o)
	}
	return out, true
}

// ofThread is rows.filter(r => r.thread_id === threadId).
func ofThread(rows []*jsonx.Object, id string) []*jsonx.Object {
	var out []*jsonx.Object
	for _, r := range rows {
		if t, ok := r.Val("thread_id").(string); ok && t == id {
			out = append(out, r)
		}
	}
	return out
}

// bindNode is insertRawRows' value: undefined/null → NULL, a boolean →
// 1/0, an object or array → its JSON.stringify, a number as the double
// better-sqlite3 binds, a string as is.
func bindNode(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool:
		if x {
			return float64(1)
		}
		return float64(0)
	case float64, string:
		return x
	}
	return jsonx.MarshalString(v)
}

// insertRawRows is databaseService.insertRawRows: each row's columns the
// table has now, INSERT (OR IGNORE).
func insertRawRows(ctx context.Context, tx *sql.Tx, table string, rows []*jsonx.Object, orIgnore bool) error {
	if len(rows) == 0 {
		return nil
	}
	have := map[string]bool{}
	cr, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	for cr.Next() {
		var n string
		if err := cr.Scan(&n); err != nil {
			cr.Close()
			return err
		}
		have[n] = true
	}
	cr.Close()
	if err := cr.Err(); err != nil {
		return err
	}
	verb := "INSERT "
	if orIgnore {
		verb = "INSERT OR IGNORE "
	}
	for _, row := range rows {
		var cols, marks []string
		var args []any
		for _, k := range row.Keys() {
			if !have[k] {
				continue
			}
			cols = append(cols, `"`+k+`"`)
			marks = append(marks, "?")
			args = append(args, bindNode(row.Val(k)))
		}
		if len(cols) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, verb+`INTO `+table+` (`+strings.Join(cols, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// TrashIndex is the message index a restore rebuilds (msgindex: Text,
// Tokenize, WriteFTS, ReferenceLinks; server.go wires it, as msgindex
// imports this package through refs). nil = restores stay in Node.
type TrashIndex struct {
	Text     func(msg any) string
	Tokenize func(text string) (string, bool)
	FTS      func(ctx context.Context, db *sql.DB, messageID, threadID, text string) error
	Links    func(ctx context.Context, db *sql.DB, messageID, threadID string, role any, text string, now time.Time) error
}

// restoredMessage is a restored message's id and FTS text.
type restoredMessage struct{ id, text string }

// restorableMessage checks that the message row reads back as Node reads
// it after the commit (getMessageById parses message and metadata) and
// that its gallery sync only deletes; it returns the FTS text.
func restorableMessage(ix *TrashIndex, m *jsonx.Object) (restoredMessage, bool) {
	id, ok := m.Val("id").(string)
	raw, ok2 := m.Val("message").(string)
	if !ok || !ok2 || trashSurrogate(raw) {
		return restoredMessage{}, false
	}
	switch md := m.Val("metadata").(type) {
	case nil:
	case string:
		if trashSurrogate(md) {
			return restoredMessage{}, false
		}
		if _, err := jsonx.Parse([]byte(md)); err != nil {
			return restoredMessage{}, false
		}
	default:
		return restoredMessage{}, false
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return restoredMessage{}, false
	}
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		return restoredMessage{}, false
	}
	if o.Val("role") == "assistant" && strings.Contains(jsonx.MarshalString(o), "image") {
		return restoredMessage{}, false // syncGalleryImagesForMessage may decode an image
	}
	text := ix.Text(v)
	if _, ok := ix.Tokenize(text); !ok {
		return restoredMessage{}, false
	}
	return restoredMessage{id, text}, true
}

func (s *Service) restoreTrash(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if trashStepOff("RESTORE") || s.TrashIndex == nil {
		return errDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := router.Param(r, "id")
	status := 0
	var thread *jsonx.Object
	var msgs []restoredMessage
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		var payload any
		err := tx.QueryRowContext(ctx, `SELECT payload FROM thread_trash WHERE thread_id = ?`, id).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) {
			status = http.StatusNotFound
			return nil
		}
		if err != nil {
			return err
		}
		var one int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM chat_threads WHERE id = ?`, id).Scan(&one)
		if err == nil {
			status = http.StatusConflict
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		raw, ok := payload.(string)
		if !ok || trashSurrogate(raw) {
			return errDefer
		}
		pv, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return errDefer
		}
		p, ok := jsonx.AsObject(pv)
		if !ok {
			return errDefer
		}
		tables := jsonx.NewObject()
		if tv := p.Val("tables"); tv != nil {
			if tables, ok = jsonx.AsObject(tv); !ok {
				return errDefer
			}
		}
		threads, ok := trashTable(tables, "chat_threads")
		if !ok {
			return errDefer
		}
		threadRow := jsonx.NewObject()
		if len(threads) > 0 {
			threadRow = threads[0].Clone()
		}
		threadRow.Set("id", id)
		threadRow.Set("is_generating", float64(0))
		exists := func(table string, v any) bool {
			sv, ok := v.(string)
			if !ok {
				return false
			}
			var one int
			return tx.QueryRowContext(ctx, `SELECT 1 FROM `+table+` WHERE id = ?`, sv).Scan(&one) == nil
		}
		for _, col := range []string{"workspace_id", "artifact_workspace_id"} {
			if v := threadRow.Val(col); v != nil && !exists("workspaces", v) {
				threadRow.Set(col, nil)
			}
		}
		if v := threadRow.Val("prompt_app_id"); v != nil && !exists("prompt_apps", v) {
			threadRow.Set("prompt_app_id", nil)
		}
		if err := insertRawRows(ctx, tx, "chat_threads", []*jsonx.Object{threadRow}, false); err != nil {
			return err
		}
		all, ok := trashTable(tables, "chat_messages")
		if !ok {
			return errDefer
		}
		messages := ofThread(all, id)
		for _, m := range messages {
			rm, ok := restorableMessage(s.TrashIndex, m)
			if !ok {
				return errDefer
			}
			msgs = append(msgs, rm)
		}
		if err := insertRawRows(ctx, tx, "chat_messages", messages, false); err != nil {
			return err
		}
		for _, t := range threadTrashTables {
			if t == "chat_messages" {
				continue
			}
			rows, ok := trashTable(tables, t)
			if !ok {
				return errDefer // Node's caught filter error: a warning, the rest restored
			}
			if err := insertRawRows(ctx, tx, t, ofThread(rows, id), true); err != nil {
				return err // Node warns and goes on: its own path
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM thread_trash WHERE thread_id = ?`, id); err != nil {
			return err
		}
		if thread, err = threadsTable.One(tx, `WHERE "id" = ?`, id); err != nil || thread == nil {
			return errDefer
		}
		return nil
	})
	if err != nil {
		return err
	}
	switch status {
	case http.StatusNotFound:
		httpx.Error(w, r, status, "Deleted thread not found")
		return nil
	case http.StatusConflict:
		httpx.Error(w, r, status, "A thread with this id already exists")
		return nil
	}
	// Derived indexes, after the commit (updateFtsForMessage with the
	// stored string, then syncGalleryImagesForMessage).
	bg := context.WithoutCancel(ctx)
	now := time.Now()
	for _, m := range msgs {
		if err := s.TrashIndex.FTS(bg, db, m.id, id, m.text); err != nil {
			log.Printf("Error updating FTS for message: %v", err)
		}
		if err := s.TrashIndex.Links(bg, db, m.id, id, "user", m.text, now); err != nil {
			log.Printf("Error indexing reference links for message: %v", err)
		}
		if _, err := db.ExecContext(bg, `DELETE FROM gallery_images WHERE message_id = ?`, m.id); err != nil {
			log.Printf("[ThreadTrash] gallery sync of %s: %v", m.id, err)
		}
	}
	log.Printf("[ThreadTrash] restored %s", id)
	s.broadcast(bg, "thread_created", thread)
	if s.ArchiveSoon != nil {
		s.ArchiveSoon(id) // its updated_at is older than the archiver's last pass
	}
	out := jsonx.NewObject()
	out.Set("thread", thread)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// trashWorkspaceIDs is [workspace_id, artifact_workspace_id].filter(w =>
// !!w); false = a value Node would read its own way (not a string).
func trashWorkspaceIDs(vals ...any) ([]string, bool) {
	var out []string
	for _, v := range vals {
		switch x := v.(type) {
		case nil:
		case string:
			if x != "" {
				out = append(out, x)
			}
		default:
			return nil, false
		}
	}
	return out, true
}

func (s *Service) purgeTrash(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if trashStepOff("PURGE") {
		return errDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := router.Param(r, "id")
	found := false
	var wsIDs []string
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		var ws, aws any
		err := tx.QueryRowContext(ctx, `SELECT workspace_id, artifact_workspace_id FROM thread_trash WHERE thread_id = ?`, id).Scan(&ws, &aws)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ids, ok := trashWorkspaceIDs(ws, aws)
		if !ok || (len(ids) > 0 && (!trashSupported || s.DataDir == "")) {
			return errDefer // the folder needs Node's trash
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM thread_trash WHERE thread_id = ?`, id); err != nil {
			return err
		}
		found, wsIDs = true, ids
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "Deleted thread not found")
		return nil
	}
	if s.ArchiveForget != nil {
		s.ArchiveForget(id)
	}
	bg := context.WithoutCancel(ctx)
	for _, ws := range wsIDs {
		s.trashOrphanedChat(bg, db, ws)
	}
	httpx.NoContent(w)
	return nil
}

// SweepTrash is purgeExpiredThreadTrash at `now`: the entries deleted over
// 30 days before go for good, with their chats' own folders. Where Go has
// no trash, an entry with a folder stays for Node.
func (s *Service) SweepTrash(ctx context.Context, now time.Time) (int, error) {
	db, err := s.db()
	if err != nil {
		return 0, err
	}
	cutoff := now.Add(-threadTrashRetention).UTC().Format(isoMillis)
	q := `DELETE FROM thread_trash WHERE deleted_at < ?`
	if !trashSupported || s.DataDir == "" {
		q += ` AND (workspace_id IS NULL OR workspace_id = '') AND (artifact_workspace_id IS NULL OR artifact_workspace_id = '')`
	}
	var wsIDs, gone []string
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q+` RETURNING thread_id, workspace_id, artifact_workspace_id`, cutoff)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var ws, aws any
			if err := rows.Scan(&id, &ws, &aws); err != nil {
				return err
			}
			ids, ok := trashWorkspaceIDs(ws, aws)
			if !ok {
				return errDefer
			}
			gone = append(gone, id)
			wsIDs = append(wsIDs, ids...)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	for _, ws := range wsIDs {
		s.trashOrphanedChat(ctx, db, ws)
	}
	if len(gone) > 0 {
		if s.ArchiveForget != nil {
			s.ArchiveForget(gone...)
		}
		log.Printf("[ThreadTrash] purged %d chat(s) deleted over 30 days ago", len(gone))
	}
	return len(gone), nil
}

// RunTrashSweep runs SweepTrash once Go is ready and then daily, each time
// only while Node is idle (Node sweeps when it starts and daily itself).
func (s *Service) RunTrashSweep(ctx context.Context, ready func(context.Context) error, idle func() bool) {
	if ready(ctx) != nil {
		return
	}
	tick := func() {
		if trashStepOff("SWEEP") || idle == nil || !idle() {
			return
		}
		if _, err := s.SweepTrash(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("[ThreadTrash] purge in Go deferred: %v", err)
		}
	}
	tick()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}
