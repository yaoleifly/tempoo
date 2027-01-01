package app

import (
	"sort"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// All computers (Discord: oreoft): with more than one computer, the
// sidebar can list every computer's chats at once, a section each, as the
// phone's Agents tab does. A row opens its pane on its own computer; the
// route then selects that computer for the main area.

const (
	hdsAllHostsPref = "alma.herdr.allHosts"
	// A computer's settled chats beyond this fold into "N more", which
	// shows that computer alone.
	hdsAllHostsCap = 8
)

// hdsAllHostsOn reports whether the sidebar lists every computer.
func (a *App) hdsAllHostsOn(sel hdsSel) bool {
	s := &a.hds
	if !s.allHostsRead {
		s.allHostsRead = true
		var v string
		artPrefGet(hdsAllHostsPref, &v)
		s.allHosts = v == "1"
	}
	return s.allHosts && len(sel.Hosts.Hosts) > 1
}

func (a *App) hdsSetAllHosts(on bool) {
	a.hds.allHosts, a.hds.allHostsRead = on, true
	hdsPrefFlag(hdsAllHostsPref, on)
}

// hdsShowHost leaves All computers for one computer.
func (a *App) hdsShowHost(id string) {
	a.hdsSetAllHosts(false)
	a.hds.reg.Select(id)
	a.rcFollow(id)
	a.navigate("/agents")
}

// hdsAllRows is one computer's chats for All computers, its pinned ones
// apart; none while the computer can't show any yet.
type hdsAllRows struct {
	list, pinned, later, done []herdr.Conversation
	laterMap                  map[string]int64
	activeTab                 string
}

func (a *App) hdsAllList(c *ui.Context, p *theme.Palette, sel hdsSel) {
	a.hdsPrefs()
	now := c.Now().UnixMilli()
	hosts := sel.Hosts.Hosts
	hss := make([]hdsSel, len(hosts))
	rows := make([]hdsAllRows, len(hosts))
	for i := range hosts {
		h := hosts[i]
		st, act := a.hdsWatch(h.ID)
		hss[i] = hdsSel{Reg: sel.Reg, Hosts: sel.Hosts, Host: &h, Store: st, Activity: act, State: st.State()}
		rows[i] = a.hdsAllRowsOf(hss[i], now)
		a.hdsPollWsIcons(hss[i])
	}
	// Every computer's pinned chats in one Pinned section on top, as the
	// phone shows them (Discord: oreoft); each row still opens on its own
	// computer.
	a.hdsAllPinned(c, p, hss, rows, now)
	for i := range hosts {
		hs, r := hss[i], rows[i]
		ui.Column(c.Key("all:"+hosts[i].ID)).Shrink(0).FillWidth().Padding(w3Num(10, 7), 0, 0, 0).Children(func() {
			a.hdsAllHost(c, p, hs, r, now)
		})
	}
	a.hdsAllLater(c, p, hss, rows, now)
	a.hdsAllDone(c, p, hss, rows, now) // hds_done.go
}

// hdsAllRowsOf is hs's chats, pinned ones apart (hds_pinned.go).
func (a *App) hdsAllRowsOf(hs hdsSel, now int64) hdsAllRows {
	st := hs.State
	if hs.Store == nil || hs.Host == nil || st.Available != herdr.AvailYes || !st.HerdrOnline ||
		(len(st.Snapshot.Workspaces) == 0 && !st.Live) {
		return hdsAllRows{}
	}
	act := hs.Activity.State()
	list := a.hdsConversations(hs, &act, "")
	_, list = hdsSplitSnoozed(list, now)
	laterMap := a.hdsLaterTabs(hs.Host.ID)
	laterRows, list := hdsSplitLater(laterMap, list, now)
	doneRows, list := hdsSplitDone(st.DoneTabs, list)
	activeTab := ""
	if pane := st.Snapshot.FindPane(hdsActivePane(hs, a.cvRoute())); pane != nil {
		activeTab = herdr.ConversationRowID(st.Snapshot, pane.ID)
	}
	if a.hds.unreadOnly {
		laterRows = hdsUnreadOf(laterRows, activeTab)
		doneRows = hdsUnreadOf(doneRows, activeTab)
		list = hdsUnreadOf(list, activeTab)
	}
	pinned, list := hdsSplitPinned(a.hdsPinnedTabs(hs.Host.ID), list)
	return hdsAllRows{list: list, pinned: pinned, later: laterRows, done: doneRows, laterMap: laterMap, activeTab: activeTab}
}

// hdsAllLater is the combined Later section at the bottom of All computers.
func (a *App) hdsAllLater(c *ui.Context, p *theme.Palette, hss []hdsSel, rows []hdsAllRows, now int64) {
	s := &a.hds
	count := 0
	for _, r := range rows {
		count += len(hdsUnits(r.later))
	}
	if count == 0 {
		return
	}
	ui.Column(c.Key("all-later")).Shrink(0).FillWidth().Padding(w3Num(10, 7), 0, 0, 0).Children(func() {
		a.hdsFoldSection(c, p, "lt", i18n.T("herdr.sidebar.later", "Later"), count, false, &s.laterFolded, "alma.herdr.laterFolded", func() {
			ui.Column(c.Key("lt-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
				for i, r := range rows {
					if len(r.later) == 0 {
						continue
					}
					hs, r := hss[i], r
					units := hdsUnits(r.later)
					prevLater := s.laterRowMap
					w := s.accW
					s.laterRowMap = r.laterMap
					s.accW = hdsLaterAccWidth(c, units, r.laterMap, now)
					ui.Column(c.Key("lt:" + hs.Host.ID)).Shrink(0).FillWidth().Children(func() {
						a.hdsRenderBlocks(c, p, hs, "lt:"+hs.Host.ID, units, true, r.activeTab, now, true, false)
					})
					s.laterRowMap = prevLater
					s.accW = w
				}
			})
		})
	})
}

// hdsAllPinned is the one Pinned section over every computer's pins.
func (a *App) hdsAllPinned(c *ui.Context, p *theme.Palette, hss []hdsSel, rows []hdsAllRows, now int64) {
	s := &a.hds
	var all []herdr.Conversation
	count, blocked := 0, false
	for _, r := range rows {
		all = append(all, r.pinned...)
		count += len(hdsUnits(r.pinned))
		for _, cv := range r.pinned {
			if cv.Pane.Agent != "" && cv.Pane.AgentStatus == herdr.StatusBlocked {
				blocked = true
			}
		}
	}
	if count == 0 {
		return
	}
	ui.Column(c.Key("all-pinned")).Shrink(0).FillWidth().Padding(w3Num(10, 7), 0, 0, 0).Children(func() {
		a.hdsFoldSection(c, p, "pn", i18n.T("herdr.sidebar.pinned", "Pinned"), count, blocked, &s.pinnedFolded, "alma.herdr.pinnedFolded", func() {
			s.accW = hdsAccWidth(c, all, now)
			ui.Column(c.Key("pn-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
				for i, r := range rows {
					if len(r.pinned) == 0 {
						continue
					}
					// Rows are keyed by tab id, which two computers can
					// share: each computer's pins get their own column.
					hs, r := hss[i], r
					ui.Column(c.Key("pn:" + hs.Host.ID)).Shrink(0).FillWidth().Children(func() {
						a.hdsRenderBlocks(c, p, hs, "pn:"+hs.Host.ID, hdsUnits(r.pinned), true, r.activeTab, now, false, false)
					})
				}
			})
		})
	})
}

// hdsAllHostRank orders a computer's chats: waiting on you, then working,
// then the rest, newest first.
func hdsAllHostRank(u hdsUnit) (rank int, last int64) {
	rank = 2
	for _, cv := range append([]herdr.Conversation{u.Lead}, u.Kids...) {
		if cv.Time > last {
			last = cv.Time
		}
		if cv.Pane.Agent == "" {
			continue
		}
		switch cv.Pane.AgentStatus {
		case herdr.StatusBlocked:
			rank = 0
		case herdr.StatusWorking:
			if rank > 1 {
				rank = 1
			}
		}
	}
	return rank, last
}

func (a *App) hdsAllHost(c *ui.Context, p *theme.Palette, hs hdsSel, rows hdsAllRows, now int64) {
	s := &a.hds
	st := hs.State
	name := hdsHostName(hs.Host)
	ui.Row(c.Key("head")).FillWidth().Gap(6).Padding(w3Num(4, 3), 8).AlignItems(ui.Center).Children(func() {
		hdsGroupLabel(c, p, name, p.MutedForeground)
		ui.Box(c).Grow(1)
		if look := hdsLookOf(hs.Host); look != nil && look.text != "" {
			ui.Text(c, look.text).FontSize(hdsSubFs()).TextColor(p.MutedForeground.Alpha(0.8)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		}
	})
	note := func(text string) {
		ui.Text(c.Key("note"), text).FillWidth().Padding(2, 8, 4, 8).FontSize(hdsSubFs()).LineHeight(1.5).
			TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
	}
	switch {
	case hs.Store == nil || st.Available == herdr.AvailUnknown:
		if h := hs.Host; h != nil && h.Status != nil && (h.Status.State == herdr.TunnelError || h.Status.State == herdr.TunnelClosed) {
			note(i18n.T("herdr.empty.unreachable", "Can't reach {{name}}", "name", name))
		} else {
			note(i18n.T("herdr.empty.connecting", "Connecting…"))
		}
		return
	case st.Available == herdr.AvailNo:
		note(i18n.T("herdr.empty.tooOld", "Update Alma on that computer to use its agents here."))
		return
	case !st.HerdrOnline:
		note(i18n.T("herdr.empty.offline", "herdr isn't running"))
		return
	case len(st.Snapshot.Workspaces) == 0 && !st.Live:
		note(i18n.T("herdr.empty.connecting", "Connecting…"))
		return
	}

	list, activeTab := rows.list, rows.activeTab
	if len(list) == 0 {
		if len(rows.pinned) > 0 || len(rows.later) > 0 || len(rows.done) > 0 {
			return // all of them are in Pinned, Later or Done
		}
		if s.unreadOnly {
			note(i18n.T("herdr.sidebar.allRead", "All caught up"))
		} else {
			note(i18n.T("herdr.page.noAgents", "No agents yet"))
		}
		return
	}

	type ranked struct {
		u    hdsUnit
		rank int
		last int64
	}
	var all []ranked
	for _, u := range hdsUnits(list) {
		r, last := hdsAllHostRank(u)
		all = append(all, ranked{u, r, last})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].rank != all[j].rank {
			return all[i].rank < all[j].rank
		}
		return all[i].last > all[j].last
	})
	var groups [3][]hdsUnit
	shown, hidden := 0, 0
	for _, r := range all {
		open := false
		for _, cv := range append([]herdr.Conversation{r.u.Lead}, r.u.Kids...) {
			if cv.RowID() == activeTab {
				open = true
			}
		}
		if r.rank == 2 && shown >= hdsAllHostsCap && !open {
			hidden++
			continue
		}
		shown++
		groups[r.rank] = append(groups[r.rank], r.u)
	}
	s.accW = hdsAccWidth(c, list, now)
	ui.Column(c.Key("rows")).Shrink(0).FillWidth().Padding(2, 0, 0, 0).Children(func() {
		for rank, keys := range [3]string{"ny", "wk", "st"} {
			if len(groups[rank]) > 0 {
				a.hdsRenderBlocks(c, p, hs, keys, groups[rank], true, activeTab, now, rank == 1, false)
			}
		}
	})
	if hidden > 0 {
		more := ui.ButtonBase(c.Key("more")).FillWidth().Radius(6).Padding(w3Num(4, 3), 8).AlignItems(ui.Center).
			Label(i18n.T("herdr.host.moreChats", "{{count}} more", "count", hidden))
		fg := p.MutedForeground
		if more.Hovered() {
			more.Background(hdsPick(sbHoverFill(p), p.Foreground.Alpha(0.04)))
			fg = p.Foreground
		}
		more.Transition(colorFade(hoverDuration))
		more.Children(func() {
			ui.Text(c, i18n.T("herdr.host.moreChats", "{{count}} more", "count", hidden)).FontSize(hdsSubFs()).TextColor(fg)
		})
		if more.Clicked() && hs.Host != nil {
			a.hdsShowHost(hs.Host.ID)
		}
	}
}
