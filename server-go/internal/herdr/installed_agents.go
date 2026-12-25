package herdr

// Which agents a new herdr tab can start on this computer
// (electron/herdr/installed-agents.ts): the kinds whose command a terminal
// here would find. The New Tab menus list only these, so pi, omp, Amp or
// Devin don't show for someone who never installed them (Discord:
// flyingcrp).
//
// herdr types the agent's command into the user's shell, so the shell's
// own PATH is the one that counts: a login + interactive shell answers
// `command -v` for each. The usual install folders are looked in directly
// as well, in case that shell is slow or prints its way past the timeout.
// Nothing found at all is "unknown" (nil), and the menus list every kind.

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

const (
	installedTTL       = time.Minute
	shellProbeTimeout  = 6 * time.Second
	wslProbeTimeout    = 10 * time.Second
	installedAgentMark = "@@alma-agent:"
)

// executable is accessSync(file, X_OK), F_OK on Windows.
func executable(file string, goos string) bool {
	st, err := os.Stat(file)
	if err != nil {
		return false
	}
	return goos == "windows" || st.Mode().Perm()&0o111 != 0
}

// AgentsOnPath is agentsOnPath: the kinds found in pathValue's folders
// (the augmented PATH) without a shell, and agy where its installer puts it.
func AgentsOnPath(pathValue, goos, agyPath string) map[string]bool {
	delim := ":"
	exts := []string{""}
	if goos == "windows" {
		delim = ";"
		exts = []string{".exe", ".cmd", ".bat", ".ps1", ""}
	}
	var dirs []string
	for _, d := range strings.Split(pathValue, delim) {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	found := map[string]bool{}
	for _, kind := range taskAgents {
	dirs:
		for _, d := range dirs {
			for _, e := range exts {
				if executable(filepath.Join(d, kind+e), goos) {
					found[kind] = true
					break dirs
				}
			}
		}
	}
	if !found["agy"] && agyPath != "" {
		if _, err := os.Stat(agyPath); err == nil {
			found["agy"] = true
		}
	}
	return found
}

// ParseShellProbe is parseShellProbe: the kinds in the `command -v` answer
// of ShellProbeScript or WslProbeScript.
func ParseShellProbe(stdout string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(stdout, "\n") {
		i := strings.Index(line, installedAgentMark)
		if i < 0 {
			continue
		}
		kind := jsonx.TrimJS(line[i+len(installedAgentMark):])
		for _, k := range taskAgents {
			if k == kind {
				found[kind] = true
			}
		}
	}
	return found
}

// ShellProbeScript is shellProbeScript().
func ShellProbeScript() string {
	return `for a in ` + strings.Join(taskAgents, " ") + `; do command -v "$a" >/dev/null 2>&1 && printf '` + installedAgentMark + `%s\n' "$a"; done; exit 0`
}

// WslProbeScript is wslProbeScript(): only commands the distro has itself.
// WSL puts Windows' PATH after its own, so npm's extensionless shims under
// /mnt/c would pass for Linux agents.
func WslProbeScript() string {
	return `for a in ` + strings.Join(taskAgents, " ") + `; do p=$(command -v "$a" 2>/dev/null) && case "$p" in /mnt/*) ;; *) printf '` + installedAgentMark + `%s\n' "$a" ;; esac; done; exit 0`
}

// WslProbeArgs is wslProbeArgs: wsl.exe's arguments, the probe in the
// distro user's own login shell.
func WslProbeArgs(distro string) []string {
	login := `s=$(getent passwd "$(id -un)" 2>/dev/null | cut -d: -f7); exec "${s:-${SHELL:-/bin/sh}}" -ilc "$0"`
	return []string{"-d", distro, "-e", "sh", "-c", login, WslProbeScript()}
}

var posixRoot = lazyre.New(`^/[^\\/]|^/$`)

// wslDistroOfWorkspace is wslDistroOfWorkspace: the WSL distro a
// workspace's folder is in, or "". Its panes report the Linux folder
// (/home/u/app), which toHost names the Windows way; a folder opened from
// Windows is already \\wsl.localhost\<distro>\….
func wslDistroOfWorkspace(snapshot any, workspaceID string, toHost func(string) string) string {
	s, ok := parseSnap(snapshot)
	if !ok {
		return ""
	}
	folder := ""
	for _, w := range listWorkspaces(s) {
		if w.id == workspaceID {
			folder = w.folder
			break
		}
	}
	if folder == "" {
		return ""
	}
	host := folder
	if posixRoot.MatchString(folder) {
		host = toHost(folder)
	}
	distro, _, _ := wslGuestFolder(host)
	return distro
}

// orderedKinds is HERDR_AGENT_KINDS.filter(k => found.has(k)), nil when
// none.
func orderedKinds(found map[string]bool) []string {
	var out []string
	for _, k := range taskAgents {
		if found[k] {
			out = append(out, k)
		}
	}
	return out
}

// InstalledAgentsOptions are what InstalledAgents looks with; nil fields
// are the real ones.
type InstalledAgentsOptions struct {
	GOOS string
	Home string
	// Getenv is process.env (SHELL, and the shell's environment through
	// Environ).
	Getenv  func(string) string
	Environ func() []string
	// OnPath is agentsOnPath() (nil: the augmented PATH and agy's folder).
	OnPath func() map[string]bool
	// Run runs a probe and answers its stdout, partial on a timeout (nil:
	// exec with windowsHide).
	Run func(ctx context.Context, name string, args []string, dir string, env []string) string
	Now func() time.Time
}

type installedRun struct {
	done  chan struct{}
	kinds []string
}

type wslRun struct {
	at time.Time
	installedRun
}

// InstalledAgents is installed-agents.ts' caches: the kinds here, kept a
// minute, and each WSL distro's.
type InstalledAgents struct {
	o       InstalledAgentsOptions
	mu      sync.Mutex
	at      time.Time
	cached  bool
	kinds   []string
	pending *installedRun
	wsl     map[string]*wslRun
}

// NewInstalledAgents fills o's nil fields with the real ones.
func NewInstalledAgents(o InstalledAgentsOptions) *InstalledAgents {
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Environ == nil {
		o.Environ = os.Environ
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OnPath == nil {
		host := acpsession.Host{GOOS: o.GOOS, Home: o.Home, Getenv: o.Getenv, Environ: o.Environ}
		o.OnPath = func() map[string]bool {
			_, p := host.AugmentedAcpPath()
			return AgentsOnPath(p, o.GOOS, host.DefaultAgyBinaryPath())
		}
	}
	if o.Run == nil {
		o.Run = runProbe
	}
	return &InstalledAgents{o: o, wsl: map[string]*wslRun{}}
}

func runProbe(ctx context.Context, name string, args []string, dir string, env []string) string {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = time.Second
	worktreeProcAttr(cmd)
	out, _ := cmd.Output()
	if len(out) > 1<<20 {
		out = out[:1<<20]
	}
	return string(out)
}

// inShell is agentsInShell: `command -v` in a login + interactive shell.
func (a *InstalledAgents) inShell() map[string]bool {
	if a.o.GOOS == "windows" {
		return map[string]bool{}
	}
	shell := a.o.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
		if a.o.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	env := append(withoutEnv(a.o.Environ(), "TERM"), "TERM=dumb")
	ctx, cancel := context.WithTimeout(context.Background(), shellProbeTimeout)
	defer cancel()
	return ParseShellProbe(a.o.Run(ctx, shell, []string{"-ilc", ShellProbeScript()}, a.o.Home, env))
}

func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// Kinds is installedAgentKinds(): the kinds installed here, in menu order;
// nil when none could be found. Callers that come while it looks share the
// one look.
func (a *InstalledAgents) Kinds() []string {
	a.mu.Lock()
	if a.cached && a.o.Now().Sub(a.at) < installedTTL {
		k := a.kinds
		a.mu.Unlock()
		return k
	}
	if run := a.pending; run != nil {
		a.mu.Unlock()
		<-run.done
		return run.kinds
	}
	run := &installedRun{done: make(chan struct{})}
	a.pending = run
	a.mu.Unlock()
	found := a.inShell()
	for k := range a.o.OnPath() {
		found[k] = true
	}
	run.kinds = orderedKinds(found)
	a.mu.Lock()
	if a.pending == run {
		a.cached, a.at, a.kinds, a.pending = true, a.o.Now(), run.kinds, nil
	}
	a.mu.Unlock()
	close(run.done)
	return run.kinds
}

// Forget is forgetInstalledAgents: the next look sees an agent installed
// just now.
func (a *InstalledAgents) Forget() {
	a.mu.Lock()
	a.cached, a.kinds, a.pending = false, nil, nil
	a.mu.Unlock()
}

// InWsl is installedAgentKindsInWsl: on Windows, the kinds a tab in WSL
// distro can start. A tab in a folder inside WSL is a Linux shell there,
// so its agents are the distro's, not Windows' (Discord: jym). nil when
// the distro won't answer.
func (a *InstalledAgents) InWsl(distro string) []string {
	if !wslDistroName.MatchString(distro) {
		return nil
	}
	now := a.o.Now()
	a.mu.Lock()
	if seen := a.wsl[distro]; seen != nil && now.Sub(seen.at) < installedTTL {
		a.mu.Unlock()
		<-seen.done
		return seen.kinds
	}
	run := &wslRun{at: now, installedRun: installedRun{done: make(chan struct{})}}
	a.wsl[distro] = run
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), wslProbeTimeout)
	defer cancel()
	run.kinds = orderedKinds(ParseShellProbe(a.o.Run(ctx, "wsl.exe", WslProbeArgs(distro), "", nil)))
	close(run.done)
	return run.kinds
}

// installedAgentsRoute is GET /api/herdr/agents: the agents a new tab can
// start here, for the New Tab menus; null when it can't tell. With
// ?workspace=, a workspace inside WSL lists the distro's agents; with
// ?folder= (a board's place), a folder inside WSL does.
func (s *Service) installedAgentsRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rt := s.Runtime
	if rt == nil || rt.Installed == nil {
		return httpx.ErrDefer
	}
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	distro := ""
	if rt.Installed.o.GOOS == "windows" {
		if ws := q["workspace"]; ws != "" {
			distro = wslDistroOfWorkspace(rt.snapshot(), ws, workspaces.WslFolderHere)
		} else if folder := q["folder"]; folder != "" {
			distro, _, _ = wslGuestFolder(folder)
		}
	}
	if distro != "" {
		if in := rt.Installed.InWsl(distro); in != nil {
			httpx.JSON(w, r, http.StatusOK, obj("installed", stringsAny(in), "wsl", distro))
			return nil
		}
	}
	var installed any
	if k := rt.Installed.Kinds(); k != nil {
		installed = stringsAny(k)
		if s.DataDir != "" {
			s.WarmAgentModels(k)
		}
	}
	out := obj("installed", installed)
	if rt.AgentSetup != nil {
		out.Set("installable", stringsAny(rt.AgentSetup.Installable()))
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
