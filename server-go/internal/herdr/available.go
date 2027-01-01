package herdr

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Availability is herdrAvailable (electron/herdr/index.ts) worked out in
// Go: coding work can go to herdr here when herdr or Herdr Core answers on
// one of its sockets (hub.isOnline), or Herdr Core's binary is installed
// (`alma herdr` starts it). Node's third input, a core that failed to start
// last time (setup.state().error), is Node's process state; Go has none, so
// an installed binary counts as available.
type Availability struct {
	Env      func(string) string      // os.Getenv; tests
	Home     string                   // os.UserHomeDir; tests
	GOOS     string                   // runtime.GOOS; tests
	Exists   func(string) bool        // a file at the path; tests
	Answers  func(socket string) bool // the socket takes a connection; tests
	CacheFor time.Duration            // binary()'s 5s lookup cache

	mu  sync.Mutex
	at  time.Time
	got bool
	why string
}

// Available reports whether herdr is available, and what decided it.
func (a *Availability) Available() (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if a.CacheFor > 0 && !a.at.IsZero() && now.Sub(a.at) < a.CacheFor {
		return a.got, a.why
	}
	a.got, a.why = a.decide()
	a.at = now
	return a.got, a.why
}

func (a *Availability) decide() (bool, string) {
	env, home, goos := a.Env, a.Home, a.GOOS
	if env == nil {
		env = os.Getenv
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	exists := a.Exists
	if exists == nil {
		exists = func(p string) bool { _, err := os.Stat(p); return err == nil }
	}
	answers := a.Answers
	if answers == nil {
		answers = dialAnswers(goos)
	}
	present := func(s string) bool {
		if goos == "windows" && pipePath.MatchString(s) {
			return true
		}
		return exists(s)
	}
	// ALMA_HERDR_SESSION (tests): one herdr session's socket, no core and
	// no setup.
	session := env("ALMA_HERDR_SESSION")
	var sockets []string
	if session != "" {
		sockets = []string{herdrSocketPath(session, env, home, goos)}
	} else {
		sockets = append(herdrSocketCandidates(env, home, goos), coreSocketCandidates(env, home, goos)...)
	}
	for _, s := range sockets {
		if present(s) && answers(s) {
			return true, "online at " + s
		}
	}
	if session != "" {
		return false, "offline (ALMA_HERDR_SESSION, no core setup)"
	}
	for _, b := range coreBinaryCandidates(env, home, goos) {
		if exists(b) {
			return true, "Herdr Core at " + b
		}
	}
	return false, "offline, no Herdr Core binary"
}

var pipePath = lazyre.New(`(?i)^[\\/]{2}[.?][\\/]pipe[\\/]`)

// dialAnswers: a unix socket that takes a connection. A Windows named pipe
// (or the pid file herdr writes beside it) counts when present.
func dialAnswers(goos string) func(string) bool {
	return func(s string) bool {
		if goos == "windows" {
			return true
		}
		c, err := net.DialTimeout("unix", s, 300*time.Millisecond)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
}

func join(goos string, parts ...string) string {
	if goos == "windows" {
		return strings.Join(parts, `\`)
	}
	return filepath.Join(parts...)
}

// herdrConfigDir is client.ts herdrConfigDir.
func herdrConfigDir(env func(string) string, home, goos string) string {
	if x := env("XDG_CONFIG_HOME"); x != "" {
		return join(goos, x, "herdr")
	}
	if goos == "windows" && env("APPDATA") != "" {
		return join(goos, env("APPDATA"), "herdr")
	}
	return join(goos, home, ".config", "herdr")
}

// herdrSocketPath is client.ts herdrSocketPath.
func herdrSocketPath(session string, env func(string) string, home, goos string) string {
	if session == "" {
		if o := env("HERDR_SOCKET_PATH"); o != "" {
			return o
		}
		if o := env("HERDR_SOCKET"); o != "" {
			return o
		}
	}
	base := herdrConfigDir(env, home, goos)
	if session == "" || session == "default" {
		return join(goos, base, "herdr.sock")
	}
	return join(goos, base, "sessions", session, "herdr.sock")
}

// herdrSocketCandidates is client.ts herdrSocketCandidates for Alma's own
// environment (Node adds the login shell's too).
func herdrSocketCandidates(env func(string) string, home, goos string) []string {
	out := []string{herdrSocketPath(env("HERDR_SESSION"), env, home, goos)}
	if env("HERDR_SESSION") != "" {
		out = append(out, herdrSocketPath("", env, home, goos))
	}
	out = append(out, herdrSocketPath("", func(string) string { return "" }, home, goos))
	return dedupe(out)
}

var sessionName = lazyre.New(`^[\w.-]+$`)

// userRuntimeDir is systemd's folder for this user, where herdr-core listens
// when it is started without XDG_RUNTIME_DIR; "" when there is none.
var userRuntimeDir = func() string {
	dir := "/run/user/" + strconv.Itoa(os.Getuid())
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	return dir
}

// coreSocketCandidates is core-client.ts herdrCoreSocketCandidates for
// Alma's own environment, without the session folders' scan and, on
// Windows, the pipe listing.
func coreSocketCandidates(env func(string) string, home, goos string) []string {
	var out []string
	if s := env("HC_SOCKET"); s != "" {
		out = append(out, s)
	}
	if s := coreConfiguredSocket(env, home, goos); s != "" {
		out = append(out, s)
	}
	session := "default"
	if s := env("HC_SESSION"); s != "" && sessionName.MatchString(s) {
		session = s
	}
	if goos == "windows" {
		user := env("USERNAME")
		if user != "" {
			out = append(out, `\\.\pipe\herdr-core-`+corePipeUser(user)+"-"+session+".sock")
		}
		return dedupe(out)
	}
	run := env("XDG_RUNTIME_DIR")
	if run == "" && goos == "linux" {
		run = userRuntimeDir()
	}
	for _, base := range []string{run, env("XDG_STATE_HOME")} {
		if base == "" {
			continue
		}
		out = append(out, filepath.Join(base, "herdr-core", session, session+".sock"), filepath.Join(base, "herdr-core", session+".sock"))
	}
	out = append(out, filepath.Join(home, ".local", "state", "herdr-core", "default", "default.sock"))
	return dedupe(out)
}

// corePipeUser is core-client.ts corePipeUser: hc names its pipe after
// USERNAME's ASCII letters and digits only, so "first.last" listens as
// herdr-core-firstlast-… (Discord: Ray).
func corePipeUser(user string) string {
	b := make([]byte, 0, len(user))
	for i := 0; i < len(user); i++ {
		if c := user[i]; c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b = append(b, c)
		}
	}
	return string(b)
}

var configSocket = lazyre.New(`(?m)^\s*socket\s*=\s*["']([^"']+)["']`)

// coreConfiguredSocket is `socket = "…"` from herdr-core's config.toml.
func coreConfiguredSocket(env func(string) string, home, goos string) string {
	dir := join(goos, home, ".config", "herdr-core")
	if x := env("XDG_CONFIG_HOME"); x != "" {
		dir = join(goos, x, "herdr-core")
	}
	b, err := os.ReadFile(join(goos, dir, "config.toml"))
	if err != nil {
		return ""
	}
	m := configSocket.FindSubmatch(b)
	if m == nil {
		return ""
	}
	s := string(m[1])
	if strings.HasPrefix(s, "~/") {
		return join(goos, home, s[2:])
	}
	return s
}

// coreBinaryCandidates is core-setup.ts coreBinaryCandidates.
func coreBinaryCandidates(env func(string) string, home, goos string) []string {
	win := goos == "windows"
	exe := "herdr-core"
	if win {
		exe = "herdr-core.exe"
	}
	var out []string
	if d := env("HC_INSTALL_DIR"); d != "" {
		out = append(out, join(goos, d, exe))
	}
	if win {
		local := env("LOCALAPPDATA")
		if local == "" {
			local = join(goos, home, "AppData", "Local")
		}
		out = append(out, join(goos, local, "Programs", "herdr-core", exe))
	} else {
		out = append(out, filepath.Join(home, ".local", "bin", exe))
	}
	sep, path := ":", env("PATH")
	if win {
		sep = ";"
		if path == "" {
			path = env("Path")
		}
	}
	for _, d := range strings.Split(path, sep) {
		if d == "" {
			continue
		}
		if win {
			if len(d) >= 3 && d[1] == ':' && (d[2] == '\\' || d[2] == '/') || strings.HasPrefix(d, `\\`) {
				out = append(out, join(goos, d, exe))
			}
		} else if strings.HasPrefix(d, "/") {
			out = append(out, filepath.Join(d, exe))
		}
	}
	if !win {
		out = append(out, "/opt/homebrew/bin/herdr-core", "/usr/local/bin/herdr-core")
	}
	return dedupe(out)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
