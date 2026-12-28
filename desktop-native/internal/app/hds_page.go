package app

// AgentsPage: the herdr side's main area, one conversation on a computer.
// With none chosen it opens the newest, as a chat app opens on its latest
// thread. The conversation itself is H2's hdcPane.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsEmpty is Empty: an icon, a title and a detail, centred by margins,
// with an optional action below.
func hdsEmpty(c *ui.Context, p *theme.Palette, icon *ui.SVG, spin bool, title, detail string, extra ...func()) {
	ui.Scroll(c.Key("hds-empty")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		_, wh := c.Size()
		ui.Column(c.Key("hds-empty-in")).FillWidth().MinHeight(wh-48).Padding(0, 19.5).Justify(ui.Center).Children(func() {
			ui.Column(c).FillWidth().Gap(6.5).Padding(32.5, 0).AlignItems(ui.Center).Children(func() {
				switch {
				case spin:
					hdsSpin(ui.Icon(c, hdsILoader2).Size(16.25, 16.25).TextColor(p.MutedForeground))
				case icon != nil:
					ui.Icon(c, icon).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
				}
				ui.Text(c, title).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).TextAlign(ui.Center)
				if detail != "" {
					ui.Text(c, detail).MaxWidth(360).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Center)
				}
				if len(extra) > 0 && extra[0] != nil {
					extra[0]()
				}
			})
		})
	})
}

// hdsPage is the main area on /agents routes.
func (a *App) hdsPage(c *ui.Context, p *theme.Palette) {
	s := &a.hds
	connecting := func() { hdsEmpty(c, p, nil, true, i18n.T("herdr.empty.connecting", "Connecting…"), "") }
	if s.reg == nil {
		s.shownPane = ""
		connecting()
		return
	}
	rv := a.hdsFollowRoute()
	if a.artHdMode() {
		a.artHdSwitch() // the chat is laid out beside its own dock from its first frame
	}
	route, routeHost, paneID, archiveID, screen := rv.route, rv.routeHost, rv.paneID, rv.archiveID, rv.screen
	hosts, hostKnown, sel, pane := rv.hosts, rv.hostKnown, rv.sel, rv.pane
	a.hdsDirectToast(sel)
	if archiveID == "" {
		a.hdsArchivePreviewLeave()
	}

	// No conversation chosen: open the most relevant/recent conversation in
	// the project the sidebar shows (unless a post-update restore is waiting
	// for a specific pane).
	topPane := ""
	if !screen && paneID == "" && archiveID == "" && !a.updRestorePendingHerdr() && sel.Host != nil && sel.Store != nil && sel.State.Live && sel.State.HerdrOnline {
		act := sel.Activity.State()
		pid := a.hdsProject(sel.Host.ID)
		list := a.hdsConversations(sel, &act, pid)
		spaceID := pid
		if sp := sel.State.Snapshot.SpaceOf(pid); sp != nil {
			spaceID = sp.ID
		}
		// A project of its own with nothing in it shows the empty page, not
		// another project's chat (Discord: Taichi94); a stale one falls back.
		if len(list) == 0 && (pid == "" || sel.State.Snapshot.SpaceOf(pid) == nil) {
			list = a.hdsConversations(sel, &act, "")
			spaceID = ""
		}
		last := ""
		if spaceID != "" {
			last = a.hds.lastIn[hdsLastKey(sel.Host.ID, spaceID)]
		}
		if id, _ := hdsPickInAt(list, "", last, c.Now().UnixMilli()); id != "" {
			topPane = id
			hostID := sel.Host.ID
			a.update(func() {
				if a.cvRoute() == route {
					a.hdsReplace(herdr.PaneRoute(hostID, id))
				}
			})
		}
	}

	if !hosts.Ready || (routeHost != "" && (sel.Host == nil || sel.Host.ID != routeHost) && hostKnown) {
		connecting()
		return
	}
	if screen {
		a.hdcLeave()
		// This computer's screen too, from its own server.
		if sel.Host != nil && sel.Store != nil && sel.Store.Backend != nil {
			a.hdsRemoteScreen(c, p, sel)
			return
		}
		connecting()
		return
	}
	if archiveID != "" {
		if sel.Host != nil && sel.Store != nil && sel.Store.Backend != nil {
			a.hdsArchivePreview(c, p, sel, archiveID)
			return
		}
		connecting()
		return
	}
	if paneID != "" {
		if cr := s.creating; cr != nil && cr.id == paneID && sel.Host != nil && sel.Host.ID == cr.host {
			a.hdsCreatingPage(c, p, sel, cr)
			return
		}
		if sel.Store != nil && pane != nil {
			a.hdcPane(c, p)
			return
		}
		if sel.Store == nil || !sel.State.Connected || !sel.State.Live {
			connecting()
			return
		}
		a.hdcLeave()
		hdsEmpty(c, p, hdsESquareSlash, false, i18n.T("herdr.page.paneClosed", "Pane closed"), i18n.T("herdr.page.paneClosedDetail", "This pane is no longer open on your computer."))
		return
	}
	if sel.Host == nil || sel.Store == nil || !sel.State.Live || !sel.State.HerdrOnline {
		a.hdcLeave()
		hdsEmpty(c, p, hdsEPanelLeft, false, i18n.T("herdr.page.pick", "Agents on {{name}}", "name", hdsHostName(sel.Host)),
			i18n.T("herdr.page.pickDetail", "Pick an agent in the sidebar to chat with it or see its screen."))
		return
	}
	if topPane != "" {
		connecting()
		return
	}
	a.hdcLeave()
	if len(sel.State.Snapshot.Workspaces) == 0 {
		hdsEmpty(c, p, hdsEPanelLeft, false,
			i18n.T("herdr.empty.noWorkspaces", "No workspaces yet"),
			i18n.T("herdr.empty.noWorkspacesDetail", "Create a workspace for a folder first, then start an agent in it."),
			func() {
				if g4Btn(c, p, g4B{v: g4Outline, sm: true, label: i18n.T("herdr.newWorkspace.menu", "New workspace…")}).Margin(6.5, 0, 0, 0).Clicked() {
					a.hdsOpenNewWorkspace(sel)
				}
			})
		return
	}
	hdsEmpty(c, p, hdsEPanelLeft, false, i18n.T("herdr.page.noAgents", "No agents yet"), i18n.T("herdr.page.noAgentsDetail", "Start one in a workspace with the new-tab button at the top of the sidebar."))
}

// hdsDirectToast is "On your local Wi-Fi" when the link to a computer
// moves off the relay.
func (a *App) hdsDirectToast(sel hdsSel) {
	s := &a.hds
	if sel.Host == nil || !sel.Host.Remote {
		return
	}
	var route herdr.Route
	if st := sel.Host.Status; st != nil && st.State == herdr.TunnelReady {
		route = st.Route
	}
	if s.routeWas == nil {
		s.routeWas = map[string]herdr.Route{}
	}
	prev, ok := s.routeWas[sel.Host.ID]
	s.routeWas[sel.Host.ID] = route
	if ok && prev == "relay" && route == "direct" {
		a.pushToast(toastPlain, i18n.T("herdr.route.directToast", "On your local Wi-Fi"),
			i18n.T("herdr.route.directToastDetail", "Straight to your computer. Faster and smoother."))
	}
}

// hdsRouteView is the route read against the computers and their panes.
type hdsRouteView struct {
	route                        string
	routeHost, paneID, archiveID string
	screen, hostKnown            bool
	hosts                        herdr.HostsState
	sel                          hdsSel
	pane                         *herdr.Pane
}

// hdsFollowRoute points the selection at the route's computer and pane.
// The page does it as it draws; with the dock filling the window the page
// is not drawn, and a chat picked in the sidebar left the dock's terminal,
// Outputs and the floating composer on the chat before (Discord: xsw).
func (a *App) hdsFollowRoute() hdsRouteView {
	s := &a.hds
	if s.reg == nil {
		s.shownPane = ""
		return hdsRouteView{}
	}
	route := a.cvRoute()
	s.shownRoute = route
	routeHost, paneID, screen := hdsRouteOf(route)
	archiveID := ""
	if h, aid, ok := herdr.ArchivePreviewRoute(route); ok {
		routeHost, archiveID = h, aid
	}
	hosts := s.reg.State()
	hostKnown := false
	for _, h := range hosts.Hosts {
		if h.ID == routeHost {
			hostKnown = true
		}
	}

	// The route names the computer: follow it when the route changes, not
	// when the selection does.
	if routeHost == "" {
		s.followed = ""
	} else if hosts.Ready && s.followed != routeHost && hostKnown {
		s.followed = routeHost
		s.reg.Select(routeHost)
		a.rcFollow(routeHost)
		hosts = s.reg.State()
	}

	sel := a.hdsSelected()

	// The pane as last seen: kept while the link is down or herdr restarts.
	var live *herdr.Pane
	if sel.Store != nil && paneID != "" {
		live = sel.State.Snapshot.FindPane(paneID)
	}
	if live != nil && sel.Host != nil {
		cp := *live
		s.held, s.heldHost = &cp, sel.Host.ID
		if s.fresh.ID == live.ID {
			s.fresh = herdr.Pane{} // listed now
		}
	}
	pane := live
	if pane == nil && sel.Store != nil && !(sel.State.Connected && sel.State.HerdrOnline) && s.held != nil && s.held.ID == paneID {
		pane = s.held
	}
	if pane == nil && sel.Store != nil && sel.Host != nil {
		pane = a.hdsFresh(sel.Host.ID, paneID)
	}
	if pane != nil {
		s.shownPane = pane.ID
		if live != nil && sel.Host != nil {
			a.hdsNoteShown(sel.Host.ID, sel.State.Snapshot, live)
		}
	} else {
		s.shownPane = ""
	}
	return hdsRouteView{route: route, routeHost: routeHost, paneID: paneID, archiveID: archiveID, screen: screen, hostKnown: hostKnown, hosts: hosts, sel: sel, pane: pane}
}
