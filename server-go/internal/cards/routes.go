package cards

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
)

type previewEntry struct {
	html      string
	createdAt time.Time
}

// Service owns local artifact card storage, preview serving, offline export,
// and remote web sharing.
type Service struct {
	DataDir    string
	PublicPort int
	// ShareConfig returns the configured share server URL ("" = default) and
	// optional bearer token (Alma account JWT or self-hosted key).
	ShareConfig func(ctx context.Context) (serverURL, bearer string)
	// ReadConfig returns the persisted custom shareServerUrl ("" = default) and
	// whether a custom shareToken is stored (never returning the raw token).
	ReadConfig func(ctx context.Context) (serverURL string, hasToken bool, err error)
	// SaveConfig persists shareServerUrl / shareToken updates into settings.cards
	// without clobbering sibling keys, returning the resulting stored URL and hasToken.
	SaveConfig func(ctx context.Context, upd ShareConfigUpdate) (serverURL string, hasToken bool, err error)
	// VerifyHerdrSent checks that (pane, path) was sent by the pane's agent and
	// returns its canonical local file path.
	VerifyHerdrSent func(ctx context.Context, pane, rawPath string) (string, error)
	// Broadcast emits card_share_updated on /ws/threads so all connected clients
	// (Desktop, Web, iOS, Android) reflect share/unshare state immediately.
	Broadcast  func(ctx context.Context, typ string, data any) error
	HTTPClient *http.Client
	Now        func() time.Time

	store     *cardStore
	prevMu    sync.Mutex
	previews  map[string]previewEntry
	prevOrder []string
}

func (s *Service) init() {
	if s.store == nil {
		s.store = newCardStore(s.DataDir)
	}
	if s.previews == nil {
		s.previews = map[string]previewEntry{}
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Close releases open database handles.
func (s *Service) Close() error {
	if s.store == nil {
		return nil
	}
	return s.store.Close()
}

// SnapshotFromFile bundles an HTML file and optional extra assets into the
// local card store, returning the persisted CardRecord and rewritten HTML.
func (s *Service) SnapshotFromFile(ctx context.Context, threadID, herdrPaneID, existingID, filePath, title, desc string, extraAssets []string) (*CardRecord, string, error) {
	s.init()
	b, realPath, err := BundleFromFile(filePath, extraAssets)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(title) == "" {
		base := filepath.Base(realPath)
		title = strings.TrimSuffix(base, filepath.Ext(base))
	}
	rec, err := s.store.SaveSnapshot(ctx, s.now(), threadID, herdrPaneID, existingID, strings.TrimSpace(title), strings.TrimSpace(desc), realPath, b)
	if err != nil {
		return nil, "", err
	}
	return rec, b.HTML, nil
}

// Register wires all /api/cards/* routes into the Go router.
func (s *Service) Register(r *router.Registry) {
	s.init()
	r.Handle(http.MethodGet, "/api/cards/config", Group, false, s.routeGetConfig)
	r.Handle(http.MethodPut, "/api/cards/config", Group, true, s.routePutConfig)
	r.Handle(http.MethodPost, "/api/cards/hash", Group, true, s.routeHash)
	r.Handle(http.MethodGet, "/api/cards/shares", Group, false, s.routeListShares)
	r.Handle(http.MethodPost, "/api/cards/share", Group, true, s.routeShare)
	r.Handle(http.MethodPatch, "/api/cards/share", Group, true, s.routePatchShare)
	r.Handle(http.MethodDelete, "/api/cards/share", Group, false, s.routeUnshare)
	r.Handle(http.MethodPost, "/api/cards/preview", Group, true, s.routeCreatePreview)
	r.Handle(http.MethodGet, "/api/cards/preview/:token", Group, false, s.routeGetPreview)
	r.Handle(http.MethodPost, "/api/cards/export", Group, true, s.routeExport)
	r.Handle(http.MethodGet, "/api/cards/export", Group, false, s.routeExportGet)
	r.Handle(http.MethodGet, "/api/cards/herdr/page", Group, false, s.routeHerdrPage)
	r.Handle(http.MethodGet, "/api/cards/herdr/asset", Group, false, s.routeHerdrAsset)
	r.Handle(http.MethodGet, "/api/cards/:cardId/page", Group, false, s.routeCardPage)
	r.Handle(http.MethodGet, "/api/cards/:cardId/assets/:name", Group, false, s.routeCardAsset)
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	httpx.JSON(w, r, status, v)
}

func (s *Service) routeGetConfig(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	cfg, err := s.GetConfig(r.Context())
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, cfg)
	return nil
}

func (s *Service) routePutConfig(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var upd ShareConfigUpdate
	if err := json.Unmarshal(body, &upd); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	cfg, err := s.UpdateConfig(r.Context(), upd)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "unavailable") {
			status = http.StatusServiceUnavailable
		}
		httpx.Error(w, r, status, err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, cfg)
	return nil
}

func (s *Service) routeHash(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var req ShareRequest
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	_, _, _, bundle, err := s.resolveBundleForRequest(r.Context(), req)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"contentHash": bundle.ContentHash,
	})
	return nil
}

func (s *Service) routeListShares(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	list, err := s.store.ListActiveShares(r.Context())
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	refresh := r.URL.Query().Get("refresh")
	if refresh == "1" || strings.EqualFold(refresh, "true") {
		list = s.RefreshShares(r.Context(), list)
	}
	items := make([]*ShareResponse, 0, len(list))
	byKey := make(map[string]*ShareResponse, len(list))
	for i := range list {
		sr := shareResponseOf(&list[i], false)
		items = append(items, sr)
		byKey[sr.SourceKey] = sr
	}
	serverURL, _ := s.resolveShareServer(r.Context())
	writeJSON(w, r, http.StatusOK, map[string]any{
		"shares":    items,
		"byKey":     byKey,
		"serverUrl": serverURL,
	})
	return nil
}

func (s *Service) routeShare(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var req ShareRequest
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	res, err := s.Share(r.Context(), req)
	if err != nil {
		httpx.Error(w, r, httpStatusForShareError(err), err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, res)
	return nil
}

func (s *Service) routePatchShare(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var req PatchShareRequest
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	res, err := s.PatchShare(r.Context(), req)
	if err != nil {
		httpx.Error(w, r, httpStatusForShareError(err), err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, res)
	return nil
}

func (s *Service) routeUnshare(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q := r.URL.Query()
	sourceKey := strings.TrimSpace(q.Get("sourceKey"))
	slug := strings.TrimSpace(q.Get("slug"))
	if sourceKey == "" && slug == "" {
		httpx.Error(w, r, http.StatusBadRequest, "sourceKey or slug is required")
		return nil
	}
	if err := s.Unshare(r.Context(), sourceKey, slug); err != nil {
		httpx.Error(w, r, http.StatusBadGateway, err.Error())
		return nil
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Service) putPreview(doc string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])

	s.prevMu.Lock()
	defer s.prevMu.Unlock()
	now := s.now()
	s.previews[tok] = previewEntry{html: doc, createdAt: now}
	s.prevOrder = append(s.prevOrder, tok)
	// Evict expired (>2h) or excess (>64) previews.
	cutoff := now.Add(-2 * time.Hour)
	keep := s.prevOrder[:0]
	for _, k := range s.prevOrder {
		if e, ok := s.previews[k]; ok && e.createdAt.After(cutoff) {
			keep = append(keep, k)
		} else {
			delete(s.previews, k)
		}
	}
	for len(keep) > 64 {
		delete(s.previews, keep[0])
		keep = keep[1:]
	}
	s.prevOrder = keep
	return tok
}

func (s *Service) routeCreatePreview(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var req ShareRequest
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	// If cardId is provided, return the direct canonical page URL.
	if cid := strings.TrimSpace(req.CardID); cid != "" {
		c, err := s.store.GetCard(r.Context(), cid)
		if err != nil || c == nil {
			httpx.Error(w, r, http.StatusNotFound, "card not found")
			return nil
		}
		theme := "light"
		if req.Dark {
			theme = "dark"
		}
		pagePath := fmt.Sprintf("/api/cards/%s/page?theme=%s", url.PathEscape(cid), theme)
		writeJSON(w, r, http.StatusOK, map[string]any{
			"path": pagePath,
			"url":  s.localURL(r, pagePath),
		})
		return nil
	}
	// If Herdr widget is provided, return direct herdr page URL.
	if strings.TrimSpace(req.HerdrPane) != "" && strings.TrimSpace(req.HerdrPath) != "" {
		theme := "light"
		if req.Dark {
			theme = "dark"
		}
		pagePath := fmt.Sprintf("/api/cards/herdr/page?pane=%s&path=%s&theme=%s&title=%s",
			url.QueryEscape(req.HerdrPane), url.QueryEscape(req.HerdrPath), theme, url.QueryEscape(req.Title))
		writeJSON(w, r, http.StatusOK, map[string]any{
			"path": pagePath,
			"url":  s.localURL(r, pagePath),
		})
		return nil
	}
	if strings.TrimSpace(req.HTML) == "" {
		httpx.Error(w, r, http.StatusBadRequest, "html, cardId, or herdr widget is required")
		return nil
	}
	if len(req.HTML) > MaxHTMLBytes {
		httpx.Error(w, r, http.StatusRequestEntityTooLarge, "html too large")
		return nil
	}
	doc := AssembleStandaloneHTML(req.HTML, req.Title, req.Dark, "")
	tok := s.putPreview(doc)
	pagePath := "/api/cards/preview/" + tok
	writeJSON(w, r, http.StatusOK, map[string]any{
		"token": tok,
		"path":  pagePath,
		"url":   s.localURL(r, pagePath),
	})
	return nil
}

func (s *Service) localURL(r *http.Request, path string) string {
	host := r.Host
	if host == "" && s.PublicPort > 0 {
		host = fmt.Sprintf("127.0.0.1:%d", s.PublicPort)
	}
	if host == "" {
		return path
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + host + path
}

func (s *Service) routeGetPreview(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	tok := router.Param(r, "token")
	s.prevMu.Lock()
	e, ok := s.previews[tok]
	s.prevMu.Unlock()
	if !ok {
		httpx.Error(w, r, http.StatusNotFound, "preview expired or not found")
		return nil
	}
	s.serveHTML(w, r, e.html)
	return nil
}

func (s *Service) routeCardPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	cid := router.Param(r, "cardId")
	rec, rawHTML, err := s.store.ReadCardHTML(r.Context(), cid)
	if err != nil || rec == nil {
		httpx.Error(w, r, http.StatusNotFound, "card not found")
		return nil
	}
	q := r.URL.Query()
	dark := q.Get("theme") == "dark" || q.Get("isDark") == "1" || q.Get("isDark") == "true"
	assetBase := "/api/cards/" + url.PathEscape(cid) + "/assets"
	var doc string
	if q.Get("inline") == "1" {
		doc = AssembleInlineHTML(rawHTML, dark, assetBase)
	} else {
		doc = AssembleStandaloneHTML(rawHTML, rec.Title, dark, assetBase)
	}
	s.serveHTML(w, r, doc)
	return nil
}

func (s *Service) routeCardAsset(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	cid := router.Param(r, "cardId")
	name := router.Param(r, "name")
	p, mimeType, err := s.store.CardAssetPath(r.Context(), cid, name)
	if err != nil || p == "" {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", mimeType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	if strings.HasSuffix(strings.ToLower(name), ".svg") {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
	return nil
}

func (s *Service) routeHerdrPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q := r.URL.Query()
	pane := strings.TrimSpace(q.Get("pane"))
	rawPath := strings.TrimSpace(q.Get("path"))
	if pane == "" || rawPath == "" {
		httpx.Error(w, r, http.StatusBadRequest, "pane and path are required")
		return nil
	}
	if s.VerifyHerdrSent == nil {
		httpx.Error(w, r, http.StatusNotFound, "herdr not available")
		return nil
	}
	verifiedPath, err := s.VerifyHerdrSent(r.Context(), pane, rawPath)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, err.Error())
		return nil
	}
	raw, err := os.ReadFile(verifiedPath)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "widget file not found")
		return nil
	}
	if len(raw) > MaxHTMLBytes {
		httpx.Error(w, r, http.StatusRequestEntityTooLarge, "widget too large")
		return nil
	}
	// Rewrite local relative/sibling media references to /api/cards/herdr/asset.
	rewritten := rewriteHerdrAssetRefs(string(raw), pane, verifiedPath)
	dark := q.Get("theme") == "dark" || q.Get("isDark") == "1"
	title := strings.TrimSpace(q.Get("title"))
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(verifiedPath), filepath.Ext(verifiedPath))
	}
	var doc string
	if q.Get("inline") == "1" {
		doc = AssembleInlineHTML(rewritten, dark, "")
	} else {
		doc = AssembleStandaloneHTML(rewritten, title, dark, "")
	}
	s.serveHTML(w, r, doc)
	return nil
}

func rewriteHerdrAssetRefs(rawHTML, pane, verifiedHTMLPath string) string {
	htmlDir := canonicalDir(filepath.Dir(verifiedHTMLPath))
	makeURL := func(ref string) (string, bool) {
		r := strings.TrimSpace(ref)
		if r == "" || strings.HasPrefix(r, "#") || strings.HasPrefix(r, "//") {
			return "", false
		}
		lower := strings.ToLower(r)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") ||
			strings.HasPrefix(r, "/api/") {
			return "", false
		}
		cleanRef := r
		if idx := strings.IndexAny(cleanRef, "?#"); idx >= 0 {
			cleanRef = cleanRef[:idx]
		}
		if strings.HasPrefix(lower, "file://") {
			if u, err := url.Parse(cleanRef); err == nil && u.Path != "" {
				cleanRef = u.Path
			}
		}
		var cand string
		if filepath.IsAbs(cleanRef) {
			cand = cleanRef
		} else {
			cand = filepath.Join(htmlDir, filepath.FromSlash(cleanRef))
		}
		real, err := canonicalFile(cand)
		if err != nil || isBlockedSensitivePath(real) {
			return "", false
		}
		ext := strings.ToLower(filepath.Ext(real))
		if _, ok := allowedAssetMIME[ext]; !ok {
			return "", false
		}
		// Only allow assets inside htmlDir or OS temp dir.
		allowed := isInsideDir(real, htmlDir)
		if !allowed {
			for _, t := range []string{os.TempDir(), "/tmp", "/private/tmp"} {
				if c := canonicalDir(t); c != "" && isInsideDir(real, c) {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return "", false
		}
		u := fmt.Sprintf("/api/cards/herdr/asset?pane=%s&path=%s&ref=%s",
			url.QueryEscape(pane), url.QueryEscape(verifiedHTMLPath), url.QueryEscape(real))
		return u, true
	}

	out := reAttrRef.ReplaceAllStringFunc(rawHTML, func(m string) string {
		sub := reAttrRef.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		attr, quote, val := sub[1], `"`, sub[2]
		if val == "" && sub[3] != "" {
			quote, val = `'`, sub[3]
		}
		if u, ok := makeURL(val); ok {
			return attr + "=" + quote + u + quote
		}
		return m
	})
	out = reCSSURLRef.ReplaceAllStringFunc(out, func(m string) string {
		sub := reCSSURLRef.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		val := sub[1]
		if val == "" {
			val = sub[2]
		}
		if val == "" {
			val = sub[3]
		}
		if u, ok := makeURL(val); ok {
			return `url("` + u + `")`
		}
		return m
	})
	return out
}

func (s *Service) routeHerdrAsset(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q := r.URL.Query()
	pane := strings.TrimSpace(q.Get("pane"))
	htmlPath := strings.TrimSpace(q.Get("path"))
	ref := strings.TrimSpace(q.Get("ref"))
	if pane == "" || htmlPath == "" || ref == "" {
		httpx.Error(w, r, http.StatusBadRequest, "pane, path, and ref are required")
		return nil
	}
	if s.VerifyHerdrSent == nil {
		httpx.Error(w, r, http.StatusNotFound, "herdr not available")
		return nil
	}
	verifiedHTML, err := s.VerifyHerdrSent(r.Context(), pane, htmlPath)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, err.Error())
		return nil
	}
	htmlDir := canonicalDir(filepath.Dir(verifiedHTML))
	real, err := canonicalFile(ref)
	if err != nil || isBlockedSensitivePath(real) {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	ext := strings.ToLower(filepath.Ext(real))
	mimeType, ok := allowedAssetMIME[ext]
	if !ok {
		httpx.Error(w, r, http.StatusForbidden, "unsupported asset type")
		return nil
	}
	allowed := isInsideDir(real, htmlDir)
	if !allowed {
		for _, t := range []string{os.TempDir(), "/tmp", "/private/tmp"} {
			if c := canonicalDir(t); c != "" && isInsideDir(real, c) {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		httpx.Error(w, r, http.StatusForbidden, "asset outside allowed directory")
		return nil
	}
	f, err := os.Open(real)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxBundleBytes {
		httpx.Error(w, r, http.StatusNotFound, "asset not found")
		return nil
	}
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", mimeType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	if ext == ".svg" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	}
	http.ServeContent(w, r, filepath.Base(real), st.ModTime(), f)
	return nil
}

func (s *Service) routeExport(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var req ShareRequest
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	s.serveExport(w, r, req)
	return nil
}

func (s *Service) routeExportGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q := r.URL.Query()
	req := ShareRequest{
		CardID:    q.Get("cardId"),
		HerdrPane: q.Get("pane"),
		HerdrPath: q.Get("path"),
		Title:     q.Get("title"),
		Dark:      q.Get("theme") == "dark",
	}
	s.serveExport(w, r, req)
	return nil
}

func (s *Service) serveExport(w http.ResponseWriter, r *http.Request, req ShareRequest) {
	title, _, _, bundle, err := s.resolveBundleForRequest(r.Context(), req)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
		return
	}
	doc := AssembleOfflineHTML(bundle.HTML, title, req.Dark, bundle.Assets)
	fname := sanitizeBasename(title)
	if fname == "" || fname == "asset" {
		fname = "alma-card"
	}
	if !strings.HasSuffix(strings.ToLower(fname), ".html") {
		fname += ".html"
	}
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fname))
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(doc))
}

func sanitizeCardOrigin(r *http.Request, fallbackPort int) string {
	var rawHost string
	scheme := "http"
	if r != nil {
		rawHost = strings.TrimSpace(r.Host)
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			scheme = "https"
		}
	}
	if rawHost == "" && fallbackPort > 0 {
		rawHost = fmt.Sprintf("127.0.0.1:%d", fallbackPort)
	}
	if rawHost == "" || strings.ContainsAny(rawHost, " \t\r\n;,'\"\\/@") {
		return ""
	}
	u, err := url.Parse(scheme + "://" + rawHost)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return scheme + "://" + u.Host
}

func buildCardPageCSP(origin string) string {
	imgSrc := "img-src https: data: blob:"
	mediaSrc := "media-src https: data: blob:"
	if origin != "" {
		imgSrc = "img-src " + origin + " https: data: blob:"
		mediaSrc = "media-src " + origin + " https: data: blob:"
	}
	return strings.Join([]string{
		"sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads",
		"default-src 'none'",
		"script-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://esm.sh",
		"style-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://fonts.googleapis.com",
		imgSrc,
		"font-src https: data:",
		mediaSrc,
		"connect-src https://cdn.jsdelivr.net https://esm.sh",
	}, "; ")
}

func (s *Service) serveHTML(w http.ResponseWriter, r *http.Request, doc string) {
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", buildCardPageCSP(sanitizeCardOrigin(r, s.PublicPort)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(doc))
}
