package app

// Smart Classification sidebar mode (settings.ui.sidebarMode == "smart"):
// groups Alma Chat threads into concise, task-oriented semantic categories
// produced by the configured Tool Model (/api/smart-categories).
//
// Follows Postmortem 762: grouping is precomputed O(N) once per state version
// via sbSmartBuild() rather than per-row per-frame.

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const sbSmartCollapsedPref = "alma.sidebar.smartCollapsed"

var (
	smartIBug      = lucide(`<path d="m8 2 1.88 1.88"/><path d="M14.12 3.88 16 2"/><path d="M9 7.13v-1a3.003 3.003 0 1 1 6 0v1"/><path d="M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6"/><path d="M12 20v-9"/><path d="M6.53 9C4.6 8.8 3 7.1 3 5"/><path d="M6 13H2"/><path d="M3 21c0-2.1 1.7-3.9 3.8-4"/><path d="M20.97 5c0 2.1-1.6 3.8-3.5 4"/><path d="M22 13h-4"/><path d="M17.2 17c2.1.1 3.8 1.9 3.8 4"/>`)
	smartIRocket   = lucide(`<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>`)
	smartIBook     = lucide(`<path d="M12 7v14"/><path d="M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"/>`)
	smartIPalette  = lucide(`<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.555-2.503 5.555-5.554C21.965 6.012 17.461 2 12 2z"/>`)
	smartISettings = lucide(`<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>`)
)

// smartCategoryIcon maps a backend icon token to a Lucide SVG.
func smartCategoryIcon(name string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bug":
		return smartIBug
	case "sparkles":
		return ux23ISparkles
	case "code":
		return luCode
	case "rocket":
		return smartIRocket
	case "book":
		return smartIBook
	case "palette":
		return smartIPalette
	case "wrench":
		return luWrench
	case "message":
		return luMessageSquare
	default:
		return luLayers
	}
}

type sbSmartKind uint8

const (
	sbSMHeader sbSmartKind = iota
	sbSMRow
	sbSMLgRow
)

type sbSmartItem struct {
	key     string
	kind    sbSmartKind
	cat     api.SmartCategory
	uncat   bool
	count   int
	ti      int
	last    bool // the last row of its category
	lgRow   lgFlatRow
	nest    sbNestMark
	members []int
}

type sbSmartCatMenuState struct {
	cat  api.SmartCategory
	x, y float32
}

type sbSmartCatDialogState struct {
	cat      api.SmartCategory
	text     string
	err      string
	selected bool
}

type sbSmartState struct {
	state         api.SmartCategoriesState
	loaded        bool
	loading       bool
	autoTriggered bool
	rev           int

	collapsed map[string]bool
	key       sbProjKey
	items     []sbSmartItem
	flat      []int
	lead      int
	list      ui.ListState

	catMenu      *sbSmartCatMenuState
	catMenuShown sbSmartCatMenuState
	catMenuPres  presence

	catDlg      *sbSmartCatDialogState
	catDlgShown sbSmartCatDialogState
	catDlgPres  presence
}

func (a *App) sbSmartCollapsedMap() map[string]bool {
	sm := &a.sb.smart
	if sm.collapsed != nil {
		return sm.collapsed
	}
	m := map[string]bool{}
	var ids []string
	if artPrefGet(sbSmartCollapsedPref, &ids) {
		for _, id := range ids {
			if id != "" {
				m[id] = true
			}
		}
	}
	sm.collapsed = m
	return m
}

func (a *App) sbSmartCollapsed(id string) bool {
	if id == "" {
		return false
	}
	return a.sbSmartCollapsedMap()[id]
}

func (a *App) sbSmartToggleCollapsed(id string) {
	if id == "" {
		return
	}
	m := a.sbSmartCollapsedMap()
	if m[id] {
		delete(m, id)
	} else {
		m[id] = true
	}
	ids := make([]string, 0, len(m))
	for cid := range m {
		ids = append(ids, cid)
	}
	sort.Strings(ids)
	artPrefSet(sbSmartCollapsedPref, ids)
	a.sb.smart.rev++
}

// sbSmartOnEvent applies a /ws/threads "smart_categories_updated" event.
func (a *App) sbSmartOnEvent(raw json.RawMessage) {
	var st api.SmartCategoriesState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	if st.Assignments == nil {
		st.Assignments = map[string]api.SmartAssignment{}
	}
	a.sb.smart.state = st
	a.sb.smart.loaded = true
	a.sb.smart.loading = false
	a.sb.smart.rev++
}

// sbSmartEnsureLoaded fetches GET /api/smart-categories once when Smart mode is used.
func (a *App) sbSmartEnsureLoaded() {
	sm := &a.sb.smart
	cl := a.client
	if cl == nil || sm.loaded || sm.loading {
		return
	}
	sm.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		st, err := cl.SmartCategories(ctx)
		a.update(func() {
			sm.loading = false
			if err != nil {
				return
			}
			if st.Assignments == nil {
				st.Assignments = map[string]api.SmartAssignment{}
			}
			sm.state = st
			sm.loaded = true
			sm.rev++
			a.sbSmartMaybeAutoClassify()
		})
	}()
}

// sbSmartMaybeAutoClassify kicks off an incremental classification once when
// entering Smart mode if categories are empty or new threads are unassigned.
func (a *App) sbSmartMaybeAutoClassify() {
	if a.sidebarMode != "smart" || a.client == nil {
		return
	}
	sm := &a.sb.smart
	if !sm.loaded || sm.autoTriggered || sm.state.Running || sm.state.ErrorCode == "no_tool_model" {
		return
	}
	validCat := make(map[string]bool, len(sm.state.Categories))
	for _, c := range sm.state.Categories {
		validCat[c.ID] = true
	}
	arc := a.ux38Hides()
	now := time.Now()
	hasAny := false
	need := len(sm.state.Categories) == 0
	for i := range a.threads {
		t := &a.threads[i]
		if hiddenFromThreadList(*t) || a.sb.mo.smoked[t.ID] || ux28Snoozed(t, now) || arc && ux38Archived(t) || bgRunTucked(t) {
			continue
		}
		if t.ID == a.sb.pers.id && t.ID != "" && !a.persCardOff() {
			continue
		}
		if a.sbBotCardThread(t.ID) {
			continue
		}
		hasAny = true
		if !need {
			if as, ok := sm.state.Assignments[t.ID]; !ok || !validCat[as.CategoryID] {
				need = true
			}
		}
		if hasAny && need {
			break
		}
	}
	if !hasAny || !need {
		return
	}
	sm.autoTriggered = true
	a.sbSmartClassify("incremental")
}

func (a *App) sbSmartClassify(mode string) {
	cl := a.client
	if cl == nil {
		return
	}
	sm := &a.sb.smart
	sm.state.Running = true
	sm.state.Error = ""
	sm.state.ErrorCode = ""
	sm.rev++
	lang := i18n.Catalog()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		st, err := cl.ClassifySmartCategories(ctx, mode, lang)
		a.update(func() {
			if err != nil {
				sm.state.Running = false
				sm.state.Error = err.Error()
				sm.state.ErrorCode = "failed"
				sm.rev++
				return
			}
			if st.Assignments == nil {
				st.Assignments = map[string]api.SmartAssignment{}
			}
			sm.state = st
			sm.loaded = true
			sm.rev++
		})
	}()
}

func (a *App) sbSmartAssign(threadID, categoryID string) {
	cl := a.client
	if cl == nil || threadID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		st, err := cl.AssignSmartCategory(ctx, threadID, categoryID)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
				return
			}
			if st.Assignments == nil {
				st.Assignments = map[string]api.SmartAssignment{}
			}
			a.sb.smart.state = st
			a.sb.smart.rev++
		})
	}()
}

func (a *App) sbSmartRename(categoryID, name string) {
	cl := a.client
	if cl == nil || categoryID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		st, err := cl.RenameSmartCategory(ctx, categoryID, name)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
				return
			}
			if st.Assignments == nil {
				st.Assignments = map[string]api.SmartAssignment{}
			}
			a.sb.smart.state = st
			a.sb.smart.rev++
		})
	}()
}

func (a *App) sbSmartRemove(categoryID string) {
	cl := a.client
	if cl == nil || categoryID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		st, err := cl.RemoveSmartCategory(ctx, categoryID)
		a.update(func() {
			if err != nil {
				a.showToast(err.Error())
				return
			}
			if st.Assignments == nil {
				st.Assignments = map[string]api.SmartAssignment{}
			}
			a.sb.smart.state = st
			a.sb.smart.rev++
		})
	}()
}

// sbSmartBuild precomputes the flat virtualized item list O(N) once per version.
func (a *App) sbSmartBuild() {
	sm := &a.sb.smart
	k := sbProjKey{
		vis:      a.sbVisKeyNow(),
		current:  a.current,
		settings: a.sb.settingsVer,
		rev:      sm.rev,
		leadVer:  a.leadHub().allVer,
	}
	if k == sm.key && sm.items != nil {
		return
	}
	sm.key = k

	vis := a.sbVisible()
	cats := append([]api.SmartCategory(nil), sm.state.Categories...)
	sort.SliceStable(cats, func(i, j int) bool {
		if cats[i].Order != cats[j].Order {
			return cats[i].Order < cats[j].Order
		}
		return strings.ToLower(cats[i].Name) < strings.ToLower(cats[j].Name)
	})

	byCat := make(map[string][]int, len(cats))
	catExists := make(map[string]bool, len(cats))
	for _, c := range cats {
		catExists[c.ID] = true
	}
	var uncat []int
	for _, ti := range vis {
		t := &a.threads[ti]
		if as, ok := sm.state.Assignments[t.ID]; ok && catExists[as.CategoryID] {
			byCat[as.CategoryID] = append(byCat[as.CategoryID], ti)
		} else {
			uncat = append(uncat, ti)
		}
	}

	items := sm.items[:0]
	flat := sm.flat[:0]

	addSection := func(cat api.SmartCategory, isUncat bool, members []int) {
		if len(members) == 0 {
			return
		}
		sectionID := cat.ID
		if isUncat {
			sectionID = sbUncat
		}
		items = append(items, sbSmartItem{
			key:     "sm-hdr-" + sectionID,
			kind:    sbSMHeader,
			cat:     cat,
			uncat:   isUncat,
			count:   len(members),
			members: members,
		})
		if a.sbSmartCollapsed(sectionID) {
			return
		}
		expanded := a.sbExpandTree(members, true, false)
		for _, fr := range expanded {
			if fr.kind != lgFlatThread {
				var keyID string
				switch fr.kind {
				case lgFlatCmd:
					keyID = "lgcmd-" + fr.tree.LeadRef
				case lgFlatAgent:
					keyID = "lgag-" + fr.agent.Key
				case lgFlatHerdr:
					keyID = "lgh-" + fr.session.Ref
				}
				items = append(items, sbSmartItem{
					key:   sectionID + "-" + keyID,
					kind:  sbSMLgRow,
					cat:   cat,
					uncat: isUncat,
					lgRow: fr,
				})
				continue
			}
			id := a.threads[fr.rowIdx].ID
			items = append(items, sbSmartItem{
				key:   sectionID + "-row-" + id,
				kind:  sbSMRow,
				cat:   cat,
				uncat: isUncat,
				ti:    fr.rowIdx,
				nest:  sbNestMark{depth: fr.depth, kids: fr.kids, isLgLeaf: fr.isLeaf, lgLeaf: fr.leaf},
			})
			flat = append(flat, fr.rowIdx)
		}
		if it := &items[len(items)-1]; it.kind != sbSMHeader {
			it.last = true
		}
	}

	for _, c := range cats {
		addSection(c, false, byCat[c.ID])
	}
	if len(uncat) > 0 {
		addSection(api.SmartCategory{
			ID:   sbUncat,
			Name: i18n.T("sidebar.smart.uncategorized", "Uncategorized"),
			Icon: "layers",
		}, true, uncat)
	}

	sm.items = items
	sm.flat = flat
}

// sbSmartCard renders the Smart Classification sidebar card.
func (a *App) sbSmartCard(c *ui.Context, p *theme.Palette, op float32) {
	s := &a.sb
	sm := &s.smart
	collapsed := !a.sidebarShown
	if !collapsed {
		a.sbSmartEnsureLoaded()
		a.sbSmartMaybeAutoClassify()
	}
	a.sbSmartBuild()

	foot := p.Border.Alpha(0.2)
	if p.Dark {
		foot = ui.RGBA(255, 255, 255, 0.06)
	}

	card := ui.Column(c.Key("sbCard")).Absolute().Left(sidebarMargin).Top(sidebarMargin).Bottom(sidebarMargin).Width(s.width).
		Background(p.Card).Border(1, p.CardEdge).Radius(n1WindowCardRadius()).
		Clip()
	sbCardShadow(card, p)
	w3Card(card)
	sbFlat(card, p, s.width)
	if op < 1 {
		card.Opacity(op)
	}
	defer func() { a.f6.inSide = card.FocusWithin() }()

	card.Children(func() {
		if !a.qq2006SidebarTitleBar(c, p) {
			ui.Box(c).Height(39).Shrink(0).DragWindow()
		}
		a.qq2006ProfileCard(c, p)
		if !collapsed {
			a.hdsToggle(c, p, 0)
		}
		if collapsed {
			ui.Box(c).Grow(1)
			a.sbResizeHandle(c, p)
			return
		}
		if !a.threadsReady {
			ui.Column(c).Grow(1).Padding(26, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				if a.backendErr == "" && !a.bkStuck() {
					ui.Spinner(c).FontSize(textSm).LineHeight(lhSm)
				}
			})
			a.sbFooterPad(c, p, foot, 9.75, 8.125, 6.5, 6.5)
			a.sbResizeHandle(c, p)
			return
		}

		vis := a.sbVisible()
		smartCol := ui.Column(c).Grow(1).Padding(6.5)
		if qq2006On() {
			qq2006BevelWell(smartCol.Margin(4, 4, 4, 4).Padding(4, 6, 4, 6), w3Re(qqC.listBg))
		}
		smartCol.Children(func() {
			if a.selectMode {
				a.selectBar(c, p, vis)
			}
			a.sbSmartControlBar(c, p)
			a.sbSmartNotice(c, p)

			hasTop := !a.selectMode && (a.persCardShown() || a.sbBotsShown() || a.hdsMergeShows() || len(a.sbPinnedList()) > 0)
			lead := 0
			if hasTop {
				lead = 1
			}
			sm.lead = lead

			if len(vis) == 0 && !hasTop {
				ui.Column(c).Grow(1).Padding(26, 6.5, 0, 6.5).AlignItems(ui.Center).Gap(3.25).Children(func() {
					ui.Text(c, i18n.T("chat.noHistory", "No chat history")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth()
					ui.Text(c, i18n.T("chat.startChatting", "Start chatting")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth()
				})
				return
			}

			g := &s.smartGlide
			g.begin(p, mgRowRadius)
			s.glideIn = g
			list := ui.List(c, &sm.list, lead+len(sm.items), func(i int) {
				if i < lead {
					ui.Column(c.Key("sb-smart-top")).Shrink(0).Children(func() {
						if a.persCardShown() {
							a.sbPersonalCard(c, p)
						}
						if a.client != nil {
							a.sbBotsGroups(c, p)
						}
						a.hdsMergeSection(c, p)
						a.sbPinnedSection(c, p)
					})
					return
				}
				idx := i - lead
				if idx < 0 || idx >= len(sm.items) {
					return
				}
				it := &sm.items[idx]
				switch it.kind {
				case sbSMHeader:
					a.sbSmartHeaderRow(c, p, it)
				case sbSMLgRow:
					_, _, _, denGap := p1DenRow()
					ind := leadNestIndent(it.lgRow.depth, denGap)
					sbHeadUnderRow(c, p, "sm-sub-"+it.key, it.last, func() {
						switch it.lgRow.kind {
						case lgFlatCmd:
							a.lgCmdRow(c, p, it.lgRow.tree, ind)
						case lgFlatAgent:
							a.lgAgentRow(c, p, it.lgRow.agent, ind)
						case lgFlatHerdr:
							ind = lgLeafIndent(it.lgRow.leaf.baseDepth, it.lgRow.leaf.sessDepth, denGap)
							guideX := lgLeafGuideX(it.lgRow.leaf.baseDepth, denGap)
							a.lgHerdrSessionRow(c, p, it.lgRow.session, ind, guideX, it.lgRow.leaf.last)
						}
					})
				case sbSMRow:
					if it.ti < 0 || it.ti >= len(a.threads) {
						return
					}
					t := &a.threads[it.ti]
					sbHeadUnderRow(c, p, "sm-sub-"+it.key, it.last, func() {
						if a.selectMode {
							a.sbSelectRow(c, p, t)
							return
						}
						s.rowUnder = true
						a.threadRow(c, p, t, false)
						s.rowUnder = false
					})
				}
			}).Grow(1).TrackScroll(&s.mo.smartScroll).ScrollbarStart()
			sbBarGutter(list, 6.5)
			s.glideIn = nil
			g.end(list)
			sbScrollFades(c, p, &s.mo.smartScroll, sbSimpleFadeH, 1, sbSimpleFadeDur)
			a.sbFlushFreshGone(c)
		})
		a.sbFooterPad(c, p, foot, 9.75, 8.125, 6.5, 6.5)
		a.sbResizeHandle(c, p)
	})
}

func (a *App) sbPinnedList() []*api.Thread {
	var out []*api.Thread
	for _, t := range a.sbPinned() {
		if t != nil {
			out = append(out, t)
		}
	}
	return out
}

// sbSmartControlBar is the line over the categories.
func (a *App) sbSmartControlBar(c *ui.Context, p *theme.Palette) {
	if sbSmartBar(c, p, "sb-smart", a.sb.smart.state.Running, true) {
		a.sbSmartClassify("recluster")
	}
}

// sbSmartBar says what the list under it is and offers Reclassify; it
// reports a click on that. Alma's smart list and Herdr's share it. It stands
// on the headers' grid (sidebar_head.go): the sparkles in the arrow column,
// the words on the icon column, Reclassify's end where the counts end.
func sbSmartBar(c *ui.Context, p *theme.Palette, key string, running, can bool) (reclassify bool) {
	sbHeadRow(ui.Row(c.Key(key+"-bar"))).Shrink(0).Margin(0, 0, sbHeadUnder(), 0).Children(func() {
		ui.Icon(c, ux23ISparkles).Size(sbHeadChevW, sbHeadChevW).Shrink(0).TextColor(p.MutedForeground.Alpha(0.75)).
			MarginEnd(sbHeadIconX - sbHeadPad() - sbHeadChevW)
		title := i18n.T("sidebar.smart.title", "Smart categories")
		if running {
			title = i18n.T("sidebar.smart.classifying", "Classifying…")
		}
		ui.Text(c, title).FontSize(mgTextSub).LineHeight(1.4).FontWeight(500).
			TextColor(p.MutedForeground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		if running {
			ui.Spinner(c).FontSize(11).LineHeight(1.2)
			return
		}
		if can {
			reclassify = sbHeadAction(c, p, key+"-reclassify", i18n.T("sidebar.smart.reclassify", "Reclassify"), hdsIRefreshCw).MarginStart(6).
				Tooltip(i18n.T("sidebar.smart.reclassifyTip", "Re-group all sessions using the Tool Model")).Clicked()
		}
	})
	return reclassify
}

// sbSmartNotice renders an inline notice when no tool model is configured or
// when the last classification failed.
func (a *App) sbSmartNotice(c *ui.Context, p *theme.Palette) {
	sm := &a.sb.smart
	if sm.state.Running || (sm.state.ErrorCode == "" && sm.state.Error == "") {
		return
	}
	isNoModel := sm.state.ErrorCode == "no_tool_model"
	box := ui.Column(c.Key("sb-smart-notice")).Shrink(0).Margin(2, 0, 8, 0).Padding(8, sbHeadEnd).Gap(6).
		Radius(8).Background(p.Muted.Alpha(0.55)).Border(1, p.Border)
	box.Children(func() {
		msg := sm.state.Error
		if isNoModel {
			msg = i18n.T("sidebar.smart.noToolModel", "Configure a Tool Model in Settings to enable smart classification.")
		} else if msg == "" {
			msg = i18n.T("sidebar.smart.failed", "Smart classification failed.")
		}
		ui.Text(c, msg).FontSize(textXs).LineHeight(1.4).TextColor(p.MutedForeground).FillWidth()
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if isNoModel {
				lbl := i18n.T("sidebar.smart.openSettings", "Open Settings")
				b := ui.ButtonBase(c.Key("sb-smart-open-settings")).Padding(4, 10).Radius(6).Gap(5).
					Background(p.Primary).AlignItems(ui.Center).Justify(ui.Center).Label(lbl)
				b.Children(func() {
					ui.Icon(c, smartISettings).Size(11, 11).Shrink(0).TextColor(p.PrimaryForeground)
					ui.Text(c, lbl).FontSize(11).LineHeight(1.3).FontWeight(500).TextColor(p.PrimaryForeground).NoWrap()
				})
				if b.Clicked() {
					a.openSettingsTab("general", "")
				}
			} else {
				lbl := i18n.T("common.retry", "Retry")
				b := ui.ButtonBase(c.Key("sb-smart-retry")).Padding(4, 10).Radius(6).Gap(5).
					Background(p.Background).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).Label(lbl)
				b.Children(func() {
					ui.Icon(c, hdsIRefreshCw).Size(11, 11).Shrink(0).TextColor(p.Foreground)
					ui.Text(c, lbl).FontSize(11).LineHeight(1.3).FontWeight(500).TextColor(p.Foreground).NoWrap()
				})
				if b.Clicked() {
					a.sbSmartClassify("incremental")
				}
			}
		})
	})
}

func (a *App) sbSmartHeaderRow(c *ui.Context, p *theme.Palette, it *sbSmartItem) {
	sectionID := it.cat.ID
	if it.uncat {
		sectionID = sbUncat
	}
	collapsed := a.sbSmartCollapsed(sectionID)
	ui.Column(c.Key("sm-wrap-"+sectionID)).Shrink(0).Padding(0, 0, sbHeadUnder(), 0).Children(func() {
		b := sbHeadRow(ui.ButtonBase(c.Key("sm-btn-" + sectionID))).FillWidth().Label(it.cat.Name) // sidebar_head.go
		if it.cat.Description != "" {
			b.Tooltip(it.cat.Description)
		}
		hov := b.Hovered()
		if hov {
			b.Background(sbHoverFill(p))
		}
		b.Transition(colorFade(200 * time.Millisecond))
		moreClicked := false
		openMenu := func(mx, my float32) {
			if it.uncat {
				return
			}
			a.sb.smart.catMenu = &sbSmartCatMenuState{cat: it.cat, x: mx, y: my}
		}
		b.Children(func() {
			sbHeadLead(c, p, !collapsed, func() { sbHeadIcon(c, p, smartCategoryIcon(it.cat.Icon)) })
			sbHeadName(c, p, it.cat.Name).Grow(1)
			if !hov || it.uncat {
				sbHeadCount(c, p, it.count).MarginStart(6)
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
			a.sbSmartToggleCollapsed(sectionID)
		}
		if b.RightClicked() && !it.uncat {
			bb := b.Bounds()
			px, py, _ := b.PointerPosition()
			openMenu(bb.X+px, bb.Y+py)
		}
	})
}

// sbSmartSubMenuItems renders the "Smart category ›" submenu inside Alma's thread context menu.
func (a *App) sbSmartSubMenuItems(c *ui.Context, p *theme.Palette, threadID string, fs func(ui.Element) ui.Element, close func()) {
	sm := &a.sb.smart
	curCatID := ""
	if as, ok := sm.state.Assignments[threadID]; ok {
		curCatID = as.CategoryID
	}
	check := func() {
		ui.Icon(c, sbICircleCheck).Size(12, 12).TextColor(p.Primary).Shrink(0).MarginStart(6.5)
	}
	for _, cat := range sm.state.Categories {
		cat := cat
		var tr func()
		if curCatID == cat.ID {
			tr = check
		}
		if fs(sbMenuItem(c, p, "smcat-"+cat.ID, smartCategoryIcon(cat.Icon), p.MutedForeground, cat.Name, p.Foreground, tr)).Clicked() {
			a.sbSmartAssign(threadID, cat.ID)
			close()
		}
	}
	if curCatID != "" {
		if len(sm.state.Categories) > 0 {
			menuSeparator(c, p)
		}
		if fs(sbMenuItem(c, p, "smcat-clear", luLayers, p.MutedForeground, i18n.T("sidebar.smart.moveToUncategorized", "Move to Uncategorized"), p.Foreground, nil)).Margin(0).Clicked() {
			a.sbSmartAssign(threadID, "")
			close()
		}
	}
}

// sbSmartOverlays renders the smart-category header context menu and rename modal.
func (a *App) sbSmartOverlays(c *ui.Context, p *theme.Palette) {
	a.sbSmartCatMenuView(c, p)
	a.sbSmartCatDialog(c, p)
}

func (a *App) sbSmartCatMenuView(c *ui.Context, p *theme.Palette) {
	sm := &a.sb.smart
	open := sm.catMenu != nil
	if open {
		sm.catMenuShown = *sm.catMenu
	}
	if !sm.catMenuPres.shown(open) {
		return
	}
	m := sm.catMenuShown
	const w = 186
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-smart-cat-menu", p, w)
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, panel.LayoutBounds().H)
		panel.Absolute().Left(x).Top(y)
		sm.catMenuPres.radix(panel, open, dx, 0, .5, .5)
		panel.Children(func() {
			closeMenu := func() { sm.catMenu = nil }
			if sbMenuItem(c, p, "sm-rename", luPencil, p.Foreground, i18n.T("sidebar.smart.renameCategory", "Rename category…"), p.Foreground, nil).Clicked() && open {
				sm.catDlg = &sbSmartCatDialogState{cat: m.cat, text: m.cat.Name}
				closeMenu()
			}
			if sbMenuItem(c, p, "sm-reclassify", hdsIRefreshCw, p.Foreground, i18n.T("sidebar.smart.reclassify", "Reclassify"), p.Foreground, nil).Clicked() && open {
				a.sbSmartClassify("recluster")
				closeMenu()
			}
			menuSeparator(c, p)
			if sbMenuItem(c, p, "sm-delete", luTrash2, p.Destructive, i18n.T("sidebar.smart.deleteCategory", "Delete category"), p.Destructive, nil).Margin(0).Clicked() && open {
				a.sbSmartRemove(m.cat.ID)
				closeMenu()
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			sm.catMenu = nil
		}
	})
}

func (a *App) sbSmartCatDialog(c *ui.Context, p *theme.Palette) {
	sm := &a.sb.smart
	open := sm.catDlg != nil
	if open {
		sm.catDlgShown = *sm.catDlg
	}
	dlg := sm.catDlg
	if dlg == nil {
		dlg = &sm.catDlgShown
	}
	title := i18n.T("sidebar.smart.renameCategoryTitle", "Rename category")
	cancel := func() { sm.catDlg = nil }
	submit := func() {
		if sm.catDlg == nil {
			return
		}
		name := strings.TrimSpace(sm.catDlg.text)
		if name == "" {
			sm.catDlg.err = i18n.T("sidebar.smart.emptyName", "Enter a category name")
			return
		}
		a.sbSmartRename(sm.catDlg.cat.ID, name)
		sm.catDlg = nil
	}
	msgDialog(c, p, "sb-smart-cat-dlg", &sm.catDlgPres, open, cancel, 400, func() {
		g4DlgHeader(c, p, title, "")
		ui.Column(c).Gap(6.5).Padding(sgStep6, sgStep16).Children(func() {
			in := g3Input(c.Key("sb-smart-cat-in"), p, &dlg.text, i18n.T("sidebar.smart.namePlaceholder", "Category name"))
			if sm.catDlgPres.entering {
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
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("sidebar.contextMenu.rename", "Rename")}).Clicked() {
				submit()
			}
		})
	})
}
