package app

// The sidebar's attention layout: what needs you on top (hdsNeedsYou), then
// the agents at work, dimmed, then everything settled, by workspace. A
// conversation moves between them as its agent's state changes, except the
// open one, which stays where it was opened until another is.
// "Group by workspace" in the More menu is the old layout (hdsSpaces).

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdsSecWorking = "working"
	hdsSecSettled = "settled"
)

type hdsDimKey struct{}

// hdsILayers is Lucide's Layers (the More menu's grouping switch).
var hdsILayers = lucide(`<path d="M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"/><path d="M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"/><path d="M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"/>`)

// hdsPrefs reads the sidebar's remembered folds and layout once.
func (a *App) hdsPrefs() {
	s := &a.hds
	if s.foldedRead {
		return
	}
	s.foldedRead = true
	flag := func(key string) bool {
		var v string
		artPrefGet(key, &v)
		return v == "1"
	}
	s.folded = flag("alma.herdr.needsYouFolded")
	s.workingFolded = flag("alma.herdr.workingFolded")
	s.settledFolded = flag("alma.herdr.settledFolded")
	s.snoozedFolded = flag("alma.herdr.snoozedFolded")
	s.laterFolded = flag("alma.herdr.laterFolded")
	s.byWorkspace = flag("alma.herdr.groupByWorkspace")
	s.bySmart = flag("alma.herdr.groupBySmart")
	if s.bySmart {
		s.byWorkspace = false
	}
	artPrefGet(hdsWsStylePref, &s.wsStyle)
	if !hdsWsStyleOK(s.wsStyle) {
		s.wsStyle = hdsWsFilter
	}
	artPrefGet(hdsSpaceSortPref, &s.spaceSort)
	s.pinnedFolded = flag("alma.herdr.pinnedFolded")
	s.yesterdayFolded = flag("alma.herdr.yesterdayFolded")
	s.weekFolded = flag("alma.herdr.weekFolded")
	// The oldest chats fold away until wanted.
	var v string
	artPrefGet("alma.herdr.earlierFolded", &v)
	s.earlierFolded = v != "0"
	// So do the ones done with.
	v = ""
	artPrefGet("alma.herdr.doneFolded", &v)
	s.doneFolded = v != "0"
}

func hdsPrefFlag(key string, on bool) {
	v := "0" // a flag folded by default (Earlier) is told from one never set
	if on {
		v = "1"
	}
	artPrefSet(key, v)
}

// hdsSections sorts what is not urgent into Working and Settled, a unit
// (hds_nest.go) at a time: a tab's further agents go where its lead does,
// in Working when any agent in it works, out of both when any waits on you
// (Needs you has it). The open conversation's unit keeps the section it
// was in when it was opened.
func (a *App) hdsSections(shown, urgent []herdr.Conversation, activeTab string) (working, settled []herdr.Conversation) {
	return a.hdsSectionsGrouped(shown, urgent, activeTab, nil)
}

func (a *App) hdsSectionsGrouped(shown, urgent []herdr.Conversation, activeTab string, groups map[string]herdr.ThreadGroup) (working, settled []herdr.Conversation) {
	return a.hdsSectionsForHost("", shown, urgent, activeTab, groups)
}

func (a *App) hdsSectionsForHost(hostID string, shown, urgent []herdr.Conversation, activeTab string, groups map[string]herdr.ThreadGroup) (working, settled []herdr.Conversation) {
	wk, st := a.hdsSectionUnits(hostID, shown, urgent, activeTab, groups)
	if len(wk) > 0 {
		working = hdsUnitsRows(wk)
	}
	if len(st) > 0 {
		settled = hdsUnitsRows(st)
	}
	return working, settled
}

// hdsSectionUnits is hdsSectionsForHost by the unit (what hdsUnits of each
// section's rows gives back: whole units of shown, in order).
func (a *App) hdsSectionUnits(hostID string, shown, urgent []herdr.Conversation, activeTab string, groups map[string]herdr.ThreadGroup) (working, settled []hdsUnit) {
	s := &a.hds
	if activeTab != s.pinTab {
		s.pinTab, s.pinSec = activeTab, ""
	}
	isUrgent := make(map[string]bool, len(urgent))
	for _, cv := range urgent {
		isUrgent[cv.RowID()] = true
	}
	leadWorking := a.hdsActiveHerdrLeads(hostID)
	convWorks := func(cv *herdr.Conversation) bool {
		if cv.Pane.Agent == "" || cv.Pane.Sleeping {
			return false
		}
		return cv.Pane.AgentStatus == herdr.StatusWorking || leadWorking[cv.Pane.ID]
	}
	buf := hdsUnitsTemp(shown) // read here, copied into the sections
	defer hdsUnitsDone(buf)
	units := *buf
	// Group cohesion: if any non-urgent unit in a ThreadGroup is Working,
	// keep all non-urgent units of that group together in Working.
	groupWorking := map[string]bool{}
	if len(groups) > 0 {
		for _, u := range units {
			g, ok := groups[u.Lead.Tab.ID]
			if !ok || g.ID == "" {
				continue
			}
			asks, works := false, false
			for i := -1; i < len(u.Kids); i++ {
				cv := &u.Lead
				if i >= 0 {
					cv = &u.Kids[i]
				}
				asks = asks || isUrgent[cv.RowID()]
				works = works || convWorks(cv)
			}
			if !asks && works {
				groupWorking[g.ID] = true
			}
		}
	}
	for k := range units {
		u := &units[k]
		asks, works, open := false, false, false
		for i := -1; i < len(u.Kids); i++ {
			cv := &u.Lead
			if i >= 0 {
				cv = &u.Kids[i]
			}
			id := cv.RowID()
			asks = asks || isUrgent[id]
			works = works || convWorks(cv)
			open = open || (id == s.pinTab && id != "")
		}
		if asks {
			if open {
				s.pinSec = "" // a card now; where it lands next is where it stays
			}
			continue
		}
		sec := hdsSecSettled
		if works {
			sec = hdsSecWorking
		} else if g, ok := groups[u.Lead.Tab.ID]; ok && groupWorking[g.ID] {
			sec = hdsSecWorking
		}
		if open {
			// Starting work promotes the open chat into Working immediately;
			// finishing work still keeps it pinned in Working until another
			// conversation is opened so it does not jump out from under you.
			if s.pinSec == "" || (s.pinSec == hdsSecSettled && sec == hdsSecWorking) {
				s.pinSec = sec
			}
			sec = s.pinSec
		}
		if sec == hdsSecWorking {
			working = append(working, *u)
		} else {
			if settled == nil {
				settled = make([]hdsUnit, 0, len(units)-k)
			}
			settled = append(settled, *u)
		}
	}
	return working, settled
}

func (a *App) hdsAttention(c *ui.Context, p *theme.Palette, sel hdsSel, project *herdr.Workspace, shown, urgent, snoozed []herdr.Conversation, activeTab string, now int64) {
	s := &a.hds
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	groups := a.hdsTabGroups(hostID)
	// Each section's units once (hds_nest.go): what a section counts,
	// sorts and draws (hdsUnits of a section's rows gives back its units),
	// kept while the list is the same (hds_listmemo.go).
	secs := a.hdsSectionUnitsKept(hostID, shown, urgent, activeTab, groups)
	working, settled := secs.working, secs.settled
	day := hdsDayKeyOf(time.UnixMilli(now))
	if len(working) > 0 {
		a.hdsFoldSection(c, p, "wk", i18n.T("herdr.sidebar.workingSection", "Working"), len(working), false, &s.workingFolded, "alma.herdr.workingFolded", func() {
			// A section's own width: Working's are spinners, not times.
			s.accW = secs.acc.of(day, func() float32 { return hdsAccWidthUnits(c, working, now) })
			a.hdsWorkingUnits(c, p, sel, working, project == nil, activeTab, now)
		})
	}
	if len(snoozed) > 0 {
		a.hdsSnoozedSection(c, p, sel, snoozed, project == nil, activeTab, now)
	}
	if len(settled) == 0 {
		return
	}
	snap := sel.State.Snapshot
	if !hdsKnowsTimes(snap) {
		// An older computer doesn't say when chats moved: one Settled
		// section, by workspace, as before.
		a.hdsFoldSection(c, p, "st", i18n.T("herdr.sidebar.settled", "Settled"), len(settled), false, &s.settledFolded, "alma.herdr.settledFolded", func() {
			a.hdsSpaces(c, p, sel, project, hdsUnitsRows(settled), activeTab, true, now)
		})
		return
	}
	a.hdsScrubFeedUnits(snap, project, settled, day, now) // hds_scrub.go
	times := s.lists.times.of(settled, groups, day, now)
	// By when each chat last moved, newest first (grouped chats stay together in newest member's bucket).
	for sec, units := range times.secs {
		if len(units) == 0 {
			continue
		}
		key, folded, pref := a.hdsTimeFold(sec)
		a.hdsFoldSection(c, p, key, hdsTimeSectionTitle(sec), len(units), false, folded, pref, func() {
			s.accW = times.accW(c, sec, now)
			a.hdsTimeUnits(c, p, sel, key, units, project == nil, activeTab, now)
		})
	}
}

// hdsTimeFold is a time section's key, fold flag and remembered pref.
func (a *App) hdsTimeFold(sec int) (string, *bool, string) {
	s := &a.hds
	switch sec {
	case hdsTToday:
		return "st", &s.settledFolded, "alma.herdr.settledFolded"
	case hdsTYesterday:
		return "sy", &s.yesterdayFolded, "alma.herdr.yesterdayFolded"
	case hdsTWeek:
		return "sw", &s.weekFolded, "alma.herdr.weekFolded"
	}
	return "se", &s.earlierFolded, "alma.herdr.earlierFolded"
}

// hdsTimeRows are a time section's chats, across spaces. Where each is is
// kept for the scrubber to land on.
func (a *App) hdsTimeRows(c *ui.Context, p *theme.Palette, sel hdsSel, key string, rows []herdr.Conversation, showProject bool, activeTab string, now int64) {
	units := hdsUnits(rows)
	a.hds.accW = hdsAccWidthUnits(c, units, now)
	a.hdsTimeUnits(c, p, sel, key, units, showProject, activeTab, now)
}

// hdsTimeUnits is hdsTimeRows of the section's units, the trailing column's
// width (hds.accW) set.
func (a *App) hdsTimeUnits(c *ui.Context, p *theme.Palette, sel hdsSel, key string, units []hdsUnit, showProject bool, activeTab string, now int64) {
	ui.Column(c.Key(key+"-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
		a.hdsRenderBlocks(c, p, sel, key, units, showProject, activeTab, now, false, true)
	})
}

// hdsFoldSection is a section like Needs you: a header that folds a body,
// coming and going by its height, and following a fold above it.
func (a *App) hdsFoldSection(c *ui.Context, p *theme.Palette, key, label string, count int, blocked bool, folded *bool, pref string, body func()) {
	a.hdsFoldSectionWithAction(c, p, key, label, count, blocked, folded, pref, nil, body)
}

// hdsFoldSectionWithAction is hdsFoldSection with an optional trailing action
// widget rendered inside the header row right before the chevron.
func (a *App) hdsFoldSectionWithAction(c *ui.Context, p *theme.Palette, key, label string, count int, blocked bool, folded *bool, pref string, action func(hov bool) bool, body func()) {
	s := &a.hds
	t := a.hdsGroupMotion()
	t.Enter, t.Exit = &ui.Motion{Collapse: true}, &ui.Motion{}
	ui.Column(c.Key("sec:"+key)).Shrink(0).Clip().Padding(w3Num(10, 7), 0, 0, 0).Margin(0, 0, 2, 0).Transition(t).Children(func() {
		if a.hdsFoldHeadWithAction(c, p, key, label, count, blocked, *folded, action) {
			*folded = !*folded
			hdsPrefFlag(pref, *folded)
		}
		if hdsReveal(c, key+"-reveal", !*folded, func(b ui.Element) { b.Children(body) }) {
			s.folding = true
		}
	})
}

// hdsFoldHead is a section's header: its name, its count while folded (what
// waits and what works always say how many), and a chevron. It reports a click. Modern looks draw it as Magpie's .nav-gl
// (11px, 500, --muted), the chevron only while hovered or folded.
func (a *App) hdsFoldHead(c *ui.Context, p *theme.Palette, key, label string, count int, blocked, folded bool) bool {
	return a.hdsFoldHeadWithAction(c, p, key, label, count, blocked, folded, nil)
}

func (a *App) hdsFoldHeadWithAction(c *ui.Context, p *theme.Palette, key, label string, count int, blocked, folded bool, action func(hov bool) bool) bool {
	retro := w3On()
	h := ui.ButtonBase(c.Key(key+"-head")).FillWidth().Gap(6).Radius(6).Padding(w3Num(4, 3), 8).AlignItems(ui.Center).Label(label)
	hov := h.Hovered()
	if qq2006On() {
		alert := key == "ny" || blocked
		qq2006DrawerStyle(h, alert)
		fg := w3Re(qqC.text)
		cntFg := w3Re(qqC.sub)
		if alert {
			fg, cntFg = qqC.flashText, qqC.flashText
		}
		h.Children(func() {
			bmp := qqSprites().drawerOpen
			if folded {
				bmp = qqSprites().drawerClosed
			}
			ui.Image(c.Key(key+"-qq-ic"), bmp).Size(13, 13).Shrink(0)
			ui.Text(c, label).FontSize(11.5).FontWeight(700).LineHeight(17.0 / 11.5).TextColor(fg)
			ui.Box(c).Grow(1)
			ui.Text(c, "["+strconv.Itoa(count)+"]").FontSize(11).LineHeight(17.0 / 11.0).FontFeatures("tnum").TextColor(cntFg)
		})
		return h.Clicked()
	}
	fg := p.Foreground.Alpha(0.45)
	if !retro {
		fg = p.MutedForeground
		if hov {
			fg = mgCtlFg(p)
		}
	} else if hov {
		fg = p.Foreground.Alpha(0.7)
	}
	fg = fadeColor(h, fgKey{}, fg, 150*time.Millisecond)
	actClicked := false
	h.Children(func() {
		if retro {
			ui.Text(c, label).FontSize(11.5).FontWeight(600).LineHeight(17.0 / 11.5).TextColor(fg)
		} else {
			hdsGroupLabel(c, p, label, fg)
		}
		if folded || key == "ny" || key == "wk" {
			ui.Row(c.Key(key + "-count")).Gap(5).AlignItems(ui.Center).Transition(hdsPop(.8)).Children(func() {
				if blocked && folded {
					hdsStatusDot(c, p, herdr.StatusBlocked, key+"-count")
				}
				if retro {
					ui.Text(c, strconv.Itoa(count)).FontSize(11.5).LineHeight(17.0 / 11.5).FontFeatures("tnum").TextColor(fg)
				} else { // on the label's line
					hdsGroupLabel(c, p, strconv.Itoa(count), fg).FontFeatures("tnum")
				}
			})
		}
		ui.Box(c).Grow(1)
		if action != nil && action(hov) {
			actClicked = true
		}
		rot := float32(0)
		if folded {
			rot = -90
		}
		sz := w3Num(11, 12)
		ic := ui.Icon(c.Key(key+"-chev"), hdsIChevronDown).Size(sz, sz).Shrink(0).TextColor(fg)
		if rot = ic.AnimateWith(hdsChevronKey{}, rot, 200*time.Millisecond, twEaseOut); rot != 0 {
			ic.Rotate(rot)
		}
		if !retro { // an action shows on hover only; folded, it says so
			o := float32(0)
			if hov || folded {
				o = 1
			}
			if o = ic.AnimateWith(hdsDimKey{}, o, 150*time.Millisecond, twEaseOut); o < 1 {
				ic.Opacity(o)
			}
		}
	})
	return h.Clicked() && !actClicked
}

// hdsWorkingRows are the agents at work, across spaces, newest first and
// dimmed: nothing to do there yet. Hover or opening one lifts it.
func (a *App) hdsWorkingRows(c *ui.Context, p *theme.Palette, sel hdsSel, rows []herdr.Conversation, showProject bool, activeTab string, now int64) {
	a.hds.accW = hdsAccWidth(c, rows, now) // a section's own: Working's are spinners, not times
	a.hdsWorkingUnits(c, p, sel, hdsUnits(rows), showProject, activeTab, now)
}

// hdsWorkingUnits is hdsWorkingRows of the section's units, the trailing
// column's width (hds.accW) set.
func (a *App) hdsWorkingUnits(c *ui.Context, p *theme.Palette, sel hdsSel, units []hdsUnit, showProject bool, activeTab string, now int64) {
	ui.Column(c.Key("wk-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
		a.hdsRenderBlocks(c, p, sel, "wk", units, showProject, activeTab, now, true, false)
	})
}
