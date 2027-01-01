package app

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The small controls a settings row ends in, one look for every page:
// a number is a short field with its unit inside, right-aligned, as tall
// as the pick or the button in the row above.

// sNumW is a number field's width. A longer unit widens it.
const sNumW = 78

// sNumUnit draws field, a number's input, sNumW wide with unit in its
// right end. hi is the largest number it takes, which has to fit.
func sNumUnit(c *ui.Context, p *theme.Palette, unit string, hi float64, field func() ui.Element) ui.Element {
	const pad, gap = sgStep10, sgStep4
	if unit == "" {
		return field().Width(sNumW).Shrink(0).TextAlign(ui.End)
	}
	unitW, _ := c.MeasureText(0, ui.Span{Text: unit, Size: textXs})
	digits := float32(len(strconv.FormatFloat(hi, 'f', -1, 64))) * 7.5
	w := max(sNumW, pad+digits+gap+unitW+pad)
	box := ui.Box(c).Width(w).Height(swControlH).Shrink(0)
	return box.Children(func() {
		// Drawn over the field: a click on the unit goes through to it.
		ui.Row(c).Absolute().Right(pad).Top(0).Bottom(0).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
			ui.Text(c, unit).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
		field().Width(w).TextAlign(ui.End).Padding(0, pad+unitW+gap, 0, pad)
	})
}

// numRow is a number setting as a row: shown in unit, kept as value*scale.
func (s *settingsWindow) numRow(c *ui.Context, p *theme.Palette, anchor, path, title, desc, unit string, lo, hi, scale float64) {
	a2Mark(c, p, anchor, sRowOf(c.Key(path), p, sRowSpec{title: title, desc: desc, reset: s.resetFor(path), control: func() {
		sNumUnit(c, p, unit, hi, func() ui.Element { return s.netSNumber(c, p, path, title, "", lo, hi, scale) })
	}}))
}

// sTextW is a text field's width at the end of a row.
const sTextW = 220

// textRow is a string setting as a row; unset is netSInput's.
func (s *settingsWindow) textRow(c *ui.Context, p *theme.Palette, anchor, path, title, desc, placeholder string, password, unset bool) {
	a2Mark(c, p, anchor, sRowOf(c.Key(path), p, sRowSpec{title: title, desc: desc, control: func() {
		s.netSInput(c, p, path, placeholder, password, unset).Label(title).Width(sTextW)
	}}))
}

// sSwitchRow is a row whose control is a switch the caller flips; off is
// a switch that can't be used now.
func sSwitchRow(c *ui.Context, p *theme.Palette, title, desc string, on, off bool) (flipped bool) {
	sRowOf(c, p, sRowSpec{title: title, desc: desc, control: func() {
		box := ui.Box(c)
		if off {
			box.Opacity(0.5)
		}
		box.Children(func() { flipped = sSwitch(c, p, title, on) && !off })
	}})
	return flipped
}

// sGroupNote is sGroup with note, a few quiet words (a count, a date), at
// the right end of its caption.
func sGroupNote(c *ui.Context, p *theme.Palette, title, note string, fn func()) ui.Element {
	return sgMark(sgProbeSection, ui.Column(c).Gap(sgTitleGap)).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.End).Gap(sgRowGapX).Children(func() {
			sgSectionTitle(c, p, title).Shrink(0)
			if note != "" {
				ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					Padding(0, sgTitlePadX, 0, 0).MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
			}
		})
		sGroup(c, p, "", fn)
	})
}

// sPercent shows a share, 0 to 1, as a slider's value.
func sPercent(v float64) string { return strconv.Itoa(int(math.Round(v*100))) + "%" }

// sSliderW is a slider's width at the end of a row, sSliderTextW its
// value's beside it.
const (
	sSliderW     = 150
	sSliderTextW = 36
)

// sSliderRow is a row whose control is a slider, its value (show) after
// it. It reports a value the user slid to.
func sSliderRow(c *ui.Context, p *theme.Palette, title, desc string, v, lo, hi, step float64, show func(float64) string) (nv float64, ok bool) {
	sRowOf(c, p, sRowSpec{title: title, desc: desc, control: func() { nv, ok = sSlider(c, p, title, v, lo, hi, step, show) }})
	return nv, ok
}

// sSlider is a row's slider with its value after it.
func sSlider(c *ui.Context, p *theme.Palette, title string, v, lo, hi, step float64, show func(float64) string) (nv float64, ok bool) {
	ui.Box(c).Width(sSliderW).Label(title).Children(func() { nv, ok = memSlider(c, p, v, lo, hi, step) })
	ui.Text(c, show(v)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Width(sSliderTextW).TextAlign(ui.End).MaxLines(1)
	return nv, ok
}

// sNumberRow is a number setting the caller saves, as a row: value is in
// unit, d is the field's draft. It reports a number the user settled on.
func sNumberRow(c *ui.Context, p *theme.Palette, d *g3NumDraft, title, desc, unit string, value, lo, hi float64, integer, off bool) (n float64, ok bool) {
	sRow(c, p, title, desc, func() {
		sNumUnit(c, p, unit, hi, func() ui.Element {
			var in ui.Element
			n, ok = g3NumberInputStyled(c.Key("n"), p, d, value, lo, hi, integer, off, func(e ui.Element) { in = e.Label(title) })
			return in
		})
	})
	return n, ok
}

// sValue is a row's control that only tells: a state or a reading, in
// plain grey.
func sValue(c *ui.Context, p *theme.Palette, text string) ui.Element {
	return ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1)
}

// sGroupActs is sGroup with a quiet count beside its caption and the
// group's own buttons (add, restore) at the caption's end.
func sGroupActs(c *ui.Context, p *theme.Palette, title, note string, acts, fn func()) ui.Element {
	return sgMark(sgProbeSection, ui.Column(c).Gap(sgTitleGap)).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgRowGapX).MinHeight(sgActH).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
				sgSectionTitle(c, p, title).Padding(0, sgBadgeX, 0, sgTitlePadX).MaxLines(1).Shrink(1)
				if note != "" {
					ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(0)
				}
			})
			ui.Row(c).Gap(sgStep2).AlignItems(ui.Center).Shrink(0).Padding(0, sgStep6, 0, 0).Children(acts)
		})
		sGroup(c, p, "", fn)
	})
}

// sAct is one of those buttons: an icon that says what it does on hover.
func sAct(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) bool {
	return sIconButton(c, p, icon, label, sgActH, sgActH).Clicked()
}

// sActText is one of them in words, where an icon would not say which
// thing it adds: no ground until the pointer is on it (btnGhost), its
// words ending where the rows' controls do.
func sActText(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, label string, off bool) bool {
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Icon: icon, Label: label, Disabled: off}).Height(sgActH).Shrink(0).Clicked() && !off
}

// sAreaRow is a row whose text is long enough to need lines of its own:
// the title over the area.
func sAreaRow(c *ui.Context, p *theme.Palette, title, desc string, area func()) ui.Element {
	return sRowOf(c, p, sRowSpec{title: title, desc: desc, below: area})
}

// sCheckChip is one of a set any of which can be on (whom an agent may
// hand work to): a word that is ticked and filled when on, a hairline
// when not.
func sCheckChip(c *ui.Context, p *theme.Palette, label string, on bool) bool {
	b := ui.ButtonBase(c).Height(sgChipH).Padding(0, sgStep8).Gap(sgStep4).Radius(mgBadgeRadius).AlignItems(ui.Center).Label(label)
	fg, bg, line := p.MutedForeground, ui.Transparent, p.Border
	switch {
	case on:
		fg, bg, line = p.Foreground, p.Foreground.Alpha(0.08), ui.Transparent
	case b.Hovered():
		fg, bg = p.Foreground, rowHover(p)
	}
	b.Background(bg).Border(sgRule, line).Transition(colorFade(hoverDuration))
	b.Children(func() {
		if on {
			ui.Icon(c, siCheck).Size(11, 11).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).MaxLines(1)
	})
	return b.Clicked()
}

// sItem is a thing in a group (a project, a host, a secret): what it is
// on the left, what can be done with it on the right.
type sItem struct {
	icon     *ui.SVG
	lead     func() // drawn instead of icon
	name     string
	nameMono bool
	badges   func() // after the name
	sub      string // one quiet line under the name, or subLines of them
	subMono  bool
	subLines int
	alert    bool   // sub says what is wrong
	dim      bool   // it is off
	body     func() // drawn instead of name and sub
	tail     func() // controls that always show
	// acts are icon buttons shown while the pointer is on the row, or
	// always with keep. op is how much of them shows, 0 to 1.
	acts func(op float32)
	keep bool
	// below hangs under the row, inside its rules.
	below func()
}

type sItemActKey struct{}

// sItemRow draws it as a row of the group being drawn, and returns the row.
// key tells it from the group's other rows; "" when c has a key already.
func sItemRow(c *ui.Context, p *theme.Palette, key string, it sItem) ui.Element {
	sgRowRule(c, p)
	if key != "" {
		c = c.Key(key)
	}
	el := ui.Column(c).MinHeight(sgRowH).Padding(sgRowPadY, sgCardPadX).Justify(ui.Center).Gap(sgRowPadY)
	shown := float32(0)
	if it.keep || el.Hovered() {
		shown = 1
	}
	op := fadeValue(el, sItemActKey{}, shown, hoverDuration)
	return el.Children(func() {
		sItemLine(c, p, it, op)
		if it.below != nil {
			it.below()
		}
	})
}

// sItemLine is the item's row itself: its icon, its name over the line
// under it, and its controls.
func sItemLine(c *ui.Context, p *theme.Palette, it sItem, op float32) {
	ui.Row(c).AlignItems(ui.Center).Gap(sgListItemPad).Children(func() {
		switch {
		case it.lead != nil:
			it.lead()
		case it.icon != nil:
			ui.Icon(c, it.icon).Size(16, 16).Shrink(0).TextColor(p.MutedForeground)
		}
		words := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY)
		if it.lead == nil && it.icon == nil {
			// Past an icon, it is the icon that stands on the text edge.
			words = sgMark(sgProbeRowText, words)
		}
		words.Children(func() {
			if it.body != nil {
				it.body()
				return
			}
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Children(func() {
				sItemName(c, p, it)
				if it.badges != nil {
					it.badges()
				}
			})
			if it.sub != "" {
				sItemSub(c, p, it).MaxLines(max(1, it.subLines)).Ellipsis("…")
			}
		})
		if it.tail == nil && it.acts == nil {
			return
		}
		sgMark(sgProbeRowCtl, ui.Row(c).Shrink(0).Gap(sgInlineX).AlignItems(ui.Center).Justify(ui.End)).Children(func() {
			// The buttons that wait for the pointer go before what always
			// shows, so that is at the same edge in every row.
			if it.acts != nil {
				acts := ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Shrink(0)
				if it.tail == nil {
					acts.Margin(0, -sgStep6, 0, 0)
				}
				acts.Children(func() { it.acts(op) })
			}
			if it.tail != nil {
				it.tail()
			}
		})
	})
}

func sItemName(c *ui.Context, p *theme.Palette, it sItem) {
	fg := p.Foreground
	if it.dim {
		fg = p.MutedForeground
	}
	t := ui.Text(c, it.name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).
		TextAlign(ui.Start).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
	if it.nameMono {
		t.Font(theme.FontMono)
	}
}

func sItemSub(c *ui.Context, p *theme.Palette, it sItem) ui.Element {
	fg := p.MutedForeground
	if it.alert {
		fg = p.Destructive
	}
	t := ui.Text(c, it.sub).FontSize(textXs).LineHeight(lhXs).TextColor(fg).TextAlign(ui.Start)
	if it.subMono {
		t.Font(theme.FontMono)
	}
	return t
}

type (
	sOpenFgKey  struct{}
	sOpenRotKey struct{}
)

// sItemOpener is the words of an item that opens on a click (its sItem's
// body): the name with a small chevron after it, then the line under it,
// which shows whole while it is open. label says what opening it shows.
func sItemOpener(c *ui.Context, p *theme.Palette, label string, open bool, it sItem) (clicked bool) {
	b := ui.ButtonBase(c).FillWidth().Label(label)
	fg, rot := p.MutedForeground.Alpha(0.6), float32(0)
	if b.Hovered() || open {
		fg = p.Foreground
	}
	if open {
		rot = 180
	}
	fg = fadeColor(b, sOpenFgKey{}, fg, hoverDuration)
	rot = fadeValue(b, sOpenRotKey{}, rot, hoverDuration)
	b.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY).Children(func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Children(func() {
				sItemName(c, p, it)
				ui.Icon(c, siSKChevronDown).Size(12, 12).TextColor(fg).Rotate(rot).Shrink(0)
				if it.badges != nil {
					it.badges()
				}
			})
			if it.sub != "" {
				t := sItemSub(c, p, it)
				if !open {
					t.MaxLines(max(1, it.subLines)).Ellipsis("…")
				}
			}
		})
	})
	return b.Clicked()
}

// sItemAct is one of an item's actions: an icon that says what it does.
func sItemAct(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, op float32) bool {
	return n1WsIconBtn(c, p, icon, label, p.MutedForeground, p.Foreground, n1WsIconSm, op).Clicked()
}

// sItemDel is the action that removes the item.
func sItemDel(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, op float32) bool {
	return n1WsIconBtn(c, p, icon, label, p.MutedForeground, p.Destructive, n1WsIconSm, op).Clicked()
}

// sEmptyRow is what a group says while it has nothing in it: title, and
// hint, what one would be for.
func sEmptyRow(c *ui.Context, p *theme.Palette, title, hint string) {
	sBlock(c, p, func() {
		ui.Column(c).AlignItems(ui.Center).Gap(sgTextY).Children(func() {
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
			if hint != "" {
				ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center)
			}
		})
	}).Padding(sgStep24, sgCardPadX)
}

// sLoadingRow is a group whose things are still being read.
func sLoadingRow(c *ui.Context, p *theme.Palette) {
	sBlock(c, p, func() {
		ui.Row(c).Justify(ui.Center).Label(i18n.T("common.loading", "Loading…")).Children(func() {
			ic := ui.Icon(c, siLoaderCircle).Size(14, 14).TextColor(p.MutedForeground)
			g4Spin(ic, ic)
		})
	}).Padding(sgStep24, sgCardPadX)
}

// sSearchField is the field that narrows a list, a magnifier at its start.
// It fills its row.
func sSearchField(c *ui.Context, p *theme.Palette, value *string, placeholder string) {
	ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
		g4Input(c.Key("q"), p, value, placeholder).Padding(sgInputPadY, sgInputPadX, sgInputPadY, sgInputIconPad)
		ui.Icon(c, siSKSearch).Size(14, 14).TextColor(p.MutedForeground).Absolute().Left(sgInputPadX).Top((swControlH - 14) / 2)
	})
}

// sDraft is what is being typed in a field that saves when it is left.
type sDraft struct {
	text, saved string
	seen, focus bool
}

// sDraftField is a text field at the end of a row that saves when it is
// left or Enter is pressed: d holds what is being typed, saved is what is
// kept now. It reports a text that differs.
func sDraftField(c *ui.Context, p *theme.Palette, d *sDraft, saved, label, placeholder string) (text string, ok bool) {
	in, text, ok := sDraftInput(c, p, d, saved, label, placeholder)
	in.Width(sTextW)
	return text, ok
}

// sDraftInput is sDraftField's input, for a row that sizes it itself.
func sDraftInput(c *ui.Context, p *theme.Palette, d *sDraft, saved, label, placeholder string) (in ui.Element, text string, ok bool) {
	if !d.focus && (!d.seen || saved != d.saved) {
		d.text, d.saved, d.seen = saved, saved, true
	}
	in = g3ShellInput(c, p, &d.text, placeholder).Label(label)
	focused := in.Focused()
	left := d.focus && !focused
	d.focus = focused
	if !left && !in.Submitted() {
		return in, "", false
	}
	text = strings.TrimSpace(d.text)
	return in, text, text != saved
}
