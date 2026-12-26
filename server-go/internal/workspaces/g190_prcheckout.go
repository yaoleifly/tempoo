package workspaces

// G190: POST /api/workspaces/:id/github/pr/:number/checkout in Go
// (server.ts checkoutWorkspacePR, the Check out pull request dialog).
// mode "local" runs gh pr checkout in the project itself; any other mode
// puts the PR in a worktree beside it (<name>-pr-<n>, or the worktree
// already holding it) and answers the workspace that is that worktree.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// PRCheckoutEnabled is false under ALMA_NODE_WS_PR_CHECKOUT=1, which keeps
// POST /api/workspaces/:id/github/pr/:number/checkout in Node.
func PRCheckoutEnabled() bool { return os.Getenv("ALMA_NODE_WS_PR_CHECKOUT") != "1" }

// prCheckoutSetup is worktrunkService.runDependencySetup for the new
// worktree (a test seam).
var prCheckoutSetup = runDependencySetup

const prCheckoutFallback = "Failed to check out the pull request"

var usedByWorktree = lazyre.New(`already used by worktree at '([^']+)'`)

// ghRunner is runGh in dir.
type ghRunner func(exact bool, dir string, args ...string) (stdout, errMsg string, ok bool)

func (s *Service) checkoutPR(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	// req.body?.mode: no body is {}.
	local := false
	if len(raw) > 0 || over {
		b, ok := body(r, raw, over)
		if !ok {
			return errDefer
		}
		local = b.Val("mode") == "local"
	}
	ws, err := byID(r.Context(), db, router.Param(r, "id"))
	if err != nil {
		return err
	}
	rawNum := router.Param(r, "number")
	if ws == nil || !allDigits.MatchString(rawNum) {
		httpx.Error(w, r, 404, "Not found")
		return nil
	}
	g, err := ghFor(ws)
	if err != nil {
		return err
	}
	run := func(exact bool, dir string, args ...string) (string, string, bool) {
		return (&gh{path: g.path, found: g.found, dir: dir}).runGh(exact, args...)
	}
	id, msg, err := s.prCheckout(r.Context(), db, ws, rawNum, local, run)
	if err != nil {
		return err
	}
	if msg != "" {
		httpx.Error(w, r, 500, msg)
		return nil
	}
	httpx.JSON(w, r, 200, obj("workspaceId", id))
	return nil
}

// nodeBasename is path.basename: trailing separators do not count. On
// Windows it is path.win32's: either separator, a drive letter in front
// skipped (a drive root's is ""), a UNC share's last part kept.
func nodeBasename(p string) string {
	if runtime.GOOS == "windows" {
		if len(p) >= 2 && p[1] == ':' {
			if c := p[0] | 0x20; c >= 'a' && c <= 'z' {
				p = p[2:]
			}
		}
		p = strings.TrimRight(p, `/\`)
		return p[strings.LastIndexAny(p, `/\`)+1:]
	}
	trimmed := strings.TrimRight(p, string(filepath.Separator)+"/")
	if trimmed == "" {
		return ""
	}
	return filepath.Base(trimmed)
}

func pathExists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// nodeResolve is path.resolve of one path.
func nodeResolve(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return abs
}

func numEquals(v any, n float64) bool {
	switch x := v.(type) {
	case int64:
		return float64(x) == n
	case float64:
		return x == n
	}
	return false
}

// prCheckout is checkoutWorkspacePR past the 404: the workspace to open,
// or the 500's message. errDefer hands the request to Node; it is only
// returned before anything was changed.
func (s *Service) prCheckout(ctx context.Context, db *sql.DB, ws *workspace, rawNum string, local bool, run ghRunner) (id, failMsg string, err error) {
	f, perr := strconv.ParseFloat(rawNum, 64)
	if perr != nil || math.IsInf(f, 0) {
		return "", "", errDefer // Number() gives Infinity
	}
	num := jsonx.FormatNumber(f)
	out, msg, ok := run(true, ws.Path(), "pr", "view", num, "--json", prFields)
	if !ok {
		return "", "", errDefer
	}
	if msg != "" {
		return "", msg, nil
	}
	info, st := parsePRJSON(out)
	if st != prOK {
		return "", "", errDefer
	}
	cols, vals, ok := prColumns(info)
	if !ok {
		return "", "", errDefer
	}
	if local {
		_, msg, ok := run(false, ws.Path(), "pr", "checkout", num)
		if !ok {
			return "", "", errDefer // the spawn did not start: nothing ran
		}
		if msg != "" {
			return "", msg, nil
		}
		return ws.ID(), "", nil
	}
	head, isStr := info.Val("headRefName").(string)
	if !isStr {
		return "", "", errDefer // the name and branch Node would write
	}
	listed, err := queryAll(ctx, db, ` WHERE "show_in_list" = 1 AND "archived_at" IS NULL ORDER BY "created_at" DESC`)
	if err != nil {
		return "", "", err
	}
	for _, x := range listed {
		if !x.IsWorktree() || x.ParentID() != ws.ID() {
			continue
		}
		branch, _ := x.obj.Val("worktreeBranch").(string)
		hasBranch := x.obj.Val("worktreeBranch") != nil
		if (numEquals(x.obj.Val("prNumber"), f) || (hasBranch && branch == head)) && pathExists(x.Path()) {
			return x.ID(), "", nil
		}
	}
	dir, base := nodeDirname(ws.Path()), nodeBasename(ws.Path())
	target := filepath.Join(dir, base+"-pr-"+num)
	for i := 2; pathExists(target); i++ {
		target = filepath.Join(dir, base+"-pr-"+num+"-"+strconv.Itoa(i))
	}
	g := &git{cwd: ws.Path()}
	if _, err := g.run("worktree", "add", "--detach", target); err != nil {
		if errors.Is(err, errSpawn) {
			return "", "", errDefer
		}
		return "", nonEmpty(err.Error()), nil
	}
	if _, msg, ok := run(false, target, "pr", "checkout", num); !ok || msg != "" {
		g.deleteWorktree(target, true) //nolint:errcheck // Node ignores it
		// The branch is already checked out in a worktree of its own: work
		// there.
		used := ""
		if m := usedByWorktree.FindStringSubmatch(msg); m != nil {
			used = m[1]
		}
		if !ok || used == "" || !pathExists(used) {
			if !ok {
				msg = ""
			}
			return "", nonEmpty(msg), nil
		}
		target = used
	}
	all, err := queryAll(ctx, db, ` WHERE "archived_at" IS NULL ORDER BY "created_at" DESC`)
	if err != nil {
		return "", "", err
	}
	want := nodeResolve(target)
	for _, x := range all {
		if nodeResolve(x.Path()) != want {
			continue
		}
		if x.IsWorktree() && !jsonx.Truthy(x.obj.Val("prNumber")) {
			if _, err := updateRow(ctx, db, x.ID(), cols, vals); err != nil {
				return "", "", err
			}
		}
		return x.ID(), "", nil
	}
	now := nowISO()
	nw, err := insertWorkspace(ctx, db, newWorkspace{
		path: target, name: ws.Name() + " (" + head + ")", isTemporary: false, showInList: true,
		isWorktree: true, parentID: ws.ID(), worktreeBranch: head, createdAt: now, updatedAt: now,
	})
	if err != nil {
		return "", "", err
	}
	row, err := updateRow(ctx, db, nw.ID(), cols, vals)
	if err != nil {
		return "", "", err
	}
	if row == nil {
		row = nw
	}
	s.effect("workspace_created", row.obj)
	prCheckoutSetup(target)
	return nw.ID(), "", nil
}

// nonEmpty is error.message || the route's fallback.
func nonEmpty(msg string) string {
	if msg == "" {
		return prCheckoutFallback
	}
	return msg
}
