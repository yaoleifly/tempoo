package app

import (
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

// What a poll asks before it wakes the UI thread: whether anything could
// have changed since it last looked. Every wake of that thread, however
// little it does there, costs a window at rest several times over, as Go's
// scheduler keeps watch for a while after each (postmortem 660). So the
// polls that look for changes look only after something stirred, and at a
// slower pace otherwise, for what stirs without a build or an update.

// idleLooks counts what stirs an App.
type idleLooks struct {
	builds   atomic.Uint64 // the main window's builds (a root App)
	updates  atomic.Uint64 // updates run (update, updateMainOnly, redrawAll)
	services ui.Services   // the main window's (a root App; UI thread)
}

// uiBuilds counts the main window's builds of every App.
var uiBuilds atomic.Uint64

// looksBuilt counts a build of the main window (View).
func (a *App) looksBuilt(c *ui.Context) {
	if a.rc.parent != nil {
		return // counted as its root's
	}
	a.looks.services = c.Services()
	a.looks.builds.Add(1)
	uiBuilds.Add(1)
}

// stirred is a number that is another once the main window was built or an
// update ran.
func (a *App) stirred() uint64 {
	return a.looks.updates.Load() + a.rcRoot().looks.builds.Load()
}
