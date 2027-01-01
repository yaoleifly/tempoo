package app

// Herdr agents in Alma's sidebar (X: @xyb): with ui.sidebarMergeAgents on
// (Settings > User Interface > Advanced, off by default), Alma's sidebar
// lists the selected computer's agents above its threads, in herdr's rows
// with herdr's cues (Needs input, the spinner, the done dot). Opening one
// shows its herdr chat as the Herdr side does, with Alma's sidebar kept
// beside it; the Herdr side is still a click (or ⌘⇧A) away. While herdr
// is off, unreachable, not set up or has no agents, nothing shows.

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdsMergePath      = "ui.sidebarMergeAgents"
	hdsMergeDefault   = false
	hdsAutoSwitchPath = "general.autoSwitchSidebar"
	hdsMergeFoldPref  = "alma.sidebar.herdrFolded"
	// hdsMergeTray is how many agents show before "N more".
	hdsMergeTray = 5
	// hdsMergeMaxH bounds the opened list, so Alma's threads keep room.
	hdsMergeMaxH = 360
)

type hdsMergeState struct {
	prefsRead, folded, all bool
}

// hdsMergeOn is ui.sidebarMergeAgents, while both sides are in use.
func (a *App) hdsMergeOn() bool {
	r := a.rcRoot()
	v := r.settingAt(hdsMergePath)
	if v == nil {
		v = hdsMergeDefault
	}
	return truthy(v) && r.hdsShownHerdrOn() && r.hdsShownAlmaOn()
}

// hdsMergeHeld: an agent opened from Alma's sidebar keeps that sidebar
// beside its chat until the route leaves the agent's pane or the Herdr
// side is picked.
func (a *App) hdsMergeHeld() bool {
	if !a.hds.mergeStay {
		return false
	}
	route := a.cvRoute()
	_, pane, screen := hdsRouteOf(route)
	_, archID, isArch := herdr.ArchivePreviewRoute(route)
	return ((pane != "" && !screen) || (isArch && archID != "")) && a.hdsMergeOn()
}
const (
	hdsHoldNone = iota
	hdsHoldAlma
	hdsHoldHerdr
)

// hdsAutoSwitchOn reports whether opening an Alma session from Herdr's
// sidebar (or a Herdr session from Alma's sidebar) automatically switches the
// sidebar to that session's side (Discord: 毛丁). Default true.
func (a *App) hdsAutoSwitchOn() bool {
	return a.rcRoot().settingAt(hdsAutoSwitchPath) != false
}

// hdsSideHold returns which sidebar side is held in place when viewing a
// cross-side conversation with general.autoSwitchSidebar turned off.
func (a *App) hdsSideHold() int {
	r := a.rcRoot()
	if r.hds.sideHold == hdsHoldNone || r.hdsAutoSwitchOn() || !r.hdsShownHerdrOn() || !r.hdsShownAlmaOn() {
		return hdsHoldNone
	}
	route := r.cvRoute()
	if hdsOnScreen(route) {
		return hdsHoldNone
	}
	switch r.hds.sideHold {
	case hdsHoldAlma:
		if r.hdsOn() {
			return hdsHoldAlma
		}
	case hdsHoldHerdr:
		if !r.hdsOn() {
			return hdsHoldHerdr
		}
	}
	return hdsHoldNone
}

// hdsHoldCurrentSideForCrossOpen preserves the currently visible sidebar side
// when general.autoSwitchSidebar is off and the user opens a session from the
// opposite side.
func (a *App) hdsHoldCurrentSideForCrossOpen(targetIsHerdr bool) {
	r := a.rcRoot()
	if r.hdsAutoSwitchOn() || !r.hdsShownHerdrOn() || !r.hdsShownAlmaOn() {
		return
	}
	if r.hdsSidebarOn() {
		if !targetIsHerdr {
			r.hds.sideHold = hdsHoldHerdr
		}
	} else if targetIsHerdr {
		r.hds.sideHold = hdsHoldAlma
	}
}

// hdsSidebarOn: the window's sidebar is the herdr side's.
func (a *App) hdsSidebarOn() bool {
	switch a.hdsSideHold() {
	case hdsHoldHerdr:
		return true
	case hdsHoldAlma:
		return false
	}
	return a.hdsOn() && !a.hdsMergeHeld()
}

// hdsShownSide is the side the sidebar shows, for the toggle.
func (a *App) hdsShownSide() int {
	switch a.hdsSideHold() {
	case hdsHoldHerdr:
		return hdsSideHerdr
	case hdsHoldAlma:
		return hdsSideAlma
	}
	if a.hdsMergeHeld() {
		return hdsSideAlma
	}
	return hdsSideOf(a.cvRoute())
}

// hdsMergeOrder is the agents the merged list shows, a unit (hds_nest.go)
// at a time: waiting on you, then working, in herdr's order so they hold
// still while they run; then the finished and unread, then the rest, each
// newest first. A shell (no agent) stays on the Herdr side.
func hdsMergeOrder(list []herdr.Conversation) []hdsUnit {
	return hdsMergeOrderWithLeads(list, nil)
}

func hdsMergeOrderWithLeads(list []herdr.Conversation, activeLeads map[string]bool) []hdsUnit {
	return hdsMergeOrderPutAway(list, activeLeads, nil, nil)
}

// hdsMergeOrderPutAway puts the snoozed and the ones in Later last, and those
// in Done, over with, not at all.
func hdsMergeOrderPutAway(list []herdr.Conversation, activeLeads map[string]bool, later, done map[string]int64) []hdsUnit {
	_, list = hdsSplitDone(done, list)
	var agents []herdr.Conversation
	for _, cv := range list {
		if cv.Pane.Agent != "" || cv.Pane.SessionAgent != "" {
			agents = append(agents, cv)
		}
	}
	nowMs := time.Now().UnixMilli()
	units := hdsUnits(agents)
	rank := func(u hdsUnit) int {
		if _, sr := hdsUnitSnooze(u, nowMs); sr != nil {
			return 4
		}
		if later[u.Lead.Tab.ID] > nowMs {
			return 4
		}
		r := 3
		for _, cv := range u.rows() {
			switch hdsEffectiveRowStatus(cv, activeLeads) {
			case herdr.StatusBlocked:
				r = min(r, 0)
			case herdr.StatusWorking:
				r = min(r, 1)
			case herdr.StatusDone:
				r = min(r, 2)
			}
		}
		return r
	}
	slices.SortStableFunc(units, func(x, y hdsUnit) int {
		rx, ry := rank(x), rank(y)
		if rx != ry {
			return rx - ry
		}
		if rx <= 1 {
			return 0
		}
		return cmp.Compare(y.time(), x.time())
	})
	return units
}

// hdsMergeShown is the units the list draws: the first few, unless
// opened to all, and the open agent's wherever it stands.
func hdsMergeShown(units []hdsUnit, all bool, activeTab string) []hdsUnit {
	shown, _ := hdsMergeShownBy(units, all, activeTab, nil)
	return shown
}

// hdsMergeShownBy is hdsMergeShown where the units block names alike ("" is
// none) are one row, folded: many agents of one chat must not take every
// place of the short list. more is how many rows it leaves out unopened.
func hdsMergeShownBy(units []hdsUnit, all bool, activeTab string, block func(hdsUnit) string) (shown []hdsUnit, more int) {
	rows := 0
	seen := map[string]bool{}
	var rest []hdsUnit
	for _, u := range units {
		k := ""
		if block != nil {
			k = block(u)
		}
		if k == "" || !seen[k] {
			rows++
		}
		if rows <= hdsMergeTray || k != "" && seen[k] {
			shown = append(shown, u)
			if k != "" {
				seen[k] = true
			}
			continue
		}
		rest = append(rest, u)
	}
	more = max(0, rows-hdsMergeTray)
	if all || more == 0 {
		return units, more
	}
	for _, u := range rest {
		for _, cv := range u.rows() {
			if activeTab != "" && cv.RowID() == activeTab {
				shown = append(shown, u)
				break
			}
		}
	}
	return shown, more
}

// hdsMergeUnits is the selected computer and its agents for the merged
// list; false when there is nothing to show. herdr is this computer's
// whichever computer's Alma sidebar lists them (rc_host.go).
func (a *App) hdsMergeUnits() (hdsSel, []hdsUnit, bool) {
	a = a.rcRoot()
	if a.hds.reg == nil || !a.hdsMergeOn() {
		return hdsSel{}, nil, false
	}
	sel := a.hdsSelected()
	st := sel.State
	if sel.Host == nil || sel.Store == nil || sel.Activity == nil || st.Available != herdr.AvailYes || !st.HerdrOnline {
		return hdsSel{}, nil, false
	}
	act := sel.Activity.State()
	units := hdsMergeOrderPutAway(a.hdsConversations(sel, &act, ""), a.hdsActiveHerdrLeads(sel.Host.ID), a.hdsLaterTabs(sel.Host.ID), sel.State.DoneTabs)
	return sel, units, len(units) > 0
}

// hdsMergeSection is the agents' fold in Alma's sidebar, over its threads.
func (a *App) hdsMergeSection(c *ui.Context, p *theme.Palette) {
	sel, units, ok := a.hdsMergeUnits()
	if !ok {
		return
	}
	side := a
	a = a.rcRoot()
	s := &a.hds
	m := &s.merge
	if !m.prefsRead {
		m.prefsRead = true
		var v string
		m.folded = artPrefGet(hdsMergeFoldPref, &v) && v == "1"
	}
	snap := sel.State.Snapshot
	activeTab := ""
	if pane := snap.FindPane(hdsActivePane(sel, a.cvRoute())); pane != nil {
		activeTab = herdr.ConversationRowID(snap, pane.ID)
	}
	almaOwners := a.hdsAlmaLegionOwners(snap, sel.Host.ID)
	leads := a.hdsAlmaLeads(snap, sel.Host.ID) // hds_lead_nest.go
	if side != a {
		almaOwners, leads = nil, nil // this computer's chats, not in that sidebar
	}
	var leadUnits map[string][]hdsUnit
	if len(leads) > 0 {
		var plain []hdsUnit
		for _, u := range units {
			if almaOwners[u.Lead.Tab.ID] == nil {
				plain = append(plain, u)
			}
		}
		leadUnits = hdsLeadUnits(leads, plain)
	}
	leadOf := func(u hdsUnit) *hdsAlmaLead {
		if ld := leads[u.Lead.Tab.ID]; ld != nil && almaOwners[u.Lead.Tab.ID] == nil && len(leadUnits[ld.id]) > 0 {
			return ld
		}
		return nil
	}
	shown, more := hdsMergeShownBy(units, m.all, activeTab, func(u hdsUnit) string {
		if ld := leadOf(u); ld != nil && a.hdsAlmaLeadFolded(ld.id) {
			return ld.id
		}
		return ""
	})
	var rows []herdr.Conversation
	for _, u := range shown {
		rows = append(rows, u.rows()...)
	}
	blocked := false
	for _, u := range units {
		for _, cv := range u.rows() {
			if hdsRowStatus(cv) == herdr.StatusBlocked {
				blocked = true
			}
		}
	}
	now := c.Now()
	s.accW = hdsAccWidthGroups(c, now.UnixMilli(), rows)
	s.inMerge, s.mergeFor = true, side
	defer func() { s.inMerge, s.mergeFor = false, nil }()
	c.After(time.Minute - time.Duration(now.UnixNano())%time.Minute) // the times move on
	ui.Column(c.Key("mg-herdr")).Shrink(0).Children(func() {
		h := sbHeadRow(ui.ButtonBase(c.Key("mg-herdr-head"))).FillWidth().Margin(0, 0, sbHeadUnder(), 0).Label("Herdr") // sidebar_head.go
		if h.Hovered() {
			h.Background(sbHoverFill(p))
		}
		h.Transition(colorFade(200 * time.Millisecond))
		h.Children(func() {
			sbHeadLead(c, p, !m.folded, func() { sbHeadIcon(c, p, luTerminal) })
			sbHeadName(c, p, "Herdr").Grow(1)
			if m.folded {
				if blocked {
					hdsStatusDot(c, p, herdr.StatusBlocked, "mg-herdr-count")
				}
				sbHeadCount(c, p, len(units)).MarginStart(6)
			}
		})
		if h.Clicked() {
			m.folded = !m.folded
			hdsPrefFlag(hdsMergeFoldPref, m.folded)
		}
		hdsReveal(c, "mg-herdr-reveal", !m.folded, func(body ui.Element) {
			body.Children(func() {
				list := func() {
					var almaUnits map[string][]hdsUnit
					if len(almaOwners) > 0 {
						for _, u := range shown {
							if tree := almaOwners[u.Lead.Tab.ID]; tree != nil {
								if almaUnits == nil {
									almaUnits = map[string][]hdsUnit{}
								}
								almaUnits[tree.LeadRef] = append(almaUnits[tree.LeadRef], u)
							}
						}
					}
					emittedAlma := map[string]bool{}
					for _, u := range shown {
						u := u
						if tree := almaOwners[u.Lead.Tab.ID]; tree != nil && len(almaUnits[tree.LeadRef]) > 0 {
							if emittedAlma[tree.LeadRef] {
								continue
							}
							emittedAlma[tree.LeadRef] = true
							a.hdsRenderAlmaLegionBlock(c, p, sel, "mg", tree, almaUnits[tree.LeadRef], true, activeTab, now.UnixMilli(), false, false)
							continue
						}
						if ld := leadOf(u); ld != nil {
							if emittedAlma[ld.tree.LeadRef] {
								continue
							}
							emittedAlma[ld.tree.LeadRef] = true
							var us []hdsUnit
							for _, x := range shown {
								if leadOf(x) == ld {
									us = append(us, x)
								}
							}
							a.hdsRenderAlmaLeadBlock(c, p, sel, "mg", ld, leadUnits[ld.id], us, true, activeTab, now.UnixMilli(), false, false)
							continue
						}
						space := ""
						if w := snap.FindWorkspace(u.Lead.Tab.WorkspaceID); w != nil {
							space = w.Title()
						}
						ui.Column(c.Key("row:" + u.Lead.RowID())).Shrink(0).Radius(7).Transition(hdsItem()).Children(func() {
							a.hdsUnitRows(c, p, sel, u, space, true, activeTab, now.UnixMilli(), false)
						})
					}
				}
				col := ui.Column(c.Key("mg-herdr-rows")).Shrink(0).Padding(0, 0, sbNavSubGap, sbHeadInset())
				col.Children(func() {
					sbHeadRule(c, p, sbNavSubGap)
					if m.all && more > 0 {
						ui.Scroll(c.Key("mg-herdr-scroll")).FillWidth().MaxHeight(hdsMergeMaxH).Children(func() {
							ui.Column(c.Key("mg-herdr-in")).FillWidth().Children(list)
						})
					} else {
						list()
					}
					if more > 0 {
						label := i18n.T("herdr.chat.moreFiles", "{{count}} more", "count", strconv.Itoa(more))
						if m.all {
							label = i18n.T("sidebar.gtd.showLess", "Show less")
						}
						if hdsMoreRow(c, p, "mg-herdr-more", label) {
							m.all = !m.all
						}
					}
				})
			})
		})
	})
}

// hdsMergeOverlays is what the herdr side draws over itself for its rows:
// their context menu and dialogs, and the polls behind their badges. The
// computers' dialogs are rcOverlays' on Alma's routes.
func (a *App) hdsMergeOverlays(c *ui.Context, p *theme.Palette) {
	sel, _, ok := a.hdsMergeUnits()
	if !ok {
		return
	}
	a = a.rcRoot()
	a.hdsPollPRs(sel)
	a.hdsPollLanded(sel)
	a.hdsPollOngoing(sel)
	a.hdsCtxMenuView(c, p, sel)
	a.hdsChatDialogs(c, p, sel)
}

// hdsMoreRow is the "N more" / "Show less" row under a short list.
func hdsMoreRow(c *ui.Context, p *theme.Palette, key, label string) bool {
	b := ui.ButtonBase(c.Key(key)).FillWidth().Shrink(0).Height(w3Num(26, 28)).Radius(mgRowRadius).Padding(0, 8).AlignItems(ui.Center).Label(label)
	fg := hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45))
	if b.Hovered() {
		fg = hdsPick(p.Foreground, p.Foreground.Alpha(0.7))
	}
	fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
	b.Children(func() {
		ui.Text(c.Key(key+"-t"), label).FontSize(hdsSubFs()).LineHeight(17.0 / 11.5).TextColor(fg)
	})
	return b.Clicked()
}

// hdsMergeShows: the merged list has agents to show.
func (a *App) hdsMergeShows() bool {
	_, _, ok := a.hdsMergeUnits()
	return ok
}
