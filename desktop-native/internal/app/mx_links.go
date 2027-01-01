package app

import (
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// mxOpenHTTP: an http(s) link in chat content opens in the system
// browser. With chat.openLinksInApp turned on it opens in the dock's
// browser instead (a tab of the workspace's strip, origin "user"; the
// dock opens on its Browser tab), Cmd/Ctrl still giving the system's.
// Either way the right-click menu offers both (brLinkMenu).
func (a *App) mxOpenHTTP(u string, mods ui.Modifiers) {
	if a.settingAt("chat.openLinksInApp") != true || mods&(ui.Super|ui.Ctrl) != 0 || a.win == nil {
		openExternal(u)
		return
	}
	a.brOpenInDock(u)
}

// brOpenInDock opens u in the dock's browser, a tab of the workspace's
// strip, the dock on its Browser tab.
func (a *App) brOpenInDock(u string) {
	w := a.bpWorkspace(a.artS().wsID)
	t := a.bpOpenURL(w, u, "user")
	a.artOpen(artTabPreview)
	a.bpEnsureView(w, t)
}

// mxMdOptions routes the reply's and its thinking's Markdown links as
// response.tsx's link renderer does: http(s) through mxOpenHTTP, with
// Cmd/Ctrl-click forcing the system browser, mailto to the system; a
// #heading link scrolls to its heading in the message (left to the
// view); a link naming a file opens it in the dock's Files tab
// (mxFileLinkPath); other schemes do nothing.
func (a *App) mxMdOptions(p *theme.Palette, s *msgUIState) {
	_ = p
	on := func(u string, mods ui.Modifiers) bool {
		low := strings.ToLower(strings.TrimSpace(u))
		switch {
		case strings.HasPrefix(low, "#"):
			return false
		case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
			a.mxOpenHTTP(strings.TrimSpace(u), mods)
		case strings.HasPrefix(low, "mailto:"):
			openExternal(strings.TrimSpace(u))
		default:
			if dir := a.mxLocalDirLink(u); dir != "" {
				mxOpenDirOrReveal(dir)
			} else if path := mxFileLinkPath(u); path != "" {
				a.tsOpenFileRef(path) // ts_fileref.go: the dock's Files tab, PDFs included
			}
		}
		return true
	}
	s.prose.OnLink, s.think.OnLink = nil, nil
	s.prose.OnLinkClick, s.think.OnLinkClick = on, on
}

// mxFileLinkPath is the file a Markdown link names, as T3Code opens such
// links in its file viewer (#37064): a file:// URL's path, or a path with
// no scheme that looks like a file (src/app.ts, ./notes.md:12, /tmp/a.pdf),
// a #L12 fragment dropped; "" for anything else.
func mxFileLinkPath(u string) string {
	u = strings.TrimSpace(u)
	if rest, ok := strings.CutPrefix(u, "file://"); ok {
		// A #L7 or ?query is the URL's, not the name's (a # or ? in a
		// name is escaped): Antigravity and other ACP agents link lines
		// as file:///…/README.md#L7, which was looked up as a file named
		// "README.md#L7" and refused (Discord: kokoro).
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		if i := strings.IndexByte(rest, '/'); i > 0 { // file://host/path
			rest = rest[i:]
		}
		if len(rest) > 3 && rest[0] == '/' && rest[2] == ':' { // file:///C:/x
			rest = rest[1:]
		}
		if p, err := url.PathUnescape(rest); err == nil {
			rest = p
		}
		return rest
	}
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u = u[:i]
	}
	if i := strings.Index(u, "://"); i >= 0 {
		return "" // another scheme
	}
	if i := strings.IndexByte(u, ':'); i > 1 && !tsLineSuffix.MatchString(u[i:]) {
		return "" // javascript:, tel:, …; a drive letter or :line stays
	}
	if p, err := url.PathUnescape(u); err == nil {
		u = p
	}
	clean := tsLineSuffix.ReplaceAllString(fileLinkClean(u), "")
	cand := strings.ReplaceAll(clean, `\`, "/")
	if tsAbsolute.MatchString(cand) || fileLinkHomeRel(cand) {
		if fileLinkHomeRel(cand) {
			cand = "/h" + strings.TrimPrefix(cand, "~")
		}
		if !tsLooksLikeAbsoluteFilePath(cand) {
			return ""
		}
		return u
	}
	if !tsLooksLikeFilePath(u) {
		return ""
	}
	return u
}

// mxFaviconAnyStatus reports a favicon source whose error answers still
// carry an image an <img> shows: Google's s2 service.
func mxFaviconAnyStatus(u string) bool {
	return strings.HasPrefix(u, "https://www.google.com/s2/favicons")
}

// A link to a folder on this computer ([打开会话目录](/Users/me/sessions),
// file:///Users/me/sessions/) opens the folder in Finder / File Explorer.
// It has no extension, so it was no file link: a click did nothing, and
// the menu's Open Link handed the bare path to the system, which macOS
// refused with error -50 (Discord: Lifesign).

// mxDirLinkCandidate is the local path a link may name as a folder: a
// file:// URL's path, or an absolute or ~/ path; "" for anything else.
func mxDirLinkCandidate(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(u, "file://"); ok {
		if i := strings.IndexByte(rest, '/'); i > 0 { // file://host/path
			rest = rest[i:]
		}
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		if len(rest) > 3 && rest[0] == '/' && rest[2] == ':' { // file:///C:/x
			rest = rest[1:]
		}
		u = rest
	} else if strings.Contains(u, "://") {
		return ""
	}
	if p, err := url.PathUnescape(u); err == nil {
		u = p
	}
	if u = fileLinkClean(u); fileLinkHomeRel(u) { // ~, ~/…, ~\…
		if u = hdcResolvePath(u, "", hdcHome()); u == "" {
			return ""
		}
	}
	if !tsAbsolute.MatchString(strings.ReplaceAll(u, `\`, "/")) {
		return ""
	}
	return u
}

// mxLocalDirLink is the folder u names when it is one on this computer;
// "" for anything else, and in a chat whose files are on another computer.
func (a *App) mxLocalDirLink(u string) string {
	p := mxDirLinkCandidate(u)
	if p == "" || a.artSide(a.artS()).remote {
		return ""
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return ""
	}
	return p
}

// mxOpenDirHook, set by tests, takes the folder mxOpenDir would open.
var mxOpenDirHook func(string)

func mxOpenDir(p string) {
	if mxOpenDirHook != nil {
		mxOpenDirHook(p)
		return
	}
	if !mygo.App.IsReady() {
		return
	}
	if err := mygo.Shell.OpenPath(p); err != nil {
		log.Printf("open folder %s: %v", p, err)
	}
}

// mxOpenDirOrReveal opens a plain folder in Finder / File Explorer, or
// reveals a runnable bundle (such as a macOS .app, which is a directory on
// disk that OpenPath would launch rather than open in Finder).
func mxOpenDirOrReveal(p string) {
	if hdcRunsWhenOpened(p) {
		fileReveal(p)
		return
	}
	mxOpenDir(p)
}

// mxDirActionLabel is the label for clicking a local directory: Show in
// Finder for a runnable bundle (.app), Open in Finder / File Explorer for a
// regular folder.
func mxDirActionLabel(p string) string {
	if hdcRunsWhenOpened(p) {
		return fileRevealLabel()
	}
	return mxOpenDirLabel()
}

// mxOpenDirLabel is what opening a folder says: Open in Finder / File
// Explorer.
func mxOpenDirLabel() string {
	if runtime.GOOS == "darwin" {
		return i18n.T("workspace.openInFinder", "Open in Finder")
	}
	return i18n.T("workspace.openInExplorer", "Open in File Explorer")
}

// mxDirLinkMenu is the link menu of a folder link: open it (or reveal a
// runnable bundle), copy its path.
func mxDirLinkMenu(p string) []ui.LinkMenuItem {
	if webFileUI {
		return []ui.LinkMenuItem{
			{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(p) }},
		}
	}
	return []ui.LinkMenuItem{
		{Label: mxDirActionLabel(p), Run: func() { mxOpenDirOrReveal(p) }},
		{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(p) }},
	}
}
