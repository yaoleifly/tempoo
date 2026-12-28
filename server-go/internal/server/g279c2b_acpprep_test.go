package server

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

const g279c2bSchema = `
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT, type TEXT, models TEXT, available_models TEXT, api_key TEXT, base_url TEXT,
 api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT, image_generation_mode TEXT,
 api_format TEXT, acp_command TEXT, acp_args TEXT, acp_env TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT,
 acp_api_provider_id TEXT, acp_model_mapping TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT, enabled INTEGER,
 created_at TEXT, updated_at TEXT);
CREATE TABLE mcp_servers (id TEXT PRIMARY KEY, name TEXT NOT NULL, config TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT, remote_host_id TEXT, additional_paths TEXT, is_worktree INTEGER NOT NULL DEFAULT 0,
 parent_workspace_id TEXT);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, fast_mode INTEGER, metadata TEXT);
`

// TestG279c2bIdleACP: an ACP turn Go prepares — the agent's config (its
// project's folders through the worktree's parent, its MCP servers), the
// level only for a model with advertised levels, Fast from the send or
// the chat, and Node's switch.
func TestG279c2bIdleACP(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, parentDir, wtDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	envs := map[string]string{"PATH": bin}
	old := acpPrepHost
	acpPrepHost = func() acpsession.Host {
		return acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }}
	}
	t.Cleanup(func() { acpPrepHost = old })

	db := routetest.DB(t, g279c2bSchema)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_mcp_server_ids, enabled, created_at, updated_at)
		 VALUES ('a', 'Agent', 'acp', '[]', '[{"id":"m1","capabilities":{"acpFastMode":true}},{"id":"m2","capabilities":{"acpEffortLevels":["low","high"]}},{"id":"m3"},{"id":"m4","capabilities":{"acpFastMode":true,"acpUltrafast":true}}]',
		 '', 'cursor-agent', '["s1","gone"]', 1, 'x', 'x')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, enabled, created_at, updated_at)
		 VALUES ('o', 'O', 'openai', '[]', '[]', 'k-test', 1, 'x', 'x')`,
		`INSERT INTO mcp_servers VALUES ('s1', 'fs', '{"command":"/opt/fs-mcp","args":["--x"]}', 1)`,
		`INSERT INTO workspaces VALUES ('p1', '` + parentDir + `', NULL, '["/extra"]', 0, NULL)`,
		`INSERT INTO workspaces VALUES ('w1', '` + wtDir + `', NULL, NULL, 1, 'p1')`,
		`INSERT INTO chat_threads VALUES ('t1', 1, '{}')`,
		`INSERT INTO chat_threads VALUES ('t2', NULL, NULL)`,
		`INSERT INTO chat_threads VALUES ('t3', 1, '{"ultrafast":true}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: Config{PublicPort: 23001}}
	req := func() *turnprep.Request {
		p := wtDir
		return &turnprep.Request{Workspace: &turnprep.WorkspaceInputs{Path: &p}}
	}
	send := func(model string, fast any) turnprep.EnteredSend {
		return turnprep.EnteredSend{Model: model, FastMode: fast}
	}

	// Not an ACP provider: nothing to do.
	if a, why := s.idleACP(ctx, db, "t1", send("o:gpt", nil), req()); a != nil || why != "" {
		t.Fatalf("openai: %+v %q", a, why)
	}

	// Fast from the chat (no level advertised for m1).
	a, why := s.idleACP(ctx, db, "t1", send("a:m1", nil), req())
	if why != "" {
		t.Fatal(why)
	}
	if a.AcpCommand != "cursor-agent" || a.ReasoningEffort != "" || a.FastMode == nil || !*a.FastMode {
		t.Fatalf("m1: %+v", a)
	}
	c := a.Config
	if c.Cwd != wtDir || !reflect.DeepEqual(c.AdditionalDirectories, []string{"/extra"}) || c.AuthMethodID != "cursor_login" {
		t.Fatalf("config: cwd %q dirs %v auth %q", c.Cwd, c.AdditionalDirectories, c.AuthMethodID)
	}
	if got := jsjson.MarshalString(c.MCPServers); !strings.Contains(got, `"name":"fs","command":"/opt/fs-mcp","args":["--x"]`) {
		t.Fatalf("mcp: %s", got)
	}
	// The send's choice beats the chat's; a chat without one leaves the agent's.
	if a, _ = s.idleACP(ctx, db, "t1", send("a:m1", false), req()); a.FastMode == nil || *a.FastMode {
		t.Fatalf("send off: %+v", a.FastMode)
	}
	if a, _ = s.idleACP(ctx, db, "t2", send("a:m1", nil), req()); a.FastMode != nil {
		t.Fatalf("no choice: %v", *a.FastMode)
	}
	// Ultrafast: the chat asks for it, the model offers it and Fast is on.
	for _, u := range []struct {
		thread, model string
		fast          any
		want          bool
	}{{"t3", "a:m4", nil, true}, {"t3", "a:m4", true, true}, {"t3", "a:m4", false, false}, {"t3", "a:m1", nil, false}, {"t1", "a:m4", nil, false}, {"t2", "a:m4", true, false}} {
		if a, why = s.idleACP(ctx, db, u.thread, send(u.model, u.fast), req()); why != "" || a.Ultrafast != u.want {
			t.Fatalf("ultrafast %+v: %v %q", u, a.Ultrafast, why)
		}
	}
	// m3 advertised neither.
	if a, _ = s.idleACP(ctx, db, "t1", send("a:m3", true), req()); a.FastMode != nil || a.ReasoningEffort != "" {
		t.Fatalf("m3: %+v", a)
	}

	// m2's level is the turn's effort; without its options request Node keeps the turn.
	q := req()
	q.ProvOpts = g279c2Obj(t, `{"threadId":"t1","providerId":"a","modelId":"m2","provider":{"type":"acp"},"modelSupportsReasoning":true,"reasoning":{"requested":"high"}}`)
	if a, why = s.idleACP(ctx, db, "t1", send("a:m2", nil), q); why != "" || a.ReasoningEffort != "high" {
		t.Fatalf("m2: %+v %q", a, why)
	}
	q.ProvOpts = g279c2Obj(t, `{"threadId":"t1","providerId":"a","modelId":"m2","provider":{"type":"acp"},"modelSupportsReasoning":false}`)
	if a, _ = s.idleACP(ctx, db, "t1", send("a:m2", nil), q); a.ReasoningEffort != "off" {
		t.Fatalf("m2 off: %q", a.ReasoningEffort)
	}
	if _, why = s.idleACP(ctx, db, "t1", send("a:m2", nil), req()); why == "" {
		t.Fatal("m2 without options")
	}

	// A folder not here is Node's to report; the switch keeps every ACP turn Node's.
	gone := wtDir + "/gone"
	if _, why = s.idleACP(ctx, db, "t1", send("a:m1", nil), &turnprep.Request{Workspace: &turnprep.WorkspaceInputs{Path: &gone}}); why == "" {
		t.Fatal("missing folder")
	}
	t.Setenv("ALMA_NODE_ACP_PREPARE", "1")
	if _, why = s.idleACP(ctx, db, "t1", send("a:m1", nil), req()); why != "ALMA_NODE_ACP_PREPARE=1" {
		t.Fatalf("switch: %q", why)
	}
}

// TestG279c2bACPTurnTools: an ACP turn keeps the keys' MCP tools the MCP
// set has, in key order; built-in keys are the agent's own.
func TestG279c2bACPTurnTools(t *testing.T) {
	kb := g279c2Obj(t, `{"acp":true,"noTools":false}`)
	defs := map[string]nodebridge.TurnTool{"fs__read": {Name: "fs__read"}, "gh__issues": {Name: "gh__issues"}}
	got, why := acpTurnTools(kb, []string{"Bash", "gh__issues", "fs__read", "gone__x", "fs__read"}, "", defs, "")
	if why != "" || !reflect.DeepEqual(got, []string{"gh__issues", "fs__read"}) {
		t.Fatalf("%v %q", got, why)
	}
	if got, why = acpTurnTools(kb, []string{"Bash"}, "", nil, "the MCP servers are Node's"); why != "" || len(got) != 0 || got == nil {
		t.Fatalf("no MCP key: %v %q", got, why)
	}
	if _, why = acpTurnTools(kb, []string{"fs__read"}, "", nil, "the MCP servers are Node's"); why == "" {
		t.Fatal("MCP defs missing")
	}
	if _, why = acpTurnTools(kb, nil, "bad keys", defs, ""); why != "bad keys" {
		t.Fatalf("keys why: %q", why)
	}
	if got, why = acpTurnTools(g279c2Obj(t, `{"acp":true,"noTools":true}`), nil, "x", nil, ""); why != "" || len(got) != 0 {
		t.Fatalf("noTools: %v %q", got, why)
	}
}
