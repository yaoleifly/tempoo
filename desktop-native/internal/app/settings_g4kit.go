package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// g4T is i18n.T.
var g4T = i18n.T

// Widgets the Computer Use, Appshots, MCP, Skills, Plugins and Hooks
// sections share beyond settings_kit.go: Button with an icon and its
// sm/ghost/destructive-outline variants, Badge, Input, PathChip, the
// custom Dialog (src/components/ui/dialog.tsx) and the Radix AlertDialog,
// all at the Settings window's density.

// ---- text ----

// g4Text is a span of text at size/line height lh (in DIPs), weight w.
func g4Text(c *ui.Context, s string, size, lh float32, w int, fg ui.Color) ui.Element {
	t := ui.Text(c, s).FontSize(size).LineHeight(lh / size).TextColor(fg)
	if w != 0 && w != 400 {
		t.FontWeight(w)
	}
	return t
}

// g4Sm is text-sm, g4Xs text-xs.
func g4Sm(c *ui.Context, s string, fg ui.Color) ui.Element { return g4Text(c, s, textSm, 16.25, 0, fg) }
func g4Xs(c *ui.Context, s string, fg ui.Color) ui.Element { return g4Text(c, s, textXs, 13, 0, fg) }

// g4Spin turns an icon once a second, animate-spin.
func g4Spin(e ui.Element, icon ui.Element) ui.Element {
	return icon.SpinningOf(e, "g4spin", time.Second)
}

// g4Green is Tailwind v4's green-500, g4Amber600 its amber-600.
var ()

// ---- Button ----

type g4BtnV int

const (
	g4Outline g4BtnV = iota
	g4Primary
	g4Ghost
	g4Danger // outline in text-destructive, filled on hover (CLAUDE.md)
	g4LinkBtn
)

// g4B describes a Button: variant, size sm (h-8 → 26) or default
// (h-9 → 29.25), an optional leading icon of iconSize with gap (the icon's
// mr-* plus the button's gap), and label.
type g4B struct {
	v        g4BtnV
	sm       bool
	icon     *ui.SVG
	iconSize float32
	gap      float32 // icon to label; 0 = the size's gap
	spin     bool
	label    string
	tip      string
	disabled bool
	h, px    float32 // overrides
	fs       float32 // label size; 0 = text-sm
	fg       ui.Color
	iconOnly bool
}

type g4BtnFgKey struct{}

// g4Btn builds the button and returns it (Clicked reports a press). Every
// variant but the link is an mgBtn, so it shares one shape with every
// other button: h ≤26.5 or sm is the small size, iconOnly the square icon
// button with tip as its tooltip, and an fg of text-destructive the
// danger button. The other geometry fields only shape the link.
func g4Btn(c *ui.Context, p *theme.Palette, o g4B) ui.Element {
	if o.v == g4LinkBtn {
		return g4LinkButton(c, p, o)
	}
	v := btnOutline
	switch o.v {
	case g4Primary:
		v = btnPrimary
	case g4Ghost:
		v = btnGhost
	case g4Danger:
		v = btnDanger
	}
	if o.fg == p.Destructive && v != btnPrimary {
		v = btnDanger
	}
	sm := o.sm
	if o.h != 0 {
		sm = o.h <= 26.5
	}
	lbl, iconOnly := o.label, o.iconOnly || o.label == ""
	if iconOnly {
		lbl = o.tip
	}
	b := mgBtn(c, p, btnOpt{V: v, Sm: sm, Icon: o.icon, Spin: o.spin, Label: lbl, Disabled: o.disabled, IconOnly: iconOnly}).Shrink(0)
	if o.tip != "" && !iconOnly {
		b.Tooltip(o.tip)
	}
	return b
}

// g4LinkButton is variant="link": primary text, underlined on hover.
func g4LinkButton(c *ui.Context, p *theme.Palette, o g4B) ui.Element {
	h, px := float32(swControlH), float32(sgButtonX)
	if o.sm {
		h, px = 26, sgButtonSmX
	}
	if o.h != 0 {
		h = o.h
	}
	if o.px != 0 {
		px = o.px
	}
	gap := o.gap
	if gap == 0 {
		gap = sgIconX
	}
	is := o.iconSize
	if is == 0 {
		is = 13
	}
	lbl := o.label
	if lbl == "" {
		lbl = o.tip
	}
	b := ui.ButtonBase(c).Height(h).Padding(0, px).Justify(ui.Center).AlignItems(ui.Center).Gap(gap).
		Label(lbl).Disabled(o.disabled).Shrink(0)
	if o.tip != "" {
		b.Tooltip(o.tip)
	}
	hovered := b.Hovered() && !o.disabled
	fg := p.Primary
	if o.fg != (ui.Color{}) {
		fg = o.fg
	}
	fs := o.fs
	if fs == 0 {
		fs = textSm
	}
	return b.Children(func() {
		if o.icon != nil {
			ic := ui.Icon(c, o.icon).Size(is, is).TextColor(fg).Shrink(0)
			if o.spin {
				g4Spin(b, ic)
			}
		}
		if !o.iconOnly && o.label != "" {
			t := ui.Text(c, o.label).FontSize(fs).FontWeight(500).LineHeight(lhSm * textSm / fs).TextColor(fg).MaxLines(1)
			if hovered {
				t.Underline()
			}
		}
	})
}

// ---- Input ----

// g4Input is Input: h-9 (29.25 at the density), rounded, border-input,
// px-3 py-1, text-sm, shadow-xs, placeholder muted-foreground/60, the
// focus ring 3px ring/50.
func g4Input(c *ui.Context, p *theme.Palette, v *string, placeholder string) ui.Element {
	in := ui.TextInputBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Height(swControlH).Radius(radiusMd).
		Border(1, p.Input).Padding(sgStep4, sgStep10)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// g4Area is Textarea: min-h-16 px-3 py-2.
func g4Area(c *ui.Context, p *theme.Palette, v *string, placeholder string) ui.Element {
	in := ui.TextAreaBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).MinHeight(52).Radius(radiusMd).
		Border(1, p.Input).Padding(sgStep6, sgStep10)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
	return in
}

// ---- PathChip ----

// g4ElideStart returns s cut at its start with "…" to fit w at text
// size, as PathChip's dir=rtl truncate shows it.
func g4ElideStart(c *ui.Context, s, font string, size, w float32) (string, bool) {
	sp := func(t string) float32 {
		tw, _ := c.MeasureText(0, ui.Span{Text: t, Font: font, Size: size})
		return tw
	}
	if w <= 0 || sp(s) <= w {
		return s, false
	}
	r := []rune(s)
	lo, hi := 0, len(r)
	for lo < hi {
		mid := (lo + hi) / 2
		if sp("…"+string(r[mid:])) <= w {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return "…" + string(r[lo:]), true
}

// g4PathChip is PathChip: a code chip (text-xs bg-muted px-1.5 py-0.5
// rounded-sm) holding a path on one line, its start elided when it does
// not fit maxW, the full path in a tooltip then.
func g4PathChip(c *ui.Context, p *theme.Palette, path string, maxW float32) ui.Element {
	inner := maxW - 9.75
	shown, cut := g4ElideStart(c, path, theme.FontMono, textXs, inner)
	b := ui.Box(c).Padding(sgStep2, sgStep4).Radius(3.25).Background(p.Muted).MaxWidth(maxW).Shrink(1).MinWidth(0)
	if cut {
		// truncate fills max-w; dir=rtl puts the text at the end.
		b.Width(maxW).Tooltip(path)
	}
	return b.Children(func() {
		t := g4Text(c, shown, textXs, 13, 0, p.Foreground).Font(theme.FontMono).MaxLines(1)
		if cut {
			t.FillWidth().TextAlign(ui.End)
		}
	})
}

// ---- dialogs ----

// g4Dlg is a dialog's open state and its enter/exit.
type g4Dlg struct {
	open bool
	pres presence
	w    float32 // panel width (max-w-*); 0 = the alert's or dialog's default
	maxH float32 // panel max-height as a share of the window (max-h-[80vh]); 0 = none
}

type g4OverlayKey struct{}

// g4Modal shows a dialog over the Settings window while d.open, built
// while it plays its exit too. alert is the Radix AlertDialog (bg-black/50
// overlay fading in tw-animate-css's 150ms, content fade + zoom-95 in
// 200ms, Escape closes); otherwise the custom Dialog (bg-black/30 overlay,
// transition-all duration-200 opacity + scale-95, a backdrop click or
// Escape closes). It reports whether the dialog closed this frame.
func (a *App) g4Modal(c *ui.Context, p *theme.Palette, id string, d *g4Dlg, alert bool, build func(panel ui.Element)) {
	shown := d.pres.shown(d.open)
	// The Settings window closes on Escape unless a popup is up: a
	// dialog counts as one.
	a.sw.selState("g4dlg-" + id).open = shown
	if !shown {
		return
	}
	open := d.open
	ui.Overlay(c.Key("g4dlg-"+id), func() {
		back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().Modal()
		if open && back.OverlayShortcut(0, ui.KeyEscape) {
			d.open = false
		}
		back.Children(func() {
			shade := ui.ButtonBase(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Label("Close")
			// Absolute children paint above in-flow ones, so the panel sits in
			// an absolute layer after the shade, not in flow under it.
			layer := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center()
			layer.Children(func() {
				ww, wh := c.Size()
				panel := ui.Column(c)
				switch {
				case d.w != 0:
					panel.Width(min(ww-2*13, d.w))
				case alert:
					panel.Width(min(ww-2*13, 32*13)) // max-w-lg
				default:
					panel.Width(min(ww-2*13, 28*13)) // max-w-md mx-4
				}
				if d.maxH != 0 {
					panel.MaxHeight(wh * d.maxH)
				}
				var v, ov float32
				if alert {
					v = d.pres.progress(panel, open, dialogDuration, cssEaseOut)
					if d.pres.entering {
						panel.Jump(g4OverlayKey{}, 0)
					}
					t := float32(0)
					if open {
						t = 1
					}
					ov = panel.AnimateWith(g4OverlayKey{}, t, radixDuration, cssEase)
					shade.Background(ui.RGBA(0, 0, 0, 0.5*ov))
				} else {
					v = d.pres.progress(panel, open, dialogDuration, cssEaseOut)
					// bg-black/30 backdrop-blur-[3px] over the whole window
					// (sidebar and header too). Frosted once settled, as the
					// other settings dialogs (frost) do; a plain fade before.
					dnFrostFade(shade, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go
					if shade.Clicked() && open {
						d.open = false
					}
				}
				d.pres.dialogPanel(panel, open)
				if alert {
					panel.Padding(sgDialogPad).Gap(sgStep12).Radius(swCardRadius).Border(1, p.Border).Background(p.Background).
						Shadow(n1DlgShadow(p.Dark))
				} else {
					bg, bd := ui.Hex("#ffffff"), ui.RGB(229, 231, 235).Alpha(0.6)
					if p.Dark {
						bg, bd = ui.RGB(38, 38, 38), ui.RGB(64, 64, 64).Alpha(0.5)
					}
					panel.Radius(swCardRadius).Border(1, bd).Background(bg).Clip().
						Shadow(n1DlgShadow(p.Dark))
				}
				panel.Children(func() { build(panel) })
			})
		})
	})
}

// g4AlertHeader is AlertDialogHeader: the text-lg font-semibold title over
// the text-sm muted description, space-y-2.
func g4AlertHeader(c *ui.Context, p *theme.Palette, title string, desc func()) {
	ui.Column(c).Gap(sgStep6).Children(func() {
		g4Text(c, title, swTitleSize, swTitleLH, 600, p.Foreground)
		if desc != nil {
			desc()
		}
	})
}

// g4AlertFooter is AlertDialogFooter: buttons at the end, space-x-2.
func g4AlertFooter(c *ui.Context, fn func()) {
	ui.Row(c).Justify(ui.End).Gap(sgStep6).Children(fn)
}

// g4DlgHeader is a dialog's title, with a line under it when there is one.
// Its sides are the ones a body should have too (sgStep16).
func g4DlgHeader(c *ui.Context, p *theme.Palette, title, desc string) {
	ui.Column(c).Padding(sgStep16, sgStep16, sgStep10, sgStep16).Gap(sgStep4).Children(func() {
		g4Text(c, title, swTitleSize, swTitleLH, 600, p.Foreground)
		if desc != "" {
			g4Sm(c, desc, p.MutedForeground)
		}
	})
}

// g4DlgFooter is the custom DialogFooter: px-5 pb-5 pt-3, at the end,
// space-x-2.
func g4DlgFooter(c *ui.Context, fn func()) ui.Element {
	return ui.Row(c).Padding(sgStep10, sgStep16, sgStep16, sgStep16).Justify(ui.End).Gap(sgStep6).Children(fn)
}

// g4Rich is a paragraph of spans: text, with `code` spans set in the
// mono face at text-xs and **strong** spans bold.
func g4Rich(c *ui.Context, size, lh float32, fg ui.Color, parts ...string) ui.Element {
	var spans []ui.Span
	for _, s := range parts {
		switch {
		case strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") && len(s) > 1:
			spans = append(spans, ui.Span{Text: s[1 : len(s)-1], Font: theme.FontMono, Size: textXs, Color: fg})
		case strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") && len(s) > 3:
			spans = append(spans, ui.Span{Text: s[2 : len(s)-2], Size: size, Weight: 700, Color: fg})
		default:
			spans = append(spans, ui.Span{Text: s, Size: size, Color: fg})
		}
	}
	return ui.RichText(c, spans...).FontSize(size).LineHeight(lh / size).TextColor(fg)
}
