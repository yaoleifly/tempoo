package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Scheduled Tasks → New task / Edit: a task made or changed by
// hand, its time picked from a few common shapes or typed as a cron
// expression, rather than only by asking the agent (Discord: SongRenShuo,
// "手动创建定时任务，时间可以更灵活").

// cronForm is the dialog's fields.
type cronForm struct {
	name, prompt string
	promptKey    string // the payload field the prompt is: agentTurn, or a main job's systemEvent
	kind         string // every | daily | weekdays | at | cron
	n, unit      string // every: "30", "m" | "h" | "d"
	clock        string // daily, weekdays: "09:00"
	at           string // once: "2026-12-04 09:00", local time
	expr         string // cron: five fields
	// switchable is a job that has a conversation to post its result in
	// (a main-session job, or one that was); post says whether it does. Off
	// runs it on its own: the result stays in its run history (Discord: QC).
	switchable, post, posted bool
	// model is the task's own model; empty is Automatic: the chat's model,
	// else the default one (Discord: humorce).
	model string
	// effort is the task's reasoning effort; empty is Automatic: the chat's
	// thinking depth (main mode), else the default (Discord: become).
	effort string
	// mcp are the MCP servers the task's runs may use (Discord: dcca233):
	// a cron run has no tool analysis, so none means no MCP tool.
	mcp []string
	// adv is the Advanced fold (model, reasoning effort, MCP): closed
	// unless the task has one of them set.
	adv bool
	// bot is a bot's routine (bots_routines.go): botID wakes that bot
	// ("" for the default agent), and deliver says where its result goes
	// in place of the post switch: "" the bot's DM, else a bound channel
	// as cronDeliverKey(platform, chatId). delivered is the saved one.
	bot                bool
	botID              string
	deliver, delivered string
}

// cronDeliverKey is a bot channel as a Deliver to choice.
func cronDeliverKey(platform, chatID string) string {
	if chatID == "" {
		return ""
	}
	return platform + "\x1f" + chatID
}

// cronDeliverSplit reads a Deliver to choice back.
func cronDeliverSplit(v string) (platform, chatID string) {
	if i := strings.IndexByte(v, 0x1f); i >= 0 {
		return v[:i], v[i+1:]
	}
	return "", v
}

const cronAtLayout = "2006-01-02 15:04"

var (
	cronEveryRe = lazyre.New(`^(\d+)\s*(m|h|d)$`)
	cronDailyRe = lazyre.New(`^(\d{1,2}) (\d{1,2}) \* \* (\*|1-5)$`)
	cronClockRe = lazyre.New(`^(\d{1,2})[:：](\d{2})$`)
)

// cronNewForm is a new task's fields: every day at 9.
func cronNewForm(now time.Time) cronForm {
	at := now.Truncate(time.Hour).Add(time.Hour)
	return cronForm{promptKey: "agentTurn", kind: "daily", n: "1", unit: "h", clock: "09:00", at: at.Format(cronAtLayout)}
}

// cronFormFor is a job's fields, its schedule read back into the shape
// that made it where it fits one.
func cronFormFor(j api.CronJob, now time.Time) cronForm {
	f := cronNewForm(now)
	f.name, f.prompt = j.Name, j.Payload.AgentTurn
	f.model = j.Payload.Model
	f.effort = j.Payload.ReasoningEffort
	f.mcp = append([]string(nil), j.Payload.MCPServerIDs...)
	f.adv = f.model != "" || f.effort != "" || len(f.mcp) > 0
	f.deliver = cronDeliverKey(j.Payload.DeliveryPlatform, j.Payload.DeliverTo)
	f.delivered = f.deliver
	f.post = j.ExecutionMode == "main"
	f.posted = f.post
	f.switchable = f.post || j.Payload.ThreadID != ""
	if f.prompt == "" && j.Payload.SystemEvent != "" {
		f.prompt, f.promptKey = j.Payload.SystemEvent, "systemEvent"
	}
	s := strings.TrimSpace(j.ScheduleText())
	switch j.ScheduleType {
	case "every":
		if m := cronEveryRe.FindStringSubmatch(s); m != nil {
			f.kind, f.n, f.unit = "every", m[1], m[2]
			return f
		}
	case "at":
		if t := sbParseTime(s); !t.IsZero() {
			f.kind, f.at = "at", t.Local().Format(cronAtLayout)
			return f
		}
	case "cron":
		if m := cronDailyRe.FindStringSubmatch(s); m != nil {
			mi, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[2])
			if mi < 60 && h < 24 {
				f.kind, f.clock = "daily", fmt.Sprintf("%02d:%02d", h, mi)
				if m[3] == "1-5" {
					f.kind = "weekdays"
				}
				return f
			}
		}
	}
	f.kind, f.expr = "cron", s
	return f
}

// cronClock reads "9:00" or "09:30" as hour and minute.
func cronClock(s string) (h, m int, ok bool) {
	g := cronClockRe.FindStringSubmatch(strings.TrimSpace(s))
	if g == nil {
		return 0, 0, false
	}
	h, _ = strconv.Atoi(g[1])
	m, _ = strconv.Atoi(g[2])
	return h, m, h < 24 && m < 60
}

// schedule is the form's scheduleType and schedule, or the reason it has
// none yet ("" while a field is merely empty).
func (f cronForm) schedule(now time.Time) (typ, sched, bad string) {
	T := g4T
	switch f.kind {
	case "every":
		n, err := strconv.Atoi(strings.TrimSpace(f.n))
		if err != nil || n < 1 {
			if strings.TrimSpace(f.n) == "" {
				return "", "", ""
			}
			return "", "", T("settings.cron.badInterval", "Enter a whole number")
		}
		return "every", strconv.Itoa(n) + f.unit, ""
	case "daily", "weekdays":
		h, m, ok := cronClock(f.clock)
		if !ok {
			if strings.TrimSpace(f.clock) == "" {
				return "", "", ""
			}
			return "", "", T("settings.cron.badClock", "Enter a time such as 09:00")
		}
		days := "*"
		if f.kind == "weekdays" {
			days = "1-5"
		}
		return "cron", fmt.Sprintf("%d %d * * %s", m, h, days), ""
	case "at":
		t, err := time.ParseInLocation(cronAtLayout, strings.TrimSpace(f.at), time.Local)
		if err != nil {
			if strings.TrimSpace(f.at) == "" {
				return "", "", ""
			}
			return "", "", T("settings.cron.badAt", "Enter a date and time such as 2026-12-04 09:00")
		}
		if !t.After(now) {
			return "", "", T("settings.cron.pastAt", "That time has passed")
		}
		return "at", t.UTC().Format("2006-01-02T15:04:05.000Z"), ""
	}
	e := strings.Join(strings.Fields(f.expr), " ")
	if e == "" {
		return "", "", ""
	}
	if n := len(strings.Fields(e)); n != 5 && n != 6 {
		return "", "", T("settings.cron.badExpr", "A cron expression has five fields: minute hour day month weekday")
	}
	return "cron", e, ""
}

// cronAutoName names a task after the first line of its prompt.
func cronAutoName(prompt string) string {
	s := strings.TrimSpace(prompt)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return s
}

// body is the POST /api/cron/jobs body for a new task: isolated, so each
// run writes a conversation of its own, as `alma cron add` does.
func (f cronForm) body(now time.Time) (map[string]any, bool) {
	typ, sched, bad := f.schedule(now)
	prompt := strings.TrimSpace(f.prompt)
	if typ == "" || bad != "" || prompt == "" {
		return nil, false
	}
	name := strings.TrimSpace(f.name)
	if name == "" {
		name = cronAutoName(prompt)
	}
	payload := map[string]any{"agentTurn": prompt}
	if f.model != "" {
		payload["model"] = f.model
	}
	if f.effort != "" {
		payload["reasoningEffort"] = f.effort
	}
	if len(f.mcp) > 0 {
		payload["mcpServerIds"] = append([]string{}, f.mcp...)
	}
	b := map[string]any{
		"name": name, "scheduleType": typ, "schedule": sched,
		"executionMode": "isolated", "payload": payload,
	}
	if f.bot {
		// A routine runs in the bot's DM (main, no threadId: the server
		// finds the DM when it runs), or on its own and is sent to one of
		// the bot's channels.
		if f.botID != "" {
			payload["botId"] = f.botID
		}
		if typ == "cron" {
			payload["timezone"] = ianaZone()
		}
		b["executionMode"] = "main"
		if plat, to := cronDeliverSplit(f.deliver); to != "" {
			b["executionMode"] = "isolated"
			payload["deliverTo"], payload["deliveryPlatform"] = to, plat
		}
	}
	return b, true
}

// patch is the PUT /api/cron/jobs/:id change for an edited task.
func (f cronForm) patch(now time.Time) (map[string]any, bool) {
	b, ok := f.body(now)
	if !ok {
		return nil, false
	}
	key := f.promptKey
	if key == "" {
		key = "agentTurn"
	}
	delete(b, "executionMode")
	if f.switchable && f.post != f.posted {
		b["executionMode"] = "isolated"
		if f.post {
			b["executionMode"] = "main"
		}
	}
	// The server merges the payload, so Automatic sends "" to clear model / effort.
	pl := map[string]any{key: strings.TrimSpace(f.prompt), "model": f.model, "reasoningEffort": f.effort, "mcpServerIds": append([]string{}, f.mcp...)}
	b["payload"] = pl
	if f.bot {
		if b["scheduleType"] == "cron" {
			pl["timezone"] = ianaZone()
		}
		// Only a new destination changes how it runs: an older job keeps
		// its mode while the rest of it is edited.
		if f.deliver != f.delivered {
			plat, to := cronDeliverSplit(f.deliver)
			b["executionMode"] = "main"
			if to != "" {
				b["executionMode"] = "isolated"
			}
			pl["deliverTo"], pl["deliveryPlatform"] = to, plat
		}
	}
	return b, true
}

// cronBotDeliverOpts are a routine's Deliver to choices: the bot's DM
// (the main chat for the default agent), then its bound channels; a
// destination no longer bound stays listed.
func cronBotDeliverOpts(sc *cronBotScope, cur string) []selOpt {
	dm := g4T("settings.bots.routines.toDM", "1:1 DM with {{bot}}", "bot", sc.name)
	if sc.isDefault {
		dm = g4T("settings.personal.main", "Main chat")
	}
	opts := []selOpt{{"", dm}}
	seen := cur == ""
	for _, ch := range sc.channels {
		v := cronDeliverKey(ch.Platform, ch.ChatID)
		opts = append(opts, selOpt{v, botChannelLabel(ch.Platform, ch.ChatID, ch.Name)})
		seen = seen || v == cur
	}
	if !seen {
		plat, to := cronDeliverSplit(cur)
		opts = append(opts, selOpt{cur, botChannelLabel(plat, to, "")})
	}
	return opts
}

// cronEffortOpts are the Reasoning effort field's choices: Automatic, then
// the canonical levels (Discord: become).
func cronEffortOpts(cur string) []selOpt {
	opts := []selOpt{{"", g4T("settings.cron.auto", "Automatic")}}
	seen := false
	for _, e := range cmpEffortOrder {
		opts = append(opts, selOpt{e, cmpEffortLabel[e]})
		seen = seen || e == cur
	}
	if cur != "" && !seen {
		opts = append(opts, selOpt{cur, cur})
	}
	return opts
}

// cronModelOpts are the Model field's choices: Automatic, then the chat
// picker's models; a task's model that is no longer enabled stays listed.
func (a *App) cronModelOpts(cur string) []selOpt {
	opts := []selOpt{{"", g4T("settings.cron.auto", "Automatic")}}
	seen := false
	for _, m := range a.models {
		name := m.Name
		if name == "" {
			name = m.ID
		}
		if m.ProviderName != "" {
			name += " · " + m.ProviderName
		}
		opts = append(opts, selOpt{m.Key(), name})
		seen = seen || m.Key() == cur
	}
	if cur != "" && !seen {
		opts = append(opts, selOpt{cur, cur})
	}
	return opts
}

// hasMCP says whether the task's runs may use the MCP server id.
func (f *cronForm) hasMCP(id string) bool {
	for _, x := range f.mcp {
		if x == id {
			return true
		}
	}
	return false
}

// toggleMCP turns the MCP server id on or off for the task.
func (f *cronForm) toggleMCP(id string) {
	out := f.mcp[:0:0]
	for _, x := range f.mcp {
		if x != id {
			out = append(out, x)
		}
	}
	if len(out) == len(f.mcp) {
		out = append(out, id)
	}
	f.mcp = out
}

// cronMCPServers are the MCP field's rows: the enabled servers, and any
// the task names that is no longer enabled (so it can be turned off).
func (a *App) cronMCPServers(f *cronForm) []string {
	var ids []string
	seen := map[string]bool{}
	for _, m := range a.cmp.mcpServers {
		if m.Enabled && !seen[m.ID] {
			ids, seen[m.ID] = append(ids, m.ID), true
		}
	}
	for _, id := range f.mcp {
		if !seen[id] {
			ids, seen[id] = append(ids, id), true
		}
	}
	return ids
}

func (a *App) cronEditOpen(st *cronState, j *api.CronJob) {
	a.cmpLoadListsWithin(30 * time.Second)
	now := time.Now()
	if j == nil {
		st.editID, st.form = "", cronNewForm(now)
	} else {
		st.editID, st.form = j.ID, cronFormFor(*j, now)
		// A job made in Settings has no conversation of its own; in the
		// main session it posts in the heartbeat's, so with one set every
		// job can switch (Discord: QC).
		if hb, ok := a.settingsTree["heartbeat"].(map[string]any); ok && st.bot == nil {
			if id, _ := hb["threadId"].(string); id != "" {
				st.form.switchable = true
			}
		}
	}
	if sc := st.bot; sc != nil {
		// A routine says where it goes with Deliver to, not the switch.
		st.form.bot, st.form.switchable = true, false
		if !sc.isDefault {
			st.form.botID = sc.id
		}
	}
	st.saving = false
	st.edit.open = true
}

func (a *App) cronEditSave(st *cronState) {
	now := time.Now()
	id := st.editID
	var req map[string]any
	var ok bool
	if id == "" {
		req, ok = st.form.body(now)
	} else {
		req, ok = st.form.patch(now)
	}
	if !ok || st.saving || a.client == nil {
		return
	}
	st.saving = true
	client, ctx := a.client, a.ctx
	go func() {
		var err error
		if id == "" {
			_, err = client.CronCreate(ctx, req)
		} else {
			err = client.CronUpdate(ctx, id, req)
		}
		a.update(func() {
			st.saving = false
			if err != nil {
				a.showToast(err.Error())
				return
			}
			st.edit.open = false
			a.showToast(g4T("settings.cron.saved", "Saved"))
			a.cronLoad(st)
		})
	}()
}

// cronEditDialog is New task / Edit task: what to do, and when.
func (a *App) cronEditDialog(c *ui.Context, p *theme.Palette, st *cronState) {
	T := g4T
	st.edit.maxH = .85
	a.g4Modal(c, p, "cron-edit", &st.edit, true, func(panel ui.Element) {
		open := st.edit.open
		f := &st.form
		title := T("settings.cron.newTitle", "New scheduled task")
		if st.editID != "" {
			title = T("settings.cron.editTitle", "Edit scheduled task")
		}
		if st.bot != nil {
			title = T("settings.bots.routines.newTitle", "New routine")
			if st.editID != "" {
				title = T("settings.bots.routines.editTitle", "Edit routine")
			}
		}
		g4AlertHeader(c, p, title, nil)
		// The fields scroll between the fixed title and buttons, and a long
		// prompt scrolls inside its box: the dialog never runs past the
		// window (Discord: QC). The 3px inset keeps the focus ring in view.
		_, wh := c.Size()
		ui.Scroll(c.Key("cron-ed-body")).AlignSelf(ui.Stretch).Shrink(1).MinHeight(0).Padding(3).Margin(-3).Children(func() {
			ui.Column(c).Gap(sgStep12).Children(func() {
				mcField(c, p, T("settings.cron.prompt", "What to do"), true, "", func() {
					in := g4Area(c.Key("cron-ed-prompt"), p, &f.prompt, T("settings.cron.promptPlaceholder", "Summarize my unread email"))
					in.MinHeight(78).Lines(3, 12).MaxHeight(max(78, min(wh*0.4, 260)))
					if open && st.edit.pres.entering && st.editID == "" {
						in.Focus()
					}
				})
				mcField(c, p, T("settings.cron.when", "When"), true, "", func() {
					ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
						opts := []selOpt{
							{"daily", T("settings.cron.daily", "Every day")},
							{"weekdays", T("settings.cron.weekdays", "Weekdays")},
							{"every", T("settings.cron.interval", "Repeat every")},
							{"at", T("settings.cron.once", "Once")},
							{"cron", T("settings.cron.cronExpr", "Cron expression")},
						}
						ui.Column(c).Width(150).Shrink(0).Children(func() {
							if v, ok := a.sw.sSelect(c, p, "cron-ed-kind", f.kind, opts); ok && open {
								f.kind = v
							}
						})
						switch f.kind {
						case "daily", "weekdays":
							ui.Column(c).Width(90).Shrink(0).Children(func() {
								g4Input(c.Key("cron-ed-clock"), p, &f.clock, "09:00")
							})
						case "every":
							ui.Column(c).Width(64).Shrink(0).Children(func() {
								g4Input(c.Key("cron-ed-n"), p, &f.n, "30")
							})
							units := []selOpt{
								{"m", T("settings.cron.minutes", "minutes")},
								{"h", T("settings.cron.hours", "hours")},
								{"d", T("settings.cron.days", "days")},
							}
							ui.Column(c).Width(100).Shrink(0).Children(func() {
								if v, ok := a.sw.sSelect(c, p, "cron-ed-unit", f.unit, units); ok && open {
									f.unit = v
								}
							})
						case "at":
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
								g4Input(c.Key("cron-ed-at"), p, &f.at, "2026-12-04 09:00")
							})
						default:
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
								mcMonoInput(c.Key("cron-ed-expr"), p, &f.expr, "0 9 * * 1-5")
							})
						}
					})
					_, _, bad := f.schedule(time.Now())
					switch {
					case bad != "":
						g4Xs(c, bad, p.Destructive).Margin(sgStep4, 0, 0, 0)
					case f.kind == "cron":
						g4Xs(c, T("settings.cron.exprHint", "minute hour day month weekday"), p.MutedForeground).Margin(sgStep4, 0, 0, 0)
					}
				})
				if f.bot && st.bot != nil {
					mcField(c, p, T("settings.bots.routines.deliverTo", "Deliver to"), false, "", func() {
						if v, ok := a.sw.sSelect(c, p, "cron-ed-deliver", f.deliver, cronBotDeliverOpts(st.bot, f.deliver)); ok && open {
							f.deliver = v
						}
					})
				}
				mcField(c, p, T("settings.cron.name", "Name"), false, "", func() {
					g4Input(c.Key("cron-ed-name"), p, &f.name, cronAutoName(f.prompt))
				})
				if f.switchable {
					label := T("settings.cron.postToThread", "Post the result in the conversation")
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgStep6).Children(func() {
						g4Text(c, label, textSm, 16.25, 500, p.Foreground).Shrink(1).MinWidth(0)
						if sSwitch(c.Key("cron-ed-post"), p, label, f.post) && open {
							f.post = !f.post
						}
					})
				}
				// Model and effort are seldom changed: folded (open when set).
				a.bdAdvanced(c, p, "cron-ed-adv", &f.adv, func() {
					mcField(c, p, T("settings.cron.model", "Model"), false, T("settings.cron.modelAuto", "Automatic uses the chat's model, else the default model"), func() {
						if v, ok := a.sw.sSelect(c, p, "cron-ed-model", f.model, a.cronModelOpts(f.model)); ok && open {
							f.model = v
						}
					})
					mcField(c, p, T("settings.cron.reasoningEffort", "Reasoning effort"), false, T("settings.cron.reasoningEffortAuto", "Automatic uses the chat's thinking depth, else the default"), func() {
						if v, ok := a.sw.sSelect(c, p, "cron-ed-effort", f.effort, cronEffortOpts(f.effort)); ok && open {
							f.effort = v
						}
					})
					if ids := a.cronMCPServers(f); len(ids) > 0 {
						mcField(c, p, T("settings.cron.mcp", "MCP servers"), false, "", func() {
							ui.Column(c).Gap(sgStep6).Children(func() {
								for _, id := range ids {
									ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgStep6).Children(func() {
										g4Text(c, id, textSm, 16.25, 400, p.Foreground).Shrink(1).MinWidth(0)
										if sSwitch(c.Key("cron-ed-mcp-"+id), p, id, f.hasMCP(id)) && open {
											f.toggleMCP(id)
										}
									})
								}
							})
						})
					}
				})
			})
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("cron-ed-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel")}).Clicked() {
				st.edit.open = false
			}
			_, ok := f.body(time.Now())
			o := g4B{v: g4Primary, px: 13, label: T("common.save", "Save"), disabled: !ok || st.saving}
			if st.saving {
				o.icon, o.spin = siLoaderCircle, true
			}
			if g4Btn(c.Key("cron-ed-ok"), p, o).Clicked() && open && ok {
				a.cronEditSave(st)
			}
		})
	})
}
