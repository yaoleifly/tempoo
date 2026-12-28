package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The composer's endpoints: the full model capabilities the toolbar gates
// on, and attachment uploads (src/services/apiClient.ts).

// CmpCaps is ModelCapabilities (shared/types/api.ts) as the composer reads it.
type CmpCaps struct {
	Vision                bool     `json:"vision"`
	ImageOutput           bool     `json:"imageOutput"`
	FunctionCalling       bool     `json:"functionCalling"`
	FunctionCallingViaXML bool     `json:"functionCallingViaXml"`
	Reasoning             bool     `json:"reasoning"`
	ReasoningLevels       []string `json:"reasoningLevels,omitempty"`
	// AcpEffortLevels are an ACP agent's thinking-depth values, set once
	// the agent advertised them for the model.
	AcpEffortLevels []string `json:"acpEffortLevels,omitempty"`
	// AcpFastMode: the ACP agent offers a Fast switch for the model
	// (codex-acp's "fast-mode"), stored once it advertised it.
	AcpFastMode bool `json:"acpFastMode,omitempty"`
	// AcpUltrafast: it offers Ultrafast above Fast.
	AcpUltrafast       bool     `json:"acpUltrafast,omitempty"`
	ServiceTiers       []string `json:"serviceTiers,omitempty"`
	DefaultServiceTier string   `json:"defaultServiceTier,omitempty"`
	ContextWindow      int      `json:"contextWindow,omitempty"`
}

// CmpModel is one /api/models row with its full capabilities.
type CmpModel struct {
	ProviderID   string  `json:"providerId"`
	ProviderName string  `json:"providerName"`
	ProviderType string  `json:"providerType"`
	ProviderIcon *string `json:"providerIcon"`
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Description  any     `json:"description,omitempty"` // a string when set; anything else is ignored
	Capabilities CmpCaps `json:"capabilities"`
}

// Key is "providerId:modelId".
func (m CmpModel) Key() string { return m.ProviderID + ":" + m.ID }

// CmpModels is GET /api/models, keeping every capability field.
func (c *Client) CmpModels(ctx context.Context) ([]CmpModel, error) {
	var out struct {
		Data []CmpModel `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/api/models", nil, &out)
	for i := range out.Data {
		out.Data[i].Name = ModelDisplayName(out.Data[i].Name, out.Data[i].ID)
	}
	return out.Data, err
}

// cmpRaw posts a raw body and decodes the JSON answer.
func (c *Client) cmpRaw(ctx context.Context, path string, body []byte, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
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
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return &CmpStatusError{Status: resp.StatusCode, Msg: e.Error, Body: data}
	}
	return json.Unmarshal(data, out)
}

// CmpStatusError is a non-2xx answer to an upload: its status, the
// server's message and the body it came with.
type CmpStatusError struct {
	Status int
	Msg    string
	Body   []byte
}

func (e *CmpStatusError) Error() string { return e.Msg }

// CmpUploadedImage is POST /api/attachments/image's answer.
type CmpUploadedImage struct {
	URL       string `json:"url"`
	Filename  string `json:"filename"`
	MediaType string `json:"mediaType"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// CmpUploadImage is uploadAttachmentImage: the compressed image bytes into
// the gallery cache, answered with the HTTP URL a FileUIPart carries.
func (c *Client) CmpUploadImage(ctx context.Context, data []byte, mediaType string) (CmpUploadedImage, error) {
	var out CmpUploadedImage
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	err := c.cmpRaw(ctx, "/api/attachments/image", data, map[string]string{"Content-Type": mediaType}, &out)
	return out, err
}

// CmpUploadedFile is POST /api/attachments/file's answer.
type CmpUploadedFile struct {
	FilePath string `json:"filePath"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// CmpUploadFile is uploadAttachmentFile: a non-text file without a local
// path (a pasted blob) persisted to disk so the agent can read it.
func (c *Client) CmpUploadFile(ctx context.Context, data []byte, mediaType, filename string) (CmpUploadedFile, error) {
	var out CmpUploadedFile
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	err := c.cmpRaw(ctx, "/api/attachments/file", data, map[string]string{
		"Content-Type":    mediaType,
		"X-Alma-Filename": url.PathEscape(filename),
	}, &out)
	return out, err
}

// CmpChunkSize is how much of a big file one POST /api/attachments/chunk
// carries: small enough that a slow link (through the relay) sends it well
// inside the client's timeout.
const CmpChunkSize = 4 << 20

// ErrCmpNoChunks: the server is older than chunked uploads.
var ErrCmpNoChunks = errors.New("the server takes no chunked uploads")

// CmpUploadFileChunks is CmpUploadFile for a file too big for one request
// (a remote chat's attachment over 50 MB): read from r in CmpChunkSize
// pieces, each appended where the upload has reached, then moved to its
// content-addressed name. A chunk whose answer was lost is sent again from
// where the server says it is. progress, when set, hears the bytes sent.
func (c *Client) CmpUploadFileChunks(ctx context.Context, r io.ReaderAt, size int64, filename string, progress func(sent int64)) (CmpUploadedFile, error) {
	var out CmpUploadedFile
	var idb [12]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return out, err
	}
	id := hex.EncodeToString(idb[:])
	buf := make([]byte, CmpChunkSize)
	tries := 0
	for off := int64(0); off < size; {
		n := int64(len(buf))
		if size-off < n {
			n = size - off
		}
		if _, err := r.ReadAt(buf[:n], off); err != nil && !(errors.Is(err, io.EOF) && n > 0) {
			return out, err
		}
		var got struct {
			Size int64 `json:"size"`
		}
		err := c.cmpRaw(ctx, "/api/attachments/chunk", buf[:n], map[string]string{
			"Content-Type":  "application/octet-stream",
			"X-Alma-Upload": id,
			"X-Alma-Offset": strconv.FormatInt(off, 10),
		}, &got)
		if err != nil {
			var se *CmpStatusError
			if errors.As(err, &se) && se.Status == http.StatusNotFound && off == 0 {
				return out, ErrCmpNoChunks
			}
			if ctx.Err() != nil || tries >= 3 {
				return out, err
			}
			tries++
			if errors.As(err, &se) && se.Status == http.StatusConflict {
				_ = json.Unmarshal(se.Body, &got) // where the server is
				off = got.Size
			}
			continue // a lost answer: the 409 says where to go on from
		}
		tries = 0
		off = got.Size
		if progress != nil {
			progress(off)
		}
	}
	err := c.cmpJSON(ctx, "/api/attachments/chunk/finish", map[string]any{
		"upload": id, "size": size, "filename": url.PathEscape(filename),
	}, &out)
	return out, err
}

func (c *Client) cmpJSON(ctx context.Context, path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.cmpRaw(ctx, path, b, map[string]string{"Content-Type": "application/json"}, out)
}

// CmpCompactResult is POST /api/threads/:id/compact's answer.
type CmpCompactResult struct {
	Success        bool   `json:"success"`
	CompactedCount int    `json:"compactedCount,omitempty"`
	SavedTokens    int    `json:"savedTokens,omitempty"`
	Code           string `json:"code,omitempty"`
	Error          string `json:"error,omitempty"`
}

// CmpCompact is compactThread (/compact): a long LLM call, so it runs on a
// client without the default header timeout (COMPACT_REQUEST_TIMEOUT_MS is
// ten minutes).
func (c *Client) CmpCompact(ctx context.Context, threadID, model string) (CmpCompactResult, error) {
	var out CmpCompactResult
	body := map[string]any{}
	if model != "" {
		body["model"] = model
	}
	err := c.slowClient().do(ctx, http.MethodPost, "/api/threads/"+url.PathEscape(threadID)+"/compact", body, &out)
	return out, err
}

// slowClient is c for a long LLM call: the same server and transport,
// with a ten-minute timeout in place of the default 60s.
func (c *Client) slowClient() *Client {
	slow := *c
	h := http.Client{}
	if c.HTTP != nil {
		h = *c.HTTP
	}
	h.Timeout = 10 * time.Minute
	slow.HTTP = &h
	return &slow
}

// CmpMCPTool is one GET /api/mcp-client/tools row: id is
// "<serverName>__<toolName>".
type CmpMCPTool struct {
	ID          string `json:"id"`
	ServerName  string `json:"serverName"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// CmpMCPTools is getMCPClientTools: the connected MCP servers' tools.
func (c *Client) CmpMCPTools(ctx context.Context) ([]CmpMCPTool, error) {
	var out struct {
		Tools []CmpMCPTool `json:"tools"`
	}
	return out.Tools, c.do(ctx, http.MethodGet, "/api/mcp-client/tools", nil, &out)
}

// CmpMCPRefresh is refreshMCPClient: reconnect every MCP server, which
// waits on each server's handshake, so it gets more than the header timeout.
func (c *Client) CmpMCPRefresh(ctx context.Context) error {
	slow := &Client{Base: c.Base, HTTP: &http.Client{Timeout: 2 * time.Minute}}
	return slow.do(ctx, http.MethodPost, "/api/mcp-client/refresh", nil, nil)
}

// CmpWorkspace is Workspace (src/services/workspaceApiClient.ts) as the
// composer's workspace selector reads it.
type CmpWorkspace struct {
	ID           string  `json:"id"`
	Path         string  `json:"path"`
	Name         string  `json:"name"`
	RemoteHostID *string `json:"remoteHostId,omitempty"`
	IsTemporary  bool    `json:"isTemporary"`
	IsSession    bool    `json:"isSession,omitempty"`
	IsWorktree   bool    `json:"isWorktree,omitempty"`
	AutoWorktree bool    `json:"autoWorktree,omitempty"`
	ParentID     *string `json:"parentWorkspaceId,omitempty"`
}

// CmpGitWorktree is one entry of `git worktree list --porcelain`.
type CmpGitWorktree struct {
	Path   string  `json:"path"`
	Branch *string `json:"branch"`
	IsMain bool    `json:"isMain"`
}

// CmpGitWorktrees is the project's git worktrees, the main one first.
func (c *Client) CmpGitWorktrees(ctx context.Context, id string) ([]CmpGitWorktree, error) {
	var out struct {
		Worktrees []CmpGitWorktree `json:"worktrees"`
	}
	err := c.do(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(id)+"/git/worktrees", nil, &out)
	return out.Worktrees, err
}

// CmpAdoptWorktree is the workspace for a worktree the project already
// has, made once (POST git/worktrees with existingPath: nothing is created
// on disk).
func (c *Client) CmpAdoptWorktree(ctx context.Context, id, path string) (*CmpWorkspace, error) {
	var out struct {
		Workspace CmpWorkspace `json:"workspace"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/workspaces/"+url.PathEscape(id)+"/git/worktrees", map[string]any{"existingPath": path}, &out); err != nil {
		return nil, err
	}
	return &out.Workspace, nil
}

// CmpRemoteHost is RemoteHost with its live status.
type CmpRemoteHost struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status *struct {
		State string `json:"state"`
		Error string `json:"error,omitempty"`
	} `json:"status,omitempty"`
}

// CmpWorkspaces is getWorkspaces (the backend leaves worktrees out).
func (c *Client) CmpWorkspaces(ctx context.Context) ([]CmpWorkspace, error) {
	var out []CmpWorkspace
	return out, c.do(ctx, http.MethodGet, "/api/workspaces", nil, &out)
}

// CmpWorkspaceByID is getWorkspace.
func (c *Client) CmpWorkspaceByID(ctx context.Context, id string) (*CmpWorkspace, error) {
	var out CmpWorkspace
	if err := c.do(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CmpCreateWorkspace is createWorkspace({path, name}).
func (c *Client) CmpCreateWorkspace(ctx context.Context, path, name string) (*CmpWorkspace, error) {
	var out CmpWorkspace
	if err := c.do(ctx, http.MethodPost, "/api/workspaces", map[string]any{"path": path, "name": name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CmpRemoteHosts is getRemoteHosts.
func (c *Client) CmpRemoteHosts(ctx context.Context) ([]CmpRemoteHost, error) {
	var out []CmpRemoteHost
	return out, c.do(ctx, http.MethodGet, "/api/remote-hosts", nil, &out)
}

// CmpTestRemoteHost is testRemoteHost: ok, or the connection's error.
func (c *Client) CmpTestRemoteHost(ctx context.Context, id string) (bool, string, error) {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	slow := &Client{Base: c.Base, HTTP: &http.Client{Timeout: time.Minute}}
	err := slow.do(ctx, http.MethodPost, "/api/remote-hosts/"+url.PathEscape(id)+"/test", nil, &out)
	return out.OK, out.Error, err
}

// CmpProjectDefaults is getProjectCard's config: the project's default
// model and reasoning effort, empty when unset, and whether its chats
// start in Fast mode.
func (c *Client) CmpProjectDefaults(ctx context.Context, id string) (model, effort string, fast bool, err error) {
	var out struct {
		Config *struct {
			DefaultModel           string `json:"defaultModel"`
			DefaultReasoningEffort string `json:"defaultReasoningEffort"`
			DefaultFastMode        bool   `json:"defaultFastMode"`
		} `json:"config"`
	}
	if err = c.do(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(id)+"/project-card", nil, &out); err != nil || out.Config == nil {
		return "", "", false, err
	}
	return out.Config.DefaultModel, out.Config.DefaultReasoningEffort, out.Config.DefaultFastMode, nil
}

// CmpRefKind is ReferenceKindInfo: one kind the @ picker can search.
type CmpRefKind struct {
	Kind      string   `json:"kind"`
	Label     string   `json:"label"`
	Prefixes  []string `json:"prefixes"`
	Order     int      `json:"order"`
	Scope     string   `json:"scope"`
	Available bool     `json:"available"`
}

// CmpRefCandidate is ReferenceCandidate: a search hit in the @ picker.
type CmpRefCandidate struct {
	URI      string  `json:"uri"`
	Kind     string  `json:"kind"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle,omitempty"`
	Score    float64 `json:"score,omitempty"`
}

// CmpRefKinds is referencesApiClient.getKinds (GET /api/refs/kinds).
func (c *Client) CmpRefKinds(ctx context.Context) ([]CmpRefKind, error) {
	var out struct {
		Kinds []CmpRefKind `json:"kinds"`
	}
	return out.Kinds, c.do(ctx, http.MethodGet, "/api/refs/kinds", nil, &out)
}

// CmpRefSearch is referencesApiClient.search (GET /api/refs/search).
func (c *Client) CmpRefSearch(ctx context.Context, q, kind, threadID, workspaceID string, perKind int, favorites bool) ([]CmpRefCandidate, error) {
	v := url.Values{}
	v.Set("q", q)
	if tz := cmpTimeZone(); tz != "" {
		v.Set("timeZone", tz)
	}
	// The picker's own words (date names, crystal stages) in the UI's language.
	v.Set("lang", i18n.Language())
	if kind != "" {
		v.Set("kinds", kind)
	}
	if threadID != "" {
		v.Set("threadId", threadID)
	}
	if workspaceID != "" {
		v.Set("workspaceId", workspaceID)
	}
	if perKind > 0 {
		v.Set("limitPerKind", fmt.Sprint(perKind))
	}
	if favorites {
		v.Set("favoritesOnly", "true")
	}
	var out struct {
		Results []CmpRefCandidate `json:"results"`
	}
	return out.Results, c.do(ctx, http.MethodGet, "/api/refs/search?"+v.Encode(), nil, &out)
}

// CmpDeleteSnippet is referencesApiClient.deleteSnippet.
func (c *Client) CmpDeleteSnippet(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/refs/snippets/"+url.PathEscape(id), nil, nil)
}

// cmpTimeZone is Intl's resolved IANA zone: $TZ, else the zone
// /etc/localtime links to.
func cmpTimeZone() string {
	if tz := time.Local.String(); tz != "" && tz != "Local" {
		return cmpZoneAlias(tz)
	}
	if l, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(l, "zoneinfo/"); i >= 0 {
			return cmpZoneAlias(l[i+len("zoneinfo/"):])
		}
	}
	return ""
}

// cmpZoneAlias is the canonical name of a tzdata "backward" link, as
// Intl.DateTimeFormat reports it (macOS links /etc/localtime to US/*).
func cmpZoneAlias(z string) string {
	switch z {
	case "US/Pacific", "PST8PDT":
		return "America/Los_Angeles"
	case "US/Mountain", "MST7MDT":
		return "America/Denver"
	case "US/Arizona":
		return "America/Phoenix"
	case "US/Central", "CST6CDT":
		return "America/Chicago"
	case "US/Eastern", "EST5EDT":
		return "America/New_York"
	case "US/Alaska":
		return "America/Anchorage"
	case "US/Hawaii":
		return "Pacific/Honolulu"
	case "PRC":
		return "Asia/Shanghai"
	case "ROC":
		return "Asia/Taipei"
	case "Japan":
		return "Asia/Tokyo"
	case "ROK":
		return "Asia/Seoul"
	case "GB":
		return "Europe/London"
	case "UTC", "UCT", "Etc/UTC", "Etc/UCT", "Universal", "Zulu", "Etc/Universal", "Etc/Zulu":
		return "UTC"
	}
	return z
}

// CmpSetGoal is PUT /api/threads/:id/goal: work until condition holds,
// checked after every turn.
func (c *Client) CmpSetGoal(ctx context.Context, threadID, condition, model string) error {
	body := map[string]any{"condition": condition}
	if model != "" {
		body["model"] = model
	}
	return c.do(ctx, http.MethodPut, "/api/threads/"+url.PathEscape(threadID)+"/goal", body, nil)
}

// CmpSetLoop is PUT /api/threads/:id/loop: prompt leads with an interval.
func (c *Client) CmpSetLoop(ctx context.Context, threadID, prompt, model string) error {
	body := map[string]any{"prompt": prompt}
	if model != "" {
		body["model"] = model
	}
	return c.do(ctx, http.MethodPut, "/api/threads/"+url.PathEscape(threadID)+"/loop", body, nil)
}
