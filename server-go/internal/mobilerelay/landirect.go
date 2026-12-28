package mobilerelay

// G37: LanDirectServer (electron/lan-direct-server.ts) in Go. The phone's
// E2E tunnel straight over the LAN (or the tailnet, or the internet: the
// Mac's public IPv6 and a UPnP-mapped public IPv4, see landirect_public.go):
// one WebSocket at /__alma_e2e__ on tcp/23019 (any free port when that one is taken), the
// handshake as text messages, AEAD frames as binary, answered by the same
// Responder the relay's tunnels use. The handshake authenticates with the
// pairing code, so the listener shows nothing to a LAN peer without it.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// LanDirectPreferredPort is LAN_DIRECT_PREFERRED_PORT.
	LanDirectPreferredPort = 23019
	lanTunnelPath          = "/__alma_e2e__"
	lanMaxPayload          = 64 * 1024 * 1024
	lanMaxConnections      = 16
	lanBackpressureLimit   = 256 * 1024
	closeTryAgainLater     = 1013
)

// lanHandshakeDeadline is how long a socket may take to finish the E2E
// handshake before it is dropped (tests shorten it).
var lanHandshakeDeadline = 30 * time.Second

// lanMaxPendingInternet caps the sockets from the internet still in their
// handshake, so a scanner never takes the slots a phone needs.
const lanMaxPendingInternet = 6

// lanPingInterval is PING_INTERVAL_MS (tests shorten it).
var lanPingInterval = 20 * time.Second

// lanListen binds the listener (tests swap it): both IPv4 and IPv6, so a
// phone away from home can reach the Mac's public IPv6 address.
var lanListen = func(port int) (net.Listener, error) {
	return net.Listen("tcp", ":"+strconv.Itoa(port))
}

// ---- the addresses the phone is told about ----------------------------------

// lanAdapter is one entry of os.networkInterfaces(): its IPv4 addresses,
// and its IPv6 ones for the public road.
type lanAdapter struct {
	Name     string
	Internal bool
	IPv4     []string
	IPv6     []string
	// Bits is each IPv4 address's prefix length, 0 where the system gave none.
	Bits []int
}

// lanAdapters reads the machine's adapters (tests swap it).
var lanAdapters = func() []lanAdapter {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]lanAdapter, 0, len(ifs))
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		a := lanAdapter{Name: ifc.Name, Internal: ifc.Flags&net.FlagLoopback != 0}
		for _, addr := range addrs {
			ipn, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipn.IP.To4(); v4 != nil {
				a.IPv4 = append(a.IPv4, v4.String())
				bits, size := ipn.Mask.Size()
				if size == 8*net.IPv6len {
					bits -= 8 * (net.IPv6len - net.IPv4len)
				}
				a.Bits = append(a.Bits, max(bits, 0))
			} else if len(ipn.IP) == net.IPv6len {
				a.IPv6 = append(a.IPv6, ipn.IP.String())
			}
		}
		if len(a.IPv4) > 0 || len(a.IPv6) > 0 {
			out = append(out, a)
		}
	}
	return out
}

// lanHostname is os.hostname() (tests swap it).
var lanHostname = func() string { h, _ := os.Hostname(); return h }

func ipv4AB(address string) (a, b float64) {
	parts := strings.Split(address, ".")
	num := func(i int) float64 {
		if i >= len(parts) {
			return math.NaN()
		}
		return jsonx.ToNumber(parts[i])
	}
	return num(0), num(1)
}

// isPrivateIPv4 is isPrivateIPv4.
func isPrivateIPv4(address string) bool {
	a, b := ipv4AB(address)
	switch a {
	case 10:
		return true
	case 172:
		return b >= 16 && b <= 31
	case 192:
		return b == 168
	}
	return false
}

// isTailnetIPv4 is isTailnetIPv4: 100.64.0.0/10.
func isTailnetIPv4(address string) bool {
	a, b := ipv4AB(address)
	return a == 100 && b >= 64 && b <= 127
}

// virtualAdapter is VIRTUAL_ADAPTER: adapters a phone on the same Wi-Fi can
// never reach (VM networks, container bridges, VPN and proxy TUNs).
var virtualAdapter = lazyre.New(`(?i)vmware|vmnet|virtualbox|vboxnet|vethernet|hyper-v|wsl|docker|^br-|^veth|virbr|^lxc|^lxd|podman|cni|flannel|tailscale|zerotier|wireguard|^wg\d|mihomo|clash|^tun|^tap|^utun|easytier|^et_|^zt|^feth\d|netbird|^wt\d|nebula|bridge\d|parallels|vnic|npcap|loopback`)

// meshAdapter is MESH_ADAPTER: the adapter of a network someone built to
// reach their own computers from anywhere (EasyTier names its own et_1 on
// Windows, ZeroTier ztxxxx on Linux and feth1234 on macOS).
var meshAdapter = lazyre.New(`(?i)tailscale|easytier|^et_|zerotier|^zt|^feth\d|netbird|^wt\d|nebula`)

// tunnelAdapter is TUNNEL_ADAPTER: adapters whose name says tunnel and not
// whose. EasyTier is tun0 on Linux and utun4 on macOS, and so are WireGuard,
// company VPNs and the TUN of a proxy app.
var tunnelAdapter = lazyre.New(`(?i)wireguard|^wg\d|^tun|^tap|^utun`)

// meshPrefix is MESH_PREFIX: a tunnel that carries a whole network, /24 or
// wider, has other computers on it. A proxy's TUN is a /30 or /28
// (sing-box's 172.19.0.1/30), a VPN to the internet a /32.
const meshPrefix = 24

var localHostSuffix = lazyre.New(`(?i)\.local\.?$`)

// lanHostsOf is lanHosts(hostname, interfaces): `${name}.local`, then every
// private IPv4 of a real adapter (en0 first); a virtual adapter's only when
// there is no real one.
func lanHostsOf(hostname string, adapters []lanAdapter) []string {
	hosts := []string{}
	name, _, _ := strings.Cut(localHostSuffix.ReplaceAllString(hostname, ""), ".")
	if name != "" {
		hosts = append(hosts, name+".local")
	}
	sorted := append([]lanAdapter(nil), adapters...)
	// Array.prototype.sort with (a === 'en0' ? -1 : b === 'en0' ? 1 : 0): stable, en0 first.
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name == "en0" && sorted[j].Name != "en0" })
	var real, virtual []string
	for _, a := range sorted {
		for _, addr := range a.IPv4 {
			if a.Internal || !isPrivateIPv4(addr) {
				continue
			}
			if virtualAdapter.MatchString(a.Name) {
				virtual = append(virtual, addr)
			} else {
				real = append(real, addr)
			}
		}
	}
	pick := real
	if len(real) == 0 {
		pick = virtual
	}
	for _, addr := range pick {
		if !containsStr(hosts, addr) {
			hosts = append(hosts, addr)
		}
	}
	return hosts
}

// tailnetHostsOf is tailnetHosts(interfaces).
func tailnetHostsOf(adapters []lanAdapter) []string {
	hosts := []string{}
	for _, a := range adapters {
		for _, addr := range a.IPv4 {
			if a.Internal || !isTailnetIPv4(addr) || containsStr(hosts, addr) {
				continue
			}
			hosts = append(hosts, addr)
		}
	}
	return hosts
}

// meshHostsOf is meshHosts(interfaces): this computer's private addresses on
// the user's own virtual network (EasyTier, ZeroTier, WireGuard). They are
// offered beside the tailnet ones, for a phone on the same network through
// its VPN: tried only when nothing on the LAN answers (X: databottle).
func meshHostsOf(adapters []lanAdapter) []string {
	hosts := []string{}
	for _, a := range adapters {
		mesh := meshAdapter.MatchString(a.Name)
		if a.Internal || !mesh && !tunnelAdapter.MatchString(a.Name) {
			continue
		}
		for i, addr := range a.IPv4 {
			if !isPrivateIPv4(addr) || containsStr(hosts, addr) {
				continue
			}
			if !mesh && (i >= len(a.Bits) || a.Bits[i] < 1 || a.Bits[i] > meshPrefix) {
				continue
			}
			hosts = append(hosts, addr)
		}
	}
	return hosts
}

// farHostsOf is farHosts(interfaces, lan): the tailnet addresses, then the
// other virtual networks' that aren't already among the LAN ones.
func farHostsOf(adapters []lanAdapter, lan []string) []string {
	hosts := tailnetHostsOf(adapters)
	for _, addr := range meshHostsOf(adapters) {
		if !containsStr(lan, addr) {
			hosts = append(hosts, addr)
		}
	}
	return hosts
}

// tailnetTyped is one address of network.tailnetAddress: an IP or a name
// (mac.tail1234.ts.net), never a URL, a port or an IPv6 address.
var tailnetTyped = lazyre.New(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// ManualTailnetHosts is network.tailnetAddress: the addresses this
// computer's tailnet reaches it at, typed by hand, comma or space apart. A
// tailnet the system can't see needs them: Tailscale run in user space by a
// proxy app (Loon, Surge) has no 100.64.0.0/10 adapter to find (Discord:
// Wakkana).
func ManualTailnetHosts(st *jsonx.Object) []string {
	if st == nil {
		return nil
	}
	nv, _ := st.Get("network")
	n, ok := jsonx.AsObject(nv)
	if !ok {
		return nil
	}
	raw, _ := n.Val("tailnetAddress").(string)
	var out []string
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '，' }) {
		f = strings.TrimSuffix(strings.Trim(f, "[]"), ".")
		if f != "" && tailnetTyped.MatchString(f) && !containsStr(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// mergeHosts is a then b's addresses not already in a.
func mergeHosts(a, b []string) []string {
	out := append([]string{}, a...)
	for _, s := range b {
		if !containsStr(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ---- firewalls ----------------------------------------------------------------

var ufwEnabledRe = lazyre.New(`(?im)^\s*ENABLED\s*=\s*"?yes"?\s*$`)

// ufwEnabled is ufwEnabled(conf).
func ufwEnabled(conf string) bool { return ufwEnabledRe.MatchString(conf) }

// linuxFirewalldActive is `systemctl is-active --quiet firewalld` (tests swap it).
var linuxFirewalldActive = func(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "firewalld").Run() == nil
}

// ufwConfPath is where ufw keeps ENABLED (world-readable; `ufw status` needs root).
var ufwConfPath = "/etc/ufw/ufw.conf"

// detectLinuxFirewall is detectLinuxFirewall: only detected, never touched.
func detectLinuxFirewall(ctx context.Context) string {
	if goos != "linux" {
		return ""
	}
	if b, err := os.ReadFile(ufwConfPath); err == nil && ufwEnabled(string(b)) {
		return "ufw"
	}
	if linuxFirewalldActive(ctx) {
		return "firewalld"
	}
	return ""
}

// windowsFirewallState is windowsFirewallState(exe, port): ok, blocked,
// stale or unknown.
func windowsFirewallState(ctx context.Context, exe, port string) string {
	if goos != "windows" {
		return "ok"
	}
	_, out := runPowerShell(ctx, windowsFirewallCheckScript(exe, port), 30*time.Second)
	f := strings.Fields(out)
	if len(f) > 0 {
		switch last := f[len(f)-1]; last {
		case "blocked", "stale", "unknown":
			return last
		}
	}
	return "ok"
}

// staleRuleUpgradeTried: one automatic rule upgrade per process.
var staleRuleUpgradeTried atomic.Bool

// upgradeStaleWindowsRule is upgradeStaleWindowsRule: a rule from before
// the tailnet was let in is brought up to date once (one UAC prompt); a
// declined prompt is remembered in declinedPath and never asked again.
func upgradeStaleWindowsRule(ctx context.Context, exe, port, declinedPath string, allow func(ctx context.Context, exe, port string) error) bool {
	if staleRuleUpgradeTried.Swap(true) {
		return false
	}
	if declinedPath != "" {
		if _, err := os.Stat(declinedPath); err == nil {
			return false
		}
	}
	if err := allow(ctx, exe, port); err != nil {
		log.Printf("[LanDirect] could not update the Windows Firewall rule for the tailnet: %s", err.Error())
		if err.Error() == "cancelled" && declinedPath != "" {
			_ = os.WriteFile(declinedPath, []byte(time.Now().UTC().Format("2006-01-02T15:04:05.000Z")+"\n"), 0o644)
		}
		return false
	}
	log.Printf("[LanDirect] updated the Windows Firewall rule to let the tailnet in")
	return true
}

// lanExecPath is process.execPath: the program the Windows rule names (this one).
var lanExecPath = func() string { p, _ := os.Executable(); return p }

// detectFirewall is detectFirewall(port, declinedPath).
func detectFirewall(ctx context.Context, port int, declinedPath string) string {
	if goos != "windows" {
		return detectLinuxFirewall(ctx)
	}
	exe, p := lanExecPath(), strconv.Itoa(port)
	state := windowsFirewallState(ctx, exe, p)
	if state == "stale" && upgradeStaleWindowsRule(ctx, exe, p, declinedPath, allowThroughWindowsFirewall) {
		state = windowsFirewallState(ctx, exe, p)
	}
	if state == "blocked" {
		return "windows"
	}
	return ""
}

// ---- the server -----------------------------------------------------------------

// lanSeq counts started servers: which one a firewall check was for.
var lanSeq atomic.Int64

// LanDirectConfig configures a LanDirect.
type LanDirectConfig struct {
	Code      string
	LocalAddr string
	// Host answers the in-process paths (its LAN is replaced by this
	// server's candidates).
	Host Host
	Log  *Logger
	// DeclinedPath is where a declined tailnet rule upgrade is remembered.
	DeclinedPath string
	// Tailnet is the tailnet addresses typed in Settings
	// (network.tailnetAddress), offered ahead of the adapters' (nil: none).
	Tailnet func() []string
}

// LanDirect is LanDirectServer.
type LanDirect struct {
	cfg LanDirectConfig

	mu       sync.Mutex
	ln       net.Listener
	srv      *http.Server
	port     int // 0 while not listening
	instance int64
	firewall string
	conns    map[*lanConn]struct{}
	rtc      map[*rtcConn]struct{} // the phones' WebRTC peers (rtcdirect.go)
	mapper   *portMapper           // the UPnP mapping of the port on the router (nil: none)
	stopped  bool
	stopCtx  context.Context
	stop     context.CancelFunc
}

// NewLanDirect makes a server that is not listening yet.
func NewLanDirect(cfg LanDirectConfig) *LanDirect {
	ctx, cancel := context.WithCancel(context.Background())
	return &LanDirect{cfg: cfg, conns: map[*lanConn]struct{}{}, stopCtx: ctx, stop: cancel}
}

// Port is the listening port (0 while not listening).
func (l *LanDirect) Port() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.port
}

// Firewall is the firewall seen at start that likely blocks the phone
// ("" none, or while not listening).
func (l *LanDirect) Firewall() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.port == 0 {
		return ""
	}
	return l.firewall
}

// Candidates is candidates(): nil while not listening.
func (l *LanDirect) Candidates() *jsonx.Object {
	port := l.Port()
	if port == 0 {
		return nil
	}
	adapters := lanAdapters()
	o := jsonx.NewRecord(4)
	o.Set("port", float64(port))
	lan := lanHostsOf(lanHostname(), adapters)
	o.Set("hosts", strSlice(lan))
	var manual []string
	if l.cfg.Tailnet != nil {
		manual = l.cfg.Tailnet()
	}
	if tn := mergeHosts(manual, farHostsOf(adapters, lan)); len(tn) > 0 {
		o.Set("tailnet", strSlice(tn))
	}
	l.mu.Lock()
	mapped := l.mapper.External()
	l.mu.Unlock()
	if pub := publicHostsOf(adapters, mapped); len(pub) > 0 {
		o.Set("public", strSlice(pub))
	}
	return o
}

// CandidatesJSON is JSON.stringify(candidates() ?? null).
func (l *LanDirect) CandidatesJSON() string {
	c := l.Candidates()
	if c == nil {
		return "null"
	}
	return string(jsonx.Marshal(c))
}

func strSlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func addrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == 10048 { // WSAEADDRINUSE
		return true
	}
	return false
}

// Start listens on the preferred port, or any free one when it is taken,
// then checks the firewall in the background.
func (l *LanDirect) Start() error {
	l.mu.Lock()
	if l.srv != nil || l.stopped {
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()
	ln, err := lanListen(LanDirectPreferredPort)
	if err != nil {
		if !addrInUse(err) {
			return err
		}
		if ln, err = lanListen(0); err != nil {
			return err
		}
	}
	srv := &http.Server{Handler: http.HandlerFunc(l.serve), ReadHeaderTimeout: 30 * time.Second}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		ln.Close()
		return nil
	}
	l.ln, l.srv = ln, srv
	l.port = ln.Addr().(*net.TCPAddr).Port
	l.instance = lanSeq.Add(1)
	port := l.port
	l.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
	adapters := lanAdapters()
	hosts := lanHostsOf(lanHostname(), adapters)
	hosts = append(hosts, farHostsOf(adapters, hosts)...)
	where := strings.Join(hosts, ", ")
	if where == "" {
		where = "no LAN address"
	}
	l.cfg.Log.Log("log", fmt.Sprintf("LAN direct listening on tcp/%d (%s)", port, where))
	go l.RecheckFirewall(l.stopCtx)
	if portMappingEnabled {
		m := newPortMapper(port, l.cfg.Log)
		l.mu.Lock()
		if l.srv == srv {
			l.mapper = m
			go m.run(l.stopCtx)
		}
		l.mu.Unlock()
	}
	return nil
}

// RecheckFirewall is recheckFirewall: detect and store for this server.
func (l *LanDirect) RecheckFirewall(ctx context.Context) string {
	l.mu.Lock()
	srv, port := l.srv, l.port
	l.mu.Unlock()
	if srv == nil || port == 0 {
		return ""
	}
	found := detectFirewall(ctx, port, l.cfg.DeclinedPath)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.srv != srv {
		return ""
	}
	l.firewall = found
	if found != "" {
		log.Printf("[LanDirect] %s firewall is on; the phone reaches tcp/%d only if it is allowed", found, port)
	}
	return found
}

// FirewallTarget is firewallTarget(): the port and which server it is.
func (l *LanDirect) FirewallTarget() (port int, instance int64, ok bool) {
	if l == nil {
		return 0, 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.srv == nil || l.port == 0 {
		return 0, 0, false
	}
	return l.port, l.instance, true
}

// StoreFirewall is storeFirewall(instance, found).
func (l *LanDirect) StoreFirewall(instance int64, found string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.srv == nil || l.port == 0 || instance != l.instance {
		return false
	}
	l.firewall = found
	if found != "" {
		log.Printf("[LanDirect] %s firewall is on; the phone reaches tcp/%d only if it is allowed", found, l.port)
	}
	return true
}

// Stop closes the listener and every phone socket.
func (l *LanDirect) Stop() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.stopped = true
	srv := l.srv
	conns := make([]*lanConn, 0, len(l.conns))
	for c := range l.conns {
		conns = append(conns, c)
	}
	peers := make([]*rtcConn, 0, len(l.rtc))
	for c := range l.rtc {
		peers = append(peers, c)
	}
	l.srv, l.ln, l.port = nil, nil, 0
	mapper := l.mapper
	l.mapper = nil
	l.mu.Unlock()
	l.stop()
	mapper.Close()
	for _, c := range conns {
		c.terminate()
	}
	for _, c := range peers {
		c.close("stopped")
	}
	if srv != nil {
		_ = srv.Close()
	}
}

func (l *LanDirect) serve(w http.ResponseWriter, r *http.Request) {
	upgrade := r.Header.Get("Upgrade") != ""
	if !upgrade {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.URL.Path != lanTunnelPath {
		// socket.destroy()
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				c.Close()
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ws.SetReadLimit(lanMaxPayload)
	from := r.RemoteAddr
	if h, _, err := net.SplitHostPort(from); err == nil {
		from = h
	}
	if from == "" {
		from = "?"
	}
	l.onConnection(ws, from)
}

// lanConn is one phone socket.
type lanConn struct {
	ws      *websocket.Conn
	out     *wsWriter
	ctx     context.Context
	cancel  context.CancelFunc
	closeMu sync.Mutex
	code    int // the code this side closed with (0: not closed here)
	// internet: it came from outside the LAN and the tailnet.
	internet bool
	// resp is its responder, once made.
	resp atomic.Pointer[Responder]
}

// close is ws.close(code, reason); code 0 is a close without a status (1005).
func (c *lanConn) close(code int, reason string) {
	c.closeMu.Lock()
	if c.code != 0 {
		c.closeMu.Unlock()
		return
	}
	if code == 0 {
		c.code = 1005
	} else {
		c.code = code
	}
	c.closeMu.Unlock()
	c.out.close()
	go func() {
		if code == 0 {
			_ = c.ws.Close(websocket.StatusNoStatusRcvd, "")
		} else {
			_ = c.ws.Close(websocket.StatusCode(code), reason)
		}
		c.cancel()
	}()
}

// terminate is ws.terminate(): no close handshake (1006).
func (c *lanConn) terminate() {
	c.closeMu.Lock()
	if c.code == 0 {
		c.code = 1006
	}
	c.closeMu.Unlock()
	c.out.close()
	_ = c.ws.CloseNow()
	c.cancel()
}

func (c *lanConn) closedCode() int {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	return c.code
}

// sockErrName is the error.code Node's socket 'error' event carries.
func sockErrName(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return ""
	}
	switch {
	case errno == syscall.ECONNRESET || errno == 10054: // WSAECONNRESET
		return "ECONNRESET"
	case errno == syscall.EPIPE:
		return "EPIPE"
	case errno == syscall.ETIMEDOUT || errno == 10060:
		return "ETIMEDOUT"
	case errno == syscall.EHOSTUNREACH || errno == 10065:
		return "EHOSTUNREACH"
	}
	return errno.Error()
}

func (l *LanDirect) onConnection(ws *websocket.Conn, from string) {
	ctx, cancel := context.WithCancel(l.stopCtx)
	c := &lanConn{ws: ws, out: newWSWriter(), ctx: ctx, cancel: cancel}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		cancel()
		_ = ws.CloseNow()
		return
	}
	internet := fromInternet(from)
	if internet && l.pendingInternetLocked() >= lanMaxPendingInternet {
		l.mu.Unlock()
		cancel()
		_ = ws.Close(closeTryAgainLater, "Too many connections")
		return
	}
	c.internet = internet
	l.conns[c] = struct{}{}
	n := len(l.conns)
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.conns, c)
		l.mu.Unlock()
		c.out.close()
		_ = ws.CloseNow()
		cancel()
	}()
	// wss.clients already includes this socket.
	if n > lanMaxConnections {
		_ = ws.Close(closeTryAgainLater, "Too many connections")
		return
	}
	openedAt := time.Now()
	l.cfg.Log.Log("log", "LAN direct: phone connected from "+from)
	go c.out.run(ctx, ws)

	responder := NewResponder(ResponderConfig{
		Code:      l.cfg.Code,
		LocalAddr: l.cfg.LocalAddr,
		Host:      lanHost{Host: l.cfg.Host, l: l},
		Phone:     true,
		Send: func(data []byte, text bool) {
			typ := websocket.MessageBinary
			if text {
				typ = websocket.MessageText
			}
			c.out.enqueue(typ, append([]byte(nil), data...))
		},
		Drain: func(dctx context.Context) {
			for c.out.buffered() > lanBackpressureLimit {
				select {
				case <-dctx.Done():
					return
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		},
		OnError: func(msg string) {
			log.Printf("[LanDirect] E2E tunnel error: %s", msg)
			c.close(0, "")
		},
	})
	c.resp.Store(responder)
	defer responder.Destroy()

	// A socket that has not finished the handshake in time is dropped, so
	// strangers from the internet can't hold the slots the phone needs.
	deadline := time.NewTimer(lanHandshakeDeadline)
	go func() {
		defer deadline.Stop()
		select {
		case <-ctx.Done():
		case <-deadline.C:
			if responder.Ready() {
				return
			}
			l.cfg.Log.Log("log", "LAN direct: "+from+" did not finish the handshake; closed")
			c.terminate()
		}
	}()

	// The ping: a socket that did not answer the last one is terminated.
	go func() {
		t := time.NewTicker(lanPingInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, pcancel := context.WithTimeout(ctx, lanPingInterval)
				err := ws.Ping(pctx)
				pcancel()
				if err != nil && ctx.Err() == nil {
					c.terminate()
					return
				}
			}
		}
	}()

	var endErr error
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			endErr = err
			break
		}
		responder.OnMessage(data, typ == websocket.MessageText)
	}
	code := c.closedCode()
	why := ""
	if code == 0 {
		code = int(websocket.CloseStatus(endErr))
		if code < 0 {
			code = 1006
			if name := sockErrName(endErr); name != "" {
				if name == "ECONNRESET" {
					why = ", reset by the phone"
				} else {
					why = ", " + name
				}
			}
		}
	}
	secs := math.Round(time.Since(openedAt).Seconds())
	l.cfg.Log.Log("log", fmt.Sprintf("LAN direct: phone %s left after %ss (code %d%s)", from, jsonx.FormatNumber(secs), code, why))
}

// lanHost is the responder's host with this server's candidates.
type lanHost struct {
	Host
	l *LanDirect
}

func (h lanHost) LAN(context.Context) (string, error) { return h.l.CandidatesJSON(), nil }

// RTC answers an offer sent over this very road too: a phone on the LAN
// socket has no use for it, but a test does.
func (h lanHost) RTC(ctx context.Context, body []byte) (int, string) {
	return rtcAnswerJSON(ctx, body, h.l.AnswerRTC)
}

func (h lanHost) Handoff(ctx context.Context, path, method string, body []byte) (int, string, error) {
	if h.Host == nil {
		return 0, "", errors.New("no host")
	}
	return h.Host.Handoff(ctx, path, method, body)
}

func (h lanHost) HandoffWS(ctx context.Context, path string) (*websocket.Conn, *http.Response, error) {
	if h.Host == nil {
		return nil, nil, errors.New("no host")
	}
	return h.Host.HandoffWS(ctx, path)
}
