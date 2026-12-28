package herdr

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// WorkspaceFolders reads what project.ts workspaceFolders reads: the
// workspace's checkout, else its repo, else the folder most of its panes
// are in; a label falls back to the id; odd entries are passed over.
func TestWorkspaceFolders(t *testing.T) {
	snap, err := jsonx.Parse([]byte(`{
		"workspaces": [
			{"workspace_id": "w1", "label": "App", "worktree": {"checkout_path": "/code/app-wt/", "repo_root": "/code/app"}},
			{"workspace_id": "w2", "label": "", "worktree": {"repo_root": "/code/lib"}},
			{"workspace_id": "w3", "label": "Panes", "worktree": null},
			{"workspace_id": "w4", "label": "Empty"},
			{"workspace_id": "hc:sp1", "label": "project", "folder": "/code/project/"},
			{"label": "no id"},
			7
		],
		"panes": [
			{"workspace_id": "w3", "cwd": "/tmp/a"},
			{"workspace_id": "w3", "cwd": "/tmp/b/"},
			{"workspace_id": "w3", "cwd": "/tmp/b"},
			{"workspace_id": "w4", "cwd": null},
			{"workspace_id": "hc:sp1", "cwd": "/code/project/output"},
			"odd"
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	got := WorkspaceFolders(snap)
	want := []WorkspaceFolder{
		{ID: "w1", Label: "App", Folder: "/code/app-wt", Repo: "/code/app"},
		{ID: "w2", Label: "w2", Folder: "/code/lib", Repo: "/code/lib"},
		{ID: "w3", Label: "Panes", Folder: "/tmp/b"},
		{ID: "w4", Label: "Empty", Folder: ""},
		{ID: "hc:sp1", Label: "project", Folder: "/code/project"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if WorkspaceFolders(nil) != nil || WorkspaceFolders("x") != nil {
		t.Fatal("not a snapshot: no workspaces")
	}
}
