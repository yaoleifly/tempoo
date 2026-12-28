package herdr

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

// plainAhead is landedAhead asked of git in full, as it was before answers
// were kept.
func plainAhead(t *testing.T, cwd, base, head string) int {
	t.Helper()
	ctx := context.Background()
	out, err := landedGit(ctx, []string{"rev-list", "--count", base + ".." + head}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	if n == 0 || mergesToNothing(ctx, landedGit, cwd, base, head) {
		return 0
	}
	mb, err := landedGit(ctx, []string{"merge-base", base, head}, cwd)
	if err != nil {
		return n
	}
	if landsByContent(ctx, landedGitLines, cwd, base, head, strings.TrimSpace(mb)) {
		return 0
	}
	return n
}

type aheadCase struct {
	t           *testing.T
	main, dir   string // a clone on main, and a worktree on its branch
	c           *landedCache
	g           *countedGit
	now         int64
	base, extra string
}

func newAheadCase(t *testing.T, files int) *aheadCase {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	a := &aheadCase{t: t, main: filepath.Join(root, "main"), dir: filepath.Join(root, "wt"), g: &countedGit{}, now: 1}
	landedGitT(t, root, "init", "-q", "-b", "main", a.main)
	for i := range files {
		a.write(a.main, fmt.Sprintf("d%d/f%d.txt", i%3, i), a.body(i, ""))
	}
	a.commit(a.main, "one")
	landedGitT(t, a.main, "worktree", "add", "-q", "-b", "work", a.dir)
	a.c = &landedCache{run: a.g.run, nowMS: func() int64 { return a.now }}
	a.c.init()
	return a
}

func (a *aheadCase) body(i int, change string) string {
	var b strings.Builder
	for l := range 12 {
		fmt.Fprintf(&b, "file %d line %d%s\n", i, l, map[bool]string{true: change}[l == 6])
	}
	return b.String()
}

func (a *aheadCase) write(dir, name, body string) {
	a.t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *aheadCase) commit(dir, msg string) {
	a.t.Helper()
	landedGitT(a.t, dir, "add", "-A")
	landedGitT(a.t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

func (a *aheadCase) id(dir string) string {
	a.t.Helper()
	out, err := landedGit(context.Background(), []string{"rev-parse", "HEAD"}, dir)
	if err != nil {
		a.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// ask compares what is kept with git's full answer and returns the git runs.
func (a *aheadCase) ask(step string) (int, []string) {
	a.t.Helper()
	a.now += 60_000
	at := gitCommits{common: filepath.Join(a.main, ".git"), names: "work origin/main true", head: a.id(a.dir), base: a.id(a.main), extra: a.extra}
	a.g.take()
	got := a.c.ahead(context.Background(), a.dir, at.base, at)
	calls := a.g.take()
	if want := plainAhead(a.t, a.dir, at.base, at.head); got != want {
		a.t.Fatalf("%s: got %d, git says %d (ran %q)", step, got, want, calls)
	}
	return got, calls
}

func ran(calls []string, what string) int {
	n := 0
	for _, s := range calls {
		if strings.HasPrefix(s, what) {
			n++
		}
	}
	return n
}

// A branch main conflicts with is merged once: pushes that leave a conflict
// alone cost no merge, and those that settle it are seen.
func TestLandedAheadStands(t *testing.T) {
	a := newAheadCase(t, 6)
	a.write(a.dir, "d0/f0.txt", a.body(0, " by work"))
	a.write(a.dir, "d1/f1.txt", a.body(1, " by work"))
	a.commit(a.dir, "work")
	a.write(a.main, "d0/f0.txt", a.body(0, " by main"))
	a.write(a.main, "d1/f1.txt", a.body(1, " by main"))
	a.commit(a.main, "main")
	n, calls := a.ask("first")
	if n != 1 || ran(calls, "merge-file") != 2 || ran(calls, "merge-tree") != 0 {
		t.Fatalf("first: %d, ran %q", n, calls)
	}
	if _, calls = a.ask("again"); len(calls) != 0 {
		t.Fatalf("again: ran %q", calls)
	}
	for i := range 3 {
		a.write(a.main, "d2/f2.txt", a.body(2, fmt.Sprint(" push ", i)))
		a.commit(a.main, "elsewhere")
		if _, calls = a.ask("elsewhere"); len(calls) != 5 || ran(calls, "merge")-ran(calls, "merge-base --is-ancestor") != 0 {
			t.Fatalf("elsewhere: ran %q", calls)
		}
	}
	// One conflict is settled, then the other: each push alone leaves the
	// file of the push before untouched.
	a.write(a.main, "d0/f0.txt", a.body(0, " by work"))
	a.commit(a.main, "takes the first")
	a.ask("one settled")
	a.write(a.main, "d1/f1.txt", a.body(1, " by work"))
	a.commit(a.main, "takes the second")
	if n, _ = a.ask("both settled"); n != 0 {
		t.Fatal("main has it all, yet", n)
	}
	a.write(a.main, "d1/f1.txt", a.body(1, " and on"))
	a.commit(a.main, "goes on")
	if n, calls = a.ask("landed stays"); n != 0 || len(calls) != 1 {
		t.Fatalf("landed stays: %d, ran %q", n, calls)
	}
}

// A merge driver that never conflicts is no conflict.
func TestLandedAheadUnion(t *testing.T) {
	a := newAheadCase(t, 2)
	a.write(a.main, ".gitattributes", "*.txt merge=union\n")
	a.commit(a.main, "attributes")
	landedGitT(t, a.dir, "reset", "-q", "--hard", "main")
	a.write(a.dir, "d0/f0.txt", a.body(0, " by work"))
	a.commit(a.dir, "work")
	a.write(a.main, "d0/f0.txt", a.body(0, " by main"))
	a.commit(a.main, "main")
	if _, calls := a.ask("union"); ran(calls, "merge-file") != 0 || ran(calls, "merge-tree") != 1 {
		t.Fatalf("ran %q", calls)
	}
}

// The answers are read back after a restart, and a broken file is no answer.
func TestLandedAheadKept(t *testing.T) {
	a := newAheadCase(t, 4)
	file := filepath.Join(t.TempDir(), "herdr", "landed-commits.json")
	a.c.keepIn(file)
	a.write(a.dir, "d0/f0.txt", a.body(0, " by work"))
	a.commit(a.dir, "work")
	a.write(a.main, "d0/f0.txt", a.body(0, " by main"))
	a.commit(a.main, "main")
	a.ask("first")
	a.c.aheads.write()
	again := func() {
		a.c = &landedCache{run: a.g.run, nowMS: func() int64 { return a.now }}
		a.c.init()
		a.c.keepIn(file)
	}
	again()
	if _, calls := a.ask("restarted"); len(calls) != 0 {
		t.Fatalf("restarted: ran %q", calls)
	}
	a.write(a.main, "d1/f1.txt", a.body(1, " pushed"))
	a.commit(a.main, "push")
	again()
	if _, calls := a.ask("pushed while away"); ran(calls, "merge-file")+ran(calls, "merge-tree") != 0 {
		t.Fatalf("pushed while away: ran %q", calls)
	}
	a.extra = "shallow 1 1|"
	if _, calls := a.ask("read otherwise"); ran(calls, "rev-list") == 0 {
		t.Fatalf("read otherwise: ran %q", calls)
	}
	for _, s := range []string{"", "{", `{"v":1,"heads":[null,{"head":"x"}]}`, `{"v":2,"heads":[]}`} {
		os.WriteFile(file, []byte(s), 0o600)
		again()
		if _, calls := a.ask("broken"); len(calls) == 0 {
			t.Fatalf("%q was an answer", s)
		}
	}
}

func TestLandedAheadsBounded(t *testing.T) {
	l := &landedAheads{}
	id := func(i int) string { return fmt.Sprintf("%040x", i) }
	for i := range landedKeptMax + 50 {
		l.put(landedKept{Common: "c", Head: id(i), Base: id(0), Used: int64(i)})
	}
	if len(l.m) != landedKeptMax || l.get(gitCommits{common: "c", head: id(landedKeptMax + 49)}, 999) == nil || l.get(gitCommits{common: "c", head: id(0)}, 999) != nil {
		t.Fatal("kept", len(l.m))
	}
	l.put(landedKept{Common: "c", Head: id(1), Base: id(0), Used: 2 * landedKeptFor.Milliseconds()})
	if len(l.m) != 1 {
		t.Fatal("old ones kept", len(l.m))
	}
}

// Whatever main and the branch do, the kept answer is git's.
func TestLandedAheadRandom(t *testing.T) {
	seeds := 6
	if testing.Short() {
		seeds = 2
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(uint64(seed), 7))
			a := newAheadCase(t, 40)
			kept, steps := 0, 45
			clash := func() { // what both sides change, each its own way
				for i := range 3 {
					a.write(a.dir, fmt.Sprintf("d%d/f%d.txt", i, i), a.body(i, " by work"))
					a.write(a.main, fmt.Sprintf("d%d/f%d.txt", i, i), a.body(i, fmt.Sprint(" by main ", r.IntN(99))))
				}
				a.commit(a.dir, "work clashes")
				a.commit(a.main, "main clashes")
			}
			clash()
			change := func(dir, who string) string {
				out, _ := landedGit(context.Background(), []string{"ls-files", "-z"}, dir)
				files := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
				if len(files) < 4 {
					a.write(dir, fmt.Sprintf("new/%s%d.txt", who, r.IntN(9)), a.body(r.IntN(9), who))
					return "add"
				}
				f := files[r.IntN(len(files))]
				switch r.IntN(8) {
				case 0:
					to := fmt.Sprintf("moved/%s", filepath.Base(f))
					os.MkdirAll(filepath.Join(dir, "moved"), 0o755)
					os.Rename(filepath.Join(dir, f), filepath.Join(dir, to))
					return "rename " + f
				case 1:
					os.Remove(filepath.Join(dir, f))
					return "delete " + f
				case 2:
					a.write(dir, fmt.Sprintf("new/n%d.txt", r.IntN(4)), a.body(20+r.IntN(2), who))
					return "add"
				}
				b, _ := os.ReadFile(filepath.Join(dir, f))
				lines := strings.Split(string(b), "\n")
				i := []int{2, 6, 9}[r.IntN(3)]
				if i < len(lines) {
					lines[i] = fmt.Sprintf("changed %s %d in line %d", who, r.IntN(3), i)
				}
				a.write(dir, f, strings.Join(lines, "\n"))
				return "edit " + f
			}
			for i := range steps {
				step := ""
				switch k := r.IntN(20); {
				case k < 12:
					for range 1 + r.IntN(2) {
						step += "main: " + change(a.main, "main") + "; "
					}
					a.commit(a.main, step)
				case k < 16:
					step = "work: " + change(a.dir, "work")
					a.commit(a.dir, step)
				case k == 16: // the branch's own files, as a squash leaves them
					step = "main takes the branch's files"
					landedGitT(t, a.main, "checkout", "work", "--", ".")
					a.commit(a.main, step)
				case k == 17:
					step = "main merges the branch"
					if exec.Command("git", "-C", a.main, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "-X", "ours", "--no-edit", "work").Run() != nil {
						landedGitT(t, a.main, "add", "-A")
						landedGitT(t, a.main, "commit", "-q", "--allow-empty", "-m", step)
					}
				case k == 18:
					step = "the branch starts over"
					landedGitT(t, a.dir, "reset", "-q", "--hard", "main")
					clash()
				default:
					step = "main is rewritten"
					if exec.Command("git", "-C", a.main, "rev-parse", "-q", "--verify", "HEAD~2").Run() == nil {
						landedGitT(t, a.main, "reset", "-q", "--hard", "HEAD~2")
						a.commit(a.main, step)
					}
				}
				n, calls := a.ask(fmt.Sprintf("step %d: %s", i, step))
				if n > 0 && !slices.ContainsFunc(calls, func(s string) bool { return strings.HasPrefix(s, "diff --shortstat") }) {
					kept++
				}
			}
			if kept == 0 {
				t.Error("no answer was ever kept")
			}
			t.Logf("%d of %d answers without a merge", kept, steps)
		})
	}
}

// What is kept of a branch is a few names. None may be a piece of git's
// answer: it would keep all of that, megabytes when the branch is old.
func TestLandedAheadKeepsNoAnswer(t *testing.T) {
	a := newAheadCase(t, 40)
	for i := range 6 {
		a.write(a.dir, fmt.Sprintf("d%d/f%d.txt", i%3, i), a.body(i, " here"))
	}
	a.commit(a.dir, "work")
	for i := range 40 {
		a.write(a.main, fmt.Sprintf("d%d/f%d.txt", i%3, i), a.body(i, " there"))
	}
	a.commit(a.main, "two")
	var answers []string
	run := a.c.run
	a.c.run = func(ctx context.Context, args []string, cwd string) (string, error) {
		out, err := run(ctx, args, cwd)
		answers = append(answers, out)
		return out, err
	}
	check := func(what, kept string) {
		t.Helper()
		at := uintptr(unsafe.Pointer(unsafe.StringData(kept)))
		for _, out := range answers {
			if from := uintptr(unsafe.Pointer(unsafe.StringData(out))); kept != "" && at >= from && at < from+uintptr(len(out)) {
				t.Errorf("%s %q keeps an answer of %d bytes", what, kept, len(out))
			}
		}
	}
	if n, _ := a.ask("conflicts"); n != 1 {
		t.Fatalf("ahead %d, want 1", n)
	}
	a.write(a.main, "new.txt", "new\n")
	a.commit(a.main, "three")
	a.ask("a push elsewhere")
	kept := slices.Collect(maps.Values(a.c.aheads.m))
	if len(kept) != 1 || len(kept[0].Conflicts) != landedConflictsMax || len(kept[0].Paths) != 6 {
		t.Fatalf("kept %+v", kept)
	}
	for _, p := range slices.Concat(kept[0].Conflicts, kept[0].Paths) {
		check("branch", p)
	}
	pushed := 0
	for _, e := range a.c.bases.m {
		if e.push == nil {
			continue
		}
		for p := range e.push.paths {
			pushed++
			check("push", p)
		}
	}
	if pushed == 0 {
		t.Error("no push was held against the branch")
	}
}
