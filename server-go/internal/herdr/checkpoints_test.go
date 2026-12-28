package herdr

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// sandboxGit points git at an empty HOME and config, as the TypeScript
// driver does: no test reads the machine's own git setup.
func sandboxGit(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "gitconfig"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, "gitconfig"), "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid",
	} {
		t.Setenv(k, v)
	}
}

func testGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", cwd}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, errb.String())
	}
	return out.String()
}

func walkFiles(t *testing.T, root string) []any {
	var rows [][2]string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == ".git" {
			// A linked worktree's .git is a file; SkipDir on a file would
			// skip the rest of its folder.
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		text := fmt.Sprintf("<%d bytes>", st.Size())
		if st.Size() <= 4096 {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			text = string(b)
		}
		rows = append(rows, [2]string{rel, text})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = []any{r[0], r[1]}
	}
	return out
}

func checkpointsJS(l []Checkpoint) []any {
	out := make([]any, len(l))
	for i, c := range l {
		out[i] = c.JS()
	}
	return out
}

func runCheckpointScenario(t *testing.T, c *jsonx.Object) any {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if files := objOf(c.Val("files")); files != nil {
		testGit(t, repo, "init", "-q")
		for _, p := range files.Keys() {
			f := filepath.Join(repo, p)
			os.MkdirAll(filepath.Dir(f), 0o755)
			if err := os.WriteFile(f, []byte(files.Val(p).(string)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if ex, ok := c.Val("exclude").(string); ok {
			if err := appendFile(filepath.Join(repo, ".git", "info", "exclude"), ex); err != nil {
				t.Fatal(err)
			}
		}
		testGit(t, repo, "add", "-A")
		testGit(t, repo, "commit", "-qm", "init")
	}
	at := func(p string) string {
		if strings.HasPrefix(p, "@wt") {
			rest := ""
			if len(p) > 4 {
				rest = p[4:]
			}
			return filepath.Join(tmp, "wt", rest)
		}
		return filepath.Join(repo, p)
	}
	cpDir := filepath.Join(tmp, "cp")
	now := 1_765_000_000_000.0
	cps := NewCheckpoints(cpDir, nil, func() float64 { return now })
	var snaps []string
	var before *string
	treeOf := func(op *jsonx.Object) string {
		if s, ok := op.Val("tree").(string); ok {
			return s
		}
		switch ref := op.Val("ref").(type) {
		case string:
			if ref == "before" && before != nil {
				return *before
			}
		case float64:
			if int(ref) < len(snaps) {
				return snaps[int(ref)]
			}
		}
		return strings.Repeat("f", 40)
	}
	shadowDir := func() string {
		ents, _ := os.ReadDir(cpDir)
		for _, e := range ents {
			if fileExists(filepath.Join(cpDir, e.Name(), "HEAD")) {
				return filepath.Join(cpDir, e.Name())
			}
		}
		t.Fatal("no shadow repository")
		return ""
	}
	summary := func(l []Checkpoint) any {
		var first, last any
		if len(l) > 0 {
			first, last = l[0].JS(), l[len(l)-1].JS()
		}
		return obj("n", float64(len(l)), "first", first, "last", last)
	}
	out := []any{}
	for _, opV := range asList(c.Val("ops")) {
		op := objOf(opV)
		var r any
		var err error
		switch strVal(op, "op") {
		case "write":
			f := at(strVal(op, "p"))
			os.MkdirAll(filepath.Dir(f), 0o755)
			data := []byte(strVal(op, "text"))
			if n, ok := op.Val("size").(float64); ok {
				data = bytes.Repeat([]byte("x"), int(n))
			}
			err = os.WriteFile(f, data, 0o644)
		case "rm":
			os.Remove(at(strVal(op, "p")))
		case "tick":
			now += op.Val("ms").(float64)
		case "worktree":
			testGit(t, repo, "worktree", "add", "-q", "-b", "side", filepath.Join(tmp, "wt"))
		case "snapshot":
			var cp *Checkpoint
			if cp, err = cps.Snapshot(ctx, at(strVal(op, "cwd"))); cp != nil {
				snaps = append(snaps, cp.Tree)
				r = cp.JS()
			}
		case "list":
			r = checkpointsJS(cps.List(ctx, at(strVal(op, "cwd"))))
		case "listSummary":
			r = summary(cps.List(ctx, at(strVal(op, "cwd"))))
		case "changes":
			var ch *CheckpointChanges
			if ch, err = cps.Changes(ctx, at(strVal(op, "cwd")), treeOf(op)); ch != nil {
				r = ch.JS()
			}
		case "restore":
			var ch CheckpointChanges
			var b Checkpoint
			if ch, b, err = cps.Restore(ctx, at(strVal(op, "cwd")), treeOf(op)); err == nil {
				tree := b.Tree
				before = &tree
				r = obj("changes", ch.JS(), "before", b.JS())
			}
		case "files":
			root := repo
			if p := strVal(op, "root"); p != "" {
				root = at(p)
			}
			r = walkFiles(t, root)
		case "status":
			r = testGit(t, repo, "status", "--porcelain")
		case "seedLog":
			var lines []string
			n := int(op.Val("n").(float64))
			for i := 0; i < n; i++ {
				atMS := op.Val("at0").(float64) + float64(i)*op.Val("step").(float64)
				lines = append(lines, jsonx.MarshalString(obj("at", atMS, "tree", strings.Repeat(fmt.Sprintf("%x", i%16), 40))))
			}
			err = appendFile(checkpointLogFile(shadowDir()), strings.Join(lines, "\n")+"\n")
		case "appendLog":
			err = appendFile(checkpointLogFile(shadowDir()), strVal(op, "text"))
		case "logText":
			b, _ := os.ReadFile(checkpointLogFile(shadowDir()))
			lines := strings.Split(string(b), "\n")
			n := int(op.Val("lines").(float64))
			head, tail := []any{}, []any{}
			for i, l := range lines {
				if i < n {
					head = append(head, l)
				}
				if i >= len(lines)-n {
					tail = append(tail, l)
				}
			}
			r = obj("lines", float64(len(lines)), "head", head, "tail", tail)
		case "exclude":
			b, _ := os.ReadFile(filepath.Join(shadowDir(), "info", "exclude"))
			r = string(b)
		}
		if err != nil {
			r = obj("error", err.Error())
		}
		out = append(out, obj("op", op.Val("op"), "r", r))
	}
	return out
}

func cpBound(v any) *float64 {
	f, ok := v.(float64)
	if !ok {
		return nil
	}
	return &f
}

// TestCheckpointsGolden: checkpoints.go snapshots, lists, diffs and
// restores worktrees as checkpoints.ts does
// (electron/herdr/checkpoints.golden.test.ts).
func TestCheckpointsGolden(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	sandboxGit(t)
	cases, golden := goldenCases(t, "checkpoints")
	for i, c := range cases {
		var got any
		if c.Val("kind") == "for" {
			var list []Checkpoint
			for _, v := range asList(c.Val("list")) {
				o := objOf(v)
				list = append(list, Checkpoint{At: o.Val("at").(float64), Tree: strVal(o, "tree")})
			}
			if cp := CheckpointFor(list, cpBound(c.Val("after")), cpBound(c.Val("before"))); cp != nil {
				got = cp.JS()
			}
		} else {
			got = runCheckpointScenario(t, c)
		}
		line := jsonx.MarshalString(obj("name", c.Val("name"), "out", got))
		if line != golden[i] {
			t.Errorf("case %d %v:\n go: %s\n ts: %s", i, c.Val("name"), line, golden[i])
		}
	}
}

// TestCheckpointsConcurrent: snapshots and restores of one worktree from
// many goroutines take turns, and the worktree ends as one of its
// snapshots.
func TestCheckpointsConcurrent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	sandboxGit(t)
	repo := filepath.Join(t.TempDir(), "repo")
	os.MkdirAll(repo, 0o755)
	testGit(t, repo, "init", "-q")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644)
	testGit(t, repo, "add", "-A")
	testGit(t, repo, "commit", "-qm", "init")
	cps := NewCheckpoints(filepath.Join(t.TempDir(), "cp"), nil, nil)
	ctx := context.Background()
	first, err := cps.Snapshot(ctx, repo)
	if err != nil || first == nil {
		t.Fatalf("snapshot: %v %v", first, err)
	}
	done := make(chan error)
	for g := 0; g < 6; g++ {
		go func(g int) {
			var err error
			if g%2 == 0 {
				_, err = cps.Snapshot(ctx, repo)
			} else {
				_, _, err = cps.Restore(ctx, repo, first.Tree)
			}
			done <- err
		}(g)
	}
	for g := 0; g < 6; g++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(b) != "a\n" {
		t.Errorf("a.txt = %q", b)
	}
}

// TestCheckpointsMirrorsNode: the parts of checkpoints.ts this port
// follows, and index.ts's checkpointAt.
func TestCheckpointsMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "checkpoints.ts")
	for _, want := range []string{
		"const BIG_FILE = 8 * 1024 * 1024;",
		"const MAX_UNTRACKED = 20_000;",
		"const KEEP = 400;",
		"const KEEP_MS = 30 * 24 * 3600_000;",
		"const GIT_TIMEOUT_MS = 30_000;",
		"const COALESCE_MS = 1_500;",
		"GIT_TERMINAL_PROMPT: '0', GIT_OPTIONAL_LOCKS: '0'",
		"await this.git(['read-tree', '--reset', '-u', tree], { cwd: repo.root, env: env(repo) });",
		"const out = await this.git(['diff-tree', '-r', '--numstat', '--no-renames', from, to], { cwd: repo.root, env: env(repo) });",
		"if (c.paths.length < 5) c.paths.push(m[3]);",
		"(await this.git(['ls-files', '-o', '--exclude-standard', '-z'], { cwd: repo.root, env: e }))",
		"big.map(f => `/${f.replace(/([*?[\\\\!#])/g, '\\\\$1')}\\n`).join('')",
		"await this.git(['add', '-A', '--ignore-errors', '--', '.'], { cwd: repo.root, env: e })",
		"if (!/unable to (stat|index)|No such file/i.test(String(err))) throw err;",
		"if (!/^[0-9a-f]{40,64}$/.test(tree)) return null;",
		"if (!v) setTimeout(() => this.repos.delete(cwd), 60_000).unref?.();",
		"['rev-parse', '--path-format=absolute', '--show-toplevel', '--git-dir', '--git-common-dir']",
		"crypto.createHash('sha1').update(root).digest('hex').slice(0, 20)",
		"await this.git(['--git-dir', tmp, 'config', 'gc.auto', '0'], { cwd: this.dir });",
		"if (size < KEEP * 2 * 80) return;",
		"if (before !== null && c.at >= before) continue;",
		"if (!best || c.at >= best.at) best = c;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("checkpoints.ts no longer has %q", want)
		}
	}
	index := readNodeSource(t, "index.ts")
	for _, want := range []string{
		"const start = change.to === 'working' && change.from !== 'working' && change.from !== 'blocked';",
		"const end = (change.to === 'idle' || change.to === 'done') && (change.from === 'working' || change.from === 'blocked');",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.ts no longer has %q", want)
		}
	}
	for _, c := range []struct {
		from, to string
		want     bool
	}{{"idle", "working", true}, {"blocked", "working", false}, {"working", "working", false}, {"working", "done", true}, {"blocked", "idle", true}, {"idle", "done", false}, {"working", "blocked", false}} {
		if got := CheckpointTurnEdge(c.from, c.to); got != c.want {
			t.Errorf("CheckpointTurnEdge(%s, %s) = %v", c.from, c.to, got)
		}
	}
}

// A git killed at work leaves its index lock behind, and git itself never
// takes one away: from then on every snapshot of that folder failed.
func TestCheckpointsOutliveAKilledGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	sandboxGit(t)
	repo := filepath.Join(t.TempDir(), "repo")
	os.MkdirAll(repo, 0o755)
	testGit(t, repo, "init", "-q")
	file := filepath.Join(repo, "a.txt")
	os.WriteFile(file, []byte("a\n"), 0o644)
	testGit(t, repo, "add", "-A")
	testGit(t, repo, "commit", "-qm", "init")
	dir, clock := filepath.Join(t.TempDir(), "cp"), 0.0
	cps := NewCheckpoints(dir, nil, func() float64 { clock += 60_000; return clock })
	first, err := cps.Snapshot(context.Background(), repo)
	if err != nil || first == nil {
		t.Fatalf("snapshot: %v %v", first, err)
	}
	shadows, _ := filepath.Glob(filepath.Join(dir, "*", "HEAD"))
	if len(shadows) != 1 {
		t.Fatalf("shadows: %v", shadows)
	}
	lock := filepath.Join(filepath.Dir(shadows[0]), "index.lock")
	os.WriteFile(file, []byte("b\n"), 0o644)

	// One just made may be a git at work: it stays.
	os.WriteFile(lock, nil, 0o644)
	if _, err := cps.Snapshot(context.Background(), repo); err == nil || !fileExists(lock) {
		t.Fatalf("a fresh lock: %v, still there %v", err, fileExists(lock))
	}

	old := time.Now().Add(-checkpointStaleLock - time.Second)
	os.Chtimes(lock, old, old)
	second, err := cps.Snapshot(context.Background(), repo)
	if err != nil || second == nil || second.Tree == first.Tree {
		t.Fatalf("after a killed git: %+v %v (first %+v)", second, err, first)
	}
	if fileExists(lock) {
		t.Error("the lock is still there")
	}
}
