package server

// G19b: answers Go gives while the lazy Node child is idle — what a Node
// started now would answer, since nothing it holds in memory exists yet
// (lazyBootNeed already woke it for every launch where it would). Each
// group has a kill switch, ALMA_NODE_GEN_LAZY_<GROUP>=1, which sends the
// call to Node (and so starts it) as before:
//
//   - ACTIVITY: the activity recorder's state without ensure (no store,
//     no recorder: Node makes them only on auto-start or ensure);
//   - RELAY: the live part of the Remote Access status (the relay client
//     stopped, no LAN direct, no phone presence, the paired phones from
//     mobile_push_devices);
//   - PIP: gone with G164, whose PiP stack is Go's (g164_pip.go);
//   - HERDR: the herdr mute and pin notifications (Node's herdr service
//     reads both files when it starts) — in nodebridge (b33.go).
//   - REMOTE (G22): the remote hosts' connection statuses and daemons:
//     Node's map starts empty and only its own runs and Go's reports (which
//     wake it) fill it, so an idle Node has every host 'unknown' and no
//     daemon to dispose.
//   - BUN (G22): resolveBunPath (g22_bun.go).
//   - USAGE (G22): GET /api/usage/stats's prices (g22_usage.go).
//   - UPDATE (G22): GET /api/update/status with no native update host,
//     the headless getAppInfo() (updatehost.HeadlessAppInfo).
//   - AGENTS (G22): taskManager's records from tasks.json (g22_agents.go).
//   - LOCALEMBED (G22): GET /api/local-embeddings/progress, the initial
//     state of a Node that has not started.
//   - LOOPS (G22): GET /api/loops, and an active loop wakes Node at boot
//     (g22_loops.go).
//   - PLUGINS (G22): the plugin reads with no plugin enabled
//     (g22_plugins.go).
//   - RUNSTATUS (G7d): GET /api/threads/:threadId/run-status from Go's
//     registry, shells, turn outcomes and the database (runstatus.go).
//   - SUBAGENTS (G7d): GET /api/threads/:threadId/subagents/live, []
//     (runstatus.go).

import (
	"context"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/health"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/updatehost"
)

// lazyIdleOn: group's idle answer is not killed.
func lazyIdleOn(group string) bool { return os.Getenv("ALMA_NODE_GEN_LAZY_"+group) != "1" }

// idleFor: the child is idle and group answers for it.
func (s *Server) idleFor(group string) bool { return lazyIdleOn(group) && s.nodeIdle() }

// activityState is nodebridge.ActivityState; idle and without ensure,
// go-misc-bridge's answer with no activity services:
// {ensureError: null, store: false, recorder: null}. After an idle answer
// that Node's route would have run ensureActivityServices() for
// (activityOwed), Node's store exists, so the read ensures it (G23).
// Idle, an ensure is answered too (G23, activityEnsuredIdle): the services
// a Node started now would build, which the child builds when it wakes
// (activityPrime).
func (s *Server) activityState(ctx context.Context, ensure bool) (nodebridge.ActivityState, error) {
	if s.recOwned() { // G24: the recorder is Go's
		return s.recorderState(ctx, ensure)
	}
	if s.activityOwed.Load() {
		ensure = true
	}
	if !ensure && s.idleFor("ACTIVITY") {
		return nodebridge.ActivityState{}, nil
	}
	if ensure {
		if st, ok := s.activityEnsuredIdle(ctx); ok {
			return st, nil
		}
	}
	return s.Bridge.ActivityState(ctx, ensure)
}

// mobilePresenceRecent is MOBILE_PRESENCE_RECENT_WINDOW_MS.
const mobilePresenceRecent = 45 * time.Second

// mobileRelayLive is nodebridge.MobileRelayLive; idle, Node's
// getMobileRelayLiveStatus with no relay client, no LAN direct and no
// phone presence. A sync is answered too unless the settings it applies
// make Node start something (the relay, the team host): then Node runs.
// G37c: with the relay and its pushes Go's (relayGo), a running relay is
// answered too: Node's link would only mirror the Go runtime's status.
func (s *Server) mobileRelayLive(ctx context.Context, sync bool, extra *jsonx.Object) (*jsonx.Object, error) {
	if live, ok := s.idleRelayLive(ctx, sync, extra); ok {
		return s.relayLiveFirewall(live), nil
	}
	live, err := s.Bridge.MobileRelayLive(ctx, sync, extra)
	return s.relayLiveFirewall(live), err
}

func (s *Server) idleRelayLive(ctx context.Context, sync bool, extra *jsonx.Object) (*jsonx.Object, bool) {
	if !s.idleFor("RELAY") {
		return nil, false
	}
	// B17: the Go runtime's status, which Node's link would show as is
	// (a stopped relay can still carry its last error and phone activity).
	var lastError, connectedAt any
	var tunnels, relaySeen float64
	state := any("stopped")
	if v := field(extra, "relay"); v != nil {
		rs, ok := jsonx.AsObject(v)
		if !ok || field(rs, "state") != "stopped" && !s.relayGo() {
			return nil, false
		}
		state, lastError, connectedAt = field(rs, "state"), field(rs, "lastError"), field(rs, "connectedAt")
		tunnels, _ = field(rs, "activeTunnels").(float64)
		relaySeen, _ = field(rs, "lastPhoneActivityAt").(float64)
	}
	if sync {
		st, err := s.Settings.Stored(ctx)
		if err != nil || nodeServiceReason(st, s.nativeRecorderInNode(), s.feishuBotGo(), s.discordBotGo(), s.relayGo(), s.telegramBotGo(), s.weixinBotGo(), s.teamHostGo(ctx, st), s.raftGo()) != "" {
			return nil, false
		}
	}
	db := s.DB()
	if db == nil {
		return nil, false
	}
	phones, err := mobilepush.PairedPhones(ctx, db)
	if err != nil {
		return nil, false
	}
	devices := make([]any, len(phones))
	last := relaySeen
	for i, p := range phones {
		devices[i] = p
		if t, ok := p.Val("lastSeenAt").(float64); ok && t > last {
			last = t
		}
	}
	ph := jsonx.NewRecord(3)
	if last > 0 {
		ph.Set("connectedNow", tunnels > 0 || float64(time.Now().UnixMilli())-last < float64(mobilePresenceRecent.Milliseconds()))
		ph.Set("lastSeenAt", last)
	} else {
		ph.Set("connectedNow", tunnels > 0)
		ph.Set("lastSeenAt", nil)
	}
	ph.Set("devices", devices)
	live := jsonx.NewRecord(6)
	live.Set("autoDeviceName", health.AutoDeviceName())
	live.Set("state", state)
	live.Set("lastError", lastError)
	live.Set("connectedAt", connectedAt)
	live.Set("phones", ph)
	live.Set("lanFirewall", nil)
	return live, true
}

// registerLazyIdle registers the routes Go answers while Node is idle;
// with Node running (or asked for) they go to Node.
func (s *Server) registerLazyIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/loops", g22IdleGroup, false, s.loopsIdle)
	r.Handle(http.MethodGet, "/api/threads/:threadId/run-status", g22IdleGroup, false, s.runStatusIdle) // runstatus.go
	r.Handle(http.MethodPost, "/api/threads/:threadId/send", g22IdleGroup, true, s.threadSendIdle)      // threadsend.go
	r.Handle(http.MethodGet, "/api/threads/:threadId/subagents/live", g22IdleGroup, false, s.subagentsLiveIdle)
	r.Handle(http.MethodGet, "/api/local-embeddings/progress", g22IdleGroup, false, s.localEmbedProgressIdle)
	s.registerPluginsIdle(r)
	s.registerPluginsIdleG23(r) // g23_plugins.go
	s.registerSchedSendIdle(r)  // g49_schedsend.go
	s.registerBoardsIdle(r)     // g151_boardsidle.go
	s.registerChatPollsIdle(r)  // g152_chatpolls.go
	s.registerLeadAllIdle(r)    // g155_leadall.go
	s.registerLeadLinksIdle(r)  // g156_leadlinks.go
	s.registerSubagentsIdle(r)  // g188_subagents.go
	s.registerRaftIdle(r)       // g189_raft.go
	s.registerPluginChannels(r) // plugin_channels.go
	s.registerNodeWakes(r)      // g342_nodewakes.go
}

// g22IdleGroup is the router group of the G22 idle answers that have no Go
// route of their own otherwise (ALMA_GO_ROUTES=-g22-idle).
const g22IdleGroup = "g22-idle"

// pipBody is express.json()'s req.body for the PiP routes: an empty body
// is {}; ok=false for a body this port leaves to Node.
func pipBody(r *http.Request, b []byte, over bool) (*jsonx.Object, bool) {
	if len(b) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		return jsonx.NewObject(), true
	}
	return httpx.JSONBody(r, b, over)
}

// idleUpdateInfo is server.ts's GET /api/update/status with no native
// host of a Node not started yet: the shim's version (the child's
// ALMA_VERSION, else the version the bundle was built with: server.mjs's
// first lines carry "// alma-version: X"). A bundle without the line
// leaves it to Node.
func (s *Server) idleUpdateInfo() (*jsonx.Object, bool) {
	// A launcher-started server's updater is Node's: its status is asked of
	// it, even with auto-update off (a check from the phone still works).
	if s.nodeGetenv("ALMA_SERVER_VERSIONS") != "" || !s.idleFor("UPDATE") {
		return nil, false
	}
	v := s.nodeGetenv("ALMA_VERSION")
	if v == "" {
		v = bundleVersion(s.nodeScript)
	}
	if v == "" {
		return nil, false
	}
	return updatehost.HeadlessAppInfo(v, runtime.GOOS, runtime.GOARCH), true
}

// bundleVersion reads the "// alma-version: X" line scripts/build-server.ts
// puts at the top of server.mjs; "" when there is none.
func bundleVersion(script string) string {
	f, err := os.Open(script)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, _ := io.ReadFull(f, buf)
	for _, line := range strings.SplitN(string(buf[:n]), "\n", 8) {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "// alma-version: "); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// remoteHostStatuses is getHostStatus for each id: {state:'unknown',
// checkedAt:null} while Node is idle.
func (s *Server) remoteHostStatuses(ctx context.Context, ids []string) ([]any, error) {
	if !s.idleFor("REMOTE") {
		return s.Bridge.RemoteHostStatuses(ctx, ids)
	}
	out := make([]any, len(ids))
	for i := range ids {
		st := jsonx.NewObject()
		st.Set("state", "unknown")
		st.Set("checkedAt", nil)
		out[i] = st
	}
	return out, nil
}

// remoteHostDispose is disposeRemoteDaemon: nothing to stop while Node is
// idle.
func (s *Server) remoteHostDispose(ctx context.Context, id string) error {
	if s.idleFor("REMOTE") {
		return nil
	}
	return s.Bridge.RemoteHostDispose(ctx, id)
}

// remoteHostReport is RemoteHostReport for a /test or /browse run. Node keeps
// the statuses and broadcasts remote_host_status when one changes, so a
// report made while it is idle wakes it; when Go's /ws/threads hub served
// alone till then, the report waits for the bridge first, or Node's
// broadcast would reach no client (its threadSyncClients fill only then).
func (s *Server) remoteHostReport(ctx context.Context, id string, marks []any, info any) error {
	if s.idleFor("REMOTE") && s.Threads != nil && s.Threads.Channel != nil && s.Threads.LocalOpen() {
		s.need("remote host report " + id)
		wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := s.Threads.Channel.WaitUpstream(wctx)
		cancel()
		if err != nil {
			return err
		}
	}
	return s.Bridge.RemoteHostReport(ctx, id, marks, info)
}

// GET /api/local-embeddings/progress while Node is idle: a Node that has
// not started has no worker and no download, so its localEmbeddingService
// holds the initial { status: 'idle', modelId: null, progress: 0 }.
func (s *Server) localEmbedProgressIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if o, ok := s.localEmbed.Progress(); ok { // G461: a download of Go's
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	if !s.idleFor("LOCALEMBED") {
		return httpx.ErrDefer
	}
	o := jsonx.NewRecord(3)
	o.Set("status", "idle")
	o.Set("modelId", nil)
	o.Set("progress", 0)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
