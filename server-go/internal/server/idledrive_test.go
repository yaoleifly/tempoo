package server

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestIdleFrameWhy(t *testing.T) {
	for _, c := range []struct {
		frame, want string
	}{
		{`{"type":"generate_response","data":{"threadId":"t","userMessage":{"parts":[]}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","regenerate":false,"source":""}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","retryOfMessageId":"m"}}`, ""}, // G26
		{`{"type":"generate_response","data":{"threadId":"t","regenerate":true,"replaceMessageId":"u"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","source":"cron"}}`, ""},     // G27
		{`{"type":"generate_response","data":{"threadId":"t","source":"telegram"}}`, ""}, // G220
		{`{"type":"generate_response","data":{"threadId":"t","source":"team"}}`, "source"},
		{`{"type":"generate_response","data":{"threadId":"t","source":"goal","goalStart":true}}`, ""},                                // G27 slice 2
		{`{"type":"generate_response","data":{"threadId":"t","userMessage":null,"source":"steering-followup","goSettle":true}}`, ""}, // G27 slice 3
		{`{"type":"generate_response","data":{"threadId":"t","noTools":true}}`, "noTools"},
		{`{"type":"generate_response","data":{"threadId":"t","source":"thread-send","ephemeralContext":"note"}}`, ""}, // G27 slice 5
		{`{"type":"generate_response","data":{"threadId":"t","ephemeralContext":["note"]}}`, "ephemeralContext"},
		{`{"type":"generate_response","data":{"threadId":"t","ephemeralModel":"p:x"}}`, "ephemeralModel"},
		{`{"type":"generate_response","data":{"threadId":"t","fromQuickChat":true}}`, ""}, // G27 slice 4: idleQuickChat
		{`{"type":"generate_response"}`, "no data"},
	} {
		if got := idleFrameWhy([]byte(c.frame)); got != c.want {
			t.Errorf("%s: %q, want %q", c.frame, got, c.want)
		}
	}
}

func TestIdleWorkspaceWhy(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, workspace_id TEXT, enable_artifacts INTEGER, artifact_workspace_id TEXT, metadata TEXT)`,
		`CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT, remote_host_id TEXT, auto_worktree INTEGER NOT NULL DEFAULT 0, is_worktree INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL)`,
		`INSERT INTO workspaces VALUES ('local', '/p', NULL, 0, 0), ('remote', '/r', 'h1', 0, 0), ('auto', '/a', NULL, 1, 0),
			('wt', '/w', NULL, 1, 1), ('nopath', '', NULL, 0, 0), ('rauto', '/ra', 'h1', 1, 0), ('rnopath', '', 'h1', 0, 0)`,
		`INSERT INTO chat_threads VALUES ('plain', 'local', 0, NULL, '{}'), ('none', NULL, 0, NULL, '{}'),
			('remote', 'remote', 0, NULL, '{}'), ('nopath', 'nopath', 0, NULL, '{}'),
			('auto1', 'auto', 0, NULL, '{}'), ('auto2', 'auto', 0, NULL, '{}'), ('autooff', 'auto', 0, NULL, '{"useWorktree":false}'),
			('askwt', 'local', 0, NULL, '{"useWorktree":true}'), ('wt', 'wt', 0, NULL, '{}'),
			('art', 'remote', 1, 'local', '{}'), ('artnone', 'local', 1, 'nopath', '{}'),
			('rauto', 'rauto', 0, NULL, '{}'), ('rnopath', 'rnopath', 0, NULL, '{}')`,
		`INSERT INTO chat_messages VALUES ('m1', 'auto1'), ('m2', 'auto2'), ('m3', 'auto2'), ('m4', 'autooff'), ('m5', 'askwt')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	const provision = idleNoWorkspace
	for id, want := range map[string]string{
		"plain":   "",
		"none":    provision,
		"remote":  "", // G223: Go's turn; no worktree on the host
		"rauto":   "",
		"rnopath": "a remote workspace",
		"nopath":  provision,
		"auto1":   "an auto worktree for the first message",
		"auto2":   "", // not the first message
		"autooff": "", // the thread said no
		"askwt":   "an auto worktree for the first message",
		"wt":      "", // a worktree already
		"art":     "", // artifacts mode: its workspace, local
		"artnone": provision,
	} {
		if got := s.idleWorkspaceWhy(context.Background(), db, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	t.Setenv("ALMA_NODE_IDLE_REMOTE", "1")
	if got := s.idleWorkspaceWhy(context.Background(), db, "remote"); got != "a remote workspace" {
		t.Errorf("kill switch: %q", got)
	}
}

func TestIdleMessageText(t *testing.T) {
	for frame, want := range map[string]string{
		`{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[{"type":"text","text":"a"},{"type":"file","url":"x"},{"type":"text","text":"b"}]}}}`: "a\nb",
		`{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[{"type":"text","text":5}]}}}`:                                                        "",
		`{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[{"type":"text","text":"a"},null]}}}`:                                                 "", // part.type on null throws
		`{"type":"generate_response","data":{"userMessage":{"role":"user","parts":"hi"}}}`:                                                                              "", // .filter throws
		`{"type":"generate_response","data":{"userMessage":{"role":"user"}}}`:                                                                                           "",
		`{"type":"generate_response","data":{}}`: "",
	} {
		if got := idleMessageText([]byte(frame)); got != want {
			t.Errorf("%s: %q, want %q", frame, got, want)
		}
	}
}

// G26: the WS handler's retryNamesTrailingUserMessage.
func TestTrailingUserMessage(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, metadata TEXT)`,
		`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, message TEXT)`,
		`INSERT INTO chat_threads VALUES ('t', '{"activePath":["u1","a1","u2"]}'), ('o', '{"activePath":["x"]}'), ('n', NULL)`,
		`INSERT INTO chat_messages VALUES ('u1', 't', '{"role":"user"}'), ('a1', 't', '{"role":"assistant"}'), ('u2', 't', '{"role":"user"}'),
			('x', 'o', '{"role":"user"}'), ('y', 'n', '{"role":"user"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		thread, row string
		want        bool
	}{
		{"t", "u2", true}, {"t", "u1", false}, {"t", "a1", false}, {"t", "x", false}, {"t", "gone", false}, {"n", "y", false}, {"o", "x", true},
	} {
		got, why := trailingUserMessage(context.Background(), db, c.thread, c.row)
		if got != c.want || why != "" {
			t.Errorf("%s/%s: %v %q", c.thread, c.row, got, why)
		}
	}
}

// The folder a turn works in: its workspace, the artifact workspace when that
// is on, nothing for a remote one or none.
func TestIdleFolder(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT, workspace_id TEXT, enable_artifacts INTEGER DEFAULT 0, artifact_workspace_id TEXT);
CREATE TABLE workspaces (id TEXT, path TEXT, remote_host_id TEXT);
INSERT INTO workspaces VALUES ('w', '/w', NULL), ('a', '/a', ''), ('r', '/r', 'host');
INSERT INTO chat_threads VALUES ('t', 'w', 0, 'a'), ('art', 'w', 1, 'a'), ('noart', 'w', 1, NULL), ('remote', 'r', 0, NULL), ('none', NULL, 0, NULL)`)
	for id, want := range map[string]string{"t": "/w", "art": "/a", "noart": "/w", "remote": "", "none": "", "gone": ""} {
		if got := idleFolder(context.Background(), db, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}
