package app

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdsTLNow is Thursday 26 November 2026, 15:00 local.
var hdsTLNow = time.Date(2026, 11, 26, 15, 0, 0, 0, time.Local)

func hdsTLms(t time.Time) int64 { return t.UnixMilli() }

func TestHdsTimeSection(t *testing.T) {
	now := hdsTLNow
	cases := []struct {
		at   int64
		want int
	}{
		{hdsTLms(now.Add(-2 * time.Hour)), hdsTToday},
		{hdsTLms(time.Date(2026, 11, 26, 0, 0, 0, 0, time.Local)), hdsTToday},
		{hdsTLms(time.Date(2026, 11, 25, 23, 59, 0, 0, time.Local)), hdsTYesterday},
		{hdsTLms(now.AddDate(0, 0, -1)), hdsTYesterday},
		{hdsTLms(now.AddDate(0, 0, -4)), hdsTWeek},
		{hdsTLms(time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)), hdsTWeek},
		{hdsTLms(time.Date(2026, 11, 19, 23, 0, 0, 0, time.Local)), hdsTEarlier},
		{hdsTLms(now.AddDate(0, 0, -9)), hdsTEarlier},
		{0, hdsTEarlier},
	}
	for i, c := range cases {
		if got := hdsTimeSection(c.at, now); got != c.want {
			t.Errorf("case %d: section %d, want %d", i, got, c.want)
		}
	}
}

func TestHdsRowTime(t *testing.T) {
	defer i18n.SetLanguage("en")
	now := hdsTLNow
	cases := []struct {
		lang string
		at   time.Time
		want string
	}{
		{"en", time.Date(2026, 11, 26, 9, 5, 0, 0, time.Local), "9:05 AM"},
		{"ja", time.Date(2026, 11, 26, 21, 5, 0, 0, time.Local), "21:05"},
		{"en", time.Date(2026, 11, 25, 9, 0, 0, 0, time.Local), "Yesterday"},
		{"en", time.Date(2026, 11, 23, 9, 0, 0, 0, time.Local), "Mon"},
		{"zh", time.Date(2026, 11, 23, 9, 0, 0, 0, time.Local), "周一"},
		{"en", time.Date(2026, 10, 2, 9, 0, 0, 0, time.Local), "10/2"},
		{"en", time.Date(2025, 10, 2, 9, 0, 0, 0, time.Local), "10/2/2025"},
		{"ja", time.Date(2025, 10, 2, 9, 0, 0, 0, time.Local), "2025/10/2"},
	}
	for _, c := range cases {
		i18n.SetLanguage(c.lang)
		if got := hdsRowTime(hdsTLms(c.at), now); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.lang, c.at, got, c.want)
		}
	}
}

func TestHdsByTimeNewestFirst(t *testing.T) {
	now := hdsTLNow
	cv := func(id string, at time.Time) herdr.Conversation {
		return herdr.Conversation{Tab: herdr.Tab{ID: id}, Time: hdsTLms(at)}
	}
	got := hdsByTime([]herdr.Conversation{
		cv("old", now.AddDate(0, -2, 0)),
		cv("a", now.Add(-3*time.Hour)),
		cv("b", now.Add(-time.Hour)),
		cv("y", now.AddDate(0, 0, -1)),
		{Tab: herdr.Tab{ID: "none"}},
	}, now)
	ids := func(l []herdr.Conversation) []string {
		var out []string
		for _, c := range l {
			out = append(out, c.Tab.ID)
		}
		return out
	}
	if !reflect.DeepEqual(ids(got[hdsTToday]), []string{"b", "a"}) || !reflect.DeepEqual(ids(got[hdsTYesterday]), []string{"y"}) ||
		len(got[hdsTWeek]) != 0 || !reflect.DeepEqual(ids(got[hdsTEarlier]), []string{"old", "none"}) {
		t.Fatalf("sections %v", got)
	}
}

func TestHdsScrubGrid(t *testing.T) {
	defer i18n.SetLanguage("en")
	i18n.SetLanguage("en")
	now := hdsTLNow
	oct := hdsTLms(time.Date(2026, 10, 10, 12, 0, 0, 0, time.Local))
	items := []hdsScrubItem{
		{ID: "a", Space: "w1", Time: hdsTLms(now.Add(-time.Hour))},
		{ID: "b", Space: "w1", Time: hdsTLms(now.Add(-2 * time.Hour))},
		{ID: "c", Space: "w2", Time: hdsTLms(now.Add(-3 * time.Hour))},
		{ID: "d", Space: "w1", Time: oct},
		{ID: "e", Space: "w2", Time: 0},
	}
	spaces := []herdr.Workspace{{ID: "w2", Label: "herdr"}, {ID: "w1", Label: "alma"}}
	g := hdsNewScrubGrid(items, spaces, 6, now)
	var cols, rows []string
	for _, c := range g.Cols {
		cols = append(cols, c.Space)
	}
	for _, r := range g.Rows {
		rows = append(rows, r.ID)
	}
	// The busiest project first; empty stretches dropped.
	if !reflect.DeepEqual(cols, []string{"", "w1", "w2"}) {
		t.Fatalf("cols %v", cols)
	}
	wantOct := "m" + strconv.FormatInt(time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local).Unix(), 10)
	if !reflect.DeepEqual(rows, []string{"today", wantOct, "undated"}) {
		t.Fatalf("rows %v, want today %s undated", rows, wantOct)
	}
	if g.Rows[1].Title != "October" || g.Rows[2].Title != "Earlier" {
		t.Fatalf("titles %q %q", g.Rows[1].Title, g.Rows[2].Title)
	}
	if !reflect.DeepEqual(g.Counts[0], []int{3, 2, 1}) {
		t.Fatalf("today counts %v", g.Counts[0])
	}
	if g.First[0][0] != "a" || g.First[0][1] != "a" || g.First[0][2] != "c" || g.First[2][2] != "e" || g.First[1][1] != "d" {
		t.Fatalf("first %v", g.First)
	}
	total := 0
	for _, r := range g.Counts {
		total += r[0]
	}
	if total != len(items) {
		t.Fatalf("All column holds %d chats, want %d", total, len(items))
	}
	if g.maxCount() != 3 {
		t.Fatalf("maxCount %d", g.maxCount())
	}
	// An empty cell gives way to the nearest filled row in its column.
	if r := g.nearestFilled(1, 2); r != 0 {
		t.Fatalf("nearest for (Oct, w2) %d", r)
	}
	if r := g.nearestFilled(2, 1); r != 1 {
		t.Fatalf("nearest for (undated, w1) %d, want 1", r)
	}
	if r := g.nearestFilled(9, 1); r != 1 {
		t.Fatalf("nearest past the end %d", r)
	}
	if r := g.nearestFilled(0, 7); r != -1 {
		t.Fatalf("nearest in no column %d", r)
	}
	// One project: All only.
	one := hdsNewScrubGrid(items[:2], spaces, 6, now)
	if len(one.Cols) != 1 {
		t.Fatalf("one project gave %d columns", len(one.Cols))
	}
}

func TestHdsScrubStretchesWeekdays(t *testing.T) {
	defer i18n.SetLanguage("en")
	i18n.SetLanguage("en")
	rows := hdsScrubStretches(hdsTLms(hdsTLNow.AddDate(0, 0, -5)), false, hdsTLNow)
	var titles []string
	for _, r := range rows {
		titles = append(titles, r.Title)
	}
	want := []string{"Today", "Yesterday", "Tuesday", "Monday", "Sunday", "Saturday", "Friday"}
	if !reflect.DeepEqual(titles, want) {
		t.Fatalf("titles %v", titles)
	}
}

func TestHdsShortName(t *testing.T) {
	for in, want := range map[string]string{"alma": "Alm", "herdr": "Her", "go": "Go", "前端项目": "前端", "  x  ": "X", "": ""} {
		if got := hdsShortName(in); got != want {
			t.Errorf("hdsShortName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHdsQueue(t *testing.T) {
	cv := func(tab, pane string, st herdr.AgentStatus, unread bool, at int64) herdr.Conversation {
		return herdr.Conversation{Tab: herdr.Tab{ID: tab}, Pane: herdr.Pane{ID: pane, TabID: tab, Agent: "claude", AgentStatus: st}, Unread: unread, Time: at}
	}
	list := []herdr.Conversation{
		cv("t1", "p1", herdr.StatusDone, true, 10),
		cv("t2", "p2", herdr.StatusBlocked, false, 5),
		cv("t3", "p3", herdr.StatusDone, true, 30),
		cv("t4", "p4", herdr.StatusDone, false, 40), // read
		cv("t5", "p5", herdr.StatusWorking, false, 50),
		cv("t2", "p6", herdr.StatusDone, true, 60), // a second agent in t2
	}
	var got []string
	for _, c := range hdsQueue(list) {
		got = append(got, c.Pane.ID)
	}
	if !reflect.DeepEqual(got, []string{"p2", "p3", "p1"}) {
		t.Fatalf("queue %v", got)
	}
	if hdsDoneUnread(list) != 3 {
		t.Fatalf("done unread %d", hdsDoneUnread(list))
	}
}

func TestHdsSnippetSpans(t *testing.T) {
	got := hdsSnippetSpans("Fixed the Scrubber; scrubber works", "scrub WORKS")
	want := []hdsMark{{Text: "Fixed the "}, {Text: "Scrub", On: true}, {Text: "ber; "}, {Text: "scrub", On: true}, {Text: "ber "}, {Text: "works", On: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("spans %+v", got)
	}
	if got := hdsSnippetSpans("plain", "  "); !reflect.DeepEqual(got, []hdsMark{{Text: "plain"}}) {
		t.Fatalf("no query: %+v", got)
	}
	if got := hdsSnippetSpans("修复滚动条", "滚动"); !reflect.DeepEqual(got, []hdsMark{{Text: "修复"}, {Text: "滚动", On: true}, {Text: "条"}}) {
		t.Fatalf("cjk: %+v", got)
	}
}

func TestHdsWithHits(t *testing.T) {
	snap := herdr.Snapshot{Panes: []herdr.Pane{
		{ID: "p1", TabID: "t1"}, {ID: "p2", TabID: "t2"}, {ID: "sh2", TabID: "t2"}, {ID: "p3", TabID: "t3"},
	}}
	row := func(tab, pane string) herdr.Conversation {
		return herdr.Conversation{Tab: herdr.Tab{ID: tab}, Pane: herdr.Pane{ID: pane, TabID: tab}}
	}
	scope := []herdr.Conversation{row("t1", "p1"), row("t2", "p2"), row("t3", "p3")}
	byName := []herdr.Conversation{scope[2]}
	if out, snips := hdsWithHits(snap, scope, byName, nil); len(out) != 1 || snips != nil {
		t.Fatalf("no hits: %v %v", out, snips)
	}
	// p3 matched by name and said it; t2's shell said it; p1 said it.
	out, snips := hdsWithHits(snap, scope, byName, map[string]string{"p3": "s3", "sh2": "s2", "p1": "s1"})
	var ids []string
	for _, c := range out {
		ids = append(ids, c.Tab.ID)
	}
	if !reflect.DeepEqual(ids, []string{"t3", "t1", "t2"}) {
		t.Fatalf("rows %v", ids)
	}
	if !reflect.DeepEqual(snips, map[string]string{"t3": "s3", "t2": "s2", "t1": "s1"}) {
		t.Fatalf("snips %v", snips)
	}
}

func TestPalSnippetCache(t *testing.T) {
	var s palSnippetCache
	const text = "Café 修复"
	got := s.marks(text, "CAFE")
	if !reflect.DeepEqual(got, []hdsMark{{Text: "Café", On: true}, {Text: " 修复"}}) {
		t.Fatal(got)
	}
	if &got[0] != &s.marks(text, "CAFE")[0] {
		t.Fatal("unchanged row recomputed")
	}
	if other := s.marks("other", "CAFE"); len(other) != 1 || other[0].On {
		t.Fatal(other)
	}
	if next := s.marks(text, "修复"); len(next) != 2 || next[0].On || !next[1].On {
		t.Fatal(next)
	}
}

func BenchmarkPalSnippet(b *testing.B) {
	text := strings.Repeat("A long Café 修复 result ", 20)
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			hdsSnippetSpans(text, "cafe result")
		}
	})
	b.Run("redraw", func(b *testing.B) {
		var s palSnippetCache
		s.marks(text, "cafe result")
		for b.Loop() {
			s.marks(text, "cafe result")
		}
	})
}
