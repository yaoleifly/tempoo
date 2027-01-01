package app

// The command palette lists the plugins' commands, as the slash picker
// does (tk_slash.go): a command a plugin registers runs from ⌘K too
// (Discord: Lifesign). Picking one runs it as the slash picker would.

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func palPluginsHeading() string {
	return i18n.T("commandPalette.group.plugins", "Plugin commands")
}

// palPluginTitle is the command's name: its title, else its id.
func palPluginTitle(cmd *api.TkPluginCommand) string {
	if t := strings.TrimSpace(cmd.Title); t != "" {
		return t
	}
	return cmd.ID
}

// palPluginRows are the plugin commands search matches, best first.
func (a *App) palPluginRows(search string) []palRow {
	var rows []palRow
	var sc []int
	for i := range a.tk.plugins {
		cmd := &a.tk.plugins[i]
		if cmd.ID == "" {
			continue
		}
		v := "plugin:" + cmd.ID
		kw := []string{cmd.ID, cmd.PluginID, cmd.Description}
		if s := palHit(v, palPluginTitle(cmd), kw, search); s >= 0 {
			rows = append(rows, palRow{value: v, kind: palPlugin, plug: cmd})
			sc = append(sc, s)
		}
	}
	return palRanked(rows, sc)
}

func (a *App) palRunPlugin(cmd *api.TkPluginCommand) {
	a.tkRunPluginCommand(cmpSlashItem{kind: cmpSlashPlugin, id: cmd.ID, name: palPluginTitle(cmd)})
}

func (a *App) palPluginRow(c *ui.Context, p *theme.Palette, cmd *api.TkPluginCommand, label func(string)) {
	ui.Icon(c, tkPlug).Size(iconSize, iconSize).TextColor(p.MutedForeground).Shrink(0)
	label(palPluginTitle(cmd))
	if cmd.PluginID != "" {
		ui.Text(c, cmd.PluginID).FontSize(10).LineHeight(1.0 / 0.7).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
	}
}
