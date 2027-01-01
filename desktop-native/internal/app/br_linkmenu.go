package app

// Link items of the context menu: setupContextMenu (electron/main.ts)
// puts "Open Link" (shell.openExternal) and "Copy Link" (the clipboard),
// then a separator, before the text items when the click is on a link.
// mygo's ui.LinkMenu (third_party/mygo/ui/link_menu.go) gives them to the
// menu of any ui.Link, and of markdown links, which set their target.

import (
	"log"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// brLinkOpen and brLinkCopy act on the link; tests replace them.
var (
	brLinkOpen = openExternal
	brLinkCopy = func(url string) {
		if !mygo.App.IsReady() {
			return
		}
		if err := mygo.Clipboard.Write(transfer.TextData(url)); err != nil {
			log.Printf("copy link: %v", err)
		}
	}
)

// brLinkMenu sets ui.LinkMenu (menusContextMenu calls it). A click opens
// a web link in the system browser; its menu offers that, the dock's
// built-in browser, and, in a conversation on another computer, that
// computer's browser.
func brLinkMenu() {
	ui.LinkMenu = func(url string) []ui.LinkMenuItem {
		var a *App
		if menusApp != nil {
			a = menusApp.rcFront()
		}
		if a != nil {
			if items, ok := a.hdcFileLinkMenu(url); ok { // hdc_linkmenu.go: a file an agent's chat names
				return items
			}
			if dir := a.mxLocalDirLink(url); dir != "" { // mx_links.go: a folder on this computer
				return mxDirLinkMenu(dir)
			}
			if items, ok := a.tsFileRefMenu(url); ok { // ts_fileref_menu.go: a file a reply names
				return items
			}
		}
		cp := ui.LinkMenuItem{Label: i18n.T("chat.linkMenu.copy", "Copy Link"), Run: func() { brLinkCopy(url) }}
		if a != nil && a.win != nil && brWebLink(url) {
			items := []ui.LinkMenuItem{
				{Label: i18n.T("chat.linkMenu.openExternal", "Open in System Browser"), Run: func() { brLinkOpen(url) }},
				{Label: i18n.T("chat.linkMenu.openInApp", "Open in Built-in Browser"), Run: func() {
					a.update(func() { a.brOpenInDock(url) })
				}},
			}
			// A conversation on another computer: its browser too.
			if label, run, ok := a.hdtRemoteLinkItem(url); ok {
				items = append(items, ui.LinkMenuItem{Label: label, Run: func() { a.update(run) }})
			}
			return append(items, cp)
		}
		return []ui.LinkMenuItem{
			{Label: i18n.T("chat.linkMenu.open", "Open Link"), Run: func() { brLinkOpen(url) }},
			cp,
		}
	}
}

// brWebLink reports whether u is an http(s) link.
func brWebLink(u string) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}
