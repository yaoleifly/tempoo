package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The /date/:rangeId page (DateReferencePage) and the /team page.

// cvDate is the date page's state for one rangeId. Times are formatted
// once when the sources arrive, never per frame.
type cvDate struct {
	rangeID    string
	start, end string
	tz         string
	loc        *time.Location
	valid      bool
	loading    bool
	err        string
	src        *api.CVDateSources
	times      map[string]string // raw RFC 3339 -> toLocaleString in tz
	indexing   string
	indexErr   string
	indexEpoch int
	indexStop  chan struct{} // closed to cancel the running index loop
	calAsked   bool
	calLoading bool
	cal        *api.CVDateCalendar
	calErr     string
}

var cvDateRe = lazyre.New(`^(\d{4}-\d{2}-\d{2})\.\.(\d{4}-\d{2}-\d{2})~(.+)$`)

// cvDateEnter is parseDateRangeId plus the page's SWR fetch.
func (a *App) cvDateEnter(rangeID string) {
	d := &a.cv.date
	if d.rangeID == rangeID && d.src != nil {
		a.cvDateFetch() // revalidate on re-entry, keep what is shown
		return
	}
	if d.indexStop != nil {
		close(d.indexStop)
	}
	*d = cvDate{rangeID: rangeID, indexEpoch: d.indexEpoch + 1}
	m := cvDateRe.FindStringSubmatch(rangeID)
	if m == nil || m[1] >= m[2] {
		return
	}
	if _, err := time.Parse("2006-01-02", m[1]); err != nil {
		return
	}
	if _, err := time.Parse("2006-01-02", m[2]); err != nil {
		return
	}
	loc, err := time.LoadLocation(m[3])
	if err != nil {
		return
	}
	d.start, d.end, d.tz, d.loc, d.valid = m[1], m[2], m[3], loc, true
	d.loading = true
	a.cvDateFetch()
}

func (a *App) cvDateFetch() {
	cl, id := a.client, a.cv.date.rangeID
	if cl == nil || !a.cv.date.valid {
		return
	}
	go func() {
		src, err := cl.CVResolveDate(a.ctx, id)
		a.update(func() {
			d := &a.cv.date
			if d.rangeID != id {
				return
			}
			d.loading = false
			if err != nil {
				d.err = err.Error()
				return
			}
			d.err, d.src = "", src
			d.times = map[string]string{}
			add := func(s string) {
				if s != "" {
					d.times[s] = cvLocaleTime(s, d.loc)
				}
			}
			for _, t := range src.Threads {
				add(t.LastMessageAt)
			}
			for _, j := range src.ScheduledTasks {
				add(j.DueAt)
			}
			if src.RunHistory != nil {
				for _, r := range src.RunHistory.Runs {
					add(r.StartedAt)
					if r.CompletedAt != nil {
						add(*r.CompletedAt)
					}
				}
			}
		})
	}()
}

func (a *App) cvDateCalendarFetch() {
	cl, id := a.client, a.cv.date.rangeID
	if cl == nil {
		return
	}
	a.cv.date.calAsked, a.cv.date.calLoading, a.cv.date.calErr = true, true, ""
	go func() {
		cal, err := cl.CVDateCalendar(a.ctx, id)
		a.update(func() {
			d := &a.cv.date
			if d.rangeID != id {
				return
			}
			d.calLoading = false
			if err != nil {
				d.calErr = err.Error()
				return
			}
			d.cal = cal
			if cal.Error != "" {
				d.calErr = cal.Error
			}
			for _, e := range cal.Events {
				d.times[e.StartDate] = cvLocaleTime(e.StartDate, d.loc)
				d.times[e.EndDate] = cvLocaleTime(e.EndDate, d.loc)
			}
		})
	}()
}

// cvDateIndex is indexThread: page through POST /api/refs/time-index
// until nextOffset is null, then refetch; a newer epoch cancels it.
func (a *App) cvDateIndex(threadID string) {
	cl := a.client
	if cl == nil {
		return
	}
	d := &a.cv.date
	d.indexEpoch++
	epoch := d.indexEpoch
	d.indexing, d.indexErr = threadID, ""
	if d.indexStop != nil {
		close(d.indexStop)
	}
	stop := make(chan struct{})
	d.indexStop = stop
	go func() {
		off, chunk := 0, 0
		var err error
		for {
			var next, nextChunk *int
			next, nextChunk, err = cl.CVIndexTime(a.ctx, threadID, off, chunk)
			if err != nil || next == nil {
				break
			}
			select {
			case <-stop:
				return
			default:
			}
			off, chunk = *next, 0
			if nextChunk != nil {
				chunk = *nextChunk
			}
		}
		a.update(func() {
			d := &a.cv.date
			if d.indexEpoch != epoch {
				return
			}
			d.indexing, d.indexStop = "", nil
			if err != nil {
				d.indexErr = err.Error()
				return
			}
			a.cvDateFetch()
		})
	}()
}

// cvLocaleTime is toLocaleString(en, {timeZone}): "1/2/2026, 3:04:05 PM".
func cvLocaleTime(s string, loc *time.Location) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	if loc != nil {
		t = t.In(loc)
	}
	return t.Format("1/2/2006, 3:04:05 PM")
}

// cvPage renders the non-thread route, reporting whether one was shown.
func (a *App) cvPage(c *ui.Context, p *theme.Palette) bool {
	switch {
	case a.cvRoute() == bdRoute: // boards (bd_page.go), beside the herdr sidebar
		a.bdPage(c, p)
		return true
	case a.cvRoute() == lgRoute: // legion (lg_page.go)
		a.lgPage(c, p)
		return true
	case a.hdsOn(): // herdr: AgentsPage (hds_page.go)
		a.hdsPage(c, p)
		return true
	case strings.HasPrefix(a.cv.page, "/date/"):
		a.cvDatePage(c, p)
		return true
	case a.cv.page == "/team":
		a.cvTeamPage(c, p)
		return true
	}
	return false
}

// cvPageBack is the page's back button: back when there is history, else
// home.
func (a *App) cvPageBack(c *ui.Context, p *theme.Palette) {
	label := i18n.T("common.back", "Back")
	b := ui.ButtonBase(c).AlignSelf(ui.Start).Gap(3.25).AlignItems(ui.Center).Margin(0, 0, 9.75, 0).Label(label)
	fg := fadeColor(b, fgKey{}, p.MutedForeground, hoverDuration)
	if b.Hovered() {
		fg = fadeColor(b, fgKey{}, p.Foreground, hoverDuration)
	}
	b.Children(func() {
		ui.Icon(c, cviArrowLeft).Size(11.375, 11.375).TextColor(fg)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	})
	if b.Clicked() {
		if a.canGoBack() {
			a.goBack()
		} else {
			a.navigate("")
		}
	}
}

func (a *App) cvH2(c *ui.Context, p *theme.Palette, s string) { a.cvH2After(c, p, s, 0) }

// cvH2After is cvH2 below a block with bottom margin after: CSS collapses
// that into mt-5 (the max, not the sum), which mygo margins don't do.
func (a *App) cvH2After(c *ui.Context, p *theme.Palette, s string, after float32) {
	ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Margin(16.25-after, 0, 6.5, 0)
}

func cvMuted(c *ui.Context, p *theme.Palette, s string, size, lh float32) ui.Element {
	return ui.Text(c, s).FontSize(size).LineHeight(lh).TextColor(p.MutedForeground)
}

// cvCard is "rounded border p-3".
func cvCard(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Column(c).Radius(radiusSm).Border(1, p.Border).Padding(9.75)
}

func (a *App) cvDatePage(c *ui.Context, p *theme.Palette) {
	d := &a.cv.date
	ui.Scroll(c).Grow(1).Children(func() {
		// p-6, measured from the strip: Electron's page box starts 8 DIP
		// above topBarH (the button lands at y 60.3).
		ui.Column(c).Padding(13.3, 19.5, 19.5, 19.5).Children(func() {
			a.cvPageBack(c, p)
			if !d.valid {
				ui.Text(c, i18n.T("dateReference.invalid", "Invalid date reference")).FontSize(textBody).TextColor(p.Foreground)
				return
			}
			ui.Text(c, d.start+" → "+d.end).FontSize(14.625).LineHeight(22.75 / 14.625).FontWeight(600).TextColor(p.Foreground)
			cvMuted(c, p, d.tz+" · "+i18n.T("dateReference.endExclusive", "End date is exclusive"), textXs, lhXs).Margin(3.25, 0, 0, 0)
			cvMuted(c, p, i18n.T("dateReference.coverage", ""), textSm, lhSm).Margin(13, 0, 0, 0).Padding(9.75). // my-4: its bottom collapses into the h2 mt-5
																Radius(radiusXs).Border(1, p.Border).Background(p.Muted.Alpha(0.3))
			if d.loading {
				ui.Text(c, i18n.T("common.loading", "Loading...")).FontSize(textBody).TextColor(p.Foreground)
			}
			if d.err != "" {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, d.err).FontSize(textBody).TextColor(p.Foreground)
					if ui.ButtonBase(c).Label("retry").Children(func() {
						ui.Text(c, i18n.T("dateReference.retry", "Retry")).FontSize(textBody).TextColor(p.Foreground)
					}).Clicked() {
						a.cvDateFetch()
					}
				})
			}
			if d.src == nil {
				return
			}
			a.cvDateSections(c, p, d)
		})
	})
}

func (a *App) cvLink(c *ui.Context, p *theme.Palette, label string, size float32, fg ui.Color, onClick func()) ui.Element {
	b := ui.ButtonBase(c).AlignSelf(ui.Start).Label(label)
	col := fg
	if b.Hovered() {
		col = p.Primary
	}
	b.Children(func() { ui.Text(c, label).FontSize(size).LineHeight(lhSm).TextColor(col).SingleLine() })
	if b.Clicked() {
		onClick()
	}
	return b
}

func (a *App) cvDateSections(c *ui.Context, p *theme.Palette, d *cvDate) {
	src := d.src
	more := func(on bool) {
		if on {
			cvMuted(c, p, i18n.T("dateReference.moreSources", "More sources exist; this list is not complete coverage."), textSm, lhSm).
				TextColor(ui.Hex("#b08b70")).Margin(6.5, 0, 0, 0)
		}
	}
	a.cvH2After(c, p, i18n.T("dateReference.conversations", "Conversations with messages in this range"), 0)
	if len(src.Threads) == 0 {
		cvMuted(c, p, i18n.T("dateReference.noConversations", ""), textSm, lhSm)
	}
	ui.Column(c).Gap(6.5).Children(func() {
		for i := range src.Threads {
			t := &src.Threads[i]
			cvCard(c.Key("dt-"+t.ID), p).Children(func() {
				a.cvLink(c, p, t.Title, textSm, p.Foreground, func() { a.navigate(t.ID) })
				// The inline <time> sits on an 18.25 DIP line box (the
				// link's strut), its glyphs 5.05 below the line top.
				cvMuted(c, p, d.times[t.LastMessageAt], textXs, lhXs).Margin(4.05, 0, 1.2, 0)
				label := i18n.T("dateReference.indexOriginal", "Index this conversation's original time records")
				if d.indexing == t.ID {
					label = i18n.T("dateReference.indexing", "Indexing original pages…")
				}
				busy := d.indexing != ""
				b := ui.ButtonBase(c).AlignSelf(ui.Start).Margin(6.5, 0, 1.35, 0).Label(label).Disabled(busy)
				b.Children(func() { ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary) })
				if b.Clicked() && !busy {
					a.cvDateIndex(t.ID)
				}
			})
		}
	})
	more(src.HasMore)
	if d.indexErr != "" {
		ui.Text(c, d.indexErr).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Margin(6.5, 0, 0, 0)
	}
	if d.indexing != "" {
		a.cvLink(c, p, i18n.T("common.cancel", "Cancel"), textSm, p.MutedForeground, func() {
			d.indexEpoch++
			d.indexing = ""
			if d.indexStop != nil {
				close(d.indexStop)
				d.indexStop = nil
			}
		})
	}

	a.cvH2(c, p, i18n.T("dateReference.workRecords", "Related work records"))
	cvMuted(c, p, i18n.T("dateReference.workCoverage", ""), textXs, lhXs).Margin(0, 0, 6.5, 0)
	if wr := src.WorkRecords; wr != nil {
		ui.Column(c).Gap(6.5).Children(func() {
			for i := range wr.Facts {
				f := &wr.Facts[i]
				card := cvCard(c.Key("wr-"+f.MessageID+"-"+string(rune('a'+i%26))), p)
				if card.Hovered() {
					card.Background(p.Muted)
				}
				card.Children(func() {
					ui.Text(c, f.Title+" · "+i18n.T("dateReference.states."+f.State, f.State)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					var parts []string
					if f.EventDate != nil {
						parts = append(parts, i18n.T("dateReference.eventDate", "Event date")+": "+*f.EventDate)
					}
					if f.DueDate != nil {
						parts = append(parts, i18n.T("dateReference.dueDate", "Deadline")+": "+*f.DueDate)
					}
					if f.CompletedDate != nil {
						parts = append(parts, i18n.T("dateReference.completedDate", "Completion date")+": "+*f.CompletedDate)
					}
					if len(parts) > 0 {
						cvMuted(c, p, strings.Join(parts, " · "), textXs, lhXs).Margin(3.25, 0, 0, 0)
					}
					ui.Text(c, f.Quote).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Margin(6.5, 0, 0, 0).
						PaddingStart(6.5).BorderWidth(0, 0, 0, 2).BorderColor(p.Border)
				})
				if card.Clicked() {
					a.srcJumpTo(f.ThreadID, f.MessageID) // DateReferencePage jumps to the message
				}
			}
		})
		more(wr.HasMore)
	}

	after := float32(6.5) // the coverage line's mb-2, when nothing follows it
	if wr := src.WorkRecords; wr != nil && (len(wr.Facts) > 0 || wr.HasMore) {
		after = 0
	}
	a.cvH2After(c, p, i18n.T("dateReference.reminders", "Reminders and recurring schedules due in this range"), after)
	if len(src.ScheduledTasks) == 0 {
		cvMuted(c, p, i18n.T("dateReference.noReminders", ""), textSm, lhSm)
	}
	ui.Column(c).Gap(6.5).Children(func() {
		for i := range src.ScheduledTasks {
			j := &src.ScheduledTasks[i]
			cvCard(c.Key("st-"+j.ID+j.DueAt), p).Children(func() {
				ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
					if j.ThreadID != nil {
						tid := *j.ThreadID
						a.cvLink(c, p, j.Name, textSm, p.Foreground, func() { a.navigate(tid) })
					} else {
						ui.Text(c, j.Name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					}
					if j.Projected {
						cvMuted(c, p, "· "+i18n.T("dateReference.projected", ""), textXs, lhXs)
					}
					if j.PreviouslyRun {
						cvMuted(c, p, "· "+i18n.T("dateReference.previouslyRun", ""), textXs, lhXs)
					}
				})
				cvMuted(c, p, d.times[j.DueAt], textXs, lhXs)
			})
		}
	})
	more(src.SchedulesHaveMore)
	for _, e := range src.ScheduleErrors {
		cvMuted(c, p, e.ID+": "+e.Error, textXs, lhXs).Margin(6.5, 0, 0, 0)
	}

	a.cvH2(c, p, i18n.T("dateReference.runHistory", "Actual reminder executions"))
	cvMuted(c, p, i18n.T("dateReference.runCoverage", ""), textXs, lhXs).Margin(0, 0, 6.5, 0)
	if rh := src.RunHistory; rh != nil {
		for i := range rh.Runs {
			r := &rh.Runs[i]
			cvCard(c.Key("run-"+r.ID), p).Margin(0, 0, 6.5, 0).Children(func() {
				state := " · " + i18n.T("dateReference.runStates."+r.Status, r.Status)
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					if r.ThreadID != nil {
						tid := *r.ThreadID
						a.cvLink(c, p, r.Name, textSm, p.Foreground, func() { a.navigate(tid) })
					} else {
						ui.Text(c, r.Name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					}
					ui.Text(c, state).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				})
				line := i18n.T("dateReference.runStarted", "Started") + ": " + d.times[r.StartedAt]
				if r.CompletedAt != nil {
					line += " · " + i18n.T("dateReference.runFinished", "Finished") + ": " + d.times[*r.CompletedAt]
				}
				cvMuted(c, p, line, textXs, lhXs).Margin(3.25, 0, 0, 0)
				if r.Error != "" {
					ui.Text(c, r.Error).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Margin(6.5, 0, 0, 0)
				}
				if r.ResultPreview != "" {
					ui.Text(c, r.ResultPreview).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Margin(6.5, 0, 0, 0)
				}
				if r.PreviewTruncated {
					cvMuted(c, p, i18n.T("dateReference.runPreview", ""), textXs, lhXs)
				}
			})
		}
		more(rh.HasMore)
		for _, m := range rh.Errors {
			cvMuted(c, p, m, textXs, lhXs)
		}
	}

	after = 6.5 // the coverage line's or the last run card's mb-2
	if rh := src.RunHistory; rh != nil && (rh.HasMore || len(rh.Errors) > 0) {
		after = 0
	}
	a.cvH2After(c, p, i18n.T("dateReference.calendar", "Host calendar"), after)
	if !d.calAsked {
		// An inline button on the page's 18.25 DIP line box.
		a.cvLink(c, p, i18n.T("dateReference.readCalendar", "Read host calendar (read-only)"), textSm, p.Primary, a.cvDateCalendarFetch).Margin(1.95, 0, 0, 0)
	}
	if d.calLoading {
		ui.Text(c, i18n.T("common.loading", "Loading...")).FontSize(textBody).TextColor(p.Foreground)
	}
	if d.calErr != "" {
		ui.Text(c, d.calErr).FontSize(textBody).TextColor(p.Foreground)
		a.cvLink(c, p, i18n.T("dateReference.retry", "Retry"), textSm, p.Primary, a.cvDateCalendarFetch)
	}
	if cal := d.cal; cal != nil {
		more(cal.HasMore)
		if cal.Status == "ok" && len(cal.Events) == 0 {
			cvMuted(c, p, i18n.T("dateReference.noCalendarEvents", ""), textSm, lhSm)
		}
		for i := range cal.Events {
			e := &cal.Events[i]
			cvCard(c.Key("ev-"+e.Identifier+e.StartDate), p).Margin(0, 0, 6.5, 0).Children(func() {
				ui.Text(c, e.Title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				cvMuted(c, p, e.Calendar+" · "+d.times[e.StartDate]+" → "+d.times[e.EndDate], textXs, lhXs)
			})
		}
	}
}
