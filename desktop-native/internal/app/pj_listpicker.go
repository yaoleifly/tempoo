package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjListOpt is ConfigListOption {value, label, hint}; header rows (a
// <select>'s optgroup) carry only a label.
type pjListOpt struct {
	value, label, hint string
	header             bool
}

func (o pjListOpt) text() string {
	if o.label != "" {
		return o.label
	}
	return o.value
}

// pjPicker is one ConfigListPicker's / select's popover state.
type pjPicker struct {
	open    bool
	pres    presence
	search  string
	focused bool
	hi      int
}

func (pk *pjPicker) toggle() {
	pk.open = !pk.open
	pk.search, pk.focused, pk.hi = "", false, 0
}

// pjPopPanel styles a PopoverContent (p-0, bg-popover, border, shadow-md)
// opening below its trigger.
func pjPopPanel(panel ui.Element, p *theme.Palette, pres *presence, open bool, w float32) {
	panel.Margin(4, 0, 0, 0)
	pres.radix(panel, open, 0, -slide, 0, 0)
	popShadow(panel.Width(w).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
}

// pjSearchRow is the popover's search input (h-8 text-xs) with arrow-key
// navigation over n rows.
func pjSearchRow(c *ui.Context, p *theme.Palette, pk *pjPicker, ph string, n int, enter func()) {
	ui.Row(c).Padding(0, 8.125).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Icon(c, pjiSearch).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground)
		in := ui.TextInputBase(c.Key("search"), &pk.search).PlainSelection().Placeholder(ph).PlaceholderColor(p.MutedForeground).
			TextColor(p.Foreground).FontSize(textXs).LineHeight(lhXs).Grow(1).Height(26).Padding(0, 6.5).
			Background(ui.Transparent).BorderWidth(0)
		if !pk.focused {
			in.Focus()
			pk.focused = true
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				pk.hi = min(pk.hi+1, n-1)
			case ui.KeyUp:
				pk.hi = max(pk.hi-1, 0)
			case ui.KeyEnter:
				enter()
			case ui.KeyEscape:
				pk.open = false
			default:
				return false
			}
			return true
		})
	})
}

// pjPickRow is a CommandItem: Check (opacity by selection), label, mono hint.
func pjPickRow(c *ui.Context, p *theme.Palette, icon *ui.SVG, label, hint string, checked, hi bool) ui.Element {
	b := ui.ButtonBase(c).Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).Label(label)
	if hi || b.Hovered() {
		b.Background(p.Muted)
	}
	return b.Children(func() {
		ic := ui.Icon(c, icon).Size(11.375, 11.375).Shrink(0).TextColor(p.Foreground)
		if icon == pjiCheck && !checked {
			ic.Opacity(0)
		}
		ui.Text(c, label).Grow(1).Shrink(1).TextAlign(ui.Start).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).
			MaxLines(1).Ellipsis("…")
		if hint != "" {
			ui.Text(c, hint).MaxWidth(84.5).Shrink(0).Font(theme.FontMono).FontSize(8.125).TextColor(p.MutedForeground).
				MaxLines(1).Ellipsis("…")
		}
	})
}

// pjListPicker is ConfigListPicker: a chip field opening a searchable
// multi-select (with "Add “x”" for values not in the list).
func (a *App) pjListPicker(c *ui.Context, p *theme.Palette, pk *pjPicker, value []string, opts []pjListOpt, placeholder string, onChange func([]string)) {
	T := i18n.T
	labelOf := func(v string) string {
		for _, o := range opts {
			if o.value == v {
				return o.text()
			}
		}
		return v
	}
	has := func(v string) bool {
		for _, x := range value {
			if x == v {
				return true
			}
		}
		return false
	}
	toggle := func(v string) {
		next := []string{}
		if has(v) {
			for _, x := range value {
				if x != v {
					next = append(next, x)
				}
			}
		} else {
			next = append(append(next, value...), v)
		}
		onChange(next)
		pk.search, pk.hi = "", 0
	}
	inner := false
	trig := ui.Row(c.Key("trig")).MinHeight(swControlH).FillWidth().AlignItems(ui.Center).Gap(4.875).Padding(3.25, 8.125).
		Radius(radiusMd).Border(1, p.Border).Background(p.Background)
	trig.Children(func() {
		ui.Row(c).Grow(1).Shrink(1).Wrap().Gap(3.25).AlignItems(ui.Center).Children(func() {
			if len(value) == 0 {
				ui.Text(c, placeholder).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1)
			}
			for i, v := range value {
				ui.Row(c.Key(fmt.Sprint("chip", i))).AlignItems(ui.Center).Gap(3.25).Padding(1.625, 4.875).Radius(radiusSm).
					Background(p.Muted).Children(func() {
					ui.Text(c, labelOf(v)).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
					x := ui.ButtonBase(c.Key("x")).Label(T("common.delete", "Delete")).Children(func() {
						ui.Icon(c, pjiX).Size(8.125, 8.125).TextColor(p.MutedForeground)
					})
					if x.Clicked() {
						inner = true
						toggle(v)
					}
				})
			}
		})
		if len(value) > 1 {
			x := ui.ButtonBase(c.Key("clear")).Label(T("projectCard.picker.clearAll", "Clear all")).Tooltip(T("projectCard.picker.clearAll", "Clear all")).
				Children(func() { ui.Icon(c, pjiX).Size(9.75, 9.75).TextColor(p.MutedForeground) })
			if x.Clicked() {
				inner = true
				onChange([]string{})
			}
		}
		ui.Icon(c, siChevronDown).Size(12, 12).Shrink(0).TextColor(p.MutedForeground).Opacity(0.7)
	})
	if trig.Clicked() && !inner {
		pk.toggle()
	}
	open := pk.open
	shown := pk.pres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(pk.search))
	var rows []pjListOpt
	exact := false
	for _, o := range opts {
		if strings.ToLower(o.value) == q {
			exact = true
		}
		if q == "" || strings.Contains(strings.ToLower(o.value), q) || strings.Contains(strings.ToLower(o.label), q) ||
			strings.Contains(strings.ToLower(o.hint), q) {
			rows = append(rows, o)
		}
	}
	custom := strings.TrimSpace(pk.search)
	if custom != "" && !exact {
		rows = append(rows, pjListOpt{value: custom, header: true}) // header marks the "Add" row here
	}
	if pk.hi >= len(rows) {
		pk.hi = max(len(rows)-1, 0)
	}
	w := max(trig.Bounds().W, 182)
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		pjPopPanel(panel, p, &pk.pres, open, w)
		panel.Children(func() {
			pjSearchRow(c, p, pk, T("projectCard.picker.search", "Search…"), len(rows), func() {
				if pk.hi < len(rows) {
					toggle(rows[pk.hi].value)
				}
			})
			if len(rows) == 0 {
				ui.Text(c, T("projectCard.picker.empty", "No matches")).Padding(16.25, 0).TextAlign(ui.Center).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				return
			}
			ui.Scroll(c.Key("list")).MaxHeight(182).Padding(3.25).Children(func() {
				for i, o := range rows {
					var r ui.Element
					if o.header {
						r = pjPickRow(c.Key(fmt.Sprint("add", i)), p, pjiPlus, T("projectCard.picker.addCustom", "Add “{{value}}”", "value", o.value), "", true, i == pk.hi)
					} else {
						r = pjPickRow(c.Key(fmt.Sprint("o", i)), p, pjiCheck, o.text(), o.hint, has(o.value), i == pk.hi)
					}
					if r.Clicked() {
						toggle(o.value)
					}
				}
			})
		})
	})
	if pk.open && !shown {
		pk.open = false
	}
}

// pjSelect is the run-config <select>: an h-9 bordered field opening a
// grouped single-choice list.
func (a *App) pjSelect(c *ui.Context, p *theme.Palette, pk *pjPicker, value string, opts []pjListOpt, onChange func(string)) {
	cur := ""
	for _, o := range opts {
		if !o.header && o.value == value {
			cur = o.text()
			break
		}
	}
	if cur == "" {
		cur = value
	}
	trig := ui.ButtonBase(c.Key("sel")).Height(swControlH).FillWidth().Padding(0, 6.5).Gap(4.875).AlignItems(ui.Center).Radius(radiusMd).
		Border(1, p.Border).Background(p.Background).Label(cur)
	trig.Children(func() {
		ui.Text(c, cur).Grow(1).Shrink(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		ui.Icon(c, pjiChevronDown).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground)
	})
	if trig.Clicked() {
		pk.toggle()
	}
	dnSelTrigKeys(trig, pk, opts, value, onChange) // dn_select.go: arrows, type-ahead
	open := pk.open
	shown := pk.pres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(pk.search))
	var rows []pjListOpt
	var sel []int
	for _, o := range opts {
		if !o.header && q != "" && !strings.Contains(strings.ToLower(o.text()), q) && !strings.Contains(strings.ToLower(o.value), q) {
			continue
		}
		if o.header && len(rows) > 0 && rows[len(rows)-1].header {
			rows = rows[:len(rows)-1]
		}
		if !o.header {
			sel = append(sel, len(rows))
		}
		rows = append(rows, o)
	}
	if len(rows) > 0 && rows[len(rows)-1].header {
		rows = rows[:len(rows)-1]
	}
	if pk.hi >= len(sel) {
		pk.hi = max(len(sel)-1, 0)
	}
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		pjPopPanel(panel, p, &pk.pres, open, max(trig.Bounds().W, 182))
		panel.Children(func() {
			// A native <select> has no search box: just the options.
			dnSelListKeys(ui.Scroll(c.Key("list")).MaxHeight(240).Padding(3.25), pk, opts, onChange).Children(func() { // dn_select.go
				si := 0
				for i, o := range rows {
					if o.header {
						ui.Text(c.Key(fmt.Sprint("h", i)), o.label).Padding(4.875, 6.5).FontSize(textXs).FontWeight(500).
							LineHeight(lhXs).TextColor(p.MutedForeground)
						continue
					}
					si++
					r := pjPickRow(c.Key(fmt.Sprint("o", i)), p, pjiCheck, o.text(), "", o.value == value, pk.hi == si-1)
					dnSelRow(r, pk, si-1) // dn_select.go
					if r.Clicked() {
						onChange(o.value)
						pk.open = false
					}
				}
			})
		})
	})
	if pk.open && !shown {
		pk.open = false
	}
}
