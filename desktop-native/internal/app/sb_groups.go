package app

// Thread groups for Alma's Chats sidebar (Simple, Project, and GTD menus):
// threads whose metadata.threadGroup = {id, name} share an id coalesce under
// one collapsible heading with chevron, count, busy/unread badge, tree
// hairlines (├ / └), context menu, and drag-and-drop drop targets.

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const sbCollapsedGroupsPref = "alma.sidebar.collapsedGroups"

// sbThreadGroup is stored in chat_threads.metadata.threadGroup.
type sbThreadGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type sbGroupMenuState struct {
	group   sbThreadGroup
	members []string
	wsID    string
	x, y    float32
}

type sbGroupDialogState struct {
	kind     string // "new" or "rename"
	ids      []string
	group    sbThreadGroup
	text     string
	err      string
	selected bool
}

// sbSimpleItem is one virtualized entry in Simple sidebar's threadList.
type sbSimpleItem struct {
	key     string
	isGroup bool
	group   sbThreadGroup
	members []int // indices into a.sb.mo.shown (same index space as a.sbThread)
	wsID    string
	rowIdx  int  // when !isGroup && lgKind == lgFlatThread: index into a.sbThread
	inGroup bool // indented under a group header
	tgFirst bool
	tgLast  bool
	lgKind     lgFlatKind // lgFlatCmd / lgFlatAgent / lgFlatHerdr for 2-level Legion rows
	lgDepth    int
	lgTree     *lgNestTree
	lgAgent    *lgNestAgent
	lgSess     *lgNestSession
	lgIsLeaf   bool
	lgLeafInfo lgLeafInfo
}

// sbGroupOf returns t's validated thread group, or nil when ungrouped.
func sbGroupOf(t *api.Thread) *sbThreadGroup {
	if t == nil {
		return nil
	}
	raw := sbThreadMeta(t).ThreadGroup
	if raw == nil {
		return nil
	}
	clean, ok := herdr.CleanThreadGroup(raw.ID, raw.Name)
	if !ok {
		return nil
	}
	return &sbThreadGroup{ID: clean.ID, Name: clean.Name}
}

// sbAllThreadGroups lists every distinct group across loaded threads, sorted
// by name then ID.
func (a *App) sbAllThreadGroups() []sbThreadGroup {
	seen := map[string]sbThreadGroup{}
	for i := range a.threads {
		if g := sbGroupOf(&a.threads[i]); g != nil {
			seen[g.ID] = *g
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]sbThreadGroup, 0, len(seen))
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

func (a *App) sbCollapsedGroupsMap() map[string]bool {
	s := &a.sb
	if s.collapsedGroups != nil {
		return s.collapsedGroups
	}
	m := map[string]bool{}
	var ids []string
	if artPrefGet(sbCollapsedGroupsPref, &ids) {
		for _, id := range ids {
			if id != "" {
				m[id] = true
			}
		}
	}
	s.collapsedGroups = m
	return m
}

func (a *App) sbGroupCollapsed(id string) bool {
	if id == "" {
		return false
	}
	return a.sbCollapsedGroupsMap()[id]
}

func (a *App) sbToggleGroupCollapsed(id string) {
	if id == "" {
		return
	}
	m := a.sbCollapsedGroupsMap()
	if m[id] {
		delete(m, id)
	} else {
		m[id] = true
	}
	ids := make([]string, 0, len(m))
	for gid := range m {
		ids = append(ids, gid)
	}
	sort.Strings(ids)
	artPrefSet(sbCollapsedGroupsPref, ids)
	a.sb.proj.rev++
}

// sbSetThreadGroup assigns ids to g (or clears their group when g == nil).
func (a *App) sbSetThreadGroup(ids []string, g *sbThreadGroup) {
	var val any
	if g != nil {
		clean, ok := herdr.CleanThreadGroup(g.ID, g.Name)
		if !ok {
			return
		}
		val = map[string]any{"id": clean.ID, "name": clean.Name}
	}
	for _, id := range ids {
		if id != "" {
			a.sbPatchMeta(id, map[string]any{"threadGroup": val})
		}
	}
}

// sbRenameThreadGroup renames groupID on every thread that belongs to it.
func (a *App) sbRenameThreadGroup(groupID, name string) {
	clean, ok := herdr.CleanThreadGroup(groupID, name)
	if !ok {
		return
	}
	var ids []string
	for i := range a.threads {
		if g := sbGroupOf(&a.threads[i]); g != nil && g.ID == clean.ID {
			ids = append(ids, a.threads[i].ID)
		}
	}
	g := sbThreadGroup{ID: clean.ID, Name: clean.Name}
	a.sbSetThreadGroup(ids, &g)
}

// sbDissolveThreadGroup ungroups every thread belonging to groupID.
func (a *App) sbDissolveThreadGroup(groupID string) {
	if groupID == "" {
		return
	}
	a.sbSetThreadGroup(a.sbGroupIDs(groupID), nil)
}

// sbGroupIDs is every chat of a group, the ones its header doesn't list
// (archived, filtered out) too.
func (a *App) sbGroupIDs(groupID string) []string {
	var ids []string
	for i := range a.threads {
		if g := sbGroupOf(&a.threads[i]); g != nil && g.ID == groupID {
			ids = append(ids, a.threads[i].ID)
		}
	}
	return ids
}

// sbGroupBusy reports whether a chat of the group is mid-turn, when its
// folder can't change (mvBusy).
func (a *App) sbGroupBusy(groupID string) bool {
	return slices.ContainsFunc(a.sbGroupIDs(groupID), func(id string) bool { return a.generating[id] })
}

// sbGroupToProject asks for a folder, makes it a project with the group's
// name and moves the group's chats there. The project holds them together
// from then on, so the group goes; a chat that couldn't move stays in it.
func (a *App) sbGroupToProject(g sbThreadGroup) {
	if a.client == nil || a.sbGroupBusy(g.ID) {
		return
	}
	ux41Pick(a, "", func(path string) {
		go a.sbGroupToProjectAt(g, path)
	}, nil)
}

// sbGroupToProjectAt is sbGroupToProject with the folder picked, off the UI
// thread.
func (a *App) sbGroupToProjectAt(g sbThreadGroup, path string) {
	a.update(func() {
		ids := a.sbGroupIDs(g.ID)
		if len(ids) == 0 {
			return
		}
		go a.mvCreateAndMove(ids, path, g.Name, func(wsID string) {
			a.sbSetThreadGroup(slices.DeleteFunc(ids, func(id string) bool {
				t := a.threadByID(id)
				return t == nil || a.mvCurrent(t) != wsID
			}), nil)
		})
	})
}

// sbNewThreadInGroup creates a new Alma thread already belonging to g.
func (a *App) sbNewThreadInGroup(g sbThreadGroup, wsID string) {
	if a.sbGroupCollapsed(g.ID) {
		a.sbToggleGroupCollapsed(g.ID)
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		body := map[string]any{
			"title":       api.NewThreadTitle,
			"threadGroup": map[string]any{"id": g.ID, "name": g.Name},
		}
		if wsID != "" {
			body["workspaceId"] = wsID
		}
		t, err := c.CreateThread(a.ctx, body)
		a.update(func() {
			if err != nil {
				a.showError(i18n.T("errors.createChat", "Couldn't create chat: {{error}}", "error", err.Error()))
				return
			}
			a.mergeThreadMeta(*t)
			a.sbTouch()
			a.navigate(t.ID)
		})
	}()
}

// sbAnyInThreadGroup reports whether any thread in ids currently has a group.
func (a *App) sbAnyInThreadGroup(ids []string) bool {
	for _, id := range ids {
		if sbGroupOf(a.threadByID(id)) != nil {
			return true
		}
	}
	return false
}

// sbCommonWsID returns the shared WorkspaceID of member thread indices, or "" if mixed/none.
func (a *App) sbCommonWsID(rowIdxs []int) string {
	ws := ""
	for _, ri := range rowIdxs {
		t := a.sbThread(ri)
		if t == nil || t.WorkspaceID == nil || *t.WorkspaceID == "" {
			continue
		}
		if ws == "" {
			ws = *t.WorkspaceID
		} else if ws != *t.WorkspaceID {
			return ""
		}
	}
	return ws
}

// sbBuildSimpleItems coalesces grouped rows in Simple mode under collapsible
// group headers at each group's highest member position.
func (a *App) sbBuildSimpleItems(rows []int) []sbSimpleItem {
	return a.sbBuildSimpleFlatItems(a.sbExpandTree(rows, true, true))
}

func (a *App) sbBuildSimpleFlatItems(flat []lgFlatRow) []sbSimpleItem {
	return a.sbBuildSimpleFlatItemsTo(nil, flat)
}

// sbBuildSimpleFlatItemsTo is sbBuildSimpleFlatItems writing into dst's
// array when it is big enough (see sbExpandTreeTo).
func (a *App) sbBuildSimpleFlatItemsTo(dst []sbSimpleItem, flat []lgFlatRow) []sbSimpleItem {
	hasAny := false
	for _, fr := range flat {
		if fr.kind == lgFlatThread && sbGroupOf(a.sbThread(fr.rowIdx)) != nil {
			hasAny = true
			break
		}
	}
	makeItem := func(fr lgFlatRow) sbSimpleItem {
		switch fr.kind {
		case lgFlatCmd:
			return sbSimpleItem{key: "lgcmd:" + fr.tree.LeadRef, lgKind: lgFlatCmd, lgDepth: fr.depth, lgTree: fr.tree}
		case lgFlatAgent:
			return sbSimpleItem{key: "lgag:" + fr.agent.Key, lgKind: lgFlatAgent, lgDepth: fr.depth, lgTree: fr.tree, lgAgent: fr.agent}
		case lgFlatHerdr:
			return sbSimpleItem{key: "lgh:" + fr.session.Ref, lgKind: lgFlatHerdr, lgDepth: fr.depth, lgTree: fr.tree, lgAgent: fr.agent, lgSess: fr.session, lgIsLeaf: fr.isLeaf, lgLeafInfo: fr.leaf}
		default:
			k := strconv.Itoa(fr.rowIdx)
			if t := a.sbThread(fr.rowIdx); t != nil {
				k = t.ID
			}
			return sbSimpleItem{key: k, rowIdx: fr.rowIdx, lgDepth: fr.depth, lgIsLeaf: fr.isLeaf, lgLeafInfo: fr.leaf}
		}
	}
	if !hasAny {
		out := sbItemsGrow(dst, len(flat))[:len(flat)]
		for i, fr := range flat {
			out[i] = makeItem(fr)
		}
		return out
	}

	type blk struct {
		group   *sbThreadGroup
		members []int
		single  *lgFlatRow
	}
	var blocks []blk
	idx := map[string]int{}
	for i := range flat {
		fr := flat[i]
		if fr.kind != lgFlatThread || fr.isLeaf {
			frCopy := fr
			blocks = append(blocks, blk{single: &frCopy})
			continue
		}
		t := a.sbThread(fr.rowIdx)
		g := sbGroupOf(t)
		if g == nil {
			frCopy := fr
			blocks = append(blocks, blk{single: &frCopy})
			continue
		}
		if pos, ok := idx[g.ID]; ok {
			blocks[pos].members = append(blocks[pos].members, fr.rowIdx)
			continue
		}
		gCopy := *g
		idx[g.ID] = len(blocks)
		blocks = append(blocks, blk{group: &gCopy, members: []int{fr.rowIdx}})
	}

	out := sbItemsGrow(dst, len(flat)+len(idx))
	for _, b := range blocks {
		if b.group == nil {
			out = append(out, makeItem(*b.single))
			continue
		}
		g := *b.group
		out = append(out, sbSimpleItem{
			key:     "tg:" + g.ID,
			isGroup: true,
			group:   g,
			members: b.members,
			wsID:    a.sbCommonWsID(b.members),
		})
		collapsed := a.sbGroupCollapsed(g.ID)
		var shown []int
		if !collapsed {
			shown = b.members
		} else {
			for _, ri := range b.members {
				if t := a.sbThread(ri); t != nil && t.ID == a.current {
					shown = append(shown, ri)
					break
				}
			}
		}
		for i, ri := range shown {
			k := strconv.Itoa(ri)
			if t := a.sbThread(ri); t != nil {
				k = t.ID
			}
			out = append(out, sbSimpleItem{
				key:     k,
				rowIdx:  ri,
				inGroup: true,
				tgFirst: i == 0,
				tgLast:  i == len(shown)-1,
			})
		}
	}
	return out
}

// sbProjEmitGrouped emits a project's thread rows with any grouped threads
// coalesced under collapsible sub-group headers (sbPKThreadGroup).
func (a *App) sbProjEmitGrouped(items []sbProjItem, gi int, projID string, wsID string, list []int, recentN int, revealed bool, nrow func(ti, k int) sbProjItem) []sbProjItem {
	hasGroup := false
	for _, ti := range list {
		if sbGroupOf(a.sbThread(ti)) != nil {
			hasGroup = true
			break
		}
	}
	if !hasGroup {
		folds := len(list) > recentN
		if folds && !revealed {
			for k, ti := range list[:recentN] {
				items = append(items, nrow(ti, k))
			}
			pins := false
			for k, ti := range list {
				if k >= recentN && a.sbThread(ti).ID == a.current {
					items = append(items, nrow(ti, k))
					pins = true
					break
				}
			}
			n := len(list) - recentN
			if pins {
				n--
			}
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, projID}, kind: sbPKFold, g: gi, hidden: n})
			return items
		}
		for k, ti := range list {
			items = append(items, nrow(ti, k))
		}
		if folds {
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, projID}, kind: sbPKFold, g: gi, hidden: -1})
		}
		return items
	}

	type blk struct {
		group   *sbThreadGroup
		members []int
	}
	var blocks []blk
	idx := map[string]int{}
	for _, ti := range list {
		g := sbGroupOf(a.sbThread(ti))
		if g == nil {
			blocks = append(blocks, blk{members: []int{ti}})
			continue
		}
		if pos, ok := idx[g.ID]; ok {
			blocks[pos].members = append(blocks[pos].members, ti)
			continue
		}
		gCopy := *g
		idx[g.ID] = len(blocks)
		blocks = append(blocks, blk{group: &gCopy, members: []int{ti}})
	}

	emitBlock := func(b blk, k int) {
		if b.group == nil {
			items = append(items, nrow(b.members[0], k))
			return
		}
		g := *b.group
		gCopy := g
		items = append(items, sbProjItem{
			key:       sbProjItemKey{sbPKThreadGroup, projID + ":" + g.ID},
			kind:      sbPKThreadGroup,
			g:         gi,
			tg:        &gCopy,
			tgCount:   len(b.members),
			tgMembers: b.members,
		})
		collapsed := a.sbGroupCollapsed(g.ID)
		var shown []int
		if !collapsed {
			shown = b.members
		} else {
			for _, ti := range b.members {
				if t := a.sbThread(ti); t != nil && t.ID == a.current {
					shown = append(shown, ti)
					break
				}
			}
		}
		for j, ti := range shown {
			it := nrow(ti, k+j)
			it.inTG = true
			it.tgFirst = j == 0
			it.tgLast = j == len(shown)-1
			it.tg = &gCopy
			items = append(items, it)
		}
	}

	folds := len(blocks) > recentN
	if folds && !revealed {
		curEmitted := false
		for k, b := range blocks[:recentN] {
			emitBlock(b, k)
			for _, ti := range b.members {
				if t := a.sbThread(ti); t != nil && t.ID == a.current {
					curEmitted = true
				}
			}
		}
		hiddenThreads := 0
		for k := recentN; k < len(blocks); k++ {
			hasCur := false
			for _, ti := range blocks[k].members {
				if t := a.sbThread(ti); t != nil && t.ID == a.current {
					hasCur = true
					break
				}
			}
			if !curEmitted && hasCur {
				emitBlock(blocks[k], k)
				curEmitted = true
			} else {
				hiddenThreads += len(blocks[k].members)
			}
		}
		if hiddenThreads > 0 {
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, projID}, kind: sbPKFold, g: gi, hidden: hiddenThreads})
		}
		return items
	}
	for k, b := range blocks {
		emitBlock(b, k)
	}
	if folds {
		items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, projID}, kind: sbPKFold, g: gi, hidden: -1})
	}
	return items
}

// sbGroupDropTarget makes el accept a dragged sidebar thread into g.
func (a *App) sbGroupDropTarget(p *theme.Palette, el ui.Element, g sbThreadGroup) {
	changes := func(d cvSplitDrag) bool {
		if d.NewThread || d.ThreadID == "" {
			return false
		}
		cur := sbGroupOf(a.threadByID(d.ThreadID))
		return cur == nil || cur.ID != g.ID
	}
	if d, ok := ui.Drop[cvSplitDrag](el); ok && changes(d) {
		gCopy := g
		a.sbSetThreadGroup([]string{d.ThreadID}, &gCopy)
		return
	}
	if d, over := ui.DragOver[cvSplitDrag](el); over && changes(d) {
		el.Background(p.Primary.Alpha(0.12)).Border(1, p.Primary.Alpha(0.5))
	}
}

// sbPairDropTarget makes an ungrouped row of the Simple list take another
// chat dropped on it: the two start a group, named after the one that was
// already there until a better name is typed (X: @LockUrLep).
func (a *App) sbPairDropTarget(p *theme.Palette, row ui.Element, t *api.Thread) {
	if !a.sbPairs(t) {
		return
	}
	id := t.ID
	pairs := func(d cvSplitDrag) bool {
		return !d.NewThread && d.ThreadID != id && a.sbCanGroup(a.threadByID(d.ThreadID))
	}
	if d, ok := ui.Drop[cvSplitDrag](row); ok && pairs(d) {
		a.sbOpenGroupDialog("new", []string{id, d.ThreadID}, sbThreadGroup{})
		a.sb.groupDlg.text = herdr.CleanThreadGroupName(sbTitle(t))
		return
	}
	if d, over := ui.DragOver[cvSplitDrag](row); over && pairs(d) {
		row.Background(p.Primary.Alpha(0.12)).Border(1, p.Primary.Alpha(0.5))
	}
}

// sbCanGroup is whether t's menu offers Group: the personal chat and the
// scheduled ones stay out.
func (a *App) sbCanGroup(t *api.Thread) bool {
	return t != nil && !a.persThread(t.ID) && !sbIsCron(t)
}

// sbPairs is whether a chat dropped on t's row starts a group with it. A
// row in a group takes it into that group (sbGroupDropTarget), and one
// nested under a Lead or a Legion has its place from there.
func (a *App) sbPairs(t *api.Thread) bool {
	switch a.sidebarMode {
	case "project", "gtd", "smart":
		return false
	}
	if a.selectMode || !a.sbCanGroup(t) || sbGroupOf(t) != nil || a.leadNestDepth(t.ID) > 0 {
		return false
	}
	_, leaf := a.lgLeafOf(t.ID)
	return !leaf
}

// sbThreadGroupHeader renders the collapsible heading row for an Alma Thread Group.
func (a *App) sbThreadGroupHeader(c *ui.Context, p *theme.Palette, key string, g sbThreadGroup, memberIdxs []int, wsID string) {
	s := &a.sb
	collapsed := a.sbGroupCollapsed(g.ID)
	menuOpen := s.groupMenu != nil && s.groupMenu.group.ID == g.ID

	anyBusy, anyUnread := false, false
	memberIDs := make([]string, 0, len(memberIdxs))
	for _, ri := range memberIdxs {
		t := a.sbThread(ri)
		if t == nil {
			continue
		}
		memberIDs = append(memberIDs, t.ID)
		if a.sbBusy(t.ID) {
			anyBusy = true
		}
		if a.threadUnread(t.ID) {
			anyUnread = true
		}
	}

	b := sbHeadRow(ui.ButtonBase(c.Key(key))).FillWidth().Shrink(0).Label(g.Name) // sidebar_head.go
	hov := (b.Hovered() && s.menu == nil && s.groupMenu == nil) || menuOpen
	if hov {
		b.Background(sbHoverFill(p))
	}
	a.sbGroupDropTarget(p, b, g)

	openMenu := func(mx, my float32) {
		s.menu, s.subOpen = nil, ""
		s.groupMenu = &sbGroupMenuState{
			group:   g,
			members: memberIDs,
			wsID:    wsID,
			x:       mx,
			y:       my,
		}
	}

	moreClicked := false
	b.Children(func() {
		sbHeadLeadBare(c, p, !collapsed)
		sbHeadName(c, p, g.Name).Grow(1)
		if collapsed {
			if anyBusy {
				hdsWorking(c, p.MutedForeground, 11)
			} else if anyUnread {
				ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Background(p.Primary).Shrink(0)
			}
		}
		if !hov {
			sbHeadCount(c, p, len(memberIdxs)).MarginStart(6)
			return
		}
		mb := sbHeadButton(c, p, "more", hdsIMoreHorizontal, i18n.T("sidebar.groups.menu", "Group options")).MarginStart(6)
		if mb.Clicked() {
			moreClicked = true
			bb := mb.Bounds()
			openMenu(bb.X, bb.Y+bb.H+2)
		}
	})
	if b.Clicked() && !moreClicked {
		a.sbToggleGroupCollapsed(g.ID)
	}
	if b.RightClicked() {
		bb := b.Bounds()
		px, py, _ := b.PointerPosition()
		openMenu(bb.X+px, bb.Y+py)
	}
}

// sbGroupSubMenuItems renders the "Group ›" submenu in Alma's thread context menu.
func (a *App) sbGroupSubMenuItems(c *ui.Context, p *theme.Palette, ids []string, fs func(ui.Element) ui.Element, close func()) {
	var curID string
	if len(ids) == 1 {
		if g := sbGroupOf(a.threadByID(ids[0])); g != nil {
			curID = g.ID
		}
	}
	groups := a.sbAllThreadGroups()
	check := func() {
		ui.Icon(c, sbICircleCheck).Size(12, 12).TextColor(p.Primary).Shrink(0).MarginStart(6.5)
	}
	for _, g := range groups {
		g := g
		var tr func()
		if curID != "" && curID == g.ID {
			tr = check
		}
		if fs(sbMenuItem(c, p, "tg-"+g.ID, luLayers, p.MutedForeground, g.Name, p.Foreground, tr)).Clicked() {
			gCopy := g
			a.sbSetThreadGroup(ids, &gCopy)
			close()
		}
	}
	if len(groups) > 0 {
		menuSeparator(c, p)
	}
	if fs(sbMenuItem(c, p, "tg-new", luFolderPlus, p.Foreground, i18n.T("sidebar.groups.newGroup", "New group…"), p.Foreground, nil)).Clicked() {
		a.sbOpenGroupDialog("new", ids, sbThreadGroup{})
		close()
	}
	if a.sbAnyInThreadGroup(ids) {
		if fs(sbMenuItem(c, p, "tg-remove", luFolderMinus, p.Foreground, i18n.T("sidebar.groups.removeFromGroup", "Remove from group"), p.Foreground, nil)).Margin(0).Clicked() {
			a.sbSetThreadGroup(ids, nil)
			close()
		}
	}
}

func (a *App) sbOpenGroupDialog(kind string, ids []string, g sbThreadGroup) {
	s := &a.sb
	text := ""
	if kind == "rename" {
		text = g.Name
	}
	s.groupDlg = &sbGroupDialogState{
		kind:  kind,
		ids:   append([]string(nil), ids...),
		group: g,
		text:  text,
	}
}

// sbGroupMenuView renders the right-click / ⋯ menu for an Alma thread group header.
func (a *App) sbGroupMenuView(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	open := s.groupMenu != nil
	if open {
		s.groupMenuShown = *s.groupMenu
	}
	if !s.groupMenuPres.shown(open) {
		return
	}
	m := s.groupMenuShown
	const w = 186
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-group-menu", p, w)
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, panel.LayoutBounds().H)
		panel.Absolute().Left(x).Top(y)
		s.groupMenuPres.radix(panel, open, dx, 0, .5, .5)
		panel.Children(func() {
			closeMenu := func() { s.groupMenu = nil }
			if sbMenuItem(c, p, "g-new", luFolderPlus, p.Foreground, i18n.T("sidebar.groups.newChat", "New chat in group"), p.Foreground, nil).Clicked() && open {
				a.sbNewThreadInGroup(m.group, m.wsID)
				closeMenu()
			}
			if sbMenuItem(c, p, "g-rename", luPencil, p.Foreground, i18n.T("sidebar.groups.rename", "Rename group…"), p.Foreground, nil).Clicked() && open {
				a.sbOpenGroupDialog("rename", nil, m.group)
				closeMenu()
			}
			if len(m.members) > 0 {
				toProj := i18n.T("sidebar.contextMenu.turnIntoProject", "Turn into project")
				if a.sbGroupBusy(m.group.ID) { // dimmed, as a chat's Move to project; a click says why
					if sbMenuItem(c, p, "g-toproj", luFolderInput, p.MutedForeground, toProj, p.MutedForeground, nil).Opacity(.6).Cursor(ui.CursorNotAllowed).Clicked() && open {
						a.showToast(mvBusyLabel())
						closeMenu()
					}
				} else if sbMenuItem(c, p, "g-toproj", luFolderInput, p.Foreground, toProj, p.Foreground, nil).Clicked() && open {
					a.sbGroupToProject(m.group)
					closeMenu()
				}
				if sbMenuItem(c, p, "g-archive", sbIArchive, p.Foreground, i18n.T("sidebar.groups.archiveGroup", "Archive group"), p.Foreground, nil).Clicked() && open {
					a.ux38ArchiveMany(m.members)
					closeMenu()
				}
			}
			menuSeparator(c, p)
			if sbMenuItem(c, p, "g-dissolve", luFolderMinus, p.Destructive, i18n.T("sidebar.groups.ungroupAll", "Ungroup all"), p.Destructive, nil).Margin(0).Clicked() && open {
				a.sbDissolveThreadGroup(m.group.ID)
				closeMenu()
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.groupMenu = nil
		}
	})
}

// sbGroupDialog renders the New group / Rename group modal for Alma threads.
func (a *App) sbGroupDialog(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	open := s.groupDlg != nil
	if open {
		s.groupDlgShown = *s.groupDlg
	}
	dlg := s.groupDlg
	if dlg == nil {
		dlg = &s.groupDlgShown
	}
	title := i18n.T("sidebar.groups.newTitle", "New group")
	confirmLbl := i18n.T("common.create", "Create")
	if dlg.kind == "rename" {
		title = i18n.T("sidebar.groups.renameTitle", "Rename group")
		confirmLbl = i18n.T("sidebar.contextMenu.rename", "Rename")
	}
	cancel := func() { s.groupDlg = nil }
	submit := func() {
		if s.groupDlg == nil {
			return
		}
		name := herdr.CleanThreadGroupName(s.groupDlg.text)
		if name == "" {
			s.groupDlg.err = i18n.T("sidebar.groups.emptyName", "Enter a group name")
			return
		}
		if s.groupDlg.kind == "rename" {
			a.sbRenameThreadGroup(s.groupDlg.group.ID, name)
		} else {
			g := sbThreadGroup{ID: herdr.NewThreadGroupID(), Name: name}
			a.sbSetThreadGroup(s.groupDlg.ids, &g)
		}
		s.groupDlg = nil
	}
	msgDialog(c, p, "sb-group-dlg", &s.groupDlgPres, open, cancel, 400, func() {
		g4DlgHeader(c, p, title, "")
		ui.Column(c).Gap(6.5).Padding(sgStep6, sgStep16).Children(func() {
			in := g3Input(c.Key("sb-group-in"), p, &dlg.text, i18n.T("sidebar.groups.namePlaceholder", "Group name"))
			if s.groupDlgPres.entering {
				in.Focus()
				if !dlg.selected {
					dlg.selected = true
					in.SetTextSelection(0, len([]rune(dlg.text)))
				}
			}
			if in.Submitted() {
				submit()
			}
			if dlg.err != "" {
				g4Xs(c, dlg.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: confirmLbl}).Clicked() {
				submit()
			}
		})
	})
}

func sbItemsGrow(dst []sbSimpleItem, n int) []sbSimpleItem {
	if cap(dst) >= n {
		return dst[:0]
	}
	return make([]sbSimpleItem, 0, n)
}
