package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The Projects settings tab's routes (electron/server.ts: workspaces,
// remote hosts, pinned references, reference search).

// WSWorkspace is a project row (src/services/workspaceApiClient.ts
// Workspace).
type WSWorkspace struct {
	ID                     string  `json:"id"`
	Path                   string  `json:"path"`
	Name                   string  `json:"name"`
	RemoteHostID           *string `json:"remoteHostId,omitempty"`
	IsTemporary            bool    `json:"isTemporary"`
	ShowInList             bool    `json:"showInList"`
	IsWorktree             bool    `json:"isWorktree,omitempty"`
	WorktreeBranch         *string `json:"worktreeBranch,omitempty"`
	AutoWorktree           bool    `json:"autoWorktree,omitempty"`
	AutoWorktreeBaseBranch *string `json:"autoWorktreeBaseBranch,omitempty"`
	IsDefault              bool    `json:"isDefault,omitempty"`
}

// WSRemoteHostStatus is a host's last connection check.
type WSRemoteHostStatus struct {
	State     string `json:"state"`
	LatencyMs *int   `json:"latencyMs,omitempty"`
	Error     string `json:"error,omitempty"`
}

// WSRemoteHost is a registered SSH host.
type WSRemoteHost struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	SSHTarget      string              `json:"sshTarget"`
	Source         string              `json:"source"`
	Status         *WSRemoteHostStatus `json:"status,omitempty"`
	WorkspaceCount int                 `json:"workspaceCount,omitempty"`
}

// WSSshConfigHost is an unregistered ~/.ssh/config alias.
type WSSshConfigHost struct {
	Alias    string `json:"alias"`
	Hostname string `json:"hostname,omitempty"`
	User     string `json:"user,omitempty"`
}

// WSHostTest is POST /api/remote-hosts/:id/test.
type WSHostTest struct {
	OK        bool   `json:"ok"`
	LatencyMs *int   `json:"latencyMs,omitempty"`
	Error     string `json:"error,omitempty"`
}

// WSDirEntry is one entry of a remote directory listing.
type WSDirEntry struct {
	Name        string `json:"name"`
	IsDirectory bool   `json:"isDirectory"`
}

// WSBrowse is GET /api/remote-hosts/:id/browse.
type WSBrowse struct {
	Path    string       `json:"path"`
	Parent  *string      `json:"parent"`
	Entries []WSDirEntry `json:"entries"`
}

// WSPin is a project's pinned reference.
type WSPin struct {
	URI   string `json:"uri"`
	Label string `json:"label"`
}

// WSPins is the pinned-references response.
type WSPins struct {
	Own       []WSPin `json:"own"`
	Effective []WSPin `json:"effective"`
}

// WSRefCandidate is a reference search result.
type WSRefCandidate struct {
	URI      string `json:"uri"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
}

// WSError is an error response with the fields beside "error" the
// renderer reads (host, workspace, workspaceCount).
type WSError struct {
	Status         int
	Message        string
	Host           *WSRemoteHost
	Workspace      *WSWorkspace
	WorkspaceCount int
}

func (e *WSError) Error() string { return e.Message }

// wsDo is do keeping the error body's data.
func (c *Client) wsDo(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error          string        `json:"error"`
			Host           *WSRemoteHost `json:"host"`
			Workspace      *WSWorkspace  `json:"workspace"`
			WorkspaceCount int           `json:"workspaceCount"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		return &WSError{Status: resp.StatusCode, Message: e.Error, Host: e.Host, Workspace: e.Workspace, WorkspaceCount: e.WorkspaceCount}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// WSWorkspaces lists projects; hidden temporary ones too when asked.
func (c *Client) WSWorkspaces(ctx context.Context, includeHiddenTemporary bool) ([]WSWorkspace, error) {
	p := "/api/workspaces"
	if includeHiddenTemporary {
		p += "?includeHiddenTemporary=true"
	}
	var out []WSWorkspace
	return out, c.wsDo(ctx, http.MethodGet, p, nil, &out)
}

// WSCreateWorkspace adds a project; remoteHostID is "" for a local one.
func (c *Client) WSCreateWorkspace(ctx context.Context, path, name, remoteHostID string) (*WSWorkspace, error) {
	body := map[string]any{"path": path, "name": name}
	if remoteHostID != "" {
		body["remoteHostId"] = remoteHostID
	}
	var out WSWorkspace
	if err := c.wsDo(ctx, http.MethodPost, "/api/workspaces", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSUpdateWorkspace patches name, showInList, autoWorktree or
// autoWorktreeBaseBranch.
func (c *Client) WSUpdateWorkspace(ctx context.Context, id string, patch map[string]any) error {
	return c.wsDo(ctx, http.MethodPut, "/api/workspaces/"+url.PathEscape(id), patch, nil)
}

// SetWorkspaceFolders replaces the project's additional folders
// (PUT /api/workspaces/:id/additional-paths) and returns the project.
func (c *Client) SetWorkspaceFolders(ctx context.Context, id string, paths []string) (*Workspace, error) {
	if paths == nil {
		paths = []string{}
	}
	var out Workspace
	if err := c.wsDo(ctx, http.MethodPut, "/api/workspaces/"+url.PathEscape(id)+"/additional-paths", map[string]any{"paths": paths}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSDeleteWorkspace removes a project.
func (c *Client) WSDeleteWorkspace(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodDelete, "/api/workspaces/"+url.PathEscape(id), nil, nil)
}

// WSIsGitRepo reports whether the project is a git repository.
func (c *Client) WSIsGitRepo(ctx context.Context, id string) (bool, error) {
	var out struct {
		IsGitRepo bool `json:"isGitRepo"`
	}
	err := c.wsDo(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(id)+"/git/is-repo", nil, &out)
	return out.IsGitRepo, err
}

// WSPinnedReferences reads a project's pins.
func (c *Client) WSPinnedReferences(ctx context.Context, id string) (*WSPins, error) {
	var out WSPins
	if err := c.wsDo(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(id)+"/pinned-references", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSSetPinnedReferences replaces a project's own pins.
func (c *Client) WSSetPinnedReferences(ctx context.Context, id string, pins []WSPin) (*WSPins, error) {
	if pins == nil {
		pins = []WSPin{}
	}
	var out WSPins
	if err := c.wsDo(ctx, http.MethodPut, "/api/workspaces/"+url.PathEscape(id)+"/pinned-references", map[string]any{"pins": pins}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSSearchReferences is GET /api/refs/search scoped to a project.
func (c *Client) WSSearchReferences(ctx context.Context, query, workspaceID, timeZone string, limit int) ([]WSRefCandidate, error) {
	q := url.Values{}
	q.Set("q", query)
	if timeZone != "" {
		q.Set("timeZone", timeZone)
	}
	q.Set("lang", i18n.Language())
	if workspaceID != "" {
		q.Set("workspaceId", workspaceID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out struct {
		Results []WSRefCandidate `json:"results"`
	}
	err := c.wsDo(ctx, http.MethodGet, "/api/refs/search?"+q.Encode(), nil, &out)
	return out.Results, err
}

// WSRemoteHosts lists registered SSH hosts.
func (c *Client) WSRemoteHosts(ctx context.Context) ([]WSRemoteHost, error) {
	var out []WSRemoteHost
	return out, c.wsDo(ctx, http.MethodGet, "/api/remote-hosts", nil, &out)
}

// WSSshConfigHosts lists ~/.ssh/config aliases not registered yet.
func (c *Client) WSSshConfigHosts(ctx context.Context) ([]WSSshConfigHost, error) {
	var out []WSSshConfigHost
	return out, c.wsDo(ctx, http.MethodGet, "/api/remote-hosts/ssh-config", nil, &out)
}

// WSComputer is a computer added on the agents page: Herdr Core reaches it
// over ssh, at Target.
type WSComputer struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// WSComputers lists them; none without Herdr Core.
func (c *Client) WSComputers(ctx context.Context) ([]WSComputer, error) {
	var out struct {
		Machines []WSComputer `json:"machines"`
	}
	err := c.wsDo(ctx, http.MethodGet, "/api/herdr/machines", nil, &out)
	list := out.Machines[:0]
	for _, m := range out.Machines {
		m.Target = strings.TrimSuffix(strings.TrimPrefix(m.Target, "ssh://"), "/")
		if m.Target != "" {
			list = append(list, m)
		}
	}
	return list, err
}

// WSCreateRemoteHost registers a host; name is "" for the target itself,
// source "" or "ssh_config".
func (c *Client) WSCreateRemoteHost(ctx context.Context, name, sshTarget, source string) (*WSRemoteHost, error) {
	body := map[string]any{"sshTarget": sshTarget}
	if name != "" {
		body["name"] = name
	}
	if source != "" {
		body["source"] = source
	}
	var out WSRemoteHost
	if err := c.wsDo(ctx, http.MethodPost, "/api/remote-hosts", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSDeleteRemoteHost removes a host.
func (c *Client) WSDeleteRemoteHost(ctx context.Context, id string) error {
	return c.wsDo(ctx, http.MethodDelete, "/api/remote-hosts/"+url.PathEscape(id), nil, nil)
}

// WSTestRemoteHost checks a host's connection.
func (c *Client) WSTestRemoteHost(ctx context.Context, id string) (*WSHostTest, error) {
	var out WSHostTest
	if err := c.wsDo(ctx, http.MethodPost, "/api/remote-hosts/"+url.PathEscape(id)+"/test", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WSBrowseRemoteHost lists a remote directory ("" is the home folder).
func (c *Client) WSBrowseRemoteHost(ctx context.Context, id, path string) (*WSBrowse, error) {
	p := "/api/remote-hosts/" + url.PathEscape(id) + "/browse"
	if path != "" {
		p += "?path=" + url.QueryEscape(path)
	}
	var out WSBrowse
	if err := c.wsDo(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
