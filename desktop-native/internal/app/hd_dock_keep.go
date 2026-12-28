package app

import (
	"slices"
	"strings"
	"time"
)

// Each herdr chat keeps its own dock: open or closed, and on which tab, as
// it was left there. A chat nobody has opened a dock in has none, so a new
// one starts with it closed, whatever the chat before was showing. The state
// on screen (artState) is one for all of them: artHdSwitch puts the chat's
// own in it, and artSetOpen and artSetTab write it back.

const (
	artHdDocksPref = "herdr.docks"
	artHdDocksMax  = 500
)

// artHdDock is one chat's dock, under its owner ("hd:<host>:<pane>").
type artHdDock struct {
	Open bool   `json:"open,omitempty"`
	Tab  string `json:"tab,omitempty"` // "" until it has one of its own
	At   int64  `json:"at"`
}

func artHdDocks() map[string]artHdDock {
	var m map[string]artHdDock
	artPrefGet(artHdDocksPref, &m)
	if m == nil {
		m = map[string]artHdDock{}
	}
	return m
}

// artHdDockKeep remembers owner's dock, and forgets the closed chats'.
func (a *App) artHdDockKeep(owner string, d artHdDock) {
	if owner == "" {
		return
	}
	m := artHdDocks()
	was := m[owner]
	if was.Open == d.Open && was.Tab == d.Tab {
		return
	}
	d.At = time.Now().UnixMilli()
	m[owner] = d
	a.artHdDocksReap(m, owner)
	for len(m) > artHdDocksMax {
		oldest := ""
		for o, x := range m {
			if o != owner && (oldest == "" || x.At < m[oldest].At) {
				oldest = o
			}
		}
		delete(m, oldest)
	}
	artPrefSet(artHdDocksPref, m)
}

// artHdDockDrop forgets a pane's dock: the pane was made just now, and herdr
// can give it the id a closed one had.
func artHdDockDrop(host, pane string) {
	m := artHdDocks()
	owner := "hd:" + host + ":" + pane
	if _, ok := m[owner]; ok {
		delete(m, owner)
		artPrefSet(artHdDocksPref, m)
	}
}

// artHdDocksReap drops the panes a computer no longer has, going by its live
// snapshot; keep stays.
func (a *App) artHdDocksReap(m map[string]artHdDock, keep string) {
	if a.hds.reg == nil {
		return
	}
	for _, h := range a.hds.reg.State().Hosts {
		run := a.hds.reg.Running(h.ID)
		if run == nil {
			continue
		}
		st := run.State()
		if !st.Live || !st.HerdrOnline { // offline, the snapshot is a blank one
			continue
		}
		for o := range m {
			pane, ok := strings.CutPrefix(o, "hd:"+h.ID+":")
			if ok && o != keep && st.Snapshot.FindPane(pane) == nil && a.hdsFresh(h.ID, pane) == nil {
				delete(m, o)
			}
		}
	}
}

// artHdShown is the chat whose dock is on screen: the routed one, also while
// a split's other chat builds (hdcSplitBody).
func (a *App) artHdShown() string {
	g := a.hdg()
	over := g.over
	g.over = nil
	owner := a.artOwner()
	g.over = over
	return owner
}

// artHdAhead is the chat just navigated to, until the page follows the route
// on its next frame (hdsFollowRoute): a dock opened right after going there
// is that chat's. "" when the page shows the route's chat already.
func (a *App) artHdAhead() string {
	if a.sideHd != "" || a.hds.reg == nil {
		return ""
	}
	s, route := &a.hds, a.cvRoute()
	host, pane, _ := hdsRouteOf(route)
	if pane == "" || strings.HasPrefix(pane, hdsCreatingPrefix) ||
		s.shownPane != "" && (route == s.shownRoute || pane == s.shownPane && host == s.reg.State().Selected) {
		return ""
	}
	return "hd:" + host + ":" + pane
}

// artHdSwitch is artThreadSwitch for the herdr page: the chat on screen has
// its dock as it was left there. It is put in place at once (hdSnap), not
// slid: the person went to a chat, and opened or closed nothing. For the same
// reason neither focus mode nor the window's width change here.
func (a *App) artHdSwitch() {
	s := a.artS()
	owner := a.artHdShown()
	if owner == s.lastCurrent {
		return
	}
	s.lastCurrent = owner
	s.bindSeq++ // an answer on its way is about the chat before
	s.binding, s.hdErr = false, ""
	var d artHdDock
	if owner != "" { // else the new-chat page, which has no dock
		d = artHdDocks()[owner]
	}
	s.open = d.Open
	s.tab, s.hdTab, s.hdPick = artTabFiles, false, false
	if a.artHdHasTab(d.Tab) {
		s.tab, s.hdTab = d.Tab, true
	}
	s.tabMenuOpen = false
	s.contentVisible, s.contentAt, s.contentFlip = s.open, time.Time{}, false
	s.hdSnap = true
	if s.open {
		s.pollAt = time.Time{}
		a.artBind(owner)
	}
}

// artHdHasTab is whether a remembered tab is still there to show: a
// plugin's panel is while it is open.
func (a *App) artHdHasTab(tab string) bool {
	if id, plug := plpTabPanel(tab); plug {
		return slices.Contains(a.plp.tabs, id)
	}
	return artKnownTab(tab) && artHdTab(tab)
}

// artHdKeep remembers the dock on screen for its chat.
func (a *App) artHdKeep(s *artState) {
	d := artHdDock{Open: s.open}
	if s.hdTab {
		d.Tab = s.tab
	}
	a.artHdDockKeep(s.lastCurrent, d)
}

// artHdSetTab is artSetTab for a herdr chat's dock.
func (a *App) artHdSetTab(s *artState, tab string) {
	if o := a.artHdAhead(); o != "" {
		d := artHdDocks()[o]
		d.Tab = tab
		a.artHdDockKeep(o, d)
		return
	}
	a.artHdSwitch()
	s.tab, s.hdTab = tab, true
	s.tabMenuOpen = false
	if s.threadID == s.lastCurrent {
		artSaveTab(s.wsID, tab)
	} else {
		s.hdPick = true // the project's too, once it is known (artHdLanded)
	}
	a.artHdKeep(s)
}

// artHdLanded settles the tab once the chat's folder is known to be in the
// project wsID. A chat with no tab of its own opens on the project's last.
func (a *App) artHdLanded(s *artState, wsID string) {
	if s.hdPick {
		s.hdPick = false
		artSaveTab(wsID, s.tab)
	}
	if !s.hdTab {
		if t := artSavedTab(wsID); t != "" && artHdTab(t) && !s.featTabHidden(t) {
			s.tab = t
		}
		s.hdTab = true
	}
	if s.open {
		a.artHdKeep(s)
	}
}
