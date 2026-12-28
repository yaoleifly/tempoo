package server

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG397ACPCommandsConfig: the commands request's agent config is
// getACPCommands' commandsConfig — the thread's artifact workspace or
// workspace (else the server's folder), its MCP servers in ACP's shape,
// no auth method for Claude Code, the key and the user's env.
func TestG397ACPCommandsConfig(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, wsDir, artDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	host := acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string {
		if k == "PATH" || k == "Path" {
			return bin
		}
		return ""
	}}
	schema := strings.Replace(g279c2bSchema, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, fast_mode INTEGER, metadata TEXT);`,
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, enable_artifacts INTEGER, artifact_workspace_id TEXT, workspace_id TEXT);`, 1)
	db := routetest.DB(t, schema)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, acp_env, acp_mcp_server_ids, enabled, created_at, updated_at)
		 VALUES ('cur', 'C', 'acp', '[]', '[]', 'k-test', 'cursor-agent', '["--x"]', '{"FOO":"bar"}', '["s1","gone"]', 1, 'x', 'x')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_auth_method_id, enabled, created_at, updated_at)
		 VALUES ('cc', 'C', 'acp', '[]', '[]', '', 'claude-code-acp', 'api_key', 1, 'x', 'x')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, enabled, created_at, updated_at)
		 VALUES ('bad', 'C', 'acp', '[]', '[]', '', 'codex-acp', '[1]', 1, 'x', 'x')`,
		`INSERT INTO mcp_servers VALUES ('s1', 'fs', '{"command":"/opt/fs-mcp","args":["--y"]}', 1)`,
		`INSERT INTO workspaces VALUES ('w1', '` + wsDir + `', NULL, NULL, 0, NULL)`,
		`INSERT INTO workspaces VALUES ('art', '` + artDir + `', 'rh1', NULL, 0, NULL)`,
		`INSERT INTO chat_threads VALUES ('plain', 0, 'art', 'w1')`,
		`INSERT INTO chat_threads VALUES ('arts', 1, 'art', 'w1')`,
		`INSERT INTO chat_threads VALUES ('none', NULL, NULL, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: Config{PublicPort: 23001}}
	mcp := s.acpConfigDeps(db).MCPServer
	wd := func() (string, error) { return "/srv-cwd", nil }
	prov := func(id string) *jsonx.Object {
		p, err := providers.ByID(ctx, db, id)
		if err != nil || p == nil {
			t.Fatalf("provider %s: %v", id, err)
		}
		return p
	}
	fs := []acpsession.MCPServer{{Name: "fs", Enabled: true, Config: map[string]any{"command": "/opt/fs-mcp", "args": []any{"--y"}}}}

	c, ok := acpCommandsConfig(ctx, db, "plain", prov("cur"), mcp, host, wd)
	if !ok || c.Cwd != wsDir || c.AuthMethodID != "cursor_login" || !strings.Contains(jsjson.MarshalString(c.Args), `"--x"`) {
		t.Fatalf("plain: ok %v cwd %q auth %q args %v", ok, c.Cwd, c.AuthMethodID, c.Args)
	}
	if v := c.APIProviderEnv["FOO"]; v == nil || *v != "bar" {
		t.Fatalf("env %v", c.APIProviderEnv)
	}
	if !reflect.DeepEqual(c.MCPServers, host.ConvertMCPServersLocal(fs)) {
		t.Fatalf("local mcp %s", jsjson.MarshalString(c.MCPServers))
	}
	// Artifacts on: the artifact workspace, a remote one, so ACP's remote shape.
	if c, ok = acpCommandsConfig(ctx, db, "arts", prov("cur"), mcp, host, wd); !ok || c.Cwd != artDir || !reflect.DeepEqual(c.MCPServers, acpsession.ConvertMCPServers(fs)) {
		t.Fatalf("arts: %v %q %s", ok, c.Cwd, jsjson.MarshalString(c.MCPServers))
	}
	// No workspace: the server's own folder; Claude Code skips auth.
	if c, ok = acpCommandsConfig(ctx, db, "none", prov("cc"), mcp, host, wd); !ok || c.Cwd != "/srv-cwd" || c.AuthMethodID != "" || len(c.MCPServers) != 0 {
		t.Fatalf("none: %v %q %q %v", ok, c.Cwd, c.AuthMethodID, c.MCPServers)
	}
	if c, ok = acpCommandsConfig(ctx, db, "missing", prov("cc"), mcp, host, wd); !ok || c.Cwd != "/srv-cwd" {
		t.Fatalf("missing thread: %v %q", ok, c.Cwd)
	}
	// Shapes Go does not read, a failed lookup: Node's.
	if _, ok = acpCommandsConfig(ctx, db, "plain", prov("bad"), mcp, host, wd); ok {
		t.Fatal("non-string arg")
	}
	failing := func(context.Context, string) (*acpsession.MCPServer, error) { return nil, errors.New("db") }
	if _, ok = acpCommandsConfig(ctx, db, "plain", prov("cur"), failing, host, wd); ok {
		t.Fatal("mcp lookup error")
	}
	// No Go ACP host: Node's.
	if _, ok = s.acpCommandsGo(ctx, db, "plain", "cur", prov("cur")); ok {
		t.Fatal("nil ACP")
	}
}
