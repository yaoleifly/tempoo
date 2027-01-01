package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestGitWorkflowMakeWorktree(t *testing.T) {
	g := newFolderRig(t)
	api := filepath.Join(g.shop, "api")
	g.git(api, "commit", "--allow-empty", "-m", "fork dev")
	g.git(g.root, "init", "--bare", "-b", "main", "fork.git")
	g.git(api, "remote", "add", "fork", filepath.Join(g.root, "fork.git"))
	g.git(api, "push", "fork", "main:dev")
	g.git(api, "commit", "--allow-empty", "-m", "local")
	p := gitprefs.Prefs{Remote: "fork", BaseBranch: "dev", BranchPrefix: "dev's/"}
	for _, c := range []struct{ dir, name, want string }{
		{api, "red-fox", "fork dev"}, {g.shop, "blue-bird", "fork dev"},
	} {
		wt, err := MakeWorktree(MakeWorktreeOptions{Cwd: c.dir, Names: []string{c.name}, Git: p})
		if err != nil {
			t.Fatal(err)
		}
		if wt.Branch != "dev's/"+c.name || filepath.Base(wt.Path) != c.name {
			t.Fatalf("branch or directory: %+v", wt)
		}
		dir := wt.Path
		if c.dir == g.shop {
			if got := g.on(filepath.Join(dir, "web")); got != wt.Branch {
				t.Fatalf("web: %s", got)
			}
			dir = filepath.Join(dir, "api")
		}
		if g.on(dir) != wt.Branch || strings.TrimSpace(g.git(dir, "log", "-1", "--format=%s")) != c.want {
			t.Fatalf("wrong branch or base: %+v", wt)
		}
	}
}

// A repository whose checkout fails takes the new branch and folder back in
// all of them. A branch that was there before stays.
func TestGitWorkflowFolderRollback(t *testing.T) {
	g := newFolderRig(t)
	web := filepath.Join(g.shop, "web")
	g.git(web, "branch", "team/mine")
	hook := filepath.Join(web, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := MakeWorktree(MakeWorktreeOptions{Cwd: g.shop, Names: []string{"red-fox"}, Git: gitprefs.Prefs{BranchPrefix: "team/"}})
	if err == nil || !strings.Contains(err.Error(), "web:") {
		t.Fatalf("failed checkout: %v", err)
	}
	for repo, want := range map[string]string{"api": "", "web": "refs/heads/team/mine"} {
		dir := filepath.Join(g.shop, repo)
		if got := g.git(dir, "for-each-ref", "--format=%(refname)", "refs/heads/team"); strings.TrimSpace(got) != want {
			t.Errorf("%s after rollback: %q, want %q", repo, got, want)
		}
		if got := g.git(dir, "worktree", "list"); strings.Contains(got, "red-fox") {
			t.Errorf("%s still has the worktree: %s", repo, got)
		}
	}
}

// A chat that gets a worktree once (a board's card) leaves the workspace's
// own choice for new chats as it is.
func TestWorktreeOnce(t *testing.T) {
	g := newFolderRig(t)
	api := filepath.Join(g.shop, "api")
	r := NewCallRouter(t.TempDir(), func(string, any, time.Duration) (any, error) {
		return obj("workspace", obj("workspace_id", "w1")), nil
	}, nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return obj() }, func() {})
	for _, c := range []struct {
		ask  *jsonx.Object
		kept bool
	}{{obj("once", true), false}, {obj(), true}} {
		res, err := r.withWorktree("workspace.create", obj("cwd", api), c.ask, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := strAt(objOf(objOf(res).Val("worktree")), "path"); p == "" {
			t.Errorf("no worktree: %s", js(objOf(res)))
		}
		if got, ok := r.Worktrees.Get("w1", api); (ok && got.On) != c.kept {
			t.Errorf("ask %s: kept %+v, want on %v", js(c.ask), got, c.kept)
		}
	}
}

// A chat asked for in a worktree gets one by the settings.
func TestGitWorkflowRoute(t *testing.T) {
	g := newFolderRig(t)
	api := filepath.Join(g.shop, "api")
	r := NewCallRouter(t.TempDir(), func(string, any, time.Duration) (any, error) { return obj(), nil },
		nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return obj() }, func() {})
	r.GitPrefs = func() gitprefs.Prefs { return gitprefs.Prefs{BranchPrefix: "team/"} }
	res, err := r.withWorktree("workspace.create", obj("cwd", api), obj(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := strAt(objOf(objOf(res).Val("worktree")), "branch"); !strings.HasPrefix(b, "team/") {
		t.Errorf("branch %q", b)
	}
}
