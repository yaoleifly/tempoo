package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Bots → a bot's Routines: every bot is a first-class citizen
// like the default Alma agent, with scheduled routines of its own that wake
// it and post what it did in its DM, or send it to one of its channels.
// A routine is an ordinary cron job whose payload.botId is the bot; the
// list, the editor (ux25_cron_edit.go) and the delete alert are the
// Scheduled Tasks page's, scoped to the bot (cronState.bot).

// botsRoutines is the selected bot's routines, a fresh state when another
// bot is picked; it loads them the first time.
func (a *App) botsRoutines(st *botsSettingsState, bot *api.BotProfile) *cronState {
	if st.rt == nil || st.rt.bot == nil || st.rt.bot.id != bot.ID {
		st.rt = &cronState{bot: &cronBotScope{id: bot.ID}, running: map[string]bool{}, open: map[string]bool{}, runs: map[string][]api.CronRunRecord{}}
	}
	rt := st.rt
	rt.bot.name, rt.bot.isDefault, rt.bot.channels = bot.Name, bot.IsDefault, bot.Channels
	if !rt.asked && a.client != nil {
		rt.asked = true
		a.cronLoad(rt)
	}
	return rt
}

// botChannelLabel is a channel as the bot page names it: "[Feishu] 产品群".
func botChannelLabel(platform, chatID, name string) string {
	if name == "" {
		name = chatID
	}
	return fmt.Sprintf("[%s] %s", botPlatformLabel(platform), name)
}

// botRoutineDest is where a routine's result goes when that is not the
// bot's DM: the channel's name when the bot still has it bound.
func botRoutineDest(j api.CronJob, sc *cronBotScope) string {
	to := j.Payload.DeliverTo
	if to == "" {
		return ""
	}
	plat := j.Payload.DeliveryPlatform
	if plat == "" {
		plat = "telegram"
	}
	if sc != nil {
		for _, ch := range sc.channels {
			if ch.ChatID == to && ch.Platform == plat {
				return botChannelLabel(plat, to, ch.Name)
			}
		}
	}
	return botChannelLabel(plat, to, "")
}

var botEveryRe = lazyre.New(`^(\d+)\s*(m|h|d)$`)

// botRoutineSchedule says when a routine runs in words: "Every day at
// 09:00", "Weekdays at 18:30", "Every 2 hours", "Once at Dec 21 09:00";
// any other cron expression as it is.
func botRoutineSchedule(j api.CronJob) string {
	T := i18n.T
	if j.ScheduleType == "every" {
		if m := botEveryRe.FindStringSubmatch(strings.TrimSpace(j.ScheduleText())); m != nil {
			n, _ := strconv.Atoi(m[1])
			one := map[string][2]string{
				"m": {"settings.bots.routines.everyMinute", "Every minute"},
				"h": {"settings.bots.routines.everyHour", "Every hour"},
				"d": {"settings.bots.routines.everyDay", "Every day"},
			}[m[2]]
			many := map[string][2]string{
				"m": {"settings.bots.routines.everyMinutes_other", "Every {{count}} minutes"},
				"h": {"settings.bots.routines.everyHours_other", "Every {{count}} hours"},
				"d": {"settings.bots.routines.everyDays_other", "Every {{count}} days"},
			}[m[2]]
			if n == 1 {
				return T(one[0], one[1])
			}
			return T(many[0], many[1], "count", n)
		}
	}
	return cronSchedule(j)
}

// botRoutineMeta is a routine row's second line: when, its state (the
// next run while it is on, Paused while it is off), when it last ran, and
// where it goes when that is a channel.
func botRoutineMeta(j api.CronJob, sc *cronBotScope, now time.Time) string {
	T := i18n.T
	parts := []string{botRoutineSchedule(j)}
	if !j.Enabled {
		parts = append(parts, T("settings.bots.routines.paused", "Paused"))
	} else if j.NextRunAt != nil {
		if t := sbParseTime(*j.NextRunAt); t.After(now) {
			parts = append(parts, T("settings.cron.nextRun", "Next run in {{time}}", "time", sbFormatDistance(t, now)))
		}
	}
	if j.LastRunAt != nil {
		if t := sbParseTime(*j.LastRunAt); !t.IsZero() {
			parts = append(parts, T("settings.cron.lastRun", "Last run {{time}} ago", "time", sbFormatDistance(t, now)))
		}
	} else {
		parts = append(parts, T("settings.cron.neverRun", "Not run yet"))
	}
	if d := botRoutineDest(j, sc); d != "" {
		parts = append(parts, "→ "+d)
	}
	return strings.Join(parts, " · ")
}

// botRoutineName is a routine's title: its name, else the first line of
// what it asks, so a row is never blank.
func botRoutineName(j api.CronJob) string {
	for _, v := range []string{j.Name, j.Payload.AgentTurn, j.Payload.SystemEvent} {
		v = strings.TrimSpace(v)
		if i := strings.IndexByte(v, '\n'); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if v != "" {
			return v
		}
	}
	return i18n.T("settings.bots.routines.untitled", "Untitled routine")
}

// botsRoutinesSection is the Routines block of the bot editor.
func (a *App) botsRoutinesSection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	T := i18n.T
	rt := a.botsRoutines(st, bot)
	now := time.Now()
	ui.Column(c.Key("bot-routines-"+bot.ID)).Margin(12, 0, 0, 0).Gap(6.5).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			d6H3(c, p, T("settings.bots.routines.title", "Routines"))
			if g4Btn(c.Key("bot-rt-new"), p, g4B{v: g4Outline, sm: true, icon: artXIPlus, label: T("settings.bots.routines.new", "New routine")}).Clicked() {
				a.cronEditOpen(rt, nil)
			}
		})
		switch {
		case rt.err != "":
			ui.Text(c, rt.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
		case !rt.loaded:
			ic := ui.Icon(c, siLoaderCircle).Size(13, 13).TextColor(p.MutedForeground)
			g4Spin(ic, ic)
		case len(rt.jobs) == 0:
			d6Xs(c, p, T("settings.bots.routines.empty", "No routines yet."))
		default:
			d6Divided(c, p, len(rt.jobs), func(i int, first bool) {
				a.botsRoutineRow(c, p, rt, i, first, now)
			})
		}
	})
}

// botsRoutineRow is one routine: its name and when, then Run now, Edit,
// Delete and its switch.
func (a *App) botsRoutineRow(c *ui.Context, p *theme.Palette, rt *cronState, i int, first bool, now time.Time) {
	T := i18n.T
	j := rt.jobs[i]
	row := ui.Row(c.Key("rt-"+j.ID)).AlignItems(ui.Center).Gap(6).Padding(8, 0)
	if !first {
		row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
	}
	row.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Margin(0, 4, 0, 0).Children(func() {
			fg := p.Foreground
			if !j.Enabled {
				fg = p.MutedForeground
			}
			ui.Text(c, botRoutineName(j)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(fg).MaxLines(1).Ellipsis("…")
			d6Xs(c, p, botRoutineMeta(j, rt.bot, now)).MaxLines(1).Ellipsis("…")
		})
		o := g4B{v: g4Outline, sm: true, icon: siChatPlay, label: T("settings.cron.runNow", "Run now"), disabled: rt.running[j.ID]}
		if rt.running[j.ID] {
			o.icon, o.spin = siLoaderCircle, true
		}
		if g4Btn(c.Key("rt-run-"+j.ID), p, o).Clicked() {
			a.cronRun(rt, j.ID)
		}
		if g4Btn(c.Key("rt-edit-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: luPencil, iconOnly: true,
			tip: T("settings.cron.edit", "Edit")}).Clicked() {
			a.cronEditOpen(rt, &rt.jobs[i])
		}
		if g4Btn(c.Key("rt-del-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: luTrash2, iconOnly: true,
			tip: T("common.delete", "Delete")}).Clicked() {
			rt.delID = j.ID
			rt.del.open = true
		}
		ui.Box(c).Width(4)
		if sSwitch(c.Key("rt-on-"+j.ID), p, botRoutineName(j), j.Enabled) {
			a.cronToggle(rt, i)
		}
	})
}
