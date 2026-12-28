package workspaces

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

// A project's threadCount is the API-visible chats in the project and in
// every worktree below it; hidden bot lanes and other projects stay out.
func TestShownProjectThreadCountIncludesWorktrees(t *testing.T) {
	db := routetest.DB(t, `
CREATE TABLE workspaces (
  id TEXT PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL,
  parent_workspace_id TEXT
);
CREATE TABLE chat_threads (
  id TEXT PRIMARY KEY, workspace_id TEXT, metadata TEXT
);
INSERT INTO workspaces VALUES
 ('p', '/repo', 'repo', NULL),
 ('wt', '/wt', 'wt', 'p'),
 ('nested', '/nested', 'nested', 'wt'),
 ('other', '/other', 'other', NULL);
INSERT INTO chat_threads VALUES
 ('main', 'p', NULL),
 ('worktree', 'wt', NULL),
 ('nested', 'nested', NULL),
 ('lane', 'wt', '{"botLane":{"botId":"bot"}}'),
 ('elsewhere', 'other', NULL);`)
	n, err := shownProjectThreadCount(context.Background(), db, "p")
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("project threadCount = %d, want 3", n)
	}
}
