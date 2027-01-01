package app

// The composer workspace selector's "Remote folder…" (WorkspaceSelector's
// RemoteFolderPicker): the settings page's SSH host browser dialog, whose
// confirmed folder becomes this composer's workspace.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tkOpenRemotePicker opens the picker for composer key ("" is the home
// composer). onSelect(id) is onWorkspaceChange(id) and loadWorkspaces.
func (a *App) tkOpenRemotePicker(key string) {
	a.tk.wsKey = key
	a.tk.ws.picker.onPick = func(id string) {
		if id == "" {
			return
		}
		a.cmpWsPatch(a.tk.wsKey, map[string]any{"workspaceId": id})
		a.cmpWsLoad(true, nil)
	}
	a.wsOpenPicker(&a.tk.ws)
}

// tkRemoteDialog draws the picker (g2Dialog keeps it through its exit).
func (a *App) tkRemoteDialog(c *ui.Context, p *theme.Palette) {
	a.wsPickerDialog(c.Key("tk-remote"), p, &a.tk.ws)
}
