package herdr

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestRemoteSilentHostRecoversOnQuickRetry verifies that a host briefly silent
// on the first relay dial (e.g. mid-reconnect across a NAT blip or wake)
// succeeds on the single quick retry instead of returning an immediate 502.
func TestRemoteSilentHostRecoversOnQuickRetry(t *testing.T) {
	rmtShorten(t)
	savedSilentRetry := rmtSilentRetry
	rmtSilentRetry = 20 * time.Millisecond
	defer func() { rmtSilentRetry = savedSilentRetry }()

	code := strings.Repeat("f", 43)
	const id = "0123456789abcd0f"
	relay := newRmtFake(t, code)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			// First dial: open WebSocket but stay silent so RemoteClient hits HelloTimeout.
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			for {
				if _, _, err := conn.Read(r.Context()); err != nil {
					return
				}
			}
		}
		relay.serve(w, r)
	}))
	defer srv.Close()

	origSrv := relay.srv
	relay.srv = srv
	defer func() { relay.srv = origSrv }()

	m := rmtHostsFor(t, relay, id, false, nil)
	if err := m.Connect(id); err != nil {
		t.Fatalf("expected recovery on quick silent retry, got: %v", err)
	}
	st := rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelReady })
	if st.Route != "relay" {
		t.Fatalf("route = %q, want relay", st.Route)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("relay dials = %d, want 2", got)
	}
}

// TestRemoteTailnetSilentRacedRelayRetriesOnce verifies that when a tailnet
// handshake fails and the raced relay got RemoteHostSilentError, dial() still
// performs the single quick relay retry (recovering if the host answers, and
// capping at 2 relay attempts if the host stays silent).
func TestRemoteTailnetSilentRacedRelayRetriesOnce(t *testing.T) {
	rmtShorten(t)
	savedSilentRetry := rmtSilentRetry
	rmtSilentRetry = 20 * time.Millisecond
	defer func() { rmtSilentRetry = savedSilentRetry }()

	// Tailnet server that accepts TCP but closes without answering the handshake.
	deadTailnet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadTailnet.Close()
	port := deadTailnet.Listener.Addr().String()
	port = port[strings.LastIndex(port, ":")+1:]
	lan := `{"port":` + port + `,"hosts":["192.0.2.1"],"tailnet":["127.0.0.1"]}`

	t.Run("recovers on relay retry after raced silent error", func(t *testing.T) {
		code := strings.Repeat("g", 43)
		const id = "0123456789abcd10"
		relay := newRmtFake(t, code)
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				for {
					if _, _, err := conn.Read(r.Context()); err != nil {
						return
					}
				}
			}
			relay.serve(w, r)
		}))
		defer srv.Close()
		origSrv := relay.srv
		relay.srv = srv
		defer func() { relay.srv = origSrv }()

		m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
			if len(c.Tailnet) > 0 {
				return c.Tailnet[0]
			}
			return ""
		})
		file := `{"` + RemoteCandidateKey(code) + `":` + lan + `}`
		if err := os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := m.Connect(id); err != nil {
			t.Fatalf("expected recovery via relay retry, got: %v", err)
		}
		st := rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelReady })
		if st.Route != "relay" {
			t.Fatalf("route = %q, want relay", st.Route)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("relay dials = %d, want 2 (1 raced + 1 retry)", got)
		}
	})

	t.Run("stops after 1 retry when host stays silent", func(t *testing.T) {
		code := strings.Repeat("h", 43)
		const id = "0123456789abcd11"
		relay := newRmtFake(t, code)
		relay.mu.Lock()
		relay.silent = true
		relay.mu.Unlock()

		m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
			if len(c.Tailnet) > 0 {
				return c.Tailnet[0]
			}
			return ""
		})
		file := `{"` + RemoteCandidateKey(code) + `":` + lan + `}`
		if err := os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}

		tun, err := m.tunnelFor(id)
		if err != nil {
			t.Fatal(err)
		}
		err = tun.Connect()
		if err == nil || err.Error() != RemoteHostSilentError {
			t.Fatalf("err = %v, want %q", err, RemoteHostSilentError)
		}
		if n := len(relay.dialled()); n != 2 {
			t.Fatalf("relay dials = %d, want 2 (1 raced + 1 retry)", n)
		}
	})
}

// TestRemoteHostRestartDoesNotLockOutLanDirect reproduces the exact outage seen
// when a LAN host restarts (e.g. for an update) while it is not registered on
// the relay (502 host_unreachable): previously dialDirect recorded a 180s
// lanFailure even though dialRelay also failed, trapping every request for 3
// minutes on the dead relay while the host was already back on the LAN.
func TestRemoteHostRestartDoesNotLockOutLanDirect(t *testing.T) {
	rmtShorten(t)
	savedRetry := rmtRelayRetry
	rmtRelayRetry = nil // immediate fail on first Connect so we test the follow-up Connect
	defer func() { rmtRelayRetry = savedRetry }()

	code := strings.Repeat("m", 43)
	const id = "0123456789abcd12"

	// Relay always answers 502 (host not connected to relay).
	deadRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadRelay.Close()
	relay := newRmtFake(t, code)
	origSrv := relay.srv
	relay.srv = deadRelay
	defer func() { relay.srv = origSrv }()

	lanHost := newRmtFake(t, code)
	lanPort := lanHost.srv.Listener.Addr().(*net.TCPAddr).Port
	lan := `{"port":` + strconv.Itoa(lanPort) + `,"hosts":["127.0.0.1"]}`
	lanHost.mu.Lock()
	lanHost.lan = lan
	lanHost.mu.Unlock()

	var lanUp atomic.Bool
	lanUp.Store(false) // host mid-restart

	m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
		if lanUp.Load() && c.Port == lanPort && len(c.Hosts) > 0 {
			return c.Hosts[0]
		}
		return ""
	})
	file := `{"` + RemoteCandidateKey(code) + `":` + lan + `}`
	if err := os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}

	tun, err := m.tunnelFor(id)
	if err != nil {
		t.Fatal(err)
	}
	// First connect while host is restarting: both LAN and relay fail.
	if err := tun.Connect(); err == nil || !strings.Contains(err.Error(), "isn't connected to") {
		t.Fatalf("expected relay offline error while host down, got: %v", err)
	}

	// Host finishes restarting seconds later (well within rmtLanFailureMemory = 180s).
	lanUp.Store(true)
	if err := tun.Connect(); err != nil {
		t.Fatalf("expected immediate LAN recovery after host restart, got: %v", err)
	}
	st, _ := m.Status(id)
	if st.State != TunnelReady || st.Route != "direct" {
		t.Fatalf("status = %+v, want ready/direct", st)
	}
}

// TestRemoteRelayFailureFallsBackToDirect verifies that when temporary failure
// memory (lanFailures, badHosts, or tailnetSlow) skipped direct on entry, a
// failing relay immediately falls back to direct within the same Connect call.
func TestRemoteRelayFailureFallsBackToDirect(t *testing.T) {
	rmtShorten(t)
	savedRetry := rmtRelayRetry
	rmtRelayRetry = nil
	defer func() { rmtRelayRetry = savedRetry }()

	code := strings.Repeat("n", 43)
	const id = "0123456789abcd13"

	deadRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadRelay.Close()
	relay := newRmtFake(t, code)
	origSrv := relay.srv
	relay.srv = deadRelay
	defer func() { relay.srv = origSrv }()

	lanHost := newRmtFake(t, code)
	lanPort := lanHost.srv.Listener.Addr().(*net.TCPAddr).Port
	lan := `{"port":` + strconv.Itoa(lanPort) + `,"hosts":["127.0.0.1"]}`
	lanHost.mu.Lock()
	lanHost.lan = lan
	lanHost.mu.Unlock()

	m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
		if c.Port == lanPort && len(c.Hosts) > 0 {
			return c.Hosts[0]
		}
		return ""
	})
	file := `{"` + RemoteCandidateKey(code) + `":` + lan + `}`
	if err := os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}

	tun, err := m.tunnelFor(id)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-populate lanFailures and badHosts to simulate recent direct failure.
	tun.failedHere("lan-a")
	tun.noteBad("lan-a", "127.0.0.1")

	if err := tun.Connect(); err != nil {
		t.Fatalf("expected direct fallback after relay 502, got: %v", err)
	}
	st, _ := m.Status(id)
	if st.State != TunnelReady || st.Route != "direct" {
		t.Fatalf("status = %+v, want ready/direct", st)
	}
}

// TestRemoteRelayRetriesRecoverOnDirectWhenHostReturns verifies that if a host
// comes back on LAN while dialRelay is retrying a failing relay, the very same
// Connect succeeds over direct instead of surfacing a 502 error.
func TestRemoteRelayRetriesRecoverOnDirectWhenHostReturns(t *testing.T) {
	rmtShorten(t)
	savedRetry := rmtRelayRetry
	rmtRelayRetry = []time.Duration{10 * time.Millisecond}
	defer func() { rmtRelayRetry = savedRetry }()

	code := strings.Repeat("p", 43)
	const id = "0123456789abcd14"

	var relayHits atomic.Int32
	var lanUp atomic.Bool
	deadRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if relayHits.Add(1) >= 2 {
			// Host finished restarting during relay retries.
			lanUp.Store(true)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadRelay.Close()
	relay := newRmtFake(t, code)
	origSrv := relay.srv
	relay.srv = deadRelay
	defer func() { relay.srv = origSrv }()

	lanHost := newRmtFake(t, code)
	lanPort := lanHost.srv.Listener.Addr().(*net.TCPAddr).Port
	lan := `{"port":` + strconv.Itoa(lanPort) + `,"hosts":["127.0.0.1"]}`
	lanHost.mu.Lock()
	lanHost.lan = lan
	lanHost.mu.Unlock()

	m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
		if lanUp.Load() && c.Port == lanPort && len(c.Hosts) > 0 {
			return c.Hosts[0]
		}
		return ""
	})
	file := `{"` + RemoteCandidateKey(code) + `":` + lan + `}`
	if err := os.WriteFile(filepath.Join(m.cfg.DataDir, rmtLanFile), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}

	tun, err := m.tunnelFor(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := tun.Connect(); err != nil {
		t.Fatalf("expected direct fallback to catch host back on LAN, got: %v", err)
	}
	st, _ := m.Status(id)
	if st.State != TunnelReady || st.Route != "direct" {
		t.Fatalf("status = %+v, want ready/direct", st)
	}
}

func TestRemoteWakeClearsDirectFailureMemory(t *testing.T) {
	var mu sync.Mutex
	tun := NewRemoteTunnel(RemoteTunnelDeps{
		Network: func() RemoteNetwork { return RemoteNetwork{Local: true, Key: "lan-a"} },
	})
	tun.failedHere("lan-a")
	tun.noteBad("lan-a", "10.0.0.2")
	tun.mu.Lock()
	tun.tailnetSlow["lan-a"] = time.Now()
	tun.mu.Unlock()

	tun.Wake()

	mu.Lock()
	defer mu.Unlock()
	tun.mu.Lock()
	defer tun.mu.Unlock()
	if len(tun.lanFailures) != 0 || len(tun.badHosts) != 0 || len(tun.tailnetSlow) != 0 {
		t.Fatalf("Wake did not clear direct failure memory: lan=%d bad=%d slow=%d", len(tun.lanFailures), len(tun.badHosts), len(tun.tailnetSlow))
	}
}
