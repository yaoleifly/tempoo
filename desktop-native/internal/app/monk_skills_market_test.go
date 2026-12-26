package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

type testTarEntry struct {
	name     string
	body     string
	mode     int64
	typeflag byte
	linkname string
}

func makeTestTarGz(t *testing.T, entries []testTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     mode,
			Size:     int64(len(e.body)),
			Typeflag: tf,
			Linkname: e.linkname,
			ModTime:  time.Now(),
		}
		if tf == tar.TypeSymlink || tf == tar.TypeDir {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMonkSkillExtractTarGzSafeAndAtomic(t *testing.T) {
	dir := t.TempDir()
	tgz := makeTestTarGz(t, []testTarEntry{
		{name: "monk-motion/SKILL.md", body: "---\nname: monk-motion\n---\n# Monk Motion\n"},
		{name: "monk-motion/scripts/check.sh", body: "#!/bin/sh\necho ok\n", mode: 0o755},
	})

	if err := monkSkillExtractTarGz(bytes.NewReader(tgz), dir, "monk-motion", 1700000001000); err != nil {
		t.Fatalf("extract failed: %v", err)
	}
	gotMD, err := os.ReadFile(filepath.Join(dir, "monk-motion", "SKILL.md"))
	if err != nil || !bytes.Contains(gotMD, []byte("Monk Motion")) {
		t.Fatalf("SKILL.md mismatch: %q, err=%v", gotMD, err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, "monk-motion", "scripts", "check.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o111 == 0 {
			t.Fatalf("expected executable mode on script, got %o", fi.Mode().Perm())
		}
	}

	meta := monkSkillScanInstalledMeta(dir)
	if m, ok := meta["monk-motion"]; !ok || m.UpdatedAt != 1700000001000 {
		t.Fatalf("installed meta = %+v, ok=%v", m, ok)
	}

	st := &skState{
		skills: []api.SKSkill{
			{ID: "sk-1", Name: "monk-motion", Source: "personal", Path: filepath.Join(dir, "monk-motion")},
			{ID: "sk-ext", Name: "ext-only", Source: "claude-code", Path: "/tmp/claude/ext-only"},
		},
	}
	mk := &monkSkillMarketState{installedMeta: meta}

	if status, _ := monkSkillInstallState(st, mk, monkSkillItem{Slug: "monk-motion", UpdatedAt: 1700000001000}); status != "installed" {
		t.Fatalf("same version status = %q, want installed", status)
	}
	newer := int64(1700000009999)
	if status, _ := monkSkillInstallState(st, mk, monkSkillItem{Slug: "monk-motion", UpdatedAt: 1700000001000, ContentUpdatedAt: &newer}); status != "update" {
		t.Fatalf("newer contentUpdatedAt status = %q, want update", status)
	}
	if status, _ := monkSkillInstallState(st, mk, monkSkillItem{Slug: "ext-only"}); status != "external" {
		t.Fatalf("external skill status = %q, want external", status)
	}
	if status, _ := monkSkillInstallState(st, mk, monkSkillItem{Slug: "fresh-skill"}); status != "none" {
		t.Fatalf("uninstalled skill status = %q, want none", status)
	}
}

func TestMonkSkillExtractTarGzRejectsTraversalAndSymlinks(t *testing.T) {
	cases := []struct {
		name    string
		entries []testTarEntry
	}{
		{
			name: "path traversal",
			entries: []testTarEntry{
				{name: "demo/SKILL.md", body: "ok"},
				{name: "demo/../../evil.txt", body: "pwn"},
			},
		},
		{
			name: "wrong slug root",
			entries: []testTarEntry{
				{name: "other/SKILL.md", body: "ok"},
			},
		},
		{
			name: "symlink entry",
			entries: []testTarEntry{
				{name: "demo/SKILL.md", body: "ok"},
				{name: "demo/link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
			},
		},
		{
			name: "missing SKILL.md",
			entries: []testTarEntry{
				{name: "demo/README.md", body: "no skill"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tgz := makeTestTarGz(t, tc.entries)
			if err := monkSkillExtractTarGz(bytes.NewReader(tgz), dir, "demo", 1); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if _, err := os.Stat(filepath.Join(dir, "demo")); err == nil {
				t.Fatalf("target dir should not exist after rejected archive (%s)", tc.name)
			}
		})
	}
}

func TestMonkSkillFetchCatalogPreviewAndInstallEndToEnd(t *testing.T) {
	tgz := makeTestTarGz(t, []testTarEntry{
		{name: "alpha-skill/SKILL.md", body: "# Alpha Skill\nReady.\n"},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/me/api/skill/catalog":
			_ = json.NewEncoder(w).Encode(monkSkillCatalogResp{
				Success: true,
				Total:   2,
				Categories: []monkSkillCategory{
					{ID: "dev", Name: "编程开发", Count: 2},
				},
				Skills: []monkSkillItem{
					{Slug: "beta-skill", Title: "Beta", Category: "dev", Installs: 10, Featured: 0, UpdatedAt: 100},
					{Slug: "alpha-skill", Title: "Alpha", Category: "dev", Installs: 5, Featured: 10, UpdatedAt: 200},
				},
			})
		case "/me/api/skill/preview":
			_ = json.NewEncoder(w).Encode(monkSkillPreviewResp{
				Success:   true,
				Slug:      r.URL.Query().Get("s"),
				Preview:   "# Alpha Skill",
				MoreLines: 12,
				Files:     []monkSkillPreviewFile{{Path: "SKILL.md", Size: 21}},
			})
		case "/me/api/skill/pack.tgz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origBase := monkSkillBaseURL
	origHTTP := monkSkillHTTP
	monkSkillBaseURL = srv.URL
	monkSkillHTTP = srv.Client()
	t.Cleanup(func() {
		monkSkillBaseURL = origBase
		monkSkillHTTP = origHTTP
	})

	cat, err := monkSkillFetchCatalog(context.Background())
	if err != nil {
		t.Fatalf("fetch catalog: %v", err)
	}
	if len(cat.Skills) != 2 || cat.Skills[0].Slug != "alpha-skill" {
		t.Fatalf("expected featured alpha-skill first, got %+v", cat.Skills)
	}

	pv, err := monkSkillFetchPreview(context.Background(), "alpha-skill")
	if err != nil || pv.Preview != "# Alpha Skill" || pv.MoreLines != 12 {
		t.Fatalf("preview = %+v, err=%v", pv, err)
	}

	dir := t.TempDir()
	if err := monkSkillDownloadAndInstall(context.Background(), dir, cat.Skills[0]); err != nil {
		t.Fatalf("download and install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha-skill", "SKILL.md")); err != nil {
		t.Fatalf("installed SKILL.md missing: %v", err)
	}
	// Paid skill must be rejected locally without hitting pack.tgz.
	if err := monkSkillDownloadAndInstall(context.Background(), dir, monkSkillItem{Slug: "paid-skill", PriceCny: 9.9}); err == nil {
		t.Fatal("expected error for paid skill in Phase 1")
	}
}

func TestMonkSkillMarketUIRendersAndFilters(t *testing.T) {
	a, _ := liveApp()
	st := pageState[skState](&a.sw, "skills")
	st.asked = true
	st.loaded = true
	st.path = t.TempDir()
	st.marketTab = true
	st.market = monkSkillMarketState{
		asked:     true,
		loaded:    true,
		fetchedAt: time.Now(),
		categories: []monkSkillCategory{
			{ID: "design", Name: "前端与设计", Count: 1},
			{ID: "dev", Name: "编程开发", Count: 1},
		},
		skills: []monkSkillItem{
			{Slug: "monk-motion", Title: "Monk 动效规范", Summary: "像素动效层", Category: "design", Featured: 99, Installs: 267, License: "Monk"},
			{Slug: "pro-audit", Title: "深度安全审计", Summary: "付费审计包", Category: "dev", PriceCny: 19, Installs: 12},
		},
		limit: monkSkillPageSize,
	}

	tt := ui.NewTester(func(c *ui.Context) {
		a.settingsSkills(c, paletteDark)
	}, 960, 760)
	tt.Frame()

	if !tt.HasText("Monk 动效规范") || !tt.HasText("深度安全审计") {
		t.Fatal("expected both Monk market skills to render")
	}

	// Filter by query
	st.market.query = "motion"
	tt.Frame()
	if !tt.HasText("Monk 动效规范") || tt.HasText("深度安全审计") {
		t.Fatal("search query filter did not narrow Monk market list")
	}
}

func TestMonkSkillParseDeepLink(t *testing.T) {
	u, _ := url.Parse("tempoo://skill/install?s=pdf,code-review,pdf")
	req, err := monkSkillParseDeepLink(u)
	if err != nil {
		t.Fatalf("parse valid slugs: %v", err)
	}
	if len(req.Slugs) != 2 || req.Slugs[0] != "pdf" || req.Slugs[1] != "code-review" {
		t.Fatalf("unexpected slugs: %+v", req.Slugs)
	}

	uCode, _ := url.Parse("tempoo://skill/install?c=AbCdEf0123456789_-xy")
	req, err = monkSkillParseDeepLink(uCode)
	if err != nil || req.Code != "AbCdEf0123456789_-xy" {
		t.Fatalf("parse valid code = %+v, err=%v", req, err)
	}

	mineID := "11111111-2222-3333-4444-555555555555"
	uMine, _ := url.Parse("tempoo://skill/install?m=" + mineID)
	req, err = monkSkillParseDeepLink(uMine)
	if err != nil || len(req.Mine) != 1 || req.Mine[0] != mineID {
		t.Fatalf("parse valid mine = %+v, err=%v", req, err)
	}

	badURLs := []string{
		"tempoo://skill/install",
		"tempoo://skill/install?s=../etc",
		"tempoo://skill/install?s=pdf;rm",
		"tempoo://skill/install?c=too-short",
		"tempoo://skill/install?m=not-a-uuid",
	}
	for _, raw := range badURLs {
		bu, _ := url.Parse(raw)
		if _, err := monkSkillParseDeepLink(bu); err == nil {
			t.Fatalf("expected error for invalid deep link %q", raw)
		}
	}
}

func TestMonkSkillPhase2BearerAuthAndDeepLinkInstall(t *testing.T) {
	const testKey = "sk-monk-phase2validkey123456"
	const mineID = "11111111-2222-3333-4444-555555555555"
	const oneTimeCode = "AbCdEf0123456789_-xy"

	paidTgz := makeTestTarGz(t, []testTarEntry{
		{name: "pro-audit/SKILL.md", body: "---\nname: pro-audit\n---\n# Pro Audit\n", mode: 0o644},
	})
	mineTgz := makeTestTarGz(t, []testTarEntry{
		{name: "my-guide/SKILL.md", body: "---\nname: my-guide\n---\n# My Guide\n", mode: 0o644},
		{name: "my-guide/references/01.md", body: "Ref body\n", mode: 0o644},
	})
	bundleTgz := makeTestTarGz(t, []testTarEntry{
		{name: "pro-audit/SKILL.md", body: "---\nname: pro-audit\n---\n# Pro Audit\n", mode: 0o644},
		{name: "my-guide/SKILL.md", body: "---\nname: my-guide\n---\n# My Guide\n", mode: 0o644},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authOK := r.Header.Get("Authorization") == "Bearer "+testKey
		switch r.URL.Path {
		case "/me/api/skill/access":
			if !authOK {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Monk API Key 无效或已停用"})
				return
			}
			_ = json.NewEncoder(w).Encode(monkSkillAccessResp{
				Success: true, OK: true, Via: "sub", Owned: []string{"pro-audit"}, Email: "user@example.com",
			})
		case "/me/api/skill/mine":
			if !authOK {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(monkSkillMineResp{
				Success: true, Used: 1, Limit: 30,
				Items: []monkSkillMineItem{{ID: mineID, Slug: "my-guide", Title: "我的规范", Status: "private", Files: 2, UpdatedAt: 700}},
			})
		case "/me/api/skill/mine/get":
			if !authOK || r.URL.Query().Get("id") != mineID {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(monkSkillMineGetResp{
				Success: true,
				Item:    monkSkillMineItem{ID: mineID, Slug: "my-guide", Title: "我的规范"},
				SkillMD: "# My Guide Full",
				Files:   []monkSkillPreviewFile{{Path: "SKILL.md", Size: 15}},
			})
		case "/me/api/skill/file":
			if !authOK {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(monkSkillFileResp{Success: true, Path: "SKILL.md", Text: "# Pro Audit Full"})
		case "/me/api/skill/pack.tgz":
			q := r.URL.Query()
			if q.Get("c") == oneTimeCode {
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = w.Write(bundleTgz)
				return
			}
			if q.Get("m") == mineID {
				if !authOK {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = w.Write(mineTgz)
				return
			}
			if q.Get("s") == "pro-audit" {
				if !authOK {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = w.Write(paidTgz)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origBase := monkSkillBaseURL
	origHTTP := monkSkillHTTP
	monkSkillBaseURL = srv.URL
	monkSkillHTTP = srv.Client()
	t.Cleanup(func() {
		monkSkillBaseURL = origBase
		monkSkillHTTP = origHTTP
	})

	ctx := context.Background()
	acc, err := monkSkillFetchAccess(ctx, testKey)
	if err != nil || !acc.OK || len(acc.Owned) != 1 {
		t.Fatalf("fetch access = %+v, err=%v", acc, err)
	}
	if _, err := monkSkillFetchAccess(ctx, "sk-monk-wrongkey00000000"); err == nil {
		t.Fatal("expected error for invalid API key")
	}

	mine, err := monkSkillFetchMine(ctx, testKey)
	if err != nil || len(mine.Items) != 1 || mine.Items[0].Slug != "my-guide" {
		t.Fatalf("fetch mine = %+v, err=%v", mine, err)
	}
	minePv, err := monkSkillFetchMineDetail(ctx, mineID, testKey)
	if err != nil || minePv.Preview != "# My Guide Full" {
		t.Fatalf("mine detail = %+v, err=%v", minePv, err)
	}
	fullMD, err := monkSkillFetchFullFile(ctx, "pro-audit", testKey)
	if err != nil || fullMD != "# Pro Audit Full" {
		t.Fatalf("full file = %q, err=%v", fullMD, err)
	}

	dir := t.TempDir()
	// Paid skill installs cleanly with Bearer key
	paidItem := monkSkillItem{Slug: "pro-audit", Title: "深度审计", PriceCny: 9.9, UpdatedAt: 500}
	if err := monkSkillDownloadAndInstallWithKey(ctx, dir, paidItem, testKey); err != nil {
		t.Fatalf("install paid skill with key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pro-audit", "SKILL.md")); err != nil {
		t.Fatalf("pro-audit SKILL.md missing: %v", err)
	}

	// /mine skill installs cleanly with Bearer key
	if err := monkSkillDownloadAndInstallMine(ctx, dir, mine.Items[0], testKey); err != nil {
		t.Fatalf("install mine skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "my-guide", "references", "01.md")); err != nil {
		t.Fatalf("my-guide reference missing: %v", err)
	}

	// Deep link with one-time install code installs multi-skill bundle without requiring API key
	dlDir := t.TempDir()
	dlReq := &monkSkillDeepLinkReq{Code: oneTimeCode}
	gotSlugs, err := monkSkillDownloadAndInstallDeepLink(ctx, dlDir, dlReq, "", nil)
	if err != nil {
		t.Fatalf("deep link install: %v", err)
	}
	if len(gotSlugs) != 2 {
		t.Fatalf("expected 2 installed skills from bundle, got %v", gotSlugs)
	}
	for _, s := range []string{"pro-audit", "my-guide"} {
		if _, err := os.Stat(filepath.Join(dlDir, s, "SKILL.md")); err != nil {
			t.Fatalf("bundle skill %q missing: %v", s, err)
		}
	}
}

func TestMonkSkillPhase2UIRendersUnlockedMineAndDeepLinkCard(t *testing.T) {
	a, _ := liveApp()
	st := pageState[skState](&a.sw, "skills")
	st.asked = true
	st.loaded = true
	st.path = t.TempDir()
	st.marketTab = true
	st.market = monkSkillMarketState{
		asked:        true,
		loaded:       true,
		fetchedAt:    time.Now(),
		accessLoaded: true,
		hasSub:       true,
		skills: []monkSkillItem{
			{Slug: "pro-audit", Title: "深度安全审计", Summary: "付费审计包", Category: "dev", PriceCny: 19},
		},
		mine: []monkSkillMineItem{
			{ID: "11111111-2222-3333-4444-555555555555", Slug: "my-guide", Title: "团队规范", Summary: "内部手册", Status: "private", Files: 3},
		},
		pendingLink: &monkSkillDeepLinkReq{Slugs: []string{"pro-audit"}},
		limit:       monkSkillPageSize,
	}

	tt := ui.NewTester(func(c *ui.Context) {
		a.settingsSkills(c, paletteDark)
	}, 960, 760)
	tt.Frame()

	if !tt.HasText("tempoo://skill/install") {
		t.Fatal("expected deep link confirmation card to render")
	}
	if !tt.HasText("深度安全审计") {
		t.Fatal("expected paid skill card to render")
	}

	// Switch to My Skills filter
	st.market.category = "_mine"
	tt.Frame()
	if !tt.HasText("团队规范") {
		t.Fatal("expected custom /mine skill card to render under _mine filter")
	}
}
