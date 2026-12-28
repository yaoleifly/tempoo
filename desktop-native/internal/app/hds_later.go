package app

// Later herdr chats: a conversation put off until later sits in a collapsible
// "Later" section at the bottom of the Herdr sidebar, dimmed, sorted soonest
// first, showing when it comes back (e.g. "20:00", "Tomorrow 09:00"). While in
// Later, it leaves Pinned, Needs you, Working, Today/Settled, and workspace
// groups (even if its agent is running or has a recurring loop), and comes back
// automatically when its time arrives or when moved back to the list.
//
// Synced across desktop, iOS, and Android via GET/PUT /api/herdr/later and
// /ws/herdr {"type":"later","tabs":{...}} (later-tabs.json on the host).

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdsLaterKey(host string) string { return "alma.herdr.later." + host }

// hdsLaterStore returns host's store and Later map when its Alma supports
// /api/herdr/later, else (nil, nil).
func (a *App) hdsLaterStore(host string) (*herdr.Store, map[string]int64) {
	if a.hds.reg == nil || host == "" {
		return nil, nil
	}
	st := a.hds.reg.Running(host)
	if st == nil {
		return nil, nil
	}
	later := st.State().Later
	if later == nil {
		return nil, nil
	}
	return st, later
}

// hdsLocalLater is the local fallback Later map for hosts whose Alma predates
// /api/herdr/later.
func (a *App) hdsLocalLater(host string) map[string]int64 {
	s := &a.hds
	if s.later == nil {
		s.later = map[string]map[string]int64{}
	}
	if v, ok := s.later[host]; ok {
		return v
	}
	var v map[string]int64
	artPrefGet(hdsLaterKey(host), &v)
	if v == nil {
		v = map[string]int64{}
	}
	s.later[host] = v
	return v
}

func (a *App) hdsSaveLocalLater(host string, m map[string]int64) {
	a.hdsLocalLater(host)
	if m == nil {
		m = map[string]int64{}
	}
	a.hds.later[host] = m
	artPrefSet(hdsLaterKey(host), m)
}

func hdsLaterCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

// hdsLaterTabs returns host's tabID -> untilMs map (unexpired check is done by
// callers at their frame's nowMs). Migrates any legacy local entries once when
// the host's server map is empty.
func (a *App) hdsLaterTabs(host string) map[string]int64 {
	if host == "" {
		return nil
	}
	st, later := a.hdsLaterStore(host)
	if st == nil {
		return a.hdsLocalLater(host)
	}
	if s := &a.hds; !s.laterMoved[host] {
		if s.laterMoved == nil {
			s.laterMoved = map[string]bool{}
		}
		s.laterMoved[host] = true
		nowMs := time.Now().UnixMilli()
		old := map[string]int64{}
		for k, v := range a.hdsLocalLater(host) {
			if k != "" && v > nowMs {
				old[k] = v
			}
		}
		if len(old) > 0 && len(later) > 0 {
			a.hdsSaveLocalLater(host, nil)
		} else if len(old) > 0 {
			go func() {
				ctx, cancel := hdsLaterCtx()
				defer cancel()
				if st.SetAllLater(ctx, old) == nil {
					a.update(func() { a.hdsSaveLocalLater(host, nil) })
				}
			}()
		}
	}
	return later
}

// hdsTabLaterUntil returns tab's active Later expiry (unix ms) at nowMs, or (0, false).
func (a *App) hdsTabLaterUntil(host, tab string, nowMs int64) (int64, bool) {
	if host == "" || tab == "" {
		return 0, false
	}
	if u := a.hdsLaterTabs(host)[tab]; u > nowMs {
		return u, true
	}
	return 0, false
}

// hdsSetLater sets tab's Later expiry (unix ms), or clears it when untilMs <= 0.
func (a *App) hdsSetLater(sel hdsSel, tabID string, untilMs int64) {
	if sel.Host == nil || tabID == "" {
		return
	}
	host := sel.Host.ID
	now := time.Now()
	prev := a.hdsLaterTabs(host)[tabID]
	if prev <= now.UnixMilli() {
		prev = 0
	}
	doneAt := a.hdsDoneTabs(host)[tabID]
	showToast := func() {
		if untilMs <= 0 {
			return
		}
		when := hdsLaterWhen(time.UnixMilli(untilMs), now)
		it := a.pushToast(toastSuccess, i18n.T("herdr.later.moved", "Moved to Later · {{when}}", "when", when), "")
		it.action = i18n.T("common.undo", "Undo")
		it.onAction = func() {
			if prev == 0 && doneAt > 0 {
				a.hdsPutDone(sel, tabID, doneAt, true) // it was in Done: back there
				return
			}
			a.hdsSetLater(sel, tabID, prev)
		}
	}
	if st, _ := a.hdsLaterStore(host); st != nil {
		showToast()
		go func() {
			ctx, cancel := hdsLaterCtx()
			defer cancel()
			if err := st.SetLater(ctx, tabID, untilMs); err != nil {
				a.hdsFail("herdr.later.changeFailed", "Couldn't update Later: {{error}}", err)
			}
		}()
		return
	}
	next := maps.Clone(a.hdsLocalLater(host))
	if next == nil {
		next = map[string]int64{}
	}
	if untilMs > 0 {
		next[tabID] = untilMs
	} else {
		delete(next, tabID)
	}
	a.hdsSaveLocalLater(host, next)
	showToast()
}

// hdsUnlaterArchived clears Later on a single-pane tab being archived.
func (a *App) hdsUnlaterArchived(host string, snap herdr.Snapshot, paneID string) {
	pane := snap.FindPane(paneID)
	if pane == nil || pane.TabID == "" || len(snap.PanesOf(pane.TabID)) > 1 {
		return
	}
	if _, ok := a.hdsTabLaterUntil(host, pane.TabID, time.Now().UnixMilli()); ok {
		if st, _ := a.hdsLaterStore(host); st != nil {
			go func() {
				ctx, cancel := hdsLaterCtx()
				defer cancel()
				_ = st.SetLater(ctx, pane.TabID, 0)
			}()
			return
		}
		next := maps.Clone(a.hdsLocalLater(host))
		delete(next, pane.TabID)
		a.hdsSaveLocalLater(host, next)
	}
}

// hdsLaterSpan returns the [from, until) window around nowMs during which no
// entry in later changes active/expired state.
func hdsLaterSpan(later map[string]int64, nowMs int64) (from, until int64) {
	from, until = -1<<63, 1<<63-1
	for _, u := range later {
		if u <= 0 {
			continue
		}
		if u <= nowMs {
			from = max(from, u)
		} else {
			until = min(until, u)
		}
	}
	return from, until
}

// hdsSplitLater separates conversation units whose home tab is actively in Later
// at nowMs, ordering Later units soonest-expiry-first. Fast-path returns list
// without copying when no active Later entries match.
func hdsSplitLater(later map[string]int64, list []herdr.Conversation, nowMs int64) (laterRows, rest []herdr.Conversation) {
	if len(later) == 0 || len(list) == 0 {
		return nil, list
	}
	hasActive := false
	for _, u := range later {
		if u > nowMs {
			hasActive = true
			break
		}
	}
	if !hasActive {
		return nil, list
	}
	type item struct {
		rows  []herdr.Conversation
		until int64
	}
	var deferred []item
	buf := hdsUnitsTemp(list)
	defer hdsUnitsDone(buf)
	units := *buf
	for i := range units {
		if u := later[units[i].Lead.Tab.ID]; u > nowMs {
			deferred = append(deferred, item{rows: units[i].rows(), until: u})
		}
	}
	if len(deferred) == 0 && hdsInUnitOrder(units, list) {
		return nil, slices.Clip(list)
	}
	rest = make([]herdr.Conversation, 0, len(list))
	for i := range units {
		if u := later[units[i].Lead.Tab.ID]; u <= nowMs {
			rest = units[i].appendRows(rest)
		}
	}
	if len(rest) == 0 {
		rest = nil
	}
	slices.SortStableFunc(deferred, func(a, b item) int {
		return cmp.Compare(a.until, b.until)
	})
	for _, it := range deferred {
		laterRows = append(laterRows, it.rows...)
	}
	return laterRows, rest
}

// hdsLaterPresets returns the Later menu choices at now, matching iOS's
// LaterChoice (In 1 hour, In 3 hours, This evening 20:00, Tomorrow 09:00, Next week).
func hdsLaterPresets(now time.Time) []ux28Preset {
	day := func(d, h int) time.Time {
		y, m, dd := now.Date()
		return time.Date(y, m, dd+d, h, 0, 0, 0, now.Location())
	}
	monday := (int(time.Monday) - int(now.Weekday()) + 7) % 7
	if monday == 0 {
		monday = 7
	}
	all := []ux28Preset{
		{"1h", "sidebar.snooze.in1h", "In 1 hour", now.Add(time.Hour)},
		{"3h", "sidebar.snooze.in3h", "In 3 hours", now.Add(3 * time.Hour)},
		{"evening", "sidebar.snooze.evening", "This evening", day(0, 20)},
		{"tomorrow", "sidebar.snooze.tomorrow", "Tomorrow", day(1, 9)},
		{"week", "sidebar.snooze.nextWeek", "Next week", day(monday, 9)},
	}
	out := all[:0:0]
	seen := map[int64]bool{}
	for _, p := range all {
		mn := p.at.Unix() / 60
		if !p.at.After(now) || seen[mn] {
			continue
		}
		// Skip "This evening" if less than 2 hours away (already covered by "In 1 hour").
		if p.id == "evening" && p.at.Sub(now) <= 2*time.Hour {
			continue
		}
		seen[mn] = true
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b ux28Preset) int { return a.at.Compare(b.at) })
	return out
}

// hdsLaterWhen formats a Later target timestamp: "20:00" today,
// "Tomorrow 09:00" / "明天 09:00" tomorrow, else "12/28 09:00".
func hdsLaterWhen(at, now time.Time) string {
	return ux28When(at, now)
}

// hdsLaterSubmenu renders the preset Later submenu for a Herdr tab row.
func (a *App) hdsLaterSubmenu(c *ui.Context, p *theme.Palette, sel hdsSel, tabID string, x, y float32, open bool) ui.Element {
	sub := ctxMenuPanel(c, "hds-ctx-later", p, hdsLaterMenuW).Absolute().Left(x).Top(y)
	sub.Children(func() { a.hdsLaterItems(c, p, sel, tabID, open) })
	return sub
}

const hdsLaterMenuW = 200

// hdsLaterItems are the times to put a chat off to: in the row menu's Later,
// or alone from the clock at the row's end (hds_rowactions.go).
func (a *App) hdsLaterItems(c *ui.Context, p *theme.Palette, sel hdsSel, tabID string, open bool) {
	s := &a.hds
	now := time.Now()
	for _, ps := range hdsLaterPresets(now) {
		when := hdsLaterWhen(ps.at, now)
		if ps.id == "tomorrow" {
			when = ps.at.Format("15:04")
		}
		tr := func() {
			ui.Text(c, when).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap().MarginStart(13)
		}
		if sbMenuItem(c, p, "hds-lt-"+ps.id, nil, p.Foreground, i18n.T(ps.key, ps.en), p.Foreground, tr).Clicked() && open {
			s.ctxMenu, s.ctxSubOpen = nil, ""
			a.hdsSetLater(sel, tabID, ps.at.UnixMilli())
		}
	}
}

// hdsLaterSection renders the collapsible "Later" section at the bottom of the
// Herdr sidebar, dimmed, soonest first, each row showing its target wake time
// with a hover quick-action to move it back to the list.
func (a *App) hdsLaterSection(c *ui.Context, p *theme.Palette, sel hdsSel, laterRows []herdr.Conversation, laterMap map[string]int64, showProject bool, activeTab string, nowMs int64) {
	units := hdsUnits(laterRows)
	if len(units) == 0 {
		return
	}
	s := &a.hds
	if _, until := hdsLaterSpan(laterMap, nowMs); until < 1<<63-1 {
		d := time.Duration(until-nowMs)*time.Millisecond + 25*time.Millisecond
		if d < 25*time.Millisecond {
			d = 25 * time.Millisecond
		}
		if d > time.Hour {
			d = time.Hour
		}
		c.After(d)
	}
	a.hdsFoldSection(c, p, "lt", i18n.T("herdr.sidebar.later", "Later"), len(units), false, &s.laterFolded, "alma.herdr.laterFolded", func() {
		w := s.accW
		prevLater := s.laterRowMap
		s.laterRowMap = laterMap
		s.accW = hdsLaterAccWidth(c, units, laterMap, nowMs)
		ui.Column(c.Key("lt-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
			a.hdsRenderBlocks(c, p, sel, "lt", units, showProject, activeTab, nowMs, true, false)
		})
		s.laterRowMap = prevLater
		s.accW = w
	})
}

func hdsLaterAccWidth(c *ui.Context, units []hdsUnit, laterMap map[string]int64, nowMs int64) float32 {
	w := float32(0)
	fs := hdsSubFs()
	now := time.UnixMilli(nowMs)
	for i := range units {
		u := laterMap[units[i].Lead.Tab.ID]
		if u <= nowMs {
			continue
		}
		tw := 10.5 + 3.5 + hdsMeasureShortTime(c, hdsLaterWhen(time.UnixMilli(u), now), fs) + 1
		w = max(w, tw)
	}
	return float32(int(w + .999))
}
