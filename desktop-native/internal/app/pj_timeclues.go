package app

import (
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjCluesState is TimeCluesDialog's state.
type pjCluesState struct {
	open     bool
	pres     presence
	rangeID  string
	todayID  string
	threadID string // the thread open when the dialog opened
	offset   int

	data    *api.PjClueResult
	loading bool
	failed  bool
	seq     int
	key     string // the request the data answers

	aboutOpen   bool
	markingSeen bool
	seenError   bool

	customOpen bool
	customPres presence
	month      string // YYYY-MM
	anchor     string
	marks      map[string]int // 1 clue, 2 cron, 3 both
	marksKey   string
}

// pjDayFmt is the calendar day "YYYY-MM-DD".
const pjDayFmt = "2006-01-02"

func pjShiftDay(d string, n int) string {
	t, err := time.Parse(pjDayFmt, d)
	if err != nil {
		return d
	}
	return t.AddDate(0, 0, n).Format(pjDayFmt)
}

// pjNaturalRange is naturalDateRange for today / this week / next week:
// weeks start on Monday.
func pjNaturalRange(v string, now time.Time) string {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	days := 1
	if v != "today" {
		wd := int(day.Weekday())
		if wd == 0 {
			wd = 7
		}
		day = day.AddDate(0, 0, 1-wd)
		if v == "next week" {
			day = day.AddDate(0, 0, 7)
		}
		days = 7
	}
	return day.Format(pjDayFmt) + ".." + day.AddDate(0, 0, days).Format(pjDayFmt) + "~" + ianaZone()
}

// pjParseRange splits a range id into start, end (exclusive) and zone.
func pjParseRange(id string) (start, end, zone string) {
	head, zone, _ := strings.Cut(id, "~")
	start, end, _ = strings.Cut(head, "..")
	return
}

// pjFormatDay is Intl's { month: short, day: numeric } (+ year, weekday).
func pjFormatDay(d string, withYear, weekday bool) string {
	t, err := time.Parse(pjDayFmt, d)
	if err != nil {
		return d
	}
	return sxFormatDay(t, withYear, weekday) // sx_dates.go: in the UI language
}

var pjInlineRef = lazyre.New(`@\[([^\]]*)\]\(([^)\s]+)\)`)
var pjChipDate = lazyre.New(` · \d{4}-\d{2}-\d{2}.*$`)

// pjExcerptParts is timeClueExcerptParts: the quote with chips read as
// their labels, split around the matched expression and cut at the
// clause boundaries (；; and newlines) around it.
func pjExcerptParts(cl api.PjClue) (before, expr, after string) {
	expression := cl.Expression
	quote := pjInlineRef.ReplaceAllStringFunc(cl.Quote, func(m string) string {
		sm := pjInlineRef.FindStringSubmatch(m)
		label := sm[1]
		if strings.HasPrefix(sm[2], "alma://date/") {
			if label == cl.Expression {
				expression = pjChipDate.ReplaceAllString(label, "")
			}
			label = pjChipDate.ReplaceAllString(label, "")
		}
		return "@" + label
	})
	i := strings.Index(quote, expression)
	if expression == "" || i < 0 {
		return strings.TrimSpace(quote), "", ""
	}
	before, after = quote[:i], quote[i+len(expression):]
	b := max(strings.LastIndex(before, "；"), strings.LastIndex(before, ";"), strings.LastIndex(before, "\n"))
	if b >= 0 {
		_, size := pjFirstRune(before[b:])
		before = before[b+size:]
	}
	if e := strings.IndexAny(after, "；;\n"); e >= 0 {
		after = after[:e]
	}
	return strings.TrimLeft(before, " \t"), expression, strings.TrimRight(after, " \t")
}

func pjFirstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

func pjCoversDay(cl api.PjClue, day string) bool {
	if cl.Date == nil {
		return false
	}
	end := *cl.Date
	if cl.EndDate != nil {
		end = *cl.EndDate
	}
	return *cl.Date <= day && end >= day
}

// pjClueEntry is a clue or a scheduled one-shot in a date group.
type pjClueEntry struct {
	clue *api.PjClue
	task *api.PjScheduled
}

func (e pjClueEntry) when() string {
	if e.clue != nil {
		if e.clue.Time != nil {
			return *e.clue.Time
		}
		return ""
	}
	return e.task.Time
}

type pjClueGroup struct {
	date    string // "" is unresolved
	entries []pjClueEntry
}

// pjGroupClues is groupTimeClues: spans covering today go under today.
func pjGroupClues(d *api.PjClueResult, today string) []pjClueGroup {
	m := map[string]*pjClueGroup{}
	var order []string
	add := func(key string, e pjClueEntry) {
		g := m[key]
		if g == nil {
			g = &pjClueGroup{date: key}
			m[key] = g
			order = append(order, key)
		}
		g.entries = append(g.entries, e)
	}
	for i := range d.Clues {
		cl := &d.Clues[i]
		key := ""
		if cl.Date != nil {
			key = *cl.Date
		}
		if cl.EndDate != nil && pjCoversDay(*cl, today) {
			key = today
		}
		add(key, pjClueEntry{clue: cl})
	}
	for i := range d.Scheduled {
		add(d.Scheduled[i].Date, pjClueEntry{task: &d.Scheduled[i]})
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a == "" {
			return false
		}
		if b == "" {
			return true
		}
		return a < b
	})
	out := make([]pjClueGroup, 0, len(order))
	for _, k := range order {
		g := m[k]
		sort.SliceStable(g.entries, func(i, j int) bool { return g.entries[i].when() < g.entries[j].when() })
		out = append(out, *g)
	}
	return out
}

// pjOpenTimeClues is the more menu / palette's "open-time-clues".
func (a *App) pjOpenTimeClues() {
	st := &a.pj().clues
	st.offset = 0
	st.open = true
	st.threadID = a.current
	st.todayID = pjNaturalRange("today", time.Now())
	if st.rangeID == "" {
		st.rangeID = st.todayID
	}
	st.key = ""
	st.customOpen = false
}

func (a *App) pjCluesRefresh() {
	st := &a.pj().clues
	st.key = ""
}

func (a *App) pjCluesLoad() {
	st := &a.pj().clues
	threadID := ""
	if st.rangeID == st.todayID {
		threadID = st.threadID
	}
	key := st.rangeID + "|" + threadID + "|" + itoa(st.offset)
	if st.key == key || a.client == nil {
		return
	}
	st.key = key
	st.seq++
	seq := st.seq
	a.c2CluesSwap(st, key) // c2_refs.go: SWR's per-key data, no stale rows
	if st.data == nil {
		st.loading = true
	}
	cl, rangeID, offset := a.client, st.rangeID, st.offset
	go func() {
		d, err := cl.PjTimeClues(a.ctx, rangeID, threadID, offset)
		a.update(func() {
			if st.seq != seq {
				return
			}
			st.loading = false
			a.c2CluesDone(key, &d, err) // c2_refs.go
			if err != nil {
				st.failed = true
				return
			}
			st.failed = false
			st.data = &d
		})
	}()
}

func pjItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// pjCluesOnEvent re-fetches on the events TimeCluesDialog listens to.
func (a *App) pjCluesOnEvent(ev api.Event) {
	st := &a.pj().clues
	if !st.open {
		return
	}
	switch ev.Type {
	case "message_added":
		if !strings.Contains(string(ev.Data), `"role":"user"`) {
			return
		}
		st.key = ""
	case "time_clues_changed", "time_clues_seen", "cron_state_changed", "message_deleted", "message_updated",
		"message_rollback", "thread_updated", "sync_connected":
		st.key = ""
	}
}

// pjTimeCluesDialog is TimeCluesDialog: pinned 9vh from the top, max-w
// 600, max-h 82vh; the header, the range tabs, the grouped list and the
// quiet footer.
func (a *App) pjTimeCluesDialog(c *ui.Context, p *theme.Palette) {
	st := &a.pj().clues
	T := i18n.T
	if st.open {
		// Day rollover: a range following "today" moves with it.
		if now := pjNaturalRange("today", time.Now()); now != st.todayID {
			if st.rangeID == st.todayID {
				st.rangeID = now
			}
			st.todayID, st.offset, st.key = now, 0, ""
		}
		a.c2CluesFocus(st) // c2_refs.go: visibilitychange refetch
		a.pjCluesLoad()
	}
	_, wh := c.Size()
	close := func() { st.open = false; st.customOpen = false }
	pjDialog(c, p, "pj-time-clues", &st.pres, st.open, close, pjDlgOpts{w: 600, top: wh * 0.09, maxH: 0.82}, func() {
		today, _, _ := pjParseRange(st.todayID)
		start, end, zone := pjParseRange(st.rangeID)
		year := today[:4]
		fmtDate := func(d string) string { return pjFormatDay(d, len(d) >= 4 && d[:4] != year, false) }
		fmtHead := func(d string) string { return pjFormatDay(d, len(d) >= 4 && d[:4] != year, true) }
		rangeLabel := fmtDate(start)
		if end != pjShiftDay(start, 1) {
			rangeLabel += " – " + fmtDate(pjShiftDay(end, -1))
		}
		ownIncluded := st.rangeID == st.todayID && st.threadID != ""

		// Header.
		ui.Row(c).Shrink(0).AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(13).Padding(16.25, 19.5, 6.5, 19.5).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, T("timeClues.title", "Time clues")).FontSize(13).FontWeight(600).LineHeight(1.5).TextColor(pjTitleColor(p))
				ui.Text(c, T("timeClues.description", "")).FontSize(textXs).LineHeight(1.625).TextColor(pjDescColor(p)).Margin(3.25, 0, 0, 0)
			})
			if pjIconBtn(c.Key("close"), p, pjiX, 13, T("common.close", "Close"), false).Clicked() {
				close()
			}
		})

		// Range tabs.
		ui.Box(c).Shrink(0).Padding(0, 19.5).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(16.25).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				custom := true
				for _, v := range []string{"today", "this week", "next week"} {
					id := pjNaturalRange(v, time.Now())
					on := st.rangeID == id
					custom = custom && !on
					if a.pjClueTab(c.Key("tab-"+v), p, T("timeClues.ranges."+v, v), on, nil).Clicked() {
						st.rangeID, st.offset, st.customOpen = id, 0, false
					}
				}
				label := T("timeClues.custom", "Date range")
				if custom {
					label = rangeLabel
				}
				trig := a.pjClueTab(c.Key("tab-custom"), p, label, custom, pjiChevronDown)
				if trig.Clicked() {
					st.customOpen = !st.customOpen
					st.anchor = ""
					if st.customOpen {
						st.month = start[:7]
					}
				}
				a.pjRangePopover(c, p, trig, today, start, end, zone, rangeLabel, fmtDate)
			})
		})

		// Body.
		ui.Scroll(c.Key("body")).Grow(1).Shrink(1).MinHeight(104).FillWidth().Children(func() {
			ui.Column(c).Padding(13, 19.5).Children(func() {
				centered := func(fn func()) {
					ui.Row(c).MinHeight(78).Justify(ui.Center).AlignItems(ui.Center).Children(fn)
				}
				if st.loading && st.data == nil {
					centered(func() { pjSpinner(c, 14.625, p.Foreground) })
					return
				}
				if st.failed {
					ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
						ui.Text(c, T("timeClues.failed", "Could not load clues.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
						if pjTextLink(c.Key("retry"), p, T("common.retry", "Retry"), textSm, p.Destructive, p.Foreground).Clicked() {
							st.key = ""
						}
					})
					if st.data == nil {
						return
					}
				}
				d := st.data
				if d == nil {
					return
				}
				if len(d.Clues)+len(d.Scheduled) == 0 && !st.failed {
					centered(func() {
						ui.Text(c, T("timeClues.empty", "No indexed clues for these dates.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					})
					return
				}
				groups := pjGroupClues(d, today)
				if ownIncluded {
					var first, rest []pjClueGroup
					for _, g := range groups {
						if g.date == today {
							first = append(first, g)
						} else {
							rest = append(rest, g)
						}
					}
					groups = append(first, rest...)
				}
				for gi, g := range groups {
					sec := ui.Column(c.Key("g-" + g.date))
					if gi > 0 {
						sec.Margin(16.25, 0, 0, 0)
					}
					sec.Children(func() {
						if ownIncluded && g.date != today && (gi == 0 || groups[gi-1].date == today) {
							t := ui.Text(c, T("timeClues.otherInThread", "Other dates in this conversation")).FontSize(textXs).LineHeight(lhXs).
								TextColor(p.MutedForeground).Margin(0, 0, 9.75, 0)
							if gi > 0 {
								t.Margin(22.75, 0, 9.75, 0)
							}
						}
						ui.Row(c).AlignItems(ui.End).Gap(6.5).Children(func() {
							head := T("timeClues.unresolved", "Unresolved date")
							if g.date == today {
								head = T("timeClues.ranges.today", "Today")
							} else if g.date != "" {
								head = fmtHead(g.date)
							}
							ui.Text(c, head).FontSize(textXs).FontWeight(500).LineHeight(1.667).TextColor(p.Foreground)
							if g.date == today {
								ui.Text(c, fmtHead(g.date)).FontSize(textXs).LineHeight(1.667).TextColor(p.MutedForeground)
							}
						})
						ui.Column(c).Margin(3.25, 0, 0, 0).Children(func() {
							for i, e := range g.entries {
								if e.task != nil {
									a.pjScheduledRow(c.Key("s-"+e.task.ID), p, e.task, i > 0)
								} else {
									span := ""
									if e.clue.EndDate != nil && e.clue.Date != nil {
										span = fmtDate(*e.clue.Date) + " – " + fmtDate(*e.clue.EndDate)
									}
									a.pjClueRow(c.Key("c-"+e.clue.ID), p, e.clue, today, span, i > 0)
								}
							}
						})
					})
				}
			})
		})

		// Footer.
		ui.Column(c).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(9.75, 19.5).Children(func() {
			d := st.data
			muted := p.MutedForeground
			footLink := func(key string, icon *ui.SVG, label string, trailing bool, disabled bool) ui.Element {
				b := ui.ButtonBase(c.Key(key)).AlignItems(ui.Center).Gap(3.25).Label(label).Disabled(disabled).Shrink(0)
				fg := muted
				if b.Hovered() && !disabled {
					fg = p.Foreground
				}
				return b.Children(func() {
					if key == "seen" && st.markingSeen {
						pjSpinner(c, 9.75, fg) // c2: Loader2 while saving
					} else if icon != nil && !trailing {
						ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg)
					}
					ui.Text(c, label).FontSize(textXs).LineHeight(1.667).TextColor(fg)
					if icon != nil && trailing {
						ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg)
					}
				})
			}
			if d != nil && (st.offset > 0 || d.HasMore) {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, 6.5, 0).Children(func() {
					if footLink("prev", pjiChevronLeft, T("timeClues.previous", "Previous page"), false, st.offset == 0).Clicked() {
						st.offset = max(0, st.offset-50)
					}
					if footLink("next", pjiChevronRight, T("timeClues.next", "Next page"), true, !d.HasMore).Clicked() && d.NextOffset != nil {
						st.offset = *d.NextOffset
					}
				})
			}
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(6.5).Children(func() {
				if footLink("about", pjiChevronDown, T("timeClues.about", "About time clues"), true, false).Clicked() {
					st.aboutOpen = !st.aboutOpen
				}
				unread := false
				if d != nil {
					for _, cl := range d.Clues {
						unread = unread || (pjCoversDay(cl, today) && !cl.Seen)
					}
				}
				if unread {
					ui.Text(c, "·").FontSize(textXs).TextColor(muted.Alpha(0.5))
					icon := pjiCheckCheck
					if footLink("seen", icon, T("timeClues.markSeen", "Mark today's visible clues seen"), false, st.markingSeen).Opacity(c2Dim(st.markingSeen)).Clicked() {
						a.pjMarkCluesSeen(today)
					}
				}
			})
			if st.aboutOpen {
				ui.Column(c).Margin(6.5, 0, 0, 0).Gap(3.25).Children(func() {
					ui.Text(c, T("timeClues.coverage", "")).FontSize(textXs).LineHeight(1.625).TextColor(muted)
					line := rangeLabel + " · " + zone
					if ownIncluded {
						line += " · " + T("timeClues.currentAndToday", "This conversation + today's cross-thread matches")
					}
					ui.Text(c, line).FontSize(textXs).LineHeight(1.667).TextColor(muted)
				})
			}
			if st.seenError {
				ui.Text(c, T("timeClues.seenFailed", "Could not save seen state. Please retry.")).FontSize(textXs).LineHeight(1.667).
					TextColor(p.Destructive).Margin(6.5, 0, 0, 0)
			}
		})
	})
}

func (a *App) pjMarkCluesSeen(today string) {
	st := &a.pj().clues
	if st.data == nil || st.markingSeen || a.client == nil {
		return
	}
	var ids []string
	for _, cl := range st.data.Clues {
		if pjCoversDay(cl, today) {
			ids = append(ids, cl.ID)
		}
	}
	st.markingSeen, st.seenError = true, false
	cl, rangeID := a.client, st.todayID
	go func() {
		err := cl.PjMarkCluesSeen(a.ctx, rangeID, ids)
		a.update(func() {
			st.markingSeen = false
			if err != nil {
				st.seenError = true
				return
			}
			st.key = ""
		})
	}()
}

// pjClueTab is one range word: -mb-px border-b py-2 text-sm.
func (a *App) pjClueTab(c *ui.Context, p *theme.Palette, label string, on bool, chevron *ui.SVG) ui.Element {
	b := ui.ButtonBase(c).Padding(6.5, 0).AlignItems(ui.Center).Gap(3.25).Label(label).Margin(0, 0, -1, 0).BorderWidth(0, 0, 1, 0)
	fg := p.MutedForeground
	edge := ui.Transparent
	if on {
		fg, edge = p.Foreground, p.Foreground
	} else if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.BorderColor(edge)
	return b.Children(func() {
		t := ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
		if on {
			t.FontWeight(500)
		}
		if chevron != nil {
			ui.Icon(c, chevron).Size(9.75, 9.75).TextColor(fg)
		}
	})
}

// pjClueRow is TimeClueRow: the unread gutter dot, the excerpt with the
// expression underlined in place, the source line, and Ignore on hover.
func (a *App) pjClueRow(c *ui.Context, p *theme.Palette, cl *api.PjClue, today, span string, divider bool) {
	T := i18n.T
	st := &a.pj().clues
	row := ui.Row(c).AlignItems(ui.Start).Radius(8.125).Margin(0, -9.75)
	if divider {
		row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.5))
	}
	if row.Hovered() {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		link := ui.ButtonBase(c.Key("open")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Start).Gap(8.125).Padding(8.125, 0, 8.125, 9.75).
			Label(cl.Expression)
		link.Children(func() {
			dot := ui.Box(c).Size(4.875, 4.875).Radius(2.5).Shrink(0).Margin(7.3, 0, 0, 0)
			if !cl.Seen && pjCoversDay(*cl, today) {
				dot.Background(ui.Hex("#b37c77")).Label(T("timeClues.unreadOne", "Unseen clue"))
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				before, expr, after := pjExcerptParts(*cl)
				spans := []ui.Span{{Text: before}}
				if expr != "" {
					spans = append(spans, ui.Span{Text: expr, Weight: 500, Underline: true, DecorationColor: p.Foreground.Alpha(0.3), DecorationThickness: 1})
				}
				spans = append(spans, ui.Span{Text: after})
				ui.RichText(c, spans...).FontSize(textSm).LineHeight(19.5 / textSm).TextColor(p.Foreground)
				ui.Row(c).AlignItems(ui.Center).Gap(4.875).Margin(3.25, 0, 0, 0).Children(func() {
					src := cl.ThreadTitle
					icon := pjiMessageSquare
					if cl.Team != nil {
						icon = pjiUsers
						src = T("timeClues.teamSource", "{{author}} in {{channel}}", "author", cl.Team.Author, "channel", cl.Team.ChannelTitle)
					} else if cl.ThreadID == st.threadID {
						src = T("timeClues.currentThread", "This conversation")
					} else if src == "" {
						src = T("chat.newChat", "New Chat")
					}
					ui.Icon(c, icon).Size(8.9, 8.9).TextColor(p.MutedForeground).Shrink(0)
					ui.Text(c, src).FontSize(textXs).LineHeight(1.667).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					when := span
					if when == "" && cl.Time != nil {
						when = *cl.Time
					}
					if when != "" {
						ui.Text(c, "·").FontSize(textXs).TextColor(p.MutedForeground.Alpha(0.5))
						ui.Text(c, when).FontSize(textXs).LineHeight(1.667).TextColor(p.MutedForeground).Shrink(0).FontFeatures("tnum")
					}
				})
			})
		})
		if link.Clicked() {
			st.open = false
			if cl.Team != nil {
				a.cvTeamOpen("", cl.Team.ThreadID, cl.Team.SlotID)
			} else {
				a.pjOpenReference(cl.SourceURI, st.threadID)
			}
		}
		ign := ui.ButtonBase(c.Key("ignore")).Margin(8.125, 0, 0, 0).Padding(0, 9.75).Radius(radiusMd).Shrink(0).Label(T("timeClues.ignore", "Ignore"))
		op := float32(0)
		if row.Hovered() {
			op = 1
		}
		op = fadeValue(ign, struct{ pjOp int }{}, op, hoverDuration)
		fg := p.MutedForeground
		if ign.Hovered() {
			fg = p.Foreground
		}
		ign.Opacity(op).Children(func() {
			ui.Text(c, T("timeClues.ignore", "Ignore")).FontSize(textXs).LineHeight(19.5 / textXs).TextColor(fg)
		})
		if ign.Clicked() && op > 0.5 {
			a.pjIgnoreClue(cl.ID)
		}
	})
}

func (a *App) pjIgnoreClue(id string) {
	st := &a.pj().clues
	if st.data != nil {
		next := st.data.Clues[:0:0]
		for _, cl := range st.data.Clues {
			if cl.ID != id {
				next = append(next, cl)
			}
		}
		st.data.Clues = next
	}
	if a.client == nil {
		return
	}
	cl := a.client
	go func() {
		_ = cl.PjIgnoreClue(a.ctx, id)
		a.update(func() { st.key = "" })
	}()
}

// pjScheduledRow is ScheduledTaskRow.
func (a *App) pjScheduledRow(c *ui.Context, p *theme.Palette, t *api.PjScheduled, divider bool) {
	T := i18n.T
	st := &a.pj().clues
	b := ui.ButtonBase(c).AlignItems(ui.Start).Gap(9.75).Padding(8.125, 9.75).Margin(0, -9.75).Radius(8.125).Label(t.Name)
	if divider {
		b.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.5))
	}
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, t.Name).FontSize(textSm).LineHeight(19.5 / textSm).TextColor(p.Foreground)
			ui.Row(c).AlignItems(ui.Center).Gap(4.875).Margin(3.25, 0, 0, 0).Children(func() {
				mf := p.MutedForeground
				dot := func() { ui.Text(c, "·").FontSize(textXs).TextColor(mf.Alpha(0.5)) }
				ui.Icon(c, pjiAlarmClock).Size(8.9, 8.9).TextColor(mf).Shrink(0)
				ui.Text(c, T("timeClues.scheduledTask", "Scheduled task")).FontSize(textXs).LineHeight(1.667).TextColor(mf).Shrink(0)
				if t.ThreadID != nil && *t.ThreadID != "" {
					dot()
					src := T("chat.newChat", "New Chat")
					if *t.ThreadID == st.threadID {
						src = T("timeClues.currentThread", "This conversation")
					} else if t.ThreadTitle != nil && *t.ThreadTitle != "" {
						src = *t.ThreadTitle
					}
					ui.Text(c, src).FontSize(textXs).LineHeight(1.667).TextColor(mf).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				}
				dot()
				ui.Text(c, t.Time).FontSize(textXs).LineHeight(1.667).TextColor(mf).Shrink(0).FontFeatures("tnum")
				if t.Fired {
					dot()
					ui.Text(c, T("timeClues.scheduledFired", "ran")).FontSize(textXs).LineHeight(1.667).TextColor(mf).Shrink(0)
				}
			})
		})
		op := float32(0)
		if b.Hovered() {
			op = 1
		}
		op = fadeValue(b, struct{ pjOp int }{}, op, hoverDuration)
		ui.Icon(c, pjiArrowUpRight).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0).Margin(4.875, 0, 0, 0).Opacity(op)
	})
	if b.Clicked() {
		st.open = false
		uri := t.URI
		if t.ThreadURI != nil && *t.ThreadURI != "" {
			uri = *t.ThreadURI
		}
		a.pjOpenReference(uri, st.threadID)
	}
}

// pjRangePopover is the custom tab's popover holding RangeCalendar.
func (a *App) pjRangePopover(c *ui.Context, p *theme.Palette, trig ui.Element, today, start, end, zone, rangeLabel string, fmtDate func(string) string) {
	st := &a.pj().clues
	T := i18n.T
	open := st.customOpen && st.open
	shown := st.customPres.shown(open)
	if !shown {
		return
	}
	if st.month == "" {
		st.month = start[:7]
	}
	// Marks for the 42-cell grid around the month.
	gridID := pjShiftDay(st.month+"-01", -7) + ".." + pjShiftDay(st.month+"-01", 42) + "~" + zone
	if open && st.marksKey != gridID && a.client != nil {
		st.marksKey = gridID
		cl := a.client
		go func() {
			clue, cron, err := cl.PjTimeClueDays(a.ctx, gridID)
			a.update(func() {
				if err != nil || st.marksKey != gridID {
					return
				}
				m := map[string]int{}
				for _, d := range clue {
					m[d] |= 1
				}
				for _, d := range cron {
					m[d] |= 2
				}
				st.marks = m
			})
		}()
	}
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.AttachTo(trig, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(4.875, 0, 0, 0)
		st.customPres.radix(panel, open, 0, -slide, 0, 0)
		popShadow(panel.Padding(9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			m, _ := time.Parse("2006-01", st.month)
			ui.Row(c).AlignItems(ui.Center).Gap(3.25).Padding(0, 0, 0, 3.25).Children(func() {
				ui.Text(c, sxMonthTitle(m)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if pjIconBtn(c.Key("pm"), p, pjiChevronLeft, 11.375, T("timeClues.previousMonth", "Previous month"), false).Clicked() {
					st.month = m.AddDate(0, -1, 0).Format("2006-01")
				}
				if pjIconBtn(c.Key("nm"), p, pjiChevronRight, 11.375, T("timeClues.nextMonth", "Next month"), false).Clicked() {
					st.month = m.AddDate(0, 1, 0).Format("2006-01")
				}
			})
			first := st.month + "-01"
			ft, _ := time.Parse(pjDayFmt, first)
			lead := (int(ft.Weekday()) - sxFirstWeekday() + 7) % 7
			gridStart := pjShiftDay(first, -lead)
			lo, hi := start, pjShiftDay(end, -1)
			if st.anchor != "" {
				lo, hi = st.anchor, st.anchor
			}
			ui.Column(c).Margin(6.5, 0, 0, 0).Children(func() {
				ui.Row(c).Children(func() {
					for wi := 0; wi < 7; wi++ {
						w := sxWeekdayNarrow(sxFirstWeekday() + wi)
						ui.Box(c).Size(29.25, 19.5).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Text(c, w).FontSize(textXs).TextColor(p.MutedForeground)
						})
					}
				})
				for r := 0; r < 6; r++ {
					ui.Row(c.Key("w" + itoa(r))).Children(func() {
						for col := 0; col < 7; col++ {
							date := pjShiftDay(gridStart, r*7+col)
							inMonth := strings.HasPrefix(date, st.month)
							isEdge := date == lo || date == hi
							between := date > lo && date < hi
							cell := ui.ButtonBase(c.Key(date)).Size(29.25, 26).Justify(ui.Center).AlignItems(ui.Center).Label(date)
							fg := p.Foreground
							switch {
							case isEdge:
								cell.Radius(radiusMd).Background(p.Foreground)
								fg = p.Background
							case between:
								cell.Background(p.Muted)
								if col == 0 {
									cell.Radius(radiusMd, 0, 0, radiusMd)
								} else if col == 6 {
									cell.Radius(0, radiusMd, radiusMd, 0)
								}
							default:
								cell.Radius(radiusMd)
								if cell.Hovered() {
									cell.Background(p.Muted)
								}
								if !inMonth {
									fg = p.MutedForeground.Alpha(0.5)
								}
							}
							cell.Children(func() {
								t := ui.Text(c, strings.TrimLeft(date[8:], "0")).FontSize(textXs).TextColor(fg).FontFeatures("tnum")
								if isEdge {
									t.FontWeight(500)
								}
								if date == today {
									t.Underline().DecorationColor(fg.Alpha(0.4))
								}
								if mk := st.marks[date]; mk != 0 {
									ui.Row(c).Absolute().Left(0).Right(0).Bottom(1).Justify(ui.Center).Gap(2.4).Children(func() {
										if mk&1 != 0 {
											ui.Box(c).Size(2.4, 2.4).Radius(1.2).Background(ui.Hex("#7aa0bc").Alpha(0.8))
										}
										if mk&2 != 0 {
											ui.Box(c).Size(2.4, 2.4).Radius(1.2).Background(ui.Hex("#7da991").Alpha(0.8))
										}
									})
								}
							})
							if cell.Clicked() {
								if st.anchor == "" {
									st.anchor = date
								} else {
									s, e := st.anchor, date
									if e < s {
										s, e = e, s
									}
									st.anchor = ""
									st.rangeID = s + ".." + pjShiftDay(e, 1) + "~" + zone
									st.offset = 0
									st.customOpen = false
								}
							}
						}
					})
				}
			})
			line := rangeLabel
			if st.anchor != "" {
				line = T("timeClues.start", "From") + " " + fmtDate(st.anchor) + " · " + T("timeClues.end", "To") + " …"
			}
			ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(6.5, 0, 0, 3.25)
		})
	})
	if open && !shown {
		st.customOpen = false
	}
}
