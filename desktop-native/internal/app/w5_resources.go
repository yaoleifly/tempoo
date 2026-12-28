package app

// ChatMessageEndResources: the cards after a reply, as EndResourceCards
// lays them out (columns of at least w5ResColMin, gap-2, mt-4) and
// EndResourceCard draws them:
//   - website resources (skill-supplied, type website with a target): a
//     Globe card that opens the address (http(s) in the browser, else the
//     path in its app); menu Open / Copy link ("Link copied");
//   - file resources: with a workspace, a click previews the file in the
//     dock's Files tab with the explorer folded (directories reveal in the
//     tree), the arrow is its own button opening it in the OS app, and the
//     menu starts with "Review in sidebar"; without one, a click opens it
//     in the OS app;
//   - workspace-relative tool paths join the workspace (toAbsolutePath),
//     and files under it carry the blue "Project" badge.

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

// w5ResCards is EndResourceCards: the reply's cards in as many columns
// as fit at w5ResColMin each. The columns are counted from the width, not
// the cards: a lone card keeps a column's width instead of stretching
// across the chat with its arrow stranded at the far edge.
func (a *App) w5ResCards(c *ui.Context, p *theme.Palette, list []msgResource, ws string) {
	grid := ui.Column(c.Key("w5res")).Margin(16.3, 0, 0, 0).Gap(w5ResGap).AlignSelf(ui.Stretch)
	cols := w5ResCols(grid.Bounds().W)
	grid.Children(func() {
		for i := 0; i < len(list); i += cols {
			ui.Row(c).Gap(w5ResGap).Children(func() {
				for j := i; j < i+cols; j++ {
					cell := ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					if j < len(list) {
						r := list[j]
						cell.Children(func() { a.w5ResourceCard(c, p, r, ws) })
					}
				}
			})
		}
	})
}

// w5ResColMin is the narrowest an end card's column gets: room for a file
// name, its badge and a one-line description.
const w5ResColMin, w5ResGap = 300, 6.5

// w5ResCols is how many columns of at least w5ResColMin fit in w, however
// few cards there are to fill them.
func w5ResCols(w float32) int {
	if w <= 0 {
		return 1
	}
	return max(1, int((w+w5ResGap)/(w5ResColMin+w5ResGap)))
}

// w5ResourceCard is EndResourceCard.
func (a *App) w5ResourceCard(c *ui.Context, p *theme.Palette, r msgResource, ws string) {
	if r.typ == "website" {
		a.w5WebsiteCard(c, p, r)
		return
	}
	a.w5FileCard(c, p, r, ws)
}

// w5CardShell is CardShell: the card button (whole-card click), the icon
// box, title (and badge), subtitle and the trailing arrow, its own button
// when onArrow is set.
func (a *App) w5CardShell(c *ui.Context, p *theme.Palette, icon func(), title, titleAttr string, badge func(), sub, aria string,
	onOpen, onArrow func(), arrowLabel string, menu func(m *ui.Menu)) {
	b := ui.ButtonBase(c).Padding(8.125, 9.75, 8.125, 8.125).Gap(9.75).AlignItems(ui.Center).Radius(9.75).
		Border(1, p.Border).Shadow(0, 1, 2, 0, ui.Hex("#000000").Alpha(.05)).Label(aria).AlignSelf(ui.Stretch)
	hov := b.Hovered()
	bg := p.Card.Alpha(.5)
	if hov {
		bg = p.Muted.Alpha(.5)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	arrowHit := false
	b.ContextMenu(menu)
	b.Children(func() {
		ui.Row(c).Size(30, 30).Shrink(0).Radius(radiusMd).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Children(icon)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Text(c, title).FontSize(13).LineHeight(1.25).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(titleAttr)
				if badge != nil {
					badge()
				}
			})
			if sub != "" {
				ui.Text(c, sub).FontSize(11.5).LineHeight(1.25).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Margin(2.4375, 0, 0, 0)
			}
		})
		fg := p.MutedForeground.Alpha(.4)
		if hov {
			fg = p.MutedForeground
		}
		if onArrow == nil {
			ui.Icon(c, msgIcArrowUpRight).Size(13, 13).Shrink(0).TextColor(fadeColor(b, "arrow", fg, hoverDuration))
			return
		}
		// -mr-1 size-7 rounded-md; hover: text-foreground bg-foreground/6%.
		ar := ui.ButtonBase(c.Key("w5arrow")).Size(22.75, 22.75).Shrink(0).Margin(0, -3.25, 0, 0).Radius(radiusMd).
			Justify(ui.Center).AlignItems(ui.Center).Label(arrowLabel).Tooltip(arrowLabel)
		abg := p.Foreground.Alpha(0)
		if ar.Hovered() {
			fg, abg = p.Foreground, p.Foreground.Alpha(.06)
		}
		ar.Background(abg).Transition(colorFade(hoverDuration))
		if ar.Clicked() {
			arrowHit = true
			onArrow()
		}
		ar.Children(func() {
			ui.Icon(c, msgIcArrowUpRight).Size(13, 13).TextColor(fadeColor(ar, "arrow", fg, hoverDuration))
		})
	})
	if b.Clicked() && !arrowHit {
		onOpen()
	}
}

// w5FileActs is what a file's card, or its row in the list of changes,
// can do with the file.
type w5FileActs struct {
	rel         string // under the workspace, "" when it isn't
	inWs, isDir bool
	open        func() // a click on the card
	arrow       func() // its arrow, nil when the click does the same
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
	arrowLabel := i18n.T("chat.endResource.openInApp", "Open in default app")
	if canReview {
		onOpen = openInSidebar
		if webFileUI {
			if !isDir {
				onArrow = downloadFile
				arrowLabel = webDownloadLabel()
			}
		} else {
			onArrow = openExternally
		}
	}
	return w5FileActs{rel: rel, inWs: inWs, isDir: isDir, open: onOpen, arrow: onArrow, arrowLabel: arrowLabel, menu: func(mn *ui.Menu) {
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

// w5FileCard is FileResourceCard.
func (a *App) w5FileCard(c *ui.Context, p *theme.Palette, r msgResource, ws string) {
	path := r.path
	title := r.title
	if title == "" {
		title = msgBasename(path)
	}
	kind := msgFileKind(path)
	act := a.w5FileActsOf(c, path, ws)
	sub := r.desc
	if ext := strings.ToUpper(msgExt(path)); sub == "" && ext != "" {
		switch kind {
		case "artifactDocument", "document", "pdf":
			sub = i18n.T("chat.endResource.documentFileType", "Document · {{extension}}", "extension", ext)
		case "spreadsheet":
			sub = i18n.T("chat.endResource.spreadsheetFileType", "Spreadsheet · {{extension}}", "extension", ext)
		case "presentation":
			sub = i18n.T("chat.endResource.presentationFileType", "Slides · {{extension}}", "extension", ext)
		case "image":
			sub = i18n.T("chat.endResource.imageFileType", "Image · {{extension}}", "extension", ext)
		case "folder":
			sub = i18n.T("chat.endResource.archiveFileType", "Archive · {{extension}}", "extension", ext)
		}
	}
	if sub == "" {
		if i := strings.LastIndexAny(path, "/\\"); i > 0 {
			sub = path[:i]
		}
	}
	loc := msgLocation(path)
	if loc == "" || loc == "global" {
		// classifyResourceLocation: temp, then project, then global.
		if act.inWs {
			loc = "project"
		}
	}
	iconKind := kind
	if act.isDir && !artIsBundleExt(path) {
		iconKind = "folder"
	}
	var badge func()
	if loc != "" {
		badge = func() { a.msgLocationBadge(c, p, loc) }
	}
	tip := path
	if tip == "" {
		tip = title
	}
	a.w5CardShell(c, p, func() { ui.Image(c, msgFileIcon(iconKind)).Size(18, 18) }, title, tip, badge, sub,
		i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title), act.open, act.arrow,
		act.arrowLabel, act.menu)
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

// w5WebsiteCard is WebsiteResourceCard.
func (a *App) w5WebsiteCard(c *ui.Context, p *theme.Palette, r msgResource) {
	u := r.target
	title := r.title
	if title == "" {
		title = u
	}
	sub := r.desc
	if sub == "" {
		sub = i18n.T("chat.endResource.websiteSubtitle", "Website")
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
	a.w5CardShell(c, p, func() { ui.Icon(c, srcIcGlobe).Size(18, 18).TextColor(p.MutedForeground) }, title, u, nil, sub,
		i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title), open, nil, "", func(mn *ui.Menu) {
			if mn.Item(i18n.T("chat.endResource.openInApp", "Open in default app")).Chosen() {
				open()
			}
			mn.Separator()
			if mn.Item(i18n.T("chat.endResource.copyLink", "Copy link")).Chosen() && u != "" {
				c.WriteClipboard(u)
			}
		})
}
