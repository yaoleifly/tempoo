package workspaces

// Turn begin S3 (PLAN.md "Turn begin in Go"): the auto worktree a thread's
// first turn gets in a project with Auto Worktree on (server.ts prepareTurn,
// "Auto-create a worktree for this thread"). Node decides whether the turn
// gets one (the thread's useWorktree, the project's autoWorktree, Settings →
// autoWorktreeAll, the first message, not a worktree, not remote); this is
// what it does then, git and the workspaces row. The thread update, the
// broadcasts and the background branch rename are threadshttp's
// (turn_worktree.go).

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/worktreedir"
)

// AutoWorktree is a worktree prepareTurn made for a thread.
type AutoWorktree struct {
	Workspace  any // the new workspaces row, as databaseService.createWorkspace returns it
	ID         string
	Path       string
	Branch     string // Only the branch gets the prefix, not the directory.
	ParentName string
}

// ErrNoWorkspace: the parent row is gone (Node read it a moment ago).
var ErrNoWorkspace = errors.New("workspaces: no such workspace")

// randomIndex is Math.floor(Math.random() * n).
func randomIndex(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// WorktreeName is worktreeName, for herdr's worktrees (worktree.ts
// worktreeNames), named the same way.
func WorktreeName() string { return worktreeName() }

// worktreeName is server.ts generateWorktreeName: unique-names-generator's
// adjective-animal, lower case.
func worktreeName() string {
	return nameAdjectives[randomIndex(len(nameAdjectives))] + "-" + nameAnimals[randomIndex(len(nameAnimals))]
}

// worktreeBaseDir is server.ts getWorktreeBaseDir: Settings → Projects →
// "Worktree folder" (general.worktreesDir), else $ALMA_WORKTREES_DIR, else
// ~/alma/worktrees (worktreedir.Resolve).
func worktreeBaseDir(ctx context.Context, db *sql.DB) string {
	dir, _ := worktreedir.Dir(worktreedir.Stored(ctx, db))
	return dir
}

// sanitizeWorkspaceName is prepareTurn's lower-cased name with each run of
// characters outside [a-z0-9] made one hyphen, and hyphens trimmed off the
// ends.
func sanitizeWorkspaceName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range jsLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// jsLower is String.prototype.toLowerCase as far as [a-z0-9] can tell:
// U+0130 lower-cases to i + U+0307 in JS.
func jsLower(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == 'İ' {
			b.WriteString("i̇")
			continue
		}
		b.WriteString(strings.ToLower(string(r)))
	}
	return b.String()
}

// fetchAndGetLatestRef is gitService.fetchAndGetLatestRef: the ref a new
// worktree branch starts from, "" for the current HEAD. Every failure reads
// as "" (Node catches and logs it).
//
// A base branch of "HEAD" is the project's current checkout (no fetch), and
// one that exists only on this computer is used as it is (Discord: humorce).
// With no base branch of the project's own, the base branch setting's is
// taken where the repository has it.
func (g *git) fetchAndGetLatestRef(baseBranch string) string {
	baseBranch = strings.TrimSpace(baseBranch)
	if strings.EqualFold(cmp.Or(baseBranch, g.settings().BaseBranch), "HEAD") {
		log.Printf("[Git] Base branch is HEAD, will create worktree from current HEAD")
		return ""
	}
	remote, err := g.defaultRemote()
	if err != nil {
		log.Printf("[Git] Error fetching latest ref: %v", err)
		return ""
	}
	if remote == "" {
		log.Printf("[Git] No remote found")
		if baseBranch != "" {
			log.Printf("[Git] Using local base branch: %s", baseBranch)
			return baseBranch
		}
		return g.settingBase("")
	}
	log.Printf("[Git] Fetching latest from remote: %s", remote)
	if _, err := g.run("fetch", remote); err != nil {
		log.Printf("[Git] Error fetching latest ref: %v", err)
		return ""
	}
	if baseBranch != "" {
		ref := remote + "/" + baseBranch
		if !g.refExists("refs/remotes/"+ref) && g.refExists(baseBranch) {
			log.Printf("[Git] Will create worktree based on local base: %s", baseBranch)
			return baseBranch
		}
		log.Printf("[Git] Will create worktree based on custom base branch: %s", ref)
		return ref
	}
	if ref := g.settingBase(remote); ref != "" {
		log.Printf("[Git] Will create worktree based on the default base branch: %s", ref)
		return ref
	}
	log.Printf("[Git] Updating remote HEAD reference for: %s", remote)
	if _, err := g.run("remote", "set-head", remote, "--auto"); err != nil {
		log.Printf("[Git] Could not auto-set remote HEAD, will use fallback detection")
	}
	branch, err := g.remoteDefaultBranch(remote)
	if err != nil {
		log.Printf("[Git] Error fetching latest ref: %v", err)
		return ""
	}
	if branch == "" {
		log.Printf("[Git] Could not determine default branch, will create worktree from current HEAD")
		return ""
	}
	ref := remote + "/" + branch
	log.Printf("[Git] Will create worktree based on: %s", ref)
	return ref
}

// refExists reports whether ref names a commit in the repository.
func (g *git) refExists(ref string) bool {
	_, err := g.run("rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	return err == nil
}

// CreateAutoWorktree makes the worktree and its workspaces row for a turn
// in the project parentID. nil, nil: the project is not a git repository
// (Node then uses the project's own path).
func CreateAutoWorktree(ctx context.Context, db *sql.DB, parentID string) (*AutoWorktree, error) {
	ws, err := byID(ctx, db, parentID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, ErrNoWorkspace
	}
	g := &git{cwd: ws.Path(), prefs: storedPrefs(ctx, db)}
	if ok, err := g.isRepo(); err != nil || !ok {
		return nil, nil // isGitRepo: any failure is "not a repo"
	}
	name := worktreeName()
	target := filepath.Join(worktreeBaseDir(ctx, db), sanitizeWorkspaceName(ws.Name()), name)
	if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
		return nil, err
	}
	start := g.fetchAndGetLatestRef(ws.str("autoWorktreeBaseBranch"))
	if start != "" {
		log.Printf("[AutoWorktree] Creating worktree at: %s (based on %s)", target, start)
	} else {
		log.Printf("[AutoWorktree] Creating worktree at: %s", target)
	}
	branch := g.newBranch(name)
	args := []string{"worktree", "add", "-b", branch, target}
	if start != "" {
		if err := optionLike(start); err != nil {
			return nil, err
		}
		args = append(args, start)
	}
	if _, err := g.run(args...); err != nil {
		return nil, err
	}
	runDependencySetup(target)
	now := nowISO()
	nw, err := insertWorkspace(ctx, db, newWorkspace{
		path: target, name: ws.Name() + " (" + branch + ")", isTemporary: false, showInList: true,
		isWorktree: true, parentID: ws.ID(), worktreeBranch: branch, createdAt: now, updatedAt: now,
	})
	if err != nil {
		return nil, err
	}
	return &AutoWorktree{Workspace: nw.obj, ID: nw.ID(), Path: target, Branch: branch, ParentName: ws.Name()}, nil
}

// RenameAutoWorktree is the background rename after the tool model named
// the branch: git branch -m in the worktree at dir, to the name after the
// branch prefix setting, then the row id's worktreeBranch and name. It
// returns the updated row (nil when the row is gone).
func RenameAutoWorktree(ctx context.Context, db *sql.DB, id, dir, oldBranch, newBranch, parentName string) (any, error) {
	g := &git{cwd: dir, prefs: storedPrefs(ctx, db)}
	newBranch = g.newBranch(newBranch)
	if _, err := g.run("branch", "-m", "--", oldBranch, newBranch); err != nil {
		return nil, err
	}
	row, err := updateRow(ctx, db, id, []string{"worktree_branch", "name"}, []any{newBranch, parentName + " (" + newBranch + ")"})
	if err != nil || row == nil {
		return nil, err
	}
	return row.obj, nil
}
