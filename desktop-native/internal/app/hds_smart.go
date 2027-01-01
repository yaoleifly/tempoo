package app

// Smart Classification grouping mode for Herdr Chat (Agents sidebar):
// groups live agent sessions by what each session is working on using the
// configured Tool Model (/api/herdr/smart-categories + /ws/herdr).
//
// Keeps Pinned, Needs you, Snoozed, Later, and Done sections intact while
// replacing the middle list with collapsible semantic categories + Uncategorized.

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdsSmartCollapsedPrefKey(host string) string {
	return "alma.herdr.smartCollapsed." + host
}

func (a *App) hdsSmartCollapsedMap(host string) map[string]bool {
	s := &a.hds
	if s.smartCollapsed == nil {
		s.smartCollapsed = map[string]map[string]bool{}
	}
	if m, ok := s.smartCollapsed[host]; ok {
		return m
	}
	m := map[string]bool{}
	var ids []string
	if artPrefGet(hdsSmartCollapsedPrefKey(host), &ids) {
		for _, id := range ids {
			if id != "" {
				m[id] = true
			}
		}
	}
	s.smartCollapsed[host] = m
	return m
}

func (a *App) hdsSmartCollapsed(host, catID string) bool {
	if host == "" || catID == "" {
		return false
	}
	return a.hdsSmartCollapsedMap(host)[catID]
}

func (a *App) hdsSmartToggleCollapsed(host, catID string) {
	if host == "" || catID == "" {
		return
	}
	m := a.hdsSmartCollapsedMap(host)
	if m[catID] {
		delete(m, catID)
	} else {
		m[catID] = true
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	artPrefSet(hdsSmartCollapsedPrefKey(host), ids)
}

func (a *App) hdsSetGrouping(byWorkspace, bySmart bool) {
	s := &a.hds
	s.byWorkspace = byWorkspace
	s.bySmart = bySmart
	hdsPrefFlag("alma.herdr.groupByWorkspace", byWorkspace)
	hdsPrefFlag("alma.herdr.groupBySmart", bySmart)
	if bySmart {
		// Allow one automatic incremental refresh when explicitly switching into Smart mode.
		if s.smartAutoAsked != nil {
			clear(s.smartAutoAsked)
		}
	}
}

func (a *App) hdsSmartState(sel hdsSel) *herdr.SmartCategoriesState {
	if sel.State.SmartCategories != nil {
		return sel.State.SmartCategories
	}
	return nil
}

func (a *App) hdsSmartClassify(sel hdsSel, mode string) {
	st := sel.Store
	if st == nil {
		return
	}
	lang := i18n.Catalog()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := st.ClassifySmartCategories(ctx, mode, lang); err != nil {
			a.hdsFail("herdr.smart.classifyFailed", "Couldn't classify sessions: {{error}}", err)
		}
	}()
}

func (a *App) hdsSmartAssign(sel hdsSel, tabID, catID string) {
	st := sel.Store
	if st == nil || tabID == "" {
		return
	}
	go func() {
		ctx, cancel := hdsPinCtx()
		defer cancel()
		if err := st.AssignSmartCategory(ctx, tabID, catID); err != nil {
			a.hdsFail("herdr.smart.assignFailed", "Couldn't move chat to category: {{error}}", err)
		}
	}()
}

func (a *App) hdsSmartRename(hostID, catID, name string) {
	if a.hds.reg == nil || hostID == "" || catID == "" {
		return
	}
	st := a.hds.reg.Store(hostID)
	if st == nil {
		return
	}
	go func() {
		ctx, cancel := hdsPinCtx()
		defer cancel()
		if err := st.RenameSmartCategory(ctx, catID, name); err != nil {
			a.hdsFail("herdr.smart.renameFailed", "Couldn't rename category: {{error}}", err)
		}
	}()
}

func (a *App) hdsSmartRemove(sel hdsSel, catID string) {
	st := sel.Store
	if st == nil || catID == "" {
		return
	}
	go func() {
		ctx, cancel := hdsPinCtx()
		defer cancel()
		if err := st.RemoveSmartCategory(ctx, catID); err != nil {
			a.hdsFail("herdr.smart.removeFailed", "Couldn't delete category: {{error}}", err)
		}
	}()
}

// hdsSmartMaybeAuto triggers an incremental classification at most once per
// host while Smart mode is active if categories are empty or new tabs are unassigned.
func (a *App) hdsSmartMaybeAuto(sel hdsSel, units []hdsUnit) {
	if sel.Host == nil || sel.Store == nil || len(units) == 0 {
		return
	}
	sc := sel.State.SmartCategories
	if sc == nil || sc.Running || sc.ErrorCode == "no_tool_model" {
		return
	}
	s := &a.hds
	if s.smartAutoAsked == nil {
		s.smartAutoAsked = map[string]bool{}
	}
	if s.smartAutoAsked[sel.Host.ID] {
		return
	}
	need := len(sc.Categories) == 0
	if !need {
		valid := make(map[string]bool, len(sc.Categories))
		for _, c := range sc.Categories {
			valid[c.ID] = true
		}
		for _, u := range units {
			tid := u.Lead.Tab.ID
			if tid == "" {
				continue
			}
			if as, ok := sc.Assignments[tid]; !ok || !valid[as.CategoryID] {
				need = true
				break
			}
		}
	}
	if !need {
		return
	}
	s.smartAutoAsked[sel.Host.ID] = true
	a.hdsSmartClassify(sel, "incremental")
}

// hdsSmartBuckets partitions units into ordered categories plus uncategorized
// in O(N) time.
func hdsSmartBuckets(sc *herdr.SmartCategoriesState, units []hdsUnit) (cats []herdr.SmartCategory, byCat map[string][]hdsUnit, uncat []hdsUnit) {
	if sc == nil || len(sc.Categories) == 0 {
		return nil, nil, units
	}
	cats = append([]herdr.SmartCategory(nil), sc.Categories...)
	sort.SliceStable(cats, func(i, j int) bool {
		if cats[i].Order != cats[j].Order {
			return cats[i].Order < cats[j].Order
		}
		return strings.ToLower(cats[i].Name) < strings.ToLower(cats[j].Name)
	})
	valid := make(map[string]bool, len(cats))
	for _, c := range cats {
		valid[c.ID] = true
	}
	byCat = make(map[string][]hdsUnit, len(cats))
	for _, u := range units {
		tid := u.Lead.Tab.ID
		if as, ok := sc.Assignments[tid]; ok && valid[as.CategoryID] {
			byCat[as.CategoryID] = append(byCat[as.CategoryID], u)
		} else {
			uncat = append(uncat, u)
		}
	}
	return cats, byCat, uncat
}

// hdsSmart renders the Smart Classification view in Herdr Chat's sidebar.
func (a *App) hdsSmart(c *ui.Context, p *theme.Palette, sel hdsSel, project *herdr.Workspace, shown []herdr.Conversation, activeTab string, now int64) {
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	units := hdsUnits(shown)
	sc := a.hdsSmartState(sel)

	// Older remote host without smart-categories support: fetch once lazily or fall back gracefully.
	if sc == nil && sel.Store != nil && sel.Host != nil {
		if a.hds.smartAutoAsked == nil {
			a.hds.smartAutoAsked = map[string]bool{}
		}
		if !a.hds.smartAutoAsked["load:"+sel.Host.ID] {
			a.hds.smartAutoAsked["load:"+sel.Host.ID] = true
			go func(st *herdr.Store) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = st.LoadSmartCategories(ctx)
			}(sel.Store)
		}
	}

	a.hdsSmartMaybeAuto(sel, units)
	a.hdsSmartControlBar(c, p, sel, sc)
	a.hdsSmartNotice(c, p, sel, sc)

	cats, byCat, uncat := hdsSmartBuckets(sc, units)
	showProject := project == nil
	a.hds.accW = hdsAccWidthUnits(c, units, now)

	renderSection := func(cat herdr.SmartCategory, isUncat bool, secUnits []hdsUnit) {
		if len(secUnits) == 0 {
			return
		}
		secID := cat.ID
		if isUncat {
			secID = sbUncat
		}
		collapsed := a.hdsSmartCollapsed(hostID, secID)
		ui.Column(c.Key("hds-sm-sec:" + secID)).Shrink(0).Children(func() {
			a.hdsSmartCatHeader(c, p, sel, hostID, cat, isUncat, secUnits, collapsed)
			if !collapsed {
				ui.Column(c.Key("hds-sm-rows:"+secID)).Shrink(0).Padding(0, 0, sbNavSubGap, sbHeadInset()).Children(func() {
					sbHeadRule(c, p, sbNavSubGap)
					a.hdsRenderBlocks(c, p, sel, "sm-"+secID, secUnits, showProject, activeTab, now, false, true)
				})
			}
		})
	}

	for _, cat := range cats {
		secUnits := byCat[cat.ID]
		if len(secUnits) == 0 {
			continue
		}
		renderSection(cat, false, secUnits)
	}
	if len(uncat) > 0 {
		renderSection(herdr.SmartCategory{
			ID:   sbUncat,
			Name: i18n.T("sidebar.smart.uncategorized", "Uncategorized"),
			Icon: "layers",
		}, true, uncat)
	}
}

func (a *App) hdsSmartControlBar(c *ui.Context, p *theme.Palette, sel hdsSel, sc *herdr.SmartCategoriesState) {
	if sbSmartBar(c, p, "hds-smart", sc != nil && sc.Running, sel.Store != nil) {
		a.hdsSmartClassify(sel, "recluster")
	}
}

func (a *App) hdsSmartNotice(c *ui.Context, p *theme.Palette, sel hdsSel, sc *herdr.SmartCategoriesState) {
	if sc == nil || sc.Running || (sc.ErrorCode == "" && sc.Error == "") {
		return
	}
	isNoModel := sc.ErrorCode == "no_tool_model"
	box := ui.Column(c.Key("hds-smart-notice")).Shrink(0).Margin(2, 0, 8, 0).Padding(8, sbHeadEnd).Gap(6).
		Radius(8).Background(p.Muted.Alpha(0.55)).Border(1, p.Border)
	box.Children(func() {
		msg := sc.Error
		if isNoModel {
			msg = i18n.T("sidebar.smart.noToolModel", "Configure a Tool Model in Settings to enable smart classification.")
		} else if msg == "" {
			msg = i18n.T("sidebar.smart.failed", "Smart classification failed.")
		}
		ui.Text(c, msg).FontSize(textXs).LineHeight(1.4).TextColor(p.MutedForeground).FillWidth()
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if isNoModel && (sel.Host == nil || !sel.Host.Remote) {
				lbl := i18n.T("sidebar.smart.openSettings", "Open Settings")
				b := ui.ButtonBase(c.Key("hds-smart-open-settings")).Padding(4, 10).Radius(6).Gap(5).
					Background(p.Primary).AlignItems(ui.Center).Justify(ui.Center).Label(lbl)
				b.Children(func() {
					ui.Icon(c, smartISettings).Size(11, 11).Shrink(0).TextColor(p.PrimaryForeground)
					ui.Text(c, lbl).FontSize(11).LineHeight(1.3).FontWeight(500).TextColor(p.PrimaryForeground).NoWrap()
				})
				if b.Clicked() {
					a.openSettingsTab("general", "")
				}
			} else if !isNoModel && sel.Store != nil {
				lbl := i18n.T("common.retry", "Retry")
				b := ui.ButtonBase(c.Key("hds-smart-retry")).Padding(4, 10).Radius(6).Gap(5).
					Background(p.Background).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).Label(lbl)
				b.Children(func() {
					ui.Icon(c, hdsIRefreshCw).Size(11, 11).Shrink(0).TextColor(p.Foreground)
					ui.Text(c, lbl).FontSize(11).LineHeight(1.3).FontWeight(500).TextColor(p.Foreground).NoWrap()
				})
				if b.Clicked() {
					a.hdsSmartClassify(sel, "incremental")
				}
			}
		})
	})
}

func (a *App) hdsSmartCatHeader(c *ui.Context, p *theme.Palette, sel hdsSel, hostID string, cat herdr.SmartCategory, isUncat bool, units []hdsUnit, collapsed bool) {
	secID := cat.ID
	if isUncat {
		secID = sbUncat
	}
	b := sbHeadRow(ui.ButtonBase(c.Key("hds-sm-hd:"+secID))).FillWidth().Margin(0, 0, sbHeadUnder(), 0).Label(cat.Name) // sidebar_head.go
	if cat.Description != "" {
		b.Tooltip(cat.Description)
	}
	hov := b.Hovered()
	if hov {
		b.Background(sbHoverFill(p))
	}
	b.Transition(colorFade(200 * time.Millisecond))
	moreClicked := false
	openMenu := func(mx, my float32) {
		if isUncat {
			return
		}
		catCopy := cat
		a.hdsOpenCtx(&hdsCtxMenu{
			host:     hostID,
			smartCat: &catCopy,
			x:        mx,
			y:        my,
		})
	}
	b.Children(func() {
		sbHeadLead(c, p, !collapsed, func() { sbHeadIcon(c, p, smartCategoryIcon(cat.Icon)) })
		sbHeadName(c, p, cat.Name).Grow(1)
		if collapsed {
			switch st := hdsGroupStatusWithLeads(units, a.hdsActiveHerdrLeads(hostID)); st {
			case herdr.StatusBlocked:
				hdsStatusDot(c, p, herdr.StatusBlocked, "sm-"+secID+"-st")
			case herdr.StatusWorking:
				hdsWorking(c, p.MutedForeground, 11)
			case herdr.StatusDone:
				hdsStatusDot(c, p, herdr.StatusDone)
			}
		}
		if !hov || isUncat {
			sbHeadCount(c, p, len(units)).MarginStart(6)
			return
		}
		mb := sbHeadButton(c, p, "more", hdsIMoreHorizontal, i18n.T("sidebar.smart.categoryMenu", "Category options")).MarginStart(6)
		if mb.Clicked() {
			moreClicked = true
			bb := mb.Bounds()
			openMenu(bb.X, bb.Y+bb.H+2)
		}
	})
	if b.Clicked() && !moreClicked {
		a.hdsSmartToggleCollapsed(hostID, secID)
	}
	if b.RightClicked() && !isUncat {
		bb := b.Bounds()
		px, py, _ := b.PointerPosition()
		openMenu(bb.X+px, bb.Y+py)
	}
}

// hdsSmartCatCtxMenuItems renders the context menu for a Herdr smart category header.
func (a *App) hdsSmartCatCtxMenuItems(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, open bool) {
	s := &a.hds
	if m.smartCat == nil {
		return
	}
	cat := *m.smartCat
	if sbMenuItem(c, p, "sm-rename", hdsIPencil, p.Foreground, i18n.T("sidebar.smart.renameCategory", "Rename category…"), p.Foreground, nil).Clicked() && open {
		s.ctxMenu = nil
		a.hdsAsk(&hdsPending{kind: "renameSmartCat", smartCat: cat})
	}
	if sbMenuItem(c, p, "sm-reclassify", hdsIRefreshCw, p.Foreground, i18n.T("sidebar.smart.reclassify", "Reclassify"), p.Foreground, nil).Clicked() && open {
		s.ctxMenu = nil
		a.hdsSmartClassify(sel, "recluster")
	}
	menuSeparator(c, p)
	if sbMenuItem(c, p, "sm-delete", luTrash2, p.Destructive, i18n.T("sidebar.smart.deleteCategory", "Delete category"), p.Destructive, nil).Margin(0).Clicked() && open {
		s.ctxMenu = nil
		a.hdsSmartRemove(sel, cat.ID)
	}
}

// hdsSmartCatSubmenu renders the "Smart category ›" submenu inside a Herdr tab context menu.
func (a *App) hdsSmartCatSubmenu(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, x, y float32, open bool) ui.Element {
	s := &a.hds
	sc := a.hdsSmartState(sel)
	if m.tab == nil || sc == nil {
		return ui.Element{}
	}
	curCatID := ""
	if as, ok := sc.Assignments[m.tab.ID]; ok {
		curCatID = as.CategoryID
	}
	const sw = 196
	sp := ctxMenuPanel(c, "hds-ctx-sub-smartcat", p, sw).Absolute().Left(x).Top(y)
	sp.Children(func() {
		for _, cat := range sc.Categories {
			cat := cat
			var tr func()
			if curCatID == cat.ID {
				tr = func() { ui.Icon(c, luCheck).Size(14, 14).TextColor(p.Primary).Shrink(0) }
			}
			if sbMenuItem(c, p, "smcat-"+cat.ID, smartCategoryIcon(cat.Icon), p.MutedForeground, cat.Name, p.Foreground, tr).Clicked() && open {
				s.ctxMenu, s.ctxSubOpen = nil, ""
				a.hdsSmartAssign(sel, m.tab.ID, cat.ID)
			}
		}
		if curCatID != "" {
			if len(sc.Categories) > 0 {
				menuSeparator(c, p)
			}
			if sbMenuItem(c, p, "smcat-clear", luLayers, p.MutedForeground, i18n.T("sidebar.smart.moveToUncategorized", "Move to Uncategorized"), p.Foreground, nil).Margin(0).Clicked() && open {
				s.ctxMenu, s.ctxSubOpen = nil, ""
				a.hdsSmartAssign(sel, m.tab.ID, "")
			}
		}
	})
	return sp
}
