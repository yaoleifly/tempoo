package app

// Opening a local folder or single file directly in Alma (Discord: Lifesign):
// via OS "Open with Alma" right-click context menus (Finder / Explorer / Linux
// file managers), dropping onto the Alma icon, CLI positional path args, or
// alma://open?path=... deep links.
//
// Folder mode reuses or creates a workspace for the directory and opens a
// fresh Agent chat bound to it (switching to Alma chat view if currently on
// Herdr) with the workspace Files dock ready. Single-file mode resolves the
// deepest existing workspace containing the file (or reuses/creates one for
// its parent directory), opens a fresh Agent chat bound to it, pre-inserts
// the file's @ reference chip in the composer (never auto-sending), and opens
// the file in the right-side Files preview panel.

import (
	"context"
	"errors"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type openPathState struct {
	mu       sync.Mutex
	pending  []string
	busy     bool
	wsAsking bool
}

var (
	openPathWorkDir = os.Getwd
	openPathHomeDir = os.UserHomeDir
)

// openPathFixWinDriveQuote repairs a Windows Explorer quirk where a registry
// command `"$INSTDIR\Alma.exe" "%V"` on a drive root expands to `"C:\"` and
// CommandLineToArgvW parses `\"` as a literal quote, yielding `C:"`.
func openPathFixWinDriveQuote(p, goos string) string {
	if goos == "windows" && len(p) == 3 && openPathASCIIAlpha(p[0]) && p[1] == ':' && p[2] == '"' {
		return p[:2] + `\`
	}
	return p
}

func openPathASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// openPathNormalizeInput turns a raw local path or file:// URL into a cleaned
// local path (resolving relative paths against wd and expanding ~). It returns
// false for empty strings and non-file URL schemes (such as alma:// or http://).
func openPathNormalizeInput(raw, wd string) (string, bool) {
	return openPathNormalizeForOS(raw, wd, runtime.GOOS)
}

func openPathNormalizeForOS(raw, wd, goos string) (string, bool) {
	if raw == "" {
		return "", false
	}
	p := openPathFixWinDriveQuote(raw, goos)
	low := strings.ToLower(p)
	switch {
	case strings.HasPrefix(low, "file://"):
		u, err := url.Parse(p)
		if err != nil {
			return "", false
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			p = filepath.FromSlash("//" + u.Host + u.Path)
		} else {
			pathPart := u.Path
			if goos == "windows" && len(pathPart) >= 3 && pathPart[0] == '/' && openPathASCIIAlpha(pathPart[1]) && pathPart[2] == ':' {
				pathPart = pathPart[1:]
			}
			p = filepath.FromSlash(pathPart)
		}
	default:
		// Reject URL schemes like alma://, http://, https:// while allowing
		// single-letter Windows drive prefixes (C:\...).
		if scheme, rest, ok := strings.Cut(p, ":"); ok && len(scheme) > 1 {
			if strings.HasPrefix(rest, "//") || strings.EqualFold(scheme, "alma") {
				return "", false
			}
		}
	}
	if p == "" {
		return "", false
	}
	if p == "~" || strings.HasPrefix(p, "~/") || (goos == "windows" && strings.HasPrefix(p, `~\`)) {
		if home, err := openPathHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if !filepath.IsAbs(p) && wd != "" {
		p = filepath.Join(wd, p)
	}
	return filepath.Clean(p), true
}

// openPathsFromArgs extracts existing local file or directory paths from CLI
// positional arguments, skipping flags (until "--") and URL schemes other than
// file://. Relative arguments are resolved against wd.
func openPathsFromArgs(args []string, wd string) []string {
	var out []string
	seen := map[string]bool{}
	endOfFlags := false
	for _, arg := range args {
		if arg == "" {
			continue
		}
		if !endOfFlags {
			if arg == "--" {
				endOfFlags = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		p, ok := openPathNormalizeInput(arg, wd)
		if !ok {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = filepath.Clean(abs)
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// openPathHasPending reports whether a local open-path request is queued or in
// flight (safe from any goroutine, including gd1 launch target selection).
func (a *App) openPathHasPending() bool {
	a.openPath.mu.Lock()
	defer a.openPath.mu.Unlock()
	return len(a.openPath.pending) > 0 || a.openPath.busy
}

// openPathReady reports whether the client and workspace list are ready to
// resolve an incoming folder or file path.
func (a *App) openPathReady() bool {
	return a.client != nil && (a.sb.wsLoaded || a.sb.workspaces != nil)
}

// openPathLink opens the path of an alma://open link. A web page can hand one
// over, so it only opens what is on this computer.
func (a *App) openPathLink(raw string) {
	wd, _ := openPathWorkDir()
	if openPathIsAway(raw, wd, runtime.GOOS) {
		a.menusShowWindow()
		a.showError(i18n.T("workspace.openPath.unreadable", "Cannot read path: {{path}}", "path", raw))
		return
	}
	a.openPathRequest(raw)
}

// openPathIsAway reports a path on another computer: on Windows just looking
// at \\server\share signs in there. WSL's own folders look the same but are here.
func openPathIsAway(raw, wd, goos string) bool {
	if goos != "windows" {
		return false
	}
	p, ok := openPathNormalizeForOS(raw, wd, goos)
	if !ok {
		return false
	}
	p = strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	if !strings.HasPrefix(p, `\\`) {
		return false
	}
	for _, here := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
		if strings.HasPrefix(p, here) {
			return false
		}
	}
	return !(strings.HasPrefix(p, `\\?\`) && len(p) > 6 && openPathASCIIAlpha(p[4]) && p[5] == ':' && p[6] == '\\')
}

// openPathRequest queues a local folder or file to open in Alma, processing it
// immediately once the backend client and workspaces have loaded.
func (a *App) openPathRequest(raw string) {
	a.updRestoreMarkExplicit()
	a.gd1.mu.Lock()
	a.gd1.startMin = "" // explicit open cancels Start minimized
	a.gd1.mu.Unlock()

	a.openPath.mu.Lock()
	a.openPath.pending = append(a.openPath.pending, raw)
	a.openPath.mu.Unlock()

	a.openPathFlush()
}

// openPathFlush drains the next queued open-path request once the client and
// workspace list are ready.
func (a *App) openPathFlush() {
	if a.client == nil {
		return
	}
	if !a.openPathReady() {
		a.openPath.mu.Lock()
		hasPending := len(a.openPath.pending) > 0
		alreadyAsking := a.openPath.wsAsking
		if hasPending && !alreadyAsking {
			a.openPath.wsAsking = true
		}
		a.openPath.mu.Unlock()
		if hasPending && !alreadyAsking {
			a.sbFetchWorkspaces()
		}
		return
	}
	a.openPath.mu.Lock()
	if a.openPath.busy || len(a.openPath.pending) == 0 {
		a.openPath.mu.Unlock()
		return
	}
	raw := a.openPath.pending[0]
	a.openPath.pending = a.openPath.pending[1:]
	a.openPath.busy = true
	a.openPath.mu.Unlock()

	a.openPathStart(raw)
}

func (a *App) openPathFinish() {
	a.openPath.mu.Lock()
	a.openPath.busy = false
	a.openPath.mu.Unlock()
	a.openPathFlush()
}

func (a *App) openPathStart(raw string) {
	a.menusShowWindow()
	if a.rc.sel != "" {
		a.rcSelect("")
	}
	wd, _ := openPathWorkDir()
	if strings.TrimSpace(raw) == "" {
		a.showError(i18n.T("workspace.openPath.missing", "Path could not be found: {{path}}", "path", raw))
		a.openPathFinish()
		return
	}
	clean, ok := openPathNormalizeInput(raw, wd)
	if !ok {
		a.showError(i18n.T("workspace.openPath.missing", "Path could not be found: {{path}}", "path", raw))
		a.openPathFinish()
		return
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		a.showError(i18n.T("workspace.openPath.failed", "Failed to open in Alma: {{error}}", "error", err.Error()))
		a.openPathFinish()
		return
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			a.showError(i18n.T("workspace.openPath.missing", "Path could not be found: {{path}}", "path", abs))
		case errors.Is(err, os.ErrPermission):
			a.showError(i18n.T("workspace.openPath.unreadable", "Cannot read path: {{path}}", "path", abs))
		default:
			a.showError(i18n.T("workspace.openPath.failed", "Failed to open in Alma: {{error}}", "error", err.Error()))
		}
		a.openPathFinish()
		return
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		a.showError(i18n.T("workspace.openPath.unreadable", "Cannot read path: {{path}}", "path", abs))
		a.openPathFinish()
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			a.showError(i18n.T("workspace.openPath.unreadable", "Cannot read path: {{path}}", "path", abs))
		} else {
			a.showError(i18n.T("workspace.openPath.failed", "Failed to open in Alma: {{error}}", "error", err.Error()))
		}
		a.openPathFinish()
		return
	}
	_ = f.Close()

	c := a.client
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cached := append([]api.Workspace(nil), a.sb.workspaces...)
	isDir := info.IsDir()

	go func() {
		var (
			ws      *api.Workspace
			relPath string
			created bool
			wsErr   error
		)
		if isDir {
			ws = openPathMatchDir(cached, abs)
			if ws == nil {
				ws, created, wsErr = openPathEnsureWorkspace(ctx, c, abs)
			}
		} else {
			ws, relPath = openPathMatchFile(cached, abs)
			if ws == nil {
				dir := filepath.Dir(abs)
				ws = openPathMatchDir(cached, dir)
				if ws == nil {
					ws, created, wsErr = openPathEnsureWorkspace(ctx, c, dir)
				}
				if ws != nil {
					if r, _, ok := openPathRelWithin(ws.Path, abs); ok {
						relPath = r
					} else {
						relPath = filepath.Base(abs)
					}
				}
			}
		}
		var (
			thread    *api.Thread
			threadErr error
		)
		if wsErr == nil && ws != nil {
			thread, threadErr = c.CreateThread(ctx, map[string]any{
				"title":       api.NewThreadTitle,
				"workspaceId": ws.ID,
			})
		}
		a.update(func() {
			defer a.openPathFinish()
			if wsErr != nil || ws == nil {
				msg := "unknown error"
				if wsErr != nil {
					msg = wsErr.Error()
				}
				a.showError(i18n.T("workspace.openPath.failed", "Failed to open in Alma: {{error}}", "error", msg))
				return
			}
			a.openPathSyncWorkspace(*ws, created)
			a.openPathApplySession(*ws, relPath, thread, threadErr)
		})
	}()
}

// openPathEnsureWorkspace creates a workspace for dir, falling back to a fresh
// workspace list lookup if the server reports that a workspace for dir already
// exists.
func openPathEnsureWorkspace(ctx context.Context, c *api.Client, dir string) (*api.Workspace, bool, error) {
	ws, err := c.CreateWorkspace(ctx, dir, openPathWorkspaceName(dir))
	if err == nil && ws != nil {
		return ws, true, nil
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists") {
		if fresh, err2 := c.Workspaces(ctx, true, true); err2 == nil {
			if existing := openPathMatchDir(fresh, dir); existing != nil {
				return existing, false, nil
			}
		}
	}
	return nil, false, err
}

// openPathSyncWorkspace ensures the resolved or created workspace is reflected
// immediately in the sidebar and composer workspace caches, and refreshes the
// server list when newly created or missing locally.
func (a *App) openPathSyncWorkspace(ws api.Workspace, created bool) {
	found := false
	for i := range a.sb.workspaces {
		if a.sb.workspaces[i].ID == ws.ID {
			a.sb.workspaces[i] = ws
			found = true
			break
		}
	}
	if !found {
		a.sb.workspaces = append(a.sb.workspaces, ws)
	}
	a.sbTouch()
	if created {
		a.ux72Joined(ws.ID)
	}
	cw := a.cmpWs()
	cw.byID[ws.ID] = &api.CmpWorkspace{
		ID:           ws.ID,
		Name:         ws.Name,
		Path:         ws.Path,
		RemoteHostID: ws.RemoteHostID,
		IsTemporary:  ws.IsTemporary,
		IsWorktree:   ws.IsWorktree,
	}
	if created || !found {
		a.sbFetchWorkspaces()
		a.cmpWsLoad(true, nil)
	}
}

// openPathApplySession switches to Alma chat view on a fresh session bound to
// ws, pre-attaching relPath as an @file reference chip (without auto-sending)
// and opening the right-side Files panel (on relPath for single-file mode).
func (a *App) openPathApplySession(ws api.Workspace, relPath string, thread *api.Thread, threadErr error) {
	if threadErr == nil && thread != nil {
		if thread.WorkspaceID == nil || *thread.WorkspaceID == "" {
			id := ws.ID
			thread.WorkspaceID = &id
		}
		a.mergeThreadMeta(*thread)
		a.sbTouch()
		ts := a.state(thread.ID)
		ts.data = &api.ThreadWithMessages{Thread: *thread}
		a.cvTeamRoute(thread.ID)
		a.pushNav(thread.ID)
		a.sbLeaveFresh(a.current, thread.ID)
		a.sbMarkFresh(thread.ID)
		a.cv.page = ""
		a.current = thread.ID
		ts.entryFence = nowMs()
		if a.sb.projCollapsed[ws.ID] {
			a.sbProjToggle(ws.ID)
		}
		a.sbFocusThread(thread.ID)

		s := a.artS()
		s.lastCurrent = thread.ID
		s.keepTab = true
		if relPath != "" {
			a.cmpRefInsertExternal(thread.ID, openPathFileLabel(relPath), apFileURI(ws.ID, relPath), true)
			a.artOpenFile(relPath)
		} else {
			k := thread.ID
			a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus = 0, k, &k
			a.artUnfoldOnFiles(s, artTabFiles)
			a.artOpen(artTabFiles)
		}
		if s.wsID == "" || s.threadID != thread.ID {
			a.artBind(thread.ID)
		}
		return
	}

	// Fallback if thread creation failed: land on a fresh home draft scoped to ws.
	a.navigate("")
	a.cmpWsPatch("", map[string]any{"workspaceId": ws.ID})
	if relPath != "" {
		a.cmpRefInsertExternal("", openPathFileLabel(relPath), apFileURI(ws.ID, relPath), true)
	} else {
		k := ""
		a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus = 0, k, &k
	}
}

func openPathWorkspaceName(dir string) string {
	name := filepath.Base(filepath.Clean(dir))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return dir
	}
	return name
}

func openPathFileLabel(relPath string) string {
	base := pathpkg.Base(strings.TrimRight(relPath, "/"))
	if base == "" || base == "." || base == "/" {
		return relPath
	}
	return base
}

func openPathSameStr(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// openPathEqual reports whether a and b refer to the same local path, checking
// both cleaned paths and symlink-resolved targets.
func openPathEqual(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if openPathSameStr(ca, cb) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	if errA == nil && errB == nil {
		return openPathSameStr(filepath.Clean(ra), filepath.Clean(rb))
	}
	return false
}

// openPathRelWithin checks whether filePath lies strictly inside wsPath (with
// proper directory-boundary semantics so /tmp/foo never matches /tmp/foobar),
// returning its slash-separated relative path and the matched root length.
func openPathRelWithin(wsPath, filePath string) (rel string, rootLen int, ok bool) {
	check := func(root, target string) (string, int, bool) {
		root = filepath.Clean(root)
		target = filepath.Clean(target)
		r, err := filepath.Rel(root, target)
		if err != nil || r == "" || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
			return "", 0, false
		}
		return filepath.ToSlash(r), len(root), true
	}
	if r, n, ok := check(wsPath, filePath); ok {
		return r, n, true
	}
	wsReal, errW := filepath.EvalSymlinks(filepath.Clean(wsPath))
	fileReal, errF := filepath.EvalSymlinks(filepath.Clean(filePath))
	if errW == nil && errF == nil {
		return check(wsReal, fileReal)
	}
	return "", 0, false
}

func openPathIsLocal(ws *api.Workspace) bool {
	return ws != nil && ws.Path != "" && (ws.RemoteHostID == nil || *ws.RemoteHostID == "")
}

func openPathIsArchived(ws *api.Workspace) bool {
	return ws.ArchivedAt != nil && *ws.ArchivedAt != ""
}

// openPathMatchDir finds an existing local workspace whose path equals dir,
// preferring active listed workspaces over hidden or archived ones.
func openPathMatchDir(list []api.Workspace, dir string) *api.Workspace {
	var best *api.Workspace
	bestScore := -1
	for i := range list {
		ws := &list[i]
		if !openPathIsLocal(ws) || !openPathEqual(ws.Path, dir) {
			continue
		}
		score := 0
		if !openPathIsArchived(ws) {
			score += 4
		}
		if !ws.IsTemporary {
			score += 2
		}
		if ws.ShowInList {
			score += 1
		}
		if score > bestScore {
			copyWS := *ws
			best = &copyWS
			bestScore = score
		}
	}
	return best
}

// openPathMatchFile finds the deepest active local workspace containing file
// and returns it alongside the file's slash-separated relative path inside it.
func openPathMatchFile(list []api.Workspace, file string) (*api.Workspace, string) {
	var best *api.Workspace
	var bestRel string
	bestDepth := -1
	bestTie := -1
	for i := range list {
		ws := &list[i]
		if !openPathIsLocal(ws) || openPathIsArchived(ws) || (ws.IsTemporary && !ws.ShowInList) {
			continue
		}
		rel, depth, ok := openPathRelWithin(ws.Path, file)
		if !ok {
			continue
		}
		tie := 0
		if ws.ShowInList {
			tie += 2
		}
		if !ws.IsWorktree {
			tie += 1
		}
		if depth > bestDepth || (depth == bestDepth && tie > bestTie) {
			copyWS := *ws
			best = &copyWS
			bestRel = rel
			bestDepth = depth
			bestTie = tie
		}
	}
	return best, bestRel
}
