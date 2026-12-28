package workspaces

// The git side of electron/gitService.ts. Every call runs the git binary
// with the arguments and environment Node uses (process.env plus
// GIT_TERMINAL_PROMPT=0, cwd = the workspace), and errors read the same:
// git's trimmed stderr when it wrote any, else its trimmed stdout, else
// "Git command failed with code N", or the timeout message.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/gitargs"
	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// git runs commands in one local working directory. gone marks a folder
// that is not there (G377): Node's spawn then fails with ENOENT, which its
// callers catch as any other git failure, so Go answers as they do.
type git struct {
	cwd  string
	gone bool
	// ssh is buildRemoteGitArgs for a remote workspace (G378): git runs on
	// the host over ssh, with no local cwd.
	ssh func(args []string) (file string, argv []string)
	// rfs reads the remote workspace's files through its host daemon
	// (G388); nil for a local one.
	rfs *remoteFS
	// prefs reads the Git workflow settings (git_workflow.go); nil for a
	// runner that needs none.
	prefs func() gitprefs.Prefs
	// A push and its remote selection share one time budget.
	deadline time.Time
}

// spawnENOENT is the message of Node's spawn error event for a cwd that does
// not exist (the same on macOS, Linux and Windows).
const spawnENOENT = "spawn git ENOENT"

// gitError is a failed git command; its message is what Node's Error carries.
type gitError struct{ msg string }

func (e *gitError) Error() string { return e.msg }

// errSpawn marks a git process that could not be started (Node: the spawn
// error event); handlers defer when they see it.
var errSpawn = errors.New("git could not be started")

func (g *git) run(args ...string) (string, error) { return g.runAllowed([]int{0}, 0, args...) }

func (g *git) runTimeout(timeout time.Duration, args ...string) (string, error) {
	return g.runAllowed([]int{0}, timeout, args...)
}

func (g *git) runAllowed(allowed []int, timeout time.Duration, args ...string) (string, error) {
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return "", errSpawn
		}
	}
	if g.gone {
		return "", &gitError{spawnENOENT}
	}
	var cmd *exec.Cmd
	file := "git"
	if g.ssh != nil {
		var argv []string
		file, argv = g.ssh(args)
		cmd = exec.Command(file, argv...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	} else {
		cmd = exec.Command("git", args...)
		cmd.Dir = g.cwd
		cmd.Env = wslGitEnv(g.cwd, append(os.Environ(), "GIT_TERMINAL_PROMPT=0"))
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := g.waitGit(cmd, file, timeout, args); err != nil {
		return "", err
	}
	code := cmd.ProcessState.ExitCode()
	for _, a := range allowed {
		if a == code {
			return decodeUTF8(stdout.Bytes()), nil
		}
	}
	if msg := jsonx.TrimJS(decodeUTF8(stderr.Bytes())); msg != "" {
		return "", &gitError{msg}
	}
	// Some failures (`git commit` with nothing staged) explain themselves
	// on stdout only.
	if msg := jsonx.TrimJS(decodeUTF8(stdout.Bytes())); msg != "" {
		return "", &gitError{msg}
	}
	return "", &gitError{"Git command failed with code " + strconv.Itoa(code)}
}

// waitGit starts and waits for git. The caller interprets the exit code.
func (g *git) waitGit(cmd *exec.Cmd, file string, timeout time.Duration, args []string) error {
	if !g.deadline.IsZero() {
		left := time.Until(g.deadline)
		if left <= 0 {
			return &gitError{"Git command timed out"}
		}
		if timeout == 0 || left < timeout {
			timeout = left
		}
	}
	if timeout > 0 {
		// A hook or transport can outlive git and keep its output pipes open.
		setProcessGroup(cmd)
		cmd.WaitDelay = time.Second
	}
	if err := cmd.Start(); err != nil {
		return spawnStartErr(file, err)
	}
	if timeout <= 0 {
		_ = cmd.Wait()
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		killGroup(cmd.Process.Pid)
		_ = cmd.Process.Kill()
		<-done
		return &gitError{"Git command timed out after " + strconv.FormatInt(timeout.Milliseconds(), 10) + "ms: git " + strings.Join(args, " ")}
	}
}

// spawnStartErr is Node's spawn error event for a program that is not
// there or may not run ("spawn git ENOENT", G448); any other start
// failure stays errSpawn.
func spawnStartErr(file string, err error) error {
	switch {
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		return &gitError{"spawn " + file + " ENOENT"}
	case errors.Is(err, fs.ErrPermission):
		return &gitError{"spawn " + file + " EACCES"}
	}
	return errSpawn
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (g *git) isRepo() (bool, error) {
	_, err := g.run("rev-parse", "--git-dir")
	if errors.Is(err, errSpawn) {
		return false, err
	}
	return err == nil, nil
}

func (g *git) head() (string, bool, error) {
	out, err := g.run("rev-parse", "HEAD")
	if errors.Is(err, errSpawn) {
		return "", false, err
	}
	if err != nil {
		return "", false, nil
	}
	return jsonx.TrimJS(out), true, nil
}

// ---- init -------------------------------------------------------------------

var defaultGitignoreEntries = func() []string {
	var out []string
	for _, l := range strings.Split(defaultGitignore, "\n") {
		l = jsonx.TrimJS(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}()

var trailingSlashes = lazyre.New(`/+$`)

// gitignoreBackfill is ensureGitignoreEntries' new content, or ok=false when
// nothing is missing.
func gitignoreBackfill(content string, entries []string, header string) (string, bool) {
	existing := map[string]bool{}
	for _, l := range strings.Split(content, "\n") {
		n := trailingSlashes.ReplaceAllString(jsonx.TrimJS(l), "")
		if n != "" {
			existing[n] = true
		}
	}
	var missing []string
	for _, e := range entries {
		if !existing[trailingSlashes.ReplaceAllString(jsonx.TrimJS(e), "")] {
			missing = append(missing, e)
		}
	}
	if len(missing) == 0 {
		return "", false
	}
	sep := "\n\n"
	if content == "" {
		sep = ""
	} else if strings.HasSuffix(content, "\n") {
		sep = "\n"
	}
	return content + sep + header + "\n" + strings.Join(missing, "\n") + "\n", true
}

func (g *git) initRepo() error {
	if _, err := g.run("init"); err != nil {
		return err
	}
	p := g.join(".gitignore")
	if !g.exists(p) {
		return g.writeFile(p, []byte(defaultGitignore))
	}
	content := ""
	if b, err := g.readFile(p); err == nil {
		content = decodeUTF8(b)
	}
	next, ok := gitignoreBackfill(content, defaultGitignoreEntries, "# Added by Alma")
	if !ok {
		return nil
	}
	return g.writeFile(p, []byte(next))
}

// ---- status -----------------------------------------------------------------

var errParse = errors.New("unparseable git output")

func statusChar(c string) string {
	switch c {
	case "M":
		return "modified"
	case "A":
		return "added"
	case "D":
		return "deleted"
	case "R":
		return "renamed"
	case "C":
		return "copied"
	case "U":
		return "conflicted"
	}
	return "modified"
}

func change(path, status string, staged bool) *jsonx.Object {
	return obj("path", path, "status", status, "staged", staged)
}

// charAt is xy[i] for a string that exists ("" when out of range: JS gives
// undefined, which is never '.').
func charAt(s string, i int) string {
	if i < len(s) {
		return s[i : i+1]
	}
	return ""
}

// parseStatusLine is gitService.parseStatusLine. errParse stands for the
// TypeError Node throws on a malformed line (getStatus then answers an
// empty status).
func parseStatusLine(line string) (staged, unstaged *jsonx.Object, err error) {
	if line == "" || strings.HasPrefix(line, "#") {
		return nil, nil, nil
	}
	parts := strings.Split(line, " ")
	slice := func(from int) string {
		if from >= len(parts) {
			return ""
		}
		return strings.Join(parts[from:], " ")
	}
	switch parts[0] {
	case "?", "!":
		st := "untracked"
		if parts[0] == "!" {
			st = "ignored"
		}
		p := ""
		if len(line) > 2 {
			p = line[2:]
		}
		return nil, change(p, st, false), nil
	case "u":
		return nil, change(slice(10), "conflicted", false), nil
	case "1":
		if len(parts) < 2 {
			return nil, nil, errParse
		}
		xy, p := parts[1], slice(8)
		if x := charAt(xy, 0); x != "." {
			staged = change(p, statusChar(x), true)
		}
		if y := charAt(xy, 1); y != "." {
			unstaged = change(p, statusChar(y), false)
		}
		return staged, unstaged, nil
	case "2":
		if len(parts) < 9 {
			return nil, nil, errParse
		}
		xy, score := parts[1], parts[8]
		i := strings.Index(line, score)
		rest := ""
		if start := i + len(score) + 1; start <= len(line) {
			rest = line[start:]
		}
		fields := strings.Split(rest, "\t")
		newPath := fields[0]
		if x := charAt(xy, 0); x != "." {
			st := statusChar(x)
			if strings.HasPrefix(score, "R") {
				st = "renamed"
			} else if strings.HasPrefix(score, "C") {
				st = "copied"
			}
			staged = change(newPath, st, true)
			if len(fields) > 1 {
				staged.Set("originalPath", fields[1])
			}
		}
		if y := charAt(xy, 1); y != "." {
			unstaged = change(newPath, statusChar(y), false)
		}
		return staged, unstaged, nil
	}
	return nil, nil, nil
}

var branchAB = lazyre.New(`# branch\.ab \+(\d+) -(\d+)`)

func emptyStatus(isRepo bool) *jsonx.Object {
	return obj("isGitRepo", isRepo, "branch", nil, "upstream", nil, "ahead", 0, "behind", 0,
		"staged", []any{}, "unstaged", []any{}, "conflicted", []any{})
}

// parseCount is parseInt(s.trim(), 10) || 0.
func parseCount(s string) float64 {
	f, ok := jsParseInt(jsonx.TrimJS(s))
	if !ok {
		return 0
	}
	return f
}

func (g *git) status() (*jsonx.Object, error) {
	repo, err := g.isRepo()
	if err != nil {
		return nil, err
	}
	if !repo {
		return emptyStatus(false), nil
	}
	args := []string{"-c", "core.quotepath=false", "status", "--porcelain=v2", "--branch", "-u"}
	if g.ssh == nil {
		args = gitargs.Index(g.cwd, args...)
	}
	out, err := g.runTimeout(8*time.Second, args...)
	if errors.Is(err, errSpawn) {
		return nil, err
	}
	if err != nil {
		return emptyStatus(true), nil
	}
	var branch, upstream any
	var ahead, behind any = 0, 0
	// Git names an upstream whose tracking ref is gone too, but has no counts
	// for it: 0 ahead would read as pushed. A branch without commits has no
	// counts either, and can still pull.
	tracked := false
	staged, unstaged, conflicted := []any{}, []any{}, []any{}
	for _, line := range splitLines(out) {
		switch {
		case line == "# branch.oid (initial)":
			tracked = true
		case strings.HasPrefix(line, "# branch.head "):
			b := line[len("# branch.head "):]
			if b == "(detached)" {
				b = "HEAD (detached)"
			}
			branch = b
		case strings.HasPrefix(line, "# branch.upstream "):
			upstream = line[len("# branch.upstream "):]
		case strings.HasPrefix(line, "# branch.ab "):
			tracked = true
			if m := branchAB.FindStringSubmatch(line); m != nil {
				a, _ := jsParseInt(m[1])
				b, _ := jsParseInt(m[2])
				ahead, behind = a, b
			}
		default:
			s, u, err := parseStatusLine(line)
			if err != nil {
				return emptyStatus(true), nil
			}
			for _, c := range []*jsonx.Object{s, u} {
				if c == nil {
					continue
				}
				switch {
				case c.Val("status") == "conflicted":
					conflicted = append(conflicted, c)
				case c == s:
					staged = append(staged, c)
				default:
					unstaged = append(unstaged, c)
				}
			}
		}
	}
	if !tracked {
		upstream = nil
	}
	var remoteRef any = upstream
	if br, ok := branch.(string); ok {
		// Compare with where Push takes the branch.
		remote, err := g.branchRemote("refs/heads/" + br)
		if errors.Is(err, errSpawn) {
			return nil, err
		}
		if err != nil || remote == "" {
			if remote, err = g.defaultRemote(); err != nil {
				return nil, err
			}
		}
		if remote != "" {
			ref := remote + "/" + br
			_, err := g.runTimeout(3*time.Second, "rev-parse", "--verify", ref)
			if errors.Is(err, errSpawn) {
				return nil, err
			}
			if err == nil {
				remoteRef = ref
			}
		}
	}
	if ref, ok := remoteRef.(string); ok && ref != "" && branch != nil {
		a, err1 := g.runTimeout(3*time.Second, "rev-list", "--count", ref+"..HEAD")
		if errors.Is(err1, errSpawn) {
			return nil, err1
		}
		if err1 == nil {
			b, err2 := g.runTimeout(3*time.Second, "rev-list", "--count", "HEAD.."+ref)
			if errors.Is(err2, errSpawn) {
				return nil, err2
			}
			if err2 == nil {
				ahead, behind = parseCount(a), parseCount(b)
			}
		}
	}
	return obj("isGitRepo", true, "branch", branch, "upstream", upstream, "ahead", ahead, "behind", behind,
		"staged", staged, "unstaged", unstaged, "conflicted", conflicted), nil
}

// ---- log, diff ----------------------------------------------------------------

func (g *git) log(limit, skip string, refs ...string) ([]any, error) {
	args := []string{"log", "--format=%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P", "-" + limit, "--skip=" + skip}
	out, err := g.run(appendIf(args, refs...)...)
	if err != nil {
		return nil, err
	}
	commits := []any{}
	keys := []string{"hash", "shortHash", "message", "author", "authorEmail", "date"}
	for _, line := range splitLines(out) {
		f := strings.Split(line, "\x00")
		c := jsonx.NewObject()
		for i, k := range keys {
			if i < len(f) {
				c.Set(k, f[i])
			}
		}
		parents := []any{}
		if len(f) > 6 && f[6] != "" {
			for _, p := range strings.Split(f[6], " ") {
				parents = append(parents, p)
			}
		}
		c.Set("parentHashes", parents)
		commits = append(commits, c)
	}
	return commits, nil
}

func (g *git) diff(file string, staged bool) (string, error) {
	args := []string{"diff"}
	if staged {
		args = append(args, "--cached")
	}
	if file != "" {
		args = append(args, "--", file)
	}
	d, err := g.run(args...)
	if err != nil {
		return "", err
	}
	if file == "" || staged || jsonx.TrimJS(d) != "" {
		return d, nil
	}
	untracked, err := g.run("ls-files", "--others", "--exclude-standard", "--", file)
	if err != nil {
		return "", err
	}
	if jsonx.TrimJS(untracked) == "" {
		return d, nil
	}
	return g.runAllowed([]int{0, 1}, 0, "diff", "--no-index", "--", "/dev/null", file)
}

func (g *git) diffStats() (*jsonx.Object, error) {
	zero := obj("additions", 0, "deletions", 0, "filesChanged", 0)
	repo, err := g.isRepo()
	if err != nil {
		return nil, err
	}
	if !repo {
		return zero, nil
	}
	var add, del float64
	files := map[string]bool{}
	for _, args := range [][]string{{"diff", "--cached", "--numstat"}, {"diff", "--numstat"}} {
		out, err := g.run(args...)
		if errors.Is(err, errSpawn) {
			return nil, err
		}
		if err != nil {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			if jsonx.TrimJS(line) == "" {
				continue
			}
			parts := strings.Split(line, "\t")
			if len(parts) < 3 {
				continue
			}
			if parts[0] != "-" {
				add += parseCount2(parts[0])
			}
			if parts[1] != "-" {
				del += parseCount2(parts[1])
			}
			files[parts[2]] = true
		}
	}
	return obj("additions", add, "deletions", del, "filesChanged", len(files)), nil
}

// parseCount2 is parseInt(s, 10) || 0 (no trim: parseInt skips leading
// whitespace itself).
func parseCount2(s string) float64 {
	f, ok := jsParseInt(s)
	if !ok {
		return 0
	}
	return f
}

var statsRe = lazyre.New(`(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?`)

func (g *git) commitDetail(hash string) (*jsonx.Object, error) {
	out, err := g.run("log", "-1", "--format=%H%x00%h%x00%s%x00%b%x00%an%x00%ae%x00%aI%x00%P", hash)
	if err != nil {
		return nil, err
	}
	f := strings.Split(out, "\x00")
	if len(f) < 8 {
		return nil, errSpawn // Node throws a TypeError here; left to it.
	}
	parents := f[7]
	initial := jsonx.TrimJS(parents) == ""
	diffArgs := []string{"diff-tree", "-p", "--stat"}
	if initial {
		diffArgs = append(diffArgs, "--root")
	}
	diffOut, err := g.run(append(diffArgs, hash)...)
	if err != nil {
		return nil, err
	}
	var files, adds, dels float64
	if m := statsRe.FindStringSubmatch(diffOut); m != nil {
		files, _ = jsParseInt(m[1])
		if m[2] != "" {
			adds, _ = jsParseInt(m[2])
		}
		if m[3] != "" {
			dels, _ = jsParseInt(m[3])
		}
	}
	patchArgs := []string{"diff-tree", "-p"}
	if initial {
		patchArgs = append(patchArgs, "--root")
	}
	patch, err := g.run(append(patchArgs, hash)...)
	if err != nil {
		return nil, err
	}
	ph := []any{}
	if parents != "" {
		for _, p := range strings.Split(jsonx.TrimJS(parents), " ") {
			if p != "" {
				ph = append(ph, p)
			}
		}
	}
	t := jsonx.TrimJS
	return obj("hash", t(f[0]), "shortHash", t(f[1]), "message", t(f[2]), "body", t(f[3]), "author", t(f[4]),
		"authorEmail", t(f[5]), "date", t(f[6]), "parentHashes", ph, "diff", patch,
		"stats", obj("filesChanged", files, "additions", adds, "deletions", dels)), nil
}

// ---- branches, remotes, stashes ---------------------------------------------

func (g *git) branches() ([]any, error) {
	out, err := g.run("branch", "-a", "--format=%(HEAD)%(refname:short)%00%(upstream:short)%00%(refname:rstrip=-2)")
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, line := range splitLines(out) {
		f := strings.Split(line, "\x00")
		nameWithHead := f[0]
		name := ""
		if len(nameWithHead) > 0 {
			name = nameWithHead[1:]
		}
		b := obj("name", name, "current", strings.HasPrefix(nameWithHead, "*"), "remote", len(f) > 2 && f[2] == "refs/remotes")
		if len(f) > 1 && f[1] != "" {
			b.Set("upstream", f[1])
		}
		list = append(list, b)
	}
	return list, nil
}

var remoteRe = lazyre.New(`^(\S+)\s+(.+?)\s+\((fetch|push)\)$`)

func (g *git) remotes() ([]any, error) {
	out, err := g.runTimeout(3*time.Second, "remote", "-v")
	if err != nil {
		return nil, err
	}
	var order []string
	m := map[string]*jsonx.Object{}
	for _, line := range splitLines(out) {
		mm := remoteRe.FindStringSubmatch(line)
		if mm == nil {
			continue
		}
		r, ok := m[mm[1]]
		if !ok {
			r = obj("name", mm[1], "fetchUrl", "", "pushUrl", "")
			m[mm[1]] = r
			order = append(order, mm[1])
		}
		if mm[3] == "fetch" {
			r.Set("fetchUrl", mm[2])
		} else {
			r.Set("pushUrl", mm[2])
		}
	}
	list := []any{}
	for _, n := range order {
		list = append(list, m[n])
	}
	return list, nil
}

// defaultRemote is getDefaultRemote: the remote setting where the repository
// has it, else origin, else the first remote, else "" (errors read as none).
func (g *git) defaultRemote() (string, error) {
	name, err := g.selectRemote()
	if errors.Is(err, errSpawn) {
		return "", err
	}
	return name, nil
}

// Push must distinguish a failed lookup from a repository with no remotes.
func (g *git) selectRemote() (string, error) {
	rs, err := g.remotes()
	if err != nil {
		return "", err
	}
	var name string
	want := g.settings().Remote
	for _, r := range rs {
		n := r.(*jsonx.Object).Val("name").(string)
		if strings.HasPrefix(n, "-") {
			continue
		}
		if n == want {
			return want, nil
		}
		if name == "" || n == "origin" {
			name = n
		}
	}
	return name, nil
}

func (g *git) remoteDefaultBranch(remote string) (string, error) {
	prefix := "refs/remotes/" + remote + "/"
	out, err := g.run("symbolic-ref", prefix+"HEAD")
	if errors.Is(err, errSpawn) {
		return "", err
	}
	if err == nil {
		if branch, ok := strings.CutPrefix(jsonx.TrimJS(out), prefix); ok {
			return branch, nil
		}
	}
	bs, err := g.branches()
	if errors.Is(err, errSpawn) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	var names []string
	for _, b := range bs {
		o := b.(*jsonx.Object)
		n := o.Val("name").(string)
		if o.Val("remote") == true && strings.HasPrefix(n, remote+"/") {
			names = append(names, n)
		}
	}
	for _, d := range []string{"main", "master", "develop", "dev"} {
		for _, n := range names {
			if n == remote+"/"+d {
				return d, nil
			}
		}
	}
	if len(names) > 0 {
		return names[0][len(remote)+1:], nil
	}
	return "", nil
}

var stashRe = lazyre.New(`stash@\{(\d+)\}`)

func (g *git) stashes() ([]any, error) {
	out, err := g.run("stash", "list", "--format=%gd%x00%s%x00%aI")
	if errors.Is(err, errSpawn) {
		return nil, err
	}
	list := []any{}
	if err != nil {
		return list, nil
	}
	for _, line := range splitLines(out) {
		f := strings.Split(line, "\x00")
		m := stashRe.FindStringSubmatch(f[0])
		if m == nil {
			continue
		}
		idx, _ := jsParseInt(m[1])
		s := obj("index", idx)
		if len(f) > 1 {
			s.Set("message", f[1])
		}
		if len(f) > 2 {
			s.Set("date", f[2])
		}
		list = append(list, s)
	}
	return list, nil
}

// ---- worktrees ------------------------------------------------------------------

func (g *git) worktrees() ([]any, error) {
	out, err := g.run("worktree", "list", "--porcelain")
	if errors.Is(err, errSpawn) {
		return nil, err
	}
	list := []any{}
	if err != nil {
		return list, nil
	}
	for _, block := range strings.Split(out, "\n\n") {
		if jsonx.TrimJS(block) == "" {
			continue
		}
		var path, head string
		var branch any
		locked, isMain := false, false
		for _, line := range strings.Split(block, "\n") {
			if jsonx.TrimJS(line) == "" {
				continue
			}
			switch {
			case strings.HasPrefix(line, "worktree "):
				path = line[len("worktree "):]
				if len(list) == 0 {
					isMain = true
				}
			case strings.HasPrefix(line, "HEAD "):
				head = line[len("HEAD "):]
			case strings.HasPrefix(line, "branch "):
				ref := line[len("branch "):]
				branch = strings.TrimPrefix(ref, "refs/heads/")
			case line == "detached":
				branch = nil
			case strings.HasPrefix(line, "locked"):
				locked = true
			}
		}
		if path != "" && head != "" {
			list = append(list, obj("path", path, "head", head, "branch", branch, "isMain", isMain, "isLocked", locked))
		}
	}
	return list, nil
}

func (g *git) deleteWorktree(path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	if _, err := g.run(append(args, path)...); err != nil {
		return err
	}
	_, err := g.run("worktree", "prune")
	return err
}

// ---- rebase, conflicts --------------------------------------------------------

// rebaseResult is rebase/continueRebase's result shape.
func (g *git) rebaseResult(conflictKey string, args ...string) (*jsonx.Object, error) {
	_, err := g.run(args...)
	if err == nil {
		return obj("success", true, conflictKey, false), nil
	}
	if errors.Is(err, errSpawn) {
		return nil, err
	}
	msg := err.Error()
	if strings.Contains(msg, "CONFLICT") || strings.Contains(msg, "could not apply") {
		return obj("success", false, conflictKey, true), nil
	}
	return obj("success", false, conflictKey, false, "error", msg), nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (g *git) rebaseInProgress() bool {
	return g.exists(g.join(".git", "rebase-merge")) || g.exists(g.join(".git", "rebase-apply"))
}

func (g *git) readIntFile(p string) any {
	b, err := g.readFile(p)
	if err != nil {
		return errParse
	}
	f, ok := jsParseInt(jsonx.TrimJS(decodeUTF8(b)))
	if !ok {
		return nil // NaN serializes as null
	}
	return f
}

func (g *git) rebaseProgress() any {
	base := g.join(".git", "rebase-merge")
	if !g.exists(base) {
		base = g.join(".git", "rebase-apply")
		if !g.exists(base) {
			return nil
		}
	}
	msgnum, end := g.pathJoin(base, "msgnum"), g.pathJoin(base, "end")
	if !g.exists(msgnum) || !g.exists(end) {
		return nil
	}
	cur, total := g.readIntFile(msgnum), g.readIntFile(end)
	if cur == errParse || total == errParse {
		return nil
	}
	return obj("current", cur, "total", total)
}

func (g *git) conflicts() ([]any, error) {
	out, err := g.run("diff", "--name-only", "--diff-filter=U")
	if errors.Is(err, errSpawn) {
		return nil, err
	}
	list := []any{}
	if err != nil {
		return list, nil
	}
	for _, f := range strings.Split(jsonx.TrimJS(out), "\n") {
		if f == "" {
			continue
		}
		b, err := g.readFile(g.join(f))
		if err != nil {
			continue
		}
		show := func(stage string) (string, bool, error) {
			s, err := g.run("show", ":"+stage+":"+f)
			if errors.Is(err, errSpawn) {
				return "", false, err
			}
			return s, err == nil, nil
		}
		ours, _, err := show("2")
		if err != nil {
			return nil, err
		}
		theirs, _, err := show("3")
		if err != nil {
			return nil, err
		}
		base, hasBase, err := show("1")
		if err != nil {
			return nil, err
		}
		c := obj("path", f, "oursContent", ours, "theirsContent", theirs)
		if hasBase {
			c.Set("baseContent", base)
		}
		c.Set("conflictMarkers", decodeUTF8(b))
		list = append(list, c)
	}
	return list, nil
}
