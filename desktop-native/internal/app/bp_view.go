package app

// The browser panel (preview/PreviewContainer.tsx, BrowserTabStrip.tsx):
// the tab strip and its menus, the control bar, the address bar and the
// page with its loading bar. artBrowserTab hands its body here.

import (
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bpBrowserTab draws the Browser tab; true when it did.
func (a *App) bpBrowserTab(c *ui.Context, p *theme.Palette, s *artState) bool {
	w := a.bpWorkspace(s.wsID)
	a.bpFollow(s, w)
	t := w.activeTab()
	if t.url != "" {
		if t.view != nil && t.view.IsDestroyed() {
			a.bpRebuildTab(w, t)
		} else if t.view == nil {
			a.bpEnsureView(w, t)
		}
	}
	ui.Column(c.Key("art-brw")).Grow(1).FillWidth().MinHeight(0).Background(p.Background).Children(func() {
		a.bpTabStrip(c, p, s, w)
		a.bpBar(c, p, s, w, t)
		ui.Column(c.Key("art-brw-body")).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
			if t.url != "" {
				a.bpPage(c, p, w, t)
				return
			}
			if s.brw.picking {
				a.artBrowserPicker(c, p, s)
				return
			}
			switch artPreviewStatus(s) {
			case "error":
				a.bpError(c, p, s)
			case "installing", "starting":
				a.artBrowserBooting(c, p, s)
			default:
				a.artBrowserIdle(c, p, s)
			}
		})
	})
	a.bpTabMenu(c, p, s, w)
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyT) {
		a.bpReopen(w) // ux16_reopen.go
	}
	// T3Code's preview.focusUrl is ⌘L in ux15_keys.go, which knows where
	// the focus ended up; preview.refresh: on macOS ⌘R is the View menu's
	// Reload (fa6ViewMenu), which comes here.
	a.bpS().shown = true
	if runtime.GOOS != "darwin" && c.Shortcut(ui.Cmd, ui.KeyR) && t.url != "" {
		a.bpReloadTab(w, t)
	}
	a.bpEnvDialogs(c, p)
	a.bpClearDataDialog(c, p) // bp_cleardata.go
	a.bpInspectTick(w, t)
	a.bzBrowserOverlays(c, p, w, t) // bz_browser.go: guest menu, selection strip
	return true
}

// bpFollow is the dev-server effect: once the server runs, its URL goes
// to the tab that has it, else the active blank tab, else a new tab.
func (a *App) bpFollow(s *artState, w *bpWs) {
	u := ""
	if s.preview != nil && s.preview.Status == "running" {
		u = s.preview.URL
	}
	if u == w.followed {
		return
	}
	w.followed = u
	if u == "" {
		return
	}
	for _, t := range w.tabs {
		if t.url == u {
			w.active = t.id
			return
		}
	}
	a.bpOpenURL(w, u, "user")
	s.brw.url = u
}

// bpRebuildTab drops and recreates t's native WebView controller/view while
// keeping its URL, title, environment, origin, and pin state intact.
func (a *App) bpRebuildTab(w *bpWs, t *bpTab) {
	if w == nil || t == nil || t.url == "" {
		return
	}
	t.gone = time.Time{}
	t.dead = false
	a.bpDropView(t)
	a.bpEnsureView(w, t)
}

// bpReloadTab is the Refresh button: the page again, or its view made.
func (a *App) bpReloadTab(w *bpWs, t *bpTab) {
	if t.dead || (t.view != nil && t.view.IsDestroyed()) { // its process died or controller closed: a new view
		a.bpRebuildTab(w, t)
		return
	}
	if t.view != nil {
		v := t.view
		t.loading = true
		if u := t.failed; u != "" { // the error page's: the address again (bp_loaderr.go)
			go func() { _ = v.Page().LoadURL(u) }()
			return
		}
		go v.Page().Reload()
	} else {
		a.bpEnsureView(w, t)
	}
}

// bpReloadShown reloads the page in the Preview tab when that is showing,
// reporting whether it did.
func (a *App) bpReloadShown() bool {
	if a.artOwner() == "" { // a thread's dock, or a herdr chat's (hd_art.go)
		return false
	}
	s := a.artS()
	if !s.open || s.tab != artTabPreview || s.wsID == "" {
		return false
	}
	w := a.bpWorkspace(s.wsID)
	t := w.activeTab()
	if t == nil || t.url == "" {
		return false
	}
	a.bpReloadTab(w, t)
	return true
}

// ---- tab strip ----

func (a *App) bpEnvColor(id string) (ui.Color, bool) {
	if id == "" {
		return ui.Color{}, false
	}
	for _, e := range a.bpEnvs() {
		if e.ID == id {
			return ui.Hex(e.Color), true
		}
	}
	return ui.Color{}, false
}

func (a *App) bpTabStrip(c *ui.Context, p *theme.Palette, s *artState, w *bpWs) {
	b := a.bpS()
	strip := ui.Row(c.Key("bp-strip")).FillWidth().Height(28).Shrink(0).Padding(0, 5).Gap(2).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.2)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
	stripW := max(0, strip.LayoutBounds().W-10-26) // minus horizontal padding, gaps, and + button
	strip.Children(func() {
		ui.ScrollHorizontal(c.Key("bp-strip-scroll")).Scrollbars(false).Shrink(1).MinWidth(0).Height(28).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				for _, t := range w.tabs {
					a.bpTabChip(c, p, s, w, t, stripW, len(w.tabs))
				}
			})
		})
		plus := ui.ButtonBase(c.Key("bp-plus")).Size(20, 20).Shrink(0).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
			Label(i18n.T("artifactsUi.newTab", "New tab")).Tooltip(i18n.T("artifactsUi.newTab", "New tab"))
		pfg := bzPlusHover(plus, p) // bz_tabs.go
		plus.Transition(colorFade(hoverDuration))
		if plus.Clicked() {
			a.bpNewTabHere(w)
		}
		if plus.RightClicked() {
			bb := plus.Bounds()
			x, y, _ := plus.PointerPosition()
			b.menu = &bpMenu{x: bb.X + x, y: bb.Y + y}
		}
		plus.Children(func() { ui.Icon(c, bpIPlus).Size(11.375, 11.375).TextColor(pfg) })
		ui.Spacer(c)
	})
}

func (a *App) bpTabChip(c *ui.Context, p *theme.Palette, s *artState, w *bpWs, t *bpTab, stripW float32, tabCount int) {
	b := a.bpS()
	active := t.id == w.active
	label := bpTabLabel(t, i18n.T("artifactsUi.newTab", "New tab"))
	tip := a.bpTabTip(t, label) // bp_a3.go
	if bpAsleep(w, t) {
		tip = i18n.T("artifactsUi.tabAsleep", "Asleep") + " · " + tip
	}
	maxW := float32(168)
	if t.pinned {
		maxW = 128
	}
	chip := ui.ButtonBase(c.Key("bp-tab-"+t.id)).Height(21).Shrink(0).Gap(4.5).
		AlignItems(ui.Center).Radius(999).Border(1, ui.Color{}).Label(label).Tooltip(tip)
	hover := chip.Hovered()
	showX := active || hover || t.pinned
	capW, _ := adaptiveTabCap(stripW, tabCount, 54, maxW, 2, active || hover)
	capW = chip.AnimateWith("tw", capW, 150*time.Millisecond, twEaseOut)
	chip.MaxWidth(capW)
	if showX {
		chip.Padding(0, 4, 0, 8.5)
	} else {
		chip.Padding(0, 8.5, 0, 8.5)
	}
	switch {
	case active:
		chip.Background(p.Background).Border(1, p.Border)
	case hover:
		chip.Background(p.Muted.Alpha(0.6))
	}
	chip.Transition(colorFade(hoverDuration))
	if chip.Clicked() {
		w.active = t.id
	}
	if chip.MiddleClicked() { // middle-click closes, like a real browser
		a.bpUserClose(w, t.id)
	}
	if chip.RightClicked() {
		bb := chip.Bounds()
		x, y, _ := chip.PointerPosition()
		b.menu = &bpMenu{tabID: t.id, x: bb.X + x, y: bb.Y + y}
	}
	fg := p.MutedForeground
	if active || hover {
		fg = p.Foreground
	}
	chip.Children(func() {
		icon, ifg := bpIGlobe, fg.Alpha(0.75)
		switch {
		case t.loading:
			icon = bpILoader2
		case t.origin == "agent":
			icon = bpIBot
		}
		bpTabIcon(c, p, chip, w, t, icon, ifg) // bp_sleep.go: the leaf while asleep
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if t.pinned {
			a.bzUnpinBtn(c, p, s.wsID, w, t) // bz_tabs.go
		} else if showX {
			x := ui.ButtonBase(c.Key("x")).Size(13, 13).Shrink(0).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("artifactsUi.closeTab", "Close tab"))
			if x.Hovered() {
				x.Background(p.Muted)
			}
			if x.Clicked() {
				a.bpUserClose(w, t.id)
			}
			x.Children(func() { ui.Icon(c, bpIX).Size(9.5, 9.5).TextColor(p.MutedForeground) })
		}
		if col, ok := a.bpEnvColor(t.envID); ok {
			ui.Box(c).Absolute().Left(8).Right(8).Bottom(-1).Height(1.625).Radius(1).Background(col).IgnoreInput(true)
		}
	})
}

// bpEnvMenuItem is a menu row led by the environment's EnvDot.
func (a *App) bpEnvMenuItem(c *ui.Context, p *theme.Palette, key string, col ui.Color, label string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).MinHeight(26).Radius(radiusSm).Padding(4.875, 6.5).Gap(6.5).AlignItems(ui.Center).Label(label)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	return b.Children(func() {
		bpEnvDot(c, col, 6.5)
		ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).SingleLine().FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
	})
}

// bpTabMenu is the tab's (and the plus button's) context menu.
func (a *App) bpTabMenu(c *ui.Context, p *theme.Palette, s *artState, w *bpWs) {
	b := a.bpS()
	open := b.menu != nil
	if open {
		b.menuLast = *b.menu
	}
	if !b.menuPres.shown(open) {
		return
	}
	m := &b.menuLast
	if open {
		m = b.menu
	}
	t := w.find(m.tabID)
	if m.tabID != "" && t == nil {
		b.menu = nil
		return
	}
	envs := a.bpEnvs()
	envItems := func() {
		cur := ""
		if t != nil {
			cur = t.envID
		}
		pick := func(id string) {
			if t == nil {
				a.bpNewTab(w, id)
			} else {
				a.bpOpenInEnv(w, t, id)
			}
			b.menu = nil
		}
		if t == nil || cur != "" {
			if a.bpEnvMenuItem(c, p, "env-def", p.MutedForeground.Alpha(0.4), i18n.T("artifactsUi.envDefault", "Default")).Clicked() && open {
				pick("")
			}
		}
		for _, e := range envs {
			if t != nil && e.ID == cur {
				continue
			}
			e := e
			col, _ := a.bpEnvColor(e.ID)
			it := a.bpEnvMenuItem(c, p, "env-"+e.ID, col, e.Name)
			if it.Clicked() && open {
				pick(e.ID)
			}
		}
		menuSeparator(c, p)
		if sbMenuItem(c, p, "env-new", bpIPlus, p.Foreground, i18n.T("artifactsUi.envNewEllipsis", "New environment…"), p.Foreground, nil).Margin(0).Clicked() && open {
			b.menu = nil
			a.bpOpenEnvDialog(nil)
			b.envDlg.then = func(id string) { pick(id) } // the tab moves into (or "+" opens in) the new environment
		}
	}
	mw := a.bzTabMenuW(c, t) // bz_tabs.go: min-w-48, content-sized
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "bp-tab-menu", p, mw)
		x, y, dx := mrCtxPosC(c, m.x, m.y, mw, panel.LayoutBounds().H) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		b.menuPres.radix(panel, open, dx, 0, .5, .5)
		var subAnchor ui.Rect
		panel.Children(func() {
			if t == nil {
				envItems()
				return
			}
			px, py, ptrOK := panel.PointerPosition()
			if ptrOK {
				pb := panel.Bounds()
				px += pb.X
				py += pb.Y
			}
			now := c.Now()
			pinLabel, pinIcon := i18n.T("artifactsUi.pinTab", "Pin tab"), bpIPin
			if t.pinned {
				pinLabel, pinIcon = i18n.T("artifactsUi.unpinTab", "Unpin tab"), bpIPinOff
			}
			pin := sbMenuItem(c, p, "pin", pinIcon, p.Foreground, pinLabel, p.Foreground, nil).Margin(0).Disabled(t.url == "")
			if pin.Clicked() && open && t.url != "" {
				a.bpSetPinned(w, s.wsID, t, !t.pinned)
				b.menu = nil
			}
			subLabel := i18n.T("artifactsUi.envOpenIn", "Open in environment")
			if t.url == "" {
				subLabel = i18n.T("artifactsUi.envSwitchTo", "Switch environment")
			}
			sub := sbMenuItem(c, p, "sub", bpILayers, p.Foreground, subLabel, p.Foreground, func() {
				ui.Icon(c, luChevronRight).Size(13, 13).TextColor(p.MutedForeground)
			}).Margin(0)
			if sub.Hovered() || sub.Clicked() {
				m.sub = true
				m.coyote.noteTrigger("env", px, py, ptrOK)
			}
			if m.sub {
				sub.Background(p.Muted)
			}
			subAnchor = sub.Bounds()
			rebuild := sbMenuItem(c, p, "rebuild", bpIRefreshCw, p.Foreground, i18n.T("artifactsUi.rebuildView", "Rebuild browser view"), p.Foreground, nil).Margin(0).Disabled(t.url == "")
			if rebuild.Clicked() && open && t.url != "" {
				a.bpRebuildTab(w, t)
				b.menu = nil
			}
			menuSeparator(c, p)
			cl := sbMenuItem(c, p, "close", bpIX, p.Foreground, i18n.T("artifactsUi.closeTab", "Close tab"), p.Foreground, nil).Margin(0).Disabled(t.pinned)
			if cl.Clicked() && open && !t.pinned {
				a.bpUserClose(w, t.id)
				b.menu = nil
			}
			if (pin.Hovered() || rebuild.Hovered() || cl.Hovered()) && m.sub {
				// Coyote time: hold the open submenu while the pointer glides
				// diagonally through the safe triangle toward it.
				if m.coyote.shouldHold(now, px, py, ptrOK) {
					m.coyote.again(c)
				} else {
					m.sub = false
					m.coyote.reset()
				}
			}
		})
		var subPanel ui.Element
		if subOpen := t != nil && m.sub && open; a.bzSubShown(subOpen) && t != nil {
			sw := a.bzSubMenuW(c, t, envs) // bz_tabs.go: min-w-44 max-w-64
			subPanel = ctxMenuPanel(c, "bp-tab-sub", p, sw)
			sx := subAnchor.X + subAnchor.W + 3.25
			ww, wh := c.Size()
			left := sx+sw > ww-4
			if left {
				sx = subAnchor.X - sw - 3.25
			}
			sh := subPanel.LayoutBounds().H
			sy := mrCtxClampY(wh, subAnchor.Y-3.25, sh)
			if sh <= 0 && wh > 0 {
				c.AnimationFrame()
			}
			a.bzSubMotion(subPanel, subOpen, left)
			subPanel.Absolute().Left(sx).Top(sy).Children(envItems)
			if sb := subPanel.Bounds(); sb.W > 0 {
				m.coyote.subRect = sb
			}
			if subPanel.Hovered() {
				m.coyote.pendingDrop = false
			}
		} else {
			m.coyote.reset()
		}
		if open && panel.OverlayShortcut(0, ui.KeyEscape) {
			b.menu = nil
		}
		if open && panel.PressedOutside() && (!m.sub || subPanel.PressedOutside()) {
			b.menu = nil
		}
	})
}

// ---- control bar ----

func (a *App) bpBtn(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, enabled, on bool) bool {
	bt := ui.ButtonBase(c.Key(key)).Size(19.5, 19.5).Shrink(0).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label).Disabled(!enabled)
	fg := p.Foreground
	switch {
	case !enabled:
		bt.Opacity(0.5)
	case on:
		bt.Background(p.Primary.Alpha(0.15))
		fg = p.Primary
	case bt.Hovered():
		bt.Background(p.Muted)
	}
	bt.Transition(colorFade(hoverDuration))
	bt.Children(func() { ui.Icon(c, icon).Size(11.375, 11.375).TextColor(fg) })
	return enabled && bt.Clicked()
}

func (a *App) bpBar(c *ui.Context, p *theme.Palette, s *artState, w *bpWs, t *bpTab) {
	b := a.bpS()
	hasPage := t.url != ""
	if b.addrTab != t.id || (!b.addrFocused && b.addrURL != t.url) {
		b.addrTab, b.addrURL, b.addr = t.id, t.url, t.url
	}
	compact := s.renderedW > 0 && s.renderedW < bzBarCompact
	ui.Row(c.Key("bp-bar")).FillWidth().Shrink(0).Wrap().AlignItems(ui.Center).GapX(6.5).GapY(4.875).Padding(4.875, 6.5).
		Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(3.25).Children(func() { a.bpServerControls(c, p, s) })
		ui.Box(c).Size(1, 13).Shrink(0).Background(p.Border)
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(1.625).Children(func() {
			if a.bpBtn(c, p, "bp-back", bpIArrowLeft, i18n.T("artifactsUi.goBack", "Go back"), t.canBack && t.view != nil, false) {
				v := t.view
				go v.Page().GoBack()
			}
			if a.bpBtn(c, p, "bp-fwd", bpIArrowRight, i18n.T("artifactsUi.goForward", "Go forward"), t.canFwd && t.view != nil, false) {
				v := t.view
				go v.Page().GoForward()
			}
			if a.bpBtn(c, p, "bp-reload", bpIRefreshCw, i18n.T("common.refresh", "Refresh"), hasPage, false) {
				a.bpReloadTab(w, t)
			}
			ih := i18n.T("artifactsUi.inspectHint", "Select elements to edit with AI")
			if b.inspecting {
				ih = i18n.T("artifactsUi.inspectActiveHint", "Click elements to describe changes — Done adds them to the message (Esc to cancel)")
			}
			if a.bpBtn(c, p, "bp-inspect", bpISquareDashedMousePointer, ih, hasPage, b.inspecting) {
				a.bpSetInspect(t, !b.inspecting)
			}
			a.bpCookieButton(c, p, w, t)
			pipOn := a.bpPipOpen()
			pl := i18n.T("artifactsUi.openPip", "Picture in Picture — float this browser tab on top so you can watch it anywhere")
			if pipOn {
				pl = i18n.T("artifactsUi.closePip", "Close the floating Picture-in-Picture mirror")
			}
			if a.bpBtn(c, p, "bp-pip", bpIPictureInPicture2, pl, hasPage || pipOn, pipOn) {
				if pipOn {
					a.bpPipClose()
				} else {
					brIabPipManual(t) // br_iab_pip.go
					a.bpS().pip.autoShown = false
					a.bpPipOpenTab(w, t)
				}
			}
		})
		addr := ui.Row(c.Key("bp-addr-row")).Grow(1).MinWidth(130).AlignItems(ui.Center).Gap(1.625)
		if compact {
			addr.FillWidth()
		}
		addr.Children(func() {
			box := ui.Box(c).Grow(1).MinWidth(0).Height(19.5)
			go2 := ""
			box.Children(func() {
				in := ui.TextInputBase(c.Key("bp-addr"), &b.addr).Fill().Padding(0, 6.5, 0, 22.75).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Radius(radiusMd).
					Background(p.Muted.Alpha(0.5)).Border(1, ui.Color{}).
					Placeholder(i18n.T("artifactsUi.addressPlaceholder", "Search or enter a URL")).PlaceholderColor(p.MutedForeground.Alpha(0.5)).
					OnTextKey(func(k ui.TextKey) bool { // bp_history.go: the recent pages
						ok, u := a.bpHistoryKey(k)
						if u != "" {
							bpHist.pick = u // taken by the next frame
						}
						return ok
					})
				if b.addrFocus {
					b.addrFocus = false
					in.Focus()
				}
				focused := in.Focused()
				if focused && !b.addrFocused {
					// onFocus / the focusing mousedown: select().
					in.SetTextSelection(0, utf8.RuneCountInString(b.addr))
				}
				a.bpHistoryTrack(t.id, b.addr, t.url, focused, focused && !b.addrFocused)
				b.addrFocused = focused
				if focused {
					in.Background(p.Background).Border(1, p.Border)
				}
				in.Transition(colorFade(hoverDuration))
				if in.Submitted() {
					if u := bpAddress(b.addr); u != "" {
						w.claim(t)
						b.addr, b.addrURL = u, u
						bpHist.close(u)
						a.bpNavigate(w, t, u)
					}
				}
				icon, ifg := bpIGlobe, p.MutedForeground
				if strings.HasPrefix(t.url, "https://") {
					icon, ifg = bpILock, ui.Hex("#87ae8d")
				}
				if a.rcRemote() || w.host != "" {
					// rc_net.go: pages load through the chat's computer.
					via := i18n.T("browser.throughRemote", "Through {{name}}'s network", "name", a.bpHostName(w))
					ui.Box(c.Key("bp-addr-via")).Size(16.25, 16.25).Absolute().Left(3.25).Top(1.625).
						Justify(ui.Center).AlignItems(ui.Center).Label(via).Tooltip(via).Children(func() {
						ui.Icon(c, cmpServer).Size(9.75, 9.75).IgnoreInput(true).TextColor(p.Primary)
					})
				} else {
					ui.Icon(c, icon).Size(9.75, 9.75).Absolute().Left(6.5).Top(4.875).IgnoreInput(true).TextColor(ifg)
				}
			})
			if u := a.bpHistoryList(c, p, box); u != "" {
				go2 = u
			}
			if bpHist.pick != "" {
				go2, bpHist.pick = bpHist.pick, ""
			}
			if go2 != "" {
				w.claim(t)
				b.addr, b.addrURL = go2, go2
				bpHist.close(go2)
				a.bpNavigate(w, t, go2)
			}
			if a.bpBtn(c, p, "bp-clip", bpIPaperclip, i18n.T("references.scratch.addPage", "Add the whole page as a reference"), hasPage, false) {
				a.bpAddPage(t)
			}
			if a.bpBtn(c, p, "bp-ext", bpIExternalLink, i18n.T("artifactsUi.openInBrowser", "Open in Browser"), hasPage, false) {
				u := t.url
				go func() { _ = mygo.Shell.OpenExternal(u) }()
			}
		})
	})
}

// bpServerControls is the dev-server group (run / starting / stop).
func (a *App) bpServerControls(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.brw
	switch status := artPreviewStatus(s); status {
	case "running":
		stop := ui.ButtonBase(c.Key("bp-stop")).Height(19.5).Padding(0, 4.875).Radius(radiusSm).AlignItems(ui.Center).
			Label(i18n.T("common.stop", "Stop"))
		// toolbar scale (mgBtn has no xs): mgBtn danger's radius, fill and press
		sbg, _ := btnColors(p, btnDanger, stop.Hovered())
		stop.Background(sbg).Transition(colorFade(hoverDuration))
		mgPress(stop, .96, stop.Pressed())
		if stop.Clicked() {
			a.artBrowserStop(s)
		}
		stop.Children(func() {
			ui.Icon(c, bpISquare).Size(8.125, 8.125).Margin(0, 3.25, 0, 0).TextColor(p.Destructive)
			ui.Text(c, i18n.T("common.stop", "Stop")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Destructive).NoWrap()
		})
		if s.preview != nil && s.preview.ProjectType != "" {
			ui.Row(c).Padding(1.625, 4.875).Radius(radiusSm).Background(p.Muted).Children(func() {
				ui.Text(c, s.preview.ProjectType).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			})
		}
	case "installing", "starting":
		ui.Row(c).Padding(0, 6.5).Gap(3.25).AlignItems(ui.Center).Children(func() {
			if status == "installing" {
				ic := ui.Icon(c.Key("bp-inst"), bpIDownload).Size(9.75, 9.75).TextColor(p.MutedForeground)
				artPaintPulse(ic)
				ui.Text(c, i18n.T("artifactsUi.installing", "Installing…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			} else {
				ic := ui.Icon(c.Key("bp-spin"), bpILoader2).Size(9.75, 9.75).TextColor(p.MutedForeground)
				ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
				ui.Text(c, i18n.T("artifactsUi.starting", "Starting…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			}
		})
	default:
		run := ui.ButtonBase(c.Key("bp-run")).Height(19.5).Padding(0, 8.125).Radius(radiusSm).AlignItems(ui.Center).
			Label(i18n.T("artifactsUi.runDevServer", "Run dev server")).Disabled(s.wsID == "")
		// toolbar scale (mgBtn has no xs): mgBtn ghost's radius, fill and press
		if run.Hovered() && s.wsID != "" {
			run.Background(p.Muted)
		}
		run.Transition(colorFade(hoverDuration))
		mgPress(run, .96, run.Pressed() && s.wsID != "")
		if run.Clicked() {
			a.artBrowserStart(s)
		}
		run.Children(func() {
			ui.Icon(c, bpIPlay).Size(9.75, 9.75).Margin(0, 3.25, 0, 0).TextColor(p.Foreground)
			ui.Text(c, i18n.T("artifactsUi.runDevServer", "Run dev server")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).NoWrap()
			if st.entry != "" {
				ui.Text(c, "·").FontSize(textXs).LineHeight(lhXs).Margin(0, 3.25).TextColor(p.MutedForeground)
				ui.Text(c, st.entry).FontSize(textXs).LineHeight(lhXs).MaxWidth(65).SingleLine().TextColor(p.MutedForeground)
			}
		})
	}
}

// ---- page ----

type bpLoadKey struct{}

func (a *App) bpPage(c *ui.Context, p *theme.Palette, w *bpWs, t *bpTab) {
	bg := ui.Hex("#ffffff")
	if p.Dark {
		bg = ui.Hex("#171717")
	}
	a.bpS().pageHov = false
	ui.Column(c.Key("bp-page")).Grow(1).FillWidth().MinHeight(0).Background(bg).Children(func() {
		if t.loading {
			track := ui.Box(c.Key("bp-loadbar")).FillWidth().Height(1.625).Shrink(0).Background(p.Primary.Alpha(0.2)).Clip()
			track.Children(func() {
				bar := ui.Box(c.Key("bar")).Height(1.625).Background(p.Primary).WidthPercent(100.0 / 3)
				// translateX -100% -> 200% -> -100%, ease-in-out, 1s, as it
				// paints (no build a frame).
				v := bar.PaintLoop("sweep", time.Second, ui.Linear)
				bar.PaintTranslate(func(pt *ui.Painter, r ui.Rect) (float32, float32) {
					ph := v(pt) * 2
					if ph > 1 {
						ph = 2 - ph
					}
					e := ph * ph * (3 - 2*ph)
					return (-1 + 3*e) * r.W, 0
				})
			})
		}
		if t.view != nil {
			wv := a.brIabWebView(c, "bp-wv-"+t.id, t, false) // br_iab_viewport.go
			a.bpS().pageHov = wv.Hovered()
			a.bzNotePage(t, wv)
			if a.bpPipHidesTab(t) {
				wv.Invisible()
			}
			return
		}
		if t.netErr != "" { // rc_net.go: the computer's network is out of reach
			ui.Column(c.Key("bp-neterr")).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Padding(0, 19.5).Children(func() {
				ui.Text(c, i18n.T("browser.remoteUnreachable", "Can't browse through {{name}}", "name", a.rcHostName())).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center)
				ui.Text(c, t.netErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxLines(3)
				if g4Btn(c.Key("bp-neterr-retry"), p, g4B{v: g4Outline, sm: true, label: i18n.T("browser.tryAgain", "Try Again")}).Clicked() {
					a.bpEnsureView(w, t)
				}
			})
			return
		}
		// No native web view (tests, or still being created).
		a.bzNotePage(t, ui.Box(c.Key("bp-wv-ph")).Grow(1).FillWidth().Background(bg))
	})
}

// bpError is artBrowserError with the Electron "Fix with AI" text.
func (a *App) bpError(c *ui.Context, p *theme.Palette, s *artState) {
	a.artBrowserError(c, p, s)
}

// bpFixText is PreviewContainer's handleFixWithAI message.
func bpFixText(info *api.ArtPreviewInfo) string {
	lines := []string{"The preview server failed to start. Please diagnose and fix the issue so it runs."}
	if info != nil {
		if info.LastError != "" {
			lines = append(lines, "\nError: "+info.LastError)
		}
		log := strings.TrimSpace(artAnsiRe.ReplaceAllString(info.LogOutput, ""))
		if log != "" {
			if len(log) > 4000 {
				log = log[len(log)-4000:]
			}
			lines = append(lines, "\nServer log:\n```\n"+log+"\n```")
		}
	}
	return strings.Join(lines, "\n")
}

func init() {
	if artBrowserFixHook == nil {
		artBrowserFixHook = func(a *App, _ string) {
			text := bpFixText(a.artS().preview)
			if th := a.artThread(); artIsHd(th) {
				a.artHdSend(th, text) // a herdr chat's dock: to its agent (hd_art.go)
				return
			}
			a.cmpSubmit(a.current, text)
		}
	}
}

// ---- scratch references ----

func (a *App) bpScratch(in api.BpScratchInput) {
	if d := a.hdQuoteDraft(); d != nil {
		a.hdQuoteScratch(d, in) // a herdr chat: its pane's composer (hd_quote.go)
		return
	}
	if a.client == nil {
		return
	}
	in.ThreadID, in.WorkspaceID = a.current, a.artS().wsID
	go func() {
		_, err := a.client.BpCreateScratch(a.ctx, in)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			a.showSuccess(i18n.T("references.scratch.added", "Added as a reference — kept for 30 minutes"), "")
		})
	}()
}

// bpAddPage is the Paperclip: the page's title and text as a web ref.
func (a *App) bpAddPage(t *bpTab) {
	u, title := t.url, t.title
	a.bpEval(t, `({title:document.title,text:(document.body?document.body.innerText:"").slice(0,50000)})`, func(r any, err error) {
		text := ""
		if m, ok := r.(map[string]any); ok {
			if s, ok := m["title"].(string); ok && s != "" {
				title = s
			}
			text, _ = m["text"].(string)
		}
		a.bpScratch(api.BpScratchInput{Kind: "web", Label: title, Payload: map[string]any{"url": u, "title": title, "text": text}})
	})
}

// bpGuestMenu is the page's context menu (PreviewContainer's guest menu):
// add the selection, image, media or the whole page as a reference.
func (a *App) bpGuestMenu(w *bpWs, t *bpTab, e *mygo.ContextMenuEvent) {
	if a.bzGuestMenu(w, t, e) { // bz_browser.go: Alma's own menu, as Electron draws it
		return
	}
	sel, img, media, link := e.SelectionText, e.ImageURL, e.MediaURL, e.LinkURL
	u, title := t.url, t.title
	var items []*mygo.MenuItem
	add := func(label string, fn func()) {
		items = append(items, &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { a.update(fn) }})
	}
	if strings.TrimSpace(sel) != "" {
		add(i18n.T("references.scratch.addSelection", "Add selection as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "text", Payload: map[string]any{"text": sel, "url": u, "title": title}})
		})
	}
	if img != "" {
		add(i18n.T("references.scratch.addImage", "Add image as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "image", Payload: map[string]any{"url": img}})
		})
	}
	if media != "" {
		mt := "video/*"
		if l := strings.ToLower(media); strings.HasSuffix(l, ".mp3") || strings.HasSuffix(l, ".wav") || strings.HasSuffix(l, ".m4a") || strings.HasSuffix(l, ".ogg") {
			mt = "audio/*"
		}
		add(i18n.T("references.scratch.addMedia", "Add media as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "media", Payload: map[string]any{"url": media, "mediaType": mt}})
		})
	}
	add(i18n.T("references.scratch.addPage", "Add the whole page as a reference"), func() { a.bpAddPage(t) })
	if link != "" {
		items = append(items, mygo.Separator(), &mygo.MenuItem{Label: i18n.T("artifactsUi.openInBrowser", "Open in Browser"),
			Click: func(*mygo.MenuItem, *mygo.Window) { go func() { _ = mygo.Shell.OpenExternal(link) }() }})
	}
	// The web view's own items (copy, look up, translate…) stay below ours.
	e.Menu.Remove(mygo.ContextMenuBack, mygo.ContextMenuForward, mygo.ContextMenuReload, mygo.ContextMenuStop)
	if len(e.Menu.Items()) > 0 {
		items = append(items, mygo.Separator())
	}
	for i, it := range items {
		e.Menu.Insert(i, it)
	}
}
