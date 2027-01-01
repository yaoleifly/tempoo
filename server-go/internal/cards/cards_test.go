package cards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestBundleFromHTMLResolvesRelativeAndExplicitAssets(t *testing.T) {
	dir := t.TempDir()
	extraDir := t.TempDir()
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-png-data")
	jpgBytes := []byte("\xff\xd8\xff\xe0fake-jpg-data")
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	extraPath := filepath.Join(extraDir, "bg.jpg")
	if err := os.WriteFile(extraPath, jpgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a file outside htmlDir to confirm relative ../ traversal is ignored.
	parentSecret := filepath.Join(filepath.Dir(dir), "outside.png")
	_ = os.WriteFile(parentSecret, pngBytes, 0o644)
	defer os.Remove(parentSecret)

	raw := `<div style="background:url(bg.jpg)"><img src="./shot.png"><img src="../outside.png"><img src="https://example.com/a.png"></div>`
	b, err := BundleFromHTML(raw, dir, []string{extraPath})
	if err != nil {
		t.Fatalf("BundleFromHTML: %v", err)
	}
	if len(b.Assets) != 2 {
		t.Fatalf("got %d assets, want 2: %+v", len(b.Assets), b.Assets)
	}
	if b.CoverAsset == "" || !strings.HasSuffix(b.CoverAsset, "-shot.png") {
		t.Fatalf("CoverAsset = %q, want *-shot.png", b.CoverAsset)
	}
	if !strings.Contains(b.HTML, "./assets/"+b.CoverAsset) {
		t.Fatalf("HTML did not rewrite shot.png: %s", b.HTML)
	}
	if strings.Contains(b.HTML, "outside.png") && strings.Contains(b.HTML, "./assets/") {
		// outside.png must remain untouched (not copied into assets).
		for _, a := range b.Assets {
			if strings.Contains(a.Name, "outside") {
				t.Fatalf("path traversal asset leaked: %s", a.Name)
			}
		}
	}
	if !strings.Contains(b.HTML, "https://example.com/a.png") {
		t.Fatalf("remote URL was modified: %s", b.HTML)
	}

	offline := AssembleOfflineHTML(b.HTML, "Sugar Frost", false, b.Assets)
	if !strings.Contains(offline, "data:image/png;base64,") || !strings.Contains(offline, "data:image/jpeg;base64,") {
		t.Fatalf("offline HTML missing inlined assets")
	}
}

func TestBundleBlocksSensitiveAndSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "escape.png")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.png")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Skip("symlinks unsupported")
	}
	b, err := BundleFromHTML(`<img src="./link.png">`, dir, nil)
	if err != nil {
		t.Fatalf("BundleFromHTML: %v", err)
	}
	if len(b.Assets) != 0 {
		t.Fatalf("symlink escape was bundled: %+v", b.Assets)
	}
	// Unsupported extension in --asset must fail.
	shFile := filepath.Join(dir, "evil.sh")
	_ = os.WriteFile(shFile, []byte("echo hi"), 0o644)
	if _, err := BundleFromHTML(`<p>hi</p>`, dir, []string{shFile}); err == nil {
		t.Fatalf("expected error for unsupported .sh asset")
	}
}

func TestSnapshotShareUpdateRevokeLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	pngPath := filepath.Join(workDir, "track.png")
	_ = os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\ntrack"), 0o644)
	htmlPath := filepath.Join(workDir, "scene1.html")
	_ = os.WriteFile(htmlPath, []byte(`<div><img src="./track.png"><p>Sugar Frost</p></div>`), 0o644)

	var gotMethod []string
	var gotAuth []string
	var gotOwner []string
	var gotFiles []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = append(gotMethod, r.Method+" "+r.URL.Path)
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		gotOwner = append(gotOwner, r.Header.Get("X-Alma-Owner-Token"))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/shares":
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				gotFiles = append(gotFiles, p.FormName()+":"+p.FileName())
				_, _ = io.ReadAll(p)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":       "abc12345",
				"url":        "https://share.alma.now/s/abc12345",
				"ownerToken": "own_secret_1",
				"createdAt":  "2026-12-28T08:00:00.000Z",
				"updatedAt":  "2026-12-28T08:00:00.000Z",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/shares/abc12345":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":      "abc12345",
				"url":       "https://share.alma.now/s/abc12345",
				"updatedAt": "2026-12-28T08:05:00.000Z",
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/shares/abc12345":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":      "abc12345",
				"url":       "https://share.alma.now/s/abc12345",
				"expiresAt": "2027-01-04T08:05:00.000Z",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/shares/abc12345":
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	var events []string
	svc := &Service{
		DataDir:    dataDir,
		PublicPort: 23001,
		ShareConfig: func(context.Context) (string, string) {
			return remote.URL, "jwt-token-test"
		},
		Broadcast: func(_ context.Context, typ string, _ any) error {
			events = append(events, typ)
			return nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC) },
	}
	defer svc.Close()

	reg := router.New("")
	svc.Register(reg)

	rec, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", "", htmlPath, "场景 1 · 新饼干地面纹理", "desc", nil)
	if err != nil {
		t.Fatalf("SnapshotFromFile: %v", err)
	}
	if rec.Version != 1 || len(rec.Assets) != 1 {
		t.Fatalf("unexpected record: %+v", rec)
	}

	// Serve page & asset through router.
	res, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/"+rec.ID+"/page?theme=light", "")
	if err != nil || res.Code != 200 || !strings.Contains(res.Body.String(), "/api/cards/"+rec.ID+"/assets/"+rec.Assets[0].Name) {
		t.Fatalf("card page: err=%v code=%d", err, res.Code)
	}
	ares, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/"+rec.ID+"/assets/"+rec.Assets[0].Name, "")
	if err != nil || ares.Code != 200 || ares.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("card asset: err=%v code=%d ct=%q", err, ares.Code, ares.Header().Get("Content-Type"))
	}

	// Share v1 -> POST
	shareBody, _ := json.Marshal(ShareRequest{SourceKey: "card:" + rec.ID, CardID: rec.ID})
	sres, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/share", string(shareBody))
	if err != nil || sres.Code != 200 {
		t.Fatalf("share v1: err=%v code=%d body=%s", err, sres.Code, sres.Body.String())
	}
	if len(gotFiles) != 3 { // meta + html + 1 asset
		t.Fatalf("uploaded parts = %v, want 3", gotFiles)
	}

	// Update v2 -> PUT same slug with X-Alma-Owner-Token
	_ = os.WriteFile(htmlPath, []byte(`<div><img src="./track.png"><p>Sugar Frost v2</p></div>`), 0o644)
	rec2, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", rec.ID, htmlPath, "", "", nil)
	if err != nil || rec2.Version != 2 {
		t.Fatalf("v2 snapshot: err=%v rec=%+v", err, rec2)
	}
	sres2, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/share", string(shareBody))
	if err != nil || sres2.Code != 200 {
		t.Fatalf("share v2: err=%v code=%d body=%s", err, sres2.Code, sres2.Body.String())
	}
	if gotMethod[1] != "PUT /api/v1/shares/abc12345" || gotOwner[1] != "own_secret_1" {
		t.Fatalf("expected PUT with owner token, got methods=%v owners=%v", gotMethod, gotOwner)
	}

	// Patch expiry -> PATCH
	pres, err := routetest.Do(t, reg, http.MethodPatch, "/api/cards/share", `{"sourceKey":"card:`+rec.ID+`","expiresInDays":7}`)
	if err != nil || pres.Code != 200 || !strings.Contains(pres.Body.String(), "2027-01-04") {
		t.Fatalf("patch expiry: err=%v code=%d body=%s", err, pres.Code, pres.Body.String())
	}

	// List active shares -> 1 entry, ownerToken omitted
	lres, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/shares", "")
	if err != nil || lres.Code != 200 || strings.Contains(lres.Body.String(), "own_secret_1") {
		t.Fatalf("list shares: err=%v code=%d body=%s", err, lres.Code, lres.Body.String())
	}

	// Revoke -> DELETE
	dres, err := routetest.Do(t, reg, http.MethodDelete, "/api/cards/share?sourceKey=card:"+rec.ID, "")
	if err != nil || dres.Code != 200 {
		t.Fatalf("delete share: err=%v code=%d", err, dres.Code)
	}
	if len(events) != 4 {
		t.Fatalf("expected 4 broadcast events, got %d (%v)", len(events), events)
	}
	if gotAuth[0] != "Bearer jwt-token-test" {
		t.Fatalf("missing bearer token: %v", gotAuth)
	}
}

func TestVersionGCPrunesOldSnapshotsAndIgnoresOtherEntries(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	htmlPath := filepath.Join(workDir, "card.html")

	svc := &Service{
		DataDir:    dataDir,
		PublicPort: 23001,
		Now:        func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) },
	}
	defer svc.Close()

	var cardID string
	for v := 1; v <= 12; v++ {
		if err := os.WriteFile(htmlPath, []byte(fmt.Sprintf("<div>version %d</div>", v)), 0o644); err != nil {
			t.Fatal(err)
		}
		rec, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", cardID, htmlPath, "GC Card", "", nil)
		if err != nil {
			t.Fatalf("v%d SnapshotFromFile: %v", v, err)
		}
		if rec.Version != v {
			t.Fatalf("got version %d, want %d", rec.Version, v)
		}
		if v == 1 {
			cardID = rec.ID
			cardRoot := filepath.Join(dataDir, "cards", cardID)
			// Create non-v<digits> files and directories that GC must safely ignore.
			if err := os.WriteFile(filepath.Join(cardRoot, "notes.txt"), []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"extra", "v0", "v-1", "v+1", "v1_backup", "vbad"} {
				if err := os.MkdirAll(filepath.Join(cardRoot, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	cardRoot := filepath.Join(dataDir, "cards", cardID)
	for _, pruned := range []string{"v1", "v2"} {
		if _, err := os.Stat(filepath.Join(cardRoot, pruned)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, stat err=%v", pruned, err)
		}
	}
	for v := 3; v <= 12; v++ {
		name := fmt.Sprintf("v%d", v)
		if _, err := os.Stat(filepath.Join(cardRoot, name, "index.html")); err != nil {
			t.Fatalf("expected %s to remain: %v", name, err)
		}
	}
	for _, preserved := range []string{"notes.txt", "extra", "v0", "v-1", "v+1", "v1_backup", "vbad"} {
		if _, err := os.Stat(filepath.Join(cardRoot, preserved)); err != nil {
			t.Fatalf("non-version entry %s was removed: %v", preserved, err)
		}
	}
}

func TestSharedCardsAutoMigratesViewCount(t *testing.T) {
	dataDir := t.TempDir()
	cardsDir := filepath.Join(dataDir, "cards")
	if err := os.MkdirAll(cardsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed a legacy shared_cards table without the view_count column.
	db, err := store.Open(filepath.Join(cardsDir, "cards.db"))
	if err != nil {
		t.Fatal(err)
	}
	legacySQL := `
	CREATE TABLE shared_cards (
		source_key TEXT PRIMARY KEY,
		card_id TEXT NOT NULL DEFAULT '',
		slug TEXT NOT NULL UNIQUE,
		share_url TEXT NOT NULL,
		server_url TEXT NOT NULL,
		owner_token TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		published_hash TEXT NOT NULL,
		visibility TEXT NOT NULL DEFAULT 'unlisted',
		expires_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		revoked_at TEXT NOT NULL DEFAULT ''
	);
	INSERT INTO shared_cards (
		source_key, card_id, slug, share_url, server_url, owner_token,
		title, published_hash, visibility, expires_at, created_at, updated_at, revoked_at
	) VALUES (
		'raw:legacy1', '', 'legacyslug', 'https://share.alma.now/s/legacyslug', 'https://share.alma.now', 'own1',
		'Legacy Card', 'abc123', 'unlisted', '', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z', ''
	);`
	if _, err := db.Exec(legacySQL); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	// Re-open via cardStore: migration should add view_count idempotently.
	cs := newCardStore(dataDir)
	defer cs.Close()

	list, err := cs.ListActiveShares(context.Background())
	if err != nil {
		t.Fatalf("ListActiveShares after migration: %v", err)
	}
	if len(list) != 1 || list[0].Slug != "legacyslug" || list[0].ViewCount != 0 {
		t.Fatalf("unexpected migrated list: %+v", list)
	}
	// Idempotent second open should also succeed without error.
	_ = cs.Close()
	cs2 := newCardStore(dataDir)
	defer cs2.Close()
	if _, err := cs2.GetShare(context.Background(), "raw:legacy1"); err != nil {
		t.Fatalf("second open failed: %v", err)
	}
}

func TestPasscodeViewCountCurrentHashAndRefresh(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	htmlPath := filepath.Join(workDir, "scene.html")
	if err := os.WriteFile(htmlPath, []byte(`<div><h1>Pure CSS Card</h1></div>`), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var lastPostMeta map[string]any
	var lastPatchBody map[string]any
	var gotOGCoverBytes []byte
	var gotOGCoverMeta string
	remoteViews := 0
	remoteVis := "unlisted"
	remoteExp := ""
	remoteGone := map[string]bool{}

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/shares":
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				data, _ := io.ReadAll(p)
				switch p.FormName() {
				case "meta":
					_ = json.Unmarshal(data, &lastPostMeta)
					gotOGCoverMeta, _ = lastPostMeta["coverAsset"].(string)
					if pc, ok := lastPostMeta["passcode"].(string); ok && pc != "" {
						remoteVis = "passcode"
					}
					if d, ok := lastPostMeta["expiresInDays"].(float64); ok && d > 0 {
						remoteExp = "2027-01-10T00:00:00.000Z"
					}
				case "asset":
					if p.FileName() == OGCoverAssetName {
						gotOGCoverBytes = data
					}
				}
			}
			slug := "slug1"
			if title, _ := lastPostMeta["title"].(string); title == "Doomed Card" {
				slug = "slug_gone"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":       slug,
				"url":        "https://share.alma.now/s/" + slug,
				"ownerToken": "own_" + slug,
				"visibility": remoteVis,
				"viewCount":  remoteViews,
				"expiresAt":  remoteExp,
				"createdAt":  "2026-12-28T10:00:00.000Z",
				"updatedAt":  "2026-12-28T10:00:00.000Z",
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/shares/slug1":
			raw, _ := io.ReadAll(r.Body)
			lastPatchBody = map[string]any{}
			_ = json.Unmarshal(raw, &lastPatchBody)
			if pcRaw, has := lastPatchBody["passcode"]; has {
				if pc, _ := pcRaw.(string); strings.TrimSpace(pc) != "" {
					remoteVis = "passcode"
				} else {
					remoteVis = "unlisted"
				}
			}
			if expRaw, has := lastPatchBody["expiresInDays"]; has {
				if d, _ := expRaw.(float64); d == 0 {
					remoteExp = ""
				} else {
					remoteExp = "2027-02-01T00:00:00.000Z"
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":       "slug1",
				"url":        "https://share.alma.now/s/slug1",
				"visibility": remoteVis,
				"viewCount":  remoteViews,
				"expiresAt":  remoteExp,
				"updatedAt":  "2026-12-28T10:05:00.000Z",
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/shares/"):
			slug := strings.TrimPrefix(r.URL.Path, "/api/v1/shares/")
			if remoteGone[slug] {
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
				return
			}
			if r.Header.Get("X-Alma-Owner-Token") != "own_"+slug {
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"slug":       slug,
				"url":        "https://share.alma.now/s/" + slug,
				"visibility": remoteVis,
				"viewCount":  remoteViews,
				"expiresAt":  remoteExp,
				"updatedAt":  "2026-12-28T10:15:00.000Z",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	svc := &Service{
		DataDir:    dataDir,
		PublicPort: 23001,
		ShareConfig: func(context.Context) (string, string) {
			return remote.URL, "tok_test"
		},
		Now: func() time.Time { return time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) },
	}
	defer svc.Close()

	reg := router.New("")
	svc.Register(reg)

	// 1. Snapshot image-less card and publish with passcode + expiry -> auto OG cover attached.
	rec, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", "", htmlPath, "Pure CSS Card", "No raster photos here", nil)
	if err != nil {
		t.Fatal(err)
	}
	sres, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/share",
		`{"sourceKey":"card:`+rec.ID+`","cardId":"`+rec.ID+`","passcode":"hunter2","expiresInDays":7,"dark":true}`)
	if err != nil || sres.Code != 200 {
		t.Fatalf("share failed: err=%v code=%d body=%s", err, sres.Code, sres.Body.String())
	}
	var sr ShareResponse
	if err := json.Unmarshal(sres.Body.Bytes(), &sr); err != nil {
		t.Fatal(err)
	}
	if sr.Visibility != "passcode" || sr.ExpiresAt != "2027-01-10T00:00:00.000Z" || sr.CurrentHash != rec.ContentHash || sr.PublishedHash != rec.ContentHash {
		t.Fatalf("unexpected share response: %+v", sr)
	}

	// Verify automatic 1200x630 PNG OG cover was generated and attached ONLY to upload.
	mu.Lock()
	coverMeta := gotOGCoverMeta
	coverBytes := append([]byte(nil), gotOGCoverBytes...)
	mu.Unlock()
	if coverMeta != OGCoverAssetName {
		t.Fatalf("meta.coverAsset = %q, want %q", coverMeta, OGCoverAssetName)
	}
	if len(coverBytes) == 0 {
		t.Fatalf("expected generated og-cover.png multipart asset")
	}
	decodedImg, err := png.Decode(bytes.NewReader(coverBytes))
	if err != nil {
		t.Fatalf("decode og-cover.png: %v", err)
	}
	if b := decodedImg.Bounds(); b.Dx() != OGCoverWidth || b.Dy() != OGCoverHeight {
		t.Fatalf("og-cover.png dimensions = %dx%d, want %dx%d", b.Dx(), b.Dy(), OGCoverWidth, OGCoverHeight)
	}
	// Card local snapshot must remain untouched (still 0 assets).
	reloadedCard, err := svc.store.GetCard(context.Background(), rec.ID)
	if err != nil || len(reloadedCard.Assets) != 0 || reloadedCard.CoverAsset != "" {
		t.Fatalf("local card was altered by OG cover upload: %+v", reloadedCard)
	}

	// 2. PATCH passcode only -> expiresInDays must be omitted so expiry is preserved!
	pres, err := routetest.Do(t, reg, http.MethodPatch, "/api/cards/share",
		`{"sourceKey":"card:`+rec.ID+`","passcode":""}`)
	if err != nil || pres.Code != 200 {
		t.Fatalf("patch passcode clear: err=%v code=%d body=%s", err, pres.Code, pres.Body.String())
	}
	mu.Lock()
	_, hadExp := lastPatchBody["expiresInDays"]
	mu.Unlock()
	if hadExp {
		t.Fatalf("PATCH with only passcode should omit expiresInDays, got %+v", lastPatchBody)
	}
	var pr ShareResponse
	_ = json.Unmarshal(pres.Body.Bytes(), &pr)
	if pr.Visibility != "unlisted" || pr.ExpiresAt != "2027-01-10T00:00:00.000Z" {
		t.Fatalf("after passcode clear: %+v", pr)
	}

	// 3. PATCH expiresInDays=0 only -> passcode omitted, expiry cleared.
	pres2, err := routetest.Do(t, reg, http.MethodPatch, "/api/cards/share",
		`{"slug":"slug1","expiresInDays":0}`)
	if err != nil || pres2.Code != 200 {
		t.Fatalf("patch expiry clear: err=%v code=%d body=%s", err, pres2.Code, pres2.Body.String())
	}
	mu.Lock()
	_, hadPass := lastPatchBody["passcode"]
	mu.Unlock()
	if hadPass {
		t.Fatalf("PATCH with only expiresInDays should omit passcode, got %+v", lastPatchBody)
	}
	var pr2 ShareResponse
	_ = json.Unmarshal(pres2.Body.Bytes(), &pr2)
	if pr2.ExpiresAt != "" {
		t.Fatalf("expected empty expiresAt after expiresInDays=0, got %+v", pr2)
	}

	// 4. Snapshot v2 locally -> GET /api/cards/shares exposes currentHash != publishedHash!
	if err := os.WriteFile(htmlPath, []byte(`<div><h1>Pure CSS Card v2</h1></div>`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec2, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", rec.ID, htmlPath, "", "", nil)
	if err != nil || rec2.ContentHash == rec.ContentHash {
		t.Fatalf("v2 snapshot failed: err=%v h1=%s h2=%s", err, rec.ContentHash, rec2.ContentHash)
	}

	// Publish a second raw card that will later be 404 on remote.
	rawHTML := `<p>temporary card</p>`
	sresGone, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/share",
		`{"sourceKey":"raw:gone","title":"Doomed Card","html":"`+rawHTML+`"}`)
	if err != nil || sresGone.Code != 200 {
		t.Fatalf("share doomed card: err=%v code=%d body=%s", err, sresGone.Code, sresGone.Body.String())
	}

	// Verify raw HTML hash matches direct SHA-256 and POST /api/cards/hash.
	rawSum := sha256.Sum256([]byte(rawHTML))
	wantRawHash := hex.EncodeToString(rawSum[:])
	if ContentHashHTML(rawHTML) != wantRawHash {
		t.Fatalf("ContentHashHTML mismatch")
	}
	hres, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/hash", `{"html":"`+rawHTML+`"}`)
	if err != nil || hres.Code != 200 || !strings.Contains(hres.Body.String(), wantRawHash) {
		t.Fatalf("POST /api/cards/hash: err=%v code=%d body=%s", err, hres.Code, hres.Body.String())
	}

	// 5. Simulate remote views incrementing + second share returning 404 -> ?refresh=1 updates SQLite & revokes 404.
	mu.Lock()
	remoteViews = 42
	remoteVis = "passcode"
	remoteGone["slug_gone"] = true
	mu.Unlock()

	lres, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/shares?refresh=1", "")
	if err != nil || lres.Code != 200 {
		t.Fatalf("list refresh: err=%v code=%d body=%s", err, lres.Code, lres.Body.String())
	}
	var listResp struct {
		Shares []ShareResponse `json:"shares"`
	}
	if err := json.Unmarshal(lres.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Shares) != 1 {
		t.Fatalf("expected 1 active share after 404 revoke, got %d (%+v)", len(listResp.Shares), listResp.Shares)
	}
	got := listResp.Shares[0]
	if got.ViewCount != 42 || got.Visibility != "passcode" {
		t.Fatalf("refresh did not update stats: %+v", got)
	}
	if got.PublishedHash != rec.ContentHash || got.CurrentHash != rec2.ContentHash || got.CurrentHash == got.PublishedHash {
		t.Fatalf("expected stale hash detection (published=%s current=%s)", got.PublishedHash, got.CurrentHash)
	}

	// 6. Close remote server (simulate offline) -> ?refresh=1 gracefully preserves cached viewCount=42!
	remote.Close()
	lresOff, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/shares?refresh=1", "")
	if err != nil || lresOff.Code != 200 {
		t.Fatalf("offline refresh should succeed gracefully: err=%v code=%d", err, lresOff.Code)
	}
	var offResp struct {
		Shares []ShareResponse `json:"shares"`
	}
	_ = json.Unmarshal(lresOff.Body.Bytes(), &offResp)
	if len(offResp.Shares) != 1 || offResp.Shares[0].ViewCount != 42 {
		t.Fatalf("offline refresh lost cached stats: %+v", offResp.Shares)
	}
}

func TestConfigRoutesNeverLeakToken(t *testing.T) {
	t.Setenv("ALMA_SHARE_SERVER_URL", "")
	storedURL := ""
	storedTok := ""
	svc := &Service{
		DataDir: t.TempDir(),
		ReadConfig: func(context.Context) (string, bool, error) {
			return storedURL, storedTok != "", nil
		},
		SaveConfig: func(_ context.Context, upd ShareConfigUpdate) (string, bool, error) {
			if upd.ShareServerURL != nil {
				storedURL = *upd.ShareServerURL
			}
			if upd.ClearToken {
				storedTok = ""
			} else if upd.ShareToken != nil && *upd.ShareToken != "" {
				storedTok = *upd.ShareToken
			}
			return storedURL, storedTok != "", nil
		},
	}
	defer svc.Close()

	reg := router.New("")
	svc.Register(reg)

	// Default config returns empty shareServerUrl so clients know default is active.
	r1, err := routetest.Do(t, reg, http.MethodGet, "/api/cards/config", "")
	if err != nil || r1.Code != 200 {
		t.Fatalf("GET config: err=%v code=%d", err, r1.Code)
	}
	var cfg ShareConfigStatus
	_ = json.Unmarshal(r1.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" || cfg.DefaultShareServerURL != DefaultShareServerURL || cfg.HasToken {
		t.Fatalf("default config = %+v", cfg)
	}

	// Env override matching DefaultShareServerURL also normalizes to "".
	t.Setenv("ALMA_SHARE_SERVER_URL", DefaultShareServerURL+"/")
	rEnvDef, _ := routetest.Do(t, reg, http.MethodGet, "/api/cards/config", "")
	_ = json.Unmarshal(rEnvDef.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" {
		t.Fatalf("default env config = %+v, want empty shareServerUrl", cfg)
	}
	t.Setenv("ALMA_SHARE_SERVER_URL", "")

	// Invalid URL rejected with 400.
	rBad, _ := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareServerUrl":"javascript:alert(1)"}`)
	if rBad.Code != 400 {
		t.Fatalf("invalid URL code = %d, want 400", rBad.Code)
	}

	// Set custom URL + secret token; response MUST NOT leak raw secret token.
	r2, err := routetest.Do(t, reg, http.MethodPut, "/api/cards/config",
		`{"shareServerUrl":"https://cards.example.com/","shareToken":"super_secret_token_xyz"}`)
	if err != nil || r2.Code != 200 {
		t.Fatalf("PUT config: err=%v code=%d body=%s", err, r2.Code, r2.Body.String())
	}
	if strings.Contains(r2.Body.String(), "super_secret_token_xyz") {
		t.Fatalf("PUT /api/cards/config leaked raw token: %s", r2.Body.String())
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "https://cards.example.com" || !cfg.HasToken {
		t.Fatalf("updated config = %+v", cfg)
	}

	// GET also never leaks raw token.
	r3, _ := routetest.Do(t, reg, http.MethodGet, "/api/cards/config", "")
	if strings.Contains(r3.Body.String(), "super_secret_token_xyz") {
		t.Fatalf("GET /api/cards/config leaked raw token: %s", r3.Body.String())
	}

	// Updating URL to "" (or DefaultShareServerURL) resets to default while preserving token.
	r4, _ := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareServerUrl":""}`)
	_ = json.Unmarshal(r4.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" || cfg.DefaultShareServerURL != DefaultShareServerURL || !cfg.HasToken {
		t.Fatalf("reset URL config = %+v", cfg)
	}
	r4b, _ := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"shareServerUrl":"`+DefaultShareServerURL+`"}`)
	_ = json.Unmarshal(r4b.Body.Bytes(), &cfg)
	if cfg.ShareServerURL != "" || !cfg.HasToken {
		t.Fatalf("default URL normalize config = %+v", cfg)
	}

	// Clearing token with clearToken=true clears it.
	r5, _ := routetest.Do(t, reg, http.MethodPut, "/api/cards/config", `{"clearToken":true}`)
	_ = json.Unmarshal(r5.Body.Bytes(), &cfg)
	if cfg.HasToken || storedTok != "" {
		t.Fatalf("clearToken failed: cfg=%+v storedTok=%q", cfg, storedTok)
	}
}

func TestRenderOGCoverPNGDimensionsAndThemes(t *testing.T) {
	cases := []struct {
		name, title, desc string
		dark              bool
	}{
		{"light-latin", "Q4 Financial Revenue Dashboard", "Interactive breakdown by product line and geography.", false},
		{"dark-long", "A Very Long Interactive Engineering Architecture Review Title That Wraps Cleanly Across Multiple Lines Without Overflowing", "Visual dependency graph and latency percentiles across 12 microservices.", true},
		{"dark-cjk", "场景 1 · 新饼干地面纹理预览", "包含交互式参数调节与实时对比视图", true},
		{"light-empty", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := RenderOGCoverPNG(tc.title, tc.desc, tc.dark)
			if err != nil {
				t.Fatalf("RenderOGCoverPNG: %v", err)
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("png.Decode: %v", err)
			}
			if b := img.Bounds(); b.Dx() != OGCoverWidth || b.Dy() != OGCoverHeight {
				t.Fatalf("got %dx%d, want %dx%d", b.Dx(), b.Dy(), OGCoverWidth, OGCoverHeight)
			}
			// Sanity check: image is not solid single color.
			c0 := img.At(10, 10)
			c1 := img.At(OGCoverWidth/2, OGCoverHeight/2)
			if c0 == c1 {
				t.Fatalf("generated OG cover looks flat: corner=%v center=%v", c0, c1)
			}
		})
	}
}

func TestCardPreviewPagesSetOpaqueOriginSandboxCSP(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	pngPath := filepath.Join(workDir, "shot.png")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(workDir, "demo.html")
	if err := os.WriteFile(htmlPath, []byte(`<div><img src="./shot.png"><script>window.__ok=1</script></div>`), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{
		DataDir:    dataDir,
		PublicPort: 23001,
		VerifyHerdrSent: func(_ context.Context, pane, rawPath string) (string, error) {
			if pane == "w1:p1" && rawPath == htmlPath {
				return htmlPath, nil
			}
			return "", os.ErrNotExist
		},
	}
	defer svc.Close()

	reg := router.New("")
	svc.Register(reg)

	rec, _, err := svc.SnapshotFromFile(context.Background(), "th1", "", "", htmlPath, "CSP Card", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Create an ephemeral preview token.
	prevRes, err := routetest.Do(t, reg, http.MethodPost, "/api/cards/preview", `{"html":"<div><script>1+1</script></div>","title":"Preview"}`)
	if err != nil || prevRes.Code != 200 {
		t.Fatalf("create preview: err=%v code=%d body=%s", err, prevRes.Code, prevRes.Body.String())
	}
	var prevBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(prevRes.Body.Bytes(), &prevBody); err != nil || prevBody.Token == "" {
		t.Fatalf("preview token decode: err=%v body=%s", err, prevRes.Body.String())
	}

	origin := "http://127.0.0.1:23001"
	paths := []struct {
		name string
		path string
	}{
		{"card-page", "/api/cards/" + rec.ID + "/page?theme=light"},
		{"preview-token", "/api/cards/preview/" + prevBody.Token},
		{"herdr-page", "/api/cards/herdr/page?pane=w1:p1&path=" + url.QueryEscape(htmlPath)},
	}

	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, origin+tc.path, nil)
			recW := httptest.NewRecorder()
			// Simulate originguard.Seal pre-setting restrictive SealedCSP before routing.
			recW.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			rt := reg.Lookup(req)
			if rt == nil {
				t.Fatalf("route not matched: %s", tc.path)
			}
			if err := rt.Handler(recW, req, nil, false); err != nil {
				t.Fatalf("handler err: %v", err)
			}
			if recW.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", recW.Code)
			}
			csp := recW.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads") {
				t.Fatalf("missing opaque-origin sandbox directives: %q", csp)
			}
			if strings.Contains(csp, "allow-same-origin") {
				t.Fatalf("CSP must NOT contain allow-same-origin: %q", csp)
			}
			if !strings.Contains(csp, "img-src "+origin+" https: data: blob:") {
				t.Fatalf("img-src missing local origin %q: %q", origin, csp)
			}
			if !strings.Contains(csp, "media-src "+origin+" https: data: blob:") {
				t.Fatalf("media-src missing local origin %q: %q", origin, csp)
			}
			// Extract connect-src directive and confirm local origin is excluded.
			var connectSrc string
			for _, part := range strings.Split(csp, ";") {
				p := strings.TrimSpace(part)
				if strings.HasPrefix(p, "connect-src ") {
					connectSrc = p
					break
				}
			}
			if connectSrc != "connect-src https://cdn.jsdelivr.net https://esm.sh" {
				t.Fatalf("unexpected connect-src = %q (full CSP: %q)", connectSrc, csp)
			}
			if strings.Contains(connectSrc, origin) || strings.Contains(connectSrc, "127.0.0.1") {
				t.Fatalf("connect-src must NOT include local origin: %q", connectSrc)
			}
		})
	}

	// Crafted Host header with semicolon/whitespace must be rejected cleanly (no CSP injection).
	badReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:23001/api/cards/"+rec.ID+"/page", nil)
	badReq.Host = "127.0.0.1:23001; script-src 'unsafe-eval'"
	if got := sanitizeCardOrigin(badReq, 23001); got != "" {
		t.Fatalf("crafted Host was not rejected: %q", got)
	}
}
