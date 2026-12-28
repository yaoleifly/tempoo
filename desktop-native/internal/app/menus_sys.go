package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The window- and app-level behaviour electron/main.ts gives the main
// window: the application menu, the tray, global shortcuts, alma://
// links, the second instance, sleep and wake, and the General settings'
// login item, Dock and app icon. Headless (tests) none of it runs.

// menusSys is that state. UI thread only, except where noted.
type menusSys struct {
	setUp        bool
	tree         uintptr           // the settings tree last applied
	quick        string            // the registered Quick Chat accelerator
	apps         map[string]string // prompt app id → its registered accelerator
	tray         *mygo.Tray
	trayOff      bool // general.hideTrayIcon
	trayStyle    string
	trayDark     bool // the icon is the one for a dark bar
	recOn        bool // the activity recorder is running
	recStore     bool // the activity store answers (the digest item's enabled)
	trayMenu     string
	quitting     bool   // isIntentionalQuit
	openHooksSet bool   // OnOpenURL / OnOpenFile already wired (menus_global.go)
	link         string // pendingDeepLink, until the app has settled
	// suspended and resumedAt are powerSuspended and lastPowerResumeAt,
	// which the stall reports read.
	suspended bool
	resumedAt time.Time
}

// menusLive reports whether the app drives a real window.
func (a *App) menusLive() bool { return a.win != nil && mygo.App.IsReady() }

// SetupSystem installs the menus, the tray hooks, the shortcuts and the
// link handlers. main calls it once the window is attached.
func (a *App) SetupSystem() {
	s := &a.menus.sys
	if s.setUp || !a.menusLive() {
		return
	}
	s.setUp = true
	menusApp = a
	a.menusAppMenu()
	menusContextMenu()
	a.menusLinks()
	mygo.Power.OnSuspend(func() { a.update(func() { a.menus.sys.suspended = true }) })
	mygo.Power.OnResume(func() {
		a.update(func() { a.menus.sys.suspended, a.menus.sys.resumedAt = false, time.Now() })
	})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.menus.sys.quitting = true })
	a.c3WillQuitHooks() // c3_quit.go: app.willQuit plugin hooks
	a.qhInstall()       // ux14_quithold.go: hold Cmd+Q to quit
	mygo.App.OnQuit(func() { mygo.GlobalShortcut.UnregisterAll() })
	// macOS keeps the app running when its window closes (window-all-closed
	// quits elsewhere); the Dock icon brings the window back (activate).
	// Elsewhere Close to tray and tiling compositors hide it to the tray.
	a.menusA3CloseHook() // menus_a3.go
	mygo.App.OnActivate(func(bool) {
		if !a.gd1OnActivate() { // gd1_launch.go: no local window open: a host window, or the launch target
			a.menusShowWindow()
		}
	})
	go a.menusTrayTicker()
	hbWarm() // hb_probe_darwin.go: compile the Swift probe ahead of Quick Chat
	// SVG text is drawn in the system's fonts: find them now, not when the
	// first chat with an SVG diagram opens.
	go ui.PrepareSVGText()
}

// menusShowWindow is the tray's Show Alma and activate: restore, show,
// focus.
func (a *App) menusShowWindow() {
	a.updRestoreCancelOSWorkspace("show-window")
	a.gd1.mu.Lock()
	a.gd1.startMin = "" // shown before the launch got to it: Start minimized is over
	a.gd1.mu.Unlock()
	if a.menusLive() && a.c3RecreateMain() { // c3_window.go: createWindow() when destroyed
		return
	}
	if !a.menusLive() || a.win.IsDestroyed() {
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	winBringOnScreen(a.win) // win_onscreen.go
	a.win.Show()
	a.win.Focus()
}

// menusShowWindowSilent maps the main window without stealing focus, used
// during post-update OS workspace restoration so the window returns to its
// pre-update workspace quietly.
func (a *App) menusShowWindowSilent() {
	a.gd1.mu.Lock()
	a.gd1.startMin = ""
	a.gd1.mu.Unlock()
	if !a.menusLive() || a.win.IsDestroyed() {
		return
	}
	if a.win.IsVisible() {
		a.updRestoreOnWindowShow()
		return
	}
	winBringOnScreen(a.win) // win_onscreen.go
	a.win.ShowInactive()
}

// menusSync applies the settings the main process reads (the Quick Chat
// shortcut, the tray and Dock icons, the app icon) whenever the settings
// tree is replaced. Called every frame; it does nothing until then.
func (a *App) menusSync() {
	s := &a.menus.sys
	if !s.setUp || a.settingsTree == nil {
		return
	}
	ptr := reflect.ValueOf(a.settingsTree).Pointer()
	if ptr == s.tree {
		return
	}
	first := s.tree == 0
	s.tree = ptr
	a.menusQuickChat()
	a.menusTrayMenu() // a language switch rebuilds it in the new language
	a.menusApplyTrayIcon(a.menusTrayStyle())
	if first {
		// Startup: the Dock portrait, hideDockIcon, the tray unless hidden,
		// the prompt apps' shortcuts (initializePromptAppShortcuts).
		icon, _ := a.settingAt("general.appIcon").(string)
		menusSetAppIcon(icon)
		go appIconSync(icon, false) // an update drops the bundle / .desktop icon
		if runtime.GOOS == "darwin" && truthy(a.settingAt("general.hideDockIcon")) {
			mygo.App.Dock.Hide()
			a2DockHidden = true // a2_shortcuts.go
		}
		a.dockWindowsSetup() // dock_follow.go: dockIconWithWindows
		a.menusTray(!a.menusTrayHidden())
		a.pmLoadApps(true)
	}
}

// menusTrayHidden is readTrayIconHiddenSetting: hideTrayIcon, never with
// the Dock icon hidden too on macOS.
func (a *App) menusTrayHidden() bool {
	if !truthy(a.settingAt("general.hideTrayIcon")) {
		return false
	}
	return runtime.GOOS != "darwin" || !truthy(a.settingAt("general.hideDockIcon"))
}

// menusApp is the app the almaApp bridge (system.go) acts on.
var menusApp *App

// menusSetTrayVisible is set-tray-visibility.
func menusSetTrayVisible(v bool) {
	a := menusApp
	if a == nil || !a.menusLive() {
		return
	}
	if !v && runtime.GOOS == "darwin" && a2DockHidden { // app.dock.isVisible()
		return // refusing to hide the menu bar icon while the Dock icon is hidden
	}
	a.menusTray(v)
}

// menusSetTrayIconStyle updates the live tray icon style (original vs monochrome on Windows).
func menusSetTrayIconStyle(style string) {
	a := menusApp
	if a == nil || !a.menusLive() {
		return
	}
	a.menusApplyTrayIcon(style)
}

// menusSetAutoStart is set-auto-start (openAtLogin, not hidden). It runs
// off the UI thread, the last value asked for winning: on macOS the login
// item is a system daemon's, which can hang (Discord: D2).
func menusSetAutoStart(v bool) {
	if !mygo.App.IsReady() {
		return
	}
	menusAutoStartMu.Lock()
	menusAutoStartWant = &v
	busy := menusAutoStartBusy
	menusAutoStartBusy = true
	menusAutoStartMu.Unlock()
	if busy {
		return
	}
	go func() {
		for {
			menusAutoStartMu.Lock()
			want := menusAutoStartWant
			menusAutoStartWant = nil
			if want == nil {
				menusAutoStartBusy = false
				menusAutoStartMu.Unlock()
				return
			}
			menusAutoStartMu.Unlock()
			_ = mygo.App.SetOpenAtLogin(*want)
		}
	}()
}

var (
	menusAutoStartMu   sync.Mutex
	menusAutoStartWant *bool
	menusAutoStartBusy bool
)

// menusSetAppIcon is set-app-icon: alt1 is the alternate portrait. The
// window and Dock icons change; the tray keeps Alma's logo.
func menusSetAppIcon(key string) {
	a := menusApp
	if a == nil || !a.menusLive() {
		return
	}
	png := menusIconAlma
	if key == "alt1" {
		png = menusIconAlt1
	}
	if runtime.GOOS != "darwin" {
		_ = a.win.SetIcon(png)
		return
	}
	_ = mygo.App.Dock.SetIcon(png)
}

// The renderer's localStorage keys the native views keep (a JSON object
// beside the palette's recent queries).
var pmLocal struct {
	sync.Mutex
	loaded bool
	m      map[string]any
}

func pmLocalPath() string {
	p := recentPath()
	if p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "native-ui-local.json")
}

func pmLocalLoad() {
	if pmLocal.loaded {
		return
	}
	pmLocal.loaded = true
	pmLocal.m = map[string]any{}
	if b, ok := webPrefRead("native-ui-local.json"); ok {
		_ = json.Unmarshal(b, &pmLocal.m)
		return
	}
	if p := pmLocalPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &pmLocal.m)
		}
	}
}

// pmLocalBool is localStorage.getItem(key) === 'true'.
func pmLocalBool(key string) bool {
	pmLocal.Lock()
	defer pmLocal.Unlock()
	pmLocalLoad()
	v, _ := pmLocal.m[key].(string)
	return v == "true"
}

// pmLocalSet is localStorage.setItem(key, String(v)).
func pmLocalSet(key string, v bool) {
	pmLocal.Lock()
	defer pmLocal.Unlock()
	pmLocalLoad()
	if v {
		pmLocal.m[key] = "true"
	} else {
		pmLocal.m[key] = "false"
	}
	b, err := json.Marshal(pmLocal.m)
	if err != nil || webPrefWrite("native-ui-local.json", b) {
		return
	}
	p := pmLocalPath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// menusDeepLink is deepLinkIn: the first tempoo:// or alma:// argument.
func menusDeepLink(args []string) string {
	for _, s := range args {
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "tempoo://") || strings.HasPrefix(low, "alma://") {
			return s
		}
	}
	return ""
}
