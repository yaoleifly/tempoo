package herdr

// G81: HerdrService's call routing in Go (index.ts callDirect, toBackend,
// promptWent, withWorktree, workspaceFolder, workspaceOfPane and the
// workspace extras the hub adds to each workspace). A call goes to Herdr
// Core or the old herdr; on its way a chat asked for in a worktree gets
// one made (worktree.go), a new workspace's more folders are kept and
// handed to each agent started in it (wsdirs.go), and a prompt the old
// herdr sent to Claude is checked to have gone (submit.go). Sleeping chats
// (sleep.ts) are not here yet: CallDirect is call() without waking.

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// RouteCore is what the router asks of Herdr Core (HerdrCoreSource):
// *CoreSource is one.
type RouteCore interface {
	Call(method string, params *jsonx.Object, timeout time.Duration) (any, error)
	HasAgent(name string) bool
	MachineExec() MachineExec
}

// CallRouter is HerdrService's call glue.
type CallRouter struct {
	// Old is the old herdr's client (client.call).
	Old func(method string, params any, timeout time.Duration) (any, error)
	// Core is Herdr Core (this.core); nil when it isn't used.
	Core RouteCore
	// Backends is hub.backends(); Snapshot hub.currentSnapshot();
	// RawSnapshot hub.rawSnapshot(); Redecorate hub.redecorate().
	Backends    func() (herdr, core bool)
	// TuiFirst is tuiFirst: Settings → General → New workspaces open in the
	// herdr TUI (nil: off, Herdr Core whenever it runs).
	TuiFirst func() bool
	Snapshot    func() *jsonx.Object
	RawSnapshot func() *jsonx.Object
	Redecorate  func()

	// Opencode lists and switches OpenCode's models (opencode_model.go;
	// nil: its arguments and messages go as they came).
	Opencode *OpencodeModels

	Dirs      *WorkspaceDirs
	Worktrees *WorktreeSettings
	Repos     *GitRepoCache

	// Sleep is the wait between looks at Claude's input box (nil:
	// time.Sleep); Home is os.homedir() (nil: $HOME); Logf the log.
	Sleep func(ms int)
	Home  func() string
	Logf  func(format string, args ...any)
	// Notify is hub.notify: a message of Alma's own to every listener.
	Notify func(msg *jsonx.Object)
	// WorktreesDir is where this computer's worktrees go ("": the
	// script's default), options.worktreesDir.
	WorktreesDir func() string
	// GitPrefs is the Git workflow settings, options.gitPrefs (nil: none).
	GitPrefs func() gitprefs.Prefs
}

// NewCallRouter makes the router's state in dataDir, as the service's
// constructor does: workspace-dirs.json, worktree-settings.json, and the
// repository cache, whose news redecorates the snapshot.
func NewCallRouter(dataDir string, old func(method string, params any, timeout time.Duration) (any, error), core RouteCore, backends func() (bool, bool), snapshot func() *jsonx.Object, redecorate func()) *CallRouter {
	r := &CallRouter{Old: old, Core: core, Backends: backends, Snapshot: snapshot, Redecorate: redecorate}
	r.Dirs = NewWorkspaceDirs(filepath.Join(dataDir, "workspace-dirs.json"))
	r.Worktrees = NewWorktreeSettings(filepath.Join(dataDir, "worktree-settings.json"), nil)
	r.Repos = NewGitRepoCache(func() { r.redecorate() }, func() MachineExec { return r.machineExec() }, 0, nil)
	return r
}

// tuiFirst is tuiFirst: the setting, off when it can't be read.
func (r *CallRouter) tuiFirst() bool {
	return r.TuiFirst != nil && r.TuiFirst()
}

func (r *CallRouter) redecorate() {
	if r.Redecorate != nil {
		r.Redecorate()
	}
}

func (r *CallRouter) machineExec() MachineExec {
	if r.Core == nil {
		return nil
	}
	return r.Core.MachineExec()
}

func (r *CallRouter) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (r *CallRouter) home() string {
	if r.Home != nil {
		return r.Home()
	}
	h, _ := os.UserHomeDir()
	return h
}

// splitBackend is `const { backend, ...p } = params ?? {}`: a copy of the
// params without backend, and backend (has: the key was there).
func splitBackend(params any) (rest *jsonx.Object, backend any, has bool) {
	rest = jsonx.NewObject()
	if o := objOf(params); o != nil {
		rest = o.Clone()
	}
	backend, has = rest.Get("backend")
	rest.Delete("backend")
	return rest, backend, has
}

// withBackend is `{ ...rest, ...(backend === undefined ? {} : { backend }) }`.
func withBackend(rest *jsonx.Object, backend any, has bool) *jsonx.Object {
	out := rest.Clone()
	if has {
		out.Set("backend", backend)
	}
	return out
}

// WorkspaceIDOf is workspaceIdOf: the id of the workspace workspace.create
// made, as Herdr Core and the old herdr answer it.
func WorkspaceIDOf(result any) string {
	o := objOf(result)
	if o == nil {
		return ""
	}
	id := o.Val("workspace_id")
	if w := objOf(o.Val("workspace")); w != nil && w.Val("workspace_id") != nil {
		id = w.Val("workspace_id")
	}
	s, _ := id.(string)
	return s
}

// CallDirect is callDirect: the call, to whichever herdr has the pane, tab
// or workspace, with what this service adds on the way.
func (r *CallRouter) CallDirect(method string, params any, timeout time.Duration) (any, error) {
	p, backend, hasBackend := splitBackend(params)
	if machine, _ := strAt(p, MachineParam); machine != "" && method == "workspace.create" {
		return r.createOnMachine(p, timeout)
	}
	// A chat in a worktree of its own: git makes it here, and the tab or
	// workspace opens in it (worktree.go).
	if (method == "tab.create" || method == "workspace.create") && p.Has("worktree") {
		worktree := p.Val("worktree")
		rest := p.Clone()
		rest.Delete("worktree")
		again := withBackend(rest, backend, hasBackend)
		_, isArr := worktree.([]any)
		if worktree == true || objOf(worktree) != nil || isArr {
			return r.withWorktree(method, again, worktree, timeout)
		}
		return r.CallDirect(method, again, timeout)
	}
	// A workspace's more folders: asked for with the workspace, kept here,
	// and handed to each agent started in it (wsdirs.go).
	if method == "workspace.create" && p.Has("extra_dirs") {
		extra := p.Val("extra_dirs")
		rest := p.Clone()
		rest.Delete("extra_dirs")
		main, _ := rest.Val("cwd").(string)
		dirs, err := NormalizeWorkspaceDirs(extra, main, r.home())
		if err != nil {
			return nil, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		res, err := r.CallDirect(method, withBackend(rest, backend, hasBackend), timeout)
		if err != nil {
			return nil, err
		}
		if id := WorkspaceIDOf(res); id != "" && len(dirs) > 0 {
			r.Dirs.Set(id, dirs)
			r.redecorate()
		}
		return res, nil
	}
	if method == "agent.start" {
		// Only Herdr Core's agents are started here, by Alma (startAgent).
		if pane, _ := strAt(p, "pane_id"); paramStr(p, "account") != "" && !isCoreID(pane) {
			return nil, &RPCError{Code: "invalid_params", Message: "accounts need Herdr Core"}
		}
		// OpenCode on a chosen model (opencode_model.go).
		args, changed, err := r.opencodeStart(p)
		if err != nil {
			return nil, err
		}
		if changed {
			p.Set("args", strs(args))
			params = withBackend(p, backend, hasBackend)
		}
	}
	if method == "agent.prompt" {
		if done, err := r.opencodePrompt(p); err != nil {
			return nil, err
		} else if done {
			return obj("typed", true), nil
		}
	}
	if method == "agent.start" && r.Dirs.Any() {
		paneID, ok1 := strAt(p, "pane_id")
		kind, ok2 := strAt(p, "kind")
		if ok1 && ok2 {
			var args []string
			list, isList := p.Val("args").([]any)
			if isList {
				args = make([]string, len(list))
				for i, a := range list {
					args[i] = jsonx.ToString(a)
				}
			}
			ws := r.workspaceOfPane(paneID)
			withDirs, changed := WithAddDirs(kind, args, r.Dirs.Get(ws))
			q := params
			if changed {
				o := jsonx.NewObject()
				if src := objOf(params); src != nil {
					o = src.Clone()
				}
				o.Set("args", strs(withDirs))
				q = o
			}
			return r.toBackend(method, q, timeout)
		}
	}
	if method == "workspace.close" {
		if id, ok := strAt(p, "workspace_id"); ok && len(r.Dirs.Get(id)) > 0 {
			res, err := r.toBackend(method, params, timeout)
			if err != nil {
				return nil, err
			}
			r.Dirs.Set(id, nil)
			return res, nil
		}
	}
	return r.toBackend(method, params, timeout)
}

// createOnMachine is workspace.create in a folder of another of Herdr Core's
// machines. Only Herdr Core has them, and a worktree or more folders are
// made and checked on this computer.
func (r *CallRouter) createOnMachine(p *jsonx.Object, timeout time.Duration) (any, error) {
	if r.Core == nil {
		return nil, unavailable("Herdr Core is not running")
	}
	rest := p.Clone()
	more, _ := rest.Val("extra_dirs").([]any)
	if wt := rest.Val("worktree"); (wt != nil && wt != false) || len(more) > 0 {
		return nil, &RPCError{Code: "invalid_params", Message: "a worktree or more folders can't be made on another computer"}
	}
	rest.Delete("worktree")
	rest.Delete("extra_dirs")
	return r.Core.Call("workspace.create", rest, timeout)
}

// toBackend is toBackend: Herdr Core for its own panes, tabs and
// workspaces, for its agents, and for a new workspace whenever it runs (the
// old herdr only when asked for, when Herdr Core is down, or when the
// setting puts new workspaces in the herdr TUI and it runs); the old herdr
// for the rest.
func (r *CallRouter) toBackend(method string, params any, timeout time.Duration) (any, error) {
	p, backend, _ := splitBackend(params)
	if r.Core != nil {
		var onHerdr, onCore bool
		if r.Backends != nil {
			onHerdr, onCore = r.Backends()
		}
		toCore := IsCoreCall(p, r.Core.HasAgent) ||
			(method == "workspace.create" && (backend == "hc" || (onCore && backend != "herdr" && !(onHerdr && r.tuiFirst())))) ||
			(method == "ping" && (backend == "hc" || (!onHerdr && onCore)))
		if toCore {
			return r.Core.Call(method, p, timeout)
		}
	}
	p.Delete(CoreParentParam) // Herdr Core's alone
	if method == "agent.prompt" {
		if text, ok := p.Val("text").(string); ok {
			p.Set("text", PlainPrompt(text))
		}
		if err := r.closeGoalPrompt(p, timeout); err != nil {
			return nil, err
		}
	}
	out, err := r.Old(method, p, timeout)
	if err != nil || method != "agent.prompt" {
		return out, err
	}
	text := ""
	if v := p.Val("text"); v != nil {
		text = jsonx.ToString(v)
	}
	return r.promptWent(out, text, timeout)
}

// closeGoalPrompt is closeGoalPrompt: Codex's "Resume paused goal?" on an
// old herdr's pane closed with Esc before a message goes in, as Herdr Core's
// agent.prompt does (X: @Tomyu_2034). And a conversation another app had is
// taken over first; an error while that app still has it (heldelsewhere.go).
func (r *CallRouter) closeGoalPrompt(p *jsonx.Object, timeout time.Duration) error {
	target, _ := strAt(p, "target")
	codex := strings.HasPrefix(target, "codex-") // StartSession's name
	if !codex {
		for _, x := range r.currentPanes() {
			if o := objOf(x); o != nil && o.Val("pane_id") == target {
				codex = o.Val("agent") == "codex" || o.Val("display_agent") == "codex"
				break
			}
		}
	}
	if !codex {
		return nil
	}
	read := func() (string, bool) {
		res, err := r.Old("agent.read", obj("target", target, "source", "visible", "format", "text"), timeout)
		if err != nil {
			return "", false
		}
		screen, ok := routeField(res, "read", "text").(string)
		return screen, ok
	}
	press := func(key string) error {
		_, err := r.Old("agent.send_keys", obj("target", target, "keys", []any{key}), timeout)
		return err
	}
	sleep := r.Sleep
	if sleep == nil {
		sleep = func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }
	}
	screen, ok := read()
	if !ok {
		return nil
	}
	screen, err := takeOver(screen, func() error { return press("r") }, read, sleep)
	if err != nil {
		return err
	}
	if GoalPromptOpen(screen) && press("esc") == nil {
		sleep(400)
	}
	return nil
}

// promptWent is promptWent: the old herdr presses Enter 300 ms after the
// paste and says it was sent, whether or not the agent took it: in a
// Claude or Codex whose input box still holds the message, Enter is pressed again
// (submit.go, as Herdr Core's agent.prompt does).
func (r *CallRouter) promptWent(result any, text string, timeout time.Duration) (any, error) {
	agent := objOf(routeField(result, "agent"))
	pane, _ := strAt(agent, "pane_id")
	isPi := func(a any) bool { return a == "pi" || a == "omp" }
	if pane != "" && (isPi(agent.Val("agent")) || isPi(agent.Val("display_agent"))) && HasSlashArg(text) {
		sleep := r.Sleep
		if sleep == nil {
			sleep = func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }
		}
		for attempt := 0; attempt < 2; attempt++ {
			sleep(250)
			res, err := r.Old("pane.read", obj("pane_id", pane, "source", "visible", "format", "text"), timeout)
			if err != nil {
				break
			}
			screen, ok := routeField(res, "read", "text").(string)
			if !ok || !PiComposerHolds(screen, text) {
				break
			}
			if _, err := r.Old("pane.send_keys", obj("pane_id", pane, "keys", []any{"enter"}), timeout); err != nil {
				break
			}
		}
		return result, nil
	}
	// Codex too: a long paste it folds into [Pasted Content N chars] can
	// swallow that Enter, and the message sat in its box until Send was
	// pressed in its terminal (Discord: arche). And pi and omp (Discord:
	// 8ugMak1r).
	known := func(a any) bool { return a == "claude" || a == "codex" }
	var holds func(screen, text string) bool
	if isPi(agent.Val("agent")) || isPi(agent.Val("display_agent")) {
		holds = PiComposerHolds
	}
	if pane == "" || (holds == nil && !known(agent.Val("agent")) && !known(agent.Val("display_agent"))) {
		return result, nil
	}
	sleep := r.Sleep
	if sleep == nil {
		sleep = func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }
	}
	_, err := EnsureSubmitted(SubmitIO{
		Read: func() (string, bool) {
			res, err := r.Old("pane.read", obj("pane_id", pane, "source", "visible", "format", "text"), timeout)
			if err != nil {
				return "", false
			}
			t, ok := routeField(res, "read", "text").(string)
			return t, ok
		},
		Enter: func() error {
			_, err := r.Old("pane.send_keys", obj("pane_id", pane, "keys", []any{"enter"}), timeout)
			return err
		},
		Sleep: sleep,
		Holds: holds,
	}, text, SubmitSettleMS)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// remoteAddress is remoteAddress: the address of a herdr-core pane on
// another machine ("" for one on this machine, or not herdr-core's).
func (r *CallRouter) remoteAddress(paneID string) string {
	if r.Core == nil || !strings.HasPrefix(paneID, CorePrefix) {
		return ""
	}
	address := fromCoreID(paneID)
	if MachineOf(address) == "" {
		return ""
	}
	return address
}

// elsewhere is elsewhere: remoteAddress, but a pane in a WSL distro is
// this computer's: its tab closes here and opens again in the same folder,
// which a tab in \\wsl.localhost runs in the distro (Discord: Ray).
func (r *CallRouter) elsewhere(paneID string) string {
	address := r.remoteAddress(paneID)
	if w, ok := r.Core.(interface{ IsWslMachine(string) bool }); ok && address != "" && w.IsWslMachine(MachineOf(address)) {
		return ""
	}
	return address
}

func (r *CallRouter) rawOrCurrentSnapshot() *jsonx.Object {
	if r.RawSnapshot != nil {
		if snap := r.RawSnapshot(); snap != nil {
			return snap
		}
	}
	if r.Snapshot != nil {
		return r.Snapshot()
	}
	return nil
}

func (r *CallRouter) snapshotPanes() []any {
	l, _ := routeField(r.rawOrCurrentSnapshot(), "panes").([]any)
	return l
}

// currentPanes is hub.currentSnapshot()'s panes: the decorated snapshot,
// where an agent the decoration recognised (agy, found by its process
// rather than herdr's report) is named. The sleep paths read these, as
// index.ts does; the raw snapshot left such agents out of agents-seen.json
// (Discord: Cerk).
func (r *CallRouter) currentPanes() []any {
	var snap *jsonx.Object
	if r.Snapshot != nil {
		snap = r.Snapshot()
	}
	if snap == nil && r.RawSnapshot != nil {
		snap = r.RawSnapshot()
	}
	l, _ := routeField(snap, "panes").([]any)
	return l
}

// WorkspaceFolder is workspaceFolder: a workspace's configured folder (or
// worktree root), else its first pane's, and the machine it is on ("":
// this one); panes nil reads the snapshot's.
func (r *CallRouter) WorkspaceFolder(workspaceID string, panes []any) (cwd, machine string, ok bool) {
	if panes == nil {
		panes = r.snapshotPanes()
	}
	return r.workspaceFolderIn(workspaceID, panes)
}

func (r *CallRouter) workspaceFolderIn(workspaceID string, panes []any) (cwd, machine string, ok bool) {
	var ws *jsonx.Object
	if snap := r.rawOrCurrentSnapshot(); snap != nil {
		if wss, isList := routeField(snap, "workspaces").([]any); isList {
			for _, x := range wss {
				if o := objOf(x); o != nil && o.Val("workspace_id") == workspaceID {
					ws = o
					break
				}
			}
		}
	}
	var configured, wsMachine string
	if ws != nil {
		configured, _ = strAt(ws, "folder")
		if configured == "" {
			if wt := objOf(ws.Val("worktree")); wt != nil {
				configured, _ = strAt(wt, "checkout_path")
				if configured == "" {
					configured, _ = strAt(wt, "repo_root")
				}
			}
		}
		wsMachine, _ = strAt(ws, "machine")
	}
	if configured != "" {
		if wsMachine != "" {
			return configured, wsMachine, true
		}
		if _, _, isWsl := wslGuestFolder(configured); isWsl {
			return configured, "", true
		}
		for _, x := range panes {
			o := objOf(x)
			if o == nil || o.Val("workspace_id") != workspaceID {
				continue
			}
			id, isID := strAt(o, "pane_id")
			if !isID {
				continue
			}
			if address := r.remoteAddress(id); address != "" {
				return configured, MachineOf(address), true
			}
			break
		}
		return configured, "", true
	}
	for _, x := range panes {
		o := objOf(x)
		if o == nil || o.Val("workspace_id") != workspaceID {
			continue
		}
		c, isStr := o.Val("cwd").(string)
		if !isStr || c == "" {
			continue
		}
		if wsMachine != "" {
			return c, wsMachine, true
		}
		if id, isID := strAt(o, "pane_id"); isID {
			if address := r.remoteAddress(id); address != "" {
				return c, MachineOf(address), true
			}
		}
		return c, "", true
	}
	return "", "", false
}

// WorkspaceExtras is the hub's workspace extras (setWorkspaceExtras): the
// workspace's more folders, and in a git repository git_repo with its
// worktree choice (the clients offer a worktree for its new chats). nil for
// none. panes are the snapshot's, as the hub passes them.
func (r *CallRouter) WorkspaceExtras(workspaceID string, panes []any) *jsonx.Object {
	more := jsonx.NewObject()
	if dirs := r.Dirs.Get(workspaceID); len(dirs) > 0 {
		more.Set("extra_dirs", strs(dirs))
	}
	repo, main := false, ""
	cwd, machine, ok := r.workspaceFolderIn(workspaceID, panes)
	if ok {
		repo, main = r.Repos.Look(cwd, machine)
	}
	if repo {
		more.Set("git_repo", true)
		if main != "" {
			more.Set("worktree_of", main)
		}
		if s, kept := r.Worktrees.Get(workspaceID, cwd); kept {
			more.Set("worktree_setting", s.Object())
		} else {
			more.Set("worktree_setting", WorktreeSetting{}.Object())
		}
	}
	if more.Len() == 0 {
		return nil
	}
	return more
}

// workspaceOfPane is workspaceOfPane: the workspace a pane is in, from the
// snapshot, or herdr's answer for a pane too new for it ("" when unknown).
func (r *CallRouter) workspaceOfPane(paneID string) string {
	for _, x := range r.currentPanes() {
		o := objOf(x)
		if o == nil || o.Val("pane_id") != paneID {
			continue
		}
		if ws, _ := o.Val("workspace_id").(string); ws != "" {
			return ws
		}
		break
	}
	res, err := r.toBackend("pane.get", obj("pane_id", paneID), 5*time.Second)
	if err != nil {
		return ""
	}
	ws, _ := routeField(res, "pane", "workspace_id").(string)
	return ws
}

var winDriveRe = lazyre.New(`^[A-Za-z]:`)

// hostBasename is path.basename on this computer's path module.
func hostBasename(p string) string {
	if hostPaths().win {
		p = winDriveRe.ReplaceAllString(p, "")
		p = strings.TrimRight(p, `\/`)
		if i := strings.LastIndexAny(p, `\/`); i >= 0 {
			return p[i+1:]
		}
		return p
	}
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// withWorktree is withWorktree: tab.create / workspace.create asked for
// with `worktree`: a worktree is made from the workspace's base branch (or
// `worktree.base`), the tab opens in the same folder of it, and the
// workspace remembers the choice. The answer carries worktree {path,
// branch}.
func (r *CallRouter) withWorktree(method string, params *jsonx.Object, ask any, timeout time.Duration) (any, error) {
	wsID := ""
	if method == "tab.create" {
		wsID, _ = strAt(params, "workspace_id")
	}
	var folderCwd, folderMachine string
	var hasFolder bool
	if wsID != "" {
		folderCwd, folderMachine, hasFolder = r.WorkspaceFolder(wsID, nil)
	}
	cwd, _ := strAt(params, "cwd")
	if cwd == "" && hasFolder {
		cwd = folderCwd
	}
	if cwd == "" {
		return nil, &RPCError{Code: "invalid_params", Message: "A worktree needs the folder of a git repository."}
	}
	keptFolder := cwd
	if hasFolder {
		keptFolder = folderCwd
	}
	kept, hasKept := r.Worktrees.Get(wsID, keptFolder)
	var base *string
	if a := objOf(ask); a != nil && a.Has("base") {
		b, err := NormalizeBase(a.Val("base"))
		if err != nil {
			return nil, worktreeRPCError(err)
		}
		base = b
	} else if hasKept {
		base = kept.Base
	}
	machine := ""
	if wsID != "" {
		machine = folderMachine
	}
	// The client's id for this worktree: each step goes to it over /ws/herdr.
	progress := ""
	if a := objOf(ask); a != nil {
		if p, ok := a.Val("progress").(string); ok {
			if u := utf16.Encode([]rune(p)); len(u) > 64 {
				p = string(utf16.Decode(u[:64])) // .slice(0, 64)
			}
			progress = p
		}
	}
	say := func(step, detail string) {
		if progress != "" && r.Notify != nil {
			r.Notify(obj("type", "worktree_progress", "id", progress, "step", step, "detail", detail))
		}
	}
	// A WSL workspace's folder comes back as hc says it, /home/u: git runs in
	// that distro, not in Windows' own sh.
	if w, ok := r.Core.(interface{ WslFolder(string) string }); ok && machine == "" {
		cwd = w.WslFolder(cwd)
	}
	mo := MakeWorktreeOptions{Cwd: cwd, Base: base, Machine: machine, Exec: r.machineExec()}
	if machine == "" && r.WorktreesDir != nil {
		mo.WorktreesDir = r.WorktreesDir()
	}
	if r.GitPrefs != nil {
		mo.Git = r.GitPrefs()
	}
	if progress != "" {
		mo.OnStep = func(s WorktreeStep) { say(s.Step, s.Detail) }
	}
	made, err := MakeWorktree(mo)
	if err != nil {
		return nil, worktreeRPCError(err)
	}
	// name: "branch": a workspace for the worktree itself (the menu's New
	// worktree), named by its branch; its chats all work in it.
	byBranch := false
	if a := objOf(ask); a != nil && method == "workspace.create" {
		byBranch = a.Val("name") == "branch"
	}
	q := params.Clone()
	q.Set("cwd", made.Cwd)
	if byBranch {
		q.Set("label", made.Branch)
	} else if method == "workspace.create" {
		if l, ok := strAt(params, "label"); !ok || jsonx.TrimJS(l) == "" {
			if label := hostBasename(trailingSepRe.ReplaceAllString(cwd, "")); label != "" {
				q.Set("label", label)
			}
		}
	}
	say("open", made.Branch)
	res, err := r.CallDirect(method, q, timeout)
	if err != nil {
		return nil, err
	}
	id := wsID
	if method == "workspace.create" {
		id = WorkspaceIDOf(res)
	}
	// once: this chat's own, nothing about the chats to come (a board's card).
	once := false
	if a := objOf(ask); a != nil {
		once = a.Val("once") == true
	}
	if id != "" && !byBranch && !once {
		on := true
		folder := keptFolder
		if method == "workspace.create" {
			folder = cwd
		}
		_, _ = r.Worktrees.Set(id, WorktreePatch{On: &on, Base: strOrNil(base), HasBase: true}, folder)
		r.redecorate()
	}
	r.logf("[herdr] %s in worktree %s (%s)", method, made.Path, made.Branch)
	wt := obj("path", made.Path, "branch", made.Branch)
	if o := objOf(res); o != nil {
		out := o.Clone()
		out.Set("worktree", wt)
		return out, nil
	}
	if l, ok := res.([]any); ok {
		// {...array}: its items by index.
		out := jsonx.NewObject()
		for i, v := range l {
			out.Set(jsonx.FormatNumber(float64(i)), v)
		}
		out.Set("worktree", wt)
		return out, nil
	}
	return res, nil
}

// routeField is v?.[k1]?.[k2]…: undefined (nil) past anything not an
// object.
func routeField(v any, keys ...string) any {
	for _, k := range keys {
		o := objOf(v)
		if o == nil {
			return nil
		}
		v = o.Val(k)
	}
	return v
}

func strOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// worktreeRPCError: a WorktreeError as the call's error (invalid_params, or
// worktree_failed); anything else as it is.
func worktreeRPCError(err error) error {
	we, ok := err.(*WorktreeError)
	if !ok {
		return err
	}
	code := "worktree_failed"
	if we.Code == "invalid_params" {
		code = "invalid_params"
	}
	return &RPCError{Code: code, Message: we.Message}
}
