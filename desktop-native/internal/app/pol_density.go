package app

import (
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

// ui.density for the main window's text buttons, as index.css's
// [data-slot='button']:not([data-button-size^='icon-']) block: the
// button's height becomes max(its own h-*, the density min-height for its
// size), and its padding-inline and gap follow the density tokens
// (DENSITY_TOKENS in src/lib/ui-appearance-defaults.ts, rem = 13px).
// The native kits are measured at "compact", the default, so compact is a
// no-op; icon-only buttons (the icon-* sizes) are exempt.

type polDenTokens struct {
	h, hSm, hLg float32 // control heights
	padX, gap   float32
}

var polDenTable = map[string]polDenTokens{
	"compact":     {2.25 * 13, 2 * 13, 2.5 * 13, 0.9 * 13, 0.4 * 13},
	"comfortable": {2.5 * 13, 2.25 * 13, 2.75 * 13, 1 * 13, 0.5 * 13},
	"spacious":    {2.75 * 13, 2.4 * 13, 3 * 13, 1.2 * 13, 0.65 * 13},
}

// polDensity is the main window's density; the kits read it while
// building buttons on the UI goroutine.
var polDensity atomic.Value

// polDenSync mirrors settings ui.density each frame (one map read).
func (a *App) polDenSync() {
	d, _ := a.polSetting("ui", "density").(string)
	if _, ok := polDenTable[d]; !ok {
		d = "compact"
	}
	if cur, _ := polDensity.Load().(string); cur != d {
		polDensity.Store(d)
	}
}

// polDenBtn applies the density to a text button of height h (26 = sm,
// 32.5 = lg, anything else is the default size, as data-button-size
// xs/default fall under the generic rule). iconOnly buttons are exempt.
func polDenBtn(b ui.Element, h float32, iconOnly bool) ui.Element {
	d, _ := polDensity.Load().(string)
	if d == "" || d == "compact" || iconOnly {
		return b
	}
	t := polDenTable[d]
	minH, px := t.h, t.padX
	switch {
	case h > 25.5 && h < 26.5:
		minH, px = t.hSm, t.padX-0.15*13
	case h > 32 && h < 33:
		minH, px = t.hLg, t.padX+0.2*13
	}
	return b.Height(max(h, minH)).Padding(0, px).Gap(t.gap)
}

// polDenSmH is the height of a small text button at the density.
func polDenSmH() float32 {
	d, _ := polDensity.Load().(string)
	return max(26, polDenTable[d].hSm)
}

// polDenInput applies the density to a one-line input of height h, as
// index.css's [data-slot='input'] rule: min-height and padding-inline
// follow the control tokens. Compact, the measured default, is a no-op.
func polDenInput(in ui.Element, h float32) ui.Element {
	d, _ := polDensity.Load().(string)
	if d == "" || d == "compact" {
		return in
	}
	t := polDenTable[d]
	return in.Height(max(h, t.h)).Padding(0, t.padX)
}
