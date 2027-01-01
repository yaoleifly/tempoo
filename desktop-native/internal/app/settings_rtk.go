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

// The Token savings page: the switch, what RTK's compression of command
// output has saved (in all, day by day, by command, the last commands),
// and what tool results handled in scripts have.

func init() { settingsPages["rtkSavings"] = (*App).settingsRtk }

const rtkDedupe = 10 * time.Second // the soonest a page opened again reads again

type rtkState struct {
	rtk     *api.RtkStats
	rtkIn   bool
	rtkDone bool // a fetch has answered
	rtkAt   time.Time

	ptc   *api.PtcStats
	ptcIn bool
	ptcAt time.Time
}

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
			T("settings.rtk.enableDesc", "When off, the model reads each command's full output"), false)
	})
}

func (a *App) settingsRtk(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := pageState[rtkState](&a.sw, "rtkSavings")
	page := ui.Column(c.Key("rtk-page")).Gap(sgCardGap) // sgStack, kept for g3Mounted
	a.rtkFetch(st, g3Mounted(page))
	page.Children(func() {
		a.rtkSwitch(c, p)
		d := st.rtk
		switch {
		case !st.rtkDone:
			sGroup(c.Key("loading"), p, "", func() { sLoadingRow(c, p) })
			return
		case d == nil || !d.Available || d.Summary.TotalCommands <= 0:
			sGroup(c.Key("empty"), p, "", func() {
				sEmptyRow(c, p, T("settings.rtk.noData", "No savings yet"), T("settings.rtk.noDataDesc", "They show up here once Alma runs commands."))
			})
		default:
			rtkSummary(c, p, d.Summary)
			if len(d.Daily) > 0 {
				usSCard(c.Key("daily"), p, T("settings.rtk.dailySavings", "Saved per day"), func() { rtkDailyChart(c, p, d.Daily) })
			}
			if len(d.ByCommand) > 0 {
				usSCard(c.Key("bycmd"), p, T("settings.rtk.byCommand", "By command"), func() { rtkCommandBars(c, p, d.ByCommand) })
			}
			if len(d.Recent) > 0 {
				sgSection(c.Key("recent"), p, T("settings.rtk.recentCommands", "Recent commands"), func() { rtkRecentTable(c, p, d.Recent) })
			}
		}
		if st.ptc != nil && st.ptc.Available {
			rtkScripts(c, p, st.ptc)
		}
	})
}

// rtkLess says how much shorter something got: "73.3% less".
func rtkLess(pct float64) string {
	return i18n.T("settings.rtk.less", "{{percent}} less", "percent", rtkPct(pct))
}

// rtkSummary is all of RTK's savings in one card.
func rtkSummary(c *ui.Context, p *theme.Palette, s api.RtkSummary) {
	T := i18n.T
	note := ""
	if s.TotalInputTokens > 0 {
		note = rtkLess(min(max(s.TotalSavedTokens/s.TotalInputTokens*100, 0), 100))
	}
	usSFigures(c.Key("overview"), p, T("settings.rtk.tokensSaved", "Tokens saved"), rtkNumber(s.TotalSavedTokens), note, []usSFigure{
		{T("settings.rtk.commands", "Commands"), rtkNumber(s.TotalCommands)},
		{T("settings.rtk.before", "Before"), rtkNumber(s.TotalInputTokens)},
		{T("settings.rtk.after", "After"), rtkNumber(s.TotalOutputTokens)},
		{T("settings.rtk.avgSavings", "Average saving"), rtkPct(s.AvgSavingsPct)},
		{T("settings.rtk.avgTime", "Average time"), rtkMs(s.AvgTimeMs)},
	})
}

// rtkScripts is what tool results handled in a script (run_script) have
// kept out of the model's context.
func rtkScripts(c *ui.Context, p *theme.Palette, d *api.PtcStats) {
	T := i18n.T
	sgSection(c.Key("ptc"), p, T("settings.rtk.ptcTitle", "Tool results handled in scripts"), func() {
		usSFigures(c, p, T("settings.rtk.tokensSaved", "Tokens saved"), rtkNumber(d.TotalSavedTokens), "", []usSFigure{
			{T("settings.rtk.ptcRuns", "Scripts run"), rtkNumber(d.TotalRuns)},
			{T("settings.rtk.ptcToolCalls", "Tool calls"), rtkNumber(d.TotalToolCalls)},
			{T("settings.rtk.ptcResultTokens", "Tokens of results"), rtkNumber(d.TotalResultTokens)},
		})
	})
}

// rtkDailyChart is the last 30 days' savings, a bar a day.
func rtkDailyChart(c *ui.Context, p *theme.Palette, data []api.RtkDayStats) {
	days := make([]usSDay, len(data))
	for i, d := range data {
		days[i] = usSDay{d.Date, d.SavedTokens, rtkNumber(d.SavedTokens) + " · " + rtkLess(d.SavingsPct)}
	}
	usSDayChart(c, p, &m1RtkTip, "rtk-chart-tip", days, 1)
}

// rtkCommandBars are the commands that saved the most.
func rtkCommandBars(c *ui.Context, p *theme.Palette, data []api.RtkCommandStats) {
	top := 1.0
	for _, d := range data {
		top = max(top, d.SavedTokens)
	}
	ui.Column(c).Gap(sgStep12).Children(func() {
		for _, d := range data {
			usSBarRow(c.Key(d.Command), p, d.Command, rtkLess(d.AvgSavingsPct), d.SavedTokens, top, func() {
				ui.Text(c, rtkNumber(d.SavedTokens)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
			}).Font(theme.FontMono).FontSize(textXs).LineHeight(lhSm * textSm / textXs)
		}
	})
}

// rtkRecentTable is the last commands: each one's figures in columns as
// wide as their widest, the command in the room they leave.
func rtkRecentTable(c *ui.Context, p *theme.Palette, rows []api.RtkRecentCommand) {
	T := i18n.T
	heads := [...]string{T("settings.rtk.command", "Command"), T("settings.rtk.time", "Time"), T("settings.rtk.saved", "Saved"), T("settings.rtk.reduction", "Less")}
	cells := make([][len(heads)]string, len(rows))
	var widths [len(heads)]float32
	fit := func(j int, s string, size float32) {
		w, _ := c.MeasureText(0, ui.Span{Text: s, Size: size})
		widths[j] = max(widths[j], float32(math.Ceil(float64(w))))
	}
	for j, h := range heads {
		fit(j, h, textXs)
	}
	for i, r := range rows {
		cells[i] = [len(heads)]string{r.OriginalCmd, rtkWhen(r.Timestamp), rtkNumber(r.SavedTokens), rtkPct(r.SavingsPct)}
		for j := 1; j < len(heads); j++ {
			fit(j, cells[i][j], textSm)
		}
	}
	sgCardBox(c, p).Children(func() {
		row := func(i int, fn func(j int) ui.Element) {
			r := ui.Row(c.Key(i)).Padding(sgFieldY, sgCardPadX).Gap(sgRowGapX).AlignItems(ui.Center)
			if i >= 0 && r.Hovered() {
				r.Background(rowHover(p))
			}
			r.Children(func() {
				for j := range heads {
					t := fn(j).MaxLines(1)
					if j == 0 {
						t.Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
					} else {
						t.Width(widths[j]).Shrink(0).TextAlign(ui.End)
					}
				}
			})
		}
		row(-1, func(j int) ui.Element {
			return ui.Text(c, heads[j]).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		for i := range rows {
			sgRuleLine(c, p)
			row(i, func(j int) ui.Element {
				t := ui.Text(c, cells[i][j]).LineHeight(lhSm).FontSize(textSm).TextColor(p.Foreground)
				switch j {
				case 0:
					t.Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs)
				case 1:
					t.TextColor(p.MutedForeground)
				}
				return t
			})
		}
	})
}
