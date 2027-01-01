package herdr

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

// The cases of electron/herdr/default-agent.test.ts, read through the
// database as server.ts's defaultAgent reads them.

const defaultAgentSchema = `
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]',
	available_models TEXT NOT NULL DEFAULT '[]', api_key TEXT NOT NULL DEFAULT '', base_url TEXT, api_version TEXT,
	is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT, image_generation_mode TEXT,
	api_format TEXT, acp_command TEXT, acp_args TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT,
	acp_api_provider_id TEXT, acp_model_mapping TEXT, acp_env TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT,
	enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT '');
INSERT INTO providers (id, name, type, acp_command, acp_args) VALUES
	('codex', 'Codex CLI (ACP)', 'acp', 'codex-acp', NULL),
	('codexNpx', 'Codex', 'acp', 'npx', '["-y","@zed-industries/codex-acp@0.9.0"]'),
	('codexPath', 'Codex', 'acp', 'C:\Users\me\AppData\Roaming\npm\codex-acp.cmd', NULL),
	('claude', 'Claude Code (ACP)', 'acp', 'claude-code-acp', NULL),
	('pi', 'pi', 'acp', '/usr/local/bin/pi-acp', NULL),
	('gemini', 'Gemini CLI', 'acp', 'gemini', '["--experimental-acp"]'),
	('openai', 'OpenAI', 'openai', NULL, NULL),
	('badArgs', 'Codex', 'acp', 'codex-acp', '{"a":1}'),
	('numArgs', 'Codex', 'acp', 'codex-acp', '[1]');`

func TestDefaultAgent(t *testing.T) {
	prev := agentInstalled
	agentInstalled = func(string) bool { return true }
	t.Cleanup(func() { agentInstalled = prev })
	db := routetest.DB(t, defaultAgentSchema)
	s := &Service{DB: func() *sql.DB { return db }}
	set := func(data string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, data); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.defaultAgent(context.Background()); got != "claude" {
		t.Fatalf("no settings row: %q", got)
	}
	for _, c := range []struct{ data, want string }{
		{`{}`, "claude"},
		{`{"chat":{}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":null}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":""}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"  "}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"__auto__"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"__claude_code__"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"__builtin__"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"codex"}}`, "codex"},
		{`{"chat":{"coderAgentProviderId":" codexNpx "}}`, "codex"},
		{`{"chat":{"coderAgentProviderId":"codexPath"}}`, "codex"},
		{`{"chat":{"coderAgentProviderId":"claude"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"pi"}}`, "pi"},
		{`{"chat":{"coderAgentProviderId":"gemini"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"openai"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"gone"}}`, "claude"},
		{`{"chat":{"coderAgentProviderId":"badArgs"}}`, "claude"}, // [...{}] throws
		{`{"chat":{"coderAgentProviderId":"numArgs"}}`, "claude"}, // (1).trim throws
		{`{"chat":{"coderAgentProviderId":7}}`, "claude"},
		{`{"chat":"x"}`, "claude"},
		{`[1]`, "claude"},
		{`not json`, "claude"},
	} {
		set(c.data)
		if got := s.defaultAgent(context.Background()); got != c.want {
			t.Errorf("%s: %q, want %q", c.data, got, c.want)
		}
	}
	if got := (&Service{}).defaultAgent(context.Background()); got != "claude" {
		t.Fatalf("no db: %q", got)
	}
}

// TestDefaultAgentInstalled: with nothing picked, a computer without Claude
// Code opens the agent it has (Discord: 纷扰).
func TestDefaultAgentInstalled(t *testing.T) {
	db := routetest.DB(t, defaultAgentSchema)
	s := &Service{DB: func() *sql.DB { return db }}
	prev := agentInstalled
	t.Cleanup(func() { agentInstalled = prev })
	only := func(have ...string) func(string) bool {
		return func(a string) bool { return slices.Contains(have, a) }
	}
	set := func(data string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, data); err != nil {
			t.Fatal(err)
		}
	}
	agentInstalled = only("agy")
	if got := s.defaultAgent(context.Background()); got != "agy" {
		t.Fatalf("no settings row, only agy: %q", got)
	}
	for _, c := range []struct {
		data string
		have []string
		want string
	}{
		{`{}`, []string{"agy", "pi", "codex"}, "codex"},
		{`{"chat":{"coderAgentProviderId":"__auto__"}}`, []string{"agy", "pi"}, "pi"},
		{`{"chat":{"coderAgentProviderId":"__auto__"}}`, []string{"agy"}, "agy"},
		{`{"chat":{"coderAgentProviderId":"__auto__"}}`, []string{"claude", "agy"}, "claude"},
		{`{"chat":{"coderAgentProviderId":"__auto__"}}`, nil, "claude"},
		{`{"chat":{"coderAgentProviderId":"__claude_code__"}}`, []string{"agy"}, "claude"},
		{`{"chat":{"coderAgentProviderId":"gemini"}}`, []string{"agy"}, "agy"},
		{`{"chat":{"coderAgentProviderId":"gone"}}`, []string{"codex"}, "codex"},
		{`{"chat":{"coderAgentProviderId":"pi"}}`, []string{"agy"}, "pi"},
		{`{"chat":{"coderAgentProviderId":"badArgs"}}`, []string{"agy"}, "claude"},
	} {
		agentInstalled = only(c.have...)
		set(c.data)
		if got := s.defaultAgent(context.Background()); got != c.want {
			t.Errorf("%s with %v: %q, want %q", c.data, c.have, got, c.want)
		}
	}
}

func TestHerdrAgentForAcpCommand(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		want string
	}{
		{"codex-acp", nil, "codex"},
		{"npx", []string{"-y", "@zed-industries/codex-acp"}, "codex"},
		{"acp-extension-claude", nil, "claude"},
		{"CODEX.EXE", nil, "codex"},
		{"agy", []string{"acp"}, "agy"},
		{"gemini", []string{"--experimental-acp"}, ""},
		{"", nil, ""},
	} {
		if got := herdrAgentForAcpCommand(c.cmd, c.args); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.cmd, c.args, got, c.want)
		}
	}
}

// Settings → General's "Start Claude Code and Codex without permission
// prompts" reaches the agents the server starts too (Discord: 毛丁).
func TestSkipPermissions(t *testing.T) {
	db := routetest.DB(t, defaultAgentSchema)
	s := &Service{DB: func() *sql.DB { return db }}
	ctx := context.Background()
	if s.skipPermissions(ctx) {
		t.Fatal("no settings row: on")
	}
	for _, c := range []struct {
		data string
		want bool
	}{
		{`{}`, false},
		{`{"general":{}}`, false},
		{`{"general":{"herdrSkipPermissions":"yes"}}`, false},
		{`{"general":{"herdrSkipPermissions":false}}`, false},
		{`{"general":{"herdrSkipPermissions":true}}`, true},
	} {
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, c.data); err != nil {
			t.Fatal(err)
		}
		if got := s.skipPermissions(ctx); got != c.want {
			t.Errorf("%s: %v, want %v", c.data, got, c.want)
		}
	}
	for _, c := range []struct {
		agent      string
		args, want []string
	}{
		{"claude", nil, []string{"--dangerously-skip-permissions"}},
		{"claude", []string{"--model", "opus"}, []string{"--dangerously-skip-permissions", "--model", "opus"}},
		{"claude", []string{"--permission-mode", "plan"}, []string{"--permission-mode", "plan"}},
		{"claude", []string{"--dangerously-skip-permissions"}, []string{"--dangerously-skip-permissions"}},
		{"codex", []string{"--no-daemon"}, []string{"--dangerously-bypass-approvals-and-sandbox", "--no-daemon"}},
		{"codex", []string{"--yolo"}, []string{"--yolo"}},
		{"codex", []string{"--full-auto"}, []string{"--full-auto"}},
		{"codex", []string{"--sandbox=read-only"}, []string{"--sandbox=read-only"}},
		{"codex", []string{"-a", "never"}, []string{"-a", "never"}},
		{"agy", []string{"--model", "m1"}, []string{"--dangerously-skip-permissions", "--model", "m1"}},
		{"agy", []string{"--mode", "plan"}, []string{"--mode", "plan"}},
		{"omp", []string{"--model", "x"}, []string{"--auto-approve", "--model", "x"}},
		{"omp", []string{"--approval-mode", "always-ask"}, []string{"--approval-mode", "always-ask"}},
		{"pi", []string{"--model", "x"}, []string{"--approve", "--model", "x"}},
		{"pi", []string{"--no-approve"}, []string{"--no-approve"}},
		{"opencode", []string{"--standalone"}, []string{"--auto", "--standalone"}},
		{"grok", []string{"-m", "grok-4.7"}, []string{"--always-approve", "-m", "grok-4.7"}},
		{"devin", []string{"--model", "opus"}, []string{"--permission-mode", "dangerous", "--model", "opus"}},
		{"devin", []string{"--permission-mode", "auto"}, []string{"--permission-mode", "auto"}},
		{"amp", []string{"-m", "high"}, []string{"--dangerously-allow-all", "-m", "high"}},
		{"gemini", []string{"-m", "g3"}, []string{"--yolo", "-m", "g3"}},
		{"hermes", []string{"-m", "m1"}, []string{"--yolo", "-m", "m1"}},
		{"hermes", []string{"--yolo"}, []string{"--yolo"}},
		{"unknown", []string{"--model", "x"}, []string{"--model", "x"}},
	} {
		if got := withSkipPermissions(c.agent, c.args); !slices.Equal(got, c.want) {
			t.Errorf("%s %v: %v, want %v", c.agent, c.args, got, c.want)
		}
	}
}

// TestHerdrAgentForCodeBuddy: the CodeBuddy provider picked as the coding
// agent opens CodeBuddy (X: @wsyfree).
func TestHerdrAgentForCodeBuddy(t *testing.T) {
	for _, c := range [][]string{
		{"codebuddy", "--acp"},
		{"/opt/homebrew/bin/codebuddy", "--acp"},
		{"npx", "-y", "@tencent-ai/codebuddy-code@latest", "--acp"},
	} {
		if got := herdrAgentForAcpCommand(c[0], c[1:]); got != "codebuddy" {
			t.Errorf("%v: %q", c, got)
		}
	}
}
