package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Usage page's charts, all in the text's own colour: the year's
// activity, the cost day by day and the bars by provider and model, with
// tips over the first two.

// ---- react-tooltip ----

// usSTip is a react-tooltip: dark #222 at 0.9, white 90% text, padding
// 8px 16px, 3px corners, an 8px arrow, 10px above its anchor, fading in
// 0.15s ease-out and out 0.15s ease-in.
type usSTip struct {
	pres   presence
	open   bool
	text   string
	anchor ui.Rect
}

// show points the tip at r (window DIPs) with text, as the pointer is
// over an anchor this frame.
func (t *usSTip) show(r ui.Rect, text string) {
	t.open, t.anchor, t.text = true, r, text
}

// draw builds the tip while it shows; open is reset for the next frame.
func (t *usSTip) draw(c *ui.Context, key string) {
	open := t.open
	t.open = false
	if !t.pres.shown(open) {
		return
	}
	const fs = 11.7 // font-size 90% of 13px
	tw, _ := c.MeasureText(0, ui.Span{Text: t.text, Size: fs})
	w, h := tw+32, float32(16.38+16)
	ww, _ := c.Size()
	cx := t.anchor.X + t.anchor.W/2
	x := min(max(cx-w/2, 5), ww-5-w)
	y := t.anchor.Y - 10 - h
	below := y < 5
	if below {
		y = t.anchor.Y + t.anchor.H + 10
	}
	bg := ui.Hex("#222222")
	ui.Overlay(c, func() {
		panel := ui.Box(c.Key(key)).Absolute().Left(x).Top(y).Size(w, h).PassThrough()
		ease := ui.CubicBezier(0, 0, .58, 1) // ease-out
		if !open {
			ease = ui.CubicBezier(.42, 0, 1, 1) // ease-in
		}
		v := t.pres.progress(panel, open, 150*time.Millisecond, ease)
		panel.Opacity(0.9 * v).Children(func() {
			ax := min(max(cx-x-4, 3), w-11)
			// Only the half outside the panel: opacity is per element, so
			// an overlapping half would darken the panel.
			clip := ui.Box(c).Absolute().Left(ax-2).Size(12, 6).Clip()
			ay := float32(-4)
			if below {
				clip.Top(-6)
				ay = 2
			} else {
				clip.Top(h)
			}
			clip.Children(func() {
				ui.Box(c).Absolute().Left(2).Top(ay).Size(8, 8).Background(bg).Rotate(45)
			})
			ui.Box(c).Absolute().Left(0).Top(0).Size(w, h).Radius(3).Background(bg).Padding(sgStep8, sgStep16).Children(func() {
				ui.Text(c, t.text).FontSize(fs).LineHeight(czDenLH()).TextColor(ui.Hex("#ffffff")).MaxLines(1)
			})
		})
	})
}

// ---- Activity heatmap ----

const (
	usSBlock     = 11
	usSBlockR    = 2.5
	usSBlockStep = 14 // a day and the gap to the next
	usSLabelH    = 20 // the months' line over the days
	// usSHeatBarH is the overlay scroll bar's track (ScrollbarWidth 4 +
	// 6), kept clear under the calendar's days.
	usSHeatBarH = 10

	usSCostH    = 96 // the dearest day's bar
	usSCostMin  = 2  // a day that cost next to nothing, or nothing
	usSCostGap  = 3
	usSBarsMax  = 10
	usSCostColW = 56 // the costs' column beside the bars' names
)

// usSWeeks is groupByWeeks: the days, holes filled with zero days, in
// Sunday-first columns, the first padded before its first day.
func usSWeeks(data []api.UsageActivity) [][]*api.UsageActivity {
	if len(data) == 0 {
		return nil
	}
	byDate := map[string]*api.UsageActivity{}
	for i := range data {
		byDate[data[i].Date] = &data[i]
	}
	first, err1 := time.Parse("2006-01-02", data[0].Date)
	last, err2 := time.Parse("2006-01-02", data[len(data)-1].Date)
	if err1 != nil || err2 != nil || last.Before(first) {
		return nil
	}
	var days []*api.UsageActivity
	for i := 0; i < int(first.Weekday()); i++ {
		days = append(days, nil)
	}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		k := d.Format("2006-01-02")
		if a := byDate[k]; a != nil {
			days = append(days, a)
		} else {
			days = append(days, &api.UsageActivity{Date: k})
		}
	}
	var weeks [][]*api.UsageActivity
	for i := 0; i < len(days); i += 7 {
		weeks = append(weeks, days[i:min(i+7, len(days))])
	}
	return weeks
}

type usSMonthLabel struct {
	week  int
	month time.Month
}

// usSMonthLabels is getMonthLabels: a label where a week's first day
// starts a month, the first and last dropped with under three weeks.
func usSMonthLabels(weeks [][]*api.UsageActivity) []usSMonthLabel {
	var out []usSMonthLabel
	for i, w := range weeks {
		for _, d := range w {
			if d == nil {
				continue
			}
			t, err := time.Parse("2006-01-02", d.Date)
			if err != nil {
				break
			}
			if len(out) == 0 || out[len(out)-1].month != t.Month() {
				out = append(out, usSMonthLabel{i, t.Month()})
			}
			break
		}
	}
	var kept []usSMonthLabel
	for i, l := range out {
		switch {
		case i == 0:
			if len(out) > 1 && out[1].week-l.week >= 3 {
				kept = append(kept, l)
			}
		case i == len(out)-1:
			if len(weeks)-l.week >= 3 {
				kept = append(kept, l)
			}
		default:
			kept = append(kept, l)
		}
	}
	return kept
}

// usSHeatmap is the year in days, scrolled to its end as data comes, a
// tip on each day.
func (a *App) usSHeatmap(c *ui.Context, p *theme.Palette, st *usSState, data []api.UsageActivity) {
	weeks := usSWeeks(data)
	if len(weeks) == 0 {
		return
	}
	colors := []ui.Color{p.Muted, usSInk(p, .2), usSInk(p, .38), usSInk(p, .6), usSInk(p, .85)}
	gridW := float32(len(weeks)*usSBlockStep - (usSBlockStep - usSBlock))
	gridH := float32(usSLabelH + 7*usSBlockStep - (usSBlockStep - usSBlock))
	var total float64
	for _, d := range data {
		total += d.Count
	}
	tokens := strings.ToLower(i18n.T("settings.usage.tokens", "Tokens"))
	if st.heatPin {
		if st.heat.MaxX > 0 {
			st.heat.X = float32(math.Floor(float64(st.heat.MaxX)))
			st.heatPin = false
		} else {
			st.heat.X = math.MaxFloat32
		}
	}
	block := func(k any, col ui.Color) ui.Element {
		return ui.Box(c.Key(k)).Size(usSBlock, usSBlock).Radius(usSBlockR).Background(col)
	}
	caption := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
	}
	// Only the calendar scrolls. Its scroll bar floats over the bottom of
	// what it scrolls, so a strip as tall as the bar's track is kept under
	// the days, and the footer sits outside, as wide as the window lets
	// it: with the footer inside, a narrow window drew the bar across the
	// total and the legend, and scrolled them off with the grid.
	ui.Column(c).Children(func() {
		ui.ScrollHorizontal(c.Key("heat")).TrackScroll(&st.heat).Children(func() {
			ui.Box(c).Padding(0, 0, usSHeatBarH, 0).Shrink(0).Children(func() {
				ui.Box(c).Size(gridW, gridH).Children(func() {
					for _, l := range usSMonthLabels(weeks) {
						caption(fxPaMonthShort(l.month)).Key("m" + strconv.Itoa(l.week)).Absolute().Left(float32(l.week * usSBlockStep)).Top(0)
					}
					for wi, w := range weeks {
						for di, d := range w {
							if d == nil {
								continue
							}
							lvl := min(max(d.Level, 0), 4)
							b := block(d.Date, colors[lvl]).Absolute().
								Left(float32(wi * usSBlockStep)).Top(float32(usSLabelH + di*usSBlockStep))
							if b.Hovered() {
								st.heatTip.show(b.Bounds(), fmt.Sprintf("%s: %s %s", d.Date, usSFormatNumber(d.Count), tokens))
							}
						}
					}
				})
			})
		})
		// Footer: the total on the left, the legend on the right.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgStep8).Children(func() {
			caption(usSLocale(total) + " " + i18n.T("settings.usage.tokensInPeriod", "tokens in the past year")).Shrink(1).MinWidth(0)
			ui.Row(c).Gap(usSBlockStep - usSBlock).AlignItems(ui.Center).Shrink(0).Children(func() {
				caption(i18n.T("settings.usage.less", "Less")).Margin(0, sgStep2, 0, 0)
				for i, col := range colors {
					block(i, col)
				}
				caption(i18n.T("settings.usage.more", "More")).Margin(0, 0, 0, sgStep2)
			})
		})
	})
	st.heatTip.draw(c, "heat-tip")
}

// ---- by provider, by model ----

type usSBar struct {
	name   string
	value  float64
	status string
}

// usSBars are the usSBarsMax dearest of data: the name, its part of the
// whole, its cost, over a bar against the dearest.
func (a *App) usSBars(c *ui.Context, p *theme.Palette, st *usSState, id string, data []usSBar) {
	top, total := 0.0, 0.0
	for _, d := range data {
		top, total = max(top, d.value), total+d.value
	}
	ui.Column(c).Gap(sgStep12).Children(func() {
		for i, d := range data[:min(len(data), usSBarsMax)] {
			part := ""
			if d.value > 0 {
				part = fmt.Sprintf("%.0f%%", d.value/total*100)
			}
			usSBarRow(c.Key(i), p, d.name, part, d.value, top, func() {
				a.usSCostValue(c, p, st, fmt.Sprintf("%s-%d", id, i), d.value, d.status)
			})
		}
	})
}

// usSCostChart is what each day cost.
func (a *App) usSCostChart(c *ui.Context, p *theme.Palette, st *usSState, data []api.UsageByDate) {
	days := make([]usSDay, len(data))
	for i, d := range data {
		days[i] = usSDay{d.Date, d.Cost, usSFormatCost(d.Cost)}
	}
	usSDayChart(c, p, &st.chartTip, "chart-tip", days, 0.001)
}

// usSBarRow is one of a card's bars, v against the longest, top: its name,
// a quiet note and its value over it. It returns the name.
func usSBarRow(c *ui.Context, p *theme.Palette, name, note string, v, top float64, value func()) (text ui.Element) {
	ui.Column(c).Gap(sgTight).Children(func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			text = ui.Text(c, name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
			if note != "" {
				ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
			}
			ui.Row(c).MinWidth(usSCostColW).Justify(ui.End).Shrink(0).Children(value)
		})
		frac := float32(0)
		if top > 0 {
			frac = float32(v / top)
		}
		usSTrack(c, p, frac)
	})
	return text
}

// usSDay is a day of a usSDayChart: text is what its tip says.
type usSDay struct {
	date  string
	value float64
	text  string
}

// usSDayChart is a bar a day, the highest day usSCostH tall (or least,
// when no day reaches it), over the first and the last date. The whole
// column of a day answers the pointer: a low day's bar is a hair high.
func usSDayChart(c *ui.Context, p *theme.Palette, tip *usSTip, key string, days []usSDay, least float64) {
	top := least
	for _, d := range days {
		top = max(top, d.value)
	}
	gap := float32(usSCostGap)
	if len(days) > 60 {
		gap = sgBarGap
	}
	ui.Column(c).Gap(sgTight).Children(func() {
		ui.Row(c.Key("cost")).Height(usSCostH).Gap(gap).Children(func() {
			for _, d := range days {
				col := ui.Column(c.Key(d.date)).Grow(1).Basis(0).MinWidth(0).Justify(ui.End)
				h, ink := max(float32(d.value/top)*usSCostH, usSCostMin), float32(.28)
				if d.value <= 0 {
					ink = .1
				}
				var bar ui.Element
				col.Children(func() { bar = ui.Box(c).Height(h).Radius(min(sgStep2, h/2)) })
				if col.Hovered() {
					ink = .6
					tip.show(bar.Bounds(), d.date+": "+d.text)
				}
				bar.Background(usSInk(p, ink)).Transition(colorFade(hoverDuration))
			}
		})
		ui.Row(c).Justify(ui.SpaceBetween).Children(func() {
			for i, d := range []string{days[0].date, days[len(days)-1].date} {
				ui.Text(c.Key(i), d).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
			}
		})
	})
	tip.draw(c, key)
}
