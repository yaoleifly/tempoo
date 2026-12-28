// Package workspaces is the Go port of the workspace route group
// (electron/server.ts, /api/workspaces/*): project CRUD, the file tree and
// file operations, the git routes (which shell out to the git binary with
// the same arguments and environment as electron/gitService.ts), worktrees,
// rebase and conflicts, worktree cleanup and the pinned references
// (electron/references/api.ts).
//
// Node keeps what depends on its own machinery, and those routes are not
// registered here: everything that calls an LLM (commit messages, AI conflict resolution,
// project-card proposals) and worktrunk; B48 serves the
// project card and config (projectcard.go), B72 the card's consult and
// draft (consult.go). B33 serves the workspace PR routes, which run the GitHub
// CLI (github.go). Registered handlers return httpx.ErrDefer for
// inputs whose Node behavior they do not reproduce: remote-host workspaces
// (ssh), absolute paths read outside the workspace, worktree creation with
// worktrunk or dependency setup, the archive cleanup, deletes that would
// remove a temporary folder, and unusual body shapes.
//
// Security: every file operation resolves the target with a separator- and
// symlink-aware containment check (contain.go). Node's mkdir, rename, copy,
// move, delete and conflict resolution answer 403 the same way; Go applies
// the check to every file route (stricter on purpose). A commit hash that
// would be read as a git option is refused (NODE-BUG, still Node's).
package workspaces

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// Group is the route group's kill-switch name.
const Group = "workspaces"

// Service serves the workspaces group.
type Service struct {
	DB      func() *sql.DB // nil until the database is open
	Bridge  *nodebridge.Client
	DataDir string // Electron's userData: the default workspace lives in workspaces/default
	// Gen asks the tool model (B63's git routes); nil leaves them to Node.
	Gen *toolgen.Service
	// AdmitWS runs Node's connection checks for /ws/preview (B73); nil
	// leaves that socket to Node.
	AdmitWS func(*wshub.Client) bool
	// Proxy is Node, for the /ws/workspace/:id connections Go leaves to it
	// (G9b); nil leaves the whole socket to Node.
	Proxy http.Handler
	// Resolve is resolveReference(uri, {full}) for the kinds Go resolves
	// (turnrefs.Resolve; found=false for a non-reference). The project
	// card names its raw resume pointers with it; nil leaves those to Node.
	Resolve func(ctx context.Context, uri string, full bool) (*jsonx.Object, bool, error)
	// BunPath is resolveBunPath() (G274: the server's, Go's own while Node
	// is idle); nil asks Node's through the bridge.
	BunPath func(ctx context.Context) (string, error)
	// RemoteGit is buildRemoteGitArgs for a remote workspace's host
	// (remotehosts.Daemons.GitSpawner, G378); nil leaves remote git to Node.
	RemoteGit func(hostID, cwd string) (func(args []string) (file string, argv []string), error)
	// RemoteTree is getRemoteDaemon(hostId).call('tree', {path, showHidden})
	// (G379); nil leaves a remote workspace's file tree to Node.
	RemoteTree func(ctx context.Context, hostID, path string, showHidden bool) (any, error)
	// RemoteCall is getRemoteDaemon(hostId).call (remotehosts.Daemons.Call,
	// G380); nil leaves a remote workspace's file reads to Node.
	RemoteCall func(ctx context.Context, hostID, method string, params map[string]any, timeout time.Duration) (json.RawMessage, error)
	// SessionRoot resolves general.sessionWorkspaceRoot (default ~/Documents/Alma).
	SessionRoot func(ctx context.Context, db *sql.DB) (string, error)
}

var errDefer = httpx.ErrDefer

// Register adds the group's routes in Express's order.
func (s *Service) Register(r *router.Registry) {
	const ws = "/api/workspaces/:id"
	h := func(m, p string, body bool, fn router.Handler) {
		if strings.HasPrefix(p, ws+"/git/") {
			fn = repoAware(fn) // nestedrepos.go
		}
		r.Handle(m, p, Group, body, fn)
	}
	get, post, put, del := http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete

	h(get, "/api/workspaces", false, s.list)
	h(post, "/api/workspaces", true, s.create)
	h(post, "/api/workspaces/resolve-path", true, s.resolvePath)
	h(post, "/api/workspaces/session", true, s.createSession)

	h(get, ws+"/files", false, s.files)
	h(get, ws+"/files/{*filePath}", false, s.fileContent)
	h(get, ws+"/files-binary/{*filePath}", false, s.fileBinary)
	h(put, ws+"/files/{*filePath}", true, s.saveFile)
	h(post, ws+"/files/touch", true, s.touch)
	h(post, ws+"/files/mkdir", true, s.mkdir)
	h(post, ws+"/files/rename", true, s.rename)
	h(post, ws+"/files/copy", true, s.copyOrMove(false))
	h(post, ws+"/files/move", true, s.copyOrMove(true))
	h(post, ws+"/files-upload", true, s.upload) // G161
	h(del, ws+"/files/{*filePath}", false, s.deleteFile)

	h(get, ws+"/preview/detect", false, s.previewDetect)
	h(get, ws+"/preview/html-files", false, s.previewHTMLFiles)
	h(post, ws+"/preview/start", true, s.previewStart)
	h(post, ws+"/preview/stop", false, s.previewStop)
	h(get, ws+"/preview/status", false, s.previewStatus)
	if s.AdmitWS != nil {
		r.HandleWSPrefix("/ws/preview/", Group, PreviewSocket(s.AdmitWS))
	}
	if s.AdmitWS != nil && s.Proxy != nil && WorkspaceWSEnabled() {
		r.HandleWSPrefix(WorkspaceWSPrefix, Group, s.WorkspaceSocket(s.Proxy))
	}

	h(get, ws+"/git/repos", false, s.gitRepos) // Go's own
	h(get, ws+"/git/status", false, s.gitStatus)
	h(get, ws+"/git/is-repo", false, s.gitIsRepo)
	h(post, ws+"/git/init", false, s.gitInit)
	h(post, ws+"/git/stage", true, s.gitPaths("Failed to stage files: ", gitStage))
	h(post, ws+"/git/unstage", true, s.gitPaths("Failed to unstage files: ", gitUnstage))
	h(post, ws+"/git/stage-all", false, s.gitSimple("Failed to stage all files: ", func(g *git) error { _, err := g.run("add", "-A"); return err }))
	h(post, ws+"/git/unstage-all", false, s.gitSimple("Failed to unstage all files: ", gitUnstageAll))
	h(post, ws+"/git/discard", true, s.gitPaths("Failed to discard changes: ", gitDiscard))
	h(get, ws+"/git/diff", false, s.gitDiff)
	h(get, ws+"/git/diff-stats", false, s.gitDiffStats)
	h(post, ws+"/git/commit", true, s.gitCommit)
	h(get, ws+"/git/log", false, s.gitLog)
	h(get, ws+"/git/commit/:hash", false, s.gitCommitDetail)
	h(get, ws+"/git/branches", false, s.gitBranches)
	h(post, ws+"/git/checkout", true, s.gitCheckout)
	h(post, ws+"/git/create-branch", true, s.gitCreateBranch)
	h(del, ws+"/git/branch", true, s.gitDeleteBranch)
	h(get, ws+"/git/remotes", false, s.gitRemotes)
	h(post, ws+"/git/push", true, s.gitPush)
	h(post, ws+"/git/pull", true, s.gitPull)
	h(post, ws+"/git/fetch", true, s.gitFetch)
	h(get, ws+"/git/stash", false, s.gitStashes)
	h(post, ws+"/git/stash/push", true, s.gitStashPush)
	h(post, ws+"/git/stash/pop", true, s.gitStashIndex("pop", "Failed to pop stash"))
	h(post, ws+"/git/stash/apply", true, s.gitStashIndex("apply", "Failed to apply stash"))
	h(post, ws+"/git/stash/drop", true, s.gitStashIndex("drop", "Failed to drop stash"))
	h(post, ws+"/git/generate-commit-message", false, s.generateCommitMessage) // B63
	h(get, ws+"/git/worktrees", false, s.worktrees)
	h(post, ws+"/git/worktrees", true, s.createWorktree)
	h(del, ws+"/git/worktrees", true, s.deleteWorktree)
	// B33: the PR routes spawn gh and git as githubService does (github.go).
	h(get, ws+"/github/pr", false, s.getPR)
	h(post, ws+"/github/pr", true, s.createPR)
	h(post, ws+"/github/pr/merge", true, s.prAction(true))
	h(post, ws+"/github/pr/close", false, s.prAction(false))
	h(get, ws+"/github/pr/refresh", false, s.refreshPR)
	if PRByNumberEnabled() {
		h(get, ws+"/github/pr/:number", false, s.getPRByNumber)
	}
	if PRCheckoutEnabled() {
		h(post, ws+"/github/pr/:number/checkout", true, s.checkoutPR) // g190_prcheckout.go
	}
	h(get, ws+"/favicon", false, s.favicon)
	h(get, ws+"/github/ci-logs", false, s.ciLogs)
	h(get, ws+"/git/rebase/status", false, s.rebaseStatus)
	h(post, ws+"/git/rebase", true, s.rebaseStart)
	h(post, ws+"/git/rebase/continue", false, s.rebaseContinue)
	h(post, ws+"/git/rebase/abort", false, s.rebaseAbort)
	h(get, ws+"/git/conflicts", false, s.conflicts)
	h(post, ws+"/git/conflicts/resolve", true, s.resolveConflict)
	h(post, ws+"/git/conflicts/resolve-ai", true, s.resolveConflictAI)         // B63
	h(post, ws+"/git/conflicts/resolve-all-ai", true, s.resolveAllConflictsAI) // B63
	h(post, ws+"/worktree/cleanup", true, s.cleanup)

	h(get, ws, false, s.get)
	h(put, ws, true, s.update)
	h(del, ws, false, s.delete)
	h(post, ws+"/make-project", true, s.makeProject) // makeproject.go

	h(get, ws+"/pinned-references", false, s.getPins)
	h(put, ws+"/pinned-references", true, s.putPins)
	h(get, ws+"/project-card", false, s.getCard)
	h(put, ws+"/project-card", true, s.putCard)
	h(put, ws+"/additional-paths", true, s.putAdditionalPaths) // G185
	h(post, ws+"/project-card/propose", true, s.proposeCard)
	h(post, ws+"/project-card/resolve-proposal", true, s.resolveProposal)
	h(put, ws+"/project-config", true, s.putConfig)
	h(get, ws+"/project-card/consult", false, s.getConsult)
	h(post, ws+"/project-card/consult", true, s.postConsult)
	h(del, ws+"/project-card/consult", false, s.deleteConsult)
	h(post, ws+"/project-card/draft", true, s.draftCard)
}

// ---- rows ---------------------------------------------------------------

// columns are the workspaces columns in the drizzle schema's order, which is
// the key order of every row Node sends.
var columns = []struct {
	key, col string
	kind     byte // 's' text, 'b' boolean, 'i' integer
	notNull  bool
}{
	{"id", "id", 's', true},
	{"path", "path", 's', true},
	{"name", "name", 's', true},
	{"icon", "icon", 's', false},
	{"remoteHostId", "remote_host_id", 's', false},
	{"isTemporary", "is_temporary", 'b', true},
	{"showInList", "show_in_list", 'b', true},
	{"isSession", "is_session", 'b', true},
	{"isWorktree", "is_worktree", 'b', true},
	{"parentWorkspaceId", "parent_workspace_id", 's', false},
	{"worktreeBranch", "worktree_branch", 's', false},
	{"autoWorktree", "auto_worktree", 'b', true},
	{"autoWorktreeBaseBranch", "auto_worktree_base_branch", 's', false},
	{"prNumber", "pr_number", 'i', false},
	{"prUrl", "pr_url", 's', false},
	{"prState", "pr_state", 's', false},
	{"prBaseBranch", "pr_base_branch", 's', false},
	{"pinnedReferences", "pinned_references", 's', false},
	{"projectCard", "project_card", 's', false},
	{"projectConfig", "project_config", 's', false},
	{"archivedAt", "archived_at", 's', false},
	{"additionalPaths", "additional_paths", 's', false},
	{"createdAt", "created_at", 's', true},
	{"updatedAt", "updated_at", 's', true},
}

var selectCols = func() string {
	cs := make([]string, len(columns))
	for i, c := range columns {
		cs[i] = `"` + c.col + `"`
	}
	return strings.Join(cs, ", ")
}()

// workspace is one row as drizzle returns it.
type workspace struct {
	obj *jsonx.Object
}

func (w *workspace) str(k string) string {
	s, _ := w.obj.Val(k).(string)
	return s
}

func (w *workspace) ID() string               { return w.str("id") }
func (w *workspace) Path() string             { return w.str("path") }
func (w *workspace) Name() string             { return w.str("name") }
func (w *workspace) RemoteHostID() string     { return w.str("remoteHostId") }
func (w *workspace) ParentID() string         { return w.str("parentWorkspaceId") }
func (w *workspace) bool(k string) bool       { b, _ := w.obj.Val(k).(bool); return b }
func (w *workspace) IsTemporary() bool        { return w.bool("isTemporary") }
func (w *workspace) IsWorktree() bool         { return w.bool("isWorktree") }
func (w *workspace) ArchivedAt() any          { return w.obj.Val("archivedAt") }
func (w *workspace) PinnedRefs() string       { return w.str("pinnedReferences") }
func (w *workspace) withExtra() *jsonx.Object { return w.obj.Clone() }

type rowScanner interface{ Scan(dest ...any) error }

// scanWorkspace maps a row as drizzle does: booleans through Number(v)===1,
// NULL stays null. A value drizzle would hand over differently (a BLOB, an
// integer past 2^53, a REAL in an integer column) defers.
func scanWorkspace(sc rowScanner) (*workspace, error) {
	vals := make([]any, len(columns))
	ptrs := make([]any, len(columns))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := sc.Scan(ptrs...); err != nil {
		return nil, err
	}
	o := jsonx.NewObject()
	for i, c := range columns {
		v, err := mapColumn(c.kind, vals[i])
		if err != nil {
			return nil, err
		}
		o.Set(c.key, v)
	}
	return &workspace{obj: o}, nil
}

func mapColumn(kind byte, v any) (any, error) {
	if b, ok := v.([]byte); ok {
		if kind == 's' {
			// A TEXT column comes back as []byte from some drivers.
			if !utf8.Valid(b) {
				return nil, errDefer
			}
			v = string(b)
		} else {
			return nil, errDefer
		}
	}
	switch kind {
	case 'b':
		switch x := v.(type) {
		case nil:
			return nil, nil
		case int64:
			return x == 1, nil
		case float64:
			return x == 1, nil
		case bool:
			return x, nil
		case string:
			return jsonx.StringToNumber(x) == 1, nil
		}
		return nil, errDefer
	default:
		switch x := v.(type) {
		case nil, string, float64:
			return x, nil
		case int64:
			if x > 1<<53 || x < -(1<<53) {
				return nil, errDefer
			}
			return x, nil
		case bool:
			if x {
				return int64(1), nil
			}
			return int64(0), nil
		}
	}
	return nil, errDefer
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func queryOne(ctx context.Context, q querier, where string, args ...any) (*workspace, error) {
	w, err := scanWorkspace(q.QueryRowContext(ctx, "SELECT "+selectCols+" FROM workspaces WHERE "+where+" LIMIT 1", args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func queryAll(ctx context.Context, q querier, where string, args ...any) ([]*workspace, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+selectCols+" FROM workspaces"+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func byID(ctx context.Context, q querier, id string) (*workspace, error) {
	return queryOne(ctx, q, `"id" = ?`, id)
}

func threadCount(ctx context.Context, q querier, id string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM chat_threads WHERE workspace_id = ?`, id).Scan(&n)
	return n, err
}

// projectThreadCountSQL counts a project and every worktree descended from
// it. path accumulates visited ids, so a corrupt parent chain cannot recurse
// forever. botlane.NotLane keeps the same rows out as the thread list.
var projectThreadCountSQL = `WITH RECURSIVE project_tree(id, path) AS (
    SELECT ?1, ',' || ?1 || ',' FROM workspaces WHERE id = ?1
    UNION ALL
    SELECT w.id, pt.path || w.id || ','
    FROM workspaces w JOIN project_tree pt ON w.parent_workspace_id = pt.id
    WHERE instr(pt.path, ',' || w.id || ',') = 0
)
SELECT count(*) FROM chat_threads t JOIN project_tree pt ON t.workspace_id = pt.id
WHERE ` + botlane.NotLane("t.")

// shownProjectThreadCount is the API's project threadCount: the project's
// listed threads plus its worktrees'. The sidebar itself walks thread
// workspace ids up to the project, so this keeps every client reading
// workspace threadCount in step with it.
func shownProjectThreadCount(ctx context.Context, q querier, id string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, projectThreadCountSQL, id).Scan(&n)
	return n, err
}

func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// generateID is databaseService.generateId(): Date.now() in base 36, then
// the base-36 digits of a Math.random() fraction.
func generateID() string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, 11)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			n = big.NewInt(int64(time.Now().UnixNano() % 36))
		}
		b[i] = digits[n.Int64()]
	}
	// Math.random().toString(36) never ends in 0.
	if b[len(b)-1] == '0' {
		b[len(b)-1] = '1'
	}
	return strconv.FormatInt(time.Now().UnixMilli(), 36) + string(b)
}

// ---- request helpers ----------------------------------------------------

// db returns the database when every table exists, else nil (defer).
func (s *Service) db(tables ...string) *sql.DB {
	if s.DB == nil {
		return nil
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	for _, t := range append([]string{"workspaces"}, tables...) {
		if ok, err := store.TableExists(db, t); err != nil || !ok {
			return nil
		}
	}
	return db
}

// query is req.query under Express 5's "simple" parser (querystring).
// Inputs where Go's parser and querystring could disagree are left to Node.
func query(r *http.Request) (url.Values, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, vs := range v {
		if !utf8.ValidString(k) {
			return nil, false
		}
		for _, s := range vs {
			if !utf8.ValidString(s) {
				return nil, false
			}
		}
	}
	return v, true
}

// qone is req.query[k] when it is a single string; repeated reports an array.
func qone(v url.Values, k string) (s string, present, repeated bool) {
	vs, ok := v[k]
	if !ok {
		return "", false, false
	}
	if len(vs) != 1 {
		return "", true, true
	}
	return vs[0], true, false
}

func qtrue(v url.Values, k string) bool {
	s, _, rep := qone(v, k)
	return !rep && s == "true"
}

// body is express.json's req.body for a route that reads it.
func body(r *http.Request, b []byte, over bool) (*jsonx.Object, bool) {
	return httpx.JSONBody(r, b, over)
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func errMsg(prefix string, err error) string { return prefix + err.Error() }

// effect broadcasts on /ws/threads through Node's broadcastThreadSync; a
// failure is logged (the row is committed, as in Node).
func (s *Service) effect(typ string, data any) {
	if s.Bridge == nil {
		log.Printf("[workspaces] no Node bridge for %s", typ)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Bridge.RefsEffect(ctx, nil, typ, data); err != nil {
		log.Printf("[workspaces] Node bridge (%s): %v", typ, err)
	}
}

// lookup loads the :id workspace. ws is nil (after a 404) when it does not
// exist; err defers or is a database failure.
func (s *Service) lookup(w http.ResponseWriter, r *http.Request, db *sql.DB) (*workspace, error) {
	ws, err := byID(r.Context(), db, router.Param(r, "id"))
	if err != nil {
		return nil, err
	}
	if ws == nil {
		httpx.Error(w, r, 404, "Workspace not found")
	}
	return ws, nil
}

// local reports a workspace whose path and git commands are on this
// machine: resolveHostIdForPath (the first row with this path) has no host.
func local(ctx context.Context, db *sql.DB, ws *workspace) (bool, error) {
	if ws.RemoteHostID() != "" {
		return false, nil
	}
	first, err := queryOne(ctx, db, `"path" = ?`, ws.Path())
	if err != nil {
		return false, err
	}
	return first == nil || first.RemoteHostID() == "", nil
}

// defaultWorkspace is getOrCreateDefaultWorkspace's row; nil when Node is
// to create it (the caller defers). Go creates it (chanops.DefaultWorkspace)
// unless chanops.DefaultWorkspaceInGo is off: a lazy Node never ran its startup
// initializeDefaultWorkspace, and a fresh database's first GET
// /api/workspaces would otherwise start it.
func (s *Service) defaultWorkspace(ctx context.Context, db *sql.DB) (*workspace, error) {
	if s.DataDir == "" {
		return nil, nil
	}
	p := filepath.Join(s.DataDir, "workspaces", "default")
	ws, err := queryOne(ctx, db, `"path" = ?`, p)
	if err != nil || ws != nil || !chanops.DefaultWorkspaceInGo() {
		return ws, err
	}
	if _, err := chanops.DefaultWorkspace(ctx, db, s.DataDir); err != nil {
		return nil, err
	}
	return queryOne(ctx, db, `"path" = ?`, p)
}

// ---- CRUD ---------------------------------------------------------------

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("chat_threads")
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	ctx := r.Context()
	var conds []string
	if !qtrue(q, "includeWorktrees") {
		conds = append(conds, `("is_worktree" = 0 OR "is_worktree" IS NULL)`)
	}
	if !qtrue(q, "includeHiddenTemporary") {
		conds = append(conds, `"show_in_list" = 1`)
	}
	if !qtrue(q, "includeArchived") {
		conds = append(conds, `"archived_at" IS NULL`)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	// The default row is made before the list is read: Node's startup
	// initializeDefaultWorkspace has made it by the time its route lists,
	// and a lazy Node never ran that, so a fresh database's first list
	// would leave the default out (G23).
	def, err := s.defaultWorkspace(ctx, db)
	if err != nil || def == nil {
		return errDefer
	}
	list, err := queryAll(ctx, db, where+` ORDER BY "created_at" DESC`)
	if err != nil {
		return err
	}
	out := make([]any, 0, len(list))
	for _, ws := range list {
		n, err := shownProjectThreadCount(ctx, db, ws.ID())
		if err != nil {
			return err
		}
		o := ws.withExtra()
		o.Set("threadCount", n)
		o.Set("isDefault", ws.ID() == def.ID())
		out = append(out, o)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("chat_threads")
	if db == nil {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	n, err := shownProjectThreadCount(r.Context(), db, ws.ID())
	if err != nil {
		return err
	}
	o := ws.withExtra()
	o.Set("threadCount", n)
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	path, name, isTemp, host := b.Val("path"), b.Val("name"), b.Val("isTemporary"), b.Val("remoteHostId")
	if !jsonx.Truthy(path) || !jsonx.Truthy(name) {
		httpx.Error(w, r, 400, "Path and name are required")
		return nil
	}
	p, ok1 := path.(string)
	n, ok2 := name.(string)
	if !ok1 || !ok2 || strings.ContainsRune(p, 0) {
		return errDefer
	}
	if isTemp != nil {
		if _, ok := isTemp.(bool); !ok {
			return errDefer
		}
	}
	ctx := r.Context()
	hostID := ""
	if host != nil {
		h, ok := host.(string)
		if !ok {
			return errDefer
		}
		hostID = h
	}
	if hostID != "" {
		var one int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM remote_hosts WHERE id = ? LIMIT 1`, hostID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			httpx.Error(w, r, 400, "Unknown remote host")
			return nil
		}
		if err != nil {
			return err
		}
	}
	// The drives list (GET /api/fs/browse) is not a folder.
	if runtime.GOOS == "windows" && hostID == "" && p == "This PC" {
		httpx.Error(w, r, 400, "Choose a drive or a folder in it.")
		return nil
	}
	if runtime.GOOS == "windows" && hostID == "" {
		p = wholeWslShare(p)
	}
	// getWorkspaceByPath(path, remoteHostId ?? null): "" is a string host.
	var existing *workspace
	var err error
	if host == nil {
		existing, err = queryOne(ctx, db, `"path" = ? AND "remote_host_id" IS NULL`, p)
	} else {
		existing, err = queryOne(ctx, db, `"path" = ? AND "remote_host_id" = ?`, p, hostID)
	}
	if err != nil {
		return err
	}
	if existing != nil && jsonx.Truthy(existing.ArchivedAt()) {
		restored, err := updateRow(ctx, db, existing.ID(), []string{"archived_at", "show_in_list"}, []any{nil, 1})
		if err != nil {
			return err
		}
		if restored == nil {
			restored = existing
		}
		httpx.JSON(w, r, 200, restored.obj)
		s.effect("workspace_created", restored.obj)
		return nil
	}
	if existing != nil && !existing.bool("showInList") && !existing.IsTemporary() && !existing.bool("isSession") && !existing.IsWorktree() {
		// A folder's hidden row (resolve-path: a herdr chat's dock)
		// becomes the project it is now added as.
		shown, err := updateRow(ctx, db, existing.ID(), []string{"show_in_list", "name"}, []any{1, n})
		if err != nil {
			return err
		}
		if shown == nil {
			shown = existing
		}
		httpx.JSON(w, r, 200, shown.obj)
		s.effect("workspace_created", shown.obj)
		return nil
	}
	if existing != nil {
		httpx.JSON(w, r, 409, obj("error", "Workspace with this path already exists", "workspace", existing.obj))
		return nil
	}
	temp := false
	if isTemp != nil {
		temp = isTemp.(bool)
	}
	var hostVal any
	if host != nil {
		hostVal = hostID
	}
	now := nowISO()
	ws, err := insertWorkspace(ctx, db, newWorkspace{path: p, name: n, remoteHostID: hostVal, isTemporary: temp, showInList: true, createdAt: now, updatedAt: now})
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 201, ws.obj)
	s.effect("workspace_created", ws.obj)
	return nil
}

type newWorkspace struct {
	path, name               string
	remoteHostID             any
	isTemporary, showInList  bool
	isWorktree               bool
	parentID, worktreeBranch any
	createdAt, updatedAt     string
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// insertWorkspace is databaseService.createWorkspace: drizzle's insert
// lists the given columns; the rest take their table defaults.
func insertWorkspace(ctx context.Context, db *sql.DB, nw newWorkspace) (*workspace, error) {
	id := generateID()
	_, err := db.ExecContext(ctx, `INSERT INTO workspaces ("id", "path", "name", "remote_host_id", "is_temporary", "show_in_list", "is_worktree", "parent_workspace_id", "worktree_branch", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, nw.path, nw.name, nw.remoteHostID, b2i(nw.isTemporary), b2i(nw.showInList), b2i(nw.isWorktree), nw.parentID, nw.worktreeBranch, nw.createdAt, nw.updatedAt)
	if err != nil {
		return nil, err
	}
	return byID(ctx, db, id)
}

// updateRow is databaseService.updateWorkspace: the given columns plus
// updated_at, returning the row (nil when there is none).
func updateRow(ctx context.Context, db *sql.DB, id string, cols []string, vals []any) (*workspace, error) {
	set := make([]string, 0, len(cols)+1)
	args := make([]any, 0, len(vals)+2)
	for i, c := range cols {
		set = append(set, `"`+c+`" = ?`)
		args = append(args, vals[i])
	}
	set = append(set, `"updated_at" = ?`)
	args = append(args, nowISO(), id)
	res, err := db.ExecContext(ctx, `UPDATE workspaces SET `+strings.Join(set, ", ")+` WHERE "id" = ?`, args...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	return byID(ctx, db, id)
}

var pngDataURL = lazyre.New(`^data:image/png;base64,[A-Za-z0-9+/]+=*$`)

func (s *Service) update(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	upd := b.Clone()
	upd.Delete("pinnedReferences")
	upd.Delete("projectCard")
	upd.Delete("projectConfig")
	upd.Delete("additionalPaths")
	var cols []string
	var vals []any
	if upd.Has("name") {
		n, _ := upd.Val("name").(string)
		n = jsonx.TrimJS(n)
		if n == "" {
			httpx.Error(w, r, 400, "Project name cannot be empty")
			return nil
		}
		cols, vals = append(cols, "name"), append(vals, n)
	}
	if upd.Has("icon") {
		icon, _ := upd.Val("icon").(string)
		icon = jsonx.TrimJS(icon)
		if strings.HasPrefix(icon, "data:") {
			if !pngDataURL.MatchString(icon) || utf16Len(icon) > 200_000 {
				httpx.Error(w, r, 400, "Project icon must be an emoji or a small PNG")
				return nil
			}
			cols, vals = append(cols, "icon"), append(vals, icon)
		} else if icon == "" {
			cols, vals = append(cols, "icon"), append(vals, nil)
		} else {
			sliced, ok := sliceUTF16(icon, 32)
			if !ok {
				return errDefer
			}
			cols, vals = append(cols, "icon"), append(vals, sliced)
		}
	}
	for _, k := range upd.Keys() {
		switch k {
		case "name", "icon", "updatedAt":
			continue
		}
		v := upd.Val(k)
		col, ok := updatable(k, v)
		if !ok {
			return errDefer
		}
		cols, vals = append(cols, col), append(vals, sqlArg(v))
	}
	ws, err := updateRow(r.Context(), db, router.Param(r, "id"), cols, vals)
	if err != nil {
		return err
	}
	if ws == nil {
		httpx.Error(w, r, 404, "Workspace not found")
		return nil
	}
	httpx.JSON(w, r, 200, ws.obj)
	s.effect("workspace_updated", ws.obj)
	return nil
}

// updatable maps a generic-update key whose drizzle write Go reproduces to
// its column: booleans given as JSON booleans, text given as a string (or
// null where the column allows it). Anything else defers.
func updatable(k string, v any) (string, bool) {
	for _, c := range columns {
		if c.key != k {
			continue
		}
		if k == "id" {
			return "", false
		}
		switch c.kind {
		case 'b':
			_, ok := v.(bool)
			return c.col, ok
		case 's':
			if v == nil {
				return c.col, !c.notNull
			}
			_, ok := v.(string)
			return c.col, ok
		}
		return "", false
	}
	return "", false
}

func sqlArg(v any) any {
	if b, ok := v.(bool); ok {
		return b2i(b)
	}
	return v
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("chat_threads")
	if db == nil {
		return errDefer
	}
	ctx := r.Context()
	id := router.Param(r, "id")
	def, err := s.defaultWorkspace(ctx, db)
	if err != nil {
		return err
	}
	if def == nil {
		return errDefer
	}
	if id == def.ID() {
		httpx.Error(w, r, 400, "Cannot delete the default workspace")
		return nil
	}
	ws, err := byID(ctx, db, id)
	if err != nil {
		return err
	}
	if ws == nil {
		httpx.Error(w, r, 404, "Workspace not found")
		return nil
	}
	n, err := threadCount(ctx, db, id)
	if err != nil {
		return err
	}
	if !ws.IsTemporary() && n > 0 {
		if _, err := updateRow(ctx, db, id, []string{"archived_at"}, []any{nowISO()}); err != nil {
			return err
		}
	} else {
		if removesFolder(ws, n) {
			return errDefer
		}
		ok, err := deleteRow(ctx, db, id)
		if err != nil {
			return err
		}
		if !ok {
			httpx.Error(w, r, 404, "Workspace not found")
			return nil
		}
	}
	httpx.NoContent(w)
	s.effect("workspace_deleted", obj("id", id))
	return nil
}

// removesFolder: databaseService.deleteWorkspace rm -rf's a temporary
// workspace's folder when no thread uses it. Go leaves that to Node.
func removesFolder(ws *workspace, threads int64) bool {
	if !ws.IsTemporary() || ws.Path() == "" || threads != 0 {
		return false
	}
	_, err := os.Stat(ws.Path())
	return err == nil
}

// deleteRow is databaseService.deleteWorkspace's transaction: threads are
// detached, then the row goes. Node's connection runs with foreign_keys on
// (preview_servers rows cascade), so this one does too.
func deleteRow(ctx context.Context, db *sql.DB, id string) (bool, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return false, err
	}
	defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`) //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET workspace_id = NULL WHERE workspace_id = ?`, id); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET artifact_workspace_id = NULL WHERE artifact_workspace_id = ?`, id); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, tx.Commit()
}

// ---- pinned references --------------------------------------------------

func (s *Service) getPins(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	own := []any{}
	if raw := ws.PinnedRefs(); raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			if arr, ok := v.([]any); ok {
				for _, p := range arr {
					if o, ok := jsonx.AsObject(p); ok {
						if _, ok := o.Val("uri").(string); ok {
							own = append(own, p)
						}
					}
				}
			}
		}
	}
	eff, err := effectivePins(r.Context(), db, ws.ID())
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, obj("own", own, "effective", eff))
	return nil
}

// effectivePins is databaseService.getWorkspacePinnedReferences.
func effectivePins(ctx context.Context, db querier, id string) ([]any, error) {
	var chain []*workspace
	hops := 0
	for id != "" {
		hops++
		if hops > 5 {
			break
		}
		ws, err := byID(ctx, db, id)
		if err != nil {
			return nil, err
		}
		if ws == nil {
			break
		}
		chain = append(chain, ws)
		id = ws.ParentID()
	}
	out := []any{}
	seen := map[string]bool{}
	for i := len(chain) - 1; i >= 0; i-- {
		raw := chain[i].PinnedRefs()
		if raw == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		arr, ok := v.([]any)
		if !ok {
			continue
		}
		for _, p := range arr {
			o, ok := jsonx.AsObject(p)
			if !ok {
				continue
			}
			uri, _ := o.Val("uri").(string)
			if uri == "" || seen[uri] {
				continue
			}
			seen[uri] = true
			label, _ := o.Val("label").(string)
			if label == "" {
				label = uri
			}
			out = append(out, obj("uri", uri, "label", label))
		}
	}
	return out, nil
}

func (s *Service) putPins(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	arr, ok := b.Val("pins").([]any)
	if !ok {
		httpx.Error(w, r, 400, "pins must be an array of {uri,label}")
		return nil
	}
	if len(arr) > 32 {
		httpx.Error(w, r, 400, "too many pins (max 32)")
		return nil
	}
	pins := []any{}
	seen := map[string]bool{}
	for _, p := range arr {
		uri, label := "", ""
		if o, ok := jsonx.AsObject(p); ok {
			if u, ok := o.Val("uri").(string); ok {
				uri = jsonx.TrimJS(u)
			}
			if l, ok := o.Val("label").(string); ok {
				label = jsonx.TrimJS(l)
			}
		}
		canon, _, ok := refs.ParseURI(uri)
		if !ok {
			shown := uri
			if shown == "" {
				shown = "(empty)"
			}
			httpx.Error(w, r, 400, "invalid reference uri: "+shown)
			return nil
		}
		if seen[canon] {
			continue
		}
		seen[canon] = true
		if label == "" {
			label = canon
		}
		pins = append(pins, obj("uri", canon, "label", label))
	}
	ctx := r.Context()
	updated, err := updateRow(ctx, db, ws.ID(), []string{"pinned_references"}, []any{jsonx.MarshalString(pins)})
	if err != nil {
		return err
	}
	if updated == nil {
		httpx.Error(w, r, 404, "Workspace not found")
		return nil
	}
	// Like every other workspace-row write, so other windows drop stale pins.
	s.effect("workspace_updated", updated.obj)
	eff, err := effectivePins(ctx, db, ws.ID())
	if err != nil {
		return err
	}
	httpx.JSON(w, r, 200, obj("own", pins, "effective", eff))
	return nil
}

// ---- small JS helpers ---------------------------------------------------

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// sliceUTF16 is String.prototype.slice(0, n); ok=false when the cut splits
// a surrogate pair (JS would keep half of it).
func sliceUTF16(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// jsParseInt is parseInt(s, 10) for a string; NaN as ok=false.
func jsParseInt(s string) (float64, bool) {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, false
	}
	if neg {
		f = -f
	}
	return f, true
}

// jsNum formats a parseInt result as a template literal does.
func jsNum(f float64, ok bool) string {
	if !ok {
		return "NaN"
	}
	return jsonx.FormatNumber(f)
}
