package cards

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ShareRequest describes a card to publish or update on the share service.
type ShareRequest struct {
	SourceKey     string `json:"sourceKey"`
	CardID        string `json:"cardId,omitempty"`
	Title         string `json:"title,omitempty"`
	Description   string `json:"description,omitempty"`
	HTML          string `json:"html,omitempty"`
	HerdrPane     string `json:"herdrPane,omitempty"`
	HerdrPath     string `json:"herdrPath,omitempty"`
	Dark          bool   `json:"dark,omitempty"`
	ExpiresInDays int    `json:"expiresInDays,omitempty"` // 0 = never
}

// ShareResponse is returned to Alma clients after publishing or reading status.
type ShareResponse struct {
	SourceKey     string `json:"sourceKey"`
	CardID        string `json:"cardId,omitempty"`
	Slug          string `json:"slug"`
	ShareURL      string `json:"shareUrl"`
	ServerURL     string `json:"serverUrl"`
	Title         string `json:"title"`
	PublishedHash string `json:"publishedHash"`
	Visibility    string `json:"visibility"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	Updated       bool   `json:"updated,omitempty"`
}

func shareResponseOf(r *ShareRecord, updated bool) *ShareResponse {
	if r == nil {
		return nil
	}
	return &ShareResponse{
		SourceKey:     r.SourceKey,
		CardID:        r.CardID,
		Slug:          r.Slug,
		ShareURL:      r.ShareURL,
		ServerURL:     r.ServerURL,
		Title:         r.Title,
		PublishedHash: r.PublishedHash,
		Visibility:    r.Visibility,
		ExpiresAt:     r.ExpiresAt,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
		Updated:       updated,
	}
}

type remoteShareReply struct {
	Slug       string `json:"slug"`
	URL        string `json:"url"`
	OwnerToken string `json:"ownerToken"`
	ExpiresAt  string `json:"expiresAt"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	Error      string `json:"error"`
}

func (s *Service) resolveShareServer(ctx context.Context) (serverURL, bearer string) {
	serverURL = strings.TrimRight(strings.TrimSpace(os.Getenv("ALMA_SHARE_SERVER_URL")), "/")
	if s.ShareConfig != nil {
		cfgURL, cfgToken := s.ShareConfig(ctx)
		if serverURL == "" && strings.TrimSpace(cfgURL) != "" {
			serverURL = strings.TrimRight(strings.TrimSpace(cfgURL), "/")
		}
		bearer = strings.TrimSpace(cfgToken)
	}
	if serverURL == "" {
		serverURL = DefaultShareServerURL
	}
	return serverURL, bearer
}

func (s *Service) httpClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (s *Service) resolveBundleForRequest(ctx context.Context, req ShareRequest) (title, desc, cardID string, b *Bundle, err error) {
	title = strings.TrimSpace(req.Title)
	desc = strings.TrimSpace(req.Description)

	if strings.TrimSpace(req.CardID) != "" {
		rec, bundle, err := s.store.ReadCardBundle(ctx, req.CardID)
		if err != nil {
			return "", "", "", nil, err
		}
		if rec == nil || bundle == nil {
			return "", "", "", nil, errors.New("card not found")
		}
		if title == "" {
			title = rec.Title
		}
		if desc == "" {
			desc = rec.Description
		}
		return title, desc, rec.ID, bundle, nil
	}

	if strings.TrimSpace(req.HerdrPane) != "" && strings.TrimSpace(req.HerdrPath) != "" {
		if s.VerifyHerdrSent == nil {
			return "", "", "", nil, errors.New("herdr widget sharing is unavailable")
		}
		verifiedPath, err := s.VerifyHerdrSent(ctx, req.HerdrPane, req.HerdrPath)
		if err != nil {
			return "", "", "", nil, err
		}
		bundle, _, err := BundleFromFile(verifiedPath, nil)
		if err != nil {
			return "", "", "", nil, err
		}
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(verifiedPath), filepath.Ext(verifiedPath))
		}
		return title, desc, "", bundle, nil
	}

	if strings.TrimSpace(req.HTML) != "" {
		bundle, err := BundleFromHTML(req.HTML, "", nil)
		if err != nil {
			return "", "", "", nil, err
		}
		return title, desc, "", bundle, nil
	}

	return "", "", "", nil, errors.New("cardId, herdr widget, or html is required")
}

// Share publishes a card (or updates its existing live share in place) on
// share.alma.now / self-hosted share-server, persists the share record in
// SQLite, and broadcasts card_share_updated.
func (s *Service) Share(ctx context.Context, req ShareRequest) (*ShareResponse, error) {
	sourceKey := strings.TrimSpace(req.SourceKey)
	if sourceKey == "" {
		return nil, errors.New("sourceKey is required")
	}
	title, desc, cardID, bundle, err := s.resolveBundleForRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if title == "" {
		title = "Alma Card"
	}

	serverURL, bearer := s.resolveShareServer(ctx)
	existing, err := s.store.GetShare(ctx, sourceKey)
	if err != nil {
		return nil, err
	}

	updating := existing != nil && existing.RevokedAt == "" && strings.TrimRight(existing.ServerURL, "/") == serverURL && existing.Slug != ""

	// Build standalone HTML with `./assets/<name>` left intact so the share
	// server rewrites them cleanly to `/a/<slug>/<name>`.
	standaloneHTML := AssembleStandaloneHTML(bundle.HTML, title, req.Dark, "")

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	meta := map[string]any{
		"title":         title,
		"description":   desc,
		"coverAsset":    bundle.CoverAsset,
		"contentHash":   bundle.ContentHash,
		"expiresInDays": req.ExpiresInDays,
	}
	metaJSON, _ := json.Marshal(meta)
	if err := mw.WriteField("meta", string(metaJSON)); err != nil {
		return nil, err
	}

	htmlHdr := make(textproto.MIMEHeader)
	htmlHdr.Set("Content-Disposition", `form-data; name="html"; filename="index.html"`)
	htmlHdr.Set("Content-Type", "text/html; charset=utf-8")
	htmlPart, err := mw.CreatePart(htmlHdr)
	if err != nil {
		return nil, err
	}
	if _, err := htmlPart.Write([]byte(standaloneHTML)); err != nil {
		return nil, err
	}

	for _, a := range bundle.Assets {
		ah := make(textproto.MIMEHeader)
		ah.Set("Content-Disposition", fmt.Sprintf(`form-data; name="asset"; filename="%s"`, a.Name))
		ah.Set("Content-Type", a.MIME)
		part, err := mw.CreatePart(ah)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(a.Data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	method := http.MethodPost
	endpoint := serverURL + "/api/v1/shares"
	if updating {
		method = http.MethodPut
		endpoint = serverURL + "/api/v1/shares/" + existing.Slug
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, &body)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	if bearer != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
	}
	if updating && existing.OwnerToken != "" {
		httpReq.Header.Set("X-Alma-Owner-Token", existing.OwnerToken)
	}

	resp, err := s.httpClient().Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("share service unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var reply remoteShareReply
	_ = json.Unmarshal(respBytes, &reply)

	// If an update got 404/410 because the remote share expired or was purged,
	// transparently publish a fresh slug instead of failing.
	if updating && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone) {
		_ = s.store.MarkShareRevoked(ctx, sourceKey, nowISO(s.now()))
		return s.Share(ctx, req)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = fmt.Sprintf("share failed (HTTP %d)", resp.StatusCode)
		}
		return nil, errors.New(msg)
	}
	if reply.Slug == "" || reply.URL == "" {
		return nil, errors.New("invalid response from share server")
	}

	nowStr := nowISO(s.now())
	ownerToken := reply.OwnerToken
	if ownerToken == "" && existing != nil {
		ownerToken = existing.OwnerToken
	}
	createdAt := reply.CreatedAt
	if createdAt == "" {
		if existing != nil && existing.CreatedAt != "" {
			createdAt = existing.CreatedAt
		} else {
			createdAt = nowStr
		}
	}
	updatedAt := reply.UpdatedAt
	if updatedAt == "" {
		updatedAt = nowStr
	}

	rec := &ShareRecord{
		SourceKey:     sourceKey,
		CardID:        cardID,
		Slug:          reply.Slug,
		ShareURL:      reply.URL,
		ServerURL:     serverURL,
		OwnerToken:    ownerToken,
		Title:         title,
		PublishedHash: bundle.ContentHash,
		Visibility:    "unlisted",
		ExpiresAt:     reply.ExpiresAt,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
	}
	if err := s.store.UpsertShare(ctx, rec); err != nil {
		return nil, err
	}

	out := shareResponseOf(rec, updating)
	s.broadcastShareChange(ctx, out, false)
	return out, nil
}

// UpdateExpiry updates the expiration of an existing published share.
func (s *Service) UpdateExpiry(ctx context.Context, sourceKey, slug string, expiresInDays int) (*ShareResponse, error) {
	var rec *ShareRecord
	var err error
	if strings.TrimSpace(sourceKey) != "" {
		rec, err = s.store.GetShare(ctx, sourceKey)
	} else if strings.TrimSpace(slug) != "" {
		rec, err = s.store.GetShareBySlug(ctx, slug)
	}
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.RevokedAt != "" {
		return nil, errors.New("share not found")
	}

	_, bearer := s.resolveShareServer(ctx)
	payload, _ := json.Marshal(map[string]any{"expiresInDays": expiresInDays})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPatch, strings.TrimRight(rec.ServerURL, "/")+"/api/v1/shares/"+rec.Slug, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
	}
	if rec.OwnerToken != "" {
		httpReq.Header.Set("X-Alma-Owner-Token", rec.OwnerToken)
	}
	resp, err := s.httpClient().Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("share service unreachable: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var reply remoteShareReply
	_ = json.Unmarshal(respBytes, &reply)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = fmt.Sprintf("update expiry failed (HTTP %d)", resp.StatusCode)
		}
		return nil, errors.New(msg)
	}

	rec.ExpiresAt = reply.ExpiresAt
	rec.UpdatedAt = nowISO(s.now())
	if err := s.store.UpsertShare(ctx, rec); err != nil {
		return nil, err
	}
	out := shareResponseOf(rec, true)
	s.broadcastShareChange(ctx, out, false)
	return out, nil
}

// Unshare revokes a published share remotely and marks it revoked locally.
func (s *Service) Unshare(ctx context.Context, sourceKey, slug string) error {
	var rec *ShareRecord
	var err error
	if strings.TrimSpace(sourceKey) != "" {
		rec, err = s.store.GetShare(ctx, sourceKey)
	} else if strings.TrimSpace(slug) != "" {
		rec, err = s.store.GetShareBySlug(ctx, slug)
	}
	if err != nil {
		return err
	}
	if rec == nil || rec.RevokedAt != "" {
		return nil
	}

	_, bearer := s.resolveShareServer(ctx)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(rec.ServerURL, "/")+"/api/v1/shares/"+rec.Slug, nil)
	if err != nil {
		return err
	}
	if bearer != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
	}
	if rec.OwnerToken != "" {
		httpReq.Header.Set("X-Alma-Owner-Token", rec.OwnerToken)
	}
	resp, err := s.httpClient().Do(httpReq)
	if err != nil {
		return fmt.Errorf("share service unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusGone {
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var reply remoteShareReply
		_ = json.Unmarshal(respBytes, &reply)
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = fmt.Sprintf("unshare failed (HTTP %d)", resp.StatusCode)
		}
		return errors.New(msg)
	}

	if err := s.store.MarkShareRevoked(ctx, rec.SourceKey, nowISO(s.now())); err != nil {
		return err
	}
	s.broadcastShareChange(ctx, &ShareResponse{
		SourceKey: rec.SourceKey,
		CardID:    rec.CardID,
		Slug:      rec.Slug,
		ShareURL:  rec.ShareURL,
	}, true)
	return nil
}

func (s *Service) broadcastShareChange(ctx context.Context, share *ShareResponse, revoked bool) {
	if s.Broadcast == nil || share == nil {
		return
	}
	payload := map[string]any{
		"sourceKey": share.SourceKey,
		"cardId":    share.CardID,
		"slug":      share.Slug,
		"revoked":   revoked,
	}
	if !revoked {
		payload["share"] = share
	}
	_ = s.Broadcast(ctx, "card_share_updated", payload)
}
