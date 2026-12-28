// Package sidecar finds or starts the Alma backend (the Node server the
// Electron app runs in its main process, shipped headless as alma-server).
//
// The native client never reimplements the backend: it talks to the same
// HTTP/WebSocket API on 127.0.0.1:<port> that the Electron renderer and the
// iOS app use. If a server already answers (the Electron app, or an
// alma-server the user runs), the client attaches to it; otherwise it
// starts one and stops it on exit.
package sidecar

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultPort = 23101

// Server is a running backend.
type Server struct {
	BaseURL string
	Port    int
	// Owned is true when this process started the server.
	Owned bool
	// Daemon is true when attached to a managed background daemon (ALMA_DAEMON=1).
	Daemon bool

	// Problem is what an update left undone (sidecar_version.go), set by the
	// time StartWith returns.
	Problem Problem

	mu       sync.Mutex
	cmd      *exec.Cmd
	stopping bool
	settled  bool    // StartWith returned: BaseURL is in use (fa6_claim.go)
	fa6      fa6Proc // fa6_supervise.go: exit, job object
}

// Healthy reports whether a backend answers on base.
func Healthy(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Port returns the port to use: ALMA_PORT, or the default.
func Port() int {
	if p, err := strconv.Atoi(os.Getenv("ALMA_PORT")); err == nil && p > 0 && p < 65536 {
		return p
	}
	return DefaultPort
}

// DataDir is where the Electron app keeps its data, so the native app and
// the Electron app open the same chats: ALMA_DATA_DIR if set; on Linux,
// Electron's userData ($XDG_CONFIG_HOME/alma), which differs from the
// headless server's XDG_DATA_HOME default. Elsewhere the server's default
// already matches ("" = let it decide).
func DataDir() string {
	if v := os.Getenv("ALMA_DATA_DIR"); v != "" {
		return v
	}
	if runtime.GOOS == "darwin" {
		if d, err := os.UserConfigDir(); err == nil {
			return filepath.Join(d, "Tempoo")
		}
		return ""
	}
	if runtime.GOOS != "linux" {
		return ""
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "tempoo")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "tempoo")
}

// Start attaches to a healthy backend or starts one, waiting until it
// answers.
func Start(ctx context.Context) (*Server, error) {
	return StartWith(ctx, Options{Attach: true})
}

// StartWith starts a backend as opts say (sidecar_launch.go), waiting until
// it answers. A server the app started (opts.Attach) is supervised: it is
// started again when it dies (fa6_supervise.go).
func StartWith(ctx context.Context, opts Options) (*Server, error) {
	port := opts.Port
	if port == 0 {
		port = Port()
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	if opts.Attach {
		fa6ReapOrphan(ctx, base, port)                                       // fa6_supervise.go: ours, left by a crash
		if attach, isDaemon := fa6ClaimInfo(ctx, base, port, opts); attach { // fa6_claim.go: daemon, ours left by an update, or someone else's
			fa6DropPathJob() // fa6_path.go: no server to start, no PATH to fix
			return &Server{BaseURL: base, Port: port, Daemon: isDaemon, settled: true}, nil
		}
	}
	if fa6Held(port) {
		// Held by a process that does not answer (fa6_claim.go): the server
		// would move up a port by itself, away from where the app waits.
		p := fa6FreePort(port + 1)
		log.Printf("backend: port %d is taken; starting alma-server on %d", port, p)
		port, base = p, fmt.Sprintf("http://127.0.0.1:%d", p)
	}
	fa6FixPath() // fa6_path.go: the login shell's PATH, as origin's fix-path
	l, err := resolveLaunch()
	if err != nil {
		return nil, err
	}
	if opts.EnvLater != nil {
		opts.Env = append(opts.Env[:len(opts.Env):len(opts.Env)], opts.EnvLater()...)
		opts.EnvLater = nil
	}
	s := &Server{BaseURL: base, Port: port, Owned: true}
	exited, err := s.fa6Spawn(l, opts)
	if err != nil {
		return nil, err
	}
	if opts.OnSpawn != nil {
		opts.OnSpawn(s)
	}
	if err := s.fa6WaitHealthy(ctx, exited); err != nil {
		return nil, err
	}
	s.Problem = s.checkServerVersion(ctx, l, opts) // sidecar_version.go
	s.mu.Lock()
	s.settled = true
	s.mu.Unlock()
	if opts.Attach {
		go s.fa6Supervise(l, opts, exited)
	}
	return s, nil
}

// sidecarEnv strips Alma's macOS LaunchServices bundle identifier from the
// sidecar's environment so unbundled helpers, shells, and scripts spawned by
// the server never check in as extra Alma Dock icons on macOS 27+.
func sidecarEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if !strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			out = append(out, kv)
		}
	}
	return out
}

// command is the server's process for l.
func command(l *Launch, port int, opts Options) *exec.Cmd {
	cmd := exec.Command(l.Name, l.Args...)
	cmd.Dir = workDir()
	cmd.Env = append(append(sidecarEnv(os.Environ()), l.Env...), "ALMA_PORT="+strconv.Itoa(port))
	if d := opts.DataDir; d != "" {
		cmd.Env = append(cmd.Env, "ALMA_DATA_DIR="+d)
	} else if d := DataDir(); d != "" {
		cmd.Env = append(cmd.Env, "ALMA_DATA_DIR="+d)
	}
	cmd.Env = append(cmd.Env, opts.Env...)
	// The app answers tool approvals itself (security.autoApproveToolRequests
	// decides), as Electron does; headless alone would approve everything.
	if os.Getenv("ALMA_TOOL_APPROVAL") == "" {
		cmd.Env = append(cmd.Env, "ALMA_TOOL_APPROVAL=ask")
	}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	fa6HideConsole(cmd)
	if opts.Output != nil {
		cmd.Stdout, cmd.Stderr = opts.Output, opts.Output
	}
	return cmd
}

// workDir is where the server starts: the app's own working directory
// while it still exists, else the home folder. The Linux package updater
// relaunches the app from its work dir and then removes that dir, and a
// server started in a removed directory dies on Node's process.cwd()
// (ENOENT uv_cwd) before it listens (Discord: 3wann).
func workDir() string {
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(wd); err == nil {
			return ""
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if st, err := os.Stat(home); err == nil && st.IsDir() {
			return home
		}
	}
	return string(filepath.Separator)
}

// fa6WaitHealthy waits until the server just started answers. A server
// that is still running is never given up on: origin's Electron window
// waits for its in-process server however long startup blocks (a busy
// machine's herdr process scan has held it for two minutes), and killing
// it at a deadline only left the app with no backend at all.
func (s *Server) fa6WaitHealthy(ctx context.Context, exited <-chan struct{}) error {
	slow := time.Now().Add(60 * time.Second)
	follow := time.Now().Add(time.Second)
	for {
		select {
		case <-exited:
			if out := s.fa6ExitOutput(); out != "" {
				return fmt.Errorf("alma-server exited during startup: %v\n\n%s", s.fa6ExitErr(), out)
			}
			return fmt.Errorf("alma-server exited during startup: %v", s.fa6ExitErr())
		case <-ctx.Done():
			s.Stop()
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if Healthy(ctx, s.base()) {
			return nil
		}
		if time.Now().After(follow) {
			follow = time.Now().Add(time.Second)
			if s.fa6Follow(ctx) { // fa6_claim.go: it listens on another port
				return nil
			}
		}
		if !slow.IsZero() && time.Now().After(slow) {
			slow = time.Time{}
			log.Printf("backend: alma-server has not answered in 60s; still waiting")
		}
	}
}

// Stop stops a server this process started, with the processes it started
// (fa6_supervise.go).
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	s.fa6Stop()
	s.cmd = nil
}
