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

// The Usage page: the period over what it cost, the year's activity, the
// cost day by day, by provider and by model, and the figures of each
// model. The charts are in settings_usage_charts.go.

func init() { settingsPages["usage"] = (*App).settingsUsage }

// usSState is the Usage section's state: SWR's cache of the stats by
// period and the migration status it polls.
type usSState struct {
	started bool
	period  string
	filter  string             // ux25_usagefilter.go: "", "p:<provider>" or "m:<provider>\x00<model>"
	known   []api.UsageByModel // every model seen unfiltered, for the filter's menu
	last    string             // the key of the stats last shown

	stats   map[string]*api.UsageStats
	errs    map[string]error
	loading map[string]bool
	fetched map[string]time.Time

	mig       *api.UsageMigrationStatus
	migStatus string // the last status seen, for the completed refresh

	heat     ui.ScrollState
	heatPin  bool // scroll the heatmap to its end once laid out
	heatTip  usSTip
	chartTip usSTip
	costTips map[string]*usSCostTip
	tableW   float32 // the table's width as last laid out
}

const (
	usSPeriodW = 180 // the period's menu
	usSTrackH  = 4   // a bar's thickness
)

// usSPeriods are the period menu's values, in its order.
var usSPeriods = []string{"day", "week", "month", "year", "all"}

func (a *App) settingsUsage(c *ui.Context, p *theme.Palette) {
	st := pageState[usSState](&a.sw, "usage")
	if !st.started {
		st.started = true
		st.period = "month"
		a.usSFetchMigration(st)
		a.usSFetchStats(st, st.period, false)
	}
	// ⌘⇧1–5 pick the period, in the menu's order (T3Code's
	// usage.period.day … quarter).
	for i, v := range usSPeriods {
		if c.Shortcut(ui.Cmd|ui.Shift, ui.Key1+ui.Key(i)) && v != st.period {
			st.period = v
			a.usSFetchStats(st, v, false)
		}
	}
	T := i18n.T
	key := usSKey(st.period, st.filter)
	data, err := st.stats[key], st.errs[key]
	if data == nil && err == nil && st.stats[st.last] != nil {
		data = st.stats[st.last] // the last answer stays up while the next one loads
	} else if data != nil {
		st.last = key
	}
	sgStack(c, func() {
		sgToolbar(c, func() {
			ui.Box(c).Grow(1)
			a.ux25UsageFilter(c, p, st) // ux25_usagefilter.go
			ui.Box(c.Key("period")).Width(usSPeriodW).Children(func() {
				opts := []selOpt{
					{"day", T("settings.usage.today", "Today")},
					{"week", T("settings.usage.thisWeek", "This week")},
					{"month", T("settings.usage.thisMonth", "This month")},
					{"year", T("settings.usage.thisYear", "This year")},
					{"all", T("settings.usage.allTime", "All time")},
				}
				if v, ok := a.sw.sSelect(c, p, "usage-period", st.period, opts); ok && v != st.period {
					st.period = v
					a.usSFetchStats(st, v, false)
				}
			})
		})
		a.usSMigrationBanner(c, p, st)
		switch {
		case err != nil: // a2: `if (error)` comes before the data, as UsageSettings.tsx:259
			sGroup(c.Key("error"), p, "", func() {
				sEmptyRow(c, p, T("common.error", "Error"), d6ErrText(err))
			})
			return
		case data == nil:
			sGroup(c.Key("loading"), p, "", func() { sLoadingRow(c, p) })
			return
		case data.Summary.MessageCount == 0:
			sGroup(c.Key("empty"), p, "", func() {
				sEmptyRow(c, p, T("settings.usage.noData", "No usage data"), T("settings.usage.noDataDesc", ""))
			})
		default:
			a.usSSummary(c, p, data)
		}
		if len(data.ActivityData) > 0 {
			usSCard(c.Key("heatmap"), p, T("settings.usage.activityHeatmap", "Activity"), func() {
				a.usSHeatmap(c, p, st, data.ActivityData)
			})
		}
		if len(data.ByDate) > 1 {
			usSCard(c.Key("cost-time"), p, T("settings.usage.costOverTime", "Cost over time"), func() {
				a.usSCostChart(c, p, st, data.ByDate)
			})
		}
		a.usSBreakdown(c, p, st, data)
		if len(data.ByModel) > 0 {
			sgSection(c.Key("detail"), p, T("settings.usage.detailedStats", "Details"), func() {
				sgCardBox(c, p).Clip().Children(func() { a.usSTable(c, p, st, data.ByModel) })
			})
		}
	})
}

// ---- data ----

// usSLive reports whether st is still the open Settings window's Usage
// state, for answers and timers that come after it closed.
func (a *App) usSLive(st *usSState) bool {
	v, ok := a.sw.pages["usage"].(*usSState)
	return ok && v == st
}

// usSFetchStats is SWR's fetch of ['usage-stats', period]: deduped for 30
// seconds unless force, and asked again every 1.5s while the server says
// the price list is not ready.
func (a *App) usSFetchStats(st *usSState, period string, force bool) {
	filter := st.filter
	key := usSKey(period, filter)
	if a.client == nil || st.loading[key] {
		return
	}
	if !force && st.stats[key] != nil && time.Since(st.fetched[key]) < 30*time.Second {
		return
	}
	if st.loading == nil {
		st.loading = map[string]bool{}
		st.stats = map[string]*api.UsageStats{}
		st.errs = map[string]error{}
		st.fetched = map[string]time.Time{}
	}
	st.loading[key] = true
	client := a.client
	pid, mid := usSParseFilter(filter)
	go func() {
		r, err := client.UsageStatsFor(a.ctx, period, pid, mid)
		a.update(func() {
			st.loading[key] = false
			st.fetched[key] = time.Now()
			if err != nil {
				// SWR keeps the last data beside the error; the page shows
				// the error only when there is none.
				st.errs[key] = err
				return
			}
			st.errs[key] = nil
			st.stats[key] = r
			if filter == "" {
				usSRemember(st, r.ByModel)
			}
			// ActivityHeatmapContainer scrolls to its end as each render
			// hands it a new calendarData.
			if period == st.period && filter == st.filter {
				st.heatPin = true
			}
			if r.PricingReady != nil && !*r.PricingReady {
				time.AfterFunc(1500*time.Millisecond, func() {
					a.update(func() {
						if a.usSLive(st) && st.period == period && st.filter == filter {
							a.usSFetchStats(st, period, true)
						}
					})
				})
			}
		})
	}()
}

// usSFetchMigration is the 'usage-migration-status' SWR: polled every
// second while the migration runs; as it reports completed the stats are
// fetched again.
func (a *App) usSFetchMigration(st *usSState) {
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		m, err := client.UsageMigrationStatus(a.ctx)
		a.update(func() {
			if !a.usSLive(st) {
				return
			}
			if err == nil {
				st.mig = m
				if m.Status != st.migStatus {
					st.migStatus = m.Status
					if m.Status == "completed" {
						a.usSFetchStats(st, st.period, true)
					}
				}
			}
			if st.mig != nil && st.mig.Status == "running" {
				time.AfterFunc(time.Second, func() {
					a.update(func() {
						if a.usSLive(st) {
							a.usSFetchMigration(st)
						}
					})
				})
			}
		})
	}()
}

// ---- formatting ----

// usSFormatNumber is formatNumber: 1.2M, 3.4K, else toLocaleString.
func usSFormatNumber(n float64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(n/1_000_000, 'f', 1, 64) + "M"
	case n >= 1_000:
		return strconv.FormatFloat(n/1_000, 'f', 1, 64) + "K"
	}
	return usSLocale(n)
}

// usSFormatCost is formatCost: four decimals under a cent, three under a
// dollar, else two.
func usSFormatCost(c float64) string {
	switch {
	case c < 0.01:
		return fmt.Sprintf("$%.4f", c)
	case c < 1:
		return fmt.Sprintf("$%.3f", c)
	}
	return fmt.Sprintf("$%.2f", c)
}

// usSLocale is Number.prototype.toLocaleString in en-US: grouped
// thousands and at most three decimals.
func usSLocale(n float64) string {
	neg := n < 0
	n = math.Abs(n)
	s := strconv.FormatFloat(math.Round(n*1000)/1000, 'f', -1, 64)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := b.String()
	if frac != "" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

// ---- cards ----

// usSCard is a chart's section: its name over a card holding it.
func usSCard(c *ui.Context, p *theme.Palette, title string, fn func()) ui.Element {
	return sgSection(c, p, title, func() { sgCard(c, p, fn) })
}

// usSMigrationBanner says the usage data is being moved, how far it is,
// or that it failed.
func (a *App) usSMigrationBanner(c *ui.Context, p *theme.Palette, st *usSState) {
	m := st.mig
	if m == nil || (m.Status != "running" && m.Status != "failed") {
		return
	}
	T := i18n.T
	sgCard(c.Key("migration"), p, func() {
		if m.Status == "failed" {
			ui.Column(c).Gap(sgTextY).Children(func() {
				ui.Text(c, T("settings.usage.migrationFailed", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
				if m.Error != "" {
					sDesc(c, p, m.Error, 0)
				}
			})
			return
		}
		pct := float32(min(max(m.Percentage, 0), 100))
		ui.Column(c).Gap(sgFieldY).Children(func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ui.Text(c, T("settings.usage.migratingData", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0)
				ui.Text(c, fmt.Sprintf("%s / %s", usSLocale(m.Progress), usSLocale(m.Total))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
			})
			usSTrack(c, p, pct/100)
		})
	})
}

// usSSummary is the period in one card: what it cost over what it was
// spent on.
func (a *App) usSSummary(c *ui.Context, p *theme.Palette, d *api.UsageStats) {
	T := i18n.T
	s := d.Summary
	var notes []string
	if s.IncludedModelCount > 0 {
		notes = append(notes, T("settings.usage.includedModelsNote", "{{count}} in plan", "count", usSLocale(s.IncludedModelCount)))
	}
	if s.UnknownPricingModelCount > 0 {
		notes = append(notes, T("settings.usage.unpricedModelsNote", "{{count}} unpriced", "count", usSLocale(s.UnknownPricingModelCount)))
	}
	usSFigures(c.Key("summary"), p, T("settings.usage.totalCost", "Total cost"), usSFormatCost(s.TotalCost), strings.Join(notes, " · "), []usSFigure{
		{T("settings.usage.messages", "Messages"), usSFormatNumber(s.MessageCount)},
		{T("settings.usage.inputTokens", "Input tokens"), usSFormatNumber(s.TotalInputTokens)},
		{T("settings.usage.outputTokens", "Output tokens"), usSFormatNumber(s.TotalOutputTokens)},
		{T("settings.usage.cacheRead", "Cache read"), usSFormatNumber(s.TotalCachedTokens)},
		{T("settings.usage.cacheWrite", "Cache write"), usSFormatNumber(s.TotalCacheWriteTokens)},
	})
}

// usSBreakdown is where the money went: by provider, then by model.
func (a *App) usSBreakdown(c *ui.Context, p *theme.Palette, st *usSState, d *api.UsageStats) {
	T := i18n.T
	var prov, model []usSBar
	for _, b := range d.ByProvider {
		prov = append(prov, usSBar{b.ProviderName, b.Cost, b.PricingStatus})
	}
	for _, m := range d.ByModel {
		model = append(model, usSBar{m.ModelID, m.Cost, m.PricingStatus})
	}
	// One provider is all of the total above, and its models are next.
	if len(prov) > 1 {
		usSCard(c.Key("by-provider"), p, T("settings.usage.byProvider", "By provider"), func() { a.usSBars(c, p, st, "prov", prov) })
	}
	if len(model) > 1 {
		usSCard(c.Key("by-model"), p, T("settings.usage.byModel", "By model"), func() { a.usSBars(c, p, st, "model", model) })
	}
}

// ---- table ----

// usSTable is each model's figures: a table with the auto layout, its spare width shared by the columns in proportion to
// their widest cells.
func (a *App) usSTable(c *ui.Context, p *theme.Palette, st *usSState, rows []api.UsageByModel) {
	T := i18n.T
	heads := []string{
		T("settings.usage.model", "Model"), T("settings.usage.provider", "Provider"),
		T("settings.usage.messages", "Messages"), T("settings.usage.inputTokens", "Input tokens"),
		T("settings.usage.outputTokens", "Output tokens"), T("settings.usage.cacheRead", "Cache read"),
		T("settings.usage.cacheWrite", "Cache write"), T("settings.usage.cost", "Cost"),
	}
	cells := make([][]string, len(rows))
	for i, m := range rows {
		cost := usSFormatCost(m.Cost)
		switch m.PricingStatus {
		case "included":
			cost = T("settings.usage.includedInPlan", "Included")
		case "unknown":
			cost = "—"
		}
		cells[i] = []string{m.ModelID, m.ProviderName, usSFormatNumber(m.MessageCount), usSFormatNumber(m.InputTokens),
			usSFormatNumber(m.OutputTokens), usSFormatNumber(m.CachedTokens), usSFormatNumber(m.CacheWriteTokens), cost}
	}
	// Column widths: max-content plus px-3 each side, then the spare width
	// of the w-full table in proportion.
	widths := make([]float32, len(heads))
	for j, h := range heads {
		w, _ := c.MeasureText(0, ui.Span{Text: h, Size: textXs})
		widths[j] = w
	}
	for i, r := range cells {
		for j, s := range r {
			sp := ui.Span{Text: s, Size: textSm}
			switch {
			case j == 0:
				sp = ui.Span{Text: s, Size: textXs, Font: theme.FontMono}
			case j == 7 && rows[i].PricingStatus == "included":
				sp.Size = textXs
			case j == 7 && rows[i].PricingStatus != "unknown":
				sp.Weight = 500
			}
			w, _ := c.MeasureText(0, sp)
			widths[j] = max(widths[j], w)
		}
	}
	var sum float32
	// The outer columns start and end where the page's other text does.
	padL := func(j int) float32 {
		if j == 0 {
			return sgCardPadX
		}
		return sgStep10
	}
	padR := func(j int) float32 {
		if j == len(heads)-1 {
			return sgCardPadX
		}
		return sgStep10
	}
	for j := range widths {
		widths[j] += padL(j) + padR(j)
		sum += widths[j]
	}
	avail := st.tableW
	if avail <= 0 {
		avail = 667.5
	}
	if sum < avail {
		k := avail / sum
		for j := range widths {
			widths[j] *= k
		}
	}
	tbl := ui.ScrollHorizontal(c.Key("usage-table"))
	tbl.Children(func() {
		ui.Column(c).Children(func() {
			row := func(i int, head bool, fn func(j int)) {
				r := ui.Row(c.Key(i)).AlignItems(ui.Stretch)
				if head || i < len(rows)-1 {
					r.BorderWidth(0, 0, sgRule, 0).BorderColor(p.Border.Alpha(0.6)) // sgRuleLine's
				}
				if !head && r.Hovered() {
					r.Background(rowHover(p))
				}
				r.Children(func() {
					for j := range heads {
						cell := ui.Row(c.Key(j)).Width(widths[j]).Shrink(0).Padding(sgFieldY, padR(j), sgFieldY, padL(j)).AlignItems(ui.Center)
						if j >= 2 {
							cell.Justify(ui.End)
						}
						cell.Children(func() { fn(j) })
					}
				})
			}
			row(-1, true, func(j int) {
				ui.Text(c, heads[j]).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
			})
			for i, m := range rows {
				row(i, false, func(j int) {
					switch j {
					case 0:
						ui.Text(c, cells[i][0]).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
					case 7:
						a.usSCostValue(c, p, st, fmt.Sprintf("table-%d", i), m.Cost, m.PricingStatus)
					default:
						ui.Text(c, cells[i][j]).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
					}
				})
			}
		})
	})
	if w := tbl.Bounds().W; w > 0 {
		st.tableW = w
	}
}

// ---- CostValue ----

// usSCostTip is one CostValue's Radix tooltip.
type usSCostTip struct {
	pres presence
	open bool
}

// usSCostValue is CostValue: "Included" or "—" with a tooltip to their
// left, else the font-medium cost, in the surrounding text-sm.
func (a *App) usSCostValue(c *ui.Context, p *theme.Palette, st *usSState, id string, cost float64, status string) {
	T := i18n.T
	var anchor ui.Element
	var hint string
	maxW := float32(0)
	switch status {
	case "included":
		anchor = ui.Text(c.Key("cv-"+id), T("settings.usage.includedInPlan", "Included")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		hint = T("settings.usage.includedInPlanHint", "")
	case "unknown":
		anchor = ui.Text(c.Key("cv-"+id), "—").FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground.Alpha(0.6)).MaxLines(1)
		hint = T("settings.usage.noPricingHint", "")
		maxW = 260
	default:
		ui.Text(c, usSFormatCost(cost)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
		return
	}
	if st.costTips == nil {
		st.costTips = map[string]*usSCostTip{}
	}
	tip := st.costTips[id]
	if tip == nil {
		tip = &usSCostTip{}
		st.costTips[id] = tip
	}
	tip.open = anchor.Hovered()
	if !tip.pres.shown(tip.open) {
		return
	}
	ab := anchor.Bounds()
	if maxW == 0 {
		// Radix keeps the tip on screen: as wide as the room on the left.
		maxW = max(ab.X-6, 40)
	}
	usSRadixTip(c, p, &tip.pres, tip.open, anchor, hint, maxW)
}

// usSRadixTip is TooltipContent side="left": bg-popover, a border,
// rounded-md, px-3 py-1.5, text-xs text-balance, shadow-md, 6 off its
// trigger, fading and zooming in from the right.
func usSRadixTip(c *ui.Context, p *theme.Palette, pres *presence, open bool, anchor ui.Element, text string, maxW float32) {
	inner := maxW - 19.5 - 2
	tw, th := c.MeasureText(inner, ui.Span{Text: text, Size: textXs})
	w := usSBalance(c, text, textXs, inner, th)
	boxW := min(tw, inner) + 19.5 + 2
	ui.Overlay(c, func() {
		panel := tipShadow(ui.Column(c.Key("radix-tip")).AttachTo(anchor, ui.AnchorLeft, ui.AnchorRight).Margin(0, sgStep6, 0, 0).
			Width(boxW).Padding(sgStep4, sgStep10).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).PassThrough(), p)
		pres.radix(panel, open, slide, 0, 1, 0.5)
		panel.Children(func() {
			ui.Text(c, text).Width(w).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
		})
	})
}

// usSBalance is text-wrap: balance: the narrowest width up to maxW that
// keeps text on as many lines as at maxW (h tall there).
func usSBalance(c *ui.Context, text string, size, maxW, h float32) float32 {
	lo, hi := float32(1), maxW
	for range 14 {
		mid := (lo + hi) / 2
		if _, mh := c.MeasureText(mid, ui.Span{Text: text, Size: size}); mh > h+0.5 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return min(hi+0.5, maxW)
}

// usSTrack is a thin bar filled to frac.
func usSTrack(c *ui.Context, p *theme.Palette, frac float32) {
	ui.Box(c).Height(usSTrackH).Radius(usSTrackH / 2).Clip().Background(p.Muted).Children(func() {
		if frac > 0 {
			ui.Box(c).Height(usSTrackH).WidthPercent(min(frac, 1) * 100).Radius(usSTrackH / 2).Background(usSInk(p, .5))
		}
	})
}

// usSInk is the charts' one colour, the text's, at strength v.
func usSInk(p *theme.Palette, v float32) ui.Color { return p.Foreground.Alpha(v) }

// usSFigure is one of a usSFigures card's small numbers.
type usSFigure struct{ label, value string }

// usSFigures is a card of numbers: value, the only big one, with note
// beside it, over the small ones that make it up.
func usSFigures(c *ui.Context, p *theme.Palette, label, value, note string, small []usSFigure) {
	quiet := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
	}
	sgCardBox(c, p).Children(func() {
		ui.Column(c).Padding(sgPadY(), sgCardPadX).Gap(sgTextY).Children(func() {
			quiet(label)
			ui.Row(c).AlignItems(ui.End).Gap(sgInlineX).Children(func() {
				ui.Text(c, value).FontSize(26).FontWeight(600).LineHeight(1.25).TextColor(p.Foreground).Shrink(0)
				if note != "" {
					// Its line sits on the figure's.
					quiet(note).Padding(0, 0, sgStep4, 0).Shrink(1).MinWidth(0)
				}
			})
		})
		sgRuleLine(c, p)
		ui.Row(c).Padding(sgPadY(), sgCardPadX).Gap(sgFieldX).Children(func() {
			for _, it := range small {
				ui.Column(c.Key(it.label)).Grow(1).Basis(0).MinWidth(0).Gap(sgTextY).Children(func() {
					quiet(it.label)
					ui.Text(c, it.value).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
				})
			}
		})
	})
}
