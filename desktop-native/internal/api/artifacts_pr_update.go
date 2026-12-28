package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// A fork's push remote need not own the PR's base. An empty rebase target
// would instead use the project's or the user's default branch.
func (c *Client) ArtUpdatePR(ctx context.Context, id string, pr ArtPRInfo) (*ArtRebaseResult, error) {
	remotes, err := c.ArtGitRemotes(ctx, id)
	if err != nil {
		return nil, err
	}
	remote, onto := pr.rebaseTarget(remotes)
	if onto == "" {
		return nil, errors.New("No matching Git remote for the pull request's base branch.")
	}
	if err := c.do(ctx, http.MethodPost, artWS(id)+"/git/fetch", map[string]any{"remote": remote}, nil); err != nil {
		return nil, errors.New("Could not fetch the pull request's base branch.")
	}
	result, err := c.ArtGitRebase(ctx, id, onto)
	if err == nil && !result.Success && !result.HasConflicts {
		return nil, errors.New("Could not rebase onto the pull request's base branch.")
	}
	return result, err
}

func (pr ArtPRInfo) rebaseTarget(remotes []ArtGitRemote) (string, string) {
	u, err := url.Parse(pr.URL)
	if err != nil || u.Hostname() == "" || pr.BaseRefName == "" {
		return "", ""
	}
	repo, _, ok := strings.CutLast(u.Path, "/pull/")
	if !ok || repo == "" {
		return "", ""
	}
	for _, remote := range remotes {
		raw := remote.FetchURL
		if !strings.Contains(raw, "://") {
			// Git also accepts scp-style addresses such as git@host:owner/repo.git.
			host, path, ok := strings.Cut(raw, ":")
			if !ok || strings.Contains(host, "/") {
				continue
			}
			raw = "ssh://" + host + "/" + path
		}
		fetch, err := url.Parse(raw)
		if err != nil || !sameGitHost(fetch, u.Hostname()) {
			continue
		}
		path := strings.TrimSuffix(strings.TrimSuffix(fetch.Path, "/"), ".git")
		if remote.Name != "" && strings.EqualFold(path, repo) {
			return remote.Name, "refs/remotes/" + remote.Name + "/" + pr.BaseRefName
		}
	}
	return "", ""
}

// sameGitHost reports whether a remote's address is on host. An SSH address
// may name it by an alias of the user's SSH settings, which has no dot, or by
// the name for SSH over port 443 (ssh.github.com).
func sameGitHost(remote *url.URL, host string) bool {
	h := remote.Hostname()
	if strings.EqualFold(h, host) {
		return true
	}
	return remote.Scheme == "ssh" && (h != "" && !strings.Contains(h, ".") || strings.EqualFold(h, "ssh."+host))
}
