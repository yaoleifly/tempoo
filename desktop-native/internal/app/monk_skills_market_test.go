package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
