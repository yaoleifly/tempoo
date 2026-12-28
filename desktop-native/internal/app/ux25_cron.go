package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Scheduled Tasks. A task is made by asking the agent ("every
// morning at 9, summarize my inbox"), or by hand with New task; until now nothing in the app showed
// them, so one could only be paused, run or removed by asking again. T3Code
// lists its automations with a switch, Run now and Delete each; so does
// this page, over /api/cron/jobs.

func init() { settingsPages["cron"] = (*App).settingsCron }

var snClock = lucideStroke(`<path d="M12 6v6l4 2"></path><circle cx="12" cy="12" r="10"></circle>`, "1.6")

type cronState struct {
	asked, loaded  bool
	loading, again bool // a reload in flight, and another asked for meanwhile
	jobs           []api.CronJob
	err            string
	running        map[string]bool
	open           map[string]bool                // jobs whose recent runs show
	runs           map[string][]api.CronRunRecord // by job, once fetched
	del            g4Dlg
	delID          string
	move           g4Dlg  // the Move-to-conversation picker (after T3Code #31379)
	moveID         string // the job being moved
	moveQ          string // the picker's search
	deliver        g4Dlg  // where a job's results go (Discord: Chicring)
	deliverID      string
	dPlat, dTo     string                          // the dialog's pick: "" = Alma
	known          map[string][]api.CHKnownChannel // chats each bot has seen
	plugs          []api.PluginChannel             // networks plugins connect, with their allowed chats
	edit           g4Dlg                           // New task / Edit task (ux25_cron_edit.go)
	editID         string                          // "" = a new task
	form           cronForm
	saving         bool
	// bot is a bot's own routines (Settings → Bots → Routines,
	// bots_routines.go): the list, the editor and the delete alert are
	// this page's, over GET /api/bots/:id/routines. nil is every job.
	bot *cronBotScope
}

// cronBotScope is the bot whose routines a cronState holds.
type cronBotScope struct {
	id        string
	name      string
	isDefault bool // the default Alma agent: its routines are the jobs with no botId
	channels  []api.BotChannelBinding
}

func (a *App) cronLoad(st *cronState) {
	if st.loading {
		st.again = true
		return
	}
	st.loading = true
	client, ctx := a.client, a.ctx
	scope := st.bot
	go func() {
		var jobs []api.CronJob
		var err error
		if scope != nil {
			jobs, err = client.BotRoutines(ctx, scope.id)
		} else {
			jobs, err = client.CronJobs(ctx)
		}
		if slices.ContainsFunc(jobs, func(j api.CronJob) bool { return cronPluginPlat(j.Payload.DeliveryPlatform) }) {
			a.cronLoadPlugs(st)
		}
		a.update(func() {
			st.loading = false
			if st.again {
				st.again = false
				defer a.cronLoad(st)
			}
			st.loaded = true
			st.err = ""
			if err != nil {
				st.err = err.Error()
				return
			}
			st.jobs = jobs
			for id := range st.open {
				if st.open[id] {
					a.cronLoadRuns(st, id)
				}
			}
		})
	}()
}

// cronOnEvent keeps the page current: the server says cron_state_changed
// whenever a job or a run is saved, so a run that starts or finishes, or
// a task the agent makes, shows without leaving the page (Discord: humorce
// — a first run's Recent runs only came after a restart).
func (a *App) cronOnEvent(ev api.Event) {
	if ev.Type != "cron_state_changed" && ev.Type != "sync_connected" || a.client == nil {
		return
	}
	if st, _ := a.sw.pages["cron"].(*cronState); st != nil && st.asked {
		a.cronLoad(st)
	}
	// A bot's routines in Settings → Bots stay current the same way.
	if bs, _ := a.sw.pages["bots"].(*botsSettingsState); bs != nil && bs.rt != nil && bs.rt.asked {
		a.cronLoad(bs.rt)
	}
}

func (a *App) cronToggle(st *cronState, i int) {
	j := &st.jobs[i]
	j.Enabled = !j.Enabled // at once; the reload settles it
	id, on := j.ID, j.Enabled
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CronToggle(ctx, id, on)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
			}
			a.cronLoad(st)
		})
	}()
}

func (a *App) cronRun(st *cronState, id string) {
	if st.running[id] {
		return
	}
	st.running[id] = true
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CronRun(ctx, id)
		a.update(func() {
			delete(st.running, id)
			if err != nil {
				a.showToast(err.Error())
			} else {
				a.showToast(g4T("settings.cron.started", "Started"))
			}
			a.cronLoad(st)
		})
	}()
}

func (a *App) cronDelete(st *cronState) {
	id := st.delID
	st.del.open = false
	for i := range st.jobs {
		if st.jobs[i].ID == id {
			st.jobs = append(st.jobs[:i:i], st.jobs[i+1:]...)
			break
		}
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CronDelete(ctx, id)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
			}
			a.cronLoad(st)
		})
	}()
}

// cronSchedule says when a job runs: "Every 30m", a cron expression, or
// the time a one-shot is due.
func cronSchedule(j api.CronJob) string {
	s := j.ScheduleText()
	switch j.ScheduleType {
	case "every":
		return g4T("settings.cron.every", "Every {{interval}}", "interval", s)
	case "at":
		if t := sbParseTime(s); !t.IsZero() {
			return g4T("settings.cron.at", "Once at {{time}}", "time", t.Local().Format("Jan 2 15:04"))
		}
	case "cron": // the shapes New task makes read as words (ux25_cron_edit.go)
		if f := cronFormFor(j, time.Now()); f.kind == "daily" {
			return g4T("settings.cron.dailyAt", "Every day at {{time}}", "time", f.clock)
		} else if f.kind == "weekdays" {
			return g4T("settings.cron.weekdaysAt", "Weekdays at {{time}}", "time", f.clock)
		}
	}
	return s
}

// cronThread is the conversation a job posts into, or else the one it
// was made in; an isolated job's own runs stay out of the sidebar.
func cronThread(j api.CronJob) string {
	if j.Payload.ThreadID != "" {
		return j.Payload.ThreadID
	}
	return j.Payload.SourceThreadID
}

// cronOpenThread is the chat the Open button enters: the job's own, the
// main chat for a main-session job with none (it posts there), and none
// once that chat is gone (Discord: humorce).
func (a *App) cronOpenThread(j api.CronJob) string {
	if j.ExecutionMode == "main" && j.Payload.ThreadID == "" {
		// It posts wherever main is when it runs (cronService: no
		// threadId → the main thread), not where it was made: moved to
		// Main chat, its Open chat is the main chat (Discord: humorce).
		return a.sb.pers.id
	}
	tid := cronThread(j)
	if tid == "" || len(a.threads) > 0 && a.threadByID(tid) == nil {
		return ""
	}
	return tid
}

// cronResult is the first line of the last run's result.
func cronResult(j api.CronJob) string {
	if j.LastRunResult == nil {
		return ""
	}
	r := strings.TrimSpace(*j.LastRunResult)
	if i := strings.IndexByte(r, '\n'); i >= 0 {
		r = r[:i]
	}
	return r
}

func (a *App) settingsCron(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[cronState](s, "cron")
	T := g4T
	if st.running == nil {
		st.running, st.open, st.runs = map[string]bool{}, map[string]bool{}, map[string][]api.CronRunRecord{}
	}
	if !st.asked && a.client != nil {
		st.asked = true
		a.cronLoad(st)
	}
	if !st.loaded {
		sgSpinner(c, p, 26)
		return
	}
	now := time.Now()
	sgStack(c, func() {
		if st.err != "" {
			sgInset(c, func() { g4Sm(c, st.err, p.Destructive) })
		}
		newBtn := func(key string) {
			if g4Btn(c.Key(key), p, g4B{v: g4Outline, sm: true, icon: artXIPlus, label: T("settings.cron.new", "New task")}).Clicked() {
				a.cronEditOpen(st, nil)
			}
		}
		if len(st.jobs) == 0 && st.err == "" {
			sgEmpty(c, func() {
				sgEmptyIcon(c, p, snClock, 40)
				g4Text(c, T("settings.cron.empty", "No scheduled tasks"), 13, dnLH(13), 0, p.Foreground).Margin(0, 0, sgEmptyTextY, 0)
				g4Xs(c, T("settings.cron.emptyHint", "Ask the agent to do something on a schedule, such as \"every morning at 9, summarize my inbox\"."), p.MutedForeground).TextAlign(ui.Center).MaxWidth(340)
				ui.Box(c).Margin(sgStep12, 0, 0, 0).Children(func() { newBtn("cron-new-empty") })
			})
			return
		}
		sgToolbar(c, func() {
			ui.Box(c).Grow(1)
			newBtn("cron-new")
		})
		sgList(c, func() { a.cronJobs(c, p, st, now) })
	})

	a.cronMoveDialog(c, p, st)
	a.cronDeliverDialog(c, p, st)
	a.cronEditDialog(c, p, st)
	a.cronDeleteDialog(c, p, st)
}

// cronDeleteDialog asks before a job goes: a scheduled task here, a
// routine on a bot's page.
func (a *App) cronDeleteDialog(c *ui.Context, p *theme.Palette, st *cronState) {
	T := g4T
	title := T("settings.cron.deleteTitle", "Delete this scheduled task?")
	desc := T("settings.cron.deleteDesc", "It won't run again. Threads it already wrote stay.")
	if st.bot != nil {
		title = T("settings.bots.routines.deleteTitle", "Delete this routine?")
		desc = T("settings.bots.routines.deleteDesc", "It won't run again. What it already posted stays.")
	}
	a.g4Modal(c, p, "cron-delete", &st.del, true, func(panel ui.Element) {
		g4AlertHeader(c, p, title, func() {
			g4Sm(c, desc, p.MutedForeground)
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("cron-del-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel")}).Clicked() {
				st.del.open = false
			}
			if g4Btn(c.Key("cron-del-ok"), p, g4B{v: g4Danger, px: 13, label: T("common.delete", "Delete")}).Clicked() && st.del.open {
				a.cronDelete(st)
			}
		})
	})
}

// cronJobs is the scheduled tasks, a card each.
func (a *App) cronJobs(c *ui.Context, p *theme.Palette, st *cronState, now time.Time) {
	T := g4T
	for i := range st.jobs {
		j := st.jobs[i]
		a2Mark(c, p, "settings-cron-"+j.ID, sCard(c.Key("cron-"+j.ID), p, func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY).Margin(0, sgRowGapX-sgInlineX, 0, 0).Children(func() {
					fg := p.Foreground
					if !j.Enabled {
						fg = p.MutedForeground
					}
					g4Text(c, j.Name, textSm, 16.25, 500, fg).MaxLines(1).Ellipsis("…")
					meta := cronSchedule(j)
					if j.NextRunAt != nil {
						if t := sbParseTime(*j.NextRunAt); t.After(now) {
							meta += " · " + T("settings.cron.nextRun", "Next run in {{time}}", "time", sbFormatDistance(t, now))
						}
					}
					if j.LastRunAt != nil {
						if t := sbParseTime(*j.LastRunAt); !t.IsZero() {
							meta += " · " + T("settings.cron.lastRun", "Last run {{time}} ago", "time", sbFormatDistance(t, now))
						}
					} else {
						meta += " · " + T("settings.cron.neverRun", "Not run yet")
					}
					if d := cronDelivery(st.plugs, j); d != "" {
						meta += " · → " + d
					}
					g4Xs(c, meta, p.MutedForeground).MaxLines(1).Ellipsis("…")
					if r := cronResult(j); r != "" {
						g4Xs(c, r, p.MutedForeground).MaxLines(1).Ellipsis("…").Opacity(0.8)
					}
				})
				o := g4B{v: g4Outline, sm: true, icon: siChatPlay, label: T("settings.cron.runNow", "Run now"), disabled: st.running[j.ID]}
				if st.running[j.ID] {
					o.icon, o.spin = siLoaderCircle, true
				}
				if g4Btn(c.Key("cron-run-"+j.ID), p, o).Clicked() {
					a.cronRun(st, j.ID)
				}
				hb := g4B{v: g4Outline, sm: true, icon: sbIClock, iconOnly: true, tip: T("settings.cron.history", "Recent runs")}
				if st.open[j.ID] {
					hb.v = g4Secondary
				}
				// Always there: a run's chat can be opened while it runs, and
				// a task not run yet says so (Discord: humorce).
				if g4Btn(c.Key("cron-hist-"+j.ID), p, hb).Clicked() {
					st.open[j.ID] = !st.open[j.ID]
					if st.open[j.ID] {
						a.cronLoadRuns(st, j.ID)
					}
				}
				if tid := a.cronOpenThread(j); tid != "" {
					if g4Btn(c.Key("cron-open-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: siMemMessageSquare, iconOnly: true,
						tip: T("settings.cron.openThread", "Open conversation")}).Clicked() {
						a.d6OpenThread(tid)
					}
				}
				if g4Btn(c.Key("cron-move-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: hdtIconArrowLeftRight,
					iconOnly: true, tip: T("settings.cron.move", "Move to another conversation")}).Clicked() {
					st.moveID, st.moveQ = j.ID, ""
					st.move.open = true
				}
				db := g4B{v: g4Outline, sm: true, icon: luSend, iconOnly: true, tip: T("settings.cron.deliver", "Deliver results to")}
				if j.Payload.DeliverTo != "" {
					db.v = g4Secondary
				}
				if g4Btn(c.Key("cron-deliver-"+j.ID), p, db).Clicked() {
					a.cronDeliverOpen(st, j)
				}
				if g4Btn(c.Key("cron-edit-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: luPencil, iconOnly: true,
					tip: T("settings.cron.edit", "Edit")}).Clicked() {
					a.cronEditOpen(st, &st.jobs[i])
				}
				if g4Btn(c.Key("cron-del-"+j.ID), p, g4B{v: g4Outline, sm: true, icon: luTrash2, iconOnly: true,
					tip: T("common.delete", "Delete")}).Clicked() {
					st.delID = j.ID
					st.del.open = true
				}
				if sSwitch(c.Key("cron-on-"+j.ID), p, j.Name, j.Enabled) {
					a.cronToggle(st, i)
				}
			})
			if st.open[j.ID] {
				a.cronRunsView(c, p, st.runs[j.ID], now)
			}
		})) // a Settings search hit names the job (settings_search.go)
	}
}

// cronRunsLimit is how many runs a card shows.
const cronRunsLimit = 5

func (a *App) cronLoadRuns(st *cronState, id string) {
	client, ctx := a.client, a.ctx
	go func() {
		runs, err := client.CronHistory(ctx, id, cronRunsLimit)
		a.update(func() {
			if err == nil {
				if runs == nil {
					runs = []api.CronRunRecord{} // fetched, none: "Not run yet", not a spinner
				}
				st.runs[id] = runs
			}
		})
	}()
}

// cronRunsView lists a job's recent runs under its card: when, how long,
// and the first line of what it said, red when it failed. A run that names
// its conversation opens it (Discord: a run's conversation could not be
// found — an isolated run writes into a "⏰ Cron" thread the sidebar hides).
func (a *App) cronRunsView(c *ui.Context, p *theme.Palette, runs []api.CronRunRecord, now time.Time) {
	ui.Column(c).Gap(sgChipGap).Padding(sgStackY, 0, 0, 0).BorderWidth(sgRule, 0, 0, 0).BorderColor(p.Border).Children(func() {
		if runs == nil {
			ic := ui.Icon(c, siLoaderCircle).Size(13, 13).TextColor(p.MutedForeground)
			g4Spin(ic, ic)
			return
		}
		if len(runs) == 0 {
			g4Xs(c, g4T("settings.cron.neverRun", "Not run yet"), p.MutedForeground).Padding(sgCodePadY, sgCodePadX)
			return
		}
		for _, r := range runs {
			row := ui.Row(c.Key("run-"+r.ID)).Gap(sgInlineX).AlignItems(ui.Center).Padding(sgCodePadY, sgCodePadX).Radius(sgCodeRadius)
			if r.ThreadID != "" {
				row.Cursor(ui.CursorPointer).Tooltip(g4T("settings.cron.openThread", "Open conversation"))
				if row.Hovered() {
					row.Background(p.Muted)
				}
				if row.Clicked() {
					a.d6OpenThread(r.ThreadID)
				}
			}
			row.Children(func() {
				dot, text := ui.Hex("#87ae8d"), ""
				errText := ""
				if r.Error != nil {
					errText = *r.Error
				}
				switch {
				// The run's delivery outcome is recorded in `error`:
				// "[Delivery Success]" and "[Delivery Skipped] Nothing to
				// report" are not failures (Discord: pseudoyu).
				case strings.HasPrefix(errText, "[Delivery Success]"):
					text = errText
					if r.Result != nil && strings.TrimSpace(*r.Result) != "" {
						text = *r.Result
					}
				case strings.HasPrefix(errText, "[Delivery Skipped]"):
					dot = p.MutedForeground
					text = g4T("settings.cron.nothingToReport", "Nothing to report")
				case errText != "":
					dot, text = p.Destructive, errText
				case r.CompletedAt == nil:
					dot = p.MutedForeground
					text = g4T("settings.cron.running", "Running…")
				case r.Result != nil:
					text = *r.Result
				}
				if i := strings.IndexByte(strings.TrimSpace(text), '\n'); i >= 0 {
					text = strings.TrimSpace(text)[:i]
				}
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dot).Shrink(0)
				when := ""
				if t := sbParseTime(r.StartedAt); !t.IsZero() {
					when = g4T("settings.cron.ago", "{{time}} ago", "time", sbFormatDistance(t, now))
					if r.CompletedAt != nil {
						if e := sbParseTime(*r.CompletedAt); !e.IsZero() && e.After(t) {
							when += " · " + cronDur(e.Sub(t))
						}
					}
				}
				g4Xs(c, when, p.MutedForeground).Shrink(0).NoWrap()
				fg := p.MutedForeground
				if dot == p.Destructive {
					fg = p.Destructive
				}
				g4Xs(c, strings.TrimSpace(text), fg).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
			})
		}
	})
}

// cronDur is a run's length: "8s", "2m 5s", "1h 3m".
func cronDur(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// cronMoveTargets are the conversations a job can move into: the sidebar's
// threads, archived ones and its current one left out, filtered by q.
func (a *App) cronMoveTargets(cur, q string) []*api.Thread {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []*api.Thread
	vis := a.visibleThreads()
	for i := range vis {
		t := &vis[i]
		if t.ID == cur || t.ID == a.sb.pers.id || ux38Archived(t) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sbTitle(t)), q) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// cronMove points a job at another conversation: its next runs post
// there (after T3Code #31379). A task that ran on its own starts posting
// there too, so any task can move into a chat (Discord: humorce). tid ""
// is the main chat: the job keeps no chat of its own and follows
// whichever chat is main when it runs.
func (a *App) cronMove(st *cronState, id, tid string) {
	st.move.open = false
	for i := range st.jobs {
		if st.jobs[i].ID == id {
			st.jobs[i].Payload.ThreadID = tid // at once; the reload settles it
			st.jobs[i].ExecutionMode = "main"
		}
	}
	var to any = tid
	if tid == "" {
		to = nil
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CronUpdate(ctx, id, map[string]any{"executionMode": "main", "payload": map[string]any{"threadId": to}})
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
			} else {
				a.showToast(g4T("settings.cron.moved", "Moved"))
			}
			a.cronLoad(st)
		})
	}()
}

func (a *App) cronMoveDialog(c *ui.Context, p *theme.Palette, st *cronState) {
	T := g4T
	st.move.maxH = .7
	var cur string
	follows := false // already posts to whichever chat is main
	for _, j := range st.jobs {
		if j.ID == st.moveID {
			cur = cronThread(j)
			follows = j.ExecutionMode == "main" && j.Payload.ThreadID == ""
		}
	}
	main := a.sb.pers.id
	a.g4Modal(c, p, "cron-move", &st.move, true, func(panel ui.Element) {
		open := st.move.open
		g4AlertHeader(c, p, T("settings.cron.move", "Move to another conversation"), nil)
		in := g4Input(c.Key("cron-move-q"), p, &st.moveQ, T("settings.cron.moveSearch", "Search conversations"))
		if open && st.move.pres.entering {
			in.Focus()
		}
		targets := a.cronMoveTargets(cur, st.moveQ)
		// The main chat leads the list: a job moved there follows whichever
		// chat is main, as an unassigned one does (Discord: humorce).
		mainLabel := T("settings.personal.main", "Main chat")
		q := strings.ToLower(strings.TrimSpace(st.moveQ))
		showMain := main != "" && !follows && (q == "" || strings.Contains(strings.ToLower(mainLabel), q))
		if open && in.Submitted() { // Return takes the first match
			if showMain {
				a.cronMove(st, st.moveID, "")
			} else if len(targets) > 0 {
				a.cronMove(st, st.moveID, targets[0].ID)
			}
		}
		if len(targets) == 0 && !showMain {
			g4Sm(c, T("settings.cron.moveEmpty", "No conversations"), p.MutedForeground).Padding(sgStep6, 0)
			return
		}
		row := func(key, title string, to string) {
			it := ui.ButtonBase(c.Key(key)).Padding(sgStep6, sgStep8).Radius(radiusMd).AlignItems(ui.Center).Label(title)
			if it.Hovered() {
				it.Background(p.Muted)
			}
			it.Transition(colorFade(hoverDuration))
			it.Children(func() {
				ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).
					TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			})
			if it.Clicked() && open {
				a.cronMove(st, st.moveID, to)
			}
		}
		ui.Scroll(c.Key("cron-move-list")).MaxHeight(300).Shrink(1).Children(func() {
			ui.Column(c).Gap(sgStep2).Children(func() {
				if showMain {
					row("cron-mvt-main", mainLabel, "")
				}
				for _, t := range targets {
					row("cron-mvt-"+t.ID, sbTitle(t), t.ID)
				}
			})
		})
	})
}

// cronPlatforms are where a job's results can go besides Alma: the
// chat bots set up in Settings → Channels (Feishu/Lark: Discord: _hyvex_a).
var cronPlatforms = []string{"telegram", "discord", "weixin", "feishu", "lark", "dingtalk"}

func cronPlatformName(plat string) string {
	switch plat {
	case "discord":
		return "Discord"
	case "weixin":
		return g4T("settings.cron.weixin", "WeChat")
	case "feishu":
		return g4T("settings.feishuQr.brandFeishu", "Feishu")
	case "lark":
		return "Lark"
	case "dingtalk":
		return g4T("settings.dingtalk.brand", "DingTalk")
	}
	return "Telegram"
}

// cronPluginPlat says a platform is a plugin's network (plugin:<id>:<channel>).
func cronPluginPlat(plat string) bool { return strings.HasPrefix(plat, "plugin:") }

// cronPlug finds a plugin's network by its platform; one whose plugin is off
// is named by its channel id.
func cronPlug(plugs []api.PluginChannel, plat string) api.PluginChannel {
	for _, pc := range plugs {
		if pc.Key == plat {
			return pc
		}
	}
	return api.PluginChannel{Key: plat, Name: plat[strings.LastIndexByte(plat, ':')+1:]}
}

// cronPlugOpts are the networks to offer: those plugins connect now, and the
// one a job already uses.
func cronPlugOpts(plugs []api.PluginChannel, cur string) []selOpt {
	var opts []selOpt
	seen := !cronPluginPlat(cur)
	for _, pc := range plugs {
		opts = append(opts, selOpt{pc.Key, pc.Name})
		seen = seen || pc.Key == cur
	}
	if !seen {
		opts = append(opts, selOpt{cur, cronPlug(nil, cur).Name})
	}
	return opts
}

// cronPlugChats are a network's allowed chats, as the dialog lists them.
func cronPlugChats(pc api.PluginChannel) []api.CHKnownChannel {
	out := []api.CHKnownChannel{}
	for _, ch := range pc.Chats {
		label := ch.Name
		if label == "" {
			label = ch.Chat
		}
		out = append(out, api.CHKnownChannel{ExternalChatID: ch.Chat, Label: label})
	}
	return out
}

// cronDelivery names the external chat a job's results are sent to, or ""
// when they stay in Alma.
func cronDelivery(plugs []api.PluginChannel, j api.CronJob) string {
	if j.Payload.DeliverTo == "" {
		return ""
	}
	if plat := j.Payload.DeliveryPlatform; cronPluginPlat(plat) {
		pc := cronPlug(plugs, plat)
		for _, ch := range cronPlugChats(pc) {
			if ch.ExternalChatID == j.Payload.DeliverTo {
				return pc.Name + " " + ch.Label
			}
		}
		return pc.Name + " " + j.Payload.DeliverTo
	}
	return cronPlatformName(j.Payload.DeliveryPlatform) + " " + j.Payload.DeliverTo
}

func (a *App) cronDeliverOpen(st *cronState, j api.CronJob) {
	st.deliverID, st.dTo, st.dPlat = j.ID, j.Payload.DeliverTo, ""
	if j.Payload.DeliverTo != "" {
		st.dPlat = j.Payload.DeliveryPlatform
		if st.dPlat == "" {
			st.dPlat = "telegram"
		}
		a.cronLoadKnown(st, st.dPlat)
	}
	a.cronLoadPlugs(st)
	st.deliver.open = true
}

func (a *App) cronLoadPlugs(st *cronState) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	go func() {
		list, err := client.PluginChannels(ctx)
		if err != nil {
			return
		}
		a.update(func() { st.plugs = list })
	}()
}

func (a *App) cronLoadKnown(st *cronState, plat string) {
	if a.client == nil || cronPluginPlat(plat) {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		chats, err := client.CHKnownChannels(ctx, plat)
		a.update(func() {
			if st.known == nil {
				st.known = map[string][]api.CHKnownChannel{}
			}
			if err == nil && chats == nil {
				chats = []api.CHKnownChannel{}
			}
			st.known[plat] = chats
		})
	}()
}

// cronDeliverPatch is the payload change for a pick: an external chat, or
// back to Alma (an empty target is no delivery on either server).
func cronDeliverPatch(plat, to string) map[string]any {
	to = strings.TrimSpace(to)
	if plat == "" || to == "" {
		return map[string]any{"payload": map[string]any{"deliverTo": ""}}
	}
	return map[string]any{"payload": map[string]any{"deliveryPlatform": plat, "deliverTo": to}}
}

func (a *App) cronDeliverSave(st *cronState) {
	st.deliver.open = false
	id, patch := st.deliverID, cronDeliverPatch(st.dPlat, st.dTo)
	pl := patch["payload"].(map[string]any)
	for i := range st.jobs {
		if st.jobs[i].ID == id { // at once; the reload settles it
			st.jobs[i].Payload.DeliverTo = pl["deliverTo"].(string)
			if v, ok := pl["deliveryPlatform"].(string); ok {
				st.jobs[i].Payload.DeliveryPlatform = v
			}
		}
	}
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CronUpdate(ctx, id, patch)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
			} else {
				a.showToast(g4T("settings.cron.saved", "Saved"))
			}
			a.cronLoad(st)
		})
	}()
}

// cronDeliverDialog picks where a job's results go: Alma (its
// conversation), or a Telegram, Discord or WeChat chat — one its bot has
// seen, or any chat id typed in (Discord: Chicring) — or a chat allowed on
// a plugin's network (yetone/alma#512).
func (a *App) cronDeliverDialog(c *ui.Context, p *theme.Palette, st *cronState) {
	T := g4T
	st.deliver.maxH = .8
	a.g4Modal(c, p, "cron-deliver", &st.deliver, true, func(panel ui.Element) {
		open := st.deliver.open
		g4AlertHeader(c, p, T("settings.cron.deliver", "Deliver results to"), nil)
		opts := []selOpt{{"alma", "Alma"}}
		for _, pl := range cronPlatforms {
			opts = append(opts, selOpt{pl, cronPlatformName(pl)})
		}
		opts = append(opts, cronPlugOpts(st.plugs, st.dPlat)...)
		plug := cronPluginPlat(st.dPlat)
		cur := st.dPlat
		if cur == "" {
			cur = "alma"
		}
		if v, ok := a.sw.sSelect(c, p, "cron-deliver-plat", cur, opts); ok && open && v != cur {
			st.dPlat, st.dTo = v, ""
			if v == "alma" {
				st.dPlat = ""
			} else {
				a.cronLoadKnown(st, v)
			}
		}
		if st.dPlat == "" {
			g4Sm(c, T("settings.cron.deliverAlma", "Results stay in the task's conversation."), p.MutedForeground)
		} else {
			chats, loaded := st.known[st.dPlat]
			if plug { // only an allowed chat gets anything, so none is typed in
				chats, loaded = cronPlugChats(cronPlug(st.plugs, st.dPlat)), st.plugs != nil
			} else {
				g4Input(c.Key("cron-deliver-to"), p, &st.dTo, T("settings.cron.chatId", "Chat ID"))
			}
			switch {
			case !loaded:
			case len(chats) == 0 && plug:
				g4Xs(c, T("settings.cron.noPluginChats", "No chat is allowed yet: allow one in Settings → Channels."), p.MutedForeground)
			case len(chats) == 0:
				g4Xs(c, T("settings.cron.noChats", "No chats yet: message the bot once, or type a chat ID."), p.MutedForeground)
			default:
				ui.Scroll(c.Key("cron-deliver-list")).MaxHeight(240).Shrink(1).Children(func() {
					ui.Column(c).Gap(sgStep2).Children(func() {
						for _, ch := range chats {
							label := ch.Label
							it := ui.ButtonBase(c.Key("cron-dch-"+ch.ExternalChatID)).Padding(sgStep6, sgStep8).Radius(radiusMd).
								AlignItems(ui.Center).Gap(sgInlineX).Label(label).Selected(st.dTo == ch.ExternalChatID)
							if st.dTo == ch.ExternalChatID {
								it.Background(pillHover(p))
							} else if it.Hovered() {
								it.Background(p.Muted)
							}
							it.Transition(colorFade(hoverDuration))
							it.Children(func() {
								ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).
									TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
								if label != ch.ExternalChatID {
									g4Xs(c, ch.ExternalChatID, p.MutedForeground).Shrink(0).NoWrap()
								}
							})
							if it.Clicked() && open {
								st.dTo = ch.ExternalChatID
							}
						}
					})
				})
			}
		}
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("cron-deliver-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel")}).Clicked() {
				st.deliver.open = false
			}
			ok := st.dPlat == "" || strings.TrimSpace(st.dTo) != ""
			if g4Btn(c.Key("cron-deliver-ok"), p, g4B{v: g4Primary, px: 13, label: T("common.save", "Save"), disabled: !ok}).Clicked() && open && ok {
				a.cronDeliverSave(st)
			}
		})
	})
}
