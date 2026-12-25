package personal

// G170: recentThreads() in Go. Node's lambda is a plain read: the thread
// list (getThreadListItems), less routines, personal runs and channel
// threads, newest first, the first 12. NodeHost answers it from the
// database when it has one; ThreadReadsEnv=1 keeps it in Node.

import (
	"context"
	"database/sql"
	"os"
	"sort"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// recentThreadsMax is recentThreads' slice(0, 12).
const recentThreadsMax = 12

// isoStampRE is a toISOString stamp: the only form whose localeCompare
// order Go knows is its byte order.
var isoStampRE = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// recentThreadsDB is the lambda over the database; a why asks Node (no
// database, a read failed, metadata drizzle could not parse, an updatedAt
// that is not an ISO stamp), and goes in the wake reason (G375).
func (h *NodeHost) recentThreadsDB(ctx context.Context) ([]TriageCandidate, string) {
	if os.Getenv(ThreadReadsEnv) == "1" {
		return nil, "Go thread reads off"
	}
	if h.DB == nil {
		return nil, "no database"
	}
	db := h.DB()
	if db == nil {
		return nil, "no database"
	}
	channels := map[string]bool{}
	crows, err := db.QueryContext(ctx, `SELECT thread_id FROM channel_mappings WHERE is_active = 1 AND COALESCE(attached, 0) = 0`)
	if err != nil {
		return nil, "channel read"
	}
	for crows.Next() {
		var id sql.NullString
		if err := crows.Scan(&id); err != nil {
			crows.Close()
			return nil, "channel read"
		}
		channels[id.String] = true
	}
	crows.Close()
	if crows.Err() != nil {
		return nil, "channel read"
	}
	// getThreadListItems' query, less the columns the lambda does not read.
	rows, err := db.QueryContext(ctx, `SELECT id, title, updated_at,
		CASE WHEN json_valid(metadata) THEN json_remove(metadata, '$.activePath', '$.savedTails') ELSE metadata END
		FROM chat_threads WHERE prompt_app_id IS NULL
		ORDER BY is_favorited DESC, is_favorite_pinned DESC, favorite_pinned_order DESC, updated_at DESC`)
	if err != nil {
		return nil, "thread list read"
	}
	defer rows.Close()
	type item struct{ id, title, updatedAt string }
	var list []item
	for rows.Next() {
		var id, title, updatedAt, meta sql.NullString
		if err := rows.Scan(&id, &title, &updatedAt, &meta); err != nil {
			return nil, "thread list read"
		}
		if meta.Valid {
			v, err := jsonx.Parse([]byte(meta.String))
			if err != nil {
				return nil, "thread metadata not JSON" // drizzle's JSON.parse throws
			}
			if m, ok := v.(*jsonx.Object); ok && m != nil && (jsonx.Truthy(m.Val("isCron")) || jsonx.Truthy(m.Val("personalRun")) || m.Val("botLane") != nil || m.Val("sideChat") != nil) {
				continue
			}
		}
		if channels[id.String] {
			continue
		}
		if !updatedAt.Valid || !isoStampRE.MatchString(updatedAt.String) {
			return nil, "updatedAt not an ISO stamp"
		}
		list = append(list, item{id.String, title.String, updatedAt.String})
	}
	if rows.Err() != nil {
		return nil, "thread list read"
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].updatedAt > list[j].updatedAt })
	out := make([]TriageCandidate, 0, min(len(list), recentThreadsMax))
	for _, it := range list[:min(len(list), recentThreadsMax)] {
		title := it.title
		if title == "" {
			title = "Untitled"
		}
		out = append(out, TriageCandidate{ID: it.id, Title: title})
	}
	return out, ""
}
