package server

import (
	"context"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/internal/acphost"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestCodexEphemeral: each scene has its own switch, a thread's scene is a
// scheduled run (or the heartbeat's thread) or a chat, and only Codex is
// asked; the turn's and the summariser's session configs both carry it.
func TestCodexEphemeral(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin := t.TempDir(), t.TempDir()
	old := acpPrepHost
	acpPrepHost = func() acpsession.Host {
		return acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return map[string]string{"PATH": bin}[k] }}
	}
	t.Cleanup(func() { acpPrepHost = old })
	db := routetest.DB(t, g279c2cSchema+`
ALTER TABLE chat_threads ADD COLUMN title TEXT;
ALTER TABLE chat_threads ADD COLUMN metadata TEXT;
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT);
INSERT INTO app_settings VALUES ('default', '{}');
INSERT INTO chat_threads (id, title, metadata) VALUES
 ('chat', 'Fix the build', '{}'),
 ('bare', 'No metadata', NULL),
 ('cron', 'Morning news', '{"isCron":true,"cronJobId":"j1"}'),
 ('oldcron', '⏰ Cron: Morning news', NULL),
 ('beat', '💓 Heartbeat', '{}');
INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_args, enabled, created_at, updated_at) VALUES
 ('codex', 'Codex', 'acp', '[]', '[{"id":"m1"}]', '', 'codex-acp', NULL, 1, 'x', 'x'),
 ('npx', 'Codex', 'acp', '[]', '[{"id":"m1"}]', '', 'npx', '["-y","@agentclientprotocol/codex-acp"]', 1, 'x', 'x'),
 ('cursor', 'Cursor', 'acp', '[]', '[{"id":"m1"}]', '', 'cursor-agent', NULL, 1, 'x', 'x');
`)
	ctx := context.Background()
	set := func(js string) { mustExec(t, db, `UPDATE app_settings SET settings_data = ?`, js) }
	const both = `{"chat":{"codexEphemeralChats":true,"codexEphemeralScheduled":true}}`
	for _, tc := range []struct {
		settings, on string // on: the threads whose sessions are not saved
	}{
		{`{}`, ""},
		{`{"chat":{"codexEphemeralChats":true},"heartbeat":{"threadId":"beat"}}`, "chat bare gone "},
		{`{"chat":{"codexEphemeralScheduled":true},"heartbeat":{"threadId":"beat"}}`, "cron oldcron beat "},
		{`{"chat":{"codexEphemeralScheduled":true}}`, "cron oldcron "},
		{both, "chat bare cron oldcron beat gone "},
	} {
		set(tc.settings)
		for _, p := range []string{"codex", "npx"} {
			got := ""
			for _, id := range []string{"chat", "bare", "cron", "oldcron", "beat", "gone"} {
				if codexEphemeral(ctx, db, id, g279c2cRow(t, db, p)) {
					got += id + " "
				}
			}
			if got != tc.on {
				t.Errorf("%s, %s: %q, want %q", p, tc.settings, got, tc.on)
			}
		}
		if codexEphemeral(ctx, db, "cron", g279c2cRow(t, db, "cursor")) {
			t.Errorf("cursor-agent asked: %s", tc.settings)
		}
	}

	s := &Server{cfg: Config{PublicPort: 23001}}
	s.ACP = &acphost.Host{}
	set(`{"chat":{"codexEphemeralScheduled":true}}`)
	for id, want := range map[string]bool{"chat": false, "cron": true} {
		a, why := s.acpSummaryACP(ctx, db, id, "codex", "m1", nil)
		if why != "" {
			t.Fatal(why)
		}
		if a.Config.Ephemeral != want {
			t.Errorf("summary for %s: ephemeral %v", id, a.Config.Ephemeral)
		}
	}
	// The slash menu opens the thread's agent before its first turn does.
	for id, want := range map[string]bool{"chat": false, "cron": true} {
		c, ok := acpCommandsConfig(ctx, db, id, g279c2cRow(t, db, "codex"), s.acpConfigDeps(db).MCPServer, acpPrepHost(), func() (string, error) { return home, nil })
		if !ok || c.Ephemeral != want {
			t.Errorf("commands for %s: ok %v, ephemeral %v", id, ok, c.Ephemeral)
		}
	}
}
