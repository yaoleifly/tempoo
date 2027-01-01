package iabhost

import (
	"context"
	_ "embed"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G23: the host socket while Node is idle.
//
// The native app dials /ws/iab-host at every launch. Go used to wait for
// Node there (the welcome carries Node's in-page engine, and the WebRTC
// bridge is Node's), so a lazy Node woke at every launch. With Config.Idle
// true when the host dials, Go sends the welcome itself (the engine is
// embedded: iab_page_engine.js, pinned to iabManager.ts's IAB_PAGE_ENGINE
// by TestPageEngineMatchesNode) and dials Node's bridge only once Node is
// up for another reason (Config.NodeReady). Until then it keeps what the
// bridge would have told Node: the host's last hello/targets and its last
// rtc_bridge ready (attachNativeHost ignores every other frame until a
// ready, and there is no session to answer while Node is down); a
// response for Node cannot come, Node asked nothing. Both are replayed
// when the bridge attaches.
//
// Kill switch ALMA_NODE_GEN_LAZY_IABHOST=1 (server: Idle is never true):
// the host waits for Node, which the dial wakes.

//go:embed iab_page_engine.js
var pageEngine string

// PageEngine is the script that gives a page its locator and outline.
func PageEngine() string { return pageEngine }

// Welcome is Node's welcome frame: JSON.stringify({type:'welcome',
// version:1, engine: IAB_PAGE_ENGINE}).
func Welcome() []byte {
	o := jsonx.NewObject()
	o.Set("type", "welcome")
	o.Set("version", 1)
	o.Set("engine", pageEngine)
	return jsonx.Marshal(o)
}

// bridgeAttachWait bounds AwaitHandover.
const bridgeAttachWait = 30 * time.Second

// bridge is one host's socket to Node (Node's attachNativeHost and
// iabNativeHost.attach(ws, {bridged: true})).
type bridge struct {
	mu     sync.Mutex
	up     *client // nil until attached
	closed bool
	// While not attached: the frames replayed on attach.
	hello, ready []byte
	done         chan struct{} // closed once attached or given up
	doneOnce     sync.Once
}

func newBridge(up *client) *bridge {
	b := &bridge{up: up, done: make(chan struct{})}
	if up != nil {
		b.finish()
	}
	return b
}

func (b *bridge) finish() { b.doneOnce.Do(func() { close(b.done) }) }

// toNode passes a host frame up; kind is what it is ("hello", "ready",
// "rtc", "response").
func (b *bridge) toNode(kind string, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.up != nil {
		b.up.send(data)
		return
	}
	switch kind {
	case "hello":
		b.hello = data
	case "ready":
		b.ready = data
	}
}

// attach makes up the bridge and replays what Node missed; false when the
// host has gone meanwhile.
func (b *bridge) attach(up *client) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	if b.hello != nil {
		up.send(b.hello)
	}
	if b.ready != nil {
		up.send(b.ready)
	}
	b.hello, b.ready = nil, nil
	b.up = up
	b.finish()
	return true
}

// close ends the bridge with the host; it returns the attached socket (nil
// if none).
func (b *bridge) close() *client {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.finish()
	return b.up
}

// idle reports a host dial Go answers without Node.
func (h *Hub) idle() bool { return h.cfg.Idle != nil && h.cfg.Idle() }

// dialUpstream dials Node's bridge and reads (and returns) its welcome.
func (h *Hub) dialUpstream() (*client, []byte, error) {
	dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	up, err := h.cfg.Upstream(dctx)
	var welcome []byte
	if err == nil {
		up.SetReadLimit(-1)
		_, welcome, err = up.Read(dctx)
	}
	if err != nil {
		if up != nil {
			_ = up.CloseNow()
		}
		return nil, nil, err
	}
	return newClient(up), welcome, nil
}

// attachLater waits for Node, then dials the bridge for host c.
func (h *Hub) attachLater(ctx context.Context, c *client, b *bridge) {
	if h.cfg.NodeReady == nil || h.cfg.NodeReady(ctx) != nil {
		return
	}
	upc, _, err := h.dialUpstream() // Node's welcome: the host has Go's
	if err != nil {
		h.cfg.Logf("iab host: Node bridge unavailable: %v", err)
		b.finish()
		// As if Node had gone: the app dials again, now through Node.
		c.closeAfterQueued(websocket.StatusServiceRestart, "server restarting")
		return
	}
	if !b.attach(upc) {
		upc.closeAfterQueued(websocket.StatusNormalClosure, "")
		return
	}
	h.relayDown(c, upc)
}

// relayDown sends the host every frame Node sends on the bridge.
func (h *Hub) relayDown(c, upc *client) {
	for {
		_, data, err := upc.conn.Read(context.Background())
		if err != nil {
			break
		}
		c.send(data)
	}
	// Node went away: the bridge is gone, so the app dials again.
	c.closeAfterQueued(websocket.StatusServiceRestart, "server restarting")
}

// AwaitHandover is for a caller about to reach a just-woken Node (the
// server's awaitHandovers): a host that dialed while Node was idle is
// Node's (agent browser tool, herdr computer ops, the WebRTC bridge) only
// once its bridge has attached.
func (h *Hub) AwaitHandover(ctx context.Context) {
	h.mu.Lock()
	b := h.hostBridge
	h.mu.Unlock()
	if b == nil {
		return
	}
	t := time.NewTimer(bridgeAttachWait)
	defer t.Stop()
	select {
	case <-b.done:
	case <-t.C:
		b.finish()
		h.cfg.Logf("iab host: the Node bridge did not attach in %s", bridgeAttachWait)
	case <-ctx.Done():
	}
}
