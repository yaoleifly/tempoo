package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → About's update settings (upd_schedule.go): rows for when to
// check (and the time of day for Daily) and the automatic restart, then
// Download updates automatically under Advanced.

var aboutAdvancedAnchors = map[string]bool{"settings-about-auto-download": true}

// updTimeOpts are the times of day Daily offers, on the hour; a time set
// elsewhere (`alma settings`, 04:30) stays listed.
func updTimeOpts(cur string) []selOpt {
	opts := make([]selOpt, 0, 25)
	found := false
	for h := 0; h < 24; h++ {
		v := updFormatTime(h, 0)
		found = found || v == cur
		opts = append(opts, selOpt{v, v})
	}
	if !found {
		opts = append(opts, selOpt{cur, cur})
	}
	return opts
}

// updHoursOpts are the gaps Every few hours offers; one set elsewhere
// (`alma settings`, 5) stays listed.
func updHoursOpts(cur int) []selOpt {
	opts := []selOpt{}
	found := false
	for _, n := range []int{1, 2, 3, 4, 6, 8, 12, 24} {
		found = found || n == cur
		opts = append(opts, selOpt{strconv.Itoa(n), i18n.T("settings.about.everyHours", "{{count}} h", "count", strconv.Itoa(n))})
	}
	if !found {
		opts = append(opts, selOpt{strconv.Itoa(cur), i18n.T("settings.about.everyHours", "{{count}} h", "count", strconv.Itoa(cur))})
	}
	return opts
}

// updMaxOpts are the limits on automatic updates a day; one set elsewhere
// (`alma settings`, 4) stays listed.
func updMaxOpts(cur int) []selOpt {
	opts := []selOpt{{"0", i18n.T("settings.about.maxPerDay.unlimited", "No limit")}}
	found := cur == 0
	for _, n := range []int{1, 2, 3, 5} {
		found = found || n == cur
		opts = append(opts, selOpt{strconv.Itoa(n), strconv.Itoa(n)})
	}
	if !found {
		opts = append(opts, selOpt{strconv.Itoa(cur), strconv.Itoa(cur)})
	}
	return opts
}

// aboutScheduleRows are when to look for updates and whether to restart
// into one, as rows of the page's first group.
func (a *App) aboutScheduleRows(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	g, _ := s.get("general").(map[string]any)
	pr := updPrefsOf(g)
	a2Mark(c, p, "settings-about-update-schedule", sRowOf(c.Key("schedule"), p, sRowSpec{
		title: T("settings.about.schedule.title", "Check for updates"),
		control: func() {
			opts := []selOpt{
				{updSchedAuto, T("settings.about.schedule.auto", "Every 30 minutes")},
				{updSchedHours, T("settings.about.schedule.hours", "Every few hours")},
				{updSchedDaily, T("settings.about.schedule.daily", "Daily")},
				{updSchedManual, T("settings.about.schedule.manual", "Manually")},
			}
			if v, ok := s.rowSelect(c, p, "update-schedule", pr.schedule, opts); ok {
				s.set("general.updateSchedule", v)
			}
			if pr.schedule == updSchedDaily {
				ui.Column(c.Key("update-time-col")).MinWidth(84).AlignItems(ui.Stretch).Children(func() {
					if v, ok := s.sSelect(c, p, "update-time", pr.at, updTimeOpts(pr.at)); ok {
						s.set("general.updateTime", v)
					}
				})
			}
			if pr.schedule == updSchedHours {
				ui.Column(c.Key("update-hours-col")).MinWidth(84).AlignItems(ui.Stretch).Children(func() {
					if v, ok := s.sSelect(c, p, "update-hours", strconv.Itoa(pr.everyHours()), updHoursOpts(pr.everyHours())); ok {
						n, _ := strconv.Atoi(v)
						s.set("general.updateEveryHours", n)
					}
				})
			}
		}}))
	if pr.schedule != updSchedManual {
		title := T("settings.about.autoRestart", "Restart automatically after updating")
		a2Mark(c, p, "settings-about-auto-restart", sRow(c.Key("auto-restart"), p, title, "", func() {
			if sSwitch(c.Key("auto-restart-switch"), p, title, pr.autoRestart) {
				s.set("general.autoRestartUpdates", !pr.autoRestart)
			}
		}))
		// Daily restarts once a day at most already.
		if pr.autoRestart && pr.schedule != updSchedDaily {
			a2Mark(c, p, "settings-about-max-per-day", sRowOf(c.Key("max-per-day"), p, sRowSpec{
				title: T("settings.about.maxPerDay.title", "Automatic updates per day"),
				control: func() {
					if v, ok := s.rowSelect(c, p, "max-per-day", strconv.Itoa(pr.maxPerDay), updMaxOpts(pr.maxPerDay)); ok {
						n, _ := strconv.Atoi(v)
						s.set("general.maxUpdatesPerDay", n)
					}
				}}))
		}
	}
}

// aboutAdvanced is Download updates automatically, folded away.
func (a *App) aboutAdvanced(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	sAdvanced(c, p, "about", aboutAdvancedAnchors, func() {
		title := T("settings.about.autoDownload", "Download updates automatically")
		a2Mark(c, p, "settings-about-auto-download", sRow(c.Key("auto-download"), p, title, "", func() {
			if sSwitch(c.Key("auto-download-switch"), p, title, s.on("general.autoDownloadUpdates")) {
				s.set("general.autoDownloadUpdates", !s.on("general.autoDownloadUpdates"))
			}
		}))
	})
}
