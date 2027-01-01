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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	refreshTimeout        = 4 * time.Second
	maxRefreshConcurrency = 6
)

// ShareRequest describes a card to publish or update on the share service.
type ShareRequest struct {
	SourceKey     string  `json:"sourceKey"`
	CardID        string  `json:"cardId,omitempty"`
	Title         string  `json:"title,omitempty"`
	Description   string  `json:"description,omitempty"`
	HTML          string  `json:"html,omitempty"`
	HerdrPane     string  `json:"herdrPane,omitempty"`
	HerdrPath     string  `json:"herdrPath,omitempty"`
	Dark          bool    `json:"dark,omitempty"`
	ExpiresInDays *int    `json:"expiresInDays,omitempty"` // nil = preserve on update (default never on create); 0 = never
	Passcode      *string `json:"passcode,omitempty"`      // nil = preserve on update; "" = clear; non-empty = set
}

// PatchShareRequest updates metadata (expiry and/or passcode) on an existing share.
type PatchShareRequest struct {
	SourceKey     string  `json:"sourceKey"`
	Slug          string  `json:"slug"`
	ExpiresInDays *int    `json:"expiresInDays,omitempty"`
	Passcode      *string `json:"passcode,omitempty"`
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
	CurrentHash   string `json:"currentHash,omitempty"`
	Visibility    string `json:"visibility"`
	ViewCount     int    `json:"viewCount"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	Updated       bool   `json:"updated,omitempty"`
}

// ShareConfigStatus is returned by GET/PUT /api/cards/config without leaking raw tokens.
type ShareConfigStatus struct {
	ShareServerURL        string `json:"shareServerUrl"`
	DefaultShareServerURL string `json:"defaultShareServerUrl"`
	HasToken              bool   `json:"hasToken"`
}

// ShareConfigUpdate is accepted by PUT /api/cards/config.
type ShareConfigUpdate struct {
	ShareServerURL *string `json:"shareServerUrl,omitempty"`
	ShareToken     *string `json:"shareToken,omitempty"`
	ClearToken     bool    `json:"clearToken,omitempty"`
}

type remoteHTTPError struct {
	Status  int
	Message string
}

func (e *remoteHTTPError) Error() string { return e.Message }

func httpStatusForShareError(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var re *remoteHTTPError
	if errors.As(err, &re) {
		switch {
		case re.Status >= 500:
			return http.StatusBadGateway
		case re.Status == http.StatusUnauthorized,
			re.Status == http.StatusForbidden,
			re.Status == http.StatusNotFound,
			re.Status == http.StatusConflict,
			re.Status == http.StatusRequestEntityTooLarge,
			re.Status == http.StatusTooManyRequests:
			return re.Status
		default:
			return http.StatusBadRequest
		}
	}
	if strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "HTTP 5") {
		return http.StatusBadGateway
	}
	return http.StatusBadRequest
}

func shareResponseOf(r *ShareRecord, updated bool) *ShareResponse {
	if r == nil {
		return nil
	}
	vis := r.Visibility
	if vis == "" {
		vis = "unlisted"
	}
	return &ShareResponse{
		SourceKey:     r.SourceKey,
		CardID:        r.CardID,
		Slug:          r.Slug,
		ShareURL:      r.ShareURL,
		ServerURL:     r.ServerURL,
		Title:         r.Title,
		PublishedHash: r.PublishedHash,
		CurrentHash:   r.CurrentHash,
		Visibility:    vis,
		ViewCount:     r.ViewCount,
		ExpiresAt:     r.ExpiresAt,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
		Updated:       updated,
	}
}

type remoteShareReply struct {
	Slug        string  `json:"slug"`
	URL         string  `json:"url"`
	RawURL      string  `json:"rawUrl"`
	OwnerToken  string  `json:"ownerToken"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Visibility  string  `json:"visibility"`
	ViewCount   *int    `json:"viewCount"`
	ExpiresAt   *string `json:"expiresAt"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	Error       string  `json:"error"`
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

func (s *Service) bearerForServer(ctx context.Context, targetServerURL string) string {
	configuredURL, bearer := s.resolveShareServer(ctx)
	if bearer == "" {
		return ""
	}
	if strings.TrimRight(strings.TrimSpace(targetServerURL), "/") != configuredURL {
		return ""
	}
	return bearer
}

func (s *Service) httpClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func customConfigURL(cfgURL string) string {
	u := strings.TrimRight(strings.TrimSpace(os.Getenv("ALMA_SHARE_SERVER_URL")), "/")
	if u == "" {
		u = strings.TrimRight(strings.TrimSpace(cfgURL), "/")
	}
	if u == DefaultShareServerURL {
		return ""
	}
	return u
}

// GetConfig returns the active custom share server URL ("" when using the
// default server) and whether a custom share API token is configured (never
// returning the raw secret token).
func (s *Service) GetConfig(ctx context.Context) (*ShareConfigStatus, error) {
	var cfgURL string
	var hasToken bool
	if s.ReadConfig != nil {
		var err error
		cfgURL, hasToken, err = s.ReadConfig(ctx)
		if err != nil {
			return nil, err
		}
	} else if s.ShareConfig != nil {
		var tok string
		cfgURL, tok = s.ShareConfig(ctx)
		hasToken = strings.TrimSpace(tok) != ""
	}
	return &ShareConfigStatus{
		ShareServerURL:        customConfigURL(cfgURL),
		DefaultShareServerURL: DefaultShareServerURL,
		HasToken:              hasToken,
	}, nil
}

// UpdateConfig validates and persists share server URL / token changes.
func (s *Service) UpdateConfig(ctx context.Context, upd ShareConfigUpdate) (*ShareConfigStatus, error) {
	if s.SaveConfig == nil {
		return nil, errors.New("cards config persistence unavailable")
	}
	if upd.ShareServerURL != nil {
		cleaned := strings.TrimRight(strings.TrimSpace(*upd.ShareServerURL), "/")
		if cleaned != "" {
			parsed, err := url.Parse(cleaned)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return nil, errors.New("shareServerUrl must be a valid http(s) URL")
			}
			if cleaned == DefaultShareServerURL {
				cleaned = ""
			}
		}
		upd.ShareServerURL = &cleaned
	}
	if upd.ShareToken != nil {
		tok := strings.TrimSpace(*upd.ShareToken)
		upd.ShareToken = &tok
	}
	cfgURL, hasToken, err := s.SaveConfig(ctx, upd)
	if err != nil {
		return nil, err
	}
	return &ShareConfigStatus{
		ShareServerURL:        customConfigURL(cfgURL),
		DefaultShareServerURL: DefaultShareServerURL,
		HasToken:              hasToken,
	}, nil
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

func hasAssetNamed(assets []BundledAsset, name string) bool {
	for _, a := range assets {
		if a.Name == name {
			return true
		}
	}
	return false
}

// Share publishes a card (or updates its existing live share in place) on
// share.alma.now / self-hosted share-server, persists the share record in
// SQLite, and broadcasts card_share_updated.
func (s *Service) Share(ctx context.Context, req ShareRequest) (*ShareResponse, error) {
	s.init()
	sourceKey := strings.TrimSpace(req.SourceKey)
	if sourceKey == "" {
		return nil, errors.New("sourceKey is required")
	}
	if req.ExpiresInDays != nil && *req.ExpiresInDays < 0 {
		return nil, errors.New("expiresInDays must be >= 0")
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

	// Generate a crisp 1200x630 PNG OG preview cover on the fly for image-less
	// cards and attach it ONLY to the remote multipart upload (never altering
	// card HTML or local snapshots).
	coverAsset := bundle.CoverAsset
	var generatedCover []byte
	if coverAsset == "" && len(bundle.Assets) < MaxAssets && !hasAssetNamed(bundle.Assets, OGCoverAssetName) {
		if pngBytes, err := RenderOGCoverPNG(title, desc, req.Dark); err == nil && len(pngBytes) > 0 {
			coverAsset = OGCoverAssetName
			generatedCover = pngBytes
		}
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	meta := map[string]any{
		"title":       title,
		"description": desc,
		"coverAsset":  coverAsset,
		"contentHash": bundle.ContentHash,
	}
	if req.ExpiresInDays != nil {
		meta["expiresInDays"] = *req.ExpiresInDays
	}
	if req.Passcode != nil {
		meta["passcode"] = *req.Passcode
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
	if len(generatedCover) > 0 {
		ah := make(textproto.MIMEHeader)
		ah.Set("Content-Disposition", fmt.Sprintf(`form-data; name="asset"; filename="%s"`, OGCoverAssetName))
		ah.Set("Content-Type", "image/png")
		part, err := mw.CreatePart(ah)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(generatedCover); err != nil {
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
		return nil, &remoteHTTPError{Status: resp.StatusCode, Message: msg}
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

	visibility := strings.TrimSpace(reply.Visibility)
	if visibility == "" {
		if req.Passcode != nil {
			if strings.TrimSpace(*req.Passcode) != "" {
				visibility = "passcode"
			} else {
				visibility = "unlisted"
			}
		} else if updating && existing != nil && existing.Visibility != "" {
			visibility = existing.Visibility
		} else {
			visibility = "unlisted"
		}
	}

	viewCount := 0
	if reply.ViewCount != nil {
		viewCount = *reply.ViewCount
	} else if updating && existing != nil {
		viewCount = existing.ViewCount
	}

	expiresAt := ""
	if reply.ExpiresAt != nil {
		expiresAt = *reply.ExpiresAt
	} else if updating && existing != nil && req.ExpiresInDays == nil {
		expiresAt = existing.ExpiresAt
	}

	currentHash := ""
	if cardID != "" {
		currentHash = bundle.ContentHash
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
		CurrentHash:   currentHash,
		Visibility:    visibility,
		ViewCount:     viewCount,
		ExpiresAt:     expiresAt,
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

// PatchShare updates expiration and/or passcode on an existing published share.
// Omitted fields preserve existing remote values.
func (s *Service) PatchShare(ctx context.Context, req PatchShareRequest) (*ShareResponse, error) {
	s.init()
	if req.ExpiresInDays == nil && req.Passcode == nil {
		return nil, errors.New("expiresInDays or passcode is required")
	}
	if req.ExpiresInDays != nil && *req.ExpiresInDays < 0 {
		return nil, errors.New("expiresInDays must be >= 0")
	}
	var rec *ShareRecord
	var err error
	if strings.TrimSpace(req.SourceKey) != "" {
		rec, err = s.store.GetShare(ctx, req.SourceKey)
	} else if strings.TrimSpace(req.Slug) != "" {
		rec, err = s.store.GetShareBySlug(ctx, req.Slug)
	} else {
		return nil, errors.New("sourceKey or slug is required")
	}
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.RevokedAt != "" {
		return nil, errors.New("share not found")
	}

	patch := map[string]any{}
	if req.ExpiresInDays != nil {
		patch["expiresInDays"] = *req.ExpiresInDays
	}
	if req.Passcode != nil {
		patch["passcode"] = *req.Passcode
	}
	payload, _ := json.Marshal(patch)

	bearer := s.bearerForServer(ctx, rec.ServerURL)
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

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		_ = s.store.MarkShareRevoked(ctx, rec.SourceKey, nowISO(s.now()))
		s.broadcastShareChange(ctx, &ShareResponse{
			SourceKey: rec.SourceKey,
			CardID:    rec.CardID,
			Slug:      rec.Slug,
			ShareURL:  rec.ShareURL,
		}, true)
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "share no longer exists on server"
		}
		return nil, &remoteHTTPError{Status: resp.StatusCode, Message: msg}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = fmt.Sprintf("update share failed (HTTP %d)", resp.StatusCode)
		}
		return nil, &remoteHTTPError{Status: resp.StatusCode, Message: msg}
	}

	if reply.ExpiresAt != nil {
		rec.ExpiresAt = *reply.ExpiresAt
	} else if req.ExpiresInDays != nil && *req.ExpiresInDays == 0 {
		rec.ExpiresAt = ""
	}
	if v := strings.TrimSpace(reply.Visibility); v != "" {
		rec.Visibility = v
	} else if req.Passcode != nil {
		if strings.TrimSpace(*req.Passcode) != "" {
			rec.Visibility = "passcode"
		} else {
			rec.Visibility = "unlisted"
		}
	}
	if reply.ViewCount != nil {
		rec.ViewCount = *reply.ViewCount
	}
	if reply.UpdatedAt != "" {
		rec.UpdatedAt = reply.UpdatedAt
	} else {
		rec.UpdatedAt = nowISO(s.now())
	}

	if err := s.store.UpsertShare(ctx, rec); err != nil {
		return nil, err
	}
	out := shareResponseOf(rec, true)
	s.broadcastShareChange(ctx, out, false)
	return out, nil
}

// UpdateExpiry updates the expiration of an existing published share.
func (s *Service) UpdateExpiry(ctx context.Context, sourceKey, slug string, expiresInDays int) (*ShareResponse, error) {
	return s.PatchShare(ctx, PatchShareRequest{
		SourceKey:     sourceKey,
		Slug:          slug,
		ExpiresInDays: &expiresInDays,
	})
}

// RefreshShares performs a best-effort bounded-concurrency refresh of cached
// share stats (viewCount, visibility, expiresAt) against each share's remote
// server. Offline/error entries keep their cached values; 404/410 entries are
// marked revoked locally and omitted from the returned slice.
func (s *Service) RefreshShares(ctx context.Context, list []ShareRecord) []ShareRecord {
	if len(list) == 0 {
		return list
	}
	type result struct {
		rec     ShareRecord
		revoked bool
	}
	results := make([]result, len(list))
	for i := range list {
		results[i] = result{rec: list[i]}
	}

	sem := make(chan struct{}, maxRefreshConcurrency)
	var wg sync.WaitGroup
	for i := range list {
		idx := i
		rec := list[i]
		if strings.TrimSpace(rec.ServerURL) == "" || strings.TrimSpace(rec.Slug) == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rctx, cancel := context.WithTimeout(ctx, refreshTimeout)
			defer cancel()

			endpoint := strings.TrimRight(rec.ServerURL, "/") + "/api/v1/shares/" + url.PathEscape(rec.Slug)
			httpReq, err := http.NewRequestWithContext(rctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return
			}
			if bearer := s.bearerForServer(rctx, rec.ServerURL); bearer != "" {
				httpReq.Header.Set("Authorization", "Bearer "+bearer)
			}
			if rec.OwnerToken != "" {
				httpReq.Header.Set("X-Alma-Owner-Token", rec.OwnerToken)
			}
			resp, err := s.httpClient().Do(httpReq)
			if err != nil {
				return // offline or timed out: preserve cached record
			}
			defer resp.Body.Close()

			if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
				_ = s.store.MarkShareRevoked(ctx, rec.SourceKey, nowISO(s.now()))
				s.broadcastShareChange(ctx, &ShareResponse{
					SourceKey: rec.SourceKey,
					CardID:    rec.CardID,
					Slug:      rec.Slug,
					ShareURL:  rec.ShareURL,
				}, true)
				results[idx].revoked = true
				return
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return
			}

			raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
			if err != nil {
				return
			}
			var reply remoteShareReply
			if err := json.Unmarshal(raw, &reply); err != nil {
				return
			}

			updated := rec
			if v := strings.TrimSpace(reply.Visibility); v != "" {
				updated.Visibility = v
			}
			if reply.ViewCount != nil {
				updated.ViewCount = *reply.ViewCount
			}
			if reply.ExpiresAt != nil {
				updated.ExpiresAt = *reply.ExpiresAt
			}
			if reply.UpdatedAt != "" {
				updated.UpdatedAt = reply.UpdatedAt
			}
			if updated.Visibility != rec.Visibility ||
				updated.ViewCount != rec.ViewCount ||
				updated.ExpiresAt != rec.ExpiresAt ||
				updated.UpdatedAt != rec.UpdatedAt {
				_ = s.store.UpdateShareStats(ctx, updated.SourceKey, updated.Visibility, updated.ViewCount, updated.ExpiresAt, updated.UpdatedAt)
			}
			results[idx].rec = updated
		}()
	}
	wg.Wait()

	out := make([]ShareRecord, 0, len(results))
	for _, r := range results {
		if !r.revoked {
			out = append(out, r.rec)
		}
	}
	return out
}

// Unshare revokes a published share remotely and marks it revoked locally.
func (s *Service) Unshare(ctx context.Context, sourceKey, slug string) error {
	s.init()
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

	bearer := s.bearerForServer(ctx, rec.ServerURL)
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
