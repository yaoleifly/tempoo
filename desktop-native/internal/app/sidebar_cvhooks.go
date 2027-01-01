package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The sidebar's hooks into the chat chrome: the split panes
// (chatview_split.go) and the Update Badge (chatview_updater.go).
func init() {
	sbSplitPartners = (*App).cvSplitPartners
	sbSplitUngroupLabel = (*App).cvSplitUngroupLabel
	sbSplitClose = (*App).cvSplitClose
	sbSplitPartnerLine = func(a *App, c *ui.Context, p *theme.Palette, id string) { a.cvSplitPartnerLine(c, p, id) }
	sbSplitUngroupButton = func(a *App, c *ui.Context, p *theme.Palette, id string, hovered bool, iconSize float32) bool {
		return a.cvSplitUngroupButton(c, p, id, hovered, iconSize)
	}
}
