package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

//go:embed tempoo_icon.png
var tempooIconPNG []byte

var (
	tempooHeroOnce sync.Once
	tempooHeroBmp  ui.ImageSource
)

// Monk Universe URLs & palette accents extracted from https://monk.party/.
const (
	monkHomeURL     = "https://monk.party/"
	monkUniverseURL = "https://universe.monk.party/"
	monkProURL      = "https://monk.party/me/#pro"
	monkSkillURL    = "https://monk.party/skill/"
	monkHelpURL     = "https://monk.party/help/"
	monkLearnURL    = "https://monk.party/learn/"
	monkPiURL       = "https://github.com/yaoleifly/monk-pi"
	monkBarURL      = "https://github.com/yaoleifly/monk-bar"
	tempooIssuesURL = "https://github.com/yaoleifly/tempoo/issues/new"
)

var (
	monkOrangeLight = ui.Hex("#EA580C")
	monkOrangeDark  = ui.Hex("#F97316")
	monkAmber       = ui.Hex("#F59E0B")
)

func monkAccent(p *theme.Palette) ui.Color {
	if p != nil && p.Dark {
		return monkOrangeDark
	}
	return monkOrangeLight
}

// tempooHeroIcon returns the embedded 512x512 Tempoo icon for the home hero.
func tempooHeroIcon() ui.ImageSource {
	tempooHeroOnce.Do(func() {
		tempooHeroBmp, _ = ui.DecodeImage(tempooIconPNG)
	})
	if tempooHeroBmp != nil {
		return tempooHeroBmp
	}
	return theme.AlmaIcon()
}

func tempooIsZH() bool {
	return strings.HasPrefix(strings.ToLower(i18n.Language()), "zh")
}

func tempooPick(zh, en string) string {
	if tempooIsZH() {
		return zh
	}
	return en
}

func tempooHeroTitle() string {
	return tempooPick("天下武功，唯快不破", "Speed is the sharpest edge.")
}

func tempooHeroSubtitle() string {
	return tempooPick(
		"Tempoo · Monk 宇宙的 macOS Harness 客户端 — 难的交给旗舰，跑量交给月卡。",
		"Tempoo · macOS Agent Harness in the Monk Universe — Frontier for hard work, flash fusion for scale.",
	)
}

func tempooServerStartingText() string {
	return tempooPick("正在启动 Tempoo 服务…", "Starting Tempoo server…")
}

func tempooQuickSetupTitle() string {
	return tempooPick("粘贴 Monk 或任意模型的 API Key，马上开聊", "Connect Monk or any provider to start chatting")
}

func tempooQuickSetupPlaceholder() string {
	return tempooPick("粘贴 sk-monk-* 或其他 API Key", "Paste sk-monk-* or any API key")
}

func monkProviderDesc() string {
	return tempooPick(
		"Monk 宇宙融合模型 API（monk.party）— 月卡 ¥30/30 天含 4 条 Flash 容灾链，同一把 Key 按量通调 Monk Pro 旗舰池。",
		"Monk Universe fusion API (monk.party) — 4 Flash fallback chains + pay-as-you-go Monk Pro frontier pool on one key.",
	)
}

func tempooAboutDescription() string {
	return tempooPick(
		"Tempoo 是 Monk 宇宙生态的 macOS AI Agent Harness 客户端，基于 MIT 开源项目 Alma（<author>yetone</author>）构建。天下武功，唯快不破。",
		"Tempoo is the macOS AI Agent Harness client in the Monk Universe, built on MIT-licensed Alma by <author>yetone</author>.",
	)
}

// monkQuickSetupLinks renders compact Monk Universe links beneath the home quick-setup card.
func (a *App) monkQuickSetupLinks(c *ui.Context, p *theme.Palette) {
	ui.Row(c.Key("monk-qs-links")).AlignSelf(ui.Center).AlignItems(ui.Center).Wrap().Gap(8).Margin(2, 0, 0, 0).Children(func() {
		ui.Icon(c, provMonkIcon).Size(12, 12).Shrink(0).TextColor(monkAccent(p))
		if provTextLink(c.Key("get-key"), p, tempooPick("去 monk.party 获取 Key（¥30/30天 · 通调 Monk Pro）", "Get a Monk Key at monk.party"), true).Clicked() {
			openExternal(monkHomeURL)
		}
		ui.Text(c, "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		if provTextLink(c.Key("universe"), p, tempooPick("Monk 宇宙星图", "Monk Universe"), true).Clicked() {
			openExternal(monkUniverseURL)
		}
	})
}

// monkProviderHeaderLinks renders quick links right under the Monk provider card description.
func (a *App) monkProviderHeaderLinks(c *ui.Context, p *theme.Palette) {
	ui.Row(c.Key("monk-hdr-links")).Margin(sgTextY, 0, 0, 0).Gap(10).Wrap().AlignItems(ui.Center).Children(func() {
		if provTextLink(c.Key("home"), p, tempooPick("开通月卡 / Monk Pro", "Get Key & Monk Pro"), true).Clicked() {
			openExternal(monkHomeURL)
		}
		if provTextLink(c.Key("console"), p, tempooPick("控制台与余额", "Console & Wallet"), true).Clicked() {
			openExternal(monkAccountURL)
		}
		if provTextLink(c.Key("universe"), p, tempooPick("Monk 宇宙星图", "Monk Universe"), true).Clicked() {
			openExternal(monkUniverseURL)
		}
	})
}

// ---- Live Monk /v1/status & /v1/me panel ----

type monkStatusModel struct {
	ID             string   `json:"id"`
	Status         string   `json:"status"`
	SuccessRate15m *float64 `json:"success_rate_15m"`
	Samples15m     int      `json:"samples_15m"`
	BreakerOpen    bool     `json:"breaker_open"`
}

type monkStatusResp struct {
	Overall   string            `json:"overall"`
	UpdatedAt string            `json:"updated_at"`
	Models    []monkStatusModel `json:"models"`
}

type monkMeSummary struct {
	PlanLine   string
	WalletLine string
	Notices    []string
}

type monkLiveState struct {
	mu       sync.Mutex
	at       time.Time
	loading  bool
	keyHash  string
	err      string
	status   *monkStatusResp
	me       *monkMeSummary
}

const monkStatusStale = 2 * time.Minute

var (
	monkLive       monkLiveState
	monkHTTPClient = &http.Client{Timeout: 6 * time.Second}
)

func monkAPIRoot(baseURL string) string {
	b := strings.TrimSpace(baseURL)
	if b == "" {
		return "https://monk.party"
	}
	u, err := url.Parse(b)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "https://monk.party"
	}
	return u.Scheme + "://" + u.Host
}

func fetchMonkStatus(ctx context.Context, root string) (*monkStatusResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(root, "/")+"/v1/status", nil)
	if err != nil {
		return nil, err
	}
	resp, err := monkHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out monkStatusResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func fetchMonkMe(ctx context.Context, root, apiKey string) (*monkMeSummary, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(root, "/")+"/v1/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := monkHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	return parseMonkMeSummary(raw), nil
}

func parseMonkMeSummary(raw map[string]any) *monkMeSummary {
	if raw == nil {
		return nil
	}
	s := &monkMeSummary{}

	// Plan expiry / status
	if plan, ok := raw["plan"].(map[string]any); ok {
		var parts []string
		if name := monkAnyString(plan, "name", "tier", "status"); name != "" {
			parts = append(parts, name)
		}
		if exp := monkAnyString(plan, "expires_at", "expiresAt", "expiry"); exp != "" {
			if len(exp) >= 10 {
				exp = exp[:10]
			}
			parts = append(parts, tempooPick("到期 ", "Expires ")+exp)
		} else if days, ok := monkAnyNumber(plan, "days_left", "daysLeft", "remaining_days"); ok {
			parts = append(parts, fmt.Sprintf(tempooPick("剩余 %.0f 天", "%.0f days left"), days))
		}
		if len(parts) > 0 {
			s.PlanLine = strings.Join(parts, " · ")
		}
	}

	// Monk Pro wallet summary (kept under key "opus" per monk.party openapi.json)
	if opus, ok := raw["opus"].(map[string]any); ok {
		if cny, ok := monkAnyNumber(opus, "balance_cny", "balanceCny", "balance"); ok {
			s.WalletLine = fmt.Sprintf("¥%.2f", cny)
			if usd, ok := monkAnyNumber(opus, "balance_usd", "balanceUsd"); ok {
				s.WalletLine += fmt.Sprintf(" ($%.2f)", usd)
			}
		} else if usd, ok := monkAnyNumber(opus, "balance_usd", "balanceUsd"); ok {
			s.WalletLine = fmt.Sprintf("$%.2f", usd)
		}
	}

	// Notices
	if notices, ok := raw["notices"].([]any); ok {
		for _, item := range notices {
			if m, ok := item.(map[string]any); ok {
				if msg := monkAnyString(m, "message"); msg != "" {
					s.Notices = append(s.Notices, msg)
				}
			}
		}
	}
	return s
}

func monkAnyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func monkAnyNumber(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		if v, ok := m[k].(float64); ok && !math.IsNaN(v) {
			return v, true
		}
	}
	return 0, false
}

func isMonkProv(prov *api.ProvConfig) bool {
	if prov == nil {
		return false
	}
	return prov.ID == "monk" || provAtMonkGateway(prov.BaseURL) || strings.HasPrefix(strings.TrimSpace(prov.APIKey), "sk-monk-")
}

func (a *App) monkLiveFetch(prov *api.ProvConfig, force bool) {
	monkLive.mu.Lock()
	if monkLive.loading {
		monkLive.mu.Unlock()
		return
	}
	root := monkAPIRoot(prov.BaseURL)
	key := strings.TrimSpace(prov.APIKey)
	if !force && time.Since(monkLive.at) < monkStatusStale && monkLive.keyHash == key && (monkLive.status != nil || monkLive.err != "") {
		monkLive.mu.Unlock()
		return
	}
	monkLive.loading = true
	monkLive.keyHash = key
	monkLive.mu.Unlock()

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, stErr := fetchMonkStatus(ctx, root)
		var me *monkMeSummary
		if key != "" {
			me, _ = fetchMonkMe(ctx, root, key)
		}
		a.update(func() {
			monkLive.mu.Lock()
			monkLive.loading = false
			monkLive.at = time.Now()
			if stErr != nil {
				monkLive.err = stErr.Error()
			} else {
				monkLive.err = ""
				monkLive.status = st
			}
			monkLive.me = me
			monkLive.mu.Unlock()
		})
	}()
}

func monkStatusDotColor(p *theme.Palette, status string) ui.Color {
	switch strings.ToLower(status) {
	case "ok":
		return spEmerald600
	case "degraded":
		return monkAmber
	case "down":
		return p.Destructive
	default:
		return p.MutedForeground
	}
}

// monkStatusBox renders live /v1/status & /v1/me info inside the Monk provider settings card.
func (a *App) monkStatusBox(c *ui.Context, p *theme.Palette, prov *api.ProvConfig) {
	if !isMonkProv(prov) {
		return
	}
	a.monkLiveFetch(prov, false)

	monkLive.mu.Lock()
	loading := monkLive.loading
	errText := monkLive.err
	st := monkLive.status
	me := monkLive.me
	monkLive.mu.Unlock()

	brOaBox(c.Key("monk-live"), p, false, sgCardListGap, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, provMonkIcon).Size(13, 13).Shrink(0).TextColor(monkAccent(p))
				ui.Text(c, tempooPick("Monk 实时状态与账户", "Monk Live Status & Account")).
					FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if st != nil && st.Overall != "" {
					dotCol := monkStatusDotColor(p, st.Overall)
					ui.Box(c).Size(6, 6).Radius(999).Background(dotCol)
					ui.Text(c, strings.ToUpper(st.Overall)).FontSize(10.5).FontWeight(600).TextColor(dotCol)
				}
			})
			rb := ui.ButtonBase(c.Key("refresh")).Size(22.75, 22.75).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("common.refresh", "Refresh")).Disabled(loading)
			if rb.Hovered() && !loading {
				rb.Background(rowHover(p))
			}
			if loading {
				rb.Opacity(0.5)
			}
			rb.Children(func() {
				if loading {
					provSpinner(c, rb, brOaIRefreshCw, 11.375, p.Foreground)
				} else {
					ui.Icon(c, brOaIRefreshCw).Size(11.375, 11.375).TextColor(p.Foreground)
				}
			})
			if rb.Clicked() {
				a.monkLiveFetch(prov, true)
			}
		})

		if me != nil && (me.PlanLine != "" || me.WalletLine != "") {
			ui.Row(c.Key("me")).Wrap().Gap(12).AlignItems(ui.Center).Children(func() {
				if me.PlanLine != "" {
					ui.Text(c, tempooPick("套餐：", "Plan: ")+me.PlanLine).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
				}
				if me.WalletLine != "" {
					ui.Text(c, tempooPick("Monk Pro 钱包：", "Pro Wallet: ")+me.WalletLine).FontSize(textXs).LineHeight(lhXs).TextColor(monkAccent(p))
				}
			})
		}
		if me != nil && len(me.Notices) > 0 {
			for i, n := range me.Notices {
				ui.Text(c.Key(i), n).FontSize(textXs).LineHeight(lhXs).TextColor(monkAmber).Wrap()
			}
		}

		if errText != "" && st == nil {
			ui.Text(c, tempooPick("暂未连上 monk.party/v1/status：", "Status unavailable: ")+errText).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
			return
		}
		if st == nil {
			ui.Text(c, tempooPick("正在获取 15 分钟节点健康度…", "Fetching 15m model health…")).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			return
		}

		ui.Row(c.Key("models")).Wrap().Gap(6).Children(func() {
			for _, m := range st.Models {
				label := m.ID
				if m.SuccessRate15m != nil && m.Samples15m > 0 {
					label += fmt.Sprintf(" %.0f%%", math.Round(*m.SuccessRate15m*100))
				}
				dotCol := monkStatusDotColor(p, m.Status)
				ui.Row(c.Key("m-"+m.ID)).Padding(2, 7).Gap(5).Radius(6).AlignItems(ui.Center).Background(p.Muted.Alpha(0.6)).Children(func() {
					ui.Box(c).Size(6, 6).Radius(999).Background(dotCol)
					ui.Text(c, label).FontSize(11).LineHeight(1.3).TextColor(p.Foreground).NoWrap()
				})
			}
		})
	})
}

// monkGuideBox renders the Monk Combo selection guide extracted from monk.party.
func (a *App) monkGuideBox(c *ui.Context, p *theme.Palette) {
	provInfoBox(c, p, "monk-guide",
		tempooPick("Monk Combo 选型指南 · 指定哪个就走哪个（自动容灾，无感切换）", "Monk Combo Guide · Auto-Fallback Chains"),
		func() {
			provInfoText(c, p, tempooPick(
				"难的交给旗舰，跑量交给月卡。同一把 sk-monk-* Key 共用月卡四条容灾链与 Monk Pro 按量旗舰池（只填 combo 名，不写上游模型名）：",
				"One sk-monk-* key unlocks four monthly fallback chains plus the pay-as-you-go Monk Pro frontier pool:",
			))
		},
		[]provInfoItem{
			{label: tempooPick("monk（默认 · 质量优先）：", "monk (Default · Quality): "), code: "DeepSeek V4.1 Flash · Agnes 3.0 · MiniMax M3.1 · GLM-5.4"},
			{label: tempooPick("monk-coding（编码 Agent · 工具调用）：", "monk-coding (Coding Agent): "), code: "DeepSeek V4.1 Flash → monk"},
			{label: tempooPick("monk-fast（短对话 · 低延迟）：", "monk-fast (Low Latency): "), code: "monk → Solar Mini 4.5"},
			{label: tempooPick("monk-free（免费模型池）：", "monk-free (Free Tier): "), code: "Agnes · MiniMax auto-rotation"},
			{label: tempooPick("Monk Pro（按量旗舰池）：", "Monk Pro (Frontier PAYG): "), code: "monk-opus (3折) · monk-astra (5折) · monk-neon"},
			{label: tempooPick("控制台与 Pro 充值：", "Console & Pro Wallet: "), link: "monk.party/me/", url: monkAccountURL},
			{label: tempooPick("私藏 Skill 库：", "Curated Skill Library: "), link: "monk.party/skill/", url: monkSkillURL},
			{label: tempooPick("帮助中心与错误码：", "Help & Error Codes: "), link: "monk.party/help/", url: monkHelpURL},
		},
	)
}

// monkAboutEcosystemCard renders the Monk Universe ecosystem card on Settings → About.
func (a *App) monkAboutEcosystemCard(c *ui.Context, p *theme.Palette) {
	aboutCard(c.Key("monk-universe"), p, func() {
		aboutHeader(c, p, func() {
			ui.Icon(c, provMonkIcon).Size(16.25, 16.25).Shrink(0).TextColor(monkAccent(p))
		}, tempooPick("Monk 宇宙生态", "Monk Universe"), func() {
			aboutDesc(c, p, tempooPick(
				"Tempoo 是 Monk 宇宙的 macOS Harness 桌面端。同一把 sk-monk-* Key 可跨客户端、CLI 与菜单栏工具无缝互通。",
				"Tempoo is the macOS Agent Harness in the Monk Universe. Use one sk-monk-* key across Tempoo, monk-pi, and MonkBar.",
			))
		})
		aboutSection(c, func() {
			type ecoLink struct{ key, label, url string }
			links := []ecoLink{
				{"home", tempooPick("Monk 官网 & 月卡 (monk.party)", "Monk Home (monk.party)"), monkHomeURL},
				{"universe", tempooPick("Monk 宇宙星图 (universe.monk.party)", "Monk Universe Map"), monkUniverseURL},
				{"pro", tempooPick("控制台 & Monk Pro 钱包", "Console & Pro Wallet"), monkProURL},
				{"skill", tempooPick("私藏 Skill 库", "Skill Library"), monkSkillURL},
				{"learn", tempooPick("Monk 学院 & 术语词典", "Monk Academy"), monkLearnURL},
				{"pi", "monk-pi (CLI)", monkPiURL},
				{"bar", "MonkBar (macOS Menu Bar)", monkBarURL},
			}
			ui.Row(c).Wrap().Gap(sgInlineX).Children(func() {
				for _, l := range links {
					if sButton(c.Key("eco-"+l.key), p, btnOutlineSm, l.label, false).Clicked() {
						openExternal(l.url)
					}
				}
			})
		})
	})
}
