package threadshttp

import (
	"database/sql"
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/sidechat"
)

// Side chats (package sidechat): the record the clients share. One is made
// by POST /api/threads/:id/branch with side (beside an Alma chat) or by
// POST /api/threads with sideChat (beside an agent's session); its switch is
// PUT /api/threads/:id {metadata: {side}}.

func registerSideChats(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/side-chats", Group, false, s.sideChats)
}

// sideChats is GET /api/side-chats?parent=<thread id | agent:host:session>:
// the side chats beside it, the latest first. An older server has no such
// route (404), which a client reads as none.
func (s *Service) sideChats(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	parent := r.URL.Query().Get("parent")
	if parent == "" {
		httpx.Error(w, r, 400, "parent is required")
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	out := []any{}
	if err := readTx(r.Context(), db, func(tx dbtx) error {
		rows, err := tx.Query(sidechat.Beside, parent)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var title, model, updated, record, mark sql.NullString
			var busy sql.NullBool
			if err := rows.Scan(&id, &title, &model, &busy, &updated, &record, &mark); err != nil {
				return err
			}
			o := jsonx.NewRecord(9)
			o.Append("id", id)
			o.Append("title", title.String)
			if model.String != "" {
				o.Append("model", model.String)
			}
			o.Append("parent", parent)
			base, run := 0.0, false
			if rec := parsedObject(record); rec != nil {
				base, _ = rec.Val("base").(float64)
				run = rec.Val("run") == true
			}
			o.Append("base", int64(max(base, 0)))
			o.Append("run", run)
			o.Append("isGenerating", busy.Bool)
			o.Append("updatedAt", updated.String)
			if m := parsedObject(mark); m != nil {
				o.Append(sidechat.Key, m)
			}
			out = append(out, o)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func parsedObject(text sql.NullString) *jsonx.Object {
	if text.String == "" {
		return nil
	}
	v, err := jsonx.Parse([]byte(text.String))
	if err != nil {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	return o
}
