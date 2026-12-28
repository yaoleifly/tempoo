package workspaces

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
)

// A workspace folder with several repositories below it (#228: NietzscheLi):
// GET /git/repos lists them, and ?repo=<path> on a /git/* route runs it in
// that one instead of the workspace folder. Go's own, so nothing with a
// repo is ever left to Node, which would run it in the workspace folder.

const (
	// repoDepth: workspace/projects/<repo> is two folders down, a group
	// folder in between makes it three.
	repoDepth = 3
	// maxNestedRepos: a folder with more is a place for projects.
	maxNestedRepos = 40
	// maxRepoDirs folders are read at most, maxRepoEntries of each, for
	// repoScanTime.
	maxRepoDirs    = 2000
	maxRepoEntries = 1000
	repoScanTime   = 2 * time.Second
)

// repoSkipped are folders of dependencies and build outputs; a checkout in
// one isn't somebody's work.
var repoSkipped = map[string]bool{
	"node_modules": true, "bower_components": true, "vendor": true, "Pods": true,
	"dist": true, "build": true, "out": true, "target": true, "DerivedData": true,
	"venv": true, "__pycache__": true, "site-packages": true,
}

// hasGit reports a repository's own folder: .git is a folder, or a file in
// a worktree and a submodule.
func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// nestedRepos is the repositories below root, as paths from it with "/", in
// order. It doesn't look inside one, nor through links, nor in the home
// folder or one above it, or the Mac's Desktop, Documents and Downloads
// (looking around there makes macOS ask).
func nestedRepos(root string) []string {
	root = filepath.Clean(root)
	if home, err := os.UserHomeDir(); err == nil {
		home = filepath.Clean(home)
		if within(root, home) {
			return nil
		}
		if runtime.GOOS == "darwin" && filepath.Dir(root) == home && slices.Contains([]string{"Desktop", "Documents", "Downloads"}, filepath.Base(root)) {
			return nil
		}
	}
	type folder struct{ dir, rel string }
	out := []string{}
	level := []folder{{root, ""}}
	read, until := 0, time.Now().Add(repoScanTime)
	for depth := 1; depth <= repoDepth && len(level) > 0; depth++ {
		var next []folder
		for _, f := range level {
			if read++; read > maxRepoDirs || len(out) >= maxNestedRepos || time.Now().After(until) {
				next = nil
				break
			}
			for _, name := range subfolders(f.dir) {
				d := folder{filepath.Join(f.dir, name), path.Join(f.rel, name)}
				if hasGit(d.dir) {
					out = append(out, d.rel)
				} else {
					next = append(next, d)
				}
			}
		}
		level = next
	}
	slices.Sort(out)
	return out[:min(len(out), maxNestedRepos)]
}

// subfolders is the folders of dir that may hold somebody's work.
func subfolders(dir string) []string {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	ents, _ := f.ReadDir(maxRepoEntries)
	var out []string
	for _, e := range ents {
		if n := e.Name(); e.IsDir() && !strings.HasPrefix(n, ".") && !repoSkipped[n] {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// askedRepo is ?repo=, "" for the workspace folder itself.
func askedRepo(r *http.Request) string {
	if !strings.Contains(r.URL.RawQuery, "repo=") {
		return ""
	}
	q, _ := url.ParseQuery(r.URL.RawQuery)
	return q.Get("repo")
}

// errRepoAnswered: inRepo has answered the request.
var errRepoAnswered = errors.New("workspaces: repo refused")

// inRepo points g at the repository ?repo= names. It must be inside the
// workspace, links followed, and a repository's own folder: git run
// anywhere else would find the one above it.
func inRepo(w http.ResponseWriter, r *http.Request, ws *workspace, g *git) error {
	repo := askedRepo(r)
	if repo == "" {
		return nil
	}
	if g.ssh != nil {
		httpx.Error(w, r, 400, "Choosing a repository isn't supported on a remote workspace")
		return errRepoAnswered
	}
	rel := filepath.FromSlash(repo)
	full, inside, unsure := containedPath(ws.Path(), rel, false, followAll)
	if unsure || !inside || !filepath.IsLocal(rel) {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return errRepoAnswered
	}
	if !hasGit(full) {
		httpx.Error(w, r, 404, "No Git repository in "+repo)
		return errRepoAnswered
	}
	g.cwd, g.gone = full, false
	return nil
}

// repoAware is a /git/* route that takes ?repo=. What it would leave to
// Node is an error with one: Node doesn't know the parameter. So is making
// or removing a worktree, which is a workspace of its own.
func repoAware(fn router.Handler) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		repo := askedRepo(r) != ""
		err := errDefer
		if !repo || r.Method == http.MethodGet || !strings.HasSuffix(r.URL.Path, "/git/worktrees") {
			err = fn(w, r, body, over)
		}
		switch {
		case errors.Is(err, errRepoAnswered):
			return nil
		case repo && errors.Is(err, errDefer):
			httpx.Error(w, r, 501, "Not supported for a repository inside the workspace")
			return nil
		}
		return err
	}
}

// gitRepos is GET /git/repos: the workspace folder itself (path "") when it
// is a repository, then the ones below it. ?changes=1 adds each one's
// branch and how many changed files it has.
func (s *Service) gitRepos(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	repos := []string{}
	root := ws.Path()
	if ws.RemoteHostID() == "" && filepath.IsAbs(root) {
		if hasGit(root) {
			repos = append(repos, "")
		}
		repos = append(repos, nestedRepos(root)...)
	}
	list := make([]any, len(repos))
	q, _ := query(r)
	changes := qtrue(q, "changes") || q.Get("changes") == "1"
	if len(repos) == 1 && repos[0] == "" {
		// Nothing to pick: the usual workspace, asked on every open.
		changes = false
	}
	var wg sync.WaitGroup
	four := make(chan struct{}, 4)
	for i, p := range repos {
		o := obj("path", p)
		list[i] = o
		if !changes {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			four <- struct{}{}
			defer func() { <-four }()
			st, err := (&git{cwd: filepath.Join(root, filepath.FromSlash(p))}).status()
			if err != nil {
				return
			}
			n := 0
			for _, k := range []string{"staged", "unstaged", "conflicted"} {
				a, _ := st.Val(k).([]any)
				n += len(a)
			}
			o.Set("branch", st.Val("branch"))
			o.Set("changes", n)
		}()
	}
	wg.Wait()
	httpx.JSON(w, r, 200, obj("repos", list))
	return nil
}
