package app

// Scheduled send: a message the thread sends by itself at a chosen time.
// The case it is for is a turn that stopped on a usage limit ("resets at
// 3pm"): set "继续" for 15:00 and walk away. The server keeps it in the
// thread's metadata.scheduledSend and sends it (electron/scheduledSend.ts),
// so it goes out with the window closed, and every window and phone sees it.
//
//   - the composer's + menu has Schedule a send…: a dialog with the
//     message (the draft, else "Continue") and when — a few presets, or a
//     date and a time (a time already past today means tomorrow);
//   - while one is set, a banner over the composer says what goes out when,
//     with Send now and a cancel X.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var ssDlg struct {
	open        bool
	pres        presence
	thread      string
	text        string
	date, clock string
	fromDraft   bool // text is the draft, cleared once it is scheduled
	focus       bool
	busy        bool
	// hd: the herdr chat it is for (hdc_sched_send.go), nil for a thread;
	// hdDraft, the composer's text it was opened on.
	hd      *hdcPaneSt
	hdDraft string
}

// ssPresets are the dialog's quick times.
var ssPresets = []struct {
	key, en string
	d       time.Duration
}{
	{"chat.scheduledSend.in30m", "30 min", 30 * time.Minute},
	{"chat.scheduledSend.in1h", "1 hour", time.Hour},
	{"chat.scheduledSend.in3h", "3 hours", 3 * time.Hour},
	{"chat.scheduledSend.in5h", "5 hours", 5 * time.Hour},
}

// ssOpen opens the dialog for thread id: what is set already, else the
// draft (or "Continue") an hour from now.
func (a *App) ssOpen(id string) {
	now := time.Now()
	at := now.Add(time.Hour)
	text, fromDraft := strings.TrimSpace(a.draft[id]), true
	if text == "" {
		text, fromDraft = i18n.T("chat.scheduledSend.continue", "Continue"), false
	}
	if s := api.ThreadScheduledSend(a.threadByID(id)); s != nil {
		text, fromDraft, at = s.Text, false, s.Time()
	}
	ssDlg.open, ssDlg.thread, ssDlg.focus, ssDlg.busy = true, id, true, false
	ssDlg.hd, ssDlg.hdDraft = nil, ""
	ssDlg.text, ssDlg.fromDraft = text, fromDraft
	ssDlg.date, ssDlg.clock = at.Format("2006-01-02"), at.Format("15:04")
}

// ssAt is the dialog's time: ux49At's reading, except that a time already
// past today is that time tomorrow — "15:00" typed at 16:00 means tomorrow.
func ssAt(date, clock string, now time.Time) (time.Time, bool) {
	at, ok := ux49At(date, clock, now)
	if !ok && !at.IsZero() && at.Format("2006-01-02") == now.Format("2006-01-02") {
		at = at.AddDate(0, 0, 1)
		ok = at.After(now)
	}
	return at, ok
}

func (a *App) ssDialog(c *ui.Context, p *theme.Palette) { a.ssDialogFor(c, p, nil) }

// ssDialogFor is the dialog where hd's view draws it: the thread view
// (hd nil) or a herdr chat's, so only one of them draws it.
func (a *App) ssDialogFor(c *ui.Context, p *theme.Palette, hd *hdcPaneSt) {
	if ssDlg.hd != hd {
		return
	}
	cancel := func() { ssDlg.open = false }
	now := time.Now()
	at, ok := ssAt(ssDlg.date, ssDlg.clock, now)
	text := strings.TrimSpace(ssDlg.text)
	can := ok && text != "" && !ssDlg.busy
	submit := func() {
		switch {
		case !can:
		case ssDlg.hd != nil:
			a.hdcSsSchedule(ssDlg.hd, text, at, ssDlg.fromDraft, ssDlg.hdDraft)
		default:
			a.ssSchedule(ssDlg.thread, text, at, ssDlg.fromDraft)
		}
	}
	msgDialog(c, p, "ss-dialog", &ssDlg.pres, ssDlg.open, cancel, 380, func() {
		g4DlgHeader(c, p, i18n.T("chat.scheduledSend.title", "Schedule a send"), "")
		ui.Column(c).Gap(8).Padding(0, sgStep16, sgStep6, sgStep16).Children(func() {
			msg := g3Input(c.Key("ss-text"), p, &ssDlg.text, i18n.T("chat.scheduledSend.continue", "Continue")).MinWidth(0).Radius(swCardRadius)
			if msg.Submitted() {
				submit()
			}
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(150).Shrink(0).Children(func() { szPaDateInput(c, p, &ssDlg.date) })
				tm := g3Input(c.Key("ss-time"), p, &ssDlg.clock, "15:00").Grow(1).MinWidth(0).Radius(swCardRadius).Height(swControlH).
					Label(i18n.T("chat.scheduledSend.time", "Time"))
				if ssDlg.focus && ssDlg.pres.entering {
					// The time is what is typed most ("resets at 3pm"), so it has the caret.
					ssDlg.focus = false
					tm.Focus()
					tm.SetTextSelection(0, len([]rune(ssDlg.clock)))
				}
				if tm.Submitted() {
					submit()
				}
			})
			ui.Row(c).Gap(4.875).Children(func() {
				for _, ps := range ssPresets {
					t := now.Add(ps.d)
					on := ok && at.Format("2006-01-02 15:04") == t.Format("2006-01-02 15:04")
					v := btnGhost
					if on {
						v = btnOutline
					}
					if mgBtn(c.Key("ss-p-"+ps.key), p, btnOpt{V: v, Sm: true, Label: i18n.T(ps.key, ps.en)}).Shrink(0).Clicked() {
						ssDlg.date, ssDlg.clock = t.Format("2006-01-02"), t.Format("15:04")
					}
				}
			})
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			label := i18n.T("chat.scheduledSend.title", "Schedule a send")
			if ok {
				label = i18n.T("chat.scheduledSend.sendAt", "Send at {{when}}", "when", ux28When(at, now))
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: label, disabled: !can}).Clicked() {
				submit()
			}
		})
	})
}

// ssSchedule sets id's send; fromDraft clears the draft it came from.
func (a *App) ssSchedule(id, text string, at time.Time, fromDraft bool) {
	c := a.client
	if c == nil {
		return
	}
	ssDlg.busy = true
	go func() {
		s, err := c.SetScheduledSend(a.ctx, id, text, at, "")
		a.update(func() {
			ssDlg.busy = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			ssDlg.open = false
			if fromDraft && strings.TrimSpace(a.draft[id]) == text {
				a.draft[id] = ""
			}
			a.ssPatchLocal(id, s)
		})
	}()
}

// ssCancel takes id's send off.
func (a *App) ssCancel(id string) {
	c := a.client
	if c == nil {
		return
	}
	a.ssPatchLocal(id, nil)
	go func() {
		if err := c.CancelScheduledSend(a.ctx, id); err != nil {
			a.update(func() {
				a.showError(err.Error())
				a.fetchThreads()
			})
		}
	}()
}

// ssSendNow sends id's scheduled message now: the same send, due now.
func (a *App) ssSendNow(id string, s *api.ScheduledSend) {
	c := a.client
	if c == nil {
		return
	}
	a.ssPatchLocal(id, nil)
	go func() {
		if _, err := c.SetScheduledSend(a.ctx, id, s.Text, time.Now(), ""); err != nil {
			a.update(func() {
				a.showError(err.Error())
				a.fetchThreads()
			})
		}
	}()
}

// ssPatchLocal puts s in the local copy of id's metadata, so the banner
// follows at once; the server's thread_updated brings the same.
func (a *App) ssPatchLocal(id string, s *api.ScheduledSend) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	m := map[string]any{}
	if len(t.Metadata) > 0 {
		_ = json.Unmarshal(t.Metadata, &m)
	}
	if s == nil {
		m["scheduledSend"] = nil
	} else {
		m["scheduledSend"] = s
	}
	if b, err := json.Marshal(m); err == nil {
		t.Metadata = b
	}
	a.sbTouch()
}

// ssBanner is the open thread's send, while one is set.
func (a *App) ssBanner(c *ui.Context, p *theme.Palette, id string) {
	s := api.ThreadScheduledSend(a.threadByID(id))
	if s == nil {
		return
	}
	now := time.Now()
	cvBanner(c, p, "cvb-ssend", sbIClock, func() {
		msg := i18n.T("chat.scheduledSend.banner", "Sends “{{text}}” at {{when}}", "when", ux28When(s.Time(), now), "text", ssOneLine(s.Text))
		t := ui.ButtonBase(c.Key("cvb-ssend-edit")).Grow(1).Shrink(1).MinWidth(0).Label(msg)
		t.Children(func() {
			ui.Text(c, msg).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).MinWidth(0).MaxLines(1).Ellipsis("…")
		})
		if t.Clicked() {
			a.ssOpen(id)
		}
		if cvBannerAction(c, p, "cvb-ssend-now", i18n.T("chat.scheduledSend.sendNow", "Send now")) {
			a.ssSendNow(id, s)
		}
		if cvBannerClose(c, p, "cvb-ssend-x", i18n.T("chat.scheduledSend.cancel", "Cancel scheduled send")) {
			a.ssCancel(id)
		}
	})
	// Re-read while it is pending: the banner's "at" turns from today to
	// tomorrow at midnight, and it leaves as soon as the send goes out.
	c.After(30 * time.Second)
}

// ssOneLine is text as one short line for the banner.
func ssOneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return s
}
