package mobilerelay

// Client is the Go port of electron/mobile-relay-client.ts (B17): the
// desktop side of the Alma mobile relay tunnel. It dials out to the relay
// (alma-relay, docs/PROTOCOL.md) and registers with the pairing's token
// hash; the relay then forwards the phone's HTTP requests and WebSockets
// through this one socket, and the client replays them against the local
// server (127.0.0.1:<public port>: this Go server, which routes each one to
// whichever side owns it). Frames are byte-identical to Node's.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/relaye2e"
)

const (
	// E2ETunnelPath is the single bridged socket the phone uses for the E2E tunnel.
	E2ETunnelPath = "/__alma_e2e__"
	// E2EOnlyMessage refuses plaintext traffic on an E2E pairing.
	E2EOnlyMessage = "This desktop only accepts end-to-end encrypted connections"
	// RegisterTimeoutMessage is the error of a dial the relay never registered.
	RegisterTimeoutMessage = "The relay did not answer within 20 s; check this computer's network or proxy"
	// ReplacedMessage is the error of a pairing another desktop took over.
	ReplacedMessage = "Another Alma desktop took over this pairing"

	relayCloseReplaced = 4000
	unknownTunnelClose = 4404
	relayProtocol      = 3
	// minStreamWindow is the least per-stream window protocol 3 takes from
	// the relay's `registered`.
	minStreamWindow   = 64 * 1024
	relayReadLimit    = 256 * 1024 * 1024
	backpressureLimit = 16 * 1024 * 1024
	// e2eBackpressureLimit: E2E body chunks wait until this little is
	// buffered, so other responses' frames slip between.
	e2eBackpressureLimit = 256 * 1024
	// parkedLegMax is how much a parked phone tunnel may queue while the
	// relay link is down; past it that tunnel ends, alone.
	parkedLegMax = 8 * 1024 * 1024
	// brokenTunnelClose closes one phone's tunnel whose E2E session failed
	// after its handshake (a frame lost, no answer to `sync`): that phone
	// redials, the others carry on.
	brokenTunnelClose = 4409
)

// Binary frame kinds: [kind u8][idLen u8][id][payload].
const (
	binHChunk = 1
	binHBody  = 2
	binWBin   = 3
	binWText  = 4
)

// timing holds the client's timers; tests shorten them.
type timing struct {
	reconnectMin, reconnectMax time.Duration
	heartbeat                  time.Duration
	pingTimeout                time.Duration
	registerTimeout            time.Duration
	dialStuck                  time.Duration
	watchdog                   time.Duration
	drainPoll                  time.Duration
	// parkFor is how long phone tunnels wait, parked, for the relay link to
	// come back: alma-relay keeps the phones' sockets RESUME_GRACE_S (30 s)
	// after the link dropped, so a later `resume` finds nothing anyway.
	parkFor time.Duration
	// parkedReconnectMax caps the reconnect backoff while tunnels are
	// parked, so a link that comes back within parkFor is found in time.
	parkedReconnectMax time.Duration
	// fastParkedReconnect is the first redial delay when a previously healthy
	// relay link (up >= healthySessionMs) drops with parked phone tunnels,
	// saving ~1 s inside the relay's 30 s RESUME_GRACE_S. Zero keeps reconnectMin.
	fastParkedReconnect time.Duration
	// dialHedge starts a second WebSocket dial alongside a slow first dial
	// after this wait (first open wins, loser closes before registering). Zero
	// disables hedging (used by deterministic tests).
	dialHedge time.Duration
	// refusedMin and refusedMax space the retries of a sign-in the relay
	// refused (4401, 4003): four times longer each time. Only a new key helps,
	// and SetRegistrationKey dials at once; the retries are for a relay that
	// changed its mind.
	refusedMin, refusedMax time.Duration
}

const healthySessionMs = 5_000

// The heartbeat and the backoff follow what this Mac's relay log measured
// over 2026-11-05..26 (440 link drops, 1006 each) and a ping probe to
// relay.alma.now (pong p50 167 ms, p99 482 ms, max 633 ms):
//   - 394 drops were the socket breaking under us; the next dial registered
//     in 2.5 s at the median, 93% within 5 s, 99.5% within 30 s.
//   - 46 were our heartbeat: the relay went silent, and half the redials
//     registered within 8.4 s. A silent link is a dead one, not a slow pong
//     (15x the slowest pong seen), so it is found after 10-20 s instead of
//     15-30 s, which leaves the redial time inside the relay's 30 s resume
//     grace.
//   - While phone tunnels are parked the backoff stops at 4 s (1, 2, 4, 4…),
//     instead of 1, 2, 4, 8, 16, 30 s that slept past the grace.
var defaultTiming = timing{
	reconnectMin:    time.Second,
	reconnectMax:    30 * time.Second,
	heartbeat:       10 * time.Second,
	pingTimeout:     5 * time.Second,
	registerTimeout: 20 * time.Second,
	dialStuck:       (20 + 30 + 15) * time.Second,
	watchdog:        15 * time.Second,
	drainPoll:       50 * time.Millisecond,
	parkFor:         30 * time.Second,
	// Seven+ redials fit in the 30 s grace; first redial after a healthy
	// session with parked tunnels fires nearly immediately (75 ms).
	parkedReconnectMax:  4 * time.Second,
	fastParkedReconnect: 75 * time.Millisecond,
	dialHedge:           3500 * time.Millisecond,
	refusedMin:          30 * time.Second,
	refusedMax:          time.Hour,
}

// Host is what the tunnels answer from Node's memory: the LAN-direct
// candidates and the handoff endpoints (pending tool approvals and
// AskUserQuestion requests are live turn state in Node).
type Host interface {
	// LAN is JSON.stringify(lanDirect.candidates() ?? null).
	LAN(ctx context.Context) (string, error)
	// Handoff runs handleHandoff{Approval,Question}Request; body nil is undefined.
	Handoff(ctx context.Context, path, method string, body []byte) (status int, text string, err error)
	// HandoffWS opens Node's subscription for a /ws/handoff/* path.
	HandoffWS(ctx context.Context, path string) (*websocket.Conn, *http.Response, error)
}

// ClientConfig is MobileRelayConfig.
type ClientConfig struct {
	ServerURL       string
	ConnectCode     string
	RegistrationKey string
	DeviceName      string
	E2E             bool
	Retired         bool
	// LocalAddr is 127.0.0.1:<port> of the local server.
	LocalAddr string
	Host      Host
	// Phone: the tunnels are a paired phone's (the mobile relay, not the
	// team host's), so their requests carry PhoneProofHeader.
	Phone bool
	// RelayHTTP dials the relay (the network settings' proxy).
	RelayHTTP     *http.Client
	OnStateChange func()
	OnPushResult  func(frame *jsonx.Object)
	// OnRefused hears that the relay refused the registration key (4401,
	// 4003), on its own goroutine: the Renewer trades an expired account
	// token for a fresh one.
	OnRefused func()
	Log       *Logger
}

// Status is MobileRelayStatus.
type Status struct {
	State               string
	LastError           *string
	ConnectedAt         *int64
	ActiveTunnels       int
	LastPhoneActivityAt *int64
}

// JSON is the status as Node's getStatus() object.
func (s Status) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("state", s.State)
	if s.LastError != nil {
		o.Set("lastError", *s.LastError)
	} else {
		o.Set("lastError", nil)
	}
	o.Set("connectedAt", msOrNil(s.ConnectedAt))
	o.Set("activeTunnels", float64(s.ActiveTunnels))
	o.Set("lastPhoneActivityAt", msOrNil(s.LastPhoneActivityAt))
	return o
}

func msOrNil(p *int64) any {
	if p == nil {
		return nil
	}
	return float64(*p)
}

// StoppedStatus is the status without a client.
func StoppedStatus() Status { return Status{State: "stopped"} }

// relayConn is one dial of the relay socket.
type relayConn struct {
	ctx      context.Context
	cancel   context.CancelFunc
	ws       *websocket.Conn
	out      *wsWriter
	open     atomic.Bool
	timedOut bool
	key      string // the registration key this socket registered with
	hbStop   chan struct{}
	hbOnce   sync.Once
	// missed counts heartbeats since the last ping went unanswered; -1 is no
	// ping out. Any frame from the relay, like a pong, sets it back to -1.
	missed  atomic.Int32
	pingGen atomic.Uint64
}

func (rc *relayConn) stopHeartbeat() { rc.hbOnce.Do(func() { close(rc.hbStop) }) }

// terminate is ws.terminate(): the socket is dropped, 'close' says 1006.
func (rc *relayConn) terminate() {
	rc.cancel()
	if rc.ws != nil {
		_ = rc.ws.CloseNow()
	}
}

type inflight struct{ cancel context.CancelFunc }

// Client is MobileRelayClient.
type Client struct {
	cfg ClientConfig
	t   timing

	mu             sync.Mutex
	conn           *relayConn
	state          string
	lastError      *string
	rejected       string // the relay's last `error` frame, for the close after it
	refusals       int    // refusals of the registration key in a row
	connectedAt    *int64
	lastPhone      *int64
	stopped        bool
	reconnectTimer *time.Timer
	registerTimer  *time.Timer
	reconnectDelay time.Duration
	watchdogStop   chan struct{}
	dialStartedAt  *time.Time
	proto          int
	// Protocol 3 (alma-relay >= 1.4.0): per-stream credit. The relay's
	// `registered` carries `window` and it acks what reached the phone with
	// {t:'ack', id, n}; response bodies and socket messages stop at the
	// window on their own stream, so one phone that stops reading holds back
	// only its stream. streamWindow is +Inf below protocol 3.
	streamWindow float64
	unacked      map[string]float64
	creditWake   map[string]chan struct{}
	httpAborts   map[string]*inflight
	localSockets map[string]*localSocket
	responders   map[string]*Responder
	// When each phone's E2E tunnel opened, for its lifetime in the log.
	tunnelOpened map[string]time.Time
	bodies       map[string]*streamedBody
	traffic      *trafficMeter
	repeats      *repeatGuard
	// parked holds the E2E tunnels that outlive a relay link that dropped
	// (strict-order ones only): what they send meanwhile is queued, and the
	// next `register` asks the relay (>= 1.5.0) to resume them. One phone's
	// tunnel ends alone (brokenTunnelClose) instead of every phone's with
	// the link.
	parked    map[string]*parkedLeg
	parkTimer *time.Timer

	caps relayCaps
}

// parkedLeg is one phone's E2E tunnel while the relay link is down.
type parkedLeg struct {
	r      *Responder
	opened time.Time
	queue  []parkedMsg
	bytes  int
}

type parkedMsg struct {
	data []byte
	text bool
}

// NewClient returns a stopped client.
func NewClient(cfg ClientConfig) *Client {
	return newClient(cfg, defaultTiming)
}

func newClient(cfg ClientConfig, t timing) *Client {
	c := &Client{
		cfg: cfg, t: t, state: "stopped", stopped: true, reconnectDelay: t.reconnectMin, proto: 1,
		streamWindow: math.Inf(1), unacked: map[string]float64{}, creditWake: map[string]chan struct{}{},
		httpAborts: map[string]*inflight{}, localSockets: map[string]*localSocket{},
		responders: map[string]*Responder{}, bodies: map[string]*streamedBody{}, tunnelOpened: map[string]time.Time{},
		parked: map[string]*parkedLeg{},
	}
	c.traffic = newTrafficMeter(c.log)
	c.repeats = newRepeatGuard(c.log)
	return c
}

func nowMs() int64 { return time.Now().UnixMilli() }

func (c *Client) log(level string, parts ...string) { c.cfg.Log.Log(level, parts...) }

// Status is getStatus().
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *Client) statusLocked() Status {
	return Status{State: c.state, LastError: c.lastError, ConnectedAt: c.connectedAt,
		ActiveTunnels: len(c.responders) + len(c.localSockets), LastPhoneActivityAt: c.lastPhone}
}

// Protocol is the relay protocol the current socket speaks.
func (c *Client) Protocol() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proto
}

func (c *Client) setStateLocked(state string) {
	if c.state == state {
		return
	}
	c.state = state
	// The retired codes' clients would only repeat the main one's story.
	if !c.cfg.Retired {
		level := "log"
		if state == "error" {
			level = "warn"
		}
		msg := "state " + state
		if c.lastError != nil && *c.lastError != "" {
			msg += " (" + *c.lastError + ")"
		}
		c.log(level, msg)
	}
	if c.cfg.OnStateChange != nil {
		c.cfg.OnStateChange()
	}
}

func (c *Client) setError(msg string) { c.lastError = &msg }

// Start dials in.
func (c *Client) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = false
	c.startWatchdogLocked()
	c.connectLocked()
}

func (c *Client) startWatchdogLocked() {
	if c.watchdogStop != nil {
		return
	}
	stop := make(chan struct{})
	c.watchdogStop = stop
	go func() {
		tick := time.NewTicker(c.t.watchdog)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			c.mu.Lock()
			if !c.stopped && c.state != "connected" && c.state != "replaced" && c.dialStartedAt != nil {
				if age := time.Since(*c.dialStartedAt); age >= c.t.dialStuck {
					c.log("warn", fmt.Sprintf("Still not registered after %d s; dialing again", int(math.Round(age.Seconds()))))
					c.reconnectLocked()
				}
			}
			c.mu.Unlock()
		}
	}()
}

// Reconnect dials in again now: the only way out of `replaced`, and a
// manual retry for `error`.
func (c *Client) Reconnect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refusals = 0
	c.reconnectLocked()
}

func (c *Client) reconnectLocked() {
	if c.reconnectTimer != nil {
		c.reconnectTimer.Stop()
		c.reconnectTimer = nil
	}
	c.reconnectDelay = c.t.reconnectMin
	c.stopped = false
	c.startWatchdogLocked()
	if rc := c.conn; rc != nil {
		c.conn = nil
		c.dropConn(rc, websocket.StatusNormalClosure, "Reconnecting")
	}
	c.parkLocked()
	c.teardownLocked()
	c.connectedAt = nil
	c.connectLocked()
}

// Stop closes the socket and stays down.
func (c *Client) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.clearRegisterTimerLocked()
	if c.watchdogStop != nil {
		close(c.watchdogStop)
		c.watchdogStop = nil
	}
	c.dialStartedAt = nil
	if c.reconnectTimer != nil {
		c.reconnectTimer.Stop()
		c.reconnectTimer = nil
	}
	c.teardownLocked()
	c.endParkedLocked("relay stopped")
	if rc := c.conn; rc != nil {
		c.conn = nil
		c.dropConn(rc, websocket.StatusNormalClosure, "Relay disabled")
	}
	c.setStateLocked("stopped")
	c.connectedAt = nil
}

// dropConn closes a socket this client no longer listens to.
func (c *Client) dropConn(rc *relayConn, code websocket.StatusCode, reason string) {
	rc.stopHeartbeat()
	rc.open.Store(false)
	rc.out.close()
	ws := rc.ws
	go func() {
		if ws != nil {
			_ = ws.Close(code, reason)
		}
		rc.cancel()
	}()
}

func (c *Client) tokenHash() string {
	src := c.cfg.ConnectCode
	if c.cfg.E2E {
		src = relaye2e.DeriveRoutingToken(c.cfg.ConnectCode)
	}
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:])
}

var trailingSlashes = lazyre.New(`/+$`)

func (c *Client) connectLocked() {
	if c.stopped {
		return
	}
	c.rejected = ""
	now := time.Now()
	c.dialStartedAt = &now
	// A retry after a failure keeps showing that failure until the relay
	// registers us.
	if c.state != "error" {
		c.setStateLocked("connecting")
	}
	tokenHash := c.tokenHash()
	base := trailingSlashes.ReplaceAllString(c.cfg.ServerURL, "")
	if strings.HasPrefix(base, "http") {
		base = "ws" + strings.TrimPrefix(base, "http")
	}
	target := base + "/agent?th=" + tokenHash
	if u, err := url.Parse(target); err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		c.onDisconnectLocked(ptr("Invalid URL: " + target))
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rc := &relayConn{ctx: ctx, cancel: cancel, out: newWSWriter(), hbStop: make(chan struct{})}
	c.conn = rc
	c.proto = 1
	c.streamWindow = math.Inf(1)
	c.clearRegisterTimerLocked()
	var tm *time.Timer
	tm = time.AfterFunc(c.t.registerTimeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.registerTimer == tm {
			c.registerTimer = nil
		}
		if c.conn != rc {
			return
		}
		rc.timedOut = true
		c.log("warn", RegisterTimeoutMessage)
		rc.terminate() // the reader sees the close and schedules the reconnect
	})
	c.registerTimer = tm
	go c.run(rc, target, tokenHash)
}

func ptr(s string) *string { return &s }

func (c *Client) clearRegisterTimerLocked() {
	if c.registerTimer != nil {
		c.registerTimer.Stop()
		c.registerTimer = nil
	}
}

// dialRelayHedged dials target, launching a second staggered attempt if the
// first hasn't completed TCP/TLS/WS upgrade within c.t.dialHedge. The winner
// is returned before any `register` frame is sent, so two dials can never race
// into a 4000 takeover collision. Targets the 185 x 20 s stalled-SYN timeouts
// recorded in production relay logs.
func (c *Client) dialRelayHedged(ctx context.Context, target string) (*websocket.Conn, error) {
	opts := &websocket.DialOptions{HTTPClient: c.cfg.RelayHTTP}
	hedge := c.t.dialHedge
	if hedge <= 0 || os.Getenv("ALMA_NO_RELAY_DIAL_HEDGE") == "1" {
		ws, _, err := websocket.Dial(ctx, target, opts)
		return ws, err
	}
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type res struct {
		ws  *websocket.Conn
		err error
	}
	ch := make(chan res, 2)
	launch := func() {
		go func() {
			ws, _, err := websocket.Dial(dctx, target, opts)
			if err == nil && ws != nil && dctx.Err() != nil {
				_ = ws.CloseNow()
				ch <- res{nil, dctx.Err()}
				return
			}
			ch <- res{ws, err}
		}()
	}
	launch()
	launched := 1
	timer := time.NewTimer(hedge)
	defer timer.Stop()
	var lastErr error
	for finished := 0; ; {
		select {
		case r := <-ch:
			finished++
			if r.err == nil && r.ws != nil {
				cancel()
				if launched > finished {
					go func() {
						if late := <-ch; late.ws != nil {
							_ = late.ws.CloseNow()
						}
					}()
				}
				return r.ws, nil
			}
			lastErr = r.err
			// When every started attempt has already failed (e.g. refused upgrade /
			// offline), return immediately rather than waiting for the stagger.
			if finished >= launched {
				return nil, lastErr
			}
		case <-timer.C:
			if launched == 1 {
				c.log("log", "Relay dial slow; hedging a second connection alongside")
				launch()
				launched = 2
			}
		case <-ctx.Done():
			cancel()
			go func(rem int) {
				for range rem {
					if late := <-ch; late.ws != nil {
						_ = late.ws.CloseNow()
					}
				}
			}(launched - finished)
			return nil, ctx.Err()
		}
	}
}

// run dials, registers and reads one relay socket.
func (c *Client) run(rc *relayConn, target, tokenHash string) {
	ws, err := c.dialRelayHedged(rc.ctx, target)
	if err != nil {
		c.onClose(rc, 1006, "")
		return
	}
	ws.SetReadLimit(relayReadLimit)
	c.mu.Lock()
	if c.conn != rc {
		c.mu.Unlock()
		_ = ws.CloseNow()
		return
	}
	rc.ws = ws
	rc.key = c.cfg.RegistrationKey
	rc.open.Store(true)
	c.startHeartbeatLocked(rc)
	c.mu.Unlock()
	go rc.out.run(rc.ctx, ws)

	reg := jsonx.NewObject()
	reg.Set("t", "register")
	reg.Set("tokenHash", tokenHash)
	name := c.cfg.DeviceName
	if name == "" {
		name = "Alma Desktop"
	}
	reg.Set("name", name)
	if rc.key != "" {
		reg.Set("key", rc.key)
	}
	reg.Set("proto", float64(relayProtocol))
	if c.cfg.E2E {
		// alma-relay >= 1.5.0 keeps these phones' sockets; an older one
		// drops them all, and `registered` then names none.
		c.mu.Lock()
		resume := make([]any, 0, len(c.parked))
		for id := range c.parked {
			resume = append(resume, id)
		}
		c.mu.Unlock()
		reg.Set("resume", resume)
	}
	rc.out.enqueue(websocket.MessageText, jsonx.Marshal(reg))

	for {
		typ, data, err := ws.Read(rc.ctx)
		if err != nil {
			code, reason := closeOf(err)
			if code == 1006 && reason == "" && rc.ctx.Err() == nil {
				// No close frame: say what the socket saw (EOF, a reset,
				// a timeout), so a log tells a dead path from a relay that
				// hung up.
				reason = err.Error()
			}
			c.onClose(rc, code, reason)
			// coder/websocket closes its socket on a close handshake, not on
			// a read that ends without one (EOF, a reset, a timeout), and
			// cancelling rc.ctx after the read has returned does not either:
			// each such drop left its TCP connection open, one more per
			// reconnect (Discord: Shandy1972, 78 in 28 hours).
			_ = ws.CloseNow()
			return
		}
		rc.missed.Store(-1) // the relay is reading and writing: alive
		if typ == websocket.MessageBinary {
			c.handleBinaryFrame(data)
			continue
		}
		v, perr := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
		if perr != nil {
			continue
		}
		if frame, ok := jsonx.AsObject(v); ok {
			c.handleFrame(frame)
		}
	}
}

// backedUpMissedBeats is how many heartbeats a relay may leave unanswered
// while our own sends are stuck before we give up on it: 9 x 10 s is past the
// relay's 60 s stall cut-off. A relay that stops reading this socket because a
// phone is slow can't answer pings either; dropping it after one beat redials,
// every herdr viewer resends its screens, the relay pushes back again, and
// the phones show "Reconnecting" in a loop (electron/mobile-relay-client.ts,
// #486).
const backedUpMissedBeats = 9

func (c *Client) startHeartbeatLocked(rc *relayConn) {
	rc.missed.Store(-1)
	pingTimeout := c.t.pingTimeout
	if pingTimeout <= 0 {
		pingTimeout = c.t.heartbeat
	}
	go func() {
		tick := time.NewTicker(c.t.heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-rc.hbStop:
				return
			case <-tick.C:
			}
			c.mu.Lock()
			current := c.conn == rc && rc.open.Load()
			if !current {
				c.mu.Unlock()
				continue
			}
			if missed := rc.missed.Load(); missed >= 0 {
				missed = rc.missed.Add(1)
				waiting := rc.out.buffered()
				if waiting == 0 || missed >= backedUpMissedBeats {
					if waiting > 0 {
						c.log("warn", fmt.Sprintf("Relay stopped answering pings with %d bytes stuck; reconnecting", waiting))
					} else {
						c.log("warn", "Relay stopped answering pings; reconnecting")
					}
					rc.terminate() // 'close' (1006) schedules the reconnect
					c.mu.Unlock()
					return
				}
				if missed == 1 {
					c.log("warn", fmt.Sprintf("Relay is not reading (%d bytes waiting); holding on", waiting))
				}
				c.mu.Unlock()
				continue
			}
			c.mu.Unlock()
			gen := rc.pingGen.Add(1)
			rc.missed.Store(0)
			go func() {
				pctx, cancel := context.WithTimeout(rc.ctx, pingTimeout)
				err := rc.ws.Ping(pctx)
				cancel()
				if err == nil {
					rc.missed.Store(-1)
					return
				}
				if pctx.Err() == nil || rc.ctx.Err() != nil {
					return
				}
				c.mu.Lock()
				defer c.mu.Unlock()
				if c.conn != rc || !rc.open.Load() || rc.pingGen.Load() != gen {
					return
				}
				if rc.missed.Load() < 0 || rc.out.buffered() > 0 {
					return
				}
				c.log("warn", "Relay ping timed out; reconnecting")
				rc.terminate() // 'close' (1006) schedules the reconnect
			}()
		}
	}()
}

// onClose is the socket's 'close' event.
func (c *Client) onClose(rc *relayConn, code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != rc {
		return
	}
	c.conn = nil
	rc.open.Store(false)
	rc.out.close()
	rc.stopHeartbeat()
	rc.cancel()
	c.clearRegisterTimerLocked()
	switch {
	case code == relayCloseReplaced:
		c.onReplacedLocked()
	case rc.timedOut:
		c.onDisconnectLocked(ptr(RegisterTimeoutMessage))
	case code == 1000:
		c.onDisconnectLocked(nil)
	case code == relayCloseBadToken || code == relayCloseBadKey:
		// The relay's `error` frame came just before; keep its words (or the
		// expiry) rather than "Relay connection closed (4401: …)".
		said := fmt.Sprintf("Relay connection closed (%d: %s)", code, reason)
		if c.rejected != "" {
			said = c.rejected
		}
		c.onRefusedLocked(tokenRejection(rc.key, said, time.Now()))
	default:
		msg := fmt.Sprintf("Relay connection closed (%d", code)
		if reason != "" {
			msg += ": " + reason
		}
		c.onDisconnectLocked(ptr(msg + ")"))
	}
}

// onReplacedLocked: another desktop registered this pairing; stand down.
func (c *Client) onReplacedLocked() {
	c.teardownLocked()
	c.endParkedLocked("pairing taken over")
	c.connectedAt = nil
	if c.stopped {
		c.setStateLocked("stopped")
		return
	}
	c.setError(ReplacedMessage)
	c.log("warn", ReplacedMessage+"; staying disconnected until reconnect()")
	c.setStateLocked("replaced")
}

// onRefusedLocked: the relay refused the registration key. The same key again
// gets the same answer, so the retries grow far apart (refusedMin…refusedMax)
// instead of knocking for days; a new key dials at once.
func (c *Client) onRefusedLocked(said string) {
	c.refusals++
	c.onDisconnectLocked(&said)
	if c.stopped || c.reconnectTimer == nil {
		return
	}
	c.reconnectTimer.Stop()
	delay := c.t.refusedMin
	for i := 1; i < c.refusals && delay < c.t.refusedMax; i++ {
		delay *= 4
	}
	c.reconnectAfterLocked(min(delay, c.t.refusedMax))
	// Waiting is not a dial that got stuck: with this set, the watchdog
	// dialed again after dialStuck, every 75 s, whatever the delay said.
	c.dialStartedAt = nil
	c.reconnectDelay = c.t.reconnectMin
	if c.cfg.OnRefused != nil {
		go c.cfg.OnRefused()
	}
}

// Refused is the key the relay refused last and how many times in a row it
// did; 0 when the last answer was not a refusal.
func (c *Client) Refused() (key string, times int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.RegistrationKey, c.refusals
}

// SetRegistrationKey signs in with key from the next register on. A link that
// is up stays up (the relay checks the key only then), one that is down dials
// at once, and phone tunnels waiting for the link are kept. A client that
// stood down for another desktop keeps standing down.
func (c *Client) SetRegistrationKey(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.RegistrationKey == key {
		return
	}
	c.cfg.RegistrationKey = key
	c.refusals = 0
	if c.stopped || c.state == "connected" || c.state == "replaced" {
		return
	}
	c.reconnectLocked()
}

func (c *Client) onDisconnectLocked(errMsg *string) {
	wasHealthy := c.connectedAt != nil && nowMs()-*c.connectedAt >= healthySessionMs
	if !c.stopped {
		c.parkLocked()
	}
	c.teardownLocked()
	c.connectedAt = nil
	if errMsg != nil {
		c.lastError = errMsg
		c.setStateLocked("error")
	}
	if c.stopped {
		c.setStateLocked("stopped")
		return
	}
	if c.state != "error" {
		c.setStateLocked("connecting")
	}
	delay := c.reconnectDelay
	if len(c.parked) > 0 && wasHealthy && c.t.fastParkedReconnect > 0 {
		delay = min(delay, c.t.fastParkedReconnect)
	} else if len(c.parked) > 0 && c.t.parkedReconnectMax > 0 {
		delay = min(delay, c.t.parkedReconnectMax)
	}
	c.reconnectAfterLocked(delay)
	if len(c.parked) > 0 && wasHealthy && c.t.fastParkedReconnect > 0 {
		// Next retry after the immediate attempt uses half reconnectMin (500ms default) before doubling.
		c.reconnectDelay = max(c.t.fastParkedReconnect*2, c.t.reconnectMin/2)
	} else {
		c.reconnectDelay = min(c.reconnectDelay*2, c.t.reconnectMax)
	}
}

func (c *Client) reconnectAfterLocked(delay time.Duration) {
	var tm *time.Timer
	tm = time.AfterFunc(delay, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.reconnectTimer != tm {
			return
		}
		c.reconnectTimer = nil
		c.connectLocked()
	})
	c.reconnectTimer = tm
}

func (c *Client) teardownLocked() {
	for _, f := range c.httpAborts {
		f.cancel()
	}
	clear(c.httpAborts)
	for _, s := range c.localSockets {
		s.close()
	}
	clear(c.localSockets)
	if n := len(c.responders); n > 0 {
		c.log("warn", fmt.Sprintf("relay: %d phone tunnel(s) end with this relay link (%s)", n, c.tunnelAgesLocked()))
	}
	for _, r := range c.responders {
		go r.Destroy()
	}
	clear(c.responders)
	clear(c.tunnelOpened)
	for _, b := range c.bodies {
		b.fail("Relay connection lost")
	}
	clear(c.bodies)
	clear(c.unacked)
	for id := range c.creditWake {
		c.wakeLocked(id)
	}
}

// ---- resume ------------------------------------------------------------------

// parkLocked moves the phone tunnels that may outlive the relay link to
// c.parked, before teardownLocked ends the rest.
func (c *Client) parkLocked() {
	if !c.cfg.E2E {
		return
	}
	n := 0
	for id, r := range c.responders {
		if !r.Resumable() {
			continue
		}
		c.parked[id] = &parkedLeg{r: r, opened: c.tunnelOpened[id]}
		delete(c.responders, id)
		delete(c.tunnelOpened, id)
		n++
	}
	if n == 0 {
		return
	}
	c.log("log", fmt.Sprintf("relay: %d phone tunnel(s) wait for the relay link to come back", n))
	if c.parkTimer != nil {
		c.parkTimer.Stop()
	}
	var tm *time.Timer
	tm = time.AfterFunc(c.t.parkFor, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.parkTimer == tm {
			c.parkTimer = nil
			c.endParkedLocked(fmt.Sprintf("the relay link stayed down %s", c.t.parkFor))
		}
	})
	c.parkTimer = tm
}

// endParkedLocked ends every parked tunnel.
func (c *Client) endParkedLocked(why string) {
	if c.parkTimer != nil {
		c.parkTimer.Stop()
		c.parkTimer = nil
	}
	if len(c.parked) == 0 {
		return
	}
	c.log("warn", fmt.Sprintf("relay: %d parked phone tunnel(s) end (%s)", len(c.parked), why))
	for id, leg := range c.parked {
		delete(c.parked, id)
		c.wakeLocked(id)
		go leg.r.Destroy()
	}
}

// resumeLocked takes `registered`'s `resumed` ids: those tunnels carry on
// over the new link (what they queued first, in order), the other parked
// ones end. It returns the resumed tunnels, to Resync once unlocked.
func (c *Client) resumeLocked(v any) []*Responder {
	ids, _ := v.([]any)
	var out []*Responder
	for _, x := range ids {
		id, _ := x.(string)
		leg := c.parked[id]
		if leg == nil {
			continue
		}
		delete(c.parked, id)
		c.responders[id] = leg.r
		c.tunnelOpened[id] = leg.opened
		c.unacked[id] = 0
		for _, m := range leg.queue {
			c.sendSocketMessageLocked(id, m.data, m.text)
		}
		c.wakeLocked(id)
		out = append(out, leg.r)
	}
	ended := len(c.parked)
	if len(out) > 0 || ended > 0 {
		c.log("log", fmt.Sprintf("relay: %d phone tunnel(s) resumed, %d ended; %d open", len(out), ended, len(c.responders)))
	}
	c.endParkedLocked("the relay did not keep them")
	return out
}

// ---- protocol 3 credit ---------------------------------------------------------

// spendLocked: n payload bytes went out on stream id.
func (c *Client) spendLocked(id string, n int) {
	if math.IsInf(c.streamWindow, 1) || n <= 0 {
		return
	}
	c.unacked[id] += float64(n)
}

// hasCreditLocked is whether stream id may send more (always below 3).
func (c *Client) hasCreditLocked(id string) bool {
	return c.parked[id] == nil && c.unacked[id] < c.streamWindow
}

func (c *Client) wakeLocked(id string) {
	if ch := c.creditWake[id]; ch != nil {
		close(ch)
		delete(c.creditWake, id)
	}
}

// waitForCredit returns once stream id may send more, the stream or the
// connection is gone, or ctx ends.
// A parked stream waits on until it is resumed or ended.
func (c *Client) waitForCredit(ctx context.Context, id string) {
	for {
		c.mu.Lock()
		if c.hasCreditLocked(id) {
			c.mu.Unlock()
			return
		}
		ch := c.creditWake[id]
		if ch == nil {
			ch = make(chan struct{})
			c.creditWake[id] = ch
		}
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
		c.mu.Lock()
		parked := c.parked[id] != nil
		c.mu.Unlock()
		if !parked {
			return
		}
	}
}

func (c *Client) onAckLocked(id string, n float64) {
	unacked, ok := c.unacked[id]
	if !ok || !(n > 0) {
		return
	}
	c.unacked[id] = max(0, unacked-n)
	if c.hasCreditLocked(id) {
		c.wakeLocked(id)
	}
}

// forgetStreamLocked: a stream ended; forget its credit, let its waiters go.
func (c *Client) forgetStreamLocked(id string) {
	delete(c.unacked, id)
	c.wakeLocked(id)
}

func (c *Client) forgetStream(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgetStreamLocked(id)
}

// ---- sending ------------------------------------------------------------------

// sendLocked is send(): JSON to the current socket while it is open.
func (c *Client) sendLocked(frame *jsonx.Object) {
	if rc := c.conn; rc != nil && rc.open.Load() {
		rc.out.enqueue(websocket.MessageText, jsonx.Marshal(frame))
	}
}

func (c *Client) send(frame *jsonx.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendLocked(frame)
}

func (c *Client) sendBinaryLocked(kind byte, id string, payload []byte) {
	rc := c.conn
	if rc == nil || !rc.open.Load() {
		return
	}
	if len(id) > 255 {
		return // encodeRelayBinaryFrame throws
	}
	frame := make([]byte, 0, 2+len(id)+len(payload))
	frame = append(frame, kind, byte(len(id)))
	frame = append(frame, id...)
	frame = append(frame, payload...)
	rc.out.enqueue(websocket.MessageBinary, frame)
}

// sendHTTPChunk is one piece of a tunneled response body.
func (c *Client) sendHTTPChunk(id any, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendHTTPChunkLocked(id, b)
}

func (c *Client) sendHTTPChunkLocked(id any, b []byte) {
	c.spendLocked(jsonx.ToString(id), len(b))
	if c.proto >= 2 {
		c.sendBinaryLocked(binHChunk, jsonx.ToString(id), b)
		return
	}
	c.sendLocked(frameOf("t", "hchunk", "id", id, "b", base64.StdEncoding.EncodeToString(b)))
}

// sendSocketMessage is one message to the phone on bridged socket id.
func (c *Client) sendSocketMessage(id string, data []byte, text bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if leg := c.parked[id]; leg != nil {
		leg.queue = append(leg.queue, parkedMsg{append([]byte(nil), data...), text})
		leg.bytes += len(data)
		if leg.bytes > parkedLegMax {
			delete(c.parked, id)
			c.wakeLocked(id)
			c.log("warn", fmt.Sprintf("relay: parked phone tunnel %s queued over %d bytes; ending it", shortID(id), parkedLegMax))
			go leg.r.Destroy()
		}
		return
	}
	if len(data) > relayMaxMessage-1024 {
		// The relay would close the whole link (1009), every phone with it.
		if r := c.responders[id]; r != nil {
			go r.fail(fmt.Sprintf("a %d-byte frame is over the relay's limit", len(data)))
		}
		return
	}
	c.sendSocketMessageLocked(id, data, text)
}

func (c *Client) sendSocketMessageLocked(id string, data []byte, text bool) {
	if text {
		c.spendLocked(id, len(jsonx.DecodeUTF8(data)))
	} else {
		c.spendLocked(id, len(data))
	}
	switch {
	case c.proto >= 2 && text:
		c.sendBinaryLocked(binWText, id, data)
	case c.proto >= 2:
		c.sendBinaryLocked(binWBin, id, data)
	case text:
		c.sendLocked(frameOf("t", "wmsg", "id", id, "s", jsonx.DecodeUTF8(data)))
	default:
		c.sendLocked(frameOf("t", "wmsg", "id", id, "b", base64.StdEncoding.EncodeToString(data)))
	}
}

func frameOf(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// Push asks the relay to deliver a push notification; false while the
// tunnel is down (the caller must not queue).
func (c *Client) Push(frame *jsonx.Object) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	rc := c.conn
	if c.state != "connected" || rc == nil || !rc.open.Load() {
		return false
	}
	rc.out.enqueue(websocket.MessageText, jsonx.Marshal(frame))
	return true
}

// waitForDrain waits while more than limit bytes are queued on the socket.
func (c *Client) waitForDrain(ctx context.Context, limit int) {
	c.mu.Lock()
	rc := c.conn
	c.mu.Unlock()
	if rc == nil || !rc.open.Load() {
		return
	}
	rc.out.waitDrained(ctx, limit)
}

// ---- receiving -------------------------------------------------------------------

func (c *Client) touchLocked() {
	n := nowMs()
	c.lastPhone = &n
}

func (c *Client) handleBinaryFrame(b []byte) {
	if len(b) < 2 || len(b) < 2+int(b[1]) {
		return
	}
	idEnd := 2 + int(b[1])
	id := jsonx.DecodeUTF8(b[2:idEnd])
	data := append([]byte(nil), b[idEnd:]...)
	switch b[0] {
	case binHBody:
		c.mu.Lock()
		body := c.bodies[id]
		if body == nil || !body.usable() {
			c.mu.Unlock()
			return
		}
		c.touchLocked()
		c.mu.Unlock()
		body.push(data)
	case binWBin:
		c.onPhoneSocketMessage(id, data, false)
	case binWText:
		c.onPhoneSocketMessage(id, data, true)
	}
}

func (c *Client) handleFrame(frame *jsonx.Object) {
	t, _ := frame.Val("t").(string)
	switch t {
	case "registered":
		c.mu.Lock()
		if proto := math.Floor(jsonx.ToNumber(frame.Val("proto"))); proto >= 2 {
			c.proto = int(min(proto, relayProtocol))
		} else {
			c.proto = 1
		}
		c.caps = relayCaps{}
		c.streamWindow = math.Inf(1)
		if w := jsonx.ToNumber(frame.Val("window")); c.proto >= 3 && !math.IsInf(w, 0) && !math.IsNaN(w) && w > 0 {
			c.streamWindow = max(minStreamWindow, w)
		}
		c.clearRegisterTimerLocked()
		c.dialStartedAt = nil
		c.lastError = nil
		c.refusals = 0
		n := nowMs()
		c.connectedAt = &n
		c.setStateLocked("connected")
		c.reconnectDelay = c.t.reconnectMin
		c.log("log", "Connected to relay server")
		resumed := c.resumeLocked(frame.Val("resumed"))
		c.mu.Unlock()
		for _, r := range resumed {
			r.Resync()
		}
	case "ack":
		c.mu.Lock()
		c.onAckLocked(jsField(frame, "id"), jsonx.ToNumber(frame.Val("n")))
		c.mu.Unlock()
	case "error":
		c.mu.Lock()
		c.clearRegisterTimerLocked()
		msg := orDefault(frame, "message", "Relay error")
		now := time.Now()
		c.rejected = msg
		c.setError(tokenRejection(c.cfg.RegistrationKey, msg, now))
		c.setStateLocked("error")
		if c.refusals == 0 { // the retries would only say it again
			c.log("error", "Relay rejected connection:", msg, "(this Mac sent "+describeRelayToken(c.cfg.RegistrationKey, now)+")")
		}
		c.mu.Unlock()
	case "hreq":
		if c.cfg.E2E {
			// Only the relay itself can send a plaintext request on an
			// E2E pairing; serving it would defeat the encryption.
			id := jsField(frame, "id")
			c.mu.Lock()
			h := jsonx.NewObject()
			h.Set("content-type", "text/plain; charset=utf-8")
			c.sendLocked(frameOf("t", "hres", "id", id, "status", 403.0, "headers", h))
			c.sendHTTPChunkLocked(id, []byte(E2EOnlyMessage))
			c.sendLocked(frameOf("t", "hend", "id", id))
			c.forgetStreamLocked(id)
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		c.touchLocked()
		start := c.openHTTPRequestLocked(frame)
		c.mu.Unlock()
		go start()
	case "hreqend":
		c.mu.Lock()
		body := c.bodies[jsField(frame, "id")]
		c.mu.Unlock()
		if body != nil {
			body.end()
		}
	case "pushed":
		if own := c.notePushed(frame); !own && c.cfg.OnPushResult != nil {
			c.cfg.OnPushResult(frame)
		}
	case "hcancel":
		id := jsField(frame, "id")
		c.mu.Lock()
		body := c.bodies[id]
		delete(c.bodies, id)
		f := c.httpAborts[id]
		delete(c.httpAborts, id)
		c.forgetStreamLocked(id)
		c.mu.Unlock()
		if body != nil {
			body.fail("Request cancelled by the phone")
		}
		if f != nil {
			f.cancel()
		}
	case "wopen":
		id := jsField(frame, "id")
		path := orDefault(frame, "path", "/")
		c.mu.Lock()
		c.touchLocked()
		switch {
		case path == E2ETunnelPath || strings.HasPrefix(path, E2ETunnelPath+"?"):
			c.openE2EResponderLocked(id)
		case c.cfg.E2E:
			c.sendLocked(frameOf("t", "werr", "id", id, "message", E2EOnlyMessage))
		default:
			c.openSocketLocked(id, path)
		}
		c.mu.Unlock()
	case "wmsg":
		id := jsField(frame, "id")
		if s, ok := frame.Val("s").(string); ok {
			c.onPhoneSocketMessage(id, []byte(s), true)
		} else if b, ok := frame.Val("b").(string); ok {
			c.onPhoneSocketMessage(id, b64Decode(b), false)
		}
	case "wclose":
		id := jsField(frame, "id")
		c.mu.Lock()
		c.forgetStreamLocked(id)
		if r := c.responders[id]; r != nil {
			delete(c.responders, id)
			// The phone's side of a drop is in its own report (link-drops);
			// this is when the relay told the Mac, and how long it had lived.
			code, _ := frame.Val("code").(float64)
			reason, _ := frame.Val("reason").(string)
			c.log("log", fmt.Sprintf("relay: phone tunnel %s closed after %s (code %.0f%s); %d open", shortID(id), c.tunnelAgeLocked(id), code, prefixed(" ", reason), len(c.responders)))
			delete(c.tunnelOpened, id)
			c.mu.Unlock()
			r.Destroy()
			return
		}
		if s := c.localSockets[id]; s != nil {
			delete(c.localSockets, id)
			s.close()
		}
		c.mu.Unlock()
	}
}

// onPhoneSocketMessage is a phone's WebSocket message.
func (c *Client) onPhoneSocketMessage(id string, data []byte, text bool) {
	c.mu.Lock()
	c.touchLocked()
	if r := c.responders[id]; r != nil {
		c.mu.Unlock()
		// The text/binary split tells handshake JSON from AEAD frames.
		r.OnMessage(data, text)
		return
	}
	s := c.localSockets[id]
	if s == nil {
		// A phone socket bridged to an earlier connection of ours: closing
		// it makes the phone redial now instead of timing out.
		c.sendLocked(frameOf("t", "wclose", "id", id, "code", float64(unknownTunnelClose), "reason", "Unknown tunnel; reconnect"))
		c.mu.Unlock()
		return
	}
	s.send(text, data)
	c.mu.Unlock()
}

func (c *Client) openE2EResponderLocked(id string) {
	if !c.cfg.E2E {
		// A plain pairing must never expose a decrypting endpoint.
		c.sendLocked(frameOf("t", "werr", "id", id, "message", "E2E not enabled on this desktop"))
		return
	}
	r := NewResponder(ResponderConfig{
		Code:      c.cfg.ConnectCode,
		LocalAddr: c.cfg.LocalAddr,
		Host:      c.cfg.Host,
		Phone:     c.cfg.Phone,
		Retired:   c.cfg.Retired,
		Send:      func(data []byte, text bool) { c.sendSocketMessage(id, data, text) },
		Drain: func(ctx context.Context) {
			c.waitForDrain(ctx, e2eBackpressureLimit)
			c.waitForCredit(ctx, id)
		},
		// A tunneled socket is not read while the tunnel's stream is out of credit.
		Hold:    func(ctx context.Context) { c.waitForCredit(ctx, id) },
		OnError: func(msg string) { c.log("error", "E2E tunnel error:", msg) },
		Warn:    func(msg string) { c.log("warn", msg) },
		OnBroken: func(msg string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			mine := c.responders[id]
			if mine == nil {
				if c.parked[id] != nil {
					delete(c.parked, id)
					c.wakeLocked(id)
				}
				return
			}
			delete(c.responders, id)
			delete(c.tunnelOpened, id)
			c.forgetStreamLocked(id)
			c.log("warn", fmt.Sprintf("relay: phone tunnel %s broke (%s); closing it alone, %d open", shortID(id), msg, len(c.responders)))
			c.sendLocked(frameOf("t", "wclose", "id", id, "code", float64(brokenTunnelClose), "reason", "E2E tunnel out of sync; reconnect"))
		},
		Traffic: c.traffic,
		Repeats: c.repeats,
	})
	c.responders[id] = r
	c.tunnelOpened[id] = time.Now()
	c.log("log", fmt.Sprintf("relay: phone tunnel %s opened; %d open", shortID(id), len(c.responders)))
	// The tunnel is ready at once: the relay then flushes the phone's
	// queued handshake.
	c.sendLocked(frameOf("t", "wopened", "id", id))
}

// openHTTPRequestLocked registers a tunneled request (its abort and its
// streamed body, before anything waits: body frames follow `hreq` at once)
// and returns the work that answers it.
func (c *Client) openHTTPRequestLocked(req *jsonx.Object) func() {
	rawID := req.Val("id")
	id := jsonx.ToString(rawID)
	ctx, cancel := context.WithCancel(context.Background())
	me := &inflight{cancel: cancel}
	c.httpAborts[id] = me
	method := strings.ToUpper(orDefault(req, "method", "GET"))
	hasBody := method != "GET" && method != "HEAD"
	var streamed *streamedBody
	if jsonx.Truthy(req.Val("stream")) && hasBody {
		streamed = c.openStreamedBodyLocked(id)
	}
	path := jsField(req, "path")
	headers := requestHeaders(req.Val("headers"))
	var whole []byte
	if b, ok := req.Val("b").(string); ok && b != "" && hasBody && streamed == nil {
		whole = b64Decode(b)
	}
	return func() {
		defer func() {
			c.mu.Lock()
			if c.httpAborts[id] == me {
				delete(c.httpAborts, id)
			}
			c.forgetStreamLocked(id)
			var body *streamedBody
			if streamed != nil {
				body = c.bodies[id]
				delete(c.bodies, id)
			}
			c.mu.Unlock()
			cancel()
			// Answered before reading it all: the relay discards the rest.
			if body != nil {
				body.fail("Request finished")
			}
		}()
		var body io.Reader
		switch {
		case streamed != nil:
			body = streamed
		case whole != nil:
			body = bytes.NewReader(whole)
		}
		aborted := func() bool { return ctx.Err() != nil }
		herr := func(msg string) {
			if !aborted() {
				c.log("warn", "request", id, method, logPath(path), "failed:", msg)
				c.send(frameOf("t", "herr", "id", rawID, "message", msg))
			}
		}
		if !localPath(path) {
			herr(badPath)
			return
		}
		hreq, err := http.NewRequestWithContext(ctx, method, "http://"+c.cfg.LocalAddr+path, body)
		if err != nil {
			herr(failure(fetchFailed, err))
			return
		}
		hreq.Header = headers
		markPhone(hreq.Header, c.cfg.Phone)
		resp, err := localHTTP.Do(hreq)
		if err != nil {
			herr(failure(fetchFailed, err))
			return
		}
		defer resp.Body.Close()
		c.send(frameOf("t", "hres", "id", rawID, "status", float64(resp.StatusCode), "headers", responseHeaders(resp.Header)))
		c.traffic.httpReq(method, path)
		buf := make([]byte, chunkSize)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				c.mu.Lock()
				live := c.httpAborts[id] == me
				c.mu.Unlock()
				if !live {
					return // cancelled mid-stream
				}
				c.waitForDrain(ctx, backpressureLimit)
				c.waitForCredit(ctx, id)
				c.mu.Lock()
				live = c.httpAborts[id] == me
				if live {
					c.sendHTTPChunkLocked(rawID, append([]byte(nil), buf[:n]...))
				}
				c.traffic.httpChunk(method, path, n)
				c.mu.Unlock()
				if !live {
					return
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				herr(failure(terminated, rerr))
				return
			}
		}
		c.send(frameOf("t", "hend", "id", rawID))
	}
}

func (c *Client) openStreamedBodyLocked(id string) *streamedBody {
	var body *streamedBody
	body = newStreamedBody(func(n int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.bodies[id] == body {
			c.sendLocked(frameOf("t", "hack", "id", id, "n", float64(n)))
		}
	}, func(b *streamedBody) {
		b.fail("Request body cancelled")
	})
	c.bodies[id] = body
	return body
}

// openSocketLocked bridges a phone socket to a local WebSocket.
func (c *Client) openSocketLocked(id, path string) {
	if msg := wsURLError(path); msg != "" {
		c.sendLocked(frameOf("t", "werr", "id", id, "message", msg))
		return
	}
	if old := c.localSockets[id]; old != nil {
		old.close()
	}
	s := newLocalSocket()
	c.localSockets[id] = s
	go func() {
		ws, _, err := websocket.Dial(s.ctx, "ws://"+c.cfg.LocalAddr+path, nil)
		c.mu.Lock()
		if c.localSockets[id] != s {
			c.mu.Unlock()
			if ws != nil {
				_ = ws.CloseNow()
			}
			return
		}
		if err != nil {
			delete(c.localSockets, id)
			c.sendLocked(frameOf("t", "wclose", "id", id, "code", float64(1006), "reason", ""))
			c.mu.Unlock()
			s.end()
			return
		}
		ws.SetReadLimit(localReadLimit)
		s.ws = ws
		s.out = newWSWriter()
		go s.out.run(s.ctx, ws)
		c.sendLocked(frameOf("t", "wopened", "id", id))
		c.mu.Unlock()
		for {
			typ, data, err := ws.Read(s.ctx)
			if err != nil {
				code, reason := closeOf(err)
				c.mu.Lock()
				c.forgetStreamLocked(id)
				if c.localSockets[id] == s {
					delete(c.localSockets, id)
					c.sendLocked(frameOf("t", "wclose", "id", id, "code", float64(code), "reason", reason))
				}
				c.mu.Unlock()
				s.out.close()
				_ = ws.CloseNow()
				s.end()
				return
			}
			c.sendSocketMessage(id, data, typ == websocket.MessageText)
			c.traffic.socket(path, data, typ == websocket.MessageText)
			// Not read again while this stream is out of credit (protocol 3).
			c.waitForCredit(s.ctx, id)
		}
	}()
}

// tunnelAgeLocked is how long phone tunnel id has been open ("312s").
func (c *Client) tunnelAgeLocked(id string) string {
	at, ok := c.tunnelOpened[id]
	if !ok {
		return "?"
	}
	return fmt.Sprintf("%.0fs", time.Since(at).Seconds())
}

// tunnelAgesLocked lists the open phone tunnels' ages ("a1b2 312s, c3d4 5s").
func (c *Client) tunnelAgesLocked() string {
	parts := make([]string, 0, len(c.responders))
	for id := range c.responders {
		parts = append(parts, shortID(id)+" "+c.tunnelAgeLocked(id))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}
