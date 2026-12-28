package app

import (
	"os"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A file a reply names (inline code tsMdOptions made a link, or a link
// to a file) has a menu of its own on right-click, as the end-of-turn
// file cards do: preview it in the sidebar, show it in Finder, copy its
// path. Before, the right-click fell through to the message's Reply/Copy
// menu and the file was a click away from the dock only (Discord: Sloan).

// tsFileRefRevealHook and tsFileRefOpenHook, set by tests, take the path
// Reveal would show and Open in default app would open.
var tsFileRefRevealHook, tsFileRefOpenHook func(string)

// tsFileRefLink is the file url names for the link menu: an
// alma-fileref: target's text, or a link's file (mxFileLinkPath).
func tsFileRefLink(url string) (string, bool) {
	if raw, ok := strings.CutPrefix(url, tsFileRefScheme); ok {
		return raw, strings.TrimSpace(raw) != ""
	}
	l := strings.ToLower(strings.TrimSpace(url))
	if l == "" || brWebLink(url) || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "mailto:") {
		return "", false
	}
	raw := mxFileLinkPath(url)
	return raw, raw != ""
}

// tsFileRefMenu is the link menu's items for a file reference, false for
// any other link.
func (a *App) tsFileRefMenu(url string) ([]ui.LinkMenuItem, bool) {
	defer pathsPatient()() // slow_paths.go
	raw, ok := tsFileRefLink(url)
	if !ok {
		return nil, false
	}
	if d, dir := a.tsLocalPath(a.artS(), raw); dir { // a folder: open it, copy its path
		return mxDirLinkMenu(d), true
	}
	if webFileUI {
		return []ui.LinkMenuItem{
			{Label: i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"), Run: func() { a.update(func() { a.tsOpenFileRef(raw) }) }},
			{Label: webDownloadLabel(), Run: func() { a.update(func() { a.webDownloadArtFile(a.artS(), a.tsFileRefAbs(raw)) }) }},
			{},
			{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(a.tsFileRefAbs(raw)) }},
		}, true
	}
	return []ui.LinkMenuItem{
		{Label: i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"), Run: func() { a.update(func() { a.tsOpenFileRef(raw) }) }},
		{Label: i18n.T("chat.endResource.openInApp", "Open in default app"), Run: func() { a.update(func() { a.tsOpenFileRefApp(raw) }) }},
		{Label: fileRevealLabel(), Run: func() { a.update(func() { a.tsRevealFileRef(raw) }) }},
		{Label: i18n.T("chat.endResource.copyPath", "Copy path"), Run: func() { brLinkCopy(a.tsFileRefAbs(raw)) }},
	}, true
}

// tsFileRefAbs is the full path raw names: the workspace's file the tree
// resolves it to, or raw itself (its :line dropped) joined to the
// workspace when it is relative.
func (a *App) tsFileRefAbs(raw string) string {
	s := a.artS()
	_, wsPath, tree := a.tsEffectiveWS(s, false)
	raw = a.tsHomePath(s, raw) // ~/… in full
	p := tsResolveFileRef(raw, tree, wsPath)
	if p == "" {
		if abs, _ := a.tsLeadFileRef(s, raw); abs != "" { // lead_filelinks.go: a thread's folder
			return abs
		}
		p = fileLinkClean(raw)
		if m := tsLineSuffix.FindStringIndex(p); m != nil {
			p = p[:m[0]]
		}
		p = strings.TrimPrefix(p, "./")
	}
	if tsAbsolute.MatchString(strings.ReplaceAll(p, `\`, "/")) || wsPath == "" {
		return p
	}
	return rcJoin(wsPath, p)
}

// tsOpenFileRefApp opens the file raw names with its own app: a remote
// chat's as its fetched copy (sideOpenPath).
func (a *App) tsOpenFileRefApp(raw string) {
	defer pathsPatient()() // slow_paths.go
	s := a.artS()
	p := a.tsFileRefAbs(raw)
	if tsFileRefOpenHook != nil {
		tsFileRefOpenHook(p)
		return
	}
	if !mygo.App.IsReady() || p == "" {
		return
	}
	sd := a.artSide(s)
	if !sd.remote {
		if _, err := os.Stat(p); err != nil {
			_, dirs := a.tsLeadFileRef(s, raw)
			a.showError(a.tsFileRefNotFound(raw, dirs))
			return
		}
	}
	if err := a.sideOpenPath(sd, p); err != nil {
		a.showError(err.Error())
	}
}

// tsRevealFileRef shows the file raw names in Finder / File Explorer: a
// remote chat's or remote herdr pane's as its fetched copy (artSide).
func (a *App) tsRevealFileRef(raw string) {
	defer pathsPatient()() // slow_paths.go
	s := a.artS()
	p := a.tsFileRefAbs(raw)
	if tsFileRefRevealHook != nil {
		tsFileRefRevealHook(p)
		return
	}
	if !mygo.App.IsReady() || p == "" {
		return
	}
	sd := a.artSide(s)
	if !sd.remote {
		if _, err := os.Stat(p); err != nil {
			_, dirs := a.tsLeadFileRef(s, raw)
			a.showError(a.tsFileRefNotFound(raw, dirs))
			return
		}
	}
	a.sideReveal(sd, p)
}
