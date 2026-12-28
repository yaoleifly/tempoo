package app

// The remote Chat: this window drives the Alma Chat of a remembered
// computer the way it drives its own, as Herdr drives that computer's
// agents. Each remembered computer the user picks gets its own App, a
// "remote chat", whose client and /ws/threads socket go through the herdr
// tunnel's loopback proxy (herdr.ChatPrefix). Its threads, ledgers and
// caches are its own, so nothing of one computer's chat can leak into
// another's; the window shows the picked computer's App in place of this
// computer's on the Alma side, and the Herdr side stays this App's.
//
// What belongs to this computer stays with the local App: its Settings
// (the host's open from the remote chat, rc_settings.go), the menus and tray, global shortcuts, plugins, the in-app browser,
// updates, capture, analytics. A remote chat hands those to its parent
// (rcRoot).

import (
	"encoding/json"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// rcSelectedKey is the computer the Alma side shows ("" or "local": this
// one), kept across launches.
const (
	rcSelectedKey  = "alma.chat.host"
	rcSyncHostPath = "general.syncSidebarHost"
)

// rcSyncHostOn reports whether switching computers on Alma or Herdr switches
// the other side to match (default on, #603; opt-out Discord: tangcuyu).
func (a *App) rcSyncHostOn() bool {
	return a.rcRoot().settingAt(rcSyncHostPath) != false
}

type rcState struct {
	// On a remote chat: its parent (this computer's App) and the
	// remembered computer it drives.
	parent *App
	host   string
	side   rcSideRoute // rc_side.go
	// dock: it only runs the side chats of that computer's agents, in
	// this window's dock (ux34_side_home.go). docks is the parent's, by
	// computer.
	dock      bool
	dockReady bool
	docks     map[string]*App

	// On this computer's App: the computer the Alma side shows ("" =
	// this one), and the remote chats made so far.
	sel     string
	kids    map[string]*App
	loaded  bool
	menu    bool
	pres    presence
	forChat bool // the Add computer dialog was opened from the Alma side

	// pending is the computer picked whose chat is still loading: the
	// window keeps the one it shows until that chat has its threads (or
	// rcPendingMax passes), so a first pick never flashes an empty chat.
	pending   string
	pendingAt time.Time
	// stay: the pick came from the Herdr side (rcFollow), so committing
	// it keeps the window where it is rather than turning to the Alma side.
	stay bool
	// aligned: the two remembered picks (this one and Herdr's, kept apart
	// before one computer served both sides) were made one, once.
	aligned bool

	// On a remote chat: the host's own sidebar settings (rcHostUIKeys of
	// its settings.ui), read when its chat connects. Its sidebar reads
	// and saves these, not this computer's.
	ui map[string]any

	// On a remote chat: the reasoning effort its host's new chats start
	// at (rc_effort.go); "" until read, or from a host that keeps none.
	hostEffort string

	// On a remote chat: the host's whole settings, which its Settings
	// window edits (rc_settings.go); nil until read.
	settings map[string]any

	// On a remote chat: the host's chat.incognitoByDefault, which its new
	// chats start with (Discord: Alex: they followed this computer's);
	// nil until read.
	hostIncognito *bool

	// On a remote chat: the host's chat.selectionActions, the selection
	// pill's quick actions, which its Settings edits (Discord: jym: the
	// pill showed this computer's); hostSelKnown once read.
	hostSelActions []any
	hostSelKnown   bool

	// On a remote chat: the host's own Settings → General → Use (its
	// general.almaEnabled and general.herdrEnabled), which the sidebar's
	// tabs follow while the window shows that computer (hdsShownUse);
	// nil until read.
	hostUse *[2]bool
}

// rcHostUIKeys are the settings.ui keys a remote chat's sidebar keeps on
// its host: the project order, which sections are open and the
// workspaces (ux72UIKey). The rest of
// ui (the sidebar's width, panels) is the window's, this computer's.
var rcHostUIKeys = []string{"projectSidebarOrder", "projectThreadOrder", "projectThreadSort", "showLeadChildrenInUnread", "projectSidebarSections", "gtdSidebarSections", "sidebarSpaces"}

// rcHostUIKey reports whether k is one of rcHostUIKeys.
func rcHostUIKey(k string) bool { return slices.Contains(rcHostUIKeys, k) }

// rcPendingMax is how long a pick waits for its chat before it shows it
// anyway (still loading, or with its error).
const rcPendingMax = 4 * time.Second

// rcReady reports whether a remote chat has what its first frame shows.
func (a *App) rcReady() bool { return a.connected && a.threadsReady }

// rcRemote reports whether a is a remote chat.
func (a *App) rcRemote() bool { return a.rc.parent != nil }

// rcRoot is this computer's App: a itself, or a remote chat's parent.
func (a *App) rcRoot() *App {
	if a.rc.parent != nil {
		return a.rc.parent
	}
	return a
}

// rcFront is the App whose chat the window shows: the selected remote
// chat on the Alma side, else a.
func (a *App) rcFront() *App {
	r := a.rcRoot()
	if r.rc.sel == "" || r.hdsOn() {
		return r
	}
	if k := r.rcKid(r.rc.sel); k != nil {
		return k
	}
	return r
}

// rcHostID is the id of the computer a's chat is on (herdr.LocalHostID
// for this one).
func (a *App) rcHostID() string {
	if a.rc.parent != nil {
		return a.rc.host
	}
	return herdr.LocalHostID
}

// rcLoad reads the remembered pick, once, after the local backend is up.
func (a *App) rcLoad() {
	if a.rc.loaded || a.rc.parent != nil {
		return
	}
	a.rc.loaded = true
	var sel string
	artPrefGet(rcSelectedKey, &sel)
	if sel == herdr.LocalHostID {
		sel = ""
	}
	a.rc.sel = sel
}

// rcHosts is the computers the Alma side can show: the herdr registry's.
func (a *App) rcHosts() herdr.HostsState {
	r := a.rcRoot()
	if r.hds.reg == nil {
		return herdr.HostsState{}
	}
	return r.hds.reg.State()
}

// rcHost is the remembered computer id, nil when it is gone.
func (a *App) rcHost(id string) *herdr.Host {
	st := a.rcHosts()
	for i := range st.Hosts {
		if st.Hosts[i].ID == id {
			return &st.Hosts[i]
		}
	}
	return nil
}

// rcSelect shows the computer id's chat on the Alma side (LocalHostID or
// "" for this one).
func (a *App) rcSelect(id string) { a.rcPick(id, false) }

// rcFollow is a computer picked on the Herdr side: the window has one
// computer, so the Alma side turns to it too, without leaving Herdr —
// the computer and the side are picked apart (X: @Orz_C: picking Alma
// showed 这台 Mac and Herdr the mac-mini, each side with its own pick).
func (a *App) rcFollow(id string) {
	r := a.rcRoot()
	if r.rc.parent != nil || !r.rc.loaded || !r.rcSyncHostOn() {
		return
	}
	if id == herdr.LocalHostID {
		id = ""
	}
	if id == r.rc.sel && r.rc.pending == "" {
		return
	}
	if id == "" && r.gd1IsClientOnly() {
		return // no chat of its own here: Alma keeps the computer it shows
	}
	if id != "" && r.rcHost(id) == nil {
		return
	}
	r.rcPick(id, true)
}

func (a *App) rcPick(id string, stay bool) {
	r := a.rcRoot()
	if id == herdr.LocalHostID {
		id = ""
	}
	r.rc.menu = false
	r.rc.stay = stay
	if id == "" && r.gd1IsClientOnly() {
		// Client-only has no chat of its own: this computer's is Run
		// Alma locally (gd1_launch.go), as the Hosts menu offers.
		go r.gd1RunLocally()
		return
	}
	if id == "" || id == r.rc.sel {
		r.rc.pending = ""
		r.rcCommit(id)
		return
	}
	k := r.rcKid(id)
	if k == nil {
		return
	}
	if k.rcReady() {
		r.rc.pending = ""
		r.rcCommit(id)
		return
	}
	r.rc.pending, r.rc.pendingAt = id, time.Now()
	time.AfterFunc(rcPendingMax, func() { r.update(func() {}) }) // rcSync's timeout check
	if r.win != nil {
		r.win.Invalidate()
	}
}

// rcPreload starts the chats of the computers that are reachable, so a
// pick from the menu usually finds its chat loaded.
func (a *App) rcPreload() {
	r := a.rcRoot()
	for _, h := range r.rcHosts().Hosts {
		if h.Remote && h.Status != nil && h.Status.State == herdr.TunnelReady {
			r.rcKid(h.ID)
		}
	}
}

// rcCommit shows the computer id's chat ("" = this one's).
func (a *App) rcCommit(id string) {
	r := a.rcRoot()
	r.rc.sel = id
	if id == "" {
		artPrefSet(rcSelectedKey, herdr.LocalHostID)
	} else {
		artPrefSet(rcSelectedKey, id)
	}
	// One computer for the window: Herdr shows the one Alma does (unless opted out).
	if r.rcSyncHostOn() {
		hid := id
		if hid == "" {
			hid = herdr.LocalHostID
		}
		if reg := r.hds.reg; reg != nil && reg.State().Selected != hid {
			if h := hdsRouteHost(r.hds.lastAgents); h != "" && h != hid {
				r.hds.lastAgents = "" // the other computer's pane
			}
			reg.Select(hid)
		}
	}
	if r.hdsOn() && !r.rc.stay {
		r.navigate(r.hdsSidePath(false))
	}
	r.rc.stay = false
	if r.win != nil {
		r.win.Invalidate()
	}
}

// rcKid is the remote chat of the remembered computer id, made (and
// connected) the first time; nil when id is not remembered.
func (a *App) rcKid(id string) *App {
	r := a.rcRoot()
	if k := r.rc.kids[id]; k != nil {
		return k
	}
	reg := r.hds.reg
	if reg == nil { // client-only has no local server, only the registry
		return nil
	}
	st := reg.State()
	if !st.Ready {
		// The remembered list is not read yet: keep the pick, show this
		// computer until it is.
		return nil
	}
	if r.rcHost(id) == nil || id == herdr.LocalHostID {
		return nil
	}
	token, _, _, err := hdmRemote().Info()
	if err != nil || token == "" {
		log.Printf("remote chat %s: %v", id, err)
		return nil
	}
	k := r.rcMake(id)
	if r.rc.kids == nil {
		r.rc.kids = map[string]*App{}
	}
	r.rc.kids[id] = k
	k.rcConnect(hdmRemote().Base() + herdr.ChatPrefix + token + "/" + id)
	return k
}

// rcMake is a new App for the computer id in r's window, not connected yet.
func (r *App) rcMake(id string) *App {
	k := New()
	k.rc.parent = r
	k.rc.host = id
	k.win = r.win
	k.post = r.post
	k.themeSetting = r.themeSetting
	k.settingsTree = r.settingsTree
	k.launchTree, k.launchTC, k.launchUI = r.launchTree, r.launchTC, r.launchUI
	k.sidebarMode = r.sidebarMode
	k.sidebarShown = r.sidebarShown
	k.sidebarWidth = r.sidebarWidth
	k.sb.width = r.sb.width
	return k
}

// rcForget drops the remote chat of a forgotten computer.
func (a *App) rcForget(id string) {
	r := a.rcRoot()
	r.lgForgetHost(id)
	if k := r.rc.kids[id]; k != nil {
		delete(r.rc.kids, id)
		if k.sw.win != nil {
			k.sw.win.Close() // its Settings were that computer's
		}
		k.Close()
	}
	if d := r.rc.docks[id]; d != nil {
		delete(r.rc.docks, id)
		d.Close()
	}
	delete(r.ux34S().homes, id)
	if r.rc.sel == id {
		r.rc.sel = ""
		artPrefSet(rcSelectedKey, herdr.LocalHostID)
	}
	if r.rc.pending == id {
		r.rc.pending = ""
	}
}

// rcSync drops remote chats whose computer was forgotten, and follows
// the parent's window-wide UI state (theme, the settings the chat reads,
// the sidebar).
func (a *App) rcSync() {
	if a.rc.parent != nil {
		p := a.rc.parent
		a.themeSetting = p.themeSetting
		a.settingsTree = p.settingsTree
		a.launchTree, a.launchTC, a.launchUI = p.launchTree, p.launchTC, p.launchUI
		a.sidebarMode = p.sidebarMode
		// One window, one sidebar width: Alma on another computer and
		// herdr on this one share it, so switching sides doesn't jump
		// (pseudoyu: each side kept its own width and the chat overlapped).
		if !a.sb.resizing && p.sb.width > 0 { // 0: this computer's sidebar not laid out yet
			a.sb.width, a.sb.widthSaved = p.sb.width, p.sb.widthSaved
			a.sidebarWidth = p.sidebarWidth
		}
		return
	}
	if id := a.rc.pending; id != "" {
		if k := a.rc.kids[id]; k == nil {
			a.rc.pending = ""
		} else if k.rcReady() || time.Since(a.rc.pendingAt) >= rcPendingMax {
			a.rc.pending = ""
			a.rcCommit(id)
		}
	}
	if !a.rc.aligned && a.rc.loaded && a.rc.pending == "" && (a.settingsTree != nil || a.client == nil || a.gd1IsClientOnly() || a.settingsLoadErr != "") {
		if st := a.rcHosts(); st.Ready {
			a.rc.aligned = true
			a.rcAlign(st)
		}
	}
	if len(a.rc.kids) == 0 && len(a.rc.docks) == 0 && a.rc.sel == "" {
		return
	}
	st := a.rcHosts()
	if !st.Ready {
		return
	}
	for id := range a.rc.kids {
		if a.rcHost(id) == nil {
			a.rcForget(id)
		}
	}
	for id := range a.rc.docks {
		if a.rcHost(id) == nil {
			a.rcForget(id)
		}
	}
	if a.rc.sel != "" && a.rcHost(a.rc.sel) == nil {
		a.rc.sel = ""
	}
}

// rcAlign makes the remembered picks of the two sides one computer: the
// side on screen keeps its own, the other turns to it.
func (a *App) rcAlign(st herdr.HostsState) {
	if !a.rcSyncHostOn() {
		return
	}
	alma := a.rc.sel
	if alma == "" {
		alma = herdr.LocalHostID
	}
	if st.Selected == "" || st.Selected == alma {
		return
	}
	if a.hdsOn() {
		a.rcFollow(st.Selected)
		return
	}
	if alma != herdr.LocalHostID && a.rcHost(alma) == nil {
		return // gone: rcSync falls back to this computer
	}
	if h := hdsRouteHost(a.hds.lastAgents); h != "" && h != alma {
		a.hds.lastAgents = ""
	}
	a.hds.reg.Select(alma)
}

// rcConnect is Connect for a remote chat: only the chat's own sync, the
// host's models and its chat settings; this computer's services stay
// with the parent.
func (a *App) rcConnect(base string) {
	client := api.NewClient(base)
	client.Remote = true
	sock := &api.Socket{URL: client.WSURL("/ws/threads")}
	sock.OnEvent = a.onSocketEvent
	sock.OnConnect = func() {
		a.update(func() {
			a.connected = true
			if a.rc.dock {
				a.ux34DockConnected() // ux34_side_home.go
				return
			}
			a.refreshAll()
			a.lgOnConnected()
			a.rcRoot().updRestoreStep()
			if a.sw.win != nil || a.sw.opening {
				go a.rcLoadSettings() // its Settings opened before the computer answered
			}
			a.rcAboutOnReconnect()
		})
		go a.loadModels(client)
		go a.rcLoadChatSettings(client)
	}
	sock.OnClose = func(error) { a.update(func() { a.connected = false; a.genSnapSeen = false }) }
	a.client = client
	a.socket = sock
	go sock.Run(a.ctx)
	rcSyncSocketsStart(a, client)
}

// rcSyncSocketsStart opens the host's /ws/providers and /ws/settings for a
// remote chat: a provider or model changed on that computer reaches this
// window's model list, and its default and favorite models follow its
// settings. The picker had kept what it read on connect until Alma
// restarted (Discord: jym).
func rcSyncSocketsStart(a *App, client *api.Client) {
	prov := &api.Socket{URL: client.WSURL("/ws/providers")}
	prov.OnEvent = func(ev api.Event) {
		if rcProviderEvent(ev.Type) {
			go a.loadModels(client)
		}
	}
	go prov.Run(a.ctx)
	set := &api.Socket{URL: client.WSURL("/ws/settings")}
	set.OnEvent = func(ev api.Event) {
		if ev.Type == "settings_updated" {
			go a.rcLoadChatSettings(client)
		}
	}
	go set.Run(a.ctx)
}

// rcProviderEvent is whether a /ws/providers event changes the model list.
func rcProviderEvent(t string) bool {
	switch t {
	case "provider_created", "provider_updated", "provider_deleted":
		return true
	}
	return false
}

// rcLoadChatSettings reads what of the host's settings is about its
// chat: the default and favorite models and the tool model are the
// host's (its providers); the rest of the window's settings are this
// computer's.
func (a *App) rcLoadChatSettings(c *api.Client) {
	s, err := c.Settings(a.ctx)
	if err != nil {
		log.Printf("remote chat settings: %v", err)
		return
	}
	var chat struct {
		DefaultModel       string `json:"defaultModel"`
		IncognitoByDefault any    `json:"incognitoByDefault"`
		SelectionActions   []any  `json:"selectionActions"`
	}
	var fav []string
	var hostUI, hostGeneral map[string]any
	_ = json.Unmarshal(s["chat"], &chat)
	_ = json.Unmarshal(s["favoriteModels"], &fav)
	_ = json.Unmarshal(s["ui"], &hostUI)
	_ = json.Unmarshal(s["general"], &hostGeneral)
	a.update(func() {
		use := hdsUseOf(hostGeneral["almaEnabled"], hostGeneral["herdrEnabled"])
		a.rc.hostUse = &use
		a.defaultModel = chat.DefaultModel
		a.favoriteModel = fav
		a.rcTakeHostIncognito(chat.IncognitoByDefault)
		a.rc.hostSelActions, a.rc.hostSelKnown = chat.SelectionActions, true
		a.rcApplyHostUI(hostUI)
		a.rcTakeHostEffort(hostUI)
	})
	go func() {
		tm, tmErr := c.ToolModel(a.ctx)
		if tmErr != nil {
			return
		}
		a.update(func() {
			if a.client != nil && a.client != c {
				return
			}
			a.toolModel, a.toolModelKnown = tm, true
		})
	}()
}

// rcTakeHostIncognito keeps the host's chat.incognitoByDefault for the
// remote chat's home (syncIncognitoDefault).
func (a *App) rcTakeHostIncognito(v any) {
	b := truthy(v)
	a.rc.hostIncognito = &b
}

// rcApplyHostUI takes the host's sidebar settings out of its settings.ui
// (the project order, the open and closed sections) for a remote chat's
// sidebar.
func (a *App) rcApplyHostUI(hostUI map[string]any) {
	u := map[string]any{}
	for _, k := range rcHostUIKeys {
		if v, ok := hostUI[k]; ok {
			u[k] = v
		}
	}
	a.rc.ui = u
	a.sbApplySettings(map[string]any{"ui": u})
	a.sb.proj.rev++
	a.sb.gtdRev++
}

// rcHostName is the name of the computer a's chat is on.
func (a *App) rcHostName() string {
	if a.rc.parent == nil {
		return hdsHostName(nil)
	}
	if h := a.rcHost(a.rc.host); h != nil {
		return hdsHostName(h)
	}
	return ""
}

// rcHostBar is the Alma side's computer: it names the one the chat is on
// and switches it. Shown wherever the Alma/Herdr toggle is, as Herdr's
// head shows its computer, so adding the first other computer is found
// here too (starryard: it was only under Herdr's "This computer"). It
// sits above the toggle, as Herdr's: the computer is the outer choice,
// the side shown on it the inner one (Discord: Alex). top is the room
// over it (the project sidebar's shorter strip).
func (a *App) rcHostBar(c *ui.Context, p *theme.Palette, top float32) {
	r := a.rcRoot()
	if r.hds.reg == nil {
		return
	}
	st := a.rcHosts()
	front := a.rcFront()
	// Tempoo: keep the sidebar quiet on single-Mac setups by hiding the
	// host switcher until a second/remote computer is configured or active.
	hasRemote := false
	for _, h := range st.Hosts {
		if h.Remote {
			hasRemote = true
			break
		}
	}
	if !hasRemote && front.rc.parent == nil && r.rc.pending == "" && !r.rc.menu {
		return
	}
	var cur *herdr.Host
	if front.rc.parent != nil {
		cur = front.rcHost(front.rc.host)
	}
	ui.Row(c.Key("rc-head")).Shrink(0).Height(28).Margin(top, 8, 4, 8).Gap(2).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("rc-host")).Height(28).MinWidth(0).Shrink(1).Gap(4).Radius(6).Padding(0, 8).AlignItems(ui.Center).
			Label(hdsHostName(cur))
		if look := hdsLookOf(cur); look != nil && look.text != "" {
			szTitleTip(c, p, b, look.text)
		}
		if b.Hovered() || r.rc.menu {
			b.Background(rowHover(p))
		}
		b.Transition(colorFade(hoverDuration))
		b.Children(func() {
			hdsHeadRouteIcon(c, p, cur)
			// Herdr's head's look (hdsHeader): the same row on both sides.
			ui.Text(c, hdsHostName(cur)).FontSize(w3Num(mgText, 13.5)).FontWeight(int(w3Num(500, 600))).LineHeight(18.9 / 13.5).TextColor(p.Foreground).
				MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…")
			if r.rc.pending != "" {
				g5Spinner(c, 12, p.Foreground.Alpha(0.45)).Shrink(0)
			} else {
				ui.Icon(c, hdsIChevronDown).Size(w3Num(11, 12), w3Num(11, 12)).Shrink(0).TextColor(hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45)))
			}
		})
		if b.Clicked() {
			r.rc.menu = !r.rc.menu
			if r.rc.menu {
				r.rcPreload()
				r.hdsLoadMachines(r.hdsLocal())
			}
		}
		a.rcHostMenu(c, p, b, st)
		r.hdmManage(c, p, "rc", st.Hosts, r.rcSelect)
		var store *herdr.Store
		if cur != nil {
			store, _ = r.hdsWatch(cur.ID)
		}
		if a.remoteDesktopKey(c, cur, store) {
			r.rc.menu = false
		}
	})
}

// rcHostMenu lists this computer and the remembered ones; a pick shows
// that computer's chat.
func (a *App) rcHostMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, st herdr.HostsState) {
	r := a.rcRoot()
	hdsPopover(c, p, anchor, &r.rc.menu, &r.rc.pres, 208, false, func() {
		hdsSection(c, p, i18n.T("herdr.host.computers", "Computers"), 4.875)
		var away []string
		remote := false
		sel := r.rc.sel
		if sel == "" {
			sel = herdr.LocalHostID
		}
		for i := range st.Hosts {
			h := st.Hosts[i]
			if h.Remote {
				remote = true
				if h.Status != nil && h.Status.State != herdr.TunnelReady && h.Status.State != herdr.TunnelIdle {
					away = append(away, h.ID)
				}
			}
			b := ui.ButtonBase(c.Key("rc-host-"+h.ID)).FillWidth().MinHeight(26).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
				Label(hdsHostName(&h))
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				dot := ui.Box(c).Size(4.875, 4.875).Shrink(0).Radius(4)
				if h.ID == r.rc.pending {
					g5PaintBgPulse(dot, p.Foreground, 1) // its chat is loading
				} else if h.ID == sel && r.rc.pending == "" {
					dot.Background(p.Foreground)
				}
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, hdsHostName(&h)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					hdsRouteLine(c, p, &h)
				})
				if n := r.rcUnread(h.ID); n > 0 {
					ui.Text(c, strconv.Itoa(n)).Padding(0, 4.875).Radius(5).Background(p.Muted).FontSize(11).FontWeight(500).
						FontFeatures("tnum").TextColor(p.Foreground).NoWrap()
				}
			})
			if b.Clicked() && r.rc.menu {
				r.updRestoreUserNav()
				r.rcSelect(h.ID)
			}
		}
		hdsPopSep(c, p)
		if len(away) > 0 && hdsPopItem(c, p, "rc-reconnect", hdsIRefreshCw, i18n.T("herdr.host.reconnect", "Reconnect"), p.Foreground, false).Clicked() && r.rc.menu {
			r.rc.menu = false
			for _, id := range away {
				r.hds.reg.Reconnect(id)
			}
		}
		if hdsPopItem(c, p, "rc-add", hdsIPlus, i18n.T("herdr.host.add", "Add computer…"), p.Foreground, false).Clicked() && r.rc.menu {
			r.rc.menu = false
			r.rc.forChat = true
			r.hdmOpenAdd()
		}
		if (remote || len(r.hdsMachinesOf(r.hdsLocal())) > 0) && hdsPopItem(c, p, "rc-manage", hdsISettings2, i18n.T("herdr.host.manage", "Manage computers…"), p.Foreground, false).Clicked() && r.rc.menu {
			r.rc.menu = false
			r.hds.hdm.managing, r.hds.hdm.manageFrom = true, "rc"
		}
	})
}

// rcUnread is the unread chats on the computer id (only computers whose
// chat was opened know theirs).
func (a *App) rcUnread(id string) int {
	r := a.rcRoot()
	if id == herdr.LocalHostID {
		return r.hdsAlmaUnread()
	}
	if k := r.rc.kids[id]; k != nil {
		return k.hdsAlmaUnread()
	}
	return 0
}

// rcView draws the window for a when its chat is not the one shown: the
// front remote chat builds the Alma side.
func (a *App) rcView(c *ui.Context) bool {
	if a.rc.parent != nil {
		return false
	}
	a.rcLoad()
	a.rcSync()
	f := a.rcFront()
	if f == a {
		return false
	}
	f.rcSync()
	if a.hds.mergeStay && !a.hdsMergeHeld() {
		a.hds.mergeStay = false // hdsShortcuts' work: its own View does not run now
	}
	f.View(c)
	// This computer's window-wide work still runs every frame.
	a.menusSync()
	a.gb1Frame()
	a.hdSeenFrame()
	return true
}

// rcOverlays draws this computer's dialogs and boxes over the Alma side,
// whichever computer's chat shows: Add / Manage computers (herdr's
// sidebar draws them on its side), and a remote chat's parent's plugin
// and prompt-app boxes.
func (a *App) rcOverlays(c *ui.Context, p *theme.Palette) {
	if a.rcRemote() || webBuild {
		a.rcBrowseDialog(c, p) // rc_browse.go
	}
	r := a.rcRoot()
	if r.hds.reg != nil && !r.hdsSidebarOn() {
		r.hdmDialogs(c, p, r.hdsSelected())
	}
	if !r.hds.hdm.adding {
		r.rc.forChat = false
	}
	if r != a {
		r.qwPlOverlays(c, p)
		r.qwPaOverlays(c, p)
	}
}
