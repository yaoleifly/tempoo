package server

// G148: the agents a first setup installs beside Herdr Core, with herdr on
// Go (index.ts: agentSetup, new HerdrAgentSetup). Node made one where it
// made Herdr Core's setup; the runtime has a setup where Herdr Core can be.

import (
	"context"
	"os"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/winpath"
)

// herdrAgentInstaller runs the vendors' installers (nil: the real one;
// tests give a fake).
var herdrAgentInstaller herdr.Installer

// herdrAgentSetup gives rt its agent setup: installs run with Herdr Core's
// environment, and the New Tab menus look again once one is installed.
func (s *Server) herdrAgentSetup(rt *herdr.Runtime) {
	if rt.Setup == nil || rt.AgentSetup != nil {
		return
	}
	exe, _ := os.Executable()
	rt.AgentSetup = herdr.NewAgentSetup(herdr.AgentSetupOptions{
		Home:      s.nodeHome(),
		Env:       herdr.CoreEnv(os.Environ(), runtime.GOOS, exe),
		Installer: herdrAgentInstaller,
		Installed: func(context.Context) []string {
			rt.Installed.Forget()
			return rt.Installed.Kinds()
		},
		OnInstalled: func(string) { rt.Installed.Forget() },
		OnChange:    rt.Hub.Announce,
	})
	host := acpsession.Host{GOOS: runtime.GOOS, Home: s.nodeHome(), Getenv: os.Getenv, Environ: os.Environ, FreshPath: winpath.Now}
	env := herdr.LoginEnv(runtime.GOOS, s.nodeHome(), func() []string {
		return herdr.CoreEnv(os.Environ(), runtime.GOOS, exe)
	}, func() string { _, p := host.AugmentedAcpPath(); return p }, 5*time.Minute)
	herdr.SetAgentLoginEnv(env)
	rt.AgentUpdates = herdr.NewAgentUpdates(herdr.AgentUpdatesOptions{
		GOOS: runtime.GOOS, Arch: runtime.GOARCH,
		Installed: rt.Installed.Kinds,
		Forget:    rt.Installed.Forget,
		Env:       env,
		AgyPath:   host.DefaultAgyBinaryPath(),
		Setup:     rt.AgentSetup,
	})
}

// herdrInstallProxy sends Herdr Core's and the agents' installers through
// Settings → Network's proxy, else the environment's, else the system's
// (Discord: JoeyBase: Codex's installer timed out on chatgpt.com while
// chat, through the system proxy, worked).
func (s *Server) herdrInstallProxy() {
	herdr.InstallProxy = func(ctx context.Context, target string) string {
		return providers.InstallProxyURL(ctx, s.DB(), target, s.systemProxy)
	}
}
