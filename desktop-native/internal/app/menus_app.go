package app

import (
	"math"
	"runtime"

	"github.com/egoist/mygo"
)

// menusAppMenu is main.ts's application menu, set on macOS only: the
// default App, File, Edit and View menus and a Window menu with
// Rectangle-style tiling.
func (a *App) menusAppMenu() {
	if runtime.GOOS != "darwin" {
		return
	}
	tile := func(label, acc, mode string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: acc, Click: func(_ *mygo.MenuItem, w *mygo.Window) {
			menusTile(a.menusTarget(w), mode)
		}}
	}
	move := func(label, acc string, dir int) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: acc, Click: func(_ *mygo.MenuItem, w *mygo.Window) {
			menusMoveToDisplay(a.menusTarget(w), dir)
		}}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: "File", Submenu: []*mygo.MenuItem{
			{Label: "Close Window", Accelerator: "CmdOrCtrl+W", Click: func(_ *mygo.MenuItem, w *mygo.Window) { a.menusCloseKey(w) }},
		}},
		{Role: mygo.RoleEditMenu},
		a.fa6ViewMenu(), // fa6_zoom.go: the zoom items act on native windows
		{Label: "Window", Submenu: []*mygo.MenuItem{
			{Label: "Minimize", Accelerator: "CmdOrCtrl+M", Click: func(_ *mygo.MenuItem, w *mygo.Window) {
				if w = a.menusTarget(w); w != nil {
					w.Minimize()
				}
			}},
			{Role: mygo.RoleZoom},
			mygo.Separator(),
			tile("Fill", "Ctrl+Alt+Return", "fill"),
			tile("Center", "Ctrl+Alt+C", "center"),
			tile("Left Half", "Ctrl+Alt+Left", "left"),
			tile("Right Half", "Ctrl+Alt+Right", "right"),
			tile("Top Half", "Ctrl+Alt+Up", "top"),
			tile("Bottom Half", "Ctrl+Alt+Down", "bottom"),
			mygo.Separator(),
			move("Move to Next Display", "Ctrl+Alt+Cmd+Right", 1),
			move("Move to Previous Display", "Ctrl+Alt+Cmd+Left", -1),
			mygo.Separator(),
			{Label: "Alma on This Computer", Click: func(*mygo.MenuItem, *mygo.Window) {
				a.updRestoreCancelOSWorkspace("menu-show")
				a.gd1ShowLocal()
			}}, // gd1_launch.go
			mygo.Separator(),
			{Role: mygo.RoleFront},
		}},
	}))
}

// menusTarget is BrowserWindow.getFocusedWindow(): the window the menu
// acts on, the main one when none has the focus.
func (a *App) menusTarget(w *mygo.Window) *mygo.Window {
	if w != nil && !w.IsDestroyed() {
		return w
	}
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	return nil
}

// menusTile is tileFocusedWindow: a half, all or the center of the work
// area of the display the window is on.
func menusTile(w *mygo.Window, mode string) {
	if w == nil {
		return
	}
	b := w.Bounds()
	wa := mygo.Screen.DisplayMatching(b).WorkArea
	hw, hh := wa.Width/2, wa.Height/2
	var r mygo.Rectangle
	switch mode {
	case "left":
		r = mygo.Rectangle{X: wa.X, Y: wa.Y, Width: hw, Height: wa.Height}
	case "right":
		r = mygo.Rectangle{X: wa.X + hw, Y: wa.Y, Width: wa.Width - hw, Height: wa.Height}
	case "top":
		r = mygo.Rectangle{X: wa.X, Y: wa.Y, Width: wa.Width, Height: hh}
	case "bottom":
		r = mygo.Rectangle{X: wa.X, Y: wa.Y + hh, Width: wa.Width, Height: wa.Height - hh}
	case "fill":
		r = wa
	case "center":
		r = mygo.Rectangle{
			X: wa.X + jsRound(float64(wa.Width-b.Width)/2), Y: wa.Y + jsRound(float64(wa.Height-b.Height)/2),
			Width: b.Width, Height: b.Height,
		}
	default:
		return
	}
	if w.IsMaximized() {
		w.Unmaximize()
	}
	w.SetBounds(r)
}

// menusMoveToDisplay is moveFocusedWindowToNextDisplay: the window keeps
// its size (clamped to the target's work area) and its relative place.
func menusMoveToDisplay(w *mygo.Window, dir int) {
	if w == nil {
		return
	}
	ds := mygo.Screen.Displays()
	if len(ds) < 2 {
		return
	}
	b := w.Bounds()
	cur := mygo.Screen.DisplayMatching(b)
	i := 0
	for j := range ds {
		if ds[j].ID == cur.ID {
			i = j
		}
	}
	n := len(ds)
	from, to := cur.WorkArea, ds[((i+dir)%n+n)%n].WorkArea
	width, height := min(b.Width, to.Width), min(b.Height, to.Height)
	rel := func(pos, start, span, size int) float64 {
		if span <= size {
			return 0
		}
		return math.Max(0, math.Min(1, float64(pos-start)/float64(span-size)))
	}
	rx, ry := rel(b.X, from.X, from.Width, b.Width), rel(b.Y, from.Y, from.Height, b.Height)
	x := to.X + jsRound(float64(max(0, to.Width-width))*rx)
	y := to.Y + jsRound(float64(max(0, to.Height-height))*ry)
	if w.IsMaximized() {
		w.Unmaximize()
	}
	w.SetBounds(mygo.Rectangle{X: x, Y: y, Width: width, Height: height})
}

// jsRound is Math.round: halves round up, also below zero.
func jsRound(v float64) int { return int(math.Floor(v + 0.5)) }

// menusCloseKey is ⌘W. In the main window it first closes what is open
// over the chat, the search or palette, then the terminal being typed in,
// then the right panel (T3Code's rightPanel.close), then an agent's chat on Herdr's side, and only then
// the window.
func (a *App) menusCloseKey(w *mygo.Window) {
	if w = a.menusTarget(w); w == nil {
		return
	}
	if w != a.win {
		w.Close()
		return
	}
	a.update(func() {
		if !a.menusCloseInWindow() {
			w.Close()
		}
	})
}

// menusCloseInWindow closes the topmost layer ⌘W takes in the main
// window, reporting whether there was one.
func (a *App) menusCloseInWindow() bool {
	_, agent := a.convHerdrOpen()
	switch {
	case a.ps.open:
		a.ux18CloseSearch()
	case a.pal.open:
		a.closePalette()
	case a.hds.pending != nil:
		a.hds.pending = nil // its Cancel
	case (a.current != "" || agent) && a.artTermCloseFocused(): // artifacts_term_keys.go
	case (a.current != "" || agent) && a.artS().open:
		a.artSetOpen(false)
	default:
		return a.hdsCloseShown()
	}
	return true
}
