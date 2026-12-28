package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The Memory settings page's endpoints (MemorySettings.tsx,
// MemorySleepCard.tsx, EmbeddingModelSelector.tsx).

// MemoryMeta is a memory's metadata.
type MemoryMeta struct {
	Source      string  `json:"source,omitempty"`
	AccessCount float64 `json:"accessCount,omitempty"`
	Durability  string  `json:"durability,omitempty"`
	// ActivitySource is set on what the screen activity analyzer taught.
	ActivitySource string `json:"activitySource,omitempty"`
}

// MemoryFromActivity and MemoryFromOther pick the memories the screen
// activity analyzer taught, or all the others ("" is every memory).
const (
	MemoryFromActivity = "activity"
	MemoryFromOther    = "chat"
)

// Memory is one stored memory.
type Memory struct {
	ID        string     `json:"id"`
	Content   string     `json:"content"`
	Metadata  MemoryMeta `json:"metadata"`
	ThreadID  string     `json:"threadId,omitempty"`
	MessageID string     `json:"messageId,omitempty"`
	CreatedAt string     `json:"createdAt"`
	UpdatedAt string     `json:"updatedAt"`
	Score     float64    `json:"score,omitempty"`
}

// MemoryStats is GET /api/memories/stats.
type MemoryStats struct {
	Total    float64            `json:"total"`
	BySource map[string]float64 `json:"bySource"`
	ByThread map[string]float64 `json:"byThread"`
	// Activity counts the memories from screen activity; a server that
	// can't tell them apart sends none.
	Activity float64 `json:"activity"`

	// Extraction is there while the model memories are extracted with fails.
	Extraction *MemoryExtraction `json:"extraction"`
}

// MemoryExtraction is why no memories were extracted last time.
type MemoryExtraction struct {
	Model   string `json:"model"` // providerId:modelId
	Error   string `json:"error"`
	At      string `json:"at"`
	InARow  int    `json:"inARow"`
	StoodIn string `json:"stoodIn"` // the chat's model, when it did it instead
}

// MemoryThread is the id and title of a thread a memory came from.
type MemoryThread struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// MemoryProvider is the slice of a provider the embedding picker reads.
type MemoryProvider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseURL"`
	Enabled bool   `json:"enabled"`
	Icon    string `json:"icon"`

	AvailableModels []MemoryProviderModel `json:"availableModels"`
}

// MemoryProviderModel is one of GET /api/providers/:id/models.
type MemoryProviderModel struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Capabilities struct {
		Embedding *bool `json:"embedding"`
	} `json:"capabilities"`
}

// MemoryLocalModel is a local embedding model.
type MemoryLocalModel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SizeLabel  string `json:"sizeLabel"`
	Downloaded bool   `json:"downloaded"`
}

// MemoryRebuildProgress is the memory-rebuild-progress event.
type MemoryRebuildProgress struct {
	Status  string  `json:"status"`
	Total   float64 `json:"total"`
	Current float64 `json:"current"`
	Error   string  `json:"error,omitempty"`
}

// MemoryEmbedProgress is the local-embedding-progress event.
type MemoryEmbedProgress struct {
	Status      string   `json:"status"`
	ModelID     string   `json:"modelId"`
	Progress    float64  `json:"progress"`
	Error       string   `json:"error,omitempty"`
	LoadedBytes *float64 `json:"loadedBytes,omitempty"`
	TotalBytes  *float64 `json:"totalBytes,omitempty"`
	Speed       *float64 `json:"speed,omitempty"`
}

// MemorySleepRun is one sleep cycle.
type MemorySleepRun struct {
	ID                 string  `json:"id"`
	StartedAt          string  `json:"startedAt"`
	Status             string  `json:"status"`
	Trigger            string  `json:"trigger"`
	Examined           float64 `json:"examined"`
	ArchivedExact      float64 `json:"archivedExact"`
	ArchivedExpired    float64 `json:"archivedExpired"`
	ArchivedSimilarity float64 `json:"archivedSimilarity"`
	ArchivedLlm        float64 `json:"archivedLlm"`
	InputTokens        float64 `json:"inputTokens"`
	OutputTokens       float64 `json:"outputTokens"`
	Error              string  `json:"error"`
}

// MemorySleepStatus is GET /api/memories/sleep/status.
type MemorySleepStatus struct {
	Sleeping     bool            `json:"sleeping"`
	LastRun      *MemorySleepRun `json:"lastRun"`
	NextRunDate  string          `json:"nextRunDate"`
	ArchiveCount float64         `json:"archiveCount"`
}

// MemorySleepReport is the dry-run preview's report.
type MemorySleepReport struct {
	ArchiveProposed   []json.RawMessage `json:"archiveProposed"`
	SynthesisProposed []struct {
		Content string `json:"content"`
	} `json:"synthesisProposed"`
	InputTokens  float64 `json:"inputTokens"`
	OutputTokens float64 `json:"outputTokens"`
	Skipped      string  `json:"skipped"`
}

// MemoryArchiveEntry is one archived memory.
type MemoryArchiveEntry struct {
	ID             string `json:"id"`
	OriginalID     string `json:"originalId"`
	Content        string `json:"content"`
	ArchivedAt     string `json:"archivedAt"`
	ArchivedReason string `json:"archivedReason"`
	MergedInto     string `json:"mergedInto"`
}

// memRaw sends a request and returns the status and body, leaving error
// bodies to the caller (the page shows `error || message` + details).
func (c *Client) memRaw(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

// memErrText is `${error || message || fallback}${details ? ": "+details : ""}`.
func memErrText(status int, data []byte, fallback string) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Details any    `json:"details"`
	}
	_ = json.Unmarshal(data, &e)
	msg := e.Error
	if msg == "" {
		msg = e.Message
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	if msg == "" {
		msg = fmt.Sprintf("%s: %d", fallback, status)
	}
	if e.Details != nil && e.Details != "" {
		msg += fmt.Sprintf(": %v", e.Details)
	}
	return msg
}

// MemoryList is GET /api/memories (paginated, or the legacy flat array);
// from is MemoryFromActivity, MemoryFromOther or "".
func (c *Client) MemoryList(ctx context.Context, from string, limit, offset int) ([]Memory, int, error) {
	path := fmt.Sprintf("/api/memories?limit=%d&offset=%d", limit, offset)
	if from != "" {
		path += "&from=" + url.QueryEscape(from)
	}
	st, data, err := c.memRaw(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, 0, err
	}
	if st < 200 || st > 299 {
		return nil, 0, &Error{Status: st, Message: string(data)}
	}
	return memDecodeList(data)
}

func memDecodeList(data []byte) ([]Memory, int, error) {
	if t := bytes.TrimSpace(data); len(t) > 0 && t[0] == '[' {
		var flat []Memory
		err := json.Unmarshal(t, &flat)
		return flat, len(flat), err
	}
	var page struct {
		Items []Memory `json:"items"`
		Total int      `json:"total"`
	}
	err := json.Unmarshal(data, &page)
	return page.Items, page.Total, err
}

// MemoryExportList is every live memory, as raw JSON objects.
func (c *Client) MemoryExportList(ctx context.Context) ([]json.RawMessage, error) {
	st, data, err := c.memRaw(ctx, http.MethodGet, "/api/memories?limit=100000", nil)
	if err != nil {
		return nil, err
	}
	if st < 200 || st > 299 {
		return nil, fmt.Errorf("Memories endpoint returned %d", st)
	}
	if t := bytes.TrimSpace(data); len(t) > 0 && t[0] == '[' {
		var flat []json.RawMessage
		return flat, json.Unmarshal(t, &flat)
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	return page.Items, json.Unmarshal(data, &page)
}

// MemoryStats is GET /api/memories/stats.
func (c *Client) MemoryStats(ctx context.Context) (*MemoryStats, error) {
	var out MemoryStats
	if err := c.do(ctx, http.MethodGet, "/api/memories/stats", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MemoryAdd is POST /api/memories with a manual memory. A failure
// returns the page's error text.
func (c *Client) MemoryAdd(ctx context.Context, content string) (string, error) {
	st, data, err := c.memRaw(ctx, http.MethodPost, "/api/memories", map[string]any{
		"content": content, "metadata": map[string]any{"source": "manual"},
	})
	if err != nil {
		return "", err
	}
	if st < 200 || st > 299 {
		return memErrText(st, data, "Failed to add memory"), nil
	}
	return "", nil
}

// MemoryUpdate is PUT /api/memories/:id.
func (c *Client) MemoryUpdate(ctx context.Context, id, content string) error {
	return c.do(ctx, http.MethodPut, "/api/memories/"+url.PathEscape(id), map[string]any{"content": content}, nil)
}

// MemoryUpdateDurability is PUT /api/memories/:id with only metadata.durability
// ("permanent" or "temporary"); the content stays as it is.
func (c *Client) MemoryUpdateDurability(ctx context.Context, id, durability string) error {
	return c.do(ctx, http.MethodPut, "/api/memories/"+url.PathEscape(id), map[string]any{"metadata": map[string]any{"durability": durability}}, nil)
}

// MemoryDelete is DELETE /api/memories/:id.
func (c *Client) MemoryDelete(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/memories/"+url.PathEscape(id), nil, nil)
}

// MemoryClear is DELETE /api/memories, or with from POST
// /api/memories/clear: a server too old to know from has no such route and
// deletes nothing, where a query on the DELETE would have it delete all.
func (c *Client) MemoryClear(ctx context.Context, from string) error {
	if from != "" {
		return c.do(ctx, http.MethodPost, "/api/memories/clear", map[string]any{"from": from}, nil)
	}
	return c.do(ctx, http.MethodDelete, "/api/memories", nil, nil)
}

// MemorySearch is POST /api/memories/search. A failure returns the
// page's error text.
func (c *Client) MemorySearch(ctx context.Context, query string) ([]Memory, string, string, error) {
	st, data, err := c.memRaw(ctx, http.MethodPost, "/api/memories/search", map[string]any{"query": query, "limit": 10})
	if err != nil {
		return nil, "", "", err
	}
	if st < 200 || st > 299 {
		return nil, "", memErrText(st, data, "Search failed"), nil
	}
	var out struct {
		Results        []Memory `json:"results"`
		RewrittenQuery string   `json:"rewrittenQuery"`
	}
	err = json.Unmarshal(data, &out)
	return out.Results, out.RewrittenQuery, "", err
}

// MemoryThreads is GET /api/threads?ids=….
func (c *Client) MemoryThreads(ctx context.Context, ids []string) ([]MemoryThread, error) {
	var out []MemoryThread
	return out, c.do(ctx, http.MethodGet, "/api/threads?ids="+strings.Join(ids, ","), nil, &out)
}

// MemoryNeedsRebuild is GET /api/settings's needsEmbeddingRebuild.
func (c *Client) MemoryNeedsRebuild(ctx context.Context) (bool, error) {
	var out struct {
		Needs bool `json:"needsEmbeddingRebuild"`
	}
	return out.Needs, c.do(ctx, http.MethodGet, "/api/settings", nil, &out)
}

// MemorySaveSettings is PUT /api/settings, reporting needsEmbeddingRebuild.
func (c *Client) MemorySaveSettings(ctx context.Context, patch map[string]any) (bool, error) {
	var out struct {
		Needs bool `json:"needsEmbeddingRebuild"`
	}
	return out.Needs, c.do(ctx, http.MethodPut, "/api/settings", patch, &out)
}

// MemoryRebuild is POST /api/memories/rebuild.
func (c *Client) MemoryRebuild(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/memories/rebuild", nil, nil)
}

// MemoryCancelRebuild is POST /api/memories/cancel-rebuild.
func (c *Client) MemoryCancelRebuild(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/memories/cancel-rebuild", nil, nil)
}

// MemorySleepStatus is GET /api/memories/sleep/status.
func (c *Client) MemorySleepStatus(ctx context.Context) (*MemorySleepStatus, error) {
	var out MemorySleepStatus
	if err := c.do(ctx, http.MethodGet, "/api/memories/sleep/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MemorySleepRuns is GET /api/memories/sleep/runs.
func (c *Client) MemorySleepRuns(ctx context.Context, limit int) ([]MemorySleepRun, error) {
	var out struct {
		Runs []MemorySleepRun `json:"runs"`
	}
	return out.Runs, c.do(ctx, http.MethodGet, fmt.Sprintf("/api/memories/sleep/runs?limit=%d", limit), nil, &out)
}

// MemorySleepRun is POST /api/memories/sleep/run; it returns the
// result's error text when success is false.
func (c *Client) MemorySleepRun(ctx context.Context) (string, error) {
	var out struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/memories/sleep/run", nil, &out); err != nil {
		return "", err
	}
	if !out.Success && out.Error == "" {
		return "\x00", nil // failure without a message
	}
	return out.Error, nil
}

// MemorySleepPreview is POST /api/memories/sleep/preview.
func (c *Client) MemorySleepPreview(ctx context.Context) (*MemorySleepReport, string, error) {
	var out struct {
		Success bool               `json:"success"`
		Report  *MemorySleepReport `json:"report"`
		Error   string             `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/memories/sleep/preview", nil, &out); err != nil {
		return nil, "", err
	}
	if !out.Success || out.Report == nil {
		if out.Error == "" {
			out.Error = "\x00"
		}
		return nil, out.Error, nil
	}
	return out.Report, "", nil
}

// MemorySleepCancel is POST /api/memories/sleep/cancel.
func (c *Client) MemorySleepCancel(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/memories/sleep/cancel", nil, nil)
}

// MemoryArchive is GET /api/memories/archive.
func (c *Client) MemoryArchive(ctx context.Context, limit, offset int) ([]MemoryArchiveEntry, int, error) {
	var out struct {
		Items []MemoryArchiveEntry `json:"items"`
		Total int                  `json:"total"`
	}
	q := fmt.Sprintf("/api/memories/archive?limit=%d", limit)
	if offset >= 0 {
		q += fmt.Sprintf("&offset=%d", offset)
	}
	return out.Items, out.Total, c.do(ctx, http.MethodGet, q, nil, &out)
}

// MemoryArchiveRaw is every archive entry as raw JSON (the export).
func (c *Client) MemoryArchiveRaw(ctx context.Context) ([]json.RawMessage, int, error) {
	var out struct {
		Items []json.RawMessage `json:"items"`
		Total int               `json:"total"`
	}
	return out.Items, out.Total, c.do(ctx, http.MethodGet, "/api/memories/archive?limit=100000", nil, &out)
}

// MemoryRestore is POST /api/memories/archive/:id/restore: the merged
// target's content when it is still live, or the failure text.
func (c *Client) MemoryRestore(ctx context.Context, id string) (merged string, failure string, err error) {
	var out struct {
		Success      bool `json:"success"`
		MergedTarget *struct {
			Content string `json:"content"`
		} `json:"mergedTarget"`
		Error string `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/memories/archive/"+url.PathEscape(id)+"/restore", nil, &out); err != nil {
		return "", "", err
	}
	if !out.Success {
		if out.Error == "" {
			out.Error = "\x00"
		}
		return "", out.Error, nil
	}
	if out.MergedTarget != nil {
		return out.MergedTarget.Content, "", nil
	}
	return "", "", nil
}

// MemoryProviders is GET /api/providers with the fields the embedding
// picker needs.
func (c *Client) MemoryProviders(ctx context.Context) ([]MemoryProvider, error) {
	var out []MemoryProvider
	return out, c.do(ctx, http.MethodGet, "/api/providers", nil, &out)
}

// MemoryProviderModels is GET /api/providers/:id/models.
func (c *Client) MemoryProviderModels(ctx context.Context, id string) ([]MemoryProviderModel, error) {
	var out struct {
		Models []MemoryProviderModel `json:"models"`
	}
	return out.Models, c.do(ctx, http.MethodGet, "/api/providers/"+url.PathEscape(id)+"/models", nil, &out)
}

// MemoryLocalModels is GET /api/local-embeddings/models.
func (c *Client) MemoryLocalModels(ctx context.Context) ([]MemoryLocalModel, error) {
	var out struct {
		Models []MemoryLocalModel `json:"models"`
	}
	return out.Models, c.do(ctx, http.MethodGet, "/api/local-embeddings/models", nil, &out)
}

// MemoryLocalDownload is POST /api/local-embeddings/download.
func (c *Client) MemoryLocalDownload(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/api/local-embeddings/download", map[string]any{"modelId": id}, nil)
}
