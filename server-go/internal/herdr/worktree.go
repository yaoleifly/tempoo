package herdr

// G80: worktree.ts in Go. Herdr chats in a git worktree of their own: a
// new tab or workspace asked for with `worktree: true` gets a fresh branch
// checked out under ~/alma/worktrees/<repo>/<name> (as Alma's own chats
// do), and opens there. herdr's worktree.create isn't in Herdr Core, which
// takes the new workspaces when it runs, so git is run here, on the
// computer the workspace is on: this one, a WSL distro of it, or another
// machine of hc.

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// WorktreeSetting controls worktrees for new chats. A nil base uses the
// global preference and repository defaults; "HEAD" uses the current checkout.
type WorktreeSetting struct {
	On   bool
	Base *string
}

// Object is the setting as JSON: {on, base}.
func (s WorktreeSetting) Object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("on", s.On)
	if s.Base == nil {
		o.Set("base", nil)
	} else {
		o.Set("base", *s.Base)
	}
	return o
}

// WorktreePatch is set()'s Partial<WorktreeSetting>: On nil keeps it, and
// Base only counts when HasBase (base: undefined keeps it).
type WorktreePatch struct {
	On      *bool
	Base    any
	HasBase bool
}

type worktreeKept struct {
	on   bool
	base *string
	// folder is the workspace's folder when it was set: a workspace opened
	// again in it starts with the same choice.
	folder string
	at     float64
}

// maxWorktreeKept is MAX_KEPT.
const maxWorktreeKept = 500

// WorktreeSettings is HerdrWorktreeSettings, kept in a file
// (worktree-settings.json).
type WorktreeSettings struct {
	mu    sync.Mutex
	file  string
	kept  *jsonx.Object // id → *worktreeKept, in JS key order
	now   func() float64
	lower bool // folders told apart without case (Windows, macOS)
}

// NewWorktreeSettings reads file; now is Date.now (nil: the clock).
func NewWorktreeSettings(file string, now func() float64) *WorktreeSettings {
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	return &WorktreeSettings{file: file, kept: readWorktreeKept(file), now: now, lower: hostPaths().lower}
}

func (w *WorktreeSettings) folderKey(f string) string {
	t := f
	if len(f) > 1 {
		t = trailingSepRe.ReplaceAllString(f, "")
	}
	if w.lower {
		return strings.ToLower(t)
	}
	return t
}

func (w *WorktreeSettings) entry(id string) *worktreeKept {
	k, _ := w.kept.Val(id).(*worktreeKept)
	return k
}

// Get is get(): the workspace's setting, else the newest one kept for its
// folder; ok=false for neither.
func (w *WorktreeSettings) Get(workspaceID, folder string) (WorktreeSetting, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.get(workspaceID, folder)
}

func (w *WorktreeSettings) get(id, folder string) (WorktreeSetting, bool) {
	if id != "" {
		if own := w.entry(id); own != nil {
			return WorktreeSetting{own.on, own.base}, true
		}
	}
	if folder == "" {
		return WorktreeSetting{}, false
	}
	key := w.folderKey(folder)
	var best *worktreeKept
	for _, k := range w.kept.Keys() {
		e := w.entry(k)
		if e.folder != "" && w.folderKey(e.folder) == key && (best == nil || e.at > best.at) {
			best = e
		}
	}
	if best == nil {
		return WorktreeSetting{}, false
	}
	return WorktreeSetting{best.on, best.base}, true
}

// Set is set(): the patch over the workspace's setting (or its folder's),
// kept and written; an error for a base git could read as an option, with
// nothing changed.
func (w *WorktreeSettings) Set(workspaceID string, patch WorktreePatch, folder string) (WorktreeSetting, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	was, ok := w.get(workspaceID, folder)
	if !ok {
		was = WorktreeSetting{}
	}
	next := &worktreeKept{on: was.On, base: was.Base}
	if patch.On != nil {
		next.on = *patch.On
	}
	if patch.HasBase {
		b, err := NormalizeBase(patch.Base)
		if err != nil {
			return WorktreeSetting{}, err
		}
		next.base = b
	}
	next.folder = folder
	if next.folder == "" {
		if own := w.entry(workspaceID); own != nil {
			next.folder = own.folder
		}
	}
	// Strictly newer than any kept, so the folder's newest choice is this one.
	next.at = w.now()
	for _, k := range w.kept.Keys() {
		next.at = math.Max(next.at, w.entry(k).at+1)
	}
	w.kept.Set(workspaceID, next)
	if ids := w.kept.Keys(); len(ids) > maxWorktreeKept {
		sort.SliceStable(ids, func(i, j int) bool { return w.entry(ids[i]).at < w.entry(ids[j]).at })
		for _, id := range ids[:len(ids)-maxWorktreeKept] {
			w.kept.Delete(id)
		}
	}
	w.save()
	return WorktreeSetting{next.on, next.base}, nil
}

// Forget is forget(): a closed workspace's own entry goes; its folder's
// choice stays with the newest workspace there.
func (w *WorktreeSettings) Forget(workspaceID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.entry(workspaceID) == nil {
		return
	}
	w.kept.Delete(workspaceID)
	w.save()
}

func (w *WorktreeSettings) save() {
	out := jsonx.NewObject()
	for _, id := range w.kept.Keys() {
		e := w.entry(id)
		o := WorktreeSetting{e.on, e.base}.Object()
		if e.folder != "" {
			o.Set("folder", e.folder)
		}
		o.Set("at", e.at)
		out.Set(id, o)
	}
	if os.MkdirAll(filepath.Dir(w.file), 0o755) == nil {
		_ = os.WriteFile(w.file, jsonx.Marshal(out), 0o644)
	}
}

// readWorktreeKept is read(): a file that is not there, not JSON, or holds
// a base that is no branch name is no settings at all.
func readWorktreeKept(file string) *jsonx.Object {
	out := jsonx.NewObject()
	b, err := os.ReadFile(file)
	if err != nil {
		return out
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if err != nil {
		return out
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return out
	}
	for _, id := range o.Keys() {
		var raw *jsonx.Object
		switch x := o.Val(id).(type) {
		case *jsonx.Object:
			raw = x
		case []any:
			raw = jsonx.NewObject() // an array is an object with none of these
		default:
			continue
		}
		base, err := NormalizeBase(raw.Val("base"))
		if err != nil {
			return jsonx.NewObject()
		}
		e := &worktreeKept{on: raw.Val("on") == true, base: base}
		if f, ok := raw.Val("folder").(string); ok {
			e.folder = f
		}
		if at, ok := raw.Val("at").(float64); ok {
			e.at = at
		}
		out.Set(id, e)
	}
	return out
}

// NormalizeBase is normalizeBase: a base branch as given, trimmed, empty →
// nil; an error for what git could read as an option.
func NormalizeBase(v any) (*string, error) {
	s, ok := v.(string)
	if !ok {
		return nil, nil
	}
	t := jsonx.TrimJS(s)
	if t == "" {
		return nil, nil
	}
	if strings.HasPrefix(t, "-") || badBranch(t) {
		return nil, &WorktreeError{Code: "invalid_params", Message: "“" + t + "” isn’t a branch name."}
	}
	return &t, nil
}

// badBranch is /[\s~^:?*[\\\0]|\.\.|@\{/.
func badBranch(t string) bool {
	if strings.Contains(t, "..") || strings.Contains(t, "@{") {
		return true
	}
	for _, r := range t {
		if jsonx.IsJSSpace(r) || strings.ContainsRune("~^:?*[\\\x00", r) {
			return true
		}
	}
	return false
}

// WorktreeError is worktree.ts WorktreeError: invalid_params, not_git,
// no_folder, bad_base, git_failed or unsupported.
type WorktreeError struct {
	Code    string
	Message string
}

func (e *WorktreeError) Error() string { return e.Message }

// WorktreeScript is WORKTREE_SCRIPT: what makes the worktree, run with sh on
// the computer the folder is on: `sh -c SCRIPT sh <cwd> <base> <names…>`.
// The start point is found as fetchAndGetLatestRef (gitService.ts) finds
// it; the first name free as both a folder and a branch is taken, the branch
// after the prefix setting. ALMA_GIT_REMOTE, ALMA_GIT_BASE and
// ALMA_GIT_BRANCH_PREFIX are the Git workflow settings (gitprefs); a base
// given as an argument comes before the setting. It
// prints `OK\t<path>\t<branch>\t<prefix>`, prefix being where cwd is in the
// repo, or `ERR\t<code>\t<detail>`; before that, `STEP\t<step>\t<detail>`
// as it goes (WorktreeStep), for the page that waits on it.
const WorktreeScript = `
export GIT_TERMINAL_PROMPT=0 GIT_ASKPASS=true SSH_ASKPASS=true GCM_INTERACTIVE=never
cd "$1" 2>/dev/null || { printf 'ERR\tno_folder\t%s\n' "$1"; exit 0; }
git rev-parse --show-toplevel >/dev/null 2>&1 || { printf 'ERR\tnot_git\t%s\n' "$1"; exit 0; }
prefix=$(git rev-parse --show-prefix 2>/dev/null)
cd "$(git rev-parse --show-toplevel)" || exit 0
common=$(cd "$(git rev-parse --git-common-dir)" && pwd -P)
case "$common" in */.git) repo=$(basename "$(dirname "$common")") ;; *) repo=$(basename "$common" .git) ;; esac
printf 'STEP\trepo\t%s\n' "$repo"
base=$2
shift 2
remote=$({ [ -n "$ALMA_GIT_REMOTE" ] && git remote 2>/dev/null | grep -Fx -e "$ALMA_GIT_REMOTE"; } || git remote 2>/dev/null | grep -x origin || git remote 2>/dev/null | head -n 1)
want=
if [ -z "$base" ]; then
  if [ "$ALMA_GIT_BASE" = HEAD ]; then base=HEAD; else want=$ALMA_GIT_BASE; fi
fi
start=HEAD
if [ "$base" = HEAD ] || [ "$base" = head ]; then
  start=HEAD
elif [ -n "$remote" ]; then
  fh=$(git rev-parse --git-path FETCH_HEAD 2>/dev/null)
  if [ -z "$fh" ] || [ -z "$(find "$fh" -mmin -1 2>/dev/null)" ]; then
    printf 'STEP\tfetch\t%s\n' "$remote"
    git fetch --quiet "$remote" >/dev/null 2>&1 </dev/null
  fi
  if [ -n "$base" ]; then
    if git rev-parse --verify --quiet "refs/remotes/$remote/$base" >/dev/null; then start="$remote/$base"
    elif git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then start=$base
    else printf 'ERR\tbad_base\t%s\n' "$base"; exit 0; fi
  elif [ -n "$want" ] && git rev-parse --verify --quiet "refs/remotes/$remote/$want" >/dev/null; then start="$remote/$want"
  elif [ -n "$want" ] && git rev-parse --verify --quiet "$want^{commit}" >/dev/null; then start=$want
  else
    def=$(git symbolic-ref --quiet --short "refs/remotes/$remote/HEAD" 2>/dev/null)
    if [ -z "$def" ]; then
      git remote set-head "$remote" --auto >/dev/null 2>&1 </dev/null
      def=$(git symbolic-ref --quiet --short "refs/remotes/$remote/HEAD" 2>/dev/null)
    fi
    if [ -n "$def" ]; then start=$def
    else
      for b in main master; do
        if git rev-parse --verify --quiet "refs/remotes/$remote/$b" >/dev/null; then start="$remote/$b"; break; fi
      done
    fi
  fi
elif [ -n "$base" ]; then
  git rev-parse --verify --quiet "$base^{commit}" >/dev/null || { printf 'ERR\tbad_base\t%s\n' "$base"; exit 0; }
  start=$base
elif [ -n "$want" ] && git rev-parse --verify --quiet "$want^{commit}" >/dev/null; then start=$want
fi
printf 'STEP\tbase\t%s\n' "$start"
dir="${ALMA_WORKTREES_DIR:-$HOME/alma/worktrees}/$repo"
pre=$ALMA_GIT_BRANCH_PREFIX
up=$pre
while [ "$up" != "${up%/*}" ]; do
  up=${up%/*}
  git show-ref --verify --quiet "refs/heads/$up" && pre=
done
for name in "$@"; do
  [ -e "$dir/$name" ] && continue
  case "$name" in "$pre"*) branch=$name ;; *) branch=$pre$name ;; esac
  git show-ref --verify --quiet "refs/heads/$branch" && continue
  show="$dir/$name"
  if [ -n "$HOME" ]; then case "$show" in "$HOME"/*) show="~${show#"$HOME"}" ;; esac; fi
  printf 'STEP\tdir\t%s\n' "$show"
  mkdir -p "$dir" || { printf 'ERR\tgit_failed\tcannot make %s\n' "$dir"; exit 0; }
  printf 'STEP\tbranch\t%s\n' "$branch"
  if out=$(git worktree add --quiet -b "$branch" "$dir/$name" "$start" 2>&1 </dev/null); then
    printf 'OK\t%s\t%s\t%s\n' "$dir/$name" "$branch" "$prefix"
  else
    printf 'ERR\tgit_failed\t%s\n' "$(printf '%s' "$out" | tr '\n\t' '  ')"
  fi
  exit 0
done
printf 'ERR\tgit_failed\tno free name\n'
`

var notNameChar = lazyre.New(`[^a-z0-9-]`)

// worktreeNames is worktreeNames: a few names to try, adjective-animal as
// Alma's own worktrees are named.
func worktreeNames(n int) []string {
	seen := map[string]bool{}
	var out []string
	for len(out) < n {
		name := notNameChar.ReplaceAllString(workspaces.WorktreeName(), "")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// WorktreeStep is WorktreeStep: where making a worktree is, as the script
// says: repo (the repository's name), fetch (the remote being fetched),
// base (the start point), dir (the folder being made, ~ for home) and
// branch (the new one).
type WorktreeStep struct {
	Step   string
	Detail string
}

// parseWorktreeStep is parseWorktreeStep: a STEP line of the script.
func parseWorktreeStep(line string) (WorktreeStep, bool) {
	f := append(strings.Split(strings.TrimSuffix(line, "\r"), "\t"), "", "")
	if f[0] != "STEP" {
		return WorktreeStep{}, false
	}
	switch f[1] {
	case "repo", "fetch", "base", "dir", "branch":
		return WorktreeStep{Step: f[1], Detail: f[2]}, true
	}
	return WorktreeStep{}, false
}

// MadeWorktree is a worktree made: its checkout as the computer that opens
// the tab names it, its branch, and where to open the tab (the same folder
// of the repo the chat was asked for in).
type MadeWorktree struct {
	Path   string
	Branch string
	Cwd    string
}

// parseWorktreeOutput is parseWorktreeOutput: the script's answer.
func parseWorktreeOutput(stdout string, base *string) (dir, branch, prefix string, err error) {
	lines := strings.Split(stdout, "\n")
	line := ""
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if i < len(lines)-1 {
			l = strings.TrimSuffix(l, "\r")
		}
		if strings.HasPrefix(l, "OK\t") || strings.HasPrefix(l, "ERR\t") {
			line = l
			break
		}
	}
	f := append(strings.Split(line, "\t"), "", "", "")
	kind, a, b, c := f[0], f[1], f[2], f[3]
	if kind == "OK" && a != "" && b != "" {
		return a, b, c, nil
	}
	if kind == "ERR" {
		switch a {
		case "not_git":
			return "", "", "", &WorktreeError{"not_git", "This folder isn’t in a git repository, so it can’t have a worktree."}
		case "no_folder":
			return "", "", "", &WorktreeError{"no_folder", "The folder " + b + " isn’t there."}
		case "bad_base":
			name := b
			if base != nil {
				name = *base
			}
			return "", "", "", &WorktreeError{"bad_base", "The repository has no branch “" + name + "” to start the worktree from."}
		}
		detail := b
		if detail == "" {
			detail = "unknown error"
		}
		return "", "", "", &WorktreeError{"git_failed", jsonx.TrimJS("git couldn’t make the worktree: " + detail)}
	}
	return "", "", "", &WorktreeError{"git_failed", "git couldn’t make the worktree."}
}

var winRootRe = lazyre.New(`^[A-Za-z]:|^\\\\`)

// joinPrefix is joinPrefix: <root>/<prefix> in the path style of root
// (posix, or Windows for a UNC or drive root).
func joinPrefix(root, prefix string) string {
	var parts []string
	for _, p := range strings.Split(prefix, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return root
	}
	sep := "/"
	if winRootRe.MatchString(root) {
		sep = `\`
	}
	return trailingSepRe.ReplaceAllString(root, "") + sep + strings.Join(parts, sep)
}

// WorktreeRunner runs the script with its arguments: its stdout.
type WorktreeRunner func(args []string, timeout time.Duration) (string, error)

// MakeWorktreeOptions is makeWorktree's opts. Platform is a GOOS (empty:
// this one); Names empty: a few made up.
type MakeWorktreeOptions struct {
	Cwd      string
	Base     *string
	Machine  string
	Exec     MachineExec
	Names    []string
	Platform string
	Run      WorktreeRunner
	// OnStep hears each step as the script takes it (not from another
	// machine, whose output comes at the end).
	OnStep func(WorktreeStep)
	// WorktreesDir is where this computer's worktrees go (Settings →
	// "Worktree folder", worktreedir.Dir), handed to the script as
	// ALMA_WORKTREES_DIR; "" leaves the script its own. Not for another
	// machine or a WSL distro, whose folders this computer's path doesn't
	// name.
	WorktreesDir string
	// Git is the Git workflow settings, for a folder on any computer: they
	// go before the script (worktreeGitVars).
	Git gitprefs.Prefs
}

// worktreeTimeout is makeWorktree's timeoutMs.
const worktreeTimeout = 90 * time.Second

// MakeWorktree is makeWorktree: a worktree for a chat asked for in
// opts.Cwd, on the computer that folder is on: opts.Machine (another one
// of hc's), else this one, where a \\wsl.localhost folder is made inside
// its distro. Windows' own folders need Git for Windows' sh. A folder that
// is in no repository but holds a few gets a folder with a worktree of each
// (FolderWorktreeScript).
func MakeWorktree(opts MakeWorktreeOptions) (MadeWorktree, error) {
	names := opts.Names
	if len(names) == 0 {
		names = worktreeNames(8)
	}
	var onLine func(string)
	if opts.OnStep != nil {
		onStep := opts.OnStep
		onLine = func(line string) {
			if st, ok := parseWorktreeStep(line); ok {
				func() {
					defer func() { _ = recover() }() // a listener's trouble isn't the worktree's
					onStep(st)
				}()
			}
		}
	}
	sh := ShWhere{Cwd: opts.Cwd, ToHost: func(p string) string { return p }}
	run := opts.Run
	if run == nil {
		var err error
		if sh, err = shWhere(opts.Cwd, opts.Machine, opts.Exec, opts.Platform, opts.WorktreesDir, onLine); err != nil {
			return MadeWorktree{}, err
		}
		run = func(args []string, timeout time.Duration) (string, error) {
			return sh.Run(worktreeGitVars(opts.Git)+WorktreeScript, args, timeout)
		}
	}
	base := ""
	if opts.Base != nil {
		base = *opts.Base
	}
	args := append([]string{sh.Cwd, base}, names...)
	out, err := run(args, worktreeTimeout)
	if err != nil {
		return MadeWorktree{}, err
	}
	dir, branch, prefix, err := parseWorktreeOutput(out, opts.Base)
	if no, ok := err.(*WorktreeError); ok && no.Code == "not_git" && sh.Run != nil {
		// In no repository: a folder that holds a few gets one of each.
		if out, err = sh.Run(worktreeGitVars(opts.Git)+FolderWorktreeScript, args, worktreeTimeout); err != nil {
			return MadeWorktree{}, err
		}
		dir, branch, prefix, err = parseWorktreeOutput(out, opts.Base)
	}
	if err != nil {
		return MadeWorktree{}, err
	}
	p := sh.ToHost(dir)
	return MadeWorktree{Path: p, Branch: branch, Cwd: joinPrefix(p, prefix)}, nil
}

// worktreeGitVars is the Git workflow settings as the scripts read them,
// set in the script's own text: an environment doesn't reach another machine
// or a WSL distro. "" with none set.
func worktreeGitVars(p gitprefs.Prefs) string {
	if p.Remote == "" && p.BaseBranch == "" && p.BranchPrefix == "" {
		return ""
	}
	return "ALMA_GIT_REMOTE=" + machineShq(p.Remote) + " ALMA_GIT_BASE=" + machineShq(p.BaseBranch) + " ALMA_GIT_BRANCH_PREFIX=" + machineShq(p.BranchPrefix)
}

// worktreeMaxBuffer is execFile's maxBuffer: 1 MiB of stdout at most.
const worktreeMaxBuffer = 1 << 20

// worktreesDirEnv is ALMA_WORKTREES_DIR=dir for the script, none for "".
func worktreesDirEnv(dir string) []string {
	if dir == "" {
		return nil
	}
	return []string{"ALMA_WORKTREES_DIR=" + dir}
}

// runWorktreeFile is runFile: stdout, even of a run that failed; an error
// only when it wrote nothing. onLine, when set, hears each line as it comes;
// env is added to this process's environment.
func runWorktreeFile(file string, args []string, timeout time.Duration, onLine func(string), env ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	worktreeProcAttr(cmd)
	var out []byte
	var err error
	if onLine == nil {
		out, err = cmd.Output()
	} else {
		w := &lineTee{onLine: onLine}
		cmd.Stdout = w
		err = cmd.Run()
		out = w.all
	}
	if len(out) > worktreeMaxBuffer {
		out = out[:worktreeMaxBuffer]
	}
	if err != nil && len(out) == 0 {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return "", &WorktreeError{"git_failed", "git couldn’t make the worktree: " + err.Error()}
	}
	return jsonx.DecodeUTF8(out), nil
}

// lineTee keeps what is written and hands on each whole line.
type lineTee struct {
	all    []byte
	held   []byte
	onLine func(string)
}

func (t *lineTee) Write(p []byte) (int, error) {
	t.all = append(t.all, p...)
	t.held = append(t.held, p...)
	for {
		i := bytes.IndexByte(t.held, '\n')
		if i < 0 {
			break
		}
		t.onLine(string(t.held[:i]))
		t.held = t.held[i+1:]
	}
	return len(p), nil
}

var (
	shOnce sync.Once
	shSeen string
)

// gitForWindowsSh is gitForWindowsSh: Git for Windows' sh.exe, next to the
// git.exe on PATH ("": none). Looked for once.
func gitForWindowsSh() string {
	shOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "where.exe", "git")
		worktreeProcAttr(cmd)
		out, err := cmd.Output()
		if err != nil {
			return
		}
		for _, g := range strings.Split(string(out), "\n") {
			g = strings.TrimSpace(g)
			if g == "" {
				continue
			}
			// <Git>\cmd\git.exe or <Git>\bin\git.exe or <Git>\mingw64\bin\git.exe
			dir := winDir(g)
			for i := 0; i < 3; i++ {
				c := dir + `\bin\sh.exe`
				if _, err := os.Stat(c); err == nil {
					shSeen = c
					return
				}
				dir = winDir(dir)
			}
		}
	})
	return shSeen
}

var msysDriveRe = lazyre.New(`^/([a-zA-Z])(/.*)?$`)

// windowsPathOfMsys is windowsPathOfMsys: /c/Users/x (MSYS) → C:\Users\x.
func windowsPathOfMsys(p string) string {
	if m := msysDriveRe.FindStringSubmatch(p); m != nil && !strings.ContainsAny(p, "\n\r\u2028\u2029") {
		rest := `\`
		if m[2] != "" {
			rest = strings.ReplaceAll(m[2], "/", `\`)
		}
		return strings.ToUpper(m[1]) + ":" + rest
	}
	return strings.ReplaceAll(p, "/", `\`)
}

// gitSeen is one look at a folder: repo is nil while the first answer
// from another machine is awaited.
type gitSeen struct {
	at   float64
	repo *bool
	// main: the repository's own folder when this one is in a worktree of
	// it, "" otherwise.
	main string
}

// GitRepoCache is GitRepoCache: whether folders are in a git repository,
// for the clients' worktree switch, or hold a few (worktree_folder.go). A folder on this computer is looked at
// once a minute at most (a .git up its path); one on another machine is
// asked about through hc, and the answer comes later (onChange).
type GitRepoCache struct {
	mu       sync.Mutex
	seen     map[string]gitSeen
	onChange func()
	exec     func() MachineExec
	ttlMs    float64
	now      func() float64
	// goFn runs the ask of another machine (nil: a goroutine).
	goFn func(func())
}

// NewGitRepoCache: ttlMs 0 is a minute; now nil is the clock.
func NewGitRepoCache(onChange func(), exec func() MachineExec, ttlMs float64, now func() float64) *GitRepoCache {
	if ttlMs == 0 {
		ttlMs = 60_000
	}
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	return &GitRepoCache{seen: map[string]gitSeen{}, onChange: onChange, exec: exec, ttlMs: ttlMs, now: now}
}

// IsRepo is isRepo(): what is known now; a look that is due is taken
// (another machine's is asked once at a time, the old answer standing
// meanwhile).
func (c *GitRepoCache) IsRepo(cwd, machine string) bool {
	repo, _ := c.Look(cwd, machine)
	return repo
}

// Look is IsRepo with the main folder of the repository cwd is a worktree
// of ("" for the main folder itself).
func (c *GitRepoCache) Look(cwd, machine string) (repo bool, main string) {
	key := machine + "\x00" + cwd
	now := c.now()
	c.mu.Lock()
	s, had := c.seen[key]
	was := had && s.repo != nil && *s.repo
	if had {
		ttl := c.ttlMs
		switch {
		case s.repo == nil:
			ttl = 5 * 60_000
		case machine != "":
			ttl = 10 * c.ttlMs
		}
		if now-s.at < ttl {
			c.mu.Unlock()
			return was, s.main
		}
	}
	if machine == "" {
		c.mu.Unlock()
		repo, main := hasGitUp(cwd), worktreeMainUp(cwd)
		if !repo {
			repo, main = folderLook(cwd)
		}
		c.mu.Lock()
		c.seen[key] = gitSeen{at: now, repo: &repo, main: main}
		c.mu.Unlock()
		return repo, main
	}
	exec := c.exec()
	if exec == nil {
		c.mu.Unlock()
		return was, s.main
	}
	var keep *bool
	if had {
		keep = s.repo
	}
	c.seen[key] = gitSeen{at: now, repo: keep, main: s.main}
	goFn := c.goFn
	c.mu.Unlock()
	ask := func() {
		r, err := exec(machine, "git -C "+machineShq(cwd)+" rev-parse --is-inside-work-tree --git-dir || sh -c "+machineShq(folderProbe)+" sh "+machineShq(cwd), 10)
		if err != nil {
			return
		}
		in, gitDir, _ := strings.Cut(jsonx.TrimJS(string(r.Stdout)), "\n")
		repo, main := r.Code == 0 && jsonx.TrimJS(in) == "true", ""
		if folder, ok := strings.CutPrefix(in, "FOLDER"); ok && r.Code == 0 {
			repo, main = true, jsonx.TrimJS(folder)
		} else if repo {
			main = mainOfGitDir(gitDir)
		}
		c.mu.Lock()
		before := c.seen[key]
		c.seen[key] = gitSeen{at: c.now(), repo: &repo, main: main}
		c.mu.Unlock()
		if (before.repo == nil || *before.repo != repo || before.main != main) && c.onChange != nil {
			c.onChange()
		}
	}
	if goFn != nil {
		goFn(ask)
	} else {
		go ask()
	}
	return was, s.main
}

// hasGitUp is hasGitUp: a .git (folder or file) in cwd or a folder above it.
func hasGitUp(cwd string) bool {
	dir := cwd
	for i := 0; i < 64; i++ {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
	return false
}
