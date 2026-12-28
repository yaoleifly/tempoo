package app

// The herdr pieces joined: H1's selection (hdsSelected) feeds H2's chat pane
// (hdcSel) and H3's screen views (hdtPane); H2's restarts go through H1's
// store; the remote-screen route renders H3's RemoteScreen.

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcSel is what the chat pane needs of the selection: the pane, the other
// panes of its tab (the sibling numbers), the host's backend, and whether
// the host is another computer.
type hdcSel struct {
	HostID   string
	HostName string
	Remote   bool
	Backend  *herdr.ChatBackend
	Pane     herdr.ChatPane
	Siblings []herdr.ChatPane
	// Store is the host's store, nil for a fixture without one; restarts go
	// through it. Raw is the pane as the store has it.
	Store *herdr.Store
	Raw   herdr.Pane
	// Machine: the other machine (`hc machine`) the pane's workspace runs
	// on, "" for the host's own. Its files are there, not on the host: a
	// path that also exists here is another folder (Discord: yuan2514).
	Machine string
}

// hdcTestSelect, set only by e2e tests, stands in for the sidebar's
// selection with a fixture.
var hdcTestSelect func(a *App) *hdcSel

// hdGlue is one App's adapters, kept so their pointers stay put across
// frames (the chat and the screen key their state on them).
type hdGlue struct {
	sel      *hdcSel
	selKey   string
	selSeq   uint64
	selStore *herdr.Store
	selRaw   herdr.Pane
	selHost  herdr.Host

	chat     map[*herdr.Backend]*herdr.ChatBackend
	backends map[*herdr.ChatBackend]*herdr.Backend
	panes    map[string]*hdtPane
	lastPane map[string]string // per host: the pane shown last

	restart   hdcRestart
	restartOK bool

	// The pane read last (hdc_seen.go), and whether it was built this frame.
	seenHost, seenPane string
	seenBuilt          bool

	// over is a split pane's selection while that pane builds (hdc_split.go).
	over *hdcSel
}

var (
	hdGlueMu sync.Mutex
	hdGlues  = map[*App]*hdGlue{}
)

func (a *App) hdg() *hdGlue {
	hdGlueMu.Lock()
	defer hdGlueMu.Unlock()
	g := hdGlues[a]
	if g == nil {
		g = &hdGlue{chat: map[*herdr.Backend]*herdr.ChatBackend{}, backends: map[*herdr.ChatBackend]*herdr.Backend{},
			panes: map[string]*hdtPane{}, lastPane: map[string]string{}}
		hdGlues[a] = g
	}
	return g
}

// hdcSelection is the pane the main area shows, as the chat sees it; nil
// when none.
func (a *App) hdcSelection() *hdcSel {
	if a.rc.dock { // ux34_side_home.go
		sel := a.rc.parent.hdcSelection()
		if sel == nil || sel.HostID != a.rc.host || sel.Machine != "" {
			return nil
		}
		return sel
	}
	if g := a.hdg(); g.over != nil {
		return g.over
	}
	if hdcTestSelect != nil {
		return hdcTestSelect(a)
	}
	s := a.hdsSelected()
	if s.Store == nil || s.Pane == nil || s.Host == nil {
		return nil
	}
	g := a.hdg()
	key := s.Host.ID + "\x00" + s.Pane.ID
	if g.sel != nil && g.selKey == key && g.selSeq == s.State.Seq && g.selStore == s.Store && g.selRaw == *s.Pane &&
		g.selHost.Label == s.Host.Label && g.selHost.Remote == s.Host.Remote {
		return g.sel
	}
	cb := g.chatOf(s.Store.Backend)
	snap := s.State.Snapshot
	sel := &hdcSel{
		HostID:   s.Host.ID,
		HostName: hdsHostName(s.Host),
		Remote:   s.Host.Remote,
		Backend:  cb,
		Pane:     herdr.ChatPaneOf(snap, *s.Pane),
		Store:    s.Store,
		Raw:      *s.Pane,
	}
	if ws := snap.FindWorkspace(s.Pane.WorkspaceID); ws != nil {
		sel.Machine = ws.Machine
	}
	for _, sib := range snap.PanesOf(s.Pane.TabID) {
		sel.Siblings = append(sel.Siblings, herdr.ChatPaneOf(snap, sib))
	}
	g.sel, g.selKey, g.selSeq, g.selStore, g.selRaw, g.selHost = sel, key, s.State.Seq, s.Store, *s.Pane, *s.Host
	g.lastPane[s.Host.ID] = s.Pane.ID
	return sel
}

// chatOf is the chat's adapter of a host's backend, the same one each time.
func (g *hdGlue) chatOf(b *herdr.Backend) *herdr.ChatBackend {
	cb := g.chat[b]
	if cb == nil {
		cb = herdr.ChatBackendOf(b)
		g.chat[b] = cb
		g.backends[cb] = b
	}
	return cb
}

// hdtPaneOf is the selection as the screen views see it; the same pointer
// for the same host and pane.
func (a *App) hdtPaneOf(sel *hdcSel) *hdtPane {
	g := a.hdg()
	key := sel.HostID + "\x00" + sel.Pane.ID
	tp := g.panes[key]
	if tp == nil {
		tp = &hdtPane{}
		g.panes[key] = tp
	}
	var b *herdr.Backend
	if sel.Store != nil {
		b = sel.Store.Backend
	} else if sel.Backend != nil {
		// A fixture without a store: the screen reaches the same base.
		b = g.backends[sel.Backend]
		if b == nil {
			b = &herdr.Backend{HostID: sel.Backend.HostID, Base: sel.Backend.Base, HTTP: sel.Backend.HTTP}
			g.backends[sel.Backend] = b
		}
	}
	tp.HostID, tp.HostName, tp.ID, tp.Remote, tp.Backend = sel.HostID, sel.HostName, sel.Pane.ID, sel.Remote, b
	tp.Agent, tp.AgentStatus = sel.Pane.Agent, sel.Pane.AgentStatus
	tp.Scrollback = nil
	if sel.Store != nil && sel.Raw.Scrollback >= 0 {
		n := sel.Raw.Scrollback
		tp.Scrollback = &n
	}
	return tp
}

// hdtOpenRemoteScreen is the header's Monitor link: the computer's screen.
func (a *App) hdtOpenRemoteScreen(sel *hdcSel) {
	a.navigate(herdr.ScreenRoute(sel.HostID))
}

// hdsScreenOff is a computer's screen page after Disconnect: nothing is
// captured or sent until Connect.
func (a *App) hdsScreenOff(c *ui.Context, p *theme.Palette, name string, connect func()) {
	ui.Column(c).Fill().MinHeight(0).Children(func() {
		ui.Row(c).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 18, 0, 14).Children(func() {
			ui.Text(c, name).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
			ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
			ui.Text(c, i18n.T("herdr.remoteScreen.title", "Remote Screen")).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).
				TextColor(p.Foreground).MaxLines(1).MinWidth(0)
		})
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Icon(c, hdsIMonitor).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
			ui.Text(c, i18n.T("herdr.remoteScreen.disconnected", "Disconnected")).FontSize(14).FontWeight(500).TextColor(p.Foreground)
			b := ui.ButtonBase(c.Key("connect")).Height(28).Padding(0, 14).Radius(radiusMd).AlignItems(ui.Center).
				Background(p.Primary).Label(i18n.T("herdr.remoteScreen.connect", "Connect"))
			if b.Pressed() {
				b.TransformOrigin(.5, .5).Scale(.97, .97)
			}
			b.Children(func() {
				ui.Text(c, i18n.T("herdr.remoteScreen.connect", "Connect")).FontSize(12.5).FontWeight(500).TextColor(p.PrimaryForeground)
			})
			if b.Clicked() {
				connect()
			}
		})
	})
}

// hdsScreenPane is the selected computer's screen as the screen views
// take it: the page's, and full screen's (hdt_remote_full.go).
func (a *App) hdsScreenPane(sel hdsSel) *hdtPane {
	g := a.hdg()
	key := sel.Host.ID + "\x00screen"
	tp := g.panes[key]
	if tp == nil {
		tp = &hdtPane{}
		g.panes[key] = tp
	}
	tp.HostID, tp.HostName, tp.Remote, tp.Backend = sel.Host.ID, hdsHostName(sel.Host), sel.Host.Remote, sel.Store.Backend
	hostID := sel.Host.ID
	tp.Disconnect = func() {
		a.hdtCloseRemote(hostID)
		a.hds.screenOff = hostID
	}
	return tp
}

// hdsRemoteScreen is the /agents/<host>/screen page of a computer, this
// one included (RemoteScreen); back returns to where it was opened from.
func (a *App) hdsRemoteScreen(c *ui.Context, p *theme.Palette, sel hdsSel) {
	g := a.hdg()
	tp := a.hdsScreenPane(sel)
	hostID := sel.Host.ID
	if a.hds.screenOff == hostID {
		a.hdsScreenOff(c.Key("hds-remote-off-"+hostID), p, tp.HostName, func() { a.hds.screenOff = "" })
		return
	}
	a.hdtRemoteScreen(c.Key("hds-remote-"+hostID), p, tp, func() {
		a.hdtCloseRemote(hostID)
		if a.canGoBack() {
			a.goBack()
			return
		}
		if id := g.lastPane[hostID]; id != "" {
			a.hdsReplace(herdr.PaneRoute(hostID, id))
			return
		}
		a.hdsReplace("/agents")
	})
}

// ---- restarts: H1's store keeps them (Store.RestartAgent, State.Restarts) ----

// hdcRestart is a pane's restart; a nil one is none.
type hdcRestart struct{ herdr.Restart }

// Running is quitting or reopening; false for none.
func (r *hdcRestart) Running() bool { return r != nil && r.Restart.Running() }

const (
	hdcRestartQuitting  = herdr.RestartQuitting
	hdcRestartReopening = herdr.RestartReopening
	hdcRestartReady     = herdr.RestartReady
	hdcRestartDone      = herdr.RestartDone
	hdcRestartFailed    = herdr.RestartFailed
)

// hdcRestartOf is the pane's restart, or nil.
func (a *App) hdcRestartOf(sel *hdcSel) *hdcRestart {
	if sel.Store == nil {
		return nil
	}
	r, ok := sel.Store.State().Restarts[sel.Pane.ID]
	if !ok {
		return nil
	}
	g := a.hdg()
	if !g.restartOK || g.restart.Restart != r {
		g.restart, g.restartOK = hdcRestart{r}, true
	}
	return &g.restart
}

// hdcRestartAgent quits the agent and opens the same session again, then
// sends thenPrompt.
func (a *App) hdcRestartAgent(sel *hdcSel, thenPrompt string) {
	if sel.Store != nil {
		sel.Store.RestartAgent(sel.Raw, thenPrompt)
	}
}

func (a *App) hdcSetPermissionMode(sel *hdcSel, mode string) {
	if sel.Store != nil {
		sel.Store.SetPermissionMode(sel.Raw, mode)
	}
}

func (a *App) hdcDismissRestart(sel *hdcSel) {
	if sel.Store != nil {
		sel.Store.DismissRestart(sel.Pane.ID)
	}
}

func (a *App) hdcAnchorRestart(sel *hdcSel, afterItemID string) {
	if sel.Store != nil {
		sel.Store.AnchorRestart(sel.Pane.ID, afterItemID)
	}
}

// hdcIsRunningSubagent is isRunningSubagent.
func hdcIsRunningSubagent(it *herdr.ChatItem) bool {
	return it.Kind == herdr.KindTool && it.Tool != nil && !it.Tool.Done && (it.Tool.Name == "Agent" || it.Tool.Name == "Task")
}

func hdcLower(s string) string { return strings.ToLower(s) }
