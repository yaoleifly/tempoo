package app

// Time in the agents list (iOS AgentTimeline.swift): when each chat last
// moved, the sections the settled chats fall into by it, the time × project
// grid the scrubber at the list's right edge opens (hds_scrub.go), and the
// queue the sidebar's pill counts. Pure, for the tests.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/transform"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The sections of the settled chats, newest first.
const (
	hdsTToday = iota
	hdsTYesterday
	hdsTWeek
	hdsTEarlier
	hdsTCount
)

func hdsDayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// hdsTimeSection is the section a chat that last moved at ms (Unix ms)
// falls in; one with no time (a shell, an older computer) is in Earlier.
func hdsTimeSection(ms int64, now time.Time) int {
	if ms == 0 {
		return hdsTEarlier
	}
	t := time.UnixMilli(ms).In(now.Location())
	today := hdsDayStart(now)
	switch {
	case !t.Before(today):
		return hdsTToday
	case !t.Before(today.AddDate(0, 0, -1)):
		return hdsTYesterday
	case !t.Before(today.AddDate(0, 0, -6)):
		return hdsTWeek
	}
	return hdsTEarlier
}

func hdsTimeSectionTitle(sec int) string {
	switch sec {
	case hdsTToday:
		return i18n.T("herdr.sidebar.today", "Today")
	case hdsTYesterday:
		return i18n.T("herdr.sidebar.yesterday", "Yesterday")
	case hdsTWeek:
		return i18n.T("phone.drawer.previous7Days", "Previous 7 days")
	}
	return i18n.T("herdr.sidebar.earlier", "Earlier")
}

// hdsClock is a short clock time: "3:04 PM", 15:04 in Japanese and Chinese,
// "오후 3:04" in Korean.
func hdsClock(t time.Time) string {
	switch czLang() {
	case "ja", "zh":
		return t.Format("15:04")
	case "zh-TW":
		return czAmPm(t) + t.Format("3:04")
	case "ko":
		return czAmPmKo(t) + t.Format("3:04")
	}
	return t.Format("3:04 PM")
}

// hdsWeekday is the weekday, abbreviated ("Mon") or wide ("Monday").
func hdsWeekday(t time.Time, wide bool) string {
	d := t.Weekday()
	switch czLang() {
	case "ja":
		if wide {
			return sxWeekdayJa[d] + "曜日"
		}
		return sxWeekdayJa[d]
	case "zh", "zh-TW":
		if wide {
			return "星期" + sxWeekdayZh[d]
		}
		if czLang() == "zh-TW" {
			return "週" + sxWeekdayZh[d]
		}
		return "周" + sxWeekdayZh[d]
	case "ko":
		if wide {
			return sxWeekdayKo[d] + "요일"
		}
		return sxWeekdayKo[d]
	}
	if wide {
		return t.Format("Monday")
	}
	return t.Format("Mon")
}

// hdsMonthTitle is a month's name ("October"), with its year when it is
// another year's ("Oct 2025").
func hdsMonthTitle(t time.Time, sameYear bool) string {
	switch czLang() {
	case "ja", "zh", "zh-TW":
		s := strconv.Itoa(int(t.Month())) + "月"
		if !sameYear {
			s = strconv.Itoa(t.Year()) + "年" + s
		}
		return s
	case "ko":
		if sameYear {
			return strconv.Itoa(int(t.Month())) + "월"
		}
		return sxMonthTitle(t)
	}
	if sameYear {
		return t.Format("January")
	}
	return t.Format("Jan 2006")
}

// hdsRowTime is a row's time: the clock today, then "Yesterday", the
// weekday within the week, the month and day after that, and the whole
// date in another year.
func hdsRowTime(ms int64, now time.Time) string {
	t := time.UnixMilli(ms).In(now.Location())
	switch hdsTimeSection(ms, now) {
	case hdsTToday:
		return hdsClock(t)
	case hdsTYesterday:
		return i18n.T("herdr.sidebar.yesterday", "Yesterday")
	case hdsTWeek:
		return hdsWeekday(t, false)
	}
	if t.Year() == now.Year() {
		return t.Format("1/2")
	}
	return sxLocaleDate(t)
}

// hdsKnowsTimes reports whether the computer says when its chats last
// moved (an older one doesn't): only then are settled chats split by time.
func hdsKnowsTimes(s herdr.Snapshot) bool {
	for _, p := range s.Panes {
		if p.LastActive > 0 {
			return true
		}
	}
	return false
}

// hdsByTime sorts settled chats into the time sections, each newest first.
func hdsByTime(settled []herdr.Conversation, now time.Time) [hdsTCount][]herdr.Conversation {
	var out [hdsTCount][]herdr.Conversation
	// A unit at a time (hds_nest.go): a tab's further agents stay under
	// its lead, the unit dated by its newest agent.
	for sec, units := range hdsByTimeUnits(hdsUnits(settled), now) {
		if len(units) > 0 {
			out[sec] = hdsUnitsRows(units)
		}
	}
	return out
}

// hdsByTimeUnits is hdsByTime of units: sorted newest first (in place),
// each section a run of them.
func hdsByTimeUnits(units []hdsUnit, now time.Time) [hdsTCount][]hdsUnit {
	var out [hdsTCount][]hdsUnit
	times := make([]int64, len(units))
	for i := range units {
		times[i] = units[i].time()
	}
	sort.Stable(hdsUnitsByTime{units, times})
	// Newest first, the sections follow one another; a section met again
	// (never, as they go by time) is added to.
	start := 0
	for i := 1; i <= len(units); i++ {
		sec := hdsTimeSection(times[start], now)
		if i < len(units) && hdsTimeSection(times[i], now) == sec {
			continue
		}
		if out[sec] == nil {
			out[sec] = units[start:i:i]
		} else {
			out[sec] = append(out[sec], units[start:i]...)
		}
		start = i
	}
	return out
}

// hdsUnitsByTime sorts units newest first, by times (each unit's own).
type hdsUnitsByTime struct {
	units []hdsUnit
	times []int64
}

func (s hdsUnitsByTime) Len() int           { return len(s.units) }
func (s hdsUnitsByTime) Less(i, j int) bool { return s.times[i] > s.times[j] }
func (s hdsUnitsByTime) Swap(i, j int) {
	s.units[i], s.units[j] = s.units[j], s.units[i]
	s.times[i], s.times[j] = s.times[j], s.times[i]
}

// ---- the scrubber's grid ----

// hdsScrubItem is a chat on the grid: its row id, its project, and when it
// last moved (0: unknown).
type hdsScrubItem struct {
	ID    string
	Space string
	Time  int64
}

// hdsScrubRow is a stretch of time, [Start, End) in Unix ms.
type hdsScrubRow struct {
	ID, Title  string
	Start, End int64
}

func (r hdsScrubRow) contains(ms int64) bool { return ms >= r.Start && ms < r.End }

// hdsScrubCol is every project ("" Space) or one.
type hdsScrubCol struct {
	Space, Title string
}

// hdsScrubGrid is a row for each stretch of time, finer near now (today,
// yesterday, each day of the week, then each month back to the oldest
// chat, then the undated), and a column for every chat, then one per
// project, the busiest first.
type hdsScrubGrid struct {
	Rows []hdsScrubRow
	Cols []hdsScrubCol
	// Counts[row][col]; First[row][col] is the newest chat there, the one
	// the list lands on.
	Counts [][]int
	First  [][]string
}

func hdsNewScrubGrid(items []hdsScrubItem, spaces []herdr.Workspace, maxCols int, now time.Time) hdsScrubGrid {
	var oldest int64
	undated := false
	for _, it := range items {
		if it.Time == 0 {
			undated = true
		} else if oldest == 0 || it.Time < oldest {
			oldest = it.Time
		}
	}
	all := hdsScrubStretches(oldest, undated, now)
	per := map[string]int{}
	for _, it := range items {
		per[it.Space]++
	}
	names := map[string]string{}
	for _, w := range spaces {
		if _, ok := names[w.ID]; !ok {
			names[w.ID] = w.Label
		}
	}
	name := func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		return id
	}
	ids := make([]string, 0, len(per))
	for id := range per {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if per[ids[i]] != per[ids[j]] {
			return per[ids[i]] > per[ids[j]]
		}
		if name(ids[i]) != name(ids[j]) {
			return name(ids[i]) < name(ids[j])
		}
		return ids[i] < ids[j]
	})
	cols := []hdsScrubCol{{Title: i18n.T("herdr.sidebar.all", "All")}}
	if len(ids) > 1 {
		for _, id := range ids[:min(len(ids), maxCols)] {
			cols = append(cols, hdsScrubCol{Space: id, Title: name(id)})
		}
	}
	counts := make([][]int, len(all))
	first := make([][]string, len(all))
	for r := range all {
		counts[r] = make([]int, len(cols))
		first[r] = make([]string, len(cols))
	}
	// Newest first, so the first chat met in a cell is its newest.
	sorted := append([]hdsScrubItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time > sorted[j].Time })
	for _, it := range sorted {
		at := it.Time
		if at == 0 {
			at = math.MinInt64
		}
		r := -1
		for i, row := range all {
			if row.contains(at) {
				r = i
				break
			}
		}
		if r < 0 {
			continue
		}
		for c, col := range cols {
			if col.Space == "" || col.Space == it.Space {
				counts[r][c]++
				if first[r][c] == "" {
					first[r][c] = it.ID
				}
			}
		}
	}
	// Stretches with no chat at all stay out: the grid is for finding.
	g := hdsScrubGrid{Cols: cols}
	for r := range all {
		if counts[r][0] > 0 {
			g.Rows = append(g.Rows, all[r])
			g.Counts = append(g.Counts, counts[r])
			g.First = append(g.First, first[r])
		}
	}
	return g
}

func hdsScrubStretches(oldest int64, undated bool, now time.Time) []hdsScrubRow {
	today := hdsDayStart(now)
	day := func(n int) time.Time { return today.AddDate(0, 0, -n) }
	out := []hdsScrubRow{
		{ID: "today", Title: i18n.T("herdr.sidebar.today", "Today"), Start: today.UnixMilli(), End: math.MaxInt64},
		{ID: "yesterday", Title: i18n.T("herdr.sidebar.yesterday", "Yesterday"), Start: day(1).UnixMilli(), End: today.UnixMilli()},
	}
	for n := 2; n <= 6; n++ {
		out = append(out, hdsScrubRow{ID: "day" + strconv.Itoa(n), Title: hdsWeekday(day(n), true), Start: day(n).UnixMilli(), End: day(n - 1).UnixMilli()})
	}
	// Then a row per month, back to the oldest chat.
	end := day(6)
	last := end.Add(-time.Millisecond)
	month := time.Date(last.Year(), last.Month(), 1, 0, 0, 0, 0, last.Location())
	floor := end.UnixMilli()
	if oldest != 0 {
		floor = oldest
	}
	for n := 0; end.UnixMilli() > floor && n < 120; n++ {
		out = append(out, hdsScrubRow{ID: "m" + strconv.FormatInt(month.Unix(), 10), Title: hdsMonthTitle(month, month.Year() == now.Year()),
			Start: month.UnixMilli(), End: end.UnixMilli()})
		end = month
		month = month.AddDate(0, -1, 0)
	}
	if undated {
		out = append(out, hdsScrubRow{ID: "undated", Title: i18n.T("herdr.sidebar.earlier", "Earlier"), Start: math.MinInt64, End: end.UnixMilli()})
	}
	return out
}

// nearestFilled is the row in col nearest to row that has a chat: empty
// cells are passed over. -1 when there is none.
func (g hdsScrubGrid) nearestFilled(row, col int) int {
	if len(g.Rows) == 0 || col < 0 || col >= len(g.Cols) {
		return -1
	}
	row = min(max(row, 0), len(g.Rows)-1)
	for d := 0; d < len(g.Rows); d++ {
		for _, r := range [2]int{row - d, row + d} {
			if r >= 0 && r < len(g.Rows) && g.Counts[r][col] > 0 {
				return r
			}
		}
	}
	return -1
}

func (g hdsScrubGrid) maxCount() int {
	m := 0
	for _, r := range g.Counts {
		for _, n := range r {
			m = max(m, n)
		}
	}
	return m
}

// hdsShortName is a project's name in a 30-DIP column: two characters of
// Chinese or Japanese, three letters otherwise, the first in capitals.
func hdsShortName(name string) string {
	r := []rune(strings.TrimSpace(name))
	wide := false
	for _, c := range r {
		if unicode.Is(unicode.Han, c) || (c >= 0x3040 && c <= 0x30FF) {
			wide = true
			break
		}
	}
	n := 3
	if wide {
		n = 2
	}
	if len(r) > n {
		r = r[:n]
	}
	if !wide && len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

// ---- the queue ----

// hdsQueue is what to go through next, one chat a tab: what waits on you,
// then finished chats not opened since, newest first.
func hdsQueue(list []herdr.Conversation) []herdr.Conversation {
	var done []herdr.Conversation
	for _, cv := range list {
		if cv.Pane.Agent != "" && cv.Pane.AgentStatus == herdr.StatusDone && cv.Unread {
			done = append(done, cv)
		}
	}
	sort.SliceStable(done, func(i, j int) bool { return done[i].Time > done[j].Time })
	seen := map[string]bool{}
	var out []herdr.Conversation
	for _, cv := range append(hdsUrgent(list), done...) {
		if !seen[cv.Tab.ID] {
			seen[cv.Tab.ID] = true
			out = append(out, cv)
		}
	}
	return out
}

// hdsDoneUnread counts the finished chats not opened since.
func hdsDoneUnread(list []herdr.Conversation) int {
	n := 0
	for _, cv := range list {
		if cv.Pane.Agent != "" && cv.Pane.AgentStatus == herdr.StatusDone && cv.Unread {
			n++
		}
	}
	return n
}

// ---- content search ----

// hdsSnippetSpans splits a snippet into runs, marking the query's words.
func hdsSnippetSpans(text, query string) []hdsMark {
	terms := strings.Fields(hdsFold(query))
	if len(terms) == 0 {
		return []hdsMark{{Text: text}}
	}
	runes := []rune(text)
	// Fold rune by rune so indices stay in step with the text.
	folded := make([]rune, len(runes))
	var folder transform.Transformer
	for i, r := range runes {
		if r <= unicode.MaxASCII {
			folded[i] = unicode.ToLower(r)
			continue
		}
		// transform.String resets the chain on each call. Reuse its buffers
		// throughout this snippet without sharing state across searches.
		if folder == nil {
			folder = hdsFolder()
		}
		folded[i] = -1 // a removed mark or expansion cannot match a single rune
		if f := []rune(hdsFoldWith(folder, string(r))); len(f) == 1 {
			folded[i] = f[0]
		}
	}
	on := make([]bool, len(runes))
	for _, term := range terms {
		tr := []rune(term)
		for i := 0; i+len(tr) <= len(runes); i++ {
			ok := true
			for k := range tr {
				if folded[i+k] != tr[k] {
					ok = false
					break
				}
			}
			if ok {
				for k := range tr {
					on[i+k] = true
				}
			}
		}
	}
	var out []hdsMark
	for i := 0; i < len(runes); {
		j := i
		for j < len(runes) && on[j] == on[i] {
			j++
		}
		out = append(out, hdsMark{Text: string(runes[i:j]), On: on[i]})
		i = j
	}
	return out
}

type hdsMark struct {
	Text string
	On   bool
}
