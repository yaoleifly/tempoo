package herdr

// Snapshots of a chat's working tree, for rewinding its code to where it
// stood before a message (Claude Code's /rewind, for every agent):
// checkpoints.ts.
//
// Each git worktree an agent works in gets a shadow repository of its own
// under Alma's data folder: its objects borrow the worktree's through
// `alternates`, its index starts as a copy of the worktree's (so the first
// snapshot only hashes what changed), and a snapshot is `git add -A` +
// `write-tree` against that shadow index. The worktree's own index, refs
// and stash are never touched. Ignored files are left out, as are untracked
// files over checkpointBigFile; a restore leaves both where they are.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/gitargs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	checkpointBigFile = 8 * 1024 * 1024
	// A worktree with more untracked files than this (an unignored
	// node_modules) isn't snapshotted.
	checkpointMaxUntracked = 20_000
	checkpointKeep         = 400
	checkpointKeepMS       = 30 * 24 * 3600_000
	checkpointGitTimeout   = 30 * time.Second
	// Snapshots of one worktree closer together than this are one.
	checkpointCoalesceMS = 1_500
	// A folder that wasn't a worktree may become one: look again after this.
	checkpointRetryRepo = 60 * time.Second
	// A shadow index's lock older than this is nobody's: no git of ours lives
	// longer than checkpointGitTimeout.
	checkpointStaleLock = 2 * checkpointGitTimeout
	maxCheckpointRepos  = 256
	maxCheckpointLast   = 64
)

// Checkpoint is a snapshot: when it was taken and its tree.
type Checkpoint struct {
	At   float64
	Tree string
}

// JS is the checkpoint as JSON.
func (c Checkpoint) JS() *jsonx.Object { return obj("at", c.At, "tree", c.Tree) }

// CheckpointChanges is what a restore changes.
type CheckpointChanges struct {
	Files      float64
	Insertions float64
	Deletions  float64
	// Paths are up to a few of the files that change, relative to the
	// worktree.
	Paths []string
}

// JS is the changes as JSON.
func (c CheckpointChanges) JS() *jsonx.Object {
	paths := make([]any, len(c.Paths))
	for i, p := range c.Paths {
		paths[i] = p
	}
	return obj("files", c.Files, "insertions", c.Insertions, "deletions", c.Deletions, "paths", paths)
}

type checkpointRepo struct {
	root, gitDir, commonDir, shadow string
}

// CheckpointGit runs git with args in cwd, env added to the process's; its
// standard output.
type CheckpointGit func(ctx context.Context, args []string, cwd string, env []string) (string, error)

// RunCheckpointGit is runGit.
func RunCheckpointGit(ctx context.Context, args []string, cwd string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkpointGitTimeout)
	defer cancel()
	run := args
	if args[0] == "add" {
		run = gitargs.Index(cwd, args...)
	}
	cmd := exec.CommandContext(ctx, "git", run...)
	cmd.Dir = cwd
	cmd.Env = append(append(os.Environ(), env...), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	worktreeProcAttr(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(err.Error())
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}

// checkpointFuture is a snapshot being taken, which a snapshot asked for
// right after it answers with too.
type checkpointFuture struct {
	done chan struct{}
	cp   *Checkpoint
	err  error
}

type checkpointRepoEntry struct {
	done chan struct{}
	repo *checkpointRepo
	at   float64
}

// Checkpoints is HerdrCheckpoints.
type Checkpoints struct {
	dir string
	git CheckpointGit
	now func() float64

	mu    sync.Mutex
	repos map[string]*checkpointRepoEntry
	queue map[string]*sync.Mutex
	last  map[string]checkpointLast
}

type checkpointLast struct {
	at   float64
	snap *checkpointFuture
}

// NewCheckpoints keeps shadow repositories under dir; git nil runs the real
// git, now nil is the wall clock.
func NewCheckpoints(dir string, git CheckpointGit, now func() float64) *Checkpoints {
	if git == nil {
		git = RunCheckpointGit
	}
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	return &Checkpoints{dir: dir, git: git, now: now, repos: map[string]*checkpointRepoEntry{}, queue: map[string]*sync.Mutex{}, last: map[string]checkpointLast{}}
}

// Snapshot is snapshot: snapshots the worktree cwd is in; nil where there's
// none (not a git worktree, too big).
func (c *Checkpoints) Snapshot(ctx context.Context, cwd string) (*Checkpoint, error) {
	repo := c.repo(ctx, cwd)
	if repo == nil {
		return nil, nil
	}
	c.mu.Lock()
	if recent, ok := c.last[repo.root]; ok && c.now()-recent.at < checkpointCoalesceMS {
		c.mu.Unlock()
		<-recent.snap.done
		return recent.snap.cp, recent.snap.err
	}
	f := &checkpointFuture{done: make(chan struct{})}
	now := c.now()
	c.last[repo.root] = checkpointLast{at: now, snap: f}
	if len(c.last) > maxCheckpointLast {
		for k, v := range c.last {
			if k == repo.root || v.snap == nil {
				continue
			}
			select {
			case <-v.snap.done:
				if now-v.at >= checkpointCoalesceMS {
					delete(c.last, k)
				}
			default:
			}
		}
		for len(c.last) > maxCheckpointLast {
			var oldest string
			var oldestAt float64
			first := true
			for k, v := range c.last {
				if k == repo.root || v.snap == nil {
					continue
				}
				select {
				case <-v.snap.done:
				default:
					continue
				}
				if first || v.at < oldestAt {
					oldest, oldestAt, first = k, v.at, false
				}
			}
			if first {
				break
			}
			delete(c.last, oldest)
		}
	}
	c.mu.Unlock()
	unlock := c.serial(repo.root)
	f.cp, f.err = c.take(ctx, repo, true)
	unlock()
	close(f.done)
	return f.cp, f.err
}

// List is list: the snapshots of the worktree cwd is in, oldest first.
func (c *Checkpoints) List(ctx context.Context, cwd string) []Checkpoint {
	repo := c.repo(ctx, cwd)
	if repo == nil {
		return []Checkpoint{}
	}
	return readCheckpointLog(repo.shadow)
}

// Changes is changes: what restoring tree would change in the worktree as
// it is now; nil where there's no worktree or no snapshot of it.
func (c *Checkpoints) Changes(ctx context.Context, cwd, tree string) (*CheckpointChanges, error) {
	repo := c.repo(ctx, cwd)
	if repo == nil {
		return nil, nil
	}
	defer c.serial(repo.root)()
	now, err := c.take(ctx, repo, false)
	if err != nil || now == nil {
		return nil, err
	}
	ch, err := c.diff(ctx, repo, now.Tree, tree)
	if err != nil {
		return nil, err
	}
	return &ch, nil
}

// Restore is restore: puts the worktree back as it was at tree. What it is
// now is snapshotted first (before), so a restore can itself be undone.
func (c *Checkpoints) Restore(ctx context.Context, cwd, tree string) (changes CheckpointChanges, before Checkpoint, err error) {
	repo := c.repo(ctx, cwd)
	if repo == nil {
		return changes, before, errors.New("not a git worktree")
	}
	defer c.serial(repo.root)()
	b, err := c.take(ctx, repo, true)
	if err != nil {
		return changes, before, err
	}
	if b == nil {
		return changes, before, errors.New("could not snapshot the worktree first")
	}
	if changes, err = c.diff(ctx, repo, b.Tree, tree); err != nil {
		return changes, before, err
	}
	// The shadow index holds before: --reset -u removes what before has and
	// tree doesn't, and writes what differs.
	if _, err := c.git(ctx, []string{"read-tree", "--reset", "-u", tree}, repo.root, checkpointEnv(repo)); err != nil {
		return changes, before, err
	}
	c.mu.Lock()
	delete(c.last, repo.root)
	c.mu.Unlock()
	return changes, *b, nil
}

// numstatLine is a line of diff-tree --numstat (a JavaScript dot: no line
// ends of any kind).
var numstatLine = lazyre.New("^(\\d+|-)\t(\\d+|-)\t([^\n\r  ]+)$")

func (c *Checkpoints) diff(ctx context.Context, repo *checkpointRepo, from, to string) (CheckpointChanges, error) {
	ch := CheckpointChanges{Paths: []string{}}
	if from == to {
		return ch, nil
	}
	out, err := c.git(ctx, []string{"diff-tree", "-r", "--numstat", "--no-renames", from, to}, repo.root, checkpointEnv(repo))
	if err != nil {
		return ch, err
	}
	for _, line := range strings.Split(out, "\n") {
		m := numstatLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ch.Files++
		if m[1] != "-" {
			ch.Insertions += jsonx.StringToNumber(m[1])
		}
		if m[2] != "-" {
			ch.Deletions += jsonx.StringToNumber(m[2])
		}
		if len(ch.Paths) < 5 {
			ch.Paths = append(ch.Paths, m[3])
		}
	}
	return ch, nil
}

// serial takes the worktree's turn: its snapshots and restores one at a
// time. The answer lets it go.
func (c *Checkpoints) serial(root string) func() {
	c.mu.Lock()
	q := c.queue[root]
	if q == nil {
		q = &sync.Mutex{}
		c.queue[root] = q
	}
	c.mu.Unlock()
	q.Lock()
	return q.Unlock
}

// excludeSpecial is the characters a gitignore pattern needs escaped.
var excludeSpecial = lazyre.New(`([*?\[\\!#])`)

var addVanished = lazyre.New(`(?i)unable to (stat|index)|No such file`)

var treeHash = lazyre.New(`^[0-9a-f]{40,64}$`)

func (c *Checkpoints) take(ctx context.Context, repo *checkpointRepo, log bool) (*Checkpoint, error) {
	env := checkpointEnv(repo)
	out, err := c.git(ctx, []string{"ls-files", "-o", "--exclude-standard", "-z"}, repo.root, env)
	if err != nil {
		return nil, err
	}
	var untracked []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			untracked = append(untracked, f)
		}
	}
	if len(untracked) > checkpointMaxUntracked {
		return nil, nil
	}
	var big strings.Builder
	for _, f := range untracked {
		if st, err := os.Stat(filepath.Join(repo.root, f)); err == nil && st.Size() > checkpointBigFile {
			big.WriteString("/" + excludeSpecial.ReplaceAllString(f, `\$1`) + "\n")
		}
	}
	if big.Len() > 0 {
		if err := appendFile(filepath.Join(repo.shadow, "info", "exclude"), big.String()); err != nil {
			return nil, err
		}
	}
	dropStaleLock(repo)
	if _, err := c.git(ctx, []string{"add", "-A", "--ignore-errors", "--", "."}, repo.root, env); err != nil {
		// A file that vanished between the listing and the add: what was
		// added still counts.
		if !addVanished.MatchString(err.Error()) {
			return nil, err
		}
	}
	out, err = c.git(ctx, []string{"write-tree"}, repo.root, env)
	if err != nil {
		return nil, err
	}
	tree := strings.TrimSpace(out)
	if !treeHash.MatchString(tree) {
		return nil, nil
	}
	cp := &Checkpoint{At: c.now(), Tree: tree}
	if log {
		if err := appendCheckpointLog(repo.shadow, *cp); err != nil {
			return nil, err
		}
	}
	return cp, nil
}

// dropStaleLock removes the index lock of a git that was killed at work (its
// timeout, Alma quitting, the Mac going down). Git never does: every later
// snapshot of the worktree failed on it (postmortem 543).
func dropStaleLock(repo *checkpointRepo) {
	lock := filepath.Join(repo.shadow, "index.lock")
	if st, err := os.Stat(lock); err == nil && time.Since(st.ModTime()) > checkpointStaleLock {
		os.Remove(lock) //nolint:errcheck
	}
}

func appendFile(file, text string) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (c *Checkpoints) repo(ctx context.Context, cwd string) *checkpointRepo {
	c.mu.Lock()
	now := c.now()
	e := c.repos[cwd]
	if e == nil {
		e = &checkpointRepoEntry{done: make(chan struct{}), at: now}
		c.repos[cwd] = e
		for len(c.repos) > maxCheckpointRepos {
			var oldest string
			var oldestAt float64
			first := true
			for k, v := range c.repos {
				if k == cwd || v == nil {
					continue
				}
				select {
				case <-v.done:
				default:
					continue
				}
				if first || v.at < oldestAt {
					oldest, oldestAt, first = k, v.at, false
				}
			}
			if first {
				break
			}
			delete(c.repos, oldest)
		}
		c.mu.Unlock()
		e.repo = c.open(ctx, cwd)
		close(e.done)
		if e.repo == nil {
			time.AfterFunc(checkpointRetryRepo, func() {
				c.mu.Lock()
				if c.repos[cwd] == e {
					delete(c.repos, cwd)
				}
				c.mu.Unlock()
			})
		}
		return e.repo
	}
	e.at = now
	c.mu.Unlock()
	<-e.done
	return e.repo
}

func (c *Checkpoints) open(ctx context.Context, cwd string) *checkpointRepo {
	if !fileExists(cwd) {
		return nil
	}
	out, err := c.git(ctx, []string{"rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir"}, cwd, nil)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 {
		return nil
	}
	root, gitDir, commonDir := lines[0], lines[1], lines[2]
	sum := sha1.Sum([]byte(root))
	shadow := filepath.Join(c.dir, hex.EncodeToString(sum[:])[:20])
	if !fileExists(filepath.Join(shadow, "HEAD")) {
		if c.makeShadow(ctx, shadow, root, gitDir, commonDir) != nil {
			return nil
		}
	}
	return &checkpointRepo{root: root, gitDir: gitDir, commonDir: commonDir, shadow: shadow}
}

func (c *Checkpoints) makeShadow(ctx context.Context, shadow, root, gitDir, commonDir string) error {
	if err := os.MkdirAll(filepath.Dir(shadow), 0o755); err != nil {
		return err
	}
	tmp := shadow + ".tmp-" + strconv.Itoa(os.Getpid())
	os.RemoveAll(tmp)
	for _, args := range [][]string{
		{"init", "-q", "--bare", tmp},
		{"--git-dir", tmp, "config", "core.bare", "false"},
		{"--git-dir", tmp, "config", "gc.auto", "0"},
	} {
		if _, err := c.git(ctx, args, c.dir, nil); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(tmp, "objects", "info"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "objects", "info", "alternates"), []byte(filepath.Join(commonDir, "objects")+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(tmp, "info"), 0o755); err != nil {
		return err
	}
	exclude := ""
	if b, err := os.ReadFile(filepath.Join(commonDir, "info", "exclude")); err == nil {
		exclude = string(b)
	}
	if exclude != "" && !strings.HasSuffix(exclude, "\n") {
		exclude += "\n"
	}
	if err := os.WriteFile(filepath.Join(tmp, "info", "exclude"), []byte(exclude), 0o644); err != nil {
		return err
	}
	// The worktree's own index, for its stat cache: the first add only
	// hashes what changed.
	if b, err := os.ReadFile(filepath.Join(gitDir, "index")); err == nil {
		os.WriteFile(filepath.Join(tmp, "index"), b, 0o644) //nolint:errcheck
	}
	if err := os.WriteFile(filepath.Join(tmp, "alma-root"), []byte(root+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, shadow); err != nil {
		os.RemoveAll(tmp)
		if !fileExists(filepath.Join(shadow, "HEAD")) {
			return err
		}
	}
	return nil
}

func checkpointEnv(repo *checkpointRepo) []string {
	return []string{"GIT_DIR=" + repo.shadow, "GIT_WORK_TREE=" + repo.root, "GIT_INDEX_FILE=" + filepath.Join(repo.shadow, "index")}
}

func checkpointLogFile(shadow string) string { return filepath.Join(shadow, "alma-checkpoints.jsonl") }

func readCheckpointLog(shadow string) []Checkpoint {
	raw := readCheckpointLogRaw(shadow)
	out := make([]Checkpoint, len(raw))
	for i, o := range raw {
		out[i] = Checkpoint{At: o.Val("at").(float64), Tree: o.Val("tree").(string)}
	}
	return out
}

// readCheckpointLogRaw is readLog's lines as they were written: a trim
// writes back whatever else a line held.
func readCheckpointLogRaw(shadow string) []*jsonx.Object {
	out := []*jsonx.Object{}
	b, err := os.ReadFile(checkpointLogFile(shadow))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			continue
		}
		o, ok := v.(*jsonx.Object)
		if !ok {
			continue
		}
		_, okAt := o.Val("at").(float64)
		_, okTree := o.Val("tree").(string)
		if okAt && okTree {
			out = append(out, o)
		}
	}
	return out
}

func appendCheckpointLog(shadow string, cp Checkpoint) error {
	file := checkpointLogFile(shadow)
	if err := appendFile(file, jsonx.MarshalString(cp.JS())+"\n"); err != nil {
		return err
	}
	var size int64
	if st, err := os.Stat(file); err == nil {
		size = st.Size()
	}
	// ~80 bytes a line: trim now and then, not on every snapshot.
	if size < checkpointKeep*2*80 {
		return nil
	}
	var keep []string
	for _, c := range readCheckpointLogRaw(shadow) {
		if cp.At-c.Val("at").(float64) < checkpointKeepMS {
			keep = append(keep, jsonx.MarshalString(c))
		}
	}
	if len(keep) > checkpointKeep {
		keep = keep[len(keep)-checkpointKeep:]
	}
	if err := os.WriteFile(file+".tmp", []byte(strings.Join(keep, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

// CheckpointFor is checkpointFor: the snapshot that shows the code as it
// was when the user sent a message: the last one taken after the agent's
// previous activity (after) and before its first activity in answer
// (before, nil while there's none).
func CheckpointFor(list []Checkpoint, after, before *float64) *Checkpoint {
	var best *Checkpoint
	for i := range list {
		c := &list[i]
		if after != nil && c.At < *after {
			continue
		}
		if before != nil && c.At >= *before {
			continue
		}
		if best == nil || c.At >= best.At {
			best = c
		}
	}
	return best
}

// CheckpointTurnEdge is checkpointAt's test: a local chat's worktree is
// snapshotted as a turn starts and as it ends.
func CheckpointTurnEdge(from, to string) bool {
	start := to == "working" && from != "working" && from != "blocked"
	end := (to == "idle" || to == "done") && (from == "working" || from == "blocked")
	return start || end
}
