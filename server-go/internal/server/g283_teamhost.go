package server

// G283 (PLAN.md): a desktop that hosts a team no longer keeps Node up for
// it. While the lazy child is idle Go binds the member listener itself
// (teamhost/idle.go), runs the team relay tunnel with the config Node's
// syncTeamRelay would choose, answers the members' reads, writes and
// presence, and fans Go's thread events out to them; whatever only Node
// answers wakes it, and its startHost adopts the listener (sockets kept).
// A parked child's stop hands the listener back to Go.
//
// G286: the relay code to mint (relay on, none stored) and the 'general'
// channel to create (no channel yet) are written in Go too (teamHostPrep);
// ALMA_NODE_GEN_LAZY_TEAMHOSTPREP=1 starts Node at once for them again.
//
// Kill switch ALMA_NODE_GEN_LAZY_TEAMHOST=1: hosting keeps Node up as
// before (nodeServiceReason "team host").

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/health"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/teamhost"
	"github.com/yetone/alma/server-go/internal/teamws"
)

func teamHostIdleOn() bool { return os.Getenv("ALMA_NODE_GEN_LAZY_TEAMHOST") != "1" }

// teamHostGo reports whether Go hosts the team of settings st while Node
// is idle (nodeServiceReason's teamGo).
func (s *Server) teamHostGo(ctx context.Context, st *jsonx.Object) bool {
	if !teamHostIdleOn() || s.TeamHost == nil || !teamhost.ReadsEnabled() || !s.lazy() {
		return false
	}
	cfg, ok := teamhost.HostSettings(st)
	if !ok || cfg.Val("enabled") != true {
		return false
	}
	prep := teamHostPrepOn()
	if cfg.Val("relay") == true && cfg.Val("relayCode") == "" && !prep {
		return false // Node mints the relay code
	}
	db := s.DB()
	if db == nil {
		return false
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_channels`).Scan(&n); err != nil || (n == 0 && !prep) {
		return false // Node's startHost creates 'general'
	}
	return true
}

func teamHostPrepOn() bool { return os.Getenv("ALMA_NODE_GEN_LAZY_TEAMHOSTPREP") != "1" }

// teamHostPrep is what syncTeamHostFromSettings writes before the host
// runs (G286), in its order: startHost's 'general' channel when the team
// has none, then a relay code when the relay is on and none is stored
// (persistTeamHostSettings, settings_updated broadcast). It returns the
// host settings to run with.
func (s *Server) teamHostPrep(ctx context.Context, cfg *jsonx.Object) (*jsonx.Object, error) {
	id, err := teamhost.EnsureGeneral(ctx, s.DB())
	if err != nil {
		return nil, err
	}
	if id != "" {
		log.Printf("[team-host] created the 'general' channel while Node is idle")
	}
	if cfg.Val("relay") != true || cfg.Val("relayCode") != "" {
		return cfg, nil
	}
	patch := jsonx.NewObject()
	patch.Set("relayCode", teamhost.NewRelayCode())
	saved, err := s.Settings.Mutate(ctx, func(cur *jsonx.Object) error {
		c, ok := teamhost.HostSettings(cur)
		if !ok {
			return errTeamPrep
		}
		if c.Val("relayCode") != "" {
			return errNoChange // a write in between stored one
		}
		if !teamhost.PersistHost(cur, patch) {
			return errTeamPrep
		}
		return nil
	})
	switch {
	case errors.Is(err, errNoChange):
		saved, err = s.Settings.Stored(ctx)
	case err == nil:
		s.Settings.Broadcast("settings_updated", saved)
	}
	if err != nil {
		return nil, err
	}
	next, ok := teamhost.HostSettings(saved)
	if !ok || next.Val("enabled") != true {
		return nil, errTeamPrep
	}
	return next, nil
}

var errTeamPrep = errors.New("team host settings Go does not read")

// teamHostIdle is syncTeamHostFromSettings for an idle Node: the listener
// on the configured port and the relay tunnel, or neither once hosting is
// off. Idempotent (the boot, a park, every idle settings write).
func (s *Server) teamHostIdle(ctx context.Context) {
	if s.TeamHost == nil || !s.nodeIdle() || !teamHostIdleOn() {
		return
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return
	}
	team, _ := jsonx.AsObject(field(st, "team"))
	if host, _ := jsonx.AsObject(field(team, "host")); field(host, "enabled") != true {
		if s.TeamHost.Idle() {
			s.TeamHost.Stop()
			s.TeamHost.ApplyRelay(nil)
			log.Printf("[team-host] hosting turned off while Node is idle: listener and tunnel stopped")
		}
		return
	}
	cfg, ok := teamhost.HostSettings(st)
	if !ok || !s.teamHostGo(ctx, st) {
		return
	}
	if teamHostPrepOn() {
		next, err := s.teamHostPrep(ctx, cfg)
		if err != nil {
			s.need("team host: " + err.Error())
			return
		}
		if next != cfg {
			cfg = next
			if st, err = s.Settings.Stored(ctx); err != nil {
				return
			}
		}
	}
	port := int(cfg.Val("port").(float64))
	if err := s.TeamHost.StartIdle(port); err != nil {
		log.Printf("[team-host] port %d: %v", port, err)
		s.need("team host: listen: " + err.Error()) // Node reports it on the Team page
		return
	}
	s.TeamHost.ApplyRelay(s.teamRelayIdleConfig(st, cfg))
}

// teamRelayIdleConfig is syncTeamRelay's choice: the tunnel's config, nil
// when it should not run (isHosting holds: the listener is up).
func (s *Server) teamRelayIdleConfig(st, cfg *jsonx.Object) *jsonx.Object {
	serverURL, key := mobilerelay.TeamRelayAccount(st)
	code, _ := cfg.Val("relayCode").(string)
	if cfg.Val("relay") != true || code == "" || !mobilerelay.TeamRelayReady(serverURL, key) {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("serverUrl", serverURL)
	o.Set("connectCode", code)
	if key != "" {
		o.Set("registrationKey", key)
	}
	o.Set("port", cfg.Val("port"))
	o.Set("deviceName", "team:"+health.ResolveDeviceName(st.Val("deviceName"), health.AutoDeviceName()))
	o.Set("logFile", filepath.Join(s.cfg.DataDir, "logs", "mobile-relay.log"))
	return o
}

// teamHostParked: Node's stop comes from a child being parked (the
// listener stays in Go).
func (s *Server) teamHostParked() bool {
	return teamHostIdleOn() && os.Getenv("ALMA_NODE_PARK_REARM") != "1" && s.lazy() && s.Child.Idle()
}

// teamHostAdded is team-host-rt submit-added while Node is idle.
func (s *Server) teamHostAdded(ctx context.Context, threadID, messageID string, userPart bool) bool {
	if !s.nodeIdle() || s.trash == nil || s.Threads == nil {
		return false
	}
	return s.trash.TeamPostAdded(ctx, threadID, messageID, userPart, func(ctx context.Context, typ string, data any) error {
		return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
	})
}

// teamHostWake asks for Node from the idle listener.
func (s *Server) teamHostWake(reason string) {
	if s.lazyWants() {
		s.need(reason)
	}
}

// teamHostStatusIdle is readTeamForGo status while Go hosts (the sidebar
// reads it on every load; it must not wake Node): TeamCore.hostStatus of
// the idle listener and teamRelayStatus of Go's tunnel.
func (s *Server) teamHostStatusIdle(ctx context.Context, what string) (*jsonx.Object, bool) {
	if what != "status" || s.TeamHost == nil || !teamHostIdleOn() || !s.idleFor("TEAM") {
		return nil, false
	}
	port, connected, ok := s.TeamHost.IdleHost()
	if !ok {
		return nil, false
	}
	db := s.DB()
	if db == nil {
		return nil, false
	}
	var one int
	if err := db.QueryRowContext(ctx, "SELECT 1 FROM team_membership WHERE id = 1").Scan(&one); err != sql.ErrNoRows {
		return nil, false // a member too, or a table Go cannot read
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return nil, false
	}
	hs, ok := teamhost.HostSettings(st)
	if !ok || hs.Val("enabled") != true {
		return nil, false
	}
	o := jsonx.NewObject()
	o.Set("hosting", true)
	o.Set("member", false)
	out, ok := s.teamStatusIdle(ctx, db, st, o, teamws.IdleStatus(), nil)
	if !ok {
		return nil, false
	}
	hostStatus, _ := jsonx.AsObject(out.Val("hostStatus"))
	relay, _ := jsonx.AsObject(out.Val("relay"))
	if hostStatus == nil || relay == nil {
		return nil, false
	}
	ids := make([]any, len(connected))
	for i, id := range connected {
		ids[i] = id
	}
	hostStatus.Set("running", true)
	hostStatus.Set("port", float64(port))
	hostStatus.Set("connectedMembers", ids)
	rs := s.TeamHost.RelayStatus()
	relay.Set("state", rs.State)
	if rs.LastError != nil {
		relay.Set("lastError", *rs.LastError)
	}
	if code, _ := hs.Val("relayCode").(string); rs.State == "connected" && code != "" {
		serverURL, _ := mobilerelay.TeamRelayAccount(st)
		relay.Set("url", serverURL+"/c/"+code)
	}
	return out, true
}
