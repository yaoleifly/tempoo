package herdr

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// On Windows a chat in a folder inside WSL runs the distro's agent: its
// models are the ones that agent lists there, with the config in the
// distro's home, not those of an agent on Windows, which may not even be
// installed (alma-releases #1087: krin).

// modelRoots is where the agent of a chat in cwd has its config, and in Wsl
// the distro its commands run in. The server's environment says nothing
// about a distro's, so CODEX_HOME and the like are only read for this
// computer's.
func (s *Service) modelRoots(cwd string) AgentConfigRoots {
	live, toHost := liveConfigRoots, workspaces.WslFolderHere
	if s != nil {
		if s.models.roots != nil {
			live = s.models.roots
		}
		if s.models.wslFolder != nil {
			toHost = s.models.wslFolder
		}
	}
	if distro, home, host := wslPlace(cwd, toHost); distro != "" {
		managed := wslShareRe.FindString(host) + strings.ReplaceAll(herdrtranscript.ManagedSettingsPath("linux"), "/", `\`)
		return AgentConfigRoots{Env: map[string]string{}, Home: home, Cwd: host, Managed: &managed, Wsl: distro}
	}
	if !filepath.IsAbs(cwd) {
		cwd = ""
	}
	return live(cwd)
}

// wslPlace is the distro a folder is in, with its user's home and the folder
// as Windows names them; "" for one not in WSL. A distro that won't say
// where home is still has its own agents, only no config to read.
func wslPlace(cwd string, toHost func(string) string) (distro, home, host string) {
	if linuxAbs(cwd) {
		cwd = toHost(cwd)
	}
	distro, _, _ = wslGuestFolder(cwd)
	if !wslDistroName.MatchString(distro) {
		return "", "", ""
	}
	home, _, ok := wslRoots(cwd, toHost, wslHomeOf)
	if !ok {
		home = wslShareRe.FindString(cwd)
	}
	return distro, home, cwd
}

// wslListKey is a list's key in the cache: a distro's agents list their own.
func wslListKey(wsl, key string) string {
	if wsl == "" {
		return key
	}
	return "wsl:" + wsl + " " + key
}

// What the shell's rc files print stands before wslListMark and after
// wslListEnd; wslListNone says the distro has no such command.
const (
	wslListMark = "@@alma-list"
	wslListEnd  = "@@alma-end"
	wslListNone = "@@alma-none"
)

// wslListScript runs an agent's own list. A Windows shim on WSL's PATH
// (/mnt/c/…) is not the distro's agent, as in WslProbeScript.
func wslListScript(name string, args []string) string {
	line := name
	for _, a := range args {
		line += " " + shellQuote(a)
	}
	return `case "$(command -v ` + name + ` 2>/dev/null)" in ''|/mnt/*) echo ` + wslListNone + `; exit 0 ;; esac; ` +
		`export AGY_CLI_DISABLE_AUTO_UPDATE=true DISABLE_AUTOUPDATER=1; ` +
		`echo ` + wslListMark + `; echo ` + wslListMark + ` >&2; ` + line + `; s=$?; echo; echo ` + wslListEnd + `; exit $s`
}

// wslListRun runs wsl.exe (a variable for tests, which never run the real one).
var wslListRun = func(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1") // its own messages are UTF-16 otherwise
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.WaitDelay = 2 * time.Second
	worktreeProcAttr(cmd)
	out, err := cmd.Output()
	if len(out) > 8<<20 {
		out = out[:8<<20]
	}
	return string(out), err
}

// runWslListCommand is runListCommand inside a distro.
func runWslListCommand(distro, name string, args ...string) (string, error) {
	if name == "opencode" { // models [folder], as Windows names it
		var dir string
		if len(args) > 1 {
			_, dir, _ = wslGuestFolder(args[1])
		} else {
			dir = wslHomeOf(distro)
		}
		return opencodeList(func(a ...string) (string, error) { return runWslAgent(distro, name, a...) }, dir)
	}
	return runWslAgent(distro, name, args...)
}

// runWslAgent is runAgentCommand inside a distro, in its home.
func runWslAgent(distro, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	stdin := ""
	if name == "claude" {
		stdin = claudeListRequest
	}
	out, err := wslListRun(ctx, stdin, wslLogin(distro, wslListScript(name, args))...)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return wslListed(out, err)
}

// wslListed is what the agent itself printed.
func wslListed(out string, err error) (string, error) {
	_, listed, ran := strings.Cut(out, wslListMark)
	if !ran {
		if err == nil && strings.Contains(out, wslListNone) {
			err = exec.ErrNotFound
		}
		return "", err
	}
	listed, _, _ = strings.Cut(listed, wslListEnd)
	return strings.TrimPrefix(strings.TrimPrefix(listed, "\r"), "\n"), err
}

// listProblem is why an agent's own list came back empty: Code is "missing"
// (no such command), "timeout", "failed" or "empty" (it ran and listed
// nothing), Command what was run and Detail what it said.
type listProblem struct {
	Code, Command, Detail string
}

// JS is the answer's `problem`, nil when nothing is known.
func (p *listProblem) JS() *jsonx.Object {
	if p == nil {
		return nil
	}
	o := obj("code", p.Code, "command", p.Command)
	if p.Detail != "" {
		o.Set("detail", p.Detail)
	}
	return o
}

func listProblemOf(name string, args []string, out string, err error) *listProblem {
	p := &listProblem{Code: "failed", Command: strings.Join(append([]string{name}, args...), " ")}
	switch name {
	case "claude":
		p.Command = name // its arguments are a page long
	case "opencode":
		// The folder is ours, not the command's, and its answer has API keys.
		p.Command, out = "opencode models", ""
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		p.Code, p.Detail = "empty", saidFirst(out)
	case errors.Is(err, context.DeadlineExceeded):
		p.Code = "timeout"
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		p.Code = "missing"
	case errors.As(err, &exit):
		said := string(exit.Stderr)
		if _, own, ok := strings.Cut(said, wslListMark); ok {
			said = own
		}
		if p.Detail = saidFirst(said); p.Detail == "" {
			p.Detail = saidFirst(out)
		}
		if p.Detail == "" {
			p.Detail = exit.Error()
		}
	default:
		p.Detail = saidFirst(err.Error())
	}
	return p
}

// saidFirst is the first line of what a command said, cut to a sentence's length.
func saidFirst(text string) string {
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(ansiRe.ReplaceAllString(line, ""))
		if line == "" || !utf8.ValidString(line) {
			continue
		}
		if r := []rune(line); len(r) > 200 {
			line = string(r[:199]) + "…"
		}
		return line
	}
	return ""
}

// listProblem is why agent's list is empty, nil for an agent that is not
// asked by a command.
func (s *Service) listProblem(agent string, roots AgentConfigRoots) *listProblem {
	key := ""
	switch agent {
	case "pi":
		key = "pi --list-models"
	case "omp":
		key = "omp models --json"
	case "agy":
		key = "agy models"
	case "opencode":
		key = strings.Join(append([]string{"opencode"}, opencodeListArgs(roots)...), " ")
	default:
		return nil
	}
	m := &s.models
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.problems[wslListKey(roots.Wsl, key)]
}
