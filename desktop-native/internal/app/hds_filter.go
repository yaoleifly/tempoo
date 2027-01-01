package app

// The filter icon at the right end of the tabs (hds_toggle.go) and its menu.
// The Herdr side is one list: which workspace it shows, only what is unread,
// the grouping and the order are all ways to look at that list, so they sit
// behind one icon instead of taking rows over it. With one workspace picked,
// one row under the tabs names it (hdsHeader).
//
// The workspace looks that draw something over the list (hds_wsstyle.go)
// keep their own way to switch; the icon's menu lists the workspaces for
// them too once that has scrolled away (barGone).

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdsFilterMenuW = 254
	hdsFilterSubW  = 208
	hdsPopRowH     = 28 // a row of the sidebar's menus
	hdsPopIconW    = 16 // and its picture's column
)

// hdsFilterOn is whether the list is under no workspace switcher of its own.
func (a *App) hdsFilterOn() bool {
	a.hdsPrefs()
	return a.hds.wsStyle == hdsWsFilter
}

// hdsOneSpace is the workspace the row under the tabs names: the picked one,
// in the look that has nothing else to say so.
func (a *App) hdsOneSpace(sel hdsSel) *herdr.Workspace {
	if sel.Store == nil || !a.hdsFilterOn() || a.hdsAllHostsOn(sel) || len(sel.State.Snapshot.Workspaces) < 2 {
		return nil
	}
	return a.hdsProjectOf(sel)
}

// hdsFilterButton is the icon and its menu. An orange dot says something
// waits in a workspace the list leaves out.
func (a *App) hdsFilterButton(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	label := i18n.T("herdr.sidebar.filter", "Filter")
	b := a.hdsIconButton(c, p, "hds-filter", luListFilter, label, false, false, s.moreMenu || s.unreadOnly)
	b.Tooltip(label)
	if one := a.hdsOneSpace(sel); one != nil {
		for id, st := range hdsWsStatsAt(sel.State.Snapshot, c.Now().UnixMilli()) {
			if id != "" && id != one.ID && st.waiting {
				b.Children(func() {
					ui.Box(c.Key("dot")).Absolute().Top(3).Right(3).Size(5, 5).Radius(999).Background(hdsOrange500).PassThrough()
				})
				break
			}
		}
	}
	if b.Clicked() {
		s.moreMenu = !s.moreMenu
		s.spaceMenu = false
		s.spaceQ, s.spaceHi, s.spaceFocus = "", -1, true
	}
	a.hdsFilterMenu(c, p, b, sel)
}

// hdsFilterMenu is what the list can show, and what is done to all of it.
func (a *App) hdsFilterMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, sel hdsSel) {
	s := &a.hds
	snap := sel.State.Snapshot
	allHosts := a.hdsAllHostsOn(sel)
	var project *herdr.Workspace
	if !allHosts {
		project = a.hdsProjectOf(sel)
	}
	one := a.hdsOneSpace(sel) // its own row manages it
	a.hdsMenuWithSubs(c, p, "hds-filter-menu", anchor, &s.moreMenu, &s.morePres, true, func(sub hdsSubItem) {
		if (a.hdsFilterOn() || s.barGone) && !allHosts && len(snap.Workspaces) > 1 {
			a.hdsSpaceMenuBody(c, p, sel, hdsWsID(project), "hds-filter", &s.moreMenu, &s.spaceQ, &s.spaceHi, &s.spaceFocus, hdsSpaceMarks)
			hdsPopSep(c, p)
		}
		ids := hdsUnreadPanes(sel)
		u := hdsPopItemWith(c, p, "unread", hdsIBell, i18n.T("herdr.sidebar.unreadOnly", "Unread only"), p.Foreground, false, func() {
			if s.unreadOnly {
				hdsPopCheck(c, p)
			} else if len(ids) > 0 {
				hdsPopCount(c, p, len(ids))
			}
		})
		if u.Role(ui.RoleMenuItemCheckBox).Checked(s.unreadOnly).Clicked() && s.moreMenu {
			s.moreMenu = false
			s.unreadOnly = !s.unreadOnly
		}
		// Every unread conversation read at once (Discord: Cerk).
		if len(ids) > 0 && hdsPopItem(c, p, "allread", luCheckCheck, ux42MarkAllLabel(), p.Foreground, false).Clicked() && s.moreMenu {
			s.moreMenu = false
			sel.Activity.MarkAllSeen(ids)
		}
		online := sel.Store != nil && sel.State.HerdrOnline
		if hdsPopItem(c, p, "newws", hdsIPlus, i18n.T("herdr.newWorkspace.menu", "New workspace…"), p.Foreground, !online).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsOpenNewWorkspace(sel)
		}
		if sel.State.CanArchive && sel.Store != nil {
			if hdsPopItem(c, p, "archived", artGIArchive, i18n.T("herdr.archive.menu", "Past chats…"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsOpenArchive(sel)
			}
		}
		a.hdsMoveAllItems(c, p, sel)
		if sel.Host != nil && sel.Store != nil && (!online || sel.Host.Remote) {
			if hdsPopItem(c, p, "reconnect", hdsIRefreshCw, i18n.T("herdr.sidebar.reconnect", "Reconnect"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				if sel.Host.Remote {
					s.reg.Reconnect(sel.Host.ID)
				} else {
					sel.Store.Kick()
				}
			}
		}
		hdsPopSep(c, p)
		if project != nil && one == nil && sel.Store != nil {
			ws := *project
			sub("manage", hdsManageLabel(snap, sel.Host, &ws), func() { a.hdsManageItems(c, p, sel, ws, &s.moreMenu) })
		}
		sub("group", i18n.T("herdr.sidebar.groupAndSort", "Group and sort"), func() { a.hdsGroupItems(c, p, sel) })
	})
	if !s.moreMenu && !s.spaceMenu && (s.spaceQ != "" || s.spaceHi != -1) {
		s.spaceQ, s.spaceHi, s.spaceFocus = "", -1, false
	}
}

// hdsHeader is the row under the tabs with one workspace picked: its icon,
// its name, which opens the workspaces, and × back to all of them.
func (a *App) hdsHeader(c *ui.Context, p *theme.Palette, sel hdsSel) {
	ws := a.hdsOneSpace(sel)
	if ws == nil {
		return
	}
	ui.Row(c.Key("hds-space")).Shrink(0).Height(28).Margin(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
		a.hdsHeaderName(c, p, sel, ws)
	})
}

func (a *App) hdsHeaderName(c *ui.Context, p *theme.Palette, sel hdsSel, ws *herdr.Workspace) {
	s := &a.hds
	label := hdsWsTitle(sel.State.Snapshot, sel.Host, ws)
	// The icon stands in the rows' icon column and the name on their text.
	const over = (hdsRowMarkW - hdsRowAgentW) / 2.0
	hdsWsMark(c, p, a.hdsWsLookOf(sel, ws.ID), hdsRowMarkW, 1).Margin(0, w3Num(9, 8)-over-6, 0, hdsRowMarkX-over)
	b := ui.ButtonBase(c.Key("hds-space-btn")).Height(26).MinWidth(0).Shrink(1).Gap(4).Radius(mgRowRadius).Padding(0, 6).AlignItems(ui.Center).
		Label(label)
	if b.Hovered() || s.spaceMenu {
		b.Background(sbHoverFill(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Text(c, label).FontSize(mgText).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).
			TextAlign(ui.Start).MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
		ui.Icon(c, hdsIChevronDown).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
	})
	if b.Clicked() {
		s.spaceMenu = !s.spaceMenu
		s.moreMenu = false
		s.spaceQ, s.spaceHi, s.spaceFocus = "", -1, true
	}
	if b.RightClicked() {
		s.spaceMenu = false
		a.hdsWsMenu(sel, b, ws)
	}
	picked := *ws
	a.hdsMenuWithSubs(c, p, "hds-space-menu", b, &s.spaceMenu, &s.spacePres, false, func(sub hdsSubItem) {
		a.hdsSpaceMenuBody(c, p, sel, picked.ID, "hds-space", &s.spaceMenu, &s.spaceQ, &s.spaceHi, &s.spaceFocus, hdsSpaceMarks)
		hdsPopSep(c, p)
		sub("manage", hdsManageLabel(sel.State.Snapshot, sel.Host, &picked), func() { a.hdsManageItems(c, p, sel, picked, &s.spaceMenu) })
	})
	ui.Box(c).Grow(1)
	x := a.hdsIconButton(c, p, "hds-space-all", hdsIX, i18n.T("herdr.sidebar.wsAll", "All workspaces"), false, false, false)
	x.Tooltip(i18n.T("herdr.sidebar.wsAll", "All workspaces"))
	if x.Clicked() {
		s.spaceMenu = false
		a.hdsPickProject(sel, "")
		s.navScroll.Y = 0
	}
}

func hdsManageLabel(snap herdr.Snapshot, host *herdr.Host, ws *herdr.Workspace) string {
	return i18n.T("herdr.sidebar.manageWorkspace", "Manage {{name}}", "name", hdsWsTitle(snap, host, ws))
}

// hdsManageItems is what is done to one workspace.
func (a *App) hdsManageItems(c *ui.Context, p *theme.Palette, sel hdsSel, ws herdr.Workspace, open *bool) {
	item := func(key string, icon *ui.SVG, label string, fg ui.Color, do func()) {
		if hdsPopItem(c, p, key, icon, label, fg, false).Clicked() && *open {
			*open = false
			do()
		}
	}
	if sel.Host != nil {
		pinned := a.hdsIsWorkspacePinned(sel.Host.ID, ws)
		icon, label := sbIPin, i18n.T("herdr.menu.pin", "Pin")
		if pinned {
			icon, label = sbIPinFill, i18n.T("herdr.menu.unpin", "Unpin")
		}
		item("pinws", icon, label, p.Foreground, func() { a.hdsSetWorkspacePinned(sel.Host.ID, ws, !pinned) })
	}
	item("rename", hdsIPencil, i18n.T("herdr.menu.renameWorkspace", "Rename workspace…"), p.Foreground, func() {
		a.hdsAsk(&hdsPending{kind: "renameWorkspace", ws: ws})
	})
	item("folders", cmpFolderOpen, i18n.T("herdr.menu.folders", "Folders…"), p.Foreground, func() { a.hdsOpenFolders(ws) })
	if ws.GitRepo {
		item("worktree", hdciGitBranch, i18n.T("herdr.menu.worktree", "Worktree…"), p.Foreground, func() { a.hdsOpenWorktree(ws) })
	}
	if sel.State.Muted != nil {
		muted := sel.State.Muted[ws.ID]
		icon, label := hdsIBellOff, i18n.T("herdr.menu.muteWorkspace", "Mute notifications")
		if muted {
			icon, label = hdsIBell, i18n.T("herdr.menu.unmuteWorkspace", "Unmute notifications")
		}
		item("mute", icon, label, p.Foreground, func() { a.hdsMuteWorkspace(sel.Store, ws, !muted) })
	}
	hdsPopSep(c, p)
	if ws.WorktreeOf != "" {
		item("remove-worktree", luTrash2, i18n.T("herdr.menu.removeWorktree", "Remove worktree…"), p.Destructive, func() {
			a.hdsAsk(&hdsPending{kind: "closeWorktree", ws: ws})
		})
	}
	item("close", hdsIX, i18n.T("herdr.menu.closeWorkspace", "Close workspace…"), p.Destructive, func() {
		a.hdsAsk(&hdsPending{kind: "closeWorkspace", ws: ws})
	})
}

// hdsGroupItems is how the list is laid out: its groups, how a workspace is
// switched, and the workspaces' order.
func (a *App) hdsGroupItems(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	if !a.hdsTreeOn() { // folders are the grouping
		hdsSection(c, p, i18n.T("herdr.sidebar.grouping", "Grouping"), 3.25)
		if hdsPopTick(c, p, "grp-status", i18n.T("herdr.sidebar.groupByStatus", "Group by status"), !s.byWorkspace && !s.bySmart).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsSetGrouping(false, false)
		}
		if hdsPopTick(c, p, "grp-ws", i18n.T("herdr.sidebar.groupByWorkspace", "Group by workspace"), s.byWorkspace && !s.bySmart).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsSetGrouping(true, false)
		}
		if hdsPopTick(c, p, "grp-smart", i18n.T("herdr.sidebar.groupBySmart", "Smart categories"), s.bySmart).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsSetGrouping(false, true)
		}
		if s.bySmart {
			if hdsPopItem(c, p, "grp-reclassify", hdsIRefreshCw, i18n.T("sidebar.smart.reclassify", "Reclassify"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsSmartClassify(sel, "recluster")
			}
		}
	}
	if len(sel.State.Snapshot.Workspaces) > 1 || a.hdsTreeOn() {
		if !a.hdsTreeOn() {
			hdsPopSep(c, p)
		}
		a.hdsWsStyleItems(c, p)
		hdsPopSep(c, p)
		a.hdsSpaceSortItems(c, p)
	}
}

// ---- a menu whose items open more beside it ----

// hdsSubItem draws an item that opens a second menu, built by body.
type hdsSubItem func(key, label string, body func())

// hdsMenuWithSubs shows a menu under anchor, at its start or end. It is an
// overlay and not a popover (hdsPopover): a press in the menu beside it
// would be a press outside a popover, and close it.
func (a *App) hdsMenuWithSubs(c *ui.Context, p *theme.Palette, id string, anchor ui.Element, open *bool, pres *presence, end bool, items func(hdsSubItem)) {
	s := &a.hds
	o := *open
	if !pres.shown(o) {
		if s.filterSubOf == id {
			s.filterSubOf, s.filterSub = "", ""
			s.filterCoyote.reset()
			m1SubReset(id)
		}
		return
	}
	if s.filterSubOf != id {
		s.filterSubOf, s.filterSub = id, ""
		s.filterCoyote.reset()
	}
	at := anchor.Bounds()
	ui.Overlay(c, func() {
		ww, wh := c.Size()
		panel := menuPanel(ui.Column(c.Key(id)), p, hdsFilterMenuW).Absolute().Role(ui.RoleMenu)
		x, ox := at.X, float32(0)
		if end {
			x, ox = at.X+at.W-hdsFilterMenuW, 1
		}
		x = max(6, min(x, ww-hdsFilterMenuW-6))
		panel.Left(x).Top(mrCtxClampY(wh, at.Y+at.H+3.25, panel.LayoutBounds().H))
		pres.radix(panel, o, 0, -slide, ox, 0)
		hover := s.filterCoyote.over(c, panel, &s.filterSub)
		var subAt ui.Rect
		var subBody func()
		panel.Children(func() {
			items(func(key, label string, body func()) {
				b := hdsPopItemWith(c, p, key, luSlidersHorizontal, label, p.Foreground, false, func() {
					ui.Icon(c, sbIChevronRight).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
				})
				hover.trigger(key, b, o)
				if s.filterSub == key {
					b.Background(p.Muted)
					subAt, subBody = b.Bounds(), body
				}
			})
		})
		hover.rest(o)
		var sub ui.Element
		if o && subBody != nil && subAt.W > 0 {
			sub = ctxMenuPanel(c, id+"-sub", p, hdsFilterSubW).Absolute().Left(x + hdsFilterMenuW - 4).Top(subAt.Y).Children(subBody)
			m1SubPlace(c, id, s.filterSub, sub, subAt, x+hdsFilterMenuW-4, subAt.Y)
		} else {
			m1SubGone(id)
		}
		hover.panel(sub)
		if o && panel.OverlayShortcut(0, ui.KeyEscape) {
			*open = false
		}
		// A press on the button that opened it is the button's: it closes.
		if o && !anchor.Hovered() && panel.PressedOutside() && (sub == (ui.Element{}) || sub.PressedOutside()) {
			*open = false
		}
	})
}

func hdsPopCheck(c *ui.Context, p *theme.Palette) {
	ui.Icon(c, hdsICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
}

func hdsPopCount(c *ui.Context, p *theme.Palette, n int) {
	ui.Text(c, strconv.Itoa(n)).Shrink(0).FontSize(11).LineHeight(1.2).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
}
