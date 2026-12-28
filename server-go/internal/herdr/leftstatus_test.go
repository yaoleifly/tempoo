package herdr

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// leftTerm is a terminal at its shell whose status is still the last one of
// an agent that ran in it: what hc says of it after the agent is quit or
// killed.
func leftTerm(t *testing.T, app, shell string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(`{"address":"t1","pid":500,"cols":100,"rows":30,"argv":["` + shell + `"],` +
		`"foreground":{"pid":500,"name":"` + shell + `","argv":["` + shell + `"],"cwd":"/work"},"status":{"app":"` + app + `","state":"idle"}}`))
	if err != nil {
		t.Fatal(err)
	}
	return objOf(v)
}

func leftSource(t *testing.T, hc *ccall2HC, windows bool, processes string) *CoreSource {
	t.Helper()
	clock := 1_000_000_000_000.0
	return NewCoreSource(hc, CoreSourceOptions{
		Home: t.TempDir(), Windows: windows,
		ClaudeConfigDirs: func() []string { return nil },
		Processes:        func() (*Processes, error) { return ParseWindowsProcesses(processes), nil },
		Go:               func(func()) {},
		Now:              func() float64 { return clock },
		Sleep:            func(ms int) { clock += float64(ms) },
	})
}

// TestQuitAgentLeavesItsShell: hc keeps the last status of an agent that was
// quit, and a terminal asked for by itself was read with it: a restart was
// told the agent it had just quit is still there, and refused its shell with
// "is not an available shell: agy is running" (X: @JingDi21, GitHub: #242).
func TestQuitAgentLeavesItsShell(t *testing.T) {
	for _, c := range []struct {
		name, app, shell, processes string
		windows                     bool
		there                       bool
	}{
		{name: "mac agy", app: "agy", shell: "zsh"},
		{name: "mac claude", app: "claude-code", shell: "zsh"},
		{name: "windows quit", app: "agy", shell: "pwsh.exe", windows: true,
			processes: "500\t1\t999999900000\tpwsh.exe\n"},
		{name: "windows running", app: "agy", shell: "pwsh.exe", windows: true, there: true,
			processes: "500\t1\t999999900000\tpwsh.exe\n600\t500\t999999950000\tC:\\agy\\agy.exe --dangerously-skip-permissions\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hc := &ccall2HC{terminals: []any{leftTerm(t, c.app, c.shell)}, screens: obj("t1", []any{"~ % "}), gets: map[string]int{}}
			src := leftSource(t, hc, c.windows, c.processes)
			got, err := src.Call("pane.get", obj("pane_id", "hc:t1"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if agent, _ := strAt(objOf(routeField(got, "pane")), "agent"); (agent != "") != c.there {
				t.Errorf("pane.get names agent %q", agent)
			}
			_, err = src.Call("agent.start", obj("pane_id", "hc:t1", "kind", "agy", "timeout_ms", 1000.0), time.Second)
			refused := err != nil && strings.Contains(err.Error(), "is not an available shell")
			if refused != c.there {
				t.Errorf("agent.start: %v", err)
			}
			typed := slices.ContainsFunc(hc.calls, func(call any) bool {
				l := asList(call)
				return len(l) > 2 && l[0] == "type" && l[2] == "agy\r"
			})
			if typed == c.there {
				t.Errorf("typed the command: %v, calls %v", typed, hc.calls)
			}
			// The status the last agent left isn't the new one's: nothing
			// came up in this fake shell.
			if !c.there && err == nil {
				t.Error("agent.start took the status left by the last agent for the new one")
			}
		})
	}
}

// TestKeptFlagsOnWindows: an agent's program is found by a Windows path too.
// Read as a POSIX one it named nothing, and an agent that slept or was
// restarted came back without any of its flags (GitHub: #242).
func TestKeptFlagsOnWindows(t *testing.T) {
	for _, c := range []struct{ agent, command, want string }{
		{"agy", `C:\Users\me\AppData\Local\agy\bin\agy.exe --dangerously-skip-permissions`, "--dangerously-skip-permissions"},
		{"agy", `"C:\Program Files\Antigravity\Antigravity.EXE" --resume abc --dangerously-skip-permissions`, "--dangerously-skip-permissions"},
		{"claude", `C:\Users\me\.local\bin\claude.exe --dangerously-skip-permissions --resume abc`, "--dangerously-skip-permissions"},
		{"claude", `"C:\Program Files\nodejs\node.exe" C:\Users\me\AppData\Roaming\npm\node_modules\@anthropic-ai\claude-code\cli.js --model claude`, "--model claude"},
		{"codex", `node C:\npm\node_modules\@openai\codex\bin\codex.js --yolo resume abc`, "--yolo"},
		{"codex", `C:\npm\node_modules\@openai\codex\vendor\codex.exe --yolo`, "--yolo"},
		{"claude", `/Users/me/.local/share/claude/versions/2.1.356 --model opus`, "--model opus"},
		{"claude", `node /opt/homebrew/bin/claude --model opus`, "--model opus"},
		{"claude", `pwsh.exe -NoLogo`, ""},
	} {
		if got := strings.Join(keptFlags(c.agent, WindowsArgv(c.command)), " "); got != c.want {
			t.Errorf("%s: kept %q, want %q", c.command, got, c.want)
		}
	}
}
