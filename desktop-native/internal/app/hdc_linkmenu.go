package app

// What a file link in an agent's chat does besides its click, and which
// files the click leaves to their own app (X: @Xezn_w: "所有这些超链接都应该
// 能够右键，然后访问它们在文件管理器中的位置，或者直接调用不同的默认应用打开"):
// right-click offers the editor, the file's own app, its folder in Finder
// / File Explorer / the file manager, and its path, as Claude Code
// Desktop's file links do.

import (
	"log"
	"net/url"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdcMenuScheme is the target ui.LinkMenu is given for a file link in an
// agent's chat: line:col:path, the path resolved as the link was built,
// in the pane it is in (a split's other pane has a folder of its own).
const hdcMenuScheme = "alma-herdr-file:"

func hdcMenuLink(abs string, line, col int) string {
	return hdcMenuScheme + strconv.Itoa(line) + ":" + strconv.Itoa(col) + ":" + url.PathEscape(abs)
}

func hdcParseMenuLink(link string) (abs string, line, col int, ok bool) {
	rest, ok := strings.CutPrefix(link, hdcMenuScheme)
	if !ok {
		return "", 0, 0, false
	}
	f := strings.SplitN(rest, ":", 3)
	if len(f) != 3 {
		return "", 0, 0, false
	}
	line, _ = strconv.Atoi(f[0])
	col, _ = strconv.Atoi(f[1])
	abs, err := url.PathUnescape(f[2])
	if err != nil || abs == "" {
		return "", 0, 0, false
	}
	return abs, line, col, true
}

// hdcFileLinkTarget gives a link of an agent's chat that names a file the
// menu's target (hdcMarkdown's LinkElement).
func (a *App) hdcFileLinkTarget(dest string, l ui.Element) {
	if dest == "" || strings.HasPrefix(dest, "#") || brWebLink(dest) {
		return
	}
	sel := a.hdcFileSelection()
	if sel == nil {
		return
	}
	if sel.Remote || sel.Machine != "" {
		if abs, line, col, ok := a.hdcRemoteFilePath(dest, sel); ok {
			l.LinkTarget(hdcMenuLink(abs, line, col))
			l.Tooltip(i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"))
		}
		return
	}
	if abs, line, col, _ := hdcFileLinkPathIn(dest, a.hdcLinkDirs(sel), hdcHome()); abs != "" {
		l.LinkTarget(hdcMenuLink(abs, line, col))
		if hdcPreviewsInDock(abs) {
			l.Tooltip(i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"))
		}
	}
}

// hdcFileLinkMenu is the link menu's items for a file link of an agent's
// chat, false for any other link.
func (a *App) hdcFileLinkMenu(link string) ([]ui.LinkMenuItem, bool) {
	defer pathsPatient()() // slow_paths.go
	if raw, ok := strings.CutPrefix(link, hdcFileScheme); ok {
		if sel := a.hdcFileSelection(); sel != nil && !sel.Remote && sel.Machine == "" {
			if d := hdcFolderLinkPath(link, hdcHome()); d != "" {
				return mxDirLinkMenu(d), true
			}
		}
		// Its file is gone since: its full path still copies, the one
		// in the chat's own folder.
		if p, err := url.PathUnescape(raw); err == nil {
			raw = p
		}
		if _, _, _, tried := hdcFileLinkPathIn(link, a.hdcLinkDirs(a.hdcFileSelection()), hdcHome()); len(tried) > 0 {
			raw = tried[0]
		}
		return []ui.LinkMenuItem{{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(raw) }}}, true
	}
	abs, line, col, ok := hdcParseMenuLink(link)
	if !ok {
		return nil, false
	}
	return a.hdcFileMenuItems(abs, line, col), true
}

// hdcFileMenuItems: what the click does first, then the other ways to
// open it, its folder, its path.
func (a *App) hdcFileMenuItems(abs string, line, col int) []ui.LinkMenuItem {
	run := func(f func()) func() { return func() { a.update(f) } }
	if sel := a.hdcFileSelection(); sel != nil && (sel.Remote || sel.Machine != "") {
		items := []ui.LinkMenuItem{
			{Label: i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"), Run: run(func() { a.hdcOpenRemoteFile(sel, abs, line) })},
		}
		if sel.Machine == "" {
			if webFileUI {
				items = append(items, ui.LinkMenuItem{Label: webDownloadLabel(), Run: run(func() { a.webDownloadPath(a.hdcSide(), abs) })})
			} else {
				if !hdcRunsWhenOpened(abs) {
					items = append(items, ui.LinkMenuItem{Label: i18n.T("chat.endResource.openInApp", "Open in default app"), Run: run(func() { _ = a.sideOpenPath(a.hdcSide(), abs) })})
				}
				items = append(items, ui.LinkMenuItem{Label: fileRevealLabel(), Run: run(func() { a.sideReveal(a.hdcSide(), abs) })})
			}
		}
		return append(items,
			ui.LinkMenuItem{},
			ui.LinkMenuItem{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(abs) }},
		)
	}
	var items []ui.LinkMenuItem
	preview := hdcPreviewsInDock(abs)
	if preview {
		items = append(items, ui.LinkMenuItem{Label: i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"), Run: run(func() {
			a.artOpenChatFile(abs)
			a.w5().res.foldOnOpen = a.artS().files.pending
		})})
	}
	if webFileUI {
		return append(items,
			ui.LinkMenuItem{Label: webDownloadLabel(), Run: run(func() { a.webDownloadPath(a.hdcSide(), abs) })},
			ui.LinkMenuItem{},
			ui.LinkMenuItem{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(abs) }},
		)
	}
	id, name := a.edFavorite()
	var ed, app []ui.LinkMenuItem
	if id != edFiles && !hdcOpensInApp(abs) && !hdcRunsWhenOpened(abs) {
		ed = []ui.LinkMenuItem{{Label: i18n.T("chat.openInEditorName", "Open in {{name}}", "name", name), Run: run(func() {
			if err := edOpenAt(id, abs, line, col); err != nil {
				a.showError(err.Error())
			}
		})}}
	}
	if !hdcRunsWhenOpened(abs) { // a program would run: its folder shows it
		app = []ui.LinkMenuItem{{Label: i18n.T("chat.endResource.openInApp", "Open in default app"), Run: run(func() { a.fileOpenDefault(abs) })}}
	}
	if preview || len(ed) == 0 {
		items = append(append(items, app...), ed...)
	} else {
		items = append(append(items, ed...), app...)
	}
	return append(items,
		ui.LinkMenuItem{Label: fileRevealLabel(), Run: run(func() { fileReveal(abs) })},
		ui.LinkMenuItem{},
		ui.LinkMenuItem{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(abs) }},
	)
}

// fileRevealLabel names the file manager a file is shown in.
func fileRevealLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return i18n.T("chat.endResource.revealInFolder", "Show in Finder")
	case "windows":
		return i18n.T("chat.endResource.revealInExplorer", "Show in File Explorer")
	}
	return i18n.T("chat.endResource.revealInFileManager", "Show in Folder")
}

// fileOpenPath opens a file of this computer with its own app and
// fileReveal shows it in its folder: ShellExecute and explorer /select
// on Windows, open and open -R on macOS, the portal and FileManager1 on
// Linux, none through a console (tests replace them).
var (
	fileOpenPath = func(p string) error {
		if !mygo.App.IsReady() {
			return nil
		}
		return mygo.Shell.OpenPath(p)
	}
	fileReveal = func(p string) {
		if mygo.App.IsReady() {
			mygo.Shell.ShowItemInFolder(p)
		}
	}
)

func (a *App) fileOpenDefault(p string) {
	if err := fileOpenPath(p); err != nil {
		log.Printf("open %s: %v", p, err)
		a.showError(err.Error())
	}
}

// hdcOpensInApp is whether a click on a file link opens it in its own
// app rather than the editor: a document, sheet, deck, archive or media
// file, which an editor shows as bytes.
func hdcOpensInApp(abs string) bool {
	switch msgFileKind(abs) {
	case "artifactDocument", "presentation", "folder":
		return true
	case "spreadsheet":
		return msgExt(abs) != "csv" && msgExt(abs) != "tsv"
	case "file":
		switch msgExt(abs) {
		case "mp4", "mov", "m4v", "webm", "mkv", "avi", "mp3", "m4a", "wav", "aac", "flac", "ogg", "opus",
			"epub", "key", "pages", "numbers", "odt", "ods", "odp", "sketch", "fig", "psd", "ai", "eps":
			return true
		}
	}
	return false
}

// hdcRunsWhenOpened is whether opening a file with its app would run it:
// a click shows it in its folder instead.
func hdcRunsWhenOpened(abs string) bool {
	switch msgExt(abs) {
	case "exe", "msi", "bat", "cmd", "com", "scr", "vbs", "lnk", "ps1",
		"dmg", "pkg", "app", "command", "apk", "aab", "ipa", "deb", "rpm", "appimage":
		return true
	}
	return false
}
