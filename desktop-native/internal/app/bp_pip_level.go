package app

// bp_pip_level.go: where the browser PiP panel sits among the windows, and
// the panel's own menu.
//
// The panel mirrors the main window's Browser while that is out of view,
// and it moves with the main window (c4_pip.go), so it belongs to that
// window: a child window (mygo's Parent) kept above it, and nowhere else.
// It was a floating, all-Spaces window, and a floating window on macOS (a
// topmost one on Windows, keep-above on Linux) stays above every app's
// windows: with Alma in the background, the mirror still covered the app
// in front (Discord: nb5p). As the main window's child it is ordered with
// that window: in front of it while Alma is used, behind whatever app the
// user brings in front, still in view wherever the main window is.
//
// chat.browserPipAboveApps (Advanced, and the panel's menu) brings back
// the always-on-top, every-Space panel for whoever wants to watch the
// agent over other apps. The panel's menu also turns the automatic show
// off (chat.browserAutoPip, br_iab_pip.go), which closes it.

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// bpPipPlacement is how the panel window is made.
type bpPipPlacement struct {
	parent    *mygo.Window // the window it stays above; nil: none
	onTop     bool         // AlwaysOnTop: above every app's windows
	allSpaces bool         // on every Space / virtual desktop
}

// bpPipPlacementFor is the panel's placement: the main window's child, or
// with aboveApps the floating panel over every app.
func bpPipPlacementFor(main *mygo.Window, aboveApps bool) bpPipPlacement {
	if aboveApps {
		return bpPipPlacement{onTop: true, allSpaces: true}
	}
	return bpPipPlacement{parent: main}
}

// bpPipBehavior* are AppKit's NSWindowCollectionBehavior bit flags for the
// macOS PiP window (bp_pip_darwin.go).
const (
	bpPipBehaviorCanJoinAllSpaces    uint = 1 << 0 // NSWindowCollectionBehaviorCanJoinAllSpaces
	bpPipBehaviorMoveToActiveSpace   uint = 1 << 1 // NSWindowCollectionBehaviorMoveToActiveSpace
	bpPipBehaviorTransient           uint = 1 << 3 // NSWindowCollectionBehaviorTransient
	bpPipBehaviorIgnoresCycle        uint = 1 << 6 // NSWindowCollectionBehaviorIgnoresCycle
	bpPipBehaviorFullScreenAuxiliary uint = 1 << 8 // NSWindowCollectionBehaviorFullScreenAuxiliary
)

// bpPipCollectionBehavior is the macOS NSWindowCollectionBehavior for the
// PiP panel: always transient, excluded from window cycling and usable in
// full screen. In aboveApps mode it joins every Space; otherwise it moves
// with the main window to the active Space so Stage Manager never splits it
// into a separate group or strands it on another Space (Discord: cheng).
func bpPipCollectionBehavior(aboveApps bool) uint {
	base := bpPipBehaviorTransient | bpPipBehaviorIgnoresCycle | bpPipBehaviorFullScreenAuxiliary
	if aboveApps {
		return base | bpPipBehaviorCanJoinAllSpaces
	}
	return base | bpPipBehaviorMoveToActiveSpace
}

// bpPipAboveApps reads chat.browserPipAboveApps (off unless true).
func (a *App) bpPipAboveApps() bool { return a.settingAt("chat.browserPipAboveApps") == true }

// bpBrowserAutoPipOn reports whether browser actions automatically open the
// floating PiP mirror: chat.browserAutoPip when explicitly set, otherwise
// computerUsePipEnabled (default on). Disabling "Picture-in-picture" in
// Settings (computerUsePipEnabled=false) therefore also stops browser
// auto-PiP instead of leaving a hidden second toggle on (Discord: cheng).
func bpBrowserAutoPipOn(browserAuto, computerUsePip any) bool {
	if v, ok := browserAuto.(bool); ok {
		return v
	}
	return computerUsePip != false
}

// bpPipAutoShow reads whether browser actions auto-open the PiP mirror.
func (a *App) bpPipAutoShow() bool {
	return bpBrowserAutoPipOn(a.settingAt("chat.browserAutoPip"), a.settingAt("computerUsePipEnabled"))
}

// bpPipLevelFrame runs once per main-window frame (c4PipFrame): a panel
// made with the other placement than the setting's is made again, so a
// change in Settings applies to the open panel, and an auto-opened browser
// panel closes if PiP was turned off (via Settings or `alma config`).
func (a *App) bpPipLevelFrame() {
	ps := &a.bpS().pip
	if ps.autoShown && !a.bpPipAutoShow() {
		a.bpPipRetireBrowser()
	}
	if ps.win != nil && !ps.opening && ps.aboveApps != a.bpPipAboveApps() {
		a.bpPipReopen()
	}
}

// bpPipReopen makes the panel's window again with the current placement
// (a window's parent is set when it is made), keeping its items, without
// taking the focus.
func (a *App) bpPipReopen() {
	ps := &a.bpS().pip
	old := ps.win
	if old == nil || ps.opening {
		return
	}
	ps.win = nil // its OnClosed leaves the items alone
	go old.Close()
	brIabPipQuiet.Store(true)
	a.bpPipShow()
}

// bpPipSetChat writes chat.<key> for the panel's menu: here at once, and
// to the server, whose settings_updated brings the Settings window along.
func (a *App) bpPipSetChat(key string, v bool) {
	next, _ := deepCopy(a.settingsTree).(map[string]any)
	if next == nil {
		next = map[string]any{}
	}
	chat, _ := next["chat"].(map[string]any)
	if chat == nil {
		chat = map[string]any{}
		next["chat"] = chat
	}
	chat[key] = v
	a.settingsTree = next
	a.redrawAll() // bpPipLevelFrame applies it
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"chat": map[string]any{key: v}}); err != nil {
			a.update(func() { a.showToast(err.Error()) })
		}
	}()
}

// bpPipMenu is the panel's context menu: the two settings that shape it.
func (a *App) bpPipMenu(m *ui.Menu) {
	T := i18n.T
	auto := a.bpPipAutoShow()
	if m.Item(T("settings.chat.browserPipMenuAuto", "Show automatically")).Checked(auto).Chosen() {
		a.bpPipSetChat("browserAutoPip", !auto)
		if auto {
			a.bpPipClose() // turned off: the panel goes too
		}
	}
	above := a.bpPipAboveApps()
	if m.Item(T("settings.chat.browserPipMenuAbove", "Keep above other apps")).Checked(above).Chosen() {
		a.bpPipSetChat("browserPipAboveApps", !above)
		a.bpPipReopen()
	}
}
