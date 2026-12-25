package herdr

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// agent-setup.ts in Go: coding agents installed for the user, each with
// its vendor's own installer (RunInstaller), so someone who has never used
// a terminal gets Claude Code or Codex in a herdr tab with one click, or
// none at all when they first open the agents (HerdrService.onboard).
//
// Only agents with a standalone installer are offered: one that needs
// Node.js and npm first would leave a beginner stuck at step one.

// AgentRecipe is agent-setup.ts AgentRecipe.
type AgentRecipe struct {
	Kind string
	Name string
	// SHURL and SHShell: macOS and Linux, the installer and the shell it is written for.
	SHURL   string
	SHShell string
	// PS1 is the Windows PowerShell installer.
	PS1 string
	// Watch: folders the download lands in (besides the temp folder), under home.
	Watch func(home string) []string
	// Size is the download's size, when the release says.
	Size func(ctx context.Context, goos, arch string) (int64, bool)
}

// claudeReleases is CLAUDE_RELEASES (tests point it at a local server).
var claudeReleases = "https://downloads.claude.ai/claude-code-releases"

var claudeVersionRe = lazyre.New(`^\d+\.\d+\.\d+`)

// claudeSize is agent-setup.ts claudeSize: Claude Code's binary size for
// this computer, from its release manifest.
func claudeSize(ctx context.Context, goos, arch string) (int64, bool) {
	if goos != "darwin" && goos != "linux" {
		return 0, false
	}
	text, err := fetchText(ctx, claudeReleases+"/latest", installSizeTimeout)
	version := ""
	if err == nil {
		version = strings.TrimSpace(text)
	}
	if !claudeVersionRe.MatchString(version) {
		return 0, false
	}
	m, _ := FetchJSON(ctx, claudeReleases+"/"+version+"/manifest.json", 0).(map[string]any)
	platforms, _ := m["platforms"].(map[string]any)
	a := "x64"
	if arch == "arm64" {
		a = "arm64"
	}
	p, _ := platforms[goos+"-"+a].(map[string]any)
	size, ok := p["size"].(float64)
	if !ok || !(size > 0) {
		return 0, false
	}
	return int64(size), true
}

// AgentRecipes is AGENT_RECIPES: the agents Alma can install, in the order
// they are offered (desktop-native herdr.AgentKinds).
var AgentRecipes = []AgentRecipe{
	{
		Kind: "claude", Name: "Claude Code",
		SHURL: "https://claude.ai/install.sh", SHShell: "bash",
		PS1:   "https://claude.ai/install.ps1",
		Watch: func(home string) []string { return []string{filepath.Join(home, ".claude", "downloads")} },
		Size:  claudeSize,
	},
	{
		Kind: "codex", Name: "Codex",
		SHURL: "https://chatgpt.com/codex/install.sh", SHShell: "sh",
		PS1: "https://chatgpt.com/codex/install.ps1",
	},
	{Kind: "opencode", Name: "OpenCode", SHURL: "https://opencode.ai/install", SHShell: "bash"},
	{Kind: "amp", Name: "Amp", SHURL: "https://ampcode.com/install.sh", SHShell: "bash"},
	{Kind: "agy", Name: "Antigravity", SHURL: "https://antigravity.google/cli/install.sh", SHShell: "bash"},
}

// DefaultAgent is the agent a first setup installs when the computer has none.
const DefaultAgent = "claude"

// InstallableKinds is installableKinds: the kinds Alma can install on this computer.
func InstallableKinds(goos string) []string {
	out := []string{}
	for _, r := range AgentRecipes {
		if goos == "windows" && r.PS1 != "" || goos != "windows" && r.SHURL != "" {
			out = append(out, r.Kind)
		}
	}
	return out
}

// AgentInstallState is agent-setup.ts AgentInstallState: one agent's
// install as the apps show it: queued (part of a setup, its turn hasn't
// come), installing (step and progress as for Herdr Core), installed, or
// failed with a message, a code and the run's output.
type AgentInstallState struct {
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Phase    string   `json:"phase"`
	Step     string   `json:"step,omitempty"`
	Progress *float64 `json:"progress,omitempty"`
	Error    string   `json:"error,omitempty"`
	Code     string   `json:"code,omitempty"`
	Log      string   `json:"log,omitempty"`
}

// AgentSetupOptions is agent-setup.ts AgentSetupOptions.
type AgentSetupOptions struct {
	GOOS      string
	Arch      string
	Home      string
	Env       []string
	Installer Installer
	// Installed: the kinds a terminal here finds now (installed-agents.ts),
	// read fresh; nil when it couldn't tell (an empty, non-nil list is "none").
	Installed func(ctx context.Context) []string
	// OnInstalled: an agent was installed, the New Tab menus should list it.
	OnInstalled func(kind string)
	OnChange    func()
}

// AgentSetup is agent-setup.ts HerdrAgentSetup.
type AgentSetup struct {
	goos, arch, home string
	env              []string
	installer        Installer
	installed        func(context.Context) []string
	onInstalled      func(string)
	onChange         func()

	mu      sync.Mutex
	jobs    []*AgentInstallState // in the order asked for
	running map[string]*setupCall
}

// NewAgentSetup is new HerdrAgentSetup(opts).
func NewAgentSetup(o AgentSetupOptions) *AgentSetup {
	s := &AgentSetup{goos: o.GOOS, arch: o.Arch, home: o.Home, env: o.Env, installer: o.Installer,
		installed: o.Installed, onInstalled: o.OnInstalled, onChange: o.OnChange, running: map[string]*setupCall{}}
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
		s.env = os.Environ()
	}
	if s.installer == nil {
		s.installer = RunInstaller
	}
	if s.installed == nil {
		s.installed = func(context.Context) []string { return nil }
	}
	if s.onInstalled == nil {
		s.onInstalled = func(string) {}
	}
	if s.onChange == nil {
		s.onChange = func() {}
	}
	return s
}

// Recipe is the recipe for kind on this computer, or nil.
func (s *AgentSetup) Recipe(kind string) *AgentRecipe {
	for i := range AgentRecipes {
		r := &AgentRecipes[i]
		if r.Kind != kind {
			continue
		}
		if s.goos == "windows" && r.PS1 != "" || s.goos != "windows" && r.SHURL != "" {
			return r
		}
		return nil
	}
	return nil
}

// Installable is the kinds Alma can install here.
func (s *AgentSetup) Installable() []string { return InstallableKinds(s.goos) }

// States is the installs of this run, in the order they were asked for.
func (s *AgentSetup) States() []AgentInstallState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AgentInstallState, 0, len(s.jobs))
	for _, j := range s.jobs {
		c := *j
		if j.Progress != nil {
			p := *j.Progress
			c.Progress = &p
		}
		out = append(out, c)
	}
	return out
}

// Busy is whether any install is waiting or under way.
func (s *AgentSetup) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.Phase == "queued" || j.Phase == "installing" {
			return true
		}
	}
	return false
}

func (s *AgentSetup) jobIndex(kind string) int {
	return slices.IndexFunc(s.jobs, func(j *AgentInstallState) bool { return j.Kind == kind })
}

// setJob is jobs.set: a new kind goes to the end, a known one keeps its place.
func (s *AgentSetup) setJob(j *AgentInstallState) {
	if i := s.jobIndex(j.Kind); i >= 0 {
		s.jobs[i] = j
		return
	}
	s.jobs = append(s.jobs, j)
}

func (s *AgentSetup) deleteJob(kind string) bool {
	if i := s.jobIndex(kind); i >= 0 {
		s.jobs = slices.Delete(s.jobs, i, i+1)
		return true
	}
	return false
}

// Queue puts kinds in the list as waiting their turn (a setup's agents,
// before Herdr Core is up).
func (s *AgentSetup) Queue(kinds []string) {
	changed := false
	s.mu.Lock()
	for _, kind := range kinds {
		r := s.Recipe(kind)
		if r == nil || s.running[kind] != nil {
			continue
		}
		s.setJob(&AgentInstallState{Kind: kind, Name: r.Name, Phase: "queued"})
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.onChange()
	}
}

// Dismiss takes a finished or failed install off the list.
func (s *AgentSetup) Dismiss(kind string) {
	s.mu.Lock()
	i := s.jobIndex(kind)
	changed := i >= 0 && s.jobs[i].Phase != "installing" && s.deleteJob(kind)
	s.mu.Unlock()
	if changed {
		s.onChange()
	}
}

// Unqueue drops queued installs (the setup before them failed).
func (s *AgentSetup) Unqueue() {
	s.mu.Lock()
	n := len(s.jobs)
	s.jobs = slices.DeleteFunc(s.jobs, func(j *AgentInstallState) bool { return j.Phase == "queued" })
	changed := len(s.jobs) != n
	s.mu.Unlock()
	if changed {
		s.onChange()
	}
}

// Install installs one agent; true once a terminal here can start it. A
// second call for a kind under way waits for the first. The error is an
// *InstallError (unsupported) for a kind Alma can't install here.
func (s *AgentSetup) Install(kind string) (bool, error) {
	s.mu.Lock()
	if p := s.running[kind]; p != nil {
		s.mu.Unlock()
		<-p.done
		return p.ok, nil
	}
	r := s.Recipe(kind)
	if r == nil {
		s.mu.Unlock()
		return false, &InstallError{Message: fmt.Sprintf("Alma can't install %q on this computer", kind), Code: "unsupported"}
	}
	job := &AgentInstallState{Kind: kind, Name: r.Name, Phase: "installing"}
	s.deleteJob(kind) // to the end: the order is the order asked
	s.setJob(job)
	call := &setupCall{done: make(chan struct{})}
	s.running[kind] = call
	s.mu.Unlock()
	s.onChange()

	call.ok = s.run(r, job)

	s.mu.Lock()
	delete(s.running, kind)
	s.mu.Unlock()
	s.onChange()
	close(call.done)
	return call.ok, nil
}

func (s *AgentSetup) setJobFields(job *AgentInstallState, f func(j *AgentInstallState)) {
	s.mu.Lock()
	f(job)
	s.mu.Unlock()
}

func (s *AgentSetup) run(r *AgentRecipe, job *AgentInstallState) bool {
	ctx := context.Background()
	installed := func(j *AgentInstallState) {
		j.Phase, j.Step, j.Progress = "installed", "", nil
	}
	err := func() error {
		// Already there (installed by hand, or a first look that timed out).
		if have := s.installed(ctx); slices.Contains(have, r.Kind) {
			s.setJobFields(job, installed)
			return nil
		}
		spec := InstallerSpec{Name: r.Name, Script: r.SHURL, Shell: r.SHShell, Env: s.env}
		if s.goos == "windows" {
			spec.Script, spec.Shell = r.PS1, "ps1"
		}
		if r.Watch != nil {
			spec.Watch = r.Watch(s.home)
		}
		if r.Size != nil {
			spec.Size = func(ctx context.Context) (int64, bool) { return r.Size(ctx, s.goos, s.arch) }
		}
		if _, err := s.installer(ctx, spec, func(p InstallerProgress) {
			// Whole percents: the bar moves no finer, and every change goes out on /ws/herdr.
			var progress *float64
			if p.Progress != nil {
				v := jsRound(*p.Progress*100) / 100
				progress = &v
			}
			s.mu.Lock()
			if job.Step == p.Step && (job.Progress == nil) == (progress == nil) && (progress == nil || *job.Progress == *progress) {
				s.mu.Unlock()
				return
			}
			job.Step, job.Progress = p.Step, progress
			s.mu.Unlock()
			s.onChange()
		}); err != nil {
			return err
		}
		if now := s.installed(ctx); now != nil && !slices.Contains(now, r.Kind) {
			return &InstallError{Message: r.Name + " was installed, but a terminal on this computer can't find it yet", Code: "failed"}
		}
		s.setJobFields(job, installed)
		s.onInstalled(r.Kind)
		return nil
	}()
	if err == nil {
		return true
	}
	var e *InstallError
	if !errors.As(err, &e) {
		e = &InstallError{Message: err.Error(), Code: "failed"}
	}
	s.setJobFields(job, func(j *AgentInstallState) {
		j.Phase, j.Step, j.Progress = "failed", "", nil
		j.Error, j.Code, j.Log = e.Message, e.Code, e.Log
	})
	log.Printf("[herdr] installing %s failed (%s): %s", r.Name, e.Code, e.Message)
	return false
}
