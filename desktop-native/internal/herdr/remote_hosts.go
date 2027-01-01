package herdr

// RemoteHosts is electron/herdr-remote/index.ts: herdr on other computers,
// used from this desktop. Each remembered host gets one RemoteTunnel, and
// the stores reach a host through a loopback proxy of this app's own:
//
//	/api/herdr-remote/<token>/<host>/api/herdr/...       HTTP
//	/api/herdr-remote/<token>/<host>/ws/herdr...         WebSocket
//	/api/herdr-remote/<token>/<host>/api/health          whether it has a desktop
//	/api/herdr-remote/<token>/<host>/ws/screen           the Mac's screen
//	/api/herdr-remote/<token>/<host>/ws/chrome           a tab of its Chrome (Remote Browser)
//	/api/herdr-remote/<token>/<host>/screen              that screen as a web page
//	/api/herdr-remote/<token>/<host>/api/simulators      its simulators
//	/api/herdr-remote/<token>/<host>/ws/simulator/<id>   one simulator
//
// The token is made per launch and never leaves the process; only herdr's
// paths, the screen and the simulators are forwarded. Electron serves these
// from its API server; the native app's server is the Node sidecar, so the
// proxy listens on 127.0.0.1 here.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// RemotePrefix is HERDR_REMOTE_PREFIX.
const RemotePrefix = "/api/herdr-remote/"

// ChatPrefix reaches a remembered computer's whole Alma API (chat, its
// workspaces, files, artifacts…): the remote Chat drives that computer's
// Alma as this window drives its own. Same per-launch token as herdr's.
const ChatPrefix = "/api/alma-remote/"

const (
	rmtLogMax   = 512 * 1024
	rmtBodyMax  = 100 << 20
	rmtLanFile  = "herdr-remote-lan.json"
	rmtLogFile  = "herdr-remote.log"
	rmtInfoWait = 30 * time.Second
)

var (
	rmtIdleClose = 10 * time.Minute
	rmtSweep     = time.Minute
)

// RemoteHostsConfig is what the app supplies (configureHerdrRemote).
type RemoteHostsConfig struct {
	// Hosts lists the remembered computers and whether the keychain can
	// remember more.
	Hosts func() (canRemember bool, hosts []RemoteHost, err error)
	// Link is a remembered host's pairing link (without marking it opened).
	Link func(id string) (string, error)
	// Pairing parses a pairing link into its relay origin and code.
	Pairing func(link string) (relayOrigin, code string, ok bool)
	// DataDir holds herdr-remote-lan.json and logs/herdr-remote.log; ""
	// keeps both in memory / the console.
	DataDir string
	// Network and Probe default to the real ones (tests replace them).
	Network func() RemoteNetwork
	Probe   func(c RemoteLan, timeout time.Duration) string
	// Why says how each direct address failed (RemoteProbeDiagnose with
	// the real Probe; tests leave it nil).
	Why func(c RemoteLan, timeout time.Duration) RemoteProbeWhy
	// Proxy picks the relay socket's proxy (RemoteProxyFunc: the app's
	// network.proxy); nil keeps the environment's.
	Proxy func(*http.Request) (*url.URL, error)
	// TLS, when it returns non-nil, is the TLS config of the proxied relay
	// socket: the custom CA (network.caCertPath) on top of the system's
	// roots, as createProxyNodeAgent(proxy, ca) trusts it for the proxy's
	// TLS and the relay's.
	TLS func() *tls.Config
	// Routes are the roads left on (Settings → Network); nil keeps all.
	Routes func() RemoteRoutes
}

// RemoteHosts implements Remote over real tunnels.
type RemoteHosts struct {
	cfg   RemoteHostsConfig
	token string

	mu       sync.Mutex
	tunnels  map[string]*RemoteTunnel
	onStatus func(id string, st TunnelStatus)
	base     string
	ln       net.Listener
	srv      *http.Server
	stop     chan struct{}
	lanMu    sync.Mutex
	logMu    sync.Mutex
	// learning: DirectURL's lookups over the relay still going.
	learning sync.WaitGroup
}

// NewRemoteHosts returns the manager; the proxy starts on first use.
func NewRemoteHosts(cfg RemoteHostsConfig) *RemoteHosts {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	if cfg.Network == nil {
		cfg.Network = RemoteCurrentNetwork
	}
	if cfg.Probe == nil {
		cfg.Probe = RemoteFirstReachable
		if cfg.Why == nil {
			cfg.Why = RemoteProbeDiagnose
		}
	}
	return &RemoteHosts{cfg: cfg, token: rmtB64(b), tunnels: map[string]*RemoteTunnel{}}
}

// Reroute is Settings → Network's roads changing: each tunnel on a road
// just switched off redials over what is left.
func (m *RemoteHosts) Reroute() {
	m.mu.Lock()
	ts := make([]*RemoteTunnel, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		ts = append(ts, t)
	}
	m.mu.Unlock()
	for _, t := range ts {
		t.Reroute()
	}
}

// OnStatus routes every tunnel's status (the herdr-remote-status event);
// set it once, before the first Connect.
func (m *RemoteHosts) OnStatus(fn func(id string, st TunnelStatus)) {
	m.mu.Lock()
	m.onStatus = fn
	m.mu.Unlock()
}

// Info is herdr-remote-info.
func (m *RemoteHosts) Info() (string, bool, []RemoteHost, error) {
	if m.cfg.Hosts == nil {
		return m.token, false, nil, nil
	}
	can, hosts, err := m.cfg.Hosts()
	return m.token, can, hosts, err
}

// Status is herdr-remote-status.
func (m *RemoteHosts) Status(id string) (TunnelStatus, error) {
	m.mu.Lock()
	t := m.tunnels[id]
	m.mu.Unlock()
	if t == nil {
		return TunnelStatus{State: TunnelIdle}, nil
	}
	return t.Status(), nil
}

// Connect is herdr-remote-connect: dial now; the answer is in the status
// events.
func (m *RemoteHosts) Connect(id string) error {
	t, err := m.tunnelFor(id)
	if err != nil {
		return err
	}
	go func() { _ = t.Connect() }()
	return nil
}

// Reconnect is herdr-remote-reconnect: the host's tunnel starts over from
// nothing, as a relaunch would.
func (m *RemoteHosts) Reconnect(id string) error {
	m.mu.Lock()
	old := m.tunnels[id]
	delete(m.tunnels, id)
	m.mu.Unlock()
	if old != nil {
		m.writeLog(fmt.Sprintf("[herdr-remote %s] reconnect: starting the tunnel over (was %s)", rmtShort(id), old.Status().State))
		old.Close()
	}
	return m.Connect(id)
}

// Relink is a host added again: when its pairing link changed (it moved to
// another relay), the tunnel to the old address closes and one to the new
// address dials. Without it the host stayed on the old relay until Alma was
// restarted (Discord: ianjoyce_).
func (m *RemoteHosts) Relink(id string) error {
	if m.cfg.Link == nil {
		return nil
	}
	link, err := m.cfg.Link(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	t := m.tunnels[id]
	m.mu.Unlock()
	if t == nil || t.link == link {
		return nil
	}
	return m.Reconnect(id)
}

// Forget closes a forgotten host's tunnel.
func (m *RemoteHosts) Forget(id string) {
	m.mu.Lock()
	t := m.tunnels[id]
	delete(m.tunnels, id)
	m.mu.Unlock()
	if t != nil {
		t.Close()
	}
}

// Wake is herdrRemoteWake: the computer woke from sleep.
func (m *RemoteHosts) Wake() {
	m.mu.Lock()
	ts := make([]*RemoteTunnel, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		ts = append(ts, t)
	}
	m.mu.Unlock()
	for _, t := range ts {
		t.Wake()
	}
}

// Close stops the proxy and every tunnel.
func (m *RemoteHosts) Close() {
	m.mu.Lock()
	ts := m.tunnels
	m.tunnels = map[string]*RemoteTunnel{}
	srv, stop := m.srv, m.stop
	m.srv, m.stop, m.base = nil, nil, ""
	m.mu.Unlock()
	for _, t := range ts {
		t.Close()
	}
	if stop != nil {
		close(stop)
	}
	if srv != nil {
		_ = srv.Close()
	}
}

// RemoteHostInfo is what a pairing link's computer says it is.
type RemoteHostInfo struct {
	Host string
}

// Check is the first half of herdr-remote-add: prove the link reaches an
// Alma with herdr before it is kept.
func (m *RemoteHosts) Check(ctx context.Context, link string) (RemoteHostInfo, error) {
	t, err := m.makeTunnel(link, "new")
	if err != nil {
		return RemoteHostInfo{}, err
	}
	defer t.Close()
	ctx, cancel := context.WithTimeout(ctx, rmtInfoWait)
	defer cancel()
	res, err := t.Fetch(ctx, "GET", "/api/herdr/info", nil, nil)
	if err != nil {
		return RemoteHostInfo{}, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var info struct {
		Online any `json:"online"`
		Host   any `json:"host"`
	}
	_ = json.Unmarshal(body, &info)
	if _, ok := info.Online.(bool); res.Status < 200 || res.Status > 299 || !ok {
		return RemoteHostInfo{}, errors.New("That computer’s Alma is too old for agents. Update it first.")
	}
	host, _ := info.Host.(string)
	return RemoteHostInfo{Host: host}, nil
}

func rmtShort(id string) string {
	if len(id) > 6 {
		return id[:6]
	}
	return id
}

func (m *RemoteHosts) tunnelFor(id string) (*RemoteTunnel, error) {
	m.mu.Lock()
	if t := m.tunnels[id]; t != nil {
		m.mu.Unlock()
		return t, nil
	}
	m.mu.Unlock()
	if m.cfg.Link == nil {
		return nil, errors.New("Remote herdr is not available")
	}
	link, err := m.cfg.Link(id)
	if err != nil {
		return nil, err
	}
	t, err := m.makeTunnel(link, rmtShort(id))
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if have := m.tunnels[id]; have != nil {
		m.mu.Unlock()
		return have, nil
	}
	m.tunnels[id] = t
	m.mu.Unlock()
	// A tunnel replaced by Reconnect no longer speaks for the host.
	t.OnStatus(func(st TunnelStatus) {
		m.mu.Lock()
		mine := m.tunnels[id] == t
		fn := m.onStatus
		m.mu.Unlock()
		if mine && fn != nil {
			fn(id, st)
		}
	})
	m.startSweeper()
	return t, nil
}

// NetTunnelPath is server-go's nettunnel.Path: a TCP connection out of
// the host, which the in-app browser of a remote chat browses through.
const NetTunnelPath = "/ws/net-tunnel"

// OpenNetSocket opens the host's /ws/net-tunnel?to=addr over the computer
// id's tunnel, dialling it first when needed. The tunnel counts it as open
// until it closes, so a page loading never finds the tunnel idled away.
func (m *RemoteHosts) OpenNetSocket(id, addr string, h RemoteSocketHandlers) (*RemoteSocket, error) {
	t, err := m.tunnelFor(id)
	if err != nil {
		return nil, err
	}
	t.touch(1)
	var once sync.Once
	done := func() { once.Do(func() { t.touch(-1) }) }
	onClose := h.OnClose
	h.OnClose = func(code int, reason string) {
		done()
		if onClose != nil {
			onClose(code, reason)
		}
	}
	s, err := t.OpenWebSocket(NetTunnelPath+"?to="+url.QueryEscape(addr), h)
	if err != nil {
		done()
		return nil, err
	}
	return s, nil
}

func (m *RemoteHosts) makeTunnel(link, label string) (*RemoteTunnel, error) {
	var origin, code string
	ok := false
	if m.cfg.Pairing != nil {
		origin, code, ok = m.cfg.Pairing(link)
	}
	if !ok {
		return nil, errors.New("Not an end-to-end encrypted Alma pairing link.")
	}
	key := RemoteCandidateKey(code)
	var (
		cached *RemoteLan
		loaded bool
	)
	t := NewRemoteTunnel(RemoteTunnelDeps{
		MakeClient: func(directURL string, timeout time.Duration, onState func(state, err string)) *RemoteClient {
			return m.newClient(origin, code, directURL, timeout, onState)
		},
		Probe:   m.cfg.Probe,
		Network: m.cfg.Network,
		LoadCandidates: func() *RemoteLan {
			m.lanMu.Lock()
			defer m.lanMu.Unlock()
			if !loaded {
				loaded = true
				cached = RemoteParseLan(m.readLan()[key])
			}
			return cached
		},
		SaveCandidates: func(c *RemoteLan) {
			m.lanMu.Lock()
			defer m.lanMu.Unlock()
			a, _ := json.Marshal(c)
			b, _ := json.Marshal(cached)
			loaded = true
			if string(a) == string(b) {
				return
			}
			cached = c
			all := m.readLan()
			if c != nil {
				all[key] = a
			} else {
				delete(all, key)
			}
			m.writeLan(all)
		},
		Log:    func(msg string) { m.writeLog("[herdr-remote " + label + "] " + msg) },
		Routes: m.cfg.Routes,
		Why:    m.cfg.Why,
	})
	t.candKey = key
	t.link = link
	return t, nil
}

// newClient is one encrypted tunnel to the pairing's host. The relay goes
// out like every other request (proxies from the environment); the LAN
// road never does.
func (m *RemoteHosts) newClient(origin, code, directURL string, timeout time.Duration, onState func(state, err string)) *RemoteClient {
	var hc *http.Client
	if directURL != "" {
		hc = &http.Client{Transport: &http.Transport{Proxy: nil}}
	}
	if directURL == "" && m.cfg.Proxy != nil {
		// getProxyNodeAgent: the app's proxy setting (remote_proxy.go).
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = m.cfg.Proxy
		if m.cfg.TLS != nil {
			if c := m.cfg.TLS(); c != nil {
				tr.TLSClientConfig = c
			}
		}
		hc = &http.Client{Transport: tr}
	}
	opt := RemoteClientOptions{ServerURL: origin, Code: code, DirectURL: directURL, ConnectTimeout: timeout, OnState: onState, HTTPClient: hc}
	if directURL == "" {
		opt.HelloTimeout = rmtHostHello
	}
	return NewRemoteClient(opt)
}

// lanLearn is how long DirectURL's background lookup of a host's LAN
// candidates may take over the relay; a var so tests can shorten it.
var lanLearn = 20 * time.Second

// DirectURL is the direct tunnel socket (ws://host:port/__alma_e2e__) of
// the pairing's host that answers from this network now, or "" when the
// relay is the road. It is for the project handoff window, which dials the
// same encrypted tunnel the sidebar's herdr host does, and takes the roads
// that tunnel takes (Discord: jym): the LAN hosts, then the host's tailnet
// addresses, as Settings → Network leaves them on. A tailnet road the
// sidebar's tunnel found slower than the relay on this network is left out
// while the relay is on; with the relay off, every direct road is tried on
// any network. The candidates are the ones that tunnel remembered; when
// there are none, or none answers, they are learned over the relay in the
// background, so the next window goes direct.
func (m *RemoteHosts) DirectURL(origin, code string) string {
	u, _ := m.DirectRoad(origin, code)
	return u
}

// DirectRoad is DirectURL, with an error when there is no road at all: no
// direct address answers and the relay is switched off in Settings →
// Network. The window then says so instead of going through the relay
// anyway, slowly, against the setting (Discord: jym).
func (m *RemoteHosts) DirectRoad(origin, code string) (string, error) {
	if code == "" {
		return "", nil
	}
	var r RemoteRoutes
	if m.cfg.Routes != nil {
		r = m.cfg.Routes()
	}
	if r.NoDirect() {
		return "", nil
	}
	nw := m.cfg.Network()
	if !nw.Local && !r.NoRelay {
		return "", nil
	}
	key := RemoteCandidateKey(code)
	m.lanMu.Lock()
	cands := RemoteParseLan(m.readLan()[key])
	m.lanMu.Unlock()
	denied := false
	if cands != nil {
		probe := r.allow(*cands)
		if !r.NoRelay && m.tailnetSlow(key, nw.Key) {
			probe.Tailnet = nil
		}
		if len(probe.Hosts) > 0 || len(probe.Tailnet) > 0 {
			if host := m.cfg.Probe(probe, rmtLanProbe); host != "" {
				road := "LAN"
				if rmtIsTailnet(*cands, host) {
					road = "tailnet"
				}
				m.writeLog("[handoff] direct via " + road + " " + host + ":" + strconv.Itoa(cands.Port))
				return RemoteLanURL(host, cands.Port), nil
			}
			denied = m.explainHandoff(probe, r.NoRelay)
		}
		if r.NoRelay {
			m.writeLog("[handoff] none (no direct address answers, the relay is switched off)")
		} else {
			m.writeLog("[handoff] relay (no direct address answers)")
		}
	}
	if r.NoRelay {
		if denied {
			return "", errors.New(RemoteLocalNetworkError)
		}
		return "", errors.New(RemoteRelayOffError)
	}
	m.learning.Add(1)
	go func() {
		defer m.learning.Done()
		m.learnLan(origin, code, key)
	}()
	return "", nil
}

// explainHandoff logs how each direct address failed (cfg.Why), waiting
// for it when the relay is off; true when macOS's Local Network privacy is
// the cause.
func (m *RemoteHosts) explainHandoff(probe RemoteLan, wait bool) bool {
	if m.cfg.Why == nil {
		return false
	}
	run := func() bool {
		w := m.cfg.Why(probe, rmtLanProbe)
		line := "[handoff] direct checks: " + w.String()
		if w.LocalNetworkDenied {
			line += " (macOS Local Network privacy is keeping Alma off the LAN)"
		}
		m.writeLog(line)
		return w.LocalNetworkDenied
	}
	if wait {
		return run()
	}
	m.learning.Add(1)
	go func() {
		defer m.learning.Done()
		run()
	}()
	return false
}

// tailnetSlow: a herdr tunnel to the pairing's host found its tailnet road
// slower than the relay on this network a moment ago.
func (m *RemoteHosts) tailnetSlow(candKey, netKey string) bool {
	m.mu.Lock()
	ts := make([]*RemoteTunnel, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		if t.candKey == candKey {
			ts = append(ts, t)
		}
	}
	m.mu.Unlock()
	for _, t := range ts {
		t.mu.Lock()
		at, ok := t.tailnetSlow[netKey]
		t.mu.Unlock()
		if ok && time.Since(at) < rmtTailnetSlowMemory {
			return true
		}
	}
	return false
}

// learnLan is GET /__alma_lan__ over the relay, kept where the herdr
// tunnels keep theirs.
func (m *RemoteHosts) learnLan(origin, code, key string) {
	ctx, cancel := context.WithTimeout(context.Background(), lanLearn)
	defer cancel()
	c := m.newClient(origin, code, "", lanLearn, nil)
	defer c.Close()
	if c.Connect(ctx) != nil {
		return
	}
	res, err := c.Fetch(ctx, "GET", "/__alma_lan__", nil, nil)
	if err != nil {
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.Status != 200 {
		return
	}
	lan := RemoteParseLan(body)
	if lan == nil {
		return
	}
	a, _ := json.Marshal(lan)
	m.lanMu.Lock()
	defer m.lanMu.Unlock()
	all := m.readLan()
	all[key] = a
	m.writeLan(all)
}

func (m *RemoteHosts) readLan() map[string]json.RawMessage {
	all := map[string]json.RawMessage{}
	if m.cfg.DataDir == "" {
		return all
	}
	if b, err := os.ReadFile(filepath.Join(m.cfg.DataDir, rmtLanFile)); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	if all == nil {
		all = map[string]json.RawMessage{}
	}
	return all
}

func (m *RemoteHosts) writeLan(all map[string]json.RawMessage) {
	if m.cfg.DataDir == "" {
		return
	}
	b, _ := json.Marshal(all)
	_ = os.MkdirAll(m.cfg.DataDir, 0o755)
	// Only this run remembers when it fails.
	_ = os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), b, 0o600)
}

// writeLog keeps the tunnels' story in logs/herdr-remote.log as well as
// the console: a host stuck on "Connecting…" is diagnosed after the fact.
func (m *RemoteHosts) writeLog(line string) {
	fmt.Fprintln(os.Stderr, line)
	if m.cfg.DataDir == "" {
		return
	}
	m.logMu.Lock()
	defer m.logMu.Unlock()
	dir := filepath.Join(m.cfg.DataDir, "logs")
	file := filepath.Join(dir, rmtLogFile)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	if st, err := os.Stat(file); err == nil && st.Size() > rmtLogMax {
		_ = os.Rename(file, file+".1")
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), line)
}

func (m *RemoteHosts) startSweeper() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop != nil {
		return
	}
	stop := make(chan struct{})
	m.stop = stop
	go func() {
		tick := time.NewTicker(rmtSweep)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				m.mu.Lock()
				var idle []*RemoteTunnel
				for id, t := range m.tunnels {
					if d, open := t.Idle(); open == 0 && d > rmtIdleClose {
						idle = append(idle, t)
						delete(m.tunnels, id)
					}
				}
				m.mu.Unlock()
				for _, t := range idle {
					t.Close()
				}
			}
		}
	}()
}

// ---- The loopback proxy ----

// Base is the proxy's origin (http://127.0.0.1:port), started on first
// use; the stores of remembered hosts are built on it.
func (m *RemoteHosts) Base() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.base != "" {
		return m.base
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "http://127.0.0.1:0"
	}
	m.ln = ln
	m.srv = &http.Server{Handler: m, ReadHeaderTimeout: 30 * time.Second}
	go func(srv *http.Server) { _ = srv.Serve(ln) }(m.srv)
	m.base = "http://" + ln.Addr().String()
	return m.base
}

var (
	// The remote Chat: any of the host's own API and sockets, not the
	// remote tunnels of that host (no hopping on to a third computer).
	rmtChatAllowRE = lazyre.New(`^/(api|ws)/[A-Za-z0-9]`)
	rmtChatDenyRE  = lazyre.New(`^/api/(herdr-remote|alma-remote)(/|$)`)
	rmtPathRE      = lazyre.New(`^([A-Za-z0-9_-]+)/([a-f0-9]{16})(/.*)$`)
	rmtAllowRE     = []*lazyre.Regexp{
		lazyre.New(`^/api/herdr/[^/]`),
		lazyre.New(`^/ws/herdr(/[a-z]+)?$`),
		lazyre.New(`^/ws/screen$`),
		lazyre.New(`^/api/health$`),
		lazyre.New(`^/ws/chrome$`),
		lazyre.New(`^/api/simulators(/([A-Fa-f0-9-]{36}|android:[A-Za-z0-9._-]{1,128})/(boot|shutdown))?$`),
		lazyre.New(`^/ws/simulator/([A-Fa-f0-9-]{36}|android:[A-Za-z0-9._-]{1,128})$`),
	}
)

// ParsePath is parseRemotePath: `<token>/<host><rest>` after the prefix,
// rest one of herdr's own paths.
func (m *RemoteHosts) ParsePath(pathAndQuery string) (host, rest string, ok bool) {
	chat := strings.HasPrefix(pathAndQuery, ChatPrefix)
	if !chat && !strings.HasPrefix(pathAndQuery, RemotePrefix) {
		return "", "", false
	}
	prefix := RemotePrefix
	if chat {
		prefix = ChatPrefix
	}
	g := rmtPathRE.FindStringSubmatch(pathAndQuery[len(prefix):])
	if g == nil || subtle.ConstantTimeCompare([]byte(g[1]), []byte(m.token)) != 1 {
		return "", "", false
	}
	rest = g[3]
	pathname, _, _ := strings.Cut(rest, "?")
	// Decoded and normalised the way the host's router will see it.
	decoded, err := url.PathUnescape(pathname)
	if err != nil || strings.Contains(decoded, "..") || strings.Contains(decoded, `\`) {
		return "", "", false
	}
	if chat {
		if rmtChatAllowRE.MatchString(decoded) && !rmtChatDenyRE.MatchString(decoded) {
			return g[2], rest, true
		}
		return "", "", false
	}
	for _, re := range rmtAllowRE {
		if re.MatchString(decoded) {
			return g[2], rest, true
		}
	}
	return "", "", false
}

var rmtHopHeaders = map[string]bool{
	"connection": true, "keep-alive": true, "transfer-encoding": true, "content-encoding": true, "content-length": true,
	"host": true, "upgrade": true, "origin": true, "referer": true, "cookie": true,
}

// rmtRespHopHeaders keeps Content-Length on tunneled responses (RemoteClient
// already deletes it whenever it decompresses gzip) so HEAD and 206 Partial
// Content video range responses carry their exact length to WKWebView/AVFoundation.
var rmtRespHopHeaders = map[string]bool{
	"connection": true, "keep-alive": true, "transfer-encoding": true, "content-encoding": true,
	"host": true, "upgrade": true, "origin": true, "referer": true, "cookie": true,
}

func rmtJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// screenPage is a remembered computer's screen in any browser on this one
// (Discord: Alex): the picture and the mouse and keyboard over the same
// /ws/screen the app's own view uses, beside it under the per-launch token,
// so an agent driving a browser here can drive that computer too.
//
//go:embed screen_page.html
var screenPage []byte

// ScreenPageURL is that page for host: display 0 the main one, window 0
// the whole screen.
func (m *RemoteHosts) ScreenPageURL(host string, display, window int) (string, error) {
	token, _, _, err := m.Info()
	if err != nil {
		return "", err
	}
	if token == "" || !rmtHostRE.MatchString(host) {
		return "", errors.New("no such computer")
	}
	u := m.Base() + RemotePrefix + token + "/" + host + "/screen"
	q := url.Values{}
	if display > 0 {
		q.Set("display", strconv.Itoa(display))
	}
	if window > 0 {
		q.Set("window", strconv.Itoa(window))
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u, nil
}

var rmtHostRE = lazyre.New(`^[a-f0-9]{16}$`)

// isScreenPage: path is `<prefix><token>/<host>/screen`, the token this
// launch's.
func (m *RemoteHosts) isScreenPage(path string) bool {
	if !strings.HasPrefix(path, RemotePrefix) {
		return false
	}
	g := rmtPathRE.FindStringSubmatch(path[len(RemotePrefix):])
	return g != nil && g[3] == "/screen" && subtle.ConstantTimeCompare([]byte(g[1]), []byte(m.token)) == 1
}

// fromThisComputer: the proxy listens on 127.0.0.1 only, and a request must
// say so itself too (Discord: Alex). A Host other than loopback is a page on
// another name rebinding to it or a reverse proxy publishing it, and a
// forwarding header means something relayed the request here from elsewhere;
// either way the screens, terminals and API behind the token stay on this
// computer, never reachable from the internet through a proxy.
func fromThisComputer(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(ip).IsLoopback() {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if !strings.EqualFold(host, "localhost") {
		if hip := net.ParseIP(host); hip == nil || !hip.IsLoopback() {
			return false
		}
	}
	for _, k := range rmtForwardHeaders {
		if r.Header.Get(k) != "" {
			return false
		}
	}
	return true
}

var rmtForwardHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Cf-Connecting-Ip", "True-Client-Ip", "Fastly-Client-Ip", "Via"}

func (m *RemoteHosts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !fromThisComputer(r) {
		rmtJSONError(w, http.StatusForbidden, "forbidden", "only this computer may use this address")
		return
	}
	full := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		full += "?" + r.URL.RawQuery
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		m.serveSocket(w, r, full)
		return
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && m.isScreenPage(r.URL.EscapedPath()) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		// The token is in the address: it goes to no one else.
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		if r.Method == http.MethodGet {
			_, _ = w.Write(screenPage)
		}
		return
	}
	host, rest, ok := m.ParsePath(full)
	if !ok {
		rmtJSONError(w, 404, "not_found", "unknown remote path")
		return
	}
	t, err := m.tunnelFor(host)
	if err != nil {
		rmtJSONError(w, 404, "unknown_host", err.Error())
		return
	}
	header := map[string]string{}
	for k, vs := range r.Header {
		if k = strings.ToLower(k); !rmtHopHeaders[k] && len(vs) > 0 {
			header[k] = strings.Join(vs, ", ")
		}
	}
	var body []byte
	if r.Method != "GET" && r.Method != "HEAD" {
		body, err = io.ReadAll(io.LimitReader(r.Body, rmtBodyMax+1))
		if err != nil || len(body) > rmtBodyMax {
			rmtJSONError(w, 413, "too_large", "request body too large")
			return
		}
	}
	res, err := t.Fetch(r.Context(), r.Method, rest, header, body)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		rmtJSONError(w, 502, "host_unreachable", err.Error())
		return
	}
	defer res.Body.Close()
	for k, v := range res.Header {
		if !rmtRespHopHeaders[strings.ToLower(k)] {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(res.Status)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// rmtForwardable is forwardableCode: close codes a server may send;
// anything else (1006 from a dropped tunnel) becomes 4000.
func rmtForwardable(code int) int {
	if code == 1000 || code == 1001 || code >= 1011 && code <= 1014 || code >= 3000 && code <= 4999 {
		return code
	}
	return 4000
}

func rmtReason(s string) string {
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

type rmtOut struct {
	text bool
	data []byte
}

// serveSocket is handleHerdrRemoteSocket: bridges a local socket onto the
// host's.
func (m *RemoteHosts) serveSocket(w http.ResponseWriter, r *http.Request, full string) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(256 << 20)
	host, rest, ok := m.ParsePath(full)
	if !ok {
		conn.Close(4404, "unknown remote path")
		return
	}
	t, err := m.tunnelFor(host)
	if err != nil {
		conn.Close(4404, "unknown host")
		return
	}
	t.touch(1)
	defer t.touch(-1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The host's messages go out on their own goroutine, so a slow window
	// never stalls the tunnel's reader.
	var (
		qmu    sync.Mutex
		queue  []rmtOut
		wake   = make(chan struct{}, 1)
		closed = make(chan [2]any, 1)
	)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	remote, err := t.OpenWebSocket(rest, RemoteSocketHandlers{
		OnMessage: func(text bool, data []byte) {
			qmu.Lock()
			queue = append(queue, rmtOut{text, data})
			qmu.Unlock()
			signal()
		},
		OnClose: func(code int, reason string) {
			select {
			case closed <- [2]any{code, reason}:
			default:
			}
			signal()
		},
	})
	if err != nil {
		conn.Close(4000, rmtReason(err.Error()))
		return
	}
	go func() {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				remote.Close(0, "")
				cancel()
				return
			}
			_ = remote.Send(typ == websocket.MessageText, data)
		}
	}()
	for {
		qmu.Lock()
		q := queue
		queue = nil
		qmu.Unlock()
		for _, o := range q {
			typ := websocket.MessageBinary
			if o.text {
				typ = websocket.MessageText
			}
			if conn.Write(ctx, typ, o.data) != nil {
				remote.Close(0, "")
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case c := <-closed:
			qmu.Lock()
			q := queue
			queue = nil
			qmu.Unlock()
			for _, o := range q {
				typ := websocket.MessageBinary
				if o.text {
					typ = websocket.MessageText
				}
				_ = conn.Write(ctx, typ, o.data)
			}
			conn.Close(websocket.StatusCode(rmtForwardable(c[0].(int))), rmtReason(c[1].(string)))
			return
		case <-wake:
		}
	}
}
