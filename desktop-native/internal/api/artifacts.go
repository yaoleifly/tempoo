package api

// Workspace / artifact dock routes (src/services/workspaceApiClient.ts):
// workspace files, binary bytes, preview server, git, GitHub, terminals and
// a thread's file writes.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ArtWorkspace is a workspace row.
type ArtWorkspace struct {
	ID           string  `json:"id"`
	Path         string  `json:"path"`
	Name         string  `json:"name"`
	Icon         *string `json:"icon,omitempty"`
	RemoteHostID *string `json:"remoteHostId,omitempty"`
	IsTemporary  bool    `json:"isTemporary"`
	ShowInList   bool    `json:"showInList"`
	IsSession    bool    `json:"isSession,omitempty"`
	IsWorktree   bool    `json:"isWorktree,omitempty"`
}

// ArtFileNode is FileTreeNode.
type ArtFileNode struct {
	Name       string         `json:"name"`
	Path       string         `json:"path"`
	Type       string         `json:"type"` // "file" | "directory"
	Children   []*ArtFileNode `json:"children,omitempty"`
	Size       int64          `json:"size,omitempty"`
	ModifiedAt string         `json:"modifiedAt,omitempty"`
}

// ArtFileContent is FileContentResponse.
type ArtFileContent struct {
	Content   string `json:"content"`
	Language  string `json:"language"`
	Path      string `json:"path"`
	Size      int64  `json:"size,omitempty"`
	TooLarge  bool   `json:"tooLarge,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ArtPreviewInfo is PreviewServerInfo.
type ArtPreviewInfo struct {
	Port        int    `json:"port,omitempty"`
	URL         string `json:"url,omitempty"`
	Status      string `json:"status"`
	ProjectType string `json:"projectType,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	LogOutput   string `json:"logOutput,omitempty"`
}

// ArtGitChange is GitFileChange.
type ArtGitChange struct {
	Path         string `json:"path"`
	Status       string `json:"status"`
	Staged       bool   `json:"staged"`
	OriginalPath string `json:"originalPath,omitempty"`
}

// ArtGitStatus is GitStatus.
type ArtGitStatus struct {
	IsGitRepo  bool           `json:"isGitRepo"`
	Branch     *string        `json:"branch"`
	Upstream   *string        `json:"upstream"`
	Ahead      int            `json:"ahead"`
	Behind     int            `json:"behind"`
	Staged     []ArtGitChange `json:"staged"`
	Unstaged   []ArtGitChange `json:"unstaged"`
	Conflicted []ArtGitChange `json:"conflicted"`
}

// ArtGitCommit is GitCommit.
type ArtGitCommit struct {
	Hash         string   `json:"hash"`
	ShortHash    string   `json:"shortHash"`
	Message      string   `json:"message"`
	Author       string   `json:"author"`
	AuthorEmail  string   `json:"authorEmail"`
	Date         string   `json:"date"`
	ParentHashes []string `json:"parentHashes"`
	Pushed       *bool    `json:"pushed,omitempty"` // absent when auto-push is off or unsupported
	PushError    string   `json:"pushError,omitempty"`
}

// ArtGitCommitDetail is GitCommitDetail.
type ArtGitCommitDetail struct {
	ArtGitCommit
	Body  string `json:"body"`
	Diff  string `json:"diff"`
	Stats struct {
		FilesChanged int `json:"filesChanged"`
		Additions    int `json:"additions"`
		Deletions    int `json:"deletions"`
	} `json:"stats"`
}

// ArtGitBranch is GitBranch.
type ArtGitBranch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current"`
	Remote   bool   `json:"remote"`
	Upstream string `json:"upstream,omitempty"`
}

// ArtGitStash is GitStash.
type ArtGitStash struct {
	Index   int    `json:"index"`
	Message string `json:"message"`
	Date    string `json:"date"`
}

// ArtGitRemote is GitRemote.
type ArtGitRemote struct {
	Name     string `json:"name"`
	FetchURL string `json:"fetchUrl"`
	PushURL  string `json:"pushUrl"`
}

// ArtGitHubStatus is GitHubStatus.
type ArtGitHubStatus struct {
	IsInstalled     bool   `json:"isInstalled"`
	IsAuthenticated bool   `json:"isAuthenticated"`
	Username        string `json:"username,omitempty"`
	Error           string `json:"error,omitempty"`
}

// ArtPRInfo is PRInfo.
type ArtPRInfo struct {
	Number         int     `json:"number"`
	URL            string  `json:"url"`
	Title          string  `json:"title"`
	Body           string  `json:"body"`
	State          string  `json:"state"`
	IsDraft        bool    `json:"isDraft"`
	Mergeable      string  `json:"mergeable"`
	HeadRefName    string  `json:"headRefName"`
	BaseRefName    string  `json:"baseRefName"`
	Additions      int     `json:"additions"`
	Deletions      int     `json:"deletions"`
	ChangedFiles   int     `json:"changedFiles"`
	ReviewDecision *string `json:"reviewDecision,omitempty"`
	ChecksStatus   *string `json:"checksStatus,omitempty"`
}

// ArtConflictedFile is ConflictedFile.
type ArtConflictedFile struct {
	Path            string `json:"path"`
	OursContent     string `json:"oursContent"`
	TheirsContent   string `json:"theirsContent"`
	BaseContent     string `json:"baseContent,omitempty"`
	ConflictMarkers string `json:"conflictMarkers"`
}

// ArtConflictResolution is ConflictResolutionResult.
type ArtConflictResolution struct {
	FilePath        string `json:"filePath"`
	ResolvedContent string `json:"resolvedContent"`
	Explanation     string `json:"explanation"`
	Confidence      string `json:"confidence"`
}

// ArtRebaseStatus is RebaseStatus.
type ArtRebaseStatus struct {
	InProgress   bool `json:"inProgress"`
	HasConflicts bool `json:"hasConflicts,omitempty"`
	Progress     *struct {
		Current int `json:"current"`
		Total   int `json:"total"`
	} `json:"progress,omitempty"`
}

// ArtRebaseResult is RebaseResult.
type ArtRebaseResult struct {
	Success      bool `json:"success"`
	HasConflicts bool `json:"hasConflicts"`
}

// ArtTerminalSession is one /api/terminal/sessions row.
type ArtTerminalSession struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspaceId"`
	ThreadID    *string `json:"threadId"`
	Name        string  `json:"name"`
	CreatedAt   string  `json:"createdAt"`
	// Busy is whether a program other than the shell holds the terminal;
	// nil where the server cannot tell (Windows). Process names it.
	Busy    *bool  `json:"busy,omitempty"`
	Process string `json:"process,omitempty"`
}

// ArtFileWrite is one /api/threads/:id/file-writes entry.
type ArtFileWrite struct {
	FilePath  string `json:"filePath"`
	Operation string `json:"operation,omitempty"`
	Additions int    `json:"additions,omitempty"`
	Deletions int    `json:"deletions,omitempty"`
	Timestamp any    `json:"timestamp,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	ToolName  string `json:"toolName,omitempty"`
}

func artWS(id string) string { return "/api/workspaces/" + url.PathEscape(id) }

// ArtEncodePath escapes each segment of a workspace-relative path.
func ArtEncodePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// ArtWorkspace fetches one workspace.
func (c *Client) ArtWorkspace(ctx context.Context, id string) (*ArtWorkspace, error) {
	var out ArtWorkspace
	return &out, c.do(ctx, http.MethodGet, artWS(id), nil, &out)
}

// ArtWorkspaceForPath is POST /api/workspaces/resolve-path: the
// workspace of a folder on the server's computer (its git top level), made
// hidden the first time — a herdr chat's dock, opened on its pane's cwd.
func (c *Client) ArtWorkspaceForPath(ctx context.Context, path string) (*ArtWorkspace, error) {
	var out ArtWorkspace
	return &out, c.do(ctx, http.MethodPost, "/api/workspaces/resolve-path", map[string]any{"path": path}, &out)
}

// ArtFiles lists the workspace tree.
func (c *Client) ArtFiles(ctx context.Context, id string, hidden bool) ([]*ArtFileNode, string, error) {
	return c.artFiles(ctx, id, hidden, false)
}

// ArtFilesRefresh lists the workspace tree, bypassing any cached snapshot on the server.
func (c *Client) ArtFilesRefresh(ctx context.Context, id string, hidden bool) ([]*ArtFileNode, string, error) {
	return c.artFiles(ctx, id, hidden, true)
}

func (c *Client) artFiles(ctx context.Context, id string, hidden, refresh bool) ([]*ArtFileNode, string, error) {
	p := artWS(id) + "/files"
	q := url.Values{}
	if hidden {
		q.Set("showHiddenFiles", "true")
	}
	if refresh {
		q.Set("refresh", "true")
	}
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	var out struct {
		Files         []*ArtFileNode `json:"files"`
		WorkspacePath string         `json:"workspacePath"`
	}
	err := c.do(ctx, http.MethodGet, p, nil, &out)
	return out.Files, out.WorkspacePath, err
}

// ArtFileContent reads a text file; maxBytes < 0 means the server default.
func (c *Client) ArtFileContent(ctx context.Context, id, path string, maxBytes int64) (*ArtFileContent, error) {
	p := artWS(id) + "/files/" + ArtEncodePath(path)
	if maxBytes >= 0 {
		p += "?maxBytes=" + strconv.FormatInt(maxBytes, 10)
	}
	var out ArtFileContent
	return &out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ArtExternalFileContent reads an absolute file (agent outputs outside the workspace).
func (c *Client) ArtExternalFileContent(ctx context.Context, abs string) (*ArtFileContent, error) {
	var out ArtFileContent
	return &out, c.do(ctx, http.MethodGet, "/api/files-abs?path="+url.QueryEscape(abs), nil, &out)
}

// ArtSaveFile overwrites a workspace text file.
func (c *Client) ArtSaveFile(ctx context.Context, id, path, content string) error {
	return c.do(ctx, http.MethodPut, artWS(id)+"/files/"+ArtEncodePath(path), map[string]any{"content": content}, nil)
}

// ArtDeleteFile deletes a workspace file or directory.
func (c *Client) ArtDeleteFile(ctx context.Context, id, path string) error {
	return c.do(ctx, http.MethodDelete, artWS(id)+"/files/"+ArtEncodePath(path), nil, nil)
}

// ArtBinaryURL is the files-binary URL for a workspace file.
func (c *Client) ArtBinaryURL(id, path string) string {
	return c.Base + artWS(id) + "/files-binary/" + ArtEncodePath(path)
}

// ArtExternalBinaryURL streams an absolute file's bytes.
func (c *Client) ArtExternalBinaryURL(abs string) string {
	return c.Base + "/api/files-abs-binary?path=" + url.QueryEscape(abs)
}

// ArtFetchBytes GETs a URL built by ArtBinaryURL (up to limit bytes).
func (c *Client) ArtFetchBytes(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Own(u), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// The server's own {error} says which 404 it is: "File not found"
		// or a workspace/route it does not know.
		msg := resp.Status
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return nil, &Error{Status: resp.StatusCode, Message: msg}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		// Cut off at the limit it would pass for the whole file.
		return nil, &Error{Status: http.StatusRequestEntityTooLarge, Message: "The file is too large"}
	}
	return b, err
}

// ArtTouch creates an empty file, and its folders; created is false when
// one was there already, which it leaves as it was.
func (c *Client) ArtTouch(ctx context.Context, id, path string) (created bool, err error) {
	var out struct {
		Created *bool `json:"created"`
	}
	if err := c.do(ctx, http.MethodPost, artWS(id)+"/files/touch", map[string]any{"filePath": path}, &out); err != nil {
		return false, err
	}
	return out.Created == nil || *out.Created, nil
}

// ArtUpload writes r's bytes to path in the workspace, and its folders:
// a file dropped on the Files tree, on this Mac's workspace or a remote
// one. unique keeps a file already there and writes "name 2.ext" instead;
// the answer is the path it went to.
func (c *Client) ArtUpload(ctx context.Context, id, path string, unique bool, r io.Reader) (string, error) {
	q := "?path=" + url.QueryEscape(path)
	if unique {
		q += "&unique=1"
	}
	var out struct {
		Path string `json:"path"`
	}
	err := c.do(ctx, http.MethodPost, artWS(id)+"/files-upload"+q, rawBody{r}, &out)
	if out.Path == "" {
		out.Path = path
	}
	return out.Path, err
}

// ArtMkdir creates a directory.
func (c *Client) ArtMkdir(ctx context.Context, id, path string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/files/mkdir", map[string]any{"dirPath": path}, nil)
}

// ArtRename renames a file in place; returns the new path.
func (c *Client) ArtRename(ctx context.Context, id, oldPath, newName string) (string, error) {
	var out struct {
		NewPath string `json:"newPath"`
	}
	err := c.do(ctx, http.MethodPost, artWS(id)+"/files/rename", map[string]any{"oldPath": oldPath, "newName": newName}, &out)
	return out.NewPath, err
}

// ArtCopy copies a file or directory.
func (c *Client) ArtCopy(ctx context.Context, id, src, dst string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/files/copy", map[string]any{"sourcePath": src, "destinationPath": dst}, nil)
}

// ArtMove moves a file or directory.
func (c *Client) ArtMove(ctx context.Context, id, src, dst string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/files/move", map[string]any{"sourcePath": src, "destinationPath": dst}, nil)
}

// ArtPreviewStart starts the workspace preview server.
func (c *Client) ArtPreviewStart(ctx context.Context, id, entry string, staticOnly bool) (*ArtPreviewInfo, error) {
	body := map[string]any{"staticOnly": staticOnly}
	if entry != "" {
		body["entryFile"] = entry
	}
	var out ArtPreviewInfo
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/preview/start", body, &out)
}

// ArtPreviewStop stops the preview server.
func (c *Client) ArtPreviewStop(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/preview/stop", nil, nil)
}

// ArtPreviewStatus reports the preview server.
func (c *Client) ArtPreviewStatus(ctx context.Context, id string) (*ArtPreviewInfo, error) {
	var out ArtPreviewInfo
	return &out, c.do(ctx, http.MethodGet, artWS(id)+"/preview/status", nil, &out)
}

// ArtPreviewHTMLFiles lists the workspace's HTML entry points.
func (c *Client) ArtPreviewHTMLFiles(ctx context.Context, id string) ([]string, error) {
	var out struct {
		HTMLFiles []string `json:"htmlFiles"`
	}
	return out.HTMLFiles, c.do(ctx, http.MethodGet, artWS(id)+"/preview/html-files", nil, &out)
}

// ---- terminals ----

// ArtTerminalCreate opens a pty session.
func (c *Client) ArtTerminalCreate(ctx context.Context, workspaceID, threadID, name string) (string, error) {
	return c.ArtTerminalCreateIn(ctx, workspaceID, threadID, name, "")
}

// ArtTerminalCreateIn is ArtTerminalCreate starting in cwd, a folder inside
// the workspace ("": the workspace's own); a server that predates the field
// starts in the workspace's.
func (c *Client) ArtTerminalCreateIn(ctx context.Context, workspaceID, threadID, name, cwd string) (string, error) {
	return c.ArtTerminalCreateAt(ctx, workspaceID, threadID, name, cwd, 0, 0)
}

// ArtTerminalCreateAt is ArtTerminalCreateIn with the grid the terminal is
// drawn at, so its shell starts at that size (0: not known, the server's
// 80x24; a server that predates the fields starts there too).
func (c *Client) ArtTerminalCreateAt(ctx context.Context, workspaceID, threadID, name, cwd string, cols, rows int) (string, error) {
	body := map[string]any{"workspaceId": workspaceID, "threadId": nil}
	if cols > 0 && rows > 0 {
		body["cols"], body["rows"] = cols, rows
	}
	if cwd != "" {
		body["cwd"] = cwd
	}
	if threadID != "" {
		body["threadId"] = threadID
	}
	if name != "" {
		body["name"] = name
	}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	err := c.do(ctx, http.MethodPost, "/api/terminal/create", body, &out)
	return out.SessionID, err
}

// ArtTerminalKill kills a pty session.
func (c *Client) ArtTerminalKill(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/terminal/"+url.PathEscape(id), nil, nil)
}

// ArtTerminalInput writes to a session over REST.
func (c *Client) ArtTerminalInput(ctx context.Context, id, data string) error {
	return c.do(ctx, http.MethodPost, "/api/terminal/"+url.PathEscape(id)+"/input", map[string]any{"data": data}, nil)
}

// ArtTerminalSessions lists sessions for a thread and/or workspace.
func (c *Client) ArtTerminalSessions(ctx context.Context, workspaceID, threadID string) ([]ArtTerminalSession, error) {
	q := url.Values{}
	if threadID != "" {
		q.Set("threadId", threadID)
	}
	if workspaceID != "" {
		q.Set("workspaceId", workspaceID)
	}
	p := "/api/terminal/sessions"
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var out struct {
		Sessions []ArtTerminalSession `json:"sessions"`
	}
	return out.Sessions, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ArtTerminalWSURL is the /ws/terminal/:id URL.
func (c *Client) ArtTerminalWSURL(id string) string {
	b := c.Base
	b = strings.Replace(b, "http://", "ws://", 1)
	b = strings.Replace(b, "https://", "wss://", 1)
	return b + "/ws/terminal/" + url.PathEscape(id)
}

// ArtWorkspaceWSURL is the /ws/workspace/:id file-watch URL.
func (c *Client) ArtWorkspaceWSURL(id string) string {
	b := c.Base
	b = strings.Replace(b, "http://", "ws://", 1)
	b = strings.Replace(b, "https://", "wss://", 1)
	return b + "/ws/workspace/" + url.PathEscape(id)
}

// ---- thread file writes ----

// ArtFileWrites lists the files a thread's tools wrote.
func (c *Client) ArtFileWrites(ctx context.Context, threadID string) ([]json.RawMessage, error) {
	var out struct {
		FileWrites []json.RawMessage `json:"fileWrites"`
	}
	return out.FileWrites, c.do(ctx, http.MethodGet, "/api/threads/"+url.PathEscape(threadID)+"/file-writes", nil, &out)
}

// ---- git ----

// ArtGitRepo is a repository in a workspace: its path from the workspace
// folder, "" for the folder itself.
type ArtGitRepo struct {
	Path    string `json:"path"`
	Changes int    `json:"changes"`
}

// ArtGitRepos lists the repositories in the workspace folder, with how many
// files each has changed. An older server has no such route.
func (c *Client) ArtGitRepos(ctx context.Context, id string) ([]ArtGitRepo, error) {
	var out struct {
		Repos []ArtGitRepo `json:"repos"`
	}
	err := c.do(ctx, http.MethodGet, artWS(id)+"/git/repos?changes=true", nil, &out)
	return out.Repos, err
}

// InRepo is the client whose git calls are for the repository repo inside
// the workspace; c itself with "", the workspace folder.
func (c *Client) InRepo(repo string) *Client {
	if c == nil || repo == "" {
		return c
	}
	d := *c
	d.repo = repo
	return &d
}

// inRepoPath is path with the client's repository, on a workspace's git
// routes.
func (c *Client) inRepoPath(path string) string {
	route, _, _ := strings.Cut(path, "?")
	if c.repo == "" || !strings.HasPrefix(route, "/api/workspaces/") || !strings.Contains(route, "/git/") {
		return path
	}
	sep := "?"
	if route != path {
		sep = "&"
	}
	return path + sep + "repo=" + url.QueryEscape(c.repo)
}

// ArtGitStatus reports the working tree (fetch=true fetches first).
func (c *Client) ArtGitStatus(ctx context.Context, id string, fetch bool) (*ArtGitStatus, error) {
	p := artWS(id) + "/git/status"
	if fetch {
		p += "?fetch=true"
	}
	var out ArtGitStatus
	return &out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ArtGitInit runs git init.
func (c *Client) ArtGitInit(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/init", nil, nil)
}

// ArtGitStage stages paths.
func (c *Client) ArtGitStage(ctx context.Context, id string, paths []string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/stage", map[string]any{"paths": paths}, nil)
}

// ArtGitUnstage unstages paths.
func (c *Client) ArtGitUnstage(ctx context.Context, id string, paths []string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/unstage", map[string]any{"paths": paths}, nil)
}

// ArtGitStageAll stages everything.
func (c *Client) ArtGitStageAll(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/stage-all", nil, nil)
}

// ArtGitUnstageAll unstages everything.
func (c *Client) ArtGitUnstageAll(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/unstage-all", nil, nil)
}

// ArtGitDiscard discards working-tree changes.
func (c *Client) ArtGitDiscard(ctx context.Context, id string, paths []string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/discard", map[string]any{"paths": paths}, nil)
}

// ArtGitDiff returns a unified diff (path "" = all; staged nil = server default).
func (c *Client) ArtGitDiff(ctx context.Context, id, path string, staged *bool) (string, error) {
	q := url.Values{}
	if path != "" {
		q.Set("path", path)
	}
	if staged != nil {
		q.Set("staged", strconv.FormatBool(*staged))
	}
	p := artWS(id) + "/git/diff"
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var out struct {
		Diff string `json:"diff"`
	}
	return out.Diff, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ArtGitDiffStats sums the working-tree diff.
func (c *Client) ArtGitDiffStats(ctx context.Context, id string) (add, del, files int, err error) {
	var out struct {
		Additions    int `json:"additions"`
		Deletions    int `json:"deletions"`
		FilesChanged int `json:"filesChanged"`
	}
	err = c.do(ctx, http.MethodGet, artWS(id)+"/git/diff-stats", nil, &out)
	return out.Additions, out.Deletions, out.FilesChanged, err
}

// ArtGitCommit commits the index.
func (c *Client) ArtGitCommit(ctx context.Context, id, message string) (*ArtGitCommit, error) {
	var out ArtGitCommit
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/git/commit", map[string]any{
		"message":                   message,
		"usePushAfterCommitSetting": true,
	}, &out)
}

// ArtGitLog lists commits.
func (c *Client) ArtGitLog(ctx context.Context, id string, limit, skip int) ([]ArtGitCommit, error) {
	var out struct {
		Commits []ArtGitCommit `json:"commits"`
	}
	return out.Commits, c.do(ctx, http.MethodGet, artWS(id)+"/git/log?limit="+strconv.Itoa(limit)+"&skip="+strconv.Itoa(skip), nil, &out)
}

// ArtGitCommitDetail fetches one commit with its diff.
func (c *Client) ArtGitCommitDetail(ctx context.Context, id, hash string) (*ArtGitCommitDetail, error) {
	var out ArtGitCommitDetail
	return &out, c.do(ctx, http.MethodGet, artWS(id)+"/git/commit/"+url.PathEscape(hash), nil, &out)
}

// ArtGitBranches lists local and remote branches.
func (c *Client) ArtGitBranches(ctx context.Context, id string) ([]ArtGitBranch, error) {
	var out struct {
		Branches []ArtGitBranch `json:"branches"`
	}
	return out.Branches, c.do(ctx, http.MethodGet, artWS(id)+"/git/branches", nil, &out)
}

// ArtGitCheckout switches branches.
func (c *Client) ArtGitCheckout(ctx context.Context, id, branch string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/checkout", map[string]any{"branch": branch}, nil)
}

// ArtGitCreateBranch creates (and optionally checks out) a branch.
func (c *Client) ArtGitCreateBranch(ctx context.Context, id, name string, checkout bool) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/create-branch", map[string]any{"name": name, "checkout": checkout}, nil)
}

// ArtGitDeleteBranch deletes a branch.
func (c *Client) ArtGitDeleteBranch(ctx context.Context, id, name string, force bool) error {
	return c.do(ctx, http.MethodDelete, artWS(id)+"/git/branch", map[string]any{"name": name, "force": force}, nil)
}

// ArtGitRemotes lists remotes.
func (c *Client) ArtGitRemotes(ctx context.Context, id string) ([]ArtGitRemote, error) {
	var out struct {
		Remotes []ArtGitRemote `json:"remotes"`
	}
	return out.Remotes, c.do(ctx, http.MethodGet, artWS(id)+"/git/remotes", nil, &out)
}

// ArtGitPush pushes (empty remote/branch = defaults).
func (c *Client) ArtGitPush(ctx context.Context, id, remote, branch string, setUpstream bool) error {
	body := map[string]any{"setUpstream": setUpstream}
	if remote != "" {
		body["remote"] = remote
	}
	if branch != "" {
		body["branch"] = branch
	}
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/push", body, nil)
}

// ArtGitPull pulls.
func (c *Client) ArtGitPull(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/pull", map[string]any{}, nil)
}

// ArtGitFetch fetches.
func (c *Client) ArtGitFetch(ctx context.Context, id string, prune bool) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/fetch", map[string]any{"prune": prune}, nil)
}

// ArtGitStashes lists stashes.
func (c *Client) ArtGitStashes(ctx context.Context, id string) ([]ArtGitStash, error) {
	var out struct {
		Stashes []ArtGitStash `json:"stashes"`
	}
	return out.Stashes, c.do(ctx, http.MethodGet, artWS(id)+"/git/stash", nil, &out)
}

// ArtGitStashOp runs stash push/pop/apply/drop. index < 0 omits it.
func (c *Client) ArtGitStashOp(ctx context.Context, id, op string, index int, message string) error {
	body := map[string]any{}
	if index >= 0 {
		body["index"] = index
	}
	if message != "" {
		body["message"] = message
	}
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/stash/"+op, body, nil)
}

// ArtGitGenerateCommitMessage asks the tool model for a message.
func (c *Client) ArtGitGenerateCommitMessage(ctx context.Context, id string) (string, error) {
	var out struct {
		Message string `json:"message"`
	}
	return out.Message, c.do(ctx, http.MethodPost, artWS(id)+"/git/generate-commit-message", nil, &out)
}

// ArtGitRebaseStatus reports an in-progress rebase.
func (c *Client) ArtGitRebaseStatus(ctx context.Context, id string) (*ArtRebaseStatus, error) {
	var out ArtRebaseStatus
	return &out, c.do(ctx, http.MethodGet, artWS(id)+"/git/rebase", nil, &out)
}

// ArtGitRebase starts a rebase onto a branch ("" = upstream).
func (c *Client) ArtGitRebase(ctx context.Context, id, onto string) (*ArtRebaseResult, error) {
	body := map[string]any{}
	if onto != "" {
		body["onto"] = onto
	}
	var out ArtRebaseResult
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/git/rebase", body, &out)
}

// ArtGitRebaseContinue continues a rebase.
func (c *Client) ArtGitRebaseContinue(ctx context.Context, id string) (*ArtRebaseResult, error) {
	var out ArtRebaseResult
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/git/rebase/continue", nil, &out)
}

// ArtGitRebaseAbort aborts a rebase.
func (c *Client) ArtGitRebaseAbort(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/rebase/abort", nil, nil)
}

// ArtGitConflicts lists conflicted files.
func (c *Client) ArtGitConflicts(ctx context.Context, id string) ([]ArtConflictedFile, error) {
	var out struct {
		Files []ArtConflictedFile `json:"files"`
	}
	return out.Files, c.do(ctx, http.MethodGet, artWS(id)+"/git/conflicts", nil, &out)
}

// ArtGitResolveConflict writes a resolution for one file.
func (c *Client) ArtGitResolveConflict(ctx context.Context, id, path, content string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/git/conflicts/resolve", map[string]any{"filePath": path, "resolvedContent": content}, nil)
}

// ArtGitResolveConflictAI asks the model to resolve one file.
func (c *Client) ArtGitResolveConflictAI(ctx context.Context, id, path string, context map[string]any) (*ArtConflictResolution, error) {
	body := map[string]any{"filePath": path}
	if context != nil {
		body["context"] = context
	}
	var out ArtConflictResolution
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/git/conflicts/resolve-ai", body, &out)
}

// ArtGitResolveAllConflictsAI asks the model to resolve every file.
func (c *Client) ArtGitResolveAllConflictsAI(ctx context.Context, id string, context map[string]any) ([]ArtConflictResolution, bool, error) {
	body := map[string]any{}
	if context != nil {
		body["context"] = context
	}
	var out struct {
		Results     []ArtConflictResolution `json:"results"`
		AllResolved bool                    `json:"allResolved"`
	}
	err := c.do(ctx, http.MethodPost, artWS(id)+"/git/conflicts/resolve-all-ai", body, &out)
	return out.Results, out.AllResolved, err
}

// ---- GitHub ----

// ArtGitHubStatus reports gh install/auth.
func (c *Client) ArtGitHubStatus(ctx context.Context) (*ArtGitHubStatus, error) {
	var out ArtGitHubStatus
	return &out, c.do(ctx, http.MethodGet, "/api/github/status", nil, &out)
}

// ArtPR fetches the branch's PR (nil when none).
func (c *Client) ArtPR(ctx context.Context, id string) (*ArtPRInfo, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, artWS(id)+"/github/pr", nil, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var out ArtPRInfo
	return &out, json.Unmarshal(raw, &out)
}

// ArtCreatePR opens a PR.
func (c *Client) ArtCreatePR(ctx context.Context, id, title, body, base string, draft bool) (*ArtPRInfo, error) {
	in := map[string]any{"title": title, "body": body, "draft": draft}
	if base != "" {
		in["baseBranch"] = base
	}
	var out ArtPRInfo
	return &out, c.do(ctx, http.MethodPost, artWS(id)+"/github/pr", in, &out)
}

// ArtMergePR merges the PR (method: merge | squash | rebase).
func (c *Client) ArtMergePR(ctx context.Context, id, method string) error {
	var out struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, artWS(id)+"/github/pr/merge", map[string]any{"method": method}, &out); err != nil {
		return err
	}
	if !out.Success {
		// success:false fails the merge even without an error message
		// (GitPRSection shows failedMergePR then); Message is "" here.
		return &Error{Status: 200, Message: out.Error}
	}
	return nil
}

// ArtClosePR closes the PR.
func (c *Client) ArtClosePR(ctx context.Context, id string) error {
	var out struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, artWS(id)+"/github/pr/close", nil, &out); err != nil {
		return err
	}
	if !out.Success && out.Error != "" {
		return &Error{Status: 200, Message: out.Error}
	}
	return nil
}

// ArtCILogs fetches the failing CI run's logs (saved to a file server-side).
func (c *Client) ArtCILogs(ctx context.Context, id string) (logs, filePath string, err error) {
	var out struct {
		Logs     string `json:"logs"`
		FilePath string `json:"filePath"`
		Error    string `json:"error"`
	}
	if err = c.do(ctx, http.MethodGet, artWS(id)+"/github/ci-logs", nil, &out); err != nil {
		return "", "", err
	}
	if out.Error != "" {
		return out.Logs, out.FilePath, &Error{Status: 200, Message: out.Error}
	}
	return out.Logs, out.FilePath, nil
}

// ArtWorktreeCleanup keeps/deletes/archives the worktree after a merge.
func (c *Client) ArtWorktreeCleanup(ctx context.Context, id, action string) error {
	return c.do(ctx, http.MethodPost, artWS(id)+"/worktree/cleanup", map[string]any{"action": action}, nil)
}

// ArtPRByNumber looks up the project's PR number n (ux54).
func (c *Client) ArtPRByNumber(ctx context.Context, id string, n int) (*ArtPRInfo, error) {
	var out ArtPRInfo
	if err := c.do(ctx, http.MethodGet, artWS(id)+"/github/pr/"+strconv.Itoa(n), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ArtCheckoutPR checks PR n out, in a new worktree ("worktree") or the
// project's own checkout ("local"), and returns the workspace to chat in.
func (c *Client) ArtCheckoutPR(ctx context.Context, id string, n int, mode string) (string, error) {
	var out struct {
		WorkspaceID string `json:"workspaceId"`
	}
	err := c.do(ctx, http.MethodPost, artWS(id)+"/github/pr/"+strconv.Itoa(n)+"/checkout", map[string]any{"mode": mode}, &out)
	return out.WorkspaceID, err
}
