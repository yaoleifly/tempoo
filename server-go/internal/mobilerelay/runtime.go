package mobilerelay

// Runtime (B17) owns the relay connection in the Go server: the main
// client of the current pairing and one client per retired E2E code, their
// reconnect loops, and the tunnels they carry. Node still decides what to
// run (syncMobileRelayFromSettings reads the settings row, the computer's
// display name and the retired codes, and dedupes on the same key) and
// sends it here through NodeBridgePath; it keeps a mirror of the status for
// its synchronous readers (pushCapable) and serves what lives in its
// memory (LAN direct, the handoff endpoints) through the rt bridge.

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/userquestion"
)

// NodeBridgePath is where Node drives the runtime (X-Alma-Go-Secret).
const NodeBridgePath = "/__alma_go/mobile-relay-node"

// statusDebounce coalesces status reports to Node.
const statusDebounce = 250 * time.Millisecond

// RTFunc calls Node's /__alma_go/mobile-relay-rt with an op.
type RTFunc func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)

// RuntimeConfig wires a Runtime.
type RuntimeConfig struct {
	// LocalAddr is 127.0.0.1:<public port> (this server).
	LocalAddr string
	// RelayHTTP returns the client the relay is dialed with (proxy settings).
	RelayHTTP func() *http.Client
	// RT reaches Node; DialNode opens a WebSocket on Node with the secret.
	RT       RTFunc
	DialNode func(ctx context.Context, path string) (*websocket.Conn, *http.Response, error)
	// Questions is the Go dispatcher: the question handoff paths are
	// answered here, not by Node.
	Questions *userquestion.Dispatcher
	// Approvals is the Go tool-approval dispatcher, likewise.
	Approvals *toolapproval.Dispatcher
	// Pushed takes the relay's answers to push frames (G37b: Go's
	// mobilepush.Sender); nil hands them to Node's mobilePush.
	Pushed func(frame *jsonx.Object)
	timing *timing
}

// Runtime is the set of relay clients.
type Runtime struct {
	cfg  RuntimeConfig
	host Host
	log  Logger

	mu      sync.Mutex
	key     string
	keyRest string // key without the registration key, which is token
	token   string
	main    *Client
	retired []*Client
	closed  bool

	notifyMu      sync.Mutex
	notifyPending bool
	notifyTimer   *time.Timer

	// G37 (Syncer): LAN direct's candidates are answered here, and Node's
	// `sync` op runs the Go sync; both nil while Node runs LAN direct.
	lanJSON func() string
	onSync  func(ctx context.Context)
	// rtcAnswer answers a phone's WebRTC offer (rtcdirect.go); nil: off.
	rtcAnswer func(ctx context.Context, offer string) (string, error)
	// onChange hears the main client's state changes and refusals (Renewer.Poke).
	onChange func()
}

// NewRuntime makes an idle runtime.
func NewRuntime(cfg RuntimeConfig) *Runtime {
	rt := &Runtime{cfg: cfg}
	rt.host = &bridgeHost{owner: rt, rt: cfg.RT, dial: cfg.DialNode, questions: cfg.Questions, approvals: cfg.Approvals, local: cfg.LocalAddr}
	return rt
}

// Status is the main client's status (stopped without one).
func (rt *Runtime) Status() Status {
	rt.mu.Lock()
	c := rt.main
	rt.mu.Unlock()
	if c == nil {
		return StoppedStatus()
	}
	return c.Status()
}

// Main is the main client (nil while the relay is off); tests.
func (rt *Runtime) Main() *Client {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.main
}

// Apply runs config (Node's MobileRelayConfig plus retiredCodes, deviceName
// and logFile), or stops everything for nil. The same config again is a no-op.
func (rt *Runtime) Apply(config *jsonx.Object) {
	key, rest, token := "null", "null", ""
	if config != nil {
		rest = string(jsonx.Marshal([]any{config.Val("serverUrl"), config.Val("connectCode"),
			config.Val("e2eEncryption"), config.Val("deviceName"), config.Val("retiredCodes")}))
		token, _ = config.Val("registrationKey").(string)
		key = rest + "\n" + token
	}
	if config != nil {
		if f, ok := config.Val("logFile").(string); ok {
			rt.log.SetFile(f)
		}
	}
	rt.mu.Lock()
	if rt.closed || (key == rt.key && rt.key != "") {
		rt.mu.Unlock()
		return
	}
	old, oldRetired := rt.main, rt.retired
	if old != nil && rest == rt.keyRest && SameAccount(rt.token, token) {
		// A fresh token of the same account: the links that are up stay up.
		rt.key, rt.token = key, token
		rt.mu.Unlock()
		old.SetRegistrationKey(token)
		for _, c := range oldRetired {
			c.SetRegistrationKey(token)
		}
		return
	}
	rt.main, rt.retired, rt.key, rt.keyRest, rt.token = nil, nil, key, rest, token
	rt.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	for _, c := range oldRetired {
		c.Stop()
	}
	if config == nil {
		rt.notify()
		return
	}
	str := func(k string) string { s, _ := config.Val(k).(string); return s }
	base := ClientConfig{
		ServerURL:       str("serverUrl"),
		RegistrationKey: str("registrationKey"),
		DeviceName:      str("deviceName"),
		LocalAddr:       rt.cfg.LocalAddr,
		Host:            rt.host,
		Phone:           true, // the paired phones' relay
		Log:             &rt.log,
	}
	if rt.cfg.RelayHTTP != nil {
		base.RelayHTTP = rt.cfg.RelayHTTP()
	}
	t := defaultTiming
	if rt.cfg.timing != nil {
		t = *rt.cfg.timing
	}
	mainCfg := base
	mainCfg.ConnectCode = str("connectCode")
	mainCfg.E2E = config.Val("e2eEncryption") == true
	mainCfg.OnStateChange = rt.notify
	mainCfg.OnRefused = rt.changed
	mainCfg.OnPushResult = rt.pushed
	main := newClient(mainCfg, t)
	var retired []*Client
	codes, _ := config.Val("retiredCodes").([]any)
	for _, v := range codes {
		code, ok := v.(string)
		if !ok {
			continue
		}
		rc := base
		rc.ConnectCode = code
		rc.E2E = true
		rc.Retired = true
		retired = append(retired, newClient(rc, t))
	}
	rt.mu.Lock()
	if rt.closed || rt.key != key {
		rt.mu.Unlock()
		return
	}
	rt.main, rt.retired = main, retired
	rt.mu.Unlock()
	main.Start()
	for _, c := range retired {
		c.Start()
	}
	extra := ""
	if len(retired) > 0 {
		extra = "(+" + jsonx.FormatNumber(float64(len(retired))) + " retired)"
	}
	rt.log.Log("log", "Client started for", str("serverUrl"), extra)
	rt.notify()
}

// Reconnect dials the main client again; false without one.
func (rt *Runtime) Reconnect() bool {
	rt.mu.Lock()
	c := rt.main
	rt.mu.Unlock()
	if c == nil {
		return false
	}
	c.Reconnect()
	return true
}

// Push sends a push frame through the main client.
func (rt *Runtime) Push(frame *jsonx.Object) bool {
	rt.mu.Lock()
	c := rt.main
	rt.mu.Unlock()
	return c != nil && c.Push(frame)
}

// Close stops every client for good.
func (rt *Runtime) Close() {
	rt.mu.Lock()
	rt.closed = true
	old, oldRetired := rt.main, rt.retired
	rt.main, rt.retired = nil, nil
	rt.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	for _, c := range oldRetired {
		c.Stop()
	}
	rt.notifyMu.Lock()
	if rt.notifyTimer != nil {
		rt.notifyTimer.Stop()
	}
	rt.notifyMu.Unlock()
}

// Refused is the main client's Refused.
func (rt *Runtime) Refused() (key string, times int) {
	if c := rt.Main(); c != nil {
		return c.Refused()
	}
	return "", 0
}

// changed wakes the Renewer.
func (rt *Runtime) changed() {
	if rt.onChange != nil {
		rt.onChange()
	}
}

// notify tells Node the status changed (coalesced).
func (rt *Runtime) notify() {
	rt.changed()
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
		b.Set("op", "status")
		b.Set("status", rt.Status().JSON())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = rt.cfg.RT(ctx, b)
	})
}

// pushed hands a `pushed` frame to Node's mobilePush.
func (rt *Runtime) pushed(frame *jsonx.Object) {
	if rt.cfg.Pushed != nil {
		rt.cfg.Pushed(frame)
		return
	}
	if rt.cfg.RT == nil {
		return
	}
	go func() {
		b := jsonx.NewObject()
		b.Set("op", "pushed")
		b.Set("frame", frame)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = rt.cfg.RT(ctx, b)
	}()
}

// ServeNode answers Node's calls (the caller checked the secret):
// {op:'apply', config} | {op:'push', frame} | {op:'reconnect'} | {op:'status'}
// | {op:'sync'} (G37).
func (rt *Runtime) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, over, err := httpx.ReadBody(r, 8<<20)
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
	case "apply":
		cfg, _ := jsonx.AsObject(in.Val("config"))
		rt.Apply(cfg)
	case "push":
		frame, ok := jsonx.AsObject(in.Val("frame"))
		out.Set("sent", ok && rt.Push(frame))
	case "reconnect":
		out.Set("ok", rt.Reconnect())
	case "sync": // G37: Node's syncMobileRelayFromSettings
		if rt.onSync == nil {
			httpx.Error(w, r, 400, "unknown op")
			return
		}
		rt.onSync(context.WithoutCancel(r.Context()))
	case "status":
	default:
		httpx.Error(w, r, 400, "unknown op")
		return
	}
	out.Set("status", rt.Status().JSON())
	httpx.JSON(w, r, 200, out)
}

// bridgeHost answers the tunnels' in-process paths from Node.
type bridgeHost struct {
	owner     *Runtime
	rt        RTFunc
	dial      func(ctx context.Context, path string) (*websocket.Conn, *http.Response, error)
	questions *userquestion.Dispatcher
	approvals *toolapproval.Dispatcher
	local     string
}

func (h *bridgeHost) LAN(ctx context.Context) (string, error) {
	if h.owner != nil && h.owner.lanJSON != nil {
		return h.owner.lanJSON(), nil
	}
	if h.rt == nil {
		return "null", nil
	}
	b := jsonx.NewObject()
	b.Set("op", "lan")
	out, err := h.rt(ctx, b)
	if err != nil {
		return "", err
	}
	s, _ := out.Val("json").(string)
	return s, nil
}

// RTC answers the phone's WebRTC offer, sent over the relay.
func (h *bridgeHost) RTC(ctx context.Context, body []byte) (int, string) {
	var answer func(ctx context.Context, offer string) (string, error)
	if h.owner != nil {
		answer = h.owner.rtcAnswer
	}
	return rtcAnswerJSON(ctx, body, answer)
}

func (h *bridgeHost) Handoff(ctx context.Context, path, method string, body []byte) (int, string, error) {
	if h.questions != nil && path == HandoffQuestionPath {
		status, text := h.questions.HandleRaw(method, body)
		return status, text, nil
	}
	if h.approvals != nil && path == HandoffApprovalPath {
		status, text := h.approvals.HandleRaw(method, body)
		return status, text, nil
	}
	if h.rt == nil {
		return 0, "", errNoNode
	}
	b := jsonx.NewObject()
	b.Set("op", "handoff")
	b.Set("path", path)
	b.Set("method", method)
	if body != nil {
		b.Set("body", b64Std(body))
	} else {
		b.Set("body", nil)
	}
	out, err := h.rt(ctx, b)
	if err != nil {
		return 0, "", err
	}
	text, _ := out.Val("body").(string)
	return int(jsonx.ToNumber(out.Val("status"))), text, nil
}

func (h *bridgeHost) HandoffWS(ctx context.Context, path string) (*websocket.Conn, *http.Response, error) {
	if (h.questions != nil && path == HandoffQuestionWSPath) || (h.approvals != nil && path == HandoffApprovalWSPath) {
		// This server serves the subscription itself.
		return websocket.Dial(ctx, "ws://"+h.local+path, nil)
	}
	if h.dial == nil {
		return nil, nil, errNoNode
	}
	return h.dial(ctx, path)
}
