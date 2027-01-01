package mobilerelay

// G37: syncMobileRelayFromSettings in Go. The settings row decides what
// runs: the relay clients (the Runtime) and, for an E2E pairing, LAN
// direct. Node no longer computes the config; under ALMA_GO_RELAY_SYNC its
// sync is a `{op:'sync'}` to here, and the Go server syncs at boot and
// after its own settings writes. The same settings again are a no-op.

import (
	"context"
	"log"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SyncConfig is syncMobileRelayFromSettings' computation on the stored
// settings: the config link.apply gets (nil: stop) and the key it is
// deduplicated by (JSON null for nil).
func SyncConfig(st *jsonx.Object, deviceName, logFile string, now int64) (*jsonx.Object, string) {
	c, ok := readConfig(st)
	if !ok {
		// `settings.mobileRelay || {}` of a truthy non-object: nothing set.
		c = config{e2e: true}
	}
	if !(c.enabled && c.serverURL != "" && c.connectCode != "") {
		return nil, "null"
	}
	// A retired code's answer is signed with that code, so only E2E pairings keep them.
	retired := []any{}
	if c.e2e {
		for _, v := range retiredCodes(st, now) {
			e, _ := jsonx.AsObject(v)
			if code, _ := e.Val("code").(string); code != c.connectCode {
				retired = append(retired, code)
			}
		}
	}
	key := string(jsonx.Marshal([]any{c.serverURL, c.connectCode, c.registrationKey, c.e2e, deviceName, retired}))
	cfg := jsonx.NewRecord(7)
	cfg.Set("serverUrl", c.serverURL)
	cfg.Set("connectCode", c.connectCode)
	if c.registrationKey != "" {
		cfg.Set("registrationKey", c.registrationKey)
	}
	cfg.Set("e2eEncryption", c.e2e)
	cfg.Set("deviceName", deviceName)
	cfg.Set("retiredCodes", retired)
	if logFile != "" {
		cfg.Set("logFile", logFile)
	} else {
		cfg.Set("logFile", nil)
	}
	return cfg, key
}

// SyncerConfig wires a Syncer.
type SyncerConfig struct {
	Relay *Runtime
	// Settings reads the stored settings row.
	Settings func(ctx context.Context) (*jsonx.Object, error)
	// DeviceName is macDisplayName() for the stored settings.
	DeviceName func(st *jsonx.Object) string
	// LogFile is mobileRelayLogFile() (userData/logs/mobile-relay.log).
	LogFile string
	// LocalAddr is 127.0.0.1:<public port>, where LAN direct's tunnels go.
	LocalAddr string
	// DeclinedPath is userData/lan-firewall-tailnet-declined.
	DeclinedPath string
	now          func() time.Time // tests
}

// Syncer owns what the relay settings start: the relay clients and LAN direct.
type Syncer struct {
	cfg SyncerConfig

	mu      sync.Mutex
	applied bool
	key     string
	rest    string // key without the registration key
	lan     *LanDirect
	closed  bool
	typed   atomic.Pointer[[]string] // ManualTailnetHosts of the last sync
}

// NewSyncer makes a Syncer and points the runtime's LAN answers at it.
func NewSyncer(cfg SyncerConfig) *Syncer {
	s := &Syncer{cfg: cfg}
	if cfg.Relay != nil {
		cfg.Relay.lanJSON = s.LANJSON
		cfg.Relay.onSync = s.Sync
		cfg.Relay.rtcAnswer = s.AnswerRTC
	}
	return s
}

// Sync applies the stored settings (syncMobileRelayFromSettings).
func (s *Syncer) Sync(ctx context.Context) {
	// One sync at a time, each reading the row inside: a slower sync never
	// applies settings older than one already applied.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.cfg.LogFile != "" {
		s.cfg.Relay.log.SetFile(s.cfg.LogFile) // LAN direct's lines too, before the first apply
	}
	st, err := s.cfg.Settings(ctx)
	if err != nil {
		s.cfg.Relay.log.Log("error", "Failed to sync from settings:", err.Error())
		return
	}
	now := time.Now()
	if s.cfg.now != nil {
		now = s.cfg.now()
	}
	typed := ManualTailnetHosts(st)
	s.typed.Store(&typed)
	deviceName := ""
	if s.cfg.DeviceName != nil {
		deviceName = s.cfg.DeviceName(st)
	}
	cfg, key := SyncConfig(st, deviceName, s.cfg.LogFile, now.UnixMilli())
	if s.applied && key == s.key {
		return
	}
	rest := "null"
	if cfg != nil {
		bare := cfg.Clone()
		bare.Delete("registrationKey")
		rest = string(jsonx.Marshal(bare))
	}
	onlyKey := s.applied && rest == s.rest
	s.applied, s.key, s.rest = true, key, rest
	if onlyKey {
		// LAN direct does not use the relay's key: the phones at home stay.
		s.cfg.Relay.Apply(cfg)
		return
	}
	s.lan.Stop()
	s.lan = nil
	if cfg != nil && cfg.Val("e2eEncryption") == true {
		code, _ := cfg.Val("connectCode").(string)
		lan := NewLanDirect(LanDirectConfig{
			Code: code, LocalAddr: s.cfg.LocalAddr, Host: s.cfg.Relay.host,
			Log: &s.cfg.Relay.log, DeclinedPath: s.cfg.DeclinedPath,
			Tailnet: s.manualTailnet,
		})
		if err := lan.Start(); err != nil {
			log.Printf("[LanDirect] Failed to start: %v", err)
		} else {
			s.lan = lan
		}
	}
	s.cfg.Relay.Apply(cfg)
}

// manualTailnet is network.tailnetAddress as of the last sync: a settings
// write syncs, so an address typed in Settings is offered without a restart.
func (s *Syncer) manualTailnet() []string {
	if p := s.typed.Load(); p != nil {
		return *p
	}
	return nil
}

func (s *Syncer) current() *LanDirect {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lan
}

// LANJSON is JSON.stringify(lanDirect?.candidates() ?? null).
func (s *Syncer) LANJSON() string {
	if l := s.current(); l != nil {
		return l.CandidatesJSON()
	}
	return "null"
}

// AnswerRTC answers a phone's WebRTC offer with LAN direct's peer (off
// while LAN direct is: a pairing without E2E).
func (s *Syncer) AnswerRTC(ctx context.Context, offer string) (string, error) {
	l := s.current()
	if l == nil {
		return "", errRTCOff
	}
	return l.AnswerRTC(ctx, offer)
}

// LanFirewall is the live status' lanFirewall: {name, port} or nil.
func (s *Syncer) LanFirewall() any {
	l := s.current()
	if l == nil {
		return nil
	}
	name, port := l.Firewall(), l.Port()
	if name == "" || port == 0 {
		return nil
	}
	o := jsonx.NewRecord(2)
	o.Set("name", name)
	o.Set("port", float64(port))
	return o
}

// Firewall is the FirewallBridge go-b96-bridge.ts served from Node: op
// state ({running, port, instance, execPath}) and op set ({stored}).
func (s *Syncer) Firewall(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
	l := s.current()
	if args == nil {
		args = jsonx.NewObject()
	}
	out := jsonx.NewObject()
	switch op {
	case "state":
		port, instance, ok := l.FirewallTarget()
		if !ok {
			out.Set("running", false)
			return out, nil
		}
		out.Set("running", true)
		out.Set("port", float64(port))
		out.Set("instance", float64(instance))
		out.Set("execPath", lanExecPath())
	case "set":
		instance, ok := args.Val("instance").(float64)
		found := ""
		if args.Val("found") == "windows" {
			found = "windows"
		}
		out.Set("stored", ok && instance == math.Trunc(instance) && l.StoreFirewall(int64(instance), found))
	default:
		out.Set("error", "unknown op "+strconv.Quote(op))
	}
	return out, nil
}

// Close stops LAN direct for good (the runtime is closed by its owner).
func (s *Syncer) Close() {
	s.mu.Lock()
	s.closed = true
	lan := s.lan
	s.lan = nil
	s.mu.Unlock()
	lan.Stop()
}
