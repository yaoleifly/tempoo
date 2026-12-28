package workspaces

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/settings"
)

const workflowGit = "/api/workspaces/w/git/"

func workflowRepo(t *testing.T) (string, *sql.DB, *router.Registry) {
	t.Helper()
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	repo := prCheckoutRepo(t)
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	db := sessionDB(t)
	if _, err := db.Exec(`CREATE TABLE remote_hosts (id TEXT PRIMARY KEY);
		CREATE TABLE memories (id TEXT PRIMARY KEY);
		CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO workspaces (id, path, name, show_in_list, created_at, updated_at) VALUES ('w', ?, 'Repo', 1, 'c', 'u')`, repo); err != nil {
		t.Fatal(err)
	}
	r := router.New("")
	s := &Service{DB: func() *sql.DB { return db }}
	s.Register(r)
	prefs := &settings.Service{DB: s.DB, Bridge: &nodebridge.Client{Idle: func() bool { return true }}}
	r.Handle("PUT", "/api/settings", settings.Group, true, prefs.Put)
	r.Handle("GET", "/api/settings", settings.Group, false, prefs.Get)
	return repo, db, r
}

func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Fatalf("git %v: %s", args, e.Stderr)
		}
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func workflowRemote(t *testing.T, repo, name string) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), name+".git")
	gitAt(t, repo, "init", "--bare", "-b", "main", bare)
	gitAt(t, repo, "remote", "add", name, bare)
	gitAt(t, repo, "push", name, "main")
	return bare
}

func TestGitWorkflowSettings(t *testing.T) {
	_, db, r := workflowRepo(t)
	const path = "/api/settings"
	if p := gitprefs.Stored(t.Context(), db); p != (gitprefs.Prefs{}) {
		t.Fatalf("defaults: %+v", p)
	}
	routetest.Want(t, r, "PUT", path, `{"git":{"defaultRemote":"fork","defaultBaseBranch":"dev","branchPrefix":"team/","commitInstructions":"写清原因"}}`, 200)
	routetest.Want(t, r, "PUT", path, `{"git":{"pushAfterCommit":true}}`, 200)
	want := gitprefs.Prefs{Remote: "fork", BaseBranch: "dev", BranchPrefix: "team/", PushAfterCommit: true, CommitInstructions: "写清原因"}
	for _, bad := range []string{
		`{"defaultRemote":"--mirror"}`, `{"defaultBaseBranch":"main~1"}`, `{"defaultBaseBranch":"a..b"}`,
		`{"branchPrefix":"team.lock/"}`, `{"branchPrefix":"a//"}`, `{"branchPrefix":"-x"}`,
		`{"commitInstructions":"` + strings.Repeat("字", 4001) + `"}`, `{"defaultRemote":1}`, `{"pushAfterCommit":"false"}`,
		`{"defaultBaseBranch":null}`, `{"branchPrefix":[]}`, `{"commitInstructions":false}`,
		`{"branchPrefix":"a\u001fb"}`, `{"defaultRemote":"\u007f"}`, `{"defaultBaseBranch":"\u0085dev"}`, `null`, `[]`,
	} {
		routetest.Want(t, r, "PUT", path, `{"git":`+bad+`}`, 400)
	}
	if got := gitprefs.From(routetest.Obj(t, r, "GET", path, "", 200)); got != want {
		t.Fatalf("GET after partial and rejected updates: %+v", got)
	}
	if got := gitprefs.Stored(t.Context(), db); got != want {
		t.Fatalf("saved: %+v", got)
	}
	routetest.Want(t, r, "PUT", path, `{"git":{"defaultRemote":"","defaultBaseBranch":"","branchPrefix":"","pushAfterCommit":false,"commitInstructions":""}}`, 200)
	if got := gitprefs.Stored(t.Context(), db); got != (gitprefs.Prefs{}) {
		t.Fatalf("cleared: %+v", got)
	}
}

func TestGitWorkflowOldInvalidSettings(t *testing.T) {
	_, db, _ := workflowRepo(t)
	// A string in an older settings row must not become a second JSON document.
	if _, err := db.Exec(`INSERT INTO app_settings VALUES ('default', ?, 'c', 'u')`, `{"git":"{\"pushAfterCommit\":true}"}`); err != nil {
		t.Fatal(err)
	}
	if gitprefs.Stored(t.Context(), db).PushAfterCommit {
		t.Fatal("string-valued settings enabled automatic pushes")
	}
}

func TestGitWorkflowRebase(t *testing.T) {
	repo, db, r := workflowRepo(t)
	workflowRemote(t, repo, "origin")
	gitAt(t, repo, "checkout", "-b", "topic")
	for _, name := range []string{"project", "preferred", "explicit"} {
		gitAt(t, repo, "commit", "--allow-empty", "-m", name)
		gitAt(t, repo, "branch", name)
	}
	gitAt(t, repo, "reset", "--hard", "main")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"defaultBaseBranch":"preferred"}}`, 200)
	for _, c := range []struct{ project, body, want string }{
		{"project", `{}`, "project"}, {"", `{}`, "preferred"}, {"project", `{"onto":"explicit"}`, "explicit"},
	} {
		if _, err := db.Exec(`UPDATE workspaces SET auto_worktree_base_branch=? WHERE id='w'`, c.project); err != nil {
			t.Fatal(err)
		}
		routetest.Want(t, r, "POST", workflowGit+"rebase", c.body, 200)
		if gitAt(t, repo, "rev-parse", "HEAD") != gitAt(t, repo, "rev-parse", c.want) {
			t.Fatalf("rebase target: want %s", c.want)
		}
	}
}

func TestGitWorkflowWorktrees(t *testing.T) {
	repo, db, r := workflowRepo(t)
	origin := workflowRemote(t, repo, "origin")
	initial := gitAt(t, origin, "rev-parse", "main")
	gitAt(t, repo, "commit", "--allow-empty", "-m", "fork main")
	fork := workflowRemote(t, repo, "fork")
	forkMain := gitAt(t, fork, "rev-parse", "main")
	gitAt(t, repo, "commit", "--allow-empty", "-m", "release")
	gitAt(t, repo, "push", "fork", "main:release")
	release := gitAt(t, fork, "rev-parse", "release")
	gitAt(t, repo, "commit", "--allow-empty", "-m", "local only")
	head := gitAt(t, repo, "rev-parse", "HEAD")
	gitAt(t, repo, "branch", "project", initial)
	for _, c := range []struct{ remote, base, project, want string }{
		{"", "", "", initial}, {"missing", "missing", "", initial},
		{"fork", "missing", "", forkMain}, {"fork", "release", "", release},
		{"fork", "release", "project", initial}, {"fork", "release", "HEAD", head},
		{"fork", "head", "", head}, {"fork", "head", "main", forkMain},
	} {
		routetest.Want(t, r, "PUT", "/api/settings", jsonx.MarshalString(obj("git", obj("defaultRemote", c.remote, "defaultBaseBranch", c.base))), 200)
		if _, err := db.Exec(`UPDATE workspaces SET auto_worktree_base_branch=? WHERE id='w'`, c.project); err != nil {
			t.Fatal(err)
		}
		wt, err := CreateAutoWorktree(t.Context(), db, "w")
		if err != nil || wt == nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if got := gitAt(t, wt.Path, "rev-parse", "HEAD"); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestGitWorkflowBranchPrefix(t *testing.T) {
	repo, db, r := workflowRepo(t)
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"branchPrefix":"team/"}}`, 200)
	routetest.Want(t, r, "POST", workflowGit+"create-branch", `{"name":"mine"}`, 200)
	if got := gitAt(t, repo, "branch", "--show-current"); got != "mine" {
		t.Fatalf("manual name: %s", got)
	}
	wt, err := CreateAutoWorktree(t.Context(), db, "w")
	if err != nil || wt == nil {
		t.Fatal(err)
	}
	if wt.Branch != "team/"+filepath.Base(wt.Path) || gitAt(t, wt.Path, "branch", "--show-current") != wt.Branch {
		t.Fatalf("generated branch: %+v", wt)
	}
	if _, err := RenameAutoWorktree(t.Context(), db, wt.ID, wt.Path, wt.Branch, "team/fix", wt.ParentName); err != nil {
		t.Fatal(err)
	}
	if got := gitAt(t, wt.Path, "branch", "--show-current"); got != "team/fix" {
		t.Fatalf("rename: %s", got)
	}
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"branchPrefix":"mine/sub/"}}`, 200)
	if got := GeneratedBranch(t.Context(), db, repo, "swarm/task"); got != "swarm/task" {
		t.Fatalf("branch under an existing ref: %s", got)
	}
}

func workflowCommit(t *testing.T, repo string, r *router.Registry) *jsonx.Object {
	t.Helper()
	return commitBody(t, repo, r, `{"message":"change","usePushAfterCommitSetting":true}`)
}

func commitBody(t *testing.T, repo string, r *router.Registry, body string) *jsonx.Object {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "change"), []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "add", "change")
	result := routetest.Obj(t, r, "POST", workflowGit+"commit", body, 200)
	if result.Val("hash") != gitAt(t, repo, "rev-parse", "HEAD") || result.Val("message") != "change" {
		t.Fatalf("commit: %s", jsonx.MarshalString(result))
	}
	return result
}

func TestGitWorkflowCommitNeedsOptIn(t *testing.T) {
	for _, body := range []string{
		`{"message":"change"}`,
		`{"message":"change","usePushAfterCommitSetting":false}`,
		`{"message":"change","usePushAfterCommitSetting":"true"}`,
		`{"message":"change","usePushAfterCommitSetting":1}`,
	} {
		repo, _, r := workflowRepo(t)
		bare := workflowRemote(t, repo, "origin")
		before := gitAt(t, bare, "rev-parse", "main")
		routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true}}`, 200)
		result := commitBody(t, repo, r, body)
		if result.Has("pushed") || result.Has("pushError") || gitAt(t, bare, "rev-parse", "main") != before {
			t.Errorf("unexpected push for %s", body)
		}
	}
}

func TestGitWorkflowChangedBranch(t *testing.T) {
	repo, _, r := workflowRepo(t)
	bare := workflowRemote(t, repo, "origin")
	before := gitAt(t, bare, "rev-parse", "main")
	gitAt(t, repo, "branch", "other")
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-commit"), []byte("#!/bin/sh\ngit checkout -q other\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true}}`, 200)
	if err := os.WriteFile(filepath.Join(repo, "change"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "add", "change")
	result := routetest.Obj(t, r, "POST", workflowGit+"commit", `{"message":"change","usePushAfterCommitSetting":true}`, 200)
	if gitAt(t, repo, "branch", "--show-current") != "other" || result.Val("hash") != gitAt(t, repo, "rev-parse", "main") || result.Val("pushed") != false || !result.Has("pushError") {
		t.Fatalf("branch changed: %s", jsonx.MarshalString(result))
	}
	if gitAt(t, bare, "show-ref", "--heads") != before+" refs/heads/main" {
		t.Fatal("published after checkout")
	}
}

func TestGitWorkflowCommitDefaultOff(t *testing.T) {
	repo, _, r := workflowRepo(t)
	bare := workflowRemote(t, repo, "origin")
	before := gitAt(t, repo, "rev-parse", "HEAD")
	result := workflowCommit(t, repo, r)
	if result.Has("pushed") || result.Has("pushError") || gitAt(t, bare, "rev-parse", "main") != before {
		t.Fatal("pushed without opt-in")
	}
}

func TestGitWorkflowCommitNoRemote(t *testing.T) {
	repo, _, r := workflowRepo(t)
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true}}`, 200)
	result := workflowCommit(t, repo, r)
	if result.Val("pushed") != false || result.Has("pushError") {
		t.Fatalf("expected a skipped push: %s", jsonx.MarshalString(result))
	}
}

func TestGitWorkflowCommit(t *testing.T) {
	repo, _, r := workflowRepo(t)
	bare := filepath.Join(t.TempDir(), "bare repo.git")
	gitAt(t, repo, "init", "--bare", "-b", "main", bare)
	gitAt(t, repo, "remote", "add", "fork", bare)
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true,"defaultRemote":"missing"}}`, 200)
	result := workflowCommit(t, repo, r)
	if result.Val("pushed") != true || result.Has("pushError") || gitAt(t, bare, "rev-parse", "main") != result.Val("hash") {
		t.Fatalf("commit not published: %s", jsonx.MarshalString(result))
	}
	if got := gitAt(t, repo, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "fork/main" {
		t.Fatalf("upstream: %s", got)
	}
}

func TestGitWorkflowPushRemote(t *testing.T) {
	repo, _, r := workflowRepo(t)
	origin := workflowRemote(t, repo, "origin")
	fork := workflowRemote(t, repo, "fork")
	before := gitAt(t, repo, "rev-parse", "HEAD")
	gitAt(t, repo, "config", "remote.pushDefault", "origin")
	gitAt(t, repo, "config", "branch.main.pushRemote", "fork")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true,"defaultRemote":"origin"}}`, 200)
	result := workflowCommit(t, repo, r)
	if gitAt(t, fork, "rev-parse", "main") != result.Val("hash") || gitAt(t, origin, "rev-parse", "main") != before {
		t.Fatal("branch.pushRemote did not win")
	}
	routetest.Want(t, r, "POST", workflowGit+"push", `{"remote":"origin","branch":"main"}`, 200)
	if gitAt(t, origin, "rev-parse", "main") != result.Val("hash") {
		t.Fatal("explicit push target did not win")
	}
}

// "Push and set upstream" sets it on the remote the repository's own Git
// settings push to as well. Other pushes there leave the upstream alone.
func TestGitWorkflowSetUpstream(t *testing.T) {
	for _, key := range []string{"remote.pushDefault", "branch.main.pushRemote"} {
		t.Run(key, func(t *testing.T) {
			repo, _, r := workflowRepo(t)
			workflowRemote(t, repo, "origin")
			fork := workflowRemote(t, repo, "fork")
			gitAt(t, repo, "config", key, "fork")
			upstream := func() string {
				return gitAt(t, repo, "for-each-ref", "--format=%(upstream:short)", "refs/heads/main")
			}
			routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true,"defaultRemote":"origin"}}`, 200)
			result := workflowCommit(t, repo, r)
			routetest.Want(t, r, "POST", workflowGit+"push", `{"setUpstream":false}`, 200)
			if got := upstream(); result.Val("pushed") != true || got != "" {
				t.Fatalf("a push that sets no upstream set %q: %s", got, jsonx.MarshalString(result))
			}
			routetest.Want(t, r, "POST", workflowGit+"push", `{"setUpstream":true}`, 200)
			if got := upstream(); got != "fork/main" || gitAt(t, fork, "rev-parse", "main") != result.Val("hash") {
				t.Errorf("upstream %q, want fork/main", got)
			}
		})
	}
}

// The panel takes an upstream with 0 commits ahead for a finished push, so an
// upstream deleted on the remote and pruned here must not look like one.
func TestGitWorkflowPrunedUpstream(t *testing.T) {
	repo, _, r := workflowRepo(t)
	bare := workflowRemote(t, repo, "origin")
	gitAt(t, repo, "checkout", "-qb", "topic")
	gitAt(t, repo, "push", "-u", "origin", "topic")
	workflowCommit(t, repo, r)
	gitAt(t, bare, "branch", "-D", "topic")
	gitAt(t, repo, "fetch", "--prune", "origin")
	status := func() string {
		st := routetest.Obj(t, r, "GET", workflowGit+"status", "", 200)
		return jsonx.MarshalString(obj("branch", st.Val("branch"), "upstream", st.Val("upstream"), "ahead", st.Val("ahead")))
	}
	if got := status(); got != `{"branch":"topic","upstream":null,"ahead":0}` {
		t.Errorf("pruned: %s", got)
	}
	gitAt(t, repo, "push", "origin", "topic")
	if got := status(); got != `{"branch":"topic","upstream":"origin/topic","ahead":0}` {
		t.Errorf("pushed from a terminal: %s", got)
	}
	// A clone of an empty repository can pull before its first commit.
	gitAt(t, repo, "symbolic-ref", "HEAD", "refs/heads/new")
	gitAt(t, repo, "config", "branch.new.remote", "origin")
	gitAt(t, repo, "config", "branch.new.merge", "refs/heads/main")
	if got := status(); got != `{"branch":"new","upstream":"origin/main","ahead":0}` {
		t.Errorf("no commits yet: %s", got)
	}
}

// The panel counts commits against the remote Push takes the branch to, not
// the setting's when the branch has its own.
func TestGitWorkflowStatusRemote(t *testing.T) {
	repo, _, r := workflowRepo(t)
	workflowRemote(t, repo, "origin")
	workflowRemote(t, repo, "upstream")
	gitAt(t, repo, "branch", "--set-upstream-to=origin/main", "main")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true,"defaultRemote":"upstream"}}`, 200)
	if result := workflowCommit(t, repo, r); result.Val("pushed") != true {
		t.Fatalf("push: %s", jsonx.MarshalString(result))
	}
	st := routetest.Obj(t, r, "GET", workflowGit+"status", "", 200)
	if got := jsonx.MarshalString(obj("upstream", st.Val("upstream"), "ahead", st.Val("ahead"))); got != `{"upstream":"origin/main","ahead":0}` {
		t.Errorf("status after the push: %s", got)
	}
}

// The branch's own Git settings win over Alma's, in the order git push takes
// them, and only those of this very branch count.
func TestGitWorkflowBranchRemoteOrder(t *testing.T) {
	repo, db, r := workflowRepo(t)
	workflowRemote(t, repo, "origin")
	workflowRemote(t, repo, "fork")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"defaultRemote":"fork"}}`, 200)
	const name = "Fix.a+(b)|{c}$]界"
	key := "branch." + name
	for _, other := range []string{"fix.a+(b)|{c}$]界", "FixXa+(b)|{c}$]界", "Fix.a", name + ".merge"} {
		gitAt(t, repo, "config", "branch."+other+".pushRemote", "other")
	}
	for _, step := range []struct {
		config []string
		want   string
	}{
		{nil, "fork"},
		{[]string{key + ".remote", "origin"}, "fork"},
		{[]string{key + ".merge", "refs/heads/main"}, "fork"}, // a worktree's base
		{[]string{key + ".merge", "refs/heads/" + name}, "origin"},
		{[]string{key + ".remote", "."}, "fork"},
		{[]string{"remote.pushDefault", "mine"}, "mine"},
		{[]string{"--add", key + ".pushRemote", "first"}, "first"},
		{[]string{"--add", key + ".pushRemote", " last "}, "last"},
		{[]string{"--add", key + ".pushRemote", ""}, "mine"},
	} {
		if step.config != nil {
			gitAt(t, repo, append([]string{"config"}, step.config...)...)
		}
		if got, err := prRemote(t.Context(), db, repo, name); err != nil || got != step.want {
			t.Errorf("after %q: %q %v, want %q", step.config, got, err, step.want)
		}
	}
	// A setting that could not be read must not send the branch elsewhere.
	if err := os.WriteFile(filepath.Join(repo, ".git", "config.bad"), []byte("[broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, repo, "config", "include.path", "config.bad")
	if got, err := (&git{cwd: repo}).pushRemote("refs/heads/" + name); err == nil {
		t.Errorf("unreadable settings gave %q", got)
	}
}

// The Git panel asks for the status every five seconds.
func TestGitWorkflowStatusReadsConfigOnce(t *testing.T) {
	repo, _, r := workflowRepo(t)
	workflowRemote(t, repo, "origin")
	gitAt(t, repo, "branch", "--set-upstream-to=origin/main", "main")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"defaultRemote":"origin"}}`, 200)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	routetest.Want(t, r, "GET", workflowGit+"status", "", 200)
	b, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	all, config := 0, 0
	for line := range strings.Lines(string(b)) {
		if strings.Contains(line, `"event":"start"`) {
			all++
			if strings.Contains(line, `"config",`) {
				config++
			}
		}
	}
	t.Logf("%d git processes, %d of them git config", all, config)
	if config != 1 {
		t.Errorf("%d git config processes, want 1", config)
	}
}

// A branch that could not be read is a failed push, which can be tried
// again, not a branch that changed.
func TestGitWorkflowUnreadBranch(t *testing.T) {
	repo, _, _ := workflowRepo(t)
	workflowRemote(t, repo, "origin")
	g := &git{cwd: repo, deadline: time.Now().Add(-time.Second)}
	if ref, err := g.currentBranchRef(); err == nil {
		t.Fatalf("read %q past the deadline", ref)
	}
	for _, lookup := range []error{nil, os.ErrDeadlineExceeded} {
		commit := obj()
		g.pushCommit(commit, "refs/heads/main", lookup)
		if msg, _ := commit.Val("pushError").(string); !strings.Contains(msg, "failed") {
			t.Errorf("pushError %q", msg)
		}
	}
	gitAt(t, repo, "checkout", "-q", "--detach")
	if ref, err := (&git{cwd: repo}).currentBranchRef(); ref != "" || err != nil {
		t.Errorf("detached: %q %v", ref, err)
	}
}

// Create PR publishes the branch where Push does, and shows no credentials.
func TestGitWorkflowPullRequest(t *testing.T) {
	repo, db, r := workflowRepo(t)
	origin := workflowRemote(t, repo, "origin")
	upstream := workflowRemote(t, repo, "upstream")
	gitAt(t, repo, "config", "remote.pushDefault", "origin")
	gitAt(t, repo, "checkout", "-q", "-b", "topic")
	gitAt(t, repo, "commit", "-q", "--allow-empty", "-m", "topic")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"defaultRemote":"upstream"}}`, 200)
	if _, err := db.Exec(`UPDATE workspaces SET is_worktree = 1, worktree_branch = 'topic' WHERE id = 'w'`); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(origin, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho https://user:pw@example.invalid >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := routetest.Obj(t, r, "POST", "/api/workspaces/w/github/pr", `{"title":"T"}`, 500)
	if msg, _ := o.Val("error").(string); !strings.Contains(msg, "https://example.invalid") || strings.Contains(msg, "user:") {
		t.Errorf("refused: %q", msg)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	g309Tool(t, bin, "gh")
	t.Setenv("ALMA_G309_FAKE", filepath.Join(t.TempDir(), "calls"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	routetest.Obj(t, r, "POST", "/api/workspaces/w/github/pr", `{"title":"T"}`, 200)
	if gitAt(t, origin, "rev-parse", "topic") != gitAt(t, repo, "rev-parse", "topic") || gitAt(t, upstream, "branch", "--list", "topic") != "" {
		t.Error("the branch did not go where Push takes it")
	}
}

func TestGitWorkflowRetry(t *testing.T) {
	for _, branch := range []string{"main", "topic"} {
		t.Run(branch, func(t *testing.T) {
			repo, _, r := workflowRepo(t)
			origin := workflowRemote(t, repo, "origin")
			fork := workflowRemote(t, repo, "fork")
			before := gitAt(t, repo, "rev-parse", "HEAD")
			dest := origin
			gitAt(t, repo, "branch", "--set-upstream-to=origin/main", "main")
			gitAt(t, repo, "config", "push.default", "upstream")
			if branch == "topic" {
				gitAt(t, repo, "checkout", "-b", branch, "--track", "origin/main")
				dest = fork
			}
			gitAt(t, dest, "config", "receive.hideRefs", "refs/heads/"+branch)
			if err := os.WriteFile(filepath.Join(dest, "hooks", "pre-receive"), []byte("#!/bin/sh\necho https://user:secret@example.invalid >&2\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"defaultRemote":"fork","pushAfterCommit":true}}`, 200)
			result := workflowCommit(t, repo, r)
			msg, _ := result.Val("pushError").(string)
			if result.Val("pushed") != false || msg == "" || strings.Contains(msg, "example.invalid") || gitAt(t, dest, "rev-parse", "main") != before {
				t.Fatalf("rejection: %s", jsonx.MarshalString(result))
			}
			retry := routetest.Obj(t, r, "POST", workflowGit+"push", `{}`, 500)
			if msg, _ := retry.Val("error").(string); !strings.Contains(msg, "https://example.invalid") || strings.Contains(msg, "user:") {
				t.Fatal("retry did not strip URL credentials")
			}
			gitAt(t, dest, "config", "--unset", "receive.hideRefs")
			routetest.Want(t, r, "POST", workflowGit+"push", `{}`, 200)
			if gitAt(t, dest, "rev-parse", branch) != result.Val("hash") || gitAt(t, repo, "rev-list", "--count", "HEAD") != "2" {
				t.Fatal("retry must publish the existing commit")
			}
			if gitAt(t, fork, "rev-parse", "main") != before || (branch == "topic" && gitAt(t, origin, "rev-parse", "main") != before) {
				t.Fatal("push updated the wrong main")
			}
		})
	}
}

func TestGitWorkflowPushSafety(t *testing.T) {
	repo, _, r := workflowRepo(t)
	bare := workflowRemote(t, repo, "origin")
	gitAt(t, repo, "commit", "--allow-empty", "-m", "remote change")
	gitAt(t, repo, "push", "origin", "main")
	remoteHead := gitAt(t, bare, "rev-parse", "main")
	gitAt(t, repo, "reset", "--hard", "HEAD~1")
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"pushAfterCommit":true}}`, 200)
	result := workflowCommit(t, repo, r)
	if result.Val("pushed") != false || !result.Has("pushError") {
		t.Fatal("non-fast-forward push succeeded")
	}
	for _, body := range []string{`{}`, `{"remote":"--force"}`, `{"remote":"origin","branch":"+main:main"}`} {
		w, err := routetest.Do(t, r, "POST", workflowGit+"push", body)
		if err != nil || w.Code < 400 || gitAt(t, bare, "rev-parse", "main") != remoteHead {
			t.Fatalf("unsafe push %s: %d %v", body, w.Code, err)
		}
	}
}

func TestGitWorkflowPushTimeout(t *testing.T) {
	repo, _, _ := workflowRepo(t)
	bare := workflowRemote(t, repo, "origin")
	gitAt(t, repo, "commit", "--allow-empty", "-m", "local")
	if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte("#!/bin/sh\nsleep 3\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := (&git{cwd: repo}).runTimeout(300*time.Millisecond, "push", "origin", "main")
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 2*time.Second {
		t.Fatalf("push took %v: %v", time.Since(start), err)
	}
}

func TestGitWorkflowCommitInstructions(t *testing.T) {
	_, db, r := workflowRepo(t)
	base := commitMessageInstructions("zh")
	if got := withCommitInstructions(base, gitprefs.Stored(t.Context(), db).CommitInstructions); got != base {
		t.Fatal("default instructions changed")
	}
	routetest.Want(t, r, "PUT", "/api/settings", `{"git":{"commitInstructions":"  Include the issue number.  "}}`, 200)
	got := withCommitInstructions(base, gitprefs.Stored(t.Context(), db).CommitInstructions)
	if !strings.HasPrefix(got, base) || !strings.HasSuffix(got, "\nInclude the issue number.") {
		t.Fatalf("instructions: %q", got)
	}
}
