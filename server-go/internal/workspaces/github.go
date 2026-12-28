package workspaces

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/ghstatus"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// B33: the workspace PR routes (getWorkspacePR, createWorkspacePR,
// mergeWorkspacePR, closeWorkspacePR, refreshWorkspacePRStatus and
// getCILogs in electron/server.ts, over electron/githubService.ts). They
// spawn gh and git with the same arguments and environment as Node.
//
// Go defers whatever it cannot answer the way Node would, as long as no
// side effect has happened yet: remote workspaces, a workspace folder that is missing or relative, a gh
// lookup ghstatus would not reproduce, a spawn that fails to start, a body
// express or the spawn would read differently, and gh output that is not
// valid UTF-8, holds a \uD8xx–\uDFxx escape, or is JSON whose parse error
// or TypeError message only V8 can word. Once `git push` or `gh pr create`
// has run, Go cannot hand over: a failure Node would describe with such a
// message answers 500 with the route's own fallback ("Failed to create PR")
// instead (a documented deviation; real gh never prints such output).
//
// G309: on Windows gh and git are found as libuv finds them
// (ghstatus.LookWinIn: the workspace folder, then PATH, .com before
// .exe), and their consoles stay hidden where Node's would flash up.
// ALMA_NODE_WIN_GH=1 leaves the routes to Node there.

// prFields is the --json field list githubService asks gh for.
const prFields = "number,url,title,body,state,isDraft,mergeable,headRefName,baseRefName,additions,deletions,changedFiles,reviewDecision,statusCheckRollup"

// ghMaxOut is GH_MAX_OUTPUT_BYTES; ghMaxErr keeps stderr within the 256
// chunks runGh collects (a pipe chunk is at most 64 KiB).
const (
	ghMaxOut = 8 * 1024 * 1024
	ghMaxErr = 64 * 1024
)

var prURLNumber = lazyre.New(`/pull/([0-9]+)$`)

// proc is one finished child process.
type proc struct {
	code     int  // exit code; -1 when killed by a signal (Node's null)
	overflow bool // stdout passed ghMaxOut and the child was killed
	stdout   []byte
	stderr   []byte
}

func (p proc) codeStr() string {
	if p.code < 0 {
		return "null"
	}
	return strconv.Itoa(p.code)
}

// capWriter keeps stdout up to max bytes and kills the child past it, as
// runGh's data handler does.
type capWriter struct {
	buf  bytes.Buffer
	max  int
	over bool
	kill func()
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.over {
		return len(p), nil
	}
	if c.max > 0 && c.buf.Len()+len(p) > c.max {
		c.over = true
		c.kill()
		return len(p), nil
	}
	return c.buf.Write(p)
}

// spawnIn runs name in dir and waits for it. err is a spawn that did not
// start (Node's 'error' event). The child is not tied to the request: Node
// lets gh and git finish when the client goes away.
func spawnIn(dir string, env []string, max int, name string, args ...string) (proc, error) {
	cmd := exec.CommandContext(context.Background(), name, args...)
	cmd.Dir = dir
	cmd.Env = env
	hideWindow(cmd)
	out := &capWriter{max: max}
	out.kill = func() { _ = cmd.Process.Kill() }
	var errb bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &errb
	err := cmd.Run()
	p := proc{overflow: out.over, stdout: out.buf.Bytes(), stderr: errb.Bytes()}
	if err == nil {
		return p, nil
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return p, err
	}
	p.code = ee.ExitCode() // -1 for a signal
	return p, nil
}

// gh is the gh executable for one request: found=false is Node's ENOENT
// (GH_NOT_INSTALLED).
type gh struct {
	path  string
	found bool
	dir   string
}

// overflowMsg is runGh's rejection once stdout passed the cap.
func (g *gh) overflowMsg(args []string) string {
	return "gh " + args[0] + " output exceeded 8MB — aborted to avoid OOM (cwd=" + g.dir + ")"
}

// runGh is githubService.runGh: stdout on exit 0, else the rejection's
// message. ok=false: Node's outcome is not one Go reproduces (a spawn that
// did not start; with exact, also stderr past what Node keeps or not UTF-8).
func (g *gh) runGh(exact bool, args ...string) (stdout string, errMsg string, ok bool) {
	if !g.found {
		return "", "GH_NOT_INSTALLED", true
	}
	p, err := spawnIn(g.dir, os.Environ(), ghMaxOut, g.path, args...)
	if err != nil {
		return "", "", false
	}
	if p.overflow {
		return "", g.overflowMsg(args), true
	}
	if p.code == 0 {
		return string(p.stdout), "", true
	}
	if exact && (len(p.stderr) > ghMaxErr || !utf8.Valid(p.stderr)) {
		return "", "", false
	}
	if len(p.stderr) > 0 {
		return "", decodeUTF8(p.stderr), true
	}
	return "", "gh command failed with code " + p.codeStr(), true
}

// runGhWithStderr is githubService.runGhWithStderr (read-only steps only).
func (g *gh) runGhWithStderr(args ...string) (stdout, stderr, errMsg string, ok bool) {
	if !g.found {
		return "", "", "", false // a raw ENOENT error: V8's message
	}
	p, err := spawnIn(g.dir, os.Environ(), ghMaxOut, g.path, args...)
	if err != nil {
		return "", "", "", false
	}
	if p.overflow {
		return "", "", g.overflowMsg(args), true
	}
	if len(p.stderr) > ghMaxErr || !utf8.Valid(p.stdout) || !utf8.Valid(p.stderr) {
		return "", "", "", false
	}
	if p.code == 0 || len(p.stdout) > 0 || len(p.stderr) > 0 {
		return string(p.stdout), string(p.stderr), "", true
	}
	return "", "", "gh command failed with code " + p.codeStr(), true
}

// prParse is how parsePRJson ends: ok, a throw (JSON.parse or a TypeError,
// whose message is V8's), or an input Go does not read the way V8 does.
type prParse int

const (
	prOK prParse = iota
	prThrow
	prDefer
)

func hasSurrogateEscape(s string) bool {
	s = strings.ToLower(s)
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// parseJSONOutput is JSON.parse of gh's stdout.
func parseJSONOutput(out string) (any, prParse) {
	if !utf8.ValidString(out) || hasSurrogateEscape(out) {
		return nil, prDefer
	}
	v, err := jsonx.Parse([]byte(out))
	if err != nil {
		return nil, prThrow
	}
	return v, prOK
}

// parsePRJSON is githubService.parsePRJson: the PRInfo object, its keys in
// Node's order, undefined fields left out.
func parsePRJSON(out string) (*jsonx.Object, prParse) {
	v, st := parseJSONOutput(out)
	if st != prOK {
		return nil, st
	}
	if v == nil {
		return nil, prThrow // null.statusCheckRollup
	}
	data, isObj := jsonx.AsObject(v)
	get := func(k string) (any, bool) {
		if !isObj {
			return nil, false // a primitive or an array has none of these
		}
		return data.Get(k)
	}
	var checks any // null
	if rollup, ok := get("statusCheckRollup"); ok && jsonx.Truthy(rollup) {
		switch x := rollup.(type) {
		case []any:
			if len(x) > 0 {
				all, failed := true, false
				for _, c := range x {
					if c == nil {
						return nil, prThrow // null.status
					}
					st := "PENDING"
					if co, ok := jsonx.AsObject(c); ok && co.Val("status") == "COMPLETED" {
						if co.Val("conclusion") == "SUCCESS" {
							st = "SUCCESS"
						} else {
							st = "FAILURE"
						}
					}
					all = all && st == "SUCCESS"
					failed = failed || st == "FAILURE"
				}
				switch {
				case all:
					checks = "SUCCESS"
				case failed:
					checks = "FAILURE"
				default:
					checks = "PENDING"
				}
			}
		case string:
			return nil, prThrow // "x".map is not a function
		case *jsonx.Object:
			if x.Has("length") {
				return nil, prDefer
			}
		}
		// a number or true: .length is undefined, no checks
	}
	o := jsonx.NewObject()
	copyKey := func(k string) {
		if v, ok := get(k); ok {
			o.Set(k, v)
		}
	}
	or := func(k string, def any) {
		v, _ := get(k)
		if jsonx.Truthy(v) {
			o.Set(k, v)
		} else {
			o.Set(k, def)
		}
	}
	copyKey("number")
	copyKey("url")
	copyKey("title")
	or("body", "")
	copyKey("state")
	copyKey("isDraft")
	or("mergeable", "UNKNOWN")
	copyKey("headRefName")
	copyKey("baseRefName")
	copyKey("additions")
	copyKey("deletions")
	copyKey("changedFiles")
	or("reviewDecision", nil)
	o.Set("checksStatus", checks)
	return o, prOK
}

// prColumns maps PRInfo onto updateWorkspace's prNumber, prUrl, prState
// and prBaseBranch; drizzle leaves an undefined value out. ok=false for a
// value better-sqlite3 would not bind as Go does (a boolean, an object).
func prColumns(info *jsonx.Object) (cols []string, vals []any, ok bool) {
	for _, m := range [][2]string{{"number", "pr_number"}, {"url", "pr_url"}, {"state", "pr_state"}, {"baseRefName", "pr_base_branch"}} {
		v, has := info.Get(m[0])
		if !has {
			continue
		}
		switch v.(type) {
		case nil, string, float64:
		default:
			return nil, nil, false
		}
		cols, vals = append(cols, m[1]), append(vals, v)
	}
	return cols, vals, true
}

// prNumber is the stored prNumber as `${prNumber}` and its truthiness;
// ok=false for a value drizzle would not have handed back as a number.
func prNumber(ws *workspace) (s string, truthy, ok bool) {
	switch x := ws.obj.Val("prNumber").(type) {
	case nil:
		return "", false, true
	case int64:
		return strconv.FormatInt(x, 10), x != 0, true
	case float64:
		if x != x || x == 0 {
			return "", false, true
		}
		return jsonx.ToString(x), true, true
	}
	return "", false, false
}

// ghWorkspace loads the :id workspace for a PR route. ws is nil after a
// 404; errDefer for what Node answers differently.
func (s *Service) ghWorkspace(w http.ResponseWriter, r *http.Request) (*sql.DB, *workspace, *gh, error) {
	db := s.db()
	if db == nil {
		return nil, nil, nil, errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return nil, nil, nil, err
	}
	g, err := ghFor(ws)
	if err != nil {
		return nil, nil, nil, err
	}
	return db, ws, g, nil
}

// ghFor is gh run in the workspace's folder; errDefer when the spawn would
// not start there as Node's does.
func ghFor(ws *workspace) (*gh, error) {
	p := ws.Path()
	if ws.RemoteHostID() != "" || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return nil, errDefer
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return nil, errDefer // spawn's cwd would fail: ENOENT
	}
	path, found, ok := ghstatus.LookGhIn(p)
	if !ok || (found && !filepath.IsAbs(path)) {
		return nil, errDefer
	}
	return &gh{path: path, found: found, dir: p}, nil
}

// gitIn is spawn('git') with cwd dir: libuv's search on Windows (G309).
// ok=false defers.
func gitIn(dir string) (string, bool) {
	if runtime.GOOS == "windows" {
		p, found, ok := ghstatus.LookWinIn("git", dir)
		return p, ok && found
	}
	p, err := exec.LookPath("git")
	return p, err == nil && filepath.IsAbs(p)
}

// PRByNumberEnabled is false under ALMA_NODE_WS_PR_NUMBER=1, which keeps
// GET /api/workspaces/:id/github/pr/:number in Node.
func PRByNumberEnabled() bool { return os.Getenv("ALMA_NODE_WS_PR_NUMBER") != "1" }

var allDigits = lazyre.New(`^[0-9]+$`)

// getPRByNumber is getWorkspacePRByNumber (the Check out pull request
// dialog): 404 {error:'Not found'} for an unknown workspace or a number that
// is not all digits, gh pr view's PRInfo, else 404 with runGh's message.
// gh pr view gets Number(number).toString(): "007" asks for 7.
func (s *Service) getPRByNumber(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	ws, err := byID(r.Context(), db, router.Param(r, "id"))
	if err != nil {
		return err
	}
	raw := router.Param(r, "number")
	if ws == nil || !allDigits.MatchString(raw) {
		httpx.Error(w, r, 404, "Not found")
		return nil
	}
	f, perr := strconv.ParseFloat(raw, 64)
	if perr != nil || math.IsInf(f, 0) {
		return errDefer // Number() gives Infinity
	}
	g, err := ghFor(ws)
	if err != nil {
		return err
	}
	info, msg, ok := g.prStatus(jsonx.FormatNumber(f))
	if !ok {
		return errDefer
	}
	if msg != "" {
		httpx.Error(w, r, 404, msg)
		return nil
	}
	httpx.JSON(w, r, 200, info)
	return nil
}

// prBody is req.body for createWorkspacePR and mergeWorkspacePR, which
// destructure it before the 404: no body (a TypeError) or one express
// reads otherwise defers.
func prBody(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if len(raw) == 0 && !over {
		return nil, false
	}
	if hasSurrogateEscape(string(raw)) || !utf8.Valid(raw) {
		return nil, false
	}
	return body(r, raw, over)
}

// argString is a body field that ends up in a spawn argument: "" for a
// falsy value, ok=false for a truthy non-string or a NUL (spawn throws).
func argString(b *jsonx.Object, k string) (string, bool) {
	v := b.Val(k)
	if !jsonx.Truthy(v) {
		return "", true
	}
	s, isStr := v.(string)
	return s, isStr && !strings.ContainsRune(s, 0)
}

func (s *Service) broadcastRow(ctx context.Context, db *sql.DB, id string) error {
	row, err := byID(ctx, db, id)
	if err != nil {
		return err
	}
	if row != nil {
		s.effect("workspace_updated", row.obj)
	}
	return nil
}

func (s *Service) getPR(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, ws, g, err := s.ghWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	ctx := r.Context()
	num, has, ok := prNumber(ws)
	if !ok {
		return errDefer
	}
	wb := ws.obj.Val("worktreeBranch")
	branch, _ := wb.(string)
	switch {
	case has:
		out, msg, ok := g.runGh(false, "pr", "view", num, "--json", prFields)
		if !ok {
			return errDefer
		}
		var info *jsonx.Object
		st := prThrow
		if msg == "" {
			if info, st = parsePRJSON(out); st == prDefer {
				return errDefer
			}
		}
		if st == prThrow {
			// The PR is gone (or gh failed): clear the stored PR.
			if _, err := updateRow(ctx, db, ws.ID(), []string{"pr_number", "pr_url", "pr_state", "pr_base_branch"}, []any{nil, nil, nil, nil}); err != nil {
				return err
			}
			if err := s.broadcastRow(ctx, db, ws.ID()); err != nil {
				return err
			}
			httpx.JSON(w, r, 200, nil)
			return nil
		}
		state, hasState := info.Get("state")
		if hasState {
			if _, isStr := state.(string); !isStr && state != nil {
				return errDefer
			}
		}
		if !hasState || state != ws.obj.Val("prState") {
			var cols []string
			var vals []any
			if hasState {
				cols, vals = []string{"pr_state"}, []any{state}
			}
			if _, err := updateRow(ctx, db, ws.ID(), cols, vals); err != nil {
				return err
			}
			if err := s.broadcastRow(ctx, db, ws.ID()); err != nil {
				return err
			}
		}
		httpx.JSON(w, r, 200, info)
	case jsonx.Truthy(wb):
		if branch == "" || strings.ContainsRune(branch, 0) {
			return errDefer // not a string, or one spawn refuses
		}
		out, msg, ok := g.runGh(false, "pr", "view", branch, "--json", prFields)
		if !ok {
			return errDefer
		}
		if msg != "" {
			httpx.JSON(w, r, 200, nil) // getPRForBranch: any failure is null
			return nil
		}
		info, st := parsePRJSON(out)
		switch st {
		case prDefer:
			return errDefer
		case prThrow:
			httpx.JSON(w, r, 200, nil)
			return nil
		}
		cols, vals, ok := prColumns(info)
		if !ok {
			return errDefer
		}
		if _, err := updateRow(ctx, db, ws.ID(), cols, vals); err != nil {
			return err
		}
		if err := s.broadcastRow(ctx, db, ws.ID()); err != nil {
			return err
		}
		httpx.JSON(w, r, 200, info)
	default:
		httpx.JSON(w, r, 200, nil)
	}
	return nil
}

// parseIntPositive is parseInt(s, 10) > 0 for hasUnpushedCommits.
func parseIntPositive(s string) bool {
	s = jsonx.TrimJS(s)
	neg := false
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		neg = s[0] == '-'
		s = s[1:]
	}
	digits := 0
	nonzero := false
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		if s[digits] != '0' {
			nonzero = true
		}
		digits++
	}
	return digits > 0 && nonzero && !neg
}

func (s *Service) createPR(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := prBody(r, raw, over)
	if !ok {
		return errDefer
	}
	title, ok1 := argString(b, "title")
	prText, ok2 := argString(b, "body")
	base, ok3 := argString(b, "baseBranch")
	if !ok1 || !ok2 || !ok3 {
		return errDefer
	}
	draft := jsonx.Truthy(b.Val("draft"))
	db, ws, g, err := s.ghWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	ctx := r.Context()
	wb := ws.obj.Val("worktreeBranch")
	if !jsonx.Truthy(wb) {
		httpx.Error(w, r, 400, "Workspace is not a worktree")
		return nil
	}
	branch, isStr := wb.(string)
	if !isStr || strings.ContainsRune(branch, 0) {
		return errDefer
	}
	git, ok := gitIn(g.dir)
	if !ok {
		return errDefer
	}

	if strings.HasPrefix(branch, "-") || strings.Contains(branch, ":") {
		httpx.Error(w, r, 400, "Invalid branch name")
		return nil
	}
	// A failing rev-list also covers a branch that has not been pushed yet.
	remote, err := prRemote(ctx, db, g.dir, branch)
	if err != nil {
		httpx.Error(w, r, 500, withoutCredentials(err.Error()))
		return nil
	}
	p, err := spawnIn(g.dir, os.Environ(), 0, git, "rev-list", "--count", remote+"/"+branch+".."+branch)
	if err != nil {
		return errDefer
	}
	if p.code != 0 || parseIntPositive(string(p.stdout)) {
		env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		ref := "refs/heads/" + branch
		p, err := spawnIn(g.dir, env, 0, git, "push", remote, ref+":"+ref)
		if err != nil {
			return errDefer // nothing ran
		}
		if p.code != 0 {
			// pushBranch's rejection escapes its try (the promise is
			// returned, not awaited) into the route's 500.
			msg := decodeUTF8(p.stderr)
			if msg == "" {
				msg = "git push failed with code " + p.codeStr()
			}
			httpx.Error(w, r, 500, withoutCredentials(msg))
			return nil
		}
	}

	if title == "" {
		title = "[" + branch + "] Changes from Alma"
	}
	args := []string{"pr", "create", "--title", title, "--body", prText}
	if base != "" {
		args = append(args, "--base", base)
	}
	if draft {
		args = append(args, "--draft")
	}
	const fallback = "Failed to create PR"
	out, msg, ok := g.runGh(false, args...)
	if !ok {
		httpx.Error(w, r, 500, fallback)
		return nil
	}
	if msg != "" {
		httpx.Error(w, r, 500, withoutCredentials(msg))
		return nil
	}
	m := prURLNumber.FindStringSubmatch(jsonx.TrimJS(out))
	if m == nil {
		httpx.Error(w, r, 500, "Failed to parse PR URL")
		return nil
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	out, msg, ok = g.runGh(false, "pr", "view", jsonx.ToString(n), "--json", prFields)
	if !ok {
		httpx.Error(w, r, 500, fallback)
		return nil
	}
	if msg != "" {
		httpx.Error(w, r, 500, withoutCredentials(msg))
		return nil
	}
	info, st := parsePRJSON(out)
	if st != prOK {
		httpx.Error(w, r, 500, fallback)
		return nil
	}
	cols, vals, ok := prColumns(info)
	if !ok {
		httpx.Error(w, r, 500, fallback)
		return nil
	}
	if _, err := updateRow(ctx, db, ws.ID(), cols, vals); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, info)
	return nil
}

// prAction is mergeWorkspacePR (merge) and closeWorkspacePR (close).
func (s *Service) prAction(merge bool) func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	return func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		method := "squash"
		if merge {
			b, ok := prBody(r, raw, over)
			if !ok {
				return errDefer
			}
			if v, has := b.Get("method"); has {
				m, isStr := v.(string)
				if !isStr || strings.ContainsRune(m, 0) {
					return errDefer // `--${method}` of a non-string
				}
				method = m
			}
		}
		db, ws, g, err := s.ghWorkspace(w, r)
		if err != nil || ws == nil {
			return err
		}
		num, has, ok := prNumber(ws)
		if !ok {
			return errDefer
		}
		if !has {
			httpx.Error(w, r, 400, "No PR associated with this workspace")
			return nil
		}
		args := []string{"pr", "close", num}
		state := "CLOSED"
		if merge {
			args = []string{"pr", "merge", num, "--" + method}
			state = "MERGED"
		}
		_, msg, ok := g.runGh(false, args...)
		if !ok {
			return errDefer // the spawn did not start: nothing ran
		}
		if msg != "" {
			httpx.JSON(w, r, 200, obj("success", false, "error", msg))
			return nil
		}
		if _, err := updateRow(r.Context(), db, ws.ID(), []string{"pr_state"}, []any{state}); err != nil {
			return err
		}
		httpx.JSON(w, r, 200, obj("success", true))
		return nil
	}
}

// prStatus is getPRStatus for a read-only route: info, or Node's error
// message; ok=false defers.
func (g *gh) prStatus(num string) (info *jsonx.Object, errMsg string, ok bool) {
	out, msg, ok := g.runGh(true, "pr", "view", num, "--json", prFields)
	if !ok {
		return nil, "", false
	}
	if msg != "" {
		return nil, msg, true
	}
	info, st := parsePRJSON(out)
	if st != prOK {
		return nil, "", false
	}
	return info, "", true
}

func (s *Service) refreshPR(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, ws, g, err := s.ghWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	num, has, ok := prNumber(ws)
	if !ok {
		return errDefer
	}
	if !has {
		httpx.Error(w, r, 400, "No PR associated with this workspace")
		return nil
	}
	info, msg, ok := g.prStatus(num)
	if !ok {
		return errDefer
	}
	if msg != "" {
		httpx.Error(w, r, 500, msg)
		return nil
	}
	state, hasState := info.Get("state")
	if hasState {
		if _, isStr := state.(string); !isStr && state != nil {
			return errDefer
		}
	}
	if !hasState || state != ws.obj.Val("prState") {
		var cols []string
		var vals []any
		if hasState {
			cols, vals = []string{"pr_state"}, []any{state}
		}
		if _, err := updateRow(r.Context(), db, ws.ID(), cols, vals); err != nil {
			return err
		}
	}
	httpx.JSON(w, r, 200, info)
	return nil
}

// failedCILogs is getFailedCILogs: logs and runId (nil when there is no
// failed run), or Node's error message; ok=false defers. Every step only
// reads, so anything Go does not reproduce defers.
func (g *gh) failedCILogs(num string) (logs string, runID any, errMsg string, ok bool) {
	info, msg, ok := g.prStatus(num)
	if !ok {
		return "", nil, "", false
	}
	if msg != "" {
		return "", nil, msg, true
	}
	branch, isStr := info.Val("headRefName").(string)
	if !isStr || strings.ContainsRune(branch, 0) {
		return "", nil, "", false
	}
	out, msg, ok := g.runGh(true, "run", "list", "--branch", branch, "--status", "failure", "--limit", "1", "--json", "databaseId,name,conclusion,updatedAt")
	if !ok {
		return "", nil, "", false
	}
	if msg != "" {
		return "", nil, msg, true
	}
	v, st := parseJSONOutput(out)
	if st != prOK {
		return "", nil, "", false
	}
	if !jsonx.Truthy(v) {
		return "No failed CI runs found.", nil, "", true
	}
	runs, isArr := v.([]any)
	if !isArr {
		return "", nil, "", false
	}
	if len(runs) == 0 {
		return "No failed CI runs found.", nil, "", true
	}
	run, isObj := jsonx.AsObject(runs[0])
	if !isObj {
		return "", nil, "", false
	}
	id, isNum := run.Val("databaseId").(float64)
	if !isNum {
		return "", nil, "", false
	}
	ids := jsonx.ToString(id)
	for _, extra := range [][]string{{"--log-failed"}, {"--log"}, {}} {
		stdout, stderr, msg, ok := g.runGhWithStderr(append([]string{"run", "view", ids}, extra...)...)
		if !ok {
			return "", nil, "", false
		}
		if msg != "" {
			return "", nil, msg, true
		}
		logs = jsonx.TrimJS(stdout)
		if logs == "" {
			logs = jsonx.TrimJS(stderr)
		}
		if logs != "" {
			return logs, id, "", true
		}
	}
	return "No logs available for this run.", id, "", true
}

func (s *Service) ciLogs(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	_, ws, g, err := s.ghWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	num, has, ok := prNumber(ws)
	if !ok {
		return errDefer
	}
	if !has {
		httpx.Error(w, r, 400, "No PR associated with this workspace")
		return nil
	}
	logs, runID, msg, ok := g.failedCILogs(num)
	if !ok {
		return errDefer
	}
	if msg != "" {
		httpx.Error(w, r, 500, msg)
		return nil
	}
	dir := filepath.Join(g.dir, ".alma-attachments", "ci-logs")
	file := filepath.Join(dir, "ci-failure-pr-"+num+".md")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return errDefer
	}
	// ensureGitignoreEntries; Node only warns when it fails.
	gi := filepath.Join(g.dir, ".gitignore")
	content := ""
	if b, err := os.ReadFile(gi); err == nil {
		content = decodeUTF8(b)
	}
	if next, ok := gitignoreBackfill(content, []string{".alma-attachments/"}, "# Alma"); ok {
		_ = os.WriteFile(gi, []byte(next), 0o666)
	}
	run := "Unknown"
	if jsonx.Truthy(runID) {
		run = jsonx.ToString(runID)
	}
	md := "# CI Failure Logs for PR #" + num + "\n\n**Run ID:** " + run + "\n**Generated:** " + nowISO() +
		"\n\n## Failed Job Logs\n\n```\n" + logs + "\n```\n"
	if err := os.WriteFile(file, []byte(md), 0o666); err != nil {
		return errDefer // nothing but idempotent reads and mkdirs ran
	}
	res := jsonx.NewObject()
	res.Set("logs", logs)
	if runID != nil {
		res.Set("runId", runID)
	}
	res.Set("filePath", file)
	httpx.JSON(w, r, 200, res)
	return nil
}
