package app

// A herdr chat's goal and loop (GET /api/herdr/ongoing): what its agent
// was told to work toward (`/goal`) and what it repeats (`/loop`), read
// from the agent's own transcript by the host's Alma. A chip beside the
// header's branch says it at a glance and opens a card with the whole of
// it; the composer's target button sets one, as text sent to the agent;
// the sidebar's row carries a small mark. The phone shows the same
// (AgentGoalSheet.swift, HerdrGoal.kt).

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdOgCheck is one check of a goal: met or not, and the checker's words.
type hdOgCheck struct {
	At     int64
	Met    bool
	Reason string
}

// hdOgGoal is a chat's goal. Status is active, met or failed (Claude
// Code), or Codex's active, paused, blocked, usage_limited,
// budget_limited, complete.
type hdOgGoal struct {
	Objective   string
	Status      string
	Since, At   int64 // ms
	Checks      int
	Last        *hdOgCheck
	Earlier     []hdOgCheck
	TokenBudget int64
	TokensUsed  int64
	TimeUsed    int64 // seconds
}

// hdOgLoop is a chat's loop: a prompt run every Every seconds (0 for
// self-paced), or on Cron; Next is when it runs again (ms, 0 unknown).
type hdOgLoop struct {
	Prompt string
	Every  int64
	Cron   string
	Next   int64
	Runs   int
	Since  int64
	Last   int64
}

type hdOngoing struct {
	Goal *hdOgGoal
	Loop *hdOgLoop
}

func hdOgNum(m map[string]any, k string) int64 {
	f, _ := m[k].(float64)
	return int64(f)
}

func hdOgStr(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func hdOgParseCheck(v any) (hdOgCheck, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return hdOgCheck{}, false
	}
	met, _ := m["met"].(bool)
	return hdOgCheck{At: hdOgNum(m, "at"), Met: met, Reason: strings.TrimSpace(hdOgStr(m, "reason"))}, true
}

// hdOgParse reads one pane's detail; ok is false when it holds nothing.
func hdOgParse(v any) (hdOngoing, bool) {
	m, _ := v.(map[string]any)
	var o hdOngoing
	if g, _ := m["goal"].(map[string]any); g != nil {
		goal := &hdOgGoal{Objective: strings.TrimSpace(hdOgStr(g, "objective")), Status: hdOgStr(g, "status"),
			Since: hdOgNum(g, "since"), At: hdOgNum(g, "at"), Checks: int(hdOgNum(g, "checks")),
			TokenBudget: hdOgNum(g, "tokenBudget"), TokensUsed: hdOgNum(g, "tokensUsed"), TimeUsed: hdOgNum(g, "timeUsedSeconds")}
		if c, ok := hdOgParseCheck(g["last"]); ok {
			goal.Last = &c
		}
		ea, _ := g["earlier"].([]any)
		for _, e := range ea {
			if c, ok := hdOgParseCheck(e); ok {
				goal.Earlier = append(goal.Earlier, c)
			}
		}
		if goal.Status == "" {
			goal.Status = "active"
		}
		o.Goal = goal
	}
	if l, _ := m["loop"].(map[string]any); l != nil {
		o.Loop = &hdOgLoop{Prompt: strings.TrimSpace(hdOgStr(l, "prompt")), Every: hdOgNum(l, "every"), Cron: hdOgStr(l, "cron"),
			Next: hdOgNum(l, "next"), Runs: int(hdOgNum(l, "runs")), Since: hdOgNum(l, "since"), Last: hdOgNum(l, "last")}
	}
	return o, o.Goal != nil || o.Loop != nil
}

// hdOgParseAll reads the route's {ongoing: {pane: detail}}.
func hdOgParseAll(v any) map[string]hdOngoing {
	m, _ := v.(map[string]any)
	raw, _ := m["ongoing"].(map[string]any)
	out := map[string]hdOngoing{}
	for pane, d := range raw {
		if o, ok := hdOgParse(d); ok {
			out[pane] = o
		}
	}
	return out
}

// The goal's states, as the chip groups them.
func (g *hdOgGoal) done() bool   { return g.Status == "met" || g.Status == "complete" }
func (g *hdOgGoal) failed() bool { return g.Status == "failed" }
func (g *hdOgGoal) held() bool {
	switch g.Status {
	case "paused", "blocked", "usage_limited", "budget_limited":
		return true
	}
	return false
}
func (g *hdOgGoal) active() bool { return !g.done() && !g.failed() && !g.held() }

// hdOgHost is what is known of one computer's chats.
type hdOgHost struct {
	byPane map[string]hdOngoing
	at     time.Time
	busy   bool
	off    bool // the host's Alma doesn't have the route
}

const hdOgEvery = 30 * time.Second

// hdsPollOngoing asks the selected computer every half minute. Called
// each frame, beside hdsPollPRs.
func (a *App) hdsPollOngoing(sel hdsSel) {
	if sel.Host == nil || sel.Store == nil || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	s := &a.hds
	if s.ongoing == nil {
		s.ongoing = map[string]*hdOgHost{}
	}
	h := s.ongoing[sel.Host.ID]
	if h == nil {
		h = &hdOgHost{}
		s.ongoing[sel.Host.ID] = h
	}
	if h.busy || h.off || time.Since(h.at) < hdOgEvery {
		return
	}
	h.busy, h.at = true, time.Now()
	be := sel.Store.Backend
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/herdr/ongoing")
		a.update(func() {
			h.busy = false
			switch {
			case err != nil:
			case hdsNoRoute(r):
				h.off = true // an older Alma
			case r.OK && r.JSON != nil:
				h.byPane = hdOgParseAll(r.JSON)
			}
		})
		time.AfterFunc(hdOgEvery+time.Second, func() { a.update(func() {}) })
	}()
}

// hdOgAgain asks again now, and twice more while the agent takes in what
// was sent.
func (a *App) hdOgAgain(host string) {
	again := func() {
		if h := a.hds.ongoing[host]; h != nil {
			h.at = time.Time{}
		}
	}
	again()
	for _, d := range []time.Duration{4 * time.Second, 12 * time.Second} {
		time.AfterFunc(d, func() { a.update(again) })
	}
}

// hdOgFor is the pane's goal and loop, if it has any.
func (a *App) hdOgFor(host, pane string) (hdOngoing, bool) {
	h := a.hds.ongoing[host]
	if h == nil || h.byPane == nil {
		return hdOngoing{}, false
	}
	o, ok := h.byPane[pane]
	return o, ok
}

// hdOgAgent is the pane's agent, when it takes a goal from the chat:
// "claude" or "codex", else "".
func hdOgAgent(p herdr.ChatPane) string {
	a := p.SessionAgent
	if a == "" {
		a = p.Agent
	}
	if a == "claude" || a == "codex" {
		return a
	}
	return ""
}

// hdOgOneLine keeps a slash command's argument on its line: a newline in
// the pasted text would send the command early.
func hdOgOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// hdOgCommand is the text set sends: `/goal …`, or `/loop [every] …`.
func hdOgCommand(kind, text, every string) string {
	text = hdOgOneLine(text)
	if text == "" {
		return ""
	}
	if kind == "loop" {
		if every != "" {
			return "/loop " + every + " " + text
		}
		return "/loop " + text
	}
	return "/goal " + text
}

// hdOgStopLoop asks Claude Code to end its loop: there is no command for
// it, so it is told not to schedule the next round.
const hdOgStopLoop = "Stop the loop: don't schedule another wakeup, and delete the cron jobs you created for it."

var hdOgPresets = []string{"10m", "30m", "1h", ""}

// hdOgDur is a span, short: 45s, 32m, 2h 5m, 3d.
func hdOgDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(max(int(d/time.Second), 0)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return strconv.Itoa(h) + "h"
		}
		return strconv.Itoa(h) + "h " + strconv.Itoa(m) + "m"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// hdOgClock is a moment: 14:40 today, else Dec 4 14:40.
func hdOgClock(ms int64, now time.Time) string {
	t := time.UnixMilli(ms).Local()
	n := now.Local()
	if t.Year() == n.Year() && t.YearDay() == n.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2 15:04")
}

// hdOgEveryLabel is a loop's pace: Every 30m, a cron line, or Self-paced.
func hdOgEveryLabel(l *hdOgLoop) string {
	switch {
	case l.Every > 0:
		return i18n.T("herdr.ongoing.every", "Every {{span}}", "span", hdOgDur(time.Duration(l.Every)*time.Second))
	case l.Cron != "":
		return l.Cron
	}
	return i18n.T("herdr.ongoing.selfPaced", "Self-paced")
}

// hdOgGoalLabel is the goal's part of the chip and its tone: 0 quiet, 1
// held (amber).
func hdOgGoalLabel(g *hdOgGoal, now time.Time) (string, string, int) {
	switch {
	case g.done():
		return i18n.T("herdr.ongoing.goalMet", "Goal met"), "", 0
	case g.failed():
		return i18n.T("herdr.ongoing.goalFailed", "Goal failed"), "", 0
	case g.Status == "budget_limited":
		return i18n.T("herdr.ongoing.budget", "Budget used up"), "", 1
	case g.Status == "usage_limited":
		return i18n.T("herdr.ongoing.usage", "Usage limit"), "", 1
	case g.Status == "blocked":
		return i18n.T("herdr.ongoing.blocked", "Blocked"), "", 1
	case g.held():
		return i18n.T("herdr.ongoing.paused", "Paused"), "", 1
	}
	span := ""
	if g.Since > 0 {
		span = hdOgDur(now.Sub(time.UnixMilli(g.Since)))
	}
	return i18n.T("herdr.ongoing.goal", "Goal"), span, 0
}

// hdOgLoopLabel is the loop's part of the chip: the next run, else its pace.
func hdOgLoopLabel(l *hdOgLoop, now time.Time) string {
	if l.Next > now.UnixMilli() {
		return hdOgClock(l.Next, now)
	}
	if l.Every > 0 {
		return hdOgEveryLabel(l)
	}
	return i18n.T("herdr.ongoing.loop", "Loop")
}

func hdOgAmber(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#d1a77f")
	}
	return ui.Hex("#a8743f")
}

// hdOgPaneSt is a pane's card and editor.
type hdOgPaneSt struct {
	open    bool
	pres    presence
	more    bool // the last check's words unclamped
	earlier bool // the earlier checks listed

	edit     bool
	editPres presence
	editFrom string // "chip" or "composer": the control it hangs from
	kind     string // "goal" or "loop"
	text     string
	every    string // a preset, "" self-paced
	focus    bool
}

type hdOgDotKey struct{}

// hdcOngoingChip is the chip beside the branch, with its card.
func (a *App) hdcOngoingChip(c *ui.Context, p *theme.Palette, sel *hdcSel, ps *hdcPaneSt) ui.Element {
	o, ok := a.hdOgFor(sel.HostID, sel.Pane.ID)
	st := &ps.og
	if !ok {
		st.open = false
		if st.edit && st.editFrom == "chip" {
			// Nothing to hang from; the composer's button carries it.
			st.editFrom = "composer"
		}
		return ui.Element{}
	}
	now := time.Now()
	b := ui.ButtonBase(c.Key("hdc-ongoing")).Height(22.75).Shrink(0).AlignItems(ui.Center).Gap(4.875).Padding(0, 7.5).Radius(radiusMd).
		Border(1, lineSoft(p)).Label(i18n.T("herdr.ongoing.title", "Goal and loop"))
	if b.Hovered() || st.open {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		if g := o.Goal; g != nil {
			label, span, tone := hdOgGoalLabel(g, now)
			ink := p.MutedForeground
			icon := luTarget
			switch {
			case tone == 1:
				ink, icon = hdOgAmber(p), cviiPause
			case g.done():
				icon = cviiCircleCheck
			case g.failed():
				icon = luCircleX
			}
			ui.Icon(c, icon).Size(11.375, 11.375).TextColor(ink).Shrink(0)
			fg := p.Foreground.Alpha(.85)
			if tone == 1 {
				fg = ink
			}
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
			if g.active() {
				dot := ui.Box(c.Key("dot")).Size(4, 4).Radius(2).Background(p.MutedForeground).Shrink(0)
				cvIndPulse(c, dot)
			}
			if span != "" {
				ui.Text(c, span).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
			}
		}
		if l := o.Loop; l != nil {
			if o.Goal != nil {
				ui.Box(c.Key("sep")).Width(1).Height(11).Margin(0, 1.5).Background(lineSoft(p)).Shrink(0)
			}
			ui.Icon(c, cviiRefreshCw).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, hdOgLoopLabel(l, now)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
		}
	})
	if o.Goal != nil && o.Goal.active() {
		// The span counts up: once a minute is enough, but for its first
		// minute, in seconds (hdOgDur), which a spinner in the window kept
		// fresh when it built the view on every frame.
		if span := now.Sub(time.UnixMilli(o.Goal.Since)); o.Goal.Since > 0 && span >= 0 && span < time.Minute {
			c.After(time.Second - span%time.Second + 5*time.Millisecond)
		} else {
			c.After(time.Minute - time.Duration(now.Second())*time.Second)
		}
	}
	if b.Clicked() {
		st.open = !st.open
		st.edit = false
	}
	a.hdcOngoingCard(c, p, b, sel, ps, o, now)
	if st.editFrom == "chip" {
		a.hdcOngoingEditor(c, p, b, sel, ps, false)
	}
	return b
}

// hdcOngoingSend sends text to the pane's agent and asks again for what
// it holds.
func (a *App) hdcOngoingSend(sel *hdcSel, ps *hdcPaneSt, text string) {
	if text == "" {
		return
	}
	host := sel.HostID
	a.hdcPrompt(ps, text, false, func(err error) {
		if err != nil {
			a.showError(err.Error())
		}
		a.hdOgAgain(host)
	})
}

// hdcOngoingCard is the chip's card: the goal, then the loop.
func (a *App) hdcOngoingCard(c *ui.Context, p *theme.Palette, anchor ui.Element, sel *hdcSel, ps *hdcPaneSt, o hdOngoing, now time.Time) {
	st := &ps.og
	open := st.open
	shown := st.pres.shown(open)
	if !shown {
		return
	}
	agent := hdOgAgent(sel.Pane)
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(6, 0, 0, 0)
		st.pres.radix(panel, open, 0, -4, 0, 0)
		menuPanel(panel, p, 340).Padding(0).Gap(0)
		panel.Children(func() {
			section := func(key string, fn func()) {
				ui.Column(c.Key(key)).FillWidth().Padding(11.375, 13).Gap(8.125).Children(fn)
			}
			head := func(icon *ui.SVG, title, aside string, asideInk ui.Color) {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
					ui.Icon(c, icon).Size(13, 13).TextColor(p.Foreground).Shrink(0)
					ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).NoWrap()
					ui.Spacer(c).Grow(1)
					ui.Text(c, aside).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(asideInk).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				})
			}
			meta := func(s string) {
				ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).TextAlign(ui.Start)
			}
			actions := func(fn func()) {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6.5).Margin(1.625, 0, 0, 0).Children(fn)
			}
			quiet := func(key, label string) bool {
				return mgBtn(c.Key(key), p, btnOpt{V: btnGhost, Sm: true, Label: label}).Shrink(0).Clicked() && open
			}
			outline := func(key string, icon *ui.SVG, label string) bool {
				return mgBtn(c.Key(key), p, btnOpt{V: btnOutlineSm, Sm: true, Icon: icon, Label: label}).Shrink(0).Clicked() && open
			}
			addRow := func(key string, icon *ui.SVG, label string) bool {
				r := ui.ButtonBase(c.Key(key)).FillWidth().Height(30).AlignItems(ui.Center).Gap(8).Padding(0, 13).Label(label)
				fg := p.MutedForeground
				if r.Hovered() {
					r.Background(rowHover(p))
					fg = p.Foreground
				}
				r.Children(func() {
					ui.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0)
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
				})
				return r.Clicked() && open
			}
			openEditor := func(kind, text string) {
				st.open = false
				st.edit, st.editFrom, st.kind, st.text, st.focus = true, "chip", kind, text, true
				if st.every == "" && kind == "loop" {
					st.every = "30m"
				}
			}

			if g := o.Goal; g != nil {
				section("goal", func() {
					aside, ink := "", p.MutedForeground
					switch {
					case g.done():
						aside = i18n.T("herdr.ongoing.met", "Met")
						if g.Last != nil && g.Last.At > 0 {
							aside += " · " + hdOgClock(g.Last.At, now)
						}
					case g.failed():
						aside = i18n.T("herdr.ongoing.failed", "Failed")
					case g.held():
						aside, _, _ = hdOgGoalLabel(g, now)
						ink = hdOgAmber(p)
					default:
						aside = i18n.T("herdr.ongoing.working", "Working")
						if g.Since > 0 {
							aside += " · " + hdOgDur(now.Sub(time.UnixMilli(g.Since)))
						}
					}
					head(luTarget, i18n.T("herdr.ongoing.goal", "Goal"), aside, ink)
					if g.Objective != "" {
						ui.Text(c, g.Objective).FontSize(13).LineHeight(1.45).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(8).Ellipsis("…")
					}
					var parts []string
					if g.Since > 0 {
						parts = append(parts, i18n.T("herdr.ongoing.set", "Set {{time}}", "time", hdOgClock(g.Since, now)))
					}
					if g.Checks > 0 {
						parts = append(parts, i18n.T("herdr.ongoing.checks", "{{count}} checks", "count", strconv.Itoa(g.Checks)))
					}
					if g.TokenBudget > 0 {
						parts = append(parts, herdr.CompactTokens(int(g.TokensUsed))+" / "+herdr.CompactTokens(int(g.TokenBudget))+" "+i18n.T("herdr.ongoing.tokens", "tokens"))
					} else if g.TokensUsed > 0 {
						parts = append(parts, herdr.CompactTokens(int(g.TokensUsed))+" "+i18n.T("herdr.ongoing.tokens", "tokens"))
					}
					if g.TimeUsed > 0 {
						parts = append(parts, hdOgDur(time.Duration(g.TimeUsed)*time.Second))
					}
					if len(parts) > 0 {
						meta(strings.Join(parts, " · "))
					}
					if g.TokenBudget > 0 {
						frac := min(float32(g.TokensUsed)/float32(g.TokenBudget), 1)
						ui.Box(c.Key("budget")).FillWidth().Height(3).Radius(1.5).Background(p.Foreground.Alpha(.07)).Children(func() {
							ink := p.MutedForeground
							if g.Status == "budget_limited" {
								ink = hdOgAmber(p)
							}
							ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).WidthPercent(frac * 100).Radius(1.5).Background(ink)
						})
					}
					if l := g.Last; l != nil && l.Reason != "" {
						box := ui.ButtonBase(c.Key("last")).FillWidth().Column().AlignItems(ui.Start).Gap(3.25).Padding(8.125, 9.75).Radius(8).
							Background(p.Foreground.Alpha(.04)).Label(l.Reason)
						box.Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(4.875).Children(func() {
								icon := luX
								if l.Met {
									icon = cviiCheck
								}
								ui.Icon(c, icon).Size(11, 11).TextColor(p.MutedForeground).Shrink(0)
								meta(i18n.T("herdr.ongoing.lastCheck", "Last check") + " · " + hdOgClock(l.At, now))
							})
							t := ui.Text(c, l.Reason).FontSize(12).LineHeight(1.45).TextColor(p.Foreground.Alpha(.85)).TextAlign(ui.Start)
							if !st.more {
								t.MaxLines(3).Ellipsis("…")
							}
						})
						if box.Clicked() {
							st.more = !st.more
						}
					}
					if n := len(g.Earlier); n > 0 {
						t := ui.ButtonBase(c.Key("earlier")).AlignItems(ui.Center).Gap(4.875).Label("earlier")
						fg := p.MutedForeground
						if t.Hovered() {
							fg = p.Foreground
						}
						t.Children(func() {
							ch := ui.Icon(c, cviiChevronDown).Size(11, 11).TextColor(fg).Shrink(0)
							if st.earlier {
								ch.Rotate(180)
							}
							ui.Text(c, i18n.T("herdr.ongoing.earlier", "{{count}} earlier checks", "count", strconv.Itoa(n))).
								FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
						})
						if t.Clicked() {
							st.earlier = !st.earlier
						}
						if st.earlier {
							for i, e := range g.Earlier {
								ui.Row(c.Key("e" + strconv.Itoa(i))).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
									icon := luX
									if e.Met {
										icon = cviiCheck
									}
									ui.Icon(c, icon).Size(10, 10).TextColor(p.MutedForeground).Shrink(0)
									ui.Text(c, hdOgClock(e.At, now)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
									ui.Text(c, hdOgOneLine(e.Reason)).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground.Alpha(.7)).
										MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start)
								})
							}
						}
					}
					if agent != "" {
						actions(func() {
							if outline("edit", luPencil, i18n.T("herdr.ongoing.edit", "Edit")) {
								openEditor("goal", g.Objective)
							}
							if agent == "codex" && (g.Status == "paused" || g.active()) {
								if g.Status == "paused" {
									if outline("resume", cviiPlay, i18n.T("herdr.ongoing.resume", "Resume")) {
										a.hdcOngoingSend(sel, ps, "/goal resume")
									}
								} else if outline("pause", cviiPause, i18n.T("herdr.ongoing.pause", "Pause")) {
									a.hdcOngoingSend(sel, ps, "/goal pause")
								}
							}
							ui.Spacer(c).Grow(1)
							if quiet("clear", i18n.T("herdr.ongoing.clear", "Clear goal")) {
								a.hdcOngoingSend(sel, ps, "/goal clear")
								st.open = false
							}
						})
					}
				})
			} else if agent != "" {
				if addRow("add-goal", luTarget, i18n.T("herdr.ongoing.setGoal", "Set a goal…")) {
					openEditor("goal", "")
				}
			}
			if (o.Goal != nil || agent != "") && (o.Loop != nil || agent == "claude") {
				ui.Box(c.Key("rule")).FillWidth().Height(1).Background(lineSoft(p)).Shrink(0)
			}
			if l := o.Loop; l != nil {
				section("loop", func() {
					aside := hdOgEveryLabel(l)
					if l.Next > now.UnixMilli() {
						aside += " · " + i18n.T("herdr.ongoing.nextIn", "next in {{span}}", "span", hdOgDur(time.UnixMilli(l.Next).Sub(now)+30*time.Second))
					}
					head(cviiRefreshCw, i18n.T("herdr.ongoing.loop", "Loop"), aside, p.MutedForeground)
					if l.Prompt != "" {
						ui.Box(c.Key("prompt")).FillWidth().Padding(6.5, 9.75).Radius(8).Background(p.Foreground.Alpha(.04)).Children(func() {
							ui.Text(c, l.Prompt).Font(theme.FontMono).FontSize(12).LineHeight(1.45).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(4).Ellipsis("…")
						})
					}
					var parts []string
					if l.Runs > 0 {
						parts = append(parts, i18n.T("herdr.ongoing.runs", "Run {{count}}", "count", strconv.Itoa(l.Runs)))
					}
					if l.Since > 0 {
						parts = append(parts, i18n.T("herdr.ongoing.since", "since {{time}}", "time", hdOgClock(l.Since, now)))
					}
					if l.Last > 0 {
						parts = append(parts, i18n.T("herdr.ongoing.last", "last {{time}}", "time", hdOgClock(l.Last, now)))
					}
					if len(parts) > 0 {
						meta(strings.Join(parts, " · "))
					}
					if agent == "claude" {
						actions(func() {
							if l.Prompt != "" && outline("run", cviiPlay, i18n.T("herdr.ongoing.runNow", "Run now")) {
								a.hdcOngoingSend(sel, ps, l.Prompt)
								st.open = false
							}
							ui.Spacer(c).Grow(1)
							if quiet("stop", i18n.T("herdr.ongoing.stop", "Stop loop")) {
								a.hdcOngoingSend(sel, ps, hdOgStopLoop)
								st.open = false
							}
						})
					}
				})
			} else if agent == "claude" {
				if addRow("add-loop", cviiRefreshCw, i18n.T("herdr.ongoing.startLoop", "Start a loop…")) {
					openEditor("loop", "")
				}
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.open = false
		}
	})
}

// hdcOngoingButton is the composer's target button, which opens the
// editor (claude and codex only).
func (a *App) hdcOngoingButton(c *ui.Context, p *theme.Palette, sel *hdcSel, ps *hdcPaneSt) {
	agent := hdOgAgent(sel.Pane)
	if agent == "" {
		return
	}
	st := &ps.og
	if !a.featOn(featGoals) && !(st.edit && st.editFrom == "composer") { // features_shown.go
		return
	}
	label := i18n.T("herdr.ongoing.setGoal", "Set a goal…")
	if agent == "claude" {
		label = i18n.T("herdr.ongoing.setGoalOrLoop", "Goal or loop…")
	}
	b := ghostIcon{w: 22.75, radius: 11.375, icon: 13, fg: p.Foreground}.build(c.Key("ongoing"), p, luTarget, label)
	if st.edit && st.editFrom == "composer" {
		b.Background(p.Muted)
	}
	if b.Clicked() {
		if st.edit && st.editFrom == "composer" {
			st.edit = false
		} else {
			st.open = false
			kind := "goal"
			if o, ok := a.hdOgFor(sel.HostID, sel.Pane.ID); ok && o.Goal != nil && o.Goal.active() && o.Loop == nil && agent == "claude" {
				kind = "loop" // a goal is set already: the likelier ask is a loop
			}
			st.edit, st.editFrom, st.kind, st.text, st.focus = true, "composer", kind, "", true
			if st.every == "" {
				st.every = "30m"
			}
		}
	}
	if st.editFrom == "composer" {
		a.hdcOngoingEditor(c, p, b, sel, ps, true)
	}
}

// hdcOngoingEditor sets a goal or starts a loop: what is typed goes to the
// agent as its own command, shown before it is sent.
func (a *App) hdcOngoingEditor(c *ui.Context, p *theme.Palette, anchor ui.Element, sel *hdcSel, ps *hdcPaneSt, above bool) {
	st := &ps.og
	open := st.edit
	shown := st.editPres.shown(open)
	if !shown {
		return
	}
	agent := hdOgAgent(sel.Pane)
	if agent != "claude" {
		st.kind = "goal"
	}
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		if above {
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 6, 0)
			st.editPres.radix(panel, open, 0, 4, 0, 1)
		} else {
			panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(6, 0, 0, 0)
			st.editPres.radix(panel, open, 0, -4, 0, 0)
		}
		menuPanel(panel, p, 340).Padding(9.75).Gap(8.125)
		every := st.every
		if every == "self" {
			every = ""
		}
		cmd := hdOgCommand(st.kind, st.text, every)
		submit := func() {
			if cmd == "" || !open {
				return
			}
			a.hdcOngoingSend(sel, ps, cmd)
			st.edit, st.text = false, ""
		}
		panel.Children(func() {
			if agent == "claude" {
				on := 0
				if st.kind == "loop" {
					on = 1
				}
				labels := []string{i18n.T("herdr.ongoing.goal", "Goal"), i18n.T("herdr.ongoing.loop", "Loop")}
				// In a row, so the group hugs its segments.
				ui.Row(c.Key("og-kind-row")).Children(func() {
					if i := hdcSegments(c, p, "og-kind", i18n.T("herdr.ongoing.title", "Goal and loop"), labels, nil, on, false); i >= 0 && i != on {
						st.kind = []string{"goal", "loop"}[i]
						st.focus = true
					}
				})
			}
			ph := i18n.T("herdr.ongoing.goalPlaceholder", "Done when… e.g. all tests pass and CI is green")
			if st.kind == "loop" {
				ph = i18n.T("herdr.ongoing.loopPlaceholder", "What to run each time, e.g. /babysit-prs")
			}
			ta := ui.TextAreaBase(c.Key("og-text"), &st.text).Lines(2, 6).MinHeight(52).FillWidth().
				Placeholder(ph).PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
				Padding(6.5, 9.75).Radius(radiusMd).Border(1, p.Input).Label(ph)
			if p.Dark {
				ta.Background(p.Input.Alpha(0.3))
			}
			if ta.Focused() {
				ta.BorderColor(p.Ring).InsetShadow(0, 0, 0, 1, p.Ring)
			}
			if st.focus && open {
				st.focus = false
				ta.Focus()
			}
			ta.OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0:
					st.text = k.Text()
					every := st.every
					if every == "self" {
						every = ""
					}
					cmd = hdOgCommand(st.kind, st.text, every)
					submit()
					return true
				case k.Key == ui.KeyEscape:
					st.edit = false
					return true
				}
				return false
			})
			if st.kind == "loop" {
				labels := []string{"10m", "30m", "1h", i18n.T("herdr.ongoing.selfPaced", "Self-paced")}
				keys := []string{"10m", "30m", "1h", "self"}
				on := 1
				for i, k := range keys {
					if k == st.every {
						on = i
					}
				}
				ui.Row(c.Key("og-every-row")).Children(func() {
					if i := hdcSegments(c, p, "og-every", i18n.T("herdr.ongoing.pace", "How often"), labels, nil, on, true); i >= 0 {
						st.every = keys[i]
					}
				})
			}
			if cmd != "" {
				ui.Row(c.Key("og-hint")).FillWidth().AlignItems(ui.Center).Gap(4.875).Children(func() {
					ui.Text(c, i18n.T("herdr.ongoing.sends", "Sends")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
					ui.Box(c).Padding(0, 4.875).Radius(4).Background(p.Foreground.Alpha(.05)).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, cmd).Font(theme.FontMono).FontSize(11).LineHeight(lhXs).TextColor(p.Foreground.Alpha(.8)).MaxLines(1).Ellipsis("…")
					})
				})
			}
			ui.Row(c.Key("og-actions")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
				if mgBtn(c.Key("cancel"), p, btnOpt{V: btnGhost, Sm: true, Label: i18n.T("common.cancel", "Cancel")}).Shrink(0).Clicked() && open {
					st.edit = false
				}
				ui.Spacer(c).Grow(1)
				label := i18n.T("herdr.ongoing.setGoalBtn", "Set goal")
				if st.kind == "loop" {
					label = i18n.T("herdr.ongoing.startLoopBtn", "Start loop")
				}
				if mgBtn(c.Key("go"), p, btnOpt{V: btnPrimary, Sm: true, Label: label, Disabled: cmd == ""}).Shrink(0).Clicked() {
					submit()
				}
			})
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.edit = false
		}
	})
}

// hdsRowOngoing is what a row's mark tells of its chat: a goal at work or
// held, a loop; nil for neither.
func (a *App) hdsRowOngoing(host, pane string) (g *hdOgGoal, l *hdOgLoop) {
	o, ok := a.hdOgFor(host, pane)
	if !ok {
		return nil, nil
	}
	g, l = o.Goal, o.Loop
	if g != nil && !g.active() && !g.held() {
		g = nil // met or failed: the chat itself says so
	}
	return g, l
}

// hdsOngoingMark is the row's mark: ◎ for a goal at work, amber ⏸ for one
// held, ↻ and the next run for a loop.
func hdsOngoingMark(c *ui.Context, p *theme.Palette, g *hdOgGoal, l *hdOgLoop) {
	now := time.Now()
	ink := p.MutedForeground.Alpha(.85)
	ui.Row(c.Key("og-mark")).Shrink(0).AlignItems(ui.Center).Gap(3.25).Height(16).Children(func() {
		switch {
		case l != nil:
			if g != nil && g.held() {
				ui.Icon(c, cviiPause).Size(10, 10).TextColor(hdOgAmber(p)).Shrink(0)
			} else if g != nil {
				ui.Icon(c, luTarget).Size(11, 11).TextColor(ink).Shrink(0)
			}
			ui.Icon(c, cviiRefreshCw).Size(10, 10).TextColor(ink).Shrink(0)
			if l.Next > now.UnixMilli() {
				ui.Text(c, hdOgClock(l.Next, now)).FontSize(hdsSubFs()).LineHeight(1.5).FontFeatures("tnum").TextColor(ink).NoWrap()
			}
		case g.held():
			lbl, _, _ := hdOgGoalLabel(g, now)
			ui.Icon(c, cviiPause).Size(10, 10).TextColor(hdOgAmber(p)).Shrink(0).Label(lbl)
		default:
			ui.Icon(c, luTarget).Size(11, 11).TextColor(ink).Shrink(0).Label(i18n.T("herdr.ongoing.goal", "Goal"))
		}
	})
}
