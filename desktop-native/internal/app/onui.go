package app

import "github.com/egoist/mygo"

// onUI runs fn on the UI thread, as update does, but redraws nothing: for
// polls that only read the state, or change it only now and then and call
// redrawAll when they do. A poll through update builds every window anew
// each time, which keeps an idle window drawing a few frames a second.
func (a *App) onUI(fn func()) {
	switch {
	case a.win != nil:
		go mygo.RunOnMain(fn)
	case a.post != nil:
		a.post(fn)
	default:
		fn()
	}
}

// redrawAll redraws what update redraws after its fn: the main window,
// the Settings window and the secondary windows (UI thread).
func (a *App) redrawAll() {
	a.looks.updates.Add(1)
	if a.win != nil {
		a.win.Invalidate()
	}
	if a.sw.win != nil {
		a.sw.win.Invalidate()
	}
	a.gwInvalidate()
}
