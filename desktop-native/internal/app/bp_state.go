package app

// The browser panel's state (preview/browserTabs.ts, PreviewContainer.tsx):
// the tabs of each workspace, their pins, and the mygo web view behind
// each tab. The tab helpers are ports of browserTabs.ts's pure functions.

import (
	"fmt"
	"log"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	bpNoWorkspace     = "__none__"
	bpPinsKey         = "alma:browser-pinned-tabs"
	bpMaxPins         = 16
	bpMaxBgAgentViews = 4 // MAX_BACKGROUND_AGENT_BROWSERS
	bpLoadWatchdog    = 30 * time.Second
)

// bpTab is a BrowserTab plus its native web view.
type bpTab struct {
	id      string
	url     string
	title   string
	canBack bool
	canFwd  bool
	loading bool
	origin  string // user | agent
	pinned  bool
	envID   string

	view     *mygo.WebView
	viewEnv  string // the env the view's session belongs to
	creating bool
	remote   string // the computer its pages load through (rc_net.go), "" = this one
	offs     []func()
	loadSeq  int
	loaded   string // the URL last handed to LoadURL
	failed   string // the URL whose load failed, while its error page shows (bp_loaderr.go)
	// failErr is why the last load failed, nil while one runs and once a
	// page is there: what goto answers (br_iab.go). committed is whether
	// that load's page is there, wholly or in part.
	failErr   *mygo.LoadError
	committed bool
	painted   bool      // a navigation of view committed: until then WebKit snapshots it solid white (bp_pip.go)
	netErr    string    // a remote chat's tab couldn't reach its computer (rc_net.go)
	seenAt    time.Time // a frame last showed view (bp_sleep.go)
	audible   bool      // the page plays sound (bp_sleep.go keeps it)
	slept     bool      // bp_sleep.go let its page go: the leaf, until it loads again
	gone      time.Time // its page's process last died (bpPageGone)
	dead      bool      // its view's process died twice in a row: kept, never reused
}

// bpWs is a WorkspaceBrowserState.
type bpWs struct {
	tabs     []*bpTab
	active   string
	agent    string
	seeded   bool       // pins merged in
	followed string     // the dev-server URL last followed
	closed   []bpClosed // ⌘⇧T reopens the newest (ux16_reopen.go)
	// host is the computer of a remote herdr pane's workspace: its pages,
	// localhost included, load through that computer (rc_net.go).
	host string
}

// bpPin is one persisted pinned tab.
type bpPin struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	EnvID string `json:"envId,omitempty"`
}

// bpEnv is a browser environment (settings.browser.environments).
type bpEnv struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// bpMenu is an open context menu (tab or plus button).
type bpMenu struct {
	tabID  string // "" = the plus button's menu
	x, y   float32
	sub    bool           // the environments submenu is open
	coyote subCoyoteState // safe-triangle coyote grace when gliding diagonally to submenu
}

type bpState struct {
	ws    map[string]*bpWs
	hosts map[string]string // bpWsKey → a remote herdr pane's computer (bpSetHost)

	addr        string
	addrTab     string // the tab whose URL the address bar shows
	addrURL     string // that URL, to follow changes while unfocused
	addrFocus   bool   // ask the input for focus next frame
	addrFocused bool

	// shown: the browser was built this frame (bp_view.go), so ⌘L may be
	// its address bar's rather than the composer's (ux15_keys.go).
	shown   bool
	pageHov bool // the pointer is on the page

	inspecting bool
	inspectSeq int
	inspectTab string

	focusMode     bool
	focusLoaded   bool // focusMode read from artFillPref
	fcExpanded    bool
	fcHidden      bool
	fcHeight      float32
	fcWasExpanded bool
	fcTurnID      string
	fcTurnAt      int64
	fcNear        bool

	sessions map[string]*mygo.Session

	menu     *bpMenu
	menuLast bpMenu
	menuPres presence

	cookieOpen   bool
	cookiePres   presence
	profiles     []api.BpProfile
	profMissing  []bpMissing // browsers here with nothing to import, and why
	profLoading  bool
	profLoaded   bool
	profScanning bool
	importing    string

	envDlg  bpEnvDialog
	envDel  *bpEnv
	envDelP presence

	dataClr      *bpEnv // the environment whose browsing data the confirm clears (bp_cleardata.go)
	dataClrP     presence
	dataClearing bool

	pip bpPipState

	sleep bpSleepState // bp_sleep.go

	nextID int
	seq    int
}

var (
	bpStatesMu sync.Mutex
	bpStates   = map[*App]*bpState{}
)

// bpS returns the browser panel's state, creating it on first use.
func (a *App) bpS() *bpState {
	a = a.artHost()
	bpStatesMu.Lock()
	defer bpStatesMu.Unlock()
	s := bpStates[a]
	if s == nil {
		s = &bpState{ws: map[string]*bpWs{}, sessions: map[string]*mygo.Session{}}
		bpStates[a] = s
	}
	return s
}

func bpWsKey(id string) string {
	if id == "" {
		return bpNoWorkspace
	}
	return id
}

// bpWorkspace is the tab strip of the dock's workspace, seeded with the
// pins and a blank tab.
func (a *App) bpWorkspace(wsID string) *bpWs {
	s := a.bpS()
	k := bpWsKey(wsID)
	w := s.ws[k]
	if w == nil {
		w = &bpWs{}
		s.ws[k] = w
	}
	w.host = s.hosts[k]
	if !w.seeded {
		w.seeded = true
		a.bpWithPins(w, k)
	}
	if len(w.tabs) == 0 {
		t := a.bpBlank("")
		w.tabs, w.active = []*bpTab{t}, t.id
	}
	if w.find(w.active) == nil {
		w.active = w.tabs[0].id
	}
	return w
}

func (a *App) bpBlank(envID string) *bpTab {
	s := a.bpS()
	s.nextID++
	return &bpTab{id: fmt.Sprintf("bt-%d", s.nextID), origin: "user", envID: envID}
}

func (w *bpWs) find(id string) *bpTab {
	for _, t := range w.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (w *bpWs) index(id string) int {
	for i, t := range w.tabs {
		if t.id == id {
			return i
		}
	}
	return -1
}

func (w *bpWs) activeTab() *bpTab { return w.find(w.active) }

// bpUserOwned is isUserOwnedTab.
func bpUserOwned(t *bpTab) bool { return t.url != "" && (t.origin != "agent" || t.pinned) }

// claim is claimTabForUser.
func (w *bpWs) claim(t *bpTab) {
	t.origin = "user"
	if w.agent == t.id {
		w.agent = ""
	}
}

// insertAfter puts t after the tab id (at the end when it is gone).
func (w *bpWs) insertAfter(id string, t *bpTab) {
	i := w.index(id)
	if i < 0 {
		w.tabs = append(w.tabs, t)
		return
	}
	w.tabs = append(w.tabs[:i+1], append([]*bpTab{t}, w.tabs[i+1:]...)...)
}

// bpOpenURL is openUrlInTabs: the active blank tab, any blank tab, or a
// new one, activated.
func (a *App) bpOpenURL(w *bpWs, u, origin string) *bpTab {
	var t *bpTab
	if at := w.activeTab(); at != nil && at.url == "" {
		t = at
	} else {
		for _, x := range w.tabs {
			if x.url == "" {
				t = x
				break
			}
		}
	}
	if t == nil {
		t = a.bpBlank("")
		if at := w.activeTab(); at != nil {
			t.envID = at.envID
		}
		w.tabs = append(w.tabs, t)
	}
	t.url, t.origin, t.title = u, origin, ""
	w.active = t.id
	return t
}

// bpOpenForAgent is openUrlForAgent: the blank active tab, any blank tab or
// a new one, in envID; the user's reading tab is left in front when userReading.
func (a *App) bpOpenForAgent(w *bpWs, u string, userReading bool, envID string) *bpTab {
	return a.x3OpenForAgent(w, u, userReading, envID) // x3_agent_tab.go: never the previous tab or its environment
}

// bpOpenPopup is openPopupFromTab: after the opener, inheriting its
// environment and origin.
func (a *App) bpOpenPopup(w *bpWs, opener *bpTab, u string, background bool) *bpTab {
	t := a.bpBlank("")
	t.url = u
	if opener != nil {
		t.envID, t.origin = opener.envID, opener.origin
		if opener.pinned {
			t.origin = "user"
		}
		w.insertAfter(opener.id, t)
	} else {
		w.tabs = append(w.tabs, t)
	}
	if !background {
		w.active = t.id
	}
	return t
}

// bpOpenInEnv is openTabInEnvironment: a blank tab changes its env in
// place, any other is copied into a new tab after it.
func (a *App) bpOpenInEnv(w *bpWs, src *bpTab, envID string) {
	if src.url == "" {
		if src.envID != envID {
			src.envID = envID
			a.bpDropView(src)
		}
		w.active = src.id
		return
	}
	t := a.bpBlank(envID)
	t.url, t.title = src.url, src.title
	w.insertAfter(src.id, t)
	w.active = t.id
}

// bpNewTabHere is the "+" button: a blank tab in the environment of the
// tab in front, so one who switched to an account stays in it.
func (a *App) bpNewTabHere(w *bpWs) {
	env := ""
	if t := w.activeTab(); t != nil {
		env = t.envID
	}
	a.bpNewTab(w, env)
}

// bpNewTab appends a blank tab (in envID) and focuses the address bar.
func (a *App) bpNewTab(w *bpWs, envID string) {
	t := a.bpBlank(envID)
	w.tabs = append(w.tabs, t)
	w.active = t.id
	a.bpS().addrFocus = true
}

// bpClose closes a tab: the active one moves to the next neighbour, else
// the previous one, and a strip left empty gets a fresh blank tab.
func (a *App) bpClose(w *bpWs, id string) {
	i := w.index(id)
	if i < 0 || w.tabs[i].pinned {
		return
	}
	t := w.tabs[i]
	w.remember(t)
	a.bpDropView(t)
	w.tabs = append(w.tabs[:i], w.tabs[i+1:]...)
	if w.agent == id {
		w.agent = ""
	}
	if len(w.tabs) == 0 {
		nt := a.bpBlank("") // closeTab's fresh tab is in the default environment
		w.tabs, w.active = []*bpTab{nt}, nt.id
		return
	}
	if w.active == id {
		if i < len(w.tabs) {
			w.active = w.tabs[i].id
		} else {
			w.active = w.tabs[i-1].id
		}
	}
}

// bpCloseEnvTabs is closeEnvironmentTabs (an environment was deleted).
func (a *App) bpCloseEnvTabs(envID string) {
	s := a.bpS()
	for _, w := range s.ws {
		for _, t := range append([]*bpTab(nil), w.tabs...) {
			if t.envID == envID {
				t.pinned = false
				a.bpClose(w, t.id)
			}
		}
		w.forgetEnv(envID)
	}
	a.w2ForgetEnv(envID) // w2_env.go: pins in every workspace, and the env's stored data
}

// ---- pins ----

func bpLoadPins() map[string][]bpPin {
	out := map[string][]bpPin{}
	artPrefGet(bpPinsKey, &out)
	return out
}

// bpWithPins is withPinnedTabs at seed time.
func (a *App) bpWithPins(w *bpWs, key string) {
	pins := bpLoadPins()[key]
	if len(pins) == 0 {
		return
	}
	var pinned []*bpTab
	for _, p := range pins {
		t := a.bpBlank(p.EnvID)
		t.url, t.title, t.pinned = p.URL, p.Title, true
		pinned = append(pinned, t)
	}
	if len(w.tabs) == 0 {
		blank := a.bpBlank("")
		w.tabs = append(pinned, blank)
		w.active = pinned[0].id
		return
	}
	w.tabs = append(pinned, w.tabs...)
}

// bpSavePins writes the workspace's pinned tabs.
func (a *App) bpSavePins(w *bpWs, wsID string) {
	pins := bpLoadPins()
	var list []bpPin
	seen := map[string]bool{}
	for _, t := range w.tabs {
		if !t.pinned || t.url == "" || seen[t.envID+"|"+t.url] || len(list) >= bpMaxPins {
			continue
		}
		seen[t.envID+"|"+t.url] = true
		list = append(list, bpPin{URL: t.url, Title: t.title, EnvID: t.envID})
	}
	pins[bpWsKey(wsID)] = list
	artPrefSet(bpPinsKey, pins)
}

// bpSetPinned is setTabPinned: pinning goes to the end of the pinned
// group, unpinning to the head of the rest.
func (a *App) bpSetPinned(w *bpWs, wsID string, t *bpTab, pinned bool) {
	if t.url == "" || t.pinned == pinned {
		return
	}
	i := w.index(t.id)
	w.tabs = append(w.tabs[:i], w.tabs[i+1:]...)
	t.pinned = pinned
	if pinned {
		w.claim(t)
	}
	n := 0
	for _, x := range w.tabs {
		if x.pinned {
			n++
		}
	}
	w.tabs = append(w.tabs[:n], append([]*bpTab{t}, w.tabs[n:]...)...)
	a.bpSavePins(w, wsID)
}

// bpTabLabel is tabLabel.
func bpTabLabel(t *bpTab, fallback string) string {
	if t.title != "" {
		return t.title
	}
	if t.url != "" {
		if u, err := url.Parse(t.url); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
		return t.url
	}
	return fallback
}

// bpAddress is the address bar's submit (PreviewContainer handleAddressSubmit):
// an address typed without a scheme gets http where a browser's address
// bar would, https otherwise (bpTypedHTTP).
func bpAddress(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "://") || strings.HasPrefix(t, "about:") {
		return t
	}
	if bpTypedHTTP(t) {
		return "http://" + t
	}
	return "https://" + t
}

// bpTypedHTTP reports whether an address typed without a scheme is
// reached over plain http, as a browser's address bar takes it: an IP
// address, a single-label name (localhost, an intranet or MagicDNS short
// name such as nas:5000), a .local or .localhost name, and any host with a
// port other than 443, which browsers never upgrade to https. A tailnet
// name typed bare (nas.tailnet.ts.net) stays https, as tailscale serve
// serves it.
func bpTypedHTTP(t string) bool {
	u, err := url.Parse("http://" + t)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost")
}

// ---- web views ----

// bpSetHost records that the workspace wsID is a remote herdr pane's on
// the computer host ("": this one's), so its tabs browse through it.
func (a *App) bpSetHost(wsID, host string) {
	s := a.bpS()
	k := bpWsKey(wsID)
	if s.hosts == nil {
		s.hosts = map[string]string{}
	}
	if host == "" {
		delete(s.hosts, k)
	} else {
		s.hosts[k] = host
	}
	if w := s.ws[k]; w != nil {
		w.host = host
	}
}

// bpHostName is the name of the computer w's pages load through.
func (a *App) bpHostName(w *bpWs) string {
	if a.rcRemote() || w.host == "" {
		return a.rcHostName()
	}
	if h := a.rcHost(w.host); h != nil {
		return hdsHostName(h)
	}
	if sel := a.hdcSelection(); sel != nil && sel.HostID == w.host && sel.HostName != "" {
		return sel.HostName
	}
	return w.host
}

// bpSessionKey is s.sessions' key of envID's session on the computer host
// ("": the chat's own); a remote pane's is apart, as its proxy is fixed.
func bpSessionKey(host, envID string) string {
	if host == "" {
		return envID
	}
	return "@" + host + "\x00" + envID
}

// bpSessionOn is envID's session for tabs of a workspace on host: a remote
// herdr pane's goes through that computer (rcNetSessionName), else
// bpSession.
func (a *App) bpSessionOn(host, envID string) *mygo.Session {
	if host == "" || a.rcRemote() {
		return a.bpSession(envID)
	}
	s := a.bpS()
	k := bpSessionKey(host, envID)
	if sess := s.sessions[k]; sess != nil {
		return sess
	}
	sess := mygo.NewSession(rcNetSessionName(host, envID))
	s.sessions[k] = sess
	return sess
}

// bpSession is the environment's persistent partition
// (persist:alma-browser / persist:alma-browser-env-<id>).
func (a *App) bpSession(envID string) *mygo.Session {
	s := a.bpS()
	if sess := s.sessions[envID]; sess != nil {
		return sess
	}
	name := "alma-browser"
	if envID != "" {
		name = "alma-browser-env-" + envID
	}
	if a.rcRemote() {
		name = rcNetSessionName(a.rc.host, envID) // rc_net.go: through that computer
	}
	sess := mygo.NewSession(name)
	s.sessions[envID] = sess
	return sess
}

// bpEnsureView creates the tab's web view off the frame (NewWebView waits
// on the main thread) and loads its URL.
func (a *App) bpEnsureView(w *bpWs, t *bpTab) {
	if t.url == "" || a.win == nil || !mygo.WebViewAvailable() {
		return
	}
	if t.view != nil && (t.viewEnv != t.envID || t.dead) {
		a.bpDropView(t)
	}
	if t.view != nil {
		if t.loaded != t.url {
			a.bpLoad(t, t.url)
		}
		return
	}
	if t.creating {
		return
	}
	t.creating, t.netErr, t.slept = true, "", false
	win, env, u := a.win, t.envID, t.url
	sess := a.bpSessionOn(w.host, env)
	remote := ""
	if a.rcRemote() {
		remote = a.rc.host
	} else if w.host != "" {
		remote = w.host // a remote herdr pane's workspace (bpSetHost)
	}
	t.remote = remote
	go func() {
		if remote != "" {
			// rc_net.go: a remote chat's pages load through its computer,
			// never from here; without that route the tab says why.
			if err := rcNetApply(sess, remote); err != nil {
				log.Printf("[browser] remote network proxy: %v", err)
				a.update(func() {
					t.creating, t.loading = false, false
					t.netErr = err.Error()
				})
				return
			}
		} else {
			x3SessionProxy(sess) // x3_webproxy.go: Settings → Network's proxy
		}
		opts := mygo.WebViewOptions{
			BackgroundColor: "#ffffff",
			Page: mygo.PageOptions{
				Session:              sess,
				Untrusted:            true,
				PictureInPicture:     true,
				SwipeNavigation:      true,
				BackgroundThrottling: mygo.ThrottlingOff,
				PreloadScript:        bzSelPreload, // bz_guestjs.go: the selection reporter
				// Inspect (the guest menu's) is a browser's: a page that
				// misbehaves can be looked into (Discord: soulz).
				DevTools: mygo.DevToolsEnabled,
			},
		}
		v, err := win.NewWebView(opts)
		if err != nil && runtime.GOOS == "linux" {
			// The session's store was refused (mygo's store_guard.go: an
			// earlier open aborted the app, alma-releases#548): the tab
			// browses in the default session rather than not at all.
			log.Printf("[browser] session %q: %v; using the default session", sess.Name(), err)
			opts.Page.Session = mygo.DefaultSession()
			v, err = win.NewWebView(opts)
		}
		a.update(func() {
			t.creating = false
			if err != nil || v == nil {
				t.loading = false
				t.failErr = bpViewErr(u, err) // bp_loaderr.go
				return
			}
			if w.find(t.id) == nil || t.envID != env {
				v.Destroy()
				return
			}
			t.view, t.viewEnv, t.painted, t.seenAt = v, env, false, time.Now()
			x3ProxyAuth(v.Page()) // x3_webproxy.go: setupProxyAuth
			a.bpWire(w, t)
			// An address typed while the view was being made (the phone's
			// new tab, a second Enter) is the one to load, not the first:
			// that left the page on the old address under the new one
			// (Discord: EC).
			if t.url != "" {
				u = t.url
			}
			a.bpLoad(t, u)
		})
	}()
}

func (a *App) bpLoad(t *bpTab, u string) {
	if t.view == nil {
		return
	}
	if f := rcLoopbackURL(t.remote, u); f != u { // rc_loopback.go: its localhost, not this one's
		if t.url == u {
			t.url = f
		}
		u = f
	}
	t.loaded, t.loading, t.failed = u, true, ""
	t.failErr, t.committed = nil, false
	t.loadSeq++
	seq := t.loadSeq
	v := t.view
	go func() {
		if err := v.Page().LoadURL(u); err != nil {
			a.update(func() {
				if t.view == v && t.loadSeq == seq {
					t.loading, t.failErr = false, bpViewErr(u, err)
				}
			})
		}
	}()
	time.AfterFunc(bpLoadWatchdog, func() {
		a.update(func() {
			if t.loadSeq == seq {
				t.loading = false
			}
		})
	})
}

// bpWire subscribes the tab to its page's events.
func (a *App) bpWire(w *bpWs, t *bpTab) {
	v := t.view
	pg := v.Page()
	refresh := func() {
		v := t.view
		if v == nil || v.IsDestroyed() {
			return
		}
		go func() {
			u, back, fwd := v.Page().URL(), v.Page().CanGoBack(), v.Page().CanGoForward()
			a.update(func() {
				if t.view != v {
					return
				}
				if u != "" && u != "about:blank" {
					t.url, t.loaded = u, u
					if t.origin != "agent" {
						bpHist.note(u, "", time.Now()) // bp_history.go
					}
				}
				t.canBack, t.canFwd = back, fwd
			})
		}()
	}
	t.offs = append(t.offs,
		pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			e.PreventDefault()
			title := e.Title
			a.update(func() {
				t.title = title
				if t.origin != "agent" {
					bpHist.title(t.url, title)
				}
			})
		}),
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			a.update(func() { t.loading = true })
		}),
		pg.OnDidNavigate(func(u string) {
			a.update(func() {
				if t.view == v {
					t.painted = true
				}
			})
			if u != "" && u != "about:blank" {
				a.update(func() { t.failed, t.committed = "", true })
			}
			refresh()
		}),
		pg.OnDidFinishLoad(func() {
			a.update(func() { t.loading = false; t.loadSeq++ })
			refresh()
		}),
		pg.OnDidFailLoad(func(e *mygo.LoadError) {
			a.update(func() {
				t.loading = false
				t.loadSeq++
				t.failErr = bpLoadFailure(runtime.GOOS, e, t.committed) // bp_loaderr.go
			})
			v := t.view
			go func() {
				committed := v.Page().URL()
				a.update(func() {
					if t.view == v {
						a.bpLoadFailed(t, e, committed) // bp_loaderr.go: say why
					}
				})
			}()
		}),
		pg.OnContextMenu(func(e *mygo.ContextMenuEvent) { a.bpGuestMenu(w, t, e) }),
		pg.OnRenderProcessGone(func(reason string) { // render-process-gone stops loading
			a.update(func() {
				t.loading = false
				if t.view == v {
					a.bpPageGone(t, reason, time.Now())
				}
			})
		}),
		pg.OnAudibleChanged(func(on bool) { // bp_sleep.go: a page playing sound stays
			a.update(func() {
				if t.view == v {
					t.audible = on
				}
			})
		}),
	)
	a.c4WireTab(w, t, refresh) // c4_browser.go: in-page navigation, downloads
	a.bpWireCert(t)            // bp_cert.go: a local server's self-signed certificate
	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		u := req.URL
		a.update(func() {
			if bpPopupURLOK(u) { // bp_a3.go: http, https and file only
				a.bpOpenPopup(w, t, u, req.Disposition == "background-tab")
			}
		})
		return nil
	})
}

// bpDropView destroys the tab's web view.
func (a *App) bpDropView(t *bpTab) {
	for _, off := range t.offs {
		off()
	}
	t.offs = nil
	if t.view != nil {
		v := t.view
		go v.Destroy()
	}
	t.view, t.loaded, t.loading, t.painted, t.audible, t.dead = nil, "", false, false, false, false
}

// bpNavigate sends the tab to u.
func (a *App) bpNavigate(w *bpWs, t *bpTab, u string) {
	if u == "" {
		return
	}
	t.url, t.title = u, ""
	t.failErr = nil
	if t.view != nil {
		a.bpLoad(t, u)
	}
	a.bpEnsureView(w, t)
}

// bpEval runs js in the tab's page off the frame.
func (a *App) bpEval(t *bpTab, js string, done func(any, error)) {
	a.bpEvalOn(t, js, a.update, done)
}

// bpEvalQuiet is bpEval for a poll: done redraws (redrawAll) only when the
// answer changed something shown.
func (a *App) bpEvalQuiet(t *bpTab, js string, done func(any, error)) {
	a.bpEvalOn(t, js, a.onUI, done)
}

func (a *App) bpEvalOn(t *bpTab, js string, on func(func()), done func(any, error)) {
	if t == nil || t.view == nil {
		done(nil, fmt.Errorf("no page"))
		return
	}
	v := t.view
	go func() {
		r, err := v.Page().Eval(js)
		on(func() { done(r, err) })
	}()
}

// bpPageGone: the page's process died (WebView2's browser or renderer
// exited, crashed or hung). The view it leaves shows nothing and never
// comes back, which only restarting Alma used to cure (Discord: Ray,
// Windows); now it goes as a sleeping tab's does, so showing the tab, or
// the tab already on screen, makes a new view and loads the page again.
// A page that dies again within bpGoneAgain keeps its dead view instead of
// looping; Refresh or a new address makes it a new one.
func (a *App) bpPageGone(t *bpTab, reason string, now time.Time) {
	again := !t.gone.IsZero() && now.Sub(t.gone) < bpGoneAgain
	t.gone = now
	log.Printf("[browser] page process gone (%s): %s", reason, map[bool]string{true: "kept, died again", false: "reloading"}[again])
	if again {
		t.dead = true // Refresh or a new address makes a new view (bpEnsureView)
		return
	}
	a.bpSleep(t)
}

const bpGoneAgain = 30 * time.Second
