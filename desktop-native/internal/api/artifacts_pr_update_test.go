package api

import "testing"

func TestUpdatePRUsesTheBaseRepository(t *testing.T) {
	pr := ArtPRInfo{URL: "https://github.com/upstream/project/pull/17", BaseRefName: "stable/v2"}
	for _, fetch := range []string{"git@github.com:upstream/project.git", "https://github.com/Upstream/Project", "ssh://git@github.com/upstream/project.git", "git@github-work:upstream/project.git", "ssh://git@ssh.github.com:443/upstream/project.git"} {
		remotes := []ArtGitRemote{
			{Name: "origin", FetchURL: "https://github.com/team/project.git", PushURL: fetch},
			{Name: "mirror", FetchURL: "https://example.org/upstream/project.git"},
			{Name: "source", FetchURL: fetch},
		}
		remote, onto := pr.rebaseTarget(remotes)
		if remote != "source" || onto != "refs/remotes/source/stable/v2" {
			t.Errorf("%s: got fetch %q and rebase %q", fetch, remote, onto)
		}
		if _, onto := pr.rebaseTarget(remotes[:2]); onto != "" {
			t.Errorf("without the base repository, would rebase on %q", onto)
		}
	}
}
