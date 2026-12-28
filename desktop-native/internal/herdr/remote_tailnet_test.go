package herdr

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// rmtCacheHosts is a RemoteHosts that only remembers candidates in dir.
func rmtCacheHosts(dir string) *RemoteHosts {
	return NewRemoteHosts(RemoteHostsConfig{
		DataDir: dir,
		Pairing: func(l string) (string, string, bool) {
			o, c, ok := strings.Cut(l, "|")
			return o, c, ok
		},
	})
}

// TestRemoteTailnetCandidatesCached (alma-releases#551): the host's tailnet
// addresses survive GET /__alma_lan__ → herdr-remote-lan.json → the next
// launch, and a file written before they existed still loads.
func TestRemoteTailnetCandidatesCached(t *testing.T) {
	dir := t.TempDir()
	const link = "http://relay.invalid|" + "codecodecodecodecodecodecodecodecodecodecod"
	m := rmtCacheHosts(dir)
	defer m.Close()
	tun, err := m.makeTunnel(link, "Studio")
	if err != nil {
		t.Fatal(err)
	}
	lan := RemoteParseLan([]byte(`{"port":23019,"hosts":["mac.local","192.168.1.9"],"tailnet":["100.101.7.3"]}`))
	tun.deps.SaveCandidates(lan)
	b, err := os.ReadFile(filepath.Join(dir, rmtLanFile))
	if err != nil || !strings.Contains(string(b), `"tailnet":["100.101.7.3"]`) {
		t.Fatalf("lan file %s %v", b, err)
	}

	m2 := rmtCacheHosts(dir)
	defer m2.Close()
	tun2, err := m2.makeTunnel(link, "Studio")
	if err != nil {
		t.Fatal(err)
	}
	got := tun2.deps.LoadCandidates()
	if got == nil || got.Port != 23019 || len(got.Hosts) != 2 || len(got.Tailnet) != 1 || got.Tailnet[0] != "100.101.7.3" {
		t.Fatalf("loaded %+v", got)
	}

	// A file from before the tailnet: LAN hosts only, still good.
	code := strings.SplitN(link, "|", 2)[1]
	old := `{"` + RemoteCandidateKey(code) + `":{"port":23019,"hosts":["mac.local","192.168.1.9"]}}`
	if err := os.WriteFile(filepath.Join(dir, rmtLanFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := rmtCacheHosts(dir)
	defer m3.Close()
	tun3, err := m3.makeTunnel(link, "Studio")
	if err != nil {
		t.Fatal(err)
	}
	if got := tun3.deps.LoadCandidates(); got == nil || len(got.Hosts) != 2 || got.Tailnet != nil {
		t.Fatalf("old file %+v", got)
	}
}

// TestRemoteTailnetGate: a computer whose only private-looking address is
// its Tailscale one (a hotspot or public address beside it) is still on a
// network where the host may answer, so the direct probe runs.
func TestRemoteTailnetGate(t *testing.T) {
	ip := net.ParseIP
	cases := []struct {
		addrs []rmtIfAddr
		local bool
	}{
		{[]rmtIfAddr{{"en0", ip("203.0.113.7")}, {"utun4", ip("100.88.1.2")}}, true},
		{[]rmtIfAddr{{"utun4", ip("100.88.1.2")}}, true},
		{[]rmtIfAddr{{"en0", ip("192.168.1.4")}}, true},
		{[]rmtIfAddr{{"en0", ip("203.0.113.7")}, {"en0", ip("fe80::1")}}, false},
		{[]rmtIfAddr{{"en0", ip("100.128.0.1")}}, false}, // just past 100.64.0.0/10
		{nil, false},
	}
	for i, c := range cases {
		if got := rmtNetworkOf(c.addrs); got.Local != c.local {
			t.Errorf("case %d: %+v", i, got)
		}
	}
	a := rmtNetworkOf([]rmtIfAddr{{"utun4", ip("100.88.1.2")}, {"en0", ip("203.0.113.7")}})
	b := rmtNetworkOf([]rmtIfAddr{{"en0", ip("203.0.113.7")}, {"utun4", ip("100.88.1.2")}})
	if a.Key != b.Key || a.Key == "" || rmtNetworkOf(nil).Key != "offline" {
		t.Fatalf("keys %q %q", a.Key, b.Key)
	}
}

// TestRemoteTailnetProbe: the LAN hosts are probed first on the LAN
// timeout; only when none answers are the tailnet ones probed, and on the
// longer tailnet timeout, so a slow first Tailscale handshake does not
// send the tunnel to the relay for minutes.
func TestRemoteTailnetProbe(t *testing.T) {
	var mu sync.Mutex
	budget := map[string]time.Duration{}
	reachable := map[string]bool{}
	saved := rmtProbeDial
	rmtProbeDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		dl, _ := ctx.Deadline()
		mu.Lock()
		budget[host] = time.Until(dl)
		ok := reachable[host]
		mu.Unlock()
		if !ok {
			return nil, errors.New("unreachable")
		}
		c1, c2 := net.Pipe()
		c2.Close()
		return c1, nil
	}
	t.Cleanup(func() { rmtProbeDial = saved })
	cands := RemoteLan{Port: 23019, Hosts: []string{"mac.local", "192.168.1.9"}, Tailnet: []string{"100.101.7.3"}}

	// Away from home: the LAN misses, the tailnet answers on its own budget.
	reachable["100.101.7.3"] = true
	if h := RemoteFirstReachable(cands, rmtLanProbe); h != "100.101.7.3" {
		t.Fatalf("away %q", h)
	}
	mu.Lock()
	if b := budget["192.168.1.9"]; b > rmtLanProbe {
		t.Errorf("LAN budget %v", b)
	}
	if b := budget["100.101.7.3"]; b <= rmtLanProbe || b > rmtTailnetProbe {
		t.Errorf("tailnet budget %v, want (%v, %v]", b, rmtLanProbe, rmtTailnetProbe)
	}
	mu.Unlock()

	// At home the LAN wins and the tailnet is never dialled.
	mu.Lock()
	reachable["192.168.1.9"] = true
	budget = map[string]time.Duration{}
	mu.Unlock()
	if h := RemoteFirstReachable(cands, rmtLanProbe); h != "192.168.1.9" {
		t.Fatalf("home %q", h)
	}
	mu.Lock()
	if _, ok := budget["100.101.7.3"]; ok {
		t.Error("tailnet probed while the LAN answered")
	}
	mu.Unlock()
}

// TestRemoteTailnetOnlyDialsDirect: on a network that is local only by its
// tailnet address, the remembered tailnet candidate is probed and the
// tunnel goes direct instead of to the relay.
func TestRemoteTailnetOnlyDialsDirect(t *testing.T) {
	tun := NewRemoteTunnel(RemoteTunnelDeps{
		Network: func() RemoteNetwork {
			return rmtNetworkOf([]rmtIfAddr{{"en0", net.ParseIP("203.0.113.7")}, {"utun4", net.ParseIP("100.88.1.2")}})
		},
		LoadCandidates: func() *RemoteLan {
			return &RemoteLan{Port: 23019, Hosts: []string{"192.168.1.9"}, Tailnet: []string{"100.101.7.3"}}
		},
		Probe: func(c RemoteLan, _ time.Duration) string {
			if len(c.Tailnet) == 1 {
				return c.Tailnet[0]
			}
			return ""
		},
		MakeClient: func(directURL string, timeout time.Duration, onState func(state, err string)) *RemoteClient {
			// "" is the relay, raced beside the tailnet while its round
			// trip on this network is unknown.
			if directURL != RemoteLanURL("100.101.7.3", 23019) && directURL != "" {
				t.Errorf("dialled %q", directURL)
			}
			// Nothing listens: the handshake fails, which is enough to see
			// the direct road was taken.
			return NewRemoteClient(RemoteClientOptions{ServerURL: "http://127.0.0.1:1", Code: strings.Repeat("c", 43), DirectURL: "ws://127.0.0.1:1/__alma_e2e__", ConnectTimeout: 200 * time.Millisecond, OnState: onState})
		},
		SaveCandidates: func(*RemoteLan) {},
		Log:            func(string) {},
	})
	defer tun.Close()
	var logs []string
	tun.deps.Log = func(s string) { logs = append(logs, s) }
	if road := tun.dialDirect(tun.epoch); road.c != nil {
		road.c.Close()
	}
	joined := strings.Join(logs, "\n")
	if strings.Contains(joined, "not on a local network") || strings.Contains(joined, "not reachable on the LAN") {
		t.Fatalf("direct skipped: %s", joined)
	}
	if !strings.Contains(joined, "direct handshake with 100.101.7.3") {
		t.Fatalf("logs: %s", joined)
	}
}

// The candidates' tailnet list holds other virtual networks' addresses too;
// only Tailscale's are called Tailscale.
func TestRemoteIsTailscale(t *testing.T) {
	for host, want := range map[string]bool{
		"100.101.7.3":          true,
		"100.64.0.1":           true,
		"mac.tail12ab.ts.net":  true,
		"Mac.Tail12ab.TS.net.": true,
		"10.126.126.3":         false, // EasyTier
		"100.128.0.1":          false,
		"desk.lan":             false,
		"":                     false,
		"ts.net.example.com":   false,
		"192.168.1.9":          false,
		"fd7a:115c:a1e0::1":    false,
	} {
		if got := rmtIsTailscale(host); got != want {
			t.Errorf("%q: %v", host, got)
		}
	}
}

func TestRemoteStatusOnVPN(t *testing.T) {
	tun := NewRemoteTunnel(RemoteTunnelDeps{Network: func() RemoteNetwork { return RemoteNetwork{} }, Log: func(string) {}})
	defer tun.Close()
	at := func(tailnet, vpn bool) TunnelStatus {
		tun.mu.Lock()
		tun.onTailnet, tun.onVPN = tailnet, vpn
		tun.mu.Unlock()
		tun.setStatus(TunnelReady, "direct", "", false)
		return tun.Status()
	}
	if s := at(true, true); !s.Tailnet || !s.VPN {
		t.Fatalf("vpn: %+v", s)
	}
	if s := at(true, false); !s.Tailnet || s.VPN {
		t.Fatalf("tailnet: %+v", s)
	}
	if s := at(false, false); s.Tailnet || s.VPN {
		t.Fatalf("lan: %+v", s)
	}
}
