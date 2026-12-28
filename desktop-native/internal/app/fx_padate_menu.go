package app

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Chromium's calendar popup titles the month with a month-year button
// (the month and year, then a caret). It opens the month chooser over the
// calendar body: a scrolling list of years, the shown one expanded into a
// 4×3 grid of its months; a year row toggles its grid, a month shows that
// month's days again. fx_padate_menu.go adds it to sz_pa_date.go's popup.

type fxPaMenu struct {
	open     bool
	year     int // the expanded year, 0 none
	scrolled bool
}

// fxPaMenus keys the chooser by the field's state; dropped as the popup
// closes.
var fxPaMenus = map[*szPaDateSt]*fxPaMenu{}

var fxPaCaret = lucide(`<path d="m6 9 6 6 6-6"/>`)

// fxPaYearSpan is how many years either side of the shown one the list
// holds (Chromium's runs 1…275760; a window keeps the frame cheap).
const fxPaYearSpan = 100

func fxPaMonthShort(m time.Month) string {
	switch i18n.Language() {
	case "ja", "zh":
		return strconv.Itoa(int(m)) + "月"
	case "ko":
		return strconv.Itoa(int(m)) + "월"
	}
	return m.String()[:3]
}

// fxPaMonthTitle is the month-year button that toggles the chooser.
func fxPaMonthTitle(c *ui.Context, st *szPaDateSt, first time.Time, fg, hover ui.Color) {
	m := fxPaMenus[st]
	if m == nil {
		m = &fxPaMenu{}
		fxPaMenus[st] = m
	}
	b := ui.ButtonBase(c.Key("month-year")).Height(24).Padding(0, 4).Radius(2).Gap(4).AlignItems(ui.Center).
		Label(sxMonthTitle(first))
	if b.Hovered() {
		b.Background(hover)
	}
	b.Children(func() {
		ui.Text(c, sxMonthTitle(first)).FontSize(13).FontWeight(600).LineHeight(1.25).TextColor(fg)
		ui.Icon(c, fxPaCaret).Size(12, 12).TextColor(fg)
	})
	if b.Clicked() {
		m.open = !m.open
		m.year, m.scrolled = first.Year(), false
	}
	ui.Box(c).Grow(1)
}

// fxPaMonthMenu draws the chooser when open, reporting whether it did (the
// popup then leaves out its day grid and buttons).
func fxPaMonthMenu(c *ui.Context, st *szPaDateSt, fg, hover, acc, accFg ui.Color) bool {
	m := fxPaMenus[st]
	if m == nil || !m.open {
		return false
	}
	cur := st.view.Year()
	ui.Scroll(c.Key("years")).Height(206).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			for y := max(1, cur-fxPaYearSpan); y <= cur+fxPaYearSpan; y++ {
				blk := ui.Column(c.Key(y)).FillWidth()
				blk.Children(func() {
					row := ui.ButtonBase(c.Key("y")).Height(28).Padding(0, 8).Radius(2).AlignItems(ui.Center).FillWidth().
						Label(strconv.Itoa(y))
					if row.Hovered() {
						row.Background(hover)
					}
					row.Children(func() {
						ui.Text(c, strconv.Itoa(y)).FontSize(13).FontWeight(600).LineHeight(1.25).TextColor(fg)
					})
					if row.Clicked() {
						if m.year == y {
							m.year = 0
						} else {
							m.year, m.scrolled = y, false
						}
					}
					if m.year != y {
						return
					}
					for r := range 3 {
						ui.Row(c.Key(r)).FillWidth().Children(func() {
							for i := range 4 {
								mo := time.Month(r*4 + i + 1)
								sel := y == cur && mo == st.view.Month()
								b := ui.ButtonBase(c.Key(i)).Height(30).Grow(1).Radius(2).Justify(ui.Center).AlignItems(ui.Center).
									Label(fxPaMonthShort(mo) + " " + strconv.Itoa(y))
								col := fg
								switch {
								case sel:
									b.Background(acc)
									col = accFg
								case b.Hovered():
									b.Background(hover)
								}
								b.Children(func() { ui.Text(c, fxPaMonthShort(mo)).FontSize(12).LineHeight(1).TextColor(col) })
								if b.Clicked() {
									st.view = time.Date(y, mo, 1, 0, 0, 0, 0, time.Local)
									m.open = false
								}
							}
						})
					}
				})
				// The year and its months, whole (the row alone would
				// leave the grid below the fold).
				if m.year == y && !m.scrolled {
					blk.ScrollIntoView()
					m.scrolled = true
				}
			}
		})
	})
	return true
}
