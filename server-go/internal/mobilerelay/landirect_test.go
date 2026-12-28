package mobilerelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/relaye2e"
)

func ad(name string, addrs ...string) lanAdapter { return lanAdapter{Name: name, IPv4: addrs} }

// The cases of electron/lan-direct-server.test.ts.
func TestLanHostsMatchesNode(t *testing.T) {
	eq := func(got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	eq(lanHostsOf("HOME-PC", []lanAdapter{
		ad("Mihomo", "198.18.0.1"),
		ad("Tailscale", "169.254.83.107"),
		ad("VMware Network Adapter VMnet1", "192.168.127.1"),
		ad("VMware Network Adapter VMnet8", "192.168.128.1"),
		ad("WLAN", "192.168.0.108"),
		ad("vEthernet (WSL)", "172.20.32.1"),
	}), "HOME-PC.local", "192.168.0.108")
	eq(lanHostsOf("mac.local", []lanAdapter{ad("en1", "10.0.0.5"), ad("en0", "192.168.1.9"), ad("bridge100", "192.168.64.1")}),
		"mac.local", "192.168.1.9", "10.0.0.5")
	eq(lanHostsOf("vm", []lanAdapter{ad("VMware Network Adapter VMnet8", "192.168.128.1")}), "vm.local", "192.168.128.1")
	eq(lanHostsOf("host.example.com", []lanAdapter{{Name: "lo0", Internal: true, IPv4: []string{"10.0.0.1"}}}), "host.local")
	eq(lanHostsOf("", []lanAdapter{ad("en0", "172.16.0.2", "172.32.0.2", "8.8.8.8")}), "172.16.0.2")

	ifs := []lanAdapter{ad("en0", "192.168.1.9"), ad("utun4", "100.101.7.3"), ad("tailscale0", "100.64.0.1", "100.101.7.3"), ad("wan", "100.128.0.1")}
	eq(tailnetHostsOf(ifs), "100.101.7.3", "100.64.0.1")
	eq(lanHostsOf("mac", ifs), "mac.local", "192.168.1.9")
	eq(tailnetHostsOf([]lanAdapter{ad("en0", "192.168.1.9")}))
}

// A phone on the same virtual network as the computer (EasyTier, ZeroTier,
// WireGuard) gets its address there, apart from the LAN ones; a proxy's TUN
// and VM bridges stay out (X: databottle). The cases of
// electron/lan-direct-server.test.ts.
func TestMeshHostsMatchesNode(t *testing.T) {
	eq := func(got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	net4 := func(name string, bits int, addrs ...string) lanAdapter {
		a := ad(name, addrs...)
		for range addrs {
			a.Bits = append(a.Bits, bits)
		}
		return a
	}
	far := func(ifs ...lanAdapter) []string { return farHostsOf(ifs, lanHostsOf("pc", ifs)) }
	wlan := net4("WLAN", 24, "192.168.0.108")

	// EasyTier on Windows, macOS and Linux.
	eq(far(wlan, net4("et_1", 24, "10.126.126.3")), "10.126.126.3")
	eq(lanHostsOf("pc", []lanAdapter{wlan, net4("et_1", 24, "10.126.126.3")}), "pc.local", "192.168.0.108")
	eq(far(net4("en0", 24, "192.168.1.9"), net4("utun6", 24, "10.126.126.3")), "10.126.126.3")
	eq(far(net4("eth0", 24, "192.168.1.9"), net4("tun0", 16, "10.144.0.2")), "10.144.0.2")
	// Others, whose names say whose they are: any prefix.
	eq(far(wlan, net4("ZeroTier One [8056c2e21c000001]", 16, "10.147.17.5")), "10.147.17.5")
	eq(far(wlan, net4("ztabcdefgh", 24, "10.147.17.5"), net4("feth4823", 24, "10.147.18.5")), "10.147.17.5", "10.147.18.5")
	eq(far(wlan, net4("nebula1", 32, "10.42.0.7")), "10.42.0.7")
	eq(far(wlan, net4("wg0", 24, "10.8.0.2")), "10.8.0.2")
	// Tailscale first, and nothing twice.
	eq(far(wlan, net4("utun6", 24, "10.126.126.3"), net4("utun4", 32, "100.101.7.3")), "100.101.7.3", "10.126.126.3")

	// A proxy's TUN, a VPN to the internet, VMs and containers.
	eq(far(wlan, net4("tun0", 30, "172.19.0.1"), net4("utun5", 28, "172.18.0.1"), net4("utun7", 32, "10.2.0.2"),
		net4("Mihomo", 16, "198.18.0.1"), net4("clash", 16, "172.20.0.1"), net4("docker0", 16, "172.17.0.1"),
		net4("vEthernet (WSL)", 20, "172.20.32.1"), net4("bridge100", 24, "192.168.64.1")))
	eq(far(wlan, ad("tun0", "10.144.0.2"))) // no prefix known
	eq(far(lanAdapter{Name: "utun6", Internal: true, IPv4: []string{"10.0.0.1"}, Bits: []int{24}}))

	// The only network there is: it is among the LAN addresses already.
	alone := []lanAdapter{net4("et_1", 24, "10.126.126.3")}
	eq(lanHostsOf("pc", alone), "pc.local", "10.126.126.3")
	eq(far(alone...))
}

// lanAdapters gives every IPv4 address its prefix length.
func TestLanAdaptersPrefix(t *testing.T) {
	for _, a := range lanAdapters() {
		if len(a.Bits) != len(a.IPv4) {
			t.Fatalf("%+v", a)
		}
		for i, addr := range a.IPv4 {
			if addr == "127.0.0.1" && a.Bits[i] != 8 {
				t.Fatalf("loopback is a /%d", a.Bits[i])
			}
		}
	}
}

// network.tailnetAddress: a tailnet run in user space by a proxy app has no
// adapter to find, so its address is typed (Discord: Wakkana).
func TestManualTailnetHosts(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                    "",
		"100.88.1.2":                          "100.88.1.2",
		" 100.88.1.2 ,mac.tail12ab.ts.net.  ": "100.88.1.2,mac.tail12ab.ts.net",
		"100.88.1.2，100.88.1.3;100.88.1.2\n":  "100.88.1.2,100.88.1.3",
		"http://100.88.1.2 100.88.1.2:23001":  "",
		"fd7a:115c:a1e0::1 [100.88.1.4]":      "100.88.1.4",
	} {
		st := jsonx.NewRecord(1)
		n := jsonx.NewRecord(1)
		n.Set("tailnetAddress", raw)
		st.Set("network", n)
		if got := strings.Join(ManualTailnetHosts(st), ","); got != want {
			t.Fatalf("%q: got %q want %q", raw, got, want)
		}
	}
	if ManualTailnetHosts(nil) != nil || ManualTailnetHosts(jsonx.NewRecord(0)) != nil {
		t.Fatal("unset")
	}
}

func TestUfwEnabled(t *testing.T) {
	for conf, want := range map[string]bool{
		"# comment\nENABLED=yes\nLOGLEVEL=low\n": true,
		`ENABLED="yes"`:                          true,
		"ENABLED=no\n":                           false,
		"#ENABLED=yes\n":                         false,
	} {
		if ufwEnabled(conf) != want {
			t.Fatalf("%q", conf)
		}
	}
}

func TestDetectLinuxFirewall(t *testing.T) {
	oldGoos, oldConf, oldFD := goos, ufwConfPath, linuxFirewalldActive
	t.Cleanup(func() { goos, ufwConfPath, linuxFirewalldActive = oldGoos, oldConf, oldFD })
	goos = "linux"
	dir := t.TempDir()
	ufwConfPath = filepath.Join(dir, "ufw.conf")
	fd := false
	linuxFirewalldActive = func(context.Context) bool { return fd }
	if got := detectLinuxFirewall(context.Background()); got != "" {
		t.Fatalf("none: %q", got)
	}
	fd = true
	if got := detectLinuxFirewall(context.Background()); got != "firewalld" {
		t.Fatalf("firewalld: %q", got)
	}
	_ = os.WriteFile(ufwConfPath, []byte("ENABLED=yes\n"), 0o644)
	if got := detectLinuxFirewall(context.Background()); got != "ufw" {
		t.Fatalf("ufw: %q", got)
	}
	goos = "darwin"
	if got := detectLinuxFirewall(context.Background()); got != "" {
		t.Fatalf("darwin: %q", got)
	}
}

func TestUpgradeStaleWindowsRuleOnceAndDeclined(t *testing.T) {
	dir := t.TempDir()
	declined := filepath.Join(dir, "lan-firewall-tailnet-declined")
	calls := 0
	cancelled := func(context.Context, string, string) error { calls++; return io.EOF }
	staleRuleUpgradeTried.Store(false)
	t.Cleanup(func() { staleRuleUpgradeTried.Store(false) })
	ctx := context.Background()
	if upgradeStaleWindowsRule(ctx, "x.exe", "23019", declined, cancelled) || calls != 1 {
		t.Fatal("first try")
	}
	if upgradeStaleWindowsRule(ctx, "x.exe", "23019", declined, cancelled) || calls != 1 {
		t.Fatal("once per process")
	}
	if _, err := os.Stat(declined); err == nil {
		t.Fatal("a failure that was not a decline is not remembered")
	}
	staleRuleUpgradeTried.Store(false)
	decline := func(context.Context, string, string) error { calls++; return errString("cancelled") }
	if upgradeStaleWindowsRule(ctx, "x.exe", "23019", declined, decline) || calls != 2 {
		t.Fatal("decline")
	}
	b, err := os.ReadFile(declined)
	if err != nil || !strings.HasSuffix(string(b), "Z\n") {
		t.Fatalf("marker %q %v", b, err)
	}
	staleRuleUpgradeTried.Store(false)
	if upgradeStaleWindowsRule(ctx, "x.exe", "23019", declined, decline) || calls != 2 {
		t.Fatal("a declined prompt is never asked again")
	}
	staleRuleUpgradeTried.Store(false)
	_ = os.Remove(declined)
	if !upgradeStaleWindowsRule(ctx, "x.exe", "23019", declined, func(context.Context, string, string) error { calls++; return nil }) || calls != 3 {
		t.Fatal("upgrade")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// lanFixture pins the adapters, the host name and the listener.
func lanFixture(t *testing.T) {
	oldListen, oldAd, oldHost, oldGoos := lanListen, lanAdapters, lanHostname, goos
	t.Cleanup(func() { lanListen, lanAdapters, lanHostname, goos = oldListen, oldAd, oldHost, oldGoos })
	lanListen = func(port int) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
	lanAdapters = func() []lanAdapter {
		return []lanAdapter{ad("en0", "192.168.1.9"), ad("utun4", "100.101.7.3")}
	}
	lanHostname = func() string { return "mac" }
	goos = "darwin" // no firewall check
}

func readLog(t *testing.T, file string) string {
	b, _ := os.ReadFile(file)
	return string(b)
}

func waitLog(t *testing.T, file, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := readLog(t, file)
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("log lacks %q:\n%s", want, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// lanPhone drives the phone side (initiator) over a real socket.
type lanPhone struct {
	ws     *websocket.Conn
	s      *relaye2e.Session
	frames chan *jsonx.Object
	ready  chan struct{}
	errs   chan string
	done   chan error
}

func dialLanPhone(t *testing.T, port int, code string) *lanPhone {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+strconv.Itoa(port)+"/__alma_e2e__?v=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(64 << 20)
	p := &lanPhone{ws: ws, frames: make(chan *jsonx.Object, 256), ready: make(chan struct{}), errs: make(chan string, 8), done: make(chan error, 1)}
	var once sync.Once
	p.s = relaye2e.NewSession(relaye2e.Options{
		Role: relaye2e.Initiator, Code: code, StreamedBodies: true, ResponseWindow: true,
		Send: func(data []byte, text bool) {
			typ := websocket.MessageBinary
			if text {
				typ = websocket.MessageText
			}
			_ = ws.Write(context.Background(), typ, data)
		},
		OnReady: func() { once.Do(func() { close(p.ready) }) },
		OnFrame: func(f *jsonx.Object) { p.frames <- f },
		OnError: func(msg string) { p.errs <- msg },
	})
	go func() {
		for {
			typ, data, err := ws.Read(context.Background())
			if err != nil {
				p.done <- err
				return
			}
			p.s.OnMessage(data, typ == websocket.MessageText)
		}
	}()
	if err := p.s.Start(); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *lanPhone) next(t *testing.T, typ string) *jsonx.Object {
	t.Helper()
	for {
		select {
		case f := <-p.frames:
			if f.Val("t") == typ {
				return f
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no inner %s", typ)
		}
	}
}

func TestLanDirectTunnel(t *testing.T) {
	lanFixture(t)
	logFile := filepath.Join(t.TempDir(), "mobile-relay.log")
	lg := &Logger{}
	lg.SetFile(logFile)
	local := localServer(t)
	l := NewLanDirect(LanDirectConfig{Code: "lan-code", LocalAddr: local, Host: &fakeHost{}, Log: lg})
	if l.Candidates() != nil || l.CandidatesJSON() != "null" {
		t.Fatal("candidates before start")
	}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Stop)
	port := l.Port()
	if port == 0 {
		t.Fatal("no port")
	}
	ps := strconv.Itoa(port)
	waitLog(t, logFile, "LAN direct listening on tcp/"+ps+" (mac.local, 192.168.1.9, 100.101.7.3)")
	wantLAN := `{"port":` + ps + `,"hosts":["mac.local","192.168.1.9"],"tailnet":["100.101.7.3"]}`
	if got := l.CandidatesJSON(); got != wantLAN {
		t.Fatalf("candidates %s", got)
	}
	// Addresses typed in Settings come first, the adapters' after, once each.
	l.cfg.Tailnet = func() []string { return []string{"100.88.1.2", "100.101.7.3"} }
	if got, want := l.CandidatesJSON(), `{"port":`+ps+`,"hosts":["mac.local","192.168.1.9"],"tailnet":["100.88.1.2","100.101.7.3"]}`; got != want {
		t.Fatalf("typed tailnet %s", got)
	}
	l.cfg.Tailnet = nil

	// Plain HTTP: an empty 404; another upgrade path: the socket is dropped.
	res, err := http.Get("http://127.0.0.1:" + ps + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 404 || len(body) != 0 || res.Header.Get("Content-Length") != "0" {
		t.Fatalf("plain %d %q %v", res.StatusCode, body, res.Header)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+ps+"/other", nil); err == nil {
		c.CloseNow()
		t.Fatal("other upgrade path accepted")
	}

	p := dialLanPhone(t, port, "lan-code")
	select {
	case <-p.ready:
	case m := <-p.errs:
		t.Fatalf("phone: %s", m)
	case <-time.After(5 * time.Second):
		t.Fatal("handshake never finished")
	}
	waitLog(t, logFile, "LAN direct: phone connected from 127.0.0.1")
	// The candidates come from this server, not the host.
	p.s.SendFrame(frameOf("t", "hreq", "id", "1", "method", "GET", "path", "/__alma_lan__?x=1", "headers", jsonx.NewObject()))
	if f := p.next(t, "hres"); f.Val("status") != 200.0 {
		t.Fatalf("lan %s", jsonx.Marshal(f))
	}
	if b := p.next(t, "hchunk").Val("b").([]byte); string(b) != wantLAN {
		t.Fatalf("lan %q", b)
	}
	p.next(t, "hend")
	// Other requests reach the local API.
	p.s.SendFrame(frameOf("t", "hreq", "id", "2", "method", "GET", "path", "/hello", "headers", jsonx.NewObject()))
	p.next(t, "hres")
	if b := p.next(t, "hchunk").Val("b").([]byte); !strings.HasPrefix(string(b), "hi ") {
		t.Fatalf("hello %q", b)
	}
	p.next(t, "hend")
	_ = p.ws.Close(websocket.StatusNormalClosure, "")
	waitLog(t, logFile, "LAN direct: phone 127.0.0.1 left after 0s (code 1000)")
}

func TestLanDirectWrongCodeNeverReady(t *testing.T) {
	lanFixture(t)
	l := NewLanDirect(LanDirectConfig{Code: "right", LocalAddr: localServer(t), Host: &fakeHost{}, Log: &Logger{}})
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Stop)
	p := dialLanPhone(t, l.Port(), "wrong")
	select {
	case <-p.ready:
		t.Fatal("ready with the wrong code")
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("never closed")
	}
}

func TestLanDirectConnectionCapAndStop(t *testing.T) {
	lanFixture(t)
	l := NewLanDirect(LanDirectConfig{Code: "c", LocalAddr: localServer(t), Host: &fakeHost{}, Log: &Logger{}})
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws://127.0.0.1:" + strconv.Itoa(l.Port()) + "/__alma_e2e__"
	var open []*websocket.Conn
	for i := 0; i < lanMaxConnections; i++ {
		c, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		l.mu.Lock()
		n := len(l.conns)
		l.mu.Unlock()
		if n == lanMaxConnections {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("conns %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	extra, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = extra.Read(ctx)
	if websocket.CloseStatus(err) != closeTryAgainLater {
		t.Fatalf("17th: %v", err)
	}
	// Stop closes every phone socket and the listener.
	l.Stop()
	for _, c := range open {
		if _, _, err := c.Read(ctx); err == nil {
			t.Fatal("socket still open after Stop")
		}
	}
	if l.Port() != 0 || l.Candidates() != nil {
		t.Fatal("still listening")
	}
}

func TestLanDirectFallsBackWhenPreferredPortTaken(t *testing.T) {
	lanFixture(t)
	var asked []int
	lanListen = func(port int) (net.Listener, error) {
		asked = append(asked, port)
		if port == LanDirectPreferredPort {
			return nil, &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
		}
		return net.Listen("tcp4", "127.0.0.1:0")
	}
	l := NewLanDirect(LanDirectConfig{Code: "c", Log: &Logger{}})
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	if len(asked) != 2 || asked[0] != LanDirectPreferredPort || asked[1] != 0 || l.Port() == 0 {
		t.Fatalf("asked %v port %d", asked, l.Port())
	}
	// Any other listen error is the start's error.
	lanListen = func(int) (net.Listener, error) { return nil, io.ErrUnexpectedEOF }
	if err := NewLanDirect(LanDirectConfig{Code: "c", Log: &Logger{}}).Start(); err != io.ErrUnexpectedEOF {
		t.Fatalf("err %v", err)
	}
}

func TestLanDirectFirewallStore(t *testing.T) {
	lanFixture(t)
	l := NewLanDirect(LanDirectConfig{Code: "c", Log: &Logger{}})
	if _, _, ok := l.FirewallTarget(); ok {
		t.Fatal("target before start")
	}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	port, inst, ok := l.FirewallTarget()
	if !ok || port != l.Port() {
		t.Fatal("target")
	}
	if l.StoreFirewall(inst+1, "windows") || l.Firewall() != "" {
		t.Fatal("another server's result was stored")
	}
	if !l.StoreFirewall(inst, "windows") || l.Firewall() != "windows" {
		t.Fatal("not stored")
	}
	l.Stop()
	if l.Firewall() != "" || l.StoreFirewall(inst, "windows") {
		t.Fatal("after stop")
	}
}
