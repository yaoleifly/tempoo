package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Node's remoteAcpAgentScript and remoteAcpSshCommand for the same inputs.
const g279c2eNode = `["IFS= read -r alma_env && eval \"$alma_env\"; unset alma_env; cd '/srv/a b' || { echo 'alma: the project folder is not on the host: /srv/a b' >&2; exit 97; }; exec sh -lc 'exec '\\''codex-acp'\\'' '\\''--x=it'\\''\\'\\'''\\''s'\\'' '\\''-v'\\'' 1>&3 3>&-' 3>&1 1>&2","cd \"$HOME\"/'proj' || { echo 'alma: the project folder is not on the host: ~/proj' >&2; exit 97; }; exec sh -lc 'exec '\\''claude-code-acp'\\'' 1>&3 3>&-' 3>&1 1>&2","sh -c 'echo '\\''hi'\\'''"]`

func g279c2eS(s string) *string { return &s }

// TestG279c2eRemoteScript: the script ssh runs on the host matches Node's.
func TestG279c2eRemoteScript(t *testing.T) {
	var want []string
	if err := json.Unmarshal([]byte(g279c2eNode), &want); err != nil {
		t.Fatal(err)
	}
	env := map[string]*string{"A": g279c2eS("it's"), "B": g279c2eS("x y"), "bad-name": g279c2eS("z"), "U": nil}
	if got := remoteAgentScript("/srv/a b", "codex-acp", []string{"--x=it's", "-v"}, env); got != want[0] {
		t.Errorf("script\n got %s\nwant %s", got, want[0])
	}
	if got, want := remoteEnvLine(env), "export A='it'\\''s' B='x y'\n"; got != want {
		t.Errorf("env line\n got %s\nwant %s", got, want)
	}
	if got, want := remoteEnvLine(map[string]*string{"A": g279c2eS("it's"), "B": g279c2eS("x\ny")}),
		`alma_nl=$(printf '\nx'); alma_nl=${alma_nl%x}; export A='it'\''s' B='x'"$alma_nl"'y'`+"\n"; got != want {
		t.Errorf("env line\n got %s\nwant %s", got, want)
	}
	if got := remoteEnvLine(map[string]*string{"bad-name": g279c2eS("z"), "U": nil}); got != "" {
		t.Errorf("env line of nothing: %q", got)
	}
	if got := remoteAgentScript("~/proj", "claude-code-acp", nil, nil); got != want[1] {
		t.Errorf("script\n got %s\nwant %s", got, want[1])
	}
	if got := remoteAgentArgs(RemoteSSH{Args: []string{"-p", "22"}, Target: "me@box.invalid"}, "echo 'hi'"); len(got) != 5 ||
		got[2] != "-T" || got[3] != "me@box.invalid" || got[4] != want[2] {
		t.Errorf("args %q", got)
	}
}

// TestG279c2eRemoteConfig: an SSH project's agent runs on its host over
// ssh, as configured, from the home folder, with MCP servers as they are;
// a host Go can't read leaves it to Node.
func TestG279c2eRemoteConfig(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, work := t.TempDir(), t.TempDir(), t.TempDir()
	envs := map[string]string{"PATH": bin}
	known := true
	d := ConfigDeps{
		Port:     23001,
		Provider: func(context.Context, string) (*jsonx.Object, error) { return nil, nil },
		MCPServer: func(_ context.Context, id string) (*acpsession.MCPServer, error) {
			return &acpsession.MCPServer{Name: "fs", Enabled: true, Config: map[string]any{"command": "mcp-fs"}}, nil
		},
		Workspace: func(_ context.Context, p string) (string, []string) {
			if p == "/srv/proj" {
				return "h1", []string{"/srv/more"}
			}
			return "", nil
		},
		RemoteHost: func(_ context.Context, id string) (RemoteSSH, bool) {
			if id != "h1" || !known {
				return RemoteSSH{}, false
			}
			return RemoteSSH{Bin: "ssh-test", Args: []string{"-o", "BatchMode=yes"}, Target: "me@box.invalid", Name: "Box"}, true
		},
		Host:    acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }},
		Cwd:     func() string { return work },
		Inspect: func(string) string { return "" },
	}
	ctx := context.Background()
	p := g279Obj(t, `{"id":"a","type":"acp","acpCommand":"claude-code-acp","acpArgs":["--v"],"apiKey":"","acpEnv":{"FOO":"1"},"acpMcpServerIds":["m1"]}`)
	c, err := BuildTurnACPConfig(ctx, d, p, "m", "/srv/proj")
	if err != nil {
		t.Fatal(err)
	}
	script := remoteAgentScript("/srv/proj", "claude-code-acp", []string{"--v"}, c.APIProviderEnv)
	want := remoteAgentArgs(RemoteSSH{Args: []string{"-o", "BatchMode=yes"}, Target: "me@box.invalid"}, script)
	if c.Command != "ssh-test" || len(c.Args) != 5 || c.Args[0] != "-o" || c.Args[2] != "-T" || c.Args[4] != want[4] {
		t.Fatalf("launch %q %q", c.Command, c.Args)
	}
	if c.Cwd != "/srv/proj" || c.SpawnCwd != home || len(c.AdditionalDirectories) != 1 {
		t.Errorf("cwd %q spawn %q dirs %q", c.Cwd, c.SpawnCwd, c.AdditionalDirectories)
	}
	// The env goes over stdin: every process list shows a command line
	// (X: @AHkyQJpDsSME0iw).
	if c.StdinFirst != "export FOO='1'\n" || strings.Contains(c.Args[4], "FOO") {
		t.Errorf("stdin first %q, args %q", c.StdinFirst, c.Args)
	}
	if v := c.APIProviderEnv["FOO"]; v == nil || *v != "1" {
		t.Errorf("env %v", c.APIProviderEnv)
	}
	b, _ := json.Marshal(c.MCPServers)
	if want := `[{"name":"fs","command":"mcp-fs","args":[],"env":[]}]`; string(b) != want {
		t.Errorf("mcp %s, want %s", b, want)
	}
	known = false
	if _, err = BuildTurnACPConfig(ctx, d, p, "m", "/srv/proj"); !errors.Is(err, ErrConfigNode) {
		t.Errorf("unknown host: %v", err)
	}
	d.RemoteHost = nil
	if _, err = BuildTurnACPConfig(ctx, d, p, "m", "/srv/proj"); !errors.Is(err, ErrConfigNode) {
		t.Errorf("no host lookup: %v", err)
	}
}
