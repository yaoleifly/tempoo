package app

import (
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// artGReposRig is the Commit tab of a workspace folder with the
// repositories repos in it, and what the server was asked.
type artGReposRig struct {
	*artGMany
	mu    sync.Mutex
	repos []api.ArtGitRepo
	calls []string // "METHOD path?repo", in order
}

// gitOf is a repository's status: its branch is its name, and it has that
// many changed files, named after it.
func gitOf(repo string, changed int) api.ArtGitStatus {
	b := strings.ReplaceAll(repo, "/", "-") + "-branch"
	st := api.ArtGitStatus{IsGitRepo: true, Branch: &b}
	for i := range changed {
		st.Unstaged = append(st.Unstaged, api.ArtGitChange{Path: b + "-" + string(rune('a'+i)) + ".txt", Status: "modified"})
	}
	return st
}

func newArtGReposRig(t *testing.T, repos ...api.ArtGitRepo) *artGReposRig {
	t.Helper()
	r := &artGReposRig{artGMany: newArtGMany(t, api.ArtGitStatus{}), repos: repos}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, op, ok := strings.Cut(q.URL.Path, "/git/")
		if !ok {
			json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		repo := q.URL.Query().Get("repo")
		r.calls = append(r.calls, q.Method+" "+op+"?"+repo)
		switch op {
		case "repos":
			json.NewEncoder(w).Encode(map[string]any{"repos": r.repos})
		case "status":
			i := slices.IndexFunc(r.repos, func(x api.ArtGitRepo) bool { return x.Path == repo })
			switch {
			case i >= 0:
				json.NewEncoder(w).Encode(gitOf(cmpOr(repo, "root"), r.repos[i].Changes))
			case repo == "":
				json.NewEncoder(w).Encode(api.ArtGitStatus{})
			default:
				w.WriteHeader(404)
				w.Write([]byte(`{"error":"No repository there"}`))
			}
		case "log":
			json.NewEncoder(w).Encode(map[string]any{"commits": []any{}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"success": true})
		}
	}))
	t.Cleanup(srv.Close)
	artPrefSet(artGReposKey, map[string]string{}) // another test's pick
	r.a.client = api.NewClient(srv.URL)
	r.s.wsPath = "/work/shop"
	return r
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (r *artGReposRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); r.frames(1) {
		if time.Now().After(end) {
			t.Fatalf("never: %s; the tab shows %q", what, r.tt.Texts())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (r *artGReposRig) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *artGReposRig) shot(t *testing.T, name string) {
	dir := os.Getenv("ALMA_SHOTS")
	if dir == "" {
		return
	}
	r.frames(30)
	os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, r.tt.Image())
}

// A folder that isn't a repository but holds some opens on the one with
// changes, and never says there is no repository.
func TestArtGitOpensARepoInside(t *testing.T) {
	r := newArtGReposRig(t, api.ArtGitRepo{Path: "api"}, api.ArtGitRepo{Path: "apps/web", Changes: 2}, api.ArtGitRepo{Path: "docs", Changes: 1})
	r.a.artSetOpen(true)
	r.until(t, "the repository with changes", func() bool {
		if r.tt.HasText("Not a git repository") {
			t.Fatal("it says there is no repository before the ones inside are known")
		}
		return r.tt.HasText("apps-web-branch-a.txt")
	})
	if !r.tt.HasText("apps/web") {
		t.Errorf("the row doesn't name the repository: %q", r.tt.Texts())
	}
	r.until(t, "the badge", func() bool { return r.s.uncommitted() == 2 })
	r.shot(t, "repos-row")

	// Another is picked in the row.
	if err := r.tt.Click("apps/web"); err != nil {
		t.Fatal(err)
	}
	r.until(t, "the list", func() bool { return r.tt.HasText("docs") && r.tt.HasText("api") })
	r.shot(t, "repos-list")
	if err := r.tt.Click("docs"); err != nil {
		t.Fatal(err)
	}
	r.until(t, "the picked one", func() bool { return r.tt.HasText("docs-branch-a.txt") })
	if r.tt.HasText("apps-web-branch-a.txt") {
		t.Error("the other repository's files are still there")
	}
	r.until(t, "its badge", func() bool { return r.s.uncommitted() == 1 })

	// What is done there is done in that repository.
	n := len(r.asked())
	r.a.artGGo(r.s, func(c *api.Client, ws string) func() {
		err := c.ArtGitStageAll(r.a.ctx, ws)
		return func() {
			if err != nil {
				t.Error(err)
			}
		}
	})
	r.until(t, "staged", func() bool {
		return slices.ContainsFunc(r.asked()[n:], func(c string) bool { return strings.HasPrefix(c, "POST ") && strings.HasSuffix(c, "?docs") })
	})

	// It is remembered for the workspace.
	var kept map[string]string
	artPrefGet(artGReposKey, &kept)
	if kept["w1"] != "docs" {
		t.Errorf("kept %v", kept)
	}
	r.s.gitRepos = nil
	if got := r.s.gitRepo("w1"); got != "docs" {
		t.Errorf("after a restart: %q", got)
	}
}

// A folder that is a repository looks as it did: no row, and its calls
// name none.
func TestArtGitPlainRepoHasNoRow(t *testing.T) {
	r := newArtGReposRig(t, api.ArtGitRepo{Path: "", Changes: 1})
	r.open(t)
	r.until(t, "the repositories", func() bool { return r.s.gitp.reposKnown })
	r.frames(3)
	if r.tt.HasText("shop") {
		t.Error("a row for a folder that is the only repository")
	}
	if !r.tt.HasText("root-branch-a.txt") {
		t.Errorf("shows %q", r.tt.Texts())
	}
	for _, c := range r.asked() {
		if !strings.HasSuffix(c, "?") {
			t.Errorf("asked %s", c)
		}
	}
}

// No repository anywhere: as before, with the button that makes one.
func TestArtGitNoRepoAnywhere(t *testing.T) {
	r := newArtGReposRig(t)
	r.a.artSetOpen(true)
	r.until(t, "the note", func() bool { return r.tt.HasText("Not a git repository") && r.tt.HasText("Initialize Repository") })
}

// One that was picked and is gone gives way to one that is there.
func TestArtGitPickedRepoIsGone(t *testing.T) {
	artPrefSet(artGReposKey, map[string]string{"w1": "gone"})
	defer artPrefSet(artGReposKey, map[string]string{})
	r := newArtGReposRig(t, api.ArtGitRepo{Path: "api", Changes: 1})
	r.a.artSetOpen(true)
	r.until(t, "the one that is there", func() bool { return r.tt.HasText("api-branch-a.txt") })
}

func TestArtGDefaultRepo(t *testing.T) {
	repos := func(p ...api.ArtGitRepo) []api.ArtGitRepo { return p }
	a, b, root := api.ArtGitRepo{Path: "a"}, api.ArtGitRepo{Path: "b", Changes: 3}, api.ArtGitRepo{}
	for _, c := range []struct {
		repos     []api.ArtGitRepo
		cur, want string
	}{
		{nil, "", ""}, {nil, "a", ""},
		{repos(a, b), "", "b"}, {repos(a, b), "a", "a"}, {repos(a), "x", "a"},
		{repos(root, a, b), "", ""}, {repos(root, a, b), "x", ""}, {repos(root, a, b), "a", "a"},
	} {
		if got := artGDefaultRepo(c.repos, c.cur); got != c.want {
			t.Errorf("%v with %q: %q, want %q", c.repos, c.cur, got, c.want)
		}
	}
}
