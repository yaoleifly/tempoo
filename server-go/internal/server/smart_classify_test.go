package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestCollectAlmaSmartSessions(t *testing.T) {
	db := routetest.DB(t, `
		PRAGMA journal_mode = MEMORY;
		PRAGMA synchronous = OFF;
		CREATE TABLE workspaces (id TEXT PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, workspace_id TEXT, is_incognito INTEGER DEFAULT 0, metadata TEXT DEFAULT '{}', updated_at TEXT NOT NULL);
		CREATE TABLE thread_briefs (thread_id TEXT PRIMARY KEY, brief TEXT NOT NULL);
		CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, message TEXT NOT NULL, created_at TEXT NOT NULL);
		INSERT INTO workspaces (id, name) VALUES ('w1', 'Alma');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t1', 'Fix WS reconnect', 'w1', 0, '{"labels":["bug"]}', '2026-12-29T01:00:00Z');
		INSERT INTO thread_briefs (thread_id, brief) VALUES ('t1', 'Investigating dropped websocket pings');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t2', 'Travel plan', NULL, 0, '{}', '2026-12-29T02:00:00Z');
		INSERT INTO chat_messages (id, thread_id, message, created_at) VALUES ('m1', 't2', '{"role":"user","content":"Plan a 4-day trip to Kyoto"}', '2026-12-29T01:50:00Z');
		INSERT INTO chat_messages (id, thread_id, message, created_at) VALUES ('m2', 't2', '{"role":"assistant","content":"Sure!"}', '2026-12-29T01:51:00Z');
		INSERT INTO chat_messages (id, thread_id, message, created_at) VALUES ('m3', 't2', '{"role":"user","parts":[{"type":"text","text":"Add ramen spots near Gion"}]}', '2026-12-29T01:55:00Z');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t_arch', 'Old', NULL, 0, '{"gtdStatus":"archived"}', '2026-12-29T03:00:00Z');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t_inc', 'Secret', NULL, 1, '{}', '2026-12-29T03:00:00Z');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t_side', 'Side', NULL, 0, '{"sideChat":{"pane":"p1"}}', '2026-12-29T03:00:00Z');
		INSERT INTO chat_threads (id, title, workspace_id, is_incognito, metadata, updated_at) VALUES ('t_bot', 'Bot DM', NULL, 0, '{"botDm":{"botId":"b1"}}', '2026-12-29T03:00:00Z');
	`)

	s := &Server{db: db}
	sessions, active, err := s.collectAlmaSmartSessions(context.Background())
	if err != nil {
		t.Fatalf("collectAlmaSmartSessions failed: %v", err)
	}
	if len(sessions) != 2 || len(active) != 2 {
		t.Fatalf("want 2 active sessions, got %d / %d: %+v", len(sessions), len(active), sessions)
	}
	// Ordered by updated_at DESC: t2 first, then t1.
	if sessions[0].ID != "t2" {
		t.Fatalf("expected t2 first, got %+v", sessions[0])
	}
	if sessions[0].Snippet != "Plan a 4-day trip to Kyoto / Add ramen spots near Gion" {
		t.Fatalf("unexpected t2 snippet: %q", sessions[0].Snippet)
	}
	if sessions[1].ID != "t1" || sessions[1].Workspace != "Alma" || sessions[1].Snippet != "Investigating dropped websocket pings" {
		t.Fatalf("unexpected t1 session: %+v", sessions[1])
	}
	if len(sessions[1].Labels) != 1 || sessions[1].Labels[0] != "bug" {
		t.Fatalf("expected bug label on t1, got %+v", sessions[1].Labels)
	}
}

func TestCollectHerdrSmartSessions(t *testing.T) {
	v, err := jsonx.Parse([]byte(`{
		"workspaces": [{"workspace_id":"w1","title":"Alma","cwd":"/src/alma"}],
		"tabs": [
			{"tab_id":"w1:t1","workspace_id":"w1","label":"shell 1"},
			{"tab_id":"w1:t2","workspace_id":"w1","label":"release"}
		],
		"panes": [
			{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","turn_title":"Implement smart sidebar","cwd":"/src/alma","last_active":2000},
			{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1","agent":"codex","terminal_title_stripped":"Publish TestFlight","cwd":"/src/alma/ios-native","last_active":1000}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	snap := v.(*jsonx.Object)
	sock := filepath.Join(t.TempDir(), "stub.sock")
	if err := os.WriteFile(sock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	fakeOld := &stubHerdrSnapBackend{sock: sock, snap: snap}
	rt := herdr.NewRuntime(herdr.RuntimeOptions{
		DataDir: t.TempDir(),
		Old:     fakeOld,
		NoCore:  true,
	})
	rt.Hub.Start()
	t.Cleanup(rt.Hub.Stop)
	rt.Hub.Check()

	collect := collectHerdrSmartSessions(rt)
	sessions, active, err := collect(context.Background())
	if err != nil {
		t.Fatalf("collect failed: %v", err)
	}
	if len(sessions) != 2 || len(active) != 2 {
		t.Fatalf("want 2 herdr sessions, got %d (%+v)", len(sessions), sessions)
	}
	if sessions[0].ID != "w1:t1" || sessions[0].Title != "Implement smart sidebar" || sessions[0].Workspace != "Alma" || sessions[0].Agent != "claude" {
		t.Fatalf("unexpected first herdr session: %+v", sessions[0])
	}
	if sessions[1].ID != "w1:t2" || sessions[1].Title != "release" || sessions[1].Agent != "codex" {
		t.Fatalf("unexpected second herdr session: %+v", sessions[1])
	}
}

type stubHerdrSnapBackend struct {
	sock string
	snap *jsonx.Object
}

func (b *stubHerdrSnapBackend) Socket() string     { return b.sock }
func (b *stubHerdrSnapBackend) SetSocket(s string) { b.sock = s }
func (b *stubHerdrSnapBackend) Sockets() []string  { return []string{b.sock} }
func (b *stubHerdrSnapBackend) Snapshot(context.Context) (*jsonx.Object, error) {
	return b.snap, nil
}
func (b *stubHerdrSnapBackend) Subscribe(func(string, *jsonx.Object), func(error)) func() {
	return func() {}
}
