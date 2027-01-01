// Package iabchrome is the browser of a server that no desktop app is
// connected to. The desktop app answers /api/iab/* with its Preview panel;
// here a Chromium without a window does, started when an agent opens the
// first page. It has a profile of its own in the data folder, so a site it
// signed in to stays signed in.
package iabchrome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	profileDir  = "browser-profile"
	sessionFile = "alma-session-cookies.json" // in the profile

	maxPages = 8   // tabs with a live page; the rest keep their address
	maxTabs  = 200 // tabs remembered at all

	viewW, viewH = 1280, 800
)

type Config struct {
	Dir    string                   // Alma's data folder
	Env    func(name string) string // nil: os.Getenv
	Engine string                   // the page engine: sets window.__almaIab
	// Proxy is the network settings' proxy (with its user and password) and
	// NO_PROXY list; nil or "": the browser's own choice.
	Proxy func(ctx context.Context) (proxy, bypass string)
	Logf  func(format string, args ...any)
	Idle  time.Duration // stop after this long without a request; 0: 30 min
}

// Browser is the one browser of the server. Nothing runs until a page is
// opened.
type Browser struct {
	cfg Config

	launchMu sync.Mutex // one start or stop at a time

	mu     sync.Mutex
	live   *live // nil: not running
	tabs   map[string]*tab
	inUse  int
	idle   *time.Timer
	saver  *time.Timer
	closed bool
}

// live is one run of the browser.
type live struct {
	c         *conn
	pid       int
	exited    chan struct{}
	stderr    *tail
	profile   string
	ua        string
	proxyUser *url.Userinfo
	bySession map[string]*page
	byTarget  map[string]*page
}

// tab is what one workspace (else one thread) looks at.
type tab struct {
	key string
	mu  sync.Mutex // one opening at a time

	// Under Browser.mu:
	pages      []*page // the last is shown; those before it opened it
	joining    int     // pop-ups on their way into pages
	joined     chan struct{}
	url, title string // of the last look, to open it again
	used       time.Time
	busy       int
	watching   bool // the caller answers the dialogs
	auto       string
	view       map[string]any // the caller's viewport
	viewUA     string
	boxes      map[string][2]float64 // get-visible-dom's refs
}

// page is one page target.
type page struct {
	l       *live
	t       *tab
	target  string
	session string

	// Under Browser.mu:
	changed chan struct{} // closed at each change below
	loaders map[string]bool
	dom     bool
	loaded  bool
	gone    bool
	dlg     *jsonx.Object // a dialog that waits for the caller
}

func New(cfg Config) *Browser {
	if cfg.Env == nil {
		cfg.Env = os.Getenv
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Idle <= 0 {
		cfg.Idle = 30 * time.Minute
	}
	return &Browser{cfg: cfg, tabs: map[string]*tab{}}
}

// Off: this server has no browser, by the owner's word or by its system.
func Off(env func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(env(EnvOn))) {
	case "0", "false", "no", "off":
		return true
	}
	return !supported
}

// Targets lists the tabs in the shape of the desktop app's.
func (b *Browser) Targets() []any {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []any{}
	for _, t := range b.sortedLocked() {
		out = append(out, obj("workspaceId", t.key, "url", t.url, "title", t.title, "env", "Default"))
	}
	return out
}

// sortedLocked is the tabs, the last used first.
func (b *Browser) sortedLocked() []*tab {
	out := make([]*tab, 0, len(b.tabs))
	for _, t := range b.tabs {
		if t.url == "" && len(t.pages) == 0 {
			continue // being opened, or its first page never came
		}
		i := len(out)
		out = append(out, t)
		for i > 0 && out[i-1].used.Before(t.used) {
			out[i] = out[i-1]
			i--
		}
		out[i] = t
	}
	return out
}

// Close stops the browser for good.
func (b *Browser) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.stop()
}

func (b *Browser) begin() {
	b.mu.Lock()
	b.inUse++
	if b.idle != nil {
		b.idle.Stop()
	}
	b.mu.Unlock()
}

func (b *Browser) end() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inUse--
	if b.inUse > 0 || b.live == nil || b.closed {
		return
	}
	if b.idle == nil {
		b.idle = time.AfterFunc(b.cfg.Idle, b.idleStop)
	} else {
		b.idle.Reset(b.cfg.Idle)
	}
	// A sign-in is on disk soon after it happened, not only at a tidy stop.
	if b.saver == nil {
		b.saver = time.AfterFunc(10*time.Second, func() {
			b.mu.Lock()
			l := b.live
			b.mu.Unlock()
			if l != nil {
				l.saveSessionCookies()
			}
		})
	} else {
		b.saver.Reset(10 * time.Second)
	}
}

func (b *Browser) idleStop() {
	b.mu.Lock()
	busy := b.inUse > 0
	b.mu.Unlock()
	if !busy {
		b.stop()
	}
}

func (b *Browser) stop() {
	b.launchMu.Lock()
	defer b.launchMu.Unlock()
	b.mu.Lock()
	l := b.live
	if l == nil || (b.inUse > 0 && !b.closed) {
		b.mu.Unlock()
		return
	}
	b.dropLocked(l)
	b.mu.Unlock()
	l.saveSessionCookies()
	l.shutdown()
}

// dropLocked forgets a run that ends; its tabs keep their addresses.
func (b *Browser) dropLocked(l *live) {
	if b.live == l {
		b.live = nil
	}
	for _, p := range l.byTarget {
		p.gone = true
		p.touch()
	}
	for _, t := range b.tabs {
		if len(t.pages) > 0 && t.pages[0].l == l {
			t.pages = nil
		}
	}
}

func (p *page) touch() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// shutdown lets the browser write its cookies and go, and ends it when it
// doesn't.
func (l *live) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = l.c.call(ctx, "", "Browser.close", nil)
	select {
	case <-l.exited:
	case <-ctx.Done():
	}
	killGroup(l.pid) // whatever is left of its helpers
	select {
	case <-l.exited:
	case <-time.After(2 * time.Second):
	}
}

// browserError is an answer for the agent: what is wrong and what helps.
type browserError struct{ msg string }

func (e *browserError) Error() string { return e.msg }

func errf(format string, args ...any) error { return &browserError{fmt.Sprintf(format, args...)} }

// running gives the browser, started when it isn't up.
func (b *Browser) running(ctx context.Context) (*live, error) {
	b.launchMu.Lock()
	defer b.launchMu.Unlock()
	b.mu.Lock()
	l, closed := b.live, b.closed
	b.mu.Unlock()
	if closed {
		return nil, errf("Alma is shutting down.")
	}
	if l != nil {
		if !l.c.alive() { // the pipe broke a moment before the process ends
			killGroup(l.pid)
			select {
			case <-l.exited:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		select {
		case <-l.exited:
			b.mu.Lock()
			b.dropLocked(l)
			b.mu.Unlock()
		default:
			return l, nil
		}
	}
	l, err := b.launch(ctx)
	if err != nil {
		b.cfg.Logf("[browser] %v", err)
		return nil, err
	}
	b.mu.Lock()
	b.live = l
	b.mu.Unlock()
	return l, nil
}

func (b *Browser) launch(ctx context.Context) (*live, error) {
	if !supported {
		return nil, errf("Alma's server has no browser of its own on Windows. Connect the Alma desktop app for one.")
	}
	env := b.cfg.Env
	bin := findBrowser(env)
	if bin == "" {
		if p := strings.TrimSpace(env(EnvPath)); p != "" {
			return nil, errf("%s names %s, which is not a program that can run.", EnvPath, p)
		}
		return nil, errf("This Alma server found no Chrome or Chromium to run. %s", installHint)
	}
	profile := filepath.Join(b.cfg.Dir, profileDir)
	if isSnap(bin) {
		// A snap sees no hidden folder of the home directory.
		if home := env("HOME"); home != "" {
			profile = filepath.Join(home, "snap", "chromium", "common", "alma-"+profileDir)
		}
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, errf("Alma can't make the browser's profile folder: %v", err)
	}
	_ = os.Chmod(profile, 0o700)
	if err := freeProfile(profile); err != nil {
		return nil, err
	}

	args := []string{
		"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check", "--disable-default-apps", "--disable-extensions",
		"--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-breakpad",
		"--disable-features=Translate,MediaRouter,OptimizationHints", "--metrics-recording-only",
		"--password-store=basic", "--mute-audio", "--hide-scrollbars", "--force-color-profile=srgb",
		fmt.Sprintf("--window-size=%d,%d", viewW, viewH),
	}
	if runtime.GOOS == "darwin" {
		args = append(args, "--use-mock-keychain")
	}
	container := inContainer(env)
	if container {
		args = append(args, "--disable-dev-shm-usage") // /dev/shm is 64 MB there
	}
	switch v := strings.TrimSpace(env(EnvNoSandbox)); {
	case v == "1" || strings.EqualFold(v, "true"), v == "" && container:
		args = append(args, "--no-sandbox")
	}
	l := &live{profile: profile, stderr: &tail{}, exited: make(chan struct{}), bySession: map[string]*page{}, byTarget: map[string]*page{}}
	if b.cfg.Proxy != nil {
		proxy, bypass := b.cfg.Proxy(ctx)
		if u, err := url.Parse(proxy); proxy != "" && err == nil && u.Host != "" {
			if _, has := u.User.Password(); has || u.User.Username() != "" {
				l.proxyUser = u.User
			}
			args = append(args, "--proxy-server="+u.Scheme+"://"+u.Host)
			if v := bypassList(bypass); v != "" {
				args = append(args, "--proxy-bypass-list="+v)
			}
		}
	}
	args = append(args, "about:blank")

	cmd, r, w, err := spawn(bin, args, childEnv(os.Environ()), profile, l.stderr)
	if err != nil {
		return nil, errf("The browser %s didn't start: %v", bin, err)
	}
	l.pid = cmd.Process.Pid
	l.c = newConn(r, w, func(e event) { b.on(l, e) })
	go b.reap(l, cmd)

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := l.c.call(ctx, "", "Browser.getVersion", nil)
	if err != nil {
		select {
		case <-l.exited:
		case <-time.After(2 * time.Second):
			killGroup(l.pid)
		}
		return nil, startError(bin, err, l.stderr.String())
	}
	var v struct{ Product, UserAgent string }
	_ = json.Unmarshal(raw, &v)
	// Pages meant for people turn "HeadlessChrome" away; it is Chrome.
	l.ua = strings.Replace(v.UserAgent, "HeadlessChrome", "Chrome", 1)
	l.loadSessionCookies(ctx)
	_, _ = l.c.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"})
	if _, err := l.c.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}); err != nil {
		killGroup(l.pid)
		return nil, errf("The browser %s didn't start: %v", bin, err)
	}
	b.cfg.Logf("[browser] %s runs (%s)", v.Product, bin)
	return l, nil
}

func (b *Browser) reap(l *live, cmd *exec.Cmd) {
	err := cmd.Wait()
	close(l.exited)
	l.c.fail(errGone)
	b.mu.Lock()
	mine := b.live == l
	b.dropLocked(l)
	b.mu.Unlock()
	killGroup(l.pid)
	if mine {
		b.cfg.Logf("[browser] ended by itself: %v", err)
	}
}

// startError says why a browser that was started isn't there.
func startError(bin string, err error, stderr string) error {
	switch {
	case strings.Contains(stderr, "Running as root without --no-sandbox"):
		return errf("The browser doesn't run as root. Run Alma's server as another user, or set %s=1 to run the browser without its own sandbox, which weakens the protection against hostile pages.", EnvNoSandbox)
	case strings.Contains(stderr, "No usable sandbox"), strings.Contains(stderr, "setuid sandbox"), strings.Contains(stderr, "zygote_host_impl_linux"):
		return errf("The browser can't set up its sandbox on this system (often AppArmor's rule against unprivileged user namespaces). Google Chrome's own package brings a rule that allows it; or set %s=1 to run without the sandbox, which weakens the protection against hostile pages.", EnvNoSandbox)
	case strings.Contains(stderr, "error while loading shared libraries"):
		return errf("The browser %s lacks a system library: %s. `npx playwright install-deps chromium` installs them.", bin, lastLine(stderr))
	}
	if line := lastLine(stderr); line != "" {
		return errf("The browser %s didn't start: %s", bin, line)
	}
	return errf("The browser %s didn't start: %v", bin, err)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300]) + "…"
	}
	return line
}

// tail keeps the end of what the browser says on stderr.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - 8<<10; n > 0 {
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// childEnv is what the browser needs of the server's environment. Keys and
// tokens an owner keeps there are none of its business.
func childEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch n := strings.ToUpper(name); {
		case n == "HOME", n == "PATH", n == "LANG", n == "LANGUAGE", n == "TZ", n == "USER", n == "LOGNAME", n == "SHELL",
			n == "TMPDIR", n == "TMP", n == "TEMP", n == "DISPLAY", n == "WAYLAND_DISPLAY", n == "LD_LIBRARY_PATH",
			n == "HTTP_PROXY", n == "HTTPS_PROXY", n == "ALL_PROXY", n == "NO_PROXY",
			strings.HasPrefix(n, "LC_"), strings.HasPrefix(n, "XDG_"), strings.HasPrefix(n, "FONTCONFIG_"), strings.HasPrefix(n, "SSL_CERT_"), strings.HasPrefix(n, "SNAP"):
			out = append(out, kv)
		}
	}
	// No desktop bus. On a Linux desktop the browser asks the keyring for
	// its cookie key there, whatever --password-store says, and until
	// somebody unlocks it on the screen no page loads at all.
	return append(out, "DBUS_SESSION_BUS_ADDRESS=disabled:")
}

// bypassList is a NO_PROXY list in the browser's words.
func bypassList(noProxy string) string {
	var out []string
	for _, h := range strings.Split(noProxy, ",") {
		h = strings.TrimSpace(h)
		if strings.HasPrefix(h, ".") {
			h = "*" + h
		}
		if h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, ";")
}

// freeProfile clears the lock an earlier run left. A container that was
// made anew has another host name, and the browser would refuse its own
// profile as "in use on another computer".
func freeProfile(profile string) error {
	lock := filepath.Join(profile, "SingletonLock")
	to, err := os.Readlink(lock)
	if err != nil {
		return nil
	}
	i := strings.LastIndexByte(to, '-')
	pid, _ := strconv.Atoi(to[i+1:])
	host, _ := os.Hostname()
	if i >= 0 && to[:i] == host {
		// The last server's browser ends with its pipe; give it a moment.
		for n := 0; usesProfile(pid, profile); n++ {
			if n == 25 {
				return errf("Another browser (process %d) uses Alma's browser profile %s. Is a second Alma server running on the same data folder?", pid, profile)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		_ = os.Remove(filepath.Join(profile, name))
	}
	return nil
}

// usesProfile: the process runs, and is a browser on this profile (a
// number is soon given to another program).
func usesProfile(pid int, profile string) bool {
	if !alive(pid) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		if b, err = exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output(); err != nil {
			return false
		}
	}
	return strings.Contains(string(b), profile)
}

// Cookies a site wants forgotten when the browser closes are what many
// sign-ins hang on, and this browser closes whenever nobody needs it. They
// are kept next to the browser's own cookies, for the owner's eyes only.
func (l *live) saveSessionCookies() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := l.c.call(ctx, "", "Storage.getCookies", nil)
	if err != nil {
		return
	}
	var got struct{ Cookies []map[string]any }
	if json.Unmarshal(raw, &got) != nil {
		return
	}
	keep := []map[string]any{}
	for _, c := range got.Cookies {
		if c["session"] != true {
			continue
		}
		k := map[string]any{}
		for _, f := range []string{"name", "value", "domain", "path", "secure", "httpOnly", "sameSite", "priority", "sourceScheme", "sourcePort", "partitionKey"} {
			if v, ok := c[f]; ok {
				k[f] = v
			}
		}
		keep = append(keep, k)
	}
	b, err := json.Marshal(keep)
	if err != nil {
		return
	}
	f, err := os.CreateTemp(l.profile, sessionFile+".*") // 0600
	if err != nil {
		return
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(l.profile, sessionFile))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
}

func (l *live) loadSessionCookies(ctx context.Context) {
	b, err := os.ReadFile(filepath.Join(l.profile, sessionFile))
	if err != nil {
		return
	}
	var cookies []map[string]any
	if json.Unmarshal(b, &cookies) != nil || len(cookies) == 0 {
		return
	}
	if _, err := l.c.call(ctx, "", "Storage.setCookies", map[string]any{"cookies": cookies}); err != nil {
		// One the browser no longer takes must not cost the others.
		for _, c := range cookies {
			_, _ = l.c.call(ctx, "", "Storage.setCookies", map[string]any{"cookies": []any{c}})
		}
	}
}
