package workspaces

import (
	"database/sql"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// nestRig is a workspace folder without .git holding projects/{api,web},
// tool and a few folders that don't count, and one that is a repository
// with another inside.
func nestRig(t *testing.T) (r *router.Registry, plain, main string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	cfg := filepath.Join(home, "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = t\n\temail = t@example.com\n[init]\n\tdefaultBranch = main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	plain, main = filepath.Join(root, "work"), filepath.Join(root, "mono")
	repo := func(dir string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, d := range []string{"projects/api", "projects/api/inner", "projects/web", "tool", "node_modules/dep", ".cache/x", "dist/y", "a/b/deep", "a/b/c/deeper"} {
		repo(filepath.Join(plain, filepath.FromSlash(d)))
	}
	repo(filepath.Join(root, "outside"))
	repo(main)
	repo(filepath.Join(main, "sub"))
	for _, f := range []string{"projects/web/a.txt", "projects/web/b.txt"} {
		if err := os.WriteFile(filepath.Join(plain, filepath.FromSlash(f)), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db := prCheckoutDB(t)
	if _, err := db.Exec(`CREATE TABLE remote_hosts (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for id, p := range map[string]string{"w": plain, "m": main, "h": home, "gone": filepath.Join(root, "gone")} {
		if _, err := db.Exec(`INSERT INTO workspaces (id, path, name, show_in_list, is_worktree, created_at, updated_at) VALUES (?, ?, 'p', 1, 0, '2026-01-01', '2026-01-01')`, id, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workspaces (id, path, name, show_in_list, is_worktree, remote_host_id, created_at, updated_at) VALUES ('far', '/srv', 'p', 1, 0, 'host', '2026-01-01', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: func() *sql.DB { return db }}
	r = router.New("")
	s.Register(r)
	return r, plain, main
}

func TestNestedReposAreListed(t *testing.T) {
	r, _, _ := nestRig(t)
	for _, c := range []struct{ ws, want string }{
		{"w/git/repos", `{"repos":[{"path":"a/b/deep"},{"path":"projects/api"},{"path":"projects/web"},{"path":"tool"}]}`},
		{"m/git/repos", `{"repos":[{"path":""},{"path":"sub"}]}`},
		{"h/git/repos", `{"repos":[]}`},
		{"far/git/repos", `{"repos":[]}`},
		{"gone/git/repos", `{"repos":[]}`},
	} {
		if got := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/workspaces/"+c.ws, "", 200)); got != c.want {
			t.Errorf("%s: %s, want %s", c.ws, got, c.want)
		}
	}
	got := jsonx.MarshalString(routetest.Obj(t, r, http.MethodGet, "/api/workspaces/w/git/repos?changes=1", "", 200))
	if !strings.Contains(got, `{"path":"projects/web","branch":"main","changes":2}`) || !strings.Contains(got, `{"path":"tool","branch":"main","changes":0}`) {
		t.Errorf("changes: %s", got)
	}
}

func TestNestedRepoRunsInItsFolder(t *testing.T) {
	r, plain, _ := nestRig(t)
	at := func(route, repo string) string {
		return "/api/workspaces/w/git/" + route + "?repo=" + url.QueryEscape(repo)
	}
	// Without one, as before: the folder is no repository.
	if o := routetest.Obj(t, r, http.MethodGet, "/api/workspaces/w/git/status", "", 200); o.Val("isGitRepo") != false {
		t.Fatalf("root: %s", jsonx.MarshalString(o))
	}
	o := routetest.Obj(t, r, http.MethodGet, at("status", "projects/web"), "", 200)
	if u, _ := o.Val("unstaged").([]any); o.Val("isGitRepo") != true || len(u) != 2 {
		t.Fatalf("web: %s", jsonx.MarshalString(o))
	}
	routetest.Obj(t, r, http.MethodPost, at("stage", "projects/web"), `{"paths":["a.txt"]}`, 200)
	routetest.Obj(t, r, http.MethodPost, at("commit", "projects/web"), `{"message":"one"}`, 200)
	log := routetest.Obj(t, r, http.MethodGet, at("log", "projects/web")+"&limit=5", "", 200)
	if c, _ := log.Val("commits").([]any); len(c) != 1 {
		t.Fatalf("log: %s", jsonx.MarshalString(log))
	}
	if out, _ := exec.Command("git", "-C", filepath.Join(plain, "projects", "api"), "rev-list", "--all").Output(); len(out) != 0 {
		t.Fatalf("the other repository got a commit: %s", out)
	}
}

func TestNestedRepoStaysInTheWorkspace(t *testing.T) {
	r, plain, _ := nestRig(t)
	repos := map[string]int{
		"../outside": 403, "projects/../../outside": 403, "projects": 404, "nothing/here": 404, "projects/web/a.txt": 404,
		filepath.ToSlash(filepath.Join(filepath.Dir(plain), "outside")): 403,
	}
	if runtime.GOOS == "windows" {
		delete(repos, filepath.ToSlash(filepath.Join(filepath.Dir(plain), "outside")))
	} else {
		if err := os.Symlink(filepath.Join(filepath.Dir(plain), "outside"), filepath.Join(plain, "link")); err != nil {
			t.Fatal(err)
		}
		repos["link"] = 403
	}
	for repo, status := range repos {
		for _, c := range [][2]string{{http.MethodGet, "status"}, {http.MethodPost, "stage-all"}, {http.MethodGet, "branches"}} {
			routetest.Want(t, r, c[0], "/api/workspaces/w/git/"+c[1]+"?repo="+url.QueryEscape(repo), "", status)
		}
	}
	// Never Node's, which would do it in the workspace folder.
	routetest.Want(t, r, http.MethodPost, "/api/workspaces/w/git/worktrees?repo=tool", `{"branch":"x"}`, 501)
	routetest.Want(t, r, http.MethodGet, "/api/workspaces/far/git/status?repo=tool", "", 501)
}
