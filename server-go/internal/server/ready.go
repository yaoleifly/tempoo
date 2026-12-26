package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/proxy"
)

// G18d: Go serves without waiting for the Node child.
//
// Once Go has migrated and opened the database and run every one of
// Node's startup data steps (G18b/G18c), the Go-owned routes, the Go-owned
// sockets (terminal, Chrome relay) and the Go startup jobs (archiver, usage
// migration, memory sleep, the refs scratch clock, the models.dev prewarm)
// no longer wait for Node's first health check. What still needs Node
// waits where it reaches it: every nodebridge call (nodeAddr), the proxy
// (unmatched routes and ErrDefer), and the WebSocket upstreams.
//
// Node then skips the startup steps Go ran (goStartupDoneFile): a Go turn
// started before Node came up must not be reset by Node's
// resetStuckGenerations or have its tool parts settled by
// cleanupStaleToolStates.
//
// Kill switch ALMA_NODE_GEN_READY=1 (or _OWNER / _REGISTRY): everything
// waits for Node ready, as before.

// readyInGo: G18d is on.
func readyInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_READY") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// goStartupDoneFile is the marker of a launch whose startup data steps Go
// ran in full; the Node child reads it once (ALMA_GO_STARTUP_DONE) and
// removes it, so a restarted child runs its own steps as before.
const (
	goStartupDoneFile = ".go-startup-done"
	goStartupDoneEnv  = "ALMA_GO_STARTUP_DONE"
)

// nodeReadyTimeout bounds a wait for the Node child.
const nodeReadyTimeout = 30 * time.Second

// earlyReadyCh returns a channel closed once s.early turns true.
func (s *Server) earlyReadyCh() <-chan struct{} {
	s.earlyMu.Lock()
	defer s.earlyMu.Unlock()
	if s.earlyCh == nil {
		s.earlyCh = make(chan struct{})
		if s.early.Load() {
			close(s.earlyCh)
		}
	}
	return s.earlyCh
}

// setEarlyReady marks early serving active and wakes any goroutine blocked
// in goReady before markStartupDone ran.
func (s *Server) setEarlyReady() {
	s.earlyMu.Lock()
	s.early.Store(true)
	if s.earlyCh == nil {
		s.earlyCh = make(chan struct{})
	}
	select {
	case <-s.earlyCh:
	default:
		close(s.earlyCh)
	}
	s.earlyMu.Unlock()
}

// goReady is waitReady for what Go serves itself: nil at once when the
// launch serves early, else it waits for either early serving to activate
// (markStartupDone) or the Node child to become ready. Without watching
// earlyCh, a request that arrived during runStartupSteps (after s.openDB
// but before markStartupDone) blocked in Child.WaitReady for the full 30s
// timeout whenever the lazy Node child was never demanded.
func (s *Server) goReady(ctx context.Context) error {
	if s.early.Load() {
		return nil
	}
	earlyCh := s.earlyReadyCh()
	if s.early.Load() {
		return nil
	}
	if s.Child == nil {
		select {
		case <-earlyCh:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if s.lazy() && s.Child.Idle() && s.Child.Parks() > 0 {
		// A parked Node with early serving off: the wait is for a Node
		// only a wake brings back (Discord: watsonldac).
		s.need("ready: Node parked, startup steps left to it")
	}
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-earlyCh:
			cancel()
		case <-wctx.Done():
		}
	}()
	err := s.waitReady(wctx)
	if err == nil || s.early.Load() {
		return nil
	}
	return err
}

// nodeAddr is the Node child's address for the bridge: it waits (bounded)
// for the child to be ready first, so a Go route that serves before Node
// is up still reaches Node through the bridge. With tracing on, each call
// is logged ([GoBridge] call <- caller).
func (s *Server) nodeAddr() string { return s.nodeAddrWhy("") }

// nodeAddrFor (G358) is nodeAddr for a bridge call with a context: a
// deferral's why in it goes into the wake reason.
func (s *Server) nodeAddrFor(ctx context.Context) string {
	return s.nodeAddrWhy(httpx.DeferWhyOf(ctx))
}

func (s *Server) nodeAddrWhy(why string) string {
	proxy.TraceBridge()
	s.bridgeDemand(why) // G19: a lazy child starts on the first bridge call that reaches it
	return s.nodeAddrWait()
}

// ptcNodeAddr (G427) is nodeAddr for a run_script call ptchost forwards:
// its reason names the call ("bridge ptchost (almaTool Bash)").
func (s *Server) ptcNodeAddr(why string) string {
	if s.lazy() {
		s.demandAs("bridge ptchost (" + why + ")")
	}
	return s.nodeAddrWait()
}

// nodeAddrWait is Node's address once a woken child is ready.
func (s *Server) nodeAddrWait() string {
	if (s.early.Load() || s.lazy()) && !s.Child.Ready() {
		ctx, cancel := context.WithTimeout(context.Background(), nodeReadyTimeout)
		_ = s.Child.WaitReady(ctx)
		cancel()
	}
	if s.lazy() {
		// What Node broadcasts for this call reaches the WebSocket clients
		// Go took while Node was idle only once their upstreams are up.
		ctx, cancel := context.WithTimeout(context.Background(), nodeReadyTimeout)
		s.awaitHandovers(ctx)
		cancel()
	}
	return s.Child.Addr()
}

// markStartupDone writes (or removes) the marker for Node and turns early
// serving on when every step ran in Go.
func (s *Server) markStartupDone(allDone bool) {
	path := filepath.Join(s.cfg.DataDir, goStartupDoneFile)
	if !allDone || !readyInGo() {
		_ = os.Remove(path)
		if allDone {
			s.earlyWhy = "ready off" // G371
		}
		return
	}
	if err := os.WriteFile(path, []byte("1"), 0o600); err != nil {
		s.earlyWhy = "marker not written"
		return
	}
	s.setEarlyReady()
	s.prewarmMonkGateway()
	log.Printf("[alma-server] startup steps done in Go: serving before Node")
}
