package threadshttp

// B46: two thread routes in Go.
//
// DELETE /api/threads/:id (server.ts deleteThread → deleteThreadCore). With
// ALMA_GO_TURNS=1 (BeginWrite set) a thread idle in Go and in the database
// is deleted through B31's deleteThreadRows — databaseService.deleteThread
// and deleteThreadDiffStatsCache in one transaction — and Node runs
// deleteThreadCore's in-memory half (threads-rt `deleted`: the chat
// workspace's trash, ACP, terminals, thread_deleted) before the 204. A
// missing thread is Node's 404. Node keeps the request when the thread is
// busy (deleteThreadCore aborts the generation first), when is_generating
// is 1, when the row is one Drizzle could not map (getThreadById throws:
// Node's 500) and when the transaction failed (nothing was written).
//
// POST /api/threads/:id/switch (server.ts switchThread): the source
// thread's active channel mappings are moved to the target thread, each
// through setActiveChannelMapping's three statements, all in one
// transaction. Node keeps a body Go does not read the same way, a
// sourceThreadId that is truthy but not a string, a row it could not map,
// and a failed transaction (nothing was written).

import (
	"context"
	"database/sql"
	"log"
	"net/http"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func registerB46(r *router.Registry, s *Service) {
	r.Handle(http.MethodDelete, "/api/threads/:id", Group, false, s.deleteThread)
	r.Handle(http.MethodPost, "/api/threads/:id/switch", Group, true, s.switchThread)
}

func (s *Service) deleteThread(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.BeginWrite == nil {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := router.Param(r, "id")
	// getThreadById first: a row Drizzle cannot map is Node's 500.
	t, err := threadsTable.One(db, `WHERE "id" = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	end, ok := s.BeginWrite(id)
	if !ok {
		if s.StopNodeLess != nil && s.StopNodeLess(id) {
			log.Printf("[threads-b46] delete thread %s: aborted Node-less Go turn before delete", id)
			end, ok = s.BeginWrite(id)
		}
		if !ok {
			log.Printf("[threads-b46] delete thread %s: busy in Go, Node aborts and deletes", id)
			return httpx.ErrDefer
		}
	}
	// ?permanent=1 skips Recently Deleted (server.ts deleteThread).
	permanent := r.URL.Query().Get("permanent")
	outcome, workspaceID := deleteThreadRows(ctx, db, id, permanent == "1" || permanent == "true")
	switch outcome {
	case "deleted":
		defer end() // a send claimed meanwhile waits for Node's half
		log.Printf("[threads-b46] delete thread %s: deleted in Go", id)
		s.deletedEffects(ctx, db, id, workspaceID, "threads-b46")
		httpx.Send(w, r, http.StatusNoContent, "", nil)
		return nil
	case "missing":
		end()
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	end()
	log.Printf("[threads-b46] delete thread %s: %s, Node deletes", id, outcome)
	return httpx.ErrDefer
}

// channelMapping is the part of a channel_mappings row switchThread reads.
type channelMapping struct {
	platform, chatID, userID string
	active                   bool
}

// sourceMappings is getChannelMappingsByThreadId; ok=false: a row Drizzle
// would map differently (a non-text column, an is_active that is not an
// integer or null).
func sourceMappings(ctx context.Context, tx dbtx, threadID string) ([]channelMapping, bool) {
	rows, err := tx.QueryContext(ctx, `SELECT "platform", "external_chat_id", "external_user_id", "is_active" FROM "channel_mappings" WHERE "thread_id" = ?`, threadID)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	var out []channelMapping
	for rows.Next() {
		var p, c, u, a any
		if err := rows.Scan(&p, &c, &u, &a); err != nil {
			return nil, false
		}
		m := channelMapping{}
		var ok1, ok2, ok3 bool
		m.platform, ok1 = p.(string)
		m.chatID, ok2 = c.(string)
		m.userID, ok3 = u.(string)
		if !ok1 || !ok2 || !ok3 {
			return nil, false
		}
		switch x := a.(type) {
		case nil:
		case int64:
			m.active = x == 1 // Drizzle's boolean mode: Number(value) === 1
		default:
			return nil, false
		}
		out = append(out, m)
	}
	return out, rows.Err() == nil
}

// setActiveMapping is databaseService.setActiveChannelMapping.
func setActiveMapping(ctx context.Context, tx dbtx, m channelMapping, threadID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE "channel_mappings" SET "is_active" = 0, "updated_at" = ? WHERE ("platform" = ? AND "external_chat_id" = ? AND "external_user_id" = ?)`,
		dbrow.Now(), m.platform, m.chatID, m.userID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE "channel_mappings" SET "is_active" = 1, "updated_at" = ? WHERE ("platform" = ? AND "external_chat_id" = ? AND "external_user_id" = ? AND "thread_id" = ?)`,
		dbrow.Now(), m.platform, m.chatID, m.userID, threadID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	now := dbrow.Now()
	_, err = tx.ExecContext(ctx, `INSERT INTO "channel_mappings" ("id", "platform", "external_chat_id", "external_user_id", "thread_id", "is_active", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, 1, ?, ?)`,
		dbrow.NewID(), m.platform, m.chatID, m.userID, threadID, now, now)
	return err
}

// switchOK is switchThread's 200 body, keys in its order.
type switchOK struct {
	Success      bool `json:"success"`
	Switched     int  `json:"switched"`
	TargetThread struct {
		ID    any `json:"id"`
		Title any `json:"title"`
	} `json:"targetThread"`
}

func (s *Service) switchThread(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	target := router.Param(r, "id")
	in := jsonx.NewObject()
	if len(body) > 0 || over || r.Header.Get("Content-Encoding") != "" {
		var ok bool
		if in, ok = jsonBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	t, err := threadsTable.One(db, `WHERE "id" = ?`, target)
	if err != nil {
		return httpx.ErrDefer
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Target thread not found")
		return nil
	}
	src := in.Val("sourceThreadId")
	if !jsonx.Truthy(src) {
		httpx.Error(w, r, http.StatusBadRequest, "sourceThreadId is required")
		return nil
	}
	source, ok := src.(string)
	if !ok {
		return httpx.ErrDefer // Drizzle binds a number or an object its own way
	}
	switched, none := 0, false
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		mappings, ok := sourceMappings(ctx, tx, source)
		if !ok {
			return errDefer
		}
		if len(mappings) == 0 {
			none = true
			return errDefer // nothing to write; rolls back, no log line
		}
		for _, m := range mappings {
			if !m.active {
				continue
			}
			if err := setActiveMapping(ctx, tx, m, target); err != nil {
				return err
			}
			switched++
		}
		return nil
	})
	if none {
		httpx.Error(w, r, http.StatusNotFound, "No channel mapping found for source thread")
		return nil
	}
	if err != nil {
		return httpx.ErrDefer
	}
	log.Printf("[threads-b46] switch %s → %s: %d mapping(s) in Go", source, target, switched)
	out := switchOK{Success: true, Switched: switched}
	out.TargetThread.ID = t.Val("id")
	out.TargetThread.Title = t.Val("title")
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
