package app

// HerdrSidebar: the sidebar's herdr side. One computer's conversations,
// newest first, grouped by workspace, with what needs you on top
// (HerdrSidebar.tsx, motion.tsx).

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// motion.tsx: springs without bounce for what moves, a strong ease-out
// for what comes and goes. SPRING is framer's own physics (hds_spring.go).
var (
	hdsSpring  = ui.Animation{Spring: hdsFramerSpring(350*time.Millisecond, 0)}
	hdsEaseOut = ui.CubicBezier(.23, 1, .32, 1)
)

const (
	hdsEnter = 220 * time.Millisecond
	hdsLeave = 140 * time.Millisecond
)

// ENTER and LEAVE: what comes into view, and what goes, quicker.
var (
	hdsEnterAnim = ui.Animation{Duration: hdsEnter, Ease: hdsEaseOut}
	hdsLeaveAnim = ui.Animation{Duration: hdsLeave, Ease: hdsEaseOut}
)

// hdsItem is ITEM: a row or card arriving (fade and scale on ENTER) or
// leaving (on LEAVE) among others, which close ranks on the spring.
func hdsItem() ui.ElementTransition {
	return ui.ElementTransition{Animation: &hdsSpring, Position: true, Enter: &hdsItemEnter, Exit: &hdsItemExit}
}

// Every row's, every build: never changed.
var (
	hdsItemEnter = ui.Motion{Scale: .97, Animation: &hdsEnterAnim}
	hdsItemExit  = ui.Motion{Scale: .97, Animation: &hdsLeaveAnim}
)

// hdsGroupMotion is a workspace group's ITEM, but for its place while the
// Needs you section above springs open or shut: motion.div's height moves
// what is below with the layout, as framer never animates a layout change
// that no render made. With a spring of its own the group chased the
// section frame by frame and lagged onto the cards.
func (a *App) hdsGroupMotion() ui.ElementTransition {
	t := hdsItem()
	if a.hds.folding {
		t.Position, t.Colors = false, true // Colors: a group has none, and none set would animate all
	}
	return t
}

// hdsPop is the scale-and-fade of a small thing coming (ENTER) and going
// (LEAVE): the unread pill, a row's accessory.
func hdsPop(scale float32) ui.ElementTransition {
	return ui.ElementTransition{Duration: hdsEnter, Ease: hdsEaseOut, Enter: &ui.Motion{Scale: scale}, Exit: &ui.Motion{Scale: scale, Animation: &hdsLeaveAnim}}
}

type (
	hdsChipMatch   struct{}
	hdsRowMatch    struct{}
	hdsRevealKey   struct{}
	hdsRevealOpKey struct{}
	hdsChevronKey  struct{}
	hdsSpinKey     struct{}
	hdsDragKey     struct{}
	hdsPressKey    struct{}
	hdsUngroupKey  struct{}
)

// hdsReveal is Reveal: a body opening by its height on the spring.
//
// It reports whether the height is still springing.
func hdsReveal(c *ui.Context, key string, open bool, fn func(body ui.Element)) (moving bool) {
	outer := ui.Column(c.Key(key)).Shrink(0).Clip()
	t := float32(0)
	d := hdsLeave
	if open {
		t, d = 1, hdsEnter
	}
	v := outer.Spring(hdsRevealKey{}, t, hdsSpring.Spring)
	o := outer.AnimateWith(hdsRevealOpKey{}, t, d, hdsEaseOut)
	if !open && v <= 0.001 {
		outer.Height(0)
		return false
	}
	if o < 1 {
		outer.Opacity(max(o, 0))
	}
	// body is made inside outer: an element joins the parent being built
	// when it is made, and one made before outer.Children sat beside outer,
	// which only sprang an empty gap above the content (the cards dropped
	// onto the rows below, then jumped back).
	outer.Children(func() {
		body := ui.Column(c.Key(key + "-in")).Shrink(0)
		if h := body.LayoutBounds().H; v < 0.999 || !open {
			outer.Height(max(v*h, 0))
		}
		fn(body)
	})
	return v < 0.999 || !open
}

// hdsSpin turns an icon once a second.
func hdsSpin(ic ui.Element) ui.Element {
	return ic.Spinning(hdsSpinKey{}, time.Second)
}

// hdsRouteOf splits an /agents route: its host, its pane, whether it is
// a computer's screen.
func hdsRouteOf(route string) (host, pane string, screen bool) {
	h, p, ok := herdr.AgentsRoute(route)
	if !ok {
		return "", "", false
	}
	if p == "screen" {
		return h, "", true
	}
	return h, p, false
}

func hdsErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hdsFail is a failed action's toast: the title says what, with why.
func (a *App) hdsFail(key, fallback string, err error) {
	a.update(func() {
		a.pushToast(toastError, i18n.T(key, fallback, "error", hdsErrText(err)), "")
	})
}

// hdsSidebar is the card the herdr side shows (PersistentSidebar picks it
// for /agents routes).
func (a *App) hdsSidebar(c *ui.Context, p *theme.Palette, op float32) {
	collapsed := !a.sidebarShown
	sel := a.hdsSelected()
	card := ui.Column(c.Key("hdsCard")).Absolute().Left(sidebarMargin).Top(sidebarMargin).Bottom(sidebarMargin).Width(a.sb.width).
		Background(p.Card).Border(1, p.CardEdge).Radius(n1WindowCardRadius()). // concentric with the window on every macOS (was 26-sidebarMargin)
		Clip()
	sbCardShadow(card, p)
	w3Card(card) // w3_retro.go: the flush Explorer pane, as Alma's own sidebar
	sbFlat(card, p, a.sb.width)
	if op < 1 {
		card.Opacity(op)
	}
	card.Children(func() {
		ui.Box(c).Height(39).Shrink(0).DragWindow()
		screenSide := hdsSideOf(a.cvRoute()) == hdsSideScreen
		if sel.Reg != nil && !screenSide {
			a.hdsHeader(c, p, sel) // the computer over the toggle, as Alma's side (rcHostBar)
		} else if sel.Reg != nil {
			// Remote Desktop lists its computers below, but keeps the
			// row's room so the tabs stay where the other two sides put
			// them (Discord: sukkk — they jumped 32px on switching).
			ui.Box(c.Key("hds-head-room")).Shrink(0).Height(28).Margin(0, 8, 4, 8)
		}
		if !collapsed {
			a.hdsToggle(c, p, 0)
		}
		if sel.Reg != nil && screenSide {
			a.hdsScreenNav(c, p, sel) // Remote Desktop's own side: the computers
		} else if sel.Reg != nil {
			a.hdsNav(c, p, sel)
		}
		if !collapsed {
			a.hdsSettingsFooter(c, p, sel)
		}
		a.sbResizeHandle(c, p)
	})
	if sel.Reg != nil {
		a.hdsPollPRs(sel)
		a.hdsPollLanded(sel) // hds_landed.go
		a.hdsPollWsIcons(sel)
		a.hdsPollOngoing(sel) // hd_ongoing.go
		a.hdsCtxMenuView(c, p, sel)
		a.hdsDialogs(c, p, sel)
	}
}

// hdsSettingsFooter is the herdr side's foot: a Settings button, with the
// Update Badge after it while there is one. Alma's sidebar holds Settings
// in its ··· menu, out of reach from here: with Use set to Herdr only it
// never shows (Discord: edc), and with both on, switching to herdr took
// the button out from under the pointer (Discord: Ray).
func (a *App) hdsSettingsFooter(c *ui.Context, p *theme.Palette, sel hdsSel) {
	if sel.Reg == nil {
		ui.Box(c).Grow(1)
	}
	row := ui.Row(c.Key("hds-foot")).Shrink(0).Padding(6.5, 9.7, 6.5, 6.5).Gap(3.25).AlignItems(ui.Center)
	row.Children(func() {
		label := i18n.T("settings.title", "Settings")
		b := ui.ButtonBase(c.Key("hds-settings")).Shrink(0).Size(iconBtn, iconBtn).Radius(8.125).Label(label).Tooltip(label).Justify(ui.Center).AlignItems(ui.Center)
		if a.settingsOpen {
			b.Background(p.Primary.Alpha(0.15))
		} else if b.Hovered() {
			b.Background(p.Muted.Alpha(0.5))
		}
		b.Transition(colorFade(hoverDuration))
		if b.Clicked() {
			if k := a.settingsApp(); k != a {
				k.showSettings("", "")
			} else {
				a.showSettings("", a.settingsAnchor)
			}
		}
		b.Children(func() { ui.Icon(c, siSettings).Size(iconSize, iconSize).TextColor(p.Foreground) })
		taken := float32(9.7 + iconBtn + 3.25 + 6.5)
		if show, text := a.cvUpdateBadge(); show {
			a.cvUpdateBadgeButton(c, p)
			tw, _ := c.MeasureText(0, ui.Span{Text: text, Size: textXs})
			taken += 2*6.5 + 12 + 4.875 + tw + 3.25
		}
		ui.Spacer(c)
		a.quotaMarks(c, p, a.quotaOf(sel), row.LayoutBounds().W, taken) // quota_glance.go
	})
}

// hdsActivePane is the pane the route shows on the selected host.
func hdsActivePane(sel hdsSel, route string) string {
	h, pane, _ := hdsRouteOf(route)
	if sel.Host == nil || h != sel.Host.ID {
		return ""
	}
	return pane
}

// hdsProjectOf is the workspace the sidebar shows, nil for all: one
// closed since shows everything again.
func (a *App) hdsProjectOf(sel hdsSel) *herdr.Workspace {
	if sel.Host == nil || sel.Store == nil || a.hdsTreeOn() {
		return nil // folders show every workspace
	}
	id := a.hdsProject(sel.Host.ID)
	if id == "" {
		return nil
	}
	return sel.State.Snapshot.FindWorkspace(id)
}

// ---- header ----

func (a *App) hdsHeader(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	snap := sel.State.Snapshot
	project := a.hdsProjectOf(sel)
	unread := 0
	if sel.Store != nil {
		act := sel.Activity.State()
		pid := ""
		if project != nil {
			pid = project.ID
		}
		list := s.convs.view(sel, &act, pid) // the list's own (hds_convmemo.go)
		for i := range list {
			if list[i].Unread {
				unread++
			}
		}
	}
	// Over the toggle, where the chat sidebar's rc-head is (rc_host.go).
	ui.Row(c.Key("hds-head")).Shrink(0).Height(28).Margin(0, 8, 4, 8).Gap(2).AlignItems(ui.Center).Children(func() {
		// The computer, or All computers.
		allHosts := a.hdsAllHostsOn(sel)
		hostName := hdsHostName(sel.Host)
		if allHosts {
			hostName = i18n.T("herdr.host.allComputers", "All computers")
		}
		b := ui.ButtonBase(c.Key("hds-host")).Height(28).MinWidth(0).Shrink(1).Gap(4).Radius(6).Padding(0, 8).AlignItems(ui.Center).
			Label(hostName)
		if look := hdsLookOf(sel.Host); look != nil && look.text != "" && !allHosts {
			szTitleTip(c, p, b, look.text) // z6: title=, the system tooltip
		}
		if b.Hovered() || s.hostMenu {
			b.Background(hdsPick(sbHoverFill(p), p.Foreground.Alpha(0.04)))
		}
		b.Transition(colorFade(hoverDuration))
		b.Children(func() {
			if !allHosts {
				hdsHeadRouteIcon(c, p, sel.Host)
			}
			ui.Text(c, hostName).FontSize(w3Num(mgText, 13.5)).FontWeight(int(w3Num(500, 600))).LineHeight(18.9 / 13.5).TextColor(p.Foreground).
				MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
			ui.Icon(c, hdsIChevronDown).Size(w3Num(11, 12), w3Num(11, 12)).Shrink(0).TextColor(hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45)))
		})
		if b.Clicked() {
			s.hostMenu = !s.hostMenu
			if s.hostMenu {
				a.hdsLoadMachines(a.hdsLocal())
			}
		}
		a.hdsHostMenu(c, p, b, sel)
		a.hdmManage(c, p, "hds", sel.Hosts.Hosts, func(id string) {
			s.reg.Select(id)
			a.rcFollow(id)
			a.navigate("/agents")
		})
		a.hdsRemoteDesktopKey(c, sel)
		if s.barGone && len(snap.Workspaces) > 1 {
			a.hdsSpaceSwitcher(c, p, sel, project)
		}
		ui.Box(c).Grow(1)

		// Unread: shows while something is, or while it is on.
		if unread > 0 || s.unreadOnly {
			u := ui.ButtonBase(c.Key("hds-unread")).Height(w3Num(22, 18)).MinWidth(18).Shrink(0).Gap(4).Radius(w3Num(6, 999)).Padding(0, 6).
				Margin(0, 2, 0, 0).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("herdr.sidebar.unread", "Unread"))
			if s.unreadOnly {
				szTitleTip(c, p, u, i18n.T("herdr.sidebar.showAll", "Show all")) // z6: title=, the system tooltip
			} else {
				szTitleTip(c, p, u, i18n.T("herdr.sidebar.showUnread", "Show only unread")) // z6: title=, the system tooltip
			}
			hov := u.Hovered()
			fg, bell := p.Foreground.Alpha(0.45), p.Foreground.Alpha(0.45)
			switch {
			case !w3On(): // bare words in --muted; on, the --pill a pressed .icon wears
				fg, bell = p.MutedForeground, p.MutedForeground
				if s.unreadOnly || hov {
					u.Background(sbHoverFill(p))
					fg, bell = p.Foreground, p.Foreground
				}
			case s.unreadOnly:
				u.Background(p.Foreground.Alpha(0.1))
				fg, bell = p.Foreground, p.Foreground
			case hov:
				u.Background(p.Foreground.Alpha(0.06))
				fg = p.Foreground.Alpha(0.8)
			}
			tr := hdsPop(.85)
			tr.Colors = true
			u.Transition(tr)
			fg = fadeColor(u, fgKey{}, fg, 200*time.Millisecond)
			bell = fadeColor(u, dimKey{}, bell, 200*time.Millisecond)
			sc := float32(1)
			if u.Pressed() {
				sc = .94
			}
			if sc = fadeValue(u, scaleKey{}, sc, 150*time.Millisecond); sc != 1 {
				u.TransformOrigin(.5, .5).Scale(sc, sc)
			}
			u.Children(func() {
				ui.Icon(c, hdsRBell).Size(10, 10).Translate(0, .5).TextColor(bell)
				if unread > 0 {
					ui.Text(c, strconv.Itoa(unread)).FontSize(11).FontWeight(500).LineHeight(1).FontFeatures("tnum").TextColor(fg).NoWrap()
				}
			})
			if u.Clicked() {
				s.unreadOnly = !s.unreadOnly
			}
		}

		more := a.hdsIconButton(c, p, "hds-more", hdsIMoreHorizontal, i18n.T("herdr.sidebar.more", "More"), false, false, s.moreMenu)
		if more.Clicked() {
			s.moreMenu = !s.moreMenu
		}
		a.hdsMoreMenu(c, p, more, sel, project)

	})
}

// hdsUnreadPanes are the host's conversations that are unread.
func hdsUnreadPanes(sel hdsSel) []string {
	if sel.Activity == nil {
		return nil
	}
	st := sel.Activity.State()
	var ids []string
	for _, pn := range sel.State.Snapshot.Panes {
		if herdr.IsUnread(&st, pn) {
			ids = append(ids, pn.ID)
		}
	}
	return ids
}

// hdsSpaceSwitcher is the header's "/ space ⌄" once the space chips
// scrolled out of the list's sight: it names the space in view and
// switches it from a menu of All and each space.
func (a *App) hdsSpaceSwitcher(c *ui.Context, p *theme.Palette, sel hdsSel, project *herdr.Workspace) {
	s := &a.hds
	snap := sel.State.Snapshot
	all := i18n.T("herdr.sidebar.all", "All")
	label, pid := all, ""
	if project != nil {
		label, pid = hdsWsTitle(snap, sel.Host, project), project.ID
	}
	ui.Row(c.Key("hds-space")).MinWidth(0).Shrink(1).AlignItems(ui.Center).
		Transition(ui.ElementTransition{Duration: hdsEnter, Ease: hdsEaseOut,
			Enter: &ui.Motion{Opacity: 0, Y: 4, Animation: &hdsEnterAnim}, Exit: &ui.Motion{Opacity: 0, Y: 4, Animation: &hdsLeaveAnim}}).
		Children(func() {
			ui.Text(c, "/").Shrink(0).FontSize(w3Num(mgText, 13.5)).LineHeight(18.9 / 13.5).TextColor(hdsPick(lineSoft(p).Mix(p.MutedForeground, .5), p.Foreground.Alpha(0.25)))
			b := ui.ButtonBase(c.Key("hds-space-btn")).Height(28).MinWidth(0).Shrink(1).Gap(4).Radius(6).Padding(0, 6).AlignItems(ui.Center).
				Label(label)
			if b.Hovered() || s.spaceMenu {
				b.Background(hdsPick(sbHoverFill(p), p.Foreground.Alpha(0.04)))
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				ui.Text(c, label).FontSize(w3Num(mgText, 13.5)).FontWeight(int(w3Num(400, 500))).LineHeight(18.9 / 13.5).TextColor(hdsPick(mgCtlFg(p), p.Foreground.Alpha(0.75))).
					TextAlign(ui.Start).MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
				ui.Icon(c, hdsIChevronDown).Size(w3Num(11, 12), w3Num(11, 12)).Shrink(0).TextColor(hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45)))
			})
			if b.Clicked() {
				s.spaceMenu = !s.spaceMenu
				if s.spaceMenu {
					s.spaceQ, s.spaceHi, s.spaceFocus = "", -1, true
				}
			}
			popW := float32(182)
			if len(snap.Workspaces) >= hdsWsFilterMin {
				popW = 216
			}
			hdsPopover(c, p, b, &s.spaceMenu, &s.spacePres, popW, false, func() {
				a.hdsSpaceMenuBody(c, p, sel, pid, "hds-space", &s.spaceMenu, &s.spaceQ, &s.spaceHi, &s.spaceFocus, false)
			})
			if !s.spaceMenu && (s.spaceQ != "" || s.spaceHi != -1) {
				s.spaceQ, s.spaceHi, s.spaceFocus = "", -1, false
			}
		})
}

// hdsIconButton is the header's ghost icon-sm buttons: 26 square,
// rounded-lg, fg/45 to fg on hover; spin swaps the icon for a turning
// Loader2.
func (a *App) hdsIconButton(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, disabled, spin, open bool) ui.Element {
	// z6: no shadcn tip (More has none; New tab its title=)
	b := ui.ButtonBase(c.Key(key)).Size(mgIconBtn, mgIconBtn).Shrink(0).Radius(w3Num(mgRowRadius, 8.125)).Label(label).Disabled(disabled).
		Justify(ui.Center).AlignItems(ui.Center)
	hov := b.Hovered() && !disabled
	fg := hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45))
	if hov || open {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if disabled {
		b.Opacity(.5)
	}
	b.Children(func() {
		if spin {
			hdsSpin(ui.Icon(c, hdsILoader2).Size(11.375, 11.375).TextColor(fg))
			return
		}
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return b
}

// hdsRemoteDesktopKey: ⌘⇧D from Herdr's side opens the selected
// computer's whole screen (hdsRemoteScreen). The sidebar's Desktop tab is
// the way there by mouse: a monitor button beside the computer chip as well
// was the same thing twice ("这两个岂不是重复了？").
func (a *App) hdsRemoteDesktopKey(c *ui.Context, sel hdsSel) {
	if a.remoteDesktopKey(c, sel.Host, sel.Store) {
		a.hds.hostMenu = false
	}
}

// remoteDesktopKey is ⌘⇧D beside a computer chip (Herdr's and the Alma
// side's): that computer's whole screen on Remote Desktop's side, and it
// reports the open. A nil host is this computer, always there: what keeps a
// picture away (Screen Recording not allowed) the screen page says. Another
// computer's waits while that computer is away.
func (a *App) remoteDesktopKey(c *ui.Context, host *herdr.Host, store *herdr.Store) bool {
	if !c.Shortcut(ui.Cmd|ui.Shift, ui.KeyD) {
		return false
	}
	id := herdr.LocalHostID
	if host != nil {
		id = host.ID
		if a.hdsNoDisplay(id) {
			return false
		}
		if host.Remote {
			if store == nil {
				return false
			}
			if st := store.State(); !st.Connected || !st.Live {
				return false
			}
		}
	}
	a.rcRoot().navigate(herdr.ScreenRoute(id))
	return true
}

// hdsScreenNav is the sidebar on Remote Desktop's side: every computer,
// this one first, each opening its own screen. Herdr's agents and
// workspaces are not on it: the screen is not Herdr's page (Discord:
// Alex).
func (a *App) hdsScreenNav(c *ui.Context, p *theme.Palette, sel hdsSel) {
	route := a.cvRoute()
	ui.Column(c.Key("hds-screens")).Grow(1).MinHeight(0).Padding(4, 8.125, 8, 8.125).Gap(1).Children(func() {
		for i := range sel.Hosts.Hosts {
			h := sel.Hosts.Hosts[i]
			on := route == herdr.ScreenRoute(h.ID)
			if !on && a.hdsNoDisplay(h.ID) {
				continue // a server: nothing to see there
			}
			online := true
			if h.Remote {
				online = false
				if st := sel.Reg.Running(h.ID); st != nil {
					s := st.State()
					online = s.Connected && s.Live
				}
			}
			b := ui.ButtonBase(c.Key("hds-screen-"+h.ID)).Height(30).Gap(8).Radius(8).Padding(0, 8).AlignItems(ui.Center).
				Label(hdsHostName(&h))
			if on {
				b.Background(p.Foreground.Alpha(0.06))
			} else if b.Hovered() {
				b.Background(hdsPick(sbHoverFill(p), p.Foreground.Alpha(0.04)))
			}
			b.Transition(colorFade(hoverDuration))
			fg := p.Foreground
			if !on && !online {
				fg = p.MutedForeground
			}
			b.Children(func() {
				ui.Icon(c, hdsIMonitor).Size(15, 15).Shrink(0).TextColor(fg.Alpha(0.75))
				ui.Text(c, hdsHostName(&h)).FontSize(13).LineHeight(18 / 13).TextColor(fg).
					MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
				ui.Box(c).Grow(1)
				if a.hds.screenOff != h.ID && a.hdtScreenOpen(h.ID) {
					ui.Box(c).Size(6, 6).Radius(999).Shrink(0).Background(p.Foreground.Alpha(0.5))
				} else if h.Remote && !online {
					ui.Text(c, i18n.T("herdr.remoteScreen.offline", "Away")).FontSize(11.5).TextColor(p.MutedForeground).Shrink(0)
				}
			})
			if b.Clicked() && !on {
				a.hds.screenOff = ""
				a.navigate(herdr.ScreenRoute(h.ID))
			}
		}
	})
}

// ---- popovers ----

// hdsPopover shows a header popover under anchor, at its start or end.
func hdsPopover(c *ui.Context, p *theme.Palette, anchor ui.Element, open *bool, pres *presence, w float32, end bool, fn func()) {
	o := *open
	shown := pres.shown(o)
	if !shown {
		return
	}
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		ox := float32(0)
		if end {
			ox = 1
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd)
		} else {
			panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart)
		}
		panel.Margin(3.25, 0, 0, 0)
		pres.radix(panel, o, 0, -slide, ox, 0)
		menuPanel(panel, p, w)
		panel.Children(fn)
	})
	if o && !shown {
		*open = false
	}
}

// hdsPopItem is the popovers' menu row: h-8, gap-2, px-2, a size-4 icon in
// muted and text-sm.
func hdsPopItem(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, fg ui.Color, disabled bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).FillWidth().Height(26).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).
		Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(p.Muted)
	}
	if disabled {
		b.Opacity(.5)
	}
	iconFg := p.MutedForeground
	if fg != p.Foreground {
		iconFg = fg
	}
	return b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(iconFg)
		}
		ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(fg).
			MaxLines(1).Ellipsis("…")
	})
}

// hdsSection is a popover's quiet section header (text-[11.5px] muted).
func hdsSection(c *ui.Context, p *theme.Palette, label string, top float32) {
	ui.Text(c, label).FillWidth().Padding(top, 6.5, 3.25, 6.5).FontSize(11.5).LineHeight(1.5).TextColor(p.MutedForeground).
		TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
}

func hdsPopSep(c *ui.Context, p *theme.Palette) {
	ui.Box(c).Height(1).Shrink(0).Margin(3.25, 0).Background(p.Border)
}

func (a *App) hdsHostMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, sel hdsSel) {
	s := &a.hds
	hosts := sel.Hosts.Hosts
	hdsPopover(c, p, anchor, &s.hostMenu, &s.hostPres, 208, false, func() {
		hdsSection(c, p, i18n.T("herdr.host.computers", "Computers"), 4.875)
		allHosts := a.hdsAllHostsOn(sel)
		if len(hosts) > 1 {
			b := ui.ButtonBase(c.Key("host-all")).FillWidth().MinHeight(26).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
				Label(i18n.T("herdr.host.allComputers", "All computers"))
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				dot := ui.Box(c).Size(4.875, 4.875).Shrink(0).Radius(4)
				if allHosts {
					dot.Background(p.Foreground)
				}
				ui.Text(c, i18n.T("herdr.host.allComputers", "All computers")).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			})
			if b.Clicked() && s.hostMenu {
				s.hostMenu = false
				a.hdsSetAllHosts(true)
			}
		}
		var away []string
		remote := false
		for i := range hosts {
			h := hosts[i]
			if h.Remote {
				remote = true
				if h.Status != nil && h.Status.State != herdr.TunnelReady && h.Status.State != herdr.TunnelIdle {
					away = append(away, h.ID)
				}
			}
			b := ui.ButtonBase(c.Key("host-"+h.ID)).FillWidth().MinHeight(26).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
				Label(hdsHostName(&h))
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				dot := ui.Box(c).Size(4.875, 4.875).Shrink(0).Radius(4)
				if h.ID == sel.Hosts.Selected && !allHosts {
					dot.Background(p.Foreground)
				}
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, hdsHostName(&h)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					hdsRouteLine(c, p, &h)
				})
				if st := s.reg.Running(h.ID); st != nil {
					act := s.reg.Activity(h.ID).State()
					if n := herdr.AttentionCount(st.State().Snapshot, &act); n > 0 {
						ui.Text(c, strconv.Itoa(n)).Padding(0, 4.875).Radius(5).Background(p.Muted).FontSize(11).FontWeight(500).
							FontFeatures("tnum").TextColor(p.Foreground).NoWrap()
					}
				}
			})
			if b.Clicked() && s.hostMenu {
				s.hostMenu = false
				a.hdsShowHost(h.ID)
			}
		}
		hdsPopSep(c, p)
		if len(away) > 0 && hdsPopItem(c, p, "reconnect", hdsIRefreshCw, i18n.T("herdr.host.reconnect", "Reconnect"), p.Foreground, false).Clicked() && s.hostMenu {
			s.hostMenu = false
			for _, id := range away {
				s.reg.Reconnect(id)
			}
		}
		if hdsPopItem(c, p, "add", hdsIPlus, i18n.T("herdr.host.add", "Add computer…"), p.Foreground, false).Clicked() && s.hostMenu {
			s.hostMenu = false
			a.hdmOpenAdd()
		}
		if (remote || len(a.hdsMachinesOf(a.hdsLocal())) > 0) && hdsPopItem(c, p, "manage", hdsISettings2, i18n.T("herdr.host.manage", "Manage computers…"), p.Foreground, false).Clicked() && s.hostMenu {
			s.hostMenu = false
			s.hdm.managing, s.hdm.manageFrom = true, "hds"
		}
	})
}

func (a *App) hdsMoreMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, sel hdsSel, project *herdr.Workspace) {
	s := &a.hds
	hdsPopover(c, p, anchor, &s.moreMenu, &s.morePres, 182, true, func() {
		online := sel.Store != nil && sel.State.HerdrOnline
		if hdsPopItem(c, p, "newws", hdsIPlus, i18n.T("herdr.newWorkspace.menu", "New workspace…"), p.Foreground, !online).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsOpenNewWorkspace(sel)
		}
		if project != nil && sel.Store != nil {
			ws := *project
			hdsPopSep(c, p)
			hdsSection(c, p, hdsWsTitle(sel.State.Snapshot, sel.Host, &ws), 3.25)
			if sel.Host != nil {
				pinned := a.hdsIsWorkspacePinned(sel.Host.ID, ws)
				icon, label := sbIPin, i18n.T("herdr.menu.pin", "Pin")
				if pinned {
					icon, label = sbIPinFill, i18n.T("herdr.menu.unpin", "Unpin")
				}
				if hdsPopItem(c, p, "pinws", icon, label, p.Foreground, false).Clicked() && s.moreMenu {
					s.moreMenu = false
					a.hdsSetWorkspacePinned(sel.Host.ID, ws, !pinned)
				}
			}
			if hdsPopItem(c, p, "rename", hdsIPencil, i18n.T("herdr.menu.renameWorkspace", "Rename workspace…"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsAsk(&hdsPending{kind: "renameWorkspace", ws: ws})
			}
			if hdsPopItem(c, p, "folders", cmpFolderOpen, i18n.T("herdr.menu.folders", "Folders…"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsOpenFolders(ws)
			}
			if ws.GitRepo && hdsPopItem(c, p, "worktree", hdciGitBranch, i18n.T("herdr.menu.worktree", "Worktree…"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsOpenWorktree(ws)
			}
			if sel.State.Muted != nil {
				muted := sel.State.Muted[ws.ID]
				icon, label := hdsIBellOff, i18n.T("herdr.menu.muteWorkspace", "Mute notifications")
				if muted {
					icon, label = hdsIBell, i18n.T("herdr.menu.unmuteWorkspace", "Unmute notifications")
				}
				if hdsPopItem(c, p, "mute", icon, label, p.Foreground, false).Clicked() && s.moreMenu {
					s.moreMenu = false
					a.hdsMuteWorkspace(sel.Store, ws, !muted)
				}
			}
			if ws.WorktreeOf != "" && hdsPopItem(c, p, "remove-worktree", luTrash2, i18n.T("herdr.menu.removeWorktree", "Remove worktree…"), p.Destructive, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsAsk(&hdsPending{kind: "closeWorktree", ws: ws})
			}
			if hdsPopItem(c, p, "close", hdsIX, i18n.T("herdr.menu.closeWorkspace", "Close workspace…"), p.Destructive, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsAsk(&hdsPending{kind: "closeWorkspace", ws: ws})
			}
		}
		hdsPopSep(c, p)
		if sel.State.CanArchive && sel.Store != nil {
			if hdsPopItem(c, p, "archived", artGIArchive, i18n.T("herdr.archive.menu", "Past chats…"), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				a.hdsOpenArchive(sel)
			}
		}
		// Every unread conversation read at once (Discord: Cerk).
		if ids := hdsUnreadPanes(sel); len(ids) > 0 {
			if hdsPopItem(c, p, "allread", luCheckCheck, ux42MarkAllLabel(), p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				sel.Activity.MarkAllSeen(ids)
			}
		}
		a.hdsMoveAllItems(c, p, sel)
		if !a.hdsTreeOn() { // folders are the grouping
			group := i18n.T("herdr.sidebar.groupByWorkspace", "Group by workspace")
			if s.byWorkspace {
				group = i18n.T("herdr.sidebar.groupByStatus", "Group by status")
			}
			if hdsPopItem(c, p, "grouping", hdsILayers, group, p.Foreground, false).Clicked() && s.moreMenu {
				s.moreMenu = false
				s.byWorkspace = !s.byWorkspace
				hdsPrefFlag("alma.herdr.groupByWorkspace", s.byWorkspace)
			}
		}
		if len(sel.State.Snapshot.Workspaces) > 1 || a.hdsTreeOn() {
			hdsPopSep(c, p)
			a.hdsWsStyleItems(c, p)
			hdsPopSep(c, p)
			a.hdsSpaceSortItems(c, p)
			hdsPopSep(c, p)
		}
		if hdsPopItem(c, p, "reconnect", hdsIRefreshCw, i18n.T("herdr.sidebar.reconnect", "Reconnect"), p.Foreground, false).Clicked() && s.moreMenu {
			s.moreMenu = false
			switch {
			case sel.Host == nil || sel.Store == nil:
			case sel.Host.Remote:
				s.reg.Reconnect(sel.Host.ID)
			default:
				sel.Store.Kick()
			}
		}
	})
}

// hdsNewTabMenu opens under the window's new-chat button (sbNewButton);
// end aligns it to the anchor's right edge.
// hdsNewTabWs is the workspace the New Tab menu starts a tab in: the
// picked project, else the active tab's, else the first; nil when there
// is none.
func hdsNewTabWs(snap herdr.Snapshot, project *herdr.Workspace, activePane string) *herdr.Workspace {
	if project != nil {
		return project
	}
	if pane := snap.FindPane(activePane); pane != nil {
		if w := snap.FindWorkspace(pane.WorkspaceID); w != nil {
			return w
		}
	}
	if len(snap.Workspaces) == 0 {
		return nil
	}
	return &snap.Workspaces[0]
}

func (a *App) hdsNewTabMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, sel hdsSel, project *herdr.Workspace, end bool) {
	s := &a.hds
	snap := sel.State.Snapshot
	hdsPopover(c, p, anchor, &s.newTabMenu, &s.newTabPres, 195, end, func() {
		if len(snap.Workspaces) == 0 {
			if hdsPopItem(c, p, "newws", hdsIPlus, i18n.T("herdr.newWorkspace.menu", "New workspace…"), p.Foreground, false).Clicked() && s.newTabMenu {
				s.newTabMenu = false
				a.hdsOpenNewWorkspace(sel)
			}
			return
		}
		ws := *hdsNewTabWs(snap, project, hdsActivePane(sel, a.cvRoute()))
		// The agents listed are the ones installed where this workspace's
		// tabs run: with no project picked that's the active tab's
		// workspace, which may be in WSL (Discord: jym).
		key := ws.ID
		if sel.Host != nil {
			key = sel.Host.ID + "\x00" + ws.ID
		}
		if s.newTabAsked != key && sel.Store != nil {
			s.newTabAsked = key
			sel.Store.RefreshAgentsIn(ws.ID)
		}
		hdsSection(c, p, hdsWsTitle(snap, sel.Host, &ws), 4.875)
		// A plain shell first: a tab needn't start an agent.
		defKind, hasDef := a.hdsDefaultAgent()
		kinds := append([]herdr.AgentKindInfo{{Kind: "", Title: i18n.T("herdr.newTab.terminal", "Terminal")}}, herdr.InstalledKinds(sel.State.Installed)...)
		for _, k := range kinds {
			b := ui.ButtonBase(c.Key("agent-"+string(k.Kind))).FillWidth().Height(26).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(k.Title)
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				if k.Kind == "" {
					ui.Icon(c, hdciSquareTerminal).Size(14, 14).Shrink(0).TextColor(p.Foreground.Alpha(0.7))
				} else {
					hdsAgentMark(c, p, string(k.Kind), false, false)
				}
				ui.Text(c, k.Title).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				if hasDef && k.Kind == defKind {
					ui.Text(c, i18n.T("herdr.newTab.defaultBadge", "Default")).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
				}
			})
			if b.Clicked() && s.newTabMenu {
				a.hdsNewTab(sel, ws, k.Kind)
			}
		}
		// One Alma can install that this computer doesn't have: Settings'
		// Coding agents list, with Install beside each (X: @heyiwei5).
		if sel.Host != nil && !sel.Host.Remote && hdsAgentsMissing(sel.State) {
			if hdsPopItem(c, p, "more-agents", apIDownload, i18n.T("herdr.newTab.moreAgents", "Install more agents…"), p.MutedForeground, false).Clicked() && s.newTabMenu {
				s.newTabMenu = false
				a.showSettings("general", hdsAgentsAnchor)
			}
		}
		if ws.GitRepo {
			a.hdsWorktreeRow(c, p, sel, ws, s.newTabMenu)
		}
		if len(snap.Workspaces) > 1 {
			hdsPopSep(c, p)
			hdsSection(c, p, i18n.T("herdr.newTab.elsewhere", "In another workspace"), 3.25)
			elseTitle := "" // the agent a click starts; empty when it asks
			if hasDef && hdsAgentUsable(sel.State.Installed, defKind) {
				elseTitle = hdsDefaultAgentTitle(defKind)
			}
			ui.Scroll(c.Key("elsewhere")).FillWidth().MaxHeight(156).Children(func() {
				parent := false // as in hdsSpaces
				for _, w := range a.hdsSortedSpaces(sel) {
					if !w.Nested {
						parent = w.ID != ws.ID
					}
					if w.ID == ws.ID {
						continue
					}
					w := w
					wTitle := hdsWsTitle(snap, sel.Host, &w)
					b := ui.ButtonBase(c.Key("ws-"+w.ID)).FillWidth().Height(26).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(wTitle)
					if w.Nested && parent {
						b.PaddingStart(6.5 + hdsNestIn)
					}
					if b.Hovered() {
						b.Background(p.Muted)
					}
					b.Children(func() {
						ui.Text(c, wTitle).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
						if elseTitle != "" {
							ui.Text(c, elseTitle).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
						}
					})
					if b.Clicked() && s.newTabMenu {
						a.hdncNewChatIn(sel, w, nil)
					}
				}
			})
		}
		hdsPopSep(c, p)
		if hdsPopItem(c, p, "newws", hdsIPlus, i18n.T("herdr.newWorkspace.menu", "New workspace…"), p.Foreground, false).Clicked() && s.newTabMenu {
			s.newTabMenu = false
			a.hdsOpenNewWorkspace(sel)
		}
	})
}

// hdsNewTab starts an agent in a new tab of ws, in ws's configured folder
// (falling back to its first tab's pane cwd if absent), and opens it.
func (a *App) hdsNewTab(sel hdsSel, ws herdr.Workspace, agent herdr.AgentKind) {
	a.hdsNewTabWithGroup(sel, ws, agent, nil)
}

func (a *App) hdsNewTabWithGroup(sel hdsSel, ws herdr.Workspace, agent herdr.AgentKind, group *herdr.ThreadGroup) {
	s := &a.hds
	if sel.Store == nil || sel.Host == nil || s.starting {
		return
	}
	s.newTabMenu = false
	s.starting = true
	snap := sel.State.Snapshot
	// The workspace as the store has it now: its worktree switch or folder
	// may have just moved.
	if w := snap.FindWorkspace(ws.ID); w != nil {
		ws = *w
	}
	cwd := snap.WorkspaceFolder(ws)
	var groupCopy *herdr.ThreadGroup
	if group != nil {
		g := *group
		groupCopy = &g
	}
	st, host := sel.Store, sel.Host.ID
	if wt := hdsWorktreeOn(ws); wt || herdr.AgentHasChat(string(agent)) {
		// Chat-capable agents open a ready-to-type chat page right away,
		// where the model and thinking level to start on are picked
		// (hds_launch.go), and defer opening the tab (and making the
		// worktree) until the first message is sent; bare terminals have no
		// composer, so they create the worktree immediately.
		s.starting = false
		lazy := herdr.AgentHasChat(string(agent))
		cr := &hdsCreating{id: hdsCreatingID(), host: host, store: st, ws: ws, agent: agent, group: groupCopy, cwd: cwd, worktree: wt, lazy: lazy}
		if lazy {
			cr.draft = &hdcDraft{caret: -1, hov: -1, focus: true}
		}
		s.creating = cr
		a.navigate(herdr.PaneRoute(host, cr.id))
		if !lazy {
			a.hdsCreate(cr, wt)
		}
		return
	}
	freshCwd, permMode := cwd, hdsSavedPermMode(agent)
	go func() {
		id, err := st.NewAgentTabWithPerm(a.ctx, ws, cwd, agent, false, permMode)
		a.update(func() {
			s.starting = false
			if err != nil {
				a.pushToast(toastError, i18n.T("herdr.newTab.failed", "Couldn't open a new tab: {{error}}", "error", err.Error()), "")
				return
			}
			if groupCopy != nil && id != "" {
				a.hdsSetPaneGroup(host, st, id, groupCopy)
			}
			if id != "" {
				artHdDockDrop(host, id)
			}
			// Open it now, not once the snapshot lists it: herdr has the
			// pane, and its screen reads by id.
			if id != "" && st.State().Snapshot.FindPane(id) == nil {
				s.fresh, s.freshHost, s.freshUntil = herdr.Pane{ID: id, WorkspaceID: ws.ID, Cwd: freshCwd, Agent: string(agent), Scrollback: -1}, host, time.Now().Add(hdsFreshFor)
				time.AfterFunc(hdsFreshFor, func() { a.update(func() {}) }) // to "Pane closed" if it never shows
			}
			a.hdsOpenNewPane(host, id)
		})
	}()
}

func (a *App) hdsMuteWorkspace(st *herdr.Store, ws herdr.Workspace, on bool) {
	go func() {
		if err := st.SetWorkspaceMuted(a.ctx, ws, on); err != nil {
			a.hdsFail("herdr.menu.muteFailed", "Couldn't change notifications: {{error}}", err)
		}
	}()
}

func (a *App) hdsMuteTab(st *herdr.Store, t herdr.Tab, on bool) {
	go func() {
		if err := st.SetTabMuted(a.ctx, t, on); err != nil {
			a.hdsFail("herdr.menu.muteFailed", "Couldn't change notifications: {{error}}", err)
		}
	}()
}

// ---- the list ----

func (a *App) hdsNav(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	if s.rowAt == nil {
		s.rowAt = map[string]float32{}
	}
	clear(s.rowAt)
	s.barIn, s.nyIn, s.scrub.on = false, false, false
	s.trayBlocked, s.trayDone = 0, 0
	// The list, with the queue pill and the scrubber over it (hds_scrub.go).
	ui.Box(c.Key("hds-nav-wrap")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		nav := ui.Scroll(c.Key("hds-nav")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Label(i18n.T("herdr.sidebar.agentsOn", "Agents on {{name}}", "name", hdsHostName(sel.Host)))
		if sel.Store != nil && !sel.State.Live {
			nav.Opacity(.6)
		}
		nav.TrackScroll(&s.navScroll)
		nav.Children(func() {
			in := ui.Column(c.Key("hds-nav-in")).FillWidth().Padding(0, 8, 10, 8)
			a.hdsCullBegin(c, in)
			in.Children(func() {
				a.bdEntry(c, p, sel)
				a.lgEntry(c, p, sel)
				if a.hdsAllHostsOn(sel) {
					a.hdsAllList(c, p, sel) // hds_allhosts.go
				} else {
					a.hdsList(c, p, sel)
				}
				a.hdsArchivedRow(c, p, sel)
			})
			a.hdsCullEnd()
			s.navInY = in.LayoutBounds().Y
			if s.barIn {
				s.barBottom -= s.navInY // in the list's content
			}
			if s.nyIn {
				s.nyBottom -= s.navInY
			}
		})
		a.hdsTrayPill(c, p, s.trayBlocked, s.trayDone)
		a.hdsScrubber(c, p, sel)
	})
	// IntersectionObserver rooted at the nav: an edge that only touches
	// its top still intersects, so the bar is gone once scrolled past it.
	gone := s.barIn && s.navScroll.Y > s.barBottom
	if gone != s.barGone {
		s.barGone = gone
		c.Invalidate()
	}
	// Needs you scrolled away (or, with nothing waiting, the top of the
	// list): the pill stands in.
	trayEnd := float32(120)
	if s.nyIn {
		trayEnd = s.nyBottom
	}
	tray := s.navScroll.Y > trayEnd
	if tray != s.trayGone {
		s.trayGone = tray
		c.Invalidate()
	}
	a.hdsLandTick(c)
}

func hdsPlaceholder(c *ui.Context, p *theme.Palette, title, detail string, spinner bool, extra func()) {
	ui.Column(c.Key("hds-ph")).Grow(1).Padding(32.5, 13).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if spinner {
			hdsSpin(ui.Icon(c, hdsILoader2).Size(13, 13).Margin(0, 0, 9.75, 0).TextColor(p.MutedForeground))
		}
		ui.Text(c, title).FontSize(13).FontWeight(500).LineHeight(1.5).TextColor(p.Foreground).TextAlign(ui.Center)
		if detail != "" {
			ui.Text(c, detail).Margin(3.25, 0, 0, 0).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).TextAlign(ui.Center)
		}
		if extra != nil {
			extra()
		}
	})
}

func (a *App) hdsList(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	a.hdsPrefs()
	st := sel.State
	if sel.Store == nil || st.Available == herdr.AvailUnknown {
		failing := sel.Host != nil && sel.Host.Status != nil &&
			(sel.Host.Status.State == herdr.TunnelError || sel.Host.Status.State == herdr.TunnelClosed)
		if failing {
			hdsPlaceholder(c, p, i18n.T("herdr.empty.unreachable", "Can't reach {{name}}", "name", hdsHostName(sel.Host)), sel.Host.Status.Error, false, nil)
		} else {
			hdsPlaceholder(c, p, i18n.T("herdr.empty.connecting", "Connecting…"), "", true, nil)
		}
		return
	}
	if st.Available == herdr.AvailNo {
		hdsPlaceholder(c, p, i18n.T("herdr.empty.tooOld", "Update Alma on that computer to use its agents here."), "", false, nil)
		return
	}
	if a.hdsOnboardCard(c, p, sel) {
		return
	}
	if !st.HerdrOnline {
		d := i18n.T("herdr.empty.offlineDetail", "Start herdr on that computer and its agents show up here.")
		if st.OfflineReason != "" {
			d += " " + st.OfflineReason + "."
		}
		var retry func()
		if sel.Store != nil {
			retry = func() {
				if g4Btn(c, p, g4B{v: g4Outline, sm: true, label: i18n.T("common.retry", "Retry")}).Margin(9.75, 0, 0, 0).Clicked() {
					sel.Store.Kick()
				}
			}
		}
		hdsPlaceholder(c, p, i18n.T("herdr.empty.offline", "herdr isn't running"), d, false, retry)
		return
	}
	a.hdsNoAgentCard(c, p, sel)
	snap := st.Snapshot
	hostKey := ""
	if sel.Host != nil {
		hostKey = sel.Host.ID
	}
	if len(snap.Workspaces) == 0 && !st.Live {
		if a.hds.connSince == nil {
			a.hds.connSince = map[string]time.Time{}
		}
		since, ok := a.hds.connSince[hostKey]
		if !ok {
			since = time.Now()
			a.hds.connSince[hostKey] = since
		}
		elapsed := time.Since(since)
		title := i18n.T("herdr.empty.connecting", "Connecting…")
		var retry func()
		if elapsed >= ux4ConnEscalate {
			secs := strconv.Itoa(int(elapsed / time.Second))
			title = i18n.T("herdr.empty.connectingElapsed", "Connecting · {{seconds}}s", "seconds", secs)
			c.After(time.Second)
			if sel.Store != nil {
				retry = func() {
					if g4Btn(c, p, g4B{v: g4Outline, sm: true, label: i18n.T("common.retry", "Retry")}).Margin(9.75, 0, 0, 0).Clicked() {
						a.hds.connSince[hostKey] = time.Now()
						sel.Store.Kick()
					}
				}
			}
		} else {
			c.After(ux4ConnEscalate - elapsed)
		}
		hdsPlaceholder(c, p, title, "", true, retry)
		return
	}
	if a.hds.connSince != nil {
		delete(a.hds.connSince, hostKey)
	}
	if len(snap.Workspaces) == 0 {
		hdsPlaceholder(c, p, i18n.T("herdr.empty.noWorkspaces", "No workspaces yet"), i18n.T("herdr.empty.noWorkspacesDetail", "Create a workspace for a folder first, then start an agent in it."), false, func() {
			if g4Btn(c, p, g4B{v: g4Outline, sm: true, label: i18n.T("herdr.newWorkspace.menu", "New workspace…")}).Margin(9.75, 0, 0, 0).Clicked() {
				a.hdsOpenNewWorkspace(sel)
			}
		})
		return
	}

	project := a.hdsProjectOf(sel)
	pid := ""
	if project != nil {
		pid = project.ID
	}
	act := sel.Activity.State()
	list := a.hdsConversations(sel, &act, pid) // a swarm's workers Under its coordinator
	// A chat moved into Herdr Core stays open (hds_migrate.go).
	a.hdsFollowMove(sel)
	activeTab := ""
	if pane := snap.FindPane(hdsActivePane(sel, a.cvRoute())); pane != nil {
		activeTab = herdr.ConversationRowID(snap, pane.ID)
	}
	now := c.Now()
	nowMs := now.UnixMilli()
	// Snoozed chats (auto-snoozed on rate limits or manually snoozed) move into
	// their own collapsible "Snoozed" shelf, and Later chats (hds_later.go) move
	// into the bottom collapsible "Later" section, out of Pinned / Needs you /
	// Working / Settled / Workspaces.
	// What the user is done with (hds_done.go) goes under even that.
	laterMap := a.hdsLaterTabs(hostKey)
	split := s.lists.split.ofPutAway(list, laterMap, sel.State.DoneTabs, nowMs) // hds_listmemo.go
	if split.until < 1<<63-1 {
		d := time.Duration(split.until-nowMs)*time.Millisecond + 25*time.Millisecond
		if d < 25*time.Millisecond {
			d = 25 * time.Millisecond
		}
		if d > time.Hour {
			d = time.Hour
		}
		c.After(d)
	}
	snoozed, laterRows, doneRows, list := split.snoozed, split.laterRows, split.doneRows, split.rest
	urgent, needs := split.urgent, split.needs
	// Pinned chats (hds_pinned.go) sit in their own section, out of the lists below.
	// One waiting on you is under Needs you as well.
	var pins []string
	if sel.Host != nil {
		pins = a.hdsPinnedTabs(sel.Host.ID)
	}
	parts := s.lists.pins.of(list, pins)
	pinned, list := parts.pinned, parts.rest
	shown := list
	if s.unreadOnly {
		pinned, snoozed, laterRows = hdsUnreadOf(pinned, activeTab), hdsUnreadOf(snoozed, activeTab), hdsUnreadOf(laterRows, activeTab)
		doneRows = hdsUnreadOf(doneRows, activeTab)
		shown = s.lists.shown.of(list, activeTab)
	}

	tree := a.hdsTreeOn()
	if len(snap.Workspaces) > 1 && !tree {
		hdsWorkspaceBarHead(c, p)
		a.hdsWorkspaces(c, p, sel, pid)
	}
	s.trayBlocked, s.trayDone = split.needUnits, parts.done
	s.trayDoneID, s.trayDoneTime = "", 0
	if hdsKnowsTimes(snap) {
		s.trayDoneID, s.trayDoneTime = parts.doneID, parts.doneTime
	}
	a.hds.folding = false
	if s.unreadOnly {
		s.accW = hdsAccWidthGroups(c, nowMs, pinned, list)
	} else {
		s.accW = parts.acc.of(hdsDayKeyOf(now), func() float32 { return hdsAccWidthGroups(c, nowMs, pinned, list) })
	}
	a.hdsMigrateNote(c, p, sel) // the old herdr's chats can move into Herdr Core
	if len(pinned) > 0 {
		a.hdsPinnedSection(c, p, sel, pinned, project == nil, activeTab, nowMs)
	}
	if len(urgent) > 0 {
		a.hdsNeedsYou(c, p, sel, needs, activeTab, nowMs)
	}
	// Put away, last under everything.
	away := func() {
		if len(laterRows) > 0 {
			a.hdsLaterSection(c, p, sel, laterRows, laterMap, project == nil, activeTab, nowMs)
		}
		if len(doneRows) > 0 {
			a.hdsDoneSection(c, p, sel, doneRows, project == nil, activeTab, nowMs)
		}
	}
	switch {
	case s.unreadOnly && len(shown) == 0 && len(snoozed) == 0 && len(laterRows) == 0 && len(doneRows) == 0:
		hdsPlaceholder(c, p, i18n.T("herdr.sidebar.allRead", "All caught up"), "", false, func() {
			if g4Btn(c, p, g4B{v: g4Ghost, sm: true, label: i18n.T("herdr.sidebar.showAll", "Show all"), fg: p.Foreground.Alpha(0.6)}).Margin(6.5, 0, 0, 0).Clicked() {
				s.unreadOnly = false
			}
		})
		return
	case len(list) == 0 && (len(pinned) > 0 || len(snoozed) > 0 || len(laterRows) > 0 || len(doneRows) > 0):
		if len(snoozed) > 0 {
			a.hdsSnoozedSection(c, p, sel, snoozed, project == nil, activeTab, nowMs)
		}
		away()
		return
	case len(list) == 0 && (s.byWorkspace || tree) && project == nil && hdsAnyEmptySpace(snap):
		// Every workspace's last tab is closed: their names are the list.
	case len(list) == 0:
		hdsPlaceholder(c, p, i18n.T("herdr.sidebar.nothingHere", "No conversations here yet"), "", false, nil)
		return
	}
	c.After(time.Minute - time.Duration(now.UnixNano())%time.Minute)
	// Only a header with nothing above it sits close to the top.
	first := len(urgent) == 0 && len(pinned) == 0 && len(snoozed) == 0 && len(snap.Workspaces) <= 1
	if s.byWorkspace || tree {
		if len(snoozed) > 0 {
			a.hdsSnoozedSection(c, p, sel, snoozed, project == nil, activeTab, nowMs)
		}
		if tree {
			a.hdsTree(c, p, sel, shown, activeTab, nowMs)
		} else {
			a.hdsSpaces(c, p, sel, project, shown, activeTab, first, nowMs)
		}
		away()
		return
	}
	a.hdsAttention(c, p, sel, project, shown, urgent, snoozed, activeTab, nowMs)
	away()
}

// hdsAnyEmptySpace is whether a workspace stayed with no tab in it.
func hdsAnyEmptySpace(snap herdr.Snapshot) bool {
	for _, ws := range snap.Workspaces {
		if len(snap.SpaceTabs(ws)) == 0 {
			return true
		}
	}
	return false
}

// hdsNestIn is how far a worktree's space stands in under its
// repository's own (herdr.NestWorktrees).
const hdsNestIn = float32(12)

// hdsSpaces is the rows grouped by workspace, each space under its name
// (or, with one space chosen, without one).
func (a *App) hdsSpaces(c *ui.Context, p *theme.Palette, sel hdsSel, project *herdr.Workspace, shown []herdr.Conversation, activeTab string, first bool, now int64) {
	s := &a.hds
	snap := sel.State.Snapshot
	spaces := a.hdsSortedSpaces(sel)
	if project != nil {
		spaces = []herdr.Workspace{*project}
	}
	home := hdsHomes(shown)
	homeWs := make(map[string]string, len(shown))
	for _, cv := range shown {
		if hdsIsLead(cv) {
			if _, ok := homeWs[cv.Tab.ID]; !ok {
				homeWs[cv.Tab.ID] = cv.Tab.WorkspaceID
			}
		}
	}
	var parts []hdsSpacePart
	parent := false // the last space of its own is drawn, so its worktrees go under it
	for _, ws := range spaces {
		if !ws.Nested {
			parent = false
		}
		var items []herdr.Conversation
		for _, cv := range shown {
			wsID := homeWs[home(cv)]
			if wsID == "" {
				wsID = cv.Tab.WorkspaceID
			}
			if ws.Has(wsID) {
				items = append(items, cv)
			}
		}
		// A workspace whose last tab was closed keeps its name in the list
		// by workspace, for a new tab or its menu (Discord: Ian).
		empty := s.byWorkspace && len(snap.SpaceTabs(ws)) == 0
		if len(items) == 0 && (s.unreadOnly || project == nil && !empty) {
			continue
		}
		parts = append(parts, hdsSpacePart{ws: ws, items: items, nested: ws.Nested && parent})
		if !ws.Nested {
			parent = true
		}
	}
	space := func(pt hdsSpacePart, top float32, title string) {
		ws, items, nested := pt.ws, pt.items, pt.nested
		col := ui.Column(c.Key("ws:" + ws.ID)).Shrink(0).Transition(a.hdsGroupMotion())
		if nested {
			top = 8
			col.PaddingStart(hdsNestIn)
		}
		col.Children(func() {
			wsPinned := sel.Host != nil && a.hdsIsWorkspacePinned(sel.Host.ID, ws)
			if project != nil {
				ui.Box(c).Height(8).Shrink(0)
			} else {
				var head ui.Element
				switch {
				case w3On():
					head = ui.Row(c.Key("wshead:"+ws.ID)).Shrink(0).Gap(4).Padding(top, 8, 5, 8).AlignItems(ui.Center).Children(func() {
						if wsPinned {
							ui.Icon(c, sbIPinFill).Size(10, 10).Shrink(0).TextColor(p.Foreground.Alpha(0.45))
						}
						if nested {
							ui.Icon(c, hdciGitBranch).Size(10, 10).Shrink(0).TextColor(p.Foreground.Alpha(0.45))
						}
						ui.Text(c, title).Shrink(1).MinWidth(0).FontSize(11.5).LineHeight(17.0 / 11.5).
							TextColor(p.Foreground.Alpha(0.45)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					})
				case s.byWorkspace: // .nav-gl: padding 14px 8px 4px
					head = ui.Row(c.Key("wshead:"+ws.ID)).Shrink(0).Gap(4).Padding(top, 8, 4, 8).AlignItems(ui.Center).Children(func() {
						if wsPinned {
							ui.Icon(c, sbIPinFill).Size(10, 10).Shrink(0).TextColor(p.MutedForeground)
						}
						if nested {
							ui.Icon(c, hdciGitBranch).Size(10, 10).Shrink(0).TextColor(p.MutedForeground)
						}
						hdsGroupLabel(c, p, title, p.MutedForeground).Shrink(1).MinWidth(0)
					})
				default:
					// Under Settled's own .nav-gl a space is a step down: 400,
					// no tracking, fainter, so the two don't read as peers.
					head = ui.Row(c.Key("wshead:"+ws.ID)).Shrink(0).Gap(4).Padding(top-4, 8, 2, 8).AlignItems(ui.Center).Children(func() {
						if wsPinned {
							ui.Icon(c, sbIPinFill).Size(9.5, 9.5).Shrink(0).TextColor(p.MutedForeground.Alpha(0.75))
						}
						if nested {
							ui.Icon(c, hdciGitBranch).Size(9.5, 9.5).Shrink(0).TextColor(p.MutedForeground.Alpha(0.75))
						}
						ui.Text(c, title).Shrink(1).MinWidth(0).FontSize(mgTextLabel).LineHeight(1.43).
							TextColor(p.MutedForeground.Alpha(0.75)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					})
				}
				a.hdsWsMenu(sel, head, &ws)
			}
			var tabIDs []string
			for _, t := range snap.SpaceTabs(ws) {
				tabIDs = append(tabIDs, t.ID)
			}
			a.hdsSpaceRows(c, p, sel, ws, items, tabIDs, project == nil, activeTab, now)
		})
	}
	if s.byWorkspace && project == nil {
		a.hdsKnowMachines(sel.Store)
		if list := hdsByComputer(parts, a.hdsMachinesOf(sel.Store), !s.unreadOnly); list != nil {
			a.hdsComputers(c, p, sel, list, activeTab, space)
			return
		}
	}
	for i, pt := range parts {
		top := float32(14)
		if first && i == 0 {
			top = 4
		}
		space(pt, top, hdsWsTitle(snap, sel.Host, &pt.ws))
	}
}

// hdsWorkspaceBarHead names the chips under it, in the list's own group
// header (as Today): a wrap of bare names read as stray words, not as the
// workspaces they filter to.
func hdsWorkspaceBarHead(c *ui.Context, p *theme.Palette) {
	label := i18n.T("herdr.sidebar.workspaces", "Workspaces")
	if w3On() {
		ui.Text(c, label).Shrink(0).Padding(8, 8, 3, 8).FontSize(11.5).LineHeight(17.0 / 11.5).
			TextColor(p.Foreground.Alpha(0.45)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
		return
	}
	hdsGroupLabel(c, p, label, p.MutedForeground).Shrink(0).Padding(10, 8, 2, 8)
}

// hdsWorkspaceBar is WorkspaceBar: All and each space as chips, wrapped;
// the one chosen wears a pill that glides between them. Once a host holds more
// than hdsWsChipsFolded entries, extra spaces fold into a quiet "+N ⌄"
// overflow chip that opens the searchable workspace dropdown (Discord: arche).
func (a *App) hdsWorkspaceBar(c *ui.Context, p *theme.Palette, sel hdsSel, selected string) {
	s := &a.hds
	snap := sel.State.Snapshot
	nowMs := c.Now().UnixMilli()
	var laterMap map[string]int64
	if sel.Host != nil {
		laterMap = a.hdsLaterTabs(sel.Host.ID)
	}
	waiting := map[string]bool{}
	for _, pn := range snap.Panes {
		if pn.Agent != "" && pn.AgentStatus == herdr.StatusBlocked && !pn.IsSnoozed(nowMs) && laterMap[pn.TabID] <= nowMs {
			if w := snap.SpaceOf(pn.WorkspaceID); w != nil {
				waiting[w.ID] = true
			}
		}
	}
	spaces := a.hdsWsSpacesOf(sel)
	shown, hidden := spaces, []*herdr.Workspace(nil)
	if len(spaces) > hdsWsChipsFolded+1 {
		shown, hidden = hdsFoldedSpaces(spaces, selected, hdsWsChipsFolded)
	}
	hiddenWaiting := false
	for _, ws := range hidden {
		if ws != nil && waiting[ws.ID] {
			hiddenWaiting = true
			break
		}
	}
	bar := ui.Row(c.Key("hds-chips")).Shrink(0).Wrap().Gap(w3Num(2, 6)).Padding(2, 0)
	if r := bar.LayoutBounds(); r.H > 0 { // last frame's; laid out once, it is where the header looks
		s.barBottom, s.barIn = r.Y+r.H, true
	}
	bar.Children(func() {
		for _, ws := range shown {
			if ws == nil {
				a.hdsChip(c, p, sel, nil, selected == "", false, false, false)
				continue
			}
			ws := *ws
			pinned := sel.Host != nil && a.hdsIsWorkspacePinned(sel.Host.ID, ws)
			a.hdsChip(c, p, sel, &ws, selected == ws.ID, waiting[ws.ID], sel.State.Muted != nil && sel.State.Muted[ws.ID], pinned)
		}
		if len(hidden) > 0 {
			retro := w3On()
			radius := w3Num(mgRowRadius, 999)
			tip := i18n.T("herdr.sidebar.wsMore", "{{count}} more", "count", strconv.Itoa(len(hidden)))
			b := ui.ButtonBase(c.Key("chip-more")).Height(26).MinWidth(0).Shrink(0).Radius(radius).
				Padding(0, w3Num(8, 10)).Gap(4).AlignItems(ui.Center).Label(tip)
			szTitleTip(c, p, b, tip)
			hov := b.Hovered() || s.wsDropMenu
			fg := p.Foreground.Alpha(0.65)
			switch {
			case !retro:
				fg = p.MutedForeground
				if hov {
					fg = p.Foreground
					b.Background(sbHoverFill(p))
				}
			case hov:
				b.Background(p.Foreground.Alpha(0.1))
				fg = p.Foreground
			default:
				b.Background(p.Foreground.Alpha(0.06))
			}
			b.Transition(colorFade(150 * time.Millisecond))
			fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
			b.Children(func() {
				if hiddenWaiting {
					hdsWsWaitDot(c)
				}
				ui.Text(c, "+"+strconv.Itoa(len(hidden))).FontSize(12).FontWeight(500).LineHeight(1.4).
					FontFeatures("tnum").TextColor(fg).NoWrap()
				ui.Icon(c, hdsIChevronDown).Size(10.5, 10.5).Shrink(0).TextColor(fg.Alpha(0.8))
			})
			if b.Clicked() {
				s.wsDropMenu = !s.wsDropMenu
				if s.wsDropMenu {
					s.wsDropQ, s.wsDropHi, s.wsDropFocus = "", -1, true
				}
			}
			popW := max(bar.Bounds().W, 216)
			hdsPopover(c, p, bar, &s.wsDropMenu, &s.wsDropPres, popW, false, func() {
				a.hdsSpaceMenuBody(c, p, sel, selected, "wsmore", &s.wsDropMenu, &s.wsDropQ, &s.wsDropHi, &s.wsDropFocus, true)
			})
			if !s.wsDropMenu && (s.wsDropQ != "" || s.wsDropHi != -1) {
				s.wsDropQ, s.wsDropHi, s.wsDropFocus = "", -1, false
			}
		}
	})
}

func (a *App) hdsChip(c *ui.Context, p *theme.Palette, sel hdsSel, ws *herdr.Workspace, on, waiting, muted, pinned bool) {
	id, label, title, machine := "", i18n.T("herdr.sidebar.all", "All"), i18n.T("herdr.sidebar.all", "All"), ""
	if ws != nil {
		id, label = ws.ID, ws.Label
		machine = hdsWsMachine(sel.State.Snapshot, sel.Host, ws)
		title = hdsWsTitle(sel.State.Snapshot, sel.Host, ws)
	}
	retro := w3On()
	// Magpie: words in --ctl-fg on nothing, --fg on --pill hovered; the
	// chosen one is the open page's card. Retro keeps the filled pills.
	radius := w3Num(mgRowRadius, 999)
	b := ui.ButtonBase(c.Key("chip:" + id)).Height(26).MinWidth(0).Shrink(1).Radius(radius).Label(title)
	hov := b.Hovered()
	fg := p.Foreground.Alpha(0.75)
	switch {
	case !retro && on:
		fg = p.Foreground
	case !retro:
		fg = mgCtlFg(p)
		if hov {
			fg = p.Foreground
			b.Background(sbHoverFill(p))
		}
	case on:
		fg = p.Background
	case hov:
		b.Background(p.Foreground.Alpha(0.1))
	default:
		b.Background(p.Foreground.Alpha(0.06))
	}
	b.Transition(colorFade(150 * time.Millisecond))
	fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
	sc := float32(1)
	if b.Pressed() {
		sc = .96
	}
	if sc = fadeValue(b, scaleKey{}, sc, 150*time.Millisecond); sc != 1 {
		b.TransformOrigin(.5, .5).Scale(sc, sc)
	}
	content := func() {
		if waiting {
			hdsStatusDot(c, p, herdr.StatusBlocked, "chip:"+id)
		}
		if pinned {
			pc := p.Foreground.Alpha(0.45)
			if !retro {
				pc = p.MutedForeground
			} else if on {
				pc = p.Background.Alpha(0.75)
			}
			ui.Icon(c, sbIPinFill).Size(10, 10).Shrink(0).TextColor(pc)
		}
		ui.Text(c, label).Shrink(1).MinWidth(0).FontSize(12.5).FontWeight(500).LineHeight(1.4).TextColor(fg).MaxLines(1).Ellipsis("…")
		if machine != "" {
			mc := p.Foreground.Alpha(0.42)
			if !retro {
				mc = p.MutedForeground
			} else if on {
				mc = p.Background.Alpha(0.65)
			}
			ui.Text(c, machine).Shrink(0).FontSize(10.5).LineHeight(1.4).TextColor(mc).NoWrap()
		}
		if muted {
			bc := p.Foreground.Alpha(0.4)
			if !retro {
				bc = p.MutedForeground
			} else if on {
				bc = p.Background.Alpha(0.7)
			}
			ui.Icon(c, hdsIBellOff).Size(11, 11).Shrink(0).TextColor(bc)
		}
	}
	b.Children(func() {
		// Absolute children paint over the ones in flow: the label is a
		// layer over the pill, sized by an invisible copy in flow.
		pad := w3Num(9, 11)
		ui.Row(c.Key("room")).MinWidth(0).Shrink(1).Height(26).Gap(5).Padding(0, pad).AlignItems(ui.Center).Invisible().Children(content)
		if on {
			pill := ui.Box(c.Key("pill")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(radius).PassThrough().
				Transition(ui.ElementTransition{Animation: &hdsSpring, Match: hdsChipMatch{}})
			if retro {
				pill.Background(p.Foreground)
			} else {
				sbOnLook(pill, p)
			}
		}
		ui.Row(c.Key("fg")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Gap(5).Padding(0, pad).AlignItems(ui.Center).PassThrough().Children(content)
	})
	if b.Clicked() && sel.Host != nil {
		a.hdsPickProject(sel, id)
	}
	if ws != nil && b.RightClicked() {
		a.hdsWsMenu(sel, b, ws)
	}
}

// hdsNeedsYou is the "Needs you" section: the agents asking, then the
// finished ones unread, as rows like every other section's; it folds to its
// header.
// hdsTrayRows is how many rows Needs you shows before "N more".
const hdsTrayRows = 3

func (a *App) hdsNeedsYou(c *ui.Context, p *theme.Palette, sel hdsSel, needs []herdr.Conversation, activeTab string, now int64) {
	s := &a.hds
	snap := sel.State.Snapshot
	blocked := false
	for _, cv := range needs {
		if cv.Pane.AgentStatus == herdr.StatusBlocked {
			blocked = true
		}
	}
	// Its height springs only as it comes and goes (motion.div from height
	// 0 to auto): a fold inside is Reveal's alone. Animating every size
	// change made it chase Reveal's spring and still be settling, a few
	// DIPs too tall, long after (the drag shot sat ~5 DIPs low).
	ny := ui.Column(c.Key("needs-you")).Shrink(0).Clip().Padding(w3Num(10, 7), 0, 0, 0).Margin(0, 0, 2, 0).
		Transition(ui.ElementTransition{Animation: &hdsSpring, Colors: true, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{}})
	if r := ny.LayoutBounds(); r.H > 0 { // last frame's: the queue pill stands in once scrolled past
		s.nyBottom, s.nyIn = r.Y+r.H, true
	}
	// The first few; the rest wait behind "N more".
	units := hdsUnits(needs)
	rows := units
	if !s.needsYouAll && len(rows) > hdsTrayRows {
		rows = rows[:hdsTrayRows]
	}
	ny.Children(func() {
		if a.hdsFoldHead(c, p, "ny", i18n.T("herdr.sidebar.needsYou", "Needs you"), len(units), blocked, s.folded) {
			s.folded = !s.folded
			hdsPrefFlag("alma.herdr.needsYouFolded", s.folded)
		}
		s.folding = hdsReveal(c, "ny-reveal", !s.folded, func(body ui.Element) {
			body.Children(func() {
				ui.Column(c.Key("ny-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
					for _, u := range rows {
						space := ""
						if w := snap.FindWorkspace(u.Lead.Tab.WorkspaceID); w != nil {
							space = hdsWsTitle(snap, sel.Host, w)
						}
						ui.Column(c.Key("row:" + u.Lead.RowID())).Shrink(0).Radius(7).Transition(hdsItem()).Children(func() {
							a.hdsUnitRows(c, p, sel, u, space, true, activeTab, now, false)
						})
					}
					if len(units) > hdsTrayRows {
						label := i18n.T("herdr.chat.moreFiles", "{{count}} more", "count", strconv.Itoa(len(units)-hdsTrayRows))
						if s.needsYouAll {
							label = i18n.T("sidebar.gtd.showLess", "Show less")
						}
						if hdsMoreRow(c, p, "ny-more", label) { // hds_merge.go
							s.needsYouAll = !s.needsYouAll
						}
					}
				})
			})
		})
	})
}

// hdsSpaceRows is SpaceRows: a space's rows in herdr's order. Dragging one
// moves it among them; the others make way, and the drop is one tab.move.
func (a *App) hdsSpaceRows(c *ui.Context, p *theme.Palette, sel hdsSel, ws herdr.Workspace, items []herdr.Conversation, tabIDs []string, showProject bool, activeTab string, now int64) {
	s := &a.hds
	if s.rowTop == nil {
		s.rowTop, s.rowH = map[string]float32{}, map[string]float32{}
	}
	// A unit is a row (hds_nest.go): a tab's further agents ride under its
	// lead, and a drag moves them together.
	units := hdsUnits(items)
	if sel.Host != nil {
		if groups := a.hdsTabGroups(sel.Host.ID); len(groups) > 0 {
			hasGrouped := false
			for _, u := range units {
				if _, ok := groups[u.Lead.Tab.ID]; ok {
					hasGrouped = true
					break
				}
			}
			if hasGrouped {
				ui.Column(c.Key("rows:" + ws.ID)).Shrink(0).Children(func() {
					a.hdsRenderBlocks(c, p, sel, "ws:"+ws.ID, units, false, activeTab, now, false, false)
				})
				return
			}
		}
	}
	canDrag := sel.Store != nil && len(units) >= 2
	byID := map[string]hdsUnit{}
	for _, u := range units {
		byID[u.Lead.RowID()] = u
	}
	order := units
	d := s.drag
	if d != nil && d.ws == ws.ID {
		order = nil
		seen := map[string]bool{}
		for _, id := range d.order {
			if u, ok := byID[id]; ok {
				order = append(order, u)
				seen[id] = true
			}
		}
		for _, u := range units {
			if !seen[u.Lead.RowID()] {
				order = append(order, u)
			}
		}
	} else {
		d = nil
	}
	ui.Column(c.Key("rows:" + ws.ID)).Shrink(0).Children(func() {
		for _, u := range order {
			u := u
			cv := u.Lead
			id := cv.RowID()
			dragging := d != nil && d.id == id && d.moved && !d.out
			w := ui.Column(c.Key("row:" + id)).Shrink(0).Radius(7)
			lb := w.LayoutBounds()
			s.rowTop[id], s.rowH[id] = lb.Y, lb.H
			if dragging {
				if p.Dark {
					w.Background(p.Sidebar).Shadow(0, 6, 18, -4, ui.RGBA(0, 0, 0, 0.6)).Shadow(0, 0, 0, .5, ui.RGBA(255, 255, 255, 0.08))
				} else {
					w.Background(p.Background).Shadow(0, 4, 14, -4, ui.RGBA(0, 0, 0, 0.25)).Shadow(0, 0, 0, .5, ui.RGBA(0, 0, 0, 0.08))
				}
				ty := d.originY + d.dy - lb.Y
				w.Jump(hdsDragKey{}, ty)
				w.Translate(0, ty).TransformOrigin(.5, .5).Scale(1.02, 1.02)
			} else {
				w.Transition(hdsItem())
				// A row let go of settles from where it was dropped.
				if ty := w.Spring(hdsDragKey{}, 0, hdsSpring.Spring); ty != 0 {
					w.Translate(0, ty)
				}
			}
			if a.hdsCullUnit(w, "sp", sel, &u, activeTab) { // hds_cull.go: out of sight
				continue
			}
			w.Children(func() {
				s.liftRows = canDrag
				var row ui.Element
				hdsUnitIn(c).Children(func() { row = a.hdsUnitRows(c, p, sel, u, ws.Label, showProject, activeTab, now, false) })
				s.liftRows = false
				if !canDrag {
					return
				}
				if _, dy, ok := row.Dragged(); ok {
					if s.drag == nil || s.drag.id != id {
						ids := make([]string, 0, len(order))
						for _, o := range order {
							ids = append(ids, o.Lead.RowID())
						}
						s.drag = &hdsDrag{ws: ws.ID, id: id, order: ids, order0: ids, originY: lb.Y}
					}
					s.drag.dy += dy
					if !s.drag.moved && (s.drag.dy > 3 || s.drag.dy < -3) {
						s.drag.moved = true
					}
					// Dragged out over a chat, the row is the chat to split
					// (hdc_split_drag.go): it goes back to its place.
					s.drag.out = a.hdsSplitDragging()
					if s.drag.out {
						s.drag.order = s.drag.order0
					} else if s.drag.moved {
						s.drag.order = a.hdsDragOrder(s.drag, order)
					}
				} else if s.drag != nil && s.drag.id == id && !row.Pressed() {
					a.hdsDrop(sel, cv.Tab, tabIDs)
				}
			})
		}
	})
}

// hdsDragOrder is the order with the dragged row where its middle is now.
func (a *App) hdsDragOrder(d *hdsDrag, rows []hdsUnit) []string {
	s := &a.hds
	if len(rows) == 0 {
		return d.order
	}
	top := s.rowTop[rows[0].Lead.RowID()]
	for _, r := range rows {
		top = min(top, s.rowTop[r.Lead.RowID()])
	}
	mid := d.originY + d.dy + s.rowH[d.id]/2
	out := make([]string, 0, len(rows))
	y := top
	placed := false
	for _, id := range d.order {
		if id == d.id {
			continue
		}
		h := s.rowH[id]
		if !placed && mid < y+h/2 {
			out = append(out, d.id)
			placed = true
		}
		out = append(out, id)
		y += h
	}
	if !placed {
		out = append(out, d.id)
	}
	return out
}

// hdsDrop ends a drag: one tab.move to herdr, which the store shows at
// once; a click right after is the drop's, not an open.
func (a *App) hdsDrop(sel hdsSel, t herdr.Tab, tabIDs []string) {
	s := &a.hds
	d := s.drag
	s.drag = nil
	if d == nil || !d.moved || d.out {
		return
	}
	s.dragged = time.Now()
	// The order is of rows; a tab's further agents move with it.
	var order []string
	seen := map[string]bool{}
	for _, id := range d.order {
		tab, _, _ := strings.Cut(id, "/")
		if !seen[tab] {
			seen[tab] = true
			order = append(order, tab)
		}
	}
	off, ok := herdr.TabMoveOffset(tabIDs, t.ID, order)
	if !ok || sel.Store == nil {
		return
	}
	st := sel.Store
	go func() {
		if err := st.MoveTab(a.ctx, t, off); err != nil {
			a.hdsFail("herdr.menu.moveFailed", "Couldn't move it: {{error}}", err)
		}
	}()
}

// hdsUrgent is Needs you: only what waits on the user, a question or an
// approval (T3's Pending Approval / Awaiting Input). A finished run is
// news, not a request: it stays in Settled with its unread dot, as T3's
// quiet "Completed" pill. Scheduled checks finishing every few minutes
// filled Needs you and buried Working.
func hdsUrgent(list []herdr.Conversation) []herdr.Conversation {
	var urgent []herdr.Conversation
	for _, cv := range list {
		if cv.Pane.Agent != "" && cv.Pane.AgentStatus == herdr.StatusBlocked {
			urgent = append(urgent, cv)
		}
	}
	return urgent
}

// hdsRowStatus is the state a row's accessory shows. herdr keeps a finished
// agent "done" until it is looked at in herdr itself; read here, its dot
// goes and the row shows its time (the dots stayed on every Settled row
// after they were opened).
func hdsRowStatus(cv herdr.Conversation) herdr.AgentStatus {
	if cv.Pane.Agent == "" {
		return ""
	}
	if cv.Pane.AgentStatus == herdr.StatusDone && !cv.Unread {
		return ""
	}
	return cv.Pane.AgentStatus
}

// hdsRowFold adds an inline fold chevron to an hdsRow (for Legion commanders,
// multi-level nested agents, and manually collapsible parent rows) and/or hides
// the redundant leading agent icon on innermost Legion Level-2 leaf sub-sessions.
type hdsRowFold struct {
	open     bool
	trailing bool // draw on the trailing side so agent mark & title X stay aligned with tree connectors
	count    int  // hidden child count shown beside the chevron when collapsed
	tip      string
	onClick  func()
	hideMark bool
}

// hdsRow is ConversationRow.
func (a *App) hdsRow(c *ui.Context, p *theme.Palette, sel hdsSel, cv herdr.Conversation, space string, showProject, active, muted bool, now int64) ui.Element {
	return a.hdsRowFoldable(c, p, sel, cv, space, showProject, active, muted, now, nil, false)
}

func (a *App) hdsRowFoldable(c *ui.Context, p *theme.Palette, sel hdsSel, cv herdr.Conversation, space string, showProject, active, muted bool, now int64, fold *hdsRowFold, dim bool) ui.Element {
	s := &a.hds
	task := herdr.LatestTask(cv.Pane, cv.Title)
	status := hdsRowStatus(cv)
	if status != herdr.StatusBlocked && status != herdr.StatusWorking && sel.Host != nil && cv.Pane.Agent != "" && !cv.Pane.Sleeping && a.hdsLeadHasWorkingChild(sel.Host.ID, cv.Pane.ID) {
		status = herdr.StatusWorking
	}
	// Magpie's .nav-sub rows are one line: what the agent is on goes in
	// the tooltip, and only a retro look keeps a second line.
	var tip []string
	if task != "" && !w3On() {
		tip = append(tip, task)
		task = ""
	}
	b := ui.ButtonBase(c.Key("btn")).FillWidth().Shrink(0).Gap(w3Num(9, 8)).Radius(mgRowRadius).Padding(0, 8).Label(cv.Title)
	// A chat in a split group names the chats beside it under its title
	// (hdc_split_drag.go), as Alma's thread rows do.
	splitID := ""
	if sel.Host != nil && cv.Pane.ID != "" {
		splitID = hdcSplitID(sel.Host.ID, cv.Pane.ID)
	}
	partners, partnerColumn, inSplit := "", false, false
	if splitID != "" {
		partners, partnerColumn, inSplit = a.hdsSplitPartners(splitID)
	}
	twoLine := task != "" || inSplit
	if twoLine {
		b.MinHeight(32).Padding(5, 8).AlignItems(ui.Start)
	} else {
		b.Height(w3Num(mgRowH, 32)).AlignItems(ui.Center)
	}
	if showProject && space != "" {
		tip = append(tip, space)
	}
	isDone := s.doneRows && hdsIsLead(cv)
	laterUntil := int64(0)
	if hdsIsLead(cv) && s.laterRowMap != nil {
		if u := s.laterRowMap[cv.Tab.ID]; u > now {
			laterUntil = u
		}
	}
	if laterUntil > 0 {
		tip = append([]string{i18n.T("herdr.sidebar.later", "Later") + " · " + hdsLaterWhen(time.UnixMilli(laterUntil), time.UnixMilli(now))}, tip...)
	} else if cv.Pane.IsSnoozed(now) {
		tip = append([]string{hdsSnoozeSubtitle(cv.Pane.ScheduledResume, time.UnixMilli(now))}, tip...)
	} else if cv.Pane.Disconnected != nil {
		tip = append([]string{i18n.T("herdr.status.disconnected", "Disconnected")}, tip...)
	} else if cv.Pane.UsageLimit != nil {
		tip = append([]string{i18n.T("herdr.status.usageLimit", "Usage limit")}, tip...)
	} else if cv.Pane.Sleeping {
		tip = append([]string{hdsAsleepLabel()}, tip...)
	}
	if sc := herdr.ShortCwd(cv.Pane.Cwd); sc != "" {
		tip = append(tip, sc)
	}
	if len(tip) > 0 {
		szTitleTip(c, p, b, strings.Join(tip, " · ")) // z6: title=, the system tooltip
	}
	// An open context menu is modal: nothing under it is hovered.
	hov := b.Hovered() && s.ctxMenu == nil
	fg := p.Foreground.Alpha(0.78)
	switch {
	case !w3On(): // .nav-sub > button: --ctl-fg, --fg hovered or open; no ground but .nav-hl
		fg = mgCtlFg(p)
		if active || hov && s.drag == nil && !a.sbLampOn(c) { // sidebar_lamp.go: the torch lights it instead
			fg = p.Foreground
		}
	case active:
		fg = p.Foreground
	case hov && s.drag == nil:
		b.Background(p.Foreground.Alpha(0.035))
	}
	retroActive := active && w3On()
	fg = w3SideRow(c, b, active, fg) // w3_retro.go: the retro selection, as Alma's thread rows
	b.Transition(colorFade(150 * time.Millisecond))
	fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
	sc := float32(1)
	if b.Pressed() && s.drag == nil {
		sc = .985
	}
	if sc = b.AnimateWith(hdsPressKey{}, sc, 150*time.Millisecond, twEaseOut); sc != 1 {
		b.TransformOrigin(.5, .5).Scale(sc, sc)
	}
	if a.hds.deleting[cv.Pane.ID] {
		b.Opacity(.45).Disabled(true)
	}
	// Dimmed rows (Working section) fade each non-overlapping child instead of
	// putting Opacity on the whole row button: a multi-child Opacity allocates
	// an offscreen groupLayer per row and takes hdsWorking out of repaintParts,
	// forcing a full-window repaint + N offscreen Metal passes every frame.
	dimOp := float32(1)
	if dim && !a.hds.deleting[cv.Pane.ID] {
		target := float32(.55)
		if active || b.Hovered() {
			target = 1
		}
		dimOp = fadeValue(b, hdsDimKey{}, target, 150*time.Millisecond)
	}
	dimEl := func(el ui.Element) ui.Element {
		if dimOp < 1 && el != (ui.Element{}) {
			el.Opacity(dimOp)
		}
		return el
	}
	// ⌘1–9 (ux3_jump.go): the row's place in the list as drawn, its
	// number shown in the status's place while ⌘ alone is held.
	jump := 0
	if side := a.ux3Side(); sel.Host != nil && cv.Pane.ID != "" && side.sidebarShown {
		if n := side.ux3Agent(sel.Host.ID, cv.Pane.ID, s.inMerge); ux3Held(c) && !a.lgOwnsDigits() {
			jump = n
		}
	}
	agent := cv.Pane.SessionAgent
	if agent == "" {
		agent = cv.Pane.Agent
	}
	actClicked := false // hds_rowactions.go: a hover button, not the row
	b.Children(func() {
		if active && !retroActive {
			dimEl(ui.Box(c.Key("hl")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(mgRowRadius).Background(mgNavHl(p)).PassThrough().
				Transition(ui.ElementTransition{Animation: &hdsSpring, Match: hdsRowMatch{}}))
		}
		var lit *sbLit // the torch lights the row's icons with its title
		if fold != nil && fold.onClick != nil && !fold.trailing {
			cb := dimEl(ui.ButtonBase(c.Key("row-fold")).Size(13, 18).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(fold.tip).Tooltip(fold.tip))
			if twoLine {
				cb.Margin(2.5, 0, 0, 0)
			}
			cb.Children(func() {
				rot := float32(-90)
				if fold.open {
					rot = 0
				}
				sz := w3Num(11, 12)
				ic := ui.Icon(c.Key("chev"), hdsIChevronDown).Size(sz, sz).Shrink(0).TextColor(fg.Alpha(.65))
				if rot = ic.AnimateWith(hdsChevronKey{}, rot, 180*time.Millisecond, twEaseOut); rot != 0 {
					ic.Rotate(rot)
				}
			})
			if cb.Clicked() {
				actClicked = true
				fold.onClick()
			}
		}
		var m ui.Element
		if fold == nil || !fold.hideMark {
			m = dimEl(hdsAgentMark(c, p, agent, true, !active))
			if twoLine {
				m.Margin(4.5, 0, 0, 0)
			}
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			// A muted chat's bell follows its title, as a workspace card's
			// does: it says something about the chat, so it needs no column
			// of its own (one lined up across the list left Working's
			// spinner rows a time's width of nothing).
			var t, bell ui.Element
			title := func() {
				t = dimEl(a.hdsTitleFont(ui.Text(c, cv.Title), cv.Title).FontSize(textSm).LineHeight(lhSm).TextAlign(ui.Start).MaxLines(1).Ellipsis("…"))
			}
			if muted {
				ui.Row(c.Key("title-line")).Gap(4).AlignItems(ui.Center).MinWidth(0).Children(func() {
					title()
					t.Shrink(1).MinWidth(0)
					bell = dimEl(ui.Icon(c.Key("mute"), hdsIBellOff).Size(11, 11).Shrink(0).TextColor(p.Foreground.Alpha(0.3)).Label(i18n.T("herdr.sidebar.mutedMark", "Muted")))
				})
			} else {
				title()
			}
			switch {
			case cv.Unread:
				t.FontWeight(600).TextColor(p.Foreground)
			case active && !w3On():
				// The open chat is told by its highlight, not a heavier
				// face: only unread is bold, so bold means news.
				t.TextColor(fg)
			default:
				t.TextColor(fg)
			}
			if !w3On() {
				ink := fg
				if cv.Unread {
					ink = p.Foreground
				}
				lit = a.sbLamp(c, p, b, t, "hds:"+cv.RowID(), ink, active || s.drag != nil || s.ctxMenu != nil) // sidebar_lamp.go: Magpie's nav lamp, as Alma's rows
				lit.lightAll(sbInk{m, hdsAgentMarkInk(p)}, sbInk{bell, p.Foreground.Alpha(0.3)})                // a lit row's mark is the grey one (muted: !active)
			}
			if task != "" {
				dimEl(ui.Text(c, task).FontSize(11.5).LineHeight(15.0 / 11.5).TextColor(p.Foreground.Alpha(0.45)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…"))
			}
			if inSplit {
				hdsSplitPartnerLine(c, p, partners, partnerColumn, dimOp)
			}
		})
		// On a two-line row the trailing marks sit on the title's line: a
		// box its height, each mark centred in it (fixed top margins left
		// the badge and the time ~2pt under the title).
		line := func(el ui.Element) ui.Element {
			if twoLine {
				el.Height(textSm * lhSm)
			}
			return el
		}
		pr, _, hasPR := a.hdsPRFor(sel, cv.Tab.ID)
		if l, ok := a.hdsLandedFor(sel, cv); ok && hdsLandedShown(l, hasPR) {
			dimEl(line(ui.Row(c.Key("landed-line")).Shrink(0).AlignItems(ui.Center))).Children(func() {
				hdsLandedMark(c, p, l)
			})
		}
		if hasPR {
			dimEl(line(ui.Row(c.Key("pr-line")).Shrink(0).AlignItems(ui.Center))).Children(func() {
				hdsPRBadge(c, p, pr)
			})
		}
		if sel.Host != nil && cv.Pane.ID != "" {
			if _, ok := a.hdOgFor(sel.Host.ID, cv.Pane.ID); ok {
				dimEl(line(ui.Row(c.Key("og-line")).Shrink(0).AlignItems(ui.Center))).Children(func() {
					a.hdsOngoingMark(c, p, sel.Host.ID, cv.Pane.ID) // hd_ongoing.go
				})
			}
		}
		if !active && sel.Host != nil && cv.Pane.ID != "" && a.hdcSt().hasDraft(sel.Host.ID+":"+cv.Pane.ID) {
			dimEl(line(ui.Row(c.Key("draft-line")).Shrink(0).AlignItems(ui.Center).Tooltip(i18n.T("sidebar.draft", "Unsent draft")))).Children(func() {
				ink := p.MutedForeground.Alpha(0.7)
				lit.lightAll(sbInk{ui.Icon(c, icPencil).Size(12, 12).Shrink(0).TextColor(ink).Label(i18n.T("sidebar.draft", "Unsent draft")), ink})
			})
		}
		if a.hdsShowPermButton() && herdr.PaneCanSetPermission(cv.Pane) && sel.Host != nil {
			dimEl(line(ui.Row(c.Key("perm-line")).Shrink(0).AlignItems(ui.Center))).Children(func() {
				if a.hdsPermRowMark(c, p, sel, cv, lit) {
					actClicked = true
				}
			})
		} else if !a.hdsShowPermButton() && s.permPop.open {
			s.permPop.open = false
			s.permPopID = ""
		}
		if fold != nil && fold.trailing {
			dimEl(line(ui.Row(c.Key("parent-fold-line")).Shrink(0).AlignItems(ui.Center))).Children(func() {
				showCount := !fold.open && fold.count > 0
				cb := ui.ButtonBase(c.Key("parent-fold")).Height(18).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(fold.tip).Tooltip(fold.tip)
				if showCount {
					cb.Padding(0, 5).Gap(2).Background(p.Foreground.Alpha(0.06))
				} else {
					cb.MinWidth(18).Padding(0, 3)
				}
				foldHov := cb.Hovered() && s.ctxMenu == nil
				ink := fg.Alpha(0.5)
				if showCount {
					ink = fg.Alpha(0.75)
				}
				if foldHov {
					ink = p.Foreground
					cb.Background(p.Foreground.Alpha(0.1))
				}
				ink = fadeColor(cb, fgKey{}, ink, 150*time.Millisecond)
				cb.Children(func() {
					rot := float32(-90)
					if fold.open {
						rot = 0
					}
					ic := ui.Icon(c.Key("chev"), hdsIChevronDown).Size(11, 11).Shrink(0).TextColor(ink)
					if rot = ic.AnimateWith(hdsChevronKey{}, rot, 180*time.Millisecond, twEaseOut); rot != 0 {
						ic.Rotate(rot)
					}
					if showCount {
						ui.Text(c, strconv.Itoa(fold.count)).FontSize(10.5).LineHeight(1).FontFeatures("tnum").TextColor(ink).NoWrap()
					}
				})
				if cb.Clicked() {
					actClicked = true
					if fold.onClick != nil {
						fold.onClick()
					}
				}
			})
		}
		acc := "time"
		switch {
		case jump > 0:
			acc = "jump"
		case laterUntil > 0:
			acc = "later"
		case status == herdr.StatusBlocked, status == herdr.StatusWorking, status == herdr.StatusDone:
			acc = string(status)
		}
		if (acc == "later" || isDone && acc == "time") && hov && !inSplit && s.drag == nil && sel.Host != nil {
			dimEl(line(ui.Row(c.Key("lt-acts")).Shrink(0).AlignItems(ui.Center).Justify(ui.End).MinWidth(a.hds.accW))).Children(func() {
				lbl := i18n.T("herdr.later.backToList", "Back to list")
				ub := ui.ButtonBase(c.Key("lt-back")).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
				uCol := p.MutedForeground.Alpha(0.65)
				if ub.Hovered() {
					ub.Background(p.Foreground.Alpha(0.08))
					uCol = p.Foreground
				}
				ub.Children(func() { ui.Icon(c, luUndo2).Size(12.5, 12.5).TextColor(uCol) })
				if ub.Clicked() {
					actClicked = true
					if isDone {
						a.hdsSetDone(sel, cv.Tab.ID, false)
					} else {
						a.hdsSetLater(sel, cv.Tab.ID, 0)
					}
				}
			})
			return
		}
		if a.hdsRowActsShown(sel, cv, hov || a.hdsLaterMenuOf(cv), inSplit, acc) {
			dimEl(line(ui.Row(c.Key("acts")).Shrink(0).AlignItems(ui.Center).Justify(ui.End).MinWidth(a.hds.accW))).Children(func() {
				if a.hdsRowActions(c, p, sel, cv) { // hds_rowactions.go
					actClicked = true
				}
			})
			return
		}
		box := ui.Row(c.Key("acc-" + acc)).Shrink(0).AlignItems(ui.Center).Justify(ui.End).MinWidth(a.hds.accW).Transition(hdsPop(.8))
		line(box)
		boxOp := dimOp
		if inSplit {
			// Hovered, the row's end offers Ungroup in the accessory's place.
			op := float32(1)
			if hov {
				op = 0
			}
			boxOp *= fadeValue(box, hdsUngroupKey{}, op, rowDuration)
			line(ui.Row(c.Key("ungroup")).Absolute().Right(4.875).Top(0)).AlignItems(ui.Center).Children(func() {
				if a.hdsSplitUngroup(c, p, splitID, hov) {
					s.dragged = time.Now() // the row under it does not open
				}
			})
		}
		// For StatusWorking, box holds only the single hdsWorking Draw leaf, so
		// box.Opacity(boxOp) multiplies p.opacity directly without creating a
		// groupLayer and keeps hdsWorking inside repaintParts.
		if boxOp < 1 {
			box.Opacity(boxOp)
		}
		box.Children(func() {
			switch acc {
			case "jump":
				ux3Badge(c, p, jump)
			case "later":
				ui.Row(c).Gap(3.5).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, sbIClock).Size(10.5, 10.5).Shrink(0).TextColor(p.MutedForeground.Alpha(0.7))
					ui.Text(c, hdsLaterWhen(time.UnixMilli(laterUntil), time.UnixMilli(now))).
						FontSize(hdsSubFs()).LineHeight(1.5).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
				})
			case string(herdr.StatusBlocked):
				if cv.Pane.IsSnoozed(now) {
					ui.Row(c).Gap(3.5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, sbIClock).Size(10.5, 10.5).Shrink(0).TextColor(p.MutedForeground.Alpha(0.7))
						ui.Text(c, snoozeCountdown(time.UnixMilli(cv.Pane.ScheduledResume.SendAt), time.UnixMilli(now))).
							FontSize(hdsSubFs()).LineHeight(1.5).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
					})
				} else {
					lbl := i18n.T("herdr.sidebar.needsInput", "Needs input")
					switch cv.Pane.BlockedKind {
					case "usage_limit":
						lbl = i18n.T("herdr.status.usageLimit", "Usage limit")
					case "disconnected":
						lbl = i18n.T("herdr.status.disconnected", "Disconnected")
					}
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						hdsStatusDot(c, p, herdr.StatusBlocked, "row:"+cv.RowID())
						ui.Text(c, lbl).FontSize(hdsSubFs()).LineHeight(1.5).TextColor(hdsPick(mgCtlFg(p), p.Foreground.Alpha(0.55))).NoWrap()
					})
				}
			case string(herdr.StatusWorking):
				hdsWorking(c, hdsPick(p.MutedForeground, p.Foreground.Alpha(0.4)), 12).Label(i18n.T("herdr.sidebar.working", "Working…"))
			case string(herdr.StatusDone):
				hdsStatusDot(c, p, herdr.StatusDone)
			default:
				if cv.Pane.Sleeping {
					lit.lightAll(sbInk{hdsLeaf(c, p), bpLeafColor(p)})
				}
				if cv.Time != 0 {
					// .nav-sub em: 11px --muted, tabular.
					ui.Text(c, hdsShortTime(cv.Time, now)).FontSize(hdsSubFs()).LineHeight(1.5).FontFeatures("tnum").TextColor(hdsPick(p.MutedForeground, p.Foreground.Alpha(0.28))).NoWrap()
				}
			}
		})
	})
	if sel.Host != nil {
		a.hdsSplitDragRow(c, b, p, sel.Host.ID, cv, agent) // hdc_split_drag.go: drag it beside a chat
	}
	if b.Clicked() && !actClicked && time.Since(s.dragged) > 300*time.Millisecond && sel.Host != nil {
		if s.inMerge {
			s.mergeStay = true // Alma's sidebar stays beside it (hds_merge.go)
			a.sidebarShown = true
		}
		a.hdsOpenPane(sel.Host.ID, cv.Pane.ID)
	}
	if b.RightClicked() {
		bb := b.Bounds()
		x, y, _ := b.PointerPosition()
		a.hdsOpenCtx(a.hdsTabCtxMenu(sel, cv, fold, bb.X+x, bb.Y+y, now))
	}
	return b
}

// hdsTabCtxMenu builds the full row context menu for a Herdr conversation row
// (shared by regular rows and Snoozed shelf rows so neither drifts).
func (a *App) hdsTabCtxMenu(sel hdsSel, cv herdr.Conversation, fold *hdsRowFold, x, y float32, now int64) *hdsCtxMenu {
	t := cv.Tab
	m := &hdsCtxMenu{tab: &t, x: x, y: y, muted: sel.State.MutedTabs[t.ID], canMu: sel.State.MutedTabs != nil}
	if fold != nil && fold.trailing {
		m.parentFold = fold
	}
	if sel.Host != nil {
		m.host = sel.Host.ID
		m.pinned = a.hdsIsPinned(sel.Host.ID, t.ID)
		if cv.Pane.AgentStatus == herdr.StatusDone && !a.hdsIsOpenPane(sel.Host.ID, cv.Pane.ID) {
			m.pane, m.unread = cv.Pane.ID, cv.Unread
		}
		if pr, pane, ok := a.hdsPRFor(sel, t.ID); ok {
			m.pr, m.prPane = &pr, &pane
		}
		if sel.State.CanArchive {
			m.archive = hdsArchivablePane(sel.State.Snapshot, t.ID)
			if cv.Pane.ID != "" {
				pn := cv.Pane
				m.del = &pn
			}
		}
		if anchor := a.hdcSplitAnchor(); anchor != "" && cv.Pane.ID != "" && anchor != hdcSplitID(sel.Host.ID, cv.Pane.ID) {
			m.split = cv.Pane.ID
		}
		if cv.Pane.ID != "" && (cv.Pane.Agent != "" || cv.Pane.SessionAgent != "") && a.client != nil {
			m.handoff, m.handoffHost, m.handoffRemote = cv.Pane.ID, sel.Host.ID, sel.Host.Remote
		}
		if cv.Pane.ID != "" && herdr.PaneCanSetPermission(cv.Pane) {
			pn := cv.Pane
			m.permPane = &pn
		}
		if herdr.CanMoveToTui(sel.State, cv.Pane.ID) {
			m.moveTui = cv.Pane.ID
		}
		if cv.Pane.ID != "" && cv.Pane.IsSnoozed(now) {
			pn := cv.Pane
			m.snoozedPane = &pn
		} else if t.ID != "" {
			m.laterTabID = t.ID
			if u, ok := a.hdsTabLaterUntil(sel.Host.ID, t.ID, now); ok {
				m.laterUntil = u
			}
			if m.isDone = sel.State.DoneTabs[t.ID] > 0; m.isDone || hdsCanDone(sel, cv) {
				m.doneTabID = t.ID
			}
		}
	}
	return m
}

type hdsShortTimeWKey struct {
	s  string
	fs float32
}

var hdsShortTimeWCache = map[hdsShortTimeWKey]float32{}

func hdsMeasureShortTime(c *ui.Context, s string, fs float32) float32 {
	k := hdsShortTimeWKey{s: s, fs: fs}
	if w, ok := hdsShortTimeWCache[k]; ok {
		return w
	}
	if len(hdsShortTimeWCache) > 256 {
		clear(hdsShortTimeWCache)
	}
	w, _ := c.MeasureText(0, ui.Span{Text: s, Size: fs})
	hdsShortTimeWCache[k] = w
	return w
}

// hdsAccWidthGroups is hdsAccWidth over one or more conversation slices without
// allocating a combined slice on every frame.
func hdsAccWidthGroups(c *ui.Context, now int64, groups ...[]herdr.Conversation) float32 {
	w := float32(0)
	fs := hdsSubFs()
	for _, rows := range groups {
		for i := range rows {
			w = max(w, hdsAccW(c, &rows[i], now, fs))
		}
	}
	return float32(int(w + .999))
}

// hdsAccWidthUnits is hdsAccWidth over the units' rows.
func hdsAccWidthUnits(c *ui.Context, units []hdsUnit, now int64) float32 {
	w := float32(0)
	fs := hdsSubFs()
	for i := range units {
		u := &units[i]
		w = max(w, hdsAccW(c, &u.Lead, now, fs))
		for k := range u.Kids {
			w = max(w, hdsAccW(c, &u.Kids[k], now, fs))
		}
	}
	return float32(int(w + .999))
}

// hdsAccW is what one row shows in the trailing column.
func hdsAccW(c *ui.Context, cv *herdr.Conversation, now int64, fs float32) float32 {
	switch hdsRowStatus(*cv) {
	case herdr.StatusBlocked:
		return 0
	case herdr.StatusWorking, herdr.StatusDone:
		return 12
	}
	tw := float32(0)
	if cv.Time != 0 {
		tw = hdsMeasureShortTime(c, hdsShortTime(cv.Time, now), fs)
		// Tabular digits run a little wider than the measured ones.
		tw++
	}
	if cv.Pane.Sleeping {
		tw += hdsLeafW
	}
	return tw
}

// hdsAccWidth is the trailing column's width for rows: the widest of what
// each shows there, a "Needs input" aside.
func hdsAccWidth(c *ui.Context, rows []herdr.Conversation, now int64) float32 {
	return hdsAccWidthGroups(c, now, rows)
}

// The leaf before an asleep chat's time, as a browser tab's (bp_sleep.go):
// Alma quit its idle agent and kept the tab; the first message wakes it.
const (
	hdsLeafSize = 10
	hdsLeafGap  = 4
	hdsLeafW    = hdsLeafSize + hdsLeafGap
)

func hdsAsleepLabel() string { return i18n.T("herdr.sidebar.asleep", "Asleep") }

// hdsLeaf grows in from .9 when the chat falls asleep, as anything new in
// a row does (hdsPop), and goes when it wakes.
func hdsLeaf(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Icon(c.Key("leaf"), bpILeaf).Size(hdsLeafSize, hdsLeafSize).Shrink(0).Margin(0, hdsLeafGap, 0, 0).
		TextColor(bpLeafColor(p)).Label(hdsAsleepLabel()).Transition(hdsPop(.9))
}

// ---- context menus ----

func (a *App) hdsOpenCtx(m *hdsCtxMenu) {
	a.hds.ctxMenu = m
	a.hds.ctxSubOpen = ""
	a.hds.ctxCoyote.reset()
}

// hdsCtxMenuView is a row's, group's or chip's context menu: rename, group, mute, close.
func (a *App) hdsCtxMenuView(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	open := s.ctxMenu != nil
	if open {
		s.ctxShown = *s.ctxMenu
	}
	if !s.ctxPres.shown(open) {
		return
	}
	m := s.ctxShown
	sel = a.hdsOnHost(sel, m.host)
	s.askHost = m.host
	defer func() { s.askHost = "" }()
	w := float32(169)
	if m.laterOnly {
		w = hdsLaterMenuW
	}
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "hds-ctx", p, w)
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, panel.LayoutBounds().H) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		s.ctxPres.radix(panel, open, dx, 0, .5, .5)
		var subAt ui.Rect
		hover := a.hds.ctxCoyote.over(c, panel, &s.ctxSubOpen)
		panel.Children(func() {
			if m.group != nil {
				a.hdsGroupCtxMenuItems(c, p, sel, m, open)
				return
			}
			if m.laterOnly {
				a.hdsLaterItems(c, p, sel, m.laterTabID, open)
				return
			}
			renameL, closeL := i18n.T("herdr.menu.renameTab", "Rename tab…"), i18n.T("herdr.menu.closeTab", "Close tab…")
			muteL := i18n.T("herdr.menu.muteTab", "Mute notifications")
			if m.muted {
				muteL = i18n.T("herdr.menu.unmuteTab", "Unmute notifications")
			}
			if m.ws != nil {
				renameL, closeL = i18n.T("herdr.menu.renameWorkspace", "Rename workspace…"), i18n.T("herdr.menu.closeWorkspace", "Close workspace…")
				muteL = i18n.T("herdr.menu.muteWorkspace", "Mute notifications")
				if m.muted {
					muteL = i18n.T("herdr.menu.unmuteWorkspace", "Unmute notifications")
				}
			}
			pend := func(kind string) *hdsPending {
				if m.ws != nil {
					return &hdsPending{kind: kind + "Workspace", ws: *m.ws}
				}
				return &hdsPending{kind: kind + "Tab", tab: *m.tab}
			}
			a.hdsSplitMenuItems(c, p, sel, m, open) // hdc_split.go
			if m.ws != nil && sel.Host != nil {
				icon, iconFg, label := sbIPin, p.Foreground, i18n.T("herdr.menu.pin", "Pin")
				if m.pinned {
					icon, iconFg, label = sbIPinFill, p.Primary, i18n.T("herdr.menu.unpin", "Unpin")
				}
				if sbMenuItem(c, p, "pin", icon, iconFg, label, p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					a.hdsSetWorkspacePinned(sel.Host.ID, *m.ws, !m.pinned)
				}
			}
			if m.parentFold != nil {
				if sbMenuItem(c, p, "parent-fold", hdsIChevronDown, p.Foreground, m.parentFold.tip, p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					if m.parentFold.onClick != nil {
						m.parentFold.onClick()
					}
				}
			}
			if m.tab != nil && sel.Host != nil {
				icon, iconFg, label := sbIPin, p.Foreground, i18n.T("herdr.menu.pin", "Pin")

				if m.pinned {
					icon, iconFg, label = sbIPinFill, p.Primary, i18n.T("herdr.menu.unpin", "Unpin")
				}
				if sbMenuItem(c, p, "pin", icon, iconFg, label, p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					a.hdsSetPinned(sel.Host.ID, m.tab.ID, !m.pinned)
				}
				gb := sbMenuItem(c, p, "group", luLayers, p.Foreground, i18n.T("herdr.groups.addToGroup", "Group"), p.Foreground, func() {
					ui.Icon(c, sbIChevronRight).Size(14, 14).TextColor(p.Foreground).Shrink(0)
				})
				hover.trigger("group", gb, open)
				if s.ctxSubOpen == "group" {
					gb.Background(p.Muted)
					subAt = gb.Bounds()
				}
			}
			if m.permPane != nil && sel.Store != nil {
				hostID := ""
				if sel.Host != nil {
					hostID = sel.Host.ID
				}
				curMode := a.hdsPanePermMode(hostID, *m.permPane)
				pb := sbMenuItem(c, p, "perm-mode", hdsPermIcon(curMode), hdsPermInk(p, curMode, false), i18n.T("herdr.permission.title", "Permission mode"), p.Foreground, func() {
					ui.Icon(c, sbIChevronRight).Size(14, 14).TextColor(p.Foreground).Shrink(0)
				})
				hover.trigger("perm", pb, open)
				if s.ctxSubOpen == "perm" {
					pb.Background(p.Muted)
					subAt = pb.Bounds()
				}
			}
			if m.pane != "" && sel.Host != nil {
				if sbMenuItem(c, p, "unread", luMailDot, p.Foreground, ux36Label(m.unread, 1), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					if m.unread {
						a.hdsMarkSeen(sel.Host.ID, m.pane)
					} else if a.hds.reg != nil {
						a.hds.reg.Activity(sel.Host.ID).MarkUnread(m.pane)
					}
				}
			}
			if m.snoozedPane != nil && sel.Store != nil {
				pn := *m.snoozedPane
				isManual := pn.ScheduledResume != nil && pn.ScheduledResume.Reason == "manual" && pn.ScheduledResume.Text == ""
				resumeLbl := i18n.T("herdr.snooze.resumeNow", "Resume now")
				if isManual {
					resumeLbl = i18n.T("sidebar.snooze.wake", "Wake now")
				}
				if sbMenuItem(c, p, "snooze-resume-now", hdciRotateCw, p.Foreground, resumeLbl, p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					a.hdsResumePaneNow(sel, pn, !isManual)
				}
				if sbMenuItem(c, p, "snooze-cancel", hdsIX, p.Foreground, i18n.T("herdr.snooze.cancel", "Cancel snooze"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					a.hdsCancelPaneSnooze(sel, pn.ID)
				}
			} else if m.laterTabID != "" && sel.Host != nil {
				if m.laterUntil > 0 {
					if sbMenuItem(c, p, "later-back", luUndo2, p.Foreground, i18n.T("herdr.later.backToList", "Back to list"), p.Foreground, nil).Clicked() && open {
						s.ctxMenu, s.ctxSubOpen = nil, ""
						a.hdsSetLater(sel, m.laterTabID, 0)
					}
				}
				lb := sbMenuItem(c, p, "later-sub", sbIClock, p.Foreground, i18n.T("herdr.later.menu", "Later"), p.Foreground, func() {
					ui.Icon(c, sbIChevronRight).Size(14, 14).TextColor(p.Foreground).Shrink(0)
				})
				hover.trigger("later", lb, open)
				if s.ctxSubOpen == "later" {
					lb.Background(p.Muted)
					subAt = lb.Bounds()
				}
			}
			if m.doneTabID != "" && sel.Host != nil {
				icon, label := sbICircleCheck, hdsDoneLabel()
				if m.isDone {
					icon, label = luUndo2, i18n.T("herdr.later.backToList", "Back to list")
				}
				if sbMenuItem(c, p, "done", icon, p.Foreground, label, p.Foreground, nil).Clicked() && open {
					s.ctxMenu, s.ctxSubOpen = nil, ""
					a.hdsSetDone(sel, m.doneTabID, !m.isDone)
				}
			}
			if m.handoff != "" {
				if sbMenuItem(c, p, "handoff", leadIcForward, p.Foreground, i18n.T("lead.handoff.menu", "Hand off…"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					a.leadHandoffOpen(leadHerdrRef(m.handoffHost, m.handoffRemote, m.handoff)) // lead_handoff.go
				}
				if ref := leadHerdrRef(m.handoffHost, m.handoffRemote, m.handoff); leadModeRef(ref) {
					on := a.leadActive(ref)
					if sbMenuItem(c, p, "lead-mode", leadIcMark, p.Foreground, i18n.T("lead.mode", "Lead mode"), p.Foreground, func() {
						if on {
							ui.Icon(c, luCheck).Size(14, 14).TextColor(p.Foreground).Shrink(0)
						}
					}).Clicked() && open {
						s.ctxMenu = nil
						a.leadSetMode(ref, !on)
					}
				}
			}
			if sbMenuItem(c, p, "rename", hdsIPencil, p.Foreground, renameL, p.Foreground, nil).Clicked() && open {
				s.ctxMenu = nil
				a.hdsAsk(pend("rename"))
			}
			if m.ws != nil && sel.Store != nil {
				if sbMenuItem(c, p, "folders", cmpFolderOpen, p.Foreground, i18n.T("herdr.menu.folders", "Folders…"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsOpenFolders(*m.ws)
				}
				if m.ws.GitRepo && sbMenuItem(c, p, "worktree", hdciGitBranch, p.Foreground, i18n.T("herdr.menu.worktree", "Worktree…"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsOpenWorktree(*m.ws)
				}
				if offer, custom := a.hdsWsIconMenu(sel, m.ws); offer { // hds_wsicons.go
					if sbMenuItem(c, p, "ws-icon", luImage, p.Foreground, i18n.T("herdr.menu.changeIcon", "Change icon…"), p.Foreground, nil).Clicked() && open {
						s.ctxMenu = nil
						a.hdsPickWsIcon(sel, *m.ws)
					}
					if custom && sbMenuItem(c, p, "ws-icon-reset", luRotateCcw, p.Foreground, i18n.T("herdr.menu.resetIcon", "Reset icon"), p.Foreground, nil).Clicked() && open {
						s.ctxMenu = nil
						a.hdsResetWsIcon(sel, *m.ws)
					}
				}
			}
			if m.canMu {
				icon := hdsIBellOff
				if m.muted {
					icon = hdsIBell
				}
				if sbMenuItem(c, p, "mute", icon, p.Foreground, muteL, p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					if sel.Store != nil {
						if m.ws != nil {
							a.hdsMuteWorkspace(sel.Store, *m.ws, !m.muted)
						} else {
							a.hdsMuteTab(sel.Store, *m.tab, !m.muted)
						}
					}
				}
			}
			a.hdsPRMenuItems(c, p, sel, m, open)
			menuSeparator(c, p)
			if m.moveTui != "" && sel.Store != nil {
				if sbMenuItem(c, p, "move-tui", luTerminal, p.Foreground, i18n.T("herdr.menu.moveToTui", "Move to herdr TUI"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsMoveToTui(sel, m.moveTui)
				}
			}
			if m.archive != "" && sel.Host != nil {
				if sbMenuItem(c, p, "archive", artGIArchive, p.Foreground, i18n.T("herdr.menu.archive", "Archive"), p.Foreground, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsArchivePane(sel, m.archive)
				}
			}
			if m.del != nil && m.tab != nil && sel.Host != nil {
				if sbMenuItem(c, p, "delete", luTrash2, p.Destructive, i18n.T("herdr.menu.delete", "Delete…"), p.Destructive, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsAsk(&hdsPending{kind: "deleteChat", tab: *m.tab, pane: *m.del})
				}
			}
			if m.ws != nil && m.ws.WorktreeOf != "" {
				if sbMenuItem(c, p, "remove-worktree", luTrash2, p.Destructive, i18n.T("herdr.menu.removeWorktree", "Remove worktree…"), p.Destructive, nil).Clicked() && open {
					s.ctxMenu = nil
					a.hdsAsk(&hdsPending{kind: "closeWorktree", ws: *m.ws})
				}
			}
			if sbMenuItem(c, p, "close", hdsIX, p.Destructive, closeL, p.Destructive, nil).Margin(0).Clicked() && open {
				s.ctxMenu = nil
				if pd := pend("close"); pd.kind == "closeTab" && !hdsCloseConfirmOn() {
					a.hdsClose(sel, *pd) // "Don't ask again" (hds_closeskip.go)
				} else {
					a.hdsAsk(pd)
				}
			}
		})
		hover.rest(open)
		var subPanel ui.Element
		if open && s.ctxSubOpen == "group" && m.tab != nil && subAt.W > 0 {
			subPanel = a.hdsGroupSubmenu(c, p, sel, m, x+w-4, subAt.Y, open)
			m1SubPlace(c, "hds-ctx", "group", subPanel, subAt, x+w-4, subAt.Y)
		} else if open && s.ctxSubOpen == "perm" && m.permPane != nil && subAt.W > 0 {
			subPanel = a.hdsPermSubmenu(c, p, sel, m, x+w-4, subAt.Y, open)
			m1SubPlace(c, "hds-ctx", "perm", subPanel, subAt, x+w-4, subAt.Y)
		} else if open && s.ctxSubOpen == "later" && m.laterTabID != "" && subAt.W > 0 {
			subPanel = a.hdsLaterSubmenu(c, p, sel, m.laterTabID, x+w-4, subAt.Y, open)
			m1SubPlace(c, "hds-ctx", "later", subPanel, subAt, x+w-4, subAt.Y)
		} else {
			m1SubGone("hds-ctx")
		}
		hover.panel(subPanel)
		if open && panel.OverlayShortcut(0, ui.KeyEscape) {
			s.ctxMenu, s.ctxSubOpen = nil, ""
		}
		if open && panel.PressedOutside() && (subPanel == ui.Element{} || subPanel.PressedOutside()) {
			s.ctxMenu, s.ctxSubOpen = nil, ""
		}
	})
}
