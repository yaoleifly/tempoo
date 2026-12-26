package herdr

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// loginShellNames are readLoginShellEnv's variables.
var loginShellNames = []string{"XDG_CONFIG_HOME", "HERDR_SESSION", "HERDR_SOCKET_PATH", "HC_SOCKET", "HC_SESSION", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}

// loginShellScript is the -ilc line readLoginShellEnv runs.
func loginShellScript() string {
	parts := make([]string, len(loginShellNames))
	for i, n := range loginShellNames {
		parts[i] = `printf '%s=%s\n' ` + n + ` "$` + n + `"`
	}
	return "echo __ALMA_ENV__; " + strings.Join(parts, "; ")
}

var shellSession = lazyre.New(`^(HERDR|HC)_SESSION=`)
var shellSessionValue = lazyre.New(`^[\w.-]+$`)

// parseLoginShell is readLoginShellEnv's reading of the shell's output; nil
// when it named nothing.
func parseLoginShell(stdout string) map[string]string {
	parts := strings.Split(stdout, "__ALMA_ENV__")
	env := map[string]string{}
	for _, line := range strings.Split(parts[len(parts)-1], "\n") {
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		v := strings.TrimSpace(line[eq+1:])
		if v == "" {
			continue
		}
		ok := filepath.IsAbs(v)
		if shellSession.MatchString(line) {
			ok = shellSessionValue.MatchString(v)
		}
		if ok {
			env[line[:eq]] = v
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// LoginShell is the login shell's herdr variables, read once in the
// background (readLoginShellEnv: SHELL or /bin/zsh, -ilc, 15 s, detached so
// an interactive shell is not stopped). Off Windows only.
type LoginShell struct {
	mu  sync.Mutex
	env map[string]string
}

// RunShell runs the shell's line and returns its stdout; loginShellRun by
// default, a fake in tests.
type RunShell func(ctx context.Context, shell string, args []string, timeout time.Duration) (string, error)

// ReadLoginShell starts the read.
func ReadLoginShell(ctx context.Context, shell string, run RunShell) *LoginShell {
	if shell == "" {
		shell = "/bin/zsh"
	}
	if run == nil {
		run = loginShellRun
	}
	l := &LoginShell{}
	go func() {
		out, err := run(ctx, shell, []string{"-ilc", loginShellScript()}, 15*time.Second)
		if err != nil {
			return
		}
		if env := parseLoginShell(out); env != nil {
			l.mu.Lock()
			l.env = env
			l.mu.Unlock()
		}
	}()
	return l
}

// Get is the variables, nil until the shell answered with any.
func (l *LoginShell) Get() Env {
	l.mu.Lock()
	env := l.env
	l.mu.Unlock()
	if env == nil {
		return nil
	}
	return func(k string) string { return env[k] }
}
