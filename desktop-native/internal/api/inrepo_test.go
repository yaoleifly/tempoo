package api

import "testing"

// Only a workspace's git calls name the repository.
func TestInRepoPath(t *testing.T) {
	c := NewClient("http://127.0.0.1:1")
	if c.InRepo("") != c {
		t.Error("the workspace folder needs no other client")
	}
	in := c.InRepo("apps/my web")
	for path, want := range map[string]string{
		"/api/workspaces/w1/git/status":      "/api/workspaces/w1/git/status?repo=apps%2Fmy+web",
		"/api/workspaces/w1/git/log?limit=5": "/api/workspaces/w1/git/log?limit=5&repo=apps%2Fmy+web",
		"/api/workspaces/w1/files?path=a":    "/api/workspaces/w1/files?path=a",
		"/api/workspaces/w1":                 "/api/workspaces/w1",
		"/api/settings":                      "/api/settings",
	} {
		if got := in.inRepoPath(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
		if got := c.inRepoPath(path); got != path {
			t.Errorf("without one, %s: %s", path, got)
		}
	}
}
