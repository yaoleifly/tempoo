package app

import (
	"runtime"
	"time"

	"github.com/egoist/mygo"
)

// general.dockIconWithWindows: with "Hide Dock icon" on, the icon still
// shows while a window is open and goes again when the last one closes
// (macOS), so the open window can be found in the Dock and in Cmd+Tab
// while the app otherwise lives in the menu bar.
//
// A window counts when it is shown or minimized and belongs in the Dock:
// not a panel (Quick Chat, notifications) and not one kept out of the
// taskbar (overlays, picture in picture, flyouts).

// dockWindowsHooked is whether dockWindowsSetup has run.
var dockWindowsHooked bool

// dockWindowsSetup follows every window, the ones already open and the
// ones still to come. Called once, at startup.
func (a *App) dockWindowsSetup() {
	if runtime.GOOS != "darwin" || dockWindowsHooked {
		return
	}
	dockWindowsHooked = true
	for _, w := range mygo.Windows() {
		a.dockWindowsHook(w)
	}
	mygo.App.OnWindowCreated(a.dockWindowsHook)
	a.iconsSync()
}

func (a *App) dockWindowsHook(w *mygo.Window) {
	// Later: a window that closes is still listed while its handlers run,
	// and Show/Hide may report before the window has changed.
	later := func() { go mygo.RunOnMain(a.iconsSync) }
	w.OnShow(later)
	w.OnHide(later)
	w.OnMinimize(later)
	w.OnRestore(later)
	w.OnClosed(later)
}

// dockWindowOpen is whether a window that belongs in the Dock is open.
func dockWindowOpen() bool {
	for _, w := range mygo.Windows() {
		if w.IsDestroyed() || w.IsPanel() || w.SkipsTaskbar() {
			continue
		}
		if w.IsVisible() || w.IsMinimized() {
			return true
		}
	}
	return false
}

// iconWish is what the settings ask of the Dock icon and of the menu bar
// (tray) icon.
type iconWish struct{ hideDock, withWindows, hideTray bool }

func iconWishOf(on func(path string) bool) iconWish {
	return iconWish{
		hideDock:    on("general.hideDockIcon"),
		withWindows: on("general.dockIconWithWindows"),
		hideTray:    on("general.hideTrayIcon"),
	}
}

// dock is whether the Dock icon shows, open being whether a window that
// belongs in the Dock is.
func (w iconWish) dock(open bool) bool { return !w.hideDock || w.withWindows && open }

// trayHidden is readTrayIconHiddenSetting: hideTrayIcon, never with the
// Dock icon hidden too on macOS.
func (w iconWish) trayHidden(goos string) bool {
	return w.hideTray && (goos != "darwin" || !w.hideDock)
}

// dockSettle is how long the Dock icon stays as it is after a turn. macOS
// changes an app's kind in the background and says nothing when it is
// done: turned again meanwhile, the icon can stay away, or come twice. A
// change within that time waits, and the last one asked for wins.
const dockSettle = time.Second

// The app and the clock, as iconsSync sees them; tests put their own.
var (
	iconsReady    = func() bool { return mygo.App.IsReady() }
	iconsOS       = runtime.GOOS
	iconsNow      = time.Now
	iconsLater    = func(d time.Duration, fn func()) { time.AfterFunc(d, func() { mygo.RunOnMain(fn) }) }
	iconsDockOpen = dockWindowOpen
	iconsDock     = setDockVisible
	iconsTray     func(a *App, show bool)
)

func init() { iconsTray = (*App).menusTray } // reaches back here, so not above

// iconsSet takes what the settings ask of the two icons, and applies it.
func (a *App) iconsSet(w iconWish) {
	a.menus.sys.icons, a.menus.sys.iconsKnown = w, true
	a.iconsSync()
}

// iconsSync brings the two icons to what was last asked, for the windows
// open now. It does nothing when they are there. Main thread.
func (a *App) iconsSync() {
	s := &a.menus.sys
	if !s.iconsKnown || !iconsReady() {
		return
	}
	if iconsOS == "darwin" {
		if want := s.icons.dock(iconsDockOpen()); want == a2DockHidden {
			if left := dockSettle - iconsNow().Sub(s.dockAt); left > 0 {
				if !s.dockWaits {
					s.dockWaits = true
					iconsLater(left, func() { s.dockWaits = false; a.iconsSync() })
				}
			} else {
				s.dockAt = iconsNow()
				iconsDock(want)
			}
		}
	}
	iconsTray(a, !s.icons.trayHidden(iconsOS))
}

// iconsChanged applies a change of the icons' settings made in Settings,
// from its own copy: the App's settings follow once the change is saved,
// and read right after the click they still said what was before it. "Hide
// Dock icon" turned off took the icon away again that way, and nothing
// brought it back before the next launch (X: @zyh6036).
func iconsChanged(s *settingsWindow) {
	if a := menusApp; a != nil {
		a.iconsSet(iconWishOf(s.on))
	}
}
