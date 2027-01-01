package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/health"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// relaySyncKill keeps the relay config and LAN direct in Node (G37).
const relaySyncKill = "ALMA_NODE_RELAY_SYNC"

// relaySyncOn: the Go server reads the relay settings and runs the relay
// clients and LAN direct itself (G37, mobilerelay.Syncer).
func relaySyncOn(r *router.Registry) bool {
	return r.Enabled(mobilerelay.Group) && os.Getenv(relaySyncKill) != "1"
}

// relayChildEnv tells Node (ALMA_GO_MOBILE_RELAY_URL) that the Go server
// owns the mobile relay connection (B17), and (ALMA_GO_RELAY_SYNC) that it
// computes the config and runs LAN direct as well (G37).
func relayChildEnv(env []string, r *router.Registry, port int) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "ALMA_GO_MOBILE_RELAY_URL=") && !strings.HasPrefix(kv, "ALMA_GO_RELAY_SYNC=") {
			out = append(out, kv)
		}
	}
	if r.Enabled(mobilerelay.Group) {
		out = append(out, "ALMA_GO_MOBILE_RELAY_URL=http://127.0.0.1:"+strconv.Itoa(port))
	}
	if relaySyncOn(r) {
		out = append(out, "ALMA_GO_RELAY_SYNC=1")
	}
	return out
}

// relaySyncWritten is restartSettingsDependents' relay line (G37): a write
// that carries a mobileRelay section (or renames this computer) syncs.
func (s *Server) relaySyncWritten(_, current *jsonx.Object) {
	s.RelayRenew.Poke()
	if s.RelaySync == nil || !jsonx.Truthy(current.Val("mobileRelay")) {
		return
	}
	go s.RelaySync.Sync(context.Background())
}

// relayLiveFirewall puts Go's LAN direct firewall into a live status (Node
// has no LAN direct under G37, so its answer says null).
func (s *Server) relayLiveFirewall(live *jsonx.Object) *jsonx.Object {
	if s.RelaySync != nil && live != nil {
		live.Set("lanFirewall", s.RelaySync.LanFirewall())
	}
	return live
}

// dialNodeWS opens a WebSocket on Node itself with the bridge secret (the
// handoff subscriptions an E2E tunnel bridges; Node serves them only to us).
func (s *Server) dialNodeWS(ctx context.Context, path string) (*websocket.Conn, *http.Response, error) {
	addr := s.Child.Addr()
	if addr == "" {
		return nil, nil, context.Canceled
	}
	h := http.Header{}
	h.Set(nodebridge.SecretHeader, s.Secret)
	return websocket.Dial(ctx, "ws://"+addr+path, &websocket.DialOptions{HTTPHeader: h})
}

// newRelaySyncer is the G37 sync: the relay settings read and applied here,
// LAN direct included.
func (s *Server) newRelaySyncer(port int) *mobilerelay.Syncer {
	return mobilerelay.NewSyncer(mobilerelay.SyncerConfig{
		Relay:    s.Relay,
		Settings: s.Settings.Stored,
		DeviceName: func(st *jsonx.Object) string {
			var raw any
			if st != nil {
				raw = st.Val("deviceName")
			}
			return health.ResolveDeviceName(raw, health.AutoDeviceName())
		},
		LogFile:      filepath.Join(s.cfg.DataDir, "logs", "mobile-relay.log"),
		LocalAddr:    "127.0.0.1:" + strconv.Itoa(port),
		DeclinedPath: filepath.Join(s.cfg.DataDir, "lan-firewall-tailnet-declined"),
	})
}

// relaySyncFunc is mobilerelay.Service.Sync: nil while Node syncs.
func (s *Server) relaySyncFunc() func(context.Context) {
	if s.RelaySync == nil {
		return nil
	}
	return s.RelaySync.Sync
}

// relayFirewall is mobilerelay.Service.Firewall: Go's LAN direct under
// G37, Node's otherwise.
func (s *Server) relayFirewall() mobilerelay.FirewallBridge {
	if s.RelaySync != nil {
		return s.RelaySync.Firewall
	}
	return s.Bridge.LanFirewall
}

// runRelaySync is the boot sync (Node's startup syncMobileRelayFromSettings).
func (s *Server) runRelaySync(ctx context.Context) {
	if s.RelaySync == nil || s.goReady(ctx) != nil {
		return
	}
	s.RelaySync.Sync(ctx)
}

// newRelayRenewer keeps the relay sign-in alive (mobilerelay.Renewer). The
// two addresses change only in a test rig, with a relay of its own.
func (s *Server) newRelayRenewer() *mobilerelay.Renewer {
	return mobilerelay.NewRenewer(mobilerelay.RenewerConfig{
		Relay:        s.Relay,
		Settings:     s.Settings.Stored,
		Mutate:       s.Settings.Mutate,
		Renewed:      s.relayRenewed,
		Changed:      s.relaySignInChanged,
		HTTP:         func() *http.Client { return providers.GlobalClient(s.DB) },
		URL:          os.Getenv("ALMA_RELAY_REFRESH_URL"),
		AccountRelay: os.Getenv("ALMA_RELAY_ACCOUNT_URL"),
	})
}

// relaySignIn is mobilerelay.Service.SignIn (nil without the relay group).
func (s *Server) relaySignIn() func() mobilerelay.SignIn {
	if s.RelayRenew == nil {
		return nil
	}
	return s.RelayRenew.SignIn
}

func (s *Server) runRelayRenew(ctx context.Context) {
	if s.RelayRenew == nil || s.goReady(ctx) != nil {
		return
	}
	s.RelayRenew.Run(ctx)
}

// relayRenewed: a fresh token is stored. The phones' relay takes it here, the
// team tunnel (it signs in with the same token) from Node when it is awake,
// else here; an idle Node is not woken for it.
func (s *Server) relayRenewed(ctx context.Context, saved *jsonx.Object) {
	if s.RelaySync != nil {
		s.RelaySync.Sync(ctx)
	}
	if s.nodeIdle() {
		s.teamHostIdle(ctx)
	} else {
		nctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		extra := jsonx.NewRecord(1)
		extra.Set("relay", s.Relay.Status().JSON())
		if _, err := s.mobileRelayLive(nctx, true, extra); err != nil {
			log.Printf("[mobile-relay] Node did not take the renewed sign-in: %v", err)
		}
		cancel()
	}
	s.Settings.Broadcast("settings_updated", saved)
}

// relaySignInChanged tells the desktop (/ws/settings) and the phones (/ws/threads).
func (s *Server) relaySignInChanged(a mobilerelay.SignIn) {
	s.Settings.Broadcast(mobilerelay.SignInEvent, a.JSON())
	if s.Threads != nil {
		_ = s.Threads.Broadcast(context.Background(), mobilerelay.SignInEvent, json.RawMessage(jsonx.Marshal(a.JSON())), nil)
	}
}

// relayRT is the relay runtime's way into Node. A status report only feeds
// Node's mirror of it: while Node is idle there is no mirror to update (its
// first sync's answer carries the status), so a report never wakes Node —
// Go's boot sync applies before Node, if ever, starts (G37).
func (s *Server) relayRT(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error) {
	if body != nil && body.Val("op") == "status" {
		if s.nodeIdle() {
			return jsonx.NewObject(), nil
		}
		return s.relayStatusFeed(ctx, body)
	}
	return s.Bridge.MobileRelayRT(ctx, body)
}

// relayStatusFeed hands an awake Node the relay's status: its own caller
// name, so the parker can tell it from the other ops (G252d).
func (s *Server) relayStatusFeed(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error) {
	return s.Bridge.MobileRelayRT(ctx, body)
}
