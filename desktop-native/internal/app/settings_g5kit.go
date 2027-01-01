package app

import (
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Pieces the Speech, Text-to-Speech, People, Web Search, Chrome Relay,
// Remote Access and Team tabs share that settings_kit.go has no widget
// for: buttons with icons (and the destructive variants), Input,
// Textarea, Progress, a spinner, window.confirm and a poll loop.

type g5Variant int

const (
	g5Primary g5Variant = iota
	g5Outline
	g5Ghost
	// g5DestructiveOutline is CLAUDE.md's destructive button:
	// border-destructive bg-transparent text-destructive
	// hover:bg-destructive hover:text-white.
	g5DestructiveOutline
	g5Destructive
)

// g5Btn describes one Button: its variant, size sm (h-8 → 26) or
// default (29.25), and a leading icon of iconSize with a right margin of
// iconGap (mr-1, mr-1.5, mr-2), spinning when spin.
type g5Btn struct {
	v        g5Variant
	sm       bool
	icon     *ui.SVG
	iconSize float32
	iconGap  float32
	spin     bool
	disabled bool
	title    string
	// fg overrides the text color (className text-*).
	fg *ui.Color
}

// g5Button is a Button at the Settings density, drawn by mgBtn. With no
// label it is the square icon button, its title the tooltip; a text
// color override (fg, the destructive text-*) makes it the danger button.
// iconSize and iconGap are kept for old call sites: an mgBtn icon is 13.
func g5Button(c *ui.Context, p *theme.Palette, o g5Btn, label string) ui.Element {
	v := btnOutline
	switch o.v {
	case g5Primary:
		v = btnPrimary
	case g5Ghost:
		v = btnGhost
	case g5DestructiveOutline:
		v = btnDanger
	case g5Destructive:
		v = btnDestructive
	}
	if o.fg != nil && v != btnPrimary && v != btnDestructive {
		v = btnDanger
	}
	name, iconOnly := label, false
	if label == "" {
		name, iconOnly = o.title, true
	}
	b := mgBtn(c, p, btnOpt{V: v, Sm: o.sm, Icon: o.icon, Spin: o.spin, Label: name, Disabled: o.disabled, IconOnly: iconOnly}).Shrink(0)
	if o.title != "" && !iconOnly {
		b.Tooltip(o.title)
	}
	return b
}

// g5Spin is animate-spin: one turn a second, linear.
func g5Spin(e ui.Element) ui.Element {
	return e.Spinning("spin", time.Second)
}

// g5Spinner is a Loader2 of size s in color fg, spinning.
func g5Spinner(c *ui.Context, s float32, fg ui.Color) ui.Element {
	return g5Spin(ui.Icon(c, siLoaderCircle).Size(s, s).TextColor(fg).Shrink(0))
}

// g5Pulse is animate-pulse's opacity: 1 → 0.5 → 1 every 2s along
// cubic-bezier(0.4, 0, 0.6, 1).
func g5Pulse(e ui.Element) float32 {
	return g5PulseAt(e.Loop("pulse", 2*time.Second, ui.Linear))
}

// g5PulseAt is g5Pulse at t (0–1) of its 2s loop.
func g5PulseAt(t float32) float32 {
	k := float32(1 - math.Abs(float64(2*t-1))) // 0 → 1 → 0
	k = ui.CubicBezier(.4, 0, .6, 1)(k)
	return 1 - 0.5*k
}

// g5PaintPulse is Opacity(g5Pulse(e)) read as e paints (PaintLoop,
// PaintAlpha): e then fades again alone, without building the view. For a
// lone element: its children would fade one by one, not as a group.
func g5PaintPulse(e ui.Element) ui.Element {
	return g5PaintPulseBy(e, 1)
}

// g5PaintPulseBy is g5PaintPulse at scale times g5Pulse's opacity.
func g5PaintPulseBy(e ui.Element, scale float32) ui.Element {
	t := e.PaintLoop("pulse", 2*time.Second, ui.Linear)
	return e.PaintAlpha(func(p *ui.Painter) float32 { return scale * g5PulseAt(t(p)) })
}

// g5PaintBgPulse is Background(col.Alpha(scale*g5Pulse(e))) read as e
// paints: the background col, faded as it paints by what gives the alpha
// that Alpha rounds to.
func g5PaintBgPulse(e ui.Element, col ui.Color, scale float32) ui.Element {
	t := e.PaintLoop("pulse", 2*time.Second, ui.Linear)
	return paintBgAlpha(e, col, func(p *ui.Painter) float32 { return scale * g5PulseAt(t(p)) })
}

// paintBgAlpha paints e's background col faded as it paints by a (0–1),
// as Background(col.Alpha(a)) built at that frame would: Alpha rounds the
// alpha to a byte, and so does what PaintAlpha fades by here. For a lone
// element.
func paintBgAlpha(e ui.Element, col ui.Color, a func(p *ui.Painter) float32) ui.Element {
	return e.Background(col).PaintAlpha(func(p *ui.Painter) float32 {
		if col.A == 0 {
			return 0
		}
		return float32(col.Alpha(a(p)).A) / float32(col.A)
	})
}

// g5TextLink is the text-xs text-muted-foreground underline-offset-2
// hover:underline text button.
func g5TextLink(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c).Label(label).AlignSelf(ui.Start).Shrink(0)
	return b.Children(func() {
		tx := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		if b.Hovered() {
			tx.Underline()
		}
	})
}

// g5Input is Input: h-9 (29.25), px-3, rounded-md (the shell's 12px),
// border-input, shadow-xs, text-sm, placeholder muted-foreground/60, and
// focus-visible:border-ring ring-[3px] ring-ring/50 over
// transition-[color,box-shadow].
func g5Input(c *ui.Context, p *theme.Palette, v *string, placeholder string) ui.Element {
	in := ui.TextInputBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Height(swControlH).Padding(0, sgStep10).
		Radius(radiusMd).Border(1, p.Input).MinWidth(0)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// g5Textarea is Textarea: min-h-16, px-3 py-2, the Input's border, ring
// and shadow, placeholder muted-foreground.
func g5Textarea(c *ui.Context, p *theme.Palette, v *string, placeholder string, minH float32) ui.Element {
	if minH == 0 {
		minH = 52
	}
	if !x2TaInner { // x2_textarea.go: the resizer, field-sizing-content
		return x2TaGrip(c, p, minH, func() ui.Element { return g5Textarea(c, p, v, placeholder, minH).Lines(1, 1000) })
	}
	in := ui.TextAreaBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).MinHeight(minH).Padding(sgStep6, sgStep10).
		Radius(radiusMd).Border(1, p.Input)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

type g5ProgressKey struct{}

// g5Progress is Progress className="h-1.5": a rounded-full bg-secondary
// track of height h whose bg-primary indicator slides to pct percent
// (transition-all, 150ms), pulsing when pulse.
func g5Progress(c *ui.Context, p *theme.Palette, h, pct float32, pulse bool) ui.Element {
	pct = max(0, min(100, pct))
	track := ui.Box(c).Height(h).Radius(h / 2).Clip().Background(p.Secondary)
	return track.Children(func() {
		v := fadeValue(track, g5ProgressKey{}, pct, hoverDuration)
		bar := ui.Box(c).HeightPercent(100).WidthPercent(v).Background(p.Primary)
		if pulse {
			g5PaintPulse(bar)
		}
	})
}

// g5Confirm is window.confirm(msg): a native OK/Cancel message box over
// the Settings window, running fn on the UI thread after OK.
func (a *App) g5Confirm(msg string, fn func()) {
	win := a.sw.win
	go func() {
		r, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent: win, Type: mygo.MessageQuestion, Message: msg,
			Buttons: []string{"OK", "Cancel"}, CancelButton: 1,
		})
		if err == nil && r.Button == 0 {
			a.update(fn)
		}
	}()
}

// g5Poller is a setInterval fetch: each tick runs fetch off the UI
// thread and applies its result on it, while the page is drawn.
type g5Poller struct {
	busy bool
	last time.Time
	done bool // fetched at least once
}

// poll runs fetch now if it has not run for every, and wakes the window
// when the next one is due. fetch returns the apply step.
func (pl *g5Poller) poll(a *App, every time.Duration, fetch func() func()) {
	if pl.busy || (!pl.last.IsZero() && time.Since(pl.last) < every) || a.client == nil {
		return
	}
	pl.busy, pl.last = true, time.Now()
	go func() {
		apply := fetch()
		a.update(func() {
			pl.busy, pl.done = false, true
			if apply != nil {
				apply()
			}
		})
		time.AfterFunc(every, func() { a.update(func() {}) })
	}()
}

// kick makes the next poll run at once (fetchStatus() after an action).
func (pl *g5Poller) kick() { pl.last = time.Time{} }

// g5Dot is an inline-block h-2 w-2 rounded-full status dot.
func g5Dot(c *ui.Context, col ui.Color) ui.Element {
	return ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(col).Shrink(0)
}

// g5Tailwind colors the tabs use (Tailwind v4's oklch palette as sRGB).
var (
	g5Green500  = ui.Hex("#88b08d")
	g5Green600  = ui.Hex("#729675")
	g5Green400  = ui.Hex("#96c1a0")
	g5Yellow500 = ui.Hex("#c9b48b")
	g5Yellow600 = ui.Hex("#ae9371")
	g5Yellow400 = ui.Hex("#d6c499")
	g5Amber500  = ui.Hex("#cba887")
	g5Amber600  = ui.Hex("#b28a71")
	g5Gray50    = ui.Hex("#f9fafb")
	g5Gray800   = ui.Hex("#1e2939")
	g5Blue500   = ui.Hex("#7089b0")
	g5Purple500 = ui.Hex("#927eab")
	g5Orange500 = ui.Hex("#c0907b")
)

// g5Card is sCard with Card's own p-* overridden (the density keeps
// 1.25rem): the same surface.
func g5Card(c *ui.Context, p *theme.Palette, fn func()) ui.Element { return sCard(c, p, fn) }

// g5Alert is an AlertDialog's state: open, and the presence that keeps it
// built through its exit.
type g5Alert struct {
	open bool
	pres presence
	bg   presence
}

type g5AlertBgKey struct{}

// g5AlertDialog is AlertDialogContent with a Header (title, description)
// and a Footer (Cancel outline, Action primary): a 416-wide (max-w-lg)
// bg-background panel, p-6 gap-4, rounded-lg, border, shadow-lg, centered
// over a bg-black/50 overlay. The overlay fades over 150ms, the panel
// fades and zooms from 95% over its duration-200. Escape cancels; a press
// on the overlay does not (Radix AlertDialog). It reports the action.
func g5AlertDialog(c *ui.Context, p *theme.Palette, st *g5Alert, title, desc, cancel, action string) bool {
	open := st.open
	if !st.pres.shown(open) {
		return false
	}
	st.bg.shown(open)
	acted := false
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		bg := ui.Box(c.Key("g5-alert-bg")).Absolute().Left(0).Top(0).Size(ww, wh).Background(lightScrim(ui.RGBA(0, 0, 0, 0.5)))
		bg.Opacity(st.bg.progress(bg, open, dialogDuration, cssEaseOut)) // magpie's veil
		const w = 416
		panel := ui.Column(c.Key("g5-alert")).Absolute().Width(w).Left((ww-w)/2).Padding(sgDialogPad).Gap(sgStep12).
			Radius(8.125).Background(p.Background).Border(1, p.Border).
			Shadow(n1DlgShadow(p.Dark))
		// top-[50%] translate-y-[-50%]: centered on its own height.
		h := panel.Bounds().H
		if h == 0 {
			h = 145
		}
		panel.Top((wh - h) / 2)
		st.pres.progress(panel, open, dialogDuration, cssEaseOut)
		st.pres.dialogPanel(panel, open)
		panel.Children(func() {
			ui.Column(c).Gap(sgStep6).Children(func() {
				ui.Text(c, title).FontSize(14.625).FontWeight(600).LineHeight(22.75 / 14.625).TextColor(p.Foreground)
				ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
			ui.Row(c).Justify(ui.End).Gap(sgStep6).Children(func() {
				if g5DialogButton(c.Key("cancel"), p, false, cancel).Clicked() && open {
					st.open = false
				}
				if g5DialogButton(c.Key("action"), p, true, action).Clicked() && open {
					st.open, acted = false, true
				}
			})
		})
		if open && panel.OverlayShortcut(0, ui.KeyEscape) {
			st.open = false
		}
	})
	return acted
}

// g5DialogButton is a dialog footer's outline or primary button (mgBtn).
func g5DialogButton(c *ui.Context, p *theme.Palette, primary bool, label string) ui.Element {
	v := btnOutline
	if primary {
		v = btnPrimary
	}
	return mgBtn(c, p, btnOpt{V: v, Label: label})
}
