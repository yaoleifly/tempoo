package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A worktree chat stays under its project in the sidebar; read state affects
// only the unread dot/filter, not project grouping. The project is never an
// empty group while only its worktree has chats.
func TestSidebarGroupsWorktreeThreadsWithProject(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	project, worktree := "project", "worktree"
	a.sb.workspaces = []api.Workspace{
		{ID: project, Name: "system-backend", Path: "/repo", CreatedAt: at, UpdatedAt: at},
		{ID: worktree, Name: "system-backend (concerned-falcon)", Path: "/wt", IsWorktree: true,
			ParentWorkspaceID: &project, CreatedAt: at, UpdatedAt: at},
	}
	a.threads = []api.Thread{{ID: "t1", Title: "review", WorkspaceID: &worktree, UpdatedAt: at}}
	a.threadsReady = true
	a.sb.projKey = sbProjKey{}
	a.sb.proj.rev++
	a.sbProjBuild()
	if len(a.sb.proj.groups) != 1 || a.sb.proj.groups[0].id != project {
		t.Fatalf("groups %+v, want only project", a.sb.proj.groups)
	}
	g := a.sb.proj.groups[0]
	if len(g.threads) != 1 || a.sbThread(g.threads[0]).ID != "t1" {
		t.Fatalf("project threads %v, want t1", g.threads)
	}
}
