package app

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Sidebar motion and polish, over what sidebar_motion.go plays:
//
//   - rows that leave the list fade, lift and then fold their height
//     away, so a delete or an archive never makes the rows under it jump;
//     a deleted row's smoke folds its height in its last quarter;
//   - rows that join it (a new chat) unfold from nothing as they fade in;
//   - a batch delete lifts every row in smoke, staggered top to bottom;
//   - the project list pins the header of the open project scrolled
//     past (ProjectSidebar's stickyHeader), with the "show recent" fold
//     under it while the project is listed whole;
//   - relative times are date-fns formatDistance, to the minute;
//   - the plugin updates badge shows only its count while an app update
//     shows beside it on a sidebar narrower than 300.
//
// Only rows in transition do any of it; each looks itself up in a map
// that is empty at rest, so a frame stays O(visible).
//
// Electron's lists jump where these fold: no row there animates its
// height (renderedThreads holds a snapshot 750ms, then drops it), and a
// row that joins only plays the thread_focus sweep. The fold and unfold
// are deliberate polish over that, with the renderer's own curves.

const (
	sbmoLeaveCollapseAt = 120 * time.Millisecond // a row that left: its fade is mostly done
	sbmoCollapseDur     = 200 * time.Millisecond
	sbmoSmokeCollapseAt = 550 * time.Millisecond // the smoke is past 85%
	sbmoSmokeLife       = sbmoSmokeCollapseAt + sbmoCollapseDur
	sbmoLeaveLife       = sbmoLeaveCollapseAt + sbmoCollapseDur
	sbmoBatchStagger    = 30 * time.Millisecond
	sbmoBatchMaxStagger = 8
	sbmoEnterMax        = 3 // more rows than this joining at once is a reload: no motion
	sbmoCompactWidth    = 300
)

// sbmoState is the motion's state, sbMotion.x.
type sbmoState struct {
	enter map[string]time.Time     // the rows unfolding, zero until a frame stamps it
	delay map[string]time.Duration // batch-deleted rows: how long their smoke waits

	frame      uint64
	sticky     string  // the project group whose header is pinned, "" for none
	stickyPush float32 // pixels pushed up by the approaching next section boundary
	stickyH    float32 // measured unpushed height of the sticky overlay
	stickyFold bool    // whether stickyH included the "Show recent only" fold
	drawing    bool    // building the pinned header
	listB      ui.Rect
	hdr        map[string]sbmoSeen // the group headers' and section boundaries' tops

	static map[string]bool // batch-deleted rows: held still, no smoke (sx_sidebar.go)
}

type sbmoSeen struct {
	y     float32
	frame uint64
}

type sbmoRowKey struct{ id string }

func sbmoClamp01(v float32) float32 { return min(max(v, 0), 1) }

// sbmoTick runs at the end of sbMotionTick: it stamps and expires the
// rows unfolding, forgets the stagger of the smoke gone, decides the
// pinned project header and wakes Project mode each minute for its
// relative times (useMinuteNow).
func (a *App) sbmoTick(c *ui.Context, now time.Time) {
	mo := &a.sb.mo
	x := &mo.x
	x.frame++
	for id, at := range x.enter {
		switch {
		case at.IsZero():
			x.enter[id] = now
			c.After(sbEnterDur)
		case now.Sub(at) >= sbEnterDur:
			delete(x.enter, id)
		default:
			c.After(sbEnterDur - now.Sub(at))
		}
	}
	for id := range x.delay {
		if !mo.hasGhost(id) && !slices.Contains(mo.delQ, id) {
			delete(x.delay, id)
		}
	}
	x.sticky, x.stickyPush = a.sxStickyNow() // sx_sidebar.go: same-frame
	if a.sidebarMode == "project" && a.sidebarShown {
		wall := time.Now()
		c.After(wall.Truncate(time.Minute).Add(time.Minute).Sub(wall) + 10*time.Millisecond)
	}
}

// sbmoDiff marks the rows new to the visible list as unfolding; it runs
// from sbMotionDiff before the list is snapped.
func (a *App) sbmoDiff(vis []int) {
	mo := &a.sb.mo
	was := make(map[string]struct{}, len(mo.prev))
	for i := range mo.prev {
		was[mo.prev[i].ID] = struct{}{}
	}
	if !sxMotionPolish {
		return // Electron: a joining row just appears
	}
	var fresh [sbmoEnterMax]string
	n := 0
	for _, ti := range vis {
		id := a.threads[ti].ID
		if _, ok := was[id]; ok {
			continue
		}
		if n == len(fresh) {
			return
		}
		fresh[n] = id
		n++
	}
	if n == 0 {
		return
	}
	if mo.x.enter == nil {
		mo.x.enter = map[string]time.Time{}
	}
	for _, id := range fresh[:n] {
		mo.x.enter[id] = time.Time{}
	}
}

func (a *App) sbmoDelay(id string) time.Duration { return a.sb.mo.x.delay[id] }

// sbmoGhostLife is how long a ghost stays: its smoke and fold, after its
// stagger, or a left row's fade and fold.
func (a *App) sbmoGhostLife(g *sbGhost) time.Duration {
	if !sxMotionPolish {
		return sbSmokeDur // Electron: every snapshot holds MESSAGE_SMOKE_DURATION_MS, then goes
	}
	if g.smoke {
		return a.sbmoDelay(g.t.ID) + sbmoSmokeLife
	}
	return sbmoLeaveLife
}

// sbmoRowMotion plays a row's fold on its outer box e, whose height at
// rest is h: a ghost's (g) fade and fold, or a joining row's unfold.
func (a *App) sbmoRowMotion(c *ui.Context, e ui.Element, id string, g *sbGhost, h float32) {
	if !sxMotionPolish {
		return // Electron: no row animates its height; rows jump (sx_sidebar.go)
	}
	if g != nil {
		if g.at.IsZero() {
			c.AnimationFrame()
			return
		}
		el := c.Now().Sub(g.at)
		from := sbmoLeaveCollapseAt
		if g.smoke {
			from = a.sbmoDelay(id) + sbmoSmokeCollapseAt
		} else {
			k := sbEaseExit(sbmoClamp01(float32(el) / float32(sbExitDur)))
			e.Opacity(1-k).Translate(0, -5*k)
		}
		if el > from {
			k := sbEaseCSS(sbmoClamp01(float32(el-from) / float32(sbmoCollapseDur)))
			e.Height(h * (1 - k))
		}
		c.AnimationFrame()
		return
	}
	x := &a.sb.mo.x
	if len(x.enter) == 0 {
		return
	}
	at, ok := x.enter[id]
	if !ok {
		return
	}
	k := float32(0)
	if !at.IsZero() {
		k = sbEaseEnter(sbmoClamp01(float32(c.Now().Sub(at)) / float32(sbEnterDur)))
	}
	if k >= 1 {
		return
	}
	// Never quite 0: a list anchors on the first row with any height, and
	// a new chat at the top must stay its first.
	e.Height(max(h*k, 0.5)).Clip().Opacity(k).Translate(0, -5*(1-k))
	c.AnimationFrame()
}

// sbmoSimpleRow wraps a Simple row in the box its fold plays on.
func (a *App) sbmoSimpleRow(c *ui.Context, id string, g *sbGhost, collapsed bool, row func()) {
	b := ui.Box(c.Key(sbmoRowKey{id}))
	if !collapsed && (g != nil || len(a.sb.mo.x.enter) > 0) {
		a.sbmoRowMotion(c, b, id, g, a.sbmoSimpleH(id))
	}
	b.Children(row)
}

// sbmoSimpleH is a Simple row's pitch: 29.3 + mb 3.7, or the pb-1
// wrapper's whole pixels around the second lines.
func (a *App) sbmoSimpleH(id string) float32 {
	if x := a.sbExtraOf(id); x.any() {
		return float32(math.Round(float64(x.simpleRowH() + 3.25)))
	}
	h, _, _, _ := p1DenRow() // p1: 33 / 36 / 39 by ui.density
	return float32(math.Round(float64(h + 3.25)))
}

// sbmoBatchDelete is the batch confirm's Delete: every selected row lifts
// in smoke, 30ms after the one above it (up to 8 apart).
func (a *App) sbmoBatchDelete() {
	a.ux21OwnMove() // ux21_shift.go
	mo := &a.sb.mo
	var ids []string
	for id, on := range a.selected {
		if on {
			ids = append(ids, id)
		}
	}
	pos := func(id string) int {
		if i := slices.IndexFunc(mo.prev, func(t api.Thread) bool { return t.ID == id }); i >= 0 {
			return i
		}
		return len(mo.prev)
	}
	slices.SortFunc(ids, func(p, q string) int { return pos(p) - pos(q) })
	if mo.x.delay == nil {
		mo.x.delay = map[string]time.Duration{}
	}
	for i, id := range ids {
		if sxMotionPolish {
			mo.x.delay[id] = time.Duration(min(i, sbmoBatchMaxStagger)) * sbmoBatchStagger
		} else {
			sxMarkStatic(mo, id) // Electron: markThreadDeleting only, no smoke
		}
		mo.delQ = append(mo.delQ, id)
	}
	a.update(func() {}) // wake the next frame
}

// ---- the pinned project header ----

// sbmoStickyNow is updateStickyHeader on the last frame's layout: the
// header of the project the list's first row in view belongs to, once it
// is above the list's top, while that project is open with threads.
func (a *App) sbmoStickyNow() string {
	s := &a.sb
	x := &s.mo.x
	if a.sidebarMode != "project" || !a.sidebarShown || s.mo.projScroll.Y <= 0 || x.listB.H == 0 {
		return ""
	}
	f, l := s.projList.Visible()
	lead := s.projLead
	if l < f || f < lead || f-lead >= len(s.projItems) {
		return ""
	}
	it := &s.projItems[f-lead]
	if it.g >= len(s.proj.groups) {
		return ""
	}
	g := &s.proj.groups[it.g]
	if it.kind == sbPKHeader {
		if seen, ok := x.hdr[g.id]; ok && seen.frame+1 == x.frame && seen.y >= x.listB.Y {
			return ""
		}
	}
	if s.projCollapsed[g.id] || len(g.threads) == 0 {
		return ""
	}
	return g.id
}

// sbmoNoteRow records the top Y of a non-header section boundary (idle fold,
// Add Project) so the sticky header above it pushes up cleanly instead of
// covering it.
func (a *App) sbmoNoteRow(key string, e ui.Element) {
	x := &a.sb.mo.x
	if x.drawing {
		return
	}
	if b := e.LayoutBounds(); b.H > 0 {
		if x.hdr == nil {
			x.hdr = map[string]sbmoSeen{}
		}
		x.hdr[key] = sbmoSeen{b.Y, x.frame}
	}
}

// sbmoProjList notes the project list's box, the pinned header's frame.
func (a *App) sbmoProjList(e ui.Element) ui.Element {
	a.sb.mo.x.listB = e.LayoutBounds()
	return e
}

// sbmoHeaderBox is a group header's outer box: it notes where the header
// is, hides the one pinned over the list (opacity-0) and, for the pinned
// copy, drops the gap under it (the overlay's pb-1 is below the fold).
func (a *App) sbmoHeaderBox(c *ui.Context, g *sbProjGroup, e ui.Element) ui.Element {
	x := &a.sb.mo.x
	if x.drawing {
		return e.Padding(0)
	}
	if b := e.LayoutBounds(); b.H > 0 {
		if x.hdr == nil {
			x.hdr = map[string]sbmoSeen{}
		}
		x.hdr[g.id] = sbmoSeen{b.Y, x.frame}
	}
	if x.sticky == g.id {
		e.Opacity(0)
	}
	return e
}

// sbmoStickyStyle is the pinned header's own look: bg-background
// (dark:bg-sidebar) and shadow-[0_1px_3px_rgba(0,0,0,0.08)].
func (a *App) sbmoStickyStyle(h ui.Element, p *theme.Palette) {
	if !a.sb.mo.x.drawing {
		return
	}
	h.Background(sbmoStickyBg(p)).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.08))
}

func sbmoStickyBg(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Sidebar
	}
	return p.Background
}

// sbmoProjSticky draws the pinned header over the list's top: absolute
// top-0 left-0 right-0.5 of the list's wrapper, pb-1, with the fold under
// it while the project is listed whole.
func (a *App) sbmoProjSticky(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	x := &s.mo.x
	// Where this column's absolute children start, to place the overlay
	// on the list's box.
	o := ui.Box(c.Key("sbmoAnchor")).Absolute().Top(0).Left(0).Size(0, 0).PassThrough().IgnoreInput(true).LayoutBounds()
	if x.sticky == "" || x.listB.W == 0 {
		return
	}
	var g *sbProjGroup
	for i := range s.proj.groups {
		if s.proj.groups[i].id == x.sticky {
			g = &s.proj.groups[i]
			break
		}
	}
	if g == nil {
		return
	}
	// Align with the list's content inset (past the left scrollbar gutter
	// sbProjBarRoom) so the header never shifts left when it pins, and clip
	// at the list's top edge so stickyPush slides it cleanly out above the
	// next approaching header instead of covering it.
	fold := s.projRevealed[g.id] && !s.projCollapsed[g.id]
	ui.Box(c.Key("sbmoStickyClip")).Absolute().
		Top(x.listB.Y - o.Y).
		Left(x.listB.X - o.X + sbProjBarRoom).
		Width(x.listB.W - sbProjBarRoom).
		Clip().Children(func() {
		col := ui.Column(c.Key("sbmoSticky")).Margin(-x.stickyPush, 0, 0, 0).Padding(0, 0, 3.25, 0)
		col.Children(func() {
			ui.Box(c.Key("sbmoStickyTop")).Height(3.25).Shrink(0).Background(sbmoStickyBg(p))
			x.drawing = true
			a.sbGroupHeader(c, p, g)
			x.drawing = false
			if fold {
				a.sbmoStickyFold(c, p, g)
			}
		})
		if b := col.LayoutBounds(); b.H > 0 {
			x.stickyH = b.H
			x.stickyFold = fold
		}
	})
}

// sbmoStickyFold is project-sticky-fold: rounded-b-lg bg-background
// pl-[18px] pb-1 pt-0.5 shadow, a ChevronUp size-3 and "Show recent only"
// at 11px, muted/65 turning foreground on hover.
func (a *App) sbmoStickyFold(c *ui.Context, p *theme.Palette, g *sbProjGroup) {
	s := &a.sb
	ui.Column(c.Key("sbmoStickyFold")).Radius(0, 0, 8.125, 8.125).Background(sbmoStickyBg(p)).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.08)).Padding(1.625, 0, 3.25, 18).Children(func() {
		label := i18n.T("sidebar.project.showRecent", "Show recent only")
		b := ui.ButtonBase(c.Key("fold")).MinHeight(21.9).Radius(radiusMd).Padding(3.25, 8.125).Gap(4.875).AlignItems(ui.Center).Label(label)
		fg := p.MutedForeground.Alpha(0.65)
		if b.Hovered() {
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, sbIChevronUp).Size(9.75, 9.75).TextColor(fg).Opacity(0.7).Shrink(0)
			ui.Text(c, label).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(11).LineHeight(1.43).TextColor(fg)
		})
		if b.Clicked() {
			s.projRevealed[g.id] = !s.projRevealed[g.id]
			s.proj.rev++
		}
	})
}

// ---- the footer badges ----

// sbPluginBadgePref is Settings → General → Advanced "Show plugin update
// badge in the sidebar", off by default: the badge could not be dismissed,
// and the updates stay listed in Settings → Plugins either way.
const sbPluginBadgePref = "sidebar.pluginUpdateBadge"

func sbPluginBadgeOn() bool { return artPrefBool(sbPluginBadgePref, false) }

// sbmoPluginBadge is PluginUpdatesBadge: compact (the count alone) while
// the app update badge shows on a sidebar narrower than 300; in Project
// mode with ProjectSidebar's rounded-full foreground/5 look.
func (a *App) sbmoPluginBadge(c *ui.Context, p *theme.Palette) {
	n := a.sb.proj.pluginN
	if n == 0 || !sbPluginBadgeOn() {
		return
	}
	upd, _ := a.cvUpdateBadge()
	label := i18n.T("settings.plugins.updatesBadge", "Plugin updates ({{count}})", "count", n)
	if upd && a.sb.width < sbmoCompactWidth {
		label = strconv.Itoa(n)
	}
	tip := i18n.T("settings.plugins.updatesAvailable", "{{count}} plugin update(s) available", "count", n)
	b := ui.ButtonBase(c.Key("sbPluginBadge")).Radius(radiusMd).Gap(4.875).AlignItems(ui.Center).Shrink(0).Label(tip).Tooltip(tip)
	if a.sidebarMode == "project" {
		a.sbmoPillLook(c, p, b, sbIPuzzle, label)
	} else {
		bg := p.Primary.Alpha(0.15)
		if b.Hovered() {
			bg = p.Primary.Alpha(0.25)
		}
		b.Padding(3.25, 6.5).Background(bg).Transition(colorFade(hoverDuration))
		b.Children(func() {
			ui.Icon(c, sbIPuzzle).Size(12, 12).TextColor(p.Primary).Shrink(0)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).NoWrap()
		})
	}
	if b.Clicked() {
		a.openSettingsTab("plugins", "")
	}
}

// sbmoPillLook is the Project footer's pill: rounded-full px-2.5 py-1,
// 11px medium at 0.01em, foreground/5 → /8, muted/80 → foreground.
//
// In a footer too narrow for every label, the pill is its icon alone and
// reports true: one with no tooltip of its own then takes its label as
// one.
func (a *App) sbmoPillLook(c *ui.Context, p *theme.Palette, b ui.Element, icon *ui.SVG, label string) (compact bool) {
	bg, fg := p.Foreground.Alpha(0.05), p.MutedForeground.Alpha(0.8)
	if b.Hovered() {
		bg, fg = p.Foreground.Alpha(0.08), p.Foreground
	}
	compact = a.sbFootPill(c, label)
	if compact {
		b.Padding(3.25, 5.6875)
	} else {
		b.Padding(3.25, 8.125)
	}
	b.Radius(999).Background(bg).Transition(colorFade(200 * time.Millisecond))
	fg = fadeColor(b, fgKey{}, fg, 200*time.Millisecond)
	b.Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(fg).Shrink(0)
		if !compact {
			ui.Text(c, label).FontSize(11).FontWeight(500).LineHeight(lhXs).TextColor(fg).NoWrap()
		}
	})
	return compact
}

// ---- relative times ----

// sbmoFormatDistance is date-fns 4's formatDistance(date, now) with no
// suffix, to the letter: the minutes corrected for a DST change between
// the two, the months of differenceInMonths, and xMonths rounded from the
// minutes. An unparsed time is formatDistance's RangeError, caught: "".
func sbmoFormatDistance(from, now time.Time) string {
	if from.IsZero() {
		return ""
	}
	lo, hi := from.Local(), now.Local()
	if lo.After(hi) {
		lo, hi = hi, lo
	}
	secs := float64((hi.UnixMilli() - lo.UnixMilli()) / 1000) // differenceInSeconds truncates
	_, offHi := hi.Zone()
	_, offLo := lo.Zone()
	mins := math.Floor((secs-float64(offLo-offHi))/60 + 0.5) // Math.round
	switch {
	case mins < 2:
		if mins <= 0 {
			return sbDistTok("lessThanXMinutes", 1)
		}
		return sbDistTok("xMinutes", int(mins))
	case mins < 45:
		return sbDistTok("xMinutes", int(mins))
	case mins < 90:
		return sbDistTok("aboutXHours", 1)
	case mins < 1440:
		return sbDistTok("aboutXHours", int(math.Floor(mins/60+0.5)))
	case mins < 2520:
		return sbDistTok("xDays", 1)
	case mins < 43200:
		return sbDistTok("xDays", int(math.Floor(mins/1440+0.5)))
	case mins < 86400:
		return sbDistTok("aboutXMonths", int(math.Floor(mins/43200+0.5)))
	}
	months := sbmoDiffMonths(hi, lo)
	if months < 12 {
		return sbDistTok("xMonths", int(math.Floor(mins/43200+0.5)))
	}
	years, rem := months/12, months%12
	switch {
	case rem < 3:
		return sbDistTok("aboutXYears", years)
	case rem < 9:
		return sbDistTok("overXYears", years)
	}
	return sbDistTok("almostXYears", years+1)
}

// sbmoDiffMonths is date-fns differenceInMonths(hi, lo) for hi after lo,
// in local time.
func sbmoDiffMonths(hi, lo time.Time) int {
	if !hi.After(lo) {
		return 0
	}
	d := (hi.Year()-lo.Year())*12 + int(hi.Month()) - int(lo.Month())
	if d < 1 {
		return 0
	}
	w := hi
	if w.Month() == time.February && w.Day() > 27 {
		w = time.Date(w.Year(), w.Month(), 30, w.Hour(), w.Minute(), w.Second(), w.Nanosecond(), w.Location())
	}
	w = time.Date(w.Year(), w.Month()-time.Month(d), w.Day(), w.Hour(), w.Minute(), w.Second(), w.Nanosecond(), w.Location())
	notFull := w.Before(lo)
	last := time.Date(hi.Year(), hi.Month()+1, 0, 0, 0, 0, 0, hi.Location()).Day()
	if hi.Day() == last && d == 1 {
		notFull = false
	}
	if notFull {
		d--
	}
	return d
}
