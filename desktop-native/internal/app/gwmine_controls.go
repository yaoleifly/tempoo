package app

import (
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Window controls drawn by the view: WindowControls.tsx (Windows/Linux)
// and Win98WindowControls.tsx (the retro themes, every desktop OS), placed
// as Layout.tsx places them. The main window hides its native buttons off
// macOS (main.go: HideWindowButtons), as Electron's frame:false window has
// none.

// gwmApp is the App whose main view last drew (gwmChrome): the hooks of
// other areas (permissions, appshots) reach the main window through it.
var gwmApp *App

// gwmGOOS is runtime.GOOS; tests set it to draw another OS's chrome.
var gwmGOOS = runtime.GOOS

// gwmWinFlags is a window's maximized state, kept from its events
// (WindowControls polls isMaximized every second; events are exact).
type gwmWinFlags struct {
	maximized bool
	blurred   bool // [data-win98-blurred]: the window lost focus
}

var gwmWinTracked = map[*mygo.Window]*gwmWinFlags{}

// gwmNilFlags are the flags of the nil (headless) window; tests set them.
var gwmNilFlags gwmWinFlags

func gwmTrack(w *mygo.Window) *gwmWinFlags {
	if w == nil {
		return &gwmNilFlags
	}
	if f := gwmWinTracked[w]; f != nil {
		return f
	}
	f := &gwmWinFlags{maximized: w.IsMaximized()}
	gwmWinTracked[w] = f
	set := func(v bool) func() {
		return func() { w.Update(func() { f.maximized = v }) }
	}
	w.OnMaximize(set(true))
	w.OnUnmaximize(set(false))
	w.OnEnterFullScreen(set(false))
	w.OnRestore(func() { w.Update(func() { f.maximized = w.IsMaximized() }) })
	w.OnClosed(func() { delete(gwmWinTracked, w) })
	f.blurred = !w.IsFocused()
	w.OnFocus(func() { w.Update(func() { f.blurred = false }) })
	w.OnBlur(func() { w.Update(func() { f.blurred = true }) })
	return f
}

// gwmTilingRe is linuxWindowChrome.ts's TILING_WM_RE.
var gwmTilingRe = lazyre.New(`(?i)\b(hyprland|sway|i3|niri|river|bspwm|dwm|dwl|qtile|awesome|xmonad|herbstluftwm|wayfire|leftwm|spectrwm|swayfx|miracle-wm|cosmic-tiling)\b`)

var (
	gwmHideOnce sync.Once
	gwmHide     bool
)

// gwmHideWindowControls is shouldHideWindowControls(): ALMA_WINDOW_CONTROLS
// =show|hide overrides; otherwise a Linux tiling WM, which draws no
// decorations to put the buttons beside, hides them.
func gwmHideWindowControls() bool {
	gwmHideOnce.Do(func() { gwmHide = gwmHideFor(gwmGOOS, os.Getenv) })
	return gwmHide
}

func gwmHideFor(goos string, env func(string) string) bool {
	if goos == "js" {
		return true // a browser tab (web_js.go): the browser sizes and closes it
	}
	switch strings.ToLower(strings.TrimSpace(env("ALMA_WINDOW_CONTROLS"))) {
	case "show":
		return false
	case "hide":
		return goos != "darwin"
	}
	if goos != "linux" {
		return false
	}
	for _, k := range []string{"HYPRLAND_INSTANCE_SIGNATURE", "SWAYSOCK", "I3SOCK", "NIRI_SOCKET"} {
		if env(k) != "" {
			return true
		}
	}
	for _, k := range []string{"XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP", "DESKTOP_SESSION"} {
		v := strings.NewReplacer(":", " ", ";", " ").Replace(env(k))
		if gwmTilingRe.MatchString(v) {
			return true
		}
	}
	return false
}

// gwmBareCorner is TitleBar.tsx's bareCorner (less the retro themes): the
// window's top-right corner holds no window controls — macOS, whose
// traffic lights sit at the left, or a tiling WM that hides them (Omarchy:
// the crew pill stopped 116px short of the edge — Discord: alextjy).
func gwmBareCorner() bool {
	return gwmGOOS == "darwin" || gwmHideWindowControls()
}

// gwmWindowControls is WindowControls.tsx's Windows/Linux cluster for w:
// minimize, maximize/restore and close, gwmCtlSize ghost squares with a
// 3.25px radius; close hovers bg-destructive with a white glyph. It returns
// the row; the caller places it. A nil w (headless tests) draws inert
// buttons.
func gwmWindowControls(c *ui.Context, p *theme.Palette, w *mygo.Window) ui.Element {
	flags := gwmTrack(w)
	return ui.Row(c).AlignItems(ui.Center).Children(func() {
		g := ghostIcon{w: gwmCtlSize, radius: 3.25, icon: 14, fg: p.Foreground}
		if g.build(c.Key("gwm-min"), p, gwmiMinus, i18n.T("windowControls.minimize", "Minimize")).Clicked() && w != nil {
			w.Minimize()
		}
		g.icon = 12
		icon, label := gwmiMaximize2, i18n.T("windowControls.maximize", "Maximize")
		if flags.maximized {
			icon, label = gwmiSquare, i18n.T("windowControls.restore", "Restore")
		}
		if g.build(c.Key("gwm-max"), p, icon, label).Clicked() && w != nil {
			if flags.maximized {
				w.Unmaximize()
			} else {
				w.Maximize()
			}
			flags.maximized = !flags.maximized
		}
		g.icon = 14
		g.hoverBg, g.hoverFg = p.Destructive, colorWhite
		if g.build(c.Key("gwm-close"), p, gwmiX, i18n.T("windowControls.close", "Close")).Clicked() && w != nil {
			gwmCloseWindow(w) // menus_a3.go: the main window hides to the tray
		}
	})
}

// gwmCtlSize is a window control's square: the title strip's tool box
// (tbToolW), so minimize, maximize and close stand as tall as the tools
// beside them. gwmCtlTop centres them on that 45.5px title row, as the
// strip's tools and the dock's header buttons are; at Electron's 26px
// and top 4.875 they sat 5px above the row's centre and read as a
// different, taller toolbar (Discord: WuSix, Windows 11).
const (
	gwmCtlSize float32 = tbToolW
	gwmCtlTop  float32 = (45.5 - gwmCtlSize) / 2
)

// gwmChromeRightPadding is windowChromeRightPadding (windowChrome.ts):
// 6.5rem kept clear at the window's top right for the controls gwmChrome
// draws there on Windows and Linux; 0 on macOS (traffic lights on the
// left) and while the controls are hidden. A retro theme's cluster sits
// there on every OS, over the dock's tab row in the title band: its room
// is gwmRetroControlsRoom (Electron reserved none, and the tabs ran under
// the buttons — email report, Windows, win98).
func (a *App) gwmChromeRightPadding(dark bool) float32 {
	if a.gwmRetroName(dark) != "" {
		return gwmRetroControlsRoom
	}
	if gwmGOOS == "darwin" || gwmHideWindowControls() {
		return 0
	}
	return 84.5
}

// gwmCtlDividerW is the room gwmCtlDivider takes.
const gwmCtlDividerW float32 = 6.5 + 1 + 6.5

// gwmCtlDivider ends a header whose right end meets the window's own
// controls (gwmChromeRightPadding > 0): a hairline with a gap each side,
// so a panel's close no longer sits flush against minimize, where it
// read as one more of the window's buttons (Discord: starryard — on
// Windows, closing the side panel closed the window).
func gwmCtlDivider(c *ui.Context, p *theme.Palette) {
	ui.Box(c.Key("gwm-ctl-div")).Width(1).Height(15).Margin(0, 6.5, 0, 6.5).Shrink(0).Background(p.Border).PassThrough()
}

// gwmPanelCloseIcon is a side panel's close glyph: its own X, or, when the
// button ends a header that meets the window's controls (ctl), the
// collapse-right-panel glyph. Two X's side by side, the panel's and the
// window's, made people stop and pick (Discord: WuSix, Windows 11); the
// Artifacts dock had this already, the Lead and Artifact panels now too.
func gwmPanelCloseIcon(ctl bool, x *ui.SVG) *ui.SVG {
	if ctl {
		return hdtIconPanelRightClose
	}
	return x
}

// gwmRetroControlsRoom is the room of gwmWin98Controls at the window's top
// right: its 6px inset, 4px right margin, three 16px buttons with 2px
// before close, and a 6px gap before what sits left of it.
const gwmRetroControlsRoom float32 = 6 + 4 + 16*3 + 2 + 6

// gwmRetroTokens are a retro theme's --w98-* bevel colours.
type gwmRetroTokens struct {
	surface, highlight, face, shadow, frame ui.Color
}

var gwmRetroSets = map[string]gwmRetroTokens{
	"win98":         {ui.Hex("#c0c0c0"), ui.Hex("#ffffff"), ui.Hex("#dfdfdf"), ui.Hex("#808080"), ui.Hex("#0a0a0a")},
	"winxp":         {ui.Hex("#ece9d8"), ui.Hex("#ffffff"), ui.Hex("#f5f4ea"), ui.Hex("#aca899"), ui.Hex("#1a1815")},
	"longhorn":      {ui.Hex("#eef2fb"), ui.Hex("#ffffff"), ui.Hex("#f5f8fd"), ui.Hex("#b9c4da"), ui.Hex("#4c5468")},
	"longhorn-dark": {ui.Hex("#1a1a1f"), ui.Hex("#34343d"), ui.Hex("#26262c"), ui.Hex("#0a0a0c"), ui.Hex("#d5d5de")},
	"qq2006":        {ui.Hex("#cde0f5"), ui.Hex("#ffffff"), ui.Hex("#eef6ff"), ui.Hex("#7da2cc"), ui.Hex("#1c4a82")},
}

// gwmRaised is --w98-border-raised (or -sunken when down) on e: four inset
// shadows, the first on top as in CSS.
func gwmRaised(e ui.Element, t gwmRetroTokens, down bool) ui.Element {
	if down {
		return e.InsetShadow(-1, -1, 0, 0, t.highlight).InsetShadow(1, 1, 0, 0, t.frame).
			InsetShadow(-2, -2, 0, 0, t.face).InsetShadow(2, 2, 0, 0, t.shadow)
	}
	return e.InsetShadow(-1, -1, 0, 0, t.frame).InsetShadow(1, 1, 0, 0, t.highlight).
		InsetShadow(-2, -2, 0, 0, t.shadow).InsetShadow(2, 2, 0, 0, t.face)
}

// gwmRetroName is the active retro theme (useIsWin98Theme), or "".
func (a *App) gwmRetroName(dark bool) string {
	return a.retroName(dark) // tc_style.go: a custom scheme may wear one too
}

// gwmWin98Controls is Win98WindowControls.tsx for w under retro theme
// name: 16×14 bevelled buttons, sunken (glyph down 1px) while pressed.
func gwmWin98Controls(c *ui.Context, name string, w *mygo.Window) ui.Element {
	t, ok := gwmRetroSets[name]
	if !ok {
		t = gwmRetroSets["win98"]
	}
	if w3Cur.name == name && w3Cur.sk != nil {
		t = w3Cur.t // a custom scheme's tint (tc_style.go)
	}
	flags := gwmTrack(w)
	btn := func(key string, icon *ui.SVG, iw, ih float32, label string, ml float32) bool {
		b := ui.ButtonBase(c.Key(key)).Size(16, 14).Background(t.surface).Label(label).Tooltip(label).
			Justify(ui.Center).AlignItems(ui.Center).Margin(0, 0, 0, ml)
		down := b.Pressed()
		if lzXPButton(c, b, name, key[len("gwm98-"):], b.Hovered(), down, flags.blurred) {
			return b.Clicked() // lz_winxp.go: XP.css tiles
		}
		if qq2006WinButton(c, b, name, key[len("gwm98-"):], b.Hovered(), down, flags.blurred) {
			return b.Clicked() // qq2006_skin.go: glossy QQ 2006 blue/red controls
		}
		glyph, longhorn := wxLonghornButton(b, name, b.Hovered(), down, flags.blurred)
		if !longhorn {
			gwmRaised(b, t, down)
			glyph = t.frame
			if w3Cur.name == name && w3Cur.poi != nil {
				glyph = w3CtlInk()
			}
		}
		if down {
			b.Padding(1, 0, 0, 0)
		}
		b.Children(func() { ui.Icon(c, icon).Size(iw, ih).TextColor(glyph) })
		return b.Clicked()
	}
	return ui.Row(c).AlignItems(ui.Center).Margin(0, 4, 0, 0).Children(func() {
		if btn("gwm98-min", gwmW98Min, 8, 7, i18n.T("windowControls.minimize", "Minimize"), 0) && w != nil {
			w.Minimize()
		}
		if btn("gwm98-max", gwmW98Max, 9, 8, i18n.T("windowControls.maximize", "Maximize"), 0) && w != nil {
			if flags.maximized {
				w.Unmaximize()
			} else {
				w.Maximize()
			}
			flags.maximized = !flags.maximized
		}
		if btn("gwm98-close", gwmW98Close, 8, 7, i18n.T("windowControls.close", "Close"), 2) && w != nil {
			w.Close()
		}
	})
}

// gwmChrome draws the main window's own controls where Layout.tsx puts
// them, and hooks the main window up for the Win98 trail. Called once per
// frame from View.
func (a *App) gwmChrome(c *ui.Context, p *theme.Palette) {
	gwmApp = a
	gwmDark = p.Dark
	a.n1SyncCorners() // n1_wincorners.go: ui.largeWindowCorners
	a.vbSyncGlass()   // vb_window.go: ui.translucentGlass
	a.gwmTrailAttach()
	name := a.gwmRetroName(p.Dark)
	gwmSyncTrafficLights(a.win, name != "", gwmGOOS == "darwin")
	if webBuild {
		return // a browser tab has no window to minimize, size or close
	}
	gwmWindowEdge(c, p, a.win)
	if name != "" {
		// .win98-controls-host: fixed top 2, right 6, 26 high.
		top, h := float32(2), float32(26)
		if name == "qq2006" {
			top, h = 7, 16 // vertically centered in QQ 2006's 30px top metallic strip
		}
		ui.Row(c).Absolute().Top(top).Right(6).Height(h).AlignItems(ui.Center).Children(func() {
			gwmWin98Controls(c, name, a.win)
		})
		return
	}
	if gwmGOOS == "darwin" {
		a.tlBalls(c, p) // tl_balls.go: drawn, the native ones on top
		return
	}
	if gwmHideWindowControls() {
		return
	}
	// right-2, centred on the title row's tools (gwmCtlTop).
	a.cgRevealFade(c, ui.Row(c).Absolute().Top(gwmCtlTop).Right(6.5).AlignItems(ui.Center), cgRevButtons).Children(func() { // fr: buttons reveal stage
		gwmWindowControls(c, p, a.win)
	})
}

// gwmRetroChrome is whether gwmSyncTrafficLights gave w the retro chrome.
var gwmRetroChrome = map[*mygo.Window]bool{}

// gwmSyncTrafficLights gives a window the chrome of a retro theme, which
// draws its own controls and square corners, while one shows, and its own
// back after. Electron recreates the window then (roundedCorners: false,
// traffic lights off screen): the system rounds a window's corners
// whatever its content draws (macOS, Windows 11). system is whether w
// shows the system's own controls outside a retro theme — the traffic
// lights on macOS, and on Windows and Linux a window not created with
// HideWindowButtons, as Settings: those hide while the retro cluster
// shows, or the two sets sit side by side (email report, Windows).
func gwmSyncTrafficLights(w *mygo.Window, retro, system bool) {
	if w == nil || gwmRetroChrome[w] == retro {
		return
	}
	if _, seen := gwmRetroChrome[w]; !seen {
		w.OnClosed(func() { delete(gwmRetroChrome, w) })
	}
	gwmRetroChrome[w] = retro
	if retro {
		if system {
			w.SetWindowButtonsHidden(true)
		}
		w.SetSquareCorners(true)
		return
	}
	w.SetSquareCorners(false)
	if system {
		w.SetWindowButtonsHidden(false)
	}
}
