package herdr

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func binDir(t *testing.T, mode os.FileMode, names ...string) string {
	t.Helper()
	d := t.TempDir()
	for _, n := range names {
		p := filepath.Join(d, n)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, mode)
	}
	return d
}

func TestInstalledAgentsProbe(t *testing.T) {
	if runtime.GOOS != "windows" {
		a, b := binDir(t, 0o755, "claude", "codex"), binDir(t, 0o755, "amp", "devin", "grok")
		if got := orderedKinds(AgentsOnPath(a+":"+b, runtime.GOOS, "")); !reflect.DeepEqual(got, []string{"claude", "codex", "amp", "devin", "grok"}) {
			t.Fatal(got)
		}
		// A file that is not executable is not an install.
		if AgentsOnPath(binDir(t, 0o644, "pi"), runtime.GOOS, "")["pi"] {
			t.Fatal("pi without x")
		}
	}
	// OpenCode, also as the opencode.cmd npm leaves on Windows (Discord: treeMan).
	if !AgentsOnPath(binDir(t, 0o755, "opencode"), runtime.GOOS, "")["opencode"] || !AgentsOnPath(binDir(t, 0o644, "opencode.cmd"), "windows", "")["opencode"] {
		t.Fatal("opencode")
	}
	// agy where its installer puts it.
	agy := filepath.Join(binDir(t, 0o644, "agy"), "agy")
	if !AgentsOnPath("", runtime.GOOS, agy)["agy"] || AgentsOnPath("", runtime.GOOS, agy+"-none")["agy"] {
		t.Fatal("agy")
	}
	out := "Welcome to zsh\n@@alma-agent:claude\nnvm: using node 22\n@@alma-agent:omp\r\n@@alma-agent:rm -rf\n"
	if got := orderedKinds(ParseShellProbe(out)); !reflect.DeepEqual(got, []string{"claude", "omp"}) {
		t.Fatal(got)
	}
	if runtime.GOOS != "windows" {
		// The probe runs in sh and reports what PATH has.
		d := binDir(t, 0o755, "codex", "agy")
		cmd := exec.Command("/bin/sh", "-c", ShellProbeScript())
		cmd.Env = []string{"PATH=" + d}
		b, err := cmd.Output()
		if got := orderedKinds(ParseShellProbe(string(b))); err != nil || !reflect.DeepEqual(got, []string{"codex", "agy"}) {
			t.Fatal(got, err)
		}
		// The WSL probe leaves out Windows' shims under /mnt (Discord: jym).
		d = binDir(t, 0o755, "claude", "pi")
		args := WslProbeArgs("Ubuntu")
		if !reflect.DeepEqual(args[:4], []string{"-d", "Ubuntu", "-e", "sh"}) {
			t.Fatal(args)
		}
		cmd = exec.Command("/bin/sh", "-c", strings.Replace(args[6], `case "$p" in /mnt/*)`, `case "$p" in `+d+`/pi)`, 1))
		cmd.Env = []string{"PATH=" + d}
		b, err = cmd.Output()
		if got := orderedKinds(ParseShellProbe(string(b))); err != nil || !reflect.DeepEqual(got, []string{"claude"}) {
			t.Fatal(got, err)
		}
	}

	// A workspace in WSL names its distro, from a Linux folder or a
	// \\wsl.localhost one (Discord: jym).
	snap, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"w1"},{"workspace_id":"w2"},{"workspace_id":"w3"}],"panes":[{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","cwd":"/home/joe/app"},{"pane_id":"p2","workspace_id":"w2","tab_id":"t2","cwd":"\\\\wsl.localhost\\Debian\\home\\joe\\x"},{"pane_id":"p3","workspace_id":"w3","tab_id":"t3","cwd":"C:\\code\\app"}]}`))
	toHost := func(p string) string { return `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(p, "/", `\`) }
	for _, c := range []struct {
		ws     string
		toHost func(string) string
		want   string
	}{{"w1", toHost, "Ubuntu"}, {"w2", toHost, "Debian"}, {"w3", toHost, ""}, {"w1", func(string) string { return "" }, ""}, {"nope", toHost, ""}} {
		if got := wslDistroOfWorkspace(snap, c.ws, c.toHost); got != c.want {
			t.Errorf("%s: %q", c.ws, got)
		}
	}

	src := readNodeSource(t, "installed-agents.ts")
	for _, line := range []string{
		"export const HERDR_AGENT_KINDS = ['claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy'] as const;",
		"const TTL_MS = 60_000;",
		"const SHELL_TIMEOUT_MS = 6_000;",
		"const MARK = '@@alma-agent:';",
		"accessSync(file, process.platform === 'win32' ? constants.F_OK : constants.X_OK);",
		"const exts = platform === 'win32' ? ['.exe', '.cmd', '.bat', '.ps1', ''] : [''];",
		"if (!found.has('agy') && existsSync(defaultAgyBinaryPath())) found.add('agy');",
		"return `for a in ${HERDR_AGENT_KINDS.join(' ')}; do command -v \"$a\" >/dev/null 2>&1 && printf '${MARK}%s\\\\n' \"$a\"; done; exit 0`;",
		"return `for a in ${HERDR_AGENT_KINDS.join(' ')}; do p=$(command -v \"$a\" 2>/dev/null) && case \"$p\" in /mnt/*) ;; *) printf '${MARK}%s\\\\n' \"$a\" ;; esac; done; exit 0`;",
		"const login = 's=$(getent passwd \"$(id -un)\" 2>/dev/null | cut -d: -f7); exec \"${s:-${SHELL:-/bin/sh}}\" -ilc \"$0\"';",
		"return ['-d', distro, '-e', 'sh', '-c', login, wslProbeScript()];",
		"const shell = process.env.SHELL || (process.platform === 'darwin' ? '/bin/zsh' : '/bin/bash');",
		"{ timeout: SHELL_TIMEOUT_MS, cwd: os.homedir(), env: { ...process.env, TERM: 'dumb' }, maxBuffer: 1 << 20, detached: true };",
		"const host = /^\\/(?![\\\\/])/.test(folder) ? toHost(folder) : folder;",
		"if (!/^[\\w.-]+$/.test(distro)) return Promise.resolve(null);",
		"execFile('wsl.exe', wslProbeArgs(distro), { timeout: 10_000, windowsHide: true, maxBuffer: 1 << 20 }, (_err, stdout) => {",
		"resolve(list.length > 0 ? list : null);",
		"cached = { at: Date.now(), kinds: kinds.length > 0 ? kinds : null };",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("installed-agents.ts no longer has %q", line)
		}
	}
}

type probeCall struct {
	name string
	args []string
	dir  string
	env  []string
}

func TestInstalledAgentsRoute(t *testing.T) {
	var mu sync.Mutex
	var calls []probeCall
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	shellOut, wslOut := "", ""
	gate := make(chan struct{})
	onPath := map[string]bool{}
	opts := InstalledAgentsOptions{
		GOOS: "linux", Home: "/home/t",
		Getenv:  func(k string) string { return map[string]string{"SHELL": "/bin/fish"}[k] },
		Environ: func() []string { return []string{"TERM=xterm", "A=1"} },
		OnPath:  func() map[string]bool { return onPath },
		Run: func(_ context.Context, name string, args []string, dir string, env []string) string {
			mu.Lock()
			calls = append(calls, probeCall{name, args, dir, env})
			mu.Unlock()
			if name == "wsl.exe" {
				return wslOut
			}
			<-gate
			return shellOut
		},
		Now: func() time.Time { return now },
	}
	ia := NewInstalledAgents(opts)
	rt := &Runtime{Installed: ia}
	s := &Service{Runtime: rt}
	get := func(q string) string {
		w := httptest.NewRecorder()
		if err := s.installedAgentsRoute(w, httptest.NewRequest("GET", "/api/herdr/agents"+q, nil), nil, false); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(w.Body.String())
	}

	// Nothing found is null.
	close(gate)
	if got := get(""); got != `{"installed":null}` {
		t.Fatal(got)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], probeCall{"/bin/fish", []string{"-ilc", ShellProbeScript()}, "/home/t", []string{"A=1", "TERM=dumb"}}) {
		t.Fatalf("%#v", calls)
	}
	// Kept a minute, then looked again: the shell's answer and PATH's, in menu order.
	shellOut, onPath = "@@alma-agent:pi\n", map[string]bool{"grok": true, "claude": true}
	get("")
	now = now.Add(61 * time.Second)
	if got := get(""); got != `{"installed":["claude","pi","grok"]}` || len(calls) != 2 {
		t.Fatal(got, len(calls))
	}
	// Installable when the agents can be set up here.
	rt.AgentSetup = NewAgentSetup(AgentSetupOptions{GOOS: "linux", Arch: "x64", Home: t.TempDir(), Env: []string{}})
	if got := get(""); !strings.HasPrefix(got, `{"installed":["claude","pi","grok"],"installable":[`) || len(calls) != 2 {
		t.Fatal(got)
	}
	// Forget: an agent installed just now.
	shellOut = "@@alma-agent:codex\n"
	ia.Forget()
	if got := ia.Kinds(); !reflect.DeepEqual(got, []string{"claude", "codex", "grok"}) {
		t.Fatal(got)
	}
	// Elsewhere than Windows a WSL folder is not asked about.
	before := len(calls)
	get(`?folder=` + `%5C%5Cwsl.localhost%5CUbuntu%5Chome%5Ct`)
	if len(calls) != before {
		t.Fatal(calls[before:])
	}

	// Windows: no login shell; a folder inside WSL lists the distro's agents,
	// kept a minute; a distro that won't answer lists this computer's.
	opts.GOOS = "windows"
	calls = nil
	ia = NewInstalledAgents(opts)
	rt.Installed, rt.AgentSetup = ia, nil
	wslOut = "@@alma-agent:codex\n@@alma-agent:claude\n"
	if got := get(`?folder=%5C%5Cwsl.localhost%5CUbuntu%5Chome%5Ct`); got != `{"installed":["claude","codex"],"wsl":"Ubuntu"}` {
		t.Fatal(got)
	}
	if len(calls) != 1 || calls[0].name != "wsl.exe" || !reflect.DeepEqual(calls[0].args, WslProbeArgs("Ubuntu")) {
		t.Fatalf("%#v", calls)
	}
	get(`?folder=%5C%5Cwsl.localhost%5CUbuntu%5Chome%5Ct`)
	wslOut = ""
	if got := get(`?folder=%5C%5Cwsl%24%5CDebian%5Chome`); got != `{"installed":["claude","grok"]}` {
		t.Fatal(got)
	}
	if len(calls) != 2 {
		t.Fatalf("%#v", calls)
	}
	if ia.InWsl("bad distro;rm") != nil || len(calls) != 2 {
		t.Fatal("bad distro name ran")
	}

	idx := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"? wslDistroOfWorkspace(svc.hub.currentSnapshot(), ws, wslFolderHere)",
		"? (wslGuestFolder(folder)?.distro ?? null)",
		"if (inWsl) return res.json({ installed: inWsl, wsl: distro });",
		"const installed = await installedAgentKinds();",
		"if (installed?.length && options.dataDir) warmAgentModels(installed, path.join(options.dataDir, 'agent-models-cache.json'));",
		"res.json({ installed, ...(svc.agentSetup ? { installable: svc.agentSetup.installable() } : {}) });",
	} {
		if !strings.Contains(idx, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}

// An agent installed while Alma runs is found although its folder is only in
// Windows' PATH as it is now, not in the one Alma was started with
// (alma-releases #1086: Hubery0228).
func TestAnAgentInstalledSinceWindowsAlmaStarted(t *testing.T) {
	old, codex := binDir(t, 0o755, "claude.exe"), binDir(t, 0o755, "codex.exe")
	fresh := old
	ia := NewInstalledAgents(InstalledAgentsOptions{GOOS: "windows", Home: t.TempDir(),
		Getenv: func(k string) string {
			if strings.EqualFold(k, "path") {
				return old
			}
			return ""
		},
		Environ:   func() []string { return []string{"Path=" + old} },
		FreshPath: func() string { return fresh },
		Run:       func(context.Context, string, []string, string, []string) string { return "" },
	})
	if got := ia.Kinds(); !reflect.DeepEqual(got, []string{"claude"}) {
		t.Fatal(got)
	}
	fresh = codex + ";" + old
	ia.Forget()
	if got := ia.Kinds(); !reflect.DeepEqual(got, []string{"claude", "codex"}) {
		t.Fatal(got)
	}
}
