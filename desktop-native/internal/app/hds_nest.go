package app

// A tab's further agents (an agent that opened another in a split), and
// the tabs of a swarm's workers (Under: the coordinator's tab), are their
// lead's children: drawn indented under the lead's row and never as rows of
// their own beside it. The lead and its children are one unit: they are
// pinned, sectioned, sorted by time and dragged together. A unit is in
// Needs you when any agent in it asks, in Working when any works, and its
// time is its newest agent's. A child whose lead is not in the list (unread
// only, a search, a swarm whose coordinator closed) stands alone as a row
// of its own (X: Miaouqb5l: each sub-agent showed twice, once under its
// main chat and once beside it).

import (
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsKidIndent puts a child's mark under its lead's title.
const hdsKidIndent = 19

// hdsLegionLeafIndent & hdsLegionLeafLinkX place innermost Legion Level-2
// sub-sessions (which omit the redundant leading agent/chat-bubble icon)
// directly under their Level-1 parent agent's label text, with the tree
// hairline dropping from under Level-1's 13px agent mark (Discord: 毛丁):
//
//	Level-1 hdsLegionAgentRow (inside L1's hdsKidIndent wrapper):
//	  padding(8) + chev(11|12) + gap(8|7) = 27 → agentMark(13) at [27..40] (center 33.5)
//	  agentMark(13) + gap(8|7) → agent label at 48 (modern) / 47 (retro)
//	Level-2 leaf wrapper (PaddingStart = 40) + row Padding(0, 8):
//	  leaf title starts at 48 (strictly past Level-1's icon column [27..40]).
const (
	hdsLegionLeafIndent = 40
	hdsLegionLeafLinkX  = 27 + 13.0/2 // 33.5: center of Level-1's 13px agent mark
)

// A hairline ties each child to its lead, so the indent reads as nesting
// and not as a row out of line: it drops from under the lead's mark and
// bends into the child's (├ for a child with more below it, └ for the
// last).
const (
	hdsLinkX    = 8 + 11/2  // the lead's mark's middle: the row's padding, half the mark
	hdsLinkMark = 15 + 11/2 // how far below a row's top its mark ends
	hdsLinkGap  = 3         // the room left either side of a mark
)

// hdsTreeLink draws one child's tree connector at linkX bending into a row
// indented by indent (with 8px inner padding).
func hdsTreeLink(c *ui.Context, p *theme.Palette, linkX, indent, above float32, last bool) {
	ink := p.Foreground.Alpha(0.16)
	mid := w3Num(mgRowH, 32) / 2 // the child's mark/title middle
	w := indent + 8 - linkX - hdsLinkGap
	if last { // └: down from above and round into the row
		ui.Box(c.Key("link")).Absolute().Left(linkX).Top(-above).Height(above+mid+.5).Width(w).
			BorderWidth(0, 0, 1, 1).BorderColor(ink).Radius(0, 0, 0, 6).PassThrough()
		return
	}
	// ├: the trunk runs straight on to the next child, a branch off it to
	// this one (one line each, so no stretch of it is drawn twice, darker).
	ui.Box(c.Key("link-on")).Absolute().Left(linkX).Top(-above).Bottom(0).Width(1).Background(ink).PassThrough()
	ui.Box(c.Key("link")).Absolute().Left(linkX + 1).Top(mid - .5).Height(1).Width(w - 1).Background(ink).PassThrough()
}

// hdsKidLink draws a child's piece of the line, inside its indented
// wrapper. above is how far it reaches up past the wrapper's top: under
// the first child, to just below the lead's mark; under the rest, none (the
// one above carried it down).
func hdsKidLink(c *ui.Context, p *theme.Palette, above float32, last bool) {
	hdsTreeLink(c, p, hdsLinkX, hdsKidIndent, above, last)
}

// hdsLegionLeafLink draws the Level-2 Legion sub-session connector dropping
// straight from under Level-1's agent icon into the indented Level-2 text.
func hdsLegionLeafLink(c *ui.Context, p *theme.Palette, above float32, last bool) {
	hdsTreeLink(c, p, hdsLegionLeafLinkX, hdsLegionLeafIndent, above, last)
}

// hdsLinkAbove is how far the first child's line reaches up into its
// lead's row: from the row's bottom to just under its mark.
func hdsLinkAbove(lead ui.Element) float32 {
	h := float32(0)
	if lead.Valid() {
		h = lead.LayoutBounds().H // last frame's
	}
	if h <= 0 {
		h = w3Num(mgRowH, 32)
	}
	return max(0, h-hdsLinkMark-hdsLinkGap)
}

// hdsUnit is a row of the list and the further agents nested under it.
type hdsUnit struct {
	Lead herdr.Conversation
	Kids []herdr.Conversation
}

// rows is the unit flat: the lead, then its children.
func (u hdsUnit) rows() []herdr.Conversation {
	return append([]herdr.Conversation{u.Lead}, u.Kids...)
}

// appendRows is append(dst, u.rows()...) without the unit's own slice.
func (u *hdsUnit) appendRows(dst []herdr.Conversation) []herdr.Conversation {
	return append(append(dst, u.Lead), u.Kids...)
}

// hdsUnitsRows is the units flat, in their order (what hdsUnits of it
// gives back: the same units).
func hdsUnitsRows(units []hdsUnit) []herdr.Conversation {
	n := 0
	for i := range units {
		n += 1 + len(units[i].Kids)
	}
	out := make([]herdr.Conversation, 0, n)
	for i := range units {
		out = units[i].appendRows(out)
	}
	return out
}

// hdsInUnitOrder reports whether rows are the units flat, as hdsUnitsRows
// would give them back.
func hdsInUnitOrder(units []hdsUnit, rows []herdr.Conversation) bool {
	k := 0
	is := func(cv *herdr.Conversation) bool {
		if k == len(rows) {
			return false
		}
		at := &rows[k]
		k++
		return cv.Key == at.Key && cv.Pane.ID == at.Pane.ID && cv.Tab.ID == at.Tab.ID
	}
	for i := range units {
		if !is(&units[i].Lead) {
			return false
		}
		for j := range units[i].Kids {
			if !is(&units[i].Kids[j]) {
				return false
			}
		}
	}
	return k == len(rows)
}

// time is when the unit's newest agent last moved.
func (u hdsUnit) time() int64 {
	t := u.Lead.Time
	for _, k := range u.Kids {
		t = max(t, k.Time)
	}
	return t
}

// hdsIsLead reports whether cv is its tab's lead pane.
func hdsIsLead(cv herdr.Conversation) bool { return cv.RowID() == cv.Tab.ID }

// hdsHomes is the tab each row of rows is listed under: the tab it is
// Under (followed up, a worker's coordinator's) while that tab's lead is
// in rows, else its own.
func hdsHomes(rows []herdr.Conversation) func(herdr.Conversation) string {
	var under map[string]string
	for i := range rows {
		cv := &rows[i]
		if cv.Under != "" && cv.Under != cv.Tab.ID {
			if under == nil {
				under = map[string]string{}
			}
			under[cv.Tab.ID] = cv.Under
		}
	}
	if under == nil { // nothing listed under another tab: each its own
		return hdsOwnTab
	}
	led := make(map[string]bool, len(rows))
	for i := range rows {
		if hdsIsLead(rows[i]) {
			led[rows[i].Tab.ID] = true
		}
	}
	return func(cv herdr.Conversation) string {
		t := cv.Tab.ID
		for range 8 { // a coordinator that is another swarm's worker; no loops
			u := under[t]
			if u == "" || !led[u] {
				break
			}
			t = u
		}
		return t
	}
}

func hdsOwnTab(cv herdr.Conversation) string { return cv.Tab.ID }

// hdsUnits groups rows into units, in the order of their leads: a row goes
// under the lead of the tab it is listed under (hdsHomes) when that lead is
// in rows, and is a unit of its own where it stands otherwise.
func hdsUnits(rows []herdr.Conversation) []hdsUnit {
	if len(rows) == 0 {
		return nil
	}
	return hdsUnitsInto(make([]hdsUnit, 0, len(rows)), rows)
}

// hdsUnitsScratch is what hdsUnits works in and keeps nothing of: one in
// a pool, as the list groups its rows several times a build.
type hdsUnitsScratch struct {
	homes  []string
	placed []bool
	led    map[string]bool
	at     map[string]int
}

var hdsUnitsScratchPool = sync.Pool{New: func() any {
	return &hdsUnitsScratch{led: map[string]bool{}, at: map[string]int{}}
}}

// hdsUnitsInto is hdsUnits in dst's room (dst[:0]; what was there is
// written over).
func hdsUnitsInto(dst []hdsUnit, rows []herdr.Conversation) []hdsUnit {
	units := dst[:0]
	if len(rows) == 0 {
		return units
	}
	units = slices.Grow(units, len(rows))
	sc := hdsUnitsScratchPool.Get().(*hdsUnitsScratch)
	defer func() {
		clear(sc.homes)
		clear(sc.led)
		clear(sc.at)
		hdsUnitsScratchPool.Put(sc)
	}()
	home := hdsHomes(rows)
	homes := slices.Grow(sc.homes[:0], len(rows))[:len(rows)]
	placed := slices.Grow(sc.placed[:0], len(rows))[:len(rows)]
	clear(placed)
	sc.homes, sc.placed = homes, placed
	led, at := sc.led, sc.at
	for i := range rows {
		homes[i] = home(rows[i])
		if hdsIsLead(rows[i]) && homes[i] == rows[i].Tab.ID {
			led[rows[i].Tab.ID] = true
		}
	}
	for i := range rows {
		cv := &rows[i]
		h := homes[i]
		switch {
		case hdsIsLead(*cv) && h == cv.Tab.ID:
			placed[i] = true
			if _, ok := at[h]; ok {
				continue // one lead a tab
			}
			at[h] = len(units)
			units = append(units, hdsUnit{Lead: *cv})
		case !led[h]:
			placed[i] = true
			units = append(units, hdsUnit{Lead: *cv})
		}
	}
	for i := range rows {
		if placed[i] {
			continue
		}
		if j, ok := at[homes[i]]; ok {
			units[j].Kids = append(units[j].Kids, rows[i])
		} else {
			units = append(units, hdsUnit{Lead: rows[i]}) // never: a loop of Unders
		}
	}
	return units
}

// hdsUnitsTemp is units to read while a function runs and give back with
// hdsUnitsDone (a unit's Kids are its own and may be kept).
var hdsUnitsTempPool sync.Pool

func hdsUnitsTemp(rows []herdr.Conversation) *[]hdsUnit {
	buf, _ := hdsUnitsTempPool.Get().(*[]hdsUnit)
	if buf == nil {
		buf = new([]hdsUnit)
	}
	*buf = hdsUnitsInto(*buf, rows)
	return buf
}

func hdsUnitsDone(buf *[]hdsUnit) {
	clear(*buf)
	*buf = (*buf)[:0]
	hdsUnitsTempPool.Put(buf)
}

// hdsTabsOf is the rows of every unit one of some is in: the units of what
// waits on you, whole, for Needs you.
func hdsTabsOf(rows, some []herdr.Conversation) []herdr.Conversation {
	if len(some) == 0 {
		return nil
	}
	home := hdsHomes(rows)
	homes := make(map[string]bool, len(some))
	for _, cv := range some {
		homes[home(cv)] = true
	}
	var out []herdr.Conversation
	for _, cv := range rows {
		if homes[home(cv)] {
			out = append(out, cv)
		}
	}
	return out
}

// hdsKidDone is whether a child is an agent another started (a swarm's
// worker, a lead's thread, a helper `hc run --bg` started) that has
// finished: not at work, not asking, and not the chat on screen. Finished
// ones fold under one row beneath their lead (hdsKidFold), so a lead that
// started many does not fill the list with them (X: C2hhh1992761). Nothing
// is closed or archived: the tab stays, the lead can still send it more
// (postmortem/356), and it unfolds by itself when it works again.
func hdsKidDone(cv herdr.Conversation, activeTab string) bool {
	if cv.Under == "" && cv.Pane.Parent == "" {
		return false // an agent a person opened beside another
	}
	if cv.RowID() == activeTab {
		return false
	}
	switch cv.Pane.AgentStatus {
	case herdr.StatusWorking, herdr.StatusBlocked:
		return false
	}
	return true
}

// hdsKidFoldMin: fewer finished children than this stay rows of their own,
// as one fold row in place of one row would save nothing.
const hdsKidFoldMin = 2

// hdsKidsShown is the children drawn as rows, and how many finished ones
// fold under the lead (0 when none do). open: the fold is open.
func hdsKidsShown(kids []herdr.Conversation, activeTab string, open bool) (shown []herdr.Conversation, folded int) {
	for _, k := range kids {
		if hdsKidDone(k, activeTab) {
			folded++
		}
	}
	if folded < hdsKidFoldMin {
		return kids, 0
	}
	if open {
		return kids, folded
	}
	for _, k := range kids {
		if !hdsKidDone(k, activeTab) {
			shown = append(shown, k)
		}
	}
	return shown, folded
}

// hdsKidPinnedWhenParentFolded reports whether a child stays surfaced even
// while its parent row is manually collapsed: the open chat, or an agent
// waiting on user input (StatusBlocked).
func hdsKidPinnedWhenParentFolded(cv herdr.Conversation, activeTab string) bool {
	if activeTab != "" && cv.RowID() == activeTab {
		return true
	}
	return cv.Pane.AgentStatus == herdr.StatusBlocked
}

// hdsKidsShownWithParentFold extends hdsKidsShown with manual parent collapse.
// When parentFolded is true, every child except activeTab / StatusBlocked is
// hidden (including working children and the finished fold row), and
// parentHidden reports how many children are tucked under the parent.
func hdsKidsShownWithParentFold(kids []herdr.Conversation, activeTab string, finishedOpen, parentFolded bool) (shown []herdr.Conversation, finishedFolded, parentHidden int) {
	if !parentFolded {
		shown, finishedFolded = hdsKidsShown(kids, activeTab, finishedOpen)
		return shown, finishedFolded, 0
	}
	for _, k := range kids {
		if hdsKidPinnedWhenParentFolded(k, activeTab) {
			shown = append(shown, k)
		}
	}
	return shown, 0, len(kids) - len(shown)
}

func hdsFoldedParentsKey(host string) string {
	if host == "" {
		host = herdr.LocalHostID
	}
	return "alma.herdr.foldedParents." + host
}

func (a *App) hdsFoldedParentsMap(host string) map[string]bool {
	if host == "" {
		host = herdr.LocalHostID
	}
	s := &a.hds
	if s.foldedParents == nil {
		s.foldedParents = map[string]map[string]bool{}
	}
	if m, ok := s.foldedParents[host]; ok {
		return m
	}
	m := map[string]bool{}
	var ids []string
	if artPrefGet(hdsFoldedParentsKey(host), &ids) {
		for _, id := range ids {
			if id != "" {
				m[id] = true
			}
		}
	}
	s.foldedParents[host] = m
	return m
}

func (a *App) hdsParentFolded(host, parentID string) bool {
	if parentID == "" {
		return false
	}
	return a.hdsFoldedParentsMap(host)[parentID]
}

func (a *App) hdsToggleParentFolded(host, parentID string) {
	if parentID == "" {
		return
	}
	if host == "" {
		host = herdr.LocalHostID
	}
	m := a.hdsFoldedParentsMap(host)
	if m[parentID] {
		delete(m, parentID)
	} else {
		m[parentID] = true
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	artPrefSet(hdsFoldedParentsKey(host), ids)
}

func (a *App) hdsParentRowFold(host, parentID string, folded bool, hidden int) *hdsRowFold {
	tip := i18n.T("legion.nest.hideSessions", "Hide sub-sessions")
	if folded {
		tip = i18n.T("legion.nest.showSessions", "Show sub-sessions")
	}
	return &hdsRowFold{
		open:     !folded,
		trailing: true,
		count:    hidden,
		tip:      tip,
		onClick:  func() { a.hdsToggleParentFolded(host, parentID) },
	}
}

// hdsUnitTreeShown is what a unit of two levels shows under its lead: the
// children, those under each, and how many rows that makes.
func (a *App) hdsUnitTreeShown(topKids []herdr.Conversation, subByParent map[string][]herdr.Conversation, parentFolded bool, activeTab string) (top []herdr.Conversation, subs map[string][]herdr.Conversation, rows int) {
	subs = map[string][]herdr.Conversation{}
	for _, k := range topKids {
		var shown []herdr.Conversation
		if under := subByParent[k.RowID()]; len(under) > 0 {
			open := !parentFolded && !a.lgFolded("hdsub:"+k.RowID(), false)
			for _, sub := range under {
				if open || hdsKidPinnedWhenParentFolded(sub, activeTab) {
					shown = append(shown, sub)
				}
			}
		}
		if !parentFolded || hdsKidPinnedWhenParentFolded(k, activeTab) || len(shown) > 0 {
			top = append(top, k)
			subs[k.RowID()] = shown
			rows += 1 + len(shown)
		}
	}
	return top, subs, rows
}

// hdsUnitShown is the rows hdsUnitRows draws for u, top to bottom, but for
// a Legion's commander.
func (a *App) hdsUnitShown(host string, u *hdsUnit, activeTab string) []herdr.Conversation {
	if len(u.Kids) == 0 {
		return []herdr.Conversation{u.Lead}
	}
	lead := u.Lead.RowID()
	folded := a.hdsParentFolded(host, lead)
	if topKids, subByParent := hdsUnitDirectTree(*u); len(subByParent) > 0 {
		out := []herdr.Conversation{u.Lead}
		top, subs, _ := a.hdsUnitTreeShown(topKids, subByParent, folded, activeTab)
		for _, k := range top {
			out = append(append(out, k), subs[k.RowID()]...)
		}
		return out
	}
	shown, _, _ := hdsKidsShownWithParentFold(u.Kids, activeTab, a.hds.kidsOpen[lead], folded)
	return append([]herdr.Conversation{u.Lead}, shown...)
}

// hdsUnitRows draws a unit: its lead's row, then each child's, indented,
// and the finished children folded into one row under them.
// dim fades the rows neither open nor hovered (Working). It gives the
// lead's row.
func (a *App) hdsUnitRows(c *ui.Context, p *theme.Palette, sel hdsSel, u hdsUnit, space string, showProject bool, activeTab string, now int64, dim bool) ui.Element {
	muted := sel.State.MutedTabs[u.Lead.Tab.ID] || (sel.State.Muted != nil && sel.State.Muted[u.Lead.Tab.WorkspaceID])
	hostID := herdr.LocalHostID
	if sel.Host != nil && sel.Host.ID != "" {
		hostID = sel.Host.ID
	}
	oneFold := func(cv herdr.Conversation, fold *hdsRowFold) ui.Element {
		active := cv.RowID() == activeTab
		return a.hdsRowFoldable(c, p, sel, cv, space, showProject, active, muted, now, fold, dim)
	}
	one := func(cv herdr.Conversation) ui.Element { return oneFold(cv, nil) }

	// 2-level Legion folding for a Herdr commander: Commander → Member Agents → Sub-sessions.
	if sel.Host != nil && u.Lead.Pane.ID != "" {
		leadRef := leadHerdrRef(sel.Host.ID, sel.Host.ID != herdr.LocalHostID, u.Lead.Pane.ID)
		if tree := a.lgNestTreeFor(leadRef, nil); tree != nil {
			if groups := a.hdsMatchLegionKids(tree, u.Kids, sel.Host.ID, activeTab); len(groups) > 0 {
				cmdOpen := !a.lgFolded(tree.FoldKey, true)
				tip := i18n.T("legion.nest.showAgents", "Show squad agents")
				if cmdOpen {
					tip = i18n.T("legion.nest.hideAgents", "Hide squad agents")
				}
				lead := oneFold(u.Lead, &hdsRowFold{
					open:    cmdOpen,
					tip:     tip,
					onClick: func() { a.lgToggleFold(tree.FoldKey, true) },
				})
				oneLeaf := func(cv herdr.Conversation) ui.Element {
					return oneFold(cv, &hdsRowFold{hideMark: true})
				}
				a.hdsRenderLegionGroups(c, p, lead, groups, cmdOpen, activeTab, oneLeaf)
				return lead
			}
		}
	}

	foldKey := u.Lead.RowID()
	parentFolded := len(u.Kids) > 0 && a.hdsParentFolded(hostID, foldKey)

	// Multi-level non-Legion Herdr tree (c → w → h): preserve depth 2 with fold on c and w.
	if topKids, subByParent := hdsUnitDirectTree(u); len(subByParent) > 0 {
		visTop, visSubByParent, visCount := a.hdsUnitTreeShown(topKids, subByParent, parentFolded, activeTab)
		hidden := max(0, len(u.Kids)-visCount)
		lead := oneFold(u.Lead, a.hdsParentRowFold(hostID, foldKey, parentFolded, hidden))
		for i, k := range visTop {
			k := k
			above := float32(0)
			if i == 0 {
				above = hdsLinkAbove(lead)
			}
			last := i == len(visTop)-1
			subs := subByParent[k.RowID()]
			visSubs := visSubByParent[k.RowID()]
			ui.Column(c.Key("kid:"+k.RowID())).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem()).Children(func() {
				hdsKidLink(c, p, above, last)
				if len(subs) == 0 {
					one(k)
					return
				}
				subKey := "hdsub:" + k.RowID()
				subOpen := !a.lgFolded(subKey, false)
				tip := i18n.T("legion.nest.showSessions", "Show sub-sessions")
				if subOpen {
					tip = i18n.T("legion.nest.hideSessions", "Hide sub-sessions")
				}
				parentEl := oneFold(k, &hdsRowFold{
					open:    subOpen,
					tip:     tip,
					onClick: func() { a.lgToggleFold(subKey, false) },
				})
				for j, sub := range visSubs {
					sub := sub
					subAbove := float32(0)
					if j == 0 {
						subAbove = hdsLinkAbove(parentEl)
					}
					ui.Column(c.Key("sub:"+sub.RowID())).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem()).Children(func() {
						hdsKidLink(c, p, subAbove, j == len(visSubs)-1)
						one(sub)
					})
				}
			})
		}
		return lead
	}

	if len(u.Kids) == 0 {
		return one(u.Lead)
	}
	open := a.hds.kidsOpen[foldKey]
	kids, folded, hidden := hdsKidsShownWithParentFold(u.Kids, activeTab, open, parentFolded)
	lead := oneFold(u.Lead, a.hdsParentRowFold(hostID, foldKey, parentFolded, hidden))
	n := len(kids)
	if folded > 0 {
		n++ // the fold row is the last
	}
	for i, k := range kids {
		k := k
		above := float32(0)
		if i == 0 {
			above = hdsLinkAbove(lead)
		}
		last := i == n-1
		ui.Column(c.Key("kid:"+k.RowID())).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem()).Children(func() {
			hdsKidLink(c, p, above, last)
			one(k)
		})
	}
	if folded > 0 {
		above := float32(0)
		if len(kids) == 0 {
			above = hdsLinkAbove(lead)
		}
		ui.Column(c.Key("kid-fold:"+foldKey)).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem()).Children(func() {
			hdsKidLink(c, p, above, true)
			if a.hdsKidFold(c, p, folded, open) {
				if a.hds.kidsOpen == nil {
					a.hds.kidsOpen = map[string]bool{}
				}
				if open {
					delete(a.hds.kidsOpen, foldKey)
				} else {
					a.hds.kidsOpen[foldKey] = true
				}
			}
		})
	}
	return lead
}

// hdsRenderLegionGroups renders Level-1 Legion member agents and their Level-2
// sub-sessions (both Herdr panes and Alma threads) under leadEl.
func (a *App) hdsRenderLegionGroups(c *ui.Context, p *theme.Palette, leadEl ui.Element, groups []hdsLegionGroup, cmdOpen bool, activeTab string, one func(herdr.Conversation) ui.Element) {
	var vis []hdsLegionGroup
	for _, g := range groups {
		if cmdOpen || g.Active || g.Status == herdr.StatusBlocked {
			vis = append(vis, g)
		}
	}
	for i, g := range vis {
		g := g
		above := float32(0)
		if i == 0 {
			above = hdsLinkAbove(leadEl)
		}
		last := i == len(vis)-1
		ui.Column(c.Key("lgag:"+g.Agent.Key)).Shrink(0).Padding(0, 0, 0, hdsKidIndent).Transition(hdsItem()).Children(func() {
			hdsKidLink(c, p, above, last)
			agOpen := !a.lgFolded(g.Agent.Key, true)
			if a.hdsLegionAgentRow(c, p, g.Agent, agOpen, len(g.Panes)+len(g.Almas), g.Status) {
				a.lgToggleFold(g.Agent.Key, true)
			}
			var visPanes []herdr.Conversation
			for _, cv := range g.Panes {
				if agOpen || (activeTab != "" && cv.RowID() == activeTab) || hdsRowStatus(cv) == herdr.StatusBlocked {
					visPanes = append(visPanes, cv)
				}
			}
			var visAlmas []lgNestSession
			for _, s := range g.Almas {
				if agOpen || (a.current != "" && s.ThreadID == a.current) || s.State == "needs_you" {
					visAlmas = append(visAlmas, s)
				}
			}
			total := len(visPanes) + len(visAlmas)
			idx := 0
			for _, cv := range visPanes {
				cv := cv
				subAbove := float32(0)
				if idx == 0 {
					subAbove = 5.5
				}
				isLast := idx == total-1
				idx++
				ui.Column(c.Key("lgsess:"+cv.RowID())).Shrink(0).Padding(0, 0, 0, hdsLegionLeafIndent).Transition(hdsItem()).Children(func() {
					hdsLegionLeafLink(c, p, subAbove, isLast)
					one(cv)
				})
			}
			for _, s := range visAlmas {
				s := s
				subAbove := float32(0)
				if idx == 0 {
					subAbove = 5.5
				}
				isLast := idx == total-1
				idx++
				ui.Column(c.Key("lgsess:"+s.Ref)).Shrink(0).Padding(0, 0, 0, hdsLegionLeafIndent).Transition(hdsItem()).Children(func() {
					hdsLegionLeafLink(c, p, subAbove, isLast)
					a.hdsLegionAlmaRow(c, p, s)
				})
			}
		})
	}
}

// hdsKidFold is the row the finished children fold into: "N finished",
// and a chevron that turns as it opens. It reports a click.
func (a *App) hdsKidFold(c *ui.Context, p *theme.Palette, n int, open bool) bool {
	label := i18n.T("herdr.kids.finished", "{{count}} finished", "count", strconv.Itoa(n))
	b := ui.ButtonBase(c.Key("btn")).FillWidth().Shrink(0).Gap(w3Num(9, 8)).Radius(mgRowRadius).Padding(0, 8).
		Height(w3Num(mgRowH, 32)).AlignItems(ui.Center).Label(label)
	hov := b.Hovered() && a.hds.ctxMenu == nil
	fg := hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45))
	if hov {
		fg = hdsPick(mgCtlFg(p), p.Foreground.Alpha(0.7))
	}
	fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
	b.Children(func() {
		rot := float32(-90)
		if open {
			rot = 0
		}
		sz := w3Num(11, 12)
		ic := ui.Icon(c.Key("chev"), hdsIChevronDown).Size(sz, sz).Shrink(0).TextColor(fg)
		if rot = ic.AnimateWith(hdsChevronKey{}, rot, 200*time.Millisecond, twEaseOut); rot != 0 {
			ic.Rotate(rot)
		}
		ui.Text(c, label).FontSize(hdsSubFs()).LineHeight(17.0 / 11.5).FontFeatures("tnum").TextColor(fg).Grow(1).MaxLines(1)
	})
	return b.Clicked()
}
