package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Client talks to the Alma REST API (electron/server.ts). There is no auth;
// the server binds 127.0.0.1 only.
type Client struct {
	Base string
	HTTP *http.Client
	// Remote: the server is another computer's (through the herdr
	// tunnel), so a path it names is not on this computer's disk. Its
	// big reads are revalidated (revalidate.go).
	Remote bool

	// repo is the repository inside a workspace its git calls are for
	// (InRepo), "" for the workspace folder.
	repo string

	reval *revalidateCache // shared by copies of the Client (y1.go)
}

// NewClient returns a client for base, e.g. http://127.0.0.1:23001.
func NewClient(base string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}, reval: &revalidateCache{}}
}

// Error is a non-2xx response ({"error": "..."}). Code is the reason's name
// when the server gives one ({"error": {"code", "message"}}).
type Error struct {
	Status  int
	Message string
	Code    string
}

// loopbackAPI is a URL a server writes for itself: its own /api/ route on
// localhost, whatever port it runs on.
var loopbackAPI = lazyre.New(`(?i)^https?://(?:localhost|127\.0\.0\.1|\[::1\])(?::\d+)?(/api/.*)$`)

// Own is the address of u for this client. A remote server names its own
// files (an uploaded image, a gallery-cache file) as http://localhost:port/api/…,
// which on this computer is this computer's server, or nothing: they go
// through the tunnel to that server instead. A browser is as far away: the
// page may be open by a LAN address, on a phone, where localhost is nothing.
func (c *Client) Own(u string) string {
	if c == nil {
		return u
	}
	if strings.HasPrefix(u, "/api/") {
		return c.Base + u
	}
	if (c.Remote || inBrowser) && !strings.HasPrefix(u, c.Base+"/") { // the tunnel itself may be on loopback (a relay here)
		if m := loopbackAPI.FindStringSubmatch(u); m != nil {
			return c.Base + m[1]
		}
	}
	return u
}

// inBrowser: this is the Web UI, whose server is the page's own origin.
var inBrowser = runtime.GOOS == "js"

func (e *Error) Error() string { return fmt.Sprintf("alma api %d: %s", e.Status, e.Message) }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doReq(ctx, method, path, body, out, false)
}

// getRevalidated is a GET whose body a remote client keeps with its ETag
// (revalidate.go): an unchanged one comes back as an empty 304.
func (c *Client) getRevalidated(ctx context.Context, path string, out any) error {
	return c.doReq(ctx, http.MethodGet, path, nil, out, c != nil && c.Remote)
}

// rawBody is a request body sent as it is (application/octet-stream)
// rather than as JSON.
type rawBody struct{ r io.Reader }

func (c *Client) doReq(ctx context.Context, method, path string, body, out any, revalidate bool) error {
	if c == nil {
		return fmt.Errorf("alma api: not connected (%s %s)", method, path)
	}
	path = c.inRepoPath(path)
	var rd io.Reader
	ctype := "application/json"
	if rb, ok := body.(rawBody); ok {
		rd, ctype = rb.r, "application/octet-stream"
	} else if body != nil {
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
		req.Header.Set("Content-Type", ctype)
	}
	var held []byte
	if revalidate {
		var tag string
		if tag, held = c.reval.get(path); tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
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
	if revalidate {
		switch {
		case resp.StatusCode == http.StatusNotModified && held != nil:
			data = held
			resp.StatusCode = http.StatusOK
		case resp.StatusCode >= 200 && resp.StatusCode <= 299:
			c.reval.put(path, resp.Header.Get("ETag"), data)
		default:
			c.reval.drop(path)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, code := parseAPIError(data)
		return &Error{Status: resp.StatusCode, Message: msg, Code: code}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// parseAPIError extracts a readable message, and the reason's code when there
// is one, from non-2xx responses carrying either {"error":"..."} or
// {"error":{"code":"...","message":"..."}}, falling back to the raw trimmed
// body.
func parseAPIError(data []byte) (msg, code string) {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && len(e.Error) > 0 {
		var s string
		if json.Unmarshal(e.Error, &s) == nil && s != "" {
			return s, ""
		}
		var obj struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &obj) == nil && obj.Message != "" {
			return obj.Message, obj.Code
		}
	}
	return strings.TrimSpace(string(data)), ""
}

// Threads lists sidebar threads (server order: favorites, pins, updatedAt).
// fields=list, as chatApiClient.getThreads asks: the metadata leaves out the
// per-message bookkeeping (activePath, savedTails), which Thread fetches.
func (c *Client) Threads(ctx context.Context, showExternal bool) ([]Thread, error) {
	p := "/api/threads?fields=list"
	if showExternal {
		p += "&showExternal=true"
	}
	var out []Thread
	err := c.getRevalidated(ctx, p, &out)
	r3SortThreads(out)
	return out, err
}

// Thread fetches a thread with its active-path messages.
func (c *Client) Thread(ctx context.Context, id string) (*ThreadWithMessages, error) {
	var out ThreadWithMessages
	if err := c.do(ctx, http.MethodGet, "/api/threads/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ThreadWindow fetches one page of a thread's active path: the last tail
// messages, or (before set) the limit messages before that id. A server
// whose path no longer holds before answers 409 (code window_anchor_gone).
// An older server ignores the window and sends the whole thread.
func (c *Client) ThreadWindow(ctx context.Context, id string, tail int, before string, limit int) (*ThreadWithMessages, error) {
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
		q.Set("limit", strconv.Itoa(limit))
	} else {
		q.Set("tail", strconv.Itoa(tail))
	}
	var out ThreadWithMessages
	// The tail is read on every entry and reconnect; an earlier page once.
	path := "/api/threads/" + url.PathEscape(id) + "?" + q.Encode()
	if err := c.doReq(ctx, http.MethodGet, path, nil, &out, c != nil && c.Remote && before == ""); err != nil {
		return nil, err
	}
	return &out, nil
}

// ThreadTurn is one message the user sent on a thread's active path.
type ThreadTurn struct {
	ID   string `json:"id"`
	Text string `json:"text"` // its text parts' text, clipped to 400 characters
}

// ThreadTurns is every message the user sent on the thread's active path,
// oldest first (GET /api/threads/:id/turns): a long thread is read a page
// at a time (ThreadWindow), and its message rail still marks them all. An
// older server answers 404.
func (c *Client) ThreadTurns(ctx context.Context, id string) ([]ThreadTurn, error) {
	var out struct {
		Turns []ThreadTurn `json:"turns"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/threads/"+url.PathEscape(id)+"/turns", nil, &out); err != nil {
		return nil, err
	}
	if out.Turns == nil {
		out.Turns = []ThreadTurn{}
	}
	return out.Turns, nil
}

// NewThreadTitle makes the server generate a title after the first turn.
const NewThreadTitle = "New Chat"

// CreateThread creates a thread. body: title (required), model, workspaceId, …
func (c *Client) CreateThread(ctx context.Context, body map[string]any) (*Thread, error) {
	if _, ok := body["title"]; !ok {
		body["title"] = NewThreadTitle
	}
	var out Thread
	err := c.do(ctx, http.MethodPost, "/api/threads", body, &out)
	if err == nil && Gb1OnThreadCreated != nil {
		Gb1OnThreadCreated(c, body, &out)
	}
	return &out, err
}

// UpdateThread patches thread fields (title, model, reasoningEffort, isFavorited, skipUpdatedAt…).
func (c *Client) UpdateThread(ctx context.Context, id string, patch map[string]any) (*Thread, error) {
	var out Thread
	return &out, c.do(ctx, http.MethodPut, "/api/threads/"+url.PathEscape(id), patch, &out)
}

// RegenerateThreadTitle names the thread again from its conversation as it
// stands; the new title also arrives as title_generated.
func (c *Client) RegenerateThreadTitle(ctx context.Context, id string) (string, error) {
	var out struct {
		Title string `json:"title"`
	}
	err := c.do(ctx, http.MethodPost, "/api/threads/"+url.PathEscape(id)+"/regenerate-title", map[string]any{}, &out)
	return out.Title, err
}

// SetSidebarPin pins a thread into slot 1–3, or unpins it (nil).
func (c *Client) SetSidebarPin(ctx context.Context, id string, slot *int) error {
	return c.do(ctx, http.MethodPut, "/api/threads/"+url.PathEscape(id)+"/sidebar-pin", map[string]any{"slot": slot}, nil)
}

// DeleteThread deletes a thread (stops its generation): it goes to Recently
// Deleted for 30 days (trash.go), an incognito one for good.
func (c *Client) DeleteThread(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/threads/"+url.PathEscape(id), nil, nil)
}

// DeleteMessage deletes one message.
func (c *Client) DeleteMessage(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/messages/"+url.PathEscape(id), nil, nil)
}

// DedupeRepliesResult is the data payload of POST /api/threads/:id/dedupe-replies.
type DedupeRepliesResult struct {
	Removed int `json:"removed"`
	Kept    int `json:"kept"`
}

// DedupeReplies collapses duplicate assistant replies on a thread's active path.
// When messageID is non-empty, only duplicates of that assistant message's block are removed.
func (c *Client) DedupeReplies(ctx context.Context, threadID, messageID string) (DedupeRepliesResult, error) {
	body := map[string]any{}
	if messageID != "" {
		body["messageId"] = messageID
	}
	var out struct {
		Success bool                `json:"success"`
		Data    DedupeRepliesResult `json:"data"`
	}
	err := c.do(ctx, http.MethodPost, "/api/threads/"+url.PathEscape(threadID)+"/dedupe-replies", body, &out)
	return out.Data, err
}

// BranchThread copies a thread up to targetMessageID into a new thread.
func (c *Client) BranchThread(ctx context.Context, sourceID, targetMessageID string) (*ThreadWithMessages, error) {
	return c.BranchThreadTitled(ctx, sourceID, targetMessageID, "")
}

// BranchThreadTitled is BranchThread with the new thread's title ("" lets
// the server name it).
func (c *Client) BranchThreadTitled(ctx context.Context, sourceID, targetMessageID, title string) (*ThreadWithMessages, error) {
	body := map[string]any{"targetMessageId": targetMessageID}
	if title != "" {
		body["title"] = title
	}
	return c.branchThread(ctx, sourceID, body)
}

// BranchSideChat branches a thread into a side chat beside it: a branch
// marked with what it is beside, how much of it is copied, and run, whether
// it may run commands (metadata.side; an older server leaves the mark out).
func (c *Client) BranchSideChat(ctx context.Context, sourceID, targetMessageID, title string, run bool) (*ThreadWithMessages, error) {
	return c.branchThread(ctx, sourceID, map[string]any{"targetMessageId": targetMessageID, "title": title, "side": map[string]any{"run": run}})
}

// SideChat is a row of GET /api/side-chats.
type SideChat struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	Parent    string          `json:"parent"`
	Base      int             `json:"base"`
	Run       bool            `json:"run"`
	UpdatedAt string          `json:"updatedAt"`
	SideChat  json.RawMessage `json:"sideChat"`
}

// SideChats is the side chats beside parent: a thread's ID, or
// "agent:<host>:<session>". An older server has no such route (404).
func (c *Client) SideChats(ctx context.Context, parent string) ([]SideChat, error) {
	var out []SideChat
	return out, c.do(ctx, http.MethodGet, "/api/side-chats?parent="+url.QueryEscape(parent), nil, &out)
}

// ThreadsByID is GET /api/threads?ids=…: those of ids that are there, the
// ones no list shows too.
func (c *Client) ThreadsByID(ctx context.Context, ids []string) ([]Thread, error) {
	var out []Thread
	return out, c.do(ctx, http.MethodGet, "/api/threads?ids="+url.QueryEscape(strings.Join(ids, ",")), nil, &out)
}

func (c *Client) branchThread(ctx context.Context, sourceID string, body map[string]any) (*ThreadWithMessages, error) {
	var out ThreadWithMessages
	if err := c.do(ctx, http.MethodPost, "/api/threads/"+url.PathEscape(sourceID)+"/branch", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SwitchVersion moves the active path to the prev/next sibling version.
func (c *Client) SwitchVersion(ctx context.Context, messageID, direction string) ([]string, error) {
	var out struct {
		ActivePath []string `json:"activePath"`
	}
	err := c.do(ctx, http.MethodPost, "/api/messages/"+url.PathEscape(messageID)+"/switch-version", map[string]any{"direction": direction}, &out)
	return out.ActivePath, err
}

// Model is one entry of GET /api/models.
type Model struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	ProviderType string `json:"providerType"`
	ProviderIcon string `json:"providerIcon"` // w7: a custom provider's brand icon
	ID           string `json:"id"`
	Name         string `json:"name"`
	Capabilities struct {
		Reasoning       bool     `json:"reasoning"`
		Vision          bool     `json:"vision"`
		FunctionCalling bool     `json:"functionCalling"`
		ReasoningLevels []string `json:"reasoningLevels,omitempty"`
		ContextWindow   int      `json:"contextWindow,omitempty"`
	} `json:"capabilities"`
}

// Key is the "providerId:modelId" form used everywhere.
func (m Model) Key() string { return m.ProviderID + ":" + m.ID }

// Models lists every enabled model across providers.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var out struct {
		Data []Model `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/api/models", nil, &out)
	for i := range out.Data {
		out.Data[i].Name = ModelDisplayName(out.Data[i].Name, out.Data[i].ID)
	}
	return out.Data, err
}

// Settings returns the settings object as raw sections.
func (c *Client) Settings(ctx context.Context) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	return out, c.do(ctx, http.MethodGet, "/api/settings", nil, &out)
}

// UpdateSettings deep-merges a partial settings object.
func (c *Client) UpdateSettings(ctx context.Context, patch map[string]any) error {
	return c.do(ctx, http.MethodPut, "/api/settings", patch, nil)
}

// WSURL is the WebSocket URL for a path such as /ws/threads.
func (c *Client) WSURL(path string) string {
	u := c.Base
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + u[len("https://"):]
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + u[len("http://"):]
	}
	return u + path
}

// DisplayName is the model's name, falling back to its id.
func (m Model) DisplayName() string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

// ContextUsage is GET /api/threads/:id/context-usage: how full the
// model's context window is, as the composer's gauge shows it.
type ContextUsage struct {
	UsagePercent  float64 `json:"usagePercent"`
	TotalTokens   int     `json:"totalTokens"`
	ContextWindow int     `json:"contextWindow"`
	// OutputReserve: mid-turn auto-compaction fires at the lower of the
	// threshold and ContextWindow − OutputReserve (0 from older servers).
	OutputReserve int `json:"outputReserve"`
	// CompactWindow: where a Claude Code agent compacts on its own (its
	// autoCompactWindow), when under ContextWindow; 0 otherwise.
	CompactWindow int `json:"compactWindow"`
	// PendingTokens: as a mid-turn compaction starts, Alma's estimate of
	// the tool results the last step returned, on top of the measured
	// TotalTokens (0 otherwise). Only explained, never added to the gauge.
	PendingTokens int `json:"pendingTokens"`
}

// ContextUsage fetches a thread's context usage against model.
func (c *Client) ContextUsage(ctx context.Context, threadID, model string) (*ContextUsage, error) {
	var out ContextUsage
	p := "/api/threads/" + url.PathEscape(threadID) + "/context-usage?model=" + url.QueryEscape(model)
	if err := c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ContextImage is one image the next request would carry: a user's
// attachment or a tool's picture, and whether the user took it out of the
// context (GET/PUT /api/threads/:id/context-images).
type ContextImage struct {
	Key       string `json:"key"`
	MessageID string `json:"messageId"`
	Source    string `json:"source"` // "attachment" or "tool"
	ToolName  string `json:"toolName"`
	URL       string `json:"url"` // a /api/gallery/cache/ path or an http(s) URL; "" when inline
	Excluded  bool   `json:"excluded"`
}

// ContextImages is a thread's images, oldest first.
type ContextImages struct {
	Images []ContextImage `json:"images"`
}

// ContextImages lists the images in a thread's context.
func (c *Client) ContextImages(ctx context.Context, threadID string) (*ContextImages, error) {
	var out ContextImages
	if err := c.do(ctx, http.MethodGet, "/api/threads/"+url.PathEscape(threadID)+"/context-images", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetContextImages sets which images are out of the context: keepRecent >= 0
// keeps the newest keepRecent and takes the rest out; otherwise excluded is
// the whole set.
func (c *Client) SetContextImages(ctx context.Context, threadID string, excluded []string, keepRecent int) (*ContextImages, error) {
	body := map[string]any{"excluded": excluded}
	if keepRecent >= 0 {
		body = map[string]any{"keepRecent": keepRecent}
	} else if excluded == nil {
		body["excluded"] = []string{}
	}
	var out ContextImages
	if err := c.do(ctx, http.MethodPut, "/api/threads/"+url.PathEscape(threadID)+"/context-images", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ToolModel is GET /api/tool-model: the model used for titles and memory,
// "" when none is configured or auto-detected.
func (c *Client) ToolModel(ctx context.Context) (string, error) {
	var out struct {
		Model json.RawMessage `json:"model"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/tool-model", nil, &out); err != nil {
		return "", err
	}
	var model string
	if len(out.Model) == 0 || json.Unmarshal(out.Model, &model) != nil {
		return "", nil // null: none configured or detected
	}
	return model, nil
}

// ToolModelTest is POST /api/tool-model/test's answer.
type ToolModelTest struct {
	Success       bool     `json:"success"`
	SelectedTools []string `json:"selectedTools,omitempty"`
	Error         string   `json:"error,omitempty"`
	Metrics       struct {
		TotalTimeMs float64 `json:"totalTimeMs"`
		// InteractiveBudgetMs is how long a reply waits for the tool pick
		// (ANALYSIS_HEAD_START_MS); 0 from a server that does not say.
		InteractiveBudgetMs float64 `json:"interactiveBudgetMs"`
	} `json:"metrics"`
	Pricing *struct {
		Input  *float64 `json:"input,omitempty"`
		Output *float64 `json:"output,omitempty"`
	} `json:"pricing,omitempty"`
}

// TestToolModel is POST /api/tool-model/test: one tool-selection round
// trip through model, timed and priced.
func (c *Client) TestToolModel(ctx context.Context, model string) (*ToolModelTest, error) {
	var out ToolModelTest
	if err := c.do(ctx, http.MethodPost, "/api/tool-model/test", map[string]any{"model": model}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Provider is one GET /api/providers entry, as far as Settings reads it.
type Provider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
}

// Providers is GET /api/providers.
func (c *Client) Providers(ctx context.Context) ([]Provider, error) {
	var out []Provider
	return out, c.do(ctx, http.MethodGet, "/api/providers", nil, &out)
}

// ThreadSearchResult is a thread GET /api/search/threads matched: the
// thread, how many of its messages matched, and those messages.
type ThreadSearchResult struct {
	Thread
	MatchCount int       `json:"matchCount"`
	Messages   []Message `json:"messages"`

	// Hits are up to five of the matched messages, best first; empty for a
	// thread found by its title alone.
	Hits []ThreadSearchHit `json:"hits"`
}

// ThreadSearchHit is one matched message and the words around the match.
type ThreadSearchHit struct {
	MessageID string `json:"messageId"`
	Snippet   string `json:"snippet"`
}

// SearchThreads is chatApiClient.searchThreads: the threads whose
// messages or title hold q, best first.
func (c *Client) SearchThreads(ctx context.Context, q string) ([]ThreadSearchResult, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	var out []ThreadSearchResult
	return out, c.do(ctx, http.MethodGet, "/api/search/threads?hits=5&q="+url.QueryEscape(q), nil, &out)
}

// FsEntry is a folder GET /api/fs/browse lists.
type FsEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// FsListing is GET /api/fs/browse's answer: the folders in Path on the
// server's computer.
type FsListing struct {
	Path      string    `json:"path"`
	Parent    *string   `json:"parent"`
	Home      string    `json:"home"`
	Entries   []FsEntry `json:"entries"`
	Truncated bool      `json:"truncated"`
	// Drives is a Windows computer's drive list ("This PC", above C:\),
	// a place to pass through, not a folder to choose.
	Drives bool `json:"drives"`
}

// FsBrowse lists the folders in path on the server's computer ("" = its
// home folder).
func (c *Client) FsBrowse(ctx context.Context, path string) (FsListing, error) {
	var out FsListing
	p := "/api/fs/browse"
	if path != "" {
		p += "?path=" + url.QueryEscape(path)
	}
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// SkillSuggestion answers a suggested skill on message id (POST
// /api/skill-suggestions/:id): accept saves it, otherwise it is dismissed.
// The card's new state also arrives as skill_extraction_progress.
// suggestion is the card's copy ({suggested, name, description, content}),
// which the server falls back to when the message row lacks one; nil sends
// none.
func (c *Client) SkillSuggestion(ctx context.Context, id string, accept bool, suggestion map[string]any) error {
	body := map[string]any{"accept": accept}
	if suggestion != nil {
		body["suggestion"] = suggestion
	}
	return c.do(ctx, http.MethodPost, "/api/skill-suggestions/"+url.PathEscape(id), body, nil)
}
