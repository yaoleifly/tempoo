package app

// FileExplorer.tsx: the EXPLORER header and its actions, the filter row,
// the tree with its context menus, and the rename / new file / new folder
// / delete dialogs.

import (
	"context"
	"errors"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artFIBtn is a ghost icon button of the Files tab.
type artFIBtn struct {
	size, radius, icon float32
	fg, hoverFg        ui.Color // hoverFg zero = fg
	hoverBg            ui.Color // zero = bg-muted
	active             bool     // bg-muted (and hoverFg) at rest
	spin               bool
	disabled           bool
}

func (o artFIBtn) build(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Size(o.size, o.size).Radius(o.radius).Label(label).Tooltip(label).
		Disabled(o.disabled).Justify(ui.Center).AlignItems(ui.Center)
	fg := o.fg
	hovered := b.Hovered() && !o.disabled
	if o.active || hovered {
		bg := p.Muted
		if hovered && !o.active && o.hoverBg != (ui.Color{}) {
			bg = o.hoverBg
		}
		b.Background(bg)
		if o.hoverFg != (ui.Color{}) {
			fg = o.hoverFg
		}
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
	return b.Children(func() {
		ic := ui.Icon(c, icon).Size(o.icon, o.icon).TextColor(fg)
		if o.spin {
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
		}
	})
}

// artExplorer is the explorer column: header, filter, tree.
func (a *App) artExplorer(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	ui.Row(c.Key("art-ex-head")).Height(26).Shrink(0).FillWidth().Padding(0, 6.5).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		mgLabelText(c, p, i18n.T("artifactsUi.explorer", "Explorer")).NoWrap().Unselectable()
		ui.Spacer(c)
		ui.Row(c).Gap(1.625).AlignItems(ui.Center).Children(func() {
			btn := artFIBtn{size: 19.5, radius: radiusMd, icon: 9.75, fg: p.Foreground}
			f := btn
			f.active = st.filterOpen
			if f.build(c.Key("ex-filter"), p, artFISearch, i18n.T("fileExplorer.filter", "Filter files")).Clicked() {
				if st.filterOpen {
					st.filterOpen, st.query = false, ""
				} else {
					st.filterOpen, st.filterFocus = true, true
				}
			}
			if btn.build(c.Key("ex-collapse-all"), p, artFIListCollapse, i18n.T("fileExplorer.collapseAll", "Collapse all folders")).Clicked() {
				a.w1CollapseAll(s) // w1_explorer.go
			}
			if btn.build(c.Key("ex-expand-all"), p, artFIFolderTree, i18n.T("fileExplorer.expandAll", "Expand all folders")).Clicked() {
				a.w1ExpandAll(s) // w1_explorer.go
			}
			icon, label := artFIEyeOff, i18n.T("fileExplorer.showHiddenFiles", "Show hidden files")
			if s.wsHidden {
				icon, label = artFIEye, i18n.T("fileExplorer.hideHiddenFiles", "Hide hidden files")
			}
			if btn.build(c.Key("ex-hidden"), p, icon, label).Clicked() {
				a.artToggleHidden(s)
			}
			r := btn
			r.spin = st.loading
			if r.build(c.Key("ex-refresh"), p, artFIRefreshCw, i18n.T("common.refresh", "Refresh")).Clicked() {
				a.artLoadTreeRefresh(s)
			}
			if btn.build(c.Key("ex-fold"), p, artFIPanelLeftClose, i18n.T("fileExplorer.collapse", "Collapse explorer")).Clicked() {
				a.artSetExplorerCollapsed(s, true)
			}
		})
	})
	if st.filterOpen {
		a.artFilterRow(c, p, s)
	}
	a.artTree(c, p, s)
}

// artToggleHidden flips showHiddenFiles: the watcher's tree, the fetch,
// and the thread's metadata.
func (a *App) artToggleHidden(s *artState) {
	s.wsHidden = !s.wsHidden
	a.artWatchSetHidden(s, s.wsHidden)
	a.artLoadTree(s)
	if a.client != nil && s.threadID != "" && !s.hd {
		c, id, v := a.client, s.threadID, s.wsHidden
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 15*time.Second)
			defer cancel()
			_, _ = c.UpdateThread(ctx, id, map[string]any{"metadata": map[string]any{"showHiddenFiles": v}})
		}()
	}
}

// artFilterRow is the filter input under the header.
func (a *App) artFilterRow(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	ui.Column(c.Key("art-ex-filter")).Shrink(0).Padding(3.25, 6.5).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Box(c).FillWidth().Height(19.5).Children(func() {
			in := ui.TextInputBase(c.Key("in"), &st.query).FillWidth().Height(19.5).Radius(radiusMd).
				Background(p.Muted.Alpha(0.6)).Padding(0, 19.5).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
				Placeholder(i18n.T("fileExplorer.filterPlaceholder", "Filter by name or path…")).PlaceholderColor(p.MutedForeground).
				Label(i18n.T("fileExplorer.filter", "Filter files"))
			if st.filterFocus {
				st.filterFocus = false
				in.Focus()
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				// Enter opens the first file the filter shows (⌘P's quick
				// open, ux17_dock.go).
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					if nodes, ok := a.w1VisibleNodes(s); ok {
						if f := ux17FirstFile(nodes, st.query); f != "" {
							a.artSelectFile(s, f)
						}
					}
					return true
				}
				if k.Key == ui.KeyEscape && k.Mods == 0 {
					if st.query != "" {
						st.query = ""
					} else {
						st.filterOpen = false
					}
					return true
				}
				return false
			})
			ui.Icon(c, artFISearch).Absolute().Left(4.875).Top(4.875).Size(9.75, 9.75).TextColor(p.MutedForeground).PassThrough()
			if st.query != "" {
				b := artFIBtn{size: 13, radius: radiusXs, icon: 9.75, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: ui.Color{}}.
					build(c.Key("clear"), p, artFIX, i18n.T("fileExplorer.clearFilter", "Clear filter"))
				b.Absolute().Right(3.25).Top(3.25)
				if b.Clicked() {
					st.query = ""
				}
			}
		})
	})
}

// artTreeRow is one built row.
type artTreeRow struct {
	n     *api.ArtFileNode
	level int
}

// artTree is the scrolling tree.
func (a *App) artTree(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	tokens := artFilterTokens(st.query)
	nodes := a.c1ArtStreamTree(s, st.tree) // c1_art_stream.go: files being written
	expanded := st.expanded
	var filt artFiltered
	filtering := len(tokens) > 0
	if filtering {
		filt = artFilterTree(nodes, tokens, artFilterLimit)
		nodes = filt.nodes
		expanded = map[string]bool{}
		for k := range filt.autoExpanded {
			expanded[k] = true
		}
		// What the user folded or opened for this query beats the
		// filter's opening (w1_explorer.go).
		for k, v := range a.w1FilterExp(s) {
			expanded[k] = v
		}
	}
	var rows []artTreeRow
	var walk func([]*api.ArtFileNode, int)
	walk = func(ns []*api.ArtFileNode, lvl int) {
		for _, n := range ns {
			rows = append(rows, artTreeRow{n, lvl})
			if n.Type == "directory" && expanded[n.Path] {
				walk(n.Children, lvl+1)
			}
		}
	}
	walk(nodes, 0)

	st.dropShowDir, st.dropShowOn = st.dropDir, st.dropOn
	st.dropDir, st.dropOn = "", false
	sc := ui.Scroll(c.Key("art-tree")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.scroll)
	// Files from Finder or Explorer dropped off any row go to the root
	// (artifacts_files_drop.go); a row takes its own.
	if sc.FileDragOver() {
		st.dropOn = true
	}
	if files := sc.DroppedFiles(); len(files) > 0 {
		a.artDropFiles(s, "", files)
	}
	bdDropRing(sc, p, st.dropShowOn && st.dropShowDir == "")
	defer func() {
		if st.dropOn != st.dropShowOn || st.dropDir != st.dropShowDir {
			c.Invalidate()
		}
	}()
	sc.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("fileExplorer.contextMenu.newFile", "New File")).Chosen() {
			a.artAskNew(s, "", true)
		}
		if m.Item(i18n.T("fileExplorer.contextMenu.newFolder", "New Folder")).Chosen() {
			a.artAskNew(s, "", false)
		}
		if st.clip.path != "" {
			if m.Item(i18n.T("fileExplorer.contextMenu.paste", "Paste")).Chosen() {
				a.artPaste(s, "")
			}
		}
	})
	sc.Children(func() {
		ui.Column(c).FillWidth().Padding(3.25, 0).Children(func() {
			switch {
			case filtering && len(rows) == 0:
				ui.Text(c, i18n.T("fileExplorer.noMatches", "No files match")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).Padding(26, 13).TextAlign(ui.Center).FillWidth()
			case !st.loaded && !st.loading && st.loadErr != "" && len(nodes) == 0:
				ui.Column(c).FillWidth().Padding(26, 13).Gap(6.5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("fileExplorer.loadFailed", "Couldn't load workspace files.")).FontSize(textSm).
						LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
					if mgBtn(c.Key("ex-retry"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("common.retry", "Retry")}).Clicked() {
						a.artLoadTreeRefresh(s)
					}
				})
			case st.loaded && len(nodes) == 0:
				ui.Text(c, i18n.T("artifactsUi.noFilesYet", "No files yet. AI will create files here.")).FontSize(textSm).
					LineHeight(lhSm).TextColor(p.MutedForeground).Padding(26, 13).TextAlign(ui.Center).FillWidth()
			}
			lo, hi := artTreeWindow(c, st, rows)
			if lo > 0 {
				ui.Box(c.Key("art-tree-above")).Height(float32(lo) * artTreeRowH).FillWidth()
			}
			for _, r := range rows[lo:hi] {
				a.artTreeRow(c, p, s, r, tokens, expanded)
			}
			if hi < len(rows) {
				ui.Box(c.Key("art-tree-below")).Height(float32(len(rows)-hi) * artTreeRowH).FillWidth()
			}
			if filtering && filt.limited {
				ui.Text(c, i18n.T("fileExplorer.resultLimit", "Showing the first {{count}} matches. Refine your search to narrow the results.",
					"count", strconv.Itoa(artFilterLimit))).FontSize(textXs).LineHeight(lhXs).
					TextColor(p.MutedForeground).Padding(6.5, 9.75)
			}
		})
	})
}

// artTreeRow builds one row of the tree.
func (a *App) artTreeRow(c *ui.Context, p *theme.Palette, s *artState, r artTreeRow, tokens []string, expanded map[string]bool) {
	st := &s.files
	n := r.n
	dir := n.Type == "directory"
	open := dir && expanded[n.Path]
	selected := st.selected == n.Path
	row := ui.Row(c.Key("row:" + n.Path)).FillWidth().Height(artTreeRowH).PaddingStart(float32(r.level)*12 + 8).PaddingEnd(6.5).
		Gap(3.25).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(n.Name)
	hovered := row.Hovered()
	fg := p.Foreground
	switch {
	case selected:
		// Hover on the selected row deepens its own tint; the plain-row
		// hover (a faint muted wash) replaced it and the selection vanished.
		if hovered {
			row.Background(p.Primary.Alpha(0.2))
		} else {
			row.Background(p.Primary.Alpha(0.15))
		}
		fg = p.Primary
	case hovered:
		row.Background(p.Muted.Alpha(0.6))
	}
	fg = a.c1ArtRowFg(p, n.Path, fg) // c1_art_view.go: text-primary while written
	if st.clip.cut && st.clip.path == n.Path {
		row.Opacity(0.5)
	}
	if st.reveal == n.Path {
		st.reveal = ""
		row.ScrollIntoView()
	}
	if row.Clicked() {
		if dir {
			if len(tokens) > 0 {
				a.w1FilterToggle(s, n.Path, expanded[n.Path]) // w1_explorer.go
			} else if expanded[n.Path] {
				a.c1ArtUserCollapsed()
				delete(st.expanded, n.Path)
			} else {
				st.expanded[n.Path] = true
			}
		} else {
			a.artSelectFile(s, n.Path)
		}
	}
	row.ContextMenu(func(m *ui.Menu) { a.artRowMenu(c, m, s, n) })
	into := n.Path // where files dropped on the row go: the folder, or the file's
	if !dir {
		if into = path.Dir(n.Path); into == "." {
			into = ""
		}
	}
	if row.FileDragOver() {
		st.dropDir, st.dropOn = into, true
	}
	if files := row.DroppedFiles(); len(files) > 0 {
		a.artDropFiles(s, into, files)
	}
	if dir && st.dropShowOn && st.dropShowDir == n.Path {
		row.Background(p.Primary.Alpha(0.15))
	}
	row.Children(func() {
		if dir {
			ui.Box(c).Size(13, 13).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ic := artFIChevronRight
				if open {
					ic = artFIChevronDown
				}
				ui.Icon(c, ic).Size(9.75, 9.75).TextColor(p.MutedForeground)
			})
			ic := artFIFolder
			if open {
				ic = artFIFolderOpen
			}
			ui.Icon(c, ic).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		} else {
			ui.Box(c).Size(13, 13).Shrink(0)
			if !a.c1ArtRowIcon(c, p, n.Path) {
				ui.Icon(c, artFileIcon(n.Name)).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
			}
		}
		if len(tokens) > 0 {
			ui.RichText(c, artHighlightSpans(n.Name, tokens, fg, p.Primary.Alpha(0.2))...).Grow(1).Shrink(1).MinWidth(0).
				FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).TextAlign(ui.Start).Unselectable()
		} else {
			ui.Text(c, n.Name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(fg).
				MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Unselectable()
		}
		a.c1ArtRowLabel(c, p, n.Path)
	})
}

// artRowMenu is a row's context menu.
func (a *App) artRowMenu(c *ui.Context, m *ui.Menu, s *artState, n *api.ArtFileNode) {
	st := &s.files
	dir := n.Type == "directory"
	if m.Item(i18n.T("references.actions.referenceFile", "Mention in chat")).Chosen() {
		a.artConvOf(s).mention(n) // art_conv.go: Alma's reference token (w1_explorer.go), or @path in a herdr chat
	}
	if m.Item(i18n.T("references.scratch.add", "Add as reference")).Chosen() {
		a.artConvOf(s).reference(n) // art_conv.go: Alma's scratch (ap_scratch.go), or a herdr attachment
	}
	m.Separator()
	if m.Item(i18n.T("fileExplorer.contextMenu.copy", "Copy")).Chosen() {
		st.clip.path, st.clip.cut = n.Path, false
	}
	if m.Item(i18n.T("fileExplorer.contextMenu.cut", "Cut")).Chosen() {
		st.clip.path, st.clip.cut = n.Path, true
	}
	if dir && st.clip.path != "" {
		if m.Item(i18n.T("fileExplorer.contextMenu.paste", "Paste")).Chosen() {
			a.artPaste(s, n.Path)
		}
	}
	if dir {
		if m.Item(i18n.T("fileExplorer.contextMenu.newFile", "New File")).Chosen() {
			a.artAskNew(s, n.Path, true)
		}
		if m.Item(i18n.T("fileExplorer.contextMenu.newFolder", "New Folder")).Chosen() {
			a.artAskNew(s, n.Path, false)
		}
	}
	m.Separator()
	if m.Item(i18n.T("fileExplorer.contextMenu.rename", "Rename")).Chosen() {
		st.renameOpen, st.renamePath, st.renameVal = true, n.Path, n.Name
	}
	if webFileUI && !dir && m.Item(webDownloadLabel()).Chosen() {
		a.webDownloadArtFile(s, n.Path)
	}
	if a.artCanReveal(s) && m.Item(artRevealLabel()).Chosen() {
		a.artRevealInFolder(s, n.Path)
	}
	m.Separator()
	if m.Item(i18n.T("fileExplorer.contextMenu.copyRelativePath", "Copy Relative Path")).Chosen() {
		c.WriteClipboard(n.Path)
	}
	if m.Item(i18n.T("fileExplorer.contextMenu.copyAbsolutePath", "Copy Absolute Path")).Chosen() {
		c.WriteClipboard(artAbsPath(s.wsPath, n.Path))
	}
	m.Separator()
	if m.Item(i18n.T("fileExplorer.contextMenu.delete", "Delete")).Chosen() {
		st.delOpen, st.delPath = true, n.Path
	}
}

func artRevealLabel() string {
	if runtime.GOOS == "darwin" {
		return i18n.T("fileExplorer.contextMenu.revealInFinder", "Reveal in Finder")
	}
	return i18n.T("fileExplorer.contextMenu.revealInExplorer", "Reveal in File Explorer")
}

// artRevealHook, set by tests, takes the path Reveal would show.
var artRevealHook func(string)

// artRevealInFolder shows s's wsPath/rel in the file manager: a remote
// chat's or remote herdr pane's file as its fetched copy (artSide).
func (a *App) artRevealInFolder(s *artState, rel string) {
	wsPath := s.wsPath
	if artRevealHook != nil && wsPath != "" {
		artRevealHook(rcJoin(wsPath, rel))
		return
	}
	if !mygo.App.IsReady() || wsPath == "" || !a.artCanReveal(s) {
		return
	}
	a.sideReveal(a.artSide(s), rcJoin(wsPath, rel)) // rc_files.go: a remote workspace is there
}

// artMentionPath is "Mention in chat": @path into the thread's composer.
func (a *App) artMentionPath(s *artState, p string) {
	if a.artHdMention(s, p) { // hd_art.go
		return
	}
	key := s.threadID
	if key == "" {
		key = a.current
	}
	if a.draft == nil {
		return
	}
	token := "@" + p
	if d := a.draft[key]; d != "" && !strings.HasSuffix(d, " ") && !strings.HasSuffix(d, "\n") {
		token = " " + token
	}
	a.draft[key] += token + " "
}

// artAskNew opens the new file (file) or new folder dialog in dir ("" =
// the root).
func (a *App) artAskNew(s *artState, dir string, file bool) {
	st := &s.files
	st.mkdirOpen, st.mkdirFile, st.mkdirDir, st.mkdirVal = true, file, dir, ""
}

// artJoin joins a workspace dir and a name.
func artJoin(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// artFileOp runs op off the UI thread, then refreshes the tree.
func (a *App) artFileOp(s *artState, op func(ctx context.Context, c *api.Client, id string) error, done func()) {
	if s.cl(a) == nil || s.wsID == "" {
		return
	}
	c, id := s.cl(a), s.wsID
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		err := op(ctx, c, id)
		a.update(func() {
			if s.wsID != id {
				return
			}
			if err != nil {
				a.showError(err.Error())
				return
			}
			if done != nil {
				done()
			}
			a.artLoadTree(s)
		})
	}()
}

// artPaste copies or moves the clipboard's item into dir.
func (a *App) artPaste(s *artState, dir string) {
	st := &s.files
	src, cut := st.clip.path, st.clip.cut
	if src == "" {
		return
	}
	dst := artJoin(dir, path.Base(src))
	if dst == src {
		return
	}
	a.artFileOp(s, func(ctx context.Context, c *api.Client, id string) error {
		if cut {
			return c.ArtMove(ctx, id, src, dst)
		}
		return c.ArtCopy(ctx, id, src, dst)
	}, func() {
		if cut {
			st.clip.path, st.clip.cut = "", false
		}
		if dir != "" {
			st.expanded[dir] = true
		}
	})
}

// artFileDialogs builds the rename, new file / new folder and delete
// dialogs.
func (a *App) artFileDialogs(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files

	// Rename
	oldName := path.Base(st.renamePath)
	renameOK := strings.TrimSpace(st.renameVal) != "" && strings.TrimSpace(st.renameVal) != oldName
	doRename := func() {
		if !renameOK {
			return
		}
		old, name := st.renamePath, strings.TrimSpace(st.renameVal)
		st.renameOpen = false
		var np string
		a.artFileOp(s, func(ctx context.Context, c *api.Client, id string) error {
			var err error
			np, err = c.ArtRename(ctx, id, old, name)
			return err
		}, func() {
			if np == "" {
				np = artJoin(path.Dir(old), name)
				np = strings.TrimPrefix(np, "./")
			}
			if st.view.path == old {
				a.artLoadFile(s, np, false)
			} else if strings.HasPrefix(st.view.path, old+"/") {
				a.artLoadFile(s, np+strings.TrimPrefix(st.view.path, old), false)
			}
			if st.selected == old {
				st.selected = np
			}
			if st.expanded[old] {
				delete(st.expanded, old)
				st.expanded[np] = true
			}
		})
	}
	g3Dialog(c, p, "art-rename", &st.renamePres, st.renameOpen, func() { st.renameOpen = false }, func() {
		g3DialogHeader(c, p, i18n.T("fileExplorer.renameDialog.title", "Rename"))
		ui.Column(c).Padding(3.25, 16.25).Children(func() {
			in := g5Input(c.Key("rename-in"), p, &st.renameVal, i18n.T("fileExplorer.renameDialog.placeholder", "Enter new name"))
			if st.renamePres.entering {
				in.Focus()
			}
			if in.Submitted() {
				doRename()
			}
		})
		g3DialogFooter(c, func() {
			if g3Button(c.Key("cancel"), p, false, i18n.T("fileExplorer.renameDialog.cancel", "Cancel"), false).Clicked() {
				st.renameOpen = false
			}
			if sButton(c.Key("save"), p, btnPrimary, i18n.T("fileExplorer.renameDialog.save", "Save"), !renameOK).Clicked() {
				doRename()
			}
		})
	})

	// New file / new folder
	mkdirOK := strings.TrimSpace(st.mkdirVal) != ""
	doMkdir := func() {
		if !mkdirOK {
			return
		}
		dir, name, file := st.mkdirDir, strings.TrimSpace(st.mkdirVal), st.mkdirFile
		st.mkdirOpen = false
		target := artJoin(dir, name)
		a.artFileOp(s, func(ctx context.Context, c *api.Client, id string) error {
			if !file {
				return c.ArtMkdir(ctx, id, target)
			}
			created, err := c.ArtTouch(ctx, id, target)
			if err == nil && !created {
				err = errors.New(i18n.T("fileExplorer.newFileDialog.exists", `"{{name}}" already exists.`, "name", name))
			}
			return err
		}, func() {
			if dir != "" {
				st.expanded[dir] = true
			}
			if file {
				// The new file opens, its folders open and its row shows.
				for d := path.Dir(target); d != "." && d != "/" && d != ""; d = path.Dir(d) {
					st.expanded[d] = true
				}
				st.reveal = target
				a.artSelectFile(s, target)
			}
		})
	}
	title, placeholder := i18n.T("fileExplorer.newFolderDialog.title", "New Folder"),
		i18n.T("fileExplorer.newFolderDialog.placeholder", "Enter folder name")
	if st.mkdirFile {
		title, placeholder = i18n.T("fileExplorer.newFileDialog.title", "New File"),
			i18n.T("fileExplorer.newFileDialog.placeholder", "Enter file name")
	}
	g3Dialog(c, p, "art-mkdir", &st.mkdirPres, st.mkdirOpen, func() { st.mkdirOpen = false }, func() {
		g3DialogHeader(c, p, title)
		ui.Column(c).Padding(3.25, 16.25).Children(func() {
			in := g5Input(c.Key("mkdir-in"), p, &st.mkdirVal, placeholder)
			if st.mkdirPres.entering {
				in.Focus()
			}
			if in.Submitted() {
				doMkdir()
			}
		})
		g3DialogFooter(c, func() {
			if g3Button(c.Key("cancel"), p, false, i18n.T("fileExplorer.newFolderDialog.cancel", "Cancel"), false).Clicked() {
				st.mkdirOpen = false
			}
			if sButton(c.Key("create"), p, btnPrimary, i18n.T("fileExplorer.newFolderDialog.create", "Create"), !mkdirOK).Clicked() {
				doMkdir()
			}
		})
	})

	// Delete
	g3AlertDialog(c, p, "art-delete", &st.delPres, st.delOpen, func() { st.delOpen = false },
		i18n.T("fileExplorer.contextMenu.delete", "Delete"),
		i18n.T("fileExplorer.contextMenu.deleteConfirm", `Are you sure you want to delete "{{name}}"?`, "name", path.Base(st.delPath)),
		func() {
			if g3AlertButton(c.Key("cancel"), p, false, i18n.T("fileExplorer.renameDialog.cancel", "Cancel")).Clicked() {
				st.delOpen = false
			}
			if g3AlertButton(c.Key("delete"), p, true, i18n.T("fileExplorer.contextMenu.delete", "Delete")).Clicked() {
				target := st.delPath
				st.delOpen = false
				a.artFileOp(s, func(ctx context.Context, c *api.Client, id string) error {
					return c.ArtDeleteFile(ctx, id, target)
				}, func() {
					if st.view.path == target || strings.HasPrefix(st.view.path, target+"/") {
						a.artCloseFile(s)
					}
					if st.clip.path == target {
						st.clip.path = ""
					}
				})
			}
		})
}

// artTreeRowH is a file tree row's height: every row has it.
const artTreeRowH = 22.75

// artTreeWindowMin is how many rows the tree builds in full; past it,
// only those near the view (after T3Code #29996): a folder of thousands
// of files otherwise rebuilt every row each frame.
const artTreeWindowMin = 400

// artTreeWindow is the rows [lo, hi) to build: all of a small tree, the
// view and a screenful either side of it for a big one, taking in the
// row a reveal asks for (it scrolls there on this frame).
func artTreeWindow(c *ui.Context, st *artFilesState, rows []artTreeRow) (lo, hi int) {
	n := len(rows)
	if n <= artTreeWindowMin {
		return 0, n
	}
	view := st.scroll.Bounds(c).H
	if view <= 0 {
		view = 1200
	}
	top := st.scroll.Y - 3.25 // the column's top padding
	if st.reveal != "" {
		for i, r := range rows {
			if r.n.Path == st.reveal {
				if y := float32(i) * artTreeRowH; y < top || y+artTreeRowH > top+view {
					top = y - view/2
				}
				break
			}
		}
	}
	per := int(view/artTreeRowH) + 1
	lo = max(0, int(top/artTreeRowH)-per)
	hi = min(n, lo+3*per)
	return lo, hi
}

// artAbsPath is rel under the workspace root, in the root's own separator:
// a Windows folder (C:\work) gets backslashes all the way, a POSIX one
// (local or a remote host's) slashes.
func artAbsPath(root, rel string) string {
	if strings.Contains(root, `\`) && !strings.Contains(root, "/") {
		return strings.TrimRight(root, `\`) + `\` + strings.ReplaceAll(rel, "/", `\`)
	}
	return strings.TrimSuffix(root, "/") + "/" + rel
}
