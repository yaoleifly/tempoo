package app

import (
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// gwmDrawsEdge is whether Alma draws the line around its windows itself:
// on Windows 10, where a white window over another white one showed no
// border at all, and its controls seemed to float in the other app's page
// (X: @wsyfree). Tests set it.
var gwmDrawsEdge = sync.OnceValue(gwmNoSystemEdge)

// gwmWindowEdge draws that line, a pixel inside w, over everything. A
// maximized or full-screen window reaches the screen's edges and has none;
// the retro themes draw their own frame.
func gwmWindowEdge(c *ui.Context, p *theme.Palette, w *mygo.Window) {
	if !gwmDrawsEdge() || w3On() || gwmTrack(w).maximized || w != nil && w.IsFullScreen() {
		return
	}
	ui.Box(c.Key("gwm-edge")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
		Border(1, p.Foreground.Alpha(.28))
}
