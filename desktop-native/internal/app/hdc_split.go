package app

// Herdr chats side by side, as Alma's threads split (chatview_split.go):
// the same trees, dividers, room rules and pane frame, over herdr panes.
// The routed chat keeps its header in the window's strip and builds as it
// always does; every other chat in its group gets the slim title row and
// its own transcript store, built with the selection and chat state
// swapped to its own, so everything under hdcChatView sees that pane.

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcSplitTreesKey keeps the groups across launches, beside Alma's.
const hdcSplitTreesKey = "alma:herdr-split-trees"

// hdcSplitTestSel, set only by e2e tests, is a split pane's selection.
var hdcSplitTestSel func(a *App, hostID, paneID string) *hdcSel

type hdcSplitSt struct {
	loaded bool
	trees  []*cvSplitBranch
	panes  map[string]*hdcSplitPane
}

// hdcSplitPane is one chat beside the routed one: its own chat state and
// store, and its selection, kept while the host's snapshot stays put.
type hdcSplitPane struct {
	st        *hdcState
	sel       *hdcSel
	selSeq    uint64
	selStore  *herdr.Store
	selRaw    herdr.Pane
	restart   hdcRestart
	restartOK bool
}

var (
	hdcSplitMu sync.Mutex
	hdcSplits  = map[*App]*hdcSplitSt{}
)

func (a *App) hdcSplit() *hdcSplitSt {
	hdcSplitMu.Lock()
	s := hdcSplits[a]
	if s == nil {
		s = &hdcSplitSt{panes: map[string]*hdcSplitPane{}}
		hdcSplits[a] = s
	}
	hdcSplitMu.Unlock()
	if !s.loaded {
		s.loaded = true
		if raw, ok := cvLocalGet(hdcSplitTreesKey); ok {
			s.trees = cvSplitParse(raw)
		}
	}
	return s
}

func hdcSplitID(hostID, paneID string) string { return hostID + "\x00" + paneID }

func hdcSplitParts(id string) (hostID, paneID string) {
	hostID, paneID, _ = strings.Cut(id, "\x00")
	return hostID, paneID
}

func (a *App) hdcSplitSet(next []*cvSplitBranch) {
	s := a.hdcSplit()
	s.trees = next
	if len(next) == 0 {
		cvSplitLocalDel(hdcSplitTreesKey)
	} else {
		cvLocalSet(hdcSplitTreesKey, cvSplitJSON(next))
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// hdcSplitAnchor is the chat on screen, the one others open beside; "" for
// none.
func (a *App) hdcSplitAnchor() string {
	sel := a.hdcSelection()
	if sel == nil {
		return ""
	}
	return hdcSplitID(sel.HostID, sel.Pane.ID)
}

// hdcOpenSplit opens a herdr pane beside the chat on screen, on side
// "left", "right", "top" or "bottom".
func (a *App) hdcOpenSplit(hostID, paneID, side string) {
	anchor, id := a.hdcSplitAnchor(), hdcSplitID(hostID, paneID)
	if anchor == "" || paneID == "" || anchor == id || !cvSplitSideOK(side) {
		return
	}
	a.hdcSplitSet(cvSplitInsert(a.hdcSplit().trees, anchor, id, side))
}

// hdcSplitCanOpen is whether the pane fits on that side of the chat on screen.
func (a *App) hdcSplitCanOpen(hostID, paneID, side string) bool {
	anchor, id := a.hdcSplitAnchor(), hdcSplitID(hostID, paneID)
	if anchor == "" || paneID == "" || anchor == id {
		return false
	}
	return cvSplitRoom(a.hdcSplit().trees, anchor, anchor, side, id)
}

// hdcSplitShown is whether the pane is in the group on screen.
func (a *App) hdcSplitShown(hostID, paneID string) bool {
	anchor := a.hdcSplitAnchor()
	tree := cvSplitTreeOf(a.hdcSplit().trees, anchor)
	return tree != nil && cvSplitHas(cvSplitNode{br: tree}, hdcSplitID(hostID, paneID))
}

// hdcSplitClose takes the pane out of its group; the chat itself stays.
func (a *App) hdcSplitClose(id string) {
	s := a.hdcSplit()
	if cvSplitTreeOf(s.trees, id) == nil {
		return
	}
	a.hdcSplitSet(cvSplitRemove(s.trees, id))
}

func (a *App) hdcSplitPaneOf(id string) *hdcSplitPane {
	s := a.hdcSplit()
	sp := s.panes[id]
	if sp == nil {
		sp = &hdcSplitPane{}
		s.panes[id] = sp
	}
	return sp
}

// hdcSplitHost is the area under the routed chat's header: its group when
// it has one, else body alone.
func (a *App) hdcSplitHost(c *ui.Context, p *theme.Palette, sel *hdcSel, body func()) {
	s := a.hdcSplit()
	cur := hdcSplitID(sel.HostID, sel.Pane.ID)
	a.hdcSplitPrune(cur)
	tree := cvSplitTreeOf(s.trees, cur)
	a.hdcSplitForget(tree, cur)
	if tree == nil {
		// A sidebar row dragged over it opens beside it (hdc_split_drag.go).
		solo := ui.Column(c.Key("hdc-split-solo")).Grow(1).MinWidth(0).MinHeight(0).FillWidth()
		solo.Children(func() {
			body()
			a.hdcSplitDropZone(c, p, solo, cur, cur)
		})
		return
	}
	ui.Column(c.Key("hdc-split")).Grow(1).MinWidth(0).MinHeight(0).FillWidth().Children(func() {
		f := &splitFrame{
			current: cur,
			key:     func(id string) any { return a.hdcSplitPaneOf(id) },
			leaf: func(c *ui.Context, p *theme.Palette, id string, _ bool) {
				if id == cur {
					el := ui.Column(c).Fill().MinHeight(0)
					el.Children(func() {
						body()
						a.hdcSplitDropZone(c, p, el, id, cur)
					})
					return
				}
				a.hdcSplitLeaf(c, p, id, cur)
			},
			store: func() { a.hdcSplitSet(s.trees) },
		}
		a.splitBranch(c, p, tree, false, f)
		a.artAgentsSyncSplitFocus(true, f.leaves)
	})
}

// hdcSplitTree returns the active herdr split tree containing cur without
// triggering a disk load when the split map has not been initialized yet.
func (a *App) hdcSplitTree(cur string) *cvSplitBranch {
	if cur == "" {
		return nil
	}
	hdcSplitMu.Lock()
	s := hdcSplits[a]
	hdcSplitMu.Unlock()
	if s == nil {
		return nil
	}
	return cvSplitTreeOf(s.trees, cur)
}

// hdcSplitPaneState returns the live selection, chat state and pane state
// for split pane id (either the routed chat or a split pane beside it).
func (a *App) hdcSplitPaneState(id string) (*hdcSel, *hdcState, *hdcPaneSt) {
	if id == "" {
		return nil, nil, nil
	}
	sel := a.hdcSelection()
	if sel != nil && hdcSplitID(sel.HostID, sel.Pane.ID) == id {
		hs := a.hdcSt()
		if hs.store == nil || hs.key != sel.HostID+":"+sel.Pane.ID {
			return sel, hs, nil
		}
		return sel, hs, hs.pane(sel)
	}
	hdcSplitMu.Lock()
	s := hdcSplits[a]
	var sp *hdcSplitPane
	if s != nil {
		sp = s.panes[id]
	}
	hdcSplitMu.Unlock()
	if sp == nil {
		return nil, nil, nil
	}
	spSel := sp.sel
	if spSel == nil {
		spSel = a.hdcSplitSel(sp, id)
	}
	if spSel == nil || sp.st == nil || sp.st.store == nil || sp.st.key != spSel.HostID+":"+spSel.Pane.ID {
		return spSel, sp.st, nil
	}
	return spSel, sp.st, sp.st.pane(spSel)
}

// hdcSplitForget stops the chats no longer beside the routed one, and the
// routed one's own split store (the main chat state has it now).
func (a *App) hdcSplitForget(tree *cvSplitBranch, cur string) {
	s := a.hdcSplit()
	for id, sp := range s.panes {
		if id != cur && tree != nil && cvSplitHas(cvSplitNode{br: tree}, id) {
			continue
		}
		a.hdcSplitStop(sp)
		if id != cur || tree == nil {
			delete(s.panes, id)
		}
	}
}

// hdcSplitStop ends a pane's chat as hdcLeave does, handing its store to
// the kept ones so opening it again starts warm.
func (a *App) hdcSplitStop(sp *hdcSplitPane) {
	st := sp.st
	if st == nil {
		return
	}
	sp.st = nil
	if st.store != nil {
		st.store.Stop()
		a.hdcSt().ux57Keep(st.store)
	}
	for _, ps := range st.panes {
		ps.stopEffects()
	}
}

// hdcSplitPrune closes the group's panes herdr no longer has.
func (a *App) hdcSplitPrune(cur string) {
	s := a.hdcSplit()
	tree := cvSplitTreeOf(s.trees, cur)
	if tree == nil || hdcSplitTestSel != nil || a.hds.reg == nil {
		return
	}
	next := s.trees
	for _, id := range cvSplitLeaves(cvSplitNode{br: tree}, nil) {
		if id == cur {
			continue
		}
		host, pane := hdcSplitParts(id)
		st, _ := a.hdsWatch(host)
		state := st.State()
		if state.Live && state.Snapshot.FindPane(pane) == nil && a.hdsFresh(host, pane) == nil {
			next = cvSplitRemove(next, id)
		}
	}
	if len(next) != len(s.trees) || cvSplitChanged(next, s.trees) {
		a.hdcSplitSet(next)
	}
}

// hdcSplitSel is the pane's selection as hdcSelection builds the routed
// one's; the last one while its host has none (a reconnect).
func (a *App) hdcSplitSel(sp *hdcSplitPane, id string) *hdcSel {
	hostID, paneID := hdcSplitParts(id)
	if hdcSplitTestSel != nil {
		return hdcSplitTestSel(a, hostID, paneID)
	}
	if a.hds.reg == nil {
		return sp.sel
	}
	store, _ := a.hdsWatch(hostID)
	state := store.State()
	raw := state.Snapshot.FindPane(paneID)
	if raw == nil {
		raw = a.hdsFresh(hostID, paneID)
	}
	if raw == nil {
		return sp.sel
	}
	if sp.sel != nil && sp.selSeq == state.Seq && sp.selStore == store && sp.selRaw == *raw {
		return sp.sel
	}
	var host *herdr.Host
	hs := a.hds.reg.State()
	for i := range hs.Hosts {
		if hs.Hosts[i].ID == hostID {
			host = &hs.Hosts[i]
		}
	}
	snap := state.Snapshot
	sel := &hdcSel{
		HostID:  hostID,
		Backend: a.hdg().chatOf(store.Backend),
		Pane:    herdr.ChatPaneOf(snap, *raw),
		Store:   store,
		Raw:     *raw,
	}
	if host != nil {
		sel.HostName, sel.Remote = hdsHostName(host), host.Remote
	}
	for _, sib := range snap.PanesOf(raw.TabID) {
		sel.Siblings = append(sel.Siblings, herdr.ChatPaneOf(snap, sib))
	}
	sp.sel, sp.selSeq, sp.selStore, sp.selRaw = sel, state.Seq, store, *raw
	return sel
}

// hdcSplitLeaf is a chat beside the routed one: Alma's secondary pane
// frame (a slim row with the title and a close), then the chat.
func (a *App) hdcSplitLeaf(c *ui.Context, p *theme.Palette, id, cur string) {
	sp := a.hdcSplitPaneOf(id)
	sel := a.hdcSplitSel(sp, id)
	leaf := ui.Column(c).Fill().MinHeight(0)
	defer leaf.Children(func() { a.hdcSplitDropZone(c, p, leaf, id, cur) })
	leaf.Children(func() {
		ui.Row(c.Key("hdc-split-head")).Height(29.25).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 6.5, 0, 9.75).Children(func() {
			title := ""
			if sel != nil {
				if agent := hdcPaneAgent(sel.Pane); hdsHasAgentMark(agent) {
					hdsAgentMark(c.Key("hdc-split-agent-mark"), p, agent, true, false)
				}
				title = sel.Pane.ConversationTitle()
			}
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).
				Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
			label := i18n.T("chat.splitPane.close", "Close split")
			x := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}
			if x.build(c.Key("hdc-split-close"), p, luX, label).Clicked() {
				a.hdcSplitClose(id)
			}
		})
		ui.Column(c.Key("hdc-split-body")).Grow(1).MinWidth(0).MinHeight(0).FillWidth().Children(func() {
			if sel != nil && sel.Backend != nil {
				a.hdcSplitBody(c, p, sp, sel)
			}
		})
	})
}

// hdcSplitBody builds the pane's chat (or its terminal, for a pane with no
// chat) with its own state standing in for the routed one's.
func (a *App) hdcSplitBody(c *ui.Context, p *theme.Palette, sp *hdcSplitPane, sel *hdcSel) {
	main := a.hdcSt()
	if sp.st == nil {
		sp.st = &hdcState{panes: map[string]*hdcPaneSt{}, drafts: main.drafts}
	}
	st := sp.st
	key := sel.HostID + ":" + sel.Pane.ID
	if st.key != key || st.store == nil || st.store.Backend != sel.Backend {
		if st.store != nil {
			st.store.Stop()
			main.ux57Keep(st.store)
		}
		st.key = key
		st.store = main.ux57Take(sel.Backend, sel.Pane.ID)
		st.store.OnChange = func() { a.update(func() {}) }
		st.store.Start()
	}
	ps := st.pane(sel)
	// Read while it is in view, as the routed chat is.
	if seen := sel.Pane.ID + "\x00" + sel.Pane.AgentStatus; ps.seen != seen {
		ps.seen = seen
		a.hdsMarkSeen(sel.HostID, sel.Pane.ID)
	}
	var restart *hdcRestart
	if sel.Store != nil {
		if r, ok := sel.Store.State().Restarts[sel.Pane.ID]; ok {
			if !sp.restartOK || sp.restart.Restart != r {
				sp.restart, sp.restartOK = hdcRestart{r}, true
			}
			restart = &sp.restart
		}
	}

	hdcStatesMu.Lock()
	prev := hdcStates[a]
	hdcStates[a] = st
	hdcStatesMu.Unlock()
	g := a.hdg()
	prevOver := g.over
	g.over = sel
	defer func() {
		g.over = prevOver
		hdcStatesMu.Lock()
		hdcStates[a] = prev
		hdcStatesMu.Unlock()
	}()

	chatCapable := sel.Pane.OpensAsChat() || restart.Running()
	if hdcPaneEffectiveMode(sel, ps, chatCapable) == "chat" {
		a.hdcChatView(c.Key("hdc-chat-"+sel.Pane.ID), p, st, ps, restart)
	} else {
		a.hdtScreen(c.Key("hdc-screen-"+sel.Pane.ID), p, a.hdtPaneOf(sel))
	}
}

// hdsSplitMenuItems are a row's Open on the right / Open below, as Alma's
// thread rows have them, or Close split for a chat already beside the one
// on screen; then a separator.
func (a *App) hdsSplitMenuItems(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, open bool) {
	if m.split == "" || sel.Host == nil {
		return
	}
	host, pane := sel.Host.ID, m.split
	s := &a.hds
	if a.hdcSplitShown(host, pane) {
		if sbMenuItem(c, p, "split-close", cvsiUngroup, p.Foreground, i18n.T("chat.splitPane.close", "Close split"), p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			a.hdcSplitClose(hdcSplitID(host, pane))
		}
		menuSeparator(c, p)
		return
	}
	shown := false
	for _, it := range []struct {
		side, key, label string
		icon             *ui.SVG
	}{
		{"right", "split-right", i18n.T("chat.splitPane.openRight", "Open on the right"), cvsiColumns2},
		{"bottom", "split-bottom", i18n.T("chat.splitPane.openBottom", "Open below"), cvsiRows2},
	} {
		if !a.hdcSplitCanOpen(host, pane, it.side) {
			continue
		}
		shown = true
		if sbMenuItem(c, p, it.key, it.icon, p.Foreground, it.label, p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			a.hdcOpenSplit(host, pane, it.side)
		}
	}
	if shown {
		menuSeparator(c, p)
	}
}
