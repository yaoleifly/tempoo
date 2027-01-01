package app

// ---- ux49: Snooze until a chosen time ----
//
// T3Code's snooze menu ends with Custom…, a dialog for any date and time.
// Alma's offered only the presets (an hour, three, this evening, tomorrow,
// next week). Custom… now opens a small dialog: the date (with its
// calendar) and the time, the Snooze button live only while that is still
// ahead.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var ux49 struct {
	open       bool
	pres       presence
	thread     string
	date, time string
	focus      bool
}

// ux49Open opens the dialog for thread id, at an hour from now.
func (a *App) ux49Open(id string) {
	at := time.Now().Add(time.Hour)
	ux49.open, ux49.thread, ux49.focus = true, id, true
	ux49.date, ux49.time = at.Format("2006-01-02"), at.Format("15:04")
}

// ux49At is the chosen time, ok only while it is a valid time ahead of now.
func ux49At(date, clock string, now time.Time) (time.Time, bool) {
	clock = strings.TrimSpace(clock)
	var hm time.Time
	var err error
	for _, f := range []string{"15:04", "15.04", "1504", "15"} {
		if hm, err = time.Parse(f, clock); err == nil {
			break
		}
	}
	if err != nil {
		return time.Time{}, false
	}
	d, err := time.ParseInLocation("2006-01-02", date, now.Location())
	if err != nil {
		return time.Time{}, false
	}
	at := time.Date(d.Year(), d.Month(), d.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
	return at, at.After(now)
}

func (a *App) ux49Dialog(c *ui.Context, p *theme.Palette) {
	cancel := func() { ux49.open = false }
	at, ok := ux49At(ux49.date, ux49.time, time.Now())
	submit := func() {
		if !ok {
			return
		}
		ux49.open = false
		a.ux28SnoozeThread(ux49.thread, at)
	}
	msgDialog(c, p, "ux49-snooze", &ux49.pres, ux49.open, cancel, 360, func() {
		g4DlgHeader(c, p, i18n.T("sidebar.snooze.customTitle", "Snooze until"), "")
		ui.Row(c).Gap(6.5).Padding(sgStep6, sgStep16).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(150).Shrink(0).Children(func() { szPaDateInput(c, p, &ux49.date) })
			tm := g3Input(c.Key("ux49-time"), p, &ux49.time, "09:00").Grow(1).MinWidth(0).Radius(swCardRadius).Height(swControlH).Label(i18n.T("sidebar.snooze.time", "Time"))
			if ux49.focus && ux49.pres.entering {
				ux49.focus = false
				tm.Focus()
				tm.SetTextSelection(0, len([]rune(ux49.time)))
			}
			if tm.Submitted() {
				submit()
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("sidebar.snooze.menu", "Snooze"), disabled: !ok}).Clicked() {
				submit()
			}
		})
	})
}
