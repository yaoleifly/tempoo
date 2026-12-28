package app

import (
	"log"
	"runtime/debug"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The command palette draws a setting's own control beside it
// (palette_settings.go). The control is the page's: settingsCapture runs the
// page inside a hidden box with sCap set, and there sRowOf files its row
// instead of drawing it, under the anchor a2Mark gives it. One definition of
// a setting serves both places, so they cannot come to differ.

// sCapture is a page being read for its rows.
type sCapture struct {
	el   ui.Element // what the last sRowOf returned
	spec sRowSpec   // and its row
	rows map[string]sRowSpec
}

// sCap is the capture under way, nil while pages draw.
var sCap *sCapture

func (k *sCapture) row(c *ui.Context, spec sRowSpec) ui.Element {
	k.el, k.spec = ui.Box(c).Hidden(true), spec
	return k.el
}

// mark files the row el under id. An element that is no row (a card, a
// block) has an anchor too, but no control to lend.
func (k *sCapture) mark(id string, el ui.Element) {
	if id != "" && el == k.el {
		k.rows[id] = k.spec
	}
}

// settingsCapturePages are the pages whose rows can be read. A page that is
// mostly something else (a roster, a list of folders) gives only its rows;
// one not named here is opened instead.
var settingsCapturePages = map[string]func(*App, *ui.Context, *theme.Palette){
	"general": (*App).settingsGeneral,
	"ui":      (*App).settingsUI,
	"chat":    (*App).settingsChat,
	// Not Read Aloud, the page's other half: drawing it opens a stream of
	// events that only leaving the page closes.
	"whisper": (*App).whisperSections,
	"git":     (*App).settingsGit,
	"agents": func(a *App, c *ui.Context, p *theme.Palette) {
		a.agAdvanced(c, p, pageState[agState](&a.sw, "agents"), agNormalize(a.sw.get("agents")))
	},
	"workspace": (*App).wsAdvancedRows,
}

// settingsCaptureBad are pages that panicked while being read: they are
// left alone from then on, and their settings open the page.
var settingsCaptureBad = map[string]bool{}

// settingsCapture reads tab's rows, by anchor, for this frame: a row's
// closures hold the values the page read as it was built.
func (a *App) settingsCapture(c *ui.Context, p *theme.Palette, tab string) (rows map[string]sRowSpec) {
	page := settingsCapturePages[tab]
	if page == nil || settingsCaptureBad[tab] {
		return nil
	}
	k := &sCapture{rows: map[string]sRowSpec{}}
	prev, prevRows := sCap, sGroupRows
	sCap = k
	defer func() {
		sCap, sGroupRows = prev, prevRows
		if r := recover(); r != nil {
			log.Printf("settings: reading %s: %v\n%s", tab, r, debug.Stack())
			settingsCaptureBad[tab] = true
			rows = nil
		}
	}()
	ui.Box(c.Key("capture-" + tab)).Hidden(true).Children(func() { page(a, c, p) })
	return k.rows
}

// sEnter is Enter pressed on a row that shows a control: the control drawn
// next takes it as its own click (sTakeEnter).
var sEnter bool

func sTakeEnter() bool {
	v := sEnter
	sEnter = false
	return v
}

// sWords has the switches drawn next say On or Off in place of a switch: a
// column of switches is the heaviest thing in a list one reads and types
// in (X: @IADENS1).
var sWords bool

// sPops counts the lists open over a control, as they are drawn: the
// palette, itself a layer that a press outside or Esc closes, leaves that
// press to them.
var sPops int

func sPopUp(open bool) {
	if open {
		sPops++
	}
}
