package herdr

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// folderRig is a folder, shop, that holds two repositories: api, cloned
// with a dev branch, and web, that has no remote.
type folderRig struct {
	*wtRig
	root, home, shop string
}

func newFolderRig(t *testing.T) *folderRig {
	t.Helper()
	if runtime.GOOS == "windows" && gitForWindowsSh() == "" {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &folderRig{wtRig: &wtRig{t: t}, root: root, home: filepath.Join(root, "home"), shop: filepath.Join(root, "shop")}
	t.Setenv("HOME", g.home)
	t.Setenv("USERPROFILE", g.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(g.home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("ALMA_WORKTREES_DIR", "")
	g.write("home/.keep", "")
	g.write("shop/api/main.go", "api")
	g.write("shop/web/index.ts", "web")
	g.git(root, "init", "-q", "--bare", "-b", "main", "api.git")
	for _, r := range []string{"api", "web"} {
		dir := filepath.Join(g.shop, r)
		g.git(dir, "init", "-q", "-b", "main")
		g.git(dir, "add", ".")
		g.git(dir, "commit", "-q", "-m", r)
	}
	api := filepath.Join(g.shop, "api")
	g.git(api, "remote", "add", "origin", filepath.Join(root, "api.git"))
	g.git(api, "push", "-q", "origin", "main", "main:dev")
	return g
}

func (g *folderRig) write(p, text string) {
	g.t.Helper()
	p = filepath.Join(g.root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *folderRig) read(p ...string) string {
	b, _ := os.ReadFile(filepath.Join(p...))
	return string(b)
}

func (g *folderRig) on(dir string) string {
	return strings.TrimSpace(g.git(dir, "rev-parse", "--abbrev-ref", "HEAD"))
}

func (g *folderRig) make(cwd, base string, names ...string) (MadeWorktree, string, error) {
	var steps []string
	o := MakeWorktreeOptions{Cwd: cwd, Names: names, OnStep: func(s WorktreeStep) { steps = append(steps, s.Step+" "+s.Detail) }}
	if base != "" {
		o.Base = &base
	}
	made, err := MakeWorktree(o)
	return made, strings.Join(steps, "|"), err
}

func (g *folderRig) must(cwd, base string, names ...string) MadeWorktree {
	g.t.Helper()
	made, _, err := g.make(cwd, base, names...)
	if err != nil {
		g.t.Fatal(err)
	}
	return made
}

func TestFolderWorktreeMake(t *testing.T) {
	g := newFolderRig(t)
	g.write("shop/AGENTS.md", "rules")
	g.write("shop/.claude/settings.json", "{}")
	g.write("shop/.env", "SECRET=1")
	g.write("shop/notes/a.txt", "not copied")
	g.write("shop/big.bin", strings.Repeat("x", 2<<20))
	g.write("outside.md", "outside")
	links := runtime.GOOS != "windows"
	if links {
		for name, to := range map[string]string{"CLAUDE.md": "AGENTS.md", "OUT.md": "../outside.md"} {
			if err := os.Symlink(to, filepath.Join(g.shop, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A repository with nothing committed has nothing to start from, and a
	// worktree beside its own repository is not another one.
	g.git(g.shop, "init", "-q", "empty")
	g.git(filepath.Join(g.shop, "api"), "worktree", "add", "-q", "-b", "side", filepath.Join(g.shop, "aa-side"))

	made, steps, err := g.make(g.shop, "", "brave-otter")
	if err != nil {
		t.Fatal(err)
	}
	if links {
		if want := "repo shop (api, web)|fetch origin|base api: origin/main, web: HEAD|dir ~/alma/worktrees/shop/brave-otter|branch brave-otter"; steps != want {
			t.Errorf("steps %q\nwant  %q", steps, want)
		}
	}
	if want := filepath.Join(g.home, "alma", "worktrees", "shop", "brave-otter"); made.Path != want || made.Cwd != want || made.Branch != "brave-otter" {
		t.Fatalf("made %+v, want %s", made, want)
	}
	for _, r := range []string{"api", "web"} {
		if b := g.on(filepath.Join(made.Path, r)); b != "brave-otter" {
			t.Errorf("%s is on %q", r, b)
		}
	}
	if g.read(made.Path, "api", "main.go") != "api" || g.read(made.Path, "AGENTS.md") != "rules" || g.read(made.Path, ".claude", "settings.json") != "{}" {
		t.Error("files are missing")
	}
	if links && (g.read(made.Path, "CLAUDE.md") != "rules" || g.read(made.Path, "OUT.md") != "outside") {
		t.Error("the links lead nowhere")
	}
	for _, no := range []string{".env", "notes", "big.bin", "empty", "aa-side"} {
		if _, err := os.Lstat(filepath.Join(made.Path, no)); err == nil {
			t.Errorf("%s was copied", no)
		}
	}

	// From in there the next one is filed beside it, for the same folder.
	next := g.must(made.Path, "HEAD", "brave-otter", "calm-fox")
	if want := filepath.Join(filepath.Dir(made.Path), "calm-fox"); next.Path != want || folderMain(next.Path) != g.shop {
		t.Errorf("next %+v of %q", next, folderMain(next.Path))
	}

	// A base that some have starts them there, the others where they would.
	g.git(filepath.Join(g.shop, "web"), "branch", "taken")
	dev, steps, err := g.make(g.shop, "dev", "taken", "quick-owl")
	if err != nil || dev.Branch != "quick-owl" || !strings.Contains(steps, "base api: origin/dev, web: HEAD") {
		t.Errorf("dev %+v %q %v", dev, steps, err)
	}
	_, _, err = g.make(g.shop, "nope", "no-one")
	var we *WorktreeError
	if !errors.As(err, &we) || we.Code != "bad_base" {
		t.Errorf("a base none has: %v", err)
	}
	// A folder with no repositories is still no place for a worktree.
	if _, _, err = g.make(filepath.Join(g.shop, "notes"), ""); !errors.As(err, &we) || we.Code != "not_git" {
		t.Errorf("no repositories: %v", err)
	}
}

// When one of them can't be made the others go again.
func TestFolderWorktreeAllOrNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a hook")
	}
	g := newFolderRig(t)
	hook := filepath.Join(g.shop, "web", ".git", "hooks", "post-checkout")
	g.write("shop/web/.git/hooks/post-checkout", "#!/bin/sh\necho no such luck >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := g.make(g.shop, "", "brave-otter")
	var we *WorktreeError
	if !errors.As(err, &we) || we.Code != "git_failed" || !strings.Contains(we.Message, "web: ") {
		t.Fatalf("err %v", err)
	}
	if out := g.git(filepath.Join(g.shop, "api"), "worktree", "list") + g.git(filepath.Join(g.shop, "api"), "branch"); strings.Contains(out, "brave-otter") {
		t.Errorf("api keeps\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(g.home, "alma", "worktrees", "shop", "brave-otter", "api")); err == nil {
		t.Error("the folder is still there")
	}
}

func TestFolderLook(t *testing.T) {
	g := newFolderRig(t)
	made := g.must(g.shop, "", "brave-otter")
	c := NewGitRepoCache(nil, func() MachineExec { return nil }, 0, func() float64 { return 1 })
	for _, w := range []struct {
		dir  string
		repo bool
		main string
	}{
		{g.shop, true, ""}, {made.Path, true, g.shop}, {filepath.Join(g.shop, "api"), true, ""},
		{g.root, false, ""}, {g.home, false, ""},
	} {
		if repo, main := c.Look(w.dir, ""); repo != w.repo || main != w.main {
			t.Errorf("%s: %v %q, want %v %q", w.dir, repo, main, w.repo, w.main)
		}
	}
	if main, is := worktreeMainRoot(filepath.Join(made.Path, "api")); !is || main != g.shop {
		t.Errorf("main of api's: %q %v", main, is)
	}
	// Repositories in the home folder, or many of them, are no one project.
	g.write("home/a/.git/HEAD", "")
	if folderRepos(g.home) != nil {
		t.Error("the home folder")
	}
	for i := range maxFolderRepos + 1 {
		g.write("many/r"+string(rune('a'+i))+"/.git/HEAD", "")
	}
	if folderRepos(filepath.Join(g.root, "many")) != nil {
		t.Error("a folder of projects")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// The same on another machine, asked in one go.
	calls := 0
	c = NewGitRepoCache(nil, func() MachineExec {
		return func(_, line string, _ int) (MachineResult, error) {
			calls++
			cmd := exec.Command("sh", "-c", line)
			out, err := cmd.Output()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return MachineResult{Code: ee.ExitCode(), Stdout: out}, nil
			}
			return MachineResult{Stdout: out}, err
		}
	}, 0, func() float64 { return 1 })
	c.goFn = func(f func()) { f() }
	for _, w := range []struct {
		dir  string
		repo bool
		main string
	}{
		{g.shop, true, ""}, {made.Path, true, g.shop}, {filepath.Join(made.Path, "api"), true, filepath.Join(g.shop, "api")},
		{filepath.Join(g.root, "many"), false, ""}, {g.home, false, ""}, {g.root + "/none", false, ""},
	} {
		c.Look(w.dir, "mac2")
		if repo, main := c.Look(w.dir, "mac2"); repo != w.repo || main != w.main {
			t.Errorf("mac2 %s: %v %q, want %v %q", w.dir, repo, main, w.repo, w.main)
		}
	}
	if calls != 6 {
		t.Errorf("%d calls", calls)
	}
}

func TestFolderWorktreeRemove(t *testing.T) {
	g := newFolderRig(t)
	g.write("shop/AGENTS.md", "rules")
	g.write("shop/.claude/settings.json", "{}")
	made := g.must(g.shop, "", "brave-otter")
	g.repo, g.wt = g.shop, made.Path
	g.snapshot("idle", "")
	g.router = NewCallRouter(t.TempDir(), func(method string, params any, _ time.Duration) (any, error) {
		id, _ := strAt(objOf(params), "workspace_id")
		g.calls = append(g.calls, method+" "+id)
		return obj(), nil
	}, nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return g.snap }, func() {})
	g.reg = router.New("")
	s := &Service{DataDir: t.TempDir(), Hub: newHub().hub, Runtime: &Runtime{Router: g.router}}
	s.Register(g.reg)

	want := js(obj("worktrees", []any{
		obj("path", g.shop, "branch", "main", "main", true, "here", false, "workspace", "w1"),
		obj("path", made.Path, "branch", "brave-otter", "main", false, "here", true, "workspace", "w2"),
	}))
	if got := js(routetest.Obj(t, g.reg, "GET", "/api/herdr/worktrees?workspace=w2", "", 200)); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	panes := g.router.snapshotPanes()
	if x := g.router.WorkspaceExtras("w2", panes); js(x.Val("worktree_of")) != js(g.shop) || x.Val("git_repo") != true {
		t.Fatal(js(x))
	}
	if x := g.router.WorkspaceExtras("w1", panes); x.Val("git_repo") != true || x.Has("worktree_of") {
		t.Fatal(js(x))
	}

	api := filepath.Join(made.Path, "api")
	g.remove("w1", 409, "not_worktree")
	in := strings.TrimPrefix(filepath.ToSlash(made.Path), filepath.ToSlash(g.root)+"/")
	for _, c := range []struct{ what, file, text, back string }{
		{"a change in a repository", in + "/api/main.go", "changed", "api"},
		{"a new file in a repository", in + "/web/new.ts", "new", ""},
		{"a new file beside them", in + "/plan.md", "plan", ""},
		{"a copied file that was changed", in + "/AGENTS.md", "more rules", "rules"},
		{"a copied folder with a new file", in + "/.claude/skills/x.md", "x", ""},
	} {
		g.write(c.file, c.text)
		g.remove("w2", 409, "dirty")
		if g.read(g.root, filepath.FromSlash(c.file)) != c.text || g.read(api, "main.go") == "" || len(g.calls) > 0 {
			t.Fatalf("%s: something went", c.what)
		}
		if c.back != "" {
			g.write(c.file, c.back)
		} else if err := os.Remove(filepath.Join(g.root, filepath.FromSlash(c.file))); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Remove(filepath.Join(made.Path, ".claude", "skills"))
	g.git(api, "checkout", "-q", "--detach")
	g.git(api, "commit", "-q", "--allow-empty", "-m", "on no branch")
	g.remove("w2", 409, "detached")
	g.git(api, "checkout", "-q", "brave-otter")
	g.git(filepath.Join(g.shop, "api"), "worktree", "lock", api)
	g.remove("w2", 409, "locked")
	g.git(filepath.Join(g.shop, "api"), "worktree", "unlock", api)

	// What Claude Code allows in there, and what a tool installs, isn't work.
	g.write(in+"/.claude/settings.local.json", "{}")
	g.write(in+"/node_modules/x/index.js", "")
	g.remove("w2", 200, "")
	if _, err := os.Stat(made.Path); err == nil {
		t.Error("the folder is still there")
	}
	if got := strings.Join(g.calls, ","); got != "workspace.close w2" {
		t.Errorf("calls %s", got)
	}
	for _, r := range []string{"api", "web"} {
		dir := filepath.Join(g.shop, r)
		if out := g.git(dir, "worktree", "list"); strings.Contains(out, "brave-otter") {
			t.Errorf("%s still lists it\n%s", r, out)
		}
		if g.git(dir, "branch", "--list", "brave-otter") == "" {
			t.Errorf("%s lost the branch", r)
		}
	}
	if g.read(g.shop, "AGENTS.md") != "rules" || g.read(g.shop, "api", "main.go") != "api" {
		t.Error("the main folder was touched")
	}
}
