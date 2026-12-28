package workspaces

// The git, worktree, rebase/conflict and worktree-cleanup handlers of
// electron/server.ts. Validation order, status codes and messages follow
// Node; the git work itself is in git.go.

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// gitWorkspace loads :id (404 when missing) and the git runner for it. It
// defers for a remote workspace (Node runs git over ssh) and for a path that
// is not a folder Go can vouch for. A folder that is not there (a deleted
// project or worktree the app still polls) gets a runner whose every command
// fails as Node's spawn does, with ENOENT (G377; kill switch
// ALMA_NODE_GIT_GONE_DIR=1).
func (s *Service) gitWorkspace(w http.ResponseWriter, r *http.Request, db *sql.DB) (*workspace, *git, error) {
	ws, err := s.localWorkspace(w, r, db)
	if err != nil || ws == nil {
		return nil, nil, err
	}
	if ws.Path() == "" {
		return nil, nil, httpx.DeferBecause("workspace has no path") // G422
	}
	st, err := os.Stat(ws.Path())
	if err != nil && errors.Is(err, fs.ErrNotExist) && filepath.IsAbs(ws.Path()) && os.Getenv("ALMA_NODE_GIT_GONE_DIR") != "1" {
		g := &git{cwd: ws.Path(), gone: true}
		return ws, g, inRepo(w, r, ws, g)
	}
	if err != nil || !st.IsDir() {
		return nil, nil, httpx.DeferBecause(errNotDirWhy)
	}
	g := &git{cwd: ws.Path(), prefs: storedPrefs(r.Context(), db)}
	return ws, g, inRepo(w, r, ws, g)
}

// gitReadWorkspace is gitWorkspace for the routes that only run git (status,
// diff, log, branches, remotes; since G386 also stage, unstage, discard,
// commit, branch changes, push, pull, fetch and stash; since G388 rebase):
// on a remote workspace they run it on the host over ssh, as Node's
// buildRemoteGitArgs does (G378; kill switch ALMA_NODE_REMOTE_GIT=1).
// Creating a worktree stays Node's there (G391 moved listing and removing
// them; adopting one answers Node's 400 since G392).
func (s *Service) gitReadWorkspace(w http.ResponseWriter, r *http.Request, db *sql.DB) (*workspace, *git, error) {
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return nil, nil, err
	}
	if ws.RemoteHostID() == "" {
		return s.gitWorkspace(w, r, db)
	}
	if ws.Path() == "" || s.RemoteGit == nil || os.Getenv("ALMA_NODE_REMOTE_GIT") == "1" {
		return nil, nil, httpx.DeferBecause("remote workspace git")
	}
	spawn, err := s.RemoteGit(ws.RemoteHostID(), ws.Path())
	if err != nil {
		return nil, nil, httpx.DeferBecause("remote workspace host")
	}
	g := &git{cwd: ws.Path(), ssh: spawn, prefs: storedPrefs(r.Context(), db)}
	if s.RemoteCall != nil {
		g.rfs = &remoteFS{ctx: r.Context(), host: ws.RemoteHostID(), call: s.RemoteCall}
	}
	return ws, g, inRepo(w, r, ws, g)
}

// gitFilesWorkspace is gitReadWorkspace for the routes that also read or
// write the workspace's files (rebase state, conflicts): a remote one needs
// its host daemon too (G388).
func (s *Service) gitFilesWorkspace(w http.ResponseWriter, r *http.Request, db *sql.DB) (*workspace, *git, error) {
	ws, g, err := s.gitReadWorkspace(w, r, db)
	if err == nil && g != nil && g.ssh != nil && (g.rfs == nil || !strings.HasPrefix(g.cwd, "/") || os.Getenv("ALMA_NODE_REMOTE_FILES") == "1") {
		return nil, nil, httpx.DeferBecause("remote workspace file")
	}
	return ws, g, err
}

// fail answers a failed operation with 500 and prefix+message; a git that
// could not be started is left to Node.
func fail(w http.ResponseWriter, r *http.Request, prefix string, err error) error {
	if errors.Is(err, errSpawn) {
		return httpx.DeferBecause("git could not be started") // G422
	}
	httpx.Error(w, r, 500, prefix+err.Error())
	return nil
}

// errArg refuses a value git would read as an option: "--upload-pack=…" as
// a fetch/pull remote or "--receive-pack=…" as a push remote runs an
// arbitrary command.
func errArg(v string) error { return &gitError{"Invalid git argument: " + withoutCredentials(v)} }

func optionLike(vs ...string) error {
	for _, v := range vs {
		if strings.HasPrefix(v, "-") {
			return errArg(v)
		}
	}
	return nil
}

// optStr is a destructured body field used as `if (x) args.push(x)`: "" when
// falsy; ok=false for a truthy non-string (left to Node).
func optStr(b *jsonx.Object, k string) (string, bool) {
	v := b.Val(k)
	if !jsonx.Truthy(v) {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// flag is `{ k = def }` read for truthiness.
func flag(b *jsonx.Object, k string, def bool) bool {
	if !b.Has(k) {
		return def
	}
	return jsonx.Truthy(b.Val(k))
}

// reqBody is req.body for a route that destructures it; a missing body makes
// Node throw (500 with V8's TypeError text), which is left to it.
func reqBody(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) { return body(r, raw, over) }

// ---- status, init -----------------------------------------------------------

func (s *Service) gitStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	if qtrue(q, "fetch") {
		g.run("fetch", "--all") //nolint:errcheck // Node ignores fetch failures
	}
	st, err := g.status()
	if err != nil {
		return fail(w, r, "Failed to get git status: ", err)
	}
	httpx.JSON(w, r, 200, st)
	return nil
}

func (s *Service) gitIsRepo(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	ok, err := g.isRepo()
	if err != nil {
		return fail(w, r, "Failed to check git repo: ", err)
	}
	httpx.JSON(w, r, 200, obj("isGitRepo", ok))
	return nil
}

func (s *Service) gitInit(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitFilesWorkspace(w, r, db) // G390: a remote one too
	if err != nil || g == nil {
		return err
	}
	if err := g.initRepo(); err != nil {
		return fail(w, r, "Failed to initialize git repo: ", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

// ---- index ------------------------------------------------------------------

func gitStage(g *git, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := g.run(append([]string{"add", "--"}, paths...)...)
	return err
}

func hasHead(g *git) (bool, error) {
	_, ok, err := g.head()
	return ok, err
}

func gitUnstage(g *git, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	head, err := hasHead(g)
	if err != nil {
		return err
	}
	if head {
		_, err = g.run(append([]string{"reset", "HEAD", "--"}, paths...)...)
	} else {
		_, err = g.run(append([]string{"rm", "--cached", "--"}, paths...)...)
	}
	return err
}

func gitUnstageAll(g *git) error {
	head, err := hasHead(g)
	if err != nil {
		return err
	}
	if head {
		_, err = g.run("reset", "HEAD")
	} else {
		_, err = g.run("rm", "--cached", "-r", ".")
	}
	return err
}

func gitDiscard(g *git, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := g.run(append([]string{"checkout", "--"}, paths...)...)
	return err
}

func (s *Service) gitPaths(prefix string, fn func(*git, []string) error) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		db := s.db("remote_hosts")
		if db == nil {
			return errDefer
		}
		b, ok := reqBody(r, raw, over)
		if !ok {
			return errDefer
		}
		arr, isArr := b.Val("paths").([]any)
		if !isArr {
			httpx.Error(w, r, 400, "paths array is required")
			return nil
		}
		paths := make([]string, len(arr))
		for i, v := range arr {
			p, ok := v.(string)
			if !ok {
				return errDefer
			}
			paths[i] = p
		}
		_, g, err := s.gitReadWorkspace(w, r, db)
		if err != nil || g == nil {
			return err
		}
		if err := fn(g, paths); err != nil {
			return fail(w, r, prefix, err)
		}
		httpx.JSON(w, r, 200, obj("success", true))
		return nil
	}
}

func (s *Service) gitSimple(prefix string, fn func(*git) error) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		db := s.db("remote_hosts")
		if db == nil {
			return errDefer
		}
		_, g, err := s.gitReadWorkspace(w, r, db)
		if err != nil || g == nil {
			return err
		}
		if err := fn(g); err != nil {
			return fail(w, r, prefix, err)
		}
		httpx.JSON(w, r, 200, obj("success", true))
		return nil
	}
}

// ---- diff, log ----------------------------------------------------------------

func (s *Service) gitDiff(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	file, _, rep := qone(q, "path")
	if rep {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	d, err := g.diff(file, qtrue(q, "staged"))
	if err != nil {
		return fail(w, r, "Failed to get git diff: ", err)
	}
	httpx.JSON(w, r, 200, obj("diff", d))
	return nil
}

func (s *Service) gitDiffStats(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	st, err := g.diffStats()
	if err != nil {
		return fail(w, r, "Failed to get git diff stats: ", err)
	}
	httpx.JSON(w, r, 200, st)
	return nil
}

func (s *Service) gitCommit(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	msg, isStr := b.Val("message").(string)
	if !isStr || msg == "" {
		httpx.Error(w, r, 400, "Commit message is required")
		return nil
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	// Older clients only request a commit and cannot report a push failure.
	push := b.Val("usePushAfterCommitSetting") == true && g.settings().PushAfterCommit
	var ref string
	var refErr error
	var deadline time.Time
	if push {
		deadline = time.Now().Add(commitPushTimeout)
		ref, refErr = g.currentBranchRef()
	}
	if _, err := g.run("commit", "-m", msg); err != nil {
		return fail(w, r, "", err)
	}
	// Do not defer to Node after the commit: that would run it again.
	log, err := g.log("1", "0", ref)
	if err != nil || len(log) == 0 {
		httpx.Error(w, r, 500, "The commit was saved locally, but Git could not read it back.")
		return nil
	}
	commit := log[0].(*jsonx.Object)
	if push {
		g.deadline = deadline
		g.pushCommit(commit, ref, refErr)
	}
	httpx.JSON(w, r, 200, commit)
	return nil
}

func (s *Service) gitLog(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	limit, has, rep := qone(q, "limit")
	if rep {
		return errDefer
	}
	if !has {
		limit = "50"
	}
	skip, has, rep := qone(q, "skip")
	if rep {
		return errDefer
	}
	if !has {
		skip = "0"
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	commits, err := g.log(jsNum(jsParseInt(limit)), jsNum(jsParseInt(skip)))
	if err != nil {
		return fail(w, r, "Failed to get git log: ", err)
	}
	httpx.JSON(w, r, 200, obj("commits", commits))
	return nil
}

func (s *Service) gitCommitDetail(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	hash := router.Param(r, "hash")
	if strings.HasPrefix(hash, "-") {
		// NODE-BUG (security): the hash reaches `git log` as an argument.
		httpx.Error(w, r, 500, "Failed to get commit detail: Invalid commit hash")
		return nil
	}
	d, err := g.commitDetail(hash)
	if err != nil {
		return fail(w, r, "Failed to get commit detail: ", err)
	}
	httpx.JSON(w, r, 200, d)
	return nil
}

// ---- branches, remotes ----------------------------------------------------------

func (s *Service) gitBranches(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	bs, err := g.branches()
	if err != nil {
		return fail(w, r, "Failed to get git branches: ", err)
	}
	httpx.JSON(w, r, 200, obj("branches", bs))
	return nil
}

// branchOp is checkout/create-branch/delete-branch: a required string field
// (400 'Branch name is required'), then one git command.
func (s *Service) branchOp(field string, args func(b *jsonx.Object, name string) []string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		db := s.db("remote_hosts")
		if db == nil {
			return errDefer
		}
		b, ok := reqBody(r, raw, over)
		if !ok {
			return errDefer
		}
		name, isStr := b.Val(field).(string)
		if !isStr || name == "" {
			httpx.Error(w, r, 400, "Branch name is required")
			return nil
		}
		_, g, err := s.gitReadWorkspace(w, r, db)
		if err != nil || g == nil {
			return err
		}
		if err := optionLike(name); err != nil {
			return fail(w, r, "", err)
		}
		if _, err := g.run(args(b, name)...); err != nil {
			return fail(w, r, "", err)
		}
		httpx.JSON(w, r, 200, obj("success", true))
		return nil
	}
}

func (s *Service) gitCheckout(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.branchOp("branch", func(_ *jsonx.Object, n string) []string { return []string{"checkout", n} })(w, r, raw, over)
}

func (s *Service) gitCreateBranch(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.branchOp("name", func(b *jsonx.Object, n string) []string {
		if flag(b, "checkout", true) {
			return []string{"checkout", "-b", n}
		}
		return []string{"branch", n}
	})(w, r, raw, over)
}

func (s *Service) gitDeleteBranch(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.branchOp("name", func(b *jsonx.Object, n string) []string {
		if flag(b, "force", false) {
			return []string{"branch", "-D", n}
		}
		return []string{"branch", "-d", n}
	})(w, r, raw, over)
}

func (s *Service) gitRemotes(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	rs, err := g.remotes()
	if err != nil {
		return fail(w, r, "Failed to get git remotes: ", err)
	}
	httpx.JSON(w, r, 200, obj("remotes", rs))
	return nil
}

// ---- push, pull, fetch ------------------------------------------------------------

// remoteOp parses the optional remote and branch for push, pull and fetch.
func (s *Service) remoteOp(w http.ResponseWriter, r *http.Request, raw []byte, over bool, build func(g *git, b *jsonx.Object, remote, branch string) ([]string, error), withBranch bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	remote, ok1 := optStr(b, "remote")
	branch, ok2 := "", true
	if withBranch {
		branch, ok2 = optStr(b, "branch")
	}
	if !ok1 || !ok2 {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	if err := optionLike(remote, branch); err != nil {
		return fail(w, r, "", err)
	}
	args, err := build(g, b, remote, branch)
	if err != nil {
		return fail(w, r, "", err)
	}
	if _, err := g.run(args...); err != nil {
		if args[0] == "push" && strings.Contains(err.Error(), "://") {
			err = &gitError{withoutCredentials(err.Error())}
		}
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

func appendIf(args []string, vs ...string) []string {
	for _, v := range vs {
		if v != "" {
			args = append(args, v)
		}
	}
	return args
}

func (s *Service) gitPush(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.remoteOp(w, r, raw, over, func(g *git, b *jsonx.Object, remote, branch string) ([]string, error) {
		if strings.HasPrefix(branch, "+") {
			return nil, &gitError{"Force push is not supported."}
		}
		setUpstream := flag(b, "setUpstream", false)
		if remote == "" && branch == "" && (g.settings().PushAfterCommit || g.remoteOr("") != "") {
			ref, err := g.currentBranchRef()
			if err != nil {
				return nil, err
			}
			args, err := g.pushArgs(ref, setUpstream)
			if err != nil || args != nil {
				return args, err
			}
		}
		args := []string{"push"}
		if setUpstream {
			args = append(args, "-u")
		}
		return appendIf(args, remote, branch), nil
	}, true)
}

func (s *Service) gitPull(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.remoteOp(w, r, raw, over, func(_ *git, _ *jsonx.Object, remote, branch string) ([]string, error) {
		return appendIf([]string{"pull"}, remote, branch), nil
	}, true)
}

func (s *Service) gitFetch(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return s.remoteOp(w, r, raw, over, func(_ *git, b *jsonx.Object, remote, _ string) ([]string, error) {
		args := []string{"fetch"}
		if flag(b, "prune", false) {
			args = append(args, "--prune")
		}
		if remote != "" {
			return append(args, remote), nil
		}
		return append(args, "--all"), nil
	}, false)
}

// ---- stash ----------------------------------------------------------------------------

func (s *Service) gitStashes(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	list, err := g.stashes()
	if err != nil {
		return fail(w, r, "Failed to get stashes: ", err)
	}
	httpx.JSON(w, r, 200, obj("stashes", list))
	return nil
}

func (s *Service) gitStashPush(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	msg, ok := optStr(b, "message")
	if !ok {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	args := []string{"stash", "push"}
	if msg != "" {
		args = append(args, "-m", msg)
	}
	if _, err := g.run(args...); err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

func (s *Service) gitStashIndex(op, _ string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		db := s.db("remote_hosts")
		if db == nil {
			return errDefer
		}
		b, ok := reqBody(r, raw, over)
		if !ok {
			return errDefer
		}
		_, g, err := s.gitReadWorkspace(w, r, db)
		if err != nil || g == nil {
			return err
		}
		args := []string{"stash", op}
		if b.Has("index") {
			// `stash@{${index}}`: String() of whatever JSON value came in.
			args = append(args, "stash@{"+jsonx.ToString(b.Val("index"))+"}")
		}
		if _, err := g.run(args...); err != nil {
			return fail(w, r, "", err)
		}
		httpx.JSON(w, r, 200, obj("success", true))
		return nil
	}
}

// ---- worktrees ----------------------------------------------------------------------

func (s *Service) worktrees(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return httpx.DeferBecause("no database")
	}
	_, g, err := s.gitReadWorkspace(w, r, db) // G391: a remote one too
	if httpx.DeferWhy(err) == errNotDirWhy && s.absWorkspacePath(r, db) {
		// G422: getWorktrees catches the spawn error of a cwd that is no
		// directory (a file, one it may not enter) and answers none.
		httpx.JSON(w, r, 200, obj("worktrees", []any{}))
		return nil
	}
	if err != nil || g == nil {
		return err
	}
	list, err := g.worktrees()
	if err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("worktrees", list))
	return nil
}

// errNotDirWhy (G422): a local workspace path git cannot run in.
const errNotDirWhy = "workspace path not a directory"

// absWorkspacePath is a local workspace with an absolute path: Node spawns
// git with that cwd, whatever its own working directory is.
func (s *Service) absWorkspacePath(r *http.Request, db *sql.DB) bool {
	ws, err := byID(r.Context(), db, router.Param(r, "id"))
	return err == nil && ws != nil && ws.RemoteHostID() == "" && filepath.IsAbs(ws.Path())
}

// nodeDirname is path.dirname for a workspace path: trailing separators do
// not count, and the parent is not otherwise normalized (path.join does that
// next).
func nodeDirname(p string) string {
	trimmed := strings.TrimRight(p, string(filepath.Separator)+"/")
	if trimmed == "" || trimmed == filepath.VolumeName(p) {
		return p
	}
	return filepath.Dir(trimmed)
}

func (s *Service) createWorktree(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	if b.Has("existingPath") {
		return s.adoptWorktree(w, r, db, b)
	}
	if !jsonx.Truthy(b.Val("branch")) {
		httpx.Error(w, r, 400, "Branch name is required")
		return nil
	}
	branch, isStr := b.Val("branch").(string)
	target, ok := optStr(b, "path")
	if !isStr || !ok {
		return errDefer
	}
	// worktrunk and the dependency setup (on unless runSetup is falsy) are
	// Node's.
	if flag(b, "useWorktrunk", false) || flag(b, "runSetup", true) {
		return errDefer
	}
	createBranch := flag(b, "createBranch", true)
	ws, g, err := s.gitWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	final := target
	if final == "" {
		final = filepath.Join(nodeDirname(ws.Path()), strings.ReplaceAll(branch, "/", "-"))
	}
	if err := optionLike(branch, final); err != nil {
		return fail(w, r, "", err)
	}
	args := []string{"worktree", "add"}
	if createBranch {
		args = append(args, "-b", branch, final)
	} else {
		args = append(args, final, branch)
	}
	if _, err := g.run(args...); err != nil {
		return fail(w, r, "", err)
	}
	now := nowISO()
	nw, err := insertWorkspace(r.Context(), db, newWorkspace{
		path: final, name: ws.Name() + " (" + branch + ")", isTemporary: false, showInList: true,
		isWorktree: true, parentID: ws.ID(), worktreeBranch: branch, createdAt: now, updatedAt: now,
	})
	if err != nil {
		return err
	}
	// Other windows learn about it the same way as POST /api/workspaces.
	s.effect("workspace_created", nw.obj)
	httpx.JSON(w, r, 200, obj("workspace", nw.obj, "worktreePath", final, "branch", branch, "setupResult", nil))
	return nil
}

// adoptWorktree is createGitWorktree with existingPath: a worktree the
// project already has (`git worktree add` outside Alma) becomes the
// workspace a chat works in, or the one it already is.
func (s *Service) adoptWorktree(w http.ResponseWriter, r *http.Request, db *sql.DB, b *jsonx.Object) error {
	p, _ := b.Val("existingPath").(string)
	if p == "" {
		httpx.Error(w, r, 400, "Worktree path is required")
		return nil
	}
	// Node answers a remote workspace before running git (G392).
	if rws, err := s.lookup(w, r, db); err != nil || rws == nil {
		return err
	} else if rws.RemoteHostID() != "" {
		httpx.Error(w, r, 400, "Not available for a remote project")
		return nil
	}
	ws, g, err := s.gitWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	list, err := g.worktrees()
	if err != nil {
		return fail(w, r, "", err)
	}
	var branch any
	found := ""
	for _, it := range list {
		o, _ := it.(*jsonx.Object)
		if o == nil {
			continue
		}
		if m, _ := o.Val("isMain").(bool); m {
			continue
		}
		if wp, _ := o.Val("path").(string); wp != "" && filepath.Clean(wp) == filepath.Clean(p) {
			found, branch = wp, o.Val("branch")
			break
		}
	}
	if found == "" {
		httpx.Error(w, r, 400, "Not a worktree of this project")
		return nil
	}
	ctx := r.Context()
	known, err := queryOne(ctx, db, `"remote_host_id" IS NULL AND ("path" = ? OR "path" = ?) ORDER BY "created_at" DESC`, found, filepath.Clean(found))
	if err != nil {
		return err
	}
	if known != nil {
		if jsonx.Truthy(known.ArchivedAt()) {
			restored, err := updateRow(ctx, db, known.ID(), []string{"archived_at", "show_in_list"}, []any{nil, 1})
			if err != nil {
				return err
			}
			if restored != nil {
				known = restored
			}
			s.effect("workspace_created", known.obj)
		}
		httpx.JSON(w, r, 200, obj("workspace", known.obj, "worktreePath", found, "branch", branch, "setupResult", nil))
		return nil
	}
	label, _ := branch.(string)
	if label == "" {
		label = filepath.Base(found)
	}
	now := nowISO()
	nw, err := insertWorkspace(ctx, db, newWorkspace{
		path: found, name: ws.Name() + " (" + label + ")", isTemporary: false, showInList: true,
		isWorktree: true, parentID: ws.ID(), worktreeBranch: branch, createdAt: now, updatedAt: now,
	})
	if err != nil {
		return err
	}
	s.effect("workspace_created", nw.obj)
	httpx.JSON(w, r, 200, obj("workspace", nw.obj, "worktreePath", found, "branch", branch, "setupResult", nil))
	return nil
}

func (s *Service) deleteWorktree(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts", "chat_threads")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	if !jsonx.Truthy(b.Val("worktreePath")) {
		httpx.Error(w, r, 400, "Worktree path is required")
		return nil
	}
	wtPath, isStr := b.Val("worktreePath").(string)
	if !isStr {
		return errDefer
	}
	ws, g, err := s.gitReadWorkspace(w, r, db) // G391: a remote one too
	if err != nil || g == nil {
		return err
	}
	ctx := r.Context()
	// The entry Node removes: the newest row of getAllWorkspaces({
	// includeHiddenTemporary, includeWorktrees, includeArchived }) — every
	// row — with this path and parent.
	var entry *workspace
	if flag(b, "deleteWorkspace", true) {
		entry, err = queryOne(ctx, db, `"path" = ? AND "parent_workspace_id" = ? ORDER BY "created_at" DESC`, wtPath, ws.ID())
		if err != nil {
			return err
		}
		if entry != nil {
			n, err := threadCount(ctx, db, entry.ID())
			if err != nil {
				return err
			}
			if removesFolder(entry, n) {
				return errDefer
			}
		}
	}
	if err := optionLike(wtPath); err != nil {
		return fail(w, r, "", err)
	}
	if err := g.deleteWorktree(wtPath, flag(b, "force", false)); err != nil {
		return fail(w, r, "", err)
	}
	if entry != nil {
		deleted, err := deleteRow(ctx, db, entry.ID())
		if err != nil {
			return err
		}
		if deleted {
			s.effect("workspace_deleted", obj("id", entry.ID()))
		}
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

// ---- rebase, conflicts ------------------------------------------------------------------

func (s *Service) rebaseStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitFilesWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	in := g.rebaseInProgress()
	var progress any
	if in {
		progress = g.rebaseProgress()
	}
	httpx.JSON(w, r, 200, obj("inProgress", in, "progress", progress))
	return nil
}

func (s *Service) rebaseStart(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	onto, ok := optStr(b, "onto")
	if !ok {
		return errDefer
	}
	ws, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	if onto == "" {
		remote, err := g.defaultRemote()
		if err != nil {
			return fail(w, r, "", err)
		}
		def := ""
		if remote != "" {
			if def, err = g.remoteDefaultBranch(remote); err != nil {
				return fail(w, r, "", err)
			}
		}
		onto = "origin/main"
		if remote != "" && def != "" {
			onto = remote + "/" + def
		}
		if remote != "" {
			if _, err := g.run("fetch", remote); err != nil {
				return fail(w, r, "", err)
			}
		}
		if ref := g.rebaseBase(r.Context(), db, ws, remote); ref != "" {
			onto = ref
		}
	} else if err := optionLike(onto); err != nil {
		return fail(w, r, "", err)
	}
	res, err := g.rebaseResult("hasConflicts", "rebase", onto)
	if err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, res)
	return nil
}

func (s *Service) rebaseContinue(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	res, err := g.rebaseResult("hasMoreConflicts", "rebase", "--continue")
	if err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, res)
	return nil
}

func (s *Service) rebaseAbort(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	if _, err := g.run("rebase", "--abort"); err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

func (s *Service) conflicts(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	_, g, err := s.gitFilesWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	list, err := g.conflicts()
	if err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("conflicts", list))
	return nil
}

func (s *Service) resolveConflict(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, g, err := s.gitFilesWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	filePath, ok1 := b.Val("filePath").(string)
	content, ok2 := b.Val("content").(string)
	if filePath == "" || !ok1 || !ok2 {
		httpx.Error(w, r, 400, "filePath and content are required")
		return nil
	}
	if g.rfs != nil {
		return s.remoteResolveConflict(w, r, ws, g, filePath, content)
	}
	// The path comes from the client and the tree from a git checkout
	// (which can carry symlinks): it must land inside the repository.
	full, inside, unsure := containedPath(g.cwd, filePath, false, followAll)
	if unsure {
		return errDefer
	}
	if !inside || isRoot(g.cwd, full) {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
		httpx.Error(w, r, 500, nodeErr(err, "open", full))
		return nil
	}
	if _, err := g.run("add", "--", filePath); err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

// remoteResolveConflict is resolveConflict on a remote workspace (G388):
// the resolved text is written through the host daemon, then staged over
// ssh. Node writes it with the local fs there (NODE-BUG).
func (s *Service) remoteResolveConflict(w http.ResponseWriter, r *http.Request, ws *workspace, g *git, filePath, content string) error {
	full, ok := remoteEntry(ws.Path(), filePath, false)
	if !ok {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if err := g.rfs.writeFile(full, []byte(content)); err != nil {
		return remoteFail(w, r, err, "", nil)
	}
	if _, err := g.run("add", "--", filePath); err != nil {
		return fail(w, r, "", err)
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

// ---- worktree cleanup -----------------------------------------------------------------------

func (s *Service) cleanup(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts", "chat_threads")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if !ws.IsWorktree() || ws.ParentID() == "" {
		httpx.Error(w, r, 400, "Workspace is not a worktree")
		return nil
	}
	ctx := r.Context()
	id := ws.ID()
	switch b.Val("action") {
	case "keep":
		if _, err := updateRow(ctx, db, id, []string{"pr_number", "pr_url", "pr_state", "pr_base_branch"}, []any{nil, nil, nil, nil}); err != nil {
			return err
		}
		httpx.JSON(w, r, 200, obj("success", true, "action", "keep"))
		return nil
	case "delete":
	case "archive":
		// Deletes the worktree's threads and their ACP sessions: Node's.
		return errDefer
	default:
		httpx.Error(w, r, 400, "Invalid action. Must be keep, delete, or archive")
		return nil
	}
	parent, err := byID(ctx, db, ws.ParentID())
	if err != nil {
		return err
	}
	n, err := threadCount(ctx, db, id)
	if err != nil {
		return err
	}
	if removesFolder(ws, n) {
		return errDefer
	}
	if parent != nil {
		ok, err := local(ctx, db, parent)
		if err != nil {
			return err
		}
		if !ok {
			return errDefer
		}
		// Failures (including a parent folder that is gone) are ignored, as
		// in Node.
		g := &git{cwd: parent.Path()}
		if optionLike(ws.Path()) == nil {
			g.deleteWorktree(ws.Path(), true) //nolint:errcheck
		}
	}
	deleted, err := deleteRow(ctx, db, id)
	if err != nil {
		return err
	}
	if deleted {
		s.effect("workspace_deleted", obj("id", id))
	}
	httpx.JSON(w, r, 200, obj("success", true, "action", "delete"))
	return nil
}
