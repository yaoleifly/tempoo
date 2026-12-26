package linuxscreen

// session.go is electron/screen-linux-session.ts: the graphical session
// the phone's remote screen shows on Linux, when the server was started
// outside it: a systemd service, an ssh login, a tmux started before the
// desktop, the alma-server deploy. Its own environment then has no
// DISPLAY or WAYLAND_DISPLAY although the user's GNOME/Xorg session is
// right there (X: @shenggxhz).
//
// Where it is found, first to last:
//  1. the native app, which runs in the session and reports its own
//     environment when it registers with the server;
//  2. logind: this user's x11 / wayland sessions, active and local first;
//  3. the sockets: $XDG_RUNTIME_DIR/wayland-N, or /tmp/.X11-unix/XN owned
//     by this user (startx from a tty, a session logind does not know).
//
// What a session's processes carry (XAUTHORITY, the compositor's sockets)
// is taken from one of this user's processes on that display; failing
// that, the usual places (GDM's Xauthority, ~/.Xauthority, the user bus).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// SessionEnvKeys are the variables that make up a graphical session's
// environment.
var SessionEnvKeys = []string{
	"DISPLAY",
	"WAYLAND_DISPLAY",
	"XAUTHORITY",
	"XDG_RUNTIME_DIR",
	"DBUS_SESSION_BUS_ADDRESS",
	"XDG_SESSION_TYPE",
	"XDG_CURRENT_DESKTOP",
	"HYPRLAND_INSTANCE_SIGNATURE",
	"SWAYSOCK",
	"NIRI_SOCKET",
}

// SessionProbe is what the resolver may look at, so tests can fake a
// machine.
type SessionProbe struct {
	UID  int
	Home string
	// Run is a command's stdout; false when it failed or is missing.
	Run    func(cmd string, args ...string) (string, bool)
	Exists func(p string) bool
	// Readdir is a folder's entry names, none when unreadable.
	Readdir func(p string) []string
	// OwnerUID is a file's owner; false when it can't be read.
	OwnerUID func(p string) (int, bool)
	// Environs are the environments of this user's processes (only
	// SessionEnvKeys and XDG_SESSION_ID).
	Environs func() []map[string]string
}

// FoundSession is a session found: Env holds only the variables the given
// environment lacks.
type FoundSession struct {
	Env map[string]string
	// Source: "native", "logind" or "sockets".
	Source string
	// Session is logind's session id, where it came from logind.
	Session string
}

// SessionEnvFrom is a session environment reported from outside (the
// native app), keeping only the known keys with sane values; nil without
// a display. raw is a decoded JSON object, either kind.
func SessionEnvFrom(raw any) map[string]string {
	var get func(string) any
	switch m := raw.(type) {
	case map[string]any:
		get = func(k string) any { return m[k] }
	case *jsonx.Object:
		if m == nil {
			return nil
		}
		get = m.Val
	default:
		return nil
	}
	out := map[string]string{}
	for _, k := range SessionEnvKeys {
		if v, ok := get(k).(string); ok && v != "" && len([]rune(v)) < 4096 && !strings.Contains(v, "\x00") {
			out[k] = v
		}
	}
	if out["DISPLAY"] == "" && out["WAYLAND_DISPLAY"] == "" {
		return nil
	}
	return out
}

// ParseLoginctlProps reads `loginctl show-session` (Key=Value lines).
func ParseLoginctlProps(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, "="); i > 0 {
			out[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
		}
	}
	return out
}

// ParseLoginctlSessions are the session ids `loginctl list-sessions
// --no-legend` lists for uid (columns: SESSION UID USER …).
func ParseLoginctlSessions(text string, uid int) []string {
	var ids []string
	for _, line := range strings.Split(text, "\n") {
		cols := strings.Fields(line)
		if len(cols) >= 2 {
			if n, err := strconv.Atoi(cols[1]); err == nil && n == uid {
				ids = append(ids, cols[0])
			}
		}
	}
	return ids
}

func runtimeDir(env func(string) string, probe SessionProbe) string {
	if d := env("XDG_RUNTIME_DIR"); d != "" && probe.Exists(d) {
		return d
	}
	dir := "/run/user/" + strconv.Itoa(probe.UID)
	if probe.Exists(dir) {
		return dir
	}
	return ""
}

var (
	waylandSockRe = lazyre.New(`^wayland-\d+$`)
	xSockRe       = lazyre.New(`^X\d+$`)
	xauthNameRe   = lazyre.New(`^(xauth_|\.mutter-Xwaylandauth\.)`)
	screenNumRe   = lazyre.New(`\.\d+$`)
)

// sortedBy keeps names matching re, ordered by the number after skip.
func sortedBy(names []string, re *lazyre.Regexp, skip int) []string {
	var out []string
	for _, n := range names {
		if re.MatchString(n) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i][skip:])
		b, _ := strconv.Atoi(out[j][skip:])
		return a < b
	})
	return out
}

// waylandSocket is the compositor's socket in the runtime dir, wayland-0
// before wayland-1.
func waylandSocket(runtime string, probe SessionProbe) string {
	if runtime == "" {
		return ""
	}
	for _, n := range sortedBy(probe.Readdir(runtime), waylandSockRe, len("wayland-")) {
		if probe.Exists(path.Join(runtime, n)) {
			return n
		}
	}
	return ""
}

// ownedXDisplays are the X displays whose socket this user owns (an X
// server started as them: GDM's rootless Xorg, xrdp, VNC, startx).
func ownedXDisplays(probe SessionProbe) []string {
	var out []string
	for _, n := range sortedBy(probe.Readdir("/tmp/.X11-unix"), xSockRe, 1) {
		if uid, ok := probe.OwnerUID("/tmp/.X11-unix/" + n); ok && uid == probe.UID {
			out = append(out, ":"+n[1:])
		}
	}
	return out
}

func sameDisplay(a, b string) bool {
	return a != "" && screenNumRe.ReplaceAllString(a, "") == screenNumRe.ReplaceAllString(b, "")
}

// completeSession fills in what a session on shown (an X display, or a
// Wayland socket) needs beside the display itself: only what env lacks.
func completeSession(env func(string) string, probe SessionProbe, runtime string, wayland bool, shown, session string, remote bool) map[string]string {
	out := map[string]string{}
	if wayland {
		out["WAYLAND_DISPLAY"] = shown
	} else {
		out["DISPLAY"] = shown
	}
	// One of this user's processes on that display carries the rest as the session set it.
	var matches []map[string]string
	for _, e := range probe.Environs() {
		if (!wayland && sameDisplay(e["DISPLAY"], shown)) || (wayland && e["WAYLAND_DISPLAY"] == shown) {
			matches = append(matches, e)
		}
	}
	var from map[string]string
	for _, e := range matches {
		if session != "" && e["XDG_SESSION_ID"] == session {
			from = e
			break
		}
	}
	if from == nil && len(matches) > 0 {
		from = matches[0]
	}
	for _, k := range SessionEnvKeys {
		if k == "WAYLAND_DISPLAY" || (k == "DISPLAY" && !wayland) {
			continue
		}
		if from[k] != "" && out[k] == "" {
			out[k] = from[k]
		}
	}
	if runtime != "" && out["XDG_RUNTIME_DIR"] == "" {
		out["XDG_RUNTIME_DIR"] = runtime
	}
	if !wayland && out["XAUTHORITY"] == "" {
		var gdm, named []string
		if runtime != "" {
			gdm = []string{path.Join(runtime, "gdm", "Xauthority")}
			// SDDM's and mutter's cookies have random names in the runtime dir.
			for _, n := range probe.Readdir(runtime) {
				if xauthNameRe.MatchString(n) {
					named = append(named, path.Join(runtime, n))
				}
			}
		}
		home := []string{path.Join(probe.Home, ".Xauthority")}
		// xrdp and VNC write ~/.Xauthority; a local GDM session has its own.
		var order []string
		if remote {
			order = append(append(append(order, home...), gdm...), named...)
		} else {
			order = append(append(append(order, gdm...), named...), home...)
		}
		for _, p := range order {
			if probe.Exists(p) {
				out["XAUTHORITY"] = p
				break
			}
		}
	}
	if out["DBUS_SESSION_BUS_ADDRESS"] == "" && runtime != "" && probe.Exists(path.Join(runtime, "bus")) {
		out["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + path.Join(runtime, "bus")
	}
	if out["XDG_SESSION_TYPE"] == "" {
		if wayland {
			out["XDG_SESSION_TYPE"] = "wayland"
		} else {
			out["XDG_SESSION_TYPE"] = "x11"
		}
	}
	add := map[string]string{}
	for k, v := range out {
		if env(k) == "" {
			add[k] = v
		}
	}
	return add
}

// FindLinuxSession is the graphical session to use when env has no
// display, or nil when this user has none. Pure but for what probe
// answers.
func FindLinuxSession(env func(string) string, probe SessionProbe, native map[string]string) *FoundSession {
	if native["DISPLAY"] != "" || native["WAYLAND_DISPLAY"] != "" {
		add := map[string]string{}
		for k, v := range native {
			if env(k) == "" {
				add[k] = v
			}
		}
		return &FoundSession{Env: add, Source: "native"}
	}
	runtime := runtimeDir(env, probe)

	var ids []string
	if list, ok := probe.Run("loginctl", "list-sessions", "--no-legend"); ok {
		ids = ParseLoginctlSessions(list, probe.UID)
	}
	var sessions []map[string]string
	for _, id := range ids {
		text, ok := probe.Run("loginctl", "show-session", id, "-p", "Id", "-p", "Type", "-p", "Display", "-p", "Remote", "-p", "Active", "-p", "Class", "-p", "State", "-p", "Name")
		if !ok || text == "" {
			continue
		}
		p := ParseLoginctlProps(text)
		if p["Id"] == "" {
			p["Id"] = id
		}
		// Not the login screen, a background or a session on its way out.
		if p["Class"] != "" && !strings.HasPrefix(p["Class"], "user") {
			continue
		}
		if p["State"] == "closing" {
			continue
		}
		if p["Type"] != "x11" && p["Type"] != "wayland" && p["Display"] == "" {
			continue
		}
		sessions = append(sessions, p)
	}
	// The one in front first: active before inactive, then at the computer before remote.
	rank := func(p map[string]string) int {
		r := 2
		if p["Active"] == "yes" {
			r = 0
		}
		if p["Remote"] == "yes" {
			r++
		}
		return r
	}
	sort.SliceStable(sessions, func(i, j int) bool { return rank(sessions[i]) < rank(sessions[j]) })
	for _, p := range sessions {
		remote := p["Remote"] == "yes"
		if p["Type"] == "wayland" {
			if wl := waylandSocket(runtime, probe); wl != "" {
				return &FoundSession{Env: completeSession(env, probe, runtime, true, wl, p["Id"], remote), Source: "logind", Session: p["Id"]}
			}
			continue
		}
		display := p["Display"]
		if display == "" {
			if owned := ownedXDisplays(probe); len(owned) > 0 {
				display = owned[0]
			}
		}
		if display != "" {
			return &FoundSession{Env: completeSession(env, probe, runtime, false, display, p["Id"], remote), Source: "logind", Session: p["Id"]}
		}
	}

	// No session logind knows of: a compositor or X server this user runs.
	if wl := waylandSocket(runtime, probe); wl != "" {
		return &FoundSession{Env: completeSession(env, probe, runtime, true, wl, "", false), Source: "sockets"}
	}
	if owned := ownedXDisplays(probe); len(owned) > 0 {
		return &FoundSession{Env: completeSession(env, probe, runtime, false, owned[0], "", false), Source: "sockets"}
	}
	return nil
}

// WaylandBesideXwayland is the Wayland session an Xwayland DISPLAY
// belongs to: what to add to env (WAYLAND_DISPLAY, and the runtime dir
// and session bus where missing) so the screen is opened through the
// compositor rather than Xwayland's root, which is black but for X
// windows. Nil when this user runs no compositor.
func WaylandBesideXwayland(env func(string) string, probe SessionProbe) map[string]string {
	if env("WAYLAND_DISPLAY") != "" {
		return nil
	}
	runtime := runtimeDir(env, probe)
	wl := waylandSocket(runtime, probe)
	if wl == "" {
		return nil
	}
	return completeSession(env, probe, runtime, true, wl, "", false)
}

// HostSessionProbe is this machine, as FindLinuxSession sees it.
func HostSessionProbe() SessionProbe {
	home, _ := os.UserHomeDir()
	uid := os.Getuid()
	return SessionProbe{
		UID:  uid,
		Home: home,
		Run: func(cmd string, args ...string) (string, bool) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, cmd, args...).Output()
			if err != nil || len(out) > 1024*1024 {
				return "", false
			}
			return string(out), true
		},
		Exists: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
		Readdir: func(p string) []string {
			entries, err := os.ReadDir(p)
			if err != nil {
				return nil
			}
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			return names
		},
		OwnerUID: fileOwner,
		Environs: func() []map[string]string { return procEnvirons(uid) },
	}
}

// procEnvirons are the session variables of this user's processes on a
// display, from /proc.
func procEnvirons(uid int) []map[string]string {
	keep := map[string]bool{"XDG_SESSION_ID": true}
	for _, k := range SessionEnvKeys {
		keep[k] = true
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []map[string]string
	for _, d := range entries {
		pid := d.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		if owner, ok := fileOwner("/proc/" + pid); !ok || owner != uid {
			continue
		}
		raw, err := os.ReadFile("/proc/" + pid + "/environ")
		if err != nil {
			continue
		}
		e := map[string]string{}
		for _, kv := range strings.Split(string(raw), "\x00") {
			if i := strings.Index(kv, "="); i > 0 && keep[kv[:i]] {
				e[kv[:i]] = kv[i+1:]
			}
		}
		if e["DISPLAY"] != "" || e["WAYLAND_DISPLAY"] != "" {
			out = append(out, e)
		}
	}
	return out
}

// SessionAdopter makes this server's environment the session's where it
// has no display of its own, so everything the screen runs (xdotool,
// grim, wtype, the portal helper, the Wayland pointer, compositor IPC)
// reaches it.
type SessionAdopter struct {
	// Getenv, Setenv and Unsetenv are the environment (the process's when
	// nil).
	Getenv   func(string) string
	Setenv   func(k, v string)
	Unsetenv func(string)
	Logf     func(format string, args ...any)

	mu      sync.Mutex
	adopted map[string]string
}

// Adopt adds only variables the environment lacked; what an earlier call
// added is found again each time (the user may have logged out and in).
// It is what it found, nil when the environment has its own display or
// there is no session.
func (a *SessionAdopter) Adopt(native map[string]string, probe SessionProbe) *FoundSession {
	getenv, setenv, unsetenv, logf := a.Getenv, a.Setenv, a.Unsetenv, a.Logf
	if getenv == nil {
		getenv = os.Getenv
	}
	if setenv == nil {
		setenv = func(k, v string) { os.Setenv(k, v) }
	}
	if unsetenv == nil {
		unsetenv = func(k string) { os.Unsetenv(k) }
	}
	if logf == nil {
		logf = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// The environment as the server was started, without what was added before.
	base := func(k string) string {
		v := getenv(k)
		if prev, ok := a.adopted[k]; ok && prev == v {
			return ""
		}
		return v
	}
	if base("WAYLAND_DISPLAY") != "" || base("DISPLAY") != "" {
		a.adopted = nil
		return nil
	}
	found := FindLinuxSession(base, probe, native)
	next := map[string]string{}
	if found != nil {
		next = found.Env
	}
	for k, v := range a.adopted {
		if _, kept := next[k]; getenv(k) == v && !kept {
			unsetenv(k)
		}
	}
	for k, v := range next {
		setenv(k, v)
	}
	was, _ := json.Marshal(a.adopted)
	now, _ := json.Marshal(next)
	a.adopted = map[string]string{}
	for k, v := range next {
		a.adopted[k] = v
	}
	if found != nil && string(was) != string(now) {
		var shown []string
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY"} {
			if next[k] != "" {
				shown = append(shown, k+"="+next[k])
			}
		}
		at := ""
		if found.Session != "" {
			at = " (" + found.Session + ")"
		}
		logf("[screen] no display in the server's environment; using the session from %s%s: %s", found.Source, at, strings.Join(shown, " "))
	}
	return found
}

// NoSessionMessage is what the phone is told when this user has no
// graphical session at all.
func NoSessionMessage(name string) string {
	who := "this user"
	if name != "" {
		who = "the user " + name
	}
	return "No graphical session for " + who + ". Log in to the desktop on this computer (a virtual desktop such as xrdp or VNC works too) and open the Alma app there"
}

// SessionUser is this user's name, for NoSessionMessage.
func SessionUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username
}
