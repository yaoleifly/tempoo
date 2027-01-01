package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// sidebar is the floating card inside the persistent layer (sbLayer): op
// is its animated opacity. Closed, it keeps only the rows' backgrounds as
// Electron's `!collapsed &&` unmounts titles and footer at once.
func (a *App) sidebar(c *ui.Context, p *theme.Palette, op float32) {
	a.sbMotionTick(c)
	a.f6.inSide = false
	a.ux3Begin()          // ⌘1–9 (ux3_jump.go)
	if a.hdsSidebarOn() { // herdr: the agents' sidebar (hds_sidebar.go)
		a.rcRoot().hdsSidebar(c, p, op)
		return
	}
	switch a.sidebarMode {
	case "project":
		a.sbProjectCard(c, p, op)
	case "gtd":
		a.sbGtdCard(c, p, op)
	case "smart":
		a.sbSmartCard(c, p, op)
	default:
		a.sbSimpleCard(c, p, op)
	}
	if a.sidebarShown {
		a.hdsMergeOverlays(c, p) // the merged agents' menu and dialogs (hds_merge.go)
	} else {
		a.hdsDialogsAlone(c, p) // hds_dialogs.go
	}
	a.sbGtdArchiveDoneDialog(c, p) // sb_undo.go: GTD Done "Archive all" confirm
}

func (a *App) sbSimpleCard(c *ui.Context, p *theme.Palette, op float32) {
	collapsed := !a.sidebarShown
	card := ui.Column(c.Key("sbCard")).Absolute().Left(sidebarMargin).Top(sidebarMargin).Bottom(sidebarMargin).Width(a.sb.width).
		Background(p.Card).Border(1, p.CardEdge).Radius(n1WindowCardRadius()).
		Clip()
	sbCardShadow(card, p)
	w3Card(card) // w3_retro.go: the flush Explorer pane
	sbFlat(card, p, a.sb.width)
	if op < 1 {
		card.Opacity(op)
	}
	defer func() { a.f6.inSide = card.FocusWithin() }() // F6 (ux19_focus.go)
	card.Children(func() {
		// The h-12 drag strip; the button cluster floats over it (sbChrome).
		if !a.qq2006SidebarTitleBar(c, p) {
			ui.Box(c).Height(39).Shrink(0).DragWindow()
		}
		a.qq2006ProfileCard(c, p)
		if !collapsed {
			a.hdsToggle(c, p, 0) // Alma/Herdr (hds_toggle.go)
		}
		a.threadListView(c, p, collapsed)
		if !collapsed {
			a.sbFooter(c, p)
		}
		a.sbResizeHandle(c, p)
	})
}

// sbFooter is the Simple footer: the More menu and the plan gem.
func (a *App) sbFooter(c *ui.Context, p *theme.Palette) {
	a.sbFooterPad(c, p, ui.Color{}, 6.5, 9.7, 6.5, 6.5) // p-2 under the list's own p-2
}

// sbFooterPad is the footer with its mode's padding and top border (a
// zero color draws none).
func (a *App) sbFooterPad(c *ui.Context, p *theme.Palette, border ui.Color, pad ...float32) {
	row := ui.Row(c.Key(sbFootKey{pad[0], pad[1]})).Shrink(0).Padding(pad...).AlignItems(ui.Center)
	if border != (ui.Color{}) {
		row.BorderWidth(1, 0, 0, 0).BorderColor(border)
	}
	qq2006FooterSkin(row)
	f := a.sbFootBegin(c, row, sbFootKey{pad[0], pad[1]})
	if qq2006On() {
		f.need += 90
		f.icons += 90
	}
	row.Children(func() {
		more := a.palMoreButton(c, p) // menus_more.go
		a.palMoreMenu(c, p, more)
		a.qq2006FooterExtras(c, p)
		a.sxSettingsChip(c, p)           // SettingsWindowChip ml-1 (sx_sidebar.go)
		a.ux28Pill(c, p)                 // ux28_snooze.go: Snoozed N
		a.bgRunPill(c, p)                // ux_bg_runs.go: background sessions
		a.ux38Pill(c, p)                 // ux38_archive.go: Archived N
		a.ux49Dialog(c, p)               // ux49_custom_snooze.go: Snooze until
		a.ux54Dialog(c, p)               // ux54_pr_checkout.go: Check out pull request
		a.ux42Filter(c, p)               // ux42_scope_picker.go: filter by project
		if a.cvUpdateBadgeButton(c, p) { // the update, an icon after More
			f.need += 4.875 + iconBtn
			f.icons += 4.875 + iconBtn
		}
		host, hosts := a.rcFootHost() // sb_foot_computer.go
		q, w := a.quotaHere(), row.LayoutBounds().W
		taken := f.taken() - 6.5 // the figures bring their own air (quotaMarkPad)
		if hosts {
			taken -= 3.25           // its button has air of its own too
			f.need += host.width(c) // by its whole name, or the labels come and go with it
			a.footHostYield(c, &host, q, w-taken)
			f.icons += host.width(c)
			taken += host.width(c)
		}
		ui.Spacer(c)
		if a.sbFooterUndoCue(c, p, false) {
			return
		}
		a.monkFooterPill(c, p)
		a.quotaMarks(c, p, q, w, taken) // quota_glance.go
		a.pjCrystalDock(c, p)           // CrystalDock ml-auto mr-1, then PluginUpdatesBadge
		if !hosts {
			ui.Box(c).Width(3.25).Shrink(0)
		}
		a.sbmoPluginBadge(c, p)
		if hosts {
			a.rcFootComputer(c, p, host) // whose chat: this computer or another
		}
	})
	f.end(a, c)
}

func (a *App) threadListView(c *ui.Context, p *theme.Palette, collapsed bool) {
	vis := a.sbVisible()
	pers := !collapsed && a.persCardShown()
	switch {
	case !a.threadsReady:
		ui.Column(c).Grow(1).Padding(26, 0, 0, 0).AlignItems(ui.Center).Children(func() {
			if !collapsed && a.backendErr == "" && !a.bkStuck() { // bk_wait.go: the pane says why
				ui.Spinner(c).FontSize(textSm).LineHeight(lhSm)
			}
		})
		return
	case len(vis) == 0 && (pers || (!collapsed && (a.sbBotsShown() || a.hdsMergeShows()))):
		ui.Scroll(c.Key("sb-simple-empty")).Grow(1).ScrollbarStart().Children(func() {
			ui.Column(c).Padding(6.5).Children(func() {
				if pers {
					a.sbPersonalCard(c, p)
				}
				if !collapsed {
					a.sbBotsGroups(c, p)
				}
				if !collapsed {
					a.hdsMergeSection(c, p) // hds_merge.go
				}
			})
		})
		return
	case len(vis) == 0:
		ui.Column(c).Grow(1).Padding(26+6.5, 6.5, 0, 6.5).AlignItems(ui.Center).Gap(3.25).Children(func() { // z6: p-2 sides; m3: the list box's p-2 above py-8 (ref y 112.3)
			if !collapsed {
				ui.MarkBlock(ui.Text(c, i18n.T("chat.noHistory", "No chat history")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth(), false)    // z6: <p>s (full-width blocks),
				ui.MarkBlock(ui.Text(c, i18n.T("chat.startChatting", "Start chatting")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth(), false) // capture candidates
			}
		})
		return
	}
	rows := vis
	if !a.selectMode || collapsed {
		rows = a.sbRows()
	}
	var work []int
	var workFlat, mainFlat []lgFlatRow
	if !a.selectMode && !collapsed {
		work, rows = a.inboxSplit(rows) // ux_inbox.go: background work folds into Working
		// Into last frame's arrays: built every frame, 3,000 chats made
		// 0.8 MB of garbage a frame (a.sb.flatBuf, a.sb.itemsBuf).
		mainFlat = a.sbExpandTreeTo(a.sb.flatBuf, rows, true, true)
		a.sb.flatBuf = mainFlat
		clear(mainFlat[len(mainFlat):cap(mainFlat)])
		if len(work) > 0 {
			workFlat = a.sbExpandTree(work, true, false)
			// Record depth, kids & Legion leaf placement for rows inside Working without wiping mainFlat's marks.
			n := &a.leadHub().nest
			for _, fr := range workFlat {
				if fr.kind == lgFlatThread {
					if t := a.sbThread(fr.rowIdx); t != nil {
						if fr.depth > 0 {
							n.depth[t.ID] = fr.depth
						}
						if fr.kids > 0 {
							n.kids[t.ID] = fr.kids
						}
						if fr.isLeaf {
							if n.lgLeaf == nil {
								n.lgLeaf = map[string]lgLeafInfo{}
							}
							n.lgLeaf[t.ID] = fr.leaf
						}
					}
				}
			}
		}
		rows = rows[:0]
		for _, fr := range mainFlat {
			if fr.kind == lgFlatThread {
				rows = append(rows, fr.rowIdx)
			}
		}
	}
	mo := &a.sb.mo
	mo.shown = rows
	hasTop := !collapsed && (pers || a.sbBotsShown() || (!a.selectMode && a.hdsMergeShows()) || len(work)+inbox.extra > 0)
	lead := 0
	if hasTop {
		lead = 1
	}
	a.sb.simpleLead = lead
	listCol := ui.Column(c).Grow(1).Padding(6.5)
	if qq2006On() {
		qq2006BevelWell(listCol.Margin(4, 4, 4, 4).Padding(4, 6, 4, 6), w3Re(qqC.listBg))
	}
	listCol.Children(func() {
		if a.selectMode && !collapsed {
			a.selectBar(c, p, vis)
		}
		g := &a.sb.glide
		g.begin(p, mgRowRadius) // the sliding selection (mg_glide.go)
		if !collapsed {
			a.sb.glideIn = g
		}
		var items []sbSimpleItem
		if !a.selectMode && !collapsed {
			items = a.sbBuildSimpleFlatItemsTo(a.sb.itemsBuf, mainFlat)
			a.sb.itemsBuf = items
			clear(items[len(items):cap(items)])
		}
		a.sb.simpleItems = items
		a.ux20RevealCurrent()
		count := len(rows)
		if len(items) > 0 {
			count = len(items)
		}
		list := ui.List(c, &a.threadList, lead+count, func(i int) {
			if i < lead {
				ui.Column(c.Key("sb-simple-top")).Shrink(0).Children(func() {
					if pers {
						a.sbPersonalCard(c, p) // sidebar_personal.go
					}
					if a.client != nil {
						a.sbBotsGroups(c, p) // bots_chat.go: scrolls with the list
					}
					if !a.selectMode {
						a.hdsMergeSection(c, p) // herdr's agents over the threads (hds_merge.go)
					}
					if len(work)+inbox.extra > 0 {
						a.inboxHeader(c, p, len(work)+inbox.extra)
						if inbox.open {
							_, _, _, denGap := p1DenRow()
							ui.Column(c.Key("inbox-rows")).Shrink(0).Padding(0, 0, sbNavSubGap, sbHeadInset()).Children(func() {
								sbHeadRule(c, p, sbNavSubGap)
								a.sb.rowUnder = true
								defer func() { a.sb.rowUnder = false }()
								for _, fr := range workFlat {
									switch fr.kind {
									case lgFlatCmd:
										a.lgCmdRow(c, p, fr.tree, leadNestIndent(fr.depth, denGap))
									case lgFlatAgent:
										a.lgAgentRow(c, p, fr.agent, leadNestIndent(fr.depth, denGap))
									case lgFlatHerdr:
										ind := lgLeafIndent(fr.leaf.baseDepth, fr.leaf.sessDepth, denGap)
										guideX := lgLeafGuideX(fr.leaf.baseDepth, denGap)
										a.lgHerdrSessionRow(c, p, fr.session, ind, guideX, fr.leaf.last)
									default:
										if t := a.sbThread(fr.rowIdx); t != nil {
											if fr.isLeaf {
												ui.Box(c.Key("lgw:" + t.ID)).Children(func() {
													lgLeafGuide(c, p, lgLeafGuideX(fr.leaf.baseDepth, denGap), fr.leaf.last)
													a.threadRow(c, p, t, false)
												})
											} else {
												a.threadRow(c, p, t, false)
											}
										}
									}
								}
							})
						}
					}
				})
				return
			}
			i -= lead
			if len(items) > 0 {
				if i >= len(items) {
					return
				}
				it := items[i]
				if it.isGroup {
					a.sbThreadGroupHeader(c, p, it.key, it.group, it.members, it.wsID)
					return
				}
				if it.lgKind != lgFlatThread {
					_, _, _, denGap := p1DenRow()
					ind := leadNestIndent(it.lgDepth, denGap)
					switch it.lgKind {
					case lgFlatCmd:
						a.lgCmdRow(c, p, it.lgTree, ind)
					case lgFlatAgent:
						a.lgAgentRow(c, p, it.lgAgent, ind)
					case lgFlatHerdr:
						ind = lgLeafIndent(it.lgLeafInfo.baseDepth, it.lgLeafInfo.sessDepth, denGap)
						guideX := lgLeafGuideX(it.lgLeafInfo.baseDepth, denGap)
						a.lgHerdrSessionRow(c, p, it.lgSess, ind, guideX, it.lgLeafInfo.last)
					}
					return
				}
				t := a.sbThread(it.rowIdx)
				if t == nil {
					return
				}
				renderRow := func() {
					a.sbmoSimpleRow(c, t.ID, a.sbGhostAt(it.rowIdx), collapsed, func() {
						if !it.inGroup && !collapsed {
							if leaf, ok := a.lgLeafOf(t.ID); ok {
								_, _, _, denGap := p1DenRow()
								lgLeafGuide(c, p, lgLeafGuideX(leaf.baseDepth, denGap), leaf.last)
							}
						}
						if g := a.sbGhostAt(it.rowIdx); g != nil {
							a.sbGhostRow(c, g, func() { a.threadRow(c, p, t, collapsed) })
							return
						}
						a.threadRow(c, p, t, collapsed)
					})
				}
				if it.inGroup {
					wrap := ui.Column(c.Key("tg-row:"+t.ID)).Shrink(0).Padding(0, 0, 0, sbHeadKidIn())
					if grp := sbGroupOf(t); grp != nil {
						a.sbGroupDropTarget(p, wrap, *grp)
					}
					wrap.Children(func() {
						above := float32(0)
						if it.tgFirst {
							above = 8
						}
						sbHeadKidLine(c, p, above, it.tgLast)
						a.sb.rowUnder = !w3On()
						renderRow()
						a.sb.rowUnder = false
					})
					return
				}
				renderRow()
				return
			}
			if i >= len(rows) {
				return
			}
			t := a.sbThread(rows[i])
			if t == nil {
				return
			}
			if a.selectMode && !collapsed {
				a.sbSelectRow(c, p, t)
				return
			}
			a.sbmoSimpleRow(c, t.ID, a.sbGhostAt(rows[i]), collapsed, func() {
				if g := a.sbGhostAt(rows[i]); g != nil {
					a.sbGhostRow(c, g, func() { a.threadRow(c, p, t, collapsed) })
					return
				}
				a.threadRow(c, p, t, collapsed)
			})
		}).Grow(1).TrackScroll(&mo.simpleScroll).ScrollbarStart() // sbBarAtLeft
		sbBarGutter(list, 6.5) // the Column's p-2 holds the bar
		a.sb.glideIn = nil
		if !collapsed {
			g.end(list)
		}
		if !collapsed {
			sbScrollFades(c, p, &mo.simpleScroll, sbSimpleFadeH, 1, sbSimpleFadeDur)
		}
		a.sbFlushFreshGone(c)
	})
}

// sbGlideRow reports row to the list's sliding selection when one is
// building (mg_glide.go): glide, the row draws no card of its own when
// open; under, the shape is (or is going) under it.
func (a *App) sbGlideRow(row ui.Element, active bool) (glide, under bool) {
	if a.sb.glideIn == nil || !glideOn() {
		return false, false
	}
	return true, a.sb.glideIn.row(row, active)
}

// sbTitle is a thread's display title.
func sbTitle(t *api.Thread) string {
	if t.Title == "" {
		return api.NewThreadTitle
	}
	return t.Title
}

// threadRow is ThreadItem: a 29.3px rounded-xl ghost row, 33 apart; the
// active one on bg-secondary with shadow-xs, hover bg-muted/50; the star
// of a favorite, the title, and at the end the working indicator while it
// runs (hovered or not), else the delete button on hover or the sky
// unread dot.
func (a *App) threadRow(c *ui.Context, p *theme.Palette, t *api.Thread, collapsed bool) {
	id := t.ID
	title := sbTitle(t)
	renaming := a.renaming == id && !collapsed
	active := a.current == id
	sideActive := !collapsed && !active && a.ux34IsOpenSide(id)
	menuOpen := a.sb.menu != nil && a.sb.menu.threadID == id
	var x sbExtra
	jump := 0
	if !collapsed {
		x = a.sbExtraOf(id)
		if renaming || !ux3Held(c) || a.lgOwnsDigits() { // lg_battle.go: ⌘n opens the operation's members
			a.ux3Row(id)
		} else {
			jump = a.ux3Row(id)
		}
	}
	denH, denPS, denPY, denGap := p1DenRow() // p1: ui.density (p1_density.go)
	row := ui.ButtonBase(c.Key(id)).Radius(mgRowRadius).PaddingStart(denPS).PaddingEnd(sbRowBtnEnd).Gap(denGap).AlignItems(ui.Center).Label(title).Margin(0, 0, float32(math.Round(float64(denH+3.25)))-denH, 0)
	if x.any() {
		row.MinHeight(denH).PaddingY(denPY) // py-2 (5.2 under the UI density) h-auto: the row grows with its second lines
		// The virtualizer measures the pb-1 wrapper by offsetHeight, a
		// whole pixel, and lays the rows at those integer pitches.
		h := x.simpleRowH()
		row.Margin(0, 0, float32(math.Round(float64(h+3.25)))-h, 0)
	} else {
		row.Height(denH)
	}
	nestedChild := false
	if !collapsed {
		if leaf, ok := a.lgLeafOf(id); ok {
			row.MarginStart(lgLeafIndent(leaf.baseDepth, leaf.sessDepth, denGap)) // legion_nest.go
		} else if d := a.leadNestDepth(id); d > 0 {
			row.MarginStart(leadNestIndent(d, denGap)) // lead_nest.go
			nestedChild = true
		}
	}
	if a.f6.sideReq == id { // F6 (ux19_focus.go)
		a.f6.sideReq = ""
		row.FocusFromKeyboard()
	}
	hovered := row.Hovered() && !collapsed
	if !collapsed {
		a.sbFleeting(c, row, id)
	}
	if !renaming && !collapsed {
		a.w8ThreadDrag(row, id, title) // w8_dnd.go: threadDragProps
	}
	glide, under := a.sbGlideRow(row, active)
	switch {
	case under: // the list's sliding selection (mg_glide.go)
	case active && !glide:
		sbOnLook(row, p) // Magpie's open page: a card lifted by --seg-edge
	case active:
	case sideActive:
		sbSideOnLook(row, p)
	case menuOpen || hovered:
		row.Background(sbHoverFill(p))
	}
	if !renaming && !collapsed {
		a.sbPairDropTarget(p, row, t) // sb_groups.go
	}
	fg := p.SidebarForeground
	if active || sideActive {
		fg = p.SidebarAccFg
	}
	fg = w3SideRow(c, row, active, fg) // w3_retro.go
	row.Transition(colorFade(rowDuration))
	fg = fadeColor(row, fgKey{}, fg, rowDuration)
	if collapsed {
		row.Children(func() {})
		return
	}
	delClicked, foldClicked, starClicked := false, false, false
	row.Children(func() {
		if nestedChild {
			leadNestConnector(c, p, denH)
		}
		titleLine := func() {
			// lead_nest.go: a lead folds its threads
			foldClicked = a.leadNestChevron(c, p, id, fg)

			var marks []sbInk // the torch lights the row's icons with its title
			var lit *sbLit
			if t.IsFavorited {
				var star sbInk
				mark := func() { star, starClicked = a.sbStarMark(c, id, 13) } // sb_marks.go: a click unfavourites
				if a.sb.rowUnder && !t.IsIncognito {
					sbHeadMark(c, denGap, mark)
				} else {
					mark()
				}
				marks = append(marks, star)
			}
			if t.IsIncognito {
				marks = append(marks, sbInk{ui.Icon(c, luEye).Size(12, 12).TextColor(p.MutedForeground).Shrink(0), p.MutedForeground})
			}
			if renaming {
				a.sbRenameInput(c, p, id, title, fg)
			} else {
				// MinWidth(0): the title gives way to the row's end. At its
				// min-content width (its longest word) a narrow sidebar pushed
				// the hover × and the armed Delete past the row's end, where
				// the list cut them off. Its basis is its text's width, not
				// Grow's 0, so a narrow row shortens the project tag before
				// the title.
				wt, fg := a.sbTitleFace(p, id, active || sideActive, a.threadUnread(id), fg)
				tt := ui.Text(c, m1TitleText(c, id, title)).Grow(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
					FontSize(mgText).LineHeight(lhSm).FontWeight(wt).TextColor(fg)
				if w, _ := c.MeasureText(0, ui.Span{Text: title, Size: mgText, Weight: wt}); w > 0 {
					tt.Basis(w)
				}
				m1TitleDecorate(c, p, tt, id, title, false, false)                      // m1_title.go: thinking shimmer, typewriter caret
				lit = a.sbLamp(c, p, row, tt, id, fg, active || sideActive || menuOpen) // sidebar_lamp.go
				lit.lightAll(marks...)
				a.gwcRedact(tt, fg, gwcBar)
				if !menuOpen && !(a.sb.sz.rowOpen && a.sb.sz.rowMenu == id) { // a menu over the row: no card beside it
					a.ux29Card(c, p, row, t, title) // ux29_hovercard.go: T3Code's ThreadHoverCard
				}
				a.sbProjectTag(c, p, t) // sidebar_projname.go
			}
			lit.lightAll(a.leadSidebarMark(c, p, id)) // lead_ui.go
			m := sbThreadMeta(t)
			if m.TeamShared != nil && m.TeamShared != false {
				ink := p.MutedForeground.Alpha(0.6)
				lit.lightAll(sbInk{ui.Icon(c, sbIUsers).Size(12, 12).TextColor(ink).Shrink(0), ink})
			}
			lit.lightAll(a.sbDraftPen(c, p, id, 12))
		}
		show := hovered || menuOpen || a.armedDelete == id || a.sb.sz.rowMenu == id // ThreadDeleteButton: group-hover only, renaming or not
		split := !a.sbBusy(id) && a.sbInSplit(id)
		end := jump > 0 || show && !split || a.sbBusy(id) || a.threadUnread(id) && !(split && hovered)
		if !end && !x.any() {
			row.PaddingEnd(sbHeadEnd)
		}
		if x.any() {
			col := ui.Column(c).Grow(1).MinWidth(0)
			if !end {
				col.PaddingEnd(sbHeadEnd - sbRowBtnEnd)
			}
			col.Children(func() {
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(titleLine)
				a.sbPartnerLine(c, p, id, x, 13)
				sbWaitingLines(c, p, x, 1.625, 0)
			})
		} else {
			titleLine()
		}
		switch {
		case jump > 0:
			ux3Badge(c, p, jump)
		case a.sbBusy(id):
			// A running thread keeps its spinner under the pointer, as
			// Sidebar.tsx renders WorkingIndicator in place of the end
			// button: the row just clicked open sits under the pointer, so
			// the hover buttons hid the open thread's spinner until another
			// row was clicked (tangcuyu, Linux, Simple sidebar).
			p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs).MarginEnd(sbHeadEnd - sbRowBtnEnd)
		case show && !split:
			// The armed "Click again to confirm" holds the row's end alone:
			// beside Snooze and Archive it ran past the row's end at the
			// narrowest sidebar, where the list cut it off.
			armed := a.armedDelete == id && c.Now().Sub(a.armedAt) < 3*time.Second && a.sb.sz.rowMenu != id
			if !armed {
				a.ux28RowButton(c, p, t)                // ux28_snooze.go: the hover Snooze clock
				delClicked = a.sbArchiveButton(c, p, t) // ux38_archive.go
			}
			delClicked = a.deleteButton(c, p, id) || delClicked
		case a.threadUnread(id) && !(split && hovered):
			ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id)).MarginEnd(sbHeadEnd - sbRowBtnEnd).Tooltip(a.ux26DotTip(id))
		}
		if split {
			_, delClicked = a.sbUngroupButton(c, p, id, hovered, 14)
		}
	})
	if delClicked || foldClicked || starClicked || renaming {
		return
	}
	if row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sbOpenMenu(id, b.X+x, b.Y+y)
	}
	a.ux20RowMenuKey(row, id)                        // ux20_menukeys.go
	slid := a.ux21Shifted(c, row, &a.threadList, id) // ux21_shift.go
	if row.Clicked() && !slid && !a.sbClickSelects(c, row, id, id) && a.current != id {
		a.ux21OpenRow(id)
	}
	if row.DoubleClicked() && !slid {
		a.renaming, a.renameText = id, title
	}
}

// sbRenameInput is the inline rename: a bare input in place of the title.
// Enter or blur saves (skipUpdatedAt), Escape cancels.
func (a *App) sbRenameInput(c *ui.Context, p *theme.Palette, id, title string, fg ui.Color) {
	if a.sb.renameFor != id {
		a.sb.renameFor, a.sb.renameOrig = id, a.renameText
	}
	in := ui.TextInputBase(c.Key("sbRename"), &a.renameText).PlainSelection().AutoFocus().Grow(1).Height(16.25).
		TextColor(fg).FontSize(textSm).LineHeight(lhSm).FontWeight(500)
	focused := in.Focused()
	switch {
	case in.Submitted(), a.sb.renameFocus && !focused:
		a.sb.renameFocus = false
		a.sbCommitRename(id, title)
	case in.Dismissed():
		a.sb.renameFocus = false
		a.sb.renameFor = ""
		a.renaming = ""
	default:
		a.sb.renameFocus = focused
	}
}

func (a *App) sbCommitRename(id, title string) {
	s := strings.TrimSpace(a.renameText)
	untouched := a.sb.renameFor == id && s == strings.TrimSpace(a.sb.renameOrig)
	a.renaming, a.sb.renameFor = "", ""
	if s == "" || s == title || untouched {
		return
	}
	if t := a.threadByID(id); t != nil {
		t.Title = s
		a.sbTouch()
	}
	a.sbUpdateThread(id, map[string]any{"title": s, "skipUpdatedAt": true})
}

// deleteButton is ThreadDeleteButton: the first click arms it into a red
// "Delete" pill, the second deletes; Shift-click deletes at once; leaving
// it, Escape or three seconds disarm it. It reports a click.
func (a *App) deleteButton(c *ui.Context, p *theme.Palette, id string) bool {
	armed := a.armedDelete == id && c.Now().Sub(a.armedAt) < 3*time.Second
	if a.armedDelete == id && !armed {
		a.armedDelete = ""
	}
	var b ui.Element
	if armed {
		b = sbArmedDelete(c, p)
	} else {
		b = ui.ButtonBase(c.Key("sbDel")).Height(22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
	}
	mpFadePresence(b, rowDuration) // mp_tips.go: opacity-0 → group-hover:opacity-100, 200ms
	hovered := b.Hovered()
	if !armed {
		col := p.MutedForeground.Alpha(0.4)
		if hovered {
			col = p.Destructive.Alpha(0.75)
		}
		col = fadeColor(b, mpDelFgKey{}, col, rowDuration) // mp_tips.go
		b.Label(i18n.T("common.delete", "Delete")).Tooltip(i18n.T("common.delete", "Delete")).PaddingX(3.25).Children(func() {
			ui.Icon(c, luCircleX).Size(14, 14).TextColor(col)
		})
	}
	if armed && !hovered && a.armedHovered {
		a.armedDelete, a.armedHovered = "", false
		return false
	}
	if armed && hovered {
		a.armedHovered = true
	}
	if !b.Clicked() {
		return false
	}
	if armed || c.Modifiers()&ui.Shift != 0 {
		a.armedDelete = ""
		a.sbDeleteRow(id)
		return true
	}
	a.armedDelete, a.armedAt, a.armedHovered = id, c.Now(), true
	c.After(3 * time.Second)
	return true
}

// sbArmedDelete is the armed "Delete" at a list row's end: a small pill
// with the same air (4 to 5) over, under and after it in a 28 to 30 high
// row. mgBtn's small button is 26 high and set in the title's size: it
// filled the row from edge to edge. What takes the click is 22 high, as
// the × it stands in for, so the second click lands where the first did.
func sbArmedDelete(c *ui.Context, p *theme.Palette) ui.Element {
	confirm := i18n.T("common.confirmDelete", "Click again to confirm")
	b := ui.ButtonBase(c.Key("sbDel")).Height(22).AlignItems(ui.Center).Shrink(0).Label(confirm).Tooltip(confirm)
	hovered, down := b.Hovered(), b.Pressed()
	return b.Children(func() {
		pill := ui.Row(c.Key("pill")).Height(sbArmedH).Padding(0, 7).Radius(sbArmedRadius).AlignItems(ui.Center)
		bg, fg := p.Destructive.Alpha(0.12), p.Destructive // --red-soft
		if hovered {
			bg = p.Destructive.Alpha(0.17)
		}
		pill.Background(bg)
		fg = w3Button(pill, btnDestructive, hovered, down, fg) // w3_retro.go
		mgPress(pill, .96, down)
		pill.Transition(colorFade(hoverDuration))
		pill.Children(func() {
			ui.Text(c, i18n.T("common.delete", "Delete")).FontSize(mgTextLabel).LineHeight(1.3).FontWeight(500).TextColor(fg).NoWrap()
		})
	})
}

const (
	sbArmedH      = 20
	sbArmedRadius = 5
)

// selectBar heads the list in Select Mode (mb-2 px-1): "N selected", the
// destructive ghost Delete, and X to leave.
func (a *App) selectBar(c *ui.Context, p *theme.Palette, vis []int) {
	n := 0
	for _, v := range a.selected {
		if v {
			n++
		}
	}
	ui.Row(c).Height(26).Shrink(0).Padding(0, 3.25).Margin(0, 0, 6.5, 0).Gap(3.25).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("sidebar.selectionMode.selected", "{{count}} selected", "count", n)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Grow(1).TextAlign(ui.Start).
			MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0) // one line: the buttons keep their size
		a.sbSelFavButton(c, p)
		if a.sbSelDelButton(c, p, n) {
			a.sb.batch = true
		}
		x := ghostIcon{w: iconBtn, h: 26, radius: radiusXl, icon: iconSize, fg: p.Foreground}.build(c, p, sbIX, i18n.T("common.cancel", "Cancel"))
		if x.Clicked() {
			a.sbLeaveSelect()
		}
	})
}

// sbSelectRow is a Select Mode row: a 13px checkbox, the star, the title;
// bg-primary/10 when picked, hover bg-muted; Shift-click picks a range.
func (a *App) sbSelectRow(c *ui.Context, p *theme.Palette, t *api.Thread) {
	id := t.ID
	on := a.selected[id]
	row := ui.ButtonBase(c.Key("sel"+id)).Radius(radiusMd).PaddingX(sbHeadEnd).Gap(4.875).AlignItems(ui.Center).Label(sbTitle(t)).Margin(0, 0, 3.7, 0)
	x := a.sbExtraOf(id)
	x.partner = "" // the selection row shows only the waiting lines
	if x.any() {
		row.MinHeight(29.3).PaddingY(6.5)
	} else {
		row.Height(29.3)
	}
	switch {
	case on:
		row.Background(p.Primary.Alpha(0.1))
	case row.Hovered():
		row.Background(p.Muted)
	}
	row.Transition(colorFade(rowDuration)) // mp (d4): select row is duration-200
	row.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(4).Border(1, p.Foreground.Alpha(0.5)).Shrink(0).MarginEnd(1.625).Justify(ui.Center).AlignItems(ui.Center)
		if on {
			box.Background(p.Primary).Border(1, p.Primary).Children(func() {
				ui.Icon(c, sbICheck).Size(11, 11).TextColor(p.PrimaryForeground)
			})
		}
		titleLine := func() {
			if t.IsFavorited {
				ui.Icon(c, sbIStarFill).Size(12, 12).TextColor(sbAmber.Alpha(0.5)).Shrink(0)
			}
			a.gwcRedact(ui.Text(c, sbTitle(t)).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
				FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground), p.Foreground, gwcBar)
		}
		if !x.any() {
			titleLine()
			return
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(titleLine)
			sbWaitingLines(c, p, x, 1.625, 0)
		})
	})
	a.mvSelRowMenu(row, id) // sidebar_move.go
	if row.Clicked() {
		a.sbPick(c, row, id, id, func(yield func(any, string) bool) {
			for _, ti := range a.sbVisible() {
				if t := a.threads[ti]; !yield(t.ID, t.ID) {
					return
				}
			}
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// sbCardShadow lifts a floating sidebar card off the window: a hairline
// contact shadow under a short, faint ambient one. The old single
// 0 8 32 -12 slate/0.35 laid a ~30pt grey haze over the white main pane
// next to the card and pooled in the 8pt window gutter, where the window
// edge cut it off — it read as dirt, not depth. This one is gone within
// the gutter. Before w3Card, whose flat retro chrome drops it.
func sbCardShadow(card ui.Element, p *theme.Palette) {
	if p.Dark {
		card.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.25)).Shadow(0, 6, 16, -8, ui.RGBA(0, 0, 0, 0.35))
		return
	}
	card.Shadow(0, 1, 2, 0, ui.RGBA(15, 23, 42, 0.04)).Shadow(0, 6, 16, -8, ui.RGBA(15, 23, 42, 0.07))
}

// sbBarAtLeft: the sidebar's thread lists keep their scroll bar at their
// left, the window's edge, so it no longer sits over the time, the badges
// and the × at the rows' ends (Discord: Been).

// sbBarGutter moves a list's left edge room out, into the padding its
// parent leaves, and pads its rows back by as much: the rows stay where
// they were and the start bar (1 from the edge, 4 wide) runs in
// the strip beside them. Without it the bar lay over the rows' first
// letters and the hovered row's highlight (Discord: zevin_zh).
func sbBarGutter(list ui.Element, room float32) {
	list.MarginStart(-room).PaddingStart(room)
}
