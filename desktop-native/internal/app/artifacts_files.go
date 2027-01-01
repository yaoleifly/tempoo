package app

// The dock's Files tab (FileExplorer.tsx beside FilePreview.tsx): its
// state, its loaders, and the layout of explorer, resize handle and
// preview. The explorer is in artifacts_files_explorer.go, the preview in
// artifacts_files_preview.go and artifacts_files_code.go, the workspace
// watcher in artifacts_files_watch.go.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artFilesState is the Files tab's state.
type artFilesState struct {
	// pending is a path artOpenFile asked to show, opened once the tree is in.
	pending string
	// extClient overrides s.cl(a) when previewing an external absolute path
	// clicked in a split-screen pane from another host.
	extClient *api.Client
	memFor    string // the workspace expanded belongs to

	tree     []*api.ArtFileNode
	loaded   bool
	loading  bool
	loadErr  string
	treeSeq  int
	expanded map[string]bool
	selected string
	scroll   ui.ScrollState
	reveal   string // a row to scroll into view once built

	// Files dragged from another app over the tree: the folder they would
	// drop into ("" the root) this frame, and last frame's, which is drawn.
	dropDir, dropShowDir string
	dropOn, dropShowOn   bool

	filterOpen  bool
	filterFocus bool
	query       string

	clip struct {
		path string
		cut  bool
	}

	renameOpen bool
	renamePath string
	renameVal  string
	renamePres presence
	mkdirOpen  bool
	mkdirFile  bool // New File: an empty file rather than a folder
	mkdirDir   string
	mkdirVal   string
	mkdirPres  presence
	delOpen    bool
	delPath    string
	delPres    presence

	view artFileView

	wrap       bool
	wrapLoaded bool
	mdCode     bool     // the markdown's Code side of Preview | Code
	csv        *ux23Csv // the CSV's table, parsed (ux23_csv.go)
	fmSrc      string   // the content mdSource last converted, and
	fmOut      string   // what it became (md_frontmatter.go)
	editing    bool
	draft      string
	saving     bool
	saveErr    string

	codeScroll ui.ScrollState
	wrapList   ui.ListState
	mdScroll   ui.ScrollState
	mdVis      ui.Rect  // the preview's scroll as last drawn: a long document builds only what is near it
	mdo        mdoState // the outline beside it (i955_outline.go)
	// places is where each file was scrolled when another one opened, so
	// coming back finds it there (after T3Code's file tabs); wrapRow is a
	// wrapped view's row still to scroll to once its lines are in (+1).
	places  map[string]artPlace
	wrapRow int

	// gotoPath and gotoLine are where project search (ux18_search.go)
	// opens the file: the view scrolls there once it has loaded, and the
	// line glows a moment, from flashAt.
	gotoPath  string
	gotoLine  int
	flashLine int
	flashAt   time.Time

	md     markdown.Options
	mdDark bool
	mdBg   ui.Color // Dark and Soft Dark are both dark
	mdSet  bool
}

// artFileView is the open file.
type artFileView struct {
	path      string
	kind      string
	seq       int
	loading   bool
	missing   bool
	err       string
	content   *api.ArtFileContent
	unlimited bool // previewing a large file anyway

	// the code view's highlighted lines, for content of this dark scheme
	lines     [][]ui.Span
	linesDark bool
	linesGen  int // x2_codetheme.go
	linesOf   *api.ArtFileContent
	codeW     float32 // the widest line, in DIPs

	img        ui.ImageSource
	imgPlay    *ui.VideoPlayer // img playing, for a GIF that moves
	imgW, imgH float32
	zoom       float32 // 0 until fitted
	panX, panY float32
	fitFor     [2]float32
}

// artFileTooLarge is the server's withheld response for a large file.
func (v *artFileView) tooLarge() bool { return v.content != nil && v.content.TooLarge }

func (st *artFilesState) bind(a *App, s *artState) {
	st.remember(s)
	var extCl *api.Client
	var gotoPath string
	var gotoLine int
	if st.pending != "" {
		extCl, gotoPath, gotoLine = st.extClient, st.gotoPath, st.gotoLine
	}
	*st = artFilesState{pending: st.pending, extClient: extCl, gotoPath: gotoPath, gotoLine: gotoLine, wrap: st.wrap, wrapLoaded: st.wrapLoaded}
	st.expanded = map[string]bool{}
	// The folders left open in this workspace open again (T3Code #35067).
	for k, v := range s.filesMem[s.wsPath] {
		st.expanded[k] = v
	}
	st.memFor = s.wsPath
	a.artLoadTree(s)
}

// remember keeps the open folders of the workspace the tab shows.
func (st *artFilesState) remember(s *artState) {
	if st.memFor == "" || st.expanded == nil {
		return
	}
	if s.filesMem == nil {
		s.filesMem = map[string]map[string]bool{}
	}
	s.filesMem[st.memFor] = st.expanded
	artMemTrim(s.filesMem, st.memFor)
}

func (st *artFilesState) leave(a *App, s *artState) {
	st.remember(s)
	st.treeSeq++
	st.view.seq++
	st.tree, st.loaded, st.loading, st.loadErr = nil, false, false, ""
	st.view = artFileView{seq: st.view.seq}
	st.selected = ""
	if st.pending == "" {
		st.extClient = nil
	}
	st.editing, st.saving, st.saveErr = false, false, ""
}

// fileChanged follows the workspace watcher: the open file reloads when it
// changes, and shows as missing once it (or a folder holding it) is really
// gone. An unlink is not proof: an atomic save (write a temp file, rename it
// over the path; editors' "safe write" moves the old one aside first) can
// report one for a path that is back a moment later, and the view said the
// file was moved or deleted right after the AI or another editor saved it
// (Discord: WSFcloud). So an unlink asks the server again after a beat, and
// only a 404 shows the file as missing.
func (st *artFilesState) fileChanged(a *App, s *artState, path, event string) {
	path = strings.TrimPrefix(path, "./")
	open := st.view.path
	if open == "" {
		return
	}
	switch event {
	case "unlink", "unlinkDir":
		if path == open || strings.HasPrefix(open, path+"/") {
			a.artRecheckFile(s, open, artRecheckDelay)
		}
	case "change", "add":
		if path == open && !st.editing {
			a.artLoadFile(s, open, false)
		}
	}
}

// artLoadTree fetches the tree over HTTP (the watcher's file_tree_sync
// keeps it current after).
func (a *App) artLoadTree(s *artState) {
	a.artLoadTreeOpts(s, false)
}

// artLoadTreeRefresh forces a fresh tree fetch, bypassing the server's cache.
func (a *App) artLoadTreeRefresh(s *artState) {
	a.artLoadTreeOpts(s, true)
}

func (a *App) artLoadTreeOpts(s *artState, forceRefresh bool) {
	st := &s.files
	if s.cl(a) == nil || s.wsID == "" {
		return
	}
	st.treeSeq++
	seq, id, hidden := st.treeSeq, s.wsID, s.wsHidden
	st.loading = true
	st.loadErr = ""
	c := s.cl(a)
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		var (
			files []*api.ArtFileNode
			err   error
		)
		if forceRefresh {
			files, _, err = c.ArtFilesRefresh(ctx, id, hidden)
		} else {
			files, _, err = c.ArtFiles(ctx, id, hidden)
		}
		a.update(func() {
			if st.treeSeq != seq || s.wsID != id {
				return
			}
			st.loading = false
			if err != nil {
				st.loadErr = err.Error()
				// Don't pop a disruptive global toast for slow/cancelled tree
				// loads; the explorer renders an inline retry without blocking
				// chat or agent actions.
				if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					a.showError(err.Error())
				}
				return
			}
			a.artSetTree(s, files)
		})
	}()
}

// artSetTree takes a new tree, from a fetch or the watcher.
func (a *App) artSetTree(s *artState, files []*api.ArtFileNode) {
	st := &s.files
	st.tree = files
	st.loaded = true
	st.loadErr = ""
	if st.view.path != "" && !st.view.missing && !c1ArtIsAbs(st.view.path) && !ga1HiddenUnshown(s, st.view.path) && artFindNode(files, st.view.path) == nil && st.view.content != nil {
		// Gone from the tree: the watcher's unlink may not have come (a
		// rename of a parent outside the watch). Not proof either: the tree
		// is capped and leaves out build folders, and one built mid-save
		// misses the file. Ask the server.
		a.artRecheckFile(s, st.view.path, 0)
	} else if st.view.missing && artFindNode(files, st.view.path) != nil {
		a.artLoadFile(s, st.view.path, false)
	}
}

// artRecheckDelay is how long an unlink waits before asking whether the
// file is there: past the watcher's own 100ms debounce, long enough for a
// save's rename to land.
const artRecheckDelay = 400 * time.Millisecond

// artRecheckFile asks the server whether the open file at path still
// exists, after delay: a 404 shows it as missing, anything else reloads it
// (it may have been replaced) unless it is being edited.
func (a *App) artRecheckFile(s *artState, path string, delay time.Duration) {
	st := &s.files
	v := &st.view
	if s.cl(a) == nil || s.wsID == "" {
		return
	}
	seq, c, id := v.seq, s.cl(a), s.wsID
	go func() {
		if delay > 0 {
			t := time.NewTimer(delay)
			select {
			case <-artCtx(a).Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
		ctx, cancel := context.WithTimeout(artCtx(a), 15*time.Second)
		defer cancel()
		_, err := c.ArtFileContent(ctx, id, path, 1)
		a.update(func() {
			if v.seq != seq || v.path != path || s.wsID != id {
				return // another load since: it has the answer
			}
			switch {
			case err != nil && artNotFound(err):
				v.missing = true
				v.loading = false
				v.content = nil
			case err != nil && artIsDirErr(err):
				v.kind = artKindDir
				v.loading = false
				v.content = nil
				v.err = ""
			case err != nil:
				// The server could not say: leave the view as it is.
			case !st.editing:
				a.artLoadFile(s, path, false)
			default:
				v.missing = false
			}
		})
	}()
}

func artCtx(a *App) context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

// extCl is the client used to load an external absolute file: the explicit
// cross-host client when set, else s.cl(a).
func (s *artState) extCl(a *App) *api.Client {
	if s.files.extClient != nil {
		return s.files.extClient
	}
	return s.cl(a)
}

// artSelectFile opens path in the preview.
func (a *App) artSelectFile(s *artState, path string) {
	st := &s.files
	if st.editing && st.view.path != path {
		st.editing, st.saveErr = false, ""
	}
	if !c1ArtIsAbs(path) {
		st.extClient = nil
	}
	st.selected = path
	if st.view.path == path && !st.view.missing {
		return
	}
	st.mdCode = false
	a.artLoadFile(s, path, false)
}

// artLoadFile loads path's content (or bytes, for images).
func (a *App) artLoadFile(s *artState, path string, unlimited bool) {
	st := &s.files
	v := &st.view
	v.seq++
	seq := v.seq
	if v.path != path {
		artSwapPlace(st, v.path, path)
		*v = artFileView{seq: seq}
	}
	v.path = path
	v.kind = artPreviewKind(path)
	v.loading = v.content == nil && v.img == nil
	v.missing = false
	v.err = ""
	v.unlimited = v.unlimited || unlimited
	if v.kind == artKindUnsupported {
		v.loading = false
		return
	}
	if a.artPathIsDir(s, path) {
		v.kind = artKindDir
		v.loading = false
		return
	}
	if a.c1ArtLoadExternal(s, path, seq) { // c1_art_view.go: a file outside the workspace
		return
	}
	if s.cl(a) == nil || s.wsID == "" {
		return
	}
	c, id := s.cl(a), s.wsID
	switch v.kind {
	case artKindImage:
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
			defer cancel()
			b, err := c.ArtFetchBytes(ctx, c.ArtBinaryURL(id, path), 64<<20)
			var src ui.ImageSource
			var play *ui.VideoPlayer
			if err == nil {
				src, err = ui.DecodeImage(b)
				if err == nil {
					releaseBitmapPixels(src)
					play = gifPlayer(b)
				}
			}
			a.update(func() {
				if v.seq != seq {
					return
				}
				v.loading = false
				if err != nil {
					switch {
					case artNotFound(err):
						v.missing = true
					case artIsDirErr(err):
						v.kind = artKindDir
					default:
						v.err = err.Error()
					}
					return
				}
				v.img, v.imgPlay = src, play
				v.imgW, v.imgH = ui.ImageSize(src)
				v.zoom = 0
			})
		}()
	case artKindText:
		max := int64(-1)
		if v.unlimited {
			max = 0
		}
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
			defer cancel()
			fc, err := c.ArtFileContent(ctx, id, path, max)
			a.update(func() {
				if v.seq != seq {
					return
				}
				v.loading = false
				if err != nil {
					switch {
					case artNotFound(err):
						v.missing = true
						v.content = nil
					case artIsDirErr(err):
						v.kind = artKindDir
						v.content = nil
					default:
						v.err = err.Error()
					}
					return
				}
				v.content = fc
			})
		}()
	default:
		v.loading = false
	}
}

// artWorkspaceIsRemote reports whether s's files live on another computer
// (either a remote chat / remote Herdr pane via artSide, or an SSH remote
// workspace whose RemoteHostID is set). Local os.Stat probes and local
// Finder / File Explorer folder actions must be skipped for remote paths.
func (a *App) artWorkspaceIsRemote(s *artState) bool {
	if a.artSide(s).remote {
		return true
	}
	if s != nil {
		if s.wsRemoteHostID != "" {
			return true
		}
		if s.wsID != "" {
			if ws := a.sbWorkspace(s.wsID); ws != nil && ws.RemoteHostID != nil && *ws.RemoteHostID != "" {
				return true
			}
		}
	}
	if id := a.artChatThread(s); id != "" {
		if t := a.threadByID(id); t != nil && t.WorkspaceID != nil && *t.WorkspaceID != "" {
			if ws := a.sbWorkspace(*t.WorkspaceID); ws != nil && ws.RemoteHostID != nil && *ws.RemoteHostID != "" {
				return true
			}
		}
		if ws := a.threadProjectWS(id); ws != nil && ws.RemoteHostID != nil && *ws.RemoteHostID != "" {
			return true
		}
	}
	return false
}

// artCanReveal reports whether local Finder / File Explorer reveal can show
// s's files: local workspaces reveal on disk, and remote Alma/Herdr chats
// download a local copy via artSide(s); SSH remote workspaces on a local
// backend have no local path to open.
func (a *App) artCanReveal(s *artState) bool {
	return !webFileUI && (!a.artWorkspaceIsRemote(s) || a.artSide(s).remote)
}

// artPathIsDir reports whether path is already known to be a directory
// (from the loaded workspace tree, or from local disk on this computer)
// before requesting its content over HTTP.
func (a *App) artPathIsDir(s *artState, path string) bool {
	if !c1ArtIsAbs(path) {
		if n := artFindNode(s.files.tree, path); n != nil {
			return n.Type == "directory"
		}
	}
	if a.artWorkspaceIsRemote(s) {
		return false
	}
	disk := path
	if !c1ArtIsAbs(disk) {
		if s.wsPath == "" {
			return false
		}
		disk = filepath.Join(s.wsPath, filepath.FromSlash(path))
	}
	fi, err := os.Stat(disk)
	return err == nil && fi.IsDir()
}

// artIsDirErr reports whether the server answered that the requested path is
// a directory (400 "Path is a directory" from current servers, or 500 EISDIR
// from older/remote servers).
func artIsDirErr(err error) bool {
	var e *api.Error
	if !errors.As(err, &e) {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(e.Message))
	if e.Status == 400 && (strings.Contains(msg, "is a directory") || strings.Contains(msg, "not a file")) {
		return true
	}
	return strings.Contains(msg, "eisdir") || strings.Contains(msg, "illegal operation on a directory")
}

// artNotFound: the server looked and the file is not there. Only its
// "File not found" answer says so; any other 404 (a workspace or route it
// does not know, a relay or proxy in between) or failure is not proof, and
// shows as an error with Retry rather than "moved or deleted" (Discord:
// Festria).
func artNotFound(err error) bool {
	var e *api.Error
	if !errors.As(err, &e) || e.Status != 404 {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Message)), "file not found")
}

// artCloseFile is the preview's X.
func (a *App) artCloseFile(s *artState) {
	st := &s.files
	st.view.seq++
	st.view = artFileView{seq: st.view.seq}
	st.selected = ""
	st.extClient = nil
	st.editing, st.saveErr = false, ""
}

// artRevealPath expands path's parents and selects it in the tree.
func (a *App) artRevealPath(s *artState, path string) {
	st := &s.files
	if st.expanded == nil {
		st.expanded = map[string]bool{}
	}
	for _, d := range artParentDirs(path) {
		st.expanded[d] = true
	}
	st.selected = path
	st.reveal = path
	if s.explorerCollapsed {
		s.explorerCollapsed = false
	}
}

// artOpenPending opens what artOpenFile asked for, once the tree is in.
func (a *App) artOpenPending(s *artState) {
	st := &s.files
	if st.pending == "" {
		return
	}
	extNoWS := s.wsID == "" && c1ArtIsAbs(st.pending)
	extOutside := c1ArtIsAbs(st.pending) && (s.wsID == "" || s.wsPath != "" && c1ArtIsAbs(c1ArtDockPath(st.pending, s.wsPath)))
	if !st.loaded && !extOutside {
		return
	}
	raw := st.pending
	st.pending = ""
	// may climb out of it ("../../x.md"), which the workspace route refuses.
	p := c1ArtDockPath(raw, s.wsPath)
	if st.gotoLine > 0 && st.gotoPath == raw {
		st.gotoPath = p
	}
	a.artRevealPath(s, p)
	if n := artFindNode(st.tree, p); n != nil && n.Type == "directory" {
		st.expanded[p] = true
		return
	}
	a.w5ArtAfterReveal(s, raw) // w5_resources.go: an end card's preview folds the explorer
	if extNoWS {
		a.artSetExplorerCollapsed(s, true)
	}
	if st.view.path == p && !st.view.missing && !st.editing {
		// A link opens what the file holds now. The open one was kept: a
		// file outside the workspace (~/.config/alma/MEMORY.md) has no
		// watcher, and after the AI changed it and took the change back
		// its link still showed the version first read (Discord: 南京最清纯).
		st.selected = p
		a.artLoadFile(s, p, false)
		return
	}
	a.artSelectFile(s, p)
}

// artFilesTab is the tab: the explorer (or nothing, collapsed), its
// resize handle, and the preview.
func (a *App) artFilesTab(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	if st.expanded == nil {
		st.expanded = map[string]bool{}
	}
	if !st.wrapLoaded {
		st.wrapLoaded = true
		var w bool
		if artPrefGet("alma.filePreview.wordWrap", &w) {
			st.wrap = w
		}
		var ew float32
		if artPrefGet("alma:explorer-width", &ew) && ew >= artExplorerMin && ew <= artExplorerMax {
			s.explorerW = ew
		}
	}
	if !st.loaded && !st.loading && st.loadErr == "" && s.wsID != "" && s.cl(a) != nil {
		a.artLoadTree(s)
	}
	a.artOpenPending(s)
	ui.Row(c.Key("art-files")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		if !s.explorerCollapsed {
			w := s.explorerW
			if w < artExplorerMin {
				w = artExplorerMin
			}
			ui.Column(c.Key("art-explorer")).Width(w).Shrink(0).MinHeight(0).
				BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
				a.artExplorer(c, p, s)
				a.artExplorerHandle(c, p, s)
			})
		}
		ui.Column(c.Key("art-preview")).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Clip().Children(func() {
			a.artPreview(c, p, s)
		})
	})
	a.artFileDialogs(c, p, s)
}

// artExplorerHandle is the explorer's w-1 resize strip on its right edge.
func (a *App) artExplorerHandle(c *ui.Context, p *theme.Palette, s *artState) {
	h := ui.Box(c.Key("art-explorer-resize")).Absolute().Top(0).Bottom(0).Right(-1.625).Width(3.25).
		Cursor(ui.CursorResizeColumn)
	if !s.explorerResizing {
		szTitleTip(c, p, h, sbDividerHint())
	}
	if dx, _, ok := h.Dragged(); ok {
		if !s.explorerResizing {
			s.explorerResizing = true
			s.explorerStartW = s.explorerW
		}
		// Dragged is per frame: the start width carries the unclamped sum.
		s.explorerStartW += dx
		s.explorerW = max(float32(artExplorerMin), min(float32(artExplorerMax), s.explorerStartW))
	}
	if _, _, ended := h.DragEnded(); ended {
		s.explorerResizing = false
		artPrefSet("alma:explorer-width", s.explorerW)
	}
	if h.DoubleClicked() {
		s.explorerW = artExplorerDefault
		artPrefSet("alma:explorer-width", s.explorerW)
	}
	switch {
	case s.explorerResizing:
		h.Background(p.Primary.Alpha(0.3))
	case h.Hovered():
		h.Background(p.Primary.Alpha(0.2))
	}
	h.Transition(colorFade(hoverDuration))
}

// artSetExplorerCollapsed folds the explorer away or back. The fold is not
// kept: a file opened from a chat folds it for its preview, and Files opened
// again from the dock shows the explorer (artUnfoldOnFiles).
func (a *App) artSetExplorerCollapsed(s *artState, v bool) {
	s.explorerCollapsed = v
}

// artUnfoldOnFiles unfolds the explorer when the user brings up the Files
// tab: a tab, the rail, the tab menu, or ⌘⌥B onto Files.
func (a *App) artUnfoldOnFiles(s *artState, tab string) {
	if tab == artTabFiles && s.explorerCollapsed {
		a.artSetExplorerCollapsed(s, false)
	}
}

// artPlace is a file's scroll position in the preview.
type artPlace struct {
	codeX, codeY, mdY float32
	wrapRow           int
}

// artSwapPlace keeps from's scroll position and puts to's back: where it
// was left, or the top for a file not seen yet.
func artSwapPlace(st *artFilesState, from, to string) {
	if st.places == nil {
		st.places = map[string]artPlace{}
	}
	if from != "" {
		pl := artPlace{codeX: st.codeScroll.X, codeY: st.codeScroll.Y, mdY: st.mdScroll.Y}
		if st.wrap {
			pl.wrapRow, _ = st.wrapList.Visible()
		}
		st.places[from] = pl
	}
	pl := st.places[to]
	st.codeScroll.X, st.codeScroll.Y, st.mdScroll.Y = pl.codeX, pl.codeY, pl.mdY
	st.wrapRow = 0
	if st.wrap {
		st.wrapList.ScrollTo(0, ui.Start)
		st.wrapRow = pl.wrapRow + 1
	}
}
