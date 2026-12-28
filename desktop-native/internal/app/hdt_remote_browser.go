package app

// Remote Browser: a link in a conversation on another computer
// opens in that computer's browser, where its sign-ins and its localhost
// are. With the Chrome Relay connected there it opens in a tab of that
// Chrome, shown here as a browser of its own (address bar, tabs, the page);
// otherwise in its default browser, and its Remote Screen shows just that
// window. A click opens a link on this computer; "Open on <computer>" in
// its right-click menu opens it there.

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdtRemoteLinkItem is the right-click menu's "Open on <computer>" for a
// web link in a conversation on another computer: it opens there, where
// the agent's sign-ins and its localhost are. ok is false when the
// conversation shown is on this computer, or that computer's Alma can't
// open links.
func (a *App) hdtRemoteLinkItem(link string) (label string, run func(), ok bool) {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, false
	}
	sel := a.hdcSelection()
	if sel == nil || !sel.Remote || sel.Store == nil || sel.Store.Backend == nil || a.hdt().linksHere[sel.HostID] || a.hdsNoDisplay(sel.HostID) {
		return "", nil, false
	}
	host := sel.HostName
	if host == "" {
		host = sel.HostID
	}
	hostID, b := sel.HostID, sel.Store.Backend
	return i18n.T("chat.linkMenu.openOnRemote", "Open on {{host}}", "host", host), func() {
		a.hdtOpenOnRemote(hostID, host, b, link)
	}, true
}

// hdtOpenOnRemote opens link in host's browser and shows its window.
func (a *App) hdtOpenOnRemote(hostID, hostName string, b *herdr.Backend, link string) {
	route := herdr.ScreenRoute(hostID)
	a.hdtStartRemoteOpen(hostID, hostName, b, link, func() {
		// It didn't open there: back to the conversation, not that
		// computer's whole screen.
		if a.cvRoute() == route {
			a.goBack()
		}
	})
	a.navigate(route)
}

// hdtStartRemoteOpen asks host to open link; its Remote Screen shows
// "Opening…" until the window is known, then that window alone.
// failed runs when it didn't open there.
func (a *App) hdtStartRemoteOpen(hostID, hostName string, b *herdr.Backend, link string, failed func()) {
	s := a.hdt()
	s.remoteOpening[hostID] = link
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := b.OpenURL(ctx, link)
		a.update(func() {
			if s.remoteOpening[hostID] != link {
				return // another link since, or the page was left
			}
			delete(s.remoteOpening, hostID)
			if err != nil && failed != nil {
				failed()
			}
			if errors.Is(err, herdr.ErrOpenURLUnsupported) {
				// That computer's Alma is older: open it here, as before,
				// and its next links too, until it's updated (a restart).
				s.linksHere[hostID] = true
				openExternal(link)
				a.showToast(i18n.T("herdr.remoteBrowser.unsupported", "{{name}}'s Alma can't open links yet, so it opened here. Update Alma there.", "name", hostName))
				return
			}
			if err != nil {
				a.showError(i18n.T("herdr.remoteBrowser.failed", "Couldn't open the link on {{name}}: {{error}}", "name", hostName, "error", err.Error()))
				return
			}
			delete(s.remoteTab, hostID)
			delete(s.remoteWin, hostID)
			switch {
			case r.ChromeTab > 0:
				s.remoteTab[hostID] = r.ChromeTab
			case r.Window != nil:
				s.remoteWin[hostID] = r.Window.ID
			}
		})
	}()
}

// hdtRemoteOpening is the Remote Screen page while the link opens there.
func (a *App) hdtRemoteOpening(c *ui.Context, p *theme.Palette, pane *hdtPane, link string, onBack func()) {
	site := link
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		site = u.Host
	}
	ui.Column(c).Fill().MinHeight(0).Children(func() {
		ui.Row(c).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 18, 0, 14).Children(func() {
			back := hdtGhost(c, hdtIconChevronLeft, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("common.back", "Back"), false)
			if back.Clicked() {
				delete(a.hdt().remoteOpening, pane.HostID)
				if onBack != nil {
					onBack()
				}
			}
			ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Text(c, pane.HostName).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
				ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
				ui.Text(c, site).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).MaxLines(1).MinWidth(0)
			})
		})
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Gap(9.75).Children(func() {
			pjSpinner(c, 16.25, p.MutedForeground)
			ui.Text(c, i18n.T("herdr.remoteBrowser.opening", "Opening on {{name}}…", "name", pane.HostName)).FontSize(12.5).TextColor(p.MutedForeground)
		})
	})
}

// hdtBrowserState is one computer's Remote Browser tab while shown.
type hdtBrowserState struct {
	pic hdtPicture
	// composing: an input method has marked text on the surface, so keys
	// are its, not the remote's (read in the handler, where the element's
	// Composing can't be).
	composing bool
	seen      uint64
	live      *herdr.BrowserLive
	backend   *herdr.Backend
	tab       int

	img    ui.ImageSource
	imgSeq uint64
	imgW   float32
	imgH   float32

	address     string
	addrFocused bool
	shownURL    string
	focusReq    bool
	wasLive     bool
	focused     bool
	pasteReq    bool
	wheelX      float32
	wheelY      float32
}

func (a *App) hdtBrowserFor(pane *hdtPane, tab int) *hdtBrowserState {
	s := a.hdt()
	st := s.browsers[pane.HostID]
	if st == nil || st.backend != pane.Backend || st.tab != tab {
		if st != nil {
			st.live.Close()
		}
		st = &hdtBrowserState{backend: pane.Backend, tab: tab}
		st.live = herdr.NewBrowserLive(pane.Backend, tab, func() { a.hdtPictureCame(&st.pic, st.said) })
		s.browsers[pane.HostID] = st
	}
	st.seen = s.gen
	a.hdtStartSweep()
	return st
}

// hdtBrowserKey is the wire's name for a key press that isn't plain
// typing: a DOM key name ("Enter", "ArrowLeft"), with modifiers as
// "cmd+shift+z"; "" for typing, which arrives as text.
func hdtBrowserKey(e herdr.KeyPress) string {
	chord := e.Meta || e.Ctrl || e.Alt
	key := e.Key
	switch key {
	case "Enter", "Tab", "Escape", "Backspace", "Delete", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown",
		"Home", "End", "PageUp", "PageDown":
	default:
		if !chord {
			return ""
		}
		// The key under the finger, not what Option made of it (⌥A is "å").
		if m := hdtRemoteCode.FindStringSubmatch(e.Code); m != nil {
			key = strings.ToLower(m[1] + m[2])
		} else if len([]rune(key)) != 1 {
			return ""
		}
	}
	var mods []string
	for _, m := range [...]struct {
		on   bool
		name string
	}{{e.Meta, "cmd"}, {e.Ctrl, "ctrl"}, {e.Alt, "alt"}, {e.Shift, "shift"}} {
		if m.on {
			mods = append(mods, m.name)
		}
	}
	return strings.Join(append(mods, key), "+")
}

// take takes the newest picture of ls.
func (st *hdtBrowserState) take(ls herdr.BrowserLiveState) {
	hdtStill(&st.img, &st.imgSeq, &st.imgW, &st.imgH, ls.Still, ls.StillSeq)
	if ls.Still == nil {
		st.img, st.imgSeq = nil, 0
	}
}

// said is what a view of st is built with but for the picture.
func (st *hdtBrowserState) said() any { return hdtBrowserSaid(st.live.State()) }

func hdtBrowserSaid(ls herdr.BrowserLiveState) any {
	if ls.Still != nil {
		ls.Still = hdtSomeStill
	}
	ls.StillSeq = 0
	return ls
}

// hdtRemoteBrowser is the Remote Browser page: the header, a browser's
// toolbar and tabs, and the page fitted below.
func (a *App) hdtRemoteBrowser(c *ui.Context, p *theme.Palette, pane *hdtPane, tab int, onBack func()) {
	st := a.hdtBrowserFor(pane, tab)
	ls := st.live.State()
	st.take(ls)
	st.pic.built(c, st.img, hdtBrowserSaid(ls))
	if st.pasteReq {
		st.pasteReq = false
		if t := c.ReadClipboard(); t != "" {
			st.live.Text(t)
		}
	}
	ready := ls.Phase == herdr.ScreenLivePhase
	if ready && !st.wasLive {
		st.focusReq = true // typing goes to the page as soon as it shows
	}
	st.wasLive = ready
	site := ls.URL
	if u, err := url.Parse(ls.URL); err == nil && u.Host != "" {
		site = strings.TrimPrefix(u.Host, "www.")
	}

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		ui.Row(c).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 18, 0, 14).Children(func() {
			back := hdtGhost(c, hdtIconChevronLeft, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("common.back", "Back"), false)
			if back.Clicked() && onBack != nil {
				onBack()
			}
			ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Text(c, pane.HostName).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
				ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
				title := ls.Title
				if title == "" {
					title = i18n.T("herdr.remoteBrowser.title", "Remote Browser")
				}
				ui.Text(c, title).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).MaxLines(1).MinWidth(0)
			})
			ui.Box(c).Grow(1)
			if ls.Sound {
				icon, tip := hdtIconVolume2, i18n.T("herdr.remoteBrowser.mute", "Mute")
				if ls.Muted {
					icon, tip = apIVolumeX, i18n.T("herdr.remoteBrowser.unmute", "Unmute")
				}
				if z6Title(c, p, hdtGhost(c.Key("rb-sound"), icon, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, tip, false), tip).Clicked() {
					st.live.SetMuted(!ls.Muted)
				}
			}
			tip := i18n.T("herdr.remoteBrowser.wholeScreen", "Show the whole screen")
			whole := z6Title(c, p, hdtGhost(c, hdtIconMonitor, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, tip, false), tip)
			if whole.Clicked() {
				delete(a.hdt().remoteTab, pane.HostID)
			}
		})
		// The toolbar: history, reload, the address.
		ui.Row(c).Height(32.5).Shrink(0).AlignItems(ui.Center).Gap(1.625).Padding(0, 18).Children(func() {
			if a.artBrowserIconBtn(c.Key("rb-back"), p, artXIArrowLeft, i18n.T("artifactsUi.goBack", "Go back"), ready) {
				st.live.Back()
			}
			if a.artBrowserIconBtn(c.Key("rb-fwd"), p, artXIArrowRight, i18n.T("artifactsUi.goForward", "Go forward"), ready) {
				st.live.Forward()
			}
			if a.artBrowserIconBtn(c.Key("rb-reload"), p, artXIRefreshCw, i18n.T("common.refresh", "Refresh"), ready) {
				st.live.Reload()
			}
			ui.Box(c).Grow(1).MinWidth(0).Height(22.75).Margin(0, 0, 0, 4.875).Children(func() {
				// The page moved on its own: the field follows unless it's being
				// edited. Before the field is built, or it shows the old address
				// until something else asks for a frame.
				if !st.addrFocused && (st.shownURL != ls.URL || st.address == "") {
					st.address, st.shownURL = ls.URL, ls.URL
				}
				in := ui.TextInputBase(c.Key("rb-addr"), &st.address).Fill().Padding(0, 8.125, 0, 24.375).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Radius(radiusMd).
					Background(p.Muted.Alpha(0.5)).Border(1, ui.Color{}).
					Placeholder(i18n.T("artifactsUi.addressPlaceholder", "Search or enter a URL")).PlaceholderColor(p.MutedForeground.Alpha(0.5))
				if st.addrFocused = in.Focused(); st.addrFocused {
					in.Border(1, p.Border)
				}
				if in.Submitted() && strings.TrimSpace(st.address) != "" {
					st.live.Navigate(strings.TrimSpace(st.address))
					st.focusReq = true
				}
				ui.Icon(c, artXIGlobe).Size(11.375, 11.375).Absolute().Left(7.3).Top(5.7).IgnoreInput(true).TextColor(p.MutedForeground)
			})
		})
		if len(ls.Tabs) > 1 {
			a.hdtRemoteBrowserTabs(c, p, st, ls)
		}
		area := ui.Box(c).Grow(1).FillWidth().MinHeight(0).Padding(6.5, 18, 18, 18).Justify(ui.Center).AlignItems(ui.Center)
		ab := area.Bounds()
		ab.W, ab.H = max(ab.W-36, 0), max(ab.H-24.5, 0)
		area.Children(func() {
			hasPicture := st.img != nil
			switch {
			case ls.Phase == herdr.ScreenUnbound || ls.Phase == herdr.ScreenError:
				ui.Column(c).MaxWidth(360).AlignItems(ui.Center).Gap(6.5).Children(func() {
					ui.Icon(c, artXIGlobe).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
					ui.Text(c, i18n.T("herdr.remoteBrowser.unavailable", "Can't show {{name}}'s Chrome", "name", pane.HostName)).
						FontSize(14).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Center)
					if ls.Error != "" {
						ui.Text(c, ls.Error).FontSize(12.5).TextColor(p.MutedForeground).TextAlign(ui.Center)
					}
				})
				return
			case !hasPicture:
				pjSpinner(c, 16.25, p.MutedForeground)
				return
			}
			w, h := float32(ls.Width), float32(ls.Height)
			if w <= 0 || h <= 0 {
				w, h = st.imgW, st.imgH
			}
			fw, fh := hdtFit(ab.W, ab.H, w, h)
			// Under the toolbar, as a browser's page is, not centred in the space.
			a.hdtRemoteBrowserSurface(c, p, st, site, w, h, fw, fh, 18+(ab.W-fw)/2, 6.5)
		})
	})
}

// hdtRemoteBrowserTabs is the strip of the tabs opened for viewing there.
func (a *App) hdtRemoteBrowserTabs(c *ui.Context, p *theme.Palette, st *hdtBrowserState, ls herdr.BrowserLiveState) {
	ui.Row(c).Height(29.25).Shrink(0).AlignItems(ui.Center).Gap(3.25).Padding(0, 18).Children(func() {
		for _, t := range ls.Tabs {
			active := t.ID == ls.ActiveID
			label := t.Title
			if label == "" {
				label = t.URL
			}
			if label == "" {
				label = i18n.T("herdr.remoteBrowser.newTab", "New Tab")
			}
			chip := ui.ButtonBase(c.Key("rb-tab-"+t.ID)).Height(24.375).MaxWidth(195).MinWidth(0).Padding(0, 3.25, 0, 9.75).
				Radius(radiusMd).AlignItems(ui.Center).Gap(3.25).Label(label)
			switch {
			case active:
				chip.Background(p.Muted)
			case chip.Hovered():
				chip.Background(rowHover(p))
			}
			if chip.Clicked() && !active {
				st.live.ViewTab(t.ID)
			}
			id := t.ID
			chip.Children(func() {
				fg := p.MutedForeground
				if active {
					fg = p.Foreground
				}
				ui.Text(c, label).FontSize(12).TextColor(fg).MaxLines(1).MinWidth(0).Grow(1).TextAlign(ui.Start)
				x := hdtGhost(c.Key("rb-x-"+id), artXIX, 16.25, 9.75, radiusSm, p.MutedForeground, p.Foreground, p.Muted, i18n.T("common.close", "Close"), false)
				if x.Clicked() {
					st.live.CloseTab(id)
				}
			})
		}
		add := hdtGhost(c.Key("rb-new"), artXIPlus, 22.75, 11.375, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("herdr.remoteBrowser.newTab", "New Tab"), false)
		if add.Clicked() {
			st.live.NewTab()
		}
	})
}

// hdtRemoteBrowserSurface is the page: clicks, the wheel and the keyboard
// go to that tab, in its CSS pixels (pw × ph shown at fw × fh).
func (a *App) hdtRemoteBrowserSurface(c *ui.Context, p *theme.Palette, st *hdtBrowserState, site string, pw, ph, fw, fh, x, y float32) {
	sf := ui.Box(c).Absolute().Left(x).Top(y).Size(fw, fh).Radius(6).Clip().Background(ui.RGB(255, 255, 255)).
		Focusable().FocusRing(false).InputMethod(true).Label(site)
	if st.focused {
		sf.Shadow(0, 0, 0, 1, p.Foreground.Alpha(0.35))
	} else {
		sf.Shadow(0, 0, 0, 0.5, p.Border)
	}
	sf.Shadow(0, 10, 30, -12, ui.RGBA(0, 0, 0, 0.25))
	if st.focusReq {
		st.focusReq = false
		sf.Focus()
	}
	if focused := sf.Focused(); focused != st.focused {
		st.focused = focused
		c.Invalidate() // the ring, drawn before, says it
	}
	sf.Draw(func(pt *ui.Painter, r ui.Rect) {
		a.hdtPaintPicture(pt, r, 6, &st.img, func(*ui.Painter) bool {
			w, h := st.imgW, st.imgH
			st.take(st.live.State())
			return st.imgW != w || st.imgH != h
		})
	})
	live := st.live
	hdtClaimEscape(sf, st.composing, live.Key, "Escape") // the window's Escape shortcut would take it first
	at := func(x, y float32) (float64, float64) {
		sx, sy := pw/max(fw, 1), ph/max(fh, 1)
		return math.Round(float64(hdtClamp(x, 0, fw)*sx)*10) / 10, math.Round(float64(hdtClamp(y, 0, fh)*sy)*10) / 10
	}
	sf.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			st.focusReq = true
			return ev.Button == 0
		case ui.InputPointerUp:
			if ev.Button != 0 {
				return false
			}
			x, y := at(ev.X, ev.Y)
			if ev.Clicks >= 2 {
				live.Double(x, y)
			} else {
				live.Tap(x, y)
			}
			return true
		case ui.InputScroll:
			// The wheel's pixels here, in the page's pixels there.
			k := pw / max(fw, 1)
			st.wheelX -= ev.DX * k
			st.wheelY -= ev.DY * k
			dx, dy := float32(math.Round(float64(st.wheelX))), float32(math.Round(float64(st.wheelY)))
			st.wheelX -= dx
			st.wheelY -= dy
			if dx != 0 || dy != 0 {
				x, y := at(ev.X, ev.Y)
				live.Scroll(x, y, float64(dx), float64(dy))
			}
			return true
		case ui.InputKeyDown:
			if st.composing {
				return false
			}
			name := hdtBrowserKey(hdtDOMKey(ev))
			if name == "" {
				return false
			}
			if name == "cmd+v" || name == "ctrl+v" {
				// This computer's clipboard, typed there.
				st.pasteReq = true
				return true
			}
			live.Key(name)
			return true
		case ui.InputText:
			st.composing = false
			if ev.Text != "" {
				live.Text(ev.Text)
			}
			return true
		case ui.InputCompose:
			st.composing = ev.Text != ""
			return true
		case ui.InputCommand:
			if ev.Text == "paste" || ev.Text == "pasteAndMatchStyle" {
				st.pasteReq = true
				return true
			}
		}
		return false
	})
}
