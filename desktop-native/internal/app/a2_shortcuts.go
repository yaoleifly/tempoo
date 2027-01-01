package app

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
)

// a2QuickLive is the accelerator KeybindingSettings handed to
// quickChatWindow.updateShortcut while the binding is edited, before Save:
// menusQuickChat registers it once instead of the saved one.
var a2QuickLive *string

// a2QuickChatLive is handleKeybindingUpdate's
// `if (key === 'quickChat') updateShortcut(value)`.
func (a *App) a2QuickChatLive(v string) {
	a2QuickLive = &v
	if a.menus.sys.setUp {
		a.menusQuickChat()
	}
}

// a2QuickChatAcc is what menusQuickChat registers: a live edit wins once;
// on macOS a Ctrl+ binding reads as Cmd+, as Layout migrates every
// Ctrl+ keybinding whose platform default is Cmd+ (quickChat's is).
func a2QuickChatAcc(acc string) string {
	if a2QuickLive != nil {
		acc, a2QuickLive = *a2QuickLive, nil
	}
	if runtime.GOOS == "darwin" && strings.HasPrefix(acc, "Ctrl+") {
		acc = "Cmd+" + strings.TrimPrefix(acc, "Ctrl+")
	}
	return acc
}

// a2DockHidden is app.dock.isVisible() negated: mygo has no getter, so
// every Dock change records it.
var a2DockHidden bool

// a2NumberStep is <input type="number" min max>'s ArrowUp / ArrowDown
// (step 1), applied as an input event would, through set.
func a2NumberStep(in ui.Element, lo, hi float64, set func(float64)) {
	fa2NumberStep(in, lo, hi, 1, false, set) // fa2_numstep.go: Chromium's stepping
}
