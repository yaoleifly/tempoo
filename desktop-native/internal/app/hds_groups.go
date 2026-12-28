package app

// Thread groups for the Herdr (Agents) sidebar: tabs carrying the same
// {id, name} coalesce into one collapsible block with a chevron header,
// member count, status badge, and tree hairlines (├ / └) down to each member.
// Groups sync through the host's /api/herdr/groups + /ws/herdr, with a local
// prefs fallback for older hosts.

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdsGroupsPrefKey(host string) string { return "alma.herdr.groups." + host }
func hdsCollapsedGroupsKey(host string) string {
	return "alma.herdr.collapsedGroups." + host
}

func (a *App) hdsGroupStore(host string) (*herdr.Store, map[string]herdr.ThreadGroup) {
	if a.hds.reg == nil || host == "" {
		return nil, nil
	}
	st := a.hds.reg.Store(host)
	if st == nil {
		return nil, nil
	}
	g := st.State().Groups
	if g == nil {
		return nil, nil
	}
	return st, g
}

func (a *App) hdsLocalGroups(host string) map[string]herdr.ThreadGroup {
	s := &a.hds
	if s.groups == nil {
		s.groups = map[string]map[string]herdr.ThreadGroup{}
	}
	if v, ok := s.groups[host]; ok {
		return v
	}
	v := map[string]herdr.ThreadGroup{}
	artPrefGet(hdsGroupsPrefKey(host), &v)
	s.groups[host] = v
	return v
}

func (a *App) hdsSaveLocalGroups(host string, m map[string]herdr.ThreadGroup) {
	if a.hds.groups == nil {
		a.hds.groups = map[string]map[string]herdr.ThreadGroup{}
	}
	a.hds.groups[host] = m
	artPrefSet(hdsGroupsPrefKey(host), m)
}

// hdsTabGroups returns host's tab ID → ThreadGroup map.
func (a *App) hdsTabGroups(host string) map[string]herdr.ThreadGroup {
	if host == "" {
		return nil
	}
	if st, g := a.hdsGroupStore(host); st != nil {
		return g
	}
	return a.hdsLocalGroups(host)
}

// hdsGroupOf returns the group tabID belongs to on host, if any.
func (a *App) hdsGroupOf(host, tabID string) (herdr.ThreadGroup, bool) {
	if host == "" || tabID == "" {
		return herdr.ThreadGroup{}, false
	}
	g, ok := a.hdsTabGroups(host)[tabID]
	return g, ok
}

// hdsAllGroups returns every distinct group on host, sorted by name then ID.
func (a *App) hdsAllGroups(host string) []herdr.ThreadGroup {
	m := a.hdsTabGroups(host)
	if len(m) == 0 {
		return nil
	}
	seen := map[string]herdr.ThreadGroup{}
	for _, g := range m {
		if g.ID != "" && g.Name != "" {
			seen[g.ID] = g
		}
	}
	out := make([]herdr.ThreadGroup, 0, len(seen))
	for _, g := range seen {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (a *App) hdsSetTabGroup(host, tabID string, g *herdr.ThreadGroup) {
	if host == "" || tabID == "" {
		return
	}
	if st, _ := a.hdsGroupStore(host); st != nil {
		go func() {
			ctx, cancel := hdsPinCtx()
			defer cancel()
			if err := st.SetTabGroup(ctx, tabID, g); err != nil {
				a.hdsFail("herdr.groups.updateFailed", "Couldn't update group: {{error}}", err)
			}
		}()
		return
	}
	cur := a.hdsLocalGroups(host)
	next := make(map[string]herdr.ThreadGroup, len(cur)+1)
	for k, v := range cur {
		next[k] = v
	}
	if g == nil {
		delete(next, tabID)
	} else if clean, ok := herdr.CleanThreadGroup(g.ID, g.Name); ok {
		next[tabID] = clean
	}
	a.hdsSaveLocalGroups(host, next)
}

func (a *App) hdsSetPaneGroup(host string, st *herdr.Store, paneID string, g *herdr.ThreadGroup) {
	if host == "" || paneID == "" || g == nil {
		return
	}
	gCopy := *g
	if st != nil && st.State().Groups != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := st.SetPaneGroup(ctx, paneID, &gCopy); err != nil {
				a.hdsFail("herdr.groups.updateFailed", "Couldn't update group: {{error}}", err)
			}
		}()
		return
	}
	if st != nil {
		if pane := st.State().Snapshot.FindPane(paneID); pane != nil && pane.TabID != "" {
			a.hdsSetTabGroup(host, pane.TabID, &gCopy)
		}
	}
}

func (a *App) hdsRenameGroup(host, groupID, name string) {
	if host == "" || groupID == "" {
		return
	}
	clean, ok := herdr.CleanThreadGroup(groupID, name)
	if !ok {
		return
	}
	if st, _ := a.hdsGroupStore(host); st != nil {
		go func() {
			ctx, cancel := hdsPinCtx()
			defer cancel()
			if err := st.RenameGroup(ctx, clean.ID, clean.Name); err != nil {
				a.hdsFail("herdr.groups.renameFailed", "Couldn't rename group: {{error}}", err)
			}
		}()
		return
	}
	cur := a.hdsLocalGroups(host)
	next := make(map[string]herdr.ThreadGroup, len(cur))
	for k, v := range cur {
		if v.ID == clean.ID {
			v = clean
		}
		next[k] = v
	}
	a.hdsSaveLocalGroups(host, next)
}

func (a *App) hdsDissolveGroup(host, groupID string) {
	if host == "" || groupID == "" {
		return
	}
	if st, _ := a.hdsGroupStore(host); st != nil {
		go func() {
			ctx, cancel := hdsPinCtx()
			defer cancel()
			if err := st.DissolveGroup(ctx, groupID); err != nil {
				a.hdsFail("herdr.groups.dissolveFailed", "Couldn't dissolve group: {{error}}", err)
			}
		}()
		return
	}
	cur := a.hdsLocalGroups(host)
	next := make(map[string]herdr.ThreadGroup, len(cur))
	for k, v := range cur {
		if v.ID != groupID {
			next[k] = v
		}
	}
	a.hdsSaveLocalGroups(host, next)
}

func (a *App) hdsCollapsedMap(host string) map[string]bool {
	s := &a.hds
	if s.collapsedGroups == nil {
		s.collapsedGroups = map[string]map[string]bool{}
	}
	if m, ok := s.collapsedGroups[host]; ok {
		return m
	}
	m := map[string]bool{}
	var ids []string
	if artPrefGet(hdsCollapsedGroupsKey(host), &ids) {
		for _, id := range ids {
			if id != "" {
				m[id] = true
			}
		}
	}
	s.collapsedGroups[host] = m
	return m
}

func (a *App) hdsGroupCollapsed(host, groupID string) bool {
	if host == "" || groupID == "" {
		return false
	}
	return a.hdsCollapsedMap(host)[groupID]
}

func (a *App) hdsToggleGroupCollapsed(host, groupID string) {
	if host == "" || groupID == "" {
		return
	}
	m := a.hdsCollapsedMap(host)
	if m[groupID] {
		delete(m, groupID)
	} else {
		m[groupID] = true
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	artPrefSet(hdsCollapsedGroupsKey(host), ids)
}

// hdsListBlock is either one ungrouped unit (Group == nil) or a ThreadGroup
// with all its member units in this section coalesced at the first member's spot.
type hdsListBlock struct {
	Group *herdr.ThreadGroup
	Units []hdsUnit
}

// hdsGroupUnits coalesces units sharing a ThreadGroup ID at the position of
// the highest-ranked member in units while keeping ungrouped units untouched.
func hdsGroupUnits(units []hdsUnit, groups map[string]herdr.ThreadGroup) []hdsListBlock {
	if len(units) == 0 {
		return nil
	}
	// A block of one unit is a window on units (capped: never appended
	// into), not a copy of it.
	if len(groups) == 0 {
		out := make([]hdsListBlock, len(units))
		for i := range units {
			out[i] = hdsListBlock{Units: units[i : i+1 : i+1]}
		}
		return out
	}
	var out []hdsListBlock
	idx := map[string]int{}
	for i, u := range units {
		g, ok := groups[u.Lead.Tab.ID]
		if !ok || g.ID == "" {
			out = append(out, hdsListBlock{Units: units[i : i+1 : i+1]})
			continue
		}
		if pos, exists := idx[g.ID]; exists {
			out[pos].Units = append(out[pos].Units, u)
			continue
		}
		gCopy := g
		idx[g.ID] = len(out)
		out = append(out, hdsListBlock{Group: &gCopy, Units: []hdsUnit{u}})
	}
	return out
}

// hdsByTimeGrouped is hdsByTime with group cohesion: every member of a group
// lands together in the time bucket of the group's newest member.
func hdsByTimeGrouped(settled []herdr.Conversation, groups map[string]herdr.ThreadGroup, now time.Time) [hdsTCount][]herdr.Conversation {
	var out [hdsTCount][]herdr.Conversation
	for sec, units := range hdsByTimeGroupedUnits(hdsUnits(settled), groups, now) {
		if len(units) > 0 {
			out[sec] = hdsUnitsRows(units)
		}
	}
	return out
}

// hdsByTimeGroupedUnits is hdsByTimeGrouped of units (sorted in place).
func hdsByTimeGroupedUnits(units []hdsUnit, groups map[string]herdr.ThreadGroup, now time.Time) [hdsTCount][]hdsUnit {
	if len(groups) == 0 {
		return hdsByTimeUnits(units, now)
	}
	sort.SliceStable(units, func(i, j int) bool { return units[i].time() > units[j].time() })
	groupTime := map[string]int64{}
	for _, u := range units {
		if g, ok := groups[u.Lead.Tab.ID]; ok && g.ID != "" {
			if t := u.time(); t > groupTime[g.ID] {
				groupTime[g.ID] = t
			}
		}
	}
	var out [hdsTCount][]hdsUnit
	for _, u := range units {
		t := u.time()
		if g, ok := groups[u.Lead.Tab.ID]; ok && g.ID != "" {
			if gt := groupTime[g.ID]; gt > t {
				t = gt
			}
		}
		sec := hdsTimeSection(t, now)
		out[sec] = append(out[sec], u)
	}
	return out
}

// hdsEffectiveRowStatus is hdsRowStatus promoted to StatusWorking when a
// non-blocked, non-sleeping Herdr Lead pane has actively working children.
func hdsEffectiveRowStatus(cv herdr.Conversation, activeLeads map[string]bool) herdr.AgentStatus {
	st := hdsRowStatus(cv)
	if st != herdr.StatusBlocked && st != herdr.StatusWorking && cv.Pane.Agent != "" && !cv.Pane.Sleeping && activeLeads[cv.Pane.ID] {
		return herdr.StatusWorking
	}
	return st
}

// hdsGroupStatus returns the highest-urgency status across units in a group
// (Blocked > Working > unread Done > none).
func hdsGroupStatus(units []hdsUnit) herdr.AgentStatus {
	return hdsGroupStatusWithLeads(units, nil)
}

func hdsGroupStatusWithLeads(units []hdsUnit, activeLeads map[string]bool) herdr.AgentStatus {
	var best herdr.AgentStatus
	for _, u := range units {
		for _, cv := range u.rows() {
			st := hdsEffectiveRowStatus(cv, activeLeads)
			switch st {
			case herdr.StatusBlocked:
				return herdr.StatusBlocked
			case herdr.StatusWorking:
				best = herdr.StatusWorking
			case herdr.StatusDone:
				if best == "" {
					best = herdr.StatusDone
				}
			}
		}
	}
	return best
}

// hdsGroupWorkspaceSummary checks whether all units in a group share one
// workspace. When they differ (multi == true), each member row keeps its
// workspace subtitle; when homogeneous, the header can display it once.
func hdsGroupWorkspaceSummary(snap herdr.Snapshot, units []hdsUnit) (single *herdr.Workspace, multi bool) {
	firstID := ""
	for _, u := range units {
		wsID := u.Lead.Tab.WorkspaceID
		if wsID == "" {
			continue
		}
		if firstID == "" {
			firstID = wsID
			single = snap.FindWorkspace(wsID)
			continue
		}
		if single != nil && single.Has(wsID) {
			continue
		}
		if wsID != firstID {
			return single, true
		}
	}
	return single, false
}

// hdsUnitHasActive reports whether activeTab is u.Lead or any of u.Kids.
func hdsUnitHasActive(u hdsUnit, activeTab string) bool {
	if activeTab == "" {
		return false
	}
	if u.Lead.RowID() == activeTab {
		return true
	}
	for _, k := range u.Kids {
		if k.RowID() == activeTab {
			return true
		}
	}
	return false
}

// hdsRenderBlocks draws a list of grouped/ungrouped Herdr conversation blocks.
func (a *App) hdsRenderBlocks(c *ui.Context, p *theme.Palette, sel hdsSel, keyPrefix string, units []hdsUnit, showProject bool, activeTab string, now int64, dim bool, trackRowAt bool) {
	s := &a.hds
	snap := sel.State.Snapshot
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	blocks := hdsGroupUnits(units, a.hdsTabGroups(hostID))
	almaOwners := a.hdsAlmaLegionOwners(snap, hostID)
	var almaUnits map[string][]hdsUnit
	if len(almaOwners) > 0 {
		for _, blk := range blocks {
			if blk.Group != nil {
				continue
			}
			u := blk.Units[0]
			if tree := almaOwners[u.Lead.Tab.ID]; tree != nil {
				if almaUnits == nil {
					almaUnits = map[string][]hdsUnit{}
				}
				almaUnits[tree.LeadRef] = append(almaUnits[tree.LeadRef], u)
			}
		}
	}
	leads := a.hdsAlmaLeads(snap, hostID) // hds_lead_nest.go
	var leadUnits map[string][]hdsUnit
	if len(leads) > 0 {
		var plain []hdsUnit
		for _, blk := range blocks {
			if blk.Group == nil && almaOwners[blk.Units[0].Lead.Tab.ID] == nil {
				plain = append(plain, blk.Units[0])
			}
		}
		leadUnits = hdsLeadUnits(leads, plain)
	}
	emittedAlma := map[string]bool{}
	for _, blk := range blocks {
		blk := blk
		if blk.Group == nil {
			u := blk.Units[0]
			if tree := almaOwners[u.Lead.Tab.ID]; tree != nil && len(almaUnits[tree.LeadRef]) > 0 {
				if emittedAlma[tree.LeadRef] {
					continue
				}
				emittedAlma[tree.LeadRef] = true
				a.hdsRenderAlmaLegionBlock(c, p, sel, keyPrefix, tree, almaUnits[tree.LeadRef], showProject, activeTab, now, dim, trackRowAt)
				continue
			}
			if ld := leads[u.Lead.Tab.ID]; ld != nil && len(leadUnits[ld.id]) > 0 {
				if !emittedAlma[ld.tree.LeadRef] {
					emittedAlma[ld.tree.LeadRef] = true
					a.hdsRenderAlmaLeadBlock(c, p, sel, keyPrefix, ld, leadUnits[ld.id], leadUnits[ld.id], showProject, activeTab, now, dim, trackRowAt)
				}
				continue
			}
			id := u.Lead.RowID()
			space := ""
			if w := snap.FindWorkspace(u.Lead.Tab.WorkspaceID); w != nil {
				space = w.Title()
			}
			el := ui.Column(c.Key("row:" + id)).Shrink(0).Radius(7).Transition(hdsItem())
			if trackRowAt {
				if r := el.LayoutBounds(); r.H > 0 {
					s.rowAt[id] = r.Y
				}
			}
			if a.hdsCullUnit(el, keyPrefix, sel, &u, activeTab) { // hds_cull.go: out of sight
				continue
			}
			el.Children(func() {
				hdsUnitIn(c).Children(func() { a.hdsUnitRows(c, p, sel, u, space, showProject, activeTab, now, dim) })
			})
			continue
		}
		a.hdsRenderGroupBlock(c, p, sel, keyPrefix, blk, showProject, activeTab, now, dim, trackRowAt)
	}
}

// hdsRenderAlmaLegionBlock renders all Herdr member units belonging to an
// Alma-commanded Legion under one collapsible Commander row → Level-1 Agents →
// Level-2 Sub-sessions.
func (a *App) hdsRenderAlmaLegionBlock(c *ui.Context, p *theme.Palette, sel hdsSel, keyPrefix string, tree *lgNestTree, units []hdsUnit, showProject bool, activeTab string, now int64, dim bool, trackRowAt bool) {
	s := &a.hds
	snap := sel.State.Snapshot
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	var allRows []herdr.Conversation
	for _, u := range units {
		allRows = append(allRows, u.rows()...)
	}
	groups := a.hdsMatchLegionKids(tree, allRows, hostID, activeTab)
	if len(groups) == 0 {
		return
	}
	status := hdsGroupStatusWithLeads(units, a.hdsActiveHerdrLeads(hostID))
	cmdOpen := !a.lgFolded(tree.FoldKey, true)
	one := func(cv herdr.Conversation) ui.Element {
		muted := sel.State.MutedTabs[cv.Tab.ID] || (sel.State.Muted != nil && sel.State.Muted[cv.Tab.WorkspaceID])
		space := ""
		if w := snap.FindWorkspace(cv.Tab.WorkspaceID); w != nil {
			space = w.Title()
		}
		active := cv.RowID() == activeTab
		return a.hdsRowFoldable(c, p, sel, cv, space, showProject, active, muted, now, &hdsRowFold{hideMark: true}, dim)
	}
	el := ui.Column(c.Key(keyPrefix + ":lgalma:" + tree.LeadRef)).Shrink(0).Radius(7).Transition(hdsItem())
	if trackRowAt && len(units) > 0 {
		if r := el.LayoutBounds(); r.H > 0 {
			s.rowAt[units[0].Lead.RowID()] = r.Y
		}
	}
	el.Children(func() {
		head, toggled := a.hdsLegionAlmaCmdHeader(c, p, tree, cmdOpen, status, len(groups))
		if toggled {
			a.lgToggleFold(tree.FoldKey, true)
		}
		a.hdsRenderLegionGroups(c, p, head, groups, cmdOpen, activeTab, one)
	})
}

func (a *App) hdsRenderGroupBlock(c *ui.Context, p *theme.Palette, sel hdsSel, keyPrefix string, blk hdsListBlock, showProject bool, activeTab string, now int64, dim bool, trackRowAt bool) {
	s := &a.hds
	snap := sel.State.Snapshot
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	g := *blk.Group
	collapsed := a.hdsGroupCollapsed(hostID, g.ID)
	singleWS, multiWS := hdsGroupWorkspaceSummary(snap, blk.Units)
	memberShowProject := showProject && multiWS

	// Build visible members: all when expanded, or only the active chat when collapsed.
	visible := blk.Units
	if collapsed {
		visible = nil
		for _, u := range blk.Units {
			if hdsUnitHasActive(u, activeTab) {
				visible = append(visible, u)
			}
		}
	}

	gKey := keyPrefix + ":grp:" + g.ID
	ui.Column(c.Key(gKey)).Shrink(0).Margin(0, 0, 2, 0).Transition(hdsItem()).Children(func() {
		head := a.hdsGroupHeader(c, p, sel, gKey, g, blk.Units, singleWS, showProject && !multiWS, collapsed)
		above := float32(0)
		if head.Valid() {
			if h := head.LayoutBounds().H; h > 0 {
				above = max(0, h-20)
			}
		}
		renderMembers := func(list []hdsUnit) {
			for i, u := range list {
				u := u
				id := u.Lead.RowID()
				space := ""
				if w := snap.FindWorkspace(u.Lead.Tab.WorkspaceID); w != nil {
					space = w.Title()
				}
				topReach := float32(0)
				if i == 0 {
					topReach = above
				}
				last := i == len(list)-1
				el := ui.Column(c.Key("row:"+id)).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem())
				if trackRowAt {
					if r := el.LayoutBounds(); r.H > 0 {
						s.rowAt[id] = r.Y
					}
				}
				if a.hdsCullUnit(el, keyPrefix, sel, &u, activeTab) {
					continue
				}
				el.Children(func() {
					hdsKidLink(c, p, topReach, last)
					hdsUnitIn(c).Children(func() { a.hdsUnitRows(c, p, sel, u, space, memberShowProject, activeTab, now, dim) })
				})
			}
		}
		if collapsed {
			if len(visible) > 0 {
				renderMembers(visible)
			}
		} else {
			if hdsReveal(c, gKey+"-body", true, func(body ui.Element) {
				body.Children(func() { renderMembers(visible) })
			}) {
				s.folding = true
			}
		}
	})
}

func (a *App) hdsGroupHeader(c *ui.Context, p *theme.Palette, sel hdsSel, key string, g herdr.ThreadGroup, units []hdsUnit, singleWS *herdr.Workspace, showSingleWS, collapsed bool) ui.Element {
	s := &a.hds
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	menuOpen := s.ctxMenu != nil && s.ctxMenu.group != nil && s.ctxMenu.group.ID == g.ID

	b := ui.ButtonBase(c.Key(key+"-head")).FillWidth().Shrink(0).Height(w3Num(mgRowH, 30)).
		Radius(mgRowRadius).Padding(0, 8).Gap(6).AlignItems(ui.Center).Label(g.Name)
	hov := (b.Hovered() && s.ctxMenu == nil) || menuOpen
	if hov {
		b.Background(hdsPick(p.Muted.Alpha(0.65), p.Foreground.Alpha(0.05)))
	}
	fg := hdsPick(p.Foreground.Alpha(0.9), p.Foreground.Alpha(0.88))
	mutedFg := hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45))

	openMenu := func(mx, my float32) {
		gCopy := g
		tabs := make([]string, 0, len(units))
		for _, u := range units {
			tabs = append(tabs, u.Lead.Tab.ID)
		}
		var wsCopy *herdr.Workspace
		if singleWS != nil {
			w := *singleWS
			wsCopy = &w
		}
		a.hdsOpenCtx(&hdsCtxMenu{
			host:      hostID,
			group:     &gCopy,
			groupTabs: tabs,
			groupWS:   wsCopy,
			x:         mx,
			y:         my,
		})
	}

	moreClicked := false
	b.Children(func() {
		rot := float32(0)
		if collapsed {
			rot = -90
		}
		ic := ui.Icon(c.Key("chev"), hdsIChevronDown).Size(12, 12).Shrink(0).TextColor(mutedFg)
		if rot = ic.AnimateWith(hdsChevronKey{}, rot, 200*time.Millisecond, twEaseOut); rot != 0 {
			ic.Rotate(rot)
		}
		ui.Text(c, g.Name).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(fg).
			Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
		if showSingleWS && singleWS != nil && singleWS.Title() != "" {
			ui.Text(c, singleWS.Title()).FontSize(hdsSubFs()).LineHeight(1.4).TextColor(mutedFg.Alpha(0.75)).
				Shrink(1).MaxLines(1).Ellipsis("…")
		}
		if collapsed {
			switch st := hdsGroupStatusWithLeads(units, a.hdsActiveHerdrLeads(hostID)); st {
			case herdr.StatusBlocked:
				hdsStatusDot(c, p, herdr.StatusBlocked, key+"-st")
			case herdr.StatusWorking:
				hdsWorking(c, mutedFg, 11)
			case herdr.StatusDone:
				hdsStatusDot(c, p, herdr.StatusDone)
			}
		}
		if hov {
			mb := ui.ButtonBase(c.Key("more")).Size(20, 20).Radius(4).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).Label(i18n.T("herdr.groups.menu", "Group options"))
			if mb.Hovered() {
				mb.Background(p.Foreground.Alpha(0.08))
			}
			mb.Children(func() {
				ui.Icon(c, hdsIMoreHorizontal).Size(13, 13).TextColor(mutedFg)
			})
			if mb.Clicked() {
				moreClicked = true
				bb := mb.Bounds()
				openMenu(bb.X, bb.Y+bb.H+2)
			}
		} else {
			ui.Text(c, strconv.Itoa(len(units))).FontSize(hdsSubFs()).LineHeight(1.5).
				FontFeatures("tnum").TextColor(mutedFg).Shrink(0)
		}
	})
	if b.Clicked() && !moreClicked {
		a.hdsToggleGroupCollapsed(hostID, g.ID)
	}
	if b.RightClicked() {
		bb := b.Bounds()
		px, py, _ := b.PointerPosition()
		openMenu(bb.X+px, bb.Y+py)
	}
	return b
}

// hdsGroupCtxMenuItems renders the context menu for a ThreadGroup header.
func (a *App) hdsGroupCtxMenuItems(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, open bool) {
	s := &a.hds
	if m.group == nil || sel.Host == nil {
		return
	}
	g := *m.group
	hostID := sel.Host.ID
	if m.groupWS != nil && sel.Store != nil {
		if sbMenuItem(c, p, "grp-new", luFolderPlus, p.Foreground, i18n.T("herdr.groups.newChat", "New chat in group"), p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			a.hdncNewChatIn(sel, *m.groupWS, &g)
		}
	}
	if sbMenuItem(c, p, "grp-rename", hdsIPencil, p.Foreground, i18n.T("herdr.groups.rename", "Rename group…"), p.Foreground, nil).Clicked() && open {
		s.ctxMenu = nil
		a.hdsAsk(&hdsPending{kind: "renameGroup", group: g})
	}
	if len(m.groupTabs) > 0 {
		allPinned := true
		for _, tid := range m.groupTabs {
			if !a.hdsIsPinned(hostID, tid) {
				allPinned = false
				break
			}
		}
		icon, iconFg, lbl := sbIPin, p.Foreground, i18n.T("herdr.groups.pinGroup", "Pin group")
		if allPinned {
			icon, iconFg, lbl = sbIPinFill, p.Primary, i18n.T("herdr.groups.unpinGroup", "Unpin group")
		}
		if sbMenuItem(c, p, "grp-pin", icon, iconFg, lbl, p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			for _, tid := range m.groupTabs {
				a.hdsSetPinned(hostID, tid, !allPinned)
			}
		}
	}
	menuSeparator(c, p)
	if sbMenuItem(c, p, "grp-dissolve", luFolderMinus, p.Destructive, i18n.T("herdr.groups.ungroupAll", "Ungroup all"), p.Destructive, nil).Margin(0).Clicked() && open {
		s.ctxMenu = nil
		a.hdsDissolveGroup(hostID, g.ID)
	}
}

// hdsGroupSubmenu renders the "Group ›" submenu for a Herdr tab context menu.
func (a *App) hdsGroupSubmenu(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, x, y float32, open bool) ui.Element {
	s := &a.hds
	if m.tab == nil || sel.Host == nil {
		return ui.Element{}
	}
	hostID := sel.Host.ID
	cur, hasCur := a.hdsGroupOf(hostID, m.tab.ID)
	groups := a.hdsAllGroups(hostID)

	const sw = 196
	sp := ctxMenuPanel(c, "hds-ctx-sub-group", p, sw).Absolute().Left(x).Top(y)
	sp.Children(func() {
		for _, g := range groups {
			g := g
			on := hasCur && cur.ID == g.ID
			var tr func()
			if on {
				tr = func() { ui.Icon(c, luCheck).Size(14, 14).TextColor(p.Primary).Shrink(0) }
			}
			if sbMenuItem(c, p, "g-"+g.ID, luLayers, p.MutedForeground, g.Name, p.Foreground, tr).Clicked() && open {
				s.ctxMenu, s.ctxSubOpen = nil, ""
				gCopy := g
				a.hdsSetTabGroup(hostID, m.tab.ID, &gCopy)
			}
		}
		if len(groups) > 0 {
			menuSeparator(c, p)
		}
		if sbMenuItem(c, p, "g-new", luFolderPlus, p.Foreground, i18n.T("herdr.groups.newGroup", "New group…"), p.Foreground, nil).Clicked() && open {
			s.ctxMenu, s.ctxSubOpen = nil, ""
			a.hdsAsk(&hdsPending{kind: "newGroup", tab: *m.tab})
		}
		if hasCur {
			if sbMenuItem(c, p, "g-remove", luFolderMinus, p.Foreground, i18n.T("herdr.groups.removeFromGroup", "Remove from group"), p.Foreground, nil).Margin(0).Clicked() && open {
				s.ctxMenu, s.ctxSubOpen = nil, ""
				a.hdsSetTabGroup(hostID, m.tab.ID, nil)
			}
		}
	})
	return sp
}
