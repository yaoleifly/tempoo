package workspaces

// Resolve the global Git settings against the workspace's repository.

import (
	"cmp"
	"context"
	"database/sql"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Git and gh may quote the remote URL in a failure message.
var gitURLCredentials = lazyre.New(`://[^\s/]+@`)

func withoutCredentials(msg string) string {
	return gitURLCredentials.ReplaceAllString(msg, "://")
}

// storedPrefs reads the settings when a git command first needs them, once:
// a request sees one set of them, and most requests need none.
func storedPrefs(ctx context.Context, db *sql.DB) func() gitprefs.Prefs {
	return sync.OnceValue(func() gitprefs.Prefs { return gitprefs.Stored(ctx, db) })
}

func (g *git) settings() gitprefs.Prefs {
	if g.prefs == nil {
		return gitprefs.Prefs{}
	}
	return g.prefs()
}

// remoteOr is the remote setting where the repository has that remote, else
// def.
func (g *git) remoteOr(def string) string {
	if want := g.settings().Remote; want != "" {
		if r, err := g.defaultRemote(); err == nil && r == want {
			return want
		}
	}
	return def
}

// branchRemote is where Push takes the branch ref with the remote setting
// on: the branch's own remote, else the setting's. "" is the setting off, or
// a repository without that remote.
func (g *git) branchRemote(ref string) (string, error) {
	want := g.remoteOr("")
	if want == "" {
		return "", nil
	}
	if own, err := g.pushRemote(ref); err != nil || own != "" {
		return own, err
	}
	return want, nil
}

// prRemote is where the branch of a new pull request goes: where Push takes
// it, or origin with the remote setting off.
func prRemote(ctx context.Context, db *sql.DB, dir, branch string) (string, error) {
	remote, err := (&git{cwd: dir, prefs: storedPrefs(ctx, db)}).branchRemote("refs/heads/" + branch)
	if err == nil && remote == "" {
		remote = "origin"
	}
	return remote, err
}

// settingBase is the ref the base branch setting names here.
func (g *git) settingBase(remote string) string {
	return g.baseRef(remote, g.settings().BaseBranch)
}

// baseRef is the ref a base branch names here: remote's branch, else a
// branch, tag or commit of this computer's. "" is no base branch, HEAD, or
// one this repository doesn't have.
func (g *git) baseRef(remote, base string) string {
	switch {
	case base == "" || strings.EqualFold(base, "HEAD") || strings.HasPrefix(base, "-"):
		return ""
	case remote != "" && g.refExists("refs/remotes/"+remote+"/"+base):
		return remote + "/" + base
	case g.refExists(base):
		return base
	}
	return ""
}

// rebaseBase is what a rebase that names no target goes onto with the base
// branch setting on: the project's own base branch, else the setting's. ""
// (always, with the setting off) is the remote's default branch.
func (g *git) rebaseBase(ctx context.Context, db *sql.DB, ws *workspace, remote string) string {
	if g.settings().BaseBranch == "" {
		return ""
	}
	if own := projectBase(ctx, db, ws); own != "" {
		return g.baseRef(remote, own)
	}
	return g.settingBase(remote)
}

// projectBase is the base branch the workspace's project names itself; a
// worktree's project is its parent.
func projectBase(ctx context.Context, db *sql.DB, ws *workspace) string {
	if id := ws.ParentID(); id != "" {
		if parent, err := byID(ctx, db, id); err == nil && parent != nil {
			ws = parent
		}
	}
	return strings.TrimSpace(ws.str("autoWorktreeBaseBranch"))
}

// newBranch is a branch name Alma made up as this repository takes it: with
// the prefix setting, unless a branch is named like one of the prefix's
// folders and git has no room for another below it.
func (g *git) newBranch(name string) string {
	p := g.settings()
	for _, f := range p.PrefixFolders() {
		if g.refExists("refs/heads/" + f) {
			log.Printf("[Git] Branch %q is in the way of the prefix %q, naming the new branch %q", f, p.BranchPrefix, name)
			return name
		}
	}
	return p.Branch(name)
}

// GeneratedBranch is newBranch for the repository at dir, for the other
// packages that make branches (swarm).
func GeneratedBranch(ctx context.Context, db *sql.DB, dir, name string) string {
	return (&git{cwd: dir, prefs: storedPrefs(ctx, db)}).newBranch(name)
}

// currentBranchRef is "" on a detached HEAD (exit 1). A lookup that failed is
// an error: the branch may well be there.
func (g *git) currentBranchRef() (string, error) {
	out, err := g.runAllowed([]int{0, 1}, 3*time.Second, "symbolic-ref", "--quiet", "HEAD")
	ref := strings.TrimRight(out, "\r\n")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return "", err
	}
	return ref, nil
}

// pushRemote is the branch's own remote; "" without one. One git process reads
// all of it: the Git panel asks for the status every few seconds. Git prints
// the keys in lowercase except for the branch name, and of several values the
// last one counts.
func (g *git) pushRemote(ref string) (string, error) {
	branch := "branch." + strings.TrimPrefix(ref, "refs/heads/")
	// Exit 1 means unset. Other errors must not redirect a push to a fallback.
	out, err := g.runAllowed([]int{0, 1}, 3*time.Second, "config", "-z", "--get-regexp",
		`^(remote\.pushdefault|`+regexp.QuoteMeta(branch)+`\.(pushremote|merge|remote))$`)
	if err != nil {
		return "", err
	}
	config := map[string]string{}
	for entry := range strings.SplitSeq(out, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		config[key] = jsonx.TrimJS(value)
	}
	remote := cmp.Or(config[branch+".pushremote"], config["remote.pushdefault"])
	if remote == "" && config[branch+".merge"] == ref && config[branch+".remote"] != "." {
		remote = config[branch+".remote"]
	}
	return remote, nil
}

// A new branch may track origin/main. Spell out both sides so that even
// push.default=upstream cannot publish the new branch to main. A branch without
// a remote of its own always gets its upstream set.
func (g *git) pushArgs(ref string, setUpstream bool) ([]string, error) {
	if ref == "" {
		return nil, &gitError{"No branch is checked out, so there is nothing to push."}
	}
	remote, err := g.pushRemote(ref)
	if err != nil {
		return nil, err
	}
	args := []string{"push"}
	if remote == "" {
		remote, err = g.selectRemote()
		if err != nil || remote == "" {
			return nil, err
		}
		setUpstream = true
	}
	if setUpstream {
		args = append(args, "-u")
	}
	if err := optionLike(remote); err != nil {
		return nil, err
	}
	return append(args, "--", remote, ref+":"+ref), nil
}

const commitPushTimeout = 45 * time.Second

// Never propagate a push error to the commit handler: it could replay a
// successful commit. Git's stderr can also contain credentials. err is a
// failed lookup of ref before the commit.
func (g *git) pushCommit(commit *jsonx.Object, ref string, err error) {
	commit.Set("pushed", false)
	now := ref
	if err == nil {
		now, err = g.currentBranchRef()
	}
	if err == nil && (ref == "" || ref != now) {
		commit.Set("pushError", "No branch is checked out or the branch changed during the commit.")
		return
	}
	var args []string
	if err == nil {
		args, err = g.pushArgs(ref, false)
	}
	if err == nil && args != nil {
		_, err = g.run(args...)
	}
	if err != nil {
		commit.Set("pushError", "The commit was saved locally. Push failed.")
	} else if args != nil {
		commit.Set("pushed", true)
	}
}
