package app

import "github.com/yetone/alma/desktop-native/internal/api"

// Settings → Chat → Tool calls, which the native
// rail never read: whatever was chosen, every tool row started closed.
// Auto opens Edit, Write and Bash (their diff and output are what one reads
// a turn for), Expanded opens every row, Folded none. The choice is taken as
// a row is first shown; a click on the row overrides it as before.

// ux25ToolOpen is whether the rail row rowKey for pt is open, its default
// set from the setting the first time it is asked.
func (a *App) ux25ToolOpen(rows map[string]bool, rowKey string, pt *api.Part) bool {
	if v, ok := rows[rowKey]; ok {
		return v
	}
	v := ux25ToolDefaultOpen(a.ux25ToolExpandMode(), msgToolName(pt))
	rows[rowKey] = v
	return v
}

func (a *App) ux25ToolExpandMode() string {
	u := a.uiLocal()
	if s, _ := u["toolCardDefaultExpand"].(string); s != "" {
		return s
	}
	return "auto"
}

func ux25ToolDefaultOpen(mode, name string) bool {
	switch mode {
	case "always":
		return true
	case "never":
		return false
	}
	return name == "Edit" || name == "Write" || name == "Bash"
}

// hdcOpenAs is ps.open[id], first set to def: a herdr agent's chat takes
// the same setting as Alma's own (hdcToolCard; hdcStepsShows has a run's).
func hdcOpenAs(ps *hdcPaneSt, id string, def func() bool) bool {
	if v, ok := ps.open[id]; ok {
		return v
	}
	v := def()
	ps.open[id] = v
	return v
}

// hdcToolDefaultOpen is the setting for an agent's tool. Its row already
// says what the call did (the command, the file, the URL), so Auto keeps
// the details folded ("默认应该是折叠的"); only Expanded opens them.
func hdcToolDefaultOpen(mode, name string) bool {
	return mode == "always"
}
