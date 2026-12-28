package herdr

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A folder that is in no repository and holds a few, as a backend and a
// frontend side by side (X: @SeabornLi). A worktree of it is a folder of
// its own with a worktree of every repository, all on one new branch:
// <worktrees dir>/<folder>/<name>/<repo>. The files beside the
// repositories (AGENTS.md, a compose file) are copied, and folderMark in
// the new folder says what was made, so that only what Alma made is ever
// removed.

const (
	// folderMark is the file in a folder of worktrees: tab-separated
	// lines `folder <main folder>`, `branch <name>`, `repo <name>` and
	// `copy <checksum> <name>`.
	folderMark = ".alma-worktree"
	// maxFolderRepos: a folder with more is a place for projects, not one.
	maxFolderRepos = 12
	// maxFolderEntries: a folder with more isn't looked through.
	maxFolderEntries = 500
)

// folderRepos is the repositories directly in cwd, by name; none for the
// home folder, one above it, or the Mac's Desktop, Documents and Downloads
// (looking in there makes macOS ask).
func folderRepos(cwd string) []string {
	if cwd == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || inFolder(home, cwd) {
		return nil
	}
	if runtime.GOOS == "darwin" && filepath.Dir(filepath.Clean(cwd)) == filepath.Clean(home) && slices.Contains([]string{"Desktop", "Documents", "Downloads"}, filepath.Base(cwd)) {
		return nil
	}
	f, err := os.Open(cwd)
	if err != nil {
		return nil
	}
	defer f.Close()
	ents, _ := f.ReadDir(maxFolderEntries + 1)
	if len(ents) > maxFolderEntries {
		return nil
	}
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") || !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(cwd, e.Name(), ".git")); err == nil {
			out = append(out, e.Name())
		}
	}
	if len(out) > maxFolderRepos {
		return nil
	}
	slices.Sort(out)
	return out
}

// folderMain is the main folder of the folder of worktrees dir is, as this
// computer names it; "" when dir is none.
func folderMain(dir string) string {
	p := filepath.Join(dir, folderMark)
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if main, ok := strings.CutPrefix(line, "folder\t"); ok {
			main = strings.TrimSuffix(main, "\r")
			if runtime.GOOS != "windows" || main == "" {
				return main
			}
			if distro, _, ok := wslGuestFolder(dir); ok {
				return wslHostPath(distro)(main)
			}
			return filepath.Clean(windowsPathOfMsys(main))
		}
	}
	return ""
}

// folderMainUp is folderMain of dir or of a folder above it.
func folderMainUp(dir string) string {
	for i := 0; i < 64 && dir != ""; i++ {
		if main := folderMain(dir); main != "" {
			return main
		}
		up := filepath.Dir(dir)
		if up == dir {
			break
		}
		dir = up
	}
	return ""
}

// folderLook is GitRepoCache's look at a folder on this computer that is
// in no repository: whether it holds a few, and the main folder when it is
// a folder of worktrees.
func folderLook(cwd string) (repos bool, main string) {
	if len(folderRepos(cwd)) == 0 {
		return false, ""
	}
	return true, folderMain(cwd)
}

// wslHostPath turns a path in a WSL distro into the one Windows opens.
func wslHostPath(distro string) func(string) string {
	return func(p string) string { return `\\wsl.localhost\` + distro + strings.ReplaceAll(p, "/", `\`) }
}

// folderProbe is folderLook in sh, for another machine: `FOLDER\t<main>`,
// or nothing and exit 1.
var folderProbe = `cd "$1" 2>/dev/null || exit 1
here=$(pwd -P)
home=$(cd 2>/dev/null && pwd -P)
case "$home/" in "${here%/}"/*) exit 1 ;; esac
n=0
for d in */; do [ -e "${d}.git" ] && n=$((n+1)); done
[ "$n" -ge 1 ] && [ "$n" -le ` + strconv.Itoa(maxFolderRepos) + ` ] || exit 1
printf 'FOLDER\t%s\n' "$([ -f ` + folderMark + ` ] && awk -F '\t' '$1 == "folder" { print $2; exit }' ` + folderMark + `)"`

// folderSh is what the scripts below share.
var folderSh = `
export GIT_TERMINAL_PROMPT=0 GIT_ASKPASS=true SSH_ASKPASS=true GCM_INTERACTIVE=never
mark=` + folderMark + `
fail() { printf 'ERR\t%s\t%s\n' "$1" "$(printf '%s' "$2" | tr '\n\t' '  ')"; exit 0; }
field() { awk -F '\t' -v k="$1" '$1 == k { print $2; exit }' "$2"; }
sum_of() {
  if [ -L "$1" ]; then readlink "$1" | cksum
  elif [ -d "$1" ]; then (cd "$1" && find . -type f ! -name settings.local.json ! -name .DS_Store -exec cksum {} + | LC_ALL=C sort | cksum)
  else cksum <"$1"; fi | tr ' \t' '--'
}
`

// FolderWorktreeScript makes a folder of worktrees: `sh -c SCRIPT sh <cwd>
// <base> <names…>`, with WorktreeScript's answers. Each repository starts
// where WorktreeScript would start it; one without the base branch asked
// for starts from its default branch, and only when none has it is it
// bad_base. When one can't be made, the others go again.
var FolderWorktreeScript = folderSh + `
cd "$1" 2>/dev/null || fail no_folder "$1"
here=$(pwd -P)
base=$2
shift 2
names="$*"
want=
if [ -z "$base" ]; then
  if [ "$ALMA_GIT_BASE" = HEAD ]; then base=HEAD; else want=$ALMA_GIT_BASE; fi
fi
home=$(cd 2>/dev/null && pwd -P)
case "$home/" in "${here%/}"/*) fail not_git "$here" ;; esac
# One of each repository: a worktree beside its own repository is no other.
common_of() { (cd "$1" 2>/dev/null && cd "$(git rev-parse --git-common-dir)" 2>/dev/null && pwd -P); }
own=
for d in */; do [ -d "${d}.git" ] && own="$own|$(common_of "$d")|"; done
set --
for d in */; do
  d=${d%/}
  [ -e "$d/.git" ] || continue
  if ! out=$(git -C "$d" rev-parse --git-dir 2>&1); then
    case "$out" in *dubious*) fail git_failed "$d: $out" ;; esac
    continue
  fi
  git -C "$d" rev-parse --verify --quiet 'HEAD^{commit}' >/dev/null 2>&1 || continue
  if [ ! -d "$d/.git" ]; then
    c=$(common_of "$d")
    case "$own" in *"|$c|"*) continue ;; esac
    own="$own|$c|"
  fi
  set -- "$@" "$d"
done
[ $# -ge 1 ] && [ $# -le ` + strconv.Itoa(maxFolderRepos) + ` ] || fail not_git "$here"
main=$here
if [ -f "$mark" ]; then m=$(field folder "$mark"); [ -n "$m" ] && main=$m; fi
folder=$(basename "$main")
all=
for d in "$@"; do all="$all, $d"; done
printf 'STEP\trepo\t%s\n' "$folder (${all#, })"
tmp=$(mktemp -d 2>/dev/null) || fail git_failed 'cannot make a temporary folder'
trap 'rm -rf "$tmp"' EXIT
remote_of() { { [ -n "$ALMA_GIT_REMOTE" ] && git -C "$1" remote 2>/dev/null | grep -Fx -e "$ALMA_GIT_REMOTE"; } || git -C "$1" remote 2>/dev/null | grep -x origin || git -C "$1" remote 2>/dev/null | head -n 1; }
case "$base" in HEAD | head) ;; *)
  said=
  for d in "$@"; do
    r=$(remote_of "$d")
    [ -n "$r" ] || continue
    (cd "$d" && fh=$(git rev-parse --git-path FETCH_HEAD 2>/dev/null) && [ -n "$fh" ] && [ -n "$(find "$fh" -mmin -1 2>/dev/null)" ]) && continue
    [ -n "$said" ] || printf 'STEP\tfetch\t%s\n' "$r"
    said=1
    git -C "$d" fetch --quiet "$r" >/dev/null 2>&1 </dev/null &
  done
  wait
  ;;
esac
start_of() (
  cd "$1" || exit 1
  case "$base" in HEAD | head) echo HEAD; exit 0 ;; esac
  r=$(remote_of .)
  none=0
  if [ -n "$base" ]; then
    if [ -n "$r" ] && git rev-parse --verify --quiet "refs/remotes/$r/$base" >/dev/null; then echo "$r/$base"; exit 0; fi
    if git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then echo "$base"; exit 0; fi
    none=1
  elif [ -n "$want" ]; then
    if [ -n "$r" ] && git rev-parse --verify --quiet "refs/remotes/$r/$want" >/dev/null; then echo "$r/$want"; exit 0; fi
    if git rev-parse --verify --quiet "$want^{commit}" >/dev/null; then echo "$want"; exit 0; fi
  fi
  start=HEAD
  if [ -n "$r" ]; then
    def=$(git symbolic-ref --quiet --short "refs/remotes/$r/HEAD" 2>/dev/null)
    if [ -z "$def" ]; then
      git remote set-head "$r" --auto >/dev/null 2>&1 </dev/null
      def=$(git symbolic-ref --quiet --short "refs/remotes/$r/HEAD" 2>/dev/null)
    fi
    if [ -n "$def" ]; then start=$def
    else
      for b in main master; do
        if git rev-parse --verify --quiet "refs/remotes/$r/$b" >/dev/null; then start="$r/$b"; break; fi
      done
    fi
  fi
  echo "$start"
  exit $none
)
i=0 found= all= first= mixed=
for d in "$@"; do
  i=$((i+1))
  if s=$(start_of "$d"); then found=1; fi
  printf '%s\n' "$s" >"$tmp/$i"
  all="$all, $d: $s"
  [ "$i" = 1 ] && first=$s
  [ "$s" = "$first" ] || mixed=1
done
[ -n "$found" ] || fail bad_base "$base"
[ -n "$mixed" ] && first=${all#, }
printf 'STEP\tbase\t%s\n' "$first"
dir="${ALMA_WORKTREES_DIR:-$HOME/alma/worktrees}/$folder"
pre=$ALMA_GIT_BRANCH_PREFIX
up=$pre
while [ "$up" != "${up%/*}" ]; do
  up=${up%/*}
  for d in "$@"; do git -C "$d" show-ref --verify --quiet "refs/heads/$up" && pre=; done
done
for name in $names; do
  [ -e "$dir/$name" ] && continue
  case "$name" in "$pre"*) branch=$name ;; *) branch=$pre$name ;; esac
  taken=
  for d in "$@"; do git -C "$d" show-ref --verify --quiet "refs/heads/$branch" && taken=1; done
  [ -z "$taken" ] || continue
  made="$dir/$name"
  show=$made
  if [ -n "$HOME" ]; then case "$show" in "$HOME"/*) show="~${show#"$HOME"}" ;; esac; fi
  printf 'STEP\tdir\t%s\n' "$show"
  mkdir -p "$dir" 2>/dev/null && mkdir "$made" 2>/dev/null || fail git_failed "cannot make $made"
  printf 'STEP\tbranch\t%s\n' "$branch"
  i=0
  for d in "$@"; do
    i=$((i+1))
    (
      if out=$(git -C "$d" branch --quiet "$branch" "$(cat "$tmp/$i")" 2>&1 </dev/null) && : >"$tmp/$i.new" &&
        out=$(git -C "$d" worktree add --quiet "$made/$d" "$branch" 2>&1 </dev/null); then : >"$tmp/$i.ok"
      else printf '%s: %s ' "$d" "$out" >"$tmp/$i.err"; fi
    ) >/dev/null 2>&1 &
  done
  wait
  i=0 err=
  for d in "$@"; do
    i=$((i+1))
    [ -e "$tmp/$i.ok" ] || err="$err$(cat "$tmp/$i.err" 2>/dev/null || echo "$d")"
  done
  if [ -n "$err" ]; then
    i=0
    for d in "$@"; do
      i=$((i+1))
      [ -e "$tmp/$i.new" ] || continue
      git -C "$d" worktree remove --force "$made/$d"
      git -C "$d" branch -D "$branch"
    done >/dev/null 2>&1
    rmdir "$made" 2>/dev/null
    fail git_failed "$err"
  fi
  {
    printf 'folder\t%s\nbranch\t%s\n' "$main" "$branch"
    for d in "$@"; do printf 'repo\t%s\n' "$d"; done
    for f in * .[!.]*; do
      case "$f" in "$mark" | .DS_Store | .env | .env.* | .git) continue ;; esac
      if [ -L "$f" ]; then [ -e "$f" ] && [ ! -e "$f/.git" ] || continue
      elif [ -d "$f" ]; then
        case "$f" in .agents | .claude | .codex | .cursor | .gemini | .opencode | .pi) ;; *) continue ;; esac
        [ -e "$f/worktrees" ] && continue
        [ "$(du -sk "$f" 2>/dev/null | awk '{ print $1; exit }')" -le 1024 ] 2>/dev/null || continue
      else [ -f "$f" ] && [ -n "$(find "./$f" -prune -size -2049 2>/dev/null)" ] || continue
      fi
      cp -RPp "./$f" "$made/$f" 2>/dev/null || continue
      # A link to somewhere beside the folder still leads there.
      if [ -L "$f" ] && [ ! -e "$made/$f" ]; then ln -sfn "$here/$(readlink "$f")" "$made/$f"; fi
      printf 'copy\t%s\t%s\n' "$(sum_of "$made/$f")" "$f"
    done
  } >"$made/$mark"
  printf 'OK\t%s\t%s\t\n' "$made" "$branch"
  exit 0
done
fail git_failed 'no free name'
`

// folderListScript lists a folder's worktrees, asked for in it or in one of
// them: `WT\t<folder>\t<branch>\t<here>`, the main folder first (its branch
// when every repository is on the same one), here on the one asked in.
var folderListScript = folderSh + `
cd "$1" 2>/dev/null || fail no_folder "$1"
here=$(pwd -P)
main=$here
if [ -f "$mark" ]; then m=$(field folder "$mark"); [ -n "$m" ] && main=$m; fi
cd "$main" 2>/dev/null || fail no_folder "$main"
set --
for d in */; do [ -e "${d}.git" ] && set -- "$@" "${d%/}"; done
[ $# -ge 1 ] || fail not_git "$main"
on= mixed=
for d in "$@"; do
  b=$(git -C "$d" symbolic-ref --quiet --short HEAD 2>/dev/null)
  [ -n "$on" ] || on=$b
  [ "$b" = "$on" ] || mixed=1
done
[ -z "$mixed" ] || on=
wt() { printf 'WT\t%s\t%s\t%s\n' "$1" "$2" "$([ "$1" = "$here" ] && echo here)"; }
wt "$main" "$on"
for d in "$@"; do git -C "$d" worktree list --porcelain 2>/dev/null | sed -n 's/^worktree //p'; done | while IFS= read -r p; do
  g=$(dirname "$p")
  [ -f "$g/$mark" ] && printf '%s\n' "$g"
done | LC_ALL=C sort -u | while IFS= read -r g; do
  [ "$(field folder "$g/$mark")" = "$main" ] && wt "$g" "$(field branch "$g/$mark")"
done
`

// folderRemoveScript removes a folder of worktrees, `sh -c SCRIPT sh
// <folder> <check|remove>`: nothing goes unless every repository's
// worktree is clean, on a branch and not locked, and the files beside them
// are as they were copied. What git ignores goes with the folder, as in
// any worktree. `OK`, or why not.
var folderRemoveScript = folderSh + `
cd "$1" 2>/dev/null || fail no_folder "$1"
[ -f "$mark" ] || fail not_worktree "$1"
here=$(pwd)
mode=$2
set --
for f in * .[!.]*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  case "$f" in "$mark" | .DS_Store | node_modules) continue ;; esac
  if [ -f "$f/.git" ] && F=$f awk -F '\t' '$1 == "repo" && $2 == ENVIRON["F"] { ok = 1 } END { exit !ok }' "$mark"; then
    set -- "$@" "$f"
    at=$(git -C "$f" rev-parse --absolute-git-dir 2>&1) || fail git_failed "$f: $at"
    [ -e "$at/locked" ] && fail locked "$f"
    out=$(git -C "$f" status --porcelain --untracked-files=normal 2>&1) || fail git_failed "$f: $out"
    [ -z "$out" ] || fail dirty "$f"
    if ! git -C "$f" symbolic-ref --quiet HEAD >/dev/null; then
      [ -n "$(git -C "$f" for-each-ref --count=1 --contains HEAD 2>/dev/null)" ] || fail detached "$f"
    fi
    continue
  fi
  was=$(F=$f awk -F '\t' '$1 == "copy" && $3 == ENVIRON["F"] { print $2; exit }' "$mark")
  [ -n "$was" ] && [ "$was" = "$(sum_of "./$f")" ] || fail dirty "$f"
done
if [ "$mode" = remove ]; then
  for f in "$@"; do
    common=$(cd "$f" && cd "$(git rev-parse --git-common-dir)" && pwd -P) || fail git_failed "$f"
    cd / || exit 0
    out=$(git --git-dir="$common" worktree remove "$here/$f" 2>&1 </dev/null) || fail git_failed "$f: $out"
    cd "$here" || exit 0
  done
  for f in * .[!.]*; do
    case "$f" in "$mark") continue ;; esac
    [ -e "$f" ] || [ -L "$f" ] || continue
    rm -rf "./$f"
  done
  rm -f "./$mark"
  cd / || exit 0
  out=$(rmdir "$here" 2>&1) || fail git_failed "$out"
fi
printf 'OK\t%s\n' "$here"
`

// folderAnswer is the last OK or ERR line of a script above.
func folderAnswer(out string) error {
	kind, code, detail := "", "", ""
	for _, line := range strings.Split(out, "\n") {
		f := append(strings.Split(strings.TrimSuffix(line, "\r"), "\t"), "", "")
		if f[0] == "OK" || f[0] == "ERR" {
			kind, code, detail = f[0], f[1], f[2]
		}
	}
	if kind == "OK" {
		return nil
	}
	in := detail
	if i := strings.IndexByte(in, ':'); i > 0 {
		in = in[:i]
	}
	switch code {
	case "no_folder":
		return &WorktreeError{code, "The folder " + detail + " isn’t there."}
	case "not_git":
		return &WorktreeError{code, "This folder isn’t in a git repository, so it can’t have a worktree."}
	case "not_worktree":
		return &WorktreeError{code, "This workspace isn’t in a worktree of its own."}
	case "locked":
		return &WorktreeError{code, "The worktree of " + in + " is locked: `git worktree unlock` it first."}
	case "dirty":
		return &WorktreeError{code, in + " has changes that aren’t committed."}
	case "detached":
		return &WorktreeError{code, in + " has commits that are on no branch."}
	}
	if detail == "" {
		detail = "git failed"
	}
	return &WorktreeError{"git_failed", jsonx.TrimJS(detail)}
}

// folderWorktrees is worktreesOf for a folder of repositories: the list,
// which of them is cwd (-1), and what turns a path in it into this
// computer's.
func folderWorktrees(cwd, machine string, exec MachineExec) (list []Worktree, here int, toHost func(string) string, err error) {
	sh, err := shWhere(cwd, machine, exec, "", "", nil)
	if err != nil {
		return nil, -1, nil, err
	}
	out, err := sh.Run(folderListScript, []string{sh.Cwd}, worktreeGitTimeout)
	if err != nil {
		return nil, -1, nil, err
	}
	here = -1
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if f[0] != "WT" || len(f) != 4 {
			continue
		}
		if f[3] != "" {
			here = len(list)
		}
		list = append(list, Worktree{Path: f[1], Branch: f[2], Main: len(list) == 0, Folder: true})
	}
	if len(list) == 0 {
		return nil, -1, nil, folderAnswer(out)
	}
	return list, here, sh.ToHost, nil
}

// ShWhere is how a script is run with sh where a folder is: this computer,
// a WSL distro of it, or another machine.
type ShWhere struct {
	Run func(script string, args []string, timeout time.Duration) (string, error)
	// Cwd is the folder as that sh names it; ToHost turns a path it
	// prints into one this computer opens.
	Cwd    string
	ToHost func(string) string
}

// shWhere finds ShWhere for cwd. platform is a GOOS ("": this one),
// worktreesDir what ALMA_WORKTREES_DIR is set to ("": left alone), onLine
// hears each line printed (nil: none; not from another machine).
func shWhere(cwd, machine string, exec MachineExec, platform, worktreesDir string, onLine func(string)) (ShWhere, error) {
	sh := ShWhere{Cwd: cwd, ToHost: func(p string) string { return p }}
	if platform == "" {
		platform = runtime.GOOS
	}
	file := func(name string, pre []string, env ...string) {
		sh.Run = func(script string, args []string, timeout time.Duration) (string, error) {
			return runWorktreeFile(name, append(append(append([]string{}, pre...), "-c", script, "sh"), args...), timeout, onLine, env...)
		}
	}
	switch {
	case machine != "":
		if exec == nil {
			return sh, &WorktreeError{"unsupported", "That computer can’t be reached to make a worktree."}
		}
		sh.Run = func(script string, args []string, timeout time.Duration) (string, error) {
			q := make([]string, len(args))
			for i, a := range args {
				q[i] = machineShq(a)
			}
			line := "sh -c " + machineShq(script) + " sh " + strings.Join(q, " ")
			r, err := exec(machine, line, int(math.Ceil(float64(timeout.Milliseconds())/1000)))
			if err != nil {
				return "", err
			}
			return jsonx.DecodeUTF8(r.Stdout), nil
		}
	case platform == "windows":
		if distro, posix, ok := wslGuestFolder(cwd); ok {
			sh.Cwd, sh.ToHost = posix, wslHostPath(distro)
			file("wsl.exe", []string{"-d", distro, "-e", "sh"})
			break
		}
		exe := gitForWindowsSh()
		if exe == "" {
			return sh, &WorktreeError{"unsupported", "Worktrees on Windows need Git for Windows (its sh.exe)."}
		}
		sh.ToHost = windowsPathOfMsys
		// Forward slashes for Git for Windows' sh: D:/x.
		file(exe, nil, worktreesDirEnv(strings.ReplaceAll(worktreesDir, `\`, "/"))...)
	default:
		file("sh", nil, worktreesDirEnv(worktreesDir)...)
	}
	return sh, nil
}
