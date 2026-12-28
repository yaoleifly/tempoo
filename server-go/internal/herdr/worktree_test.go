package herdr

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestWorktreeGolden: workspace-dirs.ts and worktree.ts and their Go port
// give the same answers to every case in testdata/worktree-cases.json
// (worktree.golden.test.ts writes the golden).
func TestWorktreeGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/worktree-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := asList(ccGet(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/worktree-golden.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden := strings.Split(strings.TrimSuffix(string(goldenRaw), "\n"), "\n")
	if len(golden) != len(cases) {
		t.Fatalf("golden has %d lines, cases %d", len(golden), len(cases))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := jsonx.NewObject()
		line.Set("name", ccGet(c, "name"))
		line.Set("out", wtgRun(c.(*jsonx.Object), dir))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d:\n go: %s\n ts: %s", i, got, golden[i])
		}
	}
}

func wtgFailure(err error) *jsonx.Object {
	e := jsonx.NewObject()
	var we *WorktreeError
	if errors.As(err, &we) {
		e.Set("code", we.Code)
	}
	e.Set("message", err.Error())
	return obj("error", e)
}

func wtgStrings(v any) []string {
	out := []string{}
	for _, x := range asList(v) {
		out = append(out, ccStr(x))
	}
	return out
}

func wtgSetting(s WorktreeSetting, ok bool) any {
	if !ok {
		return nil
	}
	return s.Object()
}

func wtgBase(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func wtgStyle(platform string) pathStyle {
	return pathStyle{win: platform == "win32", lower: platform == "win32" || platform == "darwin"}
}

func wtgRun(c *jsonx.Object, dir string) any {
	clock := 1_000_000_000_000.0
	now := func() float64 { return clock }
	at := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	switch ccStr(c.Val("op")) {
	case "norm":
		r, err := normalizeWorkspaceDirs(c.Val("input"), ccStr(c.Val("main")), ccStr(c.Val("home")), wtgStyle(ccStr(c.Val("platform"))))
		if err != nil {
			return wtgFailure(err)
		}
		return obj("r", strs(r))
	case "add":
		args := wtgStrings(c.Val("args"))
		r, changed := WithAddDirs(ccStr(c.Val("kind")), args, wtgStrings(c.Val("dirs")))
		return obj("r", strs(r), "same", !changed)
	case "base":
		r, err := NormalizeBase(c.Val("v"))
		if err != nil {
			return wtgFailure(err)
		}
		if r == nil {
			return obj("r", nil)
		}
		return obj("r", *r)
	case "parse":
		p, b, x, err := parseWorktreeOutput(ccStr(c.Val("stdout")), wtgBase(c.Val("base")))
		if err != nil {
			return wtgFailure(err)
		}
		return obj("r", obj("path", p, "branch", b, "prefix", x))
	case "msys":
		return obj("r", windowsPathOfMsys(ccStr(c.Val("p"))))
	case "script":
		return obj("r", WorktreeScript)
	case "make":
		calls := []any{}
		fail := ccStr(c.Val("fail"))
		opts := MakeWorktreeOptions{Cwd: ccStr(c.Val("cwd")), Base: wtgBase(c.Val("base")), Names: wtgStrings(c.Val("names")), Machine: ccStr(c.Val("machine"))}
		if c.Val("exec") == true {
			opts.Exec = func(machine, line string, timeoutS int) (MachineResult, error) {
				calls = append(calls, []any{"exec", machine, line, float64(timeoutS)})
				if fail != "" {
					return MachineResult{}, errors.New(fail)
				}
				return MachineResult{Code: 0, Stdout: []byte(ccStr(c.Val("out")))}, nil
			}
		}
		if opts.Machine == "" {
			opts.Run = func(args []string, timeout time.Duration) (string, error) {
				calls = append(calls, []any{"run", strs(args), float64(timeout.Milliseconds())})
				if fail != "" {
					return "", errors.New(fail)
				}
				return ccStr(c.Val("out")), nil
			}
		}
		r, err := MakeWorktree(opts)
		if err != nil {
			o := wtgFailure(err)
			o.Set("calls", calls)
			return o
		}
		return obj("r", obj("path", r.Path, "branch", r.Branch, "cwd", r.Cwd), "calls", calls)
	case "gitUp":
		for _, d := range asList(c.Val("dirs")) {
			_ = os.MkdirAll(at(ccStr(d)), 0o755)
		}
		for _, f := range asList(c.Val("files")) {
			_ = os.WriteFile(at(ccStr(f)), []byte("gitdir: x\n"), 0o644)
		}
		var r []any
		for _, x := range asList(c.Val("cwds")) {
			r = append(r, hasGitUp(at(ccStr(x))))
		}
		return obj("r", r)
	case "settings":
		file := at("state/worktree-settings.json")
		if f, ok := c.Val("file").(string); ok {
			_ = os.MkdirAll(filepath.Dir(file), 0o755)
			_ = os.WriteFile(file, []byte(f), 0o644)
		}
		lower := wtgStyle(ccStr(c.Val("platform"))).lower
		open := func() *WorktreeSettings {
			s := NewWorktreeSettings(file, now)
			s.lower = lower
			return s
		}
		s := open()
		out := []any{}
		for _, st := range asList(c.Val("steps")) {
			if v, ok := ccGet(st, "now").(float64); ok {
				clock = v
			}
			if ccGet(st, "reload") == true {
				s = open()
			}
			if g := asList(ccGet(st, "get")); g != nil {
				out = append(out, wtgSetting(s.Get(ccStr(wtgAt(g, 0)), ccStr(wtgAt(g, 1)))))
			}
			if g := asList(ccGet(st, "set")); g != nil {
				p := ccGet(g[1], "on")
				patch := WorktreePatch{}
				if b, ok := p.(bool); ok {
					patch.On = &b
				}
				if o := objOf(g[1]); o != nil && o.Has("base") {
					patch.Base, patch.HasBase = o.Val("base"), true
				}
				r, err := s.Set(ccStr(g[0]), patch, ccStr(wtgAt(g, 2)))
				if err != nil {
					out = append(out, wtgFailure(err))
				} else {
					out = append(out, r.Object())
				}
			}
			if f, ok := ccGet(st, "forget").(string); ok {
				s.Forget(f)
				out = append(out, nil)
			}
		}
		return obj("out", out, "file", wtgFile(file))
	case "dirs":
		file := at("state/workspace-dirs.json")
		if f, ok := c.Val("file").(string); ok {
			_ = os.MkdirAll(filepath.Dir(file), 0o755)
			_ = os.WriteFile(file, []byte(f), 0o644)
		}
		d := NewWorkspaceDirs(file)
		out := []any{}
		for _, st := range asList(c.Val("steps")) {
			if ccGet(st, "reload") == true {
				d = NewWorkspaceDirs(file)
			}
			if g := asList(ccGet(st, "set")); g != nil {
				out = append(out, strs(d.Set(ccStr(g[0]), wtgStrings(g[1]))))
			}
			if g, ok := ccGet(st, "get").(string); ok {
				out = append(out, strs(d.Get(g)))
			}
			if ccGet(st, "all") == true {
				out = append(out, d.All())
			}
			if ccGet(st, "any") == true {
				out = append(out, d.Any())
			}
		}
		return obj("out", out, "file", wtgFile(file))
	case "repos":
		changes := 0.0
		calls := []any{}
		answers := c.Val("answers")
		for _, d := range asList(c.Val("dirs")) {
			_ = os.MkdirAll(at(ccStr(d)), 0o755)
		}
		run := func(machine, line string, timeoutS int) (MachineResult, error) {
			// Go asks for the git dir in the same call (worktree_list.go);
			// Node, whose recording this is, had no use for it.
			line = strings.Replace(line, " --git-dir", "", 1)
			line, _, _ = strings.Cut(line, " || sh -c ")
			calls = append(calls, []any{machine, line, float64(timeoutS)})
			a := ccGet(answers, machine)
			if a == nil || a == "throw" {
				return MachineResult{}, errors.New("unreachable")
			}
			return MachineResult{Code: int(ccNum(ccGet(a, "code"))), Stdout: []byte(ccStr(ccGet(a, "stdout")))}, nil
		}
		ttl, _ := c.Val("ttl").(float64)
		cache := NewGitRepoCache(func() { changes++ }, func() MachineExec {
			if c.Val("noExec") == true {
				return nil
			}
			return run
		}, ttl, now)
		var queue []func()
		cache.goFn = func(f func()) { queue = append(queue, f) }
		out := []any{}
		for _, st := range asList(c.Val("steps")) {
			if v, ok := ccGet(st, "now").(float64); ok {
				clock = v
			}
			if a := ccGet(st, "answers"); a != nil {
				answers = a
			}
			calls = []any{}
			machine := ccStr(ccGet(st, "machine"))
			cwd := ccStr(ccGet(st, "cwd"))
			if machine == "" {
				cwd = at(cwd)
			}
			r := cache.IsRepo(cwd, machine)
			for len(queue) > 0 {
				f := queue[0]
				queue = queue[1:]
				f()
			}
			out = append(out, obj("r", r, "calls", calls, "changes", changes))
		}
		return obj("out", out)
	}
	return obj("error", "unknown op")
}

// wtgAt is l[i], undefined (nil) past the end.
func wtgAt(l []any, i int) any {
	if i < len(l) {
		return l[i]
	}
	return nil
}

func wtgFile(file string) any {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return string(b)
}

// TestMakeWorktreeGit: worktree.test.ts's "makeWorktree (sh + git)" in Go,
// against a real git, in a sandbox HOME.
func TestMakeWorktreeGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh + git")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("ALMA_WORKTREES_DIR", filepath.Join(home, "alma", "worktrees"))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
	git := func(cwd string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	origin := filepath.Join(root, "origin.git")
	git(root, "init", "-q", "--bare", "-b", "main", origin)
	repo := filepath.Join(root, "app")
	git(root, "clone", "-q", origin, repo)
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("one"), 0o644)
	git(repo, "add", ".")
	git(repo, "commit", "-qm", "one")
	git(repo, "push", "-q", "origin", "main")
	git(repo, "checkout", "-qb", "feature")
	_ = os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("feature"), 0o644)
	git(repo, "commit", "-qam", "feature")

	// origin/main moves on after the clone: the worktree takes the fetched one.
	other := filepath.Join(root, "other")
	git(root, "clone", "-q", origin, other)
	_ = os.WriteFile(filepath.Join(other, "src", "a.txt"), []byte("two"), 0o644)
	git(other, "commit", "-qam", "two")
	git(other, "push", "-q", "origin", "main")

	var steps []string
	made, err := MakeWorktree(MakeWorktreeOptions{Cwd: filepath.Join(repo, "src"), Names: []string{"brave-otter"}, OnStep: func(s WorktreeStep) {
		steps = append(steps, s.Step+" "+s.Detail)
	}})
	if err != nil {
		t.Fatal(err)
	}
	// Each step as the script took it, the folder under ~.
	if want := "repo app|fetch origin|base origin/main|dir ~/alma/worktrees/app/brave-otter|branch brave-otter"; strings.Join(steps, "|") != want {
		t.Errorf("steps %q, want %q", strings.Join(steps, "|"), want)
	}
	if made.Branch != "brave-otter" || made.Path != filepath.Join(home, "alma", "worktrees", "app", "brave-otter") || made.Cwd != filepath.Join(made.Path, "src") {
		t.Fatalf("made %+v", made)
	}
	if got := read(filepath.Join(made.Cwd, "a.txt")); got != "two" {
		t.Errorf("default branch: %q", got)
	}
	if got := git(made.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "brave-otter" {
		t.Errorf("branch %q", got)
	}

	// HEAD starts from the branch checked out; a taken name is skipped.
	git(repo, "branch", "taken-name")
	head := "HEAD"
	m2, err := MakeWorktree(MakeWorktreeOptions{Cwd: repo, Base: &head, Names: []string{"taken-name", "calm-fox"}})
	if err != nil {
		t.Fatal(err)
	}
	if m2.Branch != "calm-fox" || read(filepath.Join(m2.Path, "src", "a.txt")) != "feature" {
		t.Errorf("HEAD worktree %+v", m2)
	}
	// From inside that worktree, the next one is still filed under the repo's name.
	feature := "feature"
	m3, err := MakeWorktree(MakeWorktreeOptions{Cwd: m2.Path, Base: &feature, Names: []string{"quick-owl"}})
	if err != nil {
		t.Fatal(err)
	}
	if m3.Path != filepath.Join(home, "alma", "worktrees", "app", "quick-owl") || read(filepath.Join(m3.Path, "src", "a.txt")) != "feature" {
		t.Errorf("nested worktree %+v", m3)
	}

	// A missing base and a folder outside git are errors.
	nope := "nope"
	if _, err := MakeWorktree(MakeWorktreeOptions{Cwd: repo, Base: &nope, Names: []string{"x-y"}}); err == nil || !strings.Contains(err.Error(), "no branch “nope”") {
		t.Errorf("missing base: %v", err)
	}
	if _, err := MakeWorktree(MakeWorktreeOptions{Cwd: home, Names: []string{"x-y"}}); err == nil || !strings.Contains(err.Error(), "isn’t in a git repository") {
		t.Errorf("outside git: %v", err)
	}

	// Another machine, through its exec, as one shell line.
	var lines []string
	main := "main"
	m4, err := MakeWorktree(MakeWorktreeOptions{Cwd: repo, Base: &main, Machine: "box", Names: []string{"it's-fine"},
		Exec: func(machine, line string, timeoutS int) (MachineResult, error) {
			if machine != "box" || timeoutS != 90 {
				t.Errorf("exec %q %d", machine, timeoutS)
			}
			lines = append(lines, line)
			out, err := exec.Command("sh", "-c", line).Output()
			return MachineResult{Stdout: out}, err
		}})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || m4.Branch != "it's-fine" || read(filepath.Join(m4.Path, "src", "a.txt")) != "two" {
		t.Errorf("machine worktree %+v %d", m4, len(lines))
	}

	// Settings → Projects → Worktree folder: the folder goes to the script.
	big := filepath.Join(root, "big drive", "wt")
	m5, err := MakeWorktree(MakeWorktreeOptions{Cwd: repo, Base: &main, WorktreesDir: big, Names: []string{"wide-elk"}})
	if err != nil {
		t.Fatal(err)
	}
	if m5.Path != filepath.Join(big, "app", "wide-elk") || read(filepath.Join(m5.Path, "src", "a.txt")) != "two" {
		t.Errorf("worktrees dir %+v", m5)
	}

	// The script is POSIX sh.
	if out, err := exec.Command("sh", "-n", "-c", WorktreeScript).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v %s", err, out)
	}
}

func TestWorktreeNames(t *testing.T) {
	names := worktreeNames(8)
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] || notNameChar.MatchString(n) || !strings.Contains(n, "-") {
			t.Errorf("name %q", n)
		}
		seen[n] = true
	}
	if len(names) != 8 {
		t.Errorf("%d names", len(names))
	}
}

// TestWorktreeMirrorsNode: the parts of workspace-dirs.ts and worktree.ts
// this port follows.
func TestWorktreeMirrorsNode(t *testing.T) {
	for file, wants := range map[string][]string{
		"workspace-dirs.ts": {
			"export const MAX_WORKSPACE_DIRS = 32;",
			"return p.sep === '\\\\' || process.platform === 'darwin' ? t.toLowerCase() : t;",
			"if (key(d) === main || out.some(o => key(o) === key(d))) continue;",
			"if (!['claude', 'codex', 'agy', 'omp'].includes(kind)) return args;",
			"return kind === 'codex' ? [...extra, ...args] : [...args, ...extra];",
		},
		"worktree.ts": {
			"const MAX_KEPT = 500;",
			"at: Math.max(Date.now(), ...Object.values(this.kept).map(k => k.at + 1)),",
			"if (t.startsWith('-') || /[\\s~^:?*[\\\\\\0]|\\.\\.|@\\{/.test(t)) throw new WorktreeError('invalid_params', `“${t}” isn’t a branch name.`);",
			"const timeoutMs = 90_000;",
			"if (s && now - s.at < (s.repo === null ? 5 * 60_000 : machine ? 10 * this.ttlMs : this.ttlMs)) return s.repo === true;",
			"void exec(machine, `git -C ${shq(cwd)} rev-parse --is-inside-work-tree`, 10)",
			"execFile(file, args, { timeout: timeoutMs, windowsHide: true, maxBuffer: 1 << 20, ...(env ? { env } : {}) }, (err, stdout) => {",
		},
		"files.ts": {
			"if (d === '' || d === '~') d = home;",
			"else if (p.sep === '\\\\' && /^[A-Za-z]:$/.test(d)) d += '\\\\';",
		},
	} {
		src := readNodeSource(t, file)
		for _, want := range wants {
			if !strings.Contains(src, want) {
				t.Errorf("%s changed: %q gone", file, want)
			}
		}
	}
}
