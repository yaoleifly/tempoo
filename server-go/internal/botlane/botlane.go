// Package botlane knows the hidden threads the members of a bot room think
// in. A lane ("Room lane · <bot> · <room>", metadata.botLane {botId,
// roomThreadId}) holds a copy of the room and one bot's drafts: it is the
// room's machinery, never a conversation of the user's. No list, search or
// count shows one, and no client hears of one (threads.Service.HiddenThread).
package botlane

import (
	"context"
	"database/sql"
	"sync"
)

// mark is a row's botLane value, NULL without one. The instr keeps rows
// without the key (nearly all) from having their metadata parsed, and CASE
// keeps json_extract off text that is not JSON.
func mark(alias string) string {
	return `CASE WHEN instr(` + alias + `metadata, '"botLane"') > 0 AND json_valid(` + alias + `metadata) THEN json_extract(` + alias + `metadata, '$.botLane') END`
}

// NotLane is a WHERE condition that leaves lanes out of a chat_threads
// query; alias is the table's alias with its dot ("t."), or "".
func NotLane(alias string) string { return `(` + mark(alias) + `) IS NULL` }

// IDs selects every lane's id, for `thread_id NOT IN (IDs)` where the query
// reads another table.
var IDs = `SELECT id FROM chat_threads WHERE (` + mark("") + `) IS NOT NULL`

// Set is the lane ids of a running server: read once from the database, then
// kept by lane creation. A broadcast asks it for every frame (a streaming
// reply is many a second), so it never queries. A deleted lane stays: its
// late frames are still a lane's.
type Set struct {
	mu  sync.RWMutex
	ids map[string]struct{}
}

// Add records a new lane, before anything is broadcast about it.
func (s *Set) Add(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	if s.ids == nil {
		s.ids = map[string]struct{}{}
	}
	s.ids[id] = struct{}{}
	s.mu.Unlock()
}

// Has reports whether id is a lane's.
func (s *Set) Has(id string) bool {
	s.mu.RLock()
	_, ok := s.ids[id]
	s.mu.RUnlock()
	return ok
}

// Load adds the lanes db already holds.
func (s *Set) Load(ctx context.Context, db *sql.DB) error { return s.LoadFrom(ctx, db, IDs) }

// LoadFrom adds the ids a query selects.
func (s *Set) LoadFrom(ctx context.Context, db *sql.DB, query string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id sql.NullString
		if err := rows.Scan(&id); err != nil {
			return err
		}
		s.Add(id.String)
	}
	return rows.Err()
}
