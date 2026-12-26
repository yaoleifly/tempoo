package app

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// RTKSavingsSettings.tsx: the Programmatic Tool Calling card (when the
// server has PTC stats), then either the empty state or the RTK overview
// (efficiency gauge + six metrics), the 30-day bar chart, the per-command
// breakdown and the recent-commands table.

func init() { settingsPages["rtkSavings"] = (*App).settingsRtk }

const rtkDedupe = 10 * time.Second // useSWR dedupingInterval

type rtkState struct {
	rtk     *api.RtkStats
	rtkIn   bool
	rtkDone bool // a fetch has answered (isLoading is over)
	rtkAt   time.Time

	ptc   *api.PtcStats
	ptcIn bool
	ptcAt time.Time

	gauge    *ui.SVG
	gaugeFor string

	tableNat [4]float32 // the recent table's widest cell per column
}

// Tailwind v4's palette, as the tab's classes name it.
var (
	rtkEmerald = ui.Hex("#7da991")
	rtkCyan    = ui.Hex("#7cabb9")
	rtkBlue    = ui.Hex("#7089b0")
	rtkViolet  = ui.Hex("#857ba9")
	rtkFuchsia = ui.Hex("#a986ae")
	rtkAmber   = ui.Hex("#cba887")
	rtkRose    = ui.Hex("#b57d7f")
	rtkTeal    = ui.Hex("#7aaba1")
)

func (a *App) rtkFetch(st *rtkState, mounted bool) {
	client := a.client
	if client == nil {
		return
	}
	now := time.Now()
	if !st.rtkIn && (st.rtkAt.IsZero() || mounted && now.Sub(st.rtkAt) >= rtkDedupe) {
		st.rtkIn, st.rtkAt = true, now
		go func() {
			d, err := client.RtkStats(a.ctx)
			a.update(func() {
				st.rtkIn, st.rtkDone = false, true
				if err == nil {
					st.rtk = d
				}
			})
		}()
	}
	if !st.ptcIn && (st.ptcAt.IsZero() || mounted && now.Sub(st.ptcAt) >= rtkDedupe) {
		st.ptcIn, st.ptcAt = true, now
		go func() {
			d, err := client.PtcStats(a.ctx)
			a.update(func() {
				st.ptcIn = false
				if err == nil {
					st.ptc = d
				}
			})
		}()
	}
}

// rtkNumber is formatNumber.
func rtkNumber(n float64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", n/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", n/1_000)
	}
	return g3FormatNum(n)
}

func rtkPct(p float64) string { return fmt.Sprintf("%.1f%%", p) }

func rtkMs(ms float64) string {
	// By what is shown: 59,960ms is "1.0m", not "60.0s" (after T3Code #29395).
	switch {
	case ms >= 59_950:
		return fmt.Sprintf("%.1fm", ms/60_000)
	case math.Round(ms) >= 1_000:
		return fmt.Sprintf("%.1fs", ms/1_000)
	}
	return g3FormatNum(ms) + "ms"
}

// rtkWhen is toLocaleString(undefined, {month:'short', day:'numeric',
// hour:'2-digit', minute:'2-digit'}) in en-US: "Oct 5, 03:14 PM".
func rtkWhen(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return fxSysDayHM(t.Local(), false) // system locale (fx_sysdates.go)
}

// rtkSwitch turns RTK off and on (advanced.rtkEnabled, default on): off,
// rtkBridge.ts rewrites no command and the model reads each one's full
// output. (Discord: humorce)
func (a *App) rtkSwitch(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	sGroup(c.Key("rtk-switch"), p, "", func() {
		a.sw.toggleRow(c, p, "settings-rtk-enabled", "advanced.rtkEnabled",
			T("settings.rtk.enable", "Compress command output with RTK"),
			T("settings.rtk.enableDesc", "Off: commands run as written and their full output goes back to the model"), false)
	})
}

func (a *App) settingsRtk(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := pageState[rtkState](&a.sw, "rtkSavings")
	page := ui.Column(c.Key("rtk-page")).Gap(sgCardGap) // sgStack, kept for g3Mounted
	a.rtkFetch(st, g3Mounted(page))

	if !st.rtkDone {
		// isLoading: the centered spinner.
		page.Children(func() {
			a.rtkSwitch(c, p)
			sgBlock(c, func() {
				ui.Column(c).Height(sgLoadingH).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					sp := ui.Box(c.Key("spin")).Size(26, 26).Radius(13).BorderWidth(0, 0, 1.625, 0).BorderColor(p.Primary).Margin(0, 0, sgStackY, 0)
					sp.Spinning("spin", time.Second)
					ui.Text(c, T("common.loading", "Loading...")).FontSize(13).LineHeight(1.4).TextColor(p.MutedForeground)
				})
			})
		})
		return
	}

	stats := st.rtk
	hasData := stats != nil && stats.Available && stats.Summary.TotalCommands > 0
	page.Children(func() {
		a.rtkSwitch(c, p)
		if st.ptc != nil && st.ptc.Available {
			a.rtkPtcCard(c, p, st.ptc)
		}
		if !hasData {
			rtkCard(c.Key("empty"), p, func() {
				ui.Column(c).Padding(2*sgEmptyPadY, 0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, siRtkZap).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.4)).Margin(0, 0, sgStackY, 0)
					ui.Text(c, T("settings.rtk.noData", "No savings data yet")).FontSize(swTitleSize).FontWeight(500).LineHeight(swTitleLH / swTitleSize).TextColor(p.MutedForeground)
					ui.Text(c, T("settings.rtk.noDataDesc", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground.Alpha(0.7)).
						TextAlign(ui.Center).MaxWidth(364).Margin(sgHintY, 0, 0, 0)
				})
			})
			return
		}
		a.rtkOverview(c, p, st, stats)
		if len(stats.Daily) > 0 {
			rtkCard(c.Key("daily"), p, func() {
				rtkHeader(c, p, nil, ui.Color{}, T("settings.rtk.dailySavings", "Daily Savings"), T("settings.rtk.dailySavingsDesc", ""))
				rtkContent(c, func() {
					rtkDailyChart(c, p, stats.Daily)
					ui.Row(c).Justify(ui.SpaceBetween).Margin(sgHintY, 0, 0, 0).Children(func() {
						ui.Text(c, stats.Daily[0].Date).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						ui.Text(c, stats.Daily[len(stats.Daily)-1].Date).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				})
			})
		}
		if len(stats.ByCommand) > 0 {
			rtkCard(c.Key("bycmd"), p, func() {
				rtkHeader(c, p, nil, ui.Color{}, T("settings.rtk.byCommand", "Savings by Command"), T("settings.rtk.byCommandDesc", ""))
				rtkContent(c, func() { rtkCommandChart(c, p, stats.ByCommand) })
			})
		}
		if len(stats.Recent) > 0 {
			rtkCard(c.Key("recent"), p, func() {
				rtkHeader(c, p, nil, ui.Color{}, T("settings.rtk.recentCommands", "Recent Commands"), T("settings.rtk.recentCommandsDesc", ""))
				rtkContent(c, func() { rtkRecentTable(c, p, st, stats.Recent) })
			})
		}
	})
}

// rtkCard is a settings card (sgCard): its header over its content,
// sgStackY apart.
func rtkCard(c *ui.Context, p *theme.Palette, fn func()) ui.Element {
	return sgCard(c, p, fn)
}

// rtkHeader is CardHeader: a leading-none semibold CardTitle (with an
// 18px icon) over a text-sm muted CardDescription, 1.5 apart.
func rtkHeader(c *ui.Context, p *theme.Palette, icon *ui.SVG, iconColor ui.Color, title, desc string) {
	ui.Column(c).Gap(sgIconX).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(18, 18).TextColor(iconColor).Shrink(0)
			}
			ui.Text(c, title).FontSize(13).FontWeight(600).LineHeight(1).TextColor(p.Foreground)
		})
		ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
	})
}

// rtkContent is CardContent.
func rtkContent(c *ui.Context, fn func()) {
	ui.Column(c).Children(fn)
}

// rtkMetric is MetricCard.
func rtkMetric(c *ui.Context, p *theme.Palette, icon *ui.SVG, iconColor ui.Color, label, value string) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(sgListItemPad).Gap(sgTight).Radius(sgRadius).Border(sgRule, p.Border).Background(sgCardBG(p)).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(16, 16).TextColor(iconColor).Shrink(0)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
		ui.Text(c, value).FontSize(16.25).FontWeight(700).LineHeight(22.75 / 16.25).TextColor(p.Foreground).FontFeatures("tnum").MaxLines(1)
	})
}

func (a *App) rtkPtcCard(c *ui.Context, p *theme.Palette, d *api.PtcStats) {
	T := i18n.T
	rtkCard(c.Key("ptc"), p, func() {
		rtkHeader(c, p, siRtkCodeXml, rtkEmerald, T("settings.rtk.ptcTitle", "Programmatic Tool Calling"), T("settings.rtk.ptcDesc", ""))
		rtkContent(c, func() {
			ui.Row(c).Gap(sgStackY).Children(func() {
				rtkMetric(c, p, siRtkZap, rtkEmerald, T("settings.rtk.ptcTokensSaved", "Tokens Saved"), rtkNumber(d.TotalSavedTokens))
				rtkMetric(c, p, siRtkSparkles, rtkCyan, T("settings.rtk.ptcRuns", "Scripts Run"), rtkNumber(d.TotalRuns))
				rtkMetric(c, p, siRtkLayers, rtkBlue, T("settings.rtk.ptcToolCalls", "Tool Calls"), rtkNumber(d.TotalToolCalls))
				rtkMetric(c, p, siRtkTrendingDown, rtkViolet, T("settings.rtk.ptcResultTokens", "Results Processed"), rtkNumber(d.TotalResultTokens))
			})
		})
	})
}

func (a *App) rtkOverview(c *ui.Context, p *theme.Palette, st *rtkState, stats *api.RtkStats) {
	T := i18n.T
	sum := stats.Summary
	ratio := 0.0
	if sum.TotalInputTokens != 0 {
		ratio = sum.TotalSavedTokens / sum.TotalInputTokens * 100
	}
	rtkCard(c.Key("overview"), p, func() {
		rtkHeader(c, p, siRtkSparkles, rtkEmerald, T("settings.rtk.overview", "RTK Compression Overview"), T("settings.rtk.overviewDesc", ""))
		rtkContent(c, func() {
			// grid md:grid-cols-3 gap-6: the gauge, then the metrics spanning two.
			ui.Row(c).Gap(sgRowGapX).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					a.rtkGauge(c, p, st, ratio)
				})
				ui.Column(c).Grow(2).Basis(sgRowGapX).MinWidth(0).Gap(sgStackY).Children(func() {
					ui.Row(c).Gap(sgStackY).Children(func() {
						rtkMetric(c, p, siRtkZap, rtkEmerald, T("settings.rtk.tokensSaved", "Tokens Saved"), rtkNumber(sum.TotalSavedTokens))
						rtkMetric(c, p, siRtkTerminal, rtkBlue, T("settings.rtk.commands", "Commands"), rtkNumber(sum.TotalCommands))
						rtkMetric(c, p, siRtkTrendingDown, rtkCyan, T("settings.rtk.avgSavings", "Avg Savings"), rtkPct(sum.AvgSavingsPct))
					})
					ui.Row(c).Gap(sgStackY).Children(func() {
						rtkMetric(c, p, siRtkArrowDownToLine, rtkViolet, T("settings.rtk.inputTokens", "Input Tokens"), rtkNumber(sum.TotalInputTokens))
						rtkMetric(c, p, siRtkArrowUpFromLine, rtkFuchsia, T("settings.rtk.outputTokens", "Output Tokens"), rtkNumber(sum.TotalOutputTokens))
						rtkMetric(c, p, siRtkClock, rtkAmber, T("settings.rtk.avgTime", "Avg Time"), rtkMs(sum.AvgTimeMs))
					})
				})
			})
		})
	})
}

// rtkTier is the gauge's and the chart's color by savings percentage.
func rtkTier(pct float64) ui.Color {
	switch {
	case pct >= 70:
		return rtkEmerald
	case pct >= 40:
		return rtkCyan
	}
	return rtkBlue
}

// rtkArc is the gauge path "M 14 70 A 56 56 0 0 1 126 70" from length l0
// to l1 along it.
func rtkArc(l0, l1 float64) string {
	const r = 56.0
	pt := func(l float64) (float64, float64) {
		th := math.Pi - l/r // from the left end, over the top
		return 70 + r*math.Cos(th), 70 - r*math.Sin(th)
	}
	x0, y0 := pt(l0)
	x1, y1 := pt(l1)
	return fmt.Sprintf(`<path d="M %.3f %.3f A 56 56 0 0 1 %.3f %.3f"/>`, x0, y0, x1, y1)
}

// rtkGauge is EfficiencyGauge. Its dash pattern is measured on a radius
// of 52 while the arc has one of 56, as the TSX has it: the filled run
// is pct of 52π long, and under ~8% the next dash shows at the arc's
// right end. Both are drawn as they render.
func (a *App) rtkGauge(c *ui.Context, p *theme.Palette, st *rtkState, pct float64) {
	clamped := math.Min(math.Max(pct, 0), 100)
	col := rtkTier(clamped)
	key := fmt.Sprintf("%.3f", clamped)
	if st.gauge == nil || st.gaugeFor != key {
		circ := math.Pi * 52
		total := math.Pi * 56
		offset := circ - clamped/100*circ
		var fill string
		if end := circ - offset; end > 0 {
			fill += rtkArc(0, end)
		} else {
			fill += `<path d="M 14 70 L 14 70"/>` // the zero-length dash's round cap
		}
		if start := 2*circ - offset; start < total {
			fill += rtkArc(start, total)
		}
		st.gauge = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="140" height="80" viewBox="0 0 140 80" fill="none" stroke="currentColor" stroke-width="10" stroke-linecap="round">` + fill + `</svg>`))
		st.gaugeFor = key
	}
	ui.Column(c).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
		ui.Box(c).Size(140, 80).Children(func() {
			ui.Icon(c, rtkGaugeTrack).Size(140, 80).TextColor(p.Muted).Absolute().Left(0).Top(0)
			ui.Icon(c, st.gauge).Size(140, 80).TextColor(col).Absolute().Left(0).Top(0)
		})
		ui.Column(c).AlignItems(ui.Center).Margin(-sgRtkGaugeLift, 0, 0, 0).Children(func() {
			ui.Text(c, rtkPct(clamped)).FontSize(24.375).FontWeight(700).LineHeight(29.25 / 24.375).TextColor(col).FontFeatures("tnum")
			ui.Text(c, "compression rate").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
	})
}

var rtkGaugeTrack = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="140" height="80" viewBox="0 0 140 80" fill="none" stroke="currentColor" stroke-width="10" stroke-linecap="round"><path d="M 14 70 A 56 56 0 0 1 126 70"/></svg>`)

// rtkDailyChart is DailySavingsChart: 160px of flex-1 bars, gap-px,
// colored by the day's savings, with react-tooltip's dark tip.
func rtkDailyChart(c *ui.Context, p *theme.Palette, data []api.RtkDayStats) {
	maxSaved := 1.0
	for _, d := range data {
		maxSaved = math.Max(maxSaved, d.SavedTokens)
	}
	const h = 160 // h-[160px]: px stay px in the shell
	ui.Row(c).Height(h).AlignItems(ui.End).Gap(sgRule).Children(func() {
		for _, d := range data {
			col := rtkBlue
			if d.SavingsPct >= 70 {
				col = rtkEmerald
			} else if d.SavingsPct >= 40 {
				col = rtkCyan
			}
			bh := math.Max(d.SavedTokens/maxSaved*h, 2)
			bar := ui.Box(c.Key(d.Date)).Grow(1).Basis(0).Height(float32(bh)).Radius(sgTagRadius, sgTagRadius, 0, 0)
			if bar.Hovered() {
				bar.Background(col)
			} else {
				bar.Background(col.Alpha(0.7))
			}
			bar.Transition(colorFade(hoverDuration))
			tip := fmt.Sprintf("%s: %s tokens saved (%s)", d.Date, rtkNumber(d.SavedTokens), rtkPct(d.SavingsPct))
			if bar.Hovered() {
				m1RtkTip.show(bar.Bounds(), tip) // m1_rtktip.go: react-tooltip's fade in and out
			}
		}
	})
	m1RtkTip.draw(c, "rtk-chart-tip")
}

var rtkCmdColors = []ui.Color{rtkEmerald, rtkCyan, rtkBlue, rtkViolet, rtkFuchsia, rtkAmber, rtkRose, rtkTeal}

// rtkCommandChart is CommandBreakdownChart.
func rtkCommandChart(c *ui.Context, p *theme.Palette, data []api.RtkCommandStats) {
	maxSaved := 1.0
	for _, d := range data {
		maxSaved = math.Max(maxSaved, d.SavedTokens)
	}
	ui.Column(c).Gap(sgListItemPad).Children(func() {
		for i, d := range data {
			ui.Column(c.Key(d.Command)).Gap(sgTight).Children(func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Baseline).Gap(sgIconX).Children(func() {
					ui.Text(c, d.Command).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MinWidth(0)
					ui.RichText(c).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).FontFeatures("tnum").Shrink(0).Children(func() {
						ui.Text(c, rtkNumber(d.SavedTokens)+" ")
						ui.Text(c, "("+rtkPct(d.AvgSavingsPct)+")").FontSize(textXs).FontWeight(400).TextColor(p.MutedForeground)
					})
				})
				track := ui.Box(c).Height(sgDotSm).Radius(sgDotSm / 2).Background(p.Muted).Clip()
				w := fadeValue(track, fgKey{}, float32(d.SavedTokens/maxSaved*100), hoverDuration)
				track.Children(func() {
					ui.Box(c).Height(sgDotSm).Radius(sgDotSm / 2).WidthPercent(w).Background(rtkCmdColors[i%len(rtkCmdColors)])
				})
			})
		}
	})
}

// rtkRecentTable is the recent-commands table. An auto-layout w-full
// table gives each column its widest cell and shares the rest of the
// width out in proportion to those widths; the widths are measured from
// the previous frame's text.
func rtkRecentTable(c *ui.Context, p *theme.Palette, st *rtkState, rows []api.RtkRecentCommand) {
	T := i18n.T
	const ncol = 4
	heads := [ncol]string{T("settings.rtk.time", "Time"), T("settings.rtk.command", "Command"), T("settings.rtk.saved", "Saved"), T("settings.rtk.reduction", "Reduction")}
	pad := [ncol]float32{sgCellPadX, sgCellPadX, sgCellPadX, 0}
	cell := func(ci int, r api.RtkRecentCommand) ui.Element {
		switch ci {
		case 0:
			return ui.Text(c, rtkWhen(r.Timestamp)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).FontFeatures("tnum").MaxLines(1)
		case 1:
			// font-mono text-xs truncate, in the row's text-sm line. Its
			// max-w-[200px] does nothing on a table cell: the column takes
			// the whole command's width.
			return ui.Text(c, r.OriginalCmd).Font(theme.FontMono).FontSize(textXs).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
		case 2:
			return ui.Text(c, rtkNumber(r.SavedTokens)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).FontFeatures("tnum")
		}
		tier := p.MutedForeground
		if r.SavingsPct >= 70 {
			tier = rtkEmerald
		} else if r.SavingsPct >= 30 {
			tier = rtkCyan
		}
		return ui.Text(c, rtkPct(r.SavingsPct)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(tier).FontFeatures("tnum")
	}

	var nat [ncol]float32
	measure := func(ci int, e ui.Element) {
		if w := e.LayoutBounds().W; w > nat[ci] {
			nat[ci] = w
		}
	}
	table := ui.Column(c.Key("rtk-table"))
	avail := table.LayoutBounds().W
	var widths [ncol]float32
	known := avail > 0 && st.tableNat[0] > 0
	if known {
		var sum float32
		for ci := range widths {
			sum += st.tableNat[ci] + pad[ci]
		}
		extra := avail - sum
		for ci := range widths {
			widths[ci] = st.tableNat[ci] + pad[ci]
			if extra > 0 && sum > 0 {
				widths[ci] += extra * (st.tableNat[ci] + pad[ci]) / sum
			}
		}
	}
	row := func(key string, border ui.Color, padTop, padBottom float32, fn func(ci int) ui.Element) {
		r := ui.Row(c.Key(key)).AlignItems(ui.Center)
		if border != (ui.Color{}) {
			r.BorderWidth(0, 0, sgRule, 0).BorderColor(border)
		}
		r.Children(func() {
			for ci := 0; ci < ncol; ci++ {
				cl := ui.Column(c).Padding(padTop, pad[ci], padBottom, 0).MinWidth(0)
				if ci >= 2 {
					cl.AlignItems(ui.End)
				} else {
					cl.AlignItems(ui.Start)
				}
				if known {
					cl.Width(widths[ci]).Shrink(0)
				} else {
					cl.Grow(1).Basis(0)
				}
				cl.Children(func() { measure(ci, fn(ci)) })
			}
		})
	}
	table.Children(func() {
		// border-collapse halves the rule under the head into the row.
		row("head", p.Border, 0, sgCellPadY, func(ci int) ui.Element {
			return ui.Text(c, heads[ci]).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1)
		})
		for ri, r := range rows {
			border, pb := p.Border.Alpha(0.5), float32(sgCellPadY)
			if ri == len(rows)-1 {
				border, pb = ui.Color{}, sgCellPadY
			}
			row(fmt.Sprint("row", ri), border, sgCellPadY, pb, func(ci int) ui.Element { return cell(ci, r) })
		}
	})
	if nat != st.tableNat {
		st.tableNat = nat
		c.After(time.Millisecond)
	}
}
