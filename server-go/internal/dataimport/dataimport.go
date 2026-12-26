// Package dataimport is the Go port of POST /api/data/import
// (electron/server.ts importAllData): a backup made by GET /api/data/export
// goes back into the database, section by section, skipping every record
// whose id is already there.
//
// Go reproduces Node's steps in Node's order — providers, workspaces,
// prompt apps, prompts, threads with their messages, MCP servers, custom
// themes, memories, settings — with Drizzle's inserts as Drizzle builds
// them: every column of the table, the given value, else the schema's
// default, else NULL (so a missing required field fails the insert, and
// the record counts as skipped, as Node's per-record catch counts it). The
// whole import runs in ONE transaction on a foreign_keys=ON connection
// (Node's connection has them on too): an input Go meets half-way that it
// does not reproduce rolls everything back and Node imports it all, so
// nothing is written twice.
//
// Deferred to Node, before anything is written:
//   - a body that is not a JSON object, or carries a lone surrogate escape;
//   - a record that is not an object (a null one is a 500 halfway through:
//     the catch reads its id again), whose id is not a non-empty string, or a field of a type Drizzle and
//     better-sqlite3 would coerce (a number where text goes, a truthy
//     non-string where `|| null` keeps it, a non-integer order or depth);
//   - a prompt whose content holds an inline reference (indexBodyReferences
//     needs the extractor; without one it is a DELETE, run here);
//   - memories: a non-empty array needs Node's embedding provider;
//   - settings that are not an object, stored settings that are not one, or
//     a "__proto__" key.
//
// Node writes the rows straight through databaseService, with no broadcast
// and no cache refresh; so does Go.
package dataimport

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"math"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route's kill-switch name.
const Group = "data-import"

// Register adds the route.
func Register(r *router.Registry, db func() *sql.DB) {
	s := &service{db: db, now: dbrow.Now}
	r.Handle(http.MethodPost, "/api/data/import", Group, true, s.importAll)
}

type service struct {
	db  func() *sql.DB
	now func() string
}

var errDefer = httpx.ErrDefer

// loneSurrogate matches a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate Go's decoder replaces.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// count is one section's tally, keys in Node's order.
type count struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
}

type settingsResult struct {
	Imported bool `json:"imported"`
}

// results is importAllData's results object, keys in its order.
type results struct {
	Providers    count          `json:"providers"`
	Threads      count          `json:"threads"`
	PromptApps   count          `json:"promptApps"`
	Prompts      count          `json:"prompts"`
	Workspaces   count          `json:"workspaces"`
	MCPServers   count          `json:"mcpServers"`
	Skills       count          `json:"skills"`
	CustomThemes count          `json:"customThemes"`
	Memories     count          `json:"memories"`
	Settings     settingsResult `json:"settings"`
}

type answer struct {
	Success bool    `json:"success"`
	Message string  `json:"message"`
	Results results `json:"results"`
}

func (s *service) importAll(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.db == nil || s.db() == nil {
		return errDefer
	}
	// req.body is undefined without a body: `!importData`.
	if len(body) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid import data format")
		return nil
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return errDefer
	}
	if !jsonx.Truthy(in.Val("data")) {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid import data format")
		return nil
	}
	p, err := plan(in.Val("data"))
	if err != nil {
		return errDefer
	}
	ctx := r.Context()
	var res results
	if err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = s.run(ctx, tx, p)
		return err
	}); err != nil {
		if !errors.Is(err, errDefer) {
			log.Printf("[data-import] deferring after %v", err)
		}
		return errDefer
	}
	httpx.JSON(w, r, http.StatusOK, answer{Success: true, Message: "Data imported successfully", Results: res})
	return nil
}

// writeTx runs fn in one transaction with foreign keys on, as Node's
// connection has them.
func (s *service) writeTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	conn, err := s.db().Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`) //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- validation -------------------------------------------------------------

// importPlan is the data object, checked: each section is nil when Node
// skips it (absent, not an array).
type importPlan struct {
	providers, workspaces, promptApps, prompts, threads, mcpServers, customThemes []any
	settings                                                                      *jsonx.Object
}

// section is `data.<key> && Array.isArray(data.<key>)`.
func section(data *jsonx.Object, key string) []any {
	if data == nil {
		return nil
	}
	a, _ := data.Val(key).([]any)
	return a
}

func plan(v any) (*importPlan, error) {
	// A truthy primitive or an array: none of the keys is there.
	data, _ := jsonx.AsObject(v)
	p := &importPlan{
		providers:    section(data, "providers"),
		workspaces:   section(data, "workspaces"),
		promptApps:   section(data, "promptApps"),
		prompts:      section(data, "prompts"),
		threads:      section(data, "threads"),
		mcpServers:   section(data, "mcpServers"),
		customThemes: section(data, "customThemes"),
	}
	if data != nil {
		if m := section(data, "memories"); len(m) > 0 {
			return nil, errDefer // generateEmbedding + addMemory: Node's memory service
		}
		if st := data.Val("settings"); jsonx.Truthy(st) {
			o, ok := jsonx.AsObject(st)
			if !ok || o.Has("__proto__") {
				return nil, errDefer
			}
			p.settings = o
		}
	}
	checks := []struct {
		list  []any
		check func(*jsonx.Object) bool
	}{
		{p.providers, checkProvider},
		{p.workspaces, func(*jsonx.Object) bool { return true }},
		{p.promptApps, checkPromptApp},
		{p.prompts, checkPrompt},
		{p.threads, checkThread},
		{p.mcpServers, checkMCPServer},
		{p.customThemes, checkCustomTheme},
	}
	for _, c := range checks {
		for _, item := range c.list {
			// null: the TypeError's catch reads item.id again and throws to
			// the outer catch, a 500 after the writes so far.
			o, ok := jsonx.AsObject(item)
			if !ok {
				return nil, errDefer
			}
			if id, ok := o.Val("id").(string); !ok || id == "" {
				return nil, errDefer
			}
			if !c.check(o) {
				return nil, errDefer
			}
		}
	}
	// Workspaces: name and path text, the rest only read for truthiness.
	for _, item := range p.workspaces {
		if o, ok := jsonx.AsObject(item); ok && (!textOrNull(o, "name") || !textOrNull(o, "path") || !orNow(o, "createdAt") || !orNow(o, "updatedAt")) {
			return nil, errDefer
		}
	}
	return p, nil
}

// textOrNull: a string, null or absent (NULL: a NOT NULL column fails the
// insert); a number or boolean is something better-sqlite3 would bind.
func textOrNull(o *jsonx.Object, k string) bool {
	switch o.Val(k).(type) {
	case nil, string:
		return true
	}
	return false
}

// falsyOrText: `x || null` on a text column.
func falsyOrText(o *jsonx.Object, k string) bool {
	v := o.Val(k)
	if _, ok := v.(string); ok {
		return true
	}
	return !jsonx.Truthy(v)
}

// orNow: `x || now`.
func orNow(o *jsonx.Object, k string) bool { return falsyOrText(o, k) }

// intOrNull: `x ?? 0` on an integer column.
func intOrNull(o *jsonx.Object, k string) bool {
	switch x := o.Val(k).(type) {
	case nil:
		return true
	case float64:
		return x == math.Trunc(x) && math.Abs(x) <= 1<<53
	}
	return false
}

func checkProvider(o *jsonx.Object) bool {
	if !textOrNull(o, "name") || !textOrNull(o, "type") || !falsyOrText(o, "apiKey") || !falsyOrText(o, "baseURL") {
		return false
	}
	// apiKey === '***REDACTED***' → ''; then apiKey || ''.
	return true
}

func checkPromptApp(o *jsonx.Object) bool {
	for _, k := range []string{"description", "model", "icon", "reasoningEffort", "shortcut"} {
		if !falsyOrText(o, k) {
			return false
		}
	}
	return textOrNull(o, "name") && textOrNull(o, "promptTemplate") && intOrNull(o, "sortOrder") &&
		orNow(o, "createdAt") && orNow(o, "updatedAt")
}

func checkPrompt(o *jsonx.Object) bool {
	if c, ok := o.Val("content").(string); ok && strings.Contains(c, "](alma://") {
		return false // indexBodyReferences' extractor
	}
	return textOrNull(o, "name") && textOrNull(o, "content") && intOrNull(o, "sortOrder") &&
		orNow(o, "createdAt") && orNow(o, "updatedAt")
}

func checkThread(o *jsonx.Object) bool {
	if !textOrNull(o, "title") || !falsyOrText(o, "model") || !falsyOrText(o, "workspaceId") ||
		!orNow(o, "createdAt") || !orNow(o, "updatedAt") {
		return false
	}
	msgs, ok := o.Val("messages").([]any)
	if !ok {
		return true // not imported
	}
	for _, m := range msgs {
		mo, ok := jsonx.AsObject(m)
		if !ok {
			return false
		}
		id := mo.Val("_dbId")
		if !jsonx.Truthy(id) {
			id = mo.Val("id")
		}
		if s, ok := id.(string); !ok || s == "" {
			return false
		}
		if !falsyOrText(mo, "_parentId") || !falsyOrText(mo, "_slotId") || !intOrNull(mo, "_depth") ||
			!falsyOrText(mo, "_createdAt") || !falsyOrText(mo, "createdAt") {
			return false
		}
	}
	return true
}

func checkMCPServer(o *jsonx.Object) bool {
	return textOrNull(o, "name") && falsyOrText(o, "description") && falsyOrText(o, "registryId") &&
		orNow(o, "installedAt") && orNow(o, "updatedAt")
}

func checkCustomTheme(o *jsonx.Object) bool {
	return textOrNull(o, "name") && falsyOrText(o, "displayName") && falsyOrText(o, "type") && falsyOrText(o, "basedOn") &&
		orNow(o, "createdAt") && orNow(o, "updatedAt")
}

// ---- the import -------------------------------------------------------------

// str is a checked text field: nil for null/absent.
func str(o *jsonx.Object, k string) any {
	if s, ok := o.Val(k).(string); ok {
		return s
	}
	return nil
}

// orNull is `x || null` (checked: a string or falsy).
func orNull(o *jsonx.Object, k string) any {
	if s, ok := o.Val(k).(string); ok && s != "" {
		return s
	}
	return nil
}

// orDefault is `x || def` for a checked text field.
func orDefault(o *jsonx.Object, k, def string) string {
	if s, ok := o.Val(k).(string); ok && s != "" {
		return s
	}
	return def
}

// intOr0 is `x ?? 0` (checked: an integral number or null/absent).
func intOr0(o *jsonx.Object, k string) int64 {
	if f, ok := o.Val(k).(float64); ok {
		return int64(f)
	}
	return 0
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// jsonCol is a JSON-mode column's driver value: NULL for null/absent,
// JSON.stringify otherwise.
func jsonCol(v any) any {
	if v == nil {
		return nil
	}
	return jsonx.MarshalString(v)
}

// exists is the record's getXById: a row with the id. A row Drizzle could
// not map (a JSON column JSON.parse throws on) throws there, and the catch
// counts it skipped: the same answer as "already there".
func exists(ctx context.Context, tx *sql.Tx, table, id string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM "`+table+`" WHERE "id" = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// insertFailed logs an insert error Node's catch would log; the record is
// skipped.
func insertFailed(what string, id any, err error) {
	log.Printf("[data-import] Failed to import %s: %v %v", what, id, err)
}

func (s *service) run(ctx context.Context, tx *sql.Tx, p *importPlan) (results, error) {
	var res results
	type step struct {
		list []any
		cnt  *count
		fn   func(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error
	}
	for _, st := range []step{
		{p.providers, &res.Providers, s.provider},
		{p.workspaces, &res.Workspaces, s.workspace},
		{p.promptApps, &res.PromptApps, s.promptApp},
		{p.prompts, &res.Prompts, s.prompt},
		{p.threads, &res.Threads, s.thread},
		{p.mcpServers, &res.MCPServers, s.mcpServer},
		{p.customThemes, &res.CustomThemes, s.customTheme},
	} {
		for _, item := range st.list {
			if err := st.fn(ctx, tx, item.(*jsonx.Object), st.cnt); err != nil {
				return res, err
			}
		}
	}
	if p.settings != nil {
		ok, err := s.settings(ctx, tx, p.settings)
		if err != nil {
			return res, err
		}
		res.Settings.Imported = ok
	}
	return res, nil
}

// skipIfExists counts an existing record skipped; err is a read failure
// that is not a mapping error (deferred: the database answers oddly).
func skipIfExists(ctx context.Context, tx *sql.Tx, table, id string, c *count) (bool, error) {
	ok, err := exists(ctx, tx, table, id)
	if err != nil {
		return true, err
	}
	if ok {
		c.Skipped++
	}
	return ok, nil
}

func (s *service) provider(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "providers", id, c); done || err != nil {
		return err
	}
	apiKey := ""
	if k, ok := o.Val("apiKey").(string); ok && k != "***REDACTED***" {
		apiKey = k
	}
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "providers" ("id", "name", "type", "models", "available_models", "api_key", "base_url", "api_version", "is_response_api", "use_max_completion_tokens", "custom_headers", "image_generation_mode", "api_format", "acp_command", "acp_args", "acp_mcp_server_ids", "acp_auth_method_id", "acp_api_provider_id", "acp_model_mapping", "copilot_account_id", "icon", "enabled", "created_at", "updated_at")
		VALUES (?, ?, ?, '[]', '[]', ?, ?, NULL, 0, 0, NULL, 'sync', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 1, ?, ?)`,
		id, str(o, "name"), str(o, "type"), apiKey, orNull(o, "baseURL"), now, now)
	if err != nil {
		insertFailed("provider", id, err)
		c.Skipped++
		return nil
	}
	// if (provider.models || provider.enabled !== undefined) updateProvider(...)
	enabledV, hasEnabled := o.Get("enabled")
	if jsonx.Truthy(o.Val("models")) || hasEnabled {
		models := o.Val("models")
		if !jsonx.Truthy(models) {
			models = []any{}
		}
		enabled := true
		if enabledV != nil {
			enabled = jsonx.Truthy(enabledV)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "providers" SET "models" = ?, "enabled" = ?, "updated_at" = ? WHERE "providers"."id" = ?`,
			jsonx.MarshalString(providers.NormalizeEnabledModelIds(models)), b2i(enabled), s.now(), id); err != nil {
			insertFailed("provider", id, err)
			c.Skipped++
			return nil
		}
	}
	c.Imported++
	return nil
}

func (s *service) workspace(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "workspaces", id, c); done || err != nil {
		return err
	}
	// isHiddenTemporary: workspace.isTemporary || !workspace.showInList.
	hidden := jsonx.Truthy(o.Val("isTemporary")) || !jsonx.Truthy(o.Val("showInList"))
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "workspaces" ("id", "path", "name", "icon", "remote_host_id", "is_temporary", "show_in_list", "is_session", "is_worktree", "parent_workspace_id", "worktree_branch", "auto_worktree", "auto_worktree_base_branch", "pr_number", "pr_url", "pr_state", "pr_base_branch", "pinned_references", "project_card", "project_config", "archived_at", "created_at", "updated_at")
		VALUES (?, ?, ?, NULL, NULL, ?, ?, 0, 0, NULL, NULL, 0, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, ?, ?)`,
		id, str(o, "path"), str(o, "name"), b2i(hidden), b2i(!hidden), orDefault(o, "createdAt", now), orDefault(o, "updatedAt", now))
	if err != nil {
		insertFailed("workspace", id, err)
		c.Skipped++
		return nil
	}
	c.Imported++
	return nil
}

func (s *service) promptApp(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "prompt_apps", id, c); done || err != nil {
		return err
	}
	placeholders := o.Val("placeholders")
	if !jsonx.Truthy(placeholders) {
		placeholders = []any{}
	}
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "prompt_apps" ("id", "name", "description", "icon", "prompt_template", "placeholders", "model", "tools", "reasoning_effort", "expects_image_result", "is_incognito", "enabled", "shortcut", "window_width", "window_height", "font_size", "sort_order", "created_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, 0, 0, 1, ?, NULL, NULL, NULL, ?, ?, ?)`,
		id, str(o, "name"), orNull(o, "description"), orNull(o, "icon"), str(o, "promptTemplate"), jsonx.MarshalString(placeholders),
		orNull(o, "model"), orNull(o, "reasoningEffort"), orNull(o, "shortcut"), intOr0(o, "sortOrder"),
		orDefault(o, "createdAt", now), orDefault(o, "updatedAt", now))
	if err != nil {
		insertFailed("prompt app", id, err)
		c.Skipped++
		return nil
	}
	c.Imported++
	return nil
}

func (s *service) prompt(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "prompts", id, c); done || err != nil {
		return err
	}
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "prompts" ("id", "name", "content", "sort_order", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, ?)`,
		id, str(o, "name"), str(o, "content"), intOr0(o, "sortOrder"), orDefault(o, "createdAt", now), orDefault(o, "updatedAt", now))
	if err != nil {
		insertFailed("prompt", id, err)
		c.Skipped++
		return nil
	}
	// indexBodyReferences for content without an inline reference (its
	// errors are swallowed there too).
	_, _ = tx.ExecContext(ctx, `DELETE FROM reference_links WHERE from_uri = ? AND source = 'body'`, "alma://prompt/"+dbrow.EncodeReferenceSegment(id))
	c.Imported++
	return nil
}

// threadMapped is getThreadById: the row, or a mapping failure (a JSON
// column JSON.parse throws on).
func threadMapped(ctx context.Context, tx *sql.Tx, id string) (found, mapped bool, err error) {
	var tools, skills, meta any
	err = tx.QueryRowContext(ctx, `SELECT "tools", "skill_ids", "metadata" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&tools, &skills, &meta)
	if errors.Is(err, sql.ErrNoRows) {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	for _, v := range []any{tools, skills, meta} {
		ok, err := jsonParses(v)
		if err != nil {
			return true, false, err
		}
		if !ok {
			return true, false, nil
		}
	}
	return true, true, nil
}

// jsonParses is Drizzle's JSON-mode read of one value: NULL stays null,
// text must parse. A value of another storage class defers.
func jsonParses(v any) (bool, error) {
	switch x := v.(type) {
	case nil:
		return true, nil
	case string:
		if loneSurrogate.MatchString(x) {
			return false, errDefer
		}
		_, err := jsonx.Parse([]byte(x))
		return err == nil, nil
	}
	return false, errDefer
}

// messagesMapped is getMessagesByThreadId: how many rows, or a mapping
// failure.
func messagesMapped(ctx context.Context, tx *sql.Tx, threadID string) (n int, mapped bool, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT "message", "metadata" FROM "chat_messages" WHERE "thread_id" = ?`, threadID)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	mapped = true
	for rows.Next() {
		var msg, meta any
		if err := rows.Scan(&msg, &meta); err != nil {
			return 0, false, err
		}
		for _, v := range []any{msg, meta} {
			ok, err := jsonParses(v)
			if err != nil {
				return 0, false, err
			}
			if !ok {
				mapped = false
			}
		}
		n++
	}
	return n, mapped, rows.Err()
}

func (s *service) thread(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	existing, mapped, err := threadMapped(ctx, tx, id)
	if err != nil {
		return err
	}
	if !mapped {
		c.Skipped++ // getThreadById threw
		return nil
	}
	if !existing {
		meta := o.Val("metadata")
		if !jsonx.Truthy(meta) {
			meta = jsonx.NewObject()
		}
		now := s.now()
		// importThread: promptAppId and artifactWorkspaceId are not kept.
		_, err := tx.ExecContext(ctx, `INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
			VALUES (?, ?, ?, NULL, NULL, NULL, ?, NULL, 0, 0, 0, NULL, NULL, 0, ?, NULL, 'medium', NULL, NULL, ?, ?, ?)`,
			id, str(o, "title"), orNull(o, "model"), orNull(o, "workspaceId"), b2i(jsonx.Truthy(o.Val("enableArtifacts"))),
			jsonx.MarshalString(meta), orDefault(o, "createdAt", now), orDefault(o, "updatedAt", now))
		if err != nil {
			insertFailed("thread", id, err)
			c.Skipped++
			return nil
		}
	}
	n, mapped, err := messagesMapped(ctx, tx, id)
	if err != nil {
		return err
	}
	if !mapped {
		c.Skipped++ // getMessagesByThreadId threw (after the insert)
		return nil
	}
	if msgs, ok := o.Val("messages").([]any); ok && (!existing || n == 0) {
		for _, m := range msgs {
			if err := s.message(ctx, tx, id, m.(*jsonx.Object)); err != nil {
				insertFailed("thread", id, err)
				c.Skipped++ // the throw leaves the loop: the rest is not imported
				return nil
			}
		}
	}
	if existing {
		c.Skipped++
	} else {
		c.Imported++
	}
	return nil
}

// message is importMessage (an upsert on the id).
func (s *service) message(ctx context.Context, tx *sql.Tx, threadID string, m *jsonx.Object) error {
	id := m.Val("_dbId")
	if !jsonx.Truthy(id) {
		id = m.Val("id")
	}
	created := orDefault(m, "_createdAt", orDefault(m, "createdAt", s.now()))
	meta := m.Val("_metadata")
	if !jsonx.IsJSObject(meta) {
		meta = jsonx.NewObject() // `x || {}`, then typeof === 'object' ? x : {}
	}
	msg := jsonx.MarshalString(m)
	metaText := jsonx.MarshalString(meta)
	parent, slot, depth := orNull(m, "_parentId"), orNull(m, "_slotId"), intOr0(m, "_depth")
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "chat_messages" ("id", "thread_id", "parent_id", "slot_id", "depth", "parent_tool_call_id", "message", "timestamp", "metadata", "created_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)
		ON CONFLICT ("id") DO UPDATE SET "message" = ?, "parent_id" = ?, "slot_id" = ?, "depth" = ?, "metadata" = ?, "updated_at" = ?`,
		id, threadID, parent, slot, depth, msg, created, metaText, created, created,
		msg, parent, slot, depth, metaText, now)
	return err
}

func (s *service) mcpServer(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "mcp_servers", id, c); done || err != nil {
		return err
	}
	enabled := true // server.enabled ?? true
	if v := o.Val("enabled"); v != nil {
		enabled = jsonx.Truthy(v)
	}
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "mcp_servers" ("id", "registry_id", "name", "description", "config", "enabled", "status", "last_error", "installed_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, ?, 'disconnected', NULL, ?, ?)`,
		id, orNull(o, "registryId"), str(o, "name"), orNull(o, "description"), jsonCol(o.Val("config")), b2i(enabled),
		orDefault(o, "installedAt", now), orDefault(o, "updatedAt", now))
	if err != nil {
		insertFailed("MCP server", id, err)
		c.Skipped++
		return nil
	}
	c.Imported++
	return nil
}

func (s *service) customTheme(ctx context.Context, tx *sql.Tx, o *jsonx.Object, c *count) error {
	id := o.Val("id").(string)
	if done, err := skipIfExists(ctx, tx, "custom_themes", id, c); done || err != nil {
		return err
	}
	display := str(o, "name")
	if d := orNull(o, "displayName"); d != nil {
		display = d
	}
	now := s.now()
	_, err := tx.ExecContext(ctx, `INSERT INTO "custom_themes" ("id", "name", "display_name", "type", "base_30", "base_16", "based_on", "created_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, str(o, "name"), display, orDefault(o, "type", "dark"), jsonCol(o.Val("base30")), jsonCol(o.Val("base16")), orNull(o, "basedOn"),
		orDefault(o, "createdAt", now), orDefault(o, "updatedAt", now))
	if err != nil {
		insertFailed("custom theme", id, err)
		c.Skipped++
		return nil
	}
	c.Imported++
	return nil
}

// settings merges the imported settings over the stored ones
// ({...current, ...imported}) and saves them; false = Node's caught
// failure (stored settings JSON.parse throws on).
func (s *service) settings(ctx context.Context, tx *sql.Tx, in *jsonx.Object) (bool, error) {
	var stored sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default'`).Scan(&stored)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	merged := jsonx.NewObject()
	if found && stored.String != "" {
		if loneSurrogate.MatchString(stored.String) {
			return false, errDefer
		}
		v, err := jsonx.Parse([]byte(stored.String))
		if err != nil {
			log.Printf("[data-import] Failed to import settings: %v", err)
			return false, nil
		}
		cur, ok := jsonx.AsObject(v)
		if !ok || cur.Has("__proto__") {
			return false, errDefer // spreading a non-object
		}
		merged = cur
	}
	for _, k := range in.Keys() {
		v := in.Val(k)
		if k == "mobileRelay" {
			v = importedRelay(merged.Val("mobileRelay"), v)
		}
		merged.Set(k, v)
	}
	text := jsonx.MarshalString(merged)
	now := s.now()
	if found {
		_, err = tx.ExecContext(ctx, `UPDATE "app_settings" SET "settings_data" = ?, "updated_at" = ? WHERE "app_settings"."id" = 'default'`, text, now)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO "app_settings" ("id", "settings_data", "created_at", "updated_at") VALUES ('default', ?, ?, ?)`, text, now, now)
	}
	if err != nil {
		log.Printf("[data-import] Failed to import settings: %v", err)
		return false, nil
	}
	return true, nil
}

// newConnectCode is a fresh pairing code, as Remote Access's Regenerate
// makes one (mobilerelay generateConnectCode); a var for tests.
var newConnectCode = func() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// importedRelay is the mobileRelay section an import leaves: the backup's
// settings (relay address, account, E2E), but never its pairing. The
// relay serves one computer per pairing code, so a code carried over
// from the computer the backup came from made the two take the phone
// from each other, and the second computer could never be added
// (Discord: Freedom). This computer keeps its own code (and retired
// codes) when it has one; with none, a backup's code is replaced by a
// fresh one, and the phone pairs with this computer by its new QR code.
func importedRelay(stored, imported any) any {
	in, ok := jsonx.AsObject(imported)
	if !ok || in == nil {
		return imported
	}
	out := in.Clone()
	cur, _ := jsonx.AsObject(stored)
	if code, _ := cur.Val("connectCode").(string); cur != nil && code != "" {
		for _, k := range []string{"connectCode", "retiredCodes"} {
			if v, has := cur.Get(k); has {
				out.Set(k, v)
			} else {
				out.Delete(k)
			}
		}
		return out
	}
	out.Delete("retiredCodes")
	if code, _ := in.Val("connectCode").(string); code != "" {
		out.Set("connectCode", newConnectCode())
	}
	return out
}
