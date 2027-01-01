package app

// ChatMessageEndResources: the cards after a reply, rows on one surface
// (reply_rows.go):
//   - website resources (skill-supplied, type website with a target): a
//     Globe card that opens the address (http(s) in the browser, else the
//     path in its app); menu Open / Copy link ("Link copied");
//   - file resources: with a workspace, a click previews the file in the
//     dock's Files tab with the explorer folded (directories reveal in the
//     tree), the arrow is its own button opening it in the OS app, and the
//     menu starts with "Review in sidebar"; without one, a click opens it
//     in the OS app;
//   - workspace-relative tool paths join the workspace (toAbsolutePath).

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w5ResState: the dock's Files explorer folds once the file an end card
// asked for opens.
type w5ResState struct {
	foldOnOpen string // the pending path whose open folds the explorer
}

// w5ResAbs is toAbsolutePath: an absolute path as it is, a relative one
// joined to the workspace, "" when there is none to join it to.
func w5ResAbs(p, ws string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "/") || len(p) > 2 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return p
	}
	if ws == "" {
		return ""
	}
	rel := strings.TrimLeft(strings.TrimPrefix(p, "./"), `/\`)
	sep := "/"
	if strings.Contains(ws, `\`) && !strings.Contains(ws, "/") {
		sep = `\`
	}
	joined := ws + sep + rel
	if strings.HasSuffix(ws, sep) {
		joined = ws + rel
	}
	if c1ArtHasDotDot(rel) {
		// The Write tool's file_path for a file outside the workspace
		// ("../../Documents/…"): folded, or it reads as inside.
		joined = c1ArtCleanAbs(joined)
	}
	return joined
}

// w5ResKey is what tells two paths of one file apart from two files:
// the path cleaned of "./", "a/../" and doubled separators.
func w5ResKey(p string) string {
	if strings.Contains(p, `\`) && !strings.Contains(p, "/") {
		return p
	}
	return path.Clean(p)
}

// w5ResList is the cards to show: relative paths resolved against the
// workspace, what cannot show dropped, one card a file.
func w5ResList(rs []msgResource, ws string) []msgResource {
	list := make([]msgResource, 0, len(rs))
	seen := map[string]int{}
	for _, r := range rs {
		if r.typ == "website" {
			list = append(list, r)
			continue
		}
		if r.path == "" {
			continue
		}
		// One card a file: a reply that wrote a file and then edited it,
		// or named it in endResources too, names it twice, as an absolute
		// path one time and relative to the workspace the next.
		abs := w5ResAbs(r.path, ws)
		if abs == "" {
			if r.derived {
				continue
			}
			abs = r.path
		}
		r.path = abs
		k := w5ResKey(abs)
		if i, ok := seen[k]; ok {
			list[i].edited = list[i].edited || r.edited
			continue
		}
		seen[k] = len(list)
		list = append(list, r)
	}
	return list
}

// w5Left is what a reply leaves after it, by the workspace its relative
// paths were read against.
type w5Left struct {
	ws    string
	cards []msgResource
	files []hdcChangedFile
}

func w5LeftOf(d *msgDerived, ws string) *w5Left {
	if d.left == nil || d.left.ws != ws {
		cards, changed := w5ResSplit(w5ResList(d.resources, ws))
		d.left = &w5Left{ws: ws, cards: cards}
		if len(changed) > 0 {
			d.left.files = w5ChangedFiles(changed, d.changed.files, ws)
		}
	}
	return d.left
}

// w5Resources is what a reply leaves after it: what it made as cards, the
// files it changed as a list (w5_changes.go).
func (a *App) w5Resources(c *ui.Context, p *theme.Palette, id string, d *msgDerived) {
	ws := ""
	if w := a.cvThreadWorkspace(); w != nil {
		ws = w.Path
	}
	left := w5LeftOf(d, ws)
	if len(left.cards) > 0 {
		a.w5ResCards(c, p, left.cards, ws)
	}
	if len(left.files) > 0 {
		a.w5ChangedList(c, p, id, left.files, ws)
	}
}

// w5ResCards is the reply's files and pages, a row each (reply_rows.go).
func (a *App) w5ResCards(c *ui.Context, p *theme.Palette, list []msgResource, ws string) {
	replyRows(c.Key("w5res"), p, len(list), func(i int) {
		if r := list[i]; r.typ == "website" {
			a.w5WebsiteCard(c.Key(i), p, r)
		} else {
			a.w5FileCard(c.Key(i), p, r, ws)
		}
	})
}

// w5FileActs is what a file's card, or its row in the list of changes,
// can do with the file.
type w5FileActs struct {
	rel         string // under the workspace, "" when it isn't
	inWs, isDir bool
	open        func() // a click on the card
	arrow       func() // its arrow, nil when the click does the same
	arrowIcon   *ui.SVG
	arrowLabel  string
	menu        func(m *ui.Menu)
}

func (a *App) w5FileActsOf(c *ui.Context, path, ws string) w5FileActs {
	s := a.artS()
	rel, inWs := c1ArtRelPath(path, ws)
	inTreeDir := inWs && rel == ""
	inTreeFile := false
	if inWs && rel != "" {
		if n := artFindNode(s.files.tree, rel); n != nil {
			if n.Type == "directory" {
				inTreeDir = true
			} else {
				inTreeFile = true
			}
		}
	}
	localDir := !inTreeDir && !inTreeFile && !a.artWorkspaceIsRemote(s) && fileLinkIsDir(path)
	isDir := inTreeDir || localDir
	openExternally := func() {
		if mygo.App.IsReady() {
			_ = a.rcOpenPath(path) // rc_files.go
		}
	}
	downloadFile := func() { a.webDownloadPath(a.rcSide(), path) }
	canReview := !localDir && (ws != "" || (c1ArtIsAbs(path) && !hdcRunsWhenOpened(path)))
	openInSidebar := func() { a.w5ReviewInSidebar(path, rel, inWs, isDir) }
	onOpen := openExternally
	if webFileUI && !isDir {
		onOpen = downloadFile
	} else if localDir && hdcRunsWhenOpened(path) {
		onOpen = func() {
			if mygo.App.IsReady() {
				a.rcReveal(path)
			}
		}
	}
	if !canReview && !isDir {
		// A chat with no folder has no Files tab, but its Outputs tab
		// previews what it made: the card opened the default app instead
		// (Discord: Lifesign). Looked up on the click, not every frame.
		fallback := openExternally
		if webFileUI {
			fallback = downloadFile
		}
		onOpen = func() {
			if !a.w5OpenInOutputs(path) {
				fallback()
			}
		}
	}
	var onArrow func()
	arrowIcon := msgIcArrowUpRight
	arrowLabel := i18n.T("chat.endResource.openInApp", "Open in default app")
	if canReview {
		onOpen = openInSidebar
		if webFileUI {
			if !isDir {
				onArrow = downloadFile
				arrowIcon, arrowLabel = artXIDownload, webDownloadLabel()
			}
		} else {
			onArrow = openExternally
		}
	}
	return w5FileActs{rel: rel, inWs: inWs, isDir: isDir, open: onOpen, arrow: onArrow, arrowIcon: arrowIcon, arrowLabel: arrowLabel, menu: func(mn *ui.Menu) {
		if canReview && mn.Item(i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar")).Chosen() {
			openInSidebar()
		}
		if webFileUI {
			if !isDir && mn.Item(webDownloadLabel()).Chosen() {
				downloadFile()
			}
		} else {
			if mn.Item(i18n.T("chat.endResource.openInApp", "Open in default app")).Chosen() {
				openExternally()
			}
			reveal := i18n.T("chat.endResource.revealInFolder", "Show in Finder")
			if runtime.GOOS != "darwin" {
				reveal = i18n.T("chat.endResource.revealInExplorer", "Show in File Explorer")
			}
			if mn.Item(reveal).Chosen() && mygo.App.IsReady() {
				a.rcReveal(path)
			}
		}
		mn.Separator()
		if mn.Item(i18n.T("chat.endResource.copyPath", "Copy path")).Chosen() {
			c.WriteClipboard(path)
		}
	}}
}

// w5FileCard is a file's row.
func (a *App) w5FileCard(c *ui.Context, p *theme.Palette, r msgResource, ws string) {
	path := r.path
	title := r.title
	if title == "" {
		title = msgBasename(path)
	}
	kind := msgFileKind(path)
	act := a.w5FileActsOf(c, path, ws)
	if act.isDir && !artIsBundleExt(path) {
		kind = "folder"
	}
	tip := path
	if tip == "" {
		tip = title
	}
	place := replyFileLoc(path, title, hdcHome())
	it := replyItem{
		mark:    func() { ui.Image(c, msgFileIcon(kind)).Size(replyMark, replyMark) },
		title:   title,
		tip:     func(t ui.Element) { t.Tooltip(tip) },
		place:   place,
		caption: strings.TrimSpace(r.desc),
		label:   i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title),
		about:   place,
		menu:    act.menu,
	}
	if act.arrow != nil {
		it.act = &replyAction{icon: act.arrowIcon, label: act.arrowLabel, run: act.arrow}
	}
	if !webFileUI && !act.isDir && !a.rcRemote() && !a.artWorkspaceIsRemote(a.artS()) {
		it.state = replyFileSize(c, p, path)
	}
	if replyRowView(c, p, it) {
		act.open()
	}
}

// w5InOutputs is the Outputs tab's name for the file at abs, "" when the
// tab doesn't list it.
func (a *App) w5InOutputs(abs string) string {
	s := a.artS()
	id := a.artChatThread(s)
	ts := a.states[id]
	if id == "" || ts == nil || ts.data == nil {
		return ""
	}
	files, _ := a.artOutputs(s, id, ts.data.Messages)
	want := filepath.Clean(abs)
	for _, f := range files {
		if f.abs != "" && filepath.Clean(f.abs) == want {
			return f.path
		}
	}
	return ""
}

// w5OpenInOutputs opens the dock on Outputs with the file at abs picked;
// false when the tab doesn't list it.
func (a *App) w5OpenInOutputs(abs string) bool {
	name := a.w5InOutputs(abs)
	if name == "" {
		return false
	}
	s := a.artS()
	s.outputs.task, s.outputs.sel = "", name
	a.artOpen(artTabOutputs)
	return true
}

// w5ReviewInSidebar is openInSidebar: a file previews in the dock's Files
// tab with the explorer folded; a directory reveals in the tree.
func (a *App) w5ReviewInSidebar(path, rel string, inWs, isDir bool) {
	s := a.artS()
	if isDir {
		if inWs && (rel == "" || x1TreeDir(s, rel)) {
			a.artOpen(artTabFiles)
			if rel == "" {
				a.artSetExplorerCollapsed(s, false)
				return
			}
			s.files.pending = rel
			a.w5().res.foldOnOpen = ""
			return
		}
		if !a.artWorkspaceIsRemote(s) {
			mxOpenDirOrReveal(path)
			return
		}
	}
	target := path
	if inWs && rel != "" {
		target = rel
	}
	a.artOpenChatFile(target)
	a.w5().res.foldOnOpen = s.files.pending
}

// w5ArtAfterReveal folds the explorer when the file an end card opened is
// the one artOpenPending is opening (it unfolds it to reveal the path).
func (a *App) w5ArtAfterReveal(s *artState, path string) {
	st := a.w5()
	if st.res.foldOnOpen == "" || st.res.foldOnOpen != path {
		return
	}
	st.res.foldOnOpen = ""
	a.artSetExplorerCollapsed(s, true)
}

// w5WebsiteCard is a page's row.
func (a *App) w5WebsiteCard(c *ui.Context, p *theme.Palette, r msgResource) {
	u := r.target
	title := r.title
	if title == "" {
		title = u
	}
	open := func() {
		if u == "" || !mygo.App.IsReady() {
			return
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			openExternal(u)
			return
		}
		_ = a.rcOpenPath(u) // rc_files.go
	}
	place := i18n.T("chat.endResource.websiteSubtitle", "Website")
	if replyRowView(c, p, replyItem{
		mark:    func() { ui.Icon(c, srcIcGlobe).Size(replyMark, replyMark).TextColor(p.MutedForeground) },
		title:   title,
		tip:     func(t ui.Element) { t.Tooltip(u) },
		place:   place,
		caption: strings.TrimSpace(r.desc),
		label:   i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title),
		about:   place,
		menu: func(mn *ui.Menu) {
			if mn.Item(i18n.T("chat.endResource.openInApp", "Open in default app")).Chosen() {
				open()
			}
			mn.Separator()
			if mn.Item(i18n.T("chat.endResource.copyLink", "Copy link")).Chosen() && u != "" {
				c.WriteClipboard(u)
			}
		},
	}) {
		open()
	}
}
