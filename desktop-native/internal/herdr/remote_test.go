package herdr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

// rmtFake is a host's Alma behind the relay (and its LAN server): the
// responder's handshake, then herdr's routes as a test needs them.
type rmtFake struct {
	code    string
	retired bool
	lan     string // GET /__alma_lan__ body; "" answers 404
	srv     *httptest.Server

	mu       sync.Mutex
	paths    []string // the socket paths dialled
	cancels  chan string
	sessions int
	conns    []*websocket.Conn
	old      bool // answers /api/herdr/info like an Alma before herdr
	lanDelay time.Duration
	// helloDelay holds the handshake back, as a far road does.
	helloDelay time.Duration
	// silent: the socket opens and the host never answers, as through a
	// relay that still holds a sleeping host's registration.
	silent bool
	// replay sends every sealed frame twice and the one before it again,
	// as a relay replaying frames would (yetone/alma-relay#2).
	replay bool
}

// kill drops every tunnel to the host, as a restart or a dead network does.
func (f *rmtFake) kill() {
	f.mu.Lock()
	cs := f.conns
	f.conns = nil
	f.mu.Unlock()
	for _, c := range cs {
		c.CloseNow()
	}
}

func newRmtFake(t *testing.T, code string) *rmtFake {
	f := &rmtFake{code: code, cancels: make(chan string, 8)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *rmtFake) dialled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func (f *rmtFake) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 20)
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.conns = append(f.conns, conn)
	retired := f.retired
	old := f.old
	silent, helloDelay := f.silent, f.helloDelay
	f.mu.Unlock()
	ctx := context.Background()
	if silent {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}
	time.Sleep(helloDelay)
	sess, err := rmtRespond(ctx, conn, f.code, retired)
	if err != nil {
		conn.Close(websocket.StatusPolicyViolation, "handshake")
		return
	}
	f.mu.Lock()
	f.sessions++
	f.mu.Unlock()
	f.mu.Lock()
	replay := f.replay
	f.mu.Unlock()
	var wmu sync.Mutex
	var prev []byte
	send := func(fr rmtFrame) {
		wmu.Lock()
		defer wmu.Unlock()
		sealed := sess.sealFrame(fr)
		_ = conn.Write(ctx, websocket.MessageBinary, sealed)
		if replay {
			_ = conn.Write(ctx, websocket.MessageBinary, sealed)
			if prev != nil {
				_ = conn.Write(ctx, websocket.MessageBinary, prev)
			}
			prev = sealed
		}
	}
	cancelled := map[string]chan struct{}{}
	var cmu sync.Mutex
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		fr, err := sess.openFrame(data)
		if err != nil {
			return
		}
		id := rmtStr(fr["id"])
		switch fr["t"] {
		case "hreq":
			path := rmtStr(fr["path"])
			switch {
			case path == "/__alma_lan__":
				f.mu.Lock()
				lan, delay := f.lan, f.lanDelay
				f.mu.Unlock()
				if delay > 0 {
					go func() {
						time.Sleep(delay)
						send(rmtFrame{"t": "hres", "id": id, "status": 404, "headers": map[string]any{}})
						send(rmtFrame{"t": "hend", "id": id})
					}()
					continue
				}
				if lan == "" {
					send(rmtFrame{"t": "hres", "id": id, "status": 404, "headers": map[string]any{}})
				} else {
					send(rmtFrame{"t": "hres", "id": id, "status": 200, "headers": map[string]any{"content-type": "application/json"}})
					send(rmtFrame{"t": "hchunk", "id": id, "b": []byte(lan)})
				}
				send(rmtFrame{"t": "hend", "id": id})
			case path == "/api/herdr/info" && old:
				send(rmtFrame{"t": "hres", "id": id, "status": 200, "headers": map[string]any{}})
				send(rmtFrame{"t": "hchunk", "id": id, "b": []byte(`<!doctype html>`)})
				send(rmtFrame{"t": "hend", "id": id})
			case path == "/api/herdr/info":
				send(rmtFrame{"t": "hres", "id": id, "status": 200, "headers": map[string]any{"content-type": "application/json", "x-host": "fake"}})
				send(rmtFrame{"t": "hchunk", "id": id, "b": []byte(`{"online":true,`)})
				send(rmtFrame{"t": "hchunk", "id": id, "b": []byte(`"host":"studio"}`)})
				send(rmtFrame{"t": "hend", "id": id})
			case strings.HasPrefix(path, "/api/herdr/sent?"):
				send(rmtFrame{"t": "hres", "id": id, "status": 206, "headers": map[string]any{
					"content-type":   "video/mp4",
					"content-length": "4",
					"content-range":  "bytes 0-3/100",
					"accept-ranges":  "bytes",
				}})
				if rmtStr(fr["method"]) != "HEAD" {
					send(rmtFrame{"t": "hchunk", "id": id, "b": []byte("ftyp")})
				}
				send(rmtFrame{"t": "hend", "id": id})
			case strings.HasPrefix(path, "/api/herdr/echo"):
				hj, _ := json.Marshal(fr["headers"])
				body, _ := fr["b"].([]byte)
				send(rmtFrame{"t": "hres", "id": id, "status": 201, "headers": map[string]any{"x-method": rmtStr(fr["method"]), "x-path": path, "x-headers": string(hj)}})
				if len(body) > 0 {
					send(rmtFrame{"t": "hchunk", "id": id, "b": body})
				}
				send(rmtFrame{"t": "hend", "id": id})
			case path == "/api/herdr/stream":
				stop := make(chan struct{})
				cmu.Lock()
				cancelled[id] = stop
				cmu.Unlock()
				send(rmtFrame{"t": "hres", "id": id, "status": 200, "headers": map[string]any{}})
				go func() {
					for i := 0; ; i++ {
						select {
						case <-stop:
							return
						case <-time.After(10 * time.Millisecond):
						}
						send(rmtFrame{"t": "hchunk", "id": id, "b": []byte("tick" + strconv.Itoa(i) + "\n")})
					}
				}()
			case path == "/api/herdr/fail":
				send(rmtFrame{"t": "herr", "id": id, "message": "upstream exploded"})
			default:
				send(rmtFrame{"t": "hres", "id": id, "status": 404, "headers": map[string]any{}})
				send(rmtFrame{"t": "hend", "id": id})
			}
		case "hcancel":
			cmu.Lock()
			if ch := cancelled[id]; ch != nil {
				close(ch)
				delete(cancelled, id)
			}
			cmu.Unlock()
			f.cancels <- id
		case "wopen":
			if strings.HasPrefix(rmtStr(fr["path"]), "/ws/refuse") {
				send(rmtFrame{"t": "werr", "id": id, "message": "no such socket"})
				continue
			}
			send(rmtFrame{"t": "wopened", "id": id})
			send(rmtFrame{"t": "wmsg", "id": id, "s": "hello " + rmtStr(fr["path"])})
		case "wmsg":
			if s, ok := fr["s"].(string); ok {
				if s == "bye" {
					send(rmtFrame{"t": "wclose", "id": id, "code": 4001, "reason": "bye yourself"})
					continue
				}
				send(rmtFrame{"t": "wmsg", "id": id, "s": "echo:" + s})
			} else if b, ok := fr["b"].([]byte); ok {
				send(rmtFrame{"t": "wmsg", "id": id, "b": append([]byte{0xff}, b...)})
			}
		}
	}
}

var rmtShortOnce sync.Once

// rmtShorten makes the tunnel's waits test-sized, once for the package:
// restoring them would race with tunnels still winding down.
func rmtShorten(t *testing.T) {
	rmtShortOnce.Do(func() {
		rmtLanHandshake, rmtRelayHandshake = 2*time.Second, 3*time.Second
		rmtBusyWait, rmtSettleWait, rmtNetworkPoll = 20*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond
		rmtRelayRetry = []time.Duration{10 * time.Millisecond}
		rmtHostHello = 500 * time.Millisecond
		infoRetryFirst, infoRetryMax = 50*time.Millisecond, 200*time.Millisecond
	})
}

func rmtReadAll(t *testing.T, res *RemoteResponse) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRemoteFrameCodec(t *testing.T) {
	for _, bin := range []bool{false, true} {
		for _, f := range []rmtFrame{
			{"t": "hreq", "id": "h1", "method": "POST", "path": "/x", "b": []byte{0, 1, 2, 255}},
			{"t": "wmsg", "id": "w1", "s": "héllo"},
			{"t": "hend", "id": "h2"},
		} {
			g, err := rmtDecodeFrame(rmtEncodeFrame(f, bin))
			if err != nil {
				t.Fatal(err)
			}
			if g["t"] != f["t"] || g["id"] != f["id"] {
				t.Fatalf("bin=%v: %v != %v", bin, g, f)
			}
			if b, ok := f["b"].([]byte); ok && !bytes.Equal(g["b"].([]byte), b) {
				t.Fatalf("bin=%v: payload %v", bin, g["b"])
			}
			if s, ok := f["s"].(string); ok && g["s"] != s {
				t.Fatalf("bin=%v: text %v", bin, g["s"])
			}
		}
	}
	// The binary form is only used for payloads.
	if out := rmtEncodeFrame(rmtFrame{"t": "hend", "id": "h"}, true); out[0] == 0 {
		t.Fatal("hend went binary")
	}
	if RemoteRoutingToken("abc") == RemoteRoutingToken("abd") || len(RemoteRoutingToken("abc")) != 22 {
		t.Fatal("routing token")
	}
}

func TestRemoteClientHandshakeAndFetch(t *testing.T) {
	code := strings.Repeat("k", 43)
	f := newRmtFake(t, code)
	var states []string
	var smu sync.Mutex
	c := NewRemoteClient(RemoteClientOptions{ServerURL: f.srv.URL + "/", Code: code, OnState: func(s, _ string) {
		smu.Lock()
		states = append(states, s)
		smu.Unlock()
	}})
	defer c.Close()
	ctx := context.Background()
	res, err := c.Fetch(ctx, "GET", "/api/herdr/info", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 200 || res.Header["x-host"] != "fake" {
		t.Fatalf("head %d %v", res.Status, res.Header)
	}
	if body := rmtReadAll(t, res); body != `{"online":true,"host":"studio"}` {
		t.Fatalf("body %q", body)
	}
	if got := f.dialled(); len(got) != 1 || got[0] != "/c/"+RemoteRoutingToken(code)+"/__alma_e2e__" {
		t.Fatalf("dialled %v", got)
	}
	// Bodies and headers go through; GET bodies never do.
	res, err = c.Fetch(ctx, "post", "/api/herdr/echo?q=1", map[string]string{"X-Thing": "v"}, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 201 || res.Header["x-method"] != "POST" || res.Header["x-path"] != "/api/herdr/echo?q=1" || !strings.Contains(res.Header["x-headers"], `"x-thing":"v"`) {
		t.Fatalf("echo head %d %v", res.Status, res.Header)
	}
	if body := rmtReadAll(t, res); body != "payload" {
		t.Fatalf("echo body %q", body)
	}
	if _, err := c.Fetch(ctx, "GET", "/api/herdr/fail", nil, nil); err == nil || err.Error() != "upstream exploded" {
		t.Fatalf("herr: %v", err)
	}
	// A streamed body reads as it comes; closing it early cancels on the host.
	res, err = c.Fetch(ctx, "GET", "/api/herdr/stream", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(res.Body, buf); err != nil || string(buf) != "tick0\n" {
		t.Fatalf("stream %q %v", buf, err)
	}
	res.Body.Close()
	select {
	case <-f.cancels:
	case <-time.After(3 * time.Second):
		t.Fatal("no hcancel after the body closed")
	}
	// A cancelled context cancels too.
	cctx, cancel := context.WithCancel(ctx)
	res, err = c.Fetch(cctx, "GET", "/api/herdr/stream", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-f.cancels:
	case <-time.After(3 * time.Second):
		t.Fatal("no hcancel after the context ended")
	}
	_ = res
	if c.InFlight() != 0 {
		t.Fatalf("in flight %d", c.InFlight())
	}
	smu.Lock()
	defer smu.Unlock()
	if len(states) < 2 || states[0] != RemoteConnecting || states[1] != RemoteReady {
		t.Fatalf("states %v", states)
	}
}

func TestRemoteClientWrongCodeAndReplaced(t *testing.T) {
	code := strings.Repeat("a", 43)
	f := newRmtFake(t, strings.Repeat("b", 43))
	c := NewRemoteClient(RemoteClientOptions{ServerURL: f.srv.URL, Code: code, ConnectTimeout: 3 * time.Second})
	if err := c.Connect(context.Background()); err == nil {
		t.Fatal("a wrong code connected")
	}
	if c.State() != RemoteError {
		t.Fatalf("state %s", c.State())
	}
	f2 := newRmtFake(t, code)
	f2.retired = true
	c2 := NewRemoteClient(RemoteClientOptions{ServerURL: f2.srv.URL, Code: code, ConnectTimeout: 3 * time.Second})
	if err := c2.Connect(context.Background()); err == nil || err.Error() != RemotePairingReplacedError {
		t.Fatalf("replaced: %v", err)
	}
}

func TestRemoteClientWebSocket(t *testing.T) {
	code := strings.Repeat("w", 43)
	f := newRmtFake(t, code)
	c := NewRemoteClient(RemoteClientOptions{ServerURL: f.srv.URL, Code: code})
	defer c.Close()
	type msg struct {
		text bool
		data string
	}
	msgs := make(chan msg, 8)
	closed := make(chan [2]any, 1)
	opened := make(chan struct{}, 1)
	s := c.OpenWebSocket("/ws/herdr", RemoteSocketHandlers{
		OnOpen:    func() { opened <- struct{}{} },
		OnMessage: func(text bool, d []byte) { msgs <- msg{text, string(d)} },
		OnClose:   func(code int, reason string) { closed <- [2]any{code, reason} },
	})
	// Queued before it opens.
	_ = s.Send(true, []byte("early"))
	next := func() msg {
		select {
		case m := <-msgs:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no message")
		}
		return msg{}
	}
	if m := next(); m.data != "hello /ws/herdr" || !m.text {
		t.Fatalf("first %v", m)
	}
	<-opened
	if m := next(); m.data != "echo:early" {
		t.Fatalf("queued %v", m)
	}
	_ = s.Send(false, []byte{1, 2})
	if m := next(); m.text || m.data != string([]byte{0xff, 1, 2}) {
		t.Fatalf("binary %v", m)
	}
	_ = s.Send(true, []byte("bye"))
	select {
	case cl := <-closed:
		if cl[0].(int) != 4001 || cl[1].(string) != "bye yourself" {
			t.Fatalf("close %v", cl)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("not closed")
	}
	if s.Send(true, []byte("late")) == nil {
		t.Fatal("sent on a closed socket")
	}
	// A refused socket closes with the host's reason.
	refused := make(chan [2]any, 1)
	c.OpenWebSocket("/ws/refuse", RemoteSocketHandlers{OnClose: func(code int, reason string) { refused <- [2]any{code, reason} }})
	select {
	case cl := <-refused:
		if cl[1].(string) != "no such socket" {
			t.Fatalf("refused %v", cl)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("refused socket never closed")
	}
}

func TestRemoteParseLan(t *testing.T) {
	cases := map[string]bool{
		`{"port":23001,"hosts":["192.168.1.2",""]}`: true,
		`{"port":0,"hosts":["a"]}`:                  false,
		`{"port":70000,"hosts":["a"]}`:              false,
		`{"port":1.5,"hosts":["a"]}`:                false,
		`{"port":80,"hosts":[]}`:                    false,
		`{"port":80,"hosts":[1,2]}`:                 false,
		`null`:                                      false,
		``:                                          false,
	}
	for in, ok := range cases {
		if got := RemoteParseLan([]byte(in)); (got != nil) != ok {
			t.Errorf("%s: %v", in, got)
		}
	}
	if got := RemoteParseLan([]byte(`{"port":23001,"hosts":["192.168.1.2",""]}`)); len(got.Hosts) != 1 {
		t.Fatalf("hosts %v", got.Hosts)
	}
	if RemoteLanURL("fe80::1", 80) != "ws://[fe80::1]:80/__alma_e2e__" || RemoteLanURL("10.0.0.2", 9) != "ws://10.0.0.2:9/__alma_e2e__" {
		t.Fatal("lan url")
	}
	if len(RemoteCandidateKey("x")) != 16 || RemoteCandidateKey("x") == RemoteCandidateKey("y") {
		t.Fatal("candidate key")
	}
	if !rmtPrivateIPv4(net.ParseIP("172.20.1.1")) || rmtPrivateIPv4(net.ParseIP("172.32.0.1")) || rmtPrivateIPv4(net.ParseIP("8.8.8.8")) {
		t.Fatal("private ipv4")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if h := RemoteFirstReachable(RemoteLan{Port: port, Hosts: []string{"127.0.0.1"}}, time.Second); h != "127.0.0.1" {
		t.Fatalf("reachable %q", h)
	}
}

// TestRemoteTailnet: the host's Tailscale addresses ride apart from its LAN
// hosts and are tried only when none of those answers.
func TestRemoteTailnet(t *testing.T) {
	got := RemoteParseLan([]byte(`{"port":23019,"hosts":["mac.local"],"tailnet":["100.101.7.3","",4]}`))
	if got == nil || len(got.Tailnet) != 1 || got.Tailnet[0] != "100.101.7.3" {
		t.Fatalf("tailnet %+v", got)
	}
	if old := RemoteParseLan([]byte(`{"port":23019,"hosts":["mac.local"]}`)); old == nil || old.Tailnet != nil {
		t.Fatalf("older host %+v", old)
	}
	if !rmtTailnetIPv4(net.ParseIP("100.64.0.1")) || !rmtTailnetIPv4(net.ParseIP("100.127.255.254")) || rmtTailnetIPv4(net.ParseIP("100.128.0.1")) || rmtTailnetIPv4(net.ParseIP("192.168.1.1")) {
		t.Fatal("tailnet ipv4")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	// 192.0.2.1 (TEST-NET-1) never answers: away from home the tailnet does.
	if h := RemoteFirstReachable(RemoteLan{Port: port, Hosts: []string{"192.0.2.1"}, Tailnet: []string{"127.0.0.1"}}, 300*time.Millisecond); h != "127.0.0.1" {
		t.Fatalf("away %q", h)
	}
	if h := RemoteFirstReachable(RemoteLan{Port: port, Hosts: []string{"localhost"}, Tailnet: []string{"127.0.0.1"}}, time.Second); h != "localhost" {
		t.Fatalf("home %q", h)
	}
}

// rmtHostsFor is a RemoteHosts whose one remembered host (id) pairs with
// the fake behind relay.
func rmtHostsFor(t *testing.T, relay *rmtFake, id string, local bool, probe func(RemoteLan, time.Duration) string) *RemoteHosts {
	dir := t.TempDir()
	link := "test:" + relay.srv.URL + "|" + relay.code
	m := NewRemoteHosts(RemoteHostsConfig{
		Hosts: func() (bool, []RemoteHost, error) { return true, []RemoteHost{{ID: id, Label: "Studio"}}, nil },
		Link: func(h string) (string, error) {
			if h != id {
				return "", errors.New("This saved host no longer exists.")
			}
			return link, nil
		},
		Pairing: func(l string) (string, string, bool) {
			rest, ok := strings.CutPrefix(l, "test:")
			if !ok {
				return "", "", false
			}
			o, c, ok := strings.Cut(rest, "|")
			return o, c, ok
		},
		DataDir: dir,
		Network: func() RemoteNetwork { return RemoteNetwork{Local: local, Key: "lan-a"} },
		Probe:   probe,
	})
	t.Cleanup(m.Close)
	return m
}

func rmtWaitStatus(t *testing.T, m *RemoteHosts, id string, ok func(TunnelStatus) bool) TunnelStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := m.Status(id)
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status stayed %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRemoteTunnelRoutes(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("r", 43)
	relay := newRmtFake(t, code)
	lanHost := newRmtFake(t, code)
	lanPort := lanHost.srv.Listener.Addr().(*net.TCPAddr).Port
	const id = "0123456789abcdef"

	// Nothing known about the LAN: the relay, and the status says so.
	m := rmtHostsFor(t, relay, id, true, func(RemoteLan, time.Duration) string { return "" })
	var events []TunnelStatus
	var emu sync.Mutex
	m.OnStatus(func(h string, st TunnelStatus) {
		emu.Lock()
		events = append(events, st)
		emu.Unlock()
	})
	if err := m.Connect(id); err != nil {
		t.Fatal(err)
	}
	st := rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelReady })
	if st.Route != "relay" {
		t.Fatalf("route %+v", st)
	}
	emu.Lock()
	if len(events) == 0 || events[0].State != TunnelConnecting {
		t.Fatalf("events %+v", events)
	}
	emu.Unlock()

	// The host says where its LAN server is; once it answers there, the
	// tunnel moves off the relay (afterReady → tryDirect).
	lan := `{"port":` + strconv.Itoa(lanPort) + `,"hosts":["127.0.0.1"]}`
	for _, h := range []*rmtFake{relay, lanHost} {
		h.mu.Lock()
		h.lan = lan
		h.mu.Unlock()
	}
	m2 := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
		if c.Port == lanPort {
			return c.Hosts[0]
		}
		return ""
	})
	_ = m2.Connect(id)
	st = rmtWaitStatus(t, m2, id, func(s TunnelStatus) bool { return s.State == TunnelReady && s.Route == "direct" })
	if !st.Switching {
		t.Fatalf("no route-switch window: %+v", st)
	}
	if got := lanHost.dialled(); len(got) == 0 || got[0] != "/__alma_e2e__" {
		t.Fatalf("lan dialled %v", got)
	}
	// The candidates were saved for the next launch, keyed off the code.
	b, err := os.ReadFile(filepath.Join(m2.cfg.DataDir, rmtLanFile))
	if err != nil || !strings.Contains(string(b), RemoteCandidateKey(code)) {
		t.Fatalf("lan file %s %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(m2.cfg.DataDir, rmtLanFile)); fi == nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatal("lan file mode")
	}
	res, err := m2.tunnels[id].Fetch(context.Background(), "GET", "/api/herdr/info", nil, nil)
	if err != nil || rmtReadAll(t, res) == "" {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m2.cfg.DataDir, "logs", rmtLogFile)); err != nil {
		t.Fatalf("no log: %v", err)
	}

	// Remembered candidates are tried first on the next dial.
	lanHost.mu.Lock()
	lanHost.paths = nil
	lanHost.mu.Unlock()
	if err := m2.Reconnect(id); err != nil {
		t.Fatal(err)
	}
	rmtWaitStatus(t, m2, id, func(s TunnelStatus) bool { return s.State == TunnelReady && s.Route == "direct" })

	// Off a local network, the LAN is never tried.
	m3 := rmtHostsFor(t, relay, id, false, func(RemoteLan, time.Duration) string {
		t.Error("probed off the LAN")
		return ""
	})
	m3.cfg.DataDir = m2.cfg.DataDir
	_ = m3.Connect(id)
	rmtWaitStatus(t, m3, id, func(s TunnelStatus) bool { return s.State == TunnelReady && s.Route == "relay" })
}

func TestRemoteTunnelReplacedAndClosed(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("z", 43)
	relay := newRmtFake(t, code)
	relay.retired = true
	const id = "fedcba9876543210"
	m := rmtHostsFor(t, relay, id, false, nil)
	_ = m.Connect(id)
	st := rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelError })
	if !st.Repair || st.Error != RemotePairingReplacedError {
		t.Fatalf("status %+v", st)
	}
	// A replaced pairing is never redialled.
	n := len(relay.dialled())
	if err := m.tunnels[id].Connect(); err == nil || len(relay.dialled()) != n {
		t.Fatal("redialled a replaced pairing")
	}

	// The host going away drops the client; the next use dials again.
	code2 := strings.Repeat("y", 43)
	relay2 := newRmtFake(t, code2)
	m2 := rmtHostsFor(t, relay2, id, false, nil)
	_ = m2.Connect(id)
	rmtWaitStatus(t, m2, id, func(s TunnelStatus) bool { return s.State == TunnelReady })
	relay2.kill()
	rmtWaitStatus(t, m2, id, func(s TunnelStatus) bool { return s.State == TunnelClosed || s.State == TunnelError })
	res, err := m2.tunnels[id].Fetch(context.Background(), "GET", "/api/herdr/info", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rmtReadAll(t, res)
	relay2.mu.Lock()
	defer relay2.mu.Unlock()
	if relay2.sessions < 2 {
		t.Fatalf("sessions %d", relay2.sessions)
	}
}

func TestRemoteProxyPaths(t *testing.T) {
	m := NewRemoteHosts(RemoteHostsConfig{})
	pre := RemotePrefix + m.token + "/0123456789abcdef"
	allowed := []string{
		"/api/herdr/info", "/api/herdr/panes?x=1", "/ws/herdr", "/ws/herdr/events", "/api/health", "/ws/screen", "/ws/chrome", "/ws/chrome?ack=1&audio=1&tab=12",
		"/api/simulators", "/api/simulators/0A1B2C3D-0000-1111-2222-333344445555/boot", "/api/simulators/android:Pixel_8/shutdown",
		"/ws/simulator/0A1B2C3D-0000-1111-2222-333344445555", "/ws/simulator/android:emulator-5554",
	}
	for _, p := range allowed {
		if h, rest, ok := m.ParsePath(pre + p); !ok || h != "0123456789abcdef" || rest != p {
			t.Errorf("refused %s", p)
		}
	}
	denied := []string{
		"/api/herdr/", "/api/threads", "/api/healthy", "/api/health/x", "/ws/herdr/Events", "/ws/screen/x", "/ws/chromex", "/ws/chrome/x", "/api/simulators/x/boot", "/api/herdr/%2e%2e/threads",
		"/api/herdr/a%5cb", "/ws/simulator/android:" + strings.Repeat("a", 129),
	}
	for _, p := range denied {
		if _, _, ok := m.ParsePath(pre + p); ok {
			t.Errorf("allowed %s", p)
		}
	}
	// The remote Chat's prefix reaches the host's whole API, never its
	// own remote tunnels, and still checks the token and the path.
	chat := ChatPrefix + m.token + "/0123456789abcdef"
	for _, p := range []string{"/api/threads", "/api/threads/abc?x=1", "/ws/threads", "/api/messages/m1/reactions", "/api/herdr/info", "/ws/artifacts/term"} {
		if h, rest, ok := m.ParsePath(chat + p); !ok || h != "0123456789abcdef" || rest != p {
			t.Errorf("chat refused %s", p)
		}
	}
	for _, p := range []string{"/", "/index.html", "/api/", "/api/alma-remote/x/0123456789abcdef/api/threads", "/api/herdr-remote/x", "/api/a%2f..%2fb", "/__alma_e2e__"} {
		if _, _, ok := m.ParsePath(chat + p); ok {
			t.Errorf("chat allowed %s", p)
		}
	}
	if _, _, ok := m.ParsePath(ChatPrefix + "wrong-token/0123456789abcdef/api/threads"); ok {
		t.Error("chat: wrong token")
	}
	if _, _, ok := m.ParsePath(RemotePrefix + "wrong-token/0123456789abcdef/api/herdr/info"); ok {
		t.Error("wrong token")
	}
	if _, _, ok := m.ParsePath(pre[:len(pre)-1] + "/api/herdr/info"); ok {
		t.Error("short host id")
	}
	for in, want := range map[int]int{1000: 1000, 1001: 1001, 1006: 4000, 1005: 4000, 1011: 1011, 1015: 4000, 3000: 3000, 4999: 4999, 5000: 4000} {
		if got := rmtForwardable(in); got != want {
			t.Errorf("code %d → %d", in, got)
		}
	}
}

func TestRemoteProxyEndToEnd(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("p", 43)
	relay := newRmtFake(t, code)
	const id = "00112233aabbccdd"
	m := rmtHostsFor(t, relay, id, false, nil)
	token, can, hosts, err := m.Info()
	if err != nil || !can || len(hosts) != 1 || token == "" {
		t.Fatalf("info %v %v %v", can, hosts, err)
	}
	base := m.Base()
	if !strings.HasPrefix(base, "http://127.0.0.1:") || m.Base() != base {
		t.Fatalf("base %s", base)
	}
	// The store reaches the host through the proxy the way BackendFor
	// builds it.
	b := BackendFor(id, base, token)
	res, err := http.Get(b.Base + "/api/herdr/info")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != `{"online":true,"host":"studio"}` || res.Header.Get("X-Host") != "fake" {
		t.Fatalf("proxied %d %s %v", res.StatusCode, body, res.Header)
	}
	// Cookies and Origin never reach the host.
	req, _ := http.NewRequest("PUT", b.Base+"/api/herdr/echo", strings.NewReader("data"))
	req.Header.Set("Cookie", "secret=1")
	req.Header.Set("Origin", "http://evil")
	req.Header.Set("X-Keep", "yes")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	hs := res.Header.Get("X-Headers")
	if res.StatusCode != 201 || string(body) != "data" || strings.Contains(hs, "cookie") || strings.Contains(hs, "origin") || !strings.Contains(hs, `"x-keep":"yes"`) {
		t.Fatalf("echo %d %s %s", res.StatusCode, body, hs)
	}
	for path, want := range map[string]string{
		base + RemotePrefix + token + "/" + id + "/api/threads":          "not_found",
		base + RemotePrefix + "nope/" + id + "/api/herdr/info":           "not_found",
		base + RemotePrefix + token + "/ffffffffffffffff/api/herdr/info": "unknown_host",
		base + RemotePrefix + token + "/" + id + "/api/herdr/fail":       "host_unreachable",
		base + ChatPrefix + "nope/" + id + "/api/threads":                "not_found",
	} {
		res, err := http.Get(path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(body), `"code":"`+want+`"`) {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}

	// Sockets bridge both ways, and the host's close code comes through.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsBase := "ws" + strings.TrimPrefix(b.Base, "http")
	conn, _, err := websocket.Dial(ctx, wsBase+"/ws/herdr", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil || string(data) != "hello /ws/herdr" {
		t.Fatalf("hello %q %v", data, err)
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte("ping"))
	if typ, data, err := conn.Read(ctx); err != nil || typ != websocket.MessageText || string(data) != "echo:ping" {
		t.Fatalf("echo %q %v", data, err)
	}
	_ = conn.Write(ctx, websocket.MessageBinary, []byte{7})
	if typ, data, err := conn.Read(ctx); err != nil || typ != websocket.MessageBinary || !bytes.Equal(data, []byte{0xff, 7}) {
		t.Fatalf("binary %v %v", data, err)
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte("bye"))
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != 4001 {
		t.Fatalf("close %v", err)
	}
	for i := 0; ; i++ {
		_, open := m.tunnels[id].Idle()
		if open == 0 {
			break
		}
		if i > 200 {
			t.Fatalf("sockets %d", open)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A path off the allowlist closes 4404.
	conn, _, err = websocket.Dial(ctx, base+RemotePrefix+token+"/"+id+"/ws/other", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != 4404 {
		t.Fatalf("4404: %v", err)
	}
}

func TestRemoteHostsCheck(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("c", 43)
	relay := newRmtFake(t, code)
	m := rmtHostsFor(t, relay, "aaaaaaaaaaaaaaaa", false, nil)
	info, err := m.Check(context.Background(), "test:"+relay.srv.URL+"|"+code)
	if err != nil || info.Host != "studio" {
		t.Fatalf("check %v %v", info, err)
	}
	if _, err := m.Check(context.Background(), "garbage"); err == nil {
		t.Fatal("garbage link checked")
	}
	if _, err := m.Check(context.Background(), "test:"+relay.srv.URL+"|"+strings.Repeat("d", 43)); err == nil {
		t.Fatal("wrong code checked")
	}
	old := newRmtFake(t, code)
	old.old = true
	if _, err := m.Check(context.Background(), "test:"+old.srv.URL+"|"+code); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("old Alma: %v", err)
	}
	// The temporary tunnel is gone afterwards.
	if len(m.tunnels) != 0 {
		t.Fatalf("tunnels %v", m.tunnels)
	}
}

func TestRemoteTailnetVersusRelay(t *testing.T) {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	// Phone in China, host and self-hosted relay at home in Japan: Tailscale on DERP.
	if rmtPreferTailnet(ms(420), ms(90)) {
		t.Fatal("a slower tailnet beat the relay")
	}
	if !rmtPreferTailnet(ms(40), ms(90)) || !rmtPreferTailnet(ms(90), ms(90)) {
		t.Fatal("a tailnet no slower than the relay lost to it")
	}
	if !rmtPreferTailnet(ms(420), 0) {
		t.Fatal("unmeasured relay: try direct, as before")
	}
	if !rmtRelayClearlyFaster(ms(420), ms(90)) || !rmtRelayClearlyFaster(ms(118), ms(90)) {
		t.Fatal("a clearly faster relay kept the tunnel on the tailnet")
	}
	if rmtRelayClearlyFaster(ms(110), ms(90)) || rmtRelayClearlyFaster(ms(116), ms(90)) {
		t.Fatal("within the margin the tunnel left the tailnet")
	}
	// Between the thresholds the road stays whichever it is on.
	if rmtPreferTailnet(ms(100), ms(90)) || rmtRelayClearlyFaster(ms(100), ms(90)) {
		t.Fatal("no hysteresis band")
	}
	c := RemoteLan{Port: 1, Hosts: []string{"192.168.1.9"}, Tailnet: []string{"100.101.7.3"}}
	if !rmtIsTailnet(c, "100.101.7.3") || rmtIsTailnet(c, "192.168.1.9") {
		t.Fatal("tailnet host misread")
	}
	tun := NewRemoteTunnel(RemoteTunnelDeps{Log: func(string) {}})
	if got := tun.probeCands(c, "k"); len(got.Tailnet) != 1 {
		t.Fatalf("tailnet left out without cause: %+v", got)
	}
	tun.tailnetSlow["k"] = time.Now()
	if got := tun.probeCands(c, "k"); len(got.Tailnet) != 0 || len(got.Hosts) != 1 {
		t.Fatalf("a slow tailnet was probed again: %+v", got)
	}
	if got := tun.probeCands(c, "other"); len(got.Tailnet) != 1 {
		t.Fatalf("slowness leaked to another network: %+v", got)
	}
	tun.relayRTTs["k"] = rmtRTTSample{ms(90), time.Now().Add(-rmtRelayRTTMaxAge - time.Second)}
	if tun.relayRTT("k") != 0 {
		t.Fatal("a stale relay round trip still counted")
	}
}

// The handshake's round trip is what the route choice compares; a client
// that completed one must report it.
func TestRemoteClientReportsHandshakeRTT(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("q", 43)
	relay := newRmtFake(t, code)
	m := rmtHostsFor(t, relay, "0123456789abcdef", false, func(RemoteLan, time.Duration) string { return "" })
	if err := m.Connect("0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	rmtWaitStatus(t, m, "0123456789abcdef", func(s TunnelStatus) bool { return s.State == TunnelReady })
	m.mu.Lock()
	var rtt time.Duration
	for _, tun := range m.tunnels {
		tun.mu.Lock()
		if s, ok := tun.relayRTTs[tun.deps.Network().Key]; ok {
			rtt = s.rtt
		}
		tun.mu.Unlock()
	}
	m.mu.Unlock()
	if rtt <= 0 {
		t.Fatal("no relay round trip recorded")
	}
}

// A heartbeat whose answer is stuck behind a long reply keeps the tunnel
// while the host's frames are still arriving; a silent host still loses it.
func TestRemoteHeartbeatWaitsBehindBusyTunnel(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("h", 43)
	relay := newRmtFake(t, code)
	const id = "00112233445566ff"
	m := rmtHostsFor(t, relay, id, false, func(RemoteLan, time.Duration) string { return "" })
	if err := m.Connect(id); err != nil {
		t.Fatal(err)
	}
	rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelReady })
	tun := m.tunnels[id]
	relay.mu.Lock()
	relay.lanDelay = 2 * time.Second
	relay.mu.Unlock()

	res, err := tun.Fetch(context.Background(), "GET", "/api/herdr/stream", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tun.mu.Lock()
	epoch, c := tun.epoch, tun.client
	tun.mu.Unlock()
	tun.heartbeat(epoch, 300*time.Millisecond)
	if tun.live(epoch) != c || c.State() != RemoteReady {
		t.Fatal("closed a tunnel whose host was still sending")
	}
	res.Body.Close()
	time.Sleep(100 * time.Millisecond)

	tun.heartbeat(epoch, 300*time.Millisecond)
	if c.State() == RemoteReady {
		t.Fatal("kept a tunnel whose host went silent")
	}
}

// TestRemoteTunnelLeavesABusyRelay: a client that reads all the time
// never left a 215 ms relay for a 3 ms LAN, as the move waited for an idle
// tunnel (Discord: 羡鱼). The move goes ahead with a request on the relay;
// that request still comes back on it, and the relay closes once it has.
func TestRemoteTunnelLeavesABusyRelay(t *testing.T) {
	rmtShorten(t)
	code := strings.Repeat("b", 43)
	relay := newRmtFake(t, code)
	lanHost := newRmtFake(t, code)
	lanPort := lanHost.srv.Listener.Addr().(*net.TCPAddr).Port
	lan := `{"port":` + strconv.Itoa(lanPort) + `,"hosts":["127.0.0.1"]}`
	for _, h := range []*rmtFake{relay, lanHost} {
		h.mu.Lock()
		h.lan = lan
		h.mu.Unlock()
	}
	const id = "0123456789abcdee"
	var reachable atomic.Bool
	m := rmtHostsFor(t, relay, id, true, func(c RemoteLan, _ time.Duration) string {
		if reachable.Load() && c.Port == lanPort {
			return c.Hosts[0]
		}
		return ""
	})
	if err := m.Connect(id); err != nil {
		t.Fatal(err)
	}
	rmtWaitStatus(t, m, id, func(s TunnelStatus) bool { return s.State == TunnelReady && s.Route == "relay" })
	tun := m.tunnels[id]
	// afterReady's look found the LAN closed; wait for it to finish.
	deadline := time.Now().Add(5 * time.Second)
	for tun.deps.LoadCandidates() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	res, err := tun.Fetch(context.Background(), "GET", "/api/herdr/stream", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tun.mu.Lock()
	epoch, old := tun.epoch, tun.client
	tun.mu.Unlock()
	if old.InFlight() == 0 {
		t.Fatal("the stream is not in flight")
	}
	reachable.Store(true)
	tun.tryDirect(epoch, "test")
	st, _ := m.Status(id)
	if st.Route != "direct" {
		t.Fatalf("stayed on the relay while busy: %+v", st)
	}
	// The request the relay carried keeps coming back on it.
	buf := make([]byte, 64)
	for range 3 {
		if _, err := res.Body.Read(buf); err != nil {
			t.Fatalf("the request on the relay was cut: %v", err)
		}
	}
	if old.State() != RemoteReady {
		t.Fatal("closed the relay with a request still on it")
	}
	// New requests take the LAN.
	r2, err := tun.Fetch(context.Background(), "GET", "/api/herdr/info", nil, nil)
	if err != nil || !strings.Contains(rmtReadAll(t, r2), "studio") {
		t.Fatal(err)
	}
	if got := lanHost.dialled(); len(got) == 0 {
		t.Fatal("the LAN was never dialled")
	}
	res.Body.Close()
	deadline = time.Now().Add(3 * time.Second)
	for old.State() == RemoteReady {
		if time.Now().After(deadline) {
			t.Fatal("the relay stayed open after its last request")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A relay with no computer behind the code refuses the socket with 502; the
// error says the computer isn't connected to the relay instead of the bare
// "Failed to open relay tunnel"; any other refusal says what refused it
// (X: @shenggxhz).
func TestRemoteClientRelayRefusesOfflineHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"Desktop is offline or the connect code is invalid"}`))
	}))
	t.Cleanup(srv.Close)
	c := NewRemoteClient(RemoteClientOptions{ServerURL: srv.URL, Code: strings.Repeat("a", 43), ConnectTimeout: 3 * time.Second})
	if err := c.Connect(context.Background()); err == nil || err.Error() != RemoteHostOfflineError(srv.URL) || !strings.Contains(err.Error(), "connected to "+strings.TrimPrefix(srv.URL, "http://")+".") {
		t.Fatalf("offline host: %v", err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(other.Close)
	c2 := NewRemoteClient(RemoteClientOptions{ServerURL: other.URL, Code: strings.Repeat("a", 43), ConnectTimeout: 3 * time.Second})
	if err := c2.Connect(context.Background()); err == nil || err.Error() != "Failed to open relay tunnel (HTTP 404)" {
		t.Fatalf("other refusal: %v", err)
	}
	// Nothing listening: the network's own words.
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL
	gone.Close()
	c3 := NewRemoteClient(RemoteClientOptions{ServerURL: goneURL, Code: strings.Repeat("a", 43), ConnectTimeout: 3 * time.Second})
	if err := c3.Connect(context.Background()); err == nil || !strings.HasPrefix(err.Error(), "Failed to open relay tunnel (dial tcp ") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("nothing listening: %v", err)
	}
}

// The replay window (yetone/alma-relay#2), frame by frame: in order,
// a repeat, reordering inside the window, a gap, and a frame too old.
func TestRemoteReplayWindow(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	tx := &rmtSession{seal: rmtGCM(key), open: rmtGCM(key)}
	rx := &rmtSession{seal: rmtGCM(key), open: rmtGCM(key)}
	var sealed [][]byte
	for i := 0; i < rmtReplayWindowSize+10; i++ {
		sealed = append(sealed, tx.sealFrame(rmtFrame{"t": "x", "id": strconv.Itoa(i)}))
	}
	open := func(i int) error {
		f, err := rx.openFrame(sealed[i])
		if err == nil && f["id"] != strconv.Itoa(i) {
			t.Fatalf("frame %d opened as %v", i, f)
		}
		return err
	}
	for i := 0; i < 3; i++ {
		if err := open(i); err != nil {
			t.Fatalf("in order %d: %v", i, err)
		}
	}
	if err := open(1); !errors.Is(err, errRmtReplayed) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := open(5); err != nil {
		t.Fatalf("5: %v", err)
	}
	if err := open(4); err != nil {
		t.Fatalf("4 after 5: %v", err)
	}
	for _, i := range []int{4, 5} {
		if err := open(i); !errors.Is(err, errRmtReplayed) {
			t.Fatalf("%d again: %v", i, err)
		}
	}
	if err := open(rmtReplayWindowSize + 2); err != nil {
		t.Fatalf("gap: %v", err)
	}
	if err := open(3); err != nil {
		t.Fatalf("late 3, inside the window: %v", err)
	}
	if err := open(2); !errors.Is(err, errRmtReplayed) {
		t.Fatalf("too old: %v", err)
	}
	forged := append([]byte(nil), sealed[rmtReplayWindowSize+9]...)
	forged[len(forged)-1] ^= 1
	if _, err := rx.openFrame(forged); err == nil || errors.Is(err, errRmtReplayed) {
		t.Fatalf("forged: %v", err)
	}
	if err := open(rmtReplayWindowSize + 9); err != nil {
		t.Fatalf("the real frame after a forged copy: %v", err)
	}
	if _, err := rx.openFrame(sealed[0][:27]); err == nil || err.Error() != "E2E frame too short" {
		t.Fatalf("short: %v", err)
	}
}

// A relay that replays the host's frames neither breaks the tunnel nor
// gets a frame handled twice.
func TestRemoteClientDropsReplayedFrames(t *testing.T) {
	code := strings.Repeat("r", 43)
	f := newRmtFake(t, code)
	f.replay = true
	c := NewRemoteClient(RemoteClientOptions{ServerURL: f.srv.URL + "/", Code: code})
	defer c.Close()
	for i := 0; i < 3; i++ {
		res, err := c.Fetch(context.Background(), "GET", "/api/herdr/info", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if body := rmtReadAll(t, res); body != `{"online":true,"host":"studio"}` {
			t.Fatalf("body %q", body)
		}
	}
	if st := c.State(); st != RemoteReady {
		t.Fatalf("state %s", st)
	}
	if c.replays.Load() == 0 {
		t.Fatal("no replay was dropped")
	}
}

// RemoteHosts.ServeHTTP must keep Content-Length on tunneled responses (206
// Partial Content and HEAD) so WKWebView/AVFoundation can load and seek remote
// videos served from /api/herdr/sent.
func TestRemoteHostsRangePreservesContentLength(t *testing.T) {
	code := strings.Repeat("v", 43)
	f := newRmtFake(t, code)
	const hostID = "0123456789abcdef"
	m := NewRemoteHosts(RemoteHostsConfig{
		DataDir: t.TempDir(),
		Link:    func(id string) (string, error) { return f.srv.URL + "#" + code, nil },
		Pairing: func(link string) (string, string, bool) {
			u, c, ok := strings.Cut(link, "#")
			return u, c, ok
		},
		Network: func() RemoteNetwork { return RemoteNetwork{Local: false, Key: "net"} },
	})
	defer m.Close()
	tok, _, _, err := m.Info()
	if err != nil {
		t.Fatal(err)
	}
	u := m.Base() + RemotePrefix + tok + "/" + hostID + "/api/herdr/sent?pane=hc:t1&path=%2Ftmp%2Fclip.mp4"
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-3")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", res.StatusCode)
	}
	if res.Header.Get("Content-Length") != "4" || res.ContentLength != 4 {
		t.Fatalf("Content-Length = %q (%d), want 4", res.Header.Get("Content-Length"), res.ContentLength)
	}
	if res.Header.Get("Content-Range") != "bytes 0-3/100" || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("range headers = %v", res.Header)
	}
	if string(body) != "ftyp" {
		t.Fatalf("body = %q, want ftyp", body)
	}
}
