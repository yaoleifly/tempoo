package app

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// shadcn pieces the Agents, Channels, Projects and Chat sections share
// beyond settings_kit.go: Input, NumberField, Slider, RadioGroupItem,
// Badge and the Dialog shell, at the Settings window's geometry.

type g2RingKey struct{}

// g2Input is Input: h-9 (29.25), px-3 py-1, 12px corners, border-input,
// shadow-xs, text-sm, placeholder muted-foreground/60, and on focus
// border-ring with a 3px ring/50 (transition-[color,box-shadow] 150ms).
// limit > 0 is maxLength.
func g2Input(c *ui.Context, p *theme.Palette, value *string, placeholder string, limit int) ui.Element {
	in := ui.TextInputBase(c, value).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Height(swControlH).Padding(sgStep4, sgStep10).
		Radius(radiusMd).Border(1, p.Input)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	} else {
		in.Background(ui.Transparent)
	}
	g2FocusRing(in, p, in.Focused())
	if limit > 0 && len([]rune(*value)) > limit {
		*value = string([]rune(*value)[:limit])
	}
	return in
}

// g2FocusRing is focus-visible:border-ring focus-visible:ring-[3px]
// Magpie's accent edge and 3px 22% accent ring, fading in 150ms.
func g2FocusRing(e ui.Element, p *theme.Palette, focused bool) {
	g2FocusRingAt(e, p, focused, false)
}

func g2FocusRingAt(e ui.Element, p *theme.Palette, focused, outer bool) {
	v := float32(0)
	if focused {
		v = 1
		e.BorderColor(p.Ring)
	}
	v = fadeValue(e, g2RingKey{}, v, hoverDuration)
	if v > 0 {
		// index.css: text controls draw the ring inside the border
		// (--tw-ring-inset); other controls keep it outside.
		if outer {
			e.Shadow(0, 0, 0, 3, p.Ring.Alpha(0.22*v))
		} else {
			e.InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.22*v))
		}
	}
	if outer { // mp_settings.go: a text control's border snaps (transition-[color,box-shadow])
		e.Transition(colorFade(hoverDuration))
	}
}

// g2NumState is NumberField's local draft.
type g2NumState struct {
	draft   string
	focused bool
	inited  bool
}

// g2NumberField is NumberField: the text is a draft applied live only
// once it is a whole number in [lo, hi]; on blur or Enter it is clamped,
// or reverted when empty. It returns the field, a new value and whether
// there is one.
func g2NumberField(s *settingsWindow, c *ui.Context, p *theme.Palette, key string, value, lo, hi int) (in ui.Element, out int, changed bool) {
	st := pageState[map[string]*g2NumState](s, "g2-num")
	if *st == nil {
		*st = map[string]*g2NumState{}
	}
	ns := (*st)[key]
	if ns == nil {
		ns = &g2NumState{}
		(*st)[key] = ns
	}
	shown := strconv.Itoa(value)
	if !ns.focused || !ns.inited {
		ns.draft, ns.inited = shown, true
	}
	parse := func(s string) (int, bool) {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		// parseInt: the leading digits.
		end := 0
		for end < len(s) && (s[end] >= '0' && s[end] <= '9' || end == 0 && (s[end] == '-' || s[end] == '+')) {
			end++
		}
		n, err := strconv.Atoi(s[:end])
		return n, err == nil
	}
	in = g2Input(c.Key("num-"+key), p, &ns.draft, "", 0)
	out = value
	if in.Changed() {
		if n, ok := parse(ns.draft); ok && n >= lo && n <= hi && n != value {
			out, changed = n, true
		}
	}
	if n, ok := x2NumStepped(in, float64(lo), float64(hi), nil); ok && int(n) != value { // x2_numstep.go: ArrowUp/Down
		out, changed = int(n), true
	}
	focused := in.Focused()
	commit := func() {
		n, ok := parse(ns.draft)
		if !ok {
			ns.draft = shown
			return
		}
		n = min(hi, max(lo, n))
		ns.draft = strconv.Itoa(n)
		if n != value {
			out, changed = n, true
		}
	}
	if in.Submitted() || (ns.focused && !focused) {
		commit()
	}
	ns.focused = focused
	return in, out, changed
}

// g2DecimalField is g2NumberField for an amount with cents (a cost cap in
// USD): the draft applies live once it is a number in [lo, hi]; blur or
// Enter rounds it to cents and clamps it, or reverts it when empty.
func g2DecimalField(s *settingsWindow, c *ui.Context, p *theme.Palette, key string, value, lo, hi float64) (in ui.Element, out float64, changed bool) {
	st := pageState[map[string]*g2NumState](s, "g2-dec")
	if *st == nil {
		*st = map[string]*g2NumState{}
	}
	ns := (*st)[key]
	if ns == nil {
		ns = &g2NumState{}
		(*st)[key] = ns
	}
	cents := func(v float64) float64 { return math.Round(v*100) / 100 }
	shown := g2Num(cents(value))
	if !ns.focused || !ns.inited {
		ns.draft, ns.inited = shown, true
	}
	parse := func(t string) (float64, bool) {
		t = strings.TrimPrefix(strings.TrimSpace(t), "$")
		n, err := strconv.ParseFloat(t, 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	in = g2Input(c.Key("dec-"+key), p, &ns.draft, "", 0)
	out = value
	if in.Changed() {
		if n, ok := parse(ns.draft); ok && n >= lo && n <= hi && cents(n) != cents(value) {
			out, changed = cents(n), true
		}
	}
	focused := in.Focused()
	if in.Submitted() || (ns.focused && !focused) {
		n, ok := parse(ns.draft)
		if !ok {
			ns.draft = shown
		} else {
			n = cents(min(hi, max(lo, n)))
			ns.draft = g2Num(n)
			if n != cents(value) {
				out, changed = n, true
			}
		}
	}
	ns.focused = focused
	return in, out, changed
}

type g2ThumbRingKey struct{}

// g2Slider is the shadcn Slider (Radix): a 4.875 bg-muted track, its
// bg-primary range, and a 13px bg-background border-primary thumb kept in
// bounds as Radix does (its centre moves from +6.5 at the minimum to
// -6.5 at the maximum), hover:ring-4 ring/50. It returns the new value
// and whether it changed.
func g2Slider(c *ui.Context, p *theme.Palette, value, lo, hi, step float64) (float64, bool) {
	if w3On() {
		return z6rSlider(c, value, lo, hi, step, "") // z6: the retro slider (z6r_slider.go)
	}
	v := value
	out, changed := value, false
	ui.Box(c).Height(4.875).FillWidth().Children(func() {
		s := ui.SliderBase(c, &v, lo, hi).Step(step).Absolute().Left(0).Right(0).Top(-4.0625).Height(13)
		w := s.Bounds().W
		pct := float32(0)
		if hi > lo {
			pct = float32((min(hi, max(lo, v)) - lo) / (hi - lo))
		}
		cx := pct*w + 6.5*(1-2*pct)
		px, py, over := s.PointerPosition()
		hov := over && px >= cx-6.5 && px <= cx+6.5 && py >= 0 && py <= 13
		ring := float32(0)
		if hov || s.FocusVisible() || s.Dragging() {
			ring = 1
		}
		ring = fadeValue(s, g2ThumbRingKey{}, ring, hoverDuration)
		s.Children(func() {
			ui.Box(c).Absolute().Left(0).Right(0).Top(4.0625).Height(4.875).Radius(2.4375).Clip().Background(p.Muted).Children(func() {
				ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(pct * w).Background(p.Primary)
			})
			th := ui.Box(c).Absolute().Left(cx-6.5).Top(0).Size(13, 13).Radius(6.5).Border(1, p.Primary).Background(p.Background).
				Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
			if ring > 0 {
				th.Shadow(0, 0, 0, 4, p.Ring.Alpha(0.5*ring))
			}
		})
		if s.Changed() {
			// Radix rounds to the step's precision.
			if step > 0 {
				d := 0
				if i := strings.IndexByte(strconv.FormatFloat(step, 'f', -1, 64), '.'); i >= 0 {
					d = len(strconv.FormatFloat(step, 'f', -1, 64)) - i - 1
				}
				m := math.Pow(10, float64(d))
				v = math.Round(lo*m+math.Round((v-lo)/step)*step*m) / m
			}
			if v != value {
				out, changed = v, true
			}
		}
	})
	return out, changed
}

// g2Num is String(n) for a JS number.
func g2Num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// g2RadioDot is RadioGroupItem: a 13px rounded-full border-input
// shadow-xs circle holding the 6.5px fill-primary dot when on.
func g2RadioDot(c *ui.Context, p *theme.Palette, on, focus bool) ui.Element {
	d := ui.Box(c).Size(13, 13).Radius(6.5).Border(1, p.Input).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
	if p.Dark {
		d.Background(p.Input.Alpha(0.3))
	}
	g2FocusRingAt(d, p, focus, true)
	return d.Children(func() {
		if on {
			// lucide Circle (r 10, stroke 2) at size-2: 22/24 of 6.5.
			ui.Box(c).Size(5.96, 5.96).Radius(2.98).Background(p.Primary)
		}
	})
}

// ---- Dialog ----

// g2Dialog is ui/dialog.tsx's DialogContent: a bg-black/30 backdrop
// blurred 3px over the window, and a centred w-full max-w-md (or maxW)
// mx-4 rounded-xl shadow-2xl white panel with a gray-200/60 border,
// fading in and zooming from 95% in 200ms (transition-all duration-200).
// It is built while open and for the 200ms after.
type g2Dialog struct {
	open bool
	id   string // keeps two dialogs' overlay elements apart
	pres presence
}

type g2DialogKey struct{}

// show builds the dialog; fn builds the panel's content. It reports
// whether the dialog was dismissed (Escape or a backdrop click).
func (d *g2Dialog) show(c *ui.Context, p *theme.Palette, maxW float32, fn func()) bool {
	shown := d.pres.shown(d.open)
	if !shown {
		return false
	}
	open := d.open
	dismissed := false
	ui.Overlay(c, func() {
		back := ui.ButtonBase(c.Key("g2-dialog-back" + d.id)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Label("Close").Modal()
		if !open {
			back.PassThrough()
		}
		v := d.pres.progress(back, open, dialogDuration, cssEaseOut)
		dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: bg-black/30 backdrop-blur-[3px]
		back.Center()
		if open && (back.Clicked() || back.OverlayShortcut(0, ui.KeyEscape)) {
			dismissed = true
		}
		back.Children(func() {
			panel := ui.Column(c.Key("g2-dialog"+d.id)).Role(ui.RoleDialog).FillWidth().MaxWidth(maxW).Margin(0, sgStep12).MaxHeightPercent(90).
				Radius(swCardRadius).Clip()
			if p.Dark {
				panel.Background(ui.Hex("#262626")).Border(1, ui.Hex("#404040").Alpha(0.5)).
					Shadow(n1DlgShadow(p.Dark))
			} else {
				panel.Background(ui.Hex("#ffffff")).Border(1, ui.Hex("#e5e7eb").Alpha(0.6)).
					Shadow(n1DlgShadow(p.Dark))
			}
			d.pres.dialogPanel(panel, open)
			// Presses on the panel stay in it.
			panel.Children(fn)
		})
	})
	if dismissed {
		d.open = false
	}
	return dismissed
}

// g2DialogHeader is DialogHeader + DialogTitle (+ DialogDescription):
// px-5 pt-5 pb-3, space-y-1.5, a text-base font-medium leading-none
// gray-700 title over a text-sm gray-500 description.
func g2DialogHeader(c *ui.Context, p *theme.Palette, title, desc string) {
	ui.Column(c).Padding(sgStep16, sgStep16, sgStep10, sgStep16).Gap(sgStep4).Shrink(0).Children(func() {
		sDlgTitle(c, p, title)
		if desc != "" {
			ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		}
	})
}

// g2DialogFooter is DialogFooter: sm:flex-row sm:justify-end
// sm:space-x-2 px-5 pb-5 pt-3.
func g2DialogFooter(c *ui.Context, fn func()) {
	ui.Row(c).Padding(sgStep10, sgStep16, sgStep16, sgStep16).Gap(sgStep6).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(fn)
}

// g2Spinner is a 13px (or size) Loader2 animate-spin.
func g2Spinner(c *ui.Context, e ui.Element, size float32, fg ui.Color) {
	ui.Icon(c, siLoaderCircle).Size(size, size).Shrink(0).TextColor(fg).SpinningOf(e, "spin", time.Second)
}
