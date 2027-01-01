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

// Monk Skill marketplace integration (Phase 1 & 2): embeds
// https://monk.party/skill/ directly inside Settings -> Skills so users can
// browse, search, preview, install, update, and uninstall curated skills,
// unlock paid & user-created (/mine) skills via Bearer sk-monk-* auth, and
// accept tempoo://skill/install deep links with in-app confirmation.

const (
	monkSkillMetaFile       = ".monk-skill.json"
	monkSkillCatalogTTL     = 5 * time.Minute
	monkSkillMaxArchiveByte = 20 << 20 // 20 MB safety ceiling per skill archive
	monkSkillMaxFileByte    = 8 << 20  // 8 MB safety ceiling per file
	monkSkillMaxFiles       = 256
	monkSkillMaxBundle      = 40
	monkSkillPageSize       = 30
)

var (
	monkSkillBaseURL = "https://monk.party"
	monkSkillHTTP    = &http.Client{Timeout: 15 * time.Second}
	monkSkillSlugRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	monkSkillCodeRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{20}$`)
	monkSkillUUIDRe  = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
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

type monkSkillFileResp struct {
	Success bool   `json:"success"`
	Path    string `json:"path"`
	Text    string `json:"text"`
	Error   string `json:"error,omitempty"`
}

type monkSkillAccessResp struct {
	Success bool     `json:"success"`
	OK      bool     `json:"ok"`
	Via     string   `json:"via"`
	Until   int64    `json:"until"`
	Owned   []string `json:"owned"`
	Email   string   `json:"email"`
	Error   string   `json:"error,omitempty"`
}

type monkSkillMineItem struct {
	ID         string `json:"id"`
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	Category   string `json:"category"`
	Status     string `json:"status"`
	Files      int    `json:"files"`
	Bytes      int    `json:"bytes"`
	SharedSlug string `json:"sharedSlug"`
	Note       string `json:"note"`
	UpdatedAt  int64  `json:"updatedAt"`
}

type monkSkillMineResp struct {
	Success bool                `json:"success"`
	Items   []monkSkillMineItem `json:"items"`
	Used    int                 `json:"used"`
	Limit   int                 `json:"limit"`
	Error   string              `json:"error,omitempty"`
}

type monkSkillMineGetResp struct {
	Success bool                   `json:"success"`
	Item    monkSkillMineItem      `json:"item"`
	SkillMD string                 `json:"skillMd"`
	Files   []monkSkillPreviewFile `json:"files"`
	Error   string                 `json:"error,omitempty"`
}

type monkSkillDeepLinkReq struct {
	Slugs []string
	Mine  []string
	Code  string
	Raw   string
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
	category       string // "", "_featured", "_mine", or category id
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

	// Phase 2: Bearer sk-monk-* account entitlements, /mine skills, & deep links
	accessLoaded bool
	hasSub       bool
	owned        map[string]bool
	accountEmail string
	authErr      string
	mine         []monkSkillMineItem
	minePreviews map[string]*monkSkillPreviewResp
	pendingLink  *monkSkillDeepLinkReq
	linkBusy     bool
}

func (mk *monkSkillMarketState) canUseCatalogSkill(it monkSkillItem) bool {
	if it.PriceCny <= 0 {
		return true
	}
	if mk.hasSub {
		return true
	}
	return mk.owned != nil && mk.owned[it.Slug]
}

func monkSkillApplyAuth(req *http.Request, apiKey string) {
	req.Header.Set("X-Monk-Agent", "tempoo")
	key := strings.TrimSpace(apiKey)
	if strings.HasPrefix(key, "sk-monk-") && len(key) >= 16 {
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Monk", "1")
	}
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

// monkSkillFetchAccess queries /me/api/skill/access with a Monk API key to
// discover subscription status and individually purchased paid skills.
func monkSkillFetchAccess(ctx context.Context, apiKey string) (*monkSkillAccessResp, error) {
	if !strings.HasPrefix(strings.TrimSpace(apiKey), "sk-monk-") {
		return nil, errors.New("missing Monk API key")
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/access"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out monkSkillAccessResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, fmt.Errorf("access HTTP %d", resp.StatusCode)
	}
	return &out, nil
}

// monkSkillFetchMine lists the user's own skills created via monk.party/skill/make.
func monkSkillFetchMine(ctx context.Context, apiKey string) (*monkSkillMineResp, error) {
	if !strings.HasPrefix(strings.TrimSpace(apiKey), "sk-monk-") {
		return nil, errors.New("missing Monk API key")
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/mine"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out monkSkillMineResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, fmt.Errorf("mine HTTP %d", resp.StatusCode)
	}
	return &out, nil
}

// monkSkillFetchMineDetail retrieves SKILL.md and file list for a /mine skill.
func monkSkillFetchMineDetail(ctx context.Context, id, apiKey string) (*monkSkillPreviewResp, error) {
	if !monkSkillUUIDRe.MatchString(id) {
		return nil, fmt.Errorf("invalid user skill id: %q", id)
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/mine/get?id=" + url.QueryEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out monkSkillMineGetResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, fmt.Errorf("mine/get HTTP %d", resp.StatusCode)
	}
	return &monkSkillPreviewResp{
		Success: true,
		Slug:    out.Item.Slug,
		Preview: out.SkillMD,
		Files:   out.Files,
	}, nil
}

// monkSkillFetchFullFile retrieves the full SKILL.md via /me/api/skill/file
// (authenticated with Bearer sk-monk-* for unlocked paid skills).
func monkSkillFetchFullFile(ctx context.Context, slug, apiKey string) (string, error) {
	if !monkSkillSlugRe.MatchString(slug) {
		return "", fmt.Errorf("invalid skill slug: %q", slug)
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/file?s=" + url.QueryEscape(slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out monkSkillFileResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		if out.Error != "" {
			return "", errors.New(out.Error)
		}
		return "", fmt.Errorf("file HTTP %d", resp.StatusCode)
	}
	return out.Text, nil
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
	return monkSkillDownloadAndInstallWithKey(ctx, personalDir, item, "")
}

// monkSkillDownloadAndInstallWithKey downloads pack.tgz for a catalog skill,
// attaching Authorization: Bearer sk-monk-* when provided to unlock paid skills.
func monkSkillDownloadAndInstallWithKey(ctx context.Context, personalDir string, item monkSkillItem, apiKey string) error {
	if !monkSkillSlugRe.MatchString(item.Slug) {
		return fmt.Errorf("invalid skill slug: %q", item.Slug)
	}
	if personalDir == "" {
		return errors.New("personal skills directory is unavailable")
	}
	apiKey = strings.TrimSpace(apiKey)
	if item.PriceCny > 0 && !strings.HasPrefix(apiKey, "sk-monk-") {
		return errors.New(monkSkillText("该技能为付费技能，请先连接 Monk 账号或前往 monk.party/skill 获取", "Paid skill: connect your Monk account or get it on monk.party/skill"))
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/pack.tgz?s=" + url.QueryEscape(item.Slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return monkSkillReadHTTPError(resp)
	}
	return monkSkillExtractTarGz(io.LimitReader(resp.Body, monkSkillMaxArchiveByte+1), personalDir, item.Slug, item.versionStamp())
}

// monkSkillDownloadAndInstallMine downloads a user's own /mine skill via
// /me/api/skill/pack.tgz?m=<id> with Bearer sk-monk-* authentication.
func monkSkillDownloadAndInstallMine(ctx context.Context, personalDir string, item monkSkillMineItem, apiKey string) error {
	if !monkSkillUUIDRe.MatchString(item.ID) {
		return fmt.Errorf("invalid user skill id: %q", item.ID)
	}
	if !monkSkillSlugRe.MatchString(item.Slug) {
		return fmt.Errorf("invalid skill slug: %q", item.Slug)
	}
	if personalDir == "" {
		return errors.New("personal skills directory is unavailable")
	}
	apiKey = strings.TrimSpace(apiKey)
	if !strings.HasPrefix(apiKey, "sk-monk-") {
		return errors.New(monkSkillText("需要已连接的 Monk API Key 才能安装自建技能", "A connected Monk API key is required to install your custom skills"))
	}
	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/pack.tgz?m=" + url.QueryEscape(item.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return monkSkillReadHTTPError(resp)
	}
	slugs, err := monkSkillExtractBundleTarGz(
		io.LimitReader(resp.Body, monkSkillMaxArchiveByte+1),
		personalDir,
		map[string]int64{item.Slug: item.UpdatedAt},
		"monk.party/skill/mine",
	)
	if err != nil {
		return err
	}
	for _, s := range slugs {
		if s == item.Slug {
			return nil
		}
	}
	return fmt.Errorf("archive missing expected skill %q", item.Slug)
}

// monkSkillParseDeepLink parses and strictly validates tempoo://skill/install?s=...&c=...&m=...
func monkSkillParseDeepLink(u *url.URL) (*monkSkillDeepLinkReq, error) {
	if u == nil {
		return nil, errors.New(monkSkillText("无效的技能安装链接", "Invalid skill install link"))
	}
	q := u.Query()
	req := &monkSkillDeepLinkReq{Raw: u.String()}

	if code := strings.TrimSpace(q.Get("c")); code != "" {
		if !monkSkillCodeRe.MatchString(code) {
			return nil, errors.New(monkSkillText("安装码格式无效，请回 monk.party/skill 重新点击安装", "Invalid install code — please retry from monk.party/skill"))
		}
		req.Code = code
		return req, nil
	}

	if rawS := strings.TrimSpace(q.Get("s")); rawS != "" {
		seen := map[string]bool{}
		for _, part := range strings.Split(rawS, ",") {
			slug := strings.ToLower(strings.TrimSpace(part))
			if slug == "" {
				continue
			}
			if !monkSkillSlugRe.MatchString(slug) {
				return nil, fmt.Errorf(monkSkillText("无效的技能标识：%q", "Invalid skill slug: %q"), slug)
			}
			if !seen[slug] {
				seen[slug] = true
				req.Slugs = append(req.Slugs, slug)
			}
		}
		if len(req.Slugs) > monkSkillMaxBundle {
			return nil, fmt.Errorf(monkSkillText("单次最多安装 %d 个技能", "At most %d skills can be installed at once"), monkSkillMaxBundle)
		}
	}

	if rawM := strings.TrimSpace(q.Get("m")); rawM != "" {
		seen := map[string]bool{}
		for _, part := range strings.Split(rawM, ",") {
			id := strings.ToLower(strings.TrimSpace(part))
			if id == "" {
				continue
			}
			if !monkSkillUUIDRe.MatchString(id) {
				return nil, fmt.Errorf(monkSkillText("无效的自建技能 ID：%q", "Invalid custom skill ID: %q"), id)
			}
			if !seen[id] {
				seen[id] = true
				req.Mine = append(req.Mine, id)
			}
		}
		if len(req.Mine) > monkSkillMaxBundle {
			return nil, fmt.Errorf(monkSkillText("单次最多安装 %d 个技能", "At most %d skills can be installed at once"), monkSkillMaxBundle)
		}
	}

	if len(req.Slugs) == 0 && len(req.Mine) == 0 {
		return nil, errors.New(monkSkillText("安装链接缺少技能参数（需要 s、m 或 c）", "Install link is missing skill parameters (s, m, or c)"))
	}
	return req, nil
}

// monkSkillDownloadAndInstallDeepLink fetches pack.tgz for a validated deep link
// (by one-time code c=, catalog slugs s=, and/or custom skill IDs m=) and
// atomically extracts all contained skills into personalDir.
func monkSkillDownloadAndInstallDeepLink(ctx context.Context, personalDir string, dl *monkSkillDeepLinkReq, apiKey string, updatedAtBySlug map[string]int64) ([]string, error) {
	if dl == nil {
		return nil, errors.New("missing deep link request")
	}
	if personalDir == "" {
		return nil, errors.New("personal skills directory is unavailable")
	}
	params := url.Values{}
	source := "monk.party/skill"
	switch {
	case dl.Code != "":
		if !monkSkillCodeRe.MatchString(dl.Code) {
			return nil, errors.New("invalid install code")
		}
		params.Set("c", dl.Code)
	default:
		if len(dl.Slugs) > 0 {
			params.Set("s", strings.Join(dl.Slugs, ","))
		}
		if len(dl.Mine) > 0 {
			if !strings.HasPrefix(strings.TrimSpace(apiKey), "sk-monk-") {
				return nil, errors.New(monkSkillText("安装自建技能需要先在 Tempoo 连接 Monk 账号", "Connect your Monk account in Tempoo to install custom skills"))
			}
			params.Set("m", strings.Join(dl.Mine, ","))
			if len(dl.Slugs) == 0 {
				source = "monk.party/skill/mine"
			}
		}
	}
	if len(params) == 0 {
		return nil, errors.New("empty deep link install parameters")
	}

	u := strings.TrimRight(monkSkillBaseURL, "/") + "/me/api/skill/pack.tgz?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	monkSkillApplyAuth(req, apiKey)
	resp, err := monkSkillHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, monkSkillReadHTTPError(resp)
	}
	return monkSkillExtractBundleTarGz(io.LimitReader(resp.Body, monkSkillMaxArchiveByte+1), personalDir, updatedAtBySlug, source)
}

func monkSkillReadHTTPError(resp *http.Response) error {
	var errBody struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
	if errBody.Error != "" {
		return errors.New(errBody.Error)
	}
	return fmt.Errorf("download HTTP %d", resp.StatusCode)
}

// monkSkillExtractTarGz safely extracts a single Monk Skill tar.gz stream
// (entries rooted under "<slug>/...") into personalDir/<slug> using atomic
// directory swap so a partial or malicious archive never corrupts an existing
// install.
func monkSkillExtractTarGz(r io.Reader, personalDir, slug string, updatedAt int64) error {
	if !monkSkillSlugRe.MatchString(slug) {
		return fmt.Errorf("invalid skill slug: %q", slug)
	}
	slugs, err := monkSkillExtractBundleTarGz(r, personalDir, map[string]int64{slug: updatedAt}, "monk.party/skill")
	if err != nil {
		return err
	}
	if len(slugs) != 1 || slugs[0] != slug {
		return fmt.Errorf("unsafe archive path: expected only %q, got %v", slug, slugs)
	}
	return nil
}

// monkSkillExtractBundleTarGz safely extracts a Monk Skill tar.gz bundle
// containing one or more "<slug>/..." skill folders into personalDir with
// ZipSlip validation and atomic directory swap per skill.
func monkSkillExtractBundleTarGz(r io.Reader, personalDir string, updatedAtBySlug map[string]int64, source string) ([]string, error) {
	if personalDir == "" {
		return nil, errors.New("personal skills directory is unavailable")
	}
	if source == "" {
		source = "monk.party/skill"
	}
	if err := os.MkdirAll(personalDir, 0o755); err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()

	type stageInfo struct {
		dir        string
		hasSkillMD bool
	}
	stages := map[string]*stageInfo{}
	slugOrder := make([]string, 0, 4)
	cleanupAll := func() {
		for _, st := range stages {
			if st.dir != "" {
				_ = os.RemoveAll(st.dir)
			}
		}
	}
	committed := false
	defer func() {
		if !committed {
			cleanupAll()
		}
	}()

	tr := tar.NewReader(gz)
	fileCount := 0
	var totalBytes int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corrupt tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
			return nil, fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
		rawName := strings.TrimPrefix(strings.ReplaceAll(hdr.Name, "\\", "/"), "./")
		cleanName := path.Clean(rawName)
		if cleanName == "." || cleanName == "" {
			continue
		}
		if strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "..") || strings.Contains(cleanName, "/../") {
			return nil, fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		slash := strings.IndexByte(cleanName, '/')
		if slash <= 0 {
			if monkSkillSlugRe.MatchString(cleanName) && hdr.Typeflag == tar.TypeDir {
				continue
			}
			return nil, fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		slug := cleanName[:slash]
		rel := cleanName[slash+1:]
		if !monkSkillSlugRe.MatchString(slug) {
			return nil, fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") || strings.Contains(rel, "/../") {
			return nil, fmt.Errorf("unsafe relative archive path %q", hdr.Name)
		}

		st := stages[slug]
		if st == nil {
			if len(stages) >= monkSkillMaxBundle {
				return nil, fmt.Errorf("archive exceeds %d skill limit", monkSkillMaxBundle)
			}
			dir, mkErr := os.MkdirTemp(personalDir, "."+slug+".install-*")
			if mkErr != nil {
				return nil, mkErr
			}
			st = &stageInfo{dir: dir}
			stages[slug] = st
			slugOrder = append(slugOrder, slug)
		}

		dst := filepath.Join(st.dir, filepath.FromSlash(rel))
		relCheck, rerr := filepath.Rel(st.dir, dst)
		if rerr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("archive path escapes target dir: %q", hdr.Name)
		}

		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return nil, err
			}
			continue
		}

		fileCount++
		if fileCount > monkSkillMaxFiles*monkSkillMaxBundle {
			return nil, fmt.Errorf("archive exceeds file limit")
		}
		if hdr.Size < 0 || hdr.Size > monkSkillMaxFileByte {
			return nil, fmt.Errorf("archive file %q exceeds size limit", rel)
		}
		totalBytes += hdr.Size
		if totalBytes > monkSkillMaxArchiveByte {
			return nil, errors.New("archive exceeds total size limit")
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		mode := os.FileMode(0o644)
		if hdr.Mode&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return nil, err
		}
		n, copyErr := io.Copy(f, io.LimitReader(tr, monkSkillMaxFileByte+1))
		closeErr := f.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if n > monkSkillMaxFileByte {
			return nil, fmt.Errorf("archive file %q exceeds size limit", rel)
		}
		if rel == "SKILL.md" {
			st.hasSkillMD = true
		}
	}

	if len(slugOrder) == 0 {
		return nil, errors.New("archive missing SKILL.md")
	}
	for _, slug := range slugOrder {
		if !stages[slug].hasSkillMD {
			return nil, fmt.Errorf("archive missing SKILL.md for %q", slug)
		}
	}

	installed := make([]string, 0, len(slugOrder))
	for _, slug := range slugOrder {
		st := stages[slug]
		var updatedAt int64
		if updatedAtBySlug != nil {
			updatedAt = updatedAtBySlug[slug]
		}
		metaBytes, err := json.MarshalIndent(monkSkillInstalledMeta{
			Slug:        slug,
			UpdatedAt:   updatedAt,
			InstalledAt: time.Now().UnixMilli(),
			Source:      source,
		}, "", "  ")
		if err == nil {
			_ = os.WriteFile(filepath.Join(st.dir, monkSkillMetaFile), metaBytes, 0o644)
		}

		targetDir := filepath.Join(personalDir, slug)
		var backupDir string
		if _, statErr := os.Stat(targetDir); statErr == nil {
			backupDir = filepath.Join(personalDir, fmt.Sprintf(".%s.backup-%d", slug, time.Now().UnixNano()))
			if err := os.Rename(targetDir, backupDir); err != nil {
				return installed, err
			}
		}
		if err := os.Rename(st.dir, targetDir); err != nil {
			if backupDir != "" {
				_ = os.Rename(backupDir, targetDir)
			}
			return installed, err
		}
		st.dir = ""
		if backupDir != "" {
			_ = os.RemoveAll(backupDir)
		}
		installed = append(installed, slug)
	}
	committed = true
	return installed, nil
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

func monkSkillResolvePersonalDir(st *skState) string {
	if st != nil && st.path != "" {
		return st.path
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "alma", "skills")
	}
	return ""
}

// monkSkillResolveAPIKey returns the active Monk provider's sk-monk-* API key
// from the cached pill credentials or by querying ProvList on demand.
func (a *App) monkSkillResolveAPIKey(ctx context.Context) string {
	if a == nil {
		return ""
	}
	pill := a.monkPill()
	pill.mu.Lock()
	cached := strings.TrimSpace(pill.credKey)
	pill.mu.Unlock()
	if strings.HasPrefix(cached, "sk-monk-") && len(cached) >= 16 {
		return cached
	}
	if a.client == nil {
		return ""
	}
	ps, err := a.client.ProvList(ctx)
	if err != nil {
		return ""
	}
	for i := range ps {
		if isMonkProv(&ps[i]) && ps[i].Enabled {
			k := strings.TrimSpace(ps[i].APIKey)
			if strings.HasPrefix(k, "sk-monk-") && len(k) >= 16 {
				pill.mu.Lock()
				if pill.credKey == "" {
					pill.credProvID = ps[i].ID
					pill.credRoot = monkAPIRoot(ps[i].BaseURL)
					pill.credKey = k
					pill.credAt = time.Now()
				}
				pill.mu.Unlock()
				return k
			}
		}
	}
	return ""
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
		apiKey := a.monkSkillResolveAPIKey(ctx)
		var acc *monkSkillAccessResp
		var accErr error
		var mine *monkSkillMineResp
		if apiKey != "" {
			acc, accErr = monkSkillFetchAccess(ctx, apiKey)
			if accErr == nil && acc != nil && acc.Success {
				mine, _ = monkSkillFetchMine(ctx, apiKey)
			}
		}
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
			if apiKey != "" {
				if accErr != nil {
					mk.authErr = accErr.Error()
					mk.accessLoaded = false
					mk.hasSub = false
					mk.owned = nil
					mk.mine = nil
				} else if acc != nil && acc.Success {
					mk.authErr = ""
					mk.accessLoaded = true
					mk.hasSub = acc.OK
					mk.accountEmail = acc.Email
					mk.owned = map[string]bool{}
					for _, s := range acc.Owned {
						mk.owned[s] = true
					}
					if mine != nil && mine.Success {
						mk.mine = mine.Items
					}
				}
			} else {
				mk.authErr = ""
				mk.accessLoaded = false
				mk.hasSub = false
				mk.owned = nil
				mk.mine = nil
			}
		})
	}()
}

func (a *App) monkSkillLoadPreview(mk *monkSkillMarketState, it monkSkillItem) {
	if mk.previews == nil {
		mk.previews = map[string]*monkSkillPreviewResp{}
	}
	if _, ok := mk.previews[it.Slug]; ok {
		return
	}
	mk.previewLoading = it.Slug
	unlocked := mk.canUseCatalogSkill(it)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		pv, err := monkSkillFetchPreview(ctx, it.Slug)
		if err == nil && pv != nil && unlocked {
			apiKey := ""
			if it.PriceCny > 0 {
				apiKey = a.monkSkillResolveAPIKey(ctx)
			}
			if full, ferr := monkSkillFetchFullFile(ctx, it.Slug, apiKey); ferr == nil && full != "" {
				pv.Preview = full
				pv.MoreLines = 0
			}
		}
		a.update(func() {
			if mk.previewLoading == it.Slug {
				mk.previewLoading = ""
			}
			if err != nil {
				mk.previews[it.Slug] = &monkSkillPreviewResp{Slug: it.Slug, Preview: "(" + err.Error() + ")"}
				return
			}
			mk.previews[it.Slug] = pv
		})
	}()
}

func (a *App) monkSkillLoadMinePreview(mk *monkSkillMarketState, item monkSkillMineItem) {
	if mk.minePreviews == nil {
		mk.minePreviews = map[string]*monkSkillPreviewResp{}
	}
	if _, ok := mk.minePreviews[item.ID]; ok {
		return
	}
	mk.previewLoading = "mine:" + item.ID
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		apiKey := a.monkSkillResolveAPIKey(ctx)
		pv, err := monkSkillFetchMineDetail(ctx, item.ID, apiKey)
		a.update(func() {
			if mk.previewLoading == "mine:"+item.ID {
				mk.previewLoading = ""
			}
			if err != nil {
				mk.minePreviews[item.ID] = &monkSkillPreviewResp{Slug: item.Slug, Preview: "(" + err.Error() + ")"}
				return
			}
			mk.minePreviews[item.ID] = pv
		})
	}()
}

func (a *App) monkSkillInstall(st *skState, mk *monkSkillMarketState, it monkSkillItem) {
	if mk.busySlug != "" || mk.linkBusy {
		return
	}
	mk.busySlug = it.Slug
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := monkSkillResolvePersonalDir(st)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		apiKey := ""
		if it.PriceCny > 0 {
			apiKey = a.monkSkillResolveAPIKey(ctx)
		}
		err := monkSkillDownloadAndInstallWithKey(ctx, personalDir, it, apiKey)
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
			mk.statusMsg = fmt.Sprintf(
				monkSkillText("已安装「%s」并自动生效，在对话输入 /%s 即可调用", "Installed %s — type /%s in chat to use"),
				it.Title, it.Slug,
			)
		})
	}()
}

func (a *App) monkSkillInstallMine(st *skState, mk *monkSkillMarketState, item monkSkillMineItem) {
	if mk.busySlug != "" || mk.linkBusy {
		return
	}
	mk.busySlug = "mine:" + item.ID
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := monkSkillResolvePersonalDir(st)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		apiKey := a.monkSkillResolveAPIKey(ctx)
		err := monkSkillDownloadAndInstallMine(ctx, personalDir, item, apiKey)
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
				mk.statusMsg = fmt.Sprintf(monkSkillText("安装自建技能「%s」失败：%v", "Failed to install %s: %v"), item.Slug, err)
				a.showError(mk.statusMsg)
				return
			}
			if refreshErr == nil && refreshed != nil {
				st.skills = refreshed
			}
			mk.statusErr = false
			mk.statusMsg = fmt.Sprintf(
				monkSkillText("已安装自建技能「%s」并自动生效，在对话输入 /%s 即可调用", "Installed custom skill %s — type /%s in chat to use"),
				item.Title, item.Slug,
			)
		})
	}()
}

// monkDeliverSkillInstallLink handles tempoo://skill/install?s=...&c=...&m=...
// Never writes files silently from external webpages: validates the URL, opens
// Settings -> Skills -> Monk Skill Market, and stages an explicit confirmation
// card so the user installs in one click.
func (a *App) monkDeliverSkillInstallLink(u *url.URL) {
	req, err := monkSkillParseDeepLink(u)
	if err != nil {
		a.showToast(err.Error())
		return
	}
	a.openSettingsTab("skills", "")
	st := pageState[skState](&a.sw, "skills")
	st.marketTab = true
	st.market.pendingLink = req
	st.market.statusMsg = ""
	st.market.statusErr = false
	if len(req.Slugs) == 1 && req.Code == "" && len(req.Mine) == 0 {
		st.market.expanded = req.Slugs[0]
	}
	if !st.market.asked {
		st.market.asked = true
	}
	a.monkSkillLoadCatalog(&st.market, false)
	a.showToast(monkSkillText("已收到技能安装请求，请在技能市场确认安装", "Skill install request ready — confirm in Skills Market"))
}

func (a *App) monkSkillConfirmDeepLink(st *skState, mk *monkSkillMarketState) {
	if mk.pendingLink == nil || mk.linkBusy || mk.busySlug != "" {
		return
	}
	dl := mk.pendingLink
	mk.linkBusy = true
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := monkSkillResolvePersonalDir(st)
	updatedBySlug := map[string]int64{}
	for _, it := range mk.skills {
		updatedBySlug[it.Slug] = it.versionStamp()
	}
	for _, it := range mk.mine {
		updatedBySlug[it.Slug] = it.UpdatedAt
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		apiKey := ""
		if dl.Code == "" {
			apiKey = a.monkSkillResolveAPIKey(ctx)
		}
		installed, err := monkSkillDownloadAndInstallDeepLink(ctx, personalDir, dl, apiKey, updatedBySlug)
		var refreshed []api.SKSkill
		var refreshErr error
		if err == nil && client != nil {
			refreshed, refreshErr = client.SKRefresh(ctx)
		}
		meta := monkSkillScanInstalledMeta(personalDir)
		a.update(func() {
			mk.linkBusy = false
			mk.installedMeta = meta
			mk.metaScannedDir = personalDir
			mk.metaScannedAt = time.Now()
			if err != nil {
				mk.statusErr = true
				mk.statusMsg = fmt.Sprintf(monkSkillText("安装失败：%v", "Install failed: %v"), err)
				a.showError(mk.statusMsg)
				return
			}
			mk.pendingLink = nil
			if refreshErr == nil && refreshed != nil {
				st.skills = refreshed
			}
			mk.statusErr = false
			usageHint := ""
			if len(installed) == 1 {
				usageHint = fmt.Sprintf(monkSkillText("，输入 /%s 即可调用", " — type /%s in chat"), installed[0])
			}
			mk.statusMsg = fmt.Sprintf(
				monkSkillText("已安装 %d 个技能（%s）并自动生效%s", "Installed %d skill(s) (%s)%s"),
				len(installed), strings.Join(installed, ", "), usageHint,
			)
			a.showToast(mk.statusMsg)
		})
	}()
}

func (a *App) monkSkillUpdateAll(st *skState, mk *monkSkillMarketState, items []monkSkillItem) {
	if len(items) == 0 || mk.busySlug != "" || mk.linkBusy {
		return
	}
	mk.busySlug = "_update_all"
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := monkSkillResolvePersonalDir(st)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		apiKey := ""
		for _, it := range items {
			if it.PriceCny > 0 {
				apiKey = a.monkSkillResolveAPIKey(ctx)
				break
			}
		}
		updated := make([]string, 0, len(items))
		var failed []string
		for _, it := range items {
			if err := monkSkillDownloadAndInstallWithKey(ctx, personalDir, it, apiKey); err != nil {
				failed = append(failed, it.Slug)
			} else {
				updated = append(updated, it.Slug)
			}
		}
		var refreshed []api.SKSkill
		var refreshErr error
		if len(updated) > 0 && client != nil {
			refreshed, refreshErr = client.SKRefresh(ctx)
		}
		meta := monkSkillScanInstalledMeta(personalDir)
		a.update(func() {
			mk.busySlug = ""
			mk.installedMeta = meta
			mk.metaScannedDir = personalDir
			mk.metaScannedAt = time.Now()
			if refreshErr == nil && refreshed != nil {
				st.skills = refreshed
			}
			if len(failed) > 0 {
				mk.statusErr = true
				mk.statusMsg = fmt.Sprintf(
					monkSkillText("已更新 %d 个技能，%d 个失败（%s）", "Updated %d skill(s), %d failed (%s)"),
					len(updated), len(failed), strings.Join(failed, ", "),
				)
				a.showError(mk.statusMsg)
				return
			}
			mk.statusErr = false
			mk.statusMsg = fmt.Sprintf(
				monkSkillText("已全部更新 %d 个技能并自动生效", "Updated all %d skill(s) and refreshed"),
				len(updated),
			)
		})
	}()
}

func (a *App) monkSkillUninstall(st *skState, mk *monkSkillMarketState, it monkSkillItem, personalSkill *api.SKSkill) {
	if mk.busySlug != "" || mk.linkBusy {
		return
	}
	mk.busySlug = it.Slug
	mk.statusMsg = ""
	mk.statusErr = false
	personalDir := monkSkillResolvePersonalDir(st)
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

const (
	monkSkTabsRadius = float32(8)
	monkSkListGap    = float32(8)
)

type monkSkChevKey struct{}

type monkSkBadgeKind int

const (
	monkSkBadgeDefault monkSkBadgeKind = iota
	monkSkBadgeSecondary
	monkSkBadgeOutline
)

func monkSkTabs(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Row(c.Key("sk-mode-tabs")).Padding(2).Radius(monkSkTabsRadius).
		Background(p.Muted.Alpha(0.65)).AlignItems(ui.Center).AlignSelf(ui.Start)
}

func monkSkCardHead(c *ui.Context, left, right func()) {
	ui.Row(c.Key("head")).Padding(sgCardPadY, sgCardPadX).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		if left != nil {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgStep2).Children(left)
		}
		if right != nil {
			ui.Row(c).Shrink(0).Gap(sgStep6).AlignItems(ui.Center).Children(right)
		}
	})
}

func monkSkBadge(c *ui.Context, p *theme.Palette, kind monkSkBadgeKind, label string, icon *ui.SVG) {
	row := ui.Row(c).Padding(1.5, 6).Gap(3).Radius(5).AlignItems(ui.Center)
	fg := p.Foreground
	switch kind {
	case monkSkBadgeDefault:
		row.Background(p.Primary)
		fg = p.PrimaryForeground
	case monkSkBadgeOutline:
		row.Border(1, p.Border)
		fg = p.MutedForeground
	default:
		row.Background(p.Muted)
	}
	row.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(10.5, 10.5).Shrink(0).TextColor(fg)
		}
		ui.Text(c, label).FontSize(10.5).LineHeight(1.3).FontWeight(500).TextColor(fg).NoWrap()
	})
}

// skRenderModeTabs renders the top Installed | Monk Skill Market segmented tabs.
func (a *App) skRenderModeTabs(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState) {
	installedLabel := fmt.Sprintf(monkSkillText("已安装 (%d)", "Installed (%d)"), len(st.skills))
	marketLabel := monkSkillText("Monk 技能市场", "Monk Skill Market")
	if mk.loaded && len(mk.skills) > 0 {
		marketLabel = fmt.Sprintf(monkSkillText("Monk 技能市场 (%d)", "Monk Skill Market (%d)"), len(mk.skills))
	}
	monkSkTabs(c, p).Gap(sgStep4).Children(func() {
		tabBtn := func(key, label string, active bool) bool {
			b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 10).Radius(monkSkTabsRadius - 2).AlignItems(ui.Center).Label(label)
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
	var updatable []monkSkillItem
	sgToolbar(c, func() {
		summary := monkSkillText("连接 monk.party/skill 精选技能库，一键安装至本地个人技能目录。", "Browse curated skills from monk.party/skill and install directly into Tempoo.")
		if mk.loaded {
			installedN := 0
			for _, it := range mk.skills {
				status, _ := monkSkillInstallState(st, mk, it)
				switch status {
				case "installed":
					installedN++
				case "update":
					installedN++
					if mk.canUseCatalogSkill(it) {
						updatable = append(updatable, it)
					}
				}
			}
			if len(updatable) > 0 {
				summary = fmt.Sprintf(monkSkillText("共 %d 个技能 · 已安装 %d 个 · %d 个可更新", "%d skills · %d installed · %d updates"), len(mk.skills), installedN, len(updatable))
			} else {
				summary = fmt.Sprintf(monkSkillText("共 %d 个技能 · 已安装 %d 个", "%d skills · %d installed"), len(mk.skills), installedN)
			}
			if mk.hasSub {
				summary += monkSkillText(" · Monk 订阅已解锁全部付费技能", " · Monk subscription unlocks all paid skills")
			} else if len(mk.owned) > 0 {
				summary += fmt.Sprintf(monkSkillText(" · 已购 %d 个付费技能", " · %d paid skill(s) owned"), len(mk.owned))
			}
		}
		g4Sm(c, summary, p.MutedForeground).Grow(1).Shrink(1).MinWidth(0)
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
			if len(updatable) > 0 {
				updBusy := mk.busySlug == "_update_all"
				if g4Btn(c.Key("mk-sk-updall"), p, g4B{
					v: g4Primary, sm: true, spin: updBusy, icon: skBusyIcon(updBusy),
					label:    fmt.Sprintf(monkSkillText("全部更新 (%d)", "Update All (%d)"), len(updatable)),
					disabled: mk.busySlug != "" || mk.linkBusy,
				}).Clicked() {
					a.monkSkillUpdateAll(st, mk, updatable)
				}
			}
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

	if mk.pendingLink != nil {
		a.skMarketDeepLinkCard(c, p, st, mk)
	}

	if mk.authErr != "" {
		sgNote(c, p.Border, p.Muted.Alpha(0.45)).Children(func() {
			g4Xs(c, fmt.Sprintf(monkSkillText("Monk 账号鉴权未通过（仍可安装免费技能）：%s", "Monk key auth notice (free skills still available): %s"), mk.authErr), p.MutedForeground).Grow(1).Shrink(1).MinWidth(0)
		})
	}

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
		if len(mk.mine) > 0 || mk.accessLoaded {
			if plChip(c.Key("mk-cat-mine"), p, fmt.Sprintf(monkSkillText("我的自建 %d", "My Skills %d"), len(mk.mine)), mk.category == "_mine") {
				mk.category = "_mine"
				mk.limit = monkSkillPageSize
			}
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

	if mk.category == "_mine" {
		a.skMarketMineList(c, p, st, mk, q, catName)
		return
	}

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
		ui.Column(c).Gap(monkSkListGap).Children(func() {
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
		monkSkCardHead(c, func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Wrap().Children(func() {
				title := it.Title
				if title == "" {
					title = it.Slug
				}
				g4Text(c, title, textSm, 16.25, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				monkSkBadge(c, p, monkSkBadgeOutline, it.Slug, nil)
				if it.Featured > 0 {
					monkSkBadge(c, p, monkSkBadgeDefault, monkSkillText("精选", "Featured"), nil)
				}
				if catLabel != "" {
					monkSkBadge(c, p, monkSkBadgeSecondary, catLabel, nil)
				}
				if it.PriceCny > 0 {
					if mk.canUseCatalogSkill(it) {
						lbl := monkSkillText("已解锁 · 订阅", "Unlocked · Sub")
						if !mk.hasSub && mk.owned[it.Slug] {
							lbl = monkSkillText("已购", "Owned")
						}
						monkSkBadge(c, p, monkSkBadgeDefault, lbl, nil)
					} else {
						monkSkBadge(c, p, monkSkBadgeSecondary, fmt.Sprintf("¥%.0f · Pro", it.PriceCny), nil)
					}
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
			case it.PriceCny > 0 && !mk.canUseCatalogSkill(it):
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
				monkSkBadge(c, p, monkSkBadgeSecondary, monkSkillText("已安装", "Installed"), nil)
				if g4Btn(c.Key("mk-del"), p, g4B{
					v: g4Outline, sm: true, icon: siSKTrash2, iconOnly: true,
					tip:      monkSkillText("卸载", "Uninstall"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillUninstall(st, mk, it, personalSkill)
				}
			case status == "external":
				monkSkBadge(c, p, monkSkBadgeOutline, monkSkillText("外部已装", "External"), nil)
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
				rot = fadeValue(b, monkSkChevKey{}, rot, hoverDuration)
				b.Children(func() {
					ui.Icon(c, siSKChevronDown).Size(13, 13).TextColor(p.MutedForeground).Rotate(rot).Margin(0, sgTinyPad, 0, 0)
					g4Text(c, monkSkillText("预览 SKILL.md", "Preview SKILL.md"), textXs, 13, 500, p.MutedForeground)
				})
				if b.Clicked() {
					if open {
						mk.expanded = ""
					} else {
						mk.expanded = it.Slug
						a.monkSkillLoadPreview(mk, it)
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

func (a *App) skMarketDeepLinkCard(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState) {
	dl := mk.pendingLink
	if dl == nil {
		return
	}
	bySlug := map[string]monkSkillItem{}
	for _, it := range mk.skills {
		bySlug[it.Slug] = it
	}
	var descParts []string
	hasScripts := false
	if dl.Code != "" {
		descParts = append(descParts, monkSkillText("一次性安装码（来自 monk.party/skill，安装后自动失效）", "One-time install code from monk.party/skill (single use)"))
	} else {
		if len(dl.Slugs) > 0 {
			labels := make([]string, 0, len(dl.Slugs))
			for _, slug := range dl.Slugs {
				if it, ok := bySlug[slug]; ok {
					if it.Scripts > 0 {
						hasScripts = true
					}
					if it.Title != "" && it.Title != slug {
						labels = append(labels, it.Title+" ("+slug+")")
						continue
					}
				}
				labels = append(labels, slug)
			}
			descParts = append(descParts, strings.Join(labels, "、"))
		}
		if len(dl.Mine) > 0 {
			descParts = append(descParts, fmt.Sprintf(monkSkillText("自建技能 %d 个", "%d custom skill(s)"), len(dl.Mine)))
		}
	}
	desc := strings.Join(descParts, " · ")

	sgNote(c, monkAccent(p).Alpha(0.45), monkAccent(p).Alpha(0.06)).Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(4).Children(func() {
			g4Text(c, monkSkillText("收到外部技能安装请求（tempoo://skill/install）", "External Skill Install Request (tempoo://skill/install)"), textSm, 16, 600, p.Foreground)
			g4Xs(c, desc, p.Foreground)
			targetDir := monkSkillResolvePersonalDir(st)
			if targetDir != "" {
				g4Xs(c, monkSkillText("安装目录：", "Target folder: ")+targetDir, p.MutedForeground)
			}
			if hasScripts {
				g4Xs(c, monkSkillText("提示：所选技能包含可执行脚本，请确认来源可信后再安装。", "Note: Selected skill includes executable scripts. Confirm you trust the source."), p.MutedForeground)
			}
		})
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
			if g4Btn(c.Key("mk-dl-confirm"), p, g4B{
				v: g4Primary, sm: true, spin: mk.linkBusy, icon: skBusyIcon(mk.linkBusy),
				label:    monkSkillText("确认安装", "Confirm Install"),
				disabled: mk.linkBusy || mk.busySlug != "",
			}).Clicked() {
				a.monkSkillConfirmDeepLink(st, mk)
			}
			if g4Btn(c.Key("mk-dl-cancel"), p, g4B{
				v: g4Outline, sm: true,
				label:    monkSkillText("取消", "Cancel"),
				disabled: mk.linkBusy,
			}).Clicked() {
				mk.pendingLink = nil
			}
		})
	})
}

func (a *App) skMarketMineList(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState, q string, catName map[string]string) {
	matched := make([]monkSkillMineItem, 0, len(mk.mine))
	for _, it := range mk.mine {
		if q != "" && !strings.Contains(strings.ToLower(it.Slug), q) &&
			!strings.Contains(strings.ToLower(it.Title), q) &&
			!strings.Contains(strings.ToLower(it.Summary), q) {
			continue
		}
		matched = append(matched, it)
	}
	if len(matched) == 0 {
		sgEmpty(c, func() {
			sgEmptyIcon(c, p, siSKPackage, 32)
			msg := monkSkillText("还没有自建技能，可在 monk.party/skill/make 用文档一键生成。", "No custom skills yet. Create one from your docs at monk.party/skill/make.")
			if q != "" {
				msg = monkSkillText("没有匹配的自建技能", "No matching custom skills")
			}
			g4Sm(c, msg, p.MutedForeground)
			if g4Btn(c.Key("mk-mine-make"), p, g4B{
				v: g4Outline, sm: true,
				label: monkSkillText("前往资料转 Skill ↗", "Open Skill Maker ↗"),
			}).Clicked() {
				openExternal(strings.TrimRight(monkSkillBaseURL, "/") + "/skill/make/")
			}
		})
		return
	}
	sgBlock(c, func() {
		ui.Column(c).Gap(monkSkListGap).Children(func() {
			for _, it := range matched {
				a.skMarketMineCard(c.Key("mk-mine-"+it.ID), p, st, mk, it, catName[it.Category])
			}
		})
	})
}

func (a *App) skMarketMineCard(c *ui.Context, p *theme.Palette, st *skState, mk *monkSkillMarketState, it monkSkillMineItem, catLabel string) {
	pseudo := monkSkillItem{Slug: it.Slug, Name: it.Slug, Title: it.Title, UpdatedAt: it.UpdatedAt}
	status, personalSkill := monkSkillInstallState(st, mk, pseudo)
	expandKey := "mine:" + it.ID
	open := mk.expanded == expandKey
	busy := mk.busySlug == expandKey
	anyBusy := mk.busySlug != "" || mk.linkBusy

	sCard(c, p, func() {
		monkSkCardHead(c, func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Wrap().Children(func() {
				title := it.Title
				if title == "" {
					title = it.Slug
				}
				g4Text(c, title, textSm, 16.25, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				monkSkBadge(c, p, monkSkBadgeOutline, it.Slug, nil)
				stLabel := monkSkillText("自建 · 私有", "Custom · Private")
				switch it.Status {
				case "pending":
					stLabel = monkSkillText("审核中", "Pending")
				case "published":
					stLabel = monkSkillText("已公开", "Published")
				case "rejected":
					stLabel = monkSkillText("未通过", "Rejected")
				}
				monkSkBadge(c, p, monkSkBadgeDefault, stLabel, nil)
				if catLabel != "" {
					monkSkBadge(c, p, monkSkBadgeSecondary, catLabel, nil)
				}
			})
			if it.Summary != "" {
				g4Xs(c, it.Summary, p.MutedForeground).MaxLines(2).Ellipsis("…")
			}
		}, func() {
			switch status {
			case "update":
				if g4Btn(c.Key("mk-mine-upd"), p, g4B{
					v: g4Primary, sm: true, spin: busy, icon: skBusyIcon(busy),
					label:    monkSkillText("更新", "Update"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillInstallMine(st, mk, it)
				}
				if g4Btn(c.Key("mk-mine-del"), p, g4B{
					v: g4Outline, sm: true, icon: siSKTrash2, iconOnly: true,
					tip:      monkSkillText("卸载", "Uninstall"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillUninstall(st, mk, pseudo, personalSkill)
				}
			case "installed":
				monkSkBadge(c, p, monkSkBadgeSecondary, monkSkillText("已安装", "Installed"), nil)
				if g4Btn(c.Key("mk-mine-del"), p, g4B{
					v: g4Outline, sm: true, icon: siSKTrash2, iconOnly: true,
					tip:      monkSkillText("卸载", "Uninstall"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillUninstall(st, mk, pseudo, personalSkill)
				}
			default:
				if g4Btn(c.Key("mk-mine-inst"), p, g4B{
					v: g4Primary, sm: true, spin: busy, icon: skBusyIcon(busy),
					label:    monkSkillText("安装", "Install"),
					disabled: anyBusy,
				}).Clicked() {
					a.monkSkillInstallMine(st, mk, it)
				}
			}
		})

		ui.Column(c).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgInlineX).Children(func() {
				b := ui.ButtonBase(c.Key("mk-mine-preview")).Height(sgTinyBtn).Padding(0, sgTinyPad).Radius(sgCodeRadius).AlignItems(ui.Center).
					Label(monkSkillText("预览 SKILL.md", "Preview SKILL.md")).Shrink(0)
				if b.Hovered() {
					b.Background(rowHover(p))
				}
				b.Transition(colorFade(hoverDuration))
				rot := float32(0)
				if open {
					rot = 180
				}
				rot = fadeValue(b, monkSkChevKey{}, rot, hoverDuration)
				b.Children(func() {
					ui.Icon(c, siSKChevronDown).Size(13, 13).TextColor(p.MutedForeground).Rotate(rot).Margin(0, sgTinyPad, 0, 0)
					g4Text(c, monkSkillText("预览 SKILL.md", "Preview SKILL.md"), textXs, 13, 500, p.MutedForeground)
				})
				if b.Clicked() {
					if open {
						mk.expanded = ""
					} else {
						mk.expanded = expandKey
						a.monkSkillLoadMinePreview(mk, it)
					}
				}
				if it.Files > 0 {
					g4Xs(c, fmt.Sprintf(monkSkillText("%d 文件", "%d files"), it.Files), p.MutedForeground)
				}
			})

			if open {
				box := ui.Box(c).Margin(sgFieldY, 0, 0, 0).Radius(sgNestRadius).Background(p.Muted.Alpha(0.5)).MaxHeight(220).Clip()
				box.Children(func() {
					ui.Scroll(c.Key("mk-mine-pv-scroll")).MaxHeight(220).Children(func() {
						ui.Column(c).Padding(sgNestPad).Gap(sgFieldY).Children(func() {
							if mk.previewLoading == expandKey {
								ic := ui.Icon(c, siLoaderCircle).Size(13, 13).TextColor(p.MutedForeground)
								g4Spin(ic, ic)
								return
							}
							pv := mk.minePreviews[it.ID]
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
						})
					})
				})
			}
		})
	})
}
