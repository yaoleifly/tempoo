package autopilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// gitRun executes git inside dir with non-interactive env guards.
func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=true",
		"SSH_ASKPASS=true",
		"GCM_INTERACTIVE=never",
	)
	setProcGroup(cmd)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return out.String(), nil
}

// HeadCommit returns the current HEAD commit hash in dir.
func HeadCommit(ctx context.Context, dir string) (string, error) {
	out, err := gitRun(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// RepoRoot returns the git top-level directory for dir.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := gitRun(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CheckScope inspects uncommitted + committed changes since baseCommit against MutablePaths & FrozenPaths.
func CheckScope(ctx context.Context, dir, baseCommit string, mutable, frozen []string) (changed []string, violations []string, err error) {
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.ToSlash(strings.TrimSpace(p))
		if p != "" && !seen[p] {
			seen[p] = true
			changed = append(changed, p)
		}
	}
	if baseCommit != "" {
		if out, derr := gitRun(ctx, dir, "diff", "--name-only", baseCommit); derr == nil {
			for _, line := range strings.Split(out, "\n") {
				add(line)
			}
		}
	}
	st, err := gitRun(ctx, dir, "status", "--porcelain", "-uall")
	if err != nil {
		return nil, nil, err
	}
	for _, line := range strings.Split(st, "\n") {
		if len(line) < 4 {
			continue
		}
		pathPart := strings.TrimSpace(line[3:])
		// Rename format: old -> new
		if _, after, ok := strings.Cut(pathPart, " -> "); ok {
			pathPart = after
		}
		pathPart = strings.Trim(pathPart, `"`)
		if pathPart == ".alma-worktree" {
			continue
		}
		add(pathPart)
	}
	return changed, CheckPathsAgainstScope(changed, mutable, frozen), nil
}

// DiffStatBetween returns file/insertion/deletion counts between baseCommit and headCommit.
func DiffStatBetween(ctx context.Context, dir, baseCommit, headCommit string) DiffStat {
	args := []string{"diff", "--numstat"}
	if baseCommit != "" && headCommit != "" {
		args = append(args, baseCommit, headCommit)
	} else if baseCommit != "" {
		args = append(args, baseCommit)
	}
	out, err := gitRun(ctx, dir, args...)
	if err != nil {
		return DiffStat{}
	}
	var ds DiffStat
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		ds.Files++
		if ins, err := strconv.Atoi(fields[0]); err == nil {
			ds.Insertions += ins
		}
		if del, err := strconv.Atoi(fields[1]); err == nil {
			ds.Deletions += del
		}
	}
	return ds
}

// SnapshotCommit stages any uncommitted changes in dir and creates a commit (or uses
// the already-advanced HEAD if the agent committed directly since baseCommit).
func SnapshotCommit(ctx context.Context, dir, baseCommit, message string) (oid string, diff DiffStat, hasChanges bool, err error) {
	st, err := gitRun(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", DiffStat{}, false, err
	}
	dirty := false
	for _, l := range strings.Split(st, "\n") {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasSuffix(t, ".alma-worktree") {
			dirty = true
			break
		}
	}
	if dirty {
		if _, err := gitRun(ctx, dir, "add", "-A"); err != nil {
			return "", DiffStat{}, false, err
		}
		// Never commit Alma's internal worktree marker.
		_, _ = gitRun(ctx, dir, "reset", "HEAD", "--", ".alma-worktree")
		if strings.TrimSpace(message) == "" {
			message = "autopilot attempt"
		}
		if _, err := gitRun(ctx, dir, "-c", "user.name=Alma Autopilot", "-c", "user.email=autopilot@alma.local", "commit", "--no-verify", "-m", message); err != nil {
			// Nothing staged after unstaging marker.
			if !strings.Contains(err.Error(), "nothing to commit") {
				return "", DiffStat{}, false, err
			}
		}
	}
	oid, err = HeadCommit(ctx, dir)
	if err != nil {
		return "", DiffStat{}, false, err
	}
	if baseCommit != "" && oid == baseCommit {
		return oid, DiffStat{}, false, nil
	}
	return oid, DiffStatBetween(ctx, dir, baseCommit, oid), true, nil
}

// ArchiveRef pins an attempt commit OID under refs/alma/attempts/<cardID>/<seq>
// so even undone/crashed attempts remain diffable without cluttering `git branch`.
func ArchiveRef(ctx context.Context, dir, cardID string, seq int, oid string) (string, error) {
	if oid == "" || cardID == "" || seq <= 0 {
		return "", nil
	}
	ref := fmt.Sprintf("refs/alma/attempts/%s/%d", sanitizeRefPart(cardID), seq)
	if _, err := gitRun(ctx, dir, "update-ref", ref, oid); err != nil {
		return "", err
	}
	return ref, nil
}

// PruneAttemptRefs removes archived attempt refs for a deleted/landed card.
func PruneAttemptRefs(ctx context.Context, dir, cardID string) error {
	prefix := fmt.Sprintf("refs/alma/attempts/%s/", sanitizeRefPart(cardID))
	out, err := gitRun(ctx, dir, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	for _, ref := range strings.Split(out, "\n") {
		ref = strings.TrimSpace(ref)
		if ref != "" {
			_, _ = gitRun(ctx, dir, "update-ref", "-d", ref)
		}
	}
	return nil
}

// ResetToKept cleanly reverts dir to oid while preserving .alma-worktree and configured symlinks.
func ResetToKept(ctx context.Context, dir, oid string, preservePaths []string) error {
	if oid == "" {
		return errors.New("reset target commit is empty")
	}
	if _, err := gitRun(ctx, dir, "reset", "--hard", oid); err != nil {
		return err
	}
	args := []string{"clean", "-fd", "-e", ".alma-worktree"}
	for _, p := range preservePaths {
		if t := strings.TrimSpace(p); t != "" {
			args = append(args, "-e", t)
		}
	}
	_, err := gitRun(ctx, dir, args...)
	return err
}

// AttemptDiff returns the unified git diff for an archived attempt ref or commit OID.
func AttemptDiff(ctx context.Context, dir, parentOID, targetRef string, maxBytes int) (string, error) {
	if targetRef == "" {
		return "", errors.New("attempt has no recorded commit")
	}
	if maxBytes <= 0 {
		maxBytes = MaxDiffBytes
	}
	var out string
	var err error
	if parentOID != "" {
		out, err = gitRun(ctx, dir, "diff", "--stat", "--patch", parentOID, targetRef)
	} else {
		out, err = gitRun(ctx, dir, "show", "--stat", "--patch", targetRef)
	}
	if err != nil {
		return "", err
	}
	if len(out) > maxBytes {
		return out[:maxBytes] + "\n... (diff truncated)\n", nil
	}
	return out, nil
}

// LandBranch lands a winning track branch onto the main repo via merge, cherry-pick, or PR.
func LandBranch(ctx context.Context, repoRoot, branch, baseCommit, strategy string) (result string, err error) {
	if repoRoot == "" || branch == "" {
		return "", errors.New("repo root and branch are required to land")
	}
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "", "merge":
		out, err := gitRun(ctx, repoRoot, "merge", "--no-ff", branch, "-m", "Merge Alma Autopilot branch "+branch)
		if err != nil {
			_, _ = gitRun(ctx, repoRoot, "merge", "--abort")
			return "", err
		}
		head, _ := HeadCommit(ctx, repoRoot)
		if head != "" {
			return head, nil
		}
		return strings.TrimSpace(out), nil

	case "cherry-pick":
		rng := branch
		if baseCommit != "" {
			rng = baseCommit + ".." + branch
		}
		if _, err := gitRun(ctx, repoRoot, "cherry-pick", rng); err != nil {
			_, _ = gitRun(ctx, repoRoot, "cherry-pick", "--abort")
			return "", err
		}
		return HeadCommit(ctx, repoRoot)

	case "pr":
		if _, err := gitRun(ctx, repoRoot, "push", "-u", "origin", branch); err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, "gh", "pr", "create", "--head", branch, "--fill")
		cmd.Dir = repoRoot
		setProcGroup(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("gh pr create: %s", strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	return "", fmt.Errorf("unknown land strategy %q (use merge, cherry-pick, or pr)", strategy)
}

// ApplyWorktreeBootstrap applies symlinks and file copies from .alma/worktree.json into wtDir.
func ApplyWorktreeBootstrap(repoRoot, wtDir string, cfg *WorktreeConfig) error {
	if cfg == nil || repoRoot == "" || wtDir == "" {
		return nil
	}
	for _, rel := range cfg.Symlinks {
		src := filepath.Join(repoRoot, rel)
		dst := filepath.Join(wtDir, rel)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(src, dst); err != nil {
			return err
		}
	}
	for _, rel := range cfg.Copies {
		src := filepath.Join(repoRoot, rel)
		dst := filepath.Join(wtDir, rel)
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := copyFile(src, dst, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func sanitizeRefPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "run"
	}
	return b.String()
}

// CreateTrackWorktree creates a fresh git worktree & branch for an additional track.
func CreateTrackWorktree(ctx context.Context, repoRoot, baseDir, branch, startRef string) (string, error) {
	if startRef == "" {
		startRef = "HEAD"
	}
	if err := os.MkdirAll(filepath.Dir(baseDir), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(baseDir); err == nil {
		_, _ = gitRun(ctx, repoRoot, "worktree", "remove", "--force", baseDir)
		_ = os.RemoveAll(baseDir)
	}
	if _, err := gitRun(ctx, repoRoot, "worktree", "add", "-B", branch, baseDir, startRef); err != nil {
		return "", err
	}
	return baseDir, nil
}

// RemoveTrackWorktree safely removes a track's worktree while keeping its branch for review.
func RemoveTrackWorktree(ctx context.Context, repoRoot, wtDir string) error {
	if repoRoot == "" || wtDir == "" {
		return nil
	}
	_, err := gitRun(ctx, repoRoot, "worktree", "remove", "--force", wtDir)
	if err != nil {
		// Fallback if already removed.
		if _, statErr := os.Stat(wtDir); os.IsNotExist(statErr) {
			return nil
		}
	}
	return err
}

// SyncTrackToCommit rebases/resets a lagging track onto the global SOTA commit (evolve mode).
func SyncTrackToCommit(ctx context.Context, wtDir, targetCommit string, preserve []string) error {
	return ResetToKept(ctx, wtDir, targetCommit, preserve)
}

// waitCmdWithTimeout is shared by harness.go for hard process-group termination.
func waitCmdWithTimeout(ctx context.Context, cmd *exec.Cmd, timeout time.Duration) (timedOut bool, err error) {
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return false, err
	case <-timer.C:
		killProcGroup(cmd)
		<-done
		return true, context.DeadlineExceeded
	case <-ctx.Done():
		killProcGroup(cmd)
		<-done
		return false, ctx.Err()
	}
}
