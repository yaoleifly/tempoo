package app

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The pieces the imageGen / rtkSavings / prompts / memory / activity tabs
// share beyond settings_kit.go: the custom ui/dialog.tsx Dialog, shadcn's
// Input and Textarea, and the Button variants settings_kit lacks.

// ---- Dialog (src/components/ui/dialog.tsx) ----

// g3DialogW is w-full max-w-md (28rem at the 13px root).
const g3DialogW = 364

type g3DialogKey struct{}

// g3Dialog is DialogContent: a portaled fixed layer, a bg-black/30
// backdrop-blur-[3px] backdrop that closes on click, and a centered
// max-w-md rounded-xl shadow-2xl panel, both fading (and the panel
// zooming from 95%) over transition-all duration-200; the exit plays the
// same 200ms before the layer unmounts. Escape closes it.
func g3Dialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onClose func(), fn func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			// pointer-events-none while it leaves: the app underneath is live.
			root.Modal()
		} else {
			root.PassThrough()
		}
		v := pres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			if open && back.Clicked() {
				onClose()
			}
			w := min(float32(g3DialogW), ww-26)
			bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#1e2939"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.25)
			if p.Dark {
				bg, fg, edge = ui.Hex("#262626"), ui.Hex("#f3f4f6"), ui.Hex("#404040").Alpha(0.5)
				shadow = ui.RGBA(0, 0, 0, 0.3)
			}
			// Centered as flex items-center justify-center centers it, from
			// the height it laid out at last frame (positioned, so it paints
			// over the positioned backdrop).
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).MaxHeight(wh*0.9).Radius(radiusXl).Border(1, edge).Background(bg).
				TextColor(fg).Shadow(n1DlgShadow(p.Dark, shadow)).TransformOrigin(0.5, 0.5).Clip()
			pres.dialogPanel(panel, open)
			panel.Children(fn)
		})
	})
}

// g3DialogFg is the panel's text-gray-800 (dark:text-gray-100).
func g3DialogFg(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#f3f4f6")
	}
	return ui.Hex("#1e2939")
}

// g3DialogHeader is a dialog's title over its body.
func g3DialogHeader(c *ui.Context, p *theme.Palette, title string) {
	ui.Column(c).Padding(sgStep16, sgStep16, sgStep10, sgStep16).Shrink(0).Children(func() {
		sDlgTitle(c, p, title)
	})
}

// g3DialogFooter is DialogFooter: sm:flex-row sm:justify-end sm:space-x-2
// px-5 pb-5 pt-3.
func g3DialogFooter(c *ui.Context, fn func()) {
	ui.Row(c).Padding(sgStep10, sgStep16, sgStep16, sgStep16).Justify(ui.End).Gap(sgStep6).Shrink(0).Children(fn)
}

// ---- Buttons ----

// g3Button is a dialog's default-size button: the quiet fill (Cancel), or
// the destructive fill. Drawn by mgBtn, like every text button.
func g3Button(c *ui.Context, p *theme.Palette, destructive bool, label string, disabled bool) ui.Element {
	v := btnOutline
	if destructive {
		v = btnDestructive
	}
	return mgBtn(c, p, btnOpt{V: v, Label: label, Disabled: disabled})
}

// g3SmallIconButton is a small button holding an icon then a label:
// primary, else the secondary fill.
func g3SmallIconButton(c *ui.Context, p *theme.Palette, primary bool, icon *ui.SVG, iconSize float32, label string, disabled bool) ui.Element {
	v := btnOutline
	if primary {
		v = btnPrimary
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Icon: icon, Label: label, Disabled: disabled})
}

// g3GhostIcon is Button variant="ghost" size="sm" className="h-8 w-8 p-0"
// holding one icon: fg, and on hover hoverFg over hoverBg (ghost's
// muted/50 unless the call overrides it).
func g3GhostIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, iconSize float32, label string, fg, hoverFg, hoverBg ui.Color) ui.Element {
	b := ui.ButtonBase(c).Size(26, 26).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	col := fg
	if b.Hovered() {
		b.Background(hoverBg)
		col = hoverFg
	}
	col = fadeColor(b, fgKey{}, col, hoverDuration)
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() { ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(col) })
}

// ---- Input / Textarea ----

// g3Field styles a shadcn Input or Textarea: border-input rounded-md
// shadow-xs, focus-visible:border-ring ring-[3px] ring-ring/50,
// dark:bg-input/30, md:text-sm.
func g3Field(e ui.Element, p *theme.Palette, placeholder string) ui.Element {
	border := p.Input
	e.Radius(radiusMd).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).
		FontSize(textSm).LineHeight(lhSm)
	if e.Focused() {
		border = p.Ring
		// p3: index.css draws text controls' focus ring inset
		// (--tw-ring-inset), inside the border.
	}
	mpRing(e, p, e.Focused()) // mp_settings.go: the border snaps, the ring fades
	bg := ui.Transparent
	if p.Dark {
		bg = p.Input.Alpha(0.3)
	}
	return e.Background(bg).Border(1, border)
}

// g3Input is Input: h-9 (29.25) px-3 py-1.
func g3Input(c *ui.Context, p *theme.Palette, value *string, placeholder string) ui.Element {
	in := ui.TextInputBase(c, value).Height(swControlH).Padding(0, sgStep10)
	polDenInput(in, swControlH)
	return g3Field(in, p, placeholder)
}

// g3Textarea is Textarea: field-sizing-content min-h-16 px-3 py-2, as
// tall as its text.
func g3Textarea(c *ui.Context, p *theme.Palette, value *string, placeholder string, maxLines int) ui.Element {
	if !x2TaInner { // x2_textarea.go: the resizer; 0 lines: as tall as its text
		return x2TaGrip(c, p, 52, func() ui.Element { return g3Textarea(c, p, value, placeholder, x2TaLines(maxLines)) })
	}
	ta := ui.TextAreaBase(c, value).Lines(1, maxLines).MinHeight(52).Padding(sgStep6, sgStep10)
	return g3Field(ta, p, placeholder)
}

type g3MountKey struct{}

// g3Mounted reports whether e is new this frame, as a React mount: the
// page it roots was just entered (useSWR revalidates then).
func g3Mounted(e ui.Element) bool {
	m := false
	ui.Local(e, g3MountKey{}, func() bool { m = true; return true })
	return m
}

// ---- AlertDialog (src/components/ui/alert-dialog.tsx) ----

// g3AlertW is w-full max-w-lg (32rem).
const g3AlertW = 416

type g3OverlayKey struct{}

// g3AlertDialog is AlertDialogContent: a bg-black/50 overlay fading in and
// out over tw-animate-css's 150ms, and a centered max-w-lg p-6 gap-4
// bg-background border shadow-lg rounded-lg panel fading and zooming from
// 95% over duration-200, both along CSS's ease. Escape cancels; the overlay
// does not (Radix AlertDialog ignores outside clicks). header holds the
// title and description, footer the buttons.
func g3AlertDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onCancel func(), title, desc string, footer func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		pres.progress(root, open, dialogDuration, cssEaseOut)
		target := float32(0)
		if open {
			target = 1
		}
		if pres.entering {
			root.Jump(g3OverlayKey{}, 0)
		}
		ov := root.AnimateWith(g3OverlayKey{}, target, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onCancel()
		}
		root.Children(func() {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, 0.5*ov))
			w := min(float32(g3AlertW), ww)
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).SnapLifted(h/2).Width(w).Padding(sgDialogPad).Gap(sgStep12).Radius(8.125).
				Border(1, p.Border).Background(p.Background).
				Shadow(n1DlgShadow(p.Dark)).
				TransformOrigin(0.5, 0.5)
			pres.dialogPanel(panel, open)
			panel.Children(func() {
				ui.Column(c).Gap(sgStep6).Children(func() {
					ui.Text(c, title).FontSize(swTitleSize).FontWeight(600).LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
					ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
				ui.Row(c).Justify(ui.End).Gap(sgStep6).Children(footer)
			})
		})
	})
}

// g3AlertButton is AlertDialogCancel (the secondary fill) or a
// destructive AlertDialogAction (the destructive fill), drawn by mgBtn.
func g3AlertButton(c *ui.Context, p *theme.Palette, destructive bool, label string) ui.Element {
	v := btnOutline
	if destructive {
		v = btnDestructive
	}
	return mgBtn(c, p, btnOpt{V: v, Label: label})
}

// g3OutlineLook paints Button variant="outline": border, shadow-xs,
// hover:bg-accent; destructive is the dialogs' "border border-destructive
// bg-transparent text-destructive hover:bg-destructive hover:text-white".
func g3OutlineLook(b ui.Element, p *theme.Palette, destructive, disabled bool) {
	hovered := b.Hovered() && !disabled
	b.Transition(colorFade(hoverDuration))
	switch {
	case destructive:
		b.Border(1, p.Destructive)
		if hovered {
			b.Background(p.Destructive)
		}
	case p.Dark:
		bg := p.Input.Alpha(0.3)
		if hovered {
			bg = p.Input.Alpha(0.5)
		}
		b.Background(bg).Border(1, p.Input)
	default:
		b.Border(1, p.Border)
		if hovered {
			b.Background(hoverFill(p))
		}
	}
}

// g3OutlineFg is the outline button's text color, fading with its hover.
func g3OutlineFg(b ui.Element, p *theme.Palette, destructive, disabled bool) ui.Color {
	fg := p.Foreground
	if destructive {
		fg = p.Destructive
		if b.Hovered() && !disabled {
			fg = ui.Hex("#ffffff")
		}
	}
	return fadeColor(b, fgKey{}, fg, hoverDuration)
}

// ---- Inputs inside the settings shell ----

// g3ShellInput is Input inside .settings-shell, whose rounded-md is 12px.
func g3ShellInput(c *ui.Context, p *theme.Palette, value *string, placeholder string) ui.Element {
	return g3Input(c, p, value, placeholder).Radius(swCardRadius)
}

// g3NumDraft is NumberField's local draft (src/components/ui/number-field.tsx).
type g3NumDraft struct {
	text    string
	focused bool
	step    float64   // the step attribute; 0 is 1 (fa2_numstep.go)
	typedAt time.Time // the last key typed, while its value waits to apply
}

// g3NumSettle is how long a typed number waits before it applies, unless
// Enter or leaving the field applies it first: typing 30 never saves 3 on
// its way (T3Code #36303).
const g3NumSettle = 700 * time.Millisecond

// g3NumberInputStyled is g3NumberInput whose input style also restyles
// (a className such as "w-24 text-right").
func g3NumberInputStyled(c *ui.Context, p *theme.Palette, d *g3NumDraft, value, lo, hi float64, integer, disabled bool, style func(ui.Element)) (float64, bool) {
	if !d.focused {
		d.text = g3FormatNum(value)
	}
	in := g3ShellInput(c, p, &d.text, "").Disabled(disabled)
	if style != nil {
		style(in)
	}
	focused := in.Focused()
	parse := func(s string) (float64, bool) {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		if integer {
			// parseInt: the leading integer, "12.7" is 12.
			end := 0
			for end < len(s) && (s[end] >= '0' && s[end] <= '9' || end == 0 && (s[end] == '-' || s[end] == '+')) {
				end++
			}
			n, err := strconv.Atoi(s[:end])
			return float64(n), err == nil
		}
		n, err := strconv.ParseFloat(s, 64)
		return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
	}
	next, changed := value, false
	if in.Changed() {
		d.typedAt = c.Now()
		time.AfterFunc(g3NumSettle, c.Invalidate)
	}
	if !d.typedAt.IsZero() && c.Now().Sub(d.typedAt) >= g3NumSettle {
		d.typedAt = time.Time{}
		if n, ok := parse(d.text); ok && n >= lo && n <= hi && n != value {
			next, changed = n, true
		}
	}
	if n, ok := fa2NumStepped(in, lo, hi, d.step, nil); ok && n != value { // fa2_numstep.go: ArrowUp/Down
		next, changed = n, true
	}
	commit := in.Submitted() || (d.focused && !focused)
	d.focused = focused
	if commit {
		d.typedAt = time.Time{}
		n, ok := parse(d.text)
		if !ok {
			d.text = g3FormatNum(next)
		} else {
			n = math.Min(hi, math.Max(lo, n))
			d.text = g3FormatNum(n)
			if n != next {
				next, changed = n, true
			}
		}
	}
	return next, changed
}

// g3FormatNum is JavaScript's String(n).
func g3FormatNum(n float64) string {
	return strconv.FormatFloat(n, 'f', -1, 64)
}
