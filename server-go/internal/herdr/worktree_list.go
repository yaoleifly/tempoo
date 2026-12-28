package herdr

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// A workspace's worktrees, as herdr's own `worktree list | open | remove`:
// herdr-core has no such calls, so git is asked where the folder is (this
// computer, a WSL distro of it, or another machine through hc). Opening one
// is a workspace.create in its folder; removing one never forces git, so
// nothing uncommitted is lost (Discord: ekozhan).

// Worktree is one of a repository's worktrees.
type Worktree struct {
	Path string
	// Branch without refs/heads/, "" on a detached HEAD.
	Branch string
	Head   string
	// Main: the repository's own folder, which is never removed.
	Main bool
	// Bare: a bare repository has no files to open.
	Bare bool
	// Gone: its folder was deleted (git's "prunable").
	Gone   bool
	Locked bool
	// Folder: a folder of worktrees, one of each repository in the main
	// folder (worktree_folder.go).
	Folder bool
}

// parseWorktreeList reads `git worktree list --porcelain`.
func parseWorktreeList(out string) []Worktree {
	var list []Worktree
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		k, v, _ := strings.Cut(line, " ")
		if k == "worktree" {
			list = append(list, Worktree{Path: v, Main: len(list) == 0})
			continue
		}
		if len(list) == 0 {
			continue
		}
		w := &list[len(list)-1]
		switch k {
		case "HEAD":
			w.Head = v
		case "branch":
			w.Branch = strings.TrimPrefix(v, "refs/heads/")
		case "bare":
			w.Bare = true
		case "prunable":
			w.Gone = true
		case "locked":
			w.Locked = true
		}
	}
	return list
}

var worktreeGitDirRe = lazyre.New(`^(.+?)[/\\]worktrees[/\\][^/\\]+[/\\]?$`)

// mainOfGitDir is the repository a worktree's git dir belongs to: /r/.git/
// worktrees/x is /r's (a bare one's is the repository itself). "" for a
// git dir that isn't a worktree's, as the main folder's or a submodule's.
func mainOfGitDir(dir string) string {
	m := worktreeGitDirRe.FindStringSubmatch(strings.TrimSpace(dir))
	if m == nil {
		return ""
	}
	for _, git := range []string{"/.git", `\.git`} {
		if up, ok := strings.CutSuffix(m[1], git); ok {
			return up
		}
	}
	return m[1]
}

// worktreeMainUp is the main folder of the worktree cwd is in, "" when it
// is in none: a worktree's .git is a file naming its git dir.
func worktreeMainUp(cwd string) string {
	dir := cwd
	for i := 0; i < 64; i++ {
		p := filepath.Join(dir, ".git")
		if st, err := os.Stat(p); err == nil {
			if st.IsDir() {
				return ""
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return ""
			}
			line, _, _ := strings.Cut(string(raw), "\n")
			to, ok := strings.CutPrefix(line, "gitdir:")
			if !ok {
				return ""
			}
			to = strings.TrimSpace(to)
			if !filepath.IsAbs(to) {
				to = filepath.Join(dir, to) // worktree.useRelativePaths
			}
			main := mainOfGitDir(to)
			if main == "" {
				return ""
			}
			return filepath.Clean(main)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
	return ""
}

// GitRun runs git with args in dir, where the folder is; toHost turns a
// path git printed into one this computer opens. A git that ran and failed
// is a *WorktreeError with what it said.
type GitRun struct {
	Run    func(dir string, timeout time.Duration, args ...string) (string, error)
	ToHost func(string) string
	// Dir is the folder as the git that runs there names it.
	Dir string
}

const worktreeGitTimeout = 30 * time.Second

// gitWhere is how git is run for a folder of a workspace.
func gitWhere(cwd, machine string, ask MachineExec) (GitRun, error) {
	g := GitRun{Dir: cwd, ToHost: func(p string) string { return p }}
	if machine != "" {
		if ask == nil {
			return g, &WorktreeError{"unsupported", "That computer can’t be reached."}
		}
		g.Run = func(dir string, timeout time.Duration, args ...string) (string, error) {
			q := []string{"LC_ALL=C", "git", "-C", machineShq(dir)}
			for _, a := range args {
				q = append(q, machineShq(a))
			}
			line := strings.Join(q, " ")
			if len(args) > 1 && args[1] == "remove" {
				line += " 2>&1" // only stdout comes back, and why git said no is on stderr
			}
			r, err := ask(machine, line, int(timeout/time.Second))
			if err != nil {
				return "", err
			}
			out := jsonx.DecodeUTF8(r.Stdout)
			if r.Code != 0 {
				return "", gitSaid(out)
			}
			return out, nil
		}
		return g, nil
	}
	local := func(file string, pre []string) func(string, time.Duration, ...string) (string, error) {
		return func(dir string, timeout time.Duration, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, file, append(append(append([]string{}, pre...), "-C", dir), args...)...)
			cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
			worktreeProcAttr(cmd)
			out, err := cmd.Output()
			if err == nil {
				return jsonx.DecodeUTF8(out), nil
			}
			var ee *exec.ExitError
			if errors.As(err, &ee) && ctx.Err() == nil {
				return "", gitSaid(string(ee.Stderr))
			}
			return "", &WorktreeError{"git_failed", "git couldn’t run: " + err.Error()}
		}
	}
	if distro, posix, ok := wslGuestFolder(cwd); ok && runtime.GOOS == "windows" {
		g.Dir = posix
		g.ToHost = wslHostPath(distro)
		g.Run = local("wsl.exe", []string{"-d", distro, "-e", "env", "LC_ALL=C", "git"})
		return g, nil
	}
	if runtime.GOOS == "windows" {
		g.ToHost = filepath.FromSlash
	}
	g.Run = local("git", nil)
	return g, nil
}

// gitSaid is git's own words for why it failed, without its "fatal: ".
func gitSaid(out string) error {
	s := strings.TrimSpace(out)
	if i := strings.LastIndex(s, "fatal: "); i >= 0 {
		s = s[i+len("fatal: "):]
	}
	if s == "" {
		s = "git failed"
	}
	return &WorktreeError{"git_failed", s}
}

// sameFolder says whether two paths name one folder.
func sameFolder(a, b string) bool {
	n := func(p string) string {
		p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
		if hostPaths().win {
			p = strings.ToLower(p)
		}
		return p
	}
	if n(a) == n(b) {
		return true
	}
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// inFolder says whether p is folder or in it.
func inFolder(p, folder string) bool {
	n := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
		if hostPaths().win {
			p = strings.ToLower(p)
		}
		return p
	}
	a, b := n(p), n(folder)
	return a == b || strings.HasPrefix(a, b+"/")
}

// worktreesOf is the repository's worktrees for a workspace: how to run git
// there, the list, and which of them the workspace's folder is in (-1).
func (r *CallRouter) worktreesOf(workspace string) (GitRun, string, []Worktree, int, error) {
	cwd, machine, ok := r.WorkspaceFolder(workspace, nil)
	if !ok || cwd == "" {
		return GitRun{}, "", nil, -1, &WorktreeError{"no_folder", "This workspace has no folder."}
	}
	g, err := gitWhere(cwd, machine, r.machineExec())
	if err != nil {
		return g, machine, nil, -1, err
	}
	out, err := g.Run(g.Dir, worktreeGitTimeout, "worktree", "list", "--porcelain")
	if err != nil {
		// In no repository: a folder that holds a few?
		list, here, toHost, no := folderWorktrees(cwd, machine, r.machineExec())
		if no != nil {
			return g, machine, nil, -1, err
		}
		g.ToHost = toHost
		return g, machine, list, here, nil
	}
	top, err := g.Run(g.Dir, worktreeGitTimeout, "rev-parse", "--show-toplevel")
	if err != nil {
		top = g.Dir
	}
	top = strings.TrimRight(top, "\r\n")
	list, here := parseWorktreeList(out), -1
	for i := range list {
		if list[i].Path == top || machine == "" && sameFolder(g.ToHost(list[i].Path), g.ToHost(top)) {
			here = i
		}
	}
	return g, machine, list, here, nil
}

// openedAt is the workspace open in a folder, "" for none.
func (r *CallRouter) openedAt(folder, machine string) string {
	panes := r.snapshotPanes()
	snap := r.rawOrCurrentSnapshot()
	if snap == nil {
		return ""
	}
	list, _ := routeField(snap, "workspaces").([]any)
	for _, x := range list {
		id, _ := strAt(objOf(x), "workspace_id")
		if id == "" {
			continue
		}
		cwd, m, ok := r.workspaceFolderIn(id, panes)
		if ok && m == machine && (strings.TrimRight(cwd, "/") == strings.TrimRight(folder, "/") || machine == "" && sameFolder(cwd, folder)) {
			return id
		}
	}
	return ""
}

// worktreesGet is GET /api/herdr/worktrees?workspace=: the repository's
// worktrees, those already open with their workspace.
func (s *Service) worktreesGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	if q["workspace"] == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	rt := s.Runtime.Router
	g, machine, list, here, err := rt.worktreesOf(q["workspace"])
	if err != nil {
		worktreeHTTPError(w, r, err)
		return nil
	}
	out := []any{}
	for i, t := range list {
		if t.Bare || t.Gone {
			continue
		}
		p := g.ToHost(t.Path)
		o := obj("path", p, "branch", t.Branch, "main", t.Main, "here", i == here)
		if id := rt.openedAt(p, machine); id != "" {
			o.Set("workspace", id)
		}
		out = append(out, o)
	}
	httpx.JSON(w, r, http.StatusOK, obj("worktrees", out))
	return nil
}

// worktreeRemove is POST /api/herdr/worktrees/remove {workspace}: the
// worktree the workspace is in is removed from disk and the workspace
// closed. Its branch stays.
func (s *Service) worktreeRemove(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	workspace, _ := b.Val("workspace").(string)
	if workspace == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	var also []string // the workspaces a client shows as one with it
	ids, _ := b.Val("also").([]any)
	for _, v := range ids {
		if id, _ := v.(string); id != "" && id != workspace {
			also = append(also, id)
		}
	}
	t, err := s.Runtime.Router.RemoveWorktree(workspace, also...)
	if err != nil {
		worktreeHTTPError(w, r, err)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, obj("ok", true, "path", t.Path, "branch", t.Branch))
	return nil
}

func worktreeHTTPError(w http.ResponseWriter, r *http.Request, err error) {
	code, status := "git_failed", http.StatusBadGateway
	var we *WorktreeError
	if errors.As(err, &we) {
		code = we.Code
		status = http.StatusConflict
	}
	rpcError(w, r, status, code, err.Error())
}

// RemoveWorktree removes the worktree a workspace is in. It says no, and
// touches nothing, when that is the repository's own folder, has changes
// that aren't committed, is on commits no branch has, is locked, or when
// an agent works in it or another workspace is open there.
func (r *CallRouter) RemoveWorktree(workspace string, also ...string) (Worktree, error) {
	g, machine, list, here, err := r.worktreesOf(workspace)
	if err != nil {
		return Worktree{}, err
	}
	if here < 0 || list[here].Main {
		return Worktree{}, &WorktreeError{"not_worktree", "This workspace isn’t in a worktree of its own."}
	}
	t := list[here]
	if t.Locked {
		return t, &WorktreeError{"locked", "The worktree is locked: `git worktree unlock` it first."}
	}
	at, host := t.Path, g.ToHost(t.Path) // as git names it; as this computer does
	t.Path = host
	in := func(p *jsonx.Object) bool {
		cwd, _ := strAt(p, "cwd")
		id, _ := strAt(p, "pane_id")
		if cwd == "" || MachineOf(r.remoteAddress(id)) != machine {
			return false
		}
		return machine == "" && inFolder(cwd, host) || machine != "" && (cwd == at || strings.HasPrefix(cwd, at+"/"))
	}
	panes := map[string][]*jsonx.Object{}
	for _, x := range r.snapshotPanes() {
		p := objOf(x)
		ws, _ := strAt(p, "workspace_id")
		panes[ws] = append(panes[ws], p)
	}
	// One shown as part of it goes with it only when it is all in the folder.
	mine := []string{workspace}
	for _, id := range also {
		if len(panes[id]) > 0 && !slices.ContainsFunc(panes[id], func(p *jsonx.Object) bool { return !in(p) }) {
			mine = append(mine, id)
		}
	}
	for ws, list := range panes {
		for _, p := range list {
			if slices.Contains(mine, ws) {
				if st, _ := strAt(p, "agent_status"); st == "working" {
					return t, &WorktreeError{"busy", "An agent is working in this worktree."}
				}
			} else if in(p) {
				return t, &WorktreeError{"in_use", "Another workspace has a chat or terminal open in this worktree."}
			}
		}
	}
	remove := func() error {
		// From the main folder: git may not remove the one it runs in.
		_, err := g.Run(list[0].Path, 2*time.Minute, "worktree", "remove", at)
		return err
	}
	if t.Folder {
		sh, err := shWhere(host, machine, r.machineExec(), "", "", nil)
		if err != nil {
			return t, err
		}
		script := func(mode string, timeout time.Duration) error {
			out, err := sh.Run(folderRemoveScript, []string{at, mode}, timeout)
			if err != nil {
				return err
			}
			return folderAnswer(out)
		}
		if err := script("check", worktreeGitTimeout); err != nil {
			return t, err
		}
		remove = func() error { return script("remove", 2*time.Minute) }
	} else if err := worktreeClean(g, t, at); err != nil {
		return t, err
	}
	shut := func() error {
		for _, id := range mine {
			if _, err := r.CallDirect("workspace.close", obj("workspace_id", id), 15*time.Second); err != nil {
				return err
			}
		}
		return nil
	}
	if machine == "" && runtime.GOOS == "windows" {
		// Windows won't delete a folder a terminal is in.
		if err := shut(); err != nil {
			return t, err
		}
		var err error
		for i := 0; ; i++ {
			if err = remove(); err == nil || i == 5 {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			return t, err
		}
	} else {
		if err := remove(); err != nil {
			return t, err
		}
		if err := shut(); err != nil {
			return t, &WorktreeError{"close_failed", "The worktree is removed, but its workspace didn’t close: " + err.Error()}
		}
	}
	r.logf("[herdr] removed worktree %s (%s)", host, t.Branch)
	return t, nil
}

// worktreeClean says why the worktree at can't be removed: changes that
// aren't committed, or commits on no branch.
func worktreeClean(g GitRun, t Worktree, at string) error {
	dirty, err := g.Run(at, worktreeGitTimeout, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return err
	}
	if strings.TrimSpace(dirty) != "" {
		return &WorktreeError{"dirty", "The worktree has changes that aren’t committed."}
	}
	if t.Branch == "" && t.Head != "" {
		held, err := g.Run(at, worktreeGitTimeout, "for-each-ref", "--count=1", "--contains", t.Head)
		if err != nil {
			return err
		}
		if strings.TrimSpace(held) == "" {
			return &WorktreeError{"detached", "The worktree has commits that are on no branch."}
		}
	}
	return nil
}
