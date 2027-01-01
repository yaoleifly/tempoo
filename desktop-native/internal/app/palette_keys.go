package app

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The main window's configurable shortcuts: KeybindingManager
// (src/lib/keybindings.ts) as Layout.tsx registers it from
// settings.keybindings. quickChat is a global shortcut (menus_global.go).

// palBinding is settings.keybindings[id], or the platform default when
// the setting is missing. ok is false for a cleared ("") or unreadable
// binding. On macOS a Ctrl+ binding whose default is Cmd+ reads as Cmd+,
// as Layout migrates it.
func (a *App) palBinding(id string) (string, bool) {
	def := ""
	for _, k := range kbSConfigs {
		if k.id == id {
			def = k.def()
		}
	}
	v, set := def, false
	if kb, ok := a.settingAt("keybindings").(map[string]any); ok {
		if s, ok := kb[id].(string); ok {
			v, set = s, true
		}
	}
	if set && v == "" {
		return "", false
	}
	if runtime.GOOS == "darwin" && strings.HasPrefix(v, "Ctrl+") && strings.HasPrefix(def, "Cmd+") {
		v = "Cmd+" + strings.TrimPrefix(v, "Ctrl+")
	}
	return v, v != ""
}

// palKey reports whether the binding id was pressed. A binding without
// Cmd, Ctrl or Alt is skipped while a text field has the focus, unless it
// is a function key: those type nothing.
func (a *App) palKey(c *ui.Context, id string) bool {
	v, ok := a.palBinding(id)
	if !ok {
		return false
	}
	mods, key, ok := kbSParse(v)
	if !ok {
		return false
	}
	if mods&(ui.Super|ui.Ctrl|ui.Alt) == 0 && !isFnKey(key) && c.TextFocused() {
		return false
	}
	return c.Shortcut(mods, key)
}

// palShortcuts registers every keybinding action.
func (a *App) palShortcuts(c *ui.Context) {
	if a.palKey(c, "newChatThread") && !a.hdncNewChat() { // on the herdr side, a new agent chat (hdnc_picker.go)
		a.newChat()
	}
	if a.palKey(c, "searchThreads") && !a.findKey(a.find.focused) { // ux12_find.go: in a thread, find in it first
		a.openPalette()
	}
	// sendMessage is not a window shortcut: app:sendMessage only submits
	// the focused composer, and the composer's OnTextKey matches the
	// binding itself (composer.go). Registered here, a Cmd+Enter or
	// Ctrl+Enter binding was claimed by the window ahead of the text
	// area, which then never saw the key, and nothing sent.
	if a.nwCan() && a.palKey(c, "newWindow") {
		a.nwOpen("") // nw_window.go
	}
	if a.palKey(c, "openSettings") {
		a.settingsApp().showSettings("", "")
	}
	if a.palKey(c, "toggleSidebar") {
		a.sidebarShown = !a.sidebarShown
	}
	// Only while speech input is on: Ctrl+Shift+V is otherwise the
	// system's paste as plain text.
	if truthy(a.settingAt("whisper.enabled")) && a.palKey(c, "toggleWhisper") {
		if fn := palHooks["toggle-whisper"]; fn != nil {
			fn(a)
		}
	}
	if a.palKey(c, "nextThread") {
		a.palStepThread(1)
	}
	if a.palKey(c, "previousThread") {
		a.palStepThread(-1)
	}
	if a.palKey(c, "goBack") {
		a.goBack()
	}
	if a.palKey(c, "goForward") {
		a.goForward()
	}
}

// palStepThread is Layout's navigateToThread: the next or previous chat,
// wrapping; the first one when no chat (or an unknown one) is open. With
// agents in the sidebar it goes by its rows.
func (a *App) palStepThread(dir int) {
	if a.ux3Step(dir) { // ux3_jump.go
		return
	}
	ts := a.threads
	if len(ts) == 0 {
		return
	}
	i := -1
	for j := range ts {
		if ts[j].ID == a.current {
			i = j
		}
	}
	if a.current == "" || i < 0 {
		a.navigate(ts[0].ID)
		return
	}
	n := len(ts)
	a.navigate(ts[((i+dir)%n+n)%n].ID)
}
