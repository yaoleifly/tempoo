package mobilerelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/relaye2e"
)

// ---- an in-process relay ------------------------------------------------------

type relayMsg struct {
	text bool
	data []byte
}

type agentSide struct {
	ws     *websocket.Conn
	th     string
	msgs   chan relayMsg
	closed chan struct{}
}

func (a *agentSide) sendJSON(t *testing.T, kv ...any) {
	t.Helper()
	if err := a.ws.Write(context.Background(), websocket.MessageText, jsonx.Marshal(frameOf(kv...))); err != nil {
		t.Fatalf("relay write: %v", err)
	}
}

func (a *agentSide) sendBinary(t *testing.T, kind byte, id string, payload []byte) {
	t.Helper()
	b := append([]byte{kind, byte(len(id))}, id...)
	if err := a.ws.Write(context.Background(), websocket.MessageBinary, append(b, payload...)); err != nil {
		t.Fatalf("relay write: %v", err)
	}
}

// next is the agent's next message (fails after a timeout).
func (a *agentSide) next(t *testing.T) relayMsg {
	t.Helper()
	select {
	case m := <-a.msgs:
		return m
	case <-time.After(5 * time.Second):
		t.Fatalf("no frame from the agent")
	}
	return relayMsg{}
}

// nextJSON skips binary frames until a JSON frame of type typ.
func (a *agentSide) nextJSON(t *testing.T, typ string) *jsonx.Object {
	t.Helper()
	for {
		m := a.next(t)
		if !m.text {
			continue
		}
		v, _ := jsonx.Parse(m.data)
		o, _ := jsonx.AsObject(v)
		if o != nil && o.Val("t") == typ {
			return o
		}
	}
}

type mockRelay struct {
	srv    *httptest.Server
	agents chan *agentSide
	dials  atomic.Int32
	noRead atomic.Bool
	dialAt chan time.Time
}

func newMockRelay(t *testing.T) *mockRelay {
	m := &mockRelay{agents: make(chan *agentSide, 16), dialAt: make(chan time.Time, 64)}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent" {
			http.NotFound(w, r)
			return
		}
		m.dials.Add(1)
		select {
		case m.dialAt <- time.Now():
		default:
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(-1)
		a := &agentSide{ws: ws, th: r.URL.Query().Get("th"), msgs: make(chan relayMsg, 1024), closed: make(chan struct{})}
		m.agents <- a
		if m.noRead.Load() {
			<-r.Context().Done()
			return
		}
		for {
			typ, data, err := ws.Read(context.Background())
			if err != nil {
				close(a.closed)
				return
			}
			a.msgs <- relayMsg{text: typ == websocket.MessageText, data: data}
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockRelay) accept(t *testing.T) *agentSide {
	t.Helper()
	select {
	case a := <-m.agents:
		return a
	case <-time.After(5 * time.Second):
		t.Fatalf("the client never dialed")
	}
	return nil
}

// register answers the register frame.
func (a *agentSide) register(t *testing.T, proto int) *jsonx.Object {
	t.Helper()
	reg := a.nextJSON(t, "register")
	a.sendJSON(t, "t", "registered", "proto", float64(proto))
	return reg
}

// ---- the local server -----------------------------------------------------------

func localServer(t *testing.T) string {
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "a")
		w.Header().Add("X-Test", "b")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "hi "+r.Header.Get("Accept-Encoding")+" "+r.Header.Get("X-Phone"))
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100*1024)))
	})
	mux.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("y", 600*1024)))
	})
	// /flood sends 5 binary messages of 40 KiB, then waits for the phone.
	mux.HandleFunc("/flood", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for range 5 {
			if ws.Write(context.Background(), websocket.MessageBinary, make([]byte, 40*1024)) != nil {
				return
			}
		}
		_, _, _ = ws.Read(context.Background())
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for {
			typ, data, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			if string(data) == "bye" {
				_ = ws.Close(4001, "done")
				return
			}
			_ = ws.Write(context.Background(), typ, append([]byte("echo:"), data...))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

var fastTiming = timing{
	reconnectMin:    20 * time.Millisecond,
	reconnectMax:    80 * time.Millisecond,
	heartbeat:       time.Hour,
	registerTimeout: time.Hour,
	dialStuck:       time.Hour,
	watchdog:        time.Hour,
	drainPoll:       5 * time.Millisecond,
	refusedMin:      20 * time.Millisecond,
	refusedMax:      time.Hour,
}

func startClient(t *testing.T, cfg ClientConfig, tm timing) *Client {
	c := newClient(cfg, tm)
	c.Start()
	t.Cleanup(c.Stop)
	return c
}

func waitState(t *testing.T, c *Client, state string) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := c.Status(); s.State == state {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("state %s, want %s", c.Status().State, state)
	return Status{}
}

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// ---- tests ------------------------------------------------------------------------

func TestClientRegistersAndConnects(t *testing.T) {
	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL + "/", ConnectCode: "plain-code", RegistrationKey: "rk", DeviceName: "Box"}, fastTiming)
	a := relay.accept(t)
	if a.th != sha("plain-code") {
		t.Fatalf("th %s", a.th)
	}
	m := a.next(t)
	if !m.text || string(m.data) != `{"t":"register","tokenHash":"`+sha("plain-code")+`","name":"Box","key":"rk","proto":3}` {
		t.Fatalf("register %s", m.data)
	}
	if c.Status().State != "connecting" {
		t.Fatalf("state %s", c.Status().State)
	}
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	s := waitState(t, c, "connected")
	if s.ConnectedAt == nil || s.LastError != nil || c.Protocol() != 2 {
		t.Fatalf("status %+v", s)
	}
	if got := string(jsonx.Marshal(s.JSON())); !strings.HasPrefix(got, `{"state":"connected","lastError":null,"connectedAt":`) {
		t.Fatalf("json %s", got)
	}
}

func TestClientE2ETokenHashAndDefaultName(t *testing.T) {
	relay := newMockRelay(t)
	startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "e2e-code", E2E: true}, fastTiming)
	a := relay.accept(t)
	if a.th != sha(relaye2e.DeriveRoutingToken("e2e-code")) {
		t.Fatalf("th %s", a.th)
	}
	reg := a.nextJSON(t, "register")
	if reg.Val("name") != "Alma Desktop" || reg.Has("key") {
		t.Fatalf("register %s", jsonx.Marshal(reg))
	}
}

func TestClientProxiesHTTPProto2AndProto1(t *testing.T) {
	for _, proto := range []int{2, 1} {
		relay := newMockRelay(t)
		local := localServer(t)
		c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
		a := relay.accept(t)
		a.register(t, proto)
		waitState(t, c, "connected")
		hdrs := jsonx.NewObject()
		hdrs.Set("X-Phone", "p")
		hdrs.Set("Accept-Encoding", "gzip")
		hdrs.Set("Host", "evil")
		a.sendJSON(t, "t", "hreq", "id", "r1", "method", "get", "path", "/hello", "headers", hdrs)
		hres := a.nextJSON(t, "hres")
		if got := string(jsonx.Marshal(hres.Val("headers"))); !strings.Contains(got, `"x-test":"a, b"`) || hres.Val("status") != 200.0 {
			t.Fatalf("hres %s", jsonx.Marshal(hres))
		}
		var body []byte
		for {
			m := a.next(t)
			if !m.text {
				if m.data[0] != binHChunk || string(m.data[2:2+m.data[1]]) != "r1" {
					t.Fatalf("binary %v", m.data[:4])
				}
				body = append(body, m.data[2+m.data[1]:]...)
				continue
			}
			v, _ := jsonx.Parse(m.data)
			o, _ := jsonx.AsObject(v)
			if o.Val("t") == "hchunk" {
				body = append(body, b64Decode(o.Val("b").(string))...)
				continue
			}
			if o.Val("t") != "hend" {
				t.Fatalf("frame %s", m.data)
			}
			break
		}
		if string(body) != "hi identity p" {
			t.Fatalf("proto %d body %q", proto, body)
		}
		if s := c.Status(); s.LastPhoneActivityAt == nil {
			t.Fatalf("no phone activity")
		}
	}
}

func TestClientStreamedBodyAcks(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	a.sendJSON(t, "t", "hreq", "id", "s1", "method", "POST", "path", "/echo", "headers", jsonx.NewObject(), "stream", true)
	a.sendBinary(t, binHBody, "s1", []byte("hello "))
	a.sendBinary(t, binHBody, "s1", []byte("world"))
	a.sendJSON(t, "t", "hreqend", "id", "s1")
	acked := 0
	var body []byte
	for done := false; !done; {
		m := a.next(t)
		if !m.text {
			body = append(body, m.data[2+m.data[1]:]...)
			continue
		}
		v, _ := jsonx.Parse(m.data)
		o, _ := jsonx.AsObject(v)
		switch o.Val("t") {
		case "hack":
			acked += int(o.Val("n").(float64))
		case "hend":
			done = true
		}
	}
	if string(body) != "hello world" || acked != 11 {
		t.Fatalf("body %q acked %d", body, acked)
	}
}

func TestClientLocalSocketAndUnknownTunnel(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	a.sendJSON(t, "t", "wmsg", "id", "ghost", "s", "x")
	if got := string(a.nextJSON(t, "wclose").Val("reason").(string)); got != "Unknown tunnel; reconnect" {
		t.Fatalf("reason %s", got)
	}
	a.sendJSON(t, "t", "wopen", "id", "w1", "path", "/ws")
	a.nextJSON(t, "wopened")
	if c.Status().ActiveTunnels != 1 {
		t.Fatalf("tunnels %d", c.Status().ActiveTunnels)
	}
	a.sendBinary(t, binWText, "w1", []byte("ping"))
	m := a.next(t)
	if m.text || m.data[0] != binWText || string(m.data[2+m.data[1]:]) != "echo:ping" {
		t.Fatalf("echo %q", m.data)
	}
	a.sendJSON(t, "t", "wmsg", "id", "w1", "s", "bye")
	wc := a.nextJSON(t, "wclose")
	if wc.Val("code") != 4001.0 || wc.Val("reason") != "done" {
		t.Fatalf("wclose %s", jsonx.Marshal(wc))
	}
	a.sendJSON(t, "t", "wopen", "id", "w2", "path", "/nope")
	// A refused upgrade is ws's error in CLOSING: only the close reaches
	// the phone.
	if wc := a.nextJSON(t, "wclose"); wc.Val("id") != "w2" || wc.Val("code") != 1006.0 || wc.Val("reason") != "" {
		t.Fatalf("wclose %s", jsonx.Marshal(wc))
	}
	// new WebSocket() throws for a fragment: that one is werr.
	a.sendJSON(t, "t", "wopen", "id", "w3", "path", "/ws#x")
	if msg := a.nextJSON(t, "werr").Val("message"); msg != "The URL contains a fragment identifier" {
		t.Fatalf("werr %v", msg)
	}
}

// TestTunnelStaysOnTheLocalServer: a path that does not begin with a slash
// would be read as part of the address.
func TestTunnelStaysOnTheLocalServer(t *testing.T) {
	var dialed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { dialed.Add(1) }))
	defer other.Close()
	away := "@" + strings.TrimPrefix(other.URL, "http://") + "/x"

	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: localServer(t)}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	a.sendJSON(t, "t", "hreq", "id", "h1", "method", "GET", "path", away, "headers", jsonx.NewObject())
	if msg := a.nextJSON(t, "herr").Val("message"); msg != badPath {
		t.Fatalf("herr %v", msg)
	}
	a.sendJSON(t, "t", "wopen", "id", "w1", "path", away)
	if msg := a.nextJSON(t, "werr").Val("message"); msg != badPath {
		t.Fatalf("werr %v", msg)
	}

	relay2 := newMockRelay(t)
	startClient(t, ClientConfig{ServerURL: relay2.srv.URL, ConnectCode: "e2e-code", LocalAddr: localServer(t), E2E: true}, fastTiming)
	b := relay2.accept(t)
	b.register(t, 2)
	p := openPhone(t, b, "tun", "e2e-code")
	p.s.SendFrame(frameOf("t", "hreq", "id", "1", "method", "GET", "path", away, "headers", jsonx.NewObject()))
	if msg := p.next(t, "herr").Val("message"); msg != badPath {
		t.Fatalf("herr %v", msg)
	}
	p.s.SendFrame(frameOf("t", "wopen", "id", "2", "path", away))
	if msg := p.next(t, "werr").Val("message"); msg != badPath {
		t.Fatalf("werr %v", msg)
	}
	if n := dialed.Load(); n != 0 {
		t.Fatalf("the other server was asked %d times", n)
	}
}

func TestClientBackoffDoubles(t *testing.T) {
	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, fastTiming)
	var times []time.Time
	for i := 0; i < 5; i++ {
		a := relay.accept(t)
		times = append(times, time.Now())
		a.nextJSON(t, "register")
		_ = a.ws.Close(1011, "boom")
	}
	s := waitState(t, c, "error")
	if s.LastError == nil || *s.LastError != "Relay connection closed (1011: boom)" {
		t.Fatalf("lastError %v", s.LastError)
	}
	gaps := []time.Duration{}
	for i := 1; i < len(times); i++ {
		gaps = append(gaps, times[i].Sub(times[i-1]))
	}
	// 20ms, 40ms, 80ms, 80ms (capped).
	if gaps[0] < 15*time.Millisecond || gaps[1] < 35*time.Millisecond || gaps[2] < 70*time.Millisecond || gaps[3] < 70*time.Millisecond {
		t.Fatalf("gaps %v", gaps)
	}
	if gaps[3] > 2*time.Second {
		t.Fatalf("not capped: %v", gaps)
	}
	// A registration resets the delay.
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	c.mu.Lock()
	d := c.reconnectDelay
	c.mu.Unlock()
	if d != fastTiming.reconnectMin {
		t.Fatalf("delay %v", d)
	}
}

func TestClientNormalCloseReconnectsWithoutError(t *testing.T) {
	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	_ = a.ws.Close(websocket.StatusNormalClosure, "")
	relay.accept(t)
	if s := c.Status(); s.State != "connecting" || s.LastError != nil {
		t.Fatalf("status %+v", s)
	}
}

func TestClientRegisterTimeout(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.registerTimeout = 60 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	relay.accept(t)
	s := waitState(t, c, "error")
	if *s.LastError != RegisterTimeoutMessage {
		t.Fatalf("lastError %s", *s.LastError)
	}
	relay.accept(t) // dials again
	if c.Status().State != "error" {
		t.Fatalf("a retry keeps the error showing: %s", c.Status().State)
	}
}

func TestClientHeartbeatTerminatesSilentRelay(t *testing.T) {
	relay := newMockRelay(t)
	relay.noRead.Store(true) // never reads: pings go unanswered
	tm := fastTiming
	tm.heartbeat = 40 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	a := relay.accept(t)
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	waitState(t, c, "connected")
	relay.accept(t) // terminated, then dialed again
	s := c.Status()
	if s.LastError == nil || *s.LastError != "Relay connection closed (1006)" {
		t.Fatalf("lastError %v", s.LastError)
	}
}

// A relay that stops reading this socket (a slow phone) answers no pings and
// leaves our sends stuck; it is held on to for backedUpMissedBeats beats, not
// dropped after one (#486, ported from electron/mobile-relay-client.ts).
func TestClientHeartbeatHoldsOnToBackedUpRelay(t *testing.T) {
	relay := newMockRelay(t)
	relay.noRead.Store(true)
	tm := fastTiming
	tm.heartbeat = 50 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	a := relay.accept(t)
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	waitState(t, c, "connected")
	c.mu.Lock()
	rc := c.conn
	c.mu.Unlock()
	// More than the loopback socket buffers take: the writer stays stuck.
	rc.out.enqueue(websocket.MessageBinary, make([]byte, 64<<20))
	start := time.Now()
	time.Sleep(4 * tm.heartbeat)
	if n := relay.dials.Load(); n != 1 {
		t.Fatalf("dropped a backed-up relay after %v (dials %d)", time.Since(start), n)
	}
	if s := c.Status(); s.State != "connected" {
		t.Fatalf("state %s", s.State)
	}
	relay.accept(t) // stuck past the relay's own stall cut-off: gone after all
	if d := time.Since(start); d < (backedUpMissedBeats-1)*tm.heartbeat {
		t.Fatalf("gave up after %v", d)
	}
}

// Any frame from the relay counts as an answer to a ping.
func TestClientHeartbeatCountsFramesAsAlive(t *testing.T) {
	relay := newMockRelay(t)
	relay.noRead.Store(true) // pongs never come back
	tm := fastTiming
	tm.heartbeat = 40 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	a := relay.accept(t)
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	waitState(t, c, "connected")
	for range 30 { // 300 ms, over 7 beats
		a.sendJSON(t, "t", "pong-ish")
		time.Sleep(10 * time.Millisecond)
	}
	if n := relay.dials.Load(); n != 1 {
		t.Fatalf("dropped a relay that kept talking (dials %d)", n)
	}
	relay.accept(t) // falls silent: dropped
}

// A half-open relay socket leaves Ping unanswered; bounding Ping with
// pingTimeout detects the dead link and reconnects before the next heartbeat
// tick rather than hanging on rc.ctx.
func TestClientHeartbeatPingTimeoutReconnectsBeforeNextBeat(t *testing.T) {
	relay := newMockRelay(t)
	relay.noRead.Store(true) // accepts TCP/WS writes, never responds with pong
	tm := fastTiming
	tm.heartbeat = 400 * time.Millisecond
	tm.pingTimeout = 50 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	a := relay.accept(t)
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	waitState(t, c, "connected")

	start := time.Now()
	relay.accept(t) // must reconnect on ping timeout (~450ms), well before tick 2 (~800ms)
	elapsed := time.Since(start)
	if elapsed >= 700*time.Millisecond {
		t.Fatalf("reconnect took %v; ping timeout did not fire before second heartbeat beat", elapsed)
	}
	s := c.Status()
	if s.LastError == nil || *s.LastError != "Relay connection closed (1006)" {
		t.Fatalf("lastError %v", s.LastError)
	}
}

// A ping timeout must still respect backed-up sends (#486) and not drop the
// socket early while outbound bytes are queued.
func TestClientHeartbeatPingTimeoutRespectsBackedUpRelay(t *testing.T) {
	relay := newMockRelay(t)
	relay.noRead.Store(true)
	tm := fastTiming
	tm.heartbeat = 50 * time.Millisecond
	tm.pingTimeout = 20 * time.Millisecond
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	a := relay.accept(t)
	a.sendJSON(t, "t", "registered", "proto", 2.0)
	waitState(t, c, "connected")
	c.mu.Lock()
	rc := c.conn
	c.mu.Unlock()
	rc.out.enqueue(websocket.MessageBinary, make([]byte, 64<<20))

	time.Sleep(4 * tm.heartbeat)
	if n := relay.dials.Load(); n != 1 {
		t.Fatalf("ping timeout prematurely dropped a backed-up relay (dials %d)", n)
	}
}

func TestClientWatchdogRedialsStuckDial(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.watchdog = 20 * time.Millisecond
	tm.dialStuck = 60 * time.Millisecond
	startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, tm)
	relay.accept(t)
	start := time.Now()
	relay.accept(t)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("watchdog took %v", d)
	}
}

func TestClientReplacedStaysDownUntilReconnect(t *testing.T) {
	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	_ = a.ws.Close(4000, "replaced")
	s := waitState(t, c, "replaced")
	if *s.LastError != ReplacedMessage {
		t.Fatalf("lastError %s", *s.LastError)
	}
	time.Sleep(150 * time.Millisecond)
	if n := relay.dials.Load(); n != 1 {
		t.Fatalf("redialed %d", n)
	}
	c.Reconnect()
	a = relay.accept(t)
	a.register(t, 2)
	if s := waitState(t, c, "connected"); s.LastError != nil {
		t.Fatalf("lastError %v", *s.LastError)
	}
}

func TestClientErrorFrameAndStop(t *testing.T) {
	relay := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c"}, fastTiming)
	a := relay.accept(t)
	a.nextJSON(t, "register")
	a.sendJSON(t, "t", "error", "message", "Invalid registration key")
	s := waitState(t, c, "error")
	if *s.LastError != "Invalid registration key" {
		t.Fatalf("lastError %s", *s.LastError)
	}
	c.Stop()
	select {
	case <-a.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("socket not closed")
	}
	if c.Status().State != "stopped" {
		t.Fatalf("state %s", c.Status().State)
	}
}

func TestClientInvalidURL(t *testing.T) {
	c := startClient(t, ClientConfig{ServerURL: "ftp://x", ConnectCode: "c"}, fastTiming)
	s := waitState(t, c, "error")
	if !strings.HasPrefix(*s.LastError, "Invalid URL: ftp://x/agent?th=") {
		t.Fatalf("lastError %s", *s.LastError)
	}
}

func TestClientPush(t *testing.T) {
	relay := newMockRelay(t)
	var pushed atomic.Value
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", OnPushResult: func(f *jsonx.Object) { pushed.Store(string(jsonx.Marshal(f))) }}, fastTiming)
	frame := frameOf("t", "push", "id", "p1")
	if c.Push(frame) {
		t.Fatal("pushed while connecting")
	}
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")
	if !c.Push(frame) {
		t.Fatal("push refused")
	}
	if got := a.nextJSON(t, "push"); got.Val("id") != "p1" {
		t.Fatalf("push %s", jsonx.Marshal(got))
	}
	a.sendJSON(t, "t", "pushed", "id", "p1", "ok", true)
	deadline := time.Now().Add(5 * time.Second)
	for pushed.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if pushed.Load() != `{"t":"pushed","id":"p1","ok":true}` {
		t.Fatalf("pushed %v", pushed.Load())
	}
}

// ---- E2E -------------------------------------------------------------------------

type fakeHost struct {
	mu       sync.Mutex
	handoffs []string
}

func (h *fakeHost) LAN(context.Context) (string, error) {
	return `{"port":1,"hosts":["10.0.0.2"]}`, nil
}

func (h *fakeHost) Handoff(_ context.Context, path, method string, body []byte) (int, string, error) {
	h.mu.Lock()
	h.handoffs = append(h.handoffs, method+" "+path+" "+string(body))
	h.mu.Unlock()
	return 200, `{"ok":true}`, nil
}

func (h *fakeHost) HandoffWS(ctx context.Context, path string) (*websocket.Conn, *http.Response, error) {
	return nil, nil, io.EOF
}

// phone is the initiator end of an E2E tunnel through the mock relay.
type phone struct {
	s      *relaye2e.Session
	frames chan *jsonx.Object
}

func openPhone(t *testing.T, a *agentSide, id, code string) *phone {
	a.sendJSON(t, "t", "wopen", "id", id, "path", E2ETunnelPath)
	a.nextJSON(t, "wopened")
	p := &phone{frames: make(chan *jsonx.Object, 256)}
	ready := make(chan struct{})
	p.s = relaye2e.NewSession(relaye2e.Options{
		Role: relaye2e.Initiator, Code: code, StreamedBodies: true, ResponseWindow: true,
		Send: func(data []byte, text bool) {
			kind := byte(binWBin)
			if text {
				kind = binWText
			}
			a.sendBinary(t, kind, id, data)
		},
		OnReady: func() { close(ready) },
		OnFrame: func(f *jsonx.Object) { p.frames <- f },
		OnError: func(msg string) { t.Errorf("phone: %s", msg) },
	})
	if err := p.s.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for m := range a.msgs {
			if m.text || len(m.data) < 2 {
				continue
			}
			if string(m.data[2:2+m.data[1]]) != id {
				continue
			}
			p.s.OnMessage(m.data[2+m.data[1]:], m.data[0] == binWText)
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("handshake never finished")
	}
	return p
}

func (p *phone) next(t *testing.T, typ string) *jsonx.Object {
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

func TestClientE2ETunnel(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	host := &fakeHost{}
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "e2e-code", E2E: true, LocalAddr: local, Host: host}, fastTiming)
	a := relay.accept(t)
	a.register(t, 2)
	waitState(t, c, "connected")

	// Plaintext requests are refused on an E2E pairing.
	a.sendJSON(t, "t", "hreq", "id", "plain", "method", "GET", "path", "/hello")
	hres := a.nextJSON(t, "hres")
	if hres.Val("status") != 403.0 {
		t.Fatalf("hres %s", jsonx.Marshal(hres))
	}
	if m := a.next(t); m.text || string(m.data[2+m.data[1]:]) != E2EOnlyMessage {
		t.Fatalf("chunk %q", m.data)
	}
	a.nextJSON(t, "hend")
	a.sendJSON(t, "t", "wopen", "id", "plainws", "path", "/ws")
	if a.nextJSON(t, "werr").Val("message") != E2EOnlyMessage {
		t.Fatal("plain socket not refused")
	}

	p := openPhone(t, a, "tun", "e2e-code")
	h := jsonx.NewObject()
	h.Set("x-phone", "e")
	p.s.SendFrame(frameOf("t", "hreq", "id", "1", "method", "GET", "path", "/hello", "headers", h))
	if f := p.next(t, "hres"); f.Val("status") != 200.0 {
		t.Fatalf("hres %s", jsonx.Marshal(f))
	}
	if b := p.next(t, "hchunk").Val("b").([]byte); string(b) != "hi identity e" {
		t.Fatalf("chunk %q", b)
	}
	p.next(t, "hend")

	p.s.SendFrame(frameOf("t", "hreq", "id", "2", "method", "GET", "path", "/__alma_lan__?x=1", "headers", jsonx.NewObject()))
	f := p.next(t, "hres")
	if string(jsonx.Marshal(f.Val("headers"))) != `{"content-type":"application/json"}` {
		t.Fatalf("lan headers %s", jsonx.Marshal(f))
	}
	if b := p.next(t, "hchunk").Val("b").([]byte); string(b) != `{"port":1,"hosts":["10.0.0.2"]}` {
		t.Fatalf("lan %q", b)
	}

	// An in-process handoff with a streamed body.
	p.s.SendFrame(frameOf("t", "hreq", "id", "3", "method", "POST", "path", HandoffApprovalPath, "headers", jsonx.NewObject(), "stream", true))
	p.s.SendFrame(frameOf("t", "hbody", "id", "3", "b", []byte(`{"a":1}`)))
	p.s.SendFrame(frameOf("t", "hreqend", "id", "3"))
	if f := p.next(t, "hres"); f.Val("status") != 200.0 {
		t.Fatalf("handoff %s", jsonx.Marshal(f))
	}
	p.next(t, "hend")
	host.mu.Lock()
	got := strings.Join(host.handoffs, "|")
	host.mu.Unlock()
	if got != `POST /api/handoff/tool-approvals {"a":1}` {
		t.Fatalf("handoffs %s", got)
	}

	// A large body waits on the response window until the phone acks.
	p.s.SendFrame(frameOf("t", "hreq", "id", "4", "method", "GET", "path", "/big", "headers", jsonx.NewObject()))
	p.next(t, "hres")
	n := 0
	for n < 100*1024 {
		n += len(p.next(t, "hchunk").Val("b").([]byte))
	}
	p.next(t, "hend")
	p.s.SendFrame(frameOf("t", "hrack", "n", float64(n)))

	// Past the window the body waits for the phone's acks.
	p.s.SendFrame(frameOf("t", "hreq", "id", "5", "method", "GET", "path", "/huge", "headers", jsonx.NewObject()))
	p.next(t, "hres")
	sent := 0
	stall := time.After(300 * time.Millisecond)
window:
	for {
		select {
		case f := <-p.frames:
			if f.Val("t") != "hchunk" {
				t.Fatalf("frame %s", jsonx.Marshal(f))
			}
			sent += len(f.Val("b").([]byte))
		case <-stall:
			break window
		}
	}
	if sent < ResponseWindowBytes || sent >= ResponseWindowBytes+chunkSize {
		t.Fatalf("sent %d before any ack", sent)
	}
	for sent < 600*1024 {
		p.s.SendFrame(frameOf("t", "hrack", "n", float64(ResponseWindowBytes)))
		sent += len(p.next(t, "hchunk").Val("b").([]byte))
	}
	p.next(t, "hend")

	// Proxied sockets inside the tunnel.
	p.s.SendFrame(frameOf("t", "wopen", "id", "ws1", "path", "/ws"))
	p.next(t, "wopened")
	p.s.SendFrame(frameOf("t", "wmsg", "id", "ws1", "s", "yo"))
	if s := p.next(t, "wmsg").Val("s"); s != "echo:yo" {
		t.Fatalf("wmsg %v", s)
	}
	if c.Status().ActiveTunnels != 1 {
		t.Fatalf("tunnels %d", c.Status().ActiveTunnels)
	}
	a.sendJSON(t, "t", "wclose", "id", "tun")
	deadline := time.Now().Add(5 * time.Second)
	for c.Status().ActiveTunnels != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.Status().ActiveTunnels != 0 {
		t.Fatal("tunnel not closed")
	}
}

// ---- protocol 3: per-stream credit ------------------------------------------------

func (a *agentSide) registerWindow(t *testing.T, proto int, window float64) {
	t.Helper()
	a.nextJSON(t, "register")
	a.sendJSON(t, "t", "registered", "proto", float64(proto), "window", window)
}

// streamBytes counts the payload of the binary frames on stream id that
// arrive until quiet (nothing for 150 ms), and whether a JSON frame of
// type end arrived for it.
func (a *agentSide) streamBytes(t *testing.T, id, end string) (n int, ended bool) {
	t.Helper()
	for {
		select {
		case m := <-a.msgs:
			if !m.text {
				if string(m.data[2:2+m.data[1]]) == id {
					n += len(m.data) - 2 - int(m.data[1])
				}
				continue
			}
			v, _ := jsonx.Parse(m.data)
			if o, _ := jsonx.AsObject(v); o != nil && o.Val("t") == end && o.Val("id") == id {
				ended = true
			}
		case <-time.After(150 * time.Millisecond):
			return n, ended
		}
	}
}

func TestClientProto3ResponseBodyStopsAtWindow(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.registerWindow(t, 3, 64*1024)
	waitState(t, c, "connected")
	if c.Protocol() != 3 {
		t.Fatalf("proto %d", c.Protocol())
	}
	a.sendJSON(t, "t", "hreq", "id", "h1", "method", "GET", "path", "/huge", "headers", jsonx.NewObject())
	a.nextJSON(t, "hres")
	sent, ended := a.streamBytes(t, "h1", "hend")
	if ended || sent < 64*1024 || sent >= 64*1024+chunkSize {
		t.Fatalf("before any ack: sent %d ended %v", sent, ended)
	}
	// An ack for an unknown stream or a bad n changes nothing.
	a.sendJSON(t, "t", "ack", "id", "nope", "n", 1e9)
	a.sendJSON(t, "t", "ack", "id", "h1", "n", -5.0)
	if more, _ := a.streamBytes(t, "h1", "hend"); more != 0 {
		t.Fatalf("moved on a bad ack: %d", more)
	}
	total := sent
	for i := 0; !ended; i++ {
		if i > 100 {
			t.Fatalf("never ended; sent %d", total)
		}
		a.sendJSON(t, "t", "ack", "id", "h1", "n", float64(sent))
		sent, ended = a.streamBytes(t, "h1", "hend")
		total += sent
	}
	if total != 600*1024 {
		t.Fatalf("total %d", total)
	}
}

func TestClientProto3CancelledResponseWaitingForCreditStops(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.registerWindow(t, 3, 64*1024)
	waitState(t, c, "connected")
	a.sendJSON(t, "t", "hreq", "id", "h1", "method", "GET", "path", "/huge", "headers", jsonx.NewObject())
	a.nextJSON(t, "hres")
	a.streamBytes(t, "h1", "hend")
	a.sendJSON(t, "t", "hcancel", "id", "h1")
	if n, ended := a.streamBytes(t, "h1", "hend"); n != 0 || ended {
		t.Fatalf("after cancel: %d %v", n, ended)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.unacked) != 0 || len(c.creditWake) != 0 {
		t.Fatalf("credit left: %v %v", c.unacked, c.creditWake)
	}
}

func TestClientProto3BridgedSocketHeldOnItsWindow(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.registerWindow(t, 3, 1000) // below the floor: 64 KiB
	waitState(t, c, "connected")
	a.sendJSON(t, "t", "wopen", "id", "w1", "path", "/flood")
	a.nextJSON(t, "wopened")
	// 40 KiB, then 80 KiB: out of credit, the socket is not read on.
	if n, _ := a.streamBytes(t, "w1", "wclose"); n != 80*1024 {
		t.Fatalf("first window: %d", n)
	}
	// The other stream keeps flowing.
	a.sendJSON(t, "t", "wopen", "id", "w2", "path", "/flood")
	a.nextJSON(t, "wopened")
	if n, _ := a.streamBytes(t, "w2", "wclose"); n != 80*1024 {
		t.Fatalf("second stream: %d", n)
	}
	a.sendJSON(t, "t", "ack", "id", "w1", "n", 80*1024.0)
	if n, _ := a.streamBytes(t, "w1", "wclose"); n != 80*1024 {
		t.Fatalf("after the ack: %d", n)
	}
	// The phone closing the stream lets its reader go.
	a.sendJSON(t, "t", "wclose", "id", "w1")
	time.Sleep(50 * time.Millisecond)
	c.mu.Lock()
	_, waiting := c.creditWake["w1"]
	_, counted := c.unacked["w1"]
	c.mu.Unlock()
	if waiting || counted {
		t.Fatalf("w1 still tracked: waiting %v counted %v", waiting, counted)
	}
}

func TestClientProto2RelayHasNoWindow(t *testing.T) {
	relay := newMockRelay(t)
	local := localServer(t)
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", LocalAddr: local}, fastTiming)
	a := relay.accept(t)
	a.registerWindow(t, 2, 64*1024)
	waitState(t, c, "connected")
	if c.Protocol() != 2 {
		t.Fatalf("proto %d", c.Protocol())
	}
	a.sendJSON(t, "t", "wopen", "id", "w1", "path", "/flood")
	a.nextJSON(t, "wopened")
	if n, _ := a.streamBytes(t, "w1", "wclose"); n != 200*1024 {
		t.Fatalf("proto 2: %d", n)
	}
	// A newer relay than we speak: we stay on ours.
	a.sendJSON(t, "t", "registered", "proto", 7.0)
	time.Sleep(20 * time.Millisecond)
	if c.Protocol() != 3 {
		t.Fatalf("proto %d", c.Protocol())
	}
}
