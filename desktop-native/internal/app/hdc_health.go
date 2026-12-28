package app

// Abnormal-state recovery bars for Herdr Chat (Discord: Taichi94):
//
//  - Usage limit reached: shows the quota limit + reset time, with actions to
//    switch model immediately (opens the native composer model picker), arm an
//    automatic "Continue" send at reset time, or dismiss for manual handling.
//  - Disconnected agent: shows that the agent exited to a bare shell, with a
//    one-click Resume (or Resume & Send if a draft is ready) action that runs
//    the agent's resume command via /api/herdr/restart-agent.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdcHealthKey(pane herdr.ChatPane) string {
	if pane.Disconnected != nil {
		return "disc:" + pane.Disconnected.Agent + ":" + pane.Disconnected.SessionID + ":" + pane.Disconnected.Command
	}
	if pane.UsageLimit != nil {
		return "limit:" + pane.UsageLimit.WindowKind + ":" + pane.UsageLimit.Message + ":" + pane.UsageLimit.ResetText
	}
	return ""
}

func hdcFormatLocalTarget(ms int64, now time.Time) string {
	return hdsFormatTarget(time.UnixMilli(ms), now)
}

func hdcWindowKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "5h":
		return i18n.T("herdr.health.window5h", "5-hour limit")
	case "session":
		return i18n.T("herdr.health.windowSession", "Session limit")
	case "daily":
		return i18n.T("herdr.health.windowDaily", "Daily limit")
	case "weekly":
		return i18n.T("herdr.health.windowWeekly", "Weekly limit")
	case "monthly":
		return i18n.T("herdr.health.windowMonthly", "Monthly limit")
	default:
		return ""
	}
}

func hdcFormatResetLabelAt(ul *herdr.PaneUsageLimit, now time.Time) string {
	if ul == nil {
		return ""
	}
	if ul.ResetAt > 0 {
		return hdcFormatLocalTarget(ul.ResetAt, now)
	}
	return ul.ResetText
}

func hdcFormatResetLabel(ul *herdr.PaneUsageLimit) string {
	return hdcFormatResetLabelAt(ul, time.Now())
}

func hdcUsageLimitTitle(ul *herdr.PaneUsageLimit, now time.Time) string {
	if ul == nil {
		return i18n.T("herdr.health.usageLimitTitle", "Usage limit reached")
	}
	resetLabel := hdcFormatResetLabelAt(ul, now)
	if kindLabel := hdcWindowKindLabel(ul.WindowKind); kindLabel != "" {
		if resetLabel != "" {
			return i18n.T("herdr.health.windowLimitResets", "{{kind}} · resets {{time}}", "kind", kindLabel, "time", resetLabel)
		}
		return kindLabel
	}
	if resetLabel != "" {
		return i18n.T("herdr.health.usageLimitResets", "Usage limit reached · Resets at {{time}}", "time", resetLabel)
	}
	return i18n.T("herdr.health.usageLimitTitle", "Usage limit reached")
}

func hdcUsageLimitResumeAt(ul *herdr.PaneUsageLimit) int64 {
	now := time.Now()
	if ul != nil && ul.ResetAt > now.UnixMilli() {
		// Margin of 30s past reset, matching Alma main chat (ux33Margin).
		return ul.ResetAt + int64(30*time.Second/time.Millisecond)
	}
	if ul != nil {
		switch strings.ToLower(strings.TrimSpace(ul.WindowKind)) {
		case "monthly":
			return now.Add(6 * time.Hour).UnixMilli()
		case "weekly":
			return now.Add(2 * time.Hour).UnixMilli()
		case "daily":
			return now.Add(30 * time.Minute).UnixMilli()
		}
	}
	return now.Add(15 * time.Minute).UnixMilli()
}

// hdcResumeErr shows why a resume didn't go. herdr refuses it while the
// agent waits on a choice on its screen, and its words ("t4g is blocked
// (waiting)") said nothing: the line says who waits and where.
func (a *App) hdcResumeErr(ps *hdcPaneSt, err error) {
	if herdr.AgentBlocked(err) && ps.sel != nil {
		err = errors.New(i18n.T("herdr.composer.blockedScreen", "{{name}} is waiting on a choice in its terminal. Answer it there first.", "name", ps.sel.Pane.AgentName()))
	}
	a.showError(err.Error())
}

// hdcUsageLimitBar renders the quiet monochrome recovery card above the
// composer when a Herdr agent hits its provider/plan usage limit.
func (a *App) hdcUsageLimitBar(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt) {
	sel := ps.sel
	if sel == nil || sel.Pane.UsageLimit == nil {
		return
	}
	pane := sel.Pane
	ul := pane.UsageLimit
	d := s.draft(ps.key)
	agent := herdr.SlashAgent(pane.Agent, pane.SessionAgent)
	spec, canSwitchModel := herdr.AgentModelSwitch(agent)
	if spec.HostSwitches {
		canSwitchModel = d.picker.opts.Switch
	}
	sched := pane.ScheduledResume
	now := c.Now()
	title := hdcUsageLimitTitle(ul, now)
	if sched != nil && sched.SendAt > 0 {
		c.After(snoozeNextTick(time.UnixMilli(sched.SendAt), now))
	}

	ui.Column(c.Key("hdc-usage-limit")).FillWidth().Gap(8.125).Radius(16.25).Border(1, p.Border).
		Background(p.Background.Alpha(.95)).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .08)).Padding(9.75, 11.375).Children(func() {
		ui.Row(c.Key("top")).FillWidth().AlignItems(ui.Start).Gap(6.5).Children(func() {
			ui.Icon(c, hdciTriangleAlert).Size(12, 12).TextColor(p.MutedForeground).Shrink(0).Margin(2.5, 0, 0, 0)
			ui.Column(c.Key("copy")).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).LineHeight(1.35).TextColor(p.Foreground).TextAlign(ui.Start)
				if msg := strings.TrimSpace(ul.Message); msg != "" {
					ui.Text(c, msg).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Start)
				}
				if sched != nil && sched.SendAt > 0 {
					until := time.UnixMilli(sched.SendAt)
					cd := snoozeCountdown(until, now)
					at := hdcFormatLocalTarget(sched.SendAt, now)
					ui.Text(c, i18n.T("herdr.health.snoozedResumesIn", "Snoozed · resumes in {{in}} ({{time}})", "in", cd, "time", at)).
						FontSize(11.5).LineHeight(1.35).FontFeatures("tnum").TextColor(p.MutedForeground).TextAlign(ui.Start)
				}
			})
			if (ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.MutedForeground, hoverFg: p.Foreground}).
				build(c.Key("dismiss"), p, hdciX, i18n.T("herdr.health.dismiss", "Handle manually")).Clicked() {
				ps.dismissedHealth = hdcHealthKey(pane)
			}
		})
		ui.Row(c.Key("btns")).Wrap().Gap(6.5).AlignItems(ui.Center).Children(func() {
			if sched != nil {
				resumeBtn := hdcOutlineBtn(c.Key("resume-now"), p, hdciRotateCw, i18n.T("herdr.snooze.resumeNow", "Resume now")).Disabled(ps.schedBusy)
				if resumeBtn.Clicked() && !ps.schedBusy && sel.Backend != nil {
					ps.schedBusy = true
					b, paneID, text := sel.Backend, pane.ID, sched.Text
					if text == "" {
						text = hdcContinuePrompt()
					}
					go func() {
						ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
						defer cancel()
						err := b.ResumeNow(ctx, paneID, text, true)
						a.update(func() {
							ps.schedBusy = false
							if err != nil {
								a.hdcResumeErr(ps, err)
							}
						})
					}()
				}
				btn := hdcOutlineBtn(c.Key("cancel-resume"), p, hdciX, i18n.T("herdr.snooze.cancel", "Cancel snooze")).Disabled(ps.schedBusy)
				if btn.Clicked() && !ps.schedBusy && sel.Backend != nil {
					ps.schedBusy = true
					b, paneID := sel.Backend, pane.ID
					go func() {
						ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
						defer cancel()
						err := b.CancelScheduledResume(ctx, paneID)
						a.update(func() {
							ps.schedBusy = false
							if err != nil {
								a.showError(err.Error())
							}
						})
					}()
				}
			} else {
				targetMs := hdcUsageLimitResumeAt(ul)
				atLabel := hdcFormatLocalTarget(targetMs, now)
				lbl := i18n.T("herdr.health.resumeAt", "Resume at {{time}}", "time", atLabel)
				btn := hdcOutlineBtn(c.Key("sched-resume"), p, hdciRotateCw, lbl).Disabled(ps.schedBusy)
				if btn.Clicked() && !ps.schedBusy && sel.Backend != nil {
					ps.schedBusy = true
					b, paneID, text := sel.Backend, pane.ID, hdcContinuePrompt()
					go func() {
						ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
						defer cancel()
						err := b.ScheduleResume(ctx, paneID, targetMs, text)
						a.update(func() {
							ps.schedBusy = false
							if err != nil {
								a.showError(err.Error())
								return
							}
							a.showToast(i18n.T("herdr.health.resumeScheduled", "Will resume at {{time}}", "time", atLabel))
						})
					}()
				}
				resumeBtn := hdcOutlineBtn(c.Key("resume-now"), p, hdciRotateCw, i18n.T("herdr.snooze.resumeNow", "Resume now")).Disabled(ps.schedBusy)
				if resumeBtn.Clicked() && !ps.schedBusy && sel.Backend != nil {
					ps.schedBusy = true
					b, paneID, text := sel.Backend, pane.ID, hdcContinuePrompt()
					go func() {
						ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
						defer cancel()
						err := b.ResumeNow(ctx, paneID, text, true)
						a.update(func() {
							ps.schedBusy = false
							if err != nil {
								a.hdcResumeErr(ps, err)
							}
						})
					}()
				}
			}
			if canSwitchModel && d != nil {
				if hdcOutlineBtn(c.Key("switch-model"), p, hdciSparkles, i18n.T("herdr.health.switchModel", "Switch model")).Clicked() {
					d.picker.continueAfterPick = true
					d.picker.mpop.open = true
					d.picker.epop.open = false
					d.picker.search, d.picker.hi, d.picker.focused, d.picker.scroll = "", -1, false, true
				}
			}
		})
	})
}

// hdcSnoozedBar renders the quiet monochrome banner above the composer when a
// Herdr pane is snoozed without an active usage-limit banner.
func (a *App) hdcSnoozedBar(c *ui.Context, p *theme.Palette, _ *hdcState, ps *hdcPaneSt) {
	sel := ps.sel
	if sel == nil || sel.Pane.ScheduledResume == nil {
		return
	}
	pane := sel.Pane
	sched := pane.ScheduledResume
	now := c.Now()
	if sched.SendAt <= now.UnixMilli() {
		return
	}
	until := time.UnixMilli(sched.SendAt)
	c.After(snoozeNextTick(until, now))
	isManual := sched.Reason == "manual" && sched.Text == ""
	copyText := hdsSnoozeSubtitle(sched, now) + " (" + hdcFormatLocalTarget(sched.SendAt, now) + ")"

	ui.Row(c.Key("hdc-snoozed")).FillWidth().Gap(8.125).Radius(16.25).Border(1, p.Border).
		Background(p.Background.Alpha(.95)).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .08)).Padding(8.125, 11.375).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, sbIClock).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
		ui.Text(c, copyText).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).LineHeight(1.35).FontFeatures("tnum").
			TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
		wakeLbl := i18n.T("herdr.snooze.resumeNow", "Resume now")
		if isManual {
			wakeLbl = i18n.T("sidebar.snooze.wake", "Wake now")
		}
		if hdcOutlineBtn(c.Key("wake-now"), p, hdciRotateCw, wakeLbl).Disabled(ps.schedBusy).Clicked() && !ps.schedBusy && sel.Backend != nil {
			ps.schedBusy = true
			b, paneID, text := sel.Backend, pane.ID, sched.Text
			go func() {
				ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
				defer cancel()
				err := b.ResumeNow(ctx, paneID, text, !isManual)
				a.update(func() {
					ps.schedBusy = false
					if err != nil {
						a.hdcResumeErr(ps, err)
					}
				})
			}()
		}
		if hdcOutlineBtn(c.Key("cancel-snooze"), p, hdciX, i18n.T("herdr.snooze.cancel", "Cancel snooze")).Disabled(ps.schedBusy).Clicked() && !ps.schedBusy && sel.Backend != nil {
			ps.schedBusy = true
			b, paneID := sel.Backend, pane.ID
			go func() {
				ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
				defer cancel()
				err := b.CancelScheduledResume(ctx, paneID)
				a.update(func() {
					ps.schedBusy = false
					if err != nil {
						a.showError(err.Error())
					}
				})
			}()
		}
	})
}

// hdcDisconnectedBar renders the quiet monochrome recovery card above the
// composer when a Herdr agent disconnected/exited to a bare shell.
func (a *App) hdcDisconnectedBar(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt, showScreen func()) {
	sel := ps.sel
	if sel == nil || sel.Pane.Disconnected == nil {
		return
	}
	pane := sel.Pane
	disc := pane.Disconnected
	d := s.draft(ps.key)
	name := pane.AgentName()
	title := i18n.T("herdr.health.disconnectedTitle", "{{name}} disconnected", "name", name)

	ui.Column(c.Key("hdc-disconnected")).FillWidth().Gap(8.125).Radius(16.25).Border(1, p.Border).
		Background(p.Background.Alpha(.95)).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .08)).Padding(9.75, 11.375).Children(func() {
		ui.Row(c.Key("top")).FillWidth().AlignItems(ui.Start).Gap(6.5).Children(func() {
			ui.Icon(c, hdciTriangleAlert).Size(12, 12).TextColor(p.MutedForeground).Shrink(0).Margin(2.5, 0, 0, 0)
			ui.Column(c.Key("copy")).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).LineHeight(1.35).TextColor(p.Foreground).TextAlign(ui.Start)
				if disc.Reason != "" {
					ui.Text(c, disc.Reason).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Start)
				}
				if disc.Command != "" {
					ui.Text(c, disc.Command).Selectable().Font(theme.FontMono).FontSize(11).LineHeight(1.35).
						TextColor(p.MutedForeground.Alpha(.75)).TextAlign(ui.Start)
				}
			})
		})
		ui.Row(c.Key("btns")).Gap(6.5).AlignItems(ui.Center).Children(func() {
			if pane.CanRestart() {
				hasDraft := d != nil && d.canSend()
				lbl := i18n.T("herdr.health.resume", "Resume {{name}}", "name", name)
				if hasDraft {
					lbl = i18n.T("herdr.health.resumeAndSend", "Resume & Send")
				}
				if hdcOutlineBtn(c.Key("resume"), p, hdciRotateCw, lbl).Clicked() {
					thenPrompt := ""
					if hasDraft {
						thenPrompt = hdcJoinMessage(d.atts, d.text)
						if len(d.cites) > 0 {
							thenPrompt = hdcCitesSend(d.cites, thenPrompt)
						}
						if d.quote != nil {
							thenPrompt = hdQuoteSend(d.quote, thenPrompt)
						}
						d.text, d.atts, d.cites, d.quote, d.caret = "", nil, nil, nil, 0
						artPrefDel(hdcDraftKey(ps.key))
					}
					a.hdcRestartAgent(sel, thenPrompt)
				}
			}
			if hdcOutlineBtn(c.Key("screen"), p, hdciSquareTerminal, i18n.T("herdr.pane.showScreen", "Show terminal")).Clicked() {
				showScreen()
			}
		})
	})
}
