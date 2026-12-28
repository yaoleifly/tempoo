// Package nodechild runs the Node server as a child of the Go server, on a
// private loopback port: started, health-checked, restarted with backoff
// when it dies, and taken down with the Go server (gracefully on shutdown;
// through its stdin watchdog and the process group when the Go server is
// killed outright).
package nodechild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/ownports"
)

// watchdogEnv asks the child (electron/headless/server-entry.ts) to exit when
// its stdin closes, which happens when the Go server dies in any way. It used
// to be an --import=data:text/javascript,... argument, and an inline script
// on node's command line is what antivirus heuristics (Bitdefender) flag.
const watchdogEnv = "ALMA_STDIN_WATCHDOG=1"

// Config says how to run the child.
type Config struct {
	Node   string   // node binary (default "node")
	Script string   // the server entry (bin/server.mjs)
	Args   []string // arguments after the script (e.g. "serve")
	Env    []string // the child's environment (ALMA_LISTEN_PORT is added)
	// MoreEnv, when set, adds to Env at each start (herdr P1c).
	MoreEnv func() []string
	// BeforeStart, when set, runs before each start; the start waits for
	// it (G29: Go's startup cleanup of tasks.json finishes first).
	BeforeStart func()
	// Port is a fixed private port; 0 picks a free one on every start.
	Port int
	// Stdout and Stderr receive the child's output (default: ours).
	Stdout, Stderr io.Writer
	// MinBackoff/MaxBackoff bound the restart delay; it doubles per crash
	// and starts over after a child that stayed up for StableAfter.
	MinBackoff, MaxBackoff, StableAfter time.Duration
	// StopTimeout is how long a stopping child gets before SIGKILL.
	StopTimeout time.Duration
	// HealthPath is polled until it answers 200.
	HealthPath string
	// OnReady runs (in its own goroutine) each time a child becomes healthy.
	OnReady func(port int)
	// Prime (G23) runs each time a child first answers its health check,
	// before it is marked ready: nothing waiting for the child reaches it
	// until Prime returns.
	Prime func(ctx context.Context, port int)
	Logf  func(format string, args ...any)
	// OnWake (G342) is told each wake's reason: the Demand that lets a
	// lazy child start (the one Demand logs), after the log line.
	OnWake func(reason string)
	// Lazy (G19, ALMA_GO_LAZY_NODE=1) holds the first start back until
	// Demand: the Go server answers alone until something needs Node.
	Lazy bool
}

// Supervisor runs one child at a time.
type Supervisor struct {
	cfg Config

	mu      sync.Mutex
	port    int
	ready   chan struct{} // closed while the current child is healthy
	isReady bool
	starts  int
	gen     int // bumped per child start and exit; stale health checks lose

	demanded   chan struct{} // closed by the first Demand (at once when not Lazy)
	isDemanded bool
	reason     string
	// Park (G235) puts a lazy supervisor back before its first Demand:
	// parks counts them, childStop ends the running child.
	parks     int
	childStop context.CancelFunc

	stopped  chan struct{} // closed once Run's ctx ends: no child starts again
	stopOnce sync.Once

	lastExit string // why the last child ended or failed to start ("" none)
}

// ErrStopped is WaitReady's answer once the supervisor is stopping.
var ErrStopped = errors.New("node child stopped")

// New returns a supervisor; call Run to start the child.
func New(cfg Config) *Supervisor {
	if cfg.Node == "" {
		cfg.Node = "node"
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.MinBackoff == 0 {
		cfg.MinBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.StableAfter == 0 {
		cfg.StableAfter = 60 * time.Second
	}
	if cfg.StopTimeout == 0 {
		cfg.StopTimeout = 10 * time.Second
	}
	if cfg.HealthPath == "" {
		cfg.HealthPath = "/api/health"
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	s := &Supervisor{cfg: cfg, ready: make(chan struct{}), demanded: make(chan struct{}), stopped: make(chan struct{})}
	if !cfg.Lazy {
		s.isDemanded = true
		close(s.demanded)
	}
	return s
}

// Lazy reports whether the child waits for Demand.
func (s *Supervisor) Lazy() bool { return s.cfg.Lazy }

// Demand lets Run start the child (G19). The first call (since New or the
// last Park) logs its reason; later calls, and every call on a supervisor
// that is not Lazy, do nothing.
func (s *Supervisor) Demand(reason string) {
	s.mu.Lock()
	if s.isDemanded {
		s.mu.Unlock()
		return
	}
	s.isDemanded = true
	s.reason = reason
	ch := s.demanded
	s.mu.Unlock()
	s.cfg.Logf("[GoLazy] wake %s", reason)
	if s.cfg.OnWake != nil {
		s.cfg.OnWake(reason)
	}
	close(ch)
}

// Demanded reports whether the child may start (always, unless Lazy).
func (s *Supervisor) Demanded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isDemanded
}

// Park (G235) stops a lazy child that was asked for and puts the
// supervisor back where it was before the first Demand: Idle again, no
// Addr, Run waiting for the next Demand. The child is stopped as at
// shutdown (stdin closed, then SIGTERM, SIGKILL after StopTimeout). false:
// not Lazy, not demanded, or stopping.
func (s *Supervisor) Park(reason string) bool {
	select {
	case <-s.stopped:
		return false
	default:
	}
	s.mu.Lock()
	if !s.cfg.Lazy || !s.isDemanded {
		s.mu.Unlock()
		return false
	}
	s.isDemanded = false
	s.demanded = make(chan struct{})
	s.reason = ""
	s.parks++
	stop := s.childStop
	s.mu.Unlock()
	s.cfg.Logf("[GoLazy] park %s", reason)
	if stop != nil {
		stop()
	}
	return true
}

// LastExit is why the last child ended or could not start ("" if none
// has), for a caller whose wait for Node ran out (Discord: cgyy).
func (s *Supervisor) LastExit() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastExit
}

// Parks counts the Parks so far.
func (s *Supervisor) Parks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parks
}

// WakeReason is the first Demand's reason ("" if none yet, or not Lazy).
func (s *Supervisor) WakeReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}

// Idle reports a lazy child that has not been asked for yet: no Node
// process exists, so what it would cache it reads fresh when it starts.
func (s *Supervisor) Idle() bool { return !s.Demanded() }

// Need is Demand and then WaitReady: a caller that cannot go on without
// Node.
func (s *Supervisor) Need(ctx context.Context, reason string) error {
	s.Demand(reason)
	return s.WaitReady(ctx)
}

// WaitDemanded blocks until the child has been asked for, or ctx ends.
func (s *Supervisor) WaitDemanded(ctx context.Context) error {
	s.mu.Lock()
	ch := s.demanded
	s.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Addr is the current child's host:port ("" before the first start).
func (s *Supervisor) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.port == 0 {
		return ""
	}
	return "127.0.0.1:" + strconv.Itoa(s.port)
}

// Starts counts the children started so far.
func (s *Supervisor) Starts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

// Ready reports whether the current child is healthy.
func (s *Supervisor) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isReady
}

// WaitReady blocks until a child is healthy or ctx ends.
func (s *Supervisor) WaitReady(ctx context.Context) error {
	s.mu.Lock()
	ch := s.ready
	s.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stopped:
		// A stopping server's calls (a bridge publish in a service's stop)
		// do not wait out their timeout for a child that will not come.
		select {
		case <-ch:
			return nil
		default:
			return ErrStopped
		}
	}
}

// markReady marks child gen healthy unless it has exited since.
func (s *Supervisor) markReady(gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.gen {
		return false
	}
	s.setReadyLocked(true)
	return true
}

func (s *Supervisor) setReadyLocked(ready bool) {
	if ready == s.isReady {
		return
	}
	s.isReady = ready
	if ready {
		close(s.ready)
	} else {
		s.ready = make(chan struct{})
	}
}

// FreePort asks the kernel for an unused loopback port.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// RelaunchExitCode is the child's exit status for "start the server again,
// from the newest version": a standalone alma-server's self-updater
// (electron/headless/self-update.ts) exits with it once a new version is in
// place. Run hands it up as ErrRelaunch instead of restarting the same
// version, and the Go server exits with it for the package's launcher.
const RelaunchExitCode = 75

// ErrRelaunch is Run's answer when the child exited with RelaunchExitCode.
var ErrRelaunch = errors.New("the Node server asked to be started again from the newest version")

// Run starts the child and keeps one running until ctx ends; then it stops
// the child (SIGTERM to its process group, SIGKILL after StopTimeout) and
// returns. It returns ErrRelaunch, without restarting, when the child exits
// with RelaunchExitCode.
func (s *Supervisor) Run(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		s.stopOnce.Do(func() { close(s.stopped) })
	}()
	backoff := s.cfg.MinBackoff
	for {
		if s.WaitDemanded(ctx) != nil {
			return nil
		}
		cctx, stop := context.WithCancel(ctx)
		s.mu.Lock()
		if !s.isDemanded {
			// Parked between the wake and here.
			s.mu.Unlock()
			stop()
			continue
		}
		parks := s.parks
		s.childStop = stop
		s.mu.Unlock()
		started := time.Now()
		err := s.runOnce(cctx)
		stop()
		s.mu.Lock()
		s.childStop = nil
		parked := s.parks != parks
		if parked {
			s.port = 0
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		if parked {
			// G235: back to idle; the next Demand starts a new child.
			s.cfg.Logf("[GoLazy] Node server parked")
			backoff = s.cfg.MinBackoff
			continue
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == RelaunchExitCode {
			s.cfg.Logf("[alma-server] Node server exited to start the newest version")
			return ErrRelaunch
		}
		if err != nil {
			s.mu.Lock()
			s.lastExit = err.Error()
			s.mu.Unlock()
		}
		if time.Since(started) >= s.cfg.StableAfter {
			backoff = s.cfg.MinBackoff
		}
		s.cfg.Logf("[alma-server] Node server exited (%v); restarting in %v", err, backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > s.cfg.MaxBackoff {
			backoff = s.cfg.MaxBackoff
		}
	}
}

func (s *Supervisor) runOnce(ctx context.Context) error {
	port := s.cfg.Port
	if port == 0 {
		p, err := FreePort()
		if err != nil {
			return err
		}
		port = p
	}
	ownports.Add(port)
	args := append([]string{s.cfg.Script}, s.cfg.Args...)
	if s.cfg.BeforeStart != nil {
		s.cfg.BeforeStart()
	}
	cmd := exec.Command(s.cfg.Node, args...)
	cmd.Env = append(append([]string{}, s.cfg.Env...), watchdogEnv, "ALMA_LISTEN_PORT="+strconv.Itoa(port))
	if s.cfg.MoreEnv != nil {
		cmd.Env = append(cmd.Env, s.cfg.MoreEnv()...)
	}
	cmd.Stdout, cmd.Stderr = s.cfg.Stdout, s.cfg.Stderr
	setProcAttr(cmd)
	stdin, err := cmd.StdinPipe() // held open for the child's lifetime
	if err != nil {
		return err
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	s.mu.Lock()
	s.port = port
	s.starts++
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	s.cfg.Logf("[alma-server] Node server started (pid %d, port %d)", cmd.Process.Pid, port)

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	hctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if s.waitHealthy(hctx, port) != nil {
			return
		}
		if s.cfg.Prime != nil {
			s.cfg.Prime(hctx, port)
		}
		if s.markReady(gen) {
			if s.cfg.OnReady != nil {
				go s.cfg.OnReady(port)
			}
		}
	}()

	select {
	case err := <-exited:
		cancel()
		s.mu.Lock()
		s.gen++
		s.setReadyLocked(false)
		s.mu.Unlock()
		if err == nil {
			err = errors.New("exit status 0")
		}
		return err
	case <-ctx.Done():
		cancel()
		s.mu.Lock()
		s.gen++
		s.setReadyLocked(false)
		s.mu.Unlock()
		_ = stdin.Close() // the watchdog's cue (and the only one on Windows)
		stopProcess(cmd, s.cfg.StopTimeout, exited)
		return ctx.Err()
	}
}

func (s *Supervisor) waitHealthy(ctx context.Context, port int) error {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	u := fmt.Sprintf("http://127.0.0.1:%d%s", port, s.cfg.HealthPath)
	// Every Go route waits for this, so a coarse poll is boot time: ask
	// often while Node is booting (a refused local connect costs nothing),
	// then settle down for a child that is slow to come up.
	start := time.Now()
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if resp, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(healthPoll(time.Since(start))):
		}
	}
}

func healthPoll(waited time.Duration) time.Duration {
	if waited < 5*time.Second {
		return 5 * time.Millisecond
	}
	return 100 * time.Millisecond
}
