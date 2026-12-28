package swarm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

func TestGitWorkflowWorkerBranch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	db := routetest.DB(t, `CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`)
	s := New(Options{Dir: t.TempDir(), Branch: func(dir, name string) string {
		return workspaces.GeneratedBranch(t.Context(), db, dir, name)
	}})
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.git(repo, "init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.git(repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "initial"); err != nil {
		t.Fatal(err)
	}
	const id = "sw_12345678"
	if _, label, err := s.workingCopy(id, "first", repo, "share"); err != nil || label != "swarm/first" {
		t.Fatalf("default prompt: %q %v", label, err)
	}
	if _, err := db.Exec(`INSERT INTO app_settings VALUES ('default', '{"git":{"branchPrefix":"swarm/team/"}}')`); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"share", "branch"} {
		for range 2 { // New and reused working copies must give the same prompt.
			dir, label, err := s.workingCopy(id, kind, repo, kind)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := s.git(dir, "branch", "--show-current")
			if err != nil || actual != "swarm/team/swarm/"+kind+"-123456" || label != actual {
				t.Fatalf("prompt %q, branch %q: %v", label, actual, err)
			}
		}
	}
}
