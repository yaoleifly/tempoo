package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The timing functions the Electron build animates with: CSS's ease
// (tw-animate-css's default), and Tailwind's ease-out, ease-in-out and
// default transition curve.
var (
	cssEase     = ui.CubicBezier(.25, .1, .25, 1)
	twEaseOut   = ui.CubicBezier(0, 0, .2, 1)
	twEaseInOut = ui.CubicBezier(.4, 0, .2, 1)
	twDefault   = twEaseInOut
)

const (
	radixDuration  = 150 * time.Millisecond // tw-animate-css --tw-duration
	dialogDuration = 280 * time.Millisecond // magpie's .modal veil: 280ms in, and it outlasts the dialog's 260ms close
)

// presence keeps a panel built while it plays its exit, as Radix's
// Presence keeps data-state=closed content mounted until its animation
// ends. Call shown once a frame, before building the panel.
type presence struct {
	was, leaving, entering bool
	// resume: it opened again while it was still leaving, so its enter
	// goes on from where the exit had got to (menuPop).
	resume bool
	// inPlace: it opens where a menu stood that opened it, and stands there
	// at once, without the enter (menuPop).
	inPlace bool
}

type presenceKey struct{}

// shown reports whether the panel is to be built this frame: while open,
// and while it leaves after.
func (s *presence) shown(open bool) bool {
	s.resume = open && !s.was && s.leaving
	switch {
	case open:
		s.leaving = false
	case s.was:
		s.leaving = true
	}
	s.entering = open && !s.was
	s.was = open
	return open || s.leaving
}

// progress returns how far in the panel is, 0 gone to 1 in place, moving
// over d along ease, and ends the exit once it is gone.
func (s *presence) progress(panel ui.Element, open bool, d time.Duration, ease ui.Easing) float32 {
	if s.entering {
		panel.Jump(presenceKey{}, 0)
	}
	target := float32(0)
	if open {
		target = 1
	}
	v := panel.AnimateWith(presenceKey{}, target, d, ease)
	if !open && panel.Settled(presenceKey{}) {
		s.end(panel)
	}
	return v
}

// end ends the exit, the panel gone: the frame in which it comes to rest
// still builds it, so it asks for one more build, without it.
func (s *presence) end(panel ui.Element) {
	if s.leaving {
		s.leaving = false
		panel.AnimationFrame()
	}
}

// radix plays Magpie's popover (.pop in magpie's app.css): it grows out of
// the control it drops from, scaled around (ox, oy), the fraction of the
// panel on the anchor's side, from (dx, dy) toward it and .94 of its size —
// quick to answer, a long soft settle with no bounce (pop-in .42s
// (.16,1,.3,1)), shown at once by a .18s ease-out fade; closed, it sinks
// back toward the control as it fades (pop-out .22s (.4,0,.7,.2)).
func (s *presence) radix(panel ui.Element, open bool, dx, dy, ox, oy float32) {
	if s.entering {
		panel.Jump(popMoveKey{}, 0)
		panel.Jump(popFadeKey{}, 0)
	}
	panel.TransformOrigin(ox, oy)
	if open {
		s.leaving = false
		panel.Jump(presenceKey{}, 1)
		t := panel.AnimateWith(popMoveKey{}, 1, mgPopDur, mgPopEase)
		panel.Opacity(panel.AnimateWith(popFadeKey{}, 1, mgPopFadeDur, cssEaseOut))
		if t < 1 {
			sc := .94 + .06*t
			panel.Scale(sc, sc).Translate(dx*(1-t), dy*(1-t))
		}
		return
	}
	e := panel.AnimateWith(presenceKey{}, 0, mgPopOutDur, mgPopOutEase)
	if panel.Settled(presenceKey{}) {
		s.end(panel)
	}
	sc := .96 + .04*e
	panel.Opacity(e).Scale(sc, sc).Translate(.6*dx*(1-e), .6*dy*(1-e))
}

// menuPop is the menus' motion (composer cards, the model picker, context
// submenus): grown from the trigger's side (ox, oy) out of .95 and opacity
// 0, from (dx, dy) toward it, in 180ms on a strong ease-out; closed, the
// same way back in 120ms, on the same curve, never an ease-in. It is one
// value retargeted from wherever it is, so a menu closed half-way in, or
// opened again on its way out, turns round there instead of jumping to
// its end or replaying its enter from 0. It returns where the menu is.
func (s *presence) menuPop(panel ui.Element, open bool, dx, dy, ox, oy float32) float32 {
	switch {
	case s.entering && s.inPlace:
		panel.Jump(menuPopKey{}, 1)
	case s.entering && !s.resume:
		panel.Jump(menuPopKey{}, 0)
	}
	if s.entering {
		s.inPlace = false
	}
	panel.TransformOrigin(ox, oy)
	d, target := menuExitDur, float32(0)
	if open {
		s.leaving = false
		d, target = menuEnterDur, 1
	}
	v := panel.AnimateWith(menuPopKey{}, target, d, menuEase)
	if !open && panel.Settled(menuPopKey{}) {
		s.end(panel)
	}
	if v < 1 {
		sc := .95 + .05*v
		panel.Opacity(v).Scale(sc, sc).Translate(dx*(1-v), dy*(1-v))
	}
	return v
}

// dialogPanel plays Magpie's dialog (openModal / closeModal in magpie's
// app.js) on a dialog's panel: it lifts in from 24px down at .94 on a
// damped spring (570ms, 1.5% over) while it fades in over 240ms; closed, it
// drops 14px to .95 on iOS's curve in 260ms, holding its opacity the first
// fifth of the way. The dialog's root keeps it built with progress over
// dialogDuration, which outlasts the close.
func (s *presence) dialogPanel(panel ui.Element, open bool) {
	if s.entering {
		panel.Jump(dlgMoveKey{}, 0)
		panel.Jump(dlgFadeKey{}, 0)
	}
	panel.TransformOrigin(.5, .5)
	if open {
		panel.Jump(dlgOutKey{}, 1)
		t := panel.AnimateWith(dlgMoveKey{}, 1, mgDialogInDur, mgSpring)
		panel.Opacity(panel.AnimateWith(dlgFadeKey{}, 1, mgDialogFadeDur, cssEaseOut))
		if t != 1 {
			sc := .94 + .06*t
			panel.Scale(sc, sc).Translate(0, 24*(1-t))
		}
		return
	}
	k := 1 - panel.AnimateWith(dlgOutKey{}, 0, mgDialogOutDur, linearEase) // the time gone, 0 to 1
	m := mgIOSEase(k)
	sc := 1 - .05*m
	op := float32(1)
	if k > .2 {
		op = 1 - cssEaseIn((k-.2)/.8)
	}
	panel.Opacity(op).Scale(sc, sc).Translate(0, 14*m)
}

// mgPress is magpie's :active press: the control sinks to scale while held
// (.96 for a text button, .9 for an icon) and springs back, .16s on --ease.
// The retro looks press with their own bevel instead.
func mgPress(b ui.Element, scale float32, held bool) {
	if w3On() {
		return
	}
	t := float32(1)
	if held {
		t = scale
	}
	if s := b.AnimateWith(pressKey{}, t, mgPressDur, mgEase); s != 1 {
		b.TransformOrigin(.5, .5).Scale(s, s)
	}
}

// mgViewIn is magpie's .view: a page shown comes up 5px into place as it
// fades in, 240ms on --ease. Jump viewInKey to 0 when the page changes.
func mgViewIn(page ui.Element) {
	if v := page.AnimateWith(viewInKey{}, 1, mgViewDur, mgEase); v < 1 {
		page.Opacity(v).Translate(0, 5*(1-v))
	}
}

type (
	viewInKey  struct{}
	pressKey   struct{}
	popMoveKey struct{}
	popFadeKey struct{}
	menuPopKey struct{}
	dlgMoveKey struct{}
	dlgFadeKey struct{}
	dlgOutKey  struct{}
)

// Magpie's motion (magpie internal/gui/assets/app.css "motion", app.js
// IOS_EASE / SPRING): one easing everywhere — quick start, soft landing —
// short durations, small distances.
var (
	mgEase       = ui.CubicBezier(.2, .8, .2, 1)  // --ease
	mgPopEase    = ui.CubicBezier(.16, 1, .3, 1)  // .pop's pop-in
	mgPopOutEase = ui.CubicBezier(.4, 0, .7, .2)  // .pop.leaving
	mgIOSEase    = ui.CubicBezier(.32, .72, 0, 1) // IOS_EASE
	mgMorphEase  = ui.CubicBezier(.42, 0, .58, 1) // --morph-ease, the sidebar's collapse
	cssEaseOut   = ui.CubicBezier(0, 0, .58, 1)   // CSS ease-out
	cssEaseIn    = ui.CubicBezier(.42, 0, 1, 1)   // CSS ease-in
	linearEase   = ui.Easing(func(t float32) float32 { return t })
	menuEase     = ui.CubicBezier(.23, 1, .32, 1) // strong ease-out: menus in and out
)

const (
	mgPopDur        = 420 * time.Millisecond
	mgPopFadeDur    = 180 * time.Millisecond
	mgPopOutDur     = 220 * time.Millisecond
	mgDialogInDur   = 570 * time.Millisecond
	mgDialogFadeDur = 240 * time.Millisecond
	mgDialogOutDur  = 260 * time.Millisecond
	mgViewDur       = 240 * time.Millisecond // .view's view-in
	mgPressDur      = 160 * time.Millisecond // .text / .icon transition
	menuEnterDur    = 180 * time.Millisecond // menuPop in
	menuExitDur     = 120 * time.Millisecond // menuPop out: exits are quicker
)

// mgSpringSamples is magpie's SPRING, a damped spring (response .42s,
// damping .8) sampled evenly over its 570ms as CSS linear() takes it.
var mgSpringSamples = [...]float32{0, 0.0203, 0.0723, 0.1448, 0.2292, 0.3188, 0.4086, 0.4951, 0.576, 0.6498, 0.7157, 0.7735, 0.8232, 0.8654, 0.9005, 0.9293, 0.9525, 0.9708, 0.9849, 0.9956, 1.0033, 1.0087, 1.0122, 1.0142, 1.015, 1.0151, 1.0146, 1.0136, 1.0124, 1.0111, 1.0097, 1.0084, 1.0071, 1.0059, 1.0049, 1.0039, 1.0031, 1.0024, 1.0018, 1.0013, 1}

// mgSpring is SPRING as an easing: 1.5% over, settled at the end.
func mgSpring(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	n := float32(len(mgSpringSamples) - 1)
	i := int(t * n)
	f := t*n - float32(i)
	return mgSpringSamples[i] + (mgSpringSamples[i+1]-mgSpringSamples[i])*f
}

// slide is how far a popover travels to its place: magpie's .pop, 6px.
const slide = 6

// colorFade is a hover's colours over d, as magpie's `background .12s,
// color .12s` (CSS's ease): backgrounds and borders.
func colorFade(d time.Duration) ui.ElementTransition {
	return ui.ElementTransition{Duration: d, Ease: cssEase, Colors: true}
}

// fadeColor moves a color the element paints itself, as its text, to c
// as transition-colors does.
func fadeColor(e ui.Element, key any, c ui.Color, d time.Duration) ui.Color {
	return e.AnimateColor(key, c, ui.Animation{Duration: d, Ease: cssEase})
}

// fadeValue moves an animated property, as opacity, to v as
// transition-all does.
func fadeValue(e ui.Element, key any, v float32, d time.Duration) float32 {
	return e.AnimateWith(key, v, d, twDefault)
}

const (
	hoverDuration = 120 * time.Millisecond // magpie's hover: background .12s, color .12s
	rowDuration   = 200 * time.Millisecond // the sidebar row's duration-200
)

type (
	fgKey    struct{}
	dimKey   struct{}
	scaleKey struct{}
)
