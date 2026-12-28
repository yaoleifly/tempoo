package herdr

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A GUI core can keep a pre-login SSH holder alive indefinitely. hello and
// machine.exec describe the core, never the shell an agent will inherit.
// Only consider a retired SSH holder, not ordinary upgrade handovers.
func shellParent(pid int) (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "ppid=").Output()
	if err != nil {
		return 0, false
	}
	parent, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || parent <= 1 {
		return 0, false
	}
	info, err := exec.CommandContext(ctx, "/bin/launchctl", "print", "pid/"+strconv.Itoa(parent)).Output()
	return parent, err == nil && strings.Contains(string(info), "name = com.openssh.sshd.")
}

func (s *CoreSource) retiredSSH(pane string, t *jsonx.Object, parentOf func(int) (int, bool)) bool {
	if MachineOf(pane) != "" || t.Val("state") != "live" || t.Val("keep") != true ||
		fgPid(t) <= 1 || numOf(t, "pid") != float64(fgPid(t)) || !IsShellTerminal(t) || IsRestingTerminal(t) {
		return false
	}
	status, err := s.client.Call("server.status", obj(), 2*time.Second)
	if err != nil {
		return false
	}
	holders, _ := val(objOf(status), "holders").([]any)
	parent := 0
	for _, entry := range holders {
		h := objOf(entry)
		if val(h, "current") != false || numOf(h, "pid") <= 1 {
			continue
		}
		if parent == 0 {
			var ssh bool
			parent, ssh = parentOf(fgPid(t))
			if !ssh || parent <= 1 {
				return false
			}
		}
		if float64(parent) == numOf(h, "pid") {
			hello, err := s.client.Call("hello", obj(), 2*time.Second)
			return err == nil && val(objOf(val(objOf(hello), "login_session")), "gui") == true
		}
	}
	return false
}

// Use hc's keep recovery on demand, at the same settled prompt where
// agent.start would type. Never signal a PID from RPC, a running agent,
// a nested shell or a whole holder. The shell checks its own identity,
// launchd context and jobs before replacing itself with a disposable sh.
// A hangup of that sh makes hc reopen the same address on its GUI holder.
func handoffLine(t *jsonx.Object) string {
	pid := fgPid(t)
	argv := restShell(t)
	if len(argv) == 0 {
		return ""
	}
	switch programName(argv[0]) {
	case "bash", "sh", "zsh", "dash", "ksh":
		return fmt.Sprintf(` [ "$$" = %d ] && [ "$(/bin/launchctl managername)" = Background ] && [ -z "$(jobs -p)" ] && exec /bin/sh -c 'kill -HUP $$'`, pid)
	case "fish":
		return fmt.Sprintf(` test "$fish_pid" = %d; and test (/bin/launchctl managername) = Background; and not jobs -q; and exec /bin/sh -c 'kill -HUP $$'`, pid)
	}
	return ""
}

func (s *CoreSource) handoffShell(pane string, t *jsonx.Object, parentOf func(int) (int, bool)) (*jsonx.Object, error) {
	if !s.retiredSSH(pane, t, parentOf) {
		return t, nil
	}
	unavailable := &RPCError{Code: "invalid_state", Message: "pane " + coreID(pane) + " is not an available shell: waiting for a macOS desktop terminal"}
	line := handoffLine(t)
	now, err := s.shellNow(pane, false)
	if line == "" || err != nil || fgPid(now) != fgPid(t) || numOf(now, "pid") != float64(fgPid(t)) || now.Val("keep") != true ||
		!IsShellTerminal(now) || IsRestingTerminal(now) || s.Claude.AgentOf(now) != "" {
		return nil, unavailable
	}
	if err := s.typeInto(pane, line+"\r", now); err != nil {
		return nil, err
	}
	for waited := 0; waited < 12_000; waited += 250 {
		s.sleep(250)
		next, err := s.shellNow(pane, false)
		if err != nil || fgPid(next) <= 1 || fgPid(next) == fgPid(t) || numOf(next, "pid") != float64(fgPid(next)) {
			continue
		}
		parent, ssh := parentOf(fgPid(next))
		status, err := s.client.Call("server.status", obj(), 2*time.Second)
		current := objOf(val(objOf(status), "holder"))
		if err != nil || parent <= 1 || ssh || current == nil || numOf(current, "pid") != float64(parent) ||
			!IsShellTerminal(next) || IsRestingTerminal(next) || s.Claude.AgentOf(next) != "" {
			return nil, unavailable
		}
		if err := s.waitForPrompt(pane, 8_000); err != nil {
			return nil, err
		}
		ready, err := s.shellNow(pane, false)
		if err != nil || fgPid(ready) != fgPid(next) || !IsShellTerminal(ready) || s.Claude.AgentOf(ready) != "" {
			return nil, unavailable
		}
		return ready, nil
	}
	return nil, unavailable
}
