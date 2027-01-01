package app

import (
	"iter"
	"math"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// sbMenuState is an open thread context menu: the row and the pointer.
type sbMenuState struct {
	threadID string
	x, y     float32
	footer   bool // GTD's Batch Actions button: no summarize item
	key      bool // opened from the keyboard: focus goes back to the row (ux20_menukeys.go)
	inst     any  // the GTD list item it opened on: a thread shows in several sections
	brief    bool // on the herdr side, a Legion's chat (legion_gone.go)
}

// sbWsMenuState is an open project-header context menu.
type sbWsMenuState struct {
	wsID string
	x, y float32
}

func (a *App) sbOpenMenu(id string, x, y float32) {
	if a.renaming != "" {
		if a.sb.renameFor == a.renaming {
			return // a live rename field: its blur saves it first
		}
		// A rename no field ever took up (its row isn't drawn) would
		// otherwise turn every right click away until a restart
		// (Discord: Festria).
		a.renaming = ""
	}
	a.sb.menu = &sbMenuState{threadID: id, x: x, y: y}
	a.sb.subOpen = ""
	a.armedDelete = ""
	a.cgLoad(a.client, id) // one given on a phone or in another window
}

const (
	sbMenuItemPadX   = 6.5
	sbMenuItemIcon   = 14
	sbMenuItemGap    = 6.5
	sbMenuWidthSlack = 4 // rounding + DirectWrite/CoreText CJK metric headroom
)

// sbMenuItem is ContextMenuItem: px-2 py-1.5, gap-2, a 14px icon and
// text-sm that wraps (w-48 menus wrap "Remove from Favorites"), mb 1.625
// under the next item; hover bg-muted.
func sbMenuItem(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color, trailing func()) ui.Element {
	return sbMenuItemSized(c, p, key, icon, sbMenuItemIcon, iconFg, label, fg, trailing)
}

// sbMenuItemSingleLine is sbMenuItem with single-line ellipsis truncation so
// dynamic project, branch, and space labels never wrap onto a second line with
// an orphan character even if they hit ux40MenuMax (Discord: WuSix).
func sbMenuItemSingleLine(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color, trailing func()) ui.Element {
	return sbMenuItemBuild(c, p, key, icon, sbMenuItemIcon, iconFg, label, fg, trailing, true)
}

// sbMenuItemSized is sbMenuItem with the icon's size: an svg Radix lets
// shrink renders smaller beside a label that wraps.
func sbMenuItemSized(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, iconSize float32, iconFg ui.Color, label string, fg ui.Color, trailing func()) ui.Element {
	return sbMenuItemBuild(c, p, key, icon, iconSize, iconFg, label, fg, trailing, false)
}

func sbMenuItemBuild(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, iconSize float32, iconFg ui.Color, label string, fg ui.Color, trailing func(), singleLine bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).MinHeight(26).Radius(radiusSm).Padding(4.875, sbMenuItemPadX).Gap(sbMenuItemGap).AlignItems(ui.Center).Label(label).Margin(0, 0, 1.625, 0).
		FocusRing(false) // the keyboard's item is highlighted as the pointer's is
	if b.Hovered() || b.FocusVisible() {
		b.Background(p.Muted)
		if fg = w3MenuHover(b, fg); w3On() { // w3_retro.go
			iconFg = fg
		}
	}
	return b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(iconFg).Shrink(0)
		}
		txt := ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
		if singleLine {
			txt.SingleLine().Ellipsis("…")
		}
		if trailing != nil {
			trailing()
		}
	})
}

// sbMenuPos places a context menu as Radix does: at the integer pointer,
// 2 right, flipped inside the window.
func sbMenuPos(c *ui.Context, x, y, w, h float32) (float32, float32) {
	ww, wh := c.Size()
	x, y = float32(math.Floor(float64(x)))+2, float32(math.Floor(float64(y)))
	if x+w > ww-4 {
		x = ww - 4 - w
	}
	if h > 0 && y+h > wh-4 {
		y = max(4, wh-4-h)
	}
	return x, y
}

// sbThreadMenu is the rows' context menu for the current mode, with the
// delete, batch-delete and project-delete confirms. It replaces the old
// threadMenu (overlays.go hooks here).
func (a *App) sbThreadMenu(c *ui.Context, p *theme.Palette) bool {
	a.sbInit()
	s := &a.sb
	a.sbConfirms(c, p)
	a.sbWsMenu(c, p)
	a.sbPinMenu(c, p)
	a.sbGtdMenu(c, p)
	open := s.menu != nil
	if open {
		s.menuShown = *s.menu
	}
	if !s.menuPres.shown(open) {
		m1SubReset("sb") // m1_submenu.go
		a.sbSubCoyote.reset()
		return true
	}
	m := &s.menuShown
	t := a.threadByID(m.threadID)
	if t == nil {
		s.menu, s.menuPres = nil, presence{}
		m1SubReset("sb")
		return true
	}
	gtd := a.sidebarMode == "gtd"
	proj := a.sidebarMode == "project"
	batch := a.selectMode && a.selected[t.ID]
	w := float32(156)
	if gtd {
		w = 182
	}
	if t.ID == a.sb.pers.id && !a.selectMode {
		w = 196 // Alma's card: New conversation, Past conversations (d6_persona.go)
	}
	var newInLbl string
	if !batch {
		if lbl, ok := a.ux40NewLabelFit(c, t); ok {
			newInLbl = lbl
			w = ux40MenuWidth(c, w, lbl)
		}
	}
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-thread-menu", p, w)
		h := panel.LayoutBounds().H
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, h) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		s.menuPres.radix(panel, open, dx, 0, .5, .5)
		var subAt ui.Rect
		panel.FocusGroup(ui.Vertical) // ↑↓ Home End among the items (ux20_menukeys.go)
		panel.Children(func() {
			close := func() { a.ux20MenuClosed(); s.menu = nil; s.subOpen = ""; a.sbSubCoyote.reset() }
			first := true
			px, py, ptrOK := panel.PointerPosition()
			if ptrOK {
				pb := panel.Bounds()
				px += pb.X
				py += pb.Y
			}
			now := c.Now()
			itemEl := func(b ui.Element, key string) bool {
				a.ux20MenuItemFocus(b, key, &first)
				if b.Hovered() && s.subOpen != "" {
					// Coyote time: hold the open submenu while the pointer
					// glides diagonally through the safe triangle toward it.
					if a.sbSubCoyote.shouldHold(now, px, py, ptrOK) {
						a.sbSubCoyote.again(c)
					} else {
						s.subOpen = ""
						a.sbSubCoyote.reset()
					}
				}
				return b.Clicked() && open
			}
			item := func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool {
				return itemEl(sbMenuItem(c, p, key, icon, iconFg, label, fg, nil), key)
			}
			itemSingle := func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool {
				return itemEl(sbMenuItemSingleLine(c, p, key, icon, iconFg, label, fg, nil), key)
			}
			sub := func(key string, icon *ui.SVG, label string) {
				b := sbMenuItem(c, p, key, icon, p.Foreground, label, p.Foreground, func() {
					ui.Icon(c, sbIChevronRight).Size(14, 14).TextColor(p.Foreground).Shrink(0)
				})
				a.ux20MenuItemFocus(b, key, &first)
				if s.subOpen == key {
					b.Background(p.Muted)
					subAt = b.Bounds()
				}
				if b.Clicked() && open {
					s.subOpen = key
					a.sbSubCoyote.noteTrigger(key, px, py, ptrOK)
				} else if b.Hovered() && open {
					if s.subOpen == "" || s.subOpen == key || !a.sbSubCoyote.shouldHold(now, px, py, ptrOK) {
						s.subOpen = key
						a.sbSubCoyote.noteTrigger(key, px, py, ptrOK)
					} else {
						a.sbSubCoyote.again(c)
					}
				}
				a.ux20SubKeys(b, key, open)
			}
			if m.brief {
				a.lgBriefMenuItems(c, p, t, item, close) // legion_gone.go
				return
			}
			if gtd && a.selectMode && a.selected[t.ID] {
				a.sbBatchMenuItems(c, p, item, sub, close)
				return
			}
			if a.selectMode && a.selected[t.ID] {
				a.mvBatchItems(c, p, item, sub, close) // sidebar_move.go
				return
			}
			a.persMenuItems(c, p, t, item, sub, close) // d6_persona.go
			if gtd && !a.selectMode {
				if item("sel", luSquareCheckBig, p.Foreground, i18n.T("sidebar.gtd.selectMode", "Select Mode"), p.Foreground) {
					a.sbEnterSelect(t.ID, m.inst)
					close()
				}
				menuSeparator(c, p)
			}
			if item("find", luTextSearch, p.Foreground, i18n.T("sidebar.contextMenu.findInThread", "Find in chat"), p.Foreground) { // ux43_find_item.go
				a.ux43Find(t)
				close()
			}
			// Alma's card shows Alma's name, not the chat's: nothing there to rename.
			// A bot's own chat goes by the bot's (Edit Bot… changes it).
			botNamed := a.botTitled(t.ID) != nil
			if !a.persThread(t.ID) && !botNamed && item("rename", luPencil, p.Foreground, i18n.T("sidebar.contextMenu.rename", "Rename"), p.Foreground) {
				a.renaming, a.renameText = t.ID, sbTitle(t)
				close()
			}
			// Named by the model from what the chat says, beside Rename
			// rather than under More (Discord: lxcontract).
			if !sbIsCron(t) && !botNamed && item("regen-title", ux23ISparkles, p.Foreground, i18n.T("sidebar.contextMenu.regenerateTitle", "Regenerate title"), p.Foreground) {
				a.ux23RegenTitle(t.ID) // ux23_title.go
				close()
			}
			if s.toolGrants[t.ID] && item("revoke-tools", luShieldCheck, p.Foreground, i18n.T("sidebar.contextMenu.revokeTools", "Revoke Tool Access"), p.Foreground) {
				a.cgRevoke(t.ID) // chat_grants.go
				close()
			}
			sub("copy", luCopy, i18n.T("sidebar.contextMenu.copy", "Copy")) // ux37_copy_thread.go
			if !gtd && item("link", luLink2, p.Foreground, i18n.T("sidebar.contextMenu.copyLink", "Copy Link"), p.Foreground) {
				a.sessionLinkCopy(t.ID) // session_link.go; GTD has it beside "Have Alma read this conversation"
				close()
			}
			sub("export", apIDownload, i18n.T("sidebar.contextMenu.export", "Export")) // ex_thread_export.go
			if !a.qwQuickChat() {
				on := a.threadUnread(t.ID)
				if item("unread", luMailDot, p.Foreground, ux36Label(on, 1), p.Foreground) { // ux36_mark_unread.go
					a.ux36SetUnread([]string{t.ID}, !on)
					close()
				}
			}
			if a.nwCan() && item("window", nwIAppWindow, p.Foreground, i18n.T("sidebar.contextMenu.openInNewWindow", "Open in New Window"), p.Foreground) {
				a.nwOpen(t.ID) // nw_window.go
				close()
			}
			// Split view, as dragging the row to the chat's edge or ⌘↵ in
			// the palette does (chatview_split.go): beside the open thread.
			if a.nwCan() && a.current != "" && t.ID != a.current {
				if item("split-right", cvsiColumns2, p.Foreground, i18n.T("chat.splitPane.openRight", "Open on the right"), p.Foreground) {
					a.cvSplitDrop(a.current, t.ID, "right")
					close()
				}
				if item("split-bottom", cvsiRows2, p.Foreground, i18n.T("chat.splitPane.openBottom", "Open below"), p.Foreground) {
					a.cvSplitDrop(a.current, t.ID, "bottom")
					close()
				}
			}
			favIcon, favFg := luStar, p.Foreground
			favLabel := i18n.T("sidebar.contextMenu.favorite", "Add to Favorites")
			if t.IsFavorited {
				favIcon, favFg = sbIStarFill, sbAmber.Alpha(0.5)
				favLabel = i18n.T("sidebar.contextMenu.unfavorite", "Remove from Favorites")
			}
			if item("fav", favIcon, favFg, favLabel, p.Foreground) {
				a.sbToggleFavorite(t.ID)
				close()
			}
			if !sbIsCron(t) {
				sub("snooze", sbIClock, i18n.T("sidebar.snooze.menu", "Snooze")) // ux28_snooze.go
			}
			if a.sbMoreCount(c, p, t) > 0 {
				sub("more", luEllipsis, i18n.T("chat.messageMenu.more", "More")) // the rarely used rest
			}
			if proj {
				pinned := t.SidebarPinSlot != nil
				switch {
				case pinned:
					if item("pin", sbIPinFill, p.Primary, i18n.T("sidebar.pinned.unpin", "Unpin from sidebar"), p.Foreground) {
						a.sbSetPin(t.ID, 0)
						close()
					}
				case a.sbFreePinSlot() > 0:
					if item("pin", sbIPin, p.Foreground, i18n.T("sidebar.pinned.pin", "Pin to sidebar"), p.Foreground) {
						a.sbSetPin(t.ID, a.sbFreePinSlot())
						close()
					}
				default:
					sub("pin", sbIPin, i18n.T("sidebar.pinned.pin", "Pin to sidebar"))
				}
			}
			if gtd {
				menuSeparator(c, p)
				sub("status", sbIListTodo, i18n.T("sidebar.gtd.setStatus", "Set Status"))
				if len(a.sb.lp.labels.list) > 0 {
					sub("labels", sbITag, i18n.T("sidebar.gtd.setLabels", "Set Labels"))
				}
				menuSeparator(c, p)
				// The two-line label squeezes the unshrunk Compass to ~11.25.
				summ := sbMenuItemSized(c, p, "summ", sbICompass, 11.25, p.Foreground, i18n.T("sidebar.gtd.summarize", "Have Alma read this conversation"), p.Foreground, nil)
				if itemEl(summ, "summ") {
					a.sbSummarize([]string{t.ID})
					close()
				}
				if item("link", luLink2, p.Foreground, i18n.T("sidebar.contextMenu.copyLink", "Copy Link"), p.Foreground) {
					a.sessionLinkCopy(t.ID) // session_link.go
					close()
				}
				menuSeparator(c, p)
			} else {
				menuSeparator(c, p)
				if item("sel", luSquareCheckBig, p.Foreground, i18n.T("sidebar.contextMenu.selectMode", "Select Mode"), p.Foreground) {
					a.sbEnterSelect(t.ID, t.ID)
					close()
				}
			}
			if newInLbl != "" {
				if itemSingle("newin", luSquarePen, p.Foreground, newInLbl, p.Foreground) { // ux39_project_scope.go
					a.sbNewThreadIn(*t.WorkspaceID)
					close()
				}
			}
			if a.mvBusy(t) { // sidebar_move.go: dimmed, not gone, while a turn runs
				// No tooltip: it would sit over the item above; a click says why.
				b := sbMenuItem(c, p, "move", luFolderInput, p.MutedForeground, mvLabel(), p.MutedForeground, nil).Opacity(.6).Cursor(ui.CursorNotAllowed)
				if itemEl(b, "move") {
					a.showToast(mvBusyLabel())
				}
			} else if a.mvOffer(t) {
				sub("move", luFolderInput, mvLabel()) // sidebar_move.go
			}
			if !a.persThread(t.ID) && !sbIsCron(t) {
				sub("group", luLayers, i18n.T("sidebar.groups.group", "Group")) // sb_groups.go
				if a.sidebarMode == "smart" || len(a.sb.smart.state.Categories) > 0 {
					sub("smartcat", ux23ISparkles, i18n.T("sidebar.smart.moveToCategory", "Smart category"))
				}
			}
			if a.ux47Offer(t) {
				if item("discard-draft", luX, p.Foreground, i18n.T("sidebar.contextMenu.discardDraft", "Discard draft"), p.Foreground) { // ux47_discard_draft.go
					a.ux47Discard(t.ID)
					close()
				}
			}
			if !gtd && a.ux38CanArchive(t) {
				if item("archive", sbIArchive, p.Foreground, i18n.T("sidebar.contextMenu.archive", "Archive"), p.Foreground) { // ux38_archive.go
					a.ux38Archive(t.ID)
					close()
				}
			}
			del := sbMenuItem(c, p, "del", luTrash2, p.Destructive, i18n.T("sidebar.contextMenu.delete", "Delete"), p.Destructive, nil).Margin(0)
			a.ux20MenuItemFocus(del, "del", &first)
			if del.Clicked() && open {
				a.sbMenuDelete(t.ID)
			}
		})
		subPanel := ui.Element{}
		if s.subOpen != "" && open && subAt.W > 0 {
			key := s.subOpen // a pick closes it as it builds; it is placed by the key it was built under
			subPanel = a.sbSubMenu(c, p, t, x+w-4, subAt.Y)
			m1SubPlace(c, "sb", key, subPanel, subAt, x+w-4, subAt.Y) // m1_submenu.go: flip, shift, enter; top on the trigger's (Radix align start)
			if sb := subPanel.Bounds(); sb.W > 0 {
				a.sbSubCoyote.subRect = sb
			}
			if subPanel.Hovered() {
				a.sbSubCoyote.pendingDrop = false
			}
		} else {
			m1SubGone("sb")
		}
		a.m1SbSubGhost(c, p, t) // m1_submenu.go: the closed submenu's animate-out
		if open && panel.OverlayShortcut(0, ui.KeyEscape) {
			a.ux20MenuClosed()
			s.menu, s.subOpen = nil, ""
		}
		if open && panel.PressedOutside() && (subPanel == ui.Element{} || subPanel.PressedOutside()) {
			s.menu, s.subOpen = nil, ""
		}
		a.ux20MenuArrows(panel, subPanel, open)
	})
	return true
}

// sbMenuDelete is the menu's Delete.
func (a *App) sbMenuDelete(id string) {
	s := &a.sb
	if sbDelConfirmOn() { // sb_delskip.go
		s.delID, s.delSkip = id, false
	} else {
		a.sbDeleteRow(id) // "Don't ask again" was ticked: straight to Recently Deleted
	}
	s.menu, s.subOpen = nil, "" // the confirm takes the focus
}

// sbSubMenu is the open submenu: Set Status, Set Labels, or which pinned
// thread to replace.
func (a *App) sbSubMenu(c *ui.Context, p *theme.Palette, t *api.Thread, x, y float32) ui.Element {
	s := &a.sb
	w := float32(104)
	fixed := s.subOpen == "pin" || s.subOpen == "move" || s.subOpen == "bmove" || s.subOpen == "group" || s.subOpen == "bgroup" || s.subOpen == "smartcat" || s.subOpen == "ppast"
	if fixed {
		w = 208
	}
	var scopeLbl string
	if s.subOpen == "more" {
		if lbl, ok := a.ux39MenuLabelFit(c, t); ok {
			scopeLbl = lbl
			w = ux40MenuWidth(c, w, lbl)
		}
	}
	sp := ctxMenuPanel(c, "sb-sub-"+s.subOpen, p, 0).MinWidth(w).Absolute().Left(x).Top(y)
	if fixed {
		sp.Width(w)
	} else {
		sp.Width(ui.Auto)
		if s.subOpen == "more" {
			sp.MaxWidth(ux40MenuMax)
		}
	}
	sp.FocusGroup(ui.Vertical)
	sp.Children(func() {
		close := func() { a.ux20MenuClosed(); s.menu, s.subOpen = nil, "" }
		fs := a.ux20SubFirst() // ux20_menukeys.go: the keyboard's first stop
		check := func() {
			ui.Icon(c, sbICircleCheck).Size(12, 12).TextColor(p.Primary).Shrink(0).MarginStart(6.5)
		}
		switch s.subOpen {
		case "snooze":
			a.ux28SubMenu(c, p, t, fs, close)
		case "ppast":
			a.persPastSub(c, p, fs, close) // d6_persona.go
		case "more":
			a.sbMoreItems(c, p, t, func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool {
				if key == "scope" {
					if scopeLbl != "" {
						label = scopeLbl
					}
					return fs(sbMenuItemSingleLine(c, p, key, icon, iconFg, label, fg, nil)).Clicked()
				}
				return fs(sbMenuItem(c, p, key, icon, iconFg, label, fg, nil)).Clicked()
			}, func(key string, icon *ui.SVG, label string, on bool) bool {
				return fs(sbMenuItem(c, p, key, icon, p.Foreground, label, p.Foreground, func() {
					if on {
						ui.Icon(c, luCheck).Size(14, 14).TextColor(p.Foreground).Shrink(0)
					}
				})).Clicked()
			}, close)
		case "copy":
			a.ux37SubMenu(c, p, t, fs, close)
		case "export":
			a.exSubMenu(c, p, t, fs, close)
		case "move", "bmove": // sidebar_move.go
			ids, cur := []string{t.ID}, a.mvCurrent(t)
			if s.subOpen == "bmove" {
				ids, cur = a.sbSelectedIDs(), ""
			}
			a.mvItems(c, p, cur, a.mvAnyInProject(ids), func(_ string, b ui.Element) ui.Element { return fs(b) }, func(id string) {
				a.mvMove(ids, id)
				close()
			})
		case "group", "bgroup": // sb_groups.go
			ids := []string{t.ID}
			if s.subOpen == "bgroup" {
				ids = a.sbSelectedIDs()
			}
			a.sbGroupSubMenuItems(c, p, ids, fs, close)
		case "smartcat": // sidebar_smart.go
			a.sbSmartSubMenuItems(c, p, t.ID, fs, close)
		case "status":
			cur := sbThreadMeta(t).GtdStatus
			for _, st := range sbGtdStatuses {
				if st.id == "archived" && a.ux38AllWorking([]string{t.ID}) {
					fs(sbMenuItem(c, p, st.id, st.icon, p.MutedForeground, i18n.T(st.key, st.en), p.MutedForeground, nil)).Opacity(.6).Cursor(ui.CursorNotAllowed)
					continue
				}
				on := cur == st.id
				fg := p.Foreground
				var tr func()
				if on {
					fg, tr = p.Primary, check
				}
				if fs(sbMenuItem(c, p, st.id, st.icon, fg, i18n.T(st.key, st.en), p.Foreground, tr)).Clicked() {
					a.sbSetStatus([]string{t.ID}, st.id)
					close()
				}
			}
		case "bstatus":
			for _, st := range sbGtdStatuses {
				if st.id == "archived" && a.ux38AllWorking(a.sbSelectedIDs()) {
					fs(sbMenuItem(c, p, st.id, st.icon, p.MutedForeground, i18n.T(st.key, st.en), p.MutedForeground, nil)).Opacity(.6).Cursor(ui.CursorNotAllowed)
					continue
				}
				if fs(sbMenuItem(c, p, st.id, st.icon, p.Foreground, i18n.T(st.key, st.en), p.Foreground, nil)).Clicked() {
					a.sbSetStatus(a.sbSelectedIDs(), st.id)
					close()
				}
			}
		case "blabels":
			for _, lb := range a.sbSortedLabels() {
				if fs(a.sbLabelItem(c, p, lb, nil)).Clicked() {
					a.sbToggleLabel(a.sbSelectedIDs(), lb.ID)
					close()
				}
			}
		case "labels":
			has := map[string]bool{}
			for _, id := range sbThreadMeta(t).LabelIDs {
				has[id] = true
			}
			for _, lb := range a.sbSortedLabels() {
				var tr func()
				if has[lb.ID] {
					tr = check
				}
				b := ui.ButtonBase(c.Key(lb.ID)).MinHeight(26).Radius(radiusSm).Padding(4.875, 6.5).Gap(6.5).AlignItems(ui.Center).Label(lb.Name).Margin(0, 0, 1.625, 0).FocusRing(false)
				fs(b)
				if b.Hovered() || b.FocusVisible() {
					b.Background(p.Muted)
				}
				b.Children(func() {
					ui.Box(c).Size(9.75, 9.75).Radius(4.875).Background(ui.Hex(lb.Color)).Shrink(0)
					ui.Text(c, lb.Name).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).NoWrap()
					if tr != nil {
						tr()
					}
				})
				if b.Clicked() {
					a.sbToggleLabel([]string{t.ID}, lb.ID)
					close()
				}
			}
		case "pin":
			ui.Text(c, i18n.T("sidebar.pinned.replaceTitle", "Choose a pinned thread to replace")).Padding(4.875, 6.5).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
			for i, pt := range a.sbPinned() {
				if pt == nil {
					continue
				}
				slot := i + 1
				if fs(sbMenuItem(c, p, "slot"+strconv.Itoa(slot), sbIPin, p.MutedForeground, sbTitle(pt), p.Foreground, nil)).Clicked() {
					a.sbSetPin(t.ID, slot)
					close()
				}
			}
		}
	})
	a.ux20SubBack(sp)
	return sp
}

// sbEnterSelect starts Select Mode with id picked, anchored at key.
func (a *App) sbEnterSelect(id string, key any) {
	a.ux21OwnMove()
	a.selectMode, a.selected = true, map[string]bool{id: true}
	a.sb.selAnchor, a.sb.selFromAt = key, time.Time{}
	// Select Mode hides the rows above the projects. One of those can be
	// folded away in its project, where the tick would be out of sight.
	if a.sidebarMode == "project" && !slices.ContainsFunc(a.sb.projItems, func(it sbProjItem) bool {
		t := a.sbThread(it.ti)
		return it.kind == sbPKRow && t != nil && t.ID == id
	}) {
		a.sb.revealID = id
		a.sb.proj.rev++
	}
}

func (a *App) sbLeaveSelect() {
	a.ux21OwnMove()
	a.selectMode, a.selected = false, map[string]bool{}
}

// sbClickSelects starts Select Mode on Cmd-click (Ctrl off macOS).
func (a *App) sbClickSelects(c *ui.Context, row ui.Element, id string, key any) bool {
	if row.ClickModifiers()&ui.Cmd == 0 {
		return false
	}
	a.sbEnterSelect(id, key)
	b := row.Bounds()
	px, py, _ := row.PointerPosition()
	a.sb.selFromX, a.sb.selFromY, a.sb.selFromAt = b.X+px, b.Y+py, c.Now()
	return true
}

// sbPick toggles id in Select Mode, or selects the key span on Shift-click.
func (a *App) sbPick(c *ui.Context, row ui.Element, id string, key any, rows iter.Seq2[any, string]) {
	if c.Now().Sub(a.sb.selFromAt) < 500*time.Millisecond {
		b := row.Bounds()
		if px, py, _ := row.PointerPosition(); abs32f(b.X+px-a.sb.selFromX) <= 5 && abs32f(b.Y+py-a.sb.selFromY) <= 5 {
			return
		}
	}
	from := a.sb.selAnchor
	a.sb.selAnchor = key
	if c.Modifiers()&ui.Shift != 0 && from != nil {
		var span []string
		for k, tid := range rows {
			if len(span) > 0 || k == from || k == key {
				span = append(span, tid)
			}
			if (k == from && k == key) || (len(span) > 1 && (k == from || k == key)) {
				for _, tid := range span {
					a.selected[tid] = true
				}
				return
			}
		}
	}
	if a.selected[id] {
		delete(a.selected, id)
	} else {
		a.selected[id] = true
	}
}

// sbIsCron reports whether t is a routine's run the person never wrote in:
// not a chat to archive, snooze or group.
func sbIsCron(t *api.Thread) bool {
	m := sbThreadMeta(t)
	return m.IsCron && !m.CronFollowUp
}

// sbIsRun reports whether a routine started t, written in or not: never
// settled by itself, a lead, shared with the team or the main chat.
func sbIsRun(t *api.Thread) bool { return sbThreadMeta(t).IsCron }

// sbShareWithTeam is ShareWithTeamMenuItem's toggle.
func (a *App) sbShareWithTeam(id string, share bool) {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		var err error
		if share {
			err = c.SBShareThread(a.ctx, id)
		} else {
			err = c.SBUnshareThread(a.ctx, id)
		}
		a.update(func() {
			switch {
			case err != nil:
				a.showError(err.Error())
			case share:
				a.showSuccess(i18n.T("sidebar.contextMenu.sharedWithTeam", "Shared with the team"), "")
			default:
				a.showSuccess(i18n.T("sidebar.contextMenu.stoppedSharingWithTeam", "No longer shared with the team"), "")
			}
		})
	}()
}

// sbSummarize is handleSummarize: queue the threads for Alma to read.
func (a *App) sbSummarize(ids []string) {
	c := a.client
	if c == nil || len(ids) == 0 {
		return
	}
	go func() {
		q, sk, err := c.SBBackfillBriefs(a.ctx, ids)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			desc := ""
			if sk > 0 {
				desc = strconv.Itoa(q) + " / " + strconv.Itoa(len(ids))
			}
			a.pushToast(toastPlain, i18n.T("sidebar.gtd.summarizeQueued", "Queued — Alma will read them in the background"), desc)
		})
	}()
	a.sbLeaveSelect()
}

// sbConfirms are the AlertDialogs: one thread, the selection, a project, and group menu/dialog.
func (a *App) sbConfirms(c *ui.Context, p *theme.Palette) {
	a.sbGroupMenuView(c, p)
	a.sbGroupDialog(c, p)
	a.sbSmartOverlays(c, p)
	a.botsSidebarDeleteDialog(c, p)
	s := &a.sb
	if s.delID != "" {
		s.delShown = s.delID
	}
	g3AlertDialog(c, p, "sb-del", &s.delPres, s.delID != "", func() { s.delID = "" },
		i18n.T("sidebar.deleteConfirm.title", "Delete Thread"),
		i18n.T("sidebar.deleteConfirm.description", "This thread moves to Recently Deleted, where you can restore it within 30 days."),
		func() {
			ui.Row(c).Grow(1).AlignSelf(ui.Center).Children(func() {
				if sCheckbox(c, p, i18n.T("sidebar.deleteConfirm.dontAskAgain", "Don't ask again"), s.delSkip, false) {
					s.delSkip = !s.delSkip
				}
			})
			if g3AlertButton(c, p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				s.delID = ""
			}
			if g3AlertButton(c, p, true, i18n.T("common.delete", "Delete")).Clicked() && s.delID != "" {
				if s.delSkip {
					sbDelConfirmSet(false)
				}
				a.sbDeleteRow(s.delID)
				s.delID = ""
			}
		})
	n := 0
	for _, v := range a.selected {
		if v {
			n++
		}
	}
	g3AlertDialog(c, p, "sb-batch", &s.batchPres, s.batch, func() { s.batch = false },
		a1BatchDeleteTitle(a.sidebarMode == "gtd"), a1BatchDeleteDesc(a.sidebarMode == "gtd", n), // a1_main.go
		func() {
			if g3AlertButton(c, p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				s.batch = false
			}
			if g3AlertButton(c, p, true, i18n.T("common.delete", "Delete")).Clicked() && s.batch {
				a.sbmoBatchDelete() // staggered smoke, sidebar_sbmo.go
				a.sbTouch()
				s.batch = false
				a.sbLeaveSelect()
			}
		})
	if s.wsDel != nil {
		s.wsDelShown = *s.wsDel
	}
	desc := i18n.T("workspace.deleteKeepThreads.description", "This only removes the project from Alma. The project folder is not deleted.")
	if s.wsDelCount > 0 {
		desc = i18n.T("workspace.deleteKeepThreads.descriptionWithThreads", "", "count", s.wsDelCount)
	}
	g3AlertDialog(c, p, "sb-wsdel", &s.wsDelPres, s.wsDel != nil, func() { s.wsDel = nil },
		i18n.T("workspace.deleteKeepThreads.title", "Delete project “{{name}}”?", "name", s.wsDelShown.Name), desc,
		func() {
			if g3AlertButton(c, p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				s.wsDel = nil
			}
			if g3AlertButton(c, p, true, i18n.T("workspace.deleteKeepThreads.confirm", "Delete project")).Clicked() && s.wsDel != nil {
				a.sbDeleteWorkspace(s.wsDel.ID)
				s.wsDel = nil
			}
		})
	// The GTD label dialogs (create/edit, delete) from Settings' label UI.
	if a.sidebarMode == "gtd" {
		a.uiSLabelDialog(c, p, &s.lp)
		a.uiSDeleteDialog(c, p, &s.lp)
	}
}

func (a *App) sbDeleteWorkspace(id string) {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		err := c.DeleteWorkspace(a.ctx, id)
		a.update(func() {
			if err != nil {
				a.pushToast(toastError, i18n.T("workspace.deleteFailed", "Failed to delete project"), err.Error()) // ProjectSidebar
			}
			a.sbFetchWorkspaces()
			a.fetchThreads()
		})
	}()
}

// sbWsMenu is a project header's context menu (w-48): open the folder,
// filter its chats, delete the project.
func (a *App) sbWsMenu(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	open := s.wsMenu != nil
	if open {
		s.wsMenuLast = *s.wsMenu
	}
	if !s.wsMenuPres.shown(open) {
		return
	}
	ws := a.sbWorkspace(s.wsMenuLast.wsID)
	if ws == nil && s.wsMenuLast.wsID == sbUncat { // Uncategorized: only its workspace
		ws = &api.Workspace{ID: sbUncat, IsDefault: true, RemoteHostID: new(string)}
	}
	if ws == nil {
		s.wsMenu, s.wsMenuPres = nil, presence{}
		return
	}
	canOpen := ws.RemoteHostID == nil || *ws.RemoteHostID == ""
	openLabel := ""
	if canOpen {
		openLabel = i18n.T("workspace.openInExplorer", "Open in Explorer")
		if runtime.GOOS == "darwin" {
			openLabel = i18n.T("workspace.openInFinder", "Open in Finder")
		}
	}
	sps := a.ux72Spaces()
	in := a.ux72SpaceOf(ws.ID)
	w := float32(156)
	if openLabel != "" {
		w = ux40MenuWidth(c, w, openLabel)
	}
	if a.sidebarMode == "project" {
		trW := float32(13 + sbMenuItemGap)
		w = sbMenuWidthFor(c, w, i18n.T("settings.ui.projectThreadSortRecent", "Recent activity"), sbMenuItemIcon, trW, ux40MenuMax)
		w = sbMenuWidthFor(c, w, i18n.T("settings.ui.projectThreadSortManual", "Manual order"), sbMenuItemIcon, trW, ux40MenuMax)
	}
	for _, sp := range sps {
		var trW float32
		if sp.ID == in {
			trW = 13 + sbMenuItemGap // luCheck Size(13) + MarginStart(6.5)
		}
		w = sbMenuWidthFor(c, w, sp.Name, sbMenuItemIcon, trW, ux40MenuMax)
	}
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-ws-menu", p, w)
		x, y, dx := mrCtxPosC(c, s.wsMenuLast.x, s.wsMenuLast.y, w, panel.LayoutBounds().H) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		s.wsMenuPres.radix(panel, open, dx, 0, .5, .5)
		panel.Children(func() {
			if a.sidebarMode == "project" { // pa_projall.go
				icon, label := tfChevronsDownUp, i18n.T("sidebar.collapseAllProjects", "Collapse All Projects")
				all := a.paAllCollapsed()
				if all {
					icon, label = tfChevronsUpDown, i18n.T("sidebar.expandAllProjects", "Expand All Projects")
				}
				if sbMenuItem(c, p, "fold-all", icon, p.Foreground, label, p.Foreground, nil).Clicked() && open {
					a.paSetAll(!all)
					s.wsMenu = nil
				}
				menuSeparator(c, p)
			}
			if a.sidebarMode == "project" && ws.ID != sbUncat && !a.ux25ProjectFirst(ws.ID) { // ux25_projtop.go
				if sbMenuItem(c, p, "top", sbIPin, p.Foreground, i18n.T("workspace.moveToTop", "Move to top"), p.Foreground, nil).Clicked() && open {
					a.ux25MoveProjectTop(ws.ID)
					s.wsMenu = nil
				}
				menuSeparator(c, p)
			}
			if canOpen {
				if sbMenuItem(c, p, "open", sbIFolderOpen, p.Foreground, openLabel, p.Foreground, nil).Clicked() && open {
					openExternal("file://" + ws.Path)
					s.wsMenu = nil
				}
			}
			if a.sidebarMode == "project" { // sb_filter.go + z9_threadorder.go
				if canOpen {
					menuSeparator(c, p)
				}
				a.sbFilterMenu(c, p, ws.ID, open)
				menuSeparator(c, p)
				a.z9SortMenu(c, p, open)
				canOpen = true
			}
			if len(sps) > 0 { // ux72_spaces.go: move to a workspace
				if canOpen {
					menuSeparator(c, p)
				}
				ui.Text(c, i18n.T("sidebar.contextMenu.spaceMove", "Workspace")).Padding(4.875, 6.5).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
				for _, sp := range sps {
					var tr func()
					if sp.ID == in {
						tr = func() { ui.Icon(c, luCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0).MarginStart(6.5) }
					}
					if sbMenuItemSingleLine(c, p, "sp-"+sp.ID, luLayers, p.MutedForeground, sp.Name, p.Foreground, tr).Clicked() && open {
						to := sp.ID
						if sp.ID == in {
							to = ""
						}
						a.ux72Move(ws.ID, to)
						s.wsMenu = nil
					}
				}
				canOpen = true // the delete below goes under a separator
			}
			if tpTrustable(ws) { // trust_project.go (X: @fukui_wuzhi)
				if canOpen {
					menuSeparator(c, p)
				}
				on := a.tpTrusted(ws.ID)
				var tr func()
				if on {
					tr = func() { ui.Icon(c, luCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0).MarginStart(6.5) }
				}
				if sbMenuItem(c, p, "trust", luShieldCheck, p.Foreground, i18n.T("workspace.trustProject", "Trust this project"), p.Foreground, tr).Clicked() && open {
					a.tpSet(ws.ID, !on)
					s.wsMenu = nil
				}
				canOpen = true
			}
			if ids := a.ux38ProjectThreads(ws.ID); len(ids) > 0 && ws.ID != sbUncat { // ux38_archive.go
				if canOpen {
					menuSeparator(c, p)
				}
				if sbMenuItem(c, p, "archive", sbIArchive, p.Foreground, i18n.T("sidebar.contextMenu.archiveProject", "Archive All"), p.Foreground, nil).Clicked() && open {
					a.ux38ArchiveMany(ids)
					s.wsMenu = nil
				}
				canOpen = true
			}
			if !ws.IsDefault {
				if canOpen {
					menuSeparator(c, p)
				}
				if sbMenuItem(c, p, "del", luTrash2, p.Destructive, i18n.T("workspace.deleteKeepThreads.menu", "Delete project…"), p.Destructive, nil).Margin(0).Clicked() && open {
					w := *ws
					s.wsDel = &w
					s.wsDelCount = a.sbWsThreadCount(ws.ID)
					s.wsMenu = nil
				}
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.wsMenu = nil
		}
	})
}

// sbShortcuts are the sidebar's keys: Ctrl+Tab / Ctrl+Shift+Tab walk the
// threads, F2 renames the current one.
func (a *App) sbShortcuts(c *ui.Context) {
	if a.kbSShortcut(c, "nextThread", ui.Ctrl, ui.KeyTab) {
		a.sbNavigateRelative(1)
	}
	if a.kbSShortcut(c, "previousThread", ui.Ctrl|ui.Shift, ui.KeyTab) {
		a.sbNavigateRelative(-1)
	}
	if c.Shortcut(0, ui.KeyF2) && a.current != "" && a.renaming == "" && !a.persThread(a.current) {
		if t := a.threadByID(a.current); t != nil {
			a.renaming, a.renameText = t.ID, sbTitle(t)
		}
	}
	if c.Shortcut(0, ui.KeyEscape) {
		s := &a.sb
		switch {
		case s.menu != nil:
			s.menu, s.subOpen = nil, ""
		case s.wsMenu != nil:
			s.wsMenu = nil
		}
	}
}
