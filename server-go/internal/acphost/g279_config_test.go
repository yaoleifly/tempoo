package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func g279Obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// TestG279BuildTurnACPConfig: buildAcpSessionConfig in Go — the linked
// provider's env through the local proxies, the agent's own key, the
// provider's env on top, codex-acp's auth id, MCP servers resolved for an
// agent here, an SSH project and a missing folder.
func TestG279BuildTurnACPConfig(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, work := t.TempDir(), t.TempDir(), t.TempDir()
	mcpName := "mcp-fs"
	if runtime.GOOS == "windows" {
		mcpName = "mcp-fs.EXE"
	}
	if err := os.WriteFile(filepath.Join(bin, mcpName), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	envs := map[string]string{"PATH": bin, "PATHEXT": ".EXE"}
	linked := map[string]string{
		"lp": `{"id":"lp","name":"L","type":"openai","apiKey":"k-test","models":["first-model"]}`,
		"ds": `{"id":"ds","name":"D","type":"deepseek","apiKey":"k-test"}`,
		"cp": `{"id":"cp","name":"C","type":"copilot","apiKey":"x"}`,
		"an": `{"id":"an","name":"A","type":"anthropic","apiKey":"k-test","baseURL":"https://example.invalid"}`,
	}
	d := ConfigDeps{
		Port: 23001,
		Provider: func(_ context.Context, id string) (*jsonx.Object, error) {
			if s, ok := linked[id]; ok {
				return g279Obj(t, s), nil
			}
			return nil, nil
		},
		MCPServer: func(_ context.Context, id string) (*acpsession.MCPServer, error) {
			switch id {
			case "m1":
				return &acpsession.MCPServer{Name: "fs", Enabled: true, Config: map[string]any{"command": "mcp-fs", "env": map[string]any{"A": "1"}}}, nil
			case "m2":
				return &acpsession.MCPServer{Name: "off", Enabled: false, Config: map[string]any{"command": "x"}}, nil
			}
			return nil, nil
		},
		Workspace: func(_ context.Context, p string) (string, []string) {
			if p == "/ssh/proj" {
				return "h1", nil
			}
			return "", []string{"/extra"}
		},
		Host:    acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }},
		Cwd:     func() string { return work },
		Inspect: func(string) string { return "" },
	}
	ctx := context.Background()
	val := func(m map[string]*string, k string) string {
		if v := m[k]; v != nil {
			return *v
		}
		return "<unset>"
	}

	// Claude Code linked to an OpenAI-compatible provider: the Anthropic
	// proxy, the mapping, and the provider's own env over it.
	p := g279Obj(t, `{"id":"cc","type":"acp","acpCommand":"claude-code-acp","acpApiProviderId":"lp",
		"acpModelMapping":{"defaultModel":"m-def","haikuModel":"m-h"},"acpEnv":{"FOO":"1","bad-name":"x","N":2},
		"acpMcpServerIds":["m1","m2","gone"]}`)
	c, err := BuildTurnACPConfig(ctx, d, p, "sel", work)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"ANTHROPIC_BASE_URL": "http://localhost:23001/anthropic-proxy/lp", "ANTHROPIC_AUTH_TOKEN": "k-test",
		"ANTHROPIC_MODEL": "m-def", "ANTHROPIC_DEFAULT_OPUS_MODEL": "m-def", "ANTHROPIC_DEFAULT_HAIKU_MODEL": "m-h",
		"CLAUDE_CODE_SUBAGENT_MODEL": "m-def", "FOO": "1", "bad-name": "<unset>", "N": "<unset>",
	} {
		if got := val(c.APIProviderEnv, k); got != want {
			t.Errorf("env %s = %q, want %q", k, got, want)
		}
	}
	if c.AuthMethodID != "" || c.LinkedProviderID != "lp" || c.TargetModelID != "m-def" || c.Cwd != work {
		t.Errorf("auth %q linked %q target %q cwd %q", c.AuthMethodID, c.LinkedProviderID, c.TargetModelID, c.Cwd)
	}
	if !reflect.DeepEqual(c.PassthroughModelIDs, []string{"m-def", "m-h"}) || !reflect.DeepEqual(c.AdditionalDirectories, []string{"/extra"}) {
		t.Errorf("passthrough %v dirs %v", c.PassthroughModelIDs, c.AdditionalDirectories)
	}
	q := func(v string) string { b, _ := json.Marshal(v); return string(b) }
	got := jsjson.MarshalString(c.MCPServers)
	want := `[{"name":"fs","command":` + q(filepath.Join(bin, mcpName)) + `,"args":[],"env":[{"name":"A","value":"1"},{"name":"PATH","value":` + q(bin) + `}]}]`
	if got != want {
		t.Errorf("mcp %s\nwant %s", got, want)
	}

	// No mapping: the linked provider's first model is the target.
	p = g279Obj(t, `{"type":"acp","acpCommand":"claude-code-acp","acpApiProviderId":"lp"}`)
	if c, err = BuildTurnACPConfig(ctx, d, p, "sel", work); err != nil || c.TargetModelID != "first-model" || val(c.APIProviderEnv, "ANTHROPIC_MODEL") != "sel" {
		t.Errorf("no mapping: %v %+v", err, c)
	}
	// Anthropic itself: its own base, no model env, no proxy.
	p = g279Obj(t, `{"type":"acp","acpCommand":"claude-code-acp","acpApiProviderId":"an"}`)
	if c, err = BuildTurnACPConfig(ctx, d, p, "sel", work); err != nil || val(c.APIProviderEnv, "ANTHROPIC_BASE_URL") != "https://example.invalid" ||
		val(c.APIProviderEnv, "ANTHROPIC_MODEL") != "<unset>" || c.LinkedProviderID != "" || c.TargetModelID != "" {
		t.Errorf("anthropic: %v %+v", err, c)
	}

	// Codex linked to DeepSeek: the Responses proxy, as a model provider of
	// this launch; no sign-in, which would replace the user's Codex login.
	p = g279Obj(t, `{"type":"acp","acpCommand":"codex-acp","acpApiProviderId":"ds"}`)
	if c, err = BuildTurnACPConfig(ctx, d, p, "gpt-x", ""); err != nil {
		t.Fatal(err)
	}
	if val(c.APIProviderEnv, "OPENAI_BASE_URL") != "http://localhost:23001/proxy/ds" || val(c.APIProviderEnv, "OPENAI_API_KEY") != "k-test" ||
		val(c.APIProviderEnv, "MODEL_PROVIDER") != "alma_linked" ||
		val(c.APIProviderEnv, "CODEX_CONFIG") != `{"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"http://localhost:23001/proxy/ds","env_key":"OPENAI_API_KEY","wire_api":"responses"}}}` ||
		c.AuthMethodID != "" || c.TargetModelID != "gpt-x" || c.Cwd != work || c.AdditionalDirectories != nil {
		t.Errorf("codex: %+v (command %s %v)", c, c.Command, c.Args)
	}
	// A Copilot account's token is Node's here.
	p = g279Obj(t, `{"type":"acp","acpCommand":"codex-acp","acpApiProviderId":"cp"}`)
	if _, err = BuildTurnACPConfig(ctx, d, p, "m", work); !errors.Is(err, ErrConfigNode) {
		t.Errorf("copilot: %v", err)
	}

	// Cursor: its login auth and its own key.
	p = g279Obj(t, `{"type":"acp","acpCommand":"cursor-agent","apiKey":" k-test "}`)
	if c, err = BuildTurnACPConfig(ctx, d, p, "m", work); err != nil || c.AuthMethodID != "cursor_login" || val(c.APIProviderEnv, "CURSOR_API_KEY") != "k-test" {
		t.Errorf("cursor: %v %+v", err, c)
	}

	// An SSH project's agent is Node's; a folder not here is the turn's error.
	if _, err = BuildTurnACPConfig(ctx, d, p, "m", "/ssh/proj"); !errors.Is(err, ErrConfigNode) {
		t.Errorf("ssh: %v", err)
	}
	var start *AgentStartError
	if _, err = BuildTurnACPConfig(ctx, d, p, "m", filepath.Join(work, "gone")); !errors.As(err, &start) {
		t.Errorf("missing folder: %v", err)
	}
	if _, err = BuildTurnACPConfig(ctx, d, g279Obj(t, `{"type":"acp"}`), "m", work); err == nil || err.Error() != "ACP command is required for ACP provider" {
		t.Errorf("no command: %v", err)
	}
}

// TestG279CodexAcpAuth: Zed's ids become the maintained adapter's only for it.
func TestG279CodexAcpAuth(t *testing.T) {
	none := func(string) string { return "" }
	for _, tc := range []struct {
		id, cmd string
		args    []string
		inspect func(string) string
		want    string
	}{
		{"openai-api-key", "npx", []string{"-y", "@agentclientprotocol/codex-acp@latest"}, none, "api-key"},
		{"chatgpt", "npx", []string{"-y", "@zed-industries/codex-acp"}, none, "chatgpt"},
		{"chatgpt", "/usr/local/bin/codex-acp", nil, func(string) string { return "/lib/node_modules/@agentclientprotocol/codex-acp/bin.js" }, "chat-gpt"},
		{"chatgpt", "/usr/local/bin/codex-acp", nil, none, "chatgpt"},
		{"cursor_login", "npx", []string{"@agentclientprotocol/codex-acp"}, none, "cursor_login"},
		{"", "npx", nil, none, ""},
		{"codex-api-key", `C:\Windows\cmd.exe`, []string{"/c", "npx", "@agentclientprotocol/codex-acp"}, none, "api-key"},
	} {
		if got := acpsession.CodexAcpAuthMethodID(tc.id, tc.cmd, tc.args, tc.inspect); got != tc.want {
			t.Errorf("%q %s %v: %q, want %q", tc.id, tc.cmd, tc.args, got, tc.want)
		}
	}
}
