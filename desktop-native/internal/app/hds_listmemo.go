package app

import (
	"maps"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The agents list is built again with every frame the window draws: a
// letter typed in the composer, a click's slide, a working mark's turn.
// Nearly always nothing in it changed since, and at 480 agents each build
// still split, sorted and copied the whole list several times over (20 MB a
// frame, most of it freed at once, which then kept the collector going).
//
// hdsListMemo keeps each step's outcome with what it was worked out from.
// The conversations come as the same slice while nothing changed
// (hds_convmemo.go), so a step knows its input by where it is: held here,
// it can't be freed and its place given to another. What a step gives back
// is therefore shared from one frame to the next, to read and never change.
type hdsListMemo struct {
	split hdsSplitMemo
	pins  hdsPinsMemo
	shown hdsUnreadMemo
	sec   hdsSecMemo
	times hdsTimesMemo
}

// sameList reports whether a and b are the same slice, not equal ones.
func sameList[T any](a, b []T) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// hdsDayKey is what a row's time is written by, itself aside: the day it
// is and the language.
type hdsDayKey struct {
	start    int64
	lang, cz string
}

func hdsDayKeyOf(now time.Time) hdsDayKey {
	return hdsDayKey{start: hdsDayStart(now).UnixMilli(), lang: i18n.Language(), cz: czLang()}
}

// hdsAccSlot keeps the trailing column's width (hdsAccW) of one set of rows.
type hdsAccSlot struct {
	ok  bool
	day hdsDayKey
	fs  float32
	w   float32
}

func (s *hdsAccSlot) of(day hdsDayKey, measure func() float32) float32 {
	fs := hdsSubFs()
	if !s.ok || s.day != day || s.fs != fs {
		*s = hdsAccSlot{ok: true, day: day, fs: fs, w: measure()}
	}
	return s.w
}

// hdsSplitMemo is hdsSplitSnoozed + hdsSplitLater + hdsSplitDone, with hdsUrgent and hdsTabsOf of the rest.
type hdsSplitMemo struct {
	ok    bool
	list  []herdr.Conversation
	later map[string]int64
	done  map[string]int64
	// The same agents are snoozed/later from from until until: the wake-up times
	// on either side of when it was worked out.
	from, until int64

	snoozed, laterRows, doneRows, rest []herdr.Conversation
	urgent, needs                      []herdr.Conversation
	needUnits                          int
}

func (m *hdsSplitMemo) of(list []herdr.Conversation, nowMs int64) *hdsSplitMemo {
	return m.ofPutAway(list, nil, nil, nowMs)
}

func (m *hdsSplitMemo) ofPutAway(list []herdr.Conversation, later, done map[string]int64, nowMs int64) *hdsSplitMemo {
	if m.ok && sameList(m.list, list) && maps.Equal(m.later, later) && maps.Equal(m.done, done) && nowMs >= m.from && nowMs < m.until {
		return m
	}
	*m = hdsSplitMemo{ok: true, list: list, later: maps.Clone(later), done: maps.Clone(done)}
	sf, su := hdsSnoozeSpan(list, nowMs)
	lf, lu := hdsLaterSpan(later, nowMs)
	m.from, m.until = max(sf, lf), min(su, lu)
	m.snoozed, m.rest = hdsSplitSnoozed(list, nowMs)
	m.laterRows, m.rest = hdsSplitLater(later, m.rest, nowMs)
	m.doneRows, m.rest = hdsSplitDone(done, m.rest)
	m.urgent = hdsUrgent(m.rest)
	m.needs = hdsTabsOf(m.rest, m.urgent) // whole units: a tab's further agents under its lead
	m.needUnits = len(hdsUnits(m.needs))
	return m
}

// hdsSnoozeSpan is the time around nowMs, from up to until, in which no
// agent of list falls asleep or wakes by the clock.
func hdsSnoozeSpan(list []herdr.Conversation, nowMs int64) (from, until int64) {
	from, until = -1<<63, 1<<63-1
	for i := range list {
		if sr := list[i].Pane.ScheduledResume; sr != nil {
			if sr.SendAt <= nowMs {
				from = max(from, sr.SendAt)
			} else {
				until = min(until, sr.SendAt)
			}
		}
	}
	return from, until
}

// hdsPinsMemo is hdsSplitPinned, with what the tray and the rows' trailing
// column read of both parts.
type hdsPinsMemo struct {
	ok   bool
	list []herdr.Conversation
	pins []string

	pinned, rest []herdr.Conversation
	done         int    // hdsDoneUnread of the rest
	doneID       string // the newest finished chat there not opened since
	doneTime     int64
	acc          hdsAccSlot
}

func (m *hdsPinsMemo) of(list []herdr.Conversation, pins []string) *hdsPinsMemo {
	if m.ok && sameList(m.list, list) && slices.Equal(m.pins, pins) {
		return m
	}
	*m = hdsPinsMemo{ok: true, list: list, pins: slices.Clone(pins)}
	m.pinned, m.rest = hdsSplitPinned(pins, list)
	m.done = hdsDoneUnread(m.rest)
	for _, cv := range hdsQueue(m.rest) {
		if cv.Pane.AgentStatus == herdr.StatusDone {
			m.doneID, m.doneTime = cv.RowID(), cv.Time
			break
		}
	}
	return m
}

// hdsUnreadMemo is the rows left with only the unread ones shown.
type hdsUnreadMemo struct {
	ok   bool
	list []herdr.Conversation
	tab  string
	rows []herdr.Conversation
}

func (m *hdsUnreadMemo) of(list []herdr.Conversation, activeTab string) []herdr.Conversation {
	if !m.ok || m.tab != activeTab || !sameList(m.list, list) {
		*m = hdsUnreadMemo{ok: true, list: list, tab: activeTab, rows: hdsUnreadOf(list, activeTab)}
	}
	return m.rows
}

// hdsUnreadOf is the unread of rows, and the open conversation's.
func hdsUnreadOf(rows []herdr.Conversation, activeTab string) []herdr.Conversation {
	var keep []herdr.Conversation
	for i := range rows {
		if rows[i].Unread || rows[i].RowID() == activeTab {
			keep = append(keep, rows[i])
		}
	}
	return keep
}

// hdsSecMemo is hdsSectionUnits.
type hdsSecMemo struct {
	ok            bool
	host, tab     string
	shown, urgent []herdr.Conversation
	groups        map[string]herdr.ThreadGroup
	leads         map[string]bool
	// The section the open conversation was held in before, and after.
	pinIn, pinOut string

	working, settled []hdsUnit
	acc              hdsAccSlot // Working's
}

func (a *App) hdsSectionUnitsKept(hostID string, shown, urgent []herdr.Conversation, activeTab string, groups map[string]herdr.ThreadGroup) *hdsSecMemo {
	s, m := &a.hds, &a.hds.lists.sec
	pin := s.pinSec
	if activeTab != s.pinTab {
		pin = "" // as hdsSectionUnits starts with it
	}
	leads := a.hdsActiveHerdrLeads(hostID)
	if m.ok && m.host == hostID && m.tab == activeTab && m.pinIn == pin && sameList(m.shown, shown) &&
		sameList(m.urgent, urgent) && maps.Equal(m.groups, groups) && maps.Equal(m.leads, leads) {
		s.pinTab, s.pinSec = activeTab, m.pinOut
		return m
	}
	working, settled := a.hdsSectionUnits(hostID, shown, urgent, activeTab, groups)
	*m = hdsSecMemo{ok: true, host: hostID, tab: activeTab, shown: shown, urgent: urgent, groups: maps.Clone(groups), leads: leads,
		pinIn: pin, pinOut: s.pinSec, working: working, settled: settled}
	return m
}

// hdsTimesMemo is hdsByTimeGroupedUnits of the settled units kept above,
// which it sorts where they are: they come out the same sorted again.
type hdsTimesMemo struct {
	ok     bool
	units  []hdsUnit
	groups map[string]herdr.ThreadGroup
	day    hdsDayKey

	secs [hdsTCount][]hdsUnit
	accs [hdsTCount]hdsAccSlot
}

func (m *hdsTimesMemo) of(units []hdsUnit, groups map[string]herdr.ThreadGroup, day hdsDayKey, now int64) *hdsTimesMemo {
	if !m.ok || m.day != day || !sameList(m.units, units) || !maps.Equal(m.groups, groups) {
		*m = hdsTimesMemo{ok: true, units: units, groups: maps.Clone(groups), day: day,
			secs: hdsByTimeGroupedUnits(units, groups, time.UnixMilli(now))}
	}
	return m
}

// accW is the trailing column's width in section sec.
func (m *hdsTimesMemo) accW(c *ui.Context, sec int, now int64) float32 {
	return m.accs[sec].of(m.day, func() float32 { return hdsAccWidthUnits(c, m.secs[sec], now) })
}
