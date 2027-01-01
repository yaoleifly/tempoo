package app

import (
	"log"
	"net/url"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Chromium on macOS draws overlay scroll bars that show while a page
// scrolls, not while the pointer rests on it; the native views match.
func init() { ui.ScrollbarsOnScroll = runtime.GOOS == "darwin" }

// The almaApp bridge calls the General settings make (window.almaApp.*),
// against the running application. Headless (tests) they do nothing.

func openExternal(url string) {
	if !mygo.App.IsReady() {
		return
	}
	if err := mygo.Shell.OpenExternal(url); err != nil {
		log.Printf("open %s: %v", url, err)
	}
}

// openExternalWeb opens u only when it is an http(s) page: a link the
// backend or a catalog hands over (a remote sign-in, an MCP server's docs)
// must not launch another app or a local file with one click (T3Code
// #36392). It reports whether it opened.
func openExternalWeb(u string) bool {
	if !webURL(u) {
		log.Printf("open %q: not a web link", u)
		return false
	}
	openExternal(u)
	return true
}

func webURL(u string) bool {
	pu, err := url.Parse(strings.TrimSpace(u))
	if err != nil || pu.Host == "" {
		return false
	}
	return pu.Scheme == "http" || pu.Scheme == "https"
}

// setDockVisible is setDockVisibility: an accessory app has no Dock icon.
func setDockVisible(v bool) {
	if !mygo.App.IsReady() {
		return
	}
	a2DockHidden = !v // a2_shortcuts.go
	if v {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyRegular)
	} else {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	}
}

// setAutoStart and setAppIcon act on the running app
// (menus_sys.go).
func setAutoStart(v bool)       { menusSetAutoStart(v) }
func setAppIcon(k string)       { theme.SetAppIcon(k); menusSetAppIcon(k); go appIconSync(k, true) }
func setTrayIconStyle(s string) { menusSetTrayIconStyle(s) }
