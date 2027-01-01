package herdr

// RemoteTunnel is HostTunnel (electron/herdr-remote/tunnel.ts): one
// encrypted tunnel from this desktop to another computer's Alma. Straight
// to the host on the LAN when it is there and answers, else through the
// relay, and it keeps looking for the host nearby while on the relay. The
// same E2E handshake on either road, so the pairing code authenticates
// both.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RemoteLan is where the host's LAN-direct server listens, as GET
// /__alma_lan__ says (LanCandidates).
type RemoteLan struct {
	Port  int      `json:"port"`
	Hosts []string `json:"hosts"`
	// Tailnet: the host's Tailscale addresses, tried only when no Hosts
	// entry answers, so a computer away from home reaches it through the
	// tailnet with nothing to set up.
	Tailnet []string `json:"tailnet,omitempty"`
}

// RemoteParseLan is parseLanCandidates; nil when it is not one.
func RemoteParseLan(raw []byte) *RemoteLan {
	var v struct {
		Port    *float64 `json:"port"`
		Hosts   []any    `json:"hosts"`
		Tailnet []any    `json:"tailnet"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil || v.Port == nil || v.Hosts == nil {
		return nil
	}
	p := *v.Port
	if p != float64(int(p)) || p < 1 || p > 65535 {
		return nil
	}
	strs := func(in []any) []string {
		var out []string
		for _, h := range in {
			if s, ok := h.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	hosts := strs(v.Hosts)
	if len(hosts) == 0 {
		return nil
	}
	return &RemoteLan{Port: int(p), Hosts: hosts, Tailnet: strs(v.Tailnet)}
}

// RemoteLanURL is lanTunnelUrl.
func RemoteLanURL(host string, port int) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return "ws://" + host + ":" + strconv.Itoa(port) + "/__alma_e2e__"
}

// RemoteNetwork is this computer's network, as far as LAN-direct cares.
type RemoteNetwork struct {
	// Local: on a network where the host may be (a private IPv4 address,
	// or a tailnet one).
	Local bool
	// Key tells one network from another.
	Key string
}

// rmtTailnetIPv4: Tailscale's 100.64.0.0/10.
func rmtTailnetIPv4(ip net.IP) bool {
	ip = ip.To4()
	return ip != nil && ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127
}

func rmtPrivateIPv4(ip net.IP) bool {
	ip = ip.To4()
	return ip != nil && (ip[0] == 10 || ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31 || ip[0] == 192 && ip[1] == 168)
}

// rmtTailnetKept: both network keys hold the same tailnet address, so a
// link over the tailnet outlived the change.
func rmtTailnetKept(prev, next string) bool {
	tailnet := func(key string) map[string]bool {
		out := map[string]bool{}
		for _, part := range strings.Split(key, ",") {
			_, ip, ok := strings.Cut(part, "=")
			if a := net.ParseIP(ip); ok && a != nil && rmtTailnetIPv4(a) {
				out[part] = true
			}
		}
		return out
	}
	was, now := tailnet(prev), tailnet(next)
	for part := range was {
		if now[part] {
			return true
		}
	}
	return false
}

// RemoteCurrentNetwork is currentNetwork.
func RemoteCurrentNetwork() RemoteNetwork {
	ifs, _ := net.Interfaces()
	var addrs []rmtIfAddr
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := ifc.Addrs()
		for _, a := range as {
			if ipn, ok := a.(*net.IPNet); ok {
				addrs = append(addrs, rmtIfAddr{ifc.Name, ipn.IP})
			}
		}
	}
	return rmtNetworkOf(addrs)
}

// rmtIfAddr is one address on one of this computer's interfaces.
type rmtIfAddr struct {
	Name string
	IP   net.IP
}

// rmtNetworkOf is the network these addresses make: local when one is
// private or on a tailnet (a computer with only Tailscale beside a public
// or hotspot address still reaches its hosts through the tailnet).
func rmtNetworkOf(addrs []rmtIfAddr) RemoteNetwork {
	var parts []string
	local := false
	for _, a := range addrs {
		if a.IP.To4() == nil || a.IP.IsLoopback() {
			continue
		}
		parts = append(parts, a.Name+"="+a.IP.String())
		local = local || rmtPrivateIPv4(a.IP) || rmtTailnetIPv4(a.IP)
	}
	sort.Strings(parts)
	key := strings.Join(parts, ",")
	if key == "" {
		key = "offline"
	}
	return RemoteNetwork{Local: local, Key: key}
}

// RemoteFirstReachable is firstReachable: the first candidate that
// accepts a TCP connection within timeout, all tried at once — the LAN
// Hosts first, the Tailnet ones only when none of them answers (a proxy
// answers TCP for any address; mixed in, a 100.x could beat the LAN).
// The tailnet gets at least rmtTailnetProbe: a peer across the internet,
// or one whose Tailscale link is only now waking, can take longer than a
// LAN host to answer, and a miss sends the tunnel to the relay for
// rmtLanFailureMemory.
func RemoteFirstReachable(c RemoteLan, timeout time.Duration) string {
	if h := rmtFirstReachable(c.Hosts, c.Port, timeout); h != "" || len(c.Tailnet) == 0 {
		return h
	}
	return rmtFirstReachable(c.Tailnet, c.Port, max(timeout, rmtTailnetProbe))
}

// rmtProbeDial dials a probe; a var so tests can see each one's deadline.
var rmtProbeDial = (&net.Dialer{}).DialContext

func rmtFirstReachable(hosts []string, port int, timeout time.Duration) string {
	c := RemoteLan{Port: port, Hosts: hosts}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	found := make(chan string, len(c.Hosts))
	for _, h := range c.Hosts {
		go func(h string) {
			conn, err := rmtProbeDial(ctx, "tcp", net.JoinHostPort(h, strconv.Itoa(c.Port)))
			if err != nil {
				found <- ""
				return
			}
			conn.Close()
			found <- h
		}(h)
	}
	for range c.Hosts {
		select {
		case h := <-found:
			if h != "" {
				return h
			}
		case <-ctx.Done():
			return ""
		}
	}
	return ""
}

// RemoteCandidateKey is candidateKey: a host's remembered LAN candidates,
// never keyed 1:1 by the code.
func RemoteCandidateKey(code string) string {
	sum := sha256.Sum256([]byte("herdr-remote-lan:" + code))
	return hex.EncodeToString(sum[:])[:16]
}

// RemoteTunnelDeps are HostTunnelDeps.
type RemoteTunnelDeps struct {
	MakeClient     func(directURL string, timeout time.Duration, onState func(state, err string)) *RemoteClient
	Probe          func(c RemoteLan, timeout time.Duration) string
	Network        func() RemoteNetwork
	LoadCandidates func() *RemoteLan
	SaveCandidates func(c *RemoteLan)
	Log            func(msg string)
	// Routes are the roads the user left on (Settings → Network); nil
	// keeps all three.
	Routes func() RemoteRoutes
	// Why, when set, says how each direct address failed once none
	// answered (RemoteProbeDiagnose); the log carries it.
	Why func(c RemoteLan, timeout time.Duration) RemoteProbeWhy
}

// RemoteRoutes are the roads to a remote computer switched off in
// Settings → Network (Discord: pseudoyu): a direct LAN address, a tailnet
// one, the encrypted relay. With the relay off a direct road is always
// tried and kept, however slow, and never left for the relay.
type RemoteRoutes struct {
	NoLan, NoTailnet, NoRelay bool
}

// NoDirect: both direct roads are off.
func (r RemoteRoutes) NoDirect() bool { return r.NoLan && r.NoTailnet }

// allow drops the switched-off roads from the candidates.
func (r RemoteRoutes) allow(c RemoteLan) RemoteLan {
	if r.NoLan {
		c.Hosts = nil
	}
	if r.NoTailnet {
		c.Tailnet = nil
	}
	return c
}

// RemoteRelayOffError: no direct road answered and the relay is off.
const RemoteRelayOffError = "This computer isn't reachable directly, and the relay is turned off in Settings → Network."

// The tunnel's timings (tunnel.ts); vars so tests can shorten them.
var (
	rmtLanProbe         = 700 * time.Millisecond
	rmtTailnetProbe     = 2 * time.Second // once no LAN host answered
	rmtLanHandshake     = 3 * time.Second
	rmtRelayHandshake   = 20 * time.Second
	rmtRelayHedge       = 3500 * time.Millisecond
	rmtLanUpgrade       = 60 * time.Second
	rmtLanFailureMemory = 180 * time.Second
	rmtHeartbeat        = 20 * time.Second
	rmtHeartbeatTimeout = 15 * time.Second
	rmtWakeCheck        = 5 * time.Second
	rmtNetworkPoll      = 3 * time.Second
	rmtRouteSwitch      = 8 * time.Second
	rmtRelayRetry       = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second}
	rmtBusyWait         = time.Second
	rmtSettleWait       = time.Second
	// A tailnet road found slower than the relay is left out of the direct
	// checks on that network for this long.
	rmtTailnetSlowMemory = 300 * time.Second
	// A relay round trip older than this no longer speaks for the relay.
	rmtRelayRTTMaxAge = 900 * time.Second
	// On the tailnet road, when to time the relay against it.
	rmtRelayCheckFirst = 15 * time.Second
	rmtRelayCheck      = 300 * time.Second
	// Through the relay, how long the host gets to answer the handshake
	// once the relay has opened the socket (RemoteHostSilentError).
	rmtHostHello = 10 * time.Second
	// Delay before the single quick retry on RemoteHostSilentError, giving a
	// host mid-reconnect across a NAT blip or wake a chance to answer without
	// turning an offline host into an 80s hang.
	rmtSilentRetry = 1500 * time.Millisecond
	// With no recent relay round trip on this network, the relay is dialled
	// beside the tailnet road and the faster one is taken; once the tailnet
	// is up, the relay gets this much longer to answer.
	rmtRelayRaceWait = 3 * time.Second
	// On the tailnet road, a heartbeat (a few hundred bytes) answered this
	// late means the road can't keep up with what the tunnel carries.
	rmtTailnetLate = 5 * time.Second
	// A road left for a faster one keeps the requests already on it until
	// they finish, at most this long, and is then closed.
	rmtDrainMax  = 30 * time.Second
	rmtDrainPoll = 200 * time.Millisecond
)

// rmtSwitchBackMargin: the tailnet must be this much slower than the relay
// before the tunnel leaves it.
const rmtSwitchBackMargin = 1.3

// rmtPreferTailnet: LAN hosts always win over the relay, but a tailnet
// address is a road through the internet (often Tailscale's DERP, far from
// home) and is taken only when its round trip (the handshake's hello to
// hello, the measure the relay's dial gives too) is no slower than the
// relay's. An unmeasured relay (0) keeps the old behaviour: try direct.
func rmtPreferTailnet(tailnetRTT, relayRTT time.Duration) bool {
	return relayRTT <= 0 || tailnetRTT <= relayRTT
}

// rmtRelayClearlyFaster: on the tailnet, is the relay faster by more than
// the margin? Between the two thresholds the road stays as it is, so two
// close roads don't flap.
func rmtRelayClearlyFaster(directRTT, relayRTT time.Duration) bool {
	return float64(directRTT) > float64(relayRTT)*rmtSwitchBackMargin
}

// rmtIsTailnet: host came from the candidates' tailnet list.
func rmtIsTailnet(c RemoteLan, host string) bool {
	return slices.Contains(c.Tailnet, host) && !slices.Contains(c.Hosts, host)
}

// rmtIsTailscale: host is a Tailscale address or MagicDNS name. The
// candidates' tailnet list holds the computer's addresses on the user's
// other virtual networks too.
func rmtIsTailscale(host string) bool {
	if strings.HasSuffix(strings.TrimSuffix(strings.ToLower(host), "."), ".ts.net") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && rmtTailnetIPv4(ip)
}

type rmtRTTSample struct {
	rtt time.Duration
	at  time.Time
}

// RemoteRouteSwitchReason is ROUTE_SWITCH_REASON.
const RemoteRouteSwitchReason = "Switching connection route"

type rmtDialing struct {
	done chan struct{}
	err  error
}

// RemoteTunnel is one host's tunnel.
type RemoteTunnel struct {
	deps RemoteTunnelDeps
	// candKey is RemoteCandidateKey of the pairing (RemoteHosts.DirectURL
	// reads what this tunnel learned about its roads).
	candKey string
	// link is the pairing link it was made from (RemoteHosts.Relink).
	link string

	mu          sync.Mutex
	client      *RemoteClient
	route       Route
	dialing     *rmtDialing
	epoch       int
	status      TunnelStatus
	lanFailures map[string]time.Time
	relayRTTs   map[string]rmtRTTSample
	tailnetSlow map[string]time.Time
	// badHosts: network key + "\x00" + address → when its handshake failed
	// there though it answered TCP (noteBad).
	badHosts      map[string]time.Time
	onTailnet     bool
	onVPN         bool // onTailnet, by another virtual network than Tailscale
	directRTTs    []time.Duration
	timerStop     chan struct{}
	netStop       chan struct{}
	lastNetwork   *RemoteNetwork
	tryingDirect  bool
	switchingTill time.Time
	replaced      bool
	listeners     map[int]func(TunnelStatus)
	nlisten       int
	lastUsed      time.Time
	openSockets   int
	// lanDenied: the last direct checks found macOS keeping Alma off the
	// local network (RemoteProbeWhy.LocalNetworkDenied).
	lanDenied bool
}

// NewRemoteTunnel returns an idle tunnel.
func NewRemoteTunnel(deps RemoteTunnelDeps) *RemoteTunnel {
	return &RemoteTunnel{deps: deps, status: TunnelStatus{State: TunnelIdle}, lanFailures: map[string]time.Time{}, relayRTTs: map[string]rmtRTTSample{}, tailnetSlow: map[string]time.Time{}, badHosts: map[string]time.Time{}, listeners: map[int]func(TunnelStatus){}, lastUsed: time.Now()}
}

func (t *RemoteTunnel) routes() RemoteRoutes {
	if t.deps.Routes == nil {
		return RemoteRoutes{}
	}
	return t.deps.Routes()
}

// Reroute is the roads' setting changing: a tunnel on a road just switched
// off closes, and the next request dials again over what is left.
func (t *RemoteTunnel) Reroute() {
	r := t.routes()
	t.mu.Lock()
	c, route, tn := t.client, t.route, t.onTailnet
	t.mu.Unlock()
	if c == nil {
		return
	}
	off := (route == "relay" && r.NoRelay && !r.NoDirect()) ||
		(route == "direct" && tn && r.NoTailnet) ||
		(route == "direct" && !tn && r.NoLan)
	if off {
		t.log("route: " + string(route) + " switched off in Settings; redialling")
		c.Close()
	}
}

func (t *RemoteTunnel) log(msg string) {
	if t.deps.Log != nil {
		t.deps.Log(msg)
	}
}

// Status is the tunnel now.
func (t *RemoteTunnel) Status() TunnelStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.statusLocked()
}

func (t *RemoteTunnel) statusLocked() TunnelStatus {
	s := t.status
	s.Switching = time.Now().Before(t.switchingTill)
	return s
}

// OnStatus calls fn after every status change.
func (t *RemoteTunnel) OnStatus(fn func(TunnelStatus)) (off func()) {
	t.mu.Lock()
	k := t.nlisten
	t.nlisten++
	t.listeners[k] = fn
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		delete(t.listeners, k)
		t.mu.Unlock()
	}
}

func (t *RemoteTunnel) setStatus(state string, route Route, errMsg string, repair bool) {
	t.mu.Lock()
	tailnet := route == "direct" && t.onTailnet
	vpn := tailnet && t.onVPN
	if state != t.status.State || route != t.status.Route || tailnet != t.status.Tailnet {
		line := "status: " + state
		if route != "" {
			line += " (" + string(route)
			if vpn {
				line += ", vpn"
			} else if tailnet {
				line += ", tailnet"
			}
			line += ")"
		}
		if errMsg != "" {
			line += ": " + errMsg
		}
		defer t.log(line)
	}
	t.status = TunnelStatus{State: state, Route: route, Tailnet: tailnet, VPN: vpn, Error: errMsg, Repair: repair}
	s := t.statusLocked()
	fns := make([]func(TunnelStatus), 0, len(t.listeners))
	for _, fn := range t.listeners {
		fns = append(fns, fn)
	}
	t.mu.Unlock()
	for _, fn := range fns {
		fn(s)
	}
}

// Idle is how long nothing has used the tunnel, and its open sockets.
func (t *RemoteTunnel) Idle() (time.Duration, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return time.Since(t.lastUsed), t.openSockets
}

func (t *RemoteTunnel) touch(sockets int) {
	t.mu.Lock()
	t.lastUsed = time.Now()
	t.openSockets += sockets
	t.mu.Unlock()
}

// Fetch sends a request to the host, dialling first when needed.
func (t *RemoteTunnel) Fetch(ctx context.Context, method, path string, header map[string]string, body []byte) (*RemoteResponse, error) {
	t.touch(0)
	c, err := t.ready()
	if err != nil {
		return nil, err
	}
	res, err := c.Fetch(ctx, method, path, header, body)
	if err != nil && err.Error() == rmtClientClosed && ctx.Err() == nil && rmtSafeRetry(method) {
		// This side closed the road under the request (a network change,
		// a reconnect, a drain that ran out): a read goes again on the
		// road that replaced it instead of failing as host_unreachable.
		if c, err = t.ready(); err != nil {
			return nil, err
		}
		return c.Fetch(ctx, method, path, header, body)
	}
	return res, err
}

// rmtSafeRetry: a request that may be sent twice.
func rmtSafeRetry(method string) bool {
	switch strings.ToUpper(method) {
	case "", "GET", "HEAD", "OPTIONS":
		return true
	}
	return false
}

// OpenWebSocket opens a socket on the host, dialling first when needed.
func (t *RemoteTunnel) OpenWebSocket(path string, h RemoteSocketHandlers) (*RemoteSocket, error) {
	t.touch(0)
	c, err := t.ready()
	if err != nil {
		return nil, err
	}
	return c.OpenWebSocket(path, h), nil
}

func (t *RemoteTunnel) ready() (*RemoteClient, error) {
	for range 2 {
		t.mu.Lock()
		c := t.client
		t.mu.Unlock()
		if c != nil && c.State() == RemoteReady {
			return c, nil
		}
		if err := t.Connect(); err != nil {
			return nil, err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		return t.client, nil
	}
	if t.status.Error != "" {
		return nil, errors.New(t.status.Error)
	}
	return nil, errors.New("Not connected to the computer")
}

// Connect dials, or waits for the dial under way.
func (t *RemoteTunnel) Connect() error {
	t.mu.Lock()
	if t.replaced {
		t.mu.Unlock()
		return errors.New(RemotePairingReplacedError)
	}
	if t.client != nil && t.client.State() == RemoteReady {
		t.mu.Unlock()
		return nil
	}
	if d := t.dialing; d != nil {
		t.mu.Unlock()
		<-d.done
		return d.err
	}
	t.epoch++
	epoch := t.epoch
	d := &rmtDialing{done: make(chan struct{})}
	t.dialing = d
	t.mu.Unlock()
	t.watchNetwork()
	t.setStatus(TunnelConnecting, "", "", false)
	go func() {
		d.err = t.dial(epoch)
		t.mu.Lock()
		if t.dialing == d {
			t.dialing = nil
		}
		t.mu.Unlock()
		close(d.done)
	}()
	<-d.done
	return d.err
}

func (t *RemoteTunnel) current(epoch int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return epoch == t.epoch
}

func (t *RemoteTunnel) dial(epoch int) error {
	road := t.dialDirect(epoch)
	if !t.current(epoch) {
		if road.c != nil {
			road.c.Close()
		}
		return errors.New("Disconnected")
	}
	if road.c != nil {
		t.install(road.c, road.route, road.tailnet, road.vpn)
		return nil
	}
	prevSilent := road.relayErr != nil && road.relayErr.Error() == RemoteHostSilentError
	if r := t.routes(); r.NoRelay && !r.NoDirect() {
		msg := RemoteRelayOffError
		t.mu.Lock()
		if t.lanDenied {
			msg = RemoteLocalNetworkError
		}
		t.mu.Unlock()
		t.log("route: none (the relay is switched off)")
		t.setStatus(TunnelError, "", msg, false)
		return errors.New(msg)
	}
	if prevSilent {
		if len(rmtRelayRetry) == 0 {
			t.clearDirectMemory(t.deps.Network().Key)
			t.log("route: none (the host answers neither on the tailnet nor through the relay)")
			t.setStatus(TunnelError, "", RemoteHostSilentError, false)
			return road.relayErr
		}
		t.log("route: relay (raced relay got no answer from host; retrying once)")
		time.Sleep(rmtSilentRetryDelay())
		if !t.current(epoch) {
			return errors.New("Disconnected")
		}
	}
	relay, retried, err := t.dialRelay(epoch, prevSilent)
	if err != nil {
		if !t.current(epoch) {
			return err
		}
		if err.Error() == RemotePairingReplacedError {
			return err
		}
		// Both roads are down (or the relay failed after direct roads were
		// held back by failure memory): clear direct failure memory so a brief
		// host restart never traps this desktop on a dead relay for
		// rmtLanFailureMemory (180s), matching iOS/Android RelayTunnel.
		t.clearDirectMemory(t.deps.Network().Key)
		if road.skipped || retried || prevSilent {
			fb := t.dialDirectMode(epoch, true)
			if !t.current(epoch) {
				if fb.c != nil {
					fb.c.Close()
				}
				return errors.New("Disconnected")
			}
			if fb.c != nil {
				t.install(fb.c, fb.route, fb.tailnet, fb.vpn)
				return nil
			}
			t.clearDirectMemory(t.deps.Network().Key)
		}
		t.setStatus(TunnelError, "", err.Error(), false)
		return err
	}
	if !t.current(epoch) {
		relay.Close()
		return errors.New("Disconnected")
	}
	t.install(relay, "relay", false, false)
	return nil
}

// Close closes the tunnel and stops watching.
func (t *RemoteTunnel) Close() {
	t.mu.Lock()
	t.epoch++
	t.stopTimersLocked()
	if t.netStop != nil {
		close(t.netStop)
		t.netStop = nil
	}
	t.lastNetwork = nil
	c := t.client
	t.client, t.route = nil, ""
	t.mu.Unlock()
	if c != nil {
		c.Close()
	}
	t.setStatus(TunnelClosed, "", "", false)
}

func (t *RemoteTunnel) dialClient(directURL string, timeout time.Duration) (*RemoteClient, error) {
	var c *RemoteClient
	c = t.deps.MakeClient(directURL, timeout, func(state, err string) { t.clientChanged(c, state, err) })
	if err := c.Connect(context.Background()); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (t *RemoteTunnel) failedHere(key string) {
	t.mu.Lock()
	t.lanFailures[key] = time.Now()
	t.mu.Unlock()
}

// clearDirectMemory forgets temporary direct-road failure/slowdown memory on
// key (or on all networks when key == "").
func (t *RemoteTunnel) clearDirectMemory(key string) {
	t.mu.Lock()
	t.clearDirectMemoryLocked(key)
	t.mu.Unlock()
}

func (t *RemoteTunnel) clearDirectMemoryLocked(key string) {
	if key == "" {
		clear(t.lanFailures)
		clear(t.badHosts)
		clear(t.tailnetSlow)
		return
	}
	delete(t.lanFailures, key)
	delete(t.tailnetSlow, key)
	prefix := key + "\x00"
	for k := range t.badHosts {
		if strings.HasPrefix(k, prefix) {
			delete(t.badHosts, k)
		}
	}
}

// relayRTT is the relay's round trip on this network while it is recent
// enough to count; 0 when unknown.
func (t *RemoteTunnel) relayRTT(key string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.relayRTTs[key]; ok && time.Since(s.at) < rmtRelayRTTMaxAge {
		return s.rtt
	}
	return 0
}

// probeCands is what the direct checks probe on this network: the tailnet
// is left out while it was found slower than the relay a moment ago.
func (t *RemoteTunnel) probeCands(c RemoteLan, key string) RemoteLan {
	t.mu.Lock()
	slow, ok := t.tailnetSlow[key]
	t.mu.Unlock()
	if ok && time.Since(slow) < rmtTailnetSlowMemory {
		c.Tailnet = nil
	}
	return c
}

// slowerThanRelay is true (and remembered) when the client dialled to a
// tailnet host loses to the relay measured on this network.
func (t *RemoteTunnel) slowerThanRelay(c *RemoteClient, key, host string) bool {
	relay := t.relayRTT(key)
	if rmtPreferTailnet(c.RTT(), relay) {
		return false
	}
	t.log("route: tailnet " + host + " answers in " + c.RTT().Round(time.Millisecond).String() + ", the relay in " + relay.Round(time.Millisecond).String() + "; the relay is faster")
	t.mu.Lock()
	t.tailnetSlow[key] = time.Now()
	t.mu.Unlock()
	return true
}

// rmtRoad is what dialDirect found: a client and its road, or none; with
// relayErr when a relay raced beside the tailnet failed, and skipped when
// temporary memory held back an allowed direct road or rejected tailnet as
// slower than a cached relay RTT.
type rmtRoad struct {
	c        *RemoteClient
	route    Route
	tailnet  bool
	vpn      bool
	relayErr error
	skipped  bool
}

type rmtRaced struct {
	c   *RemoteClient
	err error
}

// raceRelay dials the relay once, beside a tailnet handshake.
func (t *RemoteTunnel) raceRelay() chan rmtRaced {
	ch := make(chan rmtRaced, 1)
	go func() {
		c, err := t.dialClient("", rmtRelayHandshake)
		ch <- rmtRaced{c, err}
	}()
	return ch
}

// raced is the raced relay's result within wait; nil (and a nil error)
// when it is still dialling, and then its round trip is kept for this
// network once it answers, and the client closed.
func (t *RemoteTunnel) raced(ch chan rmtRaced, wait time.Duration, key string) (*RemoteClient, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.c != nil {
			t.noteRelayRTT(key, r.c.RTT())
		}
		return r.c, r.err
	case <-timer.C:
		go func() {
			if r := <-ch; r.c != nil {
				t.noteRelayRTT(key, r.c.RTT())
				r.c.Close()
			}
		}()
		return nil, nil
	}
}

func (t *RemoteTunnel) noteRelayRTT(key string, rtt time.Duration) {
	t.mu.Lock()
	t.relayRTTs[key] = rmtRTTSample{rtt, time.Now()}
	t.mu.Unlock()
}

// dialDirect is the direct road when one answers. A tailnet road is
// measured against the relay: with no recent relay round trip on this
// network, the relay is dialled beside it (Discord: pseudoyu — after every
// restart the tailnet was taken blind, though the relay was faster), and
// the road that comes back is the faster one, the relay included.
func (t *RemoteTunnel) dialDirect(epoch int) rmtRoad {
	return t.dialDirectMode(epoch, false)
}

// dialDirectMode implements dialDirect; when fallback is true, the relay has
// just failed: every allowed direct address is tried regardless of
// lanFailures/badHosts/tailnetSlow, the relay is not raced, and a failed
// fallback does not re-poison direct memory.
func (t *RemoteTunnel) dialDirectMode(epoch int, fallback bool) rmtRoad {
	cands := t.deps.LoadCandidates()
	if cands == nil {
		return rmtRoad{}
	}
	r := t.routes()
	if r.NoDirect() {
		if !fallback {
			t.log("route: relay (direct roads switched off)")
		}
		return rmtRoad{}
	}
	nw := t.deps.Network()
	// With the relay off there is nothing to fall back on: every direct
	// road is tried, on any network, however recently it failed.
	if !nw.Local && !r.NoRelay {
		if !fallback {
			t.log("route: relay (not on a local network)")
		}
		return rmtRoad{}
	}
	if !fallback && !r.NoRelay {
		t.mu.Lock()
		failed, ok := t.lanFailures[nw.Key]
		t.mu.Unlock()
		if ok && time.Since(failed) < rmtLanFailureMemory {
			t.log("route: relay (direct failed on this network recently)")
			return rmtRoad{skipped: true}
		}
	}
	allowed := r.allow(*cands)
	if len(allowed.Hosts) == 0 && len(allowed.Tailnet) == 0 {
		if !fallback {
			t.log("route: relay (no direct address left on)")
		}
		return rmtRoad{}
	}
	probe := allowed
	filtered := false
	if !fallback && !r.NoRelay {
		probe = t.probeCands(probe, nw.Key)
		probe = t.withoutBad(probe, nw.Key)
		filtered = len(probe.Hosts) < len(allowed.Hosts) || len(probe.Tailnet) < len(allowed.Tailnet)
		if len(probe.Hosts) == 0 && len(probe.Tailnet) == 0 {
			t.log("route: relay (direct addresses held back on this network recently)")
			return rmtRoad{skipped: true}
		}
	}
	if fallback {
		t.log("route: the relay failed; trying direct (" + strings.Join(append(append([]string(nil), probe.Hosts...), probe.Tailnet...), ", ") + ":" + strconv.Itoa(cands.Port) + ")")
	}
	// A TCP answer does not prove the host is there: a TUN proxy (Clash,
	// Mihomo's gVisor stack) accepts every connection itself before it
	// tries the far end. So an address whose handshake fails is left out
	// and the next one that answers is tried, the tailnet included, before
	// the relay (Discord: wk_apollo).
	var race chan rmtRaced
	handshakeFailed := false
	for {
		host := t.deps.Probe(probe, rmtLanProbe)
		if host == "" && handshakeFailed {
			if fallback {
				t.log("route: no direct address completed the handshake after relay failure")
				return rmtRoad{}
			}
			t.log("route: relay (no other direct address completed the handshake)")
			t.failedHere(nw.Key)
			res := t.raceResult(race, nw.Key)
			res.skipped = filtered
			return res
		}
		if host == "" {
			if fallback {
				t.log("route: no direct answer after relay failure")
				return rmtRoad{}
			}
			road := "relay"
			if r.NoRelay {
				road = "none"
			}
			t.log("route: " + road + " (host not reachable on the LAN: " + strings.Join(append(append([]string(nil), cands.Hosts...), cands.Tailnet...), ", ") + ":" + strconv.Itoa(cands.Port) + ")")
			t.failedHere(nw.Key)
			t.explain(probe, r.NoRelay)
			return rmtRoad{skipped: filtered}
		}
		t.mu.Lock()
		t.lanDenied = false
		t.mu.Unlock()
		if !t.current(epoch) {
			rmtDropRace(race)
			return rmtRoad{}
		}
		tailnet := rmtIsTailnet(*cands, host)
		if !fallback && race == nil && tailnet && !r.NoRelay && t.relayRTT(nw.Key) == 0 {
			race = t.raceRelay()
		}
		c, err := t.dialClient(RemoteLanURL(host, cands.Port), rmtLanHandshake)
		if err != nil {
			t.log("route: direct handshake with " + host + " failed: " + err.Error())
			if !fallback {
				t.noteBad(nw.Key, host)
			}
			probe = rmtWithout(probe, host)
			handshakeFailed = true
			if !t.current(epoch) {
				rmtDropRace(race)
				return rmtRoad{}
			}
			continue
		}
		t.mu.Lock()
		delete(t.lanFailures, nw.Key)
		delete(t.badHosts, nw.Key+"\x00"+host)
		if fallback && tailnet {
			delete(t.tailnetSlow, nw.Key)
		}
		t.mu.Unlock()
		if !fallback {
			if race != nil {
				rc, _ := t.raced(race, rmtRelayRaceWait, nw.Key)
				if rc != nil && t.slowerThanRelay(c, nw.Key, host) {
					c.Close()
					t.log("route: relay (rtt " + rc.RTT().Round(time.Millisecond).String() + ")")
					return rmtRoad{c: rc, route: "relay"}
				}
				if rc != nil {
					rc.Close()
				}
			} else if tailnet && !r.NoRelay && t.slowerThanRelay(c, nw.Key, host) {
				c.Close()
				return rmtRoad{skipped: true}
			}
		}
		suffix := ""
		if fallback {
			suffix = " after relay failure"
		}
		t.log("route: direct via " + host + ":" + strconv.Itoa(cands.Port) + suffix + " (rtt " + c.RTT().Round(time.Millisecond).String() + ")")
		return rmtRoad{c: c, route: "direct", tailnet: tailnet, vpn: tailnet && !rmtIsTailscale(host)}
	}
}

// raceResult is the relay raced beside a tailnet handshake, once every
// direct address has failed: its client, or why it failed; nothing when
// none was raced.
func (t *RemoteTunnel) raceResult(race chan rmtRaced, key string) rmtRoad {
	if race == nil {
		return rmtRoad{}
	}
	rc, rerr := t.raced(race, rmtRelayHandshake, key)
	if rc != nil {
		t.log("route: relay (raced beside the tailnet)")
		return rmtRoad{c: rc, route: "relay"}
	}
	return rmtRoad{relayErr: rerr}
}

// rmtDropRace closes a raced relay client once it arrives.
func rmtDropRace(race chan rmtRaced) {
	if race == nil {
		return
	}
	go func() {
		if r := <-race; r.c != nil {
			r.c.Close()
		}
	}()
}

// rmtWithout is c without host.
func rmtWithout(c RemoteLan, host string) RemoteLan {
	drop := func(hs []string) []string {
		var out []string
		for _, h := range hs {
			if h != host {
				out = append(out, h)
			}
		}
		return out
	}
	c.Hosts, c.Tailnet = drop(c.Hosts), drop(c.Tailnet)
	return c
}

// noteBad remembers an address whose handshake failed on this network.
func (t *RemoteTunnel) noteBad(key, host string) {
	t.mu.Lock()
	t.badHosts[key+"\x00"+host] = time.Now()
	t.mu.Unlock()
}

// withoutBad leaves out the addresses whose handshake failed on this
// network a moment ago, so a redial goes straight to the road that worked
// instead of timing out on the same address again.
func (t *RemoteTunnel) withoutBad(c RemoteLan, key string) RemoteLan {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, h := range append(append([]string(nil), c.Hosts...), c.Tailnet...) {
		if at, ok := t.badHosts[key+"\x00"+h]; ok && time.Since(at) < rmtLanFailureMemory {
			c = rmtWithout(c, h)
		}
	}
	return c
}

// explain logs why no direct address answered (deps.Why). With the relay
// off the tunnel fails on it, so it waits for the answer, which may name
// macOS's Local Network privacy as the cause; otherwise the relay goes
// ahead and the reasons follow in the log.
func (t *RemoteTunnel) explain(probe RemoteLan, wait bool) {
	if t.deps.Why == nil {
		return
	}
	run := func() {
		w := t.deps.Why(probe, rmtLanProbe)
		t.mu.Lock()
		t.lanDenied = w.LocalNetworkDenied
		t.mu.Unlock()
		line := "route: direct checks: " + w.String()
		if w.LocalNetworkDenied {
			line += " (macOS Local Network privacy is keeping Alma off the LAN: System Settings → Privacy & Security → Local Network)"
		}
		t.log(line)
	}
	if wait {
		run()
	} else {
		go run()
	}
}

func (t *RemoteTunnel) dialRelayHedged(epoch int) (*RemoteClient, error) {
	hedge := rmtRelayHedge
	if hedge <= 0 || hedge >= rmtRelayHandshake || os.Getenv("ALMA_NO_RELAY_DIAL_HEDGE") == "1" {
		return t.dialClient("", rmtRelayHandshake)
	}
	resCh := make(chan rmtRaced, 2)
	launch := func() {
		go func() {
			c, err := t.dialClient("", rmtRelayHandshake)
			resCh <- rmtRaced{c, err}
		}()
	}
	launch()
	launched, finished := 1, 0
	var lastErr error
	timer := time.NewTimer(hedge)
	defer timer.Stop()
	for finished < launched {
		select {
		case r := <-resCh:
			finished++
			if r.c != nil {
				if rem := launched - finished; rem > 0 {
					go func(n int) {
						for range n {
							if late := <-resCh; late.c != nil {
								late.c.Close()
							}
						}
					}(rem)
				}
				return r.c, nil
			}
			lastErr = r.err
			// Fail fast if the only in-flight dial returned an error before the hedge fired.
			if finished >= launched {
				return nil, lastErr
			}
		case <-timer.C:
			if launched < 2 && t.current(epoch) {
				launched++
				launch()
			}
		}
	}
	return nil, lastErr
}

func rmtSilentRetryDelay() time.Duration {
	return min(rmtSilentRetry, rmtHostHello)
}

func (t *RemoteTunnel) dialRelay(epoch int, prevSilent bool) (*RemoteClient, bool, error) {
	silentAttempts := 0
	if prevSilent {
		silentAttempts = 1
	}
	for attempt := 0; ; attempt++ {
		c, err := t.dialRelayHedged(epoch)
		if err == nil {
			return c, attempt > 0, nil
		}
		if !t.current(epoch) {
			return nil, attempt > 0, err
		}
		msg := err.Error()
		t.log("relay dial " + strconv.Itoa(attempt+1) + " failed: " + msg)
		if msg == RemotePairingReplacedError {
			t.mu.Lock()
			t.replaced = true
			t.mu.Unlock()
			t.setStatus(TunnelError, "", msg, true)
			return nil, attempt > 0, err
		}
		// A host that doesn't answer the relay's socket may be asleep/offline
		// while the relay still holds its registration, or mid-reconnect after
		// a NAT blip or wake. Allow 1 quick retry (instead of 0 or four 20s
		// waits) so a reconnecting host recovers without an immediate 502 while
		// an offline host still fails fast.
		if msg == RemoteHostSilentError {
			silentAttempts++
			if len(rmtRelayRetry) == 0 || silentAttempts > 1 {
				return nil, attempt > 0, err
			}
			time.Sleep(rmtSilentRetryDelay())
			if !t.current(epoch) {
				return nil, true, err
			}
			continue
		}
		if attempt >= len(rmtRelayRetry) {
			return nil, attempt > 0, err
		}
		time.Sleep(rmtRelayRetry[attempt])
		if !t.current(epoch) {
			return nil, true, err
		}
	}
}

func (t *RemoteTunnel) install(c *RemoteClient, route Route, tailnet, vpn bool) {
	key := t.deps.Network().Key
	t.mu.Lock()
	prev := t.client
	t.client, t.route = c, route
	t.onTailnet = route == "direct" && tailnet
	t.onVPN = t.onTailnet && vpn
	t.directRTTs = nil
	if route == "direct" {
		t.directRTTs = []time.Duration{c.RTT()}
	} else {
		t.relayRTTs[key] = rmtRTTSample{c.RTT(), time.Now()}
	}
	epoch := t.epoch
	t.mu.Unlock()
	if prev != nil && prev != c {
		prev.Close()
	}
	t.setStatus(TunnelReady, route, "", false)
	t.startTimers(epoch)
	go t.afterReady(epoch)
}

func (t *RemoteTunnel) clientChanged(c *RemoteClient, state, errMsg string) {
	if state == RemoteReady || state == RemoteConnecting {
		return
	}
	t.mu.Lock()
	if c == nil || c != t.client {
		t.mu.Unlock()
		return
	}
	// The live client went away (heartbeat, host restart, network). The
	// next use dials again; the sockets on it have already been closed.
	t.client, t.route = nil, ""
	t.epoch++
	t.stopTimersLocked()
	t.mu.Unlock()
	st := TunnelClosed
	if state == RemoteError {
		st = TunnelError
	}
	t.setStatus(st, "", errMsg, false)
}

func (t *RemoteTunnel) stopTimersLocked() {
	if t.timerStop != nil {
		close(t.timerStop)
		t.timerStop = nil
	}
}

func (t *RemoteTunnel) startTimers(epoch int) {
	t.mu.Lock()
	t.stopTimersLocked()
	stop := make(chan struct{})
	t.timerStop = stop
	t.mu.Unlock()
	go func() {
		// Nothing on the relay pings us; prove the whole path to the host
		// ourselves, or a dead link after sleep looks ready for minutes.
		beat := time.NewTicker(rmtHeartbeat)
		upgrade := time.NewTicker(rmtLanUpgrade)
		relayFirst := time.NewTimer(rmtRelayCheckFirst)
		relayCheck := time.NewTicker(rmtRelayCheck)
		defer beat.Stop()
		defer upgrade.Stop()
		defer relayFirst.Stop()
		defer relayCheck.Stop()
		for {
			select {
			case <-stop:
				return
			case <-beat.C:
				go t.heartbeat(epoch, rmtHeartbeatTimeout)
			case <-upgrade.C:
				go t.tryDirect(epoch, "periodic")
			case <-relayFirst.C:
				go t.tryRelay(epoch, 0)
			case <-relayCheck.C:
				go t.tryRelay(epoch, 0)
			}
		}
	}()
}

// Wake is the computer waking: a link that died during sleep is found and
// redialled now. Pre-sleep direct failure memory is cleared so a host nearby
// after wake is tried directly right away.
func (t *RemoteTunnel) Wake() {
	t.mu.Lock()
	t.clearDirectMemoryLocked("")
	has, epoch := t.client != nil, t.epoch
	t.mu.Unlock()
	if has {
		go t.heartbeat(epoch, rmtWakeCheck)
	}
}

func (t *RemoteTunnel) live(epoch int) *RemoteClient {
	t.mu.Lock()
	defer t.mu.Unlock()
	if epoch != t.epoch {
		return nil
	}
	return t.client
}

func (t *RemoteTunnel) heartbeat(epoch int, timeout time.Duration) {
	c := t.live(epoch)
	if c == nil {
		return
	}
	started := time.Now()
	if t.refreshCandidates(c, timeout) {
		took := time.Since(started)
		t.noteDirectRTT(epoch, took)
		if took >= rmtTailnetLate && t.tailnetRoad(epoch) {
			t.log("heartbeat: the tailnet answered in " + took.Round(time.Millisecond).String() + "; timing the relay")
			t.tryRelay(epoch, took)
		}
		return
	}
	if t.live(epoch) != c {
		return
	}
	// The answer can sit behind a long reply on the same tunnel (a big
	// thread's update to a slow, far link): while the host's frames keep
	// arriving it is alive, and closing would only make every request on
	// the tunnel fail while it redials. On the tailnet that is also the
	// road failing to keep up (Discord: pseudoyu: late answers for minutes
	// over a far tailnet while the relay was fast), so the relay is timed
	// now rather than at the next five-minute check.
	if c.HeardSince(started) {
		if t.tailnetRoad(epoch) {
			t.log("heartbeat: answer late on the tailnet; timing the relay")
			t.tryRelay(epoch, time.Since(started))
			return
		}
		t.log("heartbeat: answer late, but the host is still sending; keeping the tunnel")
		return
	}
	t.log("heartbeat: host did not answer; closing the tunnel")
	c.Close()
}

// refreshCandidates is GET /__alma_lan__ through the tunnel; false when
// the host did not answer at all.
func (t *RemoteTunnel) refreshCandidates(c *RemoteClient, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := c.Fetch(ctx, "GET", "/__alma_lan__", nil, nil)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return false
	}
	// A failed request keeps what we knew; an answer without a server
	// forgets it.
	if res.Status == 200 || res.Status == 404 {
		var lan *RemoteLan
		if res.Status == 200 {
			lan = RemoteParseLan(body)
		}
		t.deps.SaveCandidates(lan)
	}
	return true
}

// tailnetRoad: the live tunnel is on the tailnet and the relay may be used.
func (t *RemoteTunnel) tailnetRoad(epoch int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return epoch == t.epoch && t.route == "direct" && t.onTailnet && !t.routes().NoRelay
}

func (t *RemoteTunnel) onRelay(epoch int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return epoch == t.epoch && t.route == "relay"
}

func (t *RemoteTunnel) afterReady(epoch int) {
	c := t.live(epoch)
	if c == nil {
		return
	}
	started := time.Now()
	ok := t.refreshCandidates(c, rmtHeartbeatTimeout)
	if took := time.Since(started); t.tailnetRoad(epoch) && (took >= rmtTailnetLate || !ok && c.HeardSince(started)) {
		// The first request on a new tailnet tunnel is its first health
		// check: a late one times the relay now.
		t.log("route: the tailnet's first answer took " + took.Round(time.Millisecond).String() + "; timing the relay")
		t.tryRelay(epoch, took)
		return
	}
	if !t.onRelay(epoch) {
		return
	}
	// Let the sockets that just (re)dialled land first, so the switch has
	// less to drain.
	for i := 0; i < 5; i++ {
		c := t.live(epoch)
		if c == nil || c.InFlight() == 0 {
			break
		}
		time.Sleep(rmtBusyWait)
		if !t.current(epoch) {
			return
		}
	}
	t.tryDirect(epoch, "ready")
}

// tryDirect moves a relay tunnel onto the LAN when the host answers there:
// built before the relay is let go. A busy tunnel moves too: new requests
// take the LAN at once, the relay keeps what it carries until it comes
// back (rmtRetire), and its sockets move over at once. Waiting for an idle
// moment kept a client that reads all the time on a 215 ms relay beside a
// 3 ms LAN (Discord: 羡鱼).
func (t *RemoteTunnel) tryDirect(epoch int, trigger string) {
	t.mu.Lock()
	if epoch != t.epoch || t.route != "relay" || t.tryingDirect || t.client == nil {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	nw := t.deps.Network()
	cands := t.deps.LoadCandidates()
	r := t.routes()
	if !nw.Local || cands == nil || r.NoDirect() {
		return
	}
	t.mu.Lock()
	if t.tryingDirect {
		t.mu.Unlock()
		return
	}
	t.tryingDirect = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.tryingDirect = false
		t.mu.Unlock()
	}()
	probe := r.allow(t.probeCands(*cands, nw.Key))
	if len(probe.Hosts) == 0 && len(probe.Tailnet) == 0 {
		return
	}
	host := t.deps.Probe(probe, rmtLanProbe)
	if host == "" {
		t.failedHere(nw.Key)
		return
	}
	if !t.current(epoch) {
		return
	}
	direct, err := t.dialClient(RemoteLanURL(host, cands.Port), rmtLanHandshake)
	if err != nil {
		t.log("direct check (" + trigger + "): handshake with " + host + " failed: " + err.Error())
		t.failedHere(nw.Key)
		return
	}
	tailnet := rmtIsTailnet(*cands, host)
	if tailnet && t.slowerThanRelay(direct, nw.Key, host) {
		direct.Close()
		return
	}
	t.mu.Lock()
	delete(t.lanFailures, nw.Key)
	delete(t.badHosts, nw.Key+"\x00"+host)
	gone := epoch != t.epoch || t.route != "relay" || t.client == nil
	var old *RemoteClient
	if !gone {
		t.switchingTill = time.Now().Add(rmtRouteSwitch)
		old = t.client
		t.client = nil
		t.epoch++
	}
	t.mu.Unlock()
	if gone {
		direct.Close()
		return
	}
	t.log("route: relay → direct via " + host + ":" + strconv.Itoa(cands.Port) + " (" + trigger + ")")
	t.install(direct, "direct", tailnet, tailnet && !rmtIsTailscale(host))
	go rmtRetire(old)
}

// noteDirectRTT keeps the direct link's latest round trips (the handshake,
// then each heartbeat's fetch).
func (t *RemoteTunnel) noteDirectRTT(epoch int, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if epoch != t.epoch || t.route != "direct" {
		return
	}
	t.directRTTs = append(t.directRTTs, d)
	if len(t.directRTTs) > 3 {
		t.directRTTs = t.directRTTs[len(t.directRTTs)-3:]
	}
}

// tryRelay times the relay beside a tailnet link and moves onto it when it
// is clearly faster (rmtRelayClearlyFaster): Tailscale far from home often
// runs through DERP. The relay is built first; the switch then takes new
// requests and the sockets onto it at once, and lets the tailnet finish
// what is in flight (retire). measured is a late answer seen on the
// tailnet just now; 0 compares the best of its recent round trips.
func (t *RemoteTunnel) tryRelay(epoch int, measured time.Duration) {
	t.mu.Lock()
	if epoch != t.epoch || t.route != "direct" || !t.onTailnet || t.tryingDirect || t.client == nil || len(t.directRTTs) == 0 || t.routes().NoRelay {
		t.mu.Unlock()
		return
	}
	direct := slices.Min(t.directRTTs)
	if measured > 0 {
		direct = measured
	}
	t.tryingDirect = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.tryingDirect = false
		t.mu.Unlock()
	}()
	nw := t.deps.Network()
	relay, err := t.dialClient("", rmtRelayHandshake)
	if err != nil {
		t.log("relay check: dial failed: " + err.Error())
		return
	}
	t.mu.Lock()
	t.relayRTTs[nw.Key] = rmtRTTSample{relay.RTT(), time.Now()}
	t.mu.Unlock()
	if !rmtRelayClearlyFaster(direct, relay.RTT()) {
		relay.Close()
		return
	}
	t.mu.Lock()
	t.tailnetSlow[nw.Key] = time.Now()
	gone := epoch != t.epoch || t.route != "direct" || t.client == nil
	var old *RemoteClient
	if !gone {
		t.switchingTill = time.Now().Add(rmtRouteSwitch)
		old = t.client
		t.client = nil
		t.epoch++
	}
	t.mu.Unlock()
	if gone {
		relay.Close()
		return
	}
	t.log("route: tailnet → relay (tailnet " + direct.Round(time.Millisecond).String() + ", relay " + relay.RTT().Round(time.Millisecond).String() + ")")
	t.install(relay, "relay", false, false)
	go rmtRetire(old)
}

// rmtRetire lets a road just left finish the requests still on it (a busy
// tunnel no longer holds the switch back: Discord: pseudoyu) and closes
// it; its sockets move over at once.
func rmtRetire(old *RemoteClient) {
	if old == nil {
		return
	}
	old.DropSockets("Route switched")
	deadline := time.Now().Add(rmtDrainMax)
	for old.InFlight() > 0 && time.Now().Before(deadline) {
		time.Sleep(rmtDrainPoll)
	}
	old.Close()
}

func (t *RemoteTunnel) watchNetwork() {
	t.mu.Lock()
	if t.lastNetwork != nil {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	nw := t.deps.Network()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastNetwork != nil {
		return
	}
	t.lastNetwork = &nw
	// Kept apart from the per-connection timers: it outlives a dropped
	// client.
	if t.netStop != nil {
		close(t.netStop)
	}
	stop := make(chan struct{})
	t.netStop = stop
	go func() {
		tick := time.NewTicker(rmtNetworkPoll)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				if !t.networkTick(stop) {
					return
				}
			}
		}
	}()
}

// networkTick is one look at the network; false stops watching.
func (t *RemoteTunnel) networkTick(stop chan struct{}) bool {
	t.mu.Lock()
	if t.status.State == TunnelClosed && t.client == nil && t.dialing == nil && t.openSockets == 0 {
		if t.netStop == stop {
			close(stop)
			t.netStop = nil
			t.lastNetwork = nil
		}
		t.mu.Unlock()
		return false
	}
	t.mu.Unlock()
	snap := t.deps.Network()
	t.mu.Lock()
	prev := t.lastNetwork
	t.lastNetwork = &snap
	if prev == nil || prev.Key == snap.Key {
		t.mu.Unlock()
		return true
	}
	t.clearDirectMemoryLocked("")
	if t.client == nil {
		t.mu.Unlock()
		return true
	}
	route := t.route
	if route == "direct" && t.onTailnet && rmtTailnetKept(prev.Key, snap.Key) {
		// Only some other interface changed (a VPN, a VM's bridge, Wi-Fi
		// under Tailscale): the tailnet road is still there. Closing it
		// failed every request on it with "Client disconnected" (Discord:
		// xiaoyumuxi); the heartbeat closes it if it really died.
		epoch := t.epoch
		t.mu.Unlock()
		t.log("network changed: " + prev.Key + " → " + snap.Key + "; the tailnet address is unchanged, checking the link")
		go t.heartbeat(epoch, rmtWakeCheck)
		return true
	}
	var old *RemoteClient
	if route == "direct" {
		t.switchingTill = time.Now().Add(rmtRouteSwitch)
		old = t.client
		t.client = nil
		t.epoch++
	}
	epoch := t.epoch
	t.mu.Unlock()
	t.log("network changed: " + prev.Key + " → " + snap.Key)
	switch {
	case old != nil:
		// Off the network the direct road ran on, that socket is dead or
		// about to be.
		t.log("route: leaving direct (network changed); redialing")
		old.Close()
		go func() { _ = t.Connect() }()
	case route == "relay" && snap.Local:
		// A just-joined network may still be settling its routes.
		go func() {
			time.Sleep(rmtSettleWait)
			t.tryDirect(epoch, "network change")
		}()
	}
	return true
}
