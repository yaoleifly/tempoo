package herdr

// B88: the coding work Alma's conversations hand to herdr (electron/herdr/
// task.ts): the workspaces and chats in the hub's snapshot, a workspace
// found by id, label or folder, and sendTask, which continues a chat or
// opens one and types the task in; plus appendAttachmentPaths from
// electron/services/turnAttachments.ts.

import (
	"context"
	"log"
	"math"
	"os"
	"os/exec"
	stdpath "path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/workspaces"
	"github.com/yetone/alma/server-go/internal/worktreedir"
)

type snapWorkspace struct {
	id, label, folder, checkout, repoRoot string
}

type snapTab struct {
	id, label string
	number    float64
}

type snapPane struct {
	id, workspace, tab                       string
	cwd, agent, status, termTitle, turnTitle string
	sleeping                                 bool
	usageLimit                               *jsonx.Object
	accountError                             *jsonx.Object
	disconnected                             *jsonx.Object
}

type herdrSnap struct {
	workspaces []snapWorkspace
	tabs       []snapTab
	panes      []snapPane
}

// slashesOnly is a path trimSlash makes "" (a "" folder would read as
// null here).
func slashesOnly(s string) bool { return len(s) > 1 && strings.Trim(s, "/") == "" }

// optStr is a field task.ts reads as `string | null | undefined`; ok is
// false for any other type (the port defers rather than guess what
// JavaScript's || and template strings would make of it).
func optStr(o *jsonx.Object, k string) (string, bool) {
	switch v := o.Val(k).(type) {
	case nil:
		return "", true
	case string:
		return v, true
	}
	return "", false
}

func reqStr(o *jsonx.Object, k string) (string, bool) {
	v, ok := o.Val(k).(string)
	return v, ok
}

// list is `s[k] ?? []`, each element an object.
func list(o *jsonx.Object, k string) ([]*jsonx.Object, bool) {
	v := o.Val(k)
	if v == nil {
		return nil, true
	}
	a, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]*jsonx.Object, len(a))
	for i, e := range a {
		if out[i], ok = jsonx.AsObject(e); !ok {
			return nil, false
		}
	}
	return out, true
}

// parseSnap reads the hub's snapshot in the shape task.ts expects; ok is
// false for anything else.
func parseSnap(v any) (*herdrSnap, bool) {
	s := &herdrSnap{}
	if v == nil {
		return s, true
	}
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, false
	}
	wss, ok1 := list(o, "workspaces")
	tabs, ok2 := list(o, "tabs")
	panes, ok3 := list(o, "panes")
	if !ok1 || !ok2 || !ok3 {
		return nil, false
	}
	for _, w := range wss {
		var x snapWorkspace
		var ok, okL, okF bool
		x.id, ok = reqStr(w, "workspace_id")
		x.label, okL = optStr(w, "label")
		x.folder, okF = optStr(w, "folder")
		if !ok || !okL || !okF || slashesOnly(x.folder) {
			return nil, false
		}
		switch wt := w.Val("worktree").(type) {
		case nil:
		case *jsonx.Object:
			var a, b bool
			x.checkout, a = optStr(wt, "checkout_path")
			x.repoRoot, b = optStr(wt, "repo_root")
			if !a || !b || slashesOnly(x.checkout) || slashesOnly(x.repoRoot) {
				return nil, false
			}
		default:
			return nil, false
		}
		s.workspaces = append(s.workspaces, x)
	}
	for _, t := range tabs {
		var x snapTab
		var ok, okL bool
		x.id, ok = reqStr(t, "tab_id")
		x.label, okL = optStr(t, "label")
		if !ok || !okL {
			return nil, false
		}
		switch n := t.Val("number").(type) {
		case nil:
		case float64:
			x.number = n
		default:
			return nil, false
		}
		s.tabs = append(s.tabs, x)
	}
	for _, p := range panes {
		var x snapPane
		oks := make([]bool, 8)
		x.id, oks[0] = reqStr(p, "pane_id")
		x.workspace, oks[1] = reqStr(p, "workspace_id")
		x.tab, oks[2] = reqStr(p, "tab_id")
		x.cwd, oks[3] = optStr(p, "cwd")
		x.agent, oks[4] = optStr(p, "agent")
		x.status, oks[5] = optStr(p, "agent_status")
		x.termTitle, oks[6] = optStr(p, "terminal_title_stripped")
		x.turnTitle, oks[7] = optStr(p, "turn_title")
		for _, ok := range oks {
			if !ok {
				return nil, false
			}
		}
		x.sleeping = p.Val("sleeping") == true
		x.usageLimit = objOf(p.Val("usage_limit"))
		x.accountError = objOf(p.Val("account_error"))
		x.disconnected = objOf(p.Val("disconnected"))
		if slashesOnly(x.cwd) {
			return nil, false
		}
		s.panes = append(s.panes, x)
	}
	return s, true
}

var trailingSlashes = lazyre.New(`/+$`)

func trimSlash(p string) string {
	if len(p) > 1 {
		return trailingSlashes.ReplaceAllString(p, "")
	}
	return p
}

type chatSummary struct {
	pane, tabID, tab string
	agent            string // "" is null
	status, title    string
	cwd              string // "" is null
	sleeping         bool
	usageLimit       *jsonx.Object
	accountError     *jsonx.Object
	disconnected     *jsonx.Object
}

type workspaceSummary struct {
	id, label, folder string // folder "" is null
	chats             []chatSummary
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (c chatSummary) json(followed bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("pane_id", c.pane)
	o.Set("tab_id", c.tabID)
	o.Set("tab", c.tab)
	o.Set("agent", nullable(c.agent))
	o.Set("status", c.status)
	o.Set("title", c.title)
	o.Set("cwd", nullable(c.cwd))
	if followed {
		o.Set("followed", true)
	}
	if c.sleeping && c.disconnected == nil {
		o.Set("sleeping", true)
	}
	if c.usageLimit != nil {
		o.Set("usage_limit", c.usageLimit)
	}
	if c.accountError != nil {
		o.Set("account_error", c.accountError)
	}
	if c.disconnected != nil {
		o.Set("disconnected", c.disconnected)
	}
	return o
}

func (w workspaceSummary) json(followed map[string]bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("workspace_id", w.id)
	o.Set("label", w.label)
	o.Set("folder", nullable(w.folder))
	chats := make([]any, len(w.chats))
	for i, c := range w.chats {
		chats[i] = c.json(followed[c.pane])
	}
	o.Set("chats", chats)
	return o
}

// folderOf is where a workspace's code is: its configured folder or repo,
// else the folder most of its panes are in (the first such folder on a tie).
func folderOf(ws snapWorkspace, panes []snapPane) string {
	if ws.folder != "" {
		return trimSlash(ws.folder)
	}
	if root := ws.checkout; root != "" {
		return trimSlash(root)
	}
	if ws.repoRoot != "" {
		return trimSlash(ws.repoRoot)
	}
	counts := map[string]int{}
	var order []string
	for _, p := range panes {
		if p.workspace == ws.id && p.cwd != "" {
			d := trimSlash(p.cwd)
			if _, ok := counts[d]; !ok {
				order = append(order, d)
			}
			counts[d]++
		}
	}
	best, has := "", false
	for _, d := range order {
		if !has || counts[d] > counts[best] {
			best, has = d, true
		}
	}
	return best
}

func listWorkspaces(s *herdrSnap) []workspaceSummary {
	tabs := map[string]snapTab{}
	for _, t := range s.tabs {
		tabs[t.id] = t
	}
	out := []workspaceSummary{}
	for _, ws := range s.workspaces {
		w := workspaceSummary{id: ws.id, label: ws.label, folder: folderOf(ws, s.panes), chats: []chatSummary{}}
		if w.label == "" {
			w.label = ws.id
		}
		for _, p := range s.panes {
			if p.workspace != ws.id {
				continue
			}
			c := chatSummary{pane: p.id, tabID: p.tab, agent: p.agent, status: p.status, title: p.turnTitle, sleeping: p.sleeping, usageLimit: p.usageLimit, accountError: p.accountError, disconnected: p.disconnected}
			t, ok := tabs[p.tab]
			switch {
			case ok && t.label != "":
				c.tab = t.label
			case ok && t.number != 0:
				c.tab = "Tab " + jsonx.FormatNumber(t.number)
			default:
				c.tab = p.tab
			}
			if c.status == "" {
				c.status = "unknown"
			}
			if p.disconnected != nil {
				c.status = "disconnected"
			} else if p.usageLimit != nil && c.status != "working" {
				c.status = "usage_limited"
			} else if p.accountError != nil && c.status != "working" {
				c.status = "account_error"
			}
			if c.title == "" {
				c.title = p.termTitle
			}
			if p.cwd != "" {
				c.cwd = trimSlash(p.cwd)
			}
			w.chats = append(w.chats, c)
		}
		out = append(out, w)
	}
	return out
}

// jsLower is toLowerCase; ok is false where Go's lowering differs (İ's
// combining dot, Σ's final form).
func jsLower(s string) (string, bool) {
	if strings.ContainsAny(s, "İΣ") {
		return "", false
	}
	return strings.ToLower(s), true
}

// lookupHome is process.env.HOME; tests replace it.
var lookupHome = func() (string, bool) { return os.LookupEnv("HOME") }

// isDir is whether a folder is there (task.ts deps.isDir); tests replace it.
var isDir = func(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// hostDir is where herdr opens a folder named another way on this computer
// (task.ts deps.hostDir): on Windows a WSL folder /home/u/app is
// \\wsl.localhost\<distro>\home\u\app. "" for a folder taken as it is;
// tests replace it.
var hostDir = workspaces.WslFolderHere

// hereDir is p as herdr opens it here.
func hereDir(p string) string {
	if d := hostDir(p); d != "" {
		return d
	}
	return p
}

var (
	tildeRe      = lazyre.New(`^~(/|$)`)
	gitdirLineRe = lazyre.New(`(?m)^gitdir:[ \t]*(.+?)[ \t\r]*$`)
)

func resolveFSPath(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

func canonicalDir(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return trimSlash(real)
}

// worktreeMainRoot walks upward from cwd looking for a linked git worktree's
// .git file. When cwd is inside a linked worktree, isWorktree is true and
// mainRoot is the main repository checkout path ("" if bare or unmapped).
// Stops walking if it hits a .git directory. In a folder of worktrees
// (worktree_folder.go) it is the folder they were made for.
func worktreeMainRoot(cwd string) (mainRoot string, isWorktree bool) {
	if cwd == "" {
		return "", false
	}
	if main := folderMainUp(cwd); main != "" {
		return main, true
	}
	d := trimSlash(cwd)
	for i := 0; i < 64; i++ {
		dot := filepath.Join(d, ".git")
		st, err := os.Stat(dot)
		if err == nil {
			if st.IsDir() {
				return "", false
			}
			if st.Mode().IsRegular() {
				raw, err := os.ReadFile(dot)
				if err != nil {
					return "", false
				}
				m := gitdirLineRe.FindStringSubmatch(string(raw))
				if m == nil {
					return "", false
				}
				base := d
				if !filepath.IsAbs(m[1]) {
					if real := canonicalDir(d); real != "" {
						base = real
					}
				}
				gitDir := resolveFSPath(base, m[1])
				commonGitDir := ""
				if c, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
					if t := jsTrim(string(c)); t != "" {
						commonGitDir = resolveFSPath(gitDir, t)
					}
				}
				if commonGitDir == "" {
					parent := filepath.Dir(gitDir)
					grand := filepath.Dir(parent)
					if filepath.Base(parent) == "worktrees" && filepath.Base(grand) == ".git" {
						commonGitDir = grand
					}
				}
				if commonGitDir == "" || commonGitDir == gitDir {
					return "", false
				}
				if filepath.Base(commonGitDir) == ".git" {
					return trimSlash(filepath.Dir(commonGitDir)), true
				}
				return "", true
			}
			return "", false
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	return "", false
}

func normalizeSlash(p string) string {
	if p == "" {
		return ""
	}
	return trimSlash(stdpath.Clean(strings.ReplaceAll(p, `\`, "/")))
}

func isWithinDir(p, base string) bool {
	p = normalizeSlash(p)
	base = normalizeSlash(base)
	if p == "" || base == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
		base = strings.ToLower(base)
	}
	if p == base {
		return true
	}
	if base == "/" {
		return strings.HasPrefix(p, "/")
	}
	return strings.HasPrefix(p, base+"/")
}

// isTempOrWorktreeDir reports whether cwd is a git worktree or lives inside a
// temporary or Alma worktree directory (checked raw and symlink-resolved).
func isTempOrWorktreeDir(cwd string, isWorktree bool) bool {
	if isWorktree {
		return true
	}
	if cwd == "" {
		return false
	}
	raw := trimSlash(cwd)
	candidates := []string{raw}
	if real := canonicalDir(raw); real != "" && real != raw {
		candidates = append(candidates, real)
	}
	var bases []string
	addBase := func(b string) {
		b = trimSlash(b)
		if b == "" {
			return
		}
		bases = append(bases, b)
		if real := canonicalDir(b); real != "" && real != b {
			bases = append(bases, real)
		}
	}
	addBase(os.TempDir())
	for _, fixed := range []string{"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"} {
		addBase(fixed)
	}
	home, _ := lookupHome()
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	if home != "" && home != "~" {
		h := trimSlash(home)
		addBase(h + "/alma/worktrees")
		addBase(h + "/.alma/worktrees")
	}
	if envDir := jsTrim(os.Getenv("ALMA_WORKTREES_DIR")); envDir != "" {
		if tildeRe.MatchString(envDir) && home != "" && home != "~" {
			envDir = home + envDir[1:]
		}
		addBase(envDir)
	}
	// Settings → Projects → Worktree folder (worktreedir.ManagedDirs).
	for _, d := range worktreedir.ManagedDirs() {
		addBase(d)
	}
	for _, c := range candidates {
		for _, b := range bases {
			if isWithinDir(c, b) {
				return true
			}
		}
	}
	return false
}

type normWorkspacePath struct {
	slash  string
	distro string
	posix  string
}

func parseNormWorkspacePath(p string) normWorkspacePath {
	if p == "" {
		return normWorkspacePath{}
	}
	s := trimSlash(strings.ReplaceAll(p, `\`, "/"))
	if d, px, ok := wslGuestFolder(p); ok {
		return normWorkspacePath{slash: s, distro: strings.ToLower(d), posix: trimSlash(px)}
	}
	return normWorkspacePath{slash: s}
}

func sameWorkspaceFolder(q, w normWorkspacePath) bool {
	if q.slash == "" || w.slash == "" {
		return false
	}
	if q.slash == w.slash {
		return true
	}
	if q.distro != "" && w.distro != "" {
		return q.distro == w.distro && q.posix == w.posix
	}
	if q.distro != "" {
		return q.posix == w.slash
	}
	if w.distro != "" {
		return q.slash == w.posix
	}
	return false
}

func holdingWorkspaceFolderLen(q, w normWorkspacePath, homeTrim string) int {
	if q.slash == "" || w.slash == "" {
		return -1
	}
	holds := func(child, parent string) int {
		if parent == "" || parent == "/" || parent == homeTrim {
			return -1
		}
		if strings.HasPrefix(child, parent+"/") {
			return len(parent)
		}
		return -1
	}
	if q.distro != "" && w.distro != "" {
		if q.distro != w.distro {
			return -1
		}
		return holds(q.posix, w.posix)
	}
	if q.distro != "" {
		return holds(q.posix, w.slash)
	}
	if w.distro != "" {
		return holds(q.slash, w.posix)
	}
	return holds(q.slash, w.slash)
}

func baseLabel(p string) string {
	trimmed := strings.TrimRight(p, `/\`)
	if trimmed == "" {
		return p
	}
	if i := strings.LastIndexAny(trimmed, `/\`); i >= 0 {
		if base := trimmed[i+1:]; base != "" {
			return base
		}
	}
	return trimmed
}

// findWorkspace is a workspace by id, then label, then the folder its code
// is in (or the deepest one holding it, never home or /, with symlink-canonical
// fallback when paths exist on disk), then the only label containing the query.
// ok is false when the port can't tell what JavaScript would find.
func findWorkspace(all []workspaceSummary, query string) (*workspaceSummary, bool) {
	q := jsTrim(query)
	if q == "" {
		return nil, true
	}
	lower, ok := jsLower(q)
	if !ok {
		return nil, false
	}
	labels := make([]string, len(all))
	for i, w := range all {
		if labels[i], ok = jsLower(w.label); !ok {
			return nil, false
		}
	}
	home, has := lookupHome()
	if !has {
		home = "~"
	}
	expanded := q
	if m := tildeRe.FindStringSubmatchIndex(q); m != nil {
		if strings.Contains(home, "$") {
			return nil, false // a replacement pattern
		}
		expanded = home + q[1:]
	}
	dir := trimSlash(expanded)
	qNorm := parseNormWorkspacePath(expanded)
	for i := range all {
		if all[i].id == q {
			return &all[i], true
		}
	}
	for i := range all {
		if labels[i] == lower {
			return &all[i], true
		}
	}
	for i := range all {
		if all[i].folder != "" && sameWorkspaceFolder(qNorm, parseNormWorkspacePath(all[i].folder)) {
			return &all[i], true
		}
	}
	// The deepest folder holding it; home and / hold everything, so they
	// only match themselves.
	homeTrim := trimSlash(strings.ReplaceAll(home, `\`, "/"))
	holding := -1
	holdingLen := -1
	for i := range all {
		if all[i].folder == "" {
			continue
		}
		n := holdingWorkspaceFolderLen(qNorm, parseNormWorkspacePath(all[i].folder), homeTrim)
		if n < 0 {
			continue
		}
		if holding < 0 || n > holdingLen {
			holding = i
			holdingLen = n
		}
	}
	if holding >= 0 {
		return &all[holding], true
	}
	// Symlink-canonical fallback (e.g. /var vs /private/var, /tmp vs /private/tmp)
	// when the query and workspace folders exist on disk.
	if realDir := canonicalDir(dir); realDir != "" {
		realHome := canonicalDir(home)
		canonicalHolding := -1
		canonicalHoldingLen := -1
		for i := range all {
			if all[i].folder == "" {
				continue
			}
			wf := canonicalDir(all[i].folder)
			if wf == "" {
				continue
			}
			if wf == realDir {
				return &all[i], true
			}
			if wf == "/" || wf == homeTrim || (realHome != "" && wf == realHome) || !strings.HasPrefix(realDir, wf+"/") {
				continue
			}
			if canonicalHolding < 0 || len(wf) > canonicalHoldingLen {
				canonicalHolding = i
				canonicalHoldingLen = len(wf)
			}
		}
		if canonicalHolding >= 0 {
			return &all[canonicalHolding], true
		}
	}
	var partial []int
	for i := range all {
		if strings.Contains(labels[i], lower) {
			partial = append(partial, i)
		}
	}
	if len(partial) == 1 {
		return &all[partial[0]], true
	}
	return nil, true
}

// firstPaneID is the first pane id anywhere in an answer; "" counts as
// none, as task.ts's `if (found)` has it, except at the top.
func firstPaneID(v any) (string, bool) {
	switch x := v.(type) {
	case *jsonx.Object:
		if id, ok := x.Val("pane_id").(string); ok {
			return id, true
		}
		for _, k := range x.Keys() {
			if id, ok := firstPaneID(x.Val(k)); ok && id != "" {
				return id, true
			}
		}
	case []any:
		for _, e := range x {
			if id, ok := firstPaneID(e); ok && id != "" {
				return id, true
			}
		}
	}
	return "", false
}

type taskRequest struct {
	text                        string
	pane, workspace, cwd, agent string // "" is undefined
	title                       string
	// args are the agent's command-line arguments (nil: none).
	args []string
	// newWorkspace allows creating a new Herdr workspace when no existing
	// open workspace matches; default false (Plan B no-implicit-create guard).
	newWorkspace bool
	// callerWorkspace / callerPane identify the calling Herdr pane's workspace
	// so temp/worktree directories can fold into it rather than fail or create
	// a stray workspace.
	callerWorkspace string
	callerPane      string
	// parentPane is the Herdr Core pane the new chat is started for (a
	// lead's thread: its lead's pane). Herdr Core records it as the new
	// terminal's parent, so every client's agents list files the chat
	// under it from the snapshot's parent_pane_id alone, a remote one
	// included (bot@telestargate). "" or a pane outside Herdr Core: none.
	parentPane string
	// asleep is openAsleep's noAgent: a tab with only a shell, no folder
	// check and nothing remembered as opened (its deps have no isDir or
	// opened).
	asleep bool
	// worktree opens the new chat in a git worktree and branch of its own,
	// made from its folder (a board that gives each card one).
	worktree bool
	// worktreeBase overrides the branch/ref the new worktree starts from.
	worktreeBase string
	// account selects a configured Claude Code or Codex login id.
	account string
	// env injects sanitized custom env vars (e.g. PORT, CUDA_VISIBLE_DEVICES).
	env map[string]string
}

type taskResult struct {
	pane   string
	tabID  *string
	wsID   string
	ws     string
	agent  string
	reused bool
	cwd    *string
	branch string // the branch of the worktree made for it, "" for none
}

func (t *taskResult) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("pane_id", t.pane)
	if t.tabID != nil {
		o.Set("tab_id", *t.tabID)
	} else {
		o.Set("tab_id", nil)
	}
	o.Set("workspace_id", t.wsID)
	o.Set("workspace", t.ws)
	o.Set("agent", t.agent)
	o.Set("reused", t.reused)
	if t.cwd != nil {
		o.Set("cwd", *t.cwd)
	} else {
		o.Set("cwd", nil)
	}
	if t.branch != "" {
		o.Set("branch", t.branch)
	}
	return o
}

// taskLine is the line `alma herdr` prints for the chat it handed work to.
func taskLine(r *taskResult) string {
	verb := "started"
	if r.reused {
		verb = "continued"
	}
	return "Herdr chat " + verb + ": " + r.pane + " [" + r.agent + "] in \"" + strings.ReplaceAll(r.ws, `"`, "'") + "\""
}

var (
	notAvailableShell = lazyre.New(`not an available shell`)
	// notActiveAgent: an agent herdr never saw ready, or a herdr before
	// 0.7.5, which has no agent.prompt ("invalid request: unknown variant
	// `agent.prompt`"); either way the task is pasted in.
	notActiveAgent = lazyre.New(`not an active named agent|unknown variant`)
)

const promptSettleMS = 60_000

// codexNoDaemon: whether this Mac's codex takes --no-daemon (an older one
// refuses unknown flags); electron/herdr/codex-no-daemon.ts.
var codexNoDaemon = sync.OnceValue(func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "codex", "--help").Output()
	return err == nil && lazyre.New(`--no-daemon\b`).Match(out)
})

// readText is `r?.read?.text ?? ”` of a pane.read answer; typeErr is
// true when it is not a string, so trustPrompt's screen.split throws.
func readText(v any) (text string, typeErr bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return "", false
	}
	rd, ok := jsonx.AsObject(o.Val("read"))
	if !ok {
		return "", false
	}
	switch t := rd.Val("text").(type) {
	case nil:
		return "", false
	case string:
		return t, false
	}
	return "", true
}

func paneRead(pane string) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("pane_id", pane)
	p.Set("source", "visible")
	p.Set("format", "text")
	return p
}

func paneParams(pane string, k string, v any) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("pane_id", pane)
	p.Set(k, v)
	return p
}

func keysOf(ks ...string) []any {
	out := make([]any, len(ks))
	for i, k := range ks {
		out[i] = k
	}
	return out
}

func (h *hubSession) screenText(pane string) (string, error) {
	v, _, err := h.call("pane.read", paneRead(pane), 3000)
	if err != nil {
		if _, js := err.(*hubError); js {
			return "", nil
		}
		return "", err
	}
	t, typeErr := readText(v)
	if typeErr {
		return "", jsError("TypeError: screen.split is not a function")
	}
	return t, nil
}

var trustYesLabelRe = lazyre.New(`^Yes\b`)

// trustYes is the number of a trust screen's Yes: 1, except where it comes
// after No (Claude Code 2.1's "❯ No, exit / Yes, I trust this folder").
func trustYes(screen string) int {
	if p := parsePrompt(screen); p != nil {
		for i, o := range p.options {
			if trustYesLabelRe.MatchString(o.label) {
				return i + 1
			}
		}
	}
	return 1
}

func (h *hubSession) failIfTrustPrompt(pane string) error {
	screen, err := h.screenText(pane)
	if err != nil {
		return err
	}
	q := trustPrompt(screen)
	if q == "" {
		return nil
	}
	return rpcErr("agent_blocked", "the new chat "+pane+" is waiting on the user at \""+q+"\", so the task was not sent. "+
		"Ask the user whether to trust that folder; then `alma herdr answer --pane "+pane+" --option "+strconv.Itoa(trustYes(screen))+"` and `alma herdr send --pane "+pane+" \"<task>\"`")
}

func (h *hubSession) paste(pane, text string) error {
	if _, _, err := h.call("pane.send_text", paneParams(pane, "text", "\x1b[200~"+text+"\x1b[201~"), 0); err != nil {
		return err
	}
	h.taskSleep(150)
	_, _, err := h.call("pane.send_keys", paneParams(pane, "keys", keysOf("enter")), 0)
	return err
}

// submitRetries: Enters pressed after a paste the agent didn't act on;
// submitWatchMS: how long each waits to see it start.
const (
	submitRetries = 3
	submitWatchMS = 8_000
)

// paneStatus is the pane's agent_status in the latest snapshot ("" when unknown).
func (h *hubSession) paneStatus(pane string) string {
	raw, err := h.snapshot()
	if err != nil {
		return ""
	}
	s, ok := parseSnap(raw)
	if !ok {
		return ""
	}
	for j := range s.panes {
		if s.panes[j].id == pane {
			return s.panes[j].status
		}
	}
	return ""
}

// confirmStarted: Herdr Core pastes the task, presses Enter and says
// whether the agent started (started, for an agent that reports status).
// On Windows an Enter that lands while a long paste is still coming in
// becomes a newline in the agent's box, so the task sits there unsent.
// Press Enter again until it starts; if it never does, say so (task.ts).
func (h *hubSession) confirmStarted(pane string, sent any) error {
	o, ok := jsonx.AsObject(sent)
	if !ok || o.Val("started") != false {
		return nil
	}
	for attempt := 0; attempt < submitRetries; attempt++ {
		if st := h.paneStatus(pane); st == "working" || st == "blocked" {
			return nil
		}
		if _, _, err := h.call("pane.send_keys", paneParams(pane, "keys", keysOf("enter")), 0); err != nil {
			return err
		}
		for waited := 0; waited < submitWatchMS; waited += 250 {
			if st := h.paneStatus(pane); st == "working" || st == "blocked" {
				return nil
			}
			h.taskSleep(250)
		}
	}
	return rpcErr("not_started", "the task was typed into "+pane+" but the agent didn't start on it, even after pressing Enter "+strconv.Itoa(submitRetries)+" more times. "+
		"Look at that chat (`alma herdr read --pane "+pane+"`): the task may still be sitting in its input box")
}

func (h *hubSession) prompt(target, pane, text string, waitReady bool) error {
	for waited := 0; ; waited += 500 {
		if waitReady {
			if err := h.failIfTrustPrompt(pane); err != nil {
				return err
			}
		}
		p := jsonx.NewObject()
		p.Set("target", target)
		p.Set("text", text)
		sent, _, err := h.call("agent.prompt", p, 30_000)
		if err == nil {
			return h.confirmStarted(pane, sent)
		}
		e, js := err.(*hubError)
		if !js {
			return err
		}
		// Herdr Core holds a paste while a new terminal's output keeps coming
		// ("is still starting: its output has not settled"): Codex redraws its
		// title spinner from the first moment. Asked again a moment later, it
		// goes through (Discord: lzyleo.).
		notReady := e.isCode("agent_not_ready") || (e.isCode("unavailable") && strings.Contains(e.message, "still starting"))
		if waitReady && (notReady || e.isCode("agent_blocked")) {
			if err := h.failIfTrustPrompt(pane); err != nil {
				return err
			}
		}
		if notReady && waitReady && waited < promptSettleMS {
			h.taskSleep(500)
			continue
		}
		if notReady || notActiveAgent.MatchString(e.message) {
			return h.paste(pane, text)
		}
		if e.isCode("agent_blocked") {
			return rpcErr("agent_blocked", "that chat is waiting on the user; answer it first, or open a new chat")
		}
		return e
	}
}

// withSkipPermissions is args with the bypass flag Settings → General's "Start
// coding agents without permission prompts" (general.herdrSkipPermissions)
// adds. Args that already set an explicit permission/approval/sandbox flag are
// left as they are (e.g. codex refuses its bypass flag beside --full-auto, -a
// or -s).
func withSkipPermissions(agent string, args []string) []string {
	var flags []string
	switch agent {
	case "claude", "codebuddy":
		flags = []string{"--dangerously-skip-permissions"}
	case "codex":
		flags = []string{"--dangerously-bypass-approvals-and-sandbox"}
	case "agy":
		flags = []string{"--dangerously-skip-permissions"}
	case "omp":
		flags = []string{"--auto-approve"}
	case "pi":
		flags = []string{"--approve"}
	case "opencode":
		flags = []string{"--auto"}
	case "grok":
		flags = []string{"--always-approve"}
	case "devin":
		flags = []string{"--permission-mode", "dangerous"}
	case "amp":
		flags = []string{"--dangerously-allow-all"}
	case "gemini", "hermes":
		flags = []string{"--yolo"}
	default:
		return args
	}
	if HasExplicitPermissionFlag(agent, args) {
		return args
	}
	return append(flags, args...)
}

// startAgent opens an agent in a fresh pane with args, optional account id and
// sanitized env vars; returns the name herdr knows it by, "" when it typed the
// command instead.
func (h *hubSession) startAgent(pane, agent string, args []string, account string, env map[string]string) (string, error) {
	name := agent + "-" + h.s.randHex()
	if h.s.skipPermissions(h.ctx) {
		args = withSkipPermissions(agent, args)
	}
	// Codex 0.172+ runs in a shared app-server daemon unless told not to,
	// and herdr then misses its turns (Discord: lzyleo.). Only probe this
	// host's codex binary for local panes: a WSL or remote machine pane runs
	// that machine's own codex, which may be a different version (Discord: jym).
	if agent == "codex" && MachineOf(fromCoreID(pane)) == "" && !slices.Contains(args, "--no-daemon") && codexNoDaemon() {
		args = append([]string{"--no-daemon"}, args...)
	}
	var lastErr error
	for attempt := range 60 {
		p := jsonx.NewObject()
		p.Set("name", name)
		p.Set("kind", agent)
		p.Set("pane_id", pane)
		if len(args) > 0 {
			p.Set("args", strs(args))
		}
		if account != "" {
			p.Set("account", account)
		}
		if eo := envObj(env); eo != nil {
			p.Set("env", eo)
		}
		_, _, err := h.call("agent.start", p, 40_000)
		if err == nil {
			return name, nil
		}
		e, js := err.(*hubError)
		if !js {
			return "", err
		}
		lastErr = e
		if notAvailableShell.MatchString(e.message) && attempt < 59 {
			h.taskSleep(500)
			continue
		}
		break
	}
	// On a Herdr Core pane, agent.start is always supported: a real failure
	// (agent_not_found, timeout, invalid_state, invalid_params, etc.) must be
	// surfaced instead of falling back to typing the raw command and pasting
	// the task into a bare shell (Discord: jym).
	if isCoreID(pane) && lastErr != nil {
		if e, ok := lastErr.(*hubError); !ok || !strings.Contains(e.message, "unknown variant") {
			return "", lastErr
		}
	}
	if _, _, err := h.call("pane.send_text", paneParams(pane, "text", commandLine(agent, args)), 0); err != nil {
		return "", err
	}
	if _, _, err := h.call("pane.send_keys", paneParams(pane, "keys", keysOf("enter")), 0); err != nil {
		return "", err
	}
	h.taskSleep(4000)
	return "", nil
}

// taskSleep is task's deps.sleep: a kick, then the wait.
func (h *hubSession) taskSleep(ms int) {
	h.kick()
	h.s.pause(ms)
}

// sendTask continues a chat or opens a new one and sends it the task.
func (h *hubSession) sendTask(req taskRequest) (*taskResult, error) {
	text := jsTrim(req.text)
	if text == "" && req.pane != "" {
		return nil, rpcErr("bad_request", "the task is empty")
	}
	agent := req.agent
	if agent == "" {
		agent = "claude"
	}
	title := ""
	if req.title != "" {
		var ok bool
		if title, ok = utf16Prefix(jsTrim(req.title), 60); !ok {
			return nil, errHubDefer
		}
	}
	raw, err := h.snapshot()
	if err != nil {
		return nil, err
	}
	snap, ok := parseSnap(raw)
	if !ok {
		return nil, errHubDefer
	}
	all := coreFirst(listWorkspaces(snap))

	if req.pane != "" {
		var ws *workspaceSummary
		var chat *chatSummary
		for i := range all {
			for j := range all[i].chats {
				if all[i].chats[j].pane == req.pane {
					ws, chat = &all[i], &all[i].chats[j]
					break
				}
			}
			if ws != nil {
				break
			}
		}
		if ws == nil {
			return nil, rpcErr("not_found", "no herdr chat "+req.pane+"; run `alma herdr chats`")
		}
		if chat.agent == "" {
			return nil, rpcErr("no_agent", req.pane+" is a shell with no agent in it; type a command into it with `alma herdr run --pane "+req.pane+" \"<command>\"`, or open a new chat in "+ws.label)
		}
		if chat.status == "working" {
			return nil, rpcErr("busy", busyText(req.pane))
		}
		if chat.status == "blocked" {
			return nil, rpcErr("agent_blocked", blockedText(req.pane))
		}
		if err := h.prompt(chat.pane, chat.pane, text, false); err != nil {
			return nil, err
		}
		tab := chat.tabID
		res := &taskResult{pane: chat.pane, tabID: &tab, wsID: ws.id, ws: ws.label, agent: chat.agent, reused: true}
		if chat.cwd != "" {
			c := chat.cwd
			res.cwd = &c
		}
		return res, nil
	}

	// `~/code` from a caller on another computer (alma herdr --computer)
	// is this computer's home; herdr takes no ~.
	if tildeRe.MatchString(req.cwd) {
		home, _ := lookupHome()
		if home == "" {
			home = os.Getenv("USERPROFILE")
		}
		if home == "" {
			home = "~"
		}
		if strings.Contains(home, "$") {
			return nil, errHubDefer // a replacement pattern
		}
		req.cwd = home + req.cwd[1:]
	}
	// herdr's shell cannot start in a folder that is not there, and says only
	// `cannot start "/bin/zsh": No such file or directory` (a handoff from
	// another computer, with that computer's folder).
	// A folder in WSL on Windows is named the Linux way, from a pane there
	// or from a Mac handing a chat over to it (Discord: -。-).
	if req.cwd != "" && !req.asleep && !isDir(hereDir(req.cwd)) {
		return nil, rpcErr("not_found", "there is no folder "+trimSlash(req.cwd)+" here")
	}

	var ws *workspaceSummary
	if req.workspace != "" {
		ws, ok = findWorkspace(all, req.workspace)
		if !ok {
			return nil, errHubDefer
		}
		if ws == nil {
			if req.cwd == "" {
				return nil, rpcErr("not_found", "no herdr workspace matches \""+req.workspace+"\"; run `alma herdr workspaces`, or pass --cwd <folder> --new-workspace to create one")
			}
			if !req.newWorkspace {
				return nil, rpcErr("not_found", "no open herdr workspace matches \""+req.workspace+"\"; run `alma herdr workspaces` to see open workspaces, or pass --new-workspace to create a new workspace")
			}
		}
	} else if req.cwd != "" {
		// Step A: direct match (including symlink-canonical fallback in findWorkspace).
		ws, ok = findWorkspace(all, req.cwd)
		if !ok {
			return nil, errHubDefer
		}
		// Step B: git worktree -> main repository checkout workspace.
		var isWorktree bool
		if ws == nil {
			var mainRoot string
			mainRoot, isWorktree = worktreeMainRoot(req.cwd)
			if mainRoot != "" {
				ws, ok = findWorkspace(all, mainRoot)
				if !ok {
					return nil, errHubDefer
				}
			}
		}
		// Step C: temp or worktree dir -> caller's workspace (if open).
		if ws == nil && isTempOrWorktreeDir(req.cwd, isWorktree) {
			callerWs := req.callerWorkspace
			if callerWs == "" && req.callerPane != "" {
				for j := range snap.panes {
					if snap.panes[j].id == req.callerPane {
						callerWs = snap.panes[j].workspace
						break
					}
				}
			}
			if callerWs != "" {
				ws, ok = findWorkspace(all, callerWs)
				if !ok {
					return nil, errHubDefer
				}
			}
		}
		// Step D: refuse implicit workspace creation unless explicitly requested.
		if ws == nil && !req.newWorkspace {
			return nil, rpcErr("not_found", "no open herdr workspace matches \""+trimSlash(req.cwd)+"\"; run `alma herdr workspaces` and pass --workspace <name|id> to open a tab in an existing workspace, or pass --new-workspace to create a new workspace")
		}
	} else {
		return nil, rpcErr("bad_request", "say where: --pane, --workspace or --cwd")
	}

	var pane, workspaceID, label, branch string
	var cwd *string
	// inWorktree asks for the chat's own worktree, only for this chat: the
	// workspace's choice for the chats made by hand stays as it is.
	inWorktree := func(p *jsonx.Object) {
		if req.worktree {
			wt := obj("once", true)
			if req.worktreeBase != "" {
				wt.Set("base", req.worktreeBase)
			}
			p.Set("worktree", wt)
		}
	}
	if ws != nil {
		workspaceID, label = ws.id, ws.label
		if req.cwd != "" {
			c := trimSlash(req.cwd)
			cwd = &c
		} else if ws.folder != "" {
			c := ws.folder
			cwd = &c
		}
		p := jsonx.NewObject()
		p.Set("workspace_id", ws.id)
		p.Set("focus", false)
		if cwd != nil && *cwd != "" {
			p.Set("cwd", hereDir(*cwd))
		}
		if isCoreID(ws.id) && isCoreID(req.parentPane) {
			p.Set(CoreParentParam, req.parentPane)
		}
		inWorktree(p)
		made, _, err := h.call("tab.create", p, 0)
		if err != nil {
			return nil, err
		}
		pane, _ = firstPaneID(made)
		cwd, branch = madeWorktree(made, cwd)
	} else {
		c := trimSlash(req.cwd)
		cwd = &c
		label = req.workspace
		if label == "" {
			label = baseLabel(c)
		}
		if label == "" {
			label = c
		}
		p := jsonx.NewObject()
		p.Set("label", label)
		p.Set("cwd", hereDir(c))
		p.Set("focus", false)
		if isCoreID(req.parentPane) {
			p.Set(CoreParentParam, req.parentPane) // the old herdr never sees it (toBackend)
		}
		made, _, err := h.call("workspace.create", p, 0)
		if err != nil {
			return nil, err
		}
		pane, _ = firstPaneID(made)
		if o, ok := jsonx.AsObject(made); ok {
			if w, ok := jsonx.AsObject(o.Val("workspace")); ok {
				workspaceID, _ = w.Val("workspace_id").(string)
			}
		}
		// The workspace is the repository's own folder, so the next chat for
		// it finds it, and the chat's worktree is a tab in it: a workspace
		// made in the worktree would be one more for each chat.
		if req.worktree && pane != "" && workspaceID != "" {
			blank := pane
			p := obj("workspace_id", workspaceID, "focus", false, "cwd", hereDir(c))
			if isCoreID(workspaceID) && isCoreID(req.parentPane) {
				p.Set(CoreParentParam, req.parentPane)
			}
			inWorktree(p)
			made, _, err := h.call("tab.create", p, 0)
			if err != nil {
				h.dropBlank(blank, err)
				return nil, err
			}
			pane, _ = firstPaneID(made)
			cwd, branch = madeWorktree(made, cwd)
			if pane != "" {
				h.dropBlank(blank, nil)
			}
		}
	}
	if pane == "" {
		return nil, rpcErr("open_failed", "herdr opened no pane for the new chat")
	}
	// Remembered before the agent starts: a trust screen ends the task with
	// an error, and the workspace is still ours (task.ts's remember).
	remembered := false
	remember := func(id string) {
		if ws != nil || remembered || id == "" || req.asleep {
			return
		}
		remembered = true
		h.s.markOpened(id)
	}
	if ws == nil {
		id := workspaceID
		if id == "" {
			if raw, err := h.snapshot(); err == nil {
				if s, ok := parseSnap(raw); ok {
					for j := range s.panes {
						if s.panes[j].id == pane {
							id = s.panes[j].workspace
							break
						}
					}
				}
			}
		}
		remember(id)
	}

	name := ""
	if !req.asleep {
		var err error
		if name, err = h.startAgent(pane, agent, req.args, req.account, req.env); err != nil {
			h.dropBlank(pane, err)
			return nil, err
		}
	}
	if text != "" && !req.asleep {
		target := name
		if target == "" {
			target = pane
		}
		// So the thread it begins is named for this pane, with other Codex
		// panes in the folder: on Windows no process says which is whose,
		// and a Codex started there (a lead's thread, a handoff) stayed
		// "no new Codex session" for good (X: @lingran7031). Herdr Core's
		// finder knows its terminals by address.
		if agent == "codex" {
			herdrtranscript.NoteCodexPrompt(fromCoreID(pane), text, float64(time.Now().UnixMilli()))
		}
		if err := h.prompt(target, pane, text, true); err != nil {
			h.dropBlank(pane, err)
			return nil, err
		}
	}

	var tabID *string
	for i := 0; i < 20 && (tabID == nil || *tabID == ""); i++ {
		raw, err := h.snapshot()
		if err != nil {
			return nil, err
		}
		var found *snapPane
		if s, ok := parseSnap(raw); ok {
			for j := range s.panes {
				if s.panes[j].id == pane {
					found = &s.panes[j]
					break
				}
			}
		}
		if found != nil {
			t := found.tab
			tabID = &t
			if workspaceID == "" {
				workspaceID = found.workspace
			}
		} else {
			h.taskSleep(100)
		}
	}
	remember(workspaceID)
	if tabID != nil && *tabID != "" && title != "" {
		p := jsonx.NewObject()
		p.Set("tab_id", *tabID)
		p.Set("label", title)
		if _, _, err := h.call("tab.rename", p, 0); err != nil {
			if _, js := err.(*hubError); !js {
				return nil, err
			}
		}
	}
	return &taskResult{pane: pane, tabID: tabID, wsID: workspaceID, ws: label, agent: agent, cwd: cwd, branch: branch}, nil
}

// madeWorktree is the folder and branch of the worktree a new tab was opened
// in, or cwd and "" when it has none.
func madeWorktree(made any, cwd *string) (*string, string) {
	path, _ := routeField(made, "worktree", "path").(string)
	branch, _ := routeField(made, "worktree", "branch").(string)
	if path == "" {
		return cwd, ""
	}
	return &path, branch
}

// dropBlank closes the tab a new chat was opened in when its start failed
// and left only a shell there: otherwise each failed start is one more
// "Tab N" in the agents list that opens to an empty terminal (Discord:
// xiaoyumuxi). A pane whose agent is still there (a trust screen, a task it
// didn't take) stays, for the person to answer.
func (h *hubSession) dropBlank(pane string, why error) {
	if e, ok := why.(*hubError); ok && e.isCode("agent_blocked") {
		return // a trust screen: the person answers it there
	}
	raw, err := h.snapshot()
	if err != nil {
		return
	}
	s, ok := parseSnap(raw)
	if !ok {
		return
	}
	tab := ""
	for _, p := range s.panes {
		if p.id == pane {
			if p.agent != "" {
				return
			}
			tab = p.tab
		}
	}
	if tab == "" {
		return
	}
	for _, p := range s.panes {
		if p.tab == tab && p.id != pane {
			return // not the tab this start opened by itself
		}
	}
	if _, _, err := h.call("tab.close", obj("tab_id", tab), 0); err != nil {
		log.Printf("[herdr] task %s: close its blank tab: %v", pane, err)
	}
}

type savedAttachment struct {
	filename, path, mediaType string
	size, width, height       float64
}

// parseAttachments reads turnAttachments' answer; ok is false for a shape
// SavedAttachment doesn't have, and isArray false for no array at all
// (attachments.filter throws, and the task goes without them).
func parseAttachments(v any) (out []savedAttachment, isArray, ok bool) {
	a, isArr := v.([]any)
	if !isArr {
		return nil, false, true
	}
	for _, e := range a {
		o, isObj := jsonx.AsObject(e)
		if !isObj {
			return nil, true, false
		}
		var s savedAttachment
		var okP, okM, okF bool
		s.path, okP = reqStr(o, "path")
		s.mediaType, okM = reqStr(o, "mediaType")
		s.filename, okF = optStr(o, "filename")
		size, okS := o.Val("size").(float64)
		if !okP || !okM || !okF || !okS {
			return nil, true, false
		}
		s.size = size
		for _, k := range []string{"width", "height"} {
			switch n := o.Val(k).(type) {
			case nil:
			case float64:
				if k == "width" {
					s.width = n
				} else {
					s.height = n
				}
			default:
				return nil, true, false
			}
		}
		out = append(out, s)
	}
	return out, true, true
}

// jsToFixed is Number.prototype.toFixed(digits), as threadshttp has it.
func jsToFixed(x float64, f int) string {
	if math.IsNaN(x) {
		return "NaN"
	}
	if math.Abs(x) >= 1e21 || math.IsInf(x, 0) {
		return jsonx.ToString(x)
	}
	sign := ""
	if x < 0 {
		sign = "-"
	}
	x = math.Abs(x)
	exact := strconv.FormatFloat(x, 'f', 1100, 64) // every float64 is exact here
	dot := strings.IndexByte(exact, '.')
	digits := []byte(exact[:dot] + exact[dot+1:dot+1+f])
	if exact[dot+1+f] >= '5' {
		i := len(digits) - 1
		for ; i >= 0; i-- {
			if digits[i] == '9' {
				digits[i] = '0'
				continue
			}
			digits[i]++
			break
		}
		if i < 0 {
			digits = append([]byte{'1'}, digits...)
		}
	}
	intLen := len(digits) - f
	s := string(digits[:intLen])
	if f > 0 {
		s += "." + string(digits[intLen:])
	}
	return sign + s
}

func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	fl := math.Floor(x)
	if x-fl >= 0.5 {
		return fl + 1
	}
	return fl
}

func formatSize(b float64) string {
	if b >= 1_048_576 {
		return jsToFixed(b/1_048_576, 1) + " MB"
	}
	return jsonx.FormatNumber(math.Max(1, jsRound(b/1024))) + " KB"
}

func describeAttachment(a savedAttachment) string {
	dims := ""
	if a.width != 0 && a.height != 0 {
		dims = ", " + jsonx.FormatNumber(a.width) + "x" + jsonx.FormatNumber(a.height)
	}
	return a.mediaType + dims + ", " + formatSize(a.size)
}

var cjkRe = lazyre.New(`[\x{3040}-\x{30ff}\x{3400}-\x{9fff}\x{ac00}-\x{d7af}]`)

// appendAttachmentPaths is the task with every attachment of the turn
// named by its path, those the task gives already left out.
func appendAttachmentPaths(task string, as []savedAttachment) string {
	seen := map[string]bool{}
	var missing []savedAttachment
	for _, a := range as {
		if seen[a.path] || strings.Contains(task, a.path) {
			continue
		}
		seen[a.path] = true
		missing = append(missing, a)
	}
	if len(missing) == 0 {
		return task
	}
	zh := cjkRe.MatchString(task)
	kind := func(a savedAttachment) string {
		switch {
		case strings.HasPrefix(a.mediaType, "image/"):
			if zh {
				return "附图"
			}
			return "Image"
		case strings.HasPrefix(a.mediaType, "video/"):
			if zh {
				return "视频"
			}
			return "Video"
		}
		if zh {
			return "附件"
		}
		return "File"
	}
	lines := make([]string, len(missing))
	for i, a := range missing {
		if zh {
			orig := ""
			if a.filename != "" {
				orig = "，原名 " + a.filename
			}
			lines[i] = "- " + kind(a) + "：" + a.path + "（" + describeAttachment(a) + orig + "）"
		} else {
			orig := ""
			if a.filename != "" {
				orig = ", originally " + a.filename
			}
			lines[i] = "- " + kind(a) + ": " + a.path + " (" + describeAttachment(a) + orig + ")"
		}
	}
	head := "[Files the user sent with this request, saved on this Mac; open them with Read:"
	if zh {
		head = "[用户在这条请求里发来的附件，已保存在本机，可直接用 Read 打开："
	}
	return strings.TrimRightFunc(task, jsonx.IsJSSpace) + "\n\n" + head + "\n" + strings.Join(lines, "\n") + "]"
}

// busyText and blockedText are task.ts's: a chat that can't take work now can
// still be shown to the user, by the card command (bin/alma `herdr card`).
func busyText(pane string) string {
	return pane + " is in the middle of a turn, so it can't take a task now. To only show the user where it is, run `alma herdr card --pane " + pane + "` (its card, nothing sent); to hand work over, wait until it is free, pick a free chat or open a new one"
}

func blockedText(pane string) string {
	return pane + " is waiting on the user (`alma herdr answer --pane " + pane + "` answers its screen). To only show the user where it is, run `alma herdr card --pane " + pane + "`; to hand work over, pick a free chat or open a new one"
}

// coreFirst is coreFirst: Herdr Core's workspaces ahead of the old herdr's,
// each side in order, so a project in both (being moved) gets its new chats
// in Herdr Core when found by name or folder.
func coreFirst(all []workspaceSummary) []workspaceSummary {
	out := make([]workspaceSummary, 0, len(all))
	for _, w := range all {
		if isCoreID(w.id) {
			out = append(out, w)
		}
	}
	for _, w := range all {
		if !isCoreID(w.id) {
			out = append(out, w)
		}
	}
	return out
}

// homeWorkspace is homeWorkspace: where a chat goes back to, its own
// workspace, but the Herdr Core one of the same name when its own is the
// old herdr's; else the one holding its folder. ok is false when the port
// can't tell what JavaScript would find.
func homeWorkspace(s *herdrSnap, workspaceID, folder string) (*workspaceSummary, bool) {
	all := coreFirst(listWorkspaces(s))
	var own *workspaceSummary
	if workspaceID != "" {
		for i := range all {
			if all[i].id == workspaceID {
				own = &all[i]
				break
			}
		}
	}
	found := own
	if own != nil && !isCoreID(own.id) {
		var ok bool
		if found, ok = findWorkspace(all, own.label); !ok {
			return nil, false
		}
	}
	if found == nil && folder != "" {
		var ok bool
		if found, ok = findWorkspace(all, folder); !ok {
			return nil, false
		}
		if found == nil {
			if mainRoot, _ := worktreeMainRoot(folder); mainRoot != "" {
				if found, ok = findWorkspace(all, mainRoot); !ok {
					return nil, false
				}
			}
		}
	}
	return found, true
}

var plainArg = lazyre.New(`^[\w./:=@-]+$`)

// commandLine is the agent's command as startAgent types it: each argument
// a shell word, quoted unless plain.
func commandLine(agent string, args []string) string {
	words := []string{agent}
	for _, a := range args {
		if plainArg.MatchString(a) {
			words = append(words, a)
		} else {
			words = append(words, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
		}
	}
	return strings.Join(words, " ")
}

// AppendAttachmentPathsOf is appendAttachmentPaths over a list as
// recordTurnAttachments answers it; ok is false for one Go does not read.
func AppendAttachmentPathsOf(task string, list any) (string, bool) {
	as, isArr, ok := parseAttachments(list)
	if !ok || !isArr {
		return "", false
	}
	return appendAttachmentPaths(task, as), true
}

// WorkspaceFolder is a herdr workspace, the folder its code is in and its
// repo's main folder, which a worktree's folder is not ("" for none).
type WorkspaceFolder struct{ ID, Label, Folder, Repo string }

// WorkspaceFolders is the snapshot's workspaces and their folders, as
// project.ts workspaceFolders reads them: what is not the expected shape is
// passed over rather than refused.
func WorkspaceFolders(snap any) []WorkspaceFolder {
	o, isObj := jsonx.AsObject(snap)
	if !isObj {
		return nil
	}
	var panes []snapPane
	if ps, ok := o.Val("panes").([]any); ok {
		for _, x := range ps {
			p, isObj := jsonx.AsObject(x)
			if !isObj {
				continue
			}
			ws, _ := p.Val("workspace_id").(string)
			cwd, _ := p.Val("cwd").(string)
			panes = append(panes, snapPane{workspace: ws, cwd: cwd})
		}
	}
	var out []WorkspaceFolder
	wss, _ := o.Val("workspaces").([]any)
	for _, x := range wss {
		w, isObj := jsonx.AsObject(x)
		if !isObj {
			continue
		}
		id, ok := w.Val("workspace_id").(string)
		if !ok {
			continue
		}
		ws := snapWorkspace{id: id}
		ws.label, _ = w.Val("label").(string)
		ws.folder, _ = w.Val("folder").(string)
		if wt, isObj := jsonx.AsObject(w.Val("worktree")); isObj {
			ws.checkout, _ = wt.Val("checkout_path").(string)
			ws.repoRoot, _ = wt.Val("repo_root").(string)
		}
		label := ws.label
		if label == "" {
			label = id
		}
		out = append(out, WorkspaceFolder{ID: id, Label: label, Folder: folderOf(ws, panes), Repo: trimSlash(ws.repoRoot)})
	}
	return out
}
