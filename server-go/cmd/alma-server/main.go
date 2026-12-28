// Command alma-server is the Go front of the Alma server. It has the
// command line of electron/headless/server-entry.ts: `serve` (the default)
// runs the Go server on the public port with the Node server behind it;
// every other command (pair, unpair, status, chat, update, help, version, and
// argument errors) is the Node CLI's, run as is.
//
// Environment, beyond the Node server's own (ALMA_PORT, ALMA_DATA_DIR, ...):
//
//	ALMA_NODE_SERVER  the Node server entry (default: server.mjs next to this
//	                  binary, else bin/server.mjs in the working directory)
//	ALMA_NODE_BIN     the node binary (default: node on PATH)
//	ALMA_NODE_PORT    a fixed private port for the Node server (default: any)
//	ALMA_GO_ROUTES    which route groups Go serves: all (default), off (pure
//	                  proxy), a list ("settings,health") or exclusions
//	                  ("-settings")
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	// The zone database, for a Windows install: it has no zoneinfo tree
	// and no GOROOT, so time.LoadLocation("Asia/Shanghai") failed there
	// and a cron job in that zone never ran (Discord: Asty).
	_ "time/tzdata"

	"github.com/yetone/alma/server-go/internal/debugsrv"
	"github.com/yetone/alma/server-go/internal/gctune"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/secrets"
	"github.com/yetone/alma/server-go/internal/server"
	"github.com/yetone/alma/server-go/internal/sshlogin"
	"github.com/yetone/alma/server-go/internal/store"
)

const defaultPort = 23001

// buildVersion is stamped at release build time via
// -ldflags "-X main.buildVersion=<version>" (almapack gs1_goserver.go and
// scripts/build-server-package.ts). Empty in local/dev builds.
var buildVersion = ""

var commands = map[string]bool{"serve": true, "pair": true, "unpair": true, "status": true, "chat": true, "update": true, "help": true, "version": true}

type options struct {
	command string
	port    int
	dataDir string
	daemon  bool
	err     bool
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// parseArgs is enough of cli.ts parseArgs to tell `serve` (with its port,
// data dir and daemon mode) from the rest; anything it is unsure of goes
// to Node.
func parseArgs(argv []string) options {
	o := options{command: "serve", port: defaultPort}
	if p := leadingInt(os.Getenv("ALMA_PORT")); p > 0 {
		o.port = p
	}
	o.dataDir = os.Getenv("ALMA_DATA_DIR")
	o.daemon = isTruthyEnv(os.Getenv("ALMA_DAEMON"))
	commandSeen := false
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		flag, inline, hasInline := arg, "", false
		if strings.HasPrefix(arg, "--") && strings.Contains(arg, "=") {
			flag, inline, _ = strings.Cut(arg, "=")
			hasInline = true
		}
		value := func() (string, bool) {
			if hasInline {
				return inline, true
			}
			if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "--") {
				return "", false
			}
			i++
			return argv[i], true
		}
		switch flag {
		case "-h", "--help":
			o.command = "help"
			return o
		case "-v", "--version":
			o.command = "version"
			return o
		case "--build-version":
			o.command = "build-version"
			return o
		case "-p", "--port":
			v, _ := value()
			p := leadingInt(v)
			if p <= 0 || p > 65535 {
				o.err = true
				return o
			}
			o.port = p
		case "--data-dir":
			v, ok := value()
			if !ok || v == "" {
				o.err = true
				return o
			}
			o.dataDir = v
		case "--token", "--relay":
			v, ok := value()
			if !ok || v == "" {
				o.err = true
				return o
			}
		case "--daemon":
			o.daemon = true
		case "--no-e2e", "--new-code":
		default:
			if !strings.HasPrefix(arg, "-") && !commandSeen && commands[arg] {
				o.command = arg
				commandSeen = true
			} else {
				o.err = true
				return o
			}
		}
	}
	return o
}

// leadingInt is Number.parseInt(s, 10) for the positive cases.
func leadingInt(s string) int {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	s = strings.TrimPrefix(s, "+")
	n, digits := 0, 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
		digits++
		if n > 1<<20 {
			return -1
		}
	}
	if digits == 0 {
		return 0
	}
	return n
}

func nodeScript() string {
	if s := os.Getenv("ALMA_NODE_SERVER"); s != "" {
		return s
	}
	if exe, err := os.Executable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), "server.mjs"); fileExists(p) {
			return p
		}
	}
	return filepath.Join("bin", "server.mjs")
}

func nodeBin() string {
	if s := os.Getenv("ALMA_NODE_BIN"); s != "" {
		return s
	}
	return "node"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// execNode runs the Node CLI with our arguments and exits with its status.
func execNode(argv []string) {
	cmd := exec.Command(nodeBin(), append([]string{nodeScript()}, argv...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(os.Interrupt) // the child gets the terminal's ^C itself
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "alma-server: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// listen binds 127.0.0.1:port, moving up while a port is taken (like the
// Node server's findAvailablePort).
func listen(port int) (net.Listener, int, error) {
	var last error
	for p := port; p <= 65535 && p < port+100; p++ {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err == nil {
			return l, p, nil
		}
		last = err
		log.Printf("Port %d is in use, trying %d...", p, p+1)
	}
	return nil, 0, fmt.Errorf("no free port from %d: %w", port, last)
}

// listenDaemon binds 127.0.0.1:port strictly (never drifting to port+1),
// retrying briefly so a restart or desktop→daemon handoff doesn't fail on a
// transient bind race. If the port stays occupied, alma-server exits non-zero
// and launchd/systemd retries after ThrottleInterval / RestartSec.
func listenDaemon(port int, retryFor time.Duration) (net.Listener, error) {
	addr := "127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(retryFor)
	var last error
	for {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return l, nil
		}
		last = err
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil, fmt.Errorf("daemon port %d is in use: %w", port, last)
}

func setEnv(env []string, key, value string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

func getEnvValue(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], prefix); ok {
			return v
		}
	}
	return ""
}

// daemonKeyLoader reads the safe-storage key from the OS credential store;
// tests override it.
var daemonKeyLoader = secrets.LoadDaemonKey

// prepareDaemonEnv ensures daemon mode runs against the desktop data dir
// and loads ALMA_SAFE_STORAGE_KEY from the OS credential store in memory
// (passing it only in the returned child env slice, never writing it to
// os.Environ or disk).
func prepareDaemonEnv(ctx context.Context, baseEnv []string, o options) (env []string, dataDir string) {
	env = append([]string(nil), baseEnv...)
	if o.daemon {
		dataDir = store.DesktopDataDir()
		env = setEnv(env, "ALMA_DAEMON", "1")
	} else {
		dataDir = store.DataDir()
	}
	if o.dataDir != "" {
		if abs, err := filepath.Abs(o.dataDir); err == nil {
			dataDir = abs
		} else {
			dataDir = o.dataDir
		}
		env = setEnv(env, "ALMA_DATA_DIR", dataDir)
	} else if o.daemon && dataDir != "" {
		env = setEnv(env, "ALMA_DATA_DIR", dataDir)
	}
	if o.daemon && getEnvValue(env, "ALMA_SAFE_STORAGE_KEY") == "" && !isTruthyEnv(getEnvValue(env, "ALMA_DAEMON_NO_KEYCHAIN")) {
		key, src, err := daemonKeyLoader(ctx, getEnvValue(env, "ALMA_KEYCHAIN_SERVICE"), dataDir)
		if err == nil && key != "" {
			env = setEnv(env, "ALMA_SAFE_STORAGE_KEY", key)
			log.Printf("[alma-server] daemon loaded safe-storage key from OS credential store (%s)", src)
		} else if err != nil {
			log.Printf("[alma-server] daemon could not load safe-storage key (%v); encrypted secrets may be unavailable", err)
		}
	}
	env = deleteEnv(env, "ALMA_KEYCHAIN_SERVICE")
	return env, dataDir
}

func deleteEnv(env []string, key string) []string {
	prefix := key + "="
	out := env[:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}

func resolvedExecPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

func main() {
	if sshlogin.Askpass() { // started by ssh, for a password
		return
	}
	argv := os.Args[1:]
	o := parseArgs(argv)
	if !o.err && o.command == "build-version" {
		if v := strings.TrimSpace(buildVersion); v != "" {
			fmt.Println(v)
		} else {
			fmt.Println("dev")
		}
		return
	}
	if o.err || o.command != "serve" {
		execNode(argv)
	}
	gctune.Start()
	debugsrv.Start() // ALMA_DEBUG_ADDR only: pprof on loopback

	var (
		l    net.Listener
		port int
		err  error
	)
	if o.daemon {
		l, err = listenDaemon(o.port, 3*time.Second)
		port = o.port
	} else {
		l, port, err = listen(o.port)
	}
	if err != nil {
		log.Fatalf("[alma-server] listen: %v", err)
	}
	env := setEnv(os.Environ(), "ALMA_PORT", strconv.Itoa(port))
	// The secrets table's keys (desktop-native ss_server_key.go) are for
	// Node alone: env keeps them for it, and nothing else this process
	// starts (terminals, CLIs) inherits them.
	os.Unsetenv("ALMA_SAFE_STORAGE_KEY")
	os.Unsetenv("ALMA_SAFE_STORAGE_ELECTRON_KEY")
	os.Unsetenv("ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY")
	// Prevent terminals/CLIs spawned by the daemon from inheriting daemon markers.
	os.Unsetenv("ALMA_DAEMON")
	os.Unsetenv("ALMA_KEYCHAIN_SERVICE")
	// The package launcher's wiring for the self-updater is read from the
	// child's env (Go's, G182, or Node's electron/headless/self-update.ts).
	os.Unsetenv("ALMA_SERVER_VERSIONS")
	os.Unsetenv("ALMA_SERVER_HOME")
	env, dataDir := prepareDaemonEnv(context.Background(), env, o)
	fixed, _ := strconv.Atoi(os.Getenv("ALMA_NODE_PORT"))

	srv := server.New(server.Config{
		PublicPort:   port,
		Routes:       os.Getenv("ALMA_GO_ROUTES"),
		DataDir:      dataDir,
		Daemon:       o.daemon,
		ExecPath:     resolvedExecPath(),
		BuildVersion: strings.TrimSpace(buildVersion),
		Child: nodechild.Config{
			Node:   nodeBin(),
			Script: nodeScript(),
			Args:   []string{"serve"},
			Env:    env,
			Port:   fixed,
			// Node's headless entry exits within 4 s of SIGTERM; the desktop
			// app SIGKILLs this process 5 s after asking.
			StopTimeout: 3 * time.Second,
		},
	})
	routes, ws := srv.Registry.Routes()
	var owned []string
	for _, r := range routes {
		if srv.Registry.Enabled(r.Group) {
			owned = append(owned, r.Method+" "+r.Path)
		}
	}
	for _, r := range ws {
		if srv.Registry.Enabled(r.Group) {
			owned = append(owned, "WS "+r.Path)
		}
	}
	if bv := strings.TrimSpace(buildVersion); bv != "" {
		log.Printf("[alma-server] Go server on http://127.0.0.1:%d (build %s); Go routes: %d (%s); the rest goes to Node", port, bv, len(owned), strings.Join(owned, ", "))
	} else {
		log.Printf("[alma-server] Go server on http://127.0.0.1:%d; Go routes: %d (%s); the rest goes to Node", port, len(owned), strings.Join(owned, ", "))
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 30 * time.Second}
	serveErr := make(chan error, 1)
	srv.Booting() // G285: a request before Run waits for its lazyBoot
	go func() { serveErr <- hs.Serve(l) }()
	runDone := make(chan struct{})
	var runErr error
	go func() {
		runErr = srv.Run(ctx)
		close(runDone)
	}()

	select {
	case sig := <-sigCh:
		log.Printf("[alma-server] Shutting down... (signal: %s)", sig)
		stop()
	case err := <-serveErr:
		log.Printf("[alma-server] Shutting down... (serve: %v)", err)
		stop()
	case <-runDone:
		// Node or Go's self-updater asked to restart into the newest version:
		// the package's launcher does that on RelaunchExitCode.
		if errors.Is(runErr, nodechild.ErrRelaunch) {
			log.Printf("[alma-server] Shutting down... (self-update relaunch)")
		} else {
			log.Printf("[alma-server] Shutting down... (run: %v)", runErr)
		}
		stop()
	}
	// The services, the Node child and the database close in srv.Run
	// meanwhile (bounded there). Requests in flight get 2 s; then whatever
	// is still open (a stream) is closed. Shutdown does not wait for
	// hijacked connections (WebSockets): they go with the process.
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if hs.Shutdown(sctx) != nil {
		_ = hs.Close()
	}
	cancel()
	<-runDone
	if errors.Is(runErr, nodechild.ErrRelaunch) {
		os.Exit(nodechild.RelaunchExitCode)
	}
}
