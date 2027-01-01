package autopilot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	if _, err := gitRun(ctx, dir, "init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitRun(ctx, dir, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitRun(ctx, dir, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "check_test.go"), []byte("package main\n"), 0o644)
	if _, err := gitRun(ctx, dir, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitRun(ctx, dir, "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGitScopeArchiveResetAndDiff(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	base, err := HeadCommit(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	// Touch frozen test file -> scope guard catches it.
	_ = os.WriteFile(filepath.Join(dir, "check_test.go"), []byte("package main // hacked\n"), 0o644)
	_, viols, err := CheckScope(ctx, dir, base, nil, DefaultFrozenPaths())
	if err != nil || len(viols) != 1 {
		t.Fatalf("expected 1 violation, got %v (err=%v)", viols, err)
	}
	_ = ResetToKept(ctx, dir, base, nil)

	// Touch mutable app.txt -> snapshot commit -> archive ref -> reset -> diff still readable!
	_ = os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v2 experiment\n"), 0o644)
	oid, ds, changed, err := SnapshotCommit(ctx, dir, base, "attempt 1")
	if err != nil || !changed || ds.Files != 1 {
		t.Fatalf("snapshot: oid=%s ds=%+v changed=%v err=%v", oid, ds, changed, err)
	}
	ref, err := ArchiveRef(ctx, dir, "c_test1", 1, oid)
	if err != nil || ref == "" {
		t.Fatalf("archive ref: ref=%s err=%v", ref, err)
	}
	if err := ResetToKept(ctx, dir, base, nil); err != nil {
		t.Fatal(err)
	}
	afterReset, _ := os.ReadFile(filepath.Join(dir, "app.txt"))
	if string(afterReset) != "v1\n" {
		t.Fatalf("reset failed: %q", string(afterReset))
	}
	// Undone attempt is STILL diffable via its archived ref!
	diff, err := AttemptDiff(ctx, dir, base, ref, 16384)
	if err != nil || !strings.Contains(diff, "+v2 experiment") {
		t.Fatalf("expected undone diff to remain readable: err=%v diff=%s", err, diff)
	}
	// Prune removes the archived ref.
	if err := PruneAttemptRefs(ctx, dir, "c_test1"); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeBootstrapSymlinks(t *testing.T) {
	repo := initTestRepo(t)
	wt := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".venv"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".env.local"), []byte("FOO=bar\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, ".alma"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".alma", "worktree.json"), []byte(`{"symlinks":[".venv","../escape"],"copies":[".env.local"]}`), 0o644)

	cfg, err := LoadWorktreeConfig(repo)
	if err != nil || cfg == nil {
		t.Fatalf("load cfg: %+v err=%v", cfg, err)
	}
	if len(cfg.Symlinks) != 1 || cfg.Symlinks[0] != ".venv" {
		t.Fatalf("traversal symlink not filtered: %+v", cfg.Symlinks)
	}
	if err := ApplyWorktreeBootstrap(repo, wt, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(wt, ".venv")); err != nil {
		t.Fatalf("expected symlink .venv in wt: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(wt, ".env.local")); err != nil || string(raw) != "FOO=bar\n" {
		t.Fatalf("expected copied .env.local: %q err=%v", string(raw), err)
	}
}
