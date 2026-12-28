package cards

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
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
