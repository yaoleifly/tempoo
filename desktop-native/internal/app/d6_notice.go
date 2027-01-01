package app

import (
	"errors"
	"strings"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PersonalNoticeActions.tsx: approve / decline under a personal-agent
// approval notice in the main conversation. Once decided the server
// rewrites the notice's metadata (message_updated, folded in through the
// ledger like any live write) and the row turns into a one-line status.

type d6NoticeLocal struct {
	busy bool
	err  string
}

// d6RoutineChip is the line under a routine's reply in the conversation
// it was posted to: the routine's name, a click away from the run's own
// "⏰ Cron" thread, where the whole run (its tool calls, its full output)
// reads — the side thread is hidden from the sidebar, so without it the
// run could only be found by search (Discord: Taichi94). The phone shows
// the same as PersonalRoutineReply.
//
// A routine run on its own reports through the personal agent instead, as a
// type "message" notice of kind routine (and a jobId); that is the everyday
// routine report, and it wears the same chip. Other runs' reports (a
// dispatched job, an inbound message) get it too, by their title, as the
// phone's session chip does.
func (a *App) d6RoutineChip(c *ui.Context, p *theme.Palette, m *api.Message, streaming bool, top float32) {
	if streaming || m == nil {
		return
	}
	var meta api.D6NoticeMeta
	if !m.Metadata.Get("personal", &meta) || meta.ThreadID == "" || meta.ThreadID == m.ThreadID {
		return
	}
	label, icon, ok := d6RunChipLabel(meta)
	if !ok {
		return
	}
	// In a row, so the chip is as wide as its label, not the column.
	ui.Row(c.Key("d6-routine-row-"+m.ID)).FillWidth().Margin(top, 0, 0, 0).Gap(9.75).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("d6-routine-"+m.ID)).Padding(3.25, 8.125).Gap(4.875).Radius(radiusMd).
			Border(1, p.Border.Alpha(0.7)).AlignItems(ui.Center).Label(label)
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(p.Muted)
			fg = p.Foreground
		}
		b.Children(func() {
			ui.Icon(c, icon).Size(11.375, 11.375).TextColor(p.MutedForeground)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
		})
		if b.Clicked() {
			a.navigate(meta.ThreadID)
		}
		if d6ClippedReport(messageText(m)) {
			l := ui.Text(c.Key("d6-full-"+m.ID), i18n.T("chat.openFullText", "Open full text")).FontSize(textXs).LineHeight(lhXs).
				FontWeight(500).TextColor(p.Primary).Underline().Cursor(ui.CursorPointer)
			if l.Hovered() {
				l.TextColor(p.Primary.Alpha(.8))
			}
			if l.Clicked() {
				a.d6OpenRunText(meta.ThreadID, m.ID)
			}
		}
	})
}

// d6ClippedReport: a run's report as servers before 0.4.1476 posted it,
// cut to 1500 UTF-16 units and ended with "…" (personal.ReportOf keeps at
// least half of them). The run's own thread still has all of it, so such a
// report gets Open full text beside its chip, read from there: hundreds of
// old routine reports read whole again without touching the database
// (Discord: Taichi94).
func d6ClippedReport(text string) bool {
	t := strings.TrimRight(text, " \n")
	if !strings.HasSuffix(t, "…") {
		return false
	}
	n := len(utf16.Encode([]rune(t)))
	return n >= 600 && n <= 1500
}

// d6OpenRunText shows the last reply of a run's thread in the full-text
// dialog (msg_huge.go); with none to read, it opens the thread.
func (a *App) d6OpenRunText(threadID, key string) {
	cl := a.client
	if cl == nil {
		a.navigate(threadID)
		return
	}
	go func() {
		th, err := cl.ThreadWindow(a.ctx, threadID, 8, "", 0)
		text := ""
		if err == nil && th != nil {
			for i := len(th.Messages) - 1; i >= 0 && text == ""; i-- {
				if th.Messages[i].Role() == "assistant" {
					text = strings.TrimSpace(messageText(&th.Messages[i]))
				}
			}
		}
		a.update(func() {
			if text == "" {
				a.navigate(threadID)
				return
			}
			a.msgOpenFull("run-"+key, text)
		})
	}()
}

// d6RunChipLabel is the chip a notice wears under its text, if any: a
// routine's reply or report reads "Cron: <name>"; another run's report its
// title.
func d6RunChipLabel(meta api.D6NoticeMeta) (string, *ui.SVG, bool) {
	routine := meta.Type == "routine" || (meta.Type == "message" && (meta.Kind == "routine" || meta.JobID != ""))
	switch {
	case routine && meta.Title != "":
		return "Cron: " + meta.Title, pjiAlarmClock, true
	case routine:
		return i18n.T("settings.personal.kind.routine", "Routine"), pjiAlarmClock, true
	case meta.Type == "message" && meta.RunID != "" && meta.Kind != "":
		label := meta.Title
		if label == "" {
			label = i18n.T("settings.personal.kind."+meta.Kind, meta.Kind)
		}
		return label, pjiMessagesSquare, true
	}
	return "", nil, false
}

// d6NoticeActions renders under an assistant message whose
// metadata.personal is an approval, when it is not streaming.
func (a *App) d6NoticeActions(c *ui.Context, p *theme.Palette, m *api.Message, streaming bool) {
	if streaming || m == nil {
		return
	}
	var meta api.D6NoticeMeta
	if !m.Metadata.Get("personal", &meta) || meta.Type != "approval" || meta.ApprovalID == "" {
		return
	}
	T := i18n.T
	if meta.Status != "" && meta.Status != "pending" {
		label := T("personal.notice.expired", "This request expired.")
		switch meta.Status {
		case "approved":
			label = T("personal.notice.approved", "Approved. The run is continuing.")
		case "denied":
			label = T("personal.notice.denied", "Declined.")
		}
		a.y2NoticeDetails(c, p, meta.ApprovalID, meta.Action) // y2_notice.go: 6e14bf08
		ui.Text(c.Key("d6-notice-status-"+meta.ApprovalID), label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		return
	}
	a.y2NoticeDetails(c, p, meta.ApprovalID, meta.Action) // y2_notice.go: 6e14bf08
	row := ui.Row(c.Key("d6-notice-" + meta.ApprovalID)).AlignItems(ui.Center).Gap(6.5)
	st := ui.Local(row, d6NoticeLocal{}, func() d6NoticeLocal { return d6NoticeLocal{} })
	row.Children(func() {
		decide := func(decision string) {
			client := a.client
			if client == nil || st.busy {
				return
			}
			st.busy, st.err = true, ""
			id := meta.ApprovalID
			go func() {
				_, err := client.PersonalDecide(a.ctx, id, decision)
				a.update(func() {
					st.busy = false
					if err != nil {
						st.err = d6ErrText(err)
					}
				})
			}()
		}
		if d6SmButton(c.Key("approve"), p, btnPrimary, T("personal.notice.approve", "Approve"), st.busy).Clicked() {
			decide("approve")
		}
		if d6SmButton(c.Key("deny"), p, btnOutline, T("personal.notice.deny", "Decline"), st.busy).Clicked() {
			decide("deny")
		}
		if st.err != "" {
			ui.Text(c, st.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Shrink(1).MinWidth(0)
		}
	})
}

// d6ErrText is an error as people read it: the server's own words ("Already
// approved"), without the "alma api 409:" a client error starts with.
func d6ErrText(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	return err.Error()
}
