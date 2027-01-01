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

// CardShare describes a card published to share.alma.now (or a self-hosted
// share-server).
type CardShare struct {
	SourceKey     string `json:"sourceKey"`
	CardID        string `json:"cardId,omitempty"`
	Slug          string `json:"slug"`
	ShareURL      string `json:"shareUrl"`
	ServerURL     string `json:"serverUrl"`
	Title         string `json:"title"`
	PublishedHash string `json:"publishedHash"`
	CurrentHash   string `json:"currentHash,omitempty"`
	Visibility    string `json:"visibility"`
	ViewCount     int    `json:"viewCount"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	Updated       bool   `json:"updated,omitempty"`
}

// CardShareList is GET /api/cards/shares.
type CardShareList struct {
	Shares    []*CardShare          `json:"shares"`
	ByKey     map[string]*CardShare `json:"byKey"`
	ServerURL string                `json:"serverUrl"`
}

// CardShareReq is POST /api/cards/share or POST /api/cards/preview.
type CardShareReq struct {
	SourceKey     string  `json:"sourceKey"`
	CardID        string  `json:"cardId,omitempty"`
	Title         string  `json:"title,omitempty"`
	Description   string  `json:"description,omitempty"`
	HTML          string  `json:"html,omitempty"`
	HerdrPane     string  `json:"herdrPane,omitempty"`
	HerdrPath     string  `json:"herdrPath,omitempty"`
	Dark          bool    `json:"dark,omitempty"`
	ExpiresInDays *int    `json:"expiresInDays,omitempty"`
	Passcode      *string `json:"passcode,omitempty"`
}

// CardSharePatchReq is PATCH /api/cards/share. Omitted fields preserve existing
// values on the server; passcode "" clears passcode protection; expiresInDays 0
// sets never-expire.
type CardSharePatchReq struct {
	SourceKey     string  `json:"sourceKey"`
	Slug          string  `json:"slug"`
	ExpiresInDays *int    `json:"expiresInDays,omitempty"`
	Passcode      *string `json:"passcode,omitempty"`
}

// CardShareConfig is GET /api/cards/config.
type CardShareConfig struct {
	ShareServerURL        string `json:"shareServerUrl"`
	DefaultShareServerURL string `json:"defaultShareServerUrl"`
	HasToken              bool   `json:"hasToken"`
}

// CardShareConfigUpdate is PUT /api/cards/config.
type CardShareConfigUpdate struct {
	ShareServerURL *string `json:"shareServerUrl,omitempty"`
	ShareToken     *string `json:"shareToken,omitempty"`
	ClearToken     bool    `json:"clearToken,omitempty"`
}

// CardPreviewResp is POST /api/cards/preview.
type CardPreviewResp struct {
	Token string `json:"token,omitempty"`
	Path  string `json:"path"`
	URL   string `json:"url"`
}

// ListCardShares fetches all active shared web cards on this server.
func (c *Client) ListCardShares(ctx context.Context) (*CardShareList, error) {
	return c.ListCardSharesRefresh(ctx, false)
}

// ListCardSharesRefresh fetches active shared web cards, optionally refreshing
// live viewCount, visibility, and expiresAt from the share server (?refresh=1).
func (c *Client) ListCardSharesRefresh(ctx context.Context, refresh bool) (*CardShareList, error) {
	path := "/api/cards/shares"
	if refresh {
		path += "?refresh=1"
	}
	var out CardShareList
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ShareCard publishes or updates a card as a public web page.
func (c *Client) ShareCard(ctx context.Context, req CardShareReq) (*CardShare, error) {
	var out CardShare
	if err := c.do(ctx, http.MethodPost, "/api/cards/share", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PatchCardShare updates expiration and/or passcode on an existing share.
func (c *Client) PatchCardShare(ctx context.Context, req CardSharePatchReq) (*CardShare, error) {
	var out CardShare
	if err := c.do(ctx, http.MethodPatch, "/api/cards/share", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCardShareExpiry updates the expiration of an existing share without
// altering its passcode.
func (c *Client) UpdateCardShareExpiry(ctx context.Context, sourceKey, slug string, expiresInDays int) (*CardShare, error) {
	return c.PatchCardShare(ctx, CardSharePatchReq{
		SourceKey:     sourceKey,
		Slug:          slug,
		ExpiresInDays: &expiresInDays,
	})
}

// UpdateCardSharePasscode sets or clears (when passcode == "") passcode
// protection on an existing share without altering its expiration.
func (c *Client) UpdateCardSharePasscode(ctx context.Context, sourceKey, slug, passcode string) (*CardShare, error) {
	return c.PatchCardShare(ctx, CardSharePatchReq{
		SourceKey: sourceKey,
		Slug:      slug,
		Passcode:  &passcode,
	})
}

// UnshareCard revokes an active share by sourceKey or slug.
func (c *Client) UnshareCard(ctx context.Context, sourceKey, slug string) error {
	q := url.Values{}
	if sourceKey != "" {
		q.Set("sourceKey", sourceKey)
	}
	if slug != "" {
		q.Set("slug", slug)
	}
	return c.do(ctx, http.MethodDelete, "/api/cards/share?"+q.Encode(), nil, nil)
}

// CreateCardPreview creates a browser-openable standalone preview URL.
func (c *Client) CreateCardPreview(ctx context.Context, req CardShareReq) (*CardPreviewResp, error) {
	var out CardPreviewResp
	if err := c.do(ctx, http.MethodPost, "/api/cards/preview", req, &out); err != nil {
		return nil, err
	}
	if out.Path != "" {
		out.URL = c.Own(out.Path)
	}
	return &out, nil
}

// GetCardShareConfig returns the active share server URL and whether an API
// token is configured.
func (c *Client) GetCardShareConfig(ctx context.Context) (*CardShareConfig, error) {
	var out CardShareConfig
	if err := c.do(ctx, http.MethodGet, "/api/cards/config", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCardShareConfig updates the custom share server URL and/or API token.
func (c *Client) UpdateCardShareConfig(ctx context.Context, req CardShareConfigUpdate) (*CardShareConfig, error) {
	var out CardShareConfig
	if err := c.do(ctx, http.MethodPut, "/api/cards/config", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CardHTTPDo sends a cards API request against an arbitrary server base +
// http.Client (used for remote computer Herdr panes).
func CardHTTPDo(ctx context.Context, base string, hc *http.Client, method, path string, body, out any) error {
	if hc == nil {
		hc = http.DefaultClient
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := strings.TrimRight(base, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error != "" {
			return &Error{Status: resp.StatusCode, Message: e.Error}
		}
		return &Error{Status: resp.StatusCode, Message: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}
