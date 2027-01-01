// Package promptapps is the Go port of the prompt-apps and
// prompt-app-executions routes of electron/server.ts (getPromptApps …
// reorderPromptApps, getPromptAppExecutions, getPromptAppExecution,
// deletePromptAppExecution) over the prompt_apps and prompt_app_executions
// tables.
//
// POST /api/prompt-apps/:id/execute (B96) is in threadshttp (b96.go): it
// creates a thread and broadcasts thread_created on /ws/threads.
package promptapps

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group and ExecGroup are the route groups' kill-switch names.
const (
	Group     = "prompt-apps"
	ExecGroup = "prompt-app-executions"
)

var apps = &dbrow.Table{Name: "prompt_apps", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "name", Name: "name", Kind: dbrow.Text, NotNull: true},
	{Key: "description", Name: "description", Kind: dbrow.Text},
	{Key: "icon", Name: "icon", Kind: dbrow.Text},
	{Key: "promptTemplate", Name: "prompt_template", Kind: dbrow.Text, NotNull: true},
	{Key: "placeholders", Name: "placeholders", Kind: dbrow.JSON, NotNull: true},
	{Key: "model", Name: "model", Kind: dbrow.Text},
	{Key: "tools", Name: "tools", Kind: dbrow.JSON},
	{Key: "reasoningEffort", Name: "reasoning_effort", Kind: dbrow.Text},
	{Key: "expectsImageResult", Name: "expects_image_result", Kind: dbrow.Bool, NotNull: true},
	{Key: "isIncognito", Name: "is_incognito", Kind: dbrow.Bool, NotNull: true},
	{Key: "enabled", Name: "enabled", Kind: dbrow.Bool, NotNull: true},
	{Key: "shortcut", Name: "shortcut", Kind: dbrow.Text},
	{Key: "windowWidth", Name: "window_width", Kind: dbrow.Int},
	{Key: "windowHeight", Name: "window_height", Kind: dbrow.Int},
	{Key: "fontSize", Name: "font_size", Kind: dbrow.Int},
	{Key: "sortOrder", Name: "sort_order", Kind: dbrow.Int, NotNull: true},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "updatedAt", Name: "updated_at", Kind: dbrow.Text, NotNull: true},
}}

var execs = &dbrow.Table{Name: "prompt_app_executions", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "promptAppId", Name: "prompt_app_id", Kind: dbrow.Text, NotNull: true},
	{Key: "threadId", Name: "thread_id", Kind: dbrow.Text},
	{Key: "inputValues", Name: "input_values", Kind: dbrow.JSON, NotNull: true},
	{Key: "generatedPrompt", Name: "generated_prompt", Kind: dbrow.Text, NotNull: true},
	{Key: "attachmentCount", Name: "attachment_count", Kind: dbrow.Int},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
}}

// Service serves the groups.
type Service struct {
	DB func() *sql.DB // nil until the database is open
}

// Register adds the groups' routes, in Node's order. The execute route is
// threadshttp.RegisterPromptAppExecute's.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/prompt-apps", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/prompt-apps", Group, true, s.create)
	r.Handle(http.MethodPut, "/api/prompt-apps/reorder", Group, true, s.reorder)
	r.Handle(http.MethodGet, "/api/prompt-apps/:id", Group, false, s.get)
	r.Handle(http.MethodPut, "/api/prompt-apps/:id", Group, true, s.update)
	r.Handle(http.MethodDelete, "/api/prompt-apps/:id", Group, false, s.delete)
	r.Handle(http.MethodGet, "/api/prompt-apps/:id/executions", Group, false, s.executions)
	r.Handle(http.MethodGet, "/api/prompt-app-executions/:id", ExecGroup, false, s.getExecution)
	r.Handle(http.MethodDelete, "/api/prompt-app-executions/:id", ExecGroup, false, s.deleteExecution)
}

func (s *Service) db() (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil {
		return nil, httpx.ErrDefer
	}
	return s.DB(), nil
}

// Every failure is before the commit (or is the commit), so nothing was
// written: Node answers it, with better-sqlite3's own message in its 500.
func fail(error) error { return httpx.ErrDefer }

// toDriver is Drizzle's mapToDriverValue: a json column stores
// JSON.stringify of any value (tools may be the string '__auto__').
func toDriver(c dbrow.Col, v any) (any, error) {
	if c.Kind == dbrow.JSON && v != nil {
		return jsonx.MarshalString(v), nil
	}
	return dbrow.ToDriver(c, v)
}

// updateSet is db.update(promptApps).set(updates): the table's properties
// in column order, others ignored.
func updateSet(updates *jsonx.Object) (string, []any, error) {
	var sets []string
	var args []any
	for _, c := range apps.Cols {
		v, ok := updates.Get(c.Key)
		if !ok {
			continue
		}
		dv, err := toDriver(c, v)
		if err != nil {
			return "", nil, err
		}
		sets = append(sets, `"`+c.Name+`" = ?`)
		args = append(args, dv)
	}
	return strings.Join(sets, ", "), args, nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	rows, err := apps.All(db, `ORDER BY "sort_order" ASC, "created_at" DESC`)
	if err != nil {
		return fail(err)
	}
	httpx.JSON(w, r, 200, rows)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	row, err := apps.One(db, `WHERE "id" = ?`, router.Param(r, "id"))
	if err != nil {
		return fail(err)
	}
	if row == nil {
		httpx.Error(w, r, 404, "Prompt app not found")
		return nil
	}
	httpx.JSON(w, r, 200, row)
	return nil
}

// newRow is the NewPromptApp databaseService.createPromptApp builds from
// the body (without id, sortOrder and the timestamps). ErrDefer for a
// value Node would bind in a way not reproduced here.
func newRow(in *jsonx.Object) (*jsonx.Object, error) {
	o := jsonx.NewObject()
	orNull := func(key string) {
		if v := in.Val(key); jsonx.Truthy(v) {
			o.Set(key, v)
		} else {
			o.Set(key, nil)
		}
	}
	coalesce := func(key string, def any) {
		if v := in.Val(key); v != nil {
			o.Set(key, v)
		} else {
			o.Set(key, def)
		}
	}
	o.Set("name", in.Val("name"))
	orNull("description")
	orNull("icon")
	o.Set("promptTemplate", in.Val("promptTemplate"))
	if v := in.Val("placeholders"); jsonx.Truthy(v) {
		o.Set("placeholders", v)
	} else {
		o.Set("placeholders", []any{})
	}
	orNull("model")
	orNull("tools")
	orNull("reasoningEffort")
	coalesce("expectsImageResult", false)
	coalesce("isIncognito", false)
	coalesce("enabled", true)
	orNull("shortcut")
	return o, nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if !jsonx.Truthy(in.Val("name")) || !jsonx.Truthy(in.Val("promptTemplate")) {
		httpx.Error(w, r, 400, "Missing required fields: name and promptTemplate")
		return nil
	}
	data, err := newRow(in)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck
	sortOrder, err := dbrow.NextSortOrder(tx, "prompt_apps")
	if err != nil {
		return fail(err)
	}
	id, now := dbrow.NewID(), dbrow.Now()
	cols := []string{`"id"`}
	args := []any{id}
	for _, c := range apps.Cols {
		v, ok := data.Get(c.Key)
		if !ok {
			continue
		}
		dv, err := toDriver(c, v)
		if err != nil {
			return err
		}
		cols = append(cols, `"`+c.Name+`"`)
		args = append(args, dv)
	}
	cols = append(cols, `"sort_order"`, `"created_at"`, `"updated_at"`)
	args = append(args, sortOrder, now, now)
	q := `INSERT INTO "prompt_apps" (` + strings.Join(cols, ", ") + `) VALUES (?` + strings.Repeat(", ?", len(cols)-1) + `)`
	if _, err := tx.Exec(q, args...); err != nil {
		return fail(err)
	}
	row, err := apps.One(tx, `WHERE "id" = ?`, id)
	if err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	httpx.JSON(w, r, 201, row)
	return nil
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	updates, ok := httpx.JSONBody(r, body, over)
	if !ok || updates.Has("id") {
		return httpx.ErrDefer // a body id would rewrite the primary key
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	data := updates.Clone()
	data.Set("updatedAt", dbrow.Now())
	set, args, err := updateSet(data)
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.Exec(`UPDATE "prompt_apps" SET `+set+` WHERE "id" = ?`, append(args, id)...)
	if err != nil {
		return fail(err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fail(err)
	} else if n == 0 {
		httpx.Error(w, r, 404, "Prompt app not found")
		return nil
	}
	row, err := apps.One(tx, `WHERE "id" = ?`, id)
	if err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	httpx.JSON(w, r, 200, row)
	return nil
}

// deleteApp deletes the row on a connection with foreign_keys on, as
// Node's is: executions cascade, chat_threads.prompt_app_id goes NULL.
func deleteApp(ctx context.Context, db *sql.DB, id string) (bool, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	res, err := conn.ExecContext(ctx, `DELETE FROM "prompt_apps" WHERE "id" = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	ok, err := deleteApp(r.Context(), db, router.Param(r, "id"))
	if err != nil {
		return fail(err)
	}
	if !ok {
		httpx.Error(w, r, 404, "Prompt app not found")
		return nil
	}
	httpx.NoContent(w)
	return nil
}

func (s *Service) reorder(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ids, isArr, err := dbrow.ReorderIDs(in)
	if err != nil {
		return err
	}
	if !isArr {
		httpx.Error(w, r, 400, "orderedIds must be an array")
		return nil
	}
	if err := dbrow.Reorder(r.Context(), db, "prompt_apps", ids); err != nil {
		return fail(err)
	}
	out := jsonx.NewObject()
	out.Set("success", true)
	httpx.JSON(w, r, 200, out)
	return nil
}

// queryLimit is `req.query.limit ? parseInt(limit, 10) : undefined`
// followed by `if (limit)`: 0 means no LIMIT. ok=false for a value whose
// parseInt this port does not reproduce (a repeated key, a sign, junk after
// the digits, a NaN, ...).
func queryLimit(r *http.Request) (limit int64, ok bool) {
	vals, present := r.URL.Query()["limit"]
	if !present {
		return 0, true
	}
	if len(vals) != 1 {
		return 0, false
	}
	v := vals[0]
	if v == "" {
		return 0, true
	}
	if len(v) > 15 {
		return 0, false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false
		}
		limit = limit*10 + int64(c-'0')
	}
	return limit, true
}

func (s *Service) executions(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	limit, ok := queryLimit(r)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	q := `WHERE "prompt_app_id" = ? ORDER BY "created_at" DESC`
	args := []any{router.Param(r, "id")}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := execs.All(db, q, args...)
	if err != nil {
		return fail(err)
	}
	httpx.JSON(w, r, 200, rows)
	return nil
}

func (s *Service) getExecution(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	row, err := execs.One(db, `WHERE "id" = ?`, router.Param(r, "id"))
	if err != nil {
		return fail(err)
	}
	if row == nil {
		httpx.Error(w, r, 404, "Execution not found")
		return nil
	}
	httpx.JSON(w, r, 200, row)
	return nil
}

func (s *Service) deleteExecution(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	res, err := db.ExecContext(r.Context(), `DELETE FROM "prompt_app_executions" WHERE "id" = ?`, router.Param(r, "id"))
	if err != nil {
		return fail(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fail(err)
	}
	if n == 0 {
		httpx.Error(w, r, 404, "Execution not found")
		return nil
	}
	httpx.NoContent(w)
	return nil
}
