package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Monk Skill marketplace integration (Phase 1): embeds https://monk.party/skill/
// directly inside Settings -> Skills so users can browse, search, preview,
// install, update, and uninstall curated skills into Tempoo's personal skills
// directory with automatic server refresh.

const (
	monkSkillMetaFile       = ".monk-skill.json"
	monkSkillCatalogTTL     = 5 * time.Minute
	monkSkillMaxArchiveByte = 20 << 20 // 20 MB safety ceiling per skill archive
	monkSkillMaxFileByte    = 8 << 20  // 8 MB safety ceiling per file
	monkSkillMaxFiles       = 256
	monkSkillPageSize       = 30
)

var (
	monkSkillBaseURL = "https://monk.party"
	monkSkillHTTP    = &http.Client{Timeout: 15 * time.Second}
	monkSkillSlugRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

type monkSkillCategory struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type monkSkillItem struct {
	Slug             string   `json:"slug"`
	Name             string   `json:"name"`
	Title            string   `json:"title"`
	Summary          string   `json:"summary"`
	DescriptionEn    string   `json:"descriptionEn"`
	Category         string   `json:"category"`
	Tags             []string `json:"tags"`
	Author           string   `json:"author"`
	License          string   `json:"license"`
	Files            int      `json:"files"`
	Bytes            int      `json:"bytes"`
	Scripts          int      `json:"scripts"`
	Featured         int      `json:"featured"`
	Installs         int      `json:"installs"`
	PriceCny         float64  `json:"priceCny"`
	AddedAt          int64    `json:"addedAt"`
	UpdatedAt        int64    `json:"updatedAt"`
	ContentUpdatedAt *int64   `json:"contentUpdatedAt"`
}

func (it monkSkillItem) versionStamp() int64 {
	if it.ContentUpdatedAt != nil && *it.ContentUpdatedAt > 0 {
		return *it.ContentUpdatedAt
	}
	return it.UpdatedAt
}

type monkSkillCatalogResp struct {
	Success    bool                `json:"success"`
	UpdatedAt  int64               `json:"updatedAt"`
	Total      int                 `json:"total"`
	Categories []monkSkillCategory `json:"categories"`
	Skills     []monkSkillItem     `json:"skills"`
}

type monkSkillPreviewFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type monkSkillPreviewResp struct {
	Success   bool                   `json:"success"`
	Slug      string                 `json:"slug"`
	Preview   string                 `json:"preview"`
	MoreLines int                    `json:"moreLines"`
	Files     []monkSkillPreviewFile `json:"files"`
	Error     string                 `json:"error,omitempty"`
}

type monkSkillInstalledMeta struct {
	Slug        string `json:"slug"`
	UpdatedAt   int64  `json:"updatedAt"`
	InstalledAt int64  `json:"installedAt"`
	Source      string `json:"source"`
}

type monkSkillMarketState struct {
	asked          bool
	loading        bool
	loaded         bool
	fetchedAt      time.Time
	err            string
	categories     []monkSkillCategory
	skills         []monkSkillItem
	query          string
	category       string // "", "_featured", or category id
	limit          int
	expanded       string
	previews       map[string]*monkSkillPreviewResp
	previewLoading string
	busySlug       string
	statusMsg      string
	statusErr      bool
	installedMeta  map[string]monkSkillInstalledMeta
	metaScannedDir string
	metaScannedAt  time.Time
}

func monkSkillIsZH() bool {
	return strings.HasPrefix(strings.ToLower(i18n.Language()), "zh")
}

func monkSkillText(zh, en string) string {
	if monkSkillIsZH() {
		return zh
	}
	return en
}

// monkSkillFetchCatalog retrieves the public Monk Skill catalog JSON.
func monkSkillFetchCatalog(ctx context.Context) (*monkSkillCatalogResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(monkSkillBaseURL, "/")+"/me/api/skill/catalog", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Monk-Agent", "tempoo")
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog HTTP %d", resp.StatusCode)
	}
	var out monkSkillCatalogResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if !out.Success && len(out.Skills) == 0 {
		return nil, errors.New("empty catalog response")
	}
	sort.SliceStable(out.Skills, func(i, j int) bool {
		a, b := out.Skills[i], out.Skills[j]
		if a.Featured != b.Featured {
			return a.Featured > b.Featured
		}
		if a.Installs != b.Installs {
			return a.Installs > b.Installs
		}
		return a.Slug < b.Slug
	})
	return &out, nil
}

// monkSkillFetchPreview retrieves the first 24 lines of SKILL.md and file list.
func monkSkillFetchPreview(ctx context.Context, slug string) (*monkSkillPreviewResp, error) {
	if !monkSkillSlugRe.MatchString(slug) {
		return nil, fmt.Errorf("invalid skill slug: %q", slug)
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/preview?s=" + url.QueryEscape(slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Monk-Agent", "tempoo")
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out monkSkillPreviewResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, fmt.Errorf("preview HTTP %d", resp.StatusCode)
	}
	return &out, nil
}

// monkSkillDownloadAndInstall downloads pack.tgz for slug, validates every tar
// path against ZipSlip traversal, extracts atomically into personalDir/<slug>,
// and writes .monk-skill.json for update tracking.
func monkSkillDownloadAndInstall(ctx context.Context, personalDir string, item monkSkillItem) error {
	if !monkSkillSlugRe.MatchString(item.Slug) {
		return fmt.Errorf("invalid skill slug: %q", item.Slug)
	}
	if personalDir == "" {
		return errors.New("personal skills directory is unavailable")
	}
	if item.PriceCny > 0 {
		return errors.New(monkSkillText("该技能为付费技能，请前往 monk.party/skill 登录或使用订阅获取", "Paid skill: get it on monk.party/skill"))
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/pack.tgz?s=" + url.QueryEscape(item.Slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Monk-Agent", "tempoo")
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
		if errBody.Error != "" {
			return errors.New(errBody.Error)
		}
		return fmt.Errorf("download HTTP %d", resp.StatusCode)
	}
	return monkSkillExtractTarGz(io.LimitReader(resp.Body, monkSkillMaxArchiveByte+1), personalDir, item.Slug, item.versionStamp())
}

// monkSkillExtractTarGz safely extracts a Monk Skill tar.gz stream (entries
// rooted under "<slug>/...") into personalDir/<slug> using atomic directory
// swap so a partial or malicious archive never corrupts an existing install.
func monkSkillExtractTarGz(r io.Reader, personalDir, slug string, updatedAt int64) error {
	if !monkSkillSlugRe.MatchString(slug) {
		return fmt.Errorf("invalid skill slug: %q", slug)
	}
	if err := os.MkdirAll(personalDir, 0o755); err != nil {
		return err
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()

	stageDir, err := os.MkdirTemp(personalDir, "."+slug+".install-*")
	if err != nil {
		return err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	tr := tar.NewReader(gz)
	prefix := slug + "/"
	fileCount := 0
	var totalBytes int64
	hasSkillMD := false

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("corrupt tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
			return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
		cleanName := path.Clean(strings.TrimPrefix(strings.ReplaceAll(hdr.Name, "\\", "/"), "./"))
		if cleanName == "." || cleanName == slug {
			continue
		}
		if strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "..") || !strings.HasPrefix(cleanName, prefix) {
			return fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		rel := strings.TrimPrefix(cleanName, prefix)
		if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") || strings.Contains(rel, "/../") {
			return fmt.Errorf("unsafe relative archive path %q", hdr.Name)
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(rel))
		relCheck, rerr := filepath.Rel(stageDir, dst)
		if rerr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return fmt.Errorf("archive path escapes target dir: %q", hdr.Name)
		}

		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			continue
		}

		fileCount++
		if fileCount > monkSkillMaxFiles {
			return fmt.Errorf("archive exceeds %d file limit", monkSkillMaxFiles)
		}
		if hdr.Size < 0 || hdr.Size > monkSkillMaxFileByte {
			return fmt.Errorf("archive file %q exceeds size limit", rel)
		}
		totalBytes += hdr.Size
		if totalBytes > monkSkillMaxArchiveByte {
			return errors.New("archive exceeds total size limit")
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if hdr.Mode&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(f, io.LimitReader(tr, monkSkillMaxFileByte+1))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n > monkSkillMaxFileByte {
			return fmt.Errorf("archive file %q exceeds size limit", rel)
		}
		if rel == "SKILL.md" {
			hasSkillMD = true
		}
	}

	if !hasSkillMD {
		return errors.New("archive missing SKILL.md")
	}

	metaBytes, err := json.MarshalIndent(monkSkillInstalledMeta{
		Slug:        slug,
		UpdatedAt:   updatedAt,
		InstalledAt: time.Now().UnixMilli(),
		Source:      "monk.party/skill",
	}, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(stageDir, monkSkillMetaFile), metaBytes, 0o644)
	}

	targetDir := filepath.Join(personalDir, slug)
	var backupDir string
	if _, statErr := os.Stat(targetDir); statErr == nil {
		backupDir = filepath.Join(personalDir, fmt.Sprintf(".%s.backup-%d", slug, time.Now().UnixNano()))
		if err := os.Rename(targetDir, backupDir); err != nil {
			return err
		}
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		return err
	}
	cleanupStage = false
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

// monkSkillScanInstalledMeta scans personalDir/*/.monk-skill.json to detect
// installed versions and available updates.
func monkSkillScanInstalledMeta(personalDir string) map[string]monkSkillInstalledMeta {
	out := map[string]monkSkillInstalledMeta{}
	if personalDir == "" {
		return out
	}
	entries, err := os.ReadDir(personalDir)
	if err != nil {
		return out
	}
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		slug := ent.Name()
		skillDir := filepath.Join(personalDir, slug)
		if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
			continue
		}
		var m monkSkillInstalledMeta
		if raw, err := os.ReadFile(filepath.Join(skillDir, monkSkillMetaFile)); err == nil {
			_ = json.Unmarshal(raw, &m)
		}
		if m.Slug == "" {
			m.Slug = slug
		}
		out[slug] = m
	}
	return out
}

func monkSkillMatch(it monkSkillItem, q string) bool {
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(it.Slug), q) ||
		strings.Contains(strings.ToLower(it.Title), q) ||
		strings.Contains(strings.ToLower(it.Summary), q) ||
		strings.Contains(strings.ToLower(it.DescriptionEn), q) ||
		strings.Contains(strings.ToLower(it.Author), q) {
		return true
	}
	for _, tag := range it.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

// monkSkillInstallState classifies an item against local personal skills and
// external skill folders: "none", "installed", "update", or "external".
func monkSkillInstallState(st *skState, mk *monkSkillMarketState, it monkSkillItem) (status string, personalSkill *api.SKSkill) {
	for i := range st.skills {
		sk := &st.skills[i]
		base := filepath.Base(sk.Path)
		if sk.Source == "personal" && (base == it.Slug || sk.Name == it.Slug || sk.Name == it.Name) {
			personalSkill = sk
			break
		}
	}
	if meta, ok := mk.installedMeta[it.Slug]; ok {
		if meta.UpdatedAt > 0 && it.versionStamp() > meta.UpdatedAt {
			return "update", personalSkill
		}
		return "installed", personalSkill
	}
	if personalSkill != nil {
		return "installed", personalSkill
	}
	for i := range st.skills {
		sk := &st.skills[i]
		if sk.Source != "personal" && (filepath.Base(sk.Path) == it.Slug || sk.Name == it.Slug) {
			return "external", nil
		}
	}
	return "none", nil
}

func (a *App) monkSkillLoadCatalog(mk *monkSkillMarketState, force bool) {
	if mk.loading {
		return
	}
	if !force && mk.loaded && time.Since(mk.fetchedAt) < monkSkillCatalogTTL {
		return
	}
	mk.loading = true
	mk.err = ""
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		cat, err := monkSkillFetchCatalog(ctx)
		a.update(func() {
			mk.loading = false
			if err != nil {
				mk.err = err.Error()
				return
			}
			mk.loaded = true
			mk.fetchedAt = time.Now()
			mk.categories = cat.Categories
			mk.skills = cat.Skills
			if mk.limit <= 0 {
				mk.limit = monkSkillPageSize
			}
		})
	}()
}

func (a *App) monkSkillLoadPreview(mk *monkSkillMarketState, slug string) {
	if mk.previews == nil {
		mk.previews = map[string]*monkSkillPreviewResp{}
	}
	if _, ok := mk.previews[slug]; ok {
		return
	}
	mk.previewLoading = slug
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		pv, err := monkSkillFetchPreview(ctx, slug)
		a.update(func() {
			if mk.previewLoading == slug {
				mk.previewLoading = ""
			}
			if err != nil {
				mk.previews[slug] = &monkSkillPreviewResp{Slug: slug, Preview: "(" + err.Error() + ")"}
				return
			}
			mk.previews[slug] = pv
		})
	}()
}

func (a *App) monkSkillInstall(st *skState, mk *monkSkillMarketState, it monkSkillItem) {
	if mk.busySlug != "" {
		return
	}
	mk.busySlug = it.Slug
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := st.path
	if personalDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			personalDir = filepath.Join(home, ".config", "alma", "skills")
		}
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		err := monkSkillDownloadAndInstall(ctx, personalDir, it)
		var refreshed []api.SKSkill
		var refreshErr error
		if err == nil && client != nil {
			refreshed, refreshErr = client.SKRefresh(ctx)
		}
		meta := monkSkillScanInstalledMeta(personalDir)
		a.update(func() {
			mk.busySlug = ""
			mk.installedMeta = meta
			mk.metaScannedDir = personalDir
			mk.metaScannedAt = time.Now()
			if err != nil {
				mk.statusErr = true
				mk.statusMsg = fmt.Sprintf(monkSkillText("安装「%s」失败：%v", "Failed to install %s: %v"), it.Slug, err)
				a.showError(mk.statusMsg)
				return
			}
			if refreshErr == nil && refreshed != nil {
				st.skills = refreshed
			}
			mk.statusErr = false
			mk.statusMsg = fmt.Sprintf(monkSkillText("已安装「%s」并自动生效", "Installed %s and refreshed skills"), it.Title)
		})
	}()
}

func (a *App) monkSkillUninstall(st *skState, mk *monkSkillMarketState, it monkSkillItem, personalSkill *api.SKSkill) {
	if mk.busySlug != "" {
		return
	}
	mk.busySlug = it.Slug
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := st.path
	if personalDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			personalDir = filepath.Join(home, ".config", "alma", "skills")
		}
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		var err error
		if personalSkill != nil && client != nil {
			err = client.SKDelete(ctx, personalSkill.ID)
		} else if personalDir != "" && monkSkillSlugRe.MatchString(it.Slug) {
			err = os.RemoveAll(filepath.Join(personalDir, it.Slug))
		}
		var refreshed []api.SKSkill
		if err == nil && client != nil {
			refreshed, _ = client.SKRefresh(ctx)
		}
		meta := monkSkillScanInstalledMeta(personalDir)
		a.update(func() {
			mk.busySlug = ""
			mk.installedMeta = meta
			mk.metaScannedDir = personalDir
			mk.metaScannedAt = time.Now()
			if err != nil {
				mk.statusErr = true
				mk.statusMsg = fmt.Sprintf(monkSkillText("卸载「%s」失败：%v", "Failed to uninstall %s: %v"), it.Slug, err)
				a.showError(mk.statusMsg)
				return
			}
			if refreshed != nil {
				st.skills = refreshed
			}
			mk.statusErr = false
			mk.statusMsg = fmt.Sprintf(monkSkillText("已卸载「%s」", "Uninstalled %s"), it.Title)
		})
	}()
}

// skRenderModeTabs renders the top Installed | Monk Skill Market segmented tabs.
func (a *App) skRenderModeTabs(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState) {
	installedLabel := fmt.Sprintf(monkSkillText("已安装 (%d)", "Installed (%d)"), len(st.skills))
	marketLabel := monkSkillText("Monk 技能市场", "Monk Skill Market")
	if mk.loaded && len(mk.skills) > 0 {
		marketLabel = fmt.Sprintf(monkSkillText("Monk 技能市场 (%d)", "Monk Skill Market (%d)"), len(mk.skills))
	}
	sgTabs(c, p).Gap(sgStep4).Children(func() {
		tabBtn := func(key, label string, active bool) bool {
			b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 10).Radius(sgTabsRadius - 2).AlignItems(ui.Center).Label(label)
			if active {
				b.Background(p.Background).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08))
			} else if b.Hovered() {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			fg := p.MutedForeground
			weight := 500
			if active {
				fg = p.Foreground
				weight = 600
			}
			b.Children(func() {
				g4Text(c, label, textXs, 13, weight, fg)
			})
			return b.Clicked()
		}
		if tabBtn("sk-tab-installed", installedLabel, !st.marketTab) {
			st.marketTab = false
		}
		if tabBtn("sk-tab-market", marketLabel, st.marketTab) {
			st.marketTab = true
			if !mk.asked {
				mk.asked = true
				a.monkSkillLoadCatalog(mk, false)
			}
		}
	})
}

// skMarketView renders the embedded Monk Skill catalog inside Settings -> Skills.
func (a *App) skMarketView(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState) {
	if !mk.asked {
		mk.asked = true
		a.monkSkillLoadCatalog(mk, false)
	}
	if st.path != "" && (mk.metaScannedDir != st.path || time.Since(mk.metaScannedAt) > 10*time.Second) {
		mk.installedMeta = monkSkillScanInstalledMeta(st.path)
		mk.metaScannedDir = st.path
		mk.metaScannedAt = time.Now()
	}

	if c.Shortcut(0, ui.KeySlash) || c.Shortcut(ui.Cmd, ui.KeyF) {
		st.focus = 1
	}

	// Summary toolbar
	sgToolbar(c, func() {
		summary := monkSkillText("连接 monk.party/skill 精选技能库，一键安装至本地个人技能目录。", "Browse curated skills from monk.party/skill and install directly into Tempoo.")
		if mk.loaded {
			installedN, updatesN := 0, 0
			for _, it := range mk.skills {
				status, _ := monkSkillInstallState(st, mk, it)
				switch status {
				case "installed":
					installedN++
				case "update":
					installedN++
					updatesN++
				}
			}
			if updatesN > 0 {
				summary = fmt.Sprintf(monkSkillText("共 %d 个技能 · 已安装 %d 个 · %d 个可更新", "%d skills · %d installed · %d updates"), len(mk.skills), installedN, updatesN)
			} else {
				summary = fmt.Sprintf(monkSkillText("共 %d 个技能 · 已安装 %d 个", "%d skills · %d installed"), len(mk.skills), installedN)
			}
		}
		g4Sm(c, summary, p.MutedForeground).Grow(1).Shrink(1).MinWidth(0)
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
			if g4Btn(c.Key("mk-sk-refresh"), p, g4B{
				v: g4Outline, sm: true, icon: siSKRefreshCw, gap: 8.125, spin: mk.loading,
				label:    monkSkillText("刷新目录", "Refresh"),
				disabled: mk.loading,
			}).Clicked() {
				a.monkSkillLoadCatalog(mk, true)
			}
			if g4Btn(c.Key("mk-sk-web"), p, g4B{
				v: g4Outline, sm: true, icon: siSKStore, gap: 8.125,
				label: monkSkillText("monk.party/skill ↗", "monk.party/skill ↗"),
			}).Clicked() {
				openExternal(strings.TrimRight(monkSkillBaseURL, "/") + "/skill/")
			}
		})
	})

	if mk.statusMsg != "" {
		border := p.Border
		bg := p.Muted.Alpha(0.45)
		fg := p.Foreground
		if mk.statusErr {
			border = p.Destructive.Alpha(0.45)
			bg = p.Destructive.Alpha(0.1)
			fg = p.Destructive
		}
		sgNote(c, border, bg).Children(func() {
			g4Xs(c, mk.statusMsg, fg).Grow(1).Shrink(1).MinWidth(0)
		})
	}

	if mk.loading && !mk.loaded {
		sgSpinner(c, p, 26)
		return
	}
	if mk.err != "" && !mk.loaded {
		sgNote(c, p.Destructive.Alpha(0.45), p.Destructive.Alpha(0.1)).Children(func() {
			g4Xs(c, fmt.Sprintf(monkSkillText("拉取 Monk 技能目录失败：%s", "Failed to load Monk Skill catalog: %s"), mk.err), p.Destructive).Grow(1).Shrink(1).MinWidth(0)
			if g4Btn(c.Key("mk-sk-retry"), p, g4B{v: g4Outline, sm: true, label: monkSkillText("重试", "Retry")}).Clicked() {
				a.monkSkillLoadCatalog(mk, true)
			}
		})
		return
	}

	// Search input
	q := strings.ToLower(strings.TrimSpace(mk.query))
	catName := map[string]string{}
	for _, cat := range mk.categories {
		catName[cat.ID] = cat.Name
	}

	filtered := make([]monkSkillItem, 0, len(mk.skills))
	featuredCount := 0
	for _, it := range mk.skills {
		if it.Featured > 0 {
			featuredCount++
		}
		if mk.category == "_featured" && it.Featured <= 0 {
			continue
		}
		if mk.category != "" && mk.category != "_featured" && it.Category != mk.category {
			continue
		}
		if !monkSkillMatch(it, q) {
			continue
		}
		filtered = append(filtered, it)
	}

	sgBlock(c, func() {
		g4Input(c.Key("mk-sk-search"), p, &mk.query, monkSkillText("搜索技能名称、用途、标签或作者…", "Search Monk skills by name, summary, tag, or author…")).
			Padding(sgInputPadY, sgInputPadX, sgInputPadY, sgInputIconPad).FocusBind(&st.focus, 1)
		ui.Icon(c, siSKSearch).Size(14, 14).TextColor(p.MutedForeground).Absolute().Left(sgInputPadX).Top((swControlH - 14) / 2)
		if mk.query != "" {
			g4Xs(c, fmt.Sprintf("%d/%d", len(filtered), len(mk.skills)), p.MutedForeground).Absolute().Right(sgInputPadX).Top((swControlH - 13) / 2)
		}
	})

	// Category filter chips
	sgToolbar(c, func() {
		if plChip(c.Key("mk-cat-all"), p, fmt.Sprintf(monkSkillText("全部 %d", "All %d"), len(mk.skills)), mk.category == "") {
			mk.category = ""
			mk.limit = monkSkillPageSize
		}
		if featuredCount > 0 && plChip(c.Key("mk-cat-featured"), p, fmt.Sprintf(monkSkillText("精选 %d", "Featured %d"), featuredCount), mk.category == "_featured") {
			mk.category = "_featured"
			mk.limit = monkSkillPageSize
		}
		for _, cat := range mk.categories {
			if cat.Count <= 0 {
				continue
			}
			lbl := cat.Name + " " + strconv.Itoa(cat.Count)
			if plChip(c.Key("mk-cat-"+cat.ID), p, lbl, mk.category == cat.ID) {
				mk.category = cat.ID
				mk.limit = monkSkillPageSize
			}
		}
	}).Wrap().Gap(sgChipGap).Shrink(0)

	if len(filtered) == 0 {
		sgEmpty(c, func() {
			sgEmptyIcon(c, p, siSKSearch, 32)
			g4Sm(c, monkSkillText("没有匹配的 Monk 技能", "No matching Monk skills"), p.MutedForeground)
		})
		return
	}

	if mk.limit <= 0 {
		mk.limit = monkSkillPageSize
	}
	shownN := min(len(filtered), mk.limit)
	sgBlock(c, func() {
		ui.Column(c).Gap(sgListGap).Children(func() {
			for i := 0; i < shownN; i++ {
				it := filtered[i]
				a.skMarketCard(c.Key("mk-sk-"+it.Slug), p, st, mk, it, catName[it.Category])
			}
			if shownN < len(filtered) {
				ui.Row(c).Justify(ui.Center).Padding(sgFieldY, 0).Children(func() {
					remain := len(filtered) - shownN
					if g4Btn(c.Key("mk-sk-more"), p, g4B{
						v:     g4Outline,
						sm:    true,
						label: fmt.Sprintf(monkSkillText("加载更多（还有 %d 个）", "Load more (%d remaining)"), remain),
					}).Clicked() {
						mk.limit += monkSkillPageSize
					}
				})
			}
		})
	})
}

func (a *App) skMarketCard(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState, it monkSkillItem, catLabel string) {
	status, personalSkill := monkSkillInstallState(st, mk, it)
	open := mk.expanded == it.Slug
	busy := mk.busySlug == it.Slug
	anyBusy := mk.busySlug != ""

	sCard(c, p, func() {
		sgCardHead(c, func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Wrap().Children(func() {
				title := it.Title
				if title == "" {
					title = it.Slug
				}
				g4Text(c, title, textSm, 16.25, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				g4Badge(c, p, g4BadgeOutline, it.Slug, nil)
				if it.Featured > 0 {
					g4Badge(c, p, g4BadgeDefault, monkSkillText("精选", "Featured"), nil)
				}
				if catLabel != "" {
					g4Badge(c, p, g4BadgeSecondary, catLabel, nil)
				}
				if it.PriceCny > 0 {
					g4Badge(c, p, g4BadgeSecondary, fmt.Sprintf("¥%.0f · Pro", it.PriceCny), nil)
				}
			})
			desc := it.Summary
			if !monkSkillIsZH() && it.DescriptionEn != "" {
				desc = it.DescriptionEn
			}
			if desc == "" {
				desc = it.DescriptionEn
			}
			g4Xs(c, desc, p.MutedForeground).MaxLines(2).Ellipsis("…")
		}, func() {
			switch {
			case it.PriceCny > 0:
				if g4Btn(c.Key("mk-paid"), p, g4B{
					v: g4Outline, sm: true,
					label: monkSkillText("网页获取 ↗", "Get on Web ↗"),
				}).Clicked() {
					openExternal(strings.TrimRight(monkSkillBaseURL, "/") + "/skill/?s=" + url.QueryEscape(it.Slug))
				}
			case status == "update":
				if g4Btn(c.Key("mk-upd"), p, g4B{
					v: g4Primary, sm: true, spin: busy, icon: skBusyIcon(busy),
					label:    monkSkillText("更新", "Update"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillInstall(st, mk, it)
				}
				if g4Btn(c.Key("mk-del"), p, g4B{
					v: g4Outline, sm: true, icon: siSKTrash2, iconOnly: true,
					tip:      monkSkillText("卸载", "Uninstall"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillUninstall(st, mk, it, personalSkill)
				}
			case status == "installed":
				g4Badge(c, p, g4BadgeSecondary, monkSkillText("已安装", "Installed"), nil)
				if g4Btn(c.Key("mk-del"), p, g4B{
					v: g4Outline, sm: true, icon: siSKTrash2, iconOnly: true,
					tip:      monkSkillText("卸载", "Uninstall"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillUninstall(st, mk, it, personalSkill)
				}
			case status == "external":
				g4Badge(c, p, g4BadgeOutline, monkSkillText("外部已装", "External"), nil)
				if g4Btn(c.Key("mk-inst"), p, g4B{
					v: g4Outline, sm: true, spin: busy, icon: skBusyIcon(busy),
					label:    monkSkillText("装到个人", "Install"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillInstall(st, mk, it)
				}
			default:
				if g4Btn(c.Key("mk-inst"), p, g4B{
					v: g4Primary, sm: true, spin: busy, icon: skBusyIcon(busy),
					label:    monkSkillText("安装", "Install"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillInstall(st, mk, it)
				}
			}
		})

		ui.Column(c).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgInlineX).Children(func() {
				b := ui.ButtonBase(c.Key("mk-preview")).Height(sgTinyBtn).Padding(0, sgTinyPad).Radius(sgCodeRadius).AlignItems(ui.Center).
					Label(monkSkillText("预览 SKILL.md", "Preview SKILL.md")).Shrink(0)
				if b.Hovered() {
					b.Background(rowHover(p))
				}
				b.Transition(colorFade(hoverDuration))
				rot := float32(0)
				if open {
					rot = 180
				}
				rot = fadeValue(b, skChevKey{}, rot, hoverDuration)
				b.Children(func() {
					ui.Icon(c, siSKChevronDown).Size(13, 13).TextColor(p.MutedForeground).Rotate(rot).Margin(0, sgTinyPad, 0, 0)
					g4Text(c, monkSkillText("预览 SKILL.md", "Preview SKILL.md"), textXs, 13, 500, p.MutedForeground)
				})
				if b.Clicked() {
					if open {
						mk.expanded = ""
					} else {
						mk.expanded = it.Slug
						a.monkSkillLoadPreview(mk, it.Slug)
					}
				}

				metaParts := make([]string, 0, 4)
				if it.Author != "" {
					metaParts = append(metaParts, it.Author)
				}
				if it.License != "" {
					metaParts = append(metaParts, it.License)
				}
				if it.Files > 0 {
					metaParts = append(metaParts, fmt.Sprintf(monkSkillText("%d 文件", "%d files"), it.Files))
				}
				if it.Installs > 0 {
					metaParts = append(metaParts, fmt.Sprintf(monkSkillText("%d 次安装", "%d installs"), it.Installs))
				}
				g4Xs(c, strings.Join(metaParts, " · "), p.MutedForeground).MaxLines(1).Ellipsis("…")
			})

			if open {
				box := ui.Box(c).Margin(sgFieldY, 0, 0, 0).Radius(sgNestRadius).Background(p.Muted.Alpha(0.5)).MaxHeight(220).Clip()
				box.Children(func() {
					ui.Scroll(c.Key("mk-pv-scroll")).MaxHeight(220).Children(func() {
						ui.Column(c).Padding(sgNestPad).Gap(sgFieldY).Children(func() {
							if mk.previewLoading == it.Slug {
								ic := ui.Icon(c, siLoaderCircle).Size(13, 13).TextColor(p.MutedForeground)
								g4Spin(ic, ic)
								return
							}
							pv := mk.previews[it.Slug]
							if pv == nil {
								return
							}
							if len(pv.Files) > 0 {
								names := make([]string, 0, len(pv.Files))
								for _, f := range pv.Files {
									names = append(names, f.Path)
								}
								g4Xs(c, monkSkillText("包含文件：", "Files: ")+strings.Join(names, ", "), p.MutedForeground)
							}
							g4Xs(c, pv.Preview, p.Foreground).Font(theme.FontMono)
							if pv.MoreLines > 0 {
								g4Xs(c, fmt.Sprintf(monkSkillText("… 还有 %d 行（安装后可看完整内容）", "… %d more lines (install to read full SKILL.md)"), pv.MoreLines), p.MutedForeground)
							}
						})
					})
				})
			}
		})
	})
}

func skBusyIcon(busy bool) *ui.SVG {
	if busy {
		return siLoaderCircle
	}
	return nil
}
