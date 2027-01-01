package herdr

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// core-setup.ts in Go: Herdr Core on this computer, whether it is
// installed, and installing and starting it, so the agents work without
// the user setting herdr up by hand.
//
// Herdr Core (`hc`) is the small daemon Herdr.app runs on; Alma reads it
// directly, so the app isn't needed. It installs with its own script into
// ~/.local/bin/herdr-core (Windows: %LOCALAPPDATA%\Programs\herdr-core),
// which checks the download's sha256 and, on macOS, its signature.
//
// Installing only happens when the user asks (a button). Starting happens
// on its own: once when Alma starts, and whenever coding work needs herdr.

const (
	InstallSH  = "https://releases.herdr.dev/core/install.sh"
	InstallPS1 = "https://releases.herdr.dev/core/install.ps1"
	// coreStartGrace: how long a started core counts as starting while its socket comes up.
	coreStartGrace = 15 * time.Second
	// coreBinaryTTL: how long a binary lookup is kept.
	coreBinaryTTL = 5 * time.Second
)

// coreReleases is CORE_RELEASES (tests point it at a local server).
var coreReleases = "https://releases.herdr.dev"

// SetupState is core-setup.ts HerdrSetupState, what the agents' sidebar
// shows when herdr isn't running. Phase: missing offers to install Herdr
// Core, stopped to start it; installing and starting are under way;
// unsupported means no Herdr Core build for this computer.
type SetupState struct {
	Phase string `json:"phase"`
	// Error is what went wrong with the last install or start.
	Error string `json:"error,omitempty"`
	// Code is what kind of failure Error is (InstallError.Code).
	Code string `json:"code,omitempty"`
	// Log is the failed run's output, for "Copy details" and a bug report.
	Log string `json:"log,omitempty"`
	// Step is where an install stands: download, install, start.
	Step string `json:"step,omitempty"`
	// Progress is 0..1 while the download's size is known.
	Progress *float64 `json:"progress,omitempty"`
}

// SetupRun is core-setup.ts Run: one command and its stdout, or an error
// carrying its last stderr line. noTerminal runs it in a session of its
// own: an interactive login shell (-ilc) from an Alma started in a
// terminal would otherwise try to take that terminal over, be stopped
// (SIGTTOU), and never exit.
type SetupRun func(ctx context.Context, file string, args []string, timeout time.Duration, env []string, noTerminal bool) (string, error)

// CoreSetupOptions is core-setup.ts CoreSetupOptions. GOOS is a Go GOOS,
// Arch a Node arch (x64, arm64).
type CoreSetupOptions struct {
	GOOS      string
	Arch      string
	Home      string
	Env       []string
	Exists    func(file string) bool
	Run       SetupRun
	Installer Installer
	// OnChange asks for the state to be sent again.
	OnChange func()
	// Now and AfterFunc are the clock (tests swap them).
	Now       func() time.Time
	AfterFunc func(d time.Duration, f func()) (stop func())
}

// CoreTarget is core-setup.ts coreTarget: Herdr Core's release target for
// this computer (its install scripts' names).
func CoreTarget(goos, arch string) (string, bool) {
	if !CoreSupported(goos, arch) {
		return "", false
	}
	name := "linux"
	switch goos {
	case "darwin":
		name = "macos"
	case "windows":
		name = "windows"
	}
	if arch == "arm64" {
		return name + "-aarch64", true
	}
	return name + "-x86_64", true
}

// CoreSupported is core-setup.ts coreSupported: whether Herdr Core has a
// build for this computer.
func CoreSupported(goos, arch string) bool {
	switch goos {
	case "windows":
		return arch == "x64"
	case "darwin", "linux":
		return arch == "x64" || arch == "arm64"
	}
	return false
}

// coreDownloadSize is core-setup.ts coreDownloadSize.
func coreDownloadSize(ctx context.Context, goos, arch string) (int64, bool) {
	target, ok := CoreTarget(goos, arch)
	if !ok {
		return 0, false
	}
	m, _ := FetchJSON(ctx, coreReleases+"/core/latest.json", 0).(map[string]any)
	targets, _ := m["targets"].(map[string]any)
	t, _ := targets[target].(map[string]any)
	u, _ := t["url"].(string)
	if !strings.HasPrefix(u, "https://") {
		return 0, false
	}
	return ContentLength(ctx, u, 0)
}

func winIsAbs(p string) bool {
	if strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		(p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z')
}

// winNormalize is path.win32.normalize for absolute paths.
func winNormalize(p string) string {
	p = strings.ReplaceAll(p, "/", `\`)
	root := ""
	switch {
	case strings.HasPrefix(p, `\\`):
		parts := strings.SplitN(p[2:], `\`, 3)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			root = `\\` + parts[0] + `\` + parts[1] + `\`
			p = ""
			if len(parts) == 3 {
				p = parts[2]
			}
		} else {
			root = `\`
			p = p[1:]
		}
	case len(p) >= 2 && p[1] == ':':
		root = p[:2]
		p = p[2:]
		if strings.HasPrefix(p, `\`) {
			root += `\`
		}
	case strings.HasPrefix(p, `\`):
		root = `\`
	}
	var out []string
	for _, s := range strings.Split(p, `\`) {
		switch s {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, s)
		}
	}
	return root + strings.Join(out, `\`)
}

// winDir is path.win32.dirname.
func winDir(p string) string {
	i := strings.LastIndexAny(p, `\/`)
	if i < 0 {
		return "."
	}
	d := p[:i]
	if d == "" || len(d) == 2 && d[1] == ':' {
		return p[:i+1]
	}
	return d
}

// CoreEnv is core-setup.ts coreEnv: Alma's environment for Herdr Core,
// without the folders of Alma's own install on PATH. The core hands its
// environment to every terminal it opens, and the native app puts its
// runtime first on the server's PATH: an agent run through npm (Codex, pi,
// Gemini) then ran on Alma's node, and on Windows an update stops every
// program running from Alma's folder, so each Alma update killed those
// agents in every Herdr terminal (Discord: sukkk).
//
// Nor has it the AppImage's own variables: they are about Alma's file, a
// program started in a terminal took them for its own, and zsh runs every
// command under the name in ARGV0.
func CoreEnv(env []string, goos, execPath string) []string {
	if goos == "linux" && lookup(env, "APPIMAGE") != "" {
		env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return k == "APPIMAGE" || k == "APPDIR" || k == "ARGV0" || k == "OWD"
		})
	}
	win := goos == "windows"
	isAbs, dir, sep, psep := path.IsAbs, path.Dir, ":", "/"
	normalize := path.Clean
	if win {
		isAbs, dir, sep, psep, normalize = winIsAbs, winDir, ";", `\`, winNormalize
	}
	var own []string
	if a := lookup(env, "ALMA_APP_PATH"); a != "" && isAbs(a) {
		own = append(own, a)
	}
	if lookup(env, "ALMA_NATIVE_BUNDLE") == "1" && isAbs(execPath) {
		own = append(own, dir(execPath))
	}
	if len(own) == 0 {
		return env
	}
	norm := func(d string) string {
		n := strings.TrimRight(normalize(d), `\/`)
		if win {
			return strings.ToLower(n)
		}
		return n
	}
	var roots []string
	for _, o := range own {
		roots = append(roots, norm(o))
	}
	inside := func(d string) bool {
		if !isAbs(d) {
			return false
		}
		n := norm(d)
		for _, r := range roots {
			if n == r || strings.HasPrefix(n, r+psep) {
				return true
			}
		}
		return false
	}
	out := make([]string, len(env))
	for i, kv := range env {
		out[i] = kv
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.ToUpper(k) != "PATH" {
			continue
		}
		var keep []string
		for _, d := range strings.Split(v, sep) {
			if !inside(d) {
				keep = append(keep, d)
			}
		}
		out[i] = k + "=" + strings.Join(keep, sep)
	}
	return out
}

type setupCall struct {
	done chan struct{}
	ok   bool
}

// CoreSetup is core-setup.ts HerdrCoreSetup.
type CoreSetup struct {
	goos, arch, home string
	env              []string
	exists           func(string) bool
	run              SetupRun
	installer        Installer
	onChange         func()
	now              func() time.Time
	afterFunc        func(time.Duration, func()) func()

	mu        sync.Mutex
	busy      string // installing, starting or ""
	err       string
	errCode   string
	errLog    string
	step      string
	progress  *float64
	pending   *setupCall
	repairing *setupCall
	binAt     time.Time
	binFile   string
	binCached bool
	// startedAt: when the core last started; until herdr answers, it is still starting.
	startedAt time.Time
	graceStop func()
}

// NewCoreSetup is new HerdrCoreSetup(opts).
func NewCoreSetup(o CoreSetupOptions) *CoreSetup {
	s := &CoreSetup{goos: o.GOOS, arch: o.Arch, home: o.Home, env: o.Env, exists: o.Exists, run: o.Run,
		installer: o.Installer, onChange: o.OnChange, now: o.Now, afterFunc: o.AfterFunc}
	if s.goos == "" {
		s.goos = runtime.GOOS
	}
	if s.arch == "" {
		s.arch = nodeArch(runtime.GOARCH)
	}
	if s.home == "" {
		s.home, _ = os.UserHomeDir()
	}
	if s.env == nil {
		exe, _ := os.Executable()
		s.env = CoreEnv(os.Environ(), s.goos, exe)
	}
	if s.exists == nil {
		s.exists = func(f string) bool { _, err := os.Stat(f); return err == nil }
	}
	if s.run == nil {
		s.run = func(ctx context.Context, file string, args []string, timeout time.Duration, env []string, noTerminal bool) (string, error) {
			return runOutput(ctx, file, args, env, noTerminal, timeout)
		}
	}
	if s.installer == nil {
		s.installer = RunInstaller
	}
	if s.onChange == nil {
		s.onChange = func() {}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.afterFunc == nil {
		s.afterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	return s
}

func (s *CoreSetup) getenv(k string) string { return lookup(s.env, k) }

// binaryLocked is binary() with s.mu held.
func (s *CoreSetup) binaryLocked() string {
	now := s.now()
	if s.binCached && now.Sub(s.binAt) < coreBinaryTTL {
		return s.binFile
	}
	file := ""
	for _, f := range coreBinaryCandidates(s.getenv, s.home, s.goos) {
		if s.exists(f) {
			file = f
			break
		}
	}
	s.binAt, s.binFile, s.binCached = now, file, true
	return file
}

// Binary is Herdr Core's binary, or "" when it isn't installed. Looked up again after a while.
func (s *CoreSetup) Binary() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.binaryLocked()
}

// State is HerdrCoreSetup.state().
func (s *CoreSetup) State() SetupState {
	s.mu.Lock()
	defer s.mu.Unlock()
	starting := s.busy == "" && s.err == "" && !s.startedAt.IsZero() && s.now().Sub(s.startedAt) < coreStartGrace
	phase := s.busy
	switch {
	case phase != "":
	case starting:
		phase = "starting"
	case s.binaryLocked() != "":
		phase = "stopped"
	case CoreSupported(s.goos, s.arch):
		phase = "missing"
	default:
		phase = "unsupported"
	}
	if s.err != "" && s.busy == "" {
		return SetupState{Phase: phase, Error: s.err, Code: s.errCode, Log: s.errLog}
	}
	if s.busy != "" && s.step != "" {
		out := SetupState{Phase: phase, Step: s.step}
		if s.progress != nil {
			p := jsRound(*s.progress*1000) / 1000
			out.Progress = &p
		}
		return out
	}
	return SetupState{Phase: phase}
}

// Install installs Herdr Core with its own script, then starts it.
func (s *CoreSetup) Install() bool {
	s.mu.Lock()
	if p := s.pending; p != nil {
		s.mu.Unlock()
		<-p.done
		return p.ok
	}
	if !CoreSupported(s.goos, s.arch) {
		s.err = fmt.Sprintf("Herdr Core has no build for %s %s", nodePlatform(s.goos), s.arch)
		s.mu.Unlock()
		s.onChange()
		return false
	}
	return s.trackLocked("installing", func(ctx context.Context) error {
		s.mu.Lock()
		s.step, s.progress = "download", nil
		s.mu.Unlock()
		spec := InstallerSpec{Name: "Herdr Core", Script: InstallSH, Shell: "sh", Env: s.env, Timeout: 5 * time.Minute,
			Size: func(ctx context.Context) (int64, bool) { return coreDownloadSize(ctx, s.goos, s.arch) }}
		if s.goos == "windows" {
			spec.Script, spec.Shell = InstallPS1, "ps1"
		}
		if _, err := s.installer(ctx, spec, func(p InstallerProgress) {
			var progress *float64
			if p.Progress != nil {
				v := jsRound(*p.Progress*100) / 100
				progress = &v
			}
			s.mu.Lock()
			if s.step == p.Step && (s.progress == nil) == (progress == nil) && (progress == nil || *s.progress == *progress) {
				s.mu.Unlock()
				return
			}
			s.step, s.progress = p.Step, progress
			s.mu.Unlock()
			s.onChange()
		}); err != nil {
			return err
		}
		s.mu.Lock()
		s.binCached = false
		bin := s.binaryLocked()
		if bin == "" {
			s.mu.Unlock()
			return &InstallError{Message: "the installer finished, but herdr-core is not where it said", Code: "failed"}
		}
		// The install scripts don't start the core.
		s.busy, s.step, s.progress = "starting", "start", nil
		s.mu.Unlock()
		s.onChange()
		return s.startWith(ctx, bin, "start")
	})
}

// Start starts Herdr Core when it is installed; false when it isn't or didn't start.
func (s *CoreSetup) Start() bool {
	s.mu.Lock()
	if p := s.pending; p != nil {
		s.mu.Unlock()
		<-p.done
		return p.ok
	}
	bin := s.binaryLocked()
	if bin == "" {
		s.mu.Unlock()
		return false
	}
	return s.trackLocked("starting", func(ctx context.Context) error { return s.startWith(ctx, bin, "start") })
}

var bareUIDRe = lazyre.New(`^\d+$`)

func bareUID(out string) bool { return bareUIDRe.MatchString(strings.TrimSpace(out)) }

// WaitPending blocks until any in-flight install, start or session repair
// finishes. Returns immediately when nothing is running.
func (s *CoreSetup) WaitPending() {
	for {
		s.mu.Lock()
		wait := s.repairing
		if wait == nil {
			wait = s.pending
		}
		s.mu.Unlock()
		if wait == nil {
			return
		}
		<-wait.done
	}
}

// RepairLostSession is HerdrCoreSetup.repairLostSession. macOS: restarts
// a running core whose launchd session is broken or non-GUI; true when it
// did. Two cases:
//  1. The core outlived its login session after logout/login, keeping a
//     dead bootstrap port: `id -un` prints the bare uid, and ssh stops
//     with "No user exists for uid 501".
//  2. The core was started in a non-GUI session such as Background (e.g.
//     by an incoming SSH `herdr-core connect` after boot before Alma
//     opened): `id -un` still works, but macOS Keychain rejects secret
//     reads with errSecInteractionNotAllowed, so Claude Code reports
//     "Not logged in" while Terminal (Aqua) works.
//
// Alma's own session has to be healthy (and Aqua for the GUI check)
// first: a restart from a dead or headless session would only land back
// in it.
func (s *CoreSetup) RepairLostSession() bool {
	s.mu.Lock()
	if s.goos != "darwin" {
		s.mu.Unlock()
		return false
	}
	if r := s.repairing; r != nil {
		s.mu.Unlock()
		<-r.done
		return r.ok
	}
	if s.pending != nil {
		s.mu.Unlock()
		return false
	}
	bin := s.binaryLocked()
	if bin == "" {
		s.mu.Unlock()
		return false
	}
	call := &setupCall{done: make(chan struct{})}
	s.repairing = call
	s.mu.Unlock()

	ok := s.repairLostSession(bin)

	s.mu.Lock()
	call.ok = ok
	if s.repairing == call {
		s.repairing = nil
	}
	s.mu.Unlock()
	close(call.done)
	return ok
}

func (s *CoreSetup) repairLostSession(bin string) bool {
	ctx := context.Background()
	own, err := s.run(ctx, "/usr/bin/id", []string{"-un"}, 5*time.Second, s.env, false)
	if err != nil || strings.TrimSpace(own) == "" || bareUID(own) {
		return false
	}
	core, err := s.run(ctx, bin, []string{"exec", "/usr/bin/id -un"}, 10*time.Second, s.env, false)
	if err != nil {
		return false
	}
	reason := ""
	if bareUID(core) {
		reason = "Herdr Core outlived its login session (its programs cannot look the user up)"
	} else {
		ownMgr, err := s.run(ctx, "/bin/launchctl", []string{"managername"}, 5*time.Second, s.env, false)
		if err != nil || strings.TrimSpace(ownMgr) != "Aqua" {
			return false
		}
		coreMgr, err := s.run(ctx, bin, []string{"exec", "/bin/launchctl managername"}, 10*time.Second, s.env, false)
		mgr := strings.TrimSpace(coreMgr)
		if err != nil || mgr == "" || mgr == "Aqua" {
			return false
		}
		reason = fmt.Sprintf("Herdr Core is in a non-GUI launchd session (%s, not Aqua — macOS Keychain and Claude Code auth fail there)", mgr)
	}
	log.Printf("[herdr] %s; restarting it", reason)
	s.mu.Lock()
	if p := s.pending; p != nil {
		s.mu.Unlock()
		<-p.done
		return p.ok
	}
	return s.trackLocked("starting", func(ctx context.Context) error { return s.startWith(ctx, bin, "restart") })
}

// trackLocked is track(): called with s.mu held, it releases it.
func (s *CoreSetup) trackLocked(phase string, work func(context.Context) error) bool {
	s.busy = phase
	s.err, s.errCode, s.errLog = "", "", ""
	s.step = "download"
	if phase == "starting" {
		s.step = "start"
	}
	s.progress = nil
	call := &setupCall{done: make(chan struct{})}
	s.pending = call
	s.mu.Unlock()
	s.onChange()

	err := work(context.Background())

	s.mu.Lock()
	if err == nil {
		// Started: the socket takes a moment to answer.
		s.startedAt = s.now()
		if s.graceStop != nil {
			s.graceStop()
		}
		s.graceStop = s.afterFunc(coreStartGrace, s.onChange)
		call.ok = true
	} else {
		s.err = err.Error()
		var ie *InstallError
		if errors.As(err, &ie) {
			s.errCode, s.errLog = ie.Code, ie.Log
		} else if phase == "starting" {
			s.errCode = "failed"
		}
		what := "start"
		if phase == "installing" {
			what = "install"
		}
		log.Printf("[herdr] Herdr Core %s failed: %s", what, s.err)
	}
	s.busy, s.pending, s.step, s.progress = "", nil, "", nil
	s.mu.Unlock()
	s.onChange()
	close(call.done)
	return call.ok
}

// startWith is HerdrCoreSetup.startWith: `herdr-core server <verb>`, from
// the login shell on macOS and Linux: the core hands its environment to
// every terminal it opens, and Alma's own (opened from the Dock) has no
// PATH to the user's claude or codex.
func (s *CoreSetup) startWith(ctx context.Context, bin, verb string) error {
	return startCoreVerb(ctx, bin, s.env, s.goos, verb, func(ctx context.Context, file string, args []string, env []string, noTerminal bool) error {
		_, err := s.run(ctx, file, args, CoreStartTimeout, env, noTerminal)
		return err
	})
}
