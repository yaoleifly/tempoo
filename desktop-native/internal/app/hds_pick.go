package app

import (
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsPickProject is a project chosen in the sidebar's filter. The filter
// moves to it and, unless the open conversation is one of its own, the
// right side follows (Discord: Taichi94, X: @DesperateGuts): an agent
// waiting on you first, then one at work, then the one last open in that
// project, then its most recent conversation. A project with none shows
// the empty page, never another project's chat. All keeps what is open.
func (a *App) hdsPickProject(sel hdsSel, id string) {
	if sel.Host == nil {
		return
	}
	host := sel.Host.ID
	a.hdsSetProject(host, id)
	route := a.cvRoute()
	_, _, screen := hdsRouteOf(route)
	if id == "" || sel.Store == nil || sel.Activity == nil || screen {
		return
	}
	routeHost, routePane, isPane := herdr.AgentsRoute(route)
	_, _, isArch := herdr.ArchivePreviewRoute(route)
	if !isPane && !isArch && route != "/agents" && route != bdRoute && route != lgRoute && a.hdsSideHold() != hdsHoldHerdr {
		return
	}
	act := sel.Activity.State()
	list := a.hdsConversations(sel, &act, id)
	shown := a.hds.shownPane
	if shown == "" && isPane && routeHost == host && routePane != "" && routePane != "screen" {
		if p := sel.State.Snapshot.FindPane(routePane); p != nil {
			shown = p.ID
		}
	}
	spaceID := id
	if sp := sel.State.Snapshot.SpaceOf(id); sp != nil {
		spaceID = sp.ID
	}
	pane, keep := hdsPickInAt(list, shown, a.hds.lastIn[hdsLastKey(host, spaceID)], time.Now().UnixMilli())
	switch {
	case keep:
	case pane != "":
		a.hdsOpenPane(host, pane)
	case route != "/agents":
		a.navigate("/agents")
	}
}

// hdsPickIn is hdsPickInAt with nowMs == 0 (for tests without snooze timestamps).
func hdsPickIn(list []herdr.Conversation, shown, last string) (pane string, keep bool) {
	return hdsPickInAt(list, shown, last, 0)
}

// hdsPickInAt is the conversation of a project to show: keep is true when
// the shown one is already in it; else the pane to open, "" for none.
// Priority: non-snoozed blocked (most recent) -> active working (most recent)
// -> last open in this project -> most recent non-snoozed unit by Time
// (falling back to slice order when timestamps are absent, and to snoozed
// units only if every unit is snoozed).
func hdsPickInAt(list []herdr.Conversation, shown, last string, nowMs int64) (pane string, keep bool) {
	for _, cv := range list {
		if shown != "" && cv.Pane.ID == shown {
			return "", true
		}
	}
	pickStatus := func(match func(herdr.Conversation) bool) string {
		bestID := ""
		var bestTime int64 = -1
		for _, cv := range list {
			if !match(cv) {
				continue
			}
			if bestID == "" || cv.Time > bestTime {
				bestID, bestTime = cv.Pane.ID, cv.Time
			}
		}
		return bestID
	}
	if id := pickStatus(func(cv herdr.Conversation) bool {
		return cv.Pane.Agent != "" && cv.Pane.AgentStatus == herdr.StatusBlocked && !cv.Pane.IsSnoozed(nowMs)
	}); id != "" {
		return id, false
	}
	if id := pickStatus(func(cv herdr.Conversation) bool {
		return cv.Pane.Agent != "" && !cv.Pane.Sleeping && cv.Pane.AgentStatus == herdr.StatusWorking && !cv.Pane.IsSnoozed(nowMs)
	}); id != "" {
		return id, false
	}
	for _, cv := range list {
		if last != "" && cv.Pane.ID == last {
			return last, false
		}
	}
	us := hdsUnits(list)
	if len(us) == 0 {
		return "", false
	}
	pickUnit := func(skipSnoozed bool) string {
		bestID := ""
		var bestTime int64 = -1
		for _, u := range us {
			if skipSnoozed {
				if _, sr := hdsUnitSnooze(u, nowMs); sr != nil {
					continue
				}
			}
			t := u.time()
			if bestID == "" || t > bestTime {
				bestID, bestTime = u.Lead.Pane.ID, t
			}
		}
		return bestID
	}
	if id := pickUnit(true); id != "" {
		return id, false
	}
	return pickUnit(false), false
}

func hdsLastKey(host, space string) string { return host + "\x00" + space }

// hdsNoteShown keeps the pane shown as the one last open in its project,
// for hdsPickProject.
func (a *App) hdsNoteShown(host string, snap herdr.Snapshot, p *herdr.Pane) {
	if host == "" || p == nil || p.WorkspaceID == "" {
		return
	}
	space := p.WorkspaceID
	if sp := snap.SpaceOf(space); sp != nil {
		space = sp.ID
	}
	if a.hds.lastWs[host] != p.WorkspaceID {
		if a.hds.lastWs == nil {
			a.hds.lastWs = map[string]string{}
		}
		a.hds.lastWs[host] = p.WorkspaceID
	}
	k := hdsLastKey(host, space)
	if a.hds.lastIn[k] == p.ID {
		return
	}
	if a.hds.lastIn == nil {
		a.hds.lastIn = map[string]string{}
	}
	a.hds.lastIn[k] = p.ID
}
