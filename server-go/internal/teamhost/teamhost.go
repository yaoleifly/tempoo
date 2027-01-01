// Package teamhost is the Go side of the team runtime (B18): the member
// listener a hosting Alma opens on settings.team.host.port (0.0.0.0) and
// the team relay tunnel that reaches it from outside the LAN.
//
// Node keeps deciding: TeamCore starts and stops hosting and
// syncTeamRelay picks the relay config. Go owns the sockets: it binds the
// listener, holds the members' /ws/team connections (presence,
// broadcasts, revocation) and runs the relay client toward the listener.
// It reads the team tables itself for auth, me, members, policy and files
// (reads.go) and writes them for join and the member's profile
// (writes.go), so the tables have two writers, Go and Node, serialized by
// SQLite. What needs Node's memory (channels, messages, submit) is a
// bridge call or proxied to Node's own listener app on a secret-guarded
// loopback port.
package teamhost

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
)

// Group is the kill switch (the team-host route group in ROUTES.md).
const Group = "team-host"

// NodeBridgePath is where Node drives the runtime (X-Alma-Go-Secret).
const NodeBridgePath = "/__alma_go/team-host-node"

// statusDebounce coalesces relay status reports to Node (as B17 does).
const statusDebounce = 250 * time.Millisecond

// RTFunc calls Node's /__alma_go/team-host-rt with an op:
//
//	{op:'auth', query}             → {member: object|null}
//	{op:'presence', ids}           → {teamName}
//	{op:'view', what, …}           → see listener.view
//	{op:'relay-status', status}    → {ok}
//	{op:'members-changed'}         → {ok} once membersChanged's broadcast reached Go
//	{op:'busy', ids}               → {busy: [threadBusy(id, 'team'), …]}
//	{op:'submit', threadId, author, body}
//	                               → {value: core.submit's answer} | {error:{status,message}}
//	{op:'submit-added', threadId, messageId}
//	                               → {ok} once Go's row is indexed and its message_added reached Go
//	{op:'join', code, name, avatar} / {op:'me', authorization, name, avatar}
//	                               → the B38 writes, while ALMA_NODE_TEAM_HOST_WRITES=1
type RTFunc func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)

// Config wires a Runtime.
type Config struct {
	RT RTFunc
	// Secret is sent to Node's listener app on every proxied request.
	Secret string
	// RelayHTTP returns the client the relay is dialed with (proxy settings).
	RelayHTTP func() *http.Client
	// ListenHost is the listener's bind address ("" is 0.0.0.0).
	ListenHost string
	// DB is the shared database (nil until it opens): the listener's
	// member reads and writes (ReadsEnabled, WritesEnabled). Without DB or
	// Settings they go through RT.
	DB func() *sql.DB
	// Settings reads the stored settings row (the organizer's name and
	// Gravatar).
	Settings func(context.Context) (*jsonx.Object, error)
	// DataDir holds gallery_cache, where the team's files live.
	DataDir string
	// PublicPort is Node's this.port: a stored image's URL is
	// http://localhost:<it>/api/gallery/cache/<name> (the views rewrite it).
	PublicPort int
	// BeginWrite holds a thread against Go's turns while a submission's row
	// is written here (threads.Service.BeginWrite); nil keeps the row in Node.
	BeginWrite func(threadID string) (end func(), ok bool)
	// relayTiming shortens the relay client's timers in tests.
	newRelay func(mobilerelay.ClientConfig) *mobilerelay.Client

	// G283 (idle.go): the listener with no Node behind it.
	//
	// NodeIdle reports the lazy Node child idle (no relay status reports
	// then: one would wake it).
	NodeIdle func() bool
	// Wake asks for the Node child (no wait); nil: an idle listener never
	// wakes it.
	Wake func(reason string)
	// Busy is threadBusy(id, 'team') while Node is idle; nil: Node answers.
	Busy func(threadID string) bool
	// Added indexes and broadcasts a member's post Go wrote (the
	// submit-added op) while Node is idle; false: Node does.
	Added func(ctx context.Context, threadID, messageID string, userPart bool) bool
	// Parked reports a stop from a child being parked: the listener and its
	// member sockets stay, answered here until the next child adopts them.
	Parked func() bool
	// Local gets every frame fanOut sends to the members (G288): Node's
	// emitLocal, for the organizer's own /ws/team sockets Go holds while
	// Node is idle.
	Local func(frame []byte)
	// StatusChanged reports a tunnel status change while Node is idle
	// (G288): what Node's relay-status op runs, broadcastTeamStatus.
	StatusChanged func()
	// OnMemberSubmit is invoked asynchronously after a team member's message
	// lands in a Team channel without Team Alma answering (multi-bot routing).
	OnMemberSubmit func(ctx context.Context, threadID, authorName, text string)
}

// Runtime is the listener (while hosting) and the relay client.
type Runtime struct {
	cfg Config

	mu       sync.Mutex
	host     *listener
	relay    *mobilerelay.Client
	relayKey string
	// relayKey without the registration key, which is relayToken
	relayRest, relayToken string
	relayLog              mobilerelay.Logger
	closed                bool

	notifyMu      sync.Mutex
	notifyPending bool
	notifyTimer   *time.Timer

	events eventQueue // G283: thread events fanned out while idle
}

// New makes an idle runtime.
func New(cfg Config) *Runtime {
	return &Runtime{cfg: cfg}
}

// Start binds the listener on port, proxying what Go does not answer to
// backend (Node's listener app, host:port). A running listener is stopped
// first (TeamCore stops before it starts; this is the safety net).
func (rt *Runtime) Start(port int, backend string) error {
	rt.mu.Lock()
	old := rt.host
	// G283: Node's listener app takes over the idle listener on its port;
	// the member sockets stay, and Node hears who is connected.
	if old != nil && backend != "" && old.port == port && old.adopt(backend) {
		rt.mu.Unlock()
		log.Printf("[team-host] Node took over the listener on port %d (%d member socket(s))", port, len(old.memberIDs()))
		if len(old.memberIDs()) > 0 {
			go func() { _, _ = old.reportPresence() }()
		}
		return nil
	}
	rt.host = nil
	closed := rt.closed
	rt.mu.Unlock()
	if old != nil {
		old.stop()
	}
	if closed {
		return errClosed
	}
	l, err := startListener(rt, port, backend)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		l.stop()
		return errClosed
	}
	rt.host = l
	rt.mu.Unlock()
	return nil
}

// Stop closes the listener and its member sockets (1001 host stopping).
func (rt *Runtime) Stop() {
	rt.mu.Lock()
	l := rt.host
	rt.host = nil
	rt.mu.Unlock()
	if l != nil {
		l.stop()
	}
}

func (rt *Runtime) listener() *listener {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.host
}

// Addr is the listener's address ("" while not hosting); tests.
func (rt *Runtime) Addr() string {
	if l := rt.listener(); l != nil {
		return l.ln.Addr().String()
	}
	return ""
}

// ApplyRelay runs the team relay tunnel for config (Node's syncTeamRelay
// choice: serverUrl, connectCode, registrationKey, deviceName, port), or
// stops it for nil. The same config again is a no-op.
func (rt *Runtime) ApplyRelay(config *jsonx.Object) {
	key, rest, token := "null", "null", ""
	if config != nil {
		rest = string(jsonx.Marshal([]any{config.Val("serverUrl"), config.Val("connectCode"),
			config.Val("port"), config.Val("deviceName")}))
		token, _ = config.Val("registrationKey").(string)
		key = rest + "\n" + token
	}
	rt.mu.Lock()
	if rt.closed || key == rt.relayKey {
		rt.mu.Unlock()
		return
	}
	old := rt.relay
	if old != nil && rest == rt.relayRest && mobilerelay.SameAccount(rt.relayToken, token) {
		// The account's token was renewed: the members on the tunnel stay.
		rt.relayKey, rt.relayToken = key, token
		rt.mu.Unlock()
		old.SetRegistrationKey(token)
		return
	}
	rt.relay, rt.relayKey, rt.relayRest, rt.relayToken = nil, key, rest, token
	rt.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	if config == nil {
		rt.notify()
		return
	}
	str := func(k string) string { s, _ := config.Val(k).(string); return s }
	// relayLog's file (userData/logs/mobile-relay.log), shared with the
	// phone tunnel as in Node.
	rt.relayLog.SetFile(str("logFile"))
	cc := mobilerelay.ClientConfig{
		ServerURL:       str("serverUrl"),
		ConnectCode:     str("connectCode"),
		RegistrationKey: str("registrationKey"),
		DeviceName:      str("deviceName"),
		E2E:             false, // members speak plain HTTP/WS to the relay URL
		LocalAddr:       "127.0.0.1:" + jsonx.FormatNumber(jsonx.ToNumber(config.Val("port"))),
		OnStateChange:   rt.notify,
		Log:             &rt.relayLog,
	}
	if rt.cfg.RelayHTTP != nil {
		cc.RelayHTTP = rt.cfg.RelayHTTP()
	}
	newRelay := mobilerelay.NewClient
	if rt.cfg.newRelay != nil {
		newRelay = rt.cfg.newRelay
	}
	c := newRelay(cc)
	rt.mu.Lock()
	if rt.closed || rt.relayKey != key {
		rt.mu.Unlock()
		return
	}
	rt.relay = c
	rt.mu.Unlock()
	c.Start()
	rt.notify()
}

// RelayStatus is the tunnel's status (stopped without one).
func (rt *Runtime) RelayStatus() mobilerelay.Status {
	rt.mu.Lock()
	c := rt.relay
	rt.mu.Unlock()
	if c == nil {
		return mobilerelay.StoppedStatus()
	}
	return c.Status()
}

// Close stops the listener and the tunnel for good.
func (rt *Runtime) Close() {
	rt.mu.Lock()
	rt.closed = true
	l, c := rt.host, rt.relay
	rt.host, rt.relay = nil, nil
	rt.mu.Unlock()
	if l != nil {
		l.stop()
	}
	if c != nil {
		c.Stop()
	}
	rt.notifyMu.Lock()
	if rt.notifyTimer != nil {
		rt.notifyTimer.Stop()
	}
	rt.notifyMu.Unlock()
}

// notify tells Node the tunnel's status changed (coalesced).
func (rt *Runtime) notify() {
	if rt.cfg.NodeIdle != nil && rt.cfg.NodeIdle() {
		// G283: the next Node's relay op reads the status; G288: the
		// organizer's windows hear of it now.
		if rt.cfg.StatusChanged != nil {
			go rt.cfg.StatusChanged()
		}
		return
	}
	if rt.cfg.RT == nil {
		return
	}
	rt.notifyMu.Lock()
	defer rt.notifyMu.Unlock()
	if rt.notifyPending {
		return
	}
	rt.notifyPending = true
	rt.notifyTimer = time.AfterFunc(statusDebounce, func() {
		rt.notifyMu.Lock()
		rt.notifyPending = false
		rt.notifyMu.Unlock()
		b := jsonx.NewObject()
		b.Set("op", "relay-status")
		b.Set("status", rt.RelayStatus().JSON())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = rt.cfg.RT(ctx, b)
	})
}

// call is one RT call with a deadline.
func (rt *Runtime) call(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error) {
	if l := rt.listener(); l != nil && l.backendAddr() == "" {
		// G283: no Node behind the listener; what Go cannot answer waits
		// for one.
		out, err := rt.callIdle(ctx, l, body)
		if !errors.Is(err, errDefer) {
			return out, err
		}
		op, _ := body.Val("op").(string)
		if !l.awaitBackend(ctx, "team host "+op) {
			return nil, errNoNode
		}
	}
	if rt.cfg.RT == nil {
		return nil, errNoNode
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return rt.cfg.RT(ctx, body)
}

// ServeNode answers Node's calls (the caller checked the secret):
//
//	{op:'start', port, backend} → {ok:true} | {error}
//	{op:'stop'}
//	{op:'broadcast', raw, revoke:[ids]}
//	{op:'disconnect', memberId}
//	{op:'relay', config|null}
//	{op:'status'}
//
// Every answer carries `relay` (the tunnel's status) and `ids` (the
// connected member ids).
func (rt *Runtime) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, over, err := httpx.ReadBody(r, 64<<20)
	if err != nil || over {
		httpx.Error(w, r, 400, "bad request")
		return
	}
	v, err := jsonx.Parse(data)
	in, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		httpx.Error(w, r, 400, "bad request")
		return
	}
	out := jsonx.NewObject()
	switch in.Val("op") {
	case "start":
		port := jsonx.ToNumber(in.Val("port"))
		backend, _ := in.Val("backend").(string)
		if port != float64(int(port)) || port < 0 || port > 65535 || backend == "" {
			httpx.Error(w, r, 400, "bad request")
			return
		}
		if err := rt.Start(int(port), backend); err != nil {
			out.Set("error", err.Error())
		} else {
			out.Set("ok", true)
			if l := rt.listener(); l != nil {
				out.Set("gen", float64(l.gen))
			}
		}
	case "stop":
		if rt.cfg.Parked != nil && rt.cfg.Parked() {
			rt.Detach() // G283
		} else {
			rt.Stop()
		}
		out.Set("ok", true)
	case "broadcast":
		raw, ok := in.Val("raw").(string)
		if !ok {
			httpx.Error(w, r, 400, "bad request")
			return
		}
		revoke := map[string]bool{}
		if list, ok := in.Val("revoke").([]any); ok {
			for _, x := range list {
				if id, ok := x.(string); ok {
					revoke[id] = true
				}
			}
		}
		if l := rt.listener(); l != nil {
			l.broadcast([]byte(raw), revoke)
		}
		out.Set("ok", true)
	case "disconnect":
		id, _ := in.Val("memberId").(string)
		if l := rt.listener(); l != nil {
			l.disconnect(id)
		}
		out.Set("ok", true)
	case "relay":
		cfg, _ := jsonx.AsObject(in.Val("config"))
		rt.ApplyRelay(cfg)
	case "status":
	default:
		httpx.Error(w, r, 400, "unknown op")
		return
	}
	out.Set("relay", rt.RelayStatus().JSON())
	ids := []any{}
	if l := rt.listener(); l != nil {
		for _, id := range l.memberIDs() {
			ids = append(ids, id)
		}
	}
	out.Set("ids", ids)
	httpx.JSON(w, r, 200, out)
}
