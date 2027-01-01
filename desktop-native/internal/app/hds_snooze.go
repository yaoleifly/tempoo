package app

// Snoozed shelf and live countdown for Herdr chats (Discord: chumyin).
//
// When a Herdr coding agent hits a rate/usage limit (and "Resume after usage
// limits" is enabled) or is manually snoozed, the server attaches
// scheduled_resume to the pane. The sidebar classifies those chats into a
// collapsible "Snoozed" section, sorted soonest-wake-first, showing a quiet
// monochrome tabular-nums countdown ("Snoozed · resumes in 2h 15m") with
// Resume now and Cancel snooze controls.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// snoozeCountdown formats the remaining duration until a snoozed chat wakes,
// e.g. "2h 15m", "45m", "32s", "1d 3h".
func snoozeCountdown(until, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return i18n.T("sidebar.snooze.soon", "soon")
	}
	if d < time.Minute {
		secs := int(d.Round(time.Second) / time.Second)
		if secs < 1 {
			secs = 1
		}
		return fmt.Sprintf("%ds", secs)
	}
	// Round up partial minutes slightly so 2h 14m 50s reads 2h 15m.
	totalMin := int((d + 30*time.Second) / time.Minute)
	if totalMin < 60 {
		return fmt.Sprintf("%dm", totalMin)
	}
	totalHours := totalMin / 60
	remMin := totalMin % 60
	if totalHours < 24 {
		if remMin == 0 {
			return fmt.Sprintf("%dh", totalHours)
		}
		return fmt.Sprintf("%dh %dm", totalHours, remMin)
	}
	days := totalHours / 24
	remHours := totalHours % 24
	if remHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, remHours)
}

// snoozeNextTick returns how soon the UI should repaint to keep a live
// countdown accurate without wasting frames.
func snoozeNextTick(until, now time.Time) time.Duration {
	d := until.Sub(now)
	if d <= 0 {
		return time.Second
	}
	if d < 2*time.Minute {
		return time.Second
	}
	return 15 * time.Second
}

// hdsSnoozeInfo returns the active scheduled resume for a conversation unit
// (the soonest future scheduled_resume among its panes), or nil.
func hdsUnitSnooze(u hdsUnit, nowMs int64) (*herdr.Pane, *herdr.PaneScheduledResume) {
	var bestPane *herdr.Pane
	var best *herdr.PaneScheduledResume
	for i := -1; i < len(u.Kids); i++ {
		cv := &u.Lead
		if i >= 0 {
			cv = &u.Kids[i]
		}
		sr := cv.Pane.ScheduledResume
		if sr == nil || sr.SendAt <= nowMs {
			continue
		}
		if best == nil || sr.SendAt < best.SendAt {
			p := cv.Pane
			bestPane = &p
			best = sr
		}
	}
	return bestPane, best
}

// hdsSplitSnoozed separates snoozed Herdr conversation units from the rest,
// ordering snoozed units soonest-wake-first. With none snoozed and every
// row beside its unit's already, the rest is list itself, not a copy.
func hdsSplitSnoozed(list []herdr.Conversation, nowMs int64) (snoozed, rest []herdr.Conversation) {
	type item struct {
		rows   []herdr.Conversation
		sendAt int64
	}
	var snz []item
	buf := hdsUnitsTemp(list)
	defer hdsUnitsDone(buf)
	units := *buf
	for i := range units {
		if _, sr := hdsUnitSnooze(units[i], nowMs); sr != nil {
			snz = append(snz, item{rows: units[i].rows(), sendAt: sr.SendAt})
		}
	}
	if len(snz) == 0 && len(list) > 0 && hdsInUnitOrder(units, list) {
		return nil, slices.Clip(list)
	}
	rest = make([]herdr.Conversation, 0, len(list))
	for i := range units {
		if _, sr := hdsUnitSnooze(units[i], nowMs); sr == nil {
			rest = units[i].appendRows(rest)
		}
	}
	if len(rest) == 0 {
		rest = nil
	}
	slices.SortStableFunc(snz, func(a, b item) int {
		return cmp.Compare(a.sendAt, b.sendAt)
	})
	for _, it := range snz {
		snoozed = append(snoozed, it.rows...)
	}
	return snoozed, rest
}

// hdsFormatTarget formats a snooze/reset target timestamp in local time,
// showing clock-only for today and date + time for multi-day targets.
func hdsFormatTarget(at, now time.Time) string {
	t := at.In(now.Location())
	sameDay := t.Year() == now.Year() && t.YearDay() == now.YearDay()
	switch i18n.Language() {
	case "zh", "ja":
		if sameDay {
			return t.Format("15:04")
		}
		return t.Format("01-02 15:04")
	case "ko":
		if sameDay {
			return hdsClock(t)
		}
		return sxFormatDay(t, false, false) + " " + hdsClock(t)
	default:
		if sameDay {
			return t.Format("3:04 PM")
		}
		return t.Format("Jan 2, 3:04 PM")
	}
}

// hdsSnoozeSubtitle formats the quiet monochrome live countdown copy for a
// snoozed Herdr pane ("Snoozed · resumes in 2h 15m" or "Snoozed · wakes in 1h").
func hdsSnoozeSubtitle(sr *herdr.PaneScheduledResume, now time.Time) string {
	if sr == nil || sr.SendAt <= 0 {
		return ""
	}
	cd := snoozeCountdown(time.UnixMilli(sr.SendAt), now)
	if sr.Reason == "manual" && sr.Text == "" {
		return i18n.T("herdr.snooze.wakesIn", "Snoozed · wakes in {{in}}", "in", cd)
	}
	return i18n.T("herdr.snooze.resumesIn", "Snoozed · resumes in {{in}}", "in", cd)
}

func (a *App) hdsResumePaneNow(sel hdsSel, pane herdr.Pane, sendPrompt bool) {
	if sel.Store == nil || pane.ID == "" {
		return
	}
	b := herdr.ChatBackendOf(sel.Store.Backend)
	if b == nil {
		return
	}
	text := ""
	if sendPrompt {
		if pane.ScheduledResume != nil && pane.ScheduledResume.Text != "" {
			text = pane.ScheduledResume.Text
		} else {
			text = hdcContinuePrompt()
		}
	}
	paneID := pane.ID
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		if err := b.ResumeNow(ctx, paneID, text, sendPrompt); err != nil {
			a.hdsFail("herdr.snooze.resumeFailed", "Couldn't resume: {{error}}", err)
		}
	}()
}

func (a *App) hdsCancelPaneSnooze(sel hdsSel, paneID string) {
	if sel.Store == nil || paneID == "" {
		return
	}
	b := herdr.ChatBackendOf(sel.Store.Backend)
	if b == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
		defer cancel()
		if err := b.CancelScheduledResume(ctx, paneID); err != nil {
			a.hdsFail("herdr.snooze.cancelFailed", "Couldn't cancel snooze: {{error}}", err)
		}
	}()
}

// hdsSnoozedSection renders the collapsible "Snoozed" shelf in the Herdr
// sidebar, matching Alma's quiet monochrome native aesthetic.
func (a *App) hdsSnoozedSection(c *ui.Context, p *theme.Palette, sel hdsSel, snoozed []herdr.Conversation, showProject bool, activeTab string, nowMs int64) {
	units := hdsUnits(snoozed)
	if len(units) == 0 {
		return
	}
	s := &a.hds
	now := time.UnixMilli(nowMs)
	minTick := time.Minute
	for _, u := range units {
		if _, sr := hdsUnitSnooze(u, nowMs); sr != nil {
			if tick := snoozeNextTick(time.UnixMilli(sr.SendAt), now); tick < minTick {
				minTick = tick
			}
		}
	}
	c.After(minTick)

	a.hdsFoldSection(c, p, "sz", i18n.T("sidebar.snooze.shelf", "Snoozed"), len(units), false, &s.snoozedFolded, "alma.herdr.snoozedFolded", func() {
		ui.Column(c.Key("sz-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
			snap := sel.State.Snapshot
			for _, u := range units {
				u := u
				cv := u.Lead
				space := ""
				if w := snap.FindWorkspace(cv.Tab.WorkspaceID); w != nil {
					space = hdsWsTitle(snap, sel.Host, w)
				}
				ui.Column(c.Key("row:" + cv.RowID())).Shrink(0).Radius(7).Transition(hdsItem()).Children(func() {
					a.hdsSnoozedRow(c, p, sel, u, space, showProject, activeTab, now)
				})
			}
		})
	})
}

func (a *App) hdsSnoozedRow(c *ui.Context, p *theme.Palette, sel hdsSel, u hdsUnit, space string, showProject bool, activeTab string, now time.Time) {
	s := &a.hds
	cv := u.Lead
	nowMs := now.UnixMilli()
	targetPane, sr := hdsUnitSnooze(u, nowMs)
	if targetPane == nil || sr == nil {
		return
	}
	active := activeTab != "" && cv.RowID() == activeTab
	sub := hdsSnoozeSubtitle(sr, now)
	cd := snoozeCountdown(time.UnixMilli(sr.SendAt), now)
	isManual := sr.Reason == "manual" && sr.Text == ""

	b := ui.ButtonBase(c.Key("sz-btn-"+cv.RowID())).FillWidth().Shrink(0).MinHeight(36).Padding(5, 8).Gap(w3Num(9, 8)).
		Radius(mgRowRadius).AlignItems(ui.Start).Label(cv.Title + " " + sub)

	var tip []string
	windowKind := sr.WindowKind
	if windowKind == "" && targetPane.UsageLimit != nil {
		windowKind = targetPane.UsageLimit.WindowKind
	}
	if kl := hdcWindowKindLabel(windowKind); kl != "" {
		tip = append(tip, kl)
	}
	tip = append(tip, sub)
	if showProject && space != "" {
		tip = append(tip, space)
	}
	atLabel := hdsFormatTarget(time.UnixMilli(sr.SendAt), now)
	tip = append(tip, atLabel)
	szTitleTip(c, p, b, joinMiddleDot(tip))

	hov := b.Hovered() && s.ctxMenu == nil
	fg := mgCtlFg(p)
	if active || hov {
		fg = p.Foreground
	}
	if w3On() {
		fg = w3SideRow(c, b, active, fg)
	} else if !active && hov && !a.sbLampOn(c) {
		b.Background(sbHoverFill(p))
	}
	b.Transition(colorFade(150 * time.Millisecond))

	agent := cv.Pane.SessionAgent
	if agent == "" {
		agent = cv.Pane.Agent
	}
	actClicked := false
	b.Children(func() {
		if active && !w3On() {
			ui.Box(c.Key("hl")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(mgRowRadius).Background(mgNavHl(p)).PassThrough().
				Transition(ui.ElementTransition{Animation: &hdsSpring, Match: hdsRowMatch{}})
		}
		if look, ok := a.hdsRowSpace(sel, cv, showProject); ok {
			on := ui.Color{}
			if active && w3On() {
				on = fg
			}
			hdsRowSpaceMark(c, p, look, active, 1, true, on)
		} else {
			hdsAgentMark(c, p, agent, true, true).Margin(4.5, 0, 0, 0)
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			a.hdsTitleFont(ui.Text(c, cv.Title), cv.Title).FontSize(textSm).LineHeight(lhSm).TextColor(fg).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			ui.Text(c, sub).FontSize(11).LineHeight(15.0 / 11.0).FontFeatures("tnum").TextColor(p.MutedForeground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
		})
		if hov && s.drag == nil {
			ui.Row(c.Key("sz-acts")).Shrink(0).Height(textSm * lhSm).Gap(2).AlignItems(ui.Center).Children(func() {
				resumeLbl := i18n.T("herdr.snooze.resumeNow", "Resume now")
				if isManual {
					resumeLbl = i18n.T("sidebar.snooze.wake", "Wake now")
				}
				rb := ui.ButtonBase(c.Key("sz-resume")).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(resumeLbl).Tooltip(resumeLbl)
				rCol := p.MutedForeground.Alpha(0.65)
				if rb.Hovered() {
					rb.Background(p.Foreground.Alpha(0.08))
					rCol = p.Foreground
				}
				rb.Children(func() { ui.Icon(c, hdciRotateCw).Size(12, 12).TextColor(rCol) })
				if rb.Clicked() {
					actClicked = true
					a.hdsResumePaneNow(sel, *targetPane, !isManual)
				}
				cancelLbl := i18n.T("herdr.snooze.cancel", "Cancel snooze")
				cb := ui.ButtonBase(c.Key("sz-cancel")).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(cancelLbl).Tooltip(cancelLbl)
				cCol := p.MutedForeground.Alpha(0.65)
				if cb.Hovered() {
					cb.Background(p.Foreground.Alpha(0.08))
					cCol = p.Foreground
				}
				cb.Children(func() { ui.Icon(c, hdsIX).Size(12, 12).TextColor(cCol) })
				if cb.Clicked() {
					actClicked = true
					a.hdsCancelPaneSnooze(sel, targetPane.ID)
				}
			})
		} else {
			ui.Row(c.Key("sz-cd")).Shrink(0).Height(textSm * lhSm).Gap(3.5).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, sbIClock).Size(10.5, 10.5).Shrink(0).TextColor(p.MutedForeground.Alpha(0.65))
				ui.Text(c, cd).FontSize(hdsSubFs()).LineHeight(1.5).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
			})
		}
	})
	if b.Clicked() && !actClicked && sel.Host != nil {
		a.hdsOpenPane(sel.Host.ID, targetPane.ID)
	}
	if b.RightClicked() {
		bb := b.Bounds()
		x, y, _ := b.PointerPosition()
		m := a.hdsTabCtxMenu(sel, cv, nil, bb.X+x, bb.Y+y, nowMs)
		pn := *targetPane
		m.snoozedPane = &pn
		m.laterTabID, m.laterUntil, m.doneTabID, m.isDone = "", 0, "", false
		if m.handoff == "" && sel.Host != nil && pn.ID != "" && (pn.Agent != "" || pn.SessionAgent != "") && a.client != nil {
			m.handoff, m.handoffHost, m.handoffRemote = pn.ID, sel.Host.ID, sel.Host.Remote
		}
		a.hdsOpenCtx(m)
	}
}

func joinMiddleDot(parts []string) string {
	out := ""
	for _, s := range parts {
		if s == "" {
			continue
		}
		if out != "" {
			out += " · "
		}
		out += s
	}
	return out
}
