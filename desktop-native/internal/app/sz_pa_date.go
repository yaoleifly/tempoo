package app

import (
	"fmt"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The runner's <Input type="date"> (PromptAppRunnerContent.tsx): the
// shadcn Input box around Chromium's date field. Chromium draws the value
// as editable segments, mm/dd/yyyy for en-US (yyyy/mm/dd for ja and zh),
// the empty ones as their field names in the text colour (the Input's
// placeholder: class does not reach them), the focused one in the
// selection highlight; digits fill a segment and move on, Up and Down
// step it, Left/Right/Tab move between segments, Backspace clears one.
// The ::-webkit-calendar-picker-indicator at the end opens Chromium's
// calendar popup: the month and its arrows, the week grid, Clear and
// Today. The input's value is YYYY-MM-DD once every segment holds a
// value and "" until then, as the element's .value is.

type szPaDateSt struct {
	seg     int // focused segment in field order, -1 none
	m, d, y int // 0 = empty
	typed   string
	last    string
	open    bool
	view    time.Time // the popup's month
}

// szPaDates keys each field's state by the runner's value pointer, which
// lives as long as the runner's form.
var szPaDates = map[*string]*szPaDateSt{}

// szPaCalIcon is Chromium's calendar-picker-indicator glyph.
var szPaCalIcon = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="15" height="16" viewBox="0 0 15 16"><path fill="currentColor" d="M4 0h1v2h5V0h1v2h2.5A1.5 1.5 0 0 1 15 3.5v11a1.5 1.5 0 0 1-1.5 1.5h-12A1.5 1.5 0 0 1 0 14.5v-11A1.5 1.5 0 0 1 1.5 2H4zM1 6v8.5a.5.5 0 0 0 .5.5h12a.5.5 0 0 0 .5-.5V6zm0-1h13V3.5a.5.5 0 0 0-.5-.5h-12a.5.5 0 0 0-.5.5zm2 3h2v2H3zm3.5 0h2v2h-2zM10 8h2v2h-2zm-7 3.5h2v2H3zm3.5 0h2v2h-2z"/></svg>`)

var szPaCalUp = lucide(`<path d="m18 15-6-6-6 6"/>`)
var szPaCalDown = lucide(`<path d="m6 9 6 6 6-6"/>`)

// szPaDateOrder is the segment order: 0 month, 1 day, 2 year.
func szPaDateOrder() [3]int {
	switch i18n.Language() {
	case "ja", "zh", "ko":
		return [3]int{2, 0, 1}
	}
	return [3]int{0, 1, 2}
}

func szPaDaysIn(y, m int) int {
	if y == 0 {
		y = 2000 // a leap year: Chromium lets 02/29 stand until the year says otherwise
	}
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func (st *szPaDateSt) value() string {
	if st.m == 0 || st.d == 0 || st.y == 0 || st.d > szPaDaysIn(st.y, st.m) {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", st.y, st.m, st.d)
}

func (st *szPaDateSt) get(k int) int {
	switch k {
	case 0:
		return st.m
	case 1:
		return st.d
	}
	return st.y
}

func (st *szPaDateSt) set(k, v int) {
	switch k {
	case 0:
		st.m = v
	case 1:
		st.d = v
	default:
		st.y = v
	}
}

func szPaSegMax(k int) int {
	switch k {
	case 0:
		return 12
	case 1:
		return 31
	}
	return 275760
}

// step is Up (+1) / Down (-1) on segment k: an empty segment takes its
// first (or last) value, the year today's; values wrap.
func (st *szPaDateSt) step(k, dir int) {
	st.typed = ""
	v := st.get(k)
	if k == 2 {
		if v == 0 {
			v = time.Now().Year()
		} else {
			v = max(1, v+dir)
		}
		st.set(k, v)
		return
	}
	hi := szPaSegMax(k)
	switch {
	case v == 0 && dir > 0:
		v = 1
	case v == 0:
		v = hi
	default:
		v = (v-1+dir+hi)%hi + 1
	}
	st.set(k, v)
}

// digit types n into segment k, reporting whether the segment is full
// and the focus moves on.
func (st *szPaDateSt) digit(k int, n string) bool {
	st.typed += n
	v, _ := strconv.Atoi(st.typed)
	switch k {
	case 2:
		st.set(k, v)
		if len(st.typed) >= 4 {
			st.typed = ""
		}
		return false
	default:
		hi := szPaSegMax(k)
		if v > hi {
			st.typed = n
			v, _ = strconv.Atoi(n)
		}
		if v > 0 {
			st.set(k, v)
		}
		if len(st.typed) >= 2 || v*10 > hi {
			st.typed = ""
			return true
		}
		return false
	}
}

func szPaSegText(k, v int) string {
	if v == 0 {
		return [3]string{"mm", "dd", "yyyy"}[k]
	}
	if k == 2 {
		return fmt.Sprintf("%04d", v)
	}
	return fmt.Sprintf("%02d", v)
}

// szPaHighlight is the macOS selection highlight Chromium paints a focused
// segment with.
func szPaHighlight(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.RGBA(78, 99, 123, 1)
	}
	return ui.RGBA(179, 215, 255, 1)
}

// szPaAccent is Chromium's form-control accent (the popup's selection).
func szPaAccent(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#a7bfdc")
	}
	return ui.Hex("#6882aa")
}

// szPaDateInput renders the field editing *v.
func szPaDateInput(c *ui.Context, p *theme.Palette, v *string) {
	st := szPaDates[v]
	if st == nil {
		st = &szPaDateSt{seg: -1}
		szPaDates[v] = st
	}
	if *v != st.last {
		// set from outside (history's "use these inputs", clear)
		st.m, st.d, st.y, st.typed = 0, 0, 0, ""
		if t, err := time.Parse("2006-01-02", *v); err == nil {
			st.y, st.m, st.d = t.Year(), int(t.Month()), t.Day()
		}
		st.last = *v
	}
	order := szPaDateOrder()
	box := ui.Row(c.Key("date")).Focusable().Height(swControlH).Padding(0, 9.75).Radius(swCardRadius).
		Border(1, p.Input).AlignItems(ui.Center).FillWidth().MinWidth(0).
		Label(i18n.T("promptApps.runner.date", "Date"))
	if p.Dark {
		box.Background(p.Input.Alpha(0.3))
	}
	focused := box.Focused()
	if focused {
		box.BorderColor(p.Ring).InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.5))
		if st.seg < 0 {
			st.seg = 0
		}
	} else if !st.open {
		st.seg, st.typed = -1, ""
	}
	box.Transition(colorFade(hoverDuration))
	box.HandleInput(func(ev ui.InputEvent) bool {
		if st.seg < 0 {
			return false
		}
		k := order[st.seg]
		switch ev.Kind {
		case ui.InputText:
			took := false
			for _, ch := range ev.Text {
				switch {
				case ch >= '0' && ch <= '9':
					if st.digit(order[st.seg], string(ch)) && st.seg < 2 {
						st.seg++
					}
				case ch == '/' || ch == '-' || ch == '.' || ch == ' ':
					st.typed = ""
					st.seg = min(2, st.seg+1)
				default:
					continue
				}
				took = true
			}
			return took
		case ui.InputKeyDown:
			switch ev.Key {
			case ui.KeyUp:
				st.step(k, 1)
			case ui.KeyDown:
				if ev.Mods == ui.Alt {
					st.open = !st.open
					break
				}
				st.step(k, -1)
			case ui.KeyLeft:
				st.typed = ""
				st.seg = max(0, st.seg-1)
			case ui.KeyRight:
				st.typed = ""
				st.seg = min(2, st.seg+1)
			case ui.KeyTab:
				// within the field first, then on to the next control
				st.typed = ""
				if ev.Mods == ui.Shift {
					if st.seg == 0 {
						return false
					}
					st.seg--
				} else {
					if st.seg == 2 {
						return false
					}
					st.seg++
				}
			case ui.KeyBackspace, ui.KeyDelete:
				st.typed = ""
				st.set(k, 0)
			case ui.KeyEscape:
				if !st.open {
					return false
				}
				st.open = false
			default:
				return false
			}
		default:
			return false
		}
		return true
	})
	var ind ui.Element
	box.Children(func() {
		// Chromium gives the edit fields a fixed width and puts the picker
		// indicator right after them, not at the input's right edge; the
		// fields are text-base (13px) below the md breakpoint.
		ui.Row(c).Width(103.5).MinWidth(0).AlignItems(ui.Center).Children(func() {
			for i, k := range order {
				if i > 0 {
					ui.Text(c, "/").FontSize(13).LineHeight(1.5).TextColor(p.Foreground)
				}
				seg := ui.Box(c.Key(k)).Padding(0, 0.5)
				if focused && st.seg == i {
					seg.Background(szPaHighlight(p))
				}
				if seg.Clicked() {
					st.seg, st.typed = i, ""
					box.Focus()
				}
				seg.Children(func() {
					ui.Text(c, szPaSegText(k, st.get(k))).FontSize(13).LineHeight(1.5).TextColor(p.Foreground)
				})
			}
		})
		ind = ui.ButtonBase(c.Key("cal")).Size(20, 20).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Label(i18n.T("promptApps.runner.showCalendar", "Show date picker"))
		ind.Children(func() { ui.Icon(c, szPaCalIcon).Size(13, 14).TextColor(p.Foreground) })
		if ind.Clicked() {
			st.open = !st.open
			box.Focus()
		}
	})
	if st.open && st.view.IsZero() {
		st.view = time.Now()
		if st.y > 0 && st.m > 0 {
			st.view = time.Date(st.y, time.Month(st.m), 1, 0, 0, 0, 0, time.Local)
		}
	}
	if !st.open {
		st.view = time.Time{}
		delete(fxPaMenus, st)
	}
	if st.open {
		ui.PopoverBase(c, box, &st.open, func(panel ui.Element) {
			panel.AttachTo(box, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(1, 0, 0, 0)
			szPaCalendar(c, p, panel, st)
		})
	}
	if nv := st.value(); nv != *v {
		*v = nv
	}
	st.last = *v
}

// szPaCalendar is Chromium's calendar picker popup.
func szPaCalendar(c *ui.Context, p *theme.Palette, panel ui.Element, st *szPaDateSt) {
	bg, fg, edge, muted := ui.Hex("#ffffff"), ui.Hex("#101010"), ui.Hex("#767676"), ui.Hex("#767676")
	hover := ui.RGBA(0, 0, 0, 0.06)
	if p.Dark {
		bg, fg, edge, muted = ui.Hex("#3b3b3b"), ui.Hex("#ffffff"), ui.Hex("#858585"), ui.Hex("#a0a0a0")
		hover = ui.RGBA(255, 255, 255, 0.08)
	}
	acc := szPaAccent(p)
	accFg := ui.Hex("#ffffff")
	if p.Dark {
		accFg = ui.Hex("#101010")
	}
	panel.Width(236).Padding(8, 10, 10, 10).Radius(4).Border(1, edge).Background(bg).
		Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.18)).Gap(4)
	first := time.Date(st.view.Year(), st.view.Month(), 1, 0, 0, 0, 0, time.Local)
	nav := func(key string, icon *ui.SVG, months int) {
		b := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(2).Justify(ui.Center).AlignItems(ui.Center)
		if b.Hovered() {
			b.Background(hover)
		}
		b.Children(func() { ui.Icon(c, icon).Size(14, 14).TextColor(fg) })
		if b.Clicked() {
			st.view = first.AddDate(0, months, 0)
		}
	}
	panel.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Padding(0, 0, 4, 4).Children(func() {
			fxPaMonthTitle(c, st, first, fg, hover) // month-year chooser (fx_padate_menu.go)
			nav("prev", szPaCalUp, -1)
			nav("next", szPaCalDown, 1)
		})
		if fxPaMonthMenu(c, st, fg, hover, acc, accFg) {
			return
		}
		fw := sxFirstWeekday()
		cell := float32(216) / 7
		ui.Row(c).Children(func() {
			for i := range 7 {
				d := (fw + i) % 7
				lab := [7]string{"Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"}[d]
				if l := i18n.Language(); l == "ja" || l == "zh" || l == "ko" {
					lab = sxWeekdayNarrow(d)
				}
				ui.Text(c, lab).FontSize(11).FontWeight(600).LineHeight(2).TextColor(muted).Width(cell).TextAlign(ui.Center)
			}
		})
		lead := (int(first.Weekday()) - fw + 7) % 7
		start := first.AddDate(0, 0, -lead)
		now := time.Now()
		for w := range 6 {
			ui.Row(c.Key(w)).Children(func() {
				for i := range 7 {
					day := start.AddDate(0, 0, w*7+i)
					inMonth := day.Month() == first.Month()
					sel := st.y == day.Year() && st.m == int(day.Month()) && st.d == day.Day()
					today := day.Year() == now.Year() && day.YearDay() == now.YearDay()
					b := ui.ButtonBase(c.Key(i)).Size(cell, 26).Radius(2).Justify(ui.Center).AlignItems(ui.Center).
						Label(day.Format("2006-01-02"))
					col := fg
					if !inMonth {
						col = muted
					}
					switch {
					case sel:
						b.Background(acc)
						col = accFg
					case b.Hovered():
						b.Background(hover)
					}
					if today && !sel {
						b.Border(1, fg)
					}
					b.Children(func() {
						ui.Text(c, strconv.Itoa(day.Day())).FontSize(12).LineHeight(1).TextColor(col)
					})
					if b.Clicked() {
						st.y, st.m, st.d, st.typed = day.Year(), int(day.Month()), day.Day(), ""
						st.open = false
					}
				}
			})
		}
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
			link := func(key, label string) bool {
				b := ui.ButtonBase(c.Key(key)).Padding(3, 6).Radius(2)
				if b.Hovered() {
					b.Background(hover)
				}
				b.Children(func() { ui.Text(c, label).FontSize(12).FontWeight(500).LineHeight(1.25).TextColor(acc) })
				return b.Clicked()
			}
			if link("clear", i18n.T("promptApps.runner.dateClear", "Clear")) {
				st.m, st.d, st.y, st.typed = 0, 0, 0, ""
				st.open = false
			}
			if link("today", i18n.T("promptApps.runner.dateToday", "Today")) {
				st.y, st.m, st.d, st.typed = now.Year(), int(now.Month()), now.Day(), ""
				st.open = false
			}
		})
	})
}
