// Package iabhost is the native desktop app's in-app browser host
// (electron/iab-native-host.ts and iab-live-host.ts): the app dials
// /ws/iab-host and registers as the host, the /api/iab/* routes it answers
// are forwarded to it, and the phone's live browser (/ws/iab/<thread>) is
// relayed to it while it is connected.
//
// The host socket also carries the WebRTC bridge (iab-rtc-bridge.ts
// attachNativeHost), which screen-live, simulator-live and iab-live in
// Node use. Go keeps that in Node: for each host it dials Node's
// /ws/iab-host with the bridge secret, where Node sends the welcome (it
// holds the in-page engine script) and attaches only the bridge. Go
// passes the host's rtc_bridge frames up and every frame Node sends down.
// While a lazy Node is idle, Go sends the welcome and dials the bridge
// once Node is up (idle.go).
package iabhost

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Group is the route group name.
const Group = "iab-host"

// HostPath is IAB_NATIVE_HOST_WS_PATH; PhonePrefix the phone's live socket.
const (
	HostPath    = "/ws/iab-host"
	PhonePrefix = "/ws/iab/"
	// NodeBridgePath is where Node reaches the hub (close-phones).
	NodeBridgePath = "/__alma_go/iab-host-node"
)

// requestTimeout is REQUEST_TIMEOUT_MS.
var requestTimeout = 60 * time.Second

// maxBufferedBytes is iab-live-host's MAX_BUFFERED_BYTES.
const maxBufferedBytes = 1_500_000

// Config holds what the hub reaches outside itself.
type Config struct {
	DB       func() *sql.DB
	Settings func(ctx context.Context) (*jsonx.Object, error)
	// Client is the global fetch, for the TURN credentials.
	Client func() *http.Client
	// Upstream dials Node's /ws/iab-host as the bridge.
	Upstream  func(ctx context.Context) (*websocket.Conn, error)
	WaitReady func(ctx context.Context) error
	// Idle (G23): Node is not up and need not be for the host socket;
	// NodeReady waits for it without asking for it (idle.go).
	Idle      func() bool
	NodeReady func(ctx context.Context) error
	Revoked   func(r *http.Request) bool
	IsPhone   func(r *http.Request) bool
	Logf      func(format string, args ...any)
	// Local is the browser the server runs itself, for /api/iab while no
	// desktop app is connected (nil: none).
	Local LocalBrowser
}

// LocalBrowser is a browser on the server's own computer (iabchrome).
type LocalBrowser interface {
	Targets() []any
	Request(ctx context.Context, op string, body any) (status int, out any)
}

type result struct {
	status int
	body   any
}

type phone struct {
	c        *client
	threadID string
}

// Hub is the module state of iab-native-host.ts and iab-live-host.ts.
type Hub struct {
	cfg Config

	mu         sync.Mutex
	host       *client
	hostBridge *bridge // the host's bridge while it waits for Node
	targets    []any
	seq        int
	pending    map[string]chan result

	lseq   int
	phones map[string]*phone
	order  []string // the phones Map's insertion order

	phoneSocks   map[*client]struct{} // sockets from phones (close-phones)
	phoneClosers []func(code int, reason string)

	turn turnCache

	rtc rtcState // G199: the native bridge's Go sessions
}

// New makes a hub.
func New(cfg Config) *Hub {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	return &Hub{cfg: cfg, pending: map[string]chan result{}, phones: map[string]*phone{}, phoneSocks: map[*client]struct{}{}}
}

// connectedLocked is isConnected().
func (h *Hub) connectedLocked() bool { return h.host != nil && h.host.open() }

// Connected is iabNativeHost.isConnected().
func (h *Hub) Connected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connectedLocked()
}

// Targets is listTargets(): the host's tabs while it is connected.
func (h *Hub) Targets() []any {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.connectedLocked() || h.targets == nil {
		return []any{}
	}
	return append([]any(nil), h.targets...)
}

// hasTarget is listTargets().some(t => t.workspaceId === ws).
func (h *Hub) hasTarget(ws string) bool { return targetIn(h.Targets(), ws) }

func targetIn(targets []any, ws string) bool {
	for _, t := range targets {
		if o, ok := jsonx.AsObject(t); ok && o.Val("workspaceId") == ws {
			return true
		}
	}
	return false
}

func errBody(msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("error", msg)
	return o
}

// Request is request(op, body): one /api/iab/<op> call to the host.
func (h *Hub) Request(ctx context.Context, op string, body any) (int, any) {
	h.mu.Lock()
	if !h.connectedLocked() {
		h.mu.Unlock()
		return 503, errBody("No in-app browser host is connected.")
	}
	h.seq++
	id := "r" + strconv.Itoa(h.seq)
	ch := make(chan result, 1)
	h.pending[id] = ch
	if body == nil {
		body = jsonx.NewObject()
	}
	f := jsonx.NewObject()
	f.Set("type", "request")
	f.Set("id", id)
	f.Set("op", op)
	f.Set("body", body)
	h.host.send(jsonx.Marshal(f))
	h.mu.Unlock()
	t := time.NewTimer(requestTimeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.status, r.body
	case <-t.C:
		h.dropPending(id)
		return 504, errBody("In-app browser host did not answer " + op + " in time.")
	case <-ctx.Done():
		h.dropPending(id)
		return 503, errBody(ctx.Err().Error())
	}
}

func (h *Hub) dropPending(id string) {
	h.mu.Lock()
	delete(h.pending, id)
	h.mu.Unlock()
}

// ServeHost serves /ws/iab-host: the connection handler's revoked-device
// close, then attach (iab-native-host), attachHost (iab-live-host) and
// Node's attachNativeHost through the bridge socket.
func (h *Hub) ServeHost(w http.ResponseWriter, r *http.Request) {
	idle := h.idle()
	c, ok := h.accept(w, r, idle)
	if !ok {
		return
	}
	defer h.dropPhoneSock(c)
	var b *bridge
	var welcome []byte
	var upc *client
	if idle {
		b, welcome = newBridge(nil), Welcome()
	} else {
		var err error
		upc, welcome, err = h.dialUpstream()
		if err != nil {
			h.cfg.Logf("iab host: Node bridge unavailable: %v", err)
			c.closeAfterQueued(websocket.StatusInternalError, "in-app browser host bridge unavailable")
			c.wait()
			return
		}
		b = newBridge(upc)
	}
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()

	h.mu.Lock()
	prev := h.host
	h.host = c
	h.targets = nil
	h.hostBridge = nil
	if idle {
		h.hostBridge = b
	}
	if prev != nil && prev != c {
		prev.closeAfterQueued(4000, "replaced by a newer host")
	}
	c.send(welcome)
	// attachHost: re-open every phone still watching.
	for _, sid := range h.order {
		h.openLocked(r.Context(), sid, h.phones[sid])
	}
	h.mu.Unlock()

	if idle {
		go h.attachLater(hctx, c, b)
	} else {
		go h.relayDown(c, upc)
	}

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			break
		}
		h.hostMessage(c, b, data)
	}
	hcancel()
	c.closeAfterQueued(websocket.StatusNormalClosure, "")
	h.rtcHostGone(c)
	upc = b.close()
	if upc != nil {
		upc.closeAfterQueued(websocket.StatusNormalClosure, "")
	}

	h.mu.Lock()
	if h.hostBridge == b {
		h.hostBridge = nil
	}
	if h.host == c {
		h.host = nil
		h.targets = nil
		for id, ch := range h.pending {
			ch <- result{503, errBody("The in-app browser host disconnected.")}
			delete(h.pending, id)
		}
		for _, sid := range h.order {
			p := h.phones[sid]
			p.c.send([]byte(`{"type":"status","bound":false}`))
			p.c.send([]byte(`{"type":"tabs","tabs":[],"activeId":""}`))
		}
	}
	h.mu.Unlock()
	c.wait()
	if upc != nil {
		upc.wait()
	}
}

// hostMessage is the host socket's three message handlers.
func (h *Hub) hostMessage(c *client, b *bridge, data []byte) {
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
	if err != nil {
		return
	}
	msg, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	switch msg.Val("type") {
	case "hello", "targets":
		// Node's iabNativeHost keeps its own copy for the agent's browser
		// tool and the herdr computer ops it sends up this bridge.
		b.toNode("hello", data)
		list, ok := msg.Val("targets").([]any)
		if !ok {
			return
		}
		kept := []any{}
		for _, t := range list {
			if o, ok := jsonx.AsObject(t); ok {
				if _, ok := o.Val("workspaceId").(string); ok {
					kept = append(kept, t)
				}
			}
		}
		h.mu.Lock()
		h.targets = kept
		h.mu.Unlock()
	case "response":
		id, ok := msg.Val("id").(string)
		if !ok {
			return
		}
		h.mu.Lock()
		ch := h.pending[id]
		delete(h.pending, id)
		h.mu.Unlock()
		if ch == nil {
			// Not Go's: an answer to a request Node sent up the bridge.
			b.toNode("response", data)
			return
		}
		status := 200
		if s, ok := msg.Val("status").(float64); ok && s == float64(int(s)) && s >= 100 && s < 600 {
			status = int(s)
		}
		body := msg.Val("body")
		if body == nil {
			body = jsonx.NewObject()
		}
		ch <- result{status, body}
	case "live":
		sid, ok := msg.Val("sid").(string)
		if !ok {
			return
		}
		inner := msg.Val("msg")
		var innerType any
		switch m := inner.(type) {
		case *jsonx.Object:
			innerType = m.Val("type")
		case []any:
		default:
			return
		}
		h.mu.Lock()
		p := h.phones[sid]
		h.mu.Unlock()
		if p == nil {
			return
		}
		if innerType == "frame" && p.c.bufferedAmount() > maxBufferedBytes {
			return
		}
		p.c.send(jsonx.Marshal(inner))
	case "rtc_bridge":
		// attachNativeHost's frames: Go reads those about its own sessions
		// (rtc.go); Node reads the rest as they came, and ready too.
		kind := "rtc"
		if m, ok := jsonx.AsObject(msg.Val("m")); ok {
			if m.Val("t") == "ready" {
				kind = "ready"
				h.mu.Lock()
				failed, back := h.rtcReadyLocked(c, m)
				h.mu.Unlock()
				failSessions(failed)
				for _, f := range back {
					safeCall(f)
				}
			} else if h.rtcFrame(c, m) {
				return
			}
		}
		b.toNode(kind, data)
	}
}

// accept is the connection handler up to the path branches.
// idle: Node is not waited for (G23).
func (h *Hub) accept(w http.ResponseWriter, r *http.Request, idle bool) (*client, bool) {
	if h.cfg.WaitReady != nil && !idle {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		err := h.cfg.WaitReady(ctx)
		cancel()
		if err != nil {
			if r.Context().Err() == nil {
				http.Error(w, "Alma server is starting", http.StatusServiceUnavailable)
			}
			return nil, false
		}
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, false
	}
	conn.SetReadLimit(100 << 20)
	c := newClient(conn)
	if h.cfg.Revoked != nil && h.cfg.Revoked(r) {
		c.closeAfterQueued(4403, "device_revoked")
		c.wait()
		return nil, false
	}
	if h.cfg.IsPhone != nil && h.cfg.IsPhone(r) {
		h.mu.Lock()
		h.phoneSocks[c] = struct{}{}
		h.mu.Unlock()
	}
	return c, true
}

func (h *Hub) dropPhoneSock(c *client) {
	h.mu.Lock()
	delete(h.phoneSocks, c)
	h.mu.Unlock()
}

// ClosePhones closes every socket a phone opened here (a paired phone was
// removed): ws.close(code, reason) over Node's phoneSockets.
func (h *Hub) ClosePhones(code int, reason string) {
	h.mu.Lock()
	for c := range h.phoneSocks {
		c.closeAfterQueued(websocket.StatusCode(code), reason)
	}
	closers := append([]func(int, string){}, h.phoneClosers...)
	h.mu.Unlock()
	for _, fn := range closers {
		fn(code, reason)
	}
}

// OnClosePhones adds what else closes when a paired phone is removed
// (G199: the Simulator screen's phone sockets).
func (h *Hub) OnClosePhones(fn func(code int, reason string)) {
	h.mu.Lock()
	h.phoneClosers = append(h.phoneClosers, fn)
	h.mu.Unlock()
}
