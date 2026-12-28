package workspaces

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// TestG387FakeSSH is the ssh the G387 test spawns (this test binary): it
// logs the remote script and prints a staged diff. It does nothing unless
// G387_FAKE_SSH is set.
func TestG387FakeSSH(t *testing.T) {
	logPath := os.Getenv("G387_FAKE_SSH")
	if logPath == "" {
		t.Skip("the G387 test's fake ssh")
	}
	script := os.Args[len(os.Args)-1]
	f, _ := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, script)
	f.Close()
	fmt.Print("diff --git a/x.go b/x.go\n+remote change\n")
	os.Exit(0)
}

// G387: a remote workspace's AI commit message reads the staged diff on its
// host over ssh in Go instead of deferring the whole route.
func TestG387RemoteCommitMessage(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())
	t.Setenv("ALMA_NODE_REMOTE_GIT", "")
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	llm := mockllm.New()
	t.Cleanup(llm.Close)
	db := prCheckoutDB(t)
	for _, q := range []string{
		`CREATE TABLE remote_hosts (id TEXT PRIMARY KEY)`,
		`CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]',
 available_models TEXT NOT NULL DEFAULT '[]', api_key TEXT NOT NULL, base_url TEXT, api_version TEXT, is_response_api INTEGER,
 use_max_completion_tokens INTEGER, custom_headers TEXT, enabled INTEGER NOT NULL DEFAULT 1, acp_args TEXT,
 acp_mcp_server_ids TEXT, acp_model_mapping TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT)`,
		`CREATE TABLE aux_usage_records (id TEXT PRIMARY KEY, purpose TEXT NOT NULL, model TEXT, provider_id TEXT, thread_id TEXT,
 date TEXT NOT NULL, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
 cached_input_tokens INTEGER NOT NULL DEFAULT 0, cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
 reasoning_tokens INTEGER NOT NULL DEFAULT 0, total_tokens INTEGER NOT NULL DEFAULT 0, timestamp TEXT NOT NULL,
 created_at TEXT NOT NULL)`,
		`INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"toolModel":{"model":"p1:m1"},"git":{"commitInstructions":"Name the issue."}}')`,
		`INSERT INTO workspaces (id, path, name, remote_host_id, show_in_list, is_worktree, created_at, updated_at) VALUES ('r', '/srv/proj', 'p', 'h1', 1, 0, 'c', 'u')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P', 'custom', 'k', ?, 'c', 'u')`, llm.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	dbf := func() *sql.DB { return db }
	s := &Service{DB: dbf, Gen: &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf},
		Internal: ai.Internal{RetrySleep: func(context.Context, time.Duration) error { return nil }}}}
	s.RemoteGit = func(hostID, cwd string) (func([]string) (string, []string), error) {
		return func(args []string) (string, []string) {
			script := "cd " + cwd + " && git " + strings.Join(args, " ")
			return os.Args[0], []string{"-test.run=^TestG387FakeSSH$", "u@h.example.invalid", script}
		}, nil
	}
	t.Setenv("G387_FAKE_SSH", logPath)
	r := router.New("")
	s.Register(r)
	llm.Enqueue(mockllm.Reply{Text: "  'feat: remote change'\n"})
	if got := jsonx.MarshalString(routetest.Obj(t, r, http.MethodPost, "/api/workspaces/r/git/generate-commit-message", `{}`, 200)); got != `{"message":"feat: remote change"}` {
		t.Errorf("message %s", got)
	}
	reqs := llm.RequestsOf(mockllm.KindChat)
	if len(reqs) != 1 || !strings.Contains(string(reqs[0].Body), "+remote change") || !strings.Contains(string(reqs[0].Body), "Name the issue.") {
		t.Errorf("model requests %d", len(reqs))
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "cd /srv/proj && git diff --cached") {
		t.Errorf("ssh log %q", b)
	}
	t.Setenv("ALMA_NODE_REMOTE_GIT", "1")
	if _, err := routetest.Do(t, r, http.MethodPost, "/api/workspaces/r/git/generate-commit-message", `{}`); httpx.DeferWhy(err) != "remote workspace git" || !errors.Is(err, errDefer) {
		t.Errorf("kill switch: %v", err)
	}
}
