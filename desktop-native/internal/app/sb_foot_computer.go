package app

// The right end of a sidebar's foot: the computer it shows, its menu
// opening upward. On all three sides (Alma, Herdr, Desktop) it is the same
// button in the same place, so the tabs sit right under the window's strip
// and never move on a switch (Discord: sukkk), and adding the first other
// computer is found on Alma's side too (Discord: starryard).
//
// And the icons beside the gear: Boards, Legion and the update.

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	footGap      = 3.25 // between the foot's icons
	footHostMaxW = 150  // the computer's button, its name cut past it
	footHostLowW = 78   // another computer's, where the quota needs the room
	footBarePad  = 5.5  // beside the bare icon: a third figure fits a default sidebar on a Mac
	footHostMenu = 232
)

// footIcon is one of the foot's icons, quiet until hovered.
func footIcon(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, on bool, more func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Shrink(0).Size(iconBtn, iconBtn).Radius(8.125).Label(label).Tooltip(label).Justify(ui.Center).AlignItems(ui.Center)
	fg := p.MutedForeground
	switch {
	case on:
		b.Background(p.Foreground.Alpha(0.065))
		fg = p.Foreground
	case b.Hovered():
		b.Background(p.Muted.Alpha(0.5))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	return b.Children(func() {
		ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(fg)
		if more != nil {
			more()
		}
	})
}

// ---- the computer ----

// footHost is the computer's button and the menu over it.
type footHost struct {
	key     string // the button's
	prefix  string // the items'
	cur     *herdr.Host
	hosts   []herdr.Host
	picked  string // the ticked one
	pending string // the one being opened
	all     bool   // every computer at once is shown
	tight   bool   // its name gives way to the quota (footHostYield)
	open    *bool
	pres    *presence
	reg     *herdr.Registry

	count  func(id string) int
	hide   func(id string) bool
	opened func()
	pick   func(id string)
	setAll func() // nil: no All computers here
	add    func()
	manage func() // nil: none to manage
}

func (f *footHost) label() string {
	if f.all {
		return i18n.T("herdr.host.allComputers", "All computers")
	}
	return hdsHostName(f.cur)
}

// bare is the button as an icon: with little room, this computer (or all of
// them) goes without its name; another keeps what fits of it.
func (f *footHost) bare() *ui.SVG {
	switch {
	case !f.tight:
		return nil
	case f.all:
		return hdsILayers
	case f.cur == nil || !f.cur.Remote:
		return hdsIMonitor
	}
	return nil
}

// footHostYield decides whether the name gives way, in a foot with room for
// that much besides: only where one more figure of the quota fits for it.
func (a *App) footHostYield(c *ui.Context, f *footHost, q *quotaFrom, room float32) {
	f.tight = false
	whole := a.quotaRoomFor(c, q, room-f.width(c))
	f.tight = true
	f.tight = a.quotaRoomFor(c, q, room-f.width(c)) > whole
}

// width is the room the button takes, for what shares the foot.
func (f *footHost) width(c *ui.Context) float32 {
	if f.bare() != nil {
		return 2*footBarePad + 14 + 3 + 11
	}
	tw, _ := c.MeasureText(0, ui.Span{Text: f.label(), Size: w3Num(mgText, 13.5), Weight: 500})
	w := 2*7 + tw + 1 + 4 + 12
	if l := hdsLookOf(f.cur); !f.all && l != nil && l.icon != nil {
		w += 12 + 4
	}
	return min(w, f.maxW())
}

func (f *footHost) maxW() float32 {
	if f.tight {
		return footHostLowW
	}
	return footHostMaxW
}

// footComputer draws the button and, while open, its menu.
func (a *App) footComputer(c *ui.Context, p *theme.Palette, f footHost) {
	label := f.label()
	b := ui.ButtonBase(c.Key(f.key)).Height(iconBtn).MinWidth(0).MaxWidth(f.maxW()).Shrink(1).Gap(4).Radius(mgRowRadius).Padding(0, 7).
		AlignItems(ui.Center).Label(label)
	bare := f.bare()
	if l := hdsLookOf(f.cur); !f.all && l != nil && l.text != "" {
		if f.tight {
			szTitleTip(c, p, b, label+" · "+l.text)
		} else {
			szTitleTip(c, p, b, l.text)
		}
	} else if bare != nil && !*f.open {
		b.Tooltip(label)
	}
	fg := mgCtlFg(p)
	if b.Hovered() || *f.open {
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if bare != nil {
		b.Gap(3).Padding(0, footBarePad)
	}
	b.Children(func() {
		if bare != nil {
			ui.Icon(c, bare).Size(14, 14).Shrink(0).TextColor(fg)
		} else {
			if !f.all {
				hdsHeadRouteIcon(c, p, f.cur)
			}
			ui.Text(c, label).FontSize(w3Num(mgText, 13.5)).FontWeight(500).LineHeight(18.9 / 13.5).TextColor(fg).
				MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
		}
		if f.pending != "" {
			g5Spinner(c, 12, p.Foreground.Alpha(0.45)).Shrink(0)
		} else {
			ui.Icon(c, hdsIChevronDown).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
		}
	})
	if b.Clicked() {
		*f.open = !*f.open
		if *f.open && f.opened != nil {
			f.opened()
		}
	}
	hdsPopoverUp(c, p, b, f.open, f.pres, footHostMenu, func() { a.footHostItems(c, p, f) })
}

func (a *App) footHostItems(c *ui.Context, p *theme.Palette, f footHost) {
	do := func(fn func()) {
		*f.open = false
		fn()
	}
	var away []string
	shown := 0
	for i := range f.hosts {
		h := f.hosts[i]
		on := !f.all && h.ID == f.picked
		if !on && f.hide != nil && f.hide(h.ID) {
			continue
		}
		shown++
		if h.Remote && h.Status != nil && h.Status.State != herdr.TunnelReady && h.Status.State != herdr.TunnelIdle {
			away = append(away, h.ID)
		}
		if hdsHostItem(c, p, f.prefix+"host-"+h.ID, &h, on, h.ID == f.pending, f.count(h.ID)) && *f.open {
			do(func() { f.pick(h.ID) })
		}
	}
	if f.setAll != nil && shown > 1 {
		b := hdsPopItemWith(c, p, f.prefix+"host-all", hdsILayers, i18n.T("herdr.host.allComputers", "All computers"), p.Foreground, false, func() {
			if f.all {
				hdsPopCheck(c, p)
			}
		})
		if b.Role(ui.RoleMenuItemRadio).Checked(f.all).Clicked() && *f.open {
			do(f.setAll)
		}
	}
	hdsPopSep(c, p)
	if len(away) > 0 && hdsPopItem(c, p, f.prefix+"reconnect", hdsIRefreshCw, i18n.T("herdr.host.reconnect", "Reconnect"), p.Foreground, false).Clicked() && *f.open {
		do(func() {
			for _, id := range away {
				f.reg.Reconnect(id)
			}
		})
	}
	if hdsPopItem(c, p, f.prefix+"add", hdsIPlus, i18n.T("herdr.host.add", "Add computer…"), p.Foreground, false).Clicked() && *f.open {
		do(f.add)
	}
	if f.manage != nil && hdsPopItem(c, p, f.prefix+"manage", hdsISettings2, i18n.T("herdr.host.manage", "Manage computers…"), p.Foreground, false).Clicked() && *f.open {
		do(f.manage)
	}
}

// hdsHostItem is a computer in the menu: how it is reached, its name, what
// waits there and a tick on the one shown. One that cannot be reached says
// why under its name.
func hdsHostItem(c *ui.Context, p *theme.Palette, key string, h *herdr.Host, on, pending bool, n int) bool {
	name := hdsHostName(h)
	b := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(hdsPopRowH).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
		Label(name).Role(ui.RoleMenuItemRadio).Checked(on)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	look := hdsLookOf(h)
	icon, fg := hdsIMonitor, p.MutedForeground
	if look != nil && look.icon != nil {
		icon = look.icon
		if look.tone == "error" {
			fg = p.Destructive.Alpha(0.8)
		}
	}
	if look != nil && look.text != "" {
		szTitleTip(c, p, b, look.text)
	}
	b.Children(func() {
		mark := ui.Box(c).Size(hdsPopIconW, hdsPopIconW).Shrink(0).Radius(4).Justify(ui.Center).AlignItems(ui.Center)
		if pending {
			g5PaintBgPulse(mark, p.Foreground.Alpha(0.12), 1) // it is loading
		}
		mark.Children(func() { ui.Icon(c, icon).Size(14, 14).TextColor(fg) })
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			if h.Remote && h.Status != nil && h.Status.State != herdr.TunnelReady && h.Status.State != herdr.TunnelIdle {
				hdsRouteLine(c, p, h)
			}
		})
		if n > 0 {
			ui.Text(c, strconv.Itoa(n)).Shrink(0).Padding(0, 4.875).Radius(5).Background(p.Muted).FontSize(11).FontWeight(500).
				FontFeatures("tnum").TextColor(p.Foreground).NoWrap()
		}
		if on && !pending {
			hdsPopCheck(c, p)
		}
	})
	return b.Clicked()
}

// hdsPopoverUp is hdsPopover over its anchor, from the anchor's end.
func hdsPopoverUp(c *ui.Context, p *theme.Palette, anchor ui.Element, open *bool, pres *presence, w float32, fn func()) {
	o := *open
	shown := pres.shown(o)
	if !shown {
		return
	}
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorBottomEnd)
		panel.Margin(0, 0, 3.25, 0)
		pres.radix(panel, o, 0, slide, 1, 1)
		menuPanel(panel, p, w)
		panel.Children(fn)
	})
	if o && !shown {
		*open = false
	}
}

// hdsFootHost is Herdr's side's computer, and the Desktop side's: there a
// pick opens that computer's screen.
func (a *App) hdsFootHost(sel hdsSel) footHost {
	s := &a.hds
	remote := len(a.hdsMachinesOf(a.hdsLocal())) > 0
	for i := range sel.Hosts.Hosts {
		remote = remote || sel.Hosts.Hosts[i].Remote
	}
	f := footHost{
		key: "hds-host", cur: sel.Host, hosts: sel.Hosts.Hosts, picked: sel.Hosts.Selected, all: a.hdsAllHostsOn(sel),
		open: &s.hostMenu, pres: &s.hostPres, reg: s.reg,
		opened: func() { a.hdsLoadMachines(a.hdsLocal()) },
		count: func(id string) int {
			st := s.reg.Running(id)
			if st == nil {
				return 0
			}
			act := s.reg.Activity(id).State()
			return herdr.AttentionCount(st.State().Snapshot, &act)
		},
		pick:   a.hdsShowHost,
		setAll: func() { a.hdsSetAllHosts(true) },
		add:    a.hdmOpenAdd,
	}
	if remote {
		f.manage = func() { s.hdm.managing, s.hdm.manageFrom = true, "hds" }
	}
	route := a.cvRoute()
	if hdsSideOf(route) != hdsSideScreen {
		return f
	}
	f.all, f.setAll, f.picked = false, nil, ""
	for i := range f.hosts {
		if h := f.hosts[i]; route == herdr.ScreenRoute(h.ID) {
			f.cur, f.picked = &h, h.ID
		}
	}
	f.hide = a.hdsNoDisplay
	f.pick = func(id string) {
		s.screenOff = ""
		a.navigate(herdr.ScreenRoute(id))
	}
	return f
}

// rcFootHost is Alma's side's: whose chat this is, this computer's or a
// remembered one's (rc_host.go). False before there is a list of them.
func (a *App) rcFootHost() (footHost, bool) {
	r := a.rcRoot()
	if r.hds.reg == nil {
		return footHost{}, false
	}
	st := a.rcHosts()
	front := a.rcFront()
	var cur *herdr.Host
	if front.rc.parent != nil {
		cur = front.rcHost(front.rc.host)
	}
	picked := r.rc.sel
	if picked == "" {
		picked = herdr.LocalHostID
	}
	if r.rc.pending != "" {
		picked = ""
	}
	remote := len(r.hdsMachinesOf(r.hdsLocal())) > 0
	for i := range st.Hosts {
		remote = remote || st.Hosts[i].Remote
	}
	// Tempoo: keep the sidebar quiet on single-Mac setups by hiding the
	// footer computer switcher until a remote computer is configured or active.
	if !remote && front.rc.parent == nil && r.rc.pending == "" && !r.rc.menu {
		return footHost{}, false
	}
	f := footHost{
		key: "rc-host", prefix: "rc-", cur: cur, hosts: st.Hosts, picked: picked, pending: r.rc.pending,
		open: &r.rc.menu, pres: &r.rc.pres, reg: r.hds.reg,
		opened: func() {
			r.rcPreload()
			r.hdsLoadMachines(r.hdsLocal())
		},
		count: r.rcUnread,
		pick: func(id string) {
			r.updRestoreUserNav()
			r.rcSelect(id)
		},
		add: func() {
			r.rc.forChat = true
			r.hdmOpenAdd()
		},
	}
	if remote {
		f.manage = func() { r.hds.hdm.managing, r.hds.hdm.manageFrom = true, "rc" }
	}
	return f, true
}

// rcFootComputer draws Alma's side's button, its dialogs and ⌘⇧D.
func (a *App) rcFootComputer(c *ui.Context, p *theme.Palette, f footHost) {
	r := a.rcRoot()
	a.footComputer(c, p, f)
	r.hdmManage(c, p, "rc", f.hosts, r.rcSelect)
	var store *herdr.Store
	if f.cur != nil {
		store, _ = r.hdsWatch(f.cur.ID)
	}
	if a.remoteDesktopKey(c, f.cur, store) {
		r.rc.menu = false
	}
}
