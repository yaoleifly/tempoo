package app

import (
	"fmt"
	"strconv"
	"strings"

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

// botsRoutinesSection is what the bot does on a schedule, drawn as the
// Scheduled tasks page draws its tasks (ux25_cron.go).
func (a *App) botsRoutinesSection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	T := i18n.T
	rt := a.botsRoutines(st, bot)
	n := ""
	if len(rt.jobs) > 0 {
		n = strconv.Itoa(len(rt.jobs))
	}
	sGroupActs(c, p, T("settings.bots.routines.title", "Routines"), n, func() {
		if sActText(c.Key("new"), p, btnGhost, artXIPlus, T("settings.bots.routines.new", "New routine"), false) {
			a.cronEditOpen(rt, nil)
		}
	}, func() {
		a.cronTasks(c, p, rt, sItem{name: T("settings.bots.routines.empty", "No routines yet")})
	})
}
