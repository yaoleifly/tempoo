package app

import (
	"context"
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

// Monk Universe URLs & palette accents aligned with https://monk.party/.
const (
	monkHomeURL     = "https://monk.party/"
	monkUniverseURL = "https://universe.monk.party/"
	monkProURL      = "https://monk.party/me/#pro"
	monkHelpURL     = "https://monk.party/help/"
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

// tempooHeroIcon returns the Tempoo portrait icon (backed by theme.AlmaIcon).
func tempooHeroIcon() ui.ImageSource {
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
		"Monk 宇宙 · macOS Agent Harness",
		"Tempoo · macOS Agent Harness",
	)
}

func tempooServerStartingText() string {
	return tempooPick("正在启动 Tempoo 服务…", "Starting Tempoo server…")
}

func tempooQuickSetupTitle() string {
	return tempooPick("粘贴 Monk 或任意模型的 API Key", "Paste a Monk or provider API key")
}

func tempooQuickSetupPlaceholder() string {
	return tempooPick("粘贴 sk-monk-* 或其他 API Key", "Paste sk-monk-* or any API key")
}

func monkProviderDesc() string {
	return tempooPick(
		"Monk 融合模型 API（monk.party）— 同一把 Key 通调月卡容灾链与 Monk Pro 旗舰池。",
		"Monk fusion API (monk.party) — Monthly fallback chains and Monk Pro frontier pool on one key.",
	)
}

func tempooAboutDescription() string {
	return tempooPick(
		"Tempoo 是 Monk 宇宙生态的 macOS AI Agent Harness 客户端，基于 MIT 开源项目 Alma（<author>yetone</author>）构建。",
		"Tempoo is the macOS AI Agent Harness client in the Monk Universe, built on MIT-licensed Alma by <author>yetone</author>.",
	)
}

// monkTextLink renders a compact external text link button.
func monkTextLink(c *ui.Context, p *theme.Palette, label string, underline bool) ui.Element {
	b := ui.ButtonBase(c).Padding(0, 1).Radius(4).AlignItems(ui.Center).Label(label)
	fg := monkAccent(p)
	if b.Hovered() {
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	t := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
	if underline || b.Hovered() {
		t.Underline()
	}
	return b.Children(func() { _ = t })
}

// monkQuickSetupLinks renders compact, quiet Monk links beneath the home quick-setup input.
func (a *App) monkQuickSetupLinks(c *ui.Context, p *theme.Palette) {
	ui.Row(c.Key("monk-qs-links")).AlignSelf(ui.Center).AlignItems(ui.Center).Wrap().Gap(8).Margin(2, 0, 0, 0).Children(func() {
		ui.Icon(c, provMonkIcon).Size(12, 12).Shrink(0).TextColor(monkAccent(p))
		if monkTextLink(c.Key("get-key"), p, tempooPick("获取 Monk Key", "Get Monk Key"), true).Clicked() {
			openExternal(monkHomeURL)
		}
		ui.Text(c, "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		if monkTextLink(c.Key("universe"), p, tempooPick("Monk 宇宙", "Monk Universe"), true).Clicked() {
			openExternal(monkUniverseURL)
		}
	})
}

// ---- Live Monk /v1/status & /v1/me telemetry ----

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
	PlanLine     string
	DaysLeft     int
	HasDaysLeft  bool
	WalletLine   string
	WalletShort  string
	WalletCNY    float64
	HasWalletCNY bool
	WalletUSD    float64
	HasWalletUSD bool
	HasWallet    bool
	Notices      []string
}

type monkLiveState struct {
	mu      sync.Mutex
	at      time.Time
	loading bool
	keyHash string
	root    string
	err     string
	status  *monkStatusResp
	me      *monkMeSummary
}

const monkStatusStale = 5 * time.Minute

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
		if days, ok := monkAnyNumber(plan, "days_left", "daysLeft", "remaining_days"); ok {
			s.DaysLeft = int(math.Ceil(days))
			s.HasDaysLeft = true
		}
		if exp := monkAnyString(plan, "expires_at", "expiresAt", "expiry"); exp != "" {
			if !s.HasDaysLeft {
				if t, err := time.Parse(time.RFC3339, exp); err == nil {
					s.DaysLeft = int(math.Ceil(time.Until(t).Hours() / 24))
					s.HasDaysLeft = true
				}
			}
			if len(exp) >= 10 {
				exp = exp[:10]
			}
			parts = append(parts, tempooPick("到期 ", "Expires ")+exp)
		} else if s.HasDaysLeft {
			parts = append(parts, fmt.Sprintf(tempooPick("剩余 %d 天", "%d days left"), s.DaysLeft))
		}
		if len(parts) > 0 {
			s.PlanLine = strings.Join(parts, " · ")
		}
	}

	// Monk Pro wallet summary (kept under key "opus" per monk.party openapi.json)
	if opus, ok := raw["opus"].(map[string]any); ok {
		if cny, ok := monkAnyNumber(opus, "balance_cny", "balanceCny", "balance"); ok {
			s.HasWallet = true
			s.HasWalletCNY = true
			s.WalletCNY = cny
			s.WalletLine = fmt.Sprintf("¥%.2f", cny)
			s.WalletShort = monkFormatShortCNY(cny)
			if usd, ok := monkAnyNumber(opus, "balance_usd", "balanceUsd"); ok {
				s.HasWalletUSD = true
				s.WalletUSD = usd
				s.WalletLine += fmt.Sprintf(" ($%.2f)", usd)
			}
		} else if usd, ok := monkAnyNumber(opus, "balance_usd", "balanceUsd"); ok {
			s.HasWallet = true
			s.HasWalletUSD = true
			s.WalletUSD = usd
			s.WalletLine = fmt.Sprintf("$%.2f", usd)
			s.WalletShort = fmt.Sprintf("$%.2f", usd)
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

func monkFormatShortCNY(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.005 {
		return fmt.Sprintf("¥%.0f", v)
	}
	return fmt.Sprintf("¥%.1f", v)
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

// monkLiveModelHealth returns the cached 15m status ("ok", "degraded", "down")
// for a Monk model ID, or "" if unknown.
func monkLiveModelHealth(id string) string {
	monkLive.mu.Lock()
	st := monkLive.status
	monkLive.mu.Unlock()
	if st == nil {
		return ""
	}
	for _, m := range st.Models {
		if m.ID == id {
			return strings.ToLower(strings.TrimSpace(m.Status))
		}
	}
	return ""
}

func (a *App) monkLiveFetchRoot(root, key string, force bool) {
	monkLive.mu.Lock()
	if monkLive.loading {
		monkLive.mu.Unlock()
		return
	}
	root = monkAPIRoot(root)
	key = strings.TrimSpace(key)
	if !force && time.Since(monkLive.at) < monkStatusStale && monkLive.keyHash == key && monkLive.root == root && (monkLive.status != nil || monkLive.err != "") {
		monkLive.mu.Unlock()
		return
	}
	monkLive.loading = true
	prevKey := monkLive.keyHash
	if key == "" || key != prevKey {
		monkLive.me = nil
	}
	monkLive.keyHash = key
	monkLive.root = root
	monkLive.mu.Unlock()

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, stErr := fetchMonkStatus(ctx, root)
		var me *monkMeSummary
		var meErr error
		if key != "" {
			me, meErr = fetchMonkMe(ctx, root, key)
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
			monkLiveApplyMe(&monkLive, key, me, meErr)
			monkLive.mu.Unlock()
		})
	}()
}

// monkLiveApplyMe updates cached /v1/me data without wiping a valid wallet
// summary on transient network errors for the same key.
func monkLiveApplyMe(ls *monkLiveState, key string, me *monkMeSummary, meErr error) {
	if key == "" {
		ls.me = nil
		return
	}
	if meErr == nil {
		ls.me = me
	}
}

func (a *App) monkLiveFetch(prov *api.ProvConfig, force bool) {
	if prov == nil {
		return
	}
	a.monkLiveFetchRoot(prov.BaseURL, prov.APIKey, force)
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

func monkStatusChipTip(m monkStatusModel) string {
	tip := m.ID + " · " + strings.ToLower(m.Status)
	if m.SuccessRate15m != nil && m.Samples15m > 0 {
		tip += fmt.Sprintf(" (%.0f%% / 15m, %d)", math.Round(*m.SuccessRate15m*100), m.Samples15m)
	}
	return tip
}

// monkStatusBox renders compact live /v1/status & /v1/me info inside the Monk provider card.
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

	sgCardBox(c.Key("monk-live"), p).Padding(sgCardPadY, sgCardPadX).Gap(sgCardListGap).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, provMonkIcon).Size(13, 13).Shrink(0).TextColor(monkAccent(p))
				ui.Text(c, tempooPick("Monk 账户与节点", "Monk Account & Health")).
					FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if st != nil && st.Overall != "" && !strings.EqualFold(st.Overall, "ok") {
					dotCol := monkStatusDotColor(p, st.Overall)
					ui.Box(c).Size(6, 6).Radius(999).Background(dotCol)
					ui.Text(c, strings.ToLower(st.Overall)).FontSize(10.5).FontWeight(500).TextColor(dotCol)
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
					ui.Icon(c, brOaIRefreshCw).Size(11.375, 11.375).TextColor(p.MutedForeground)
				}
			})
			if rb.Clicked() {
				a.monkLiveFetch(prov, true)
			}
		})

		if me != nil && (me.PlanLine != "" || me.WalletLine != "") {
			ui.Row(c.Key("me")).Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
				if me.PlanLine != "" {
					ui.Text(c, me.PlanLine).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
				}
				if me.WalletLine != "" {
					ui.Row(c.Key("wallet")).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tempooPick("Pro 钱包 ", "Pro ")+me.WalletLine).FontSize(textXs).LineHeight(lhXs).TextColor(monkAccent(p))
						if monkTextLink(c.Key("topup"), p, tempooPick("充值", "Top up"), false).Clicked() {
							openExternal(monkProURL)
						}
					})
				}
			})
		}
		if me != nil && len(me.Notices) > 0 {
			for i, n := range me.Notices {
				ui.Text(c.Key(i), n).FontSize(textXs).LineHeight(lhXs).TextColor(monkAmber).Wrap()
			}
		}

		if errText != "" && st == nil {
			ui.Text(c, tempooPick("暂未连上状态接口：", "Status unavailable: ")+errText).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
			return
		}
		if st == nil {
			ui.Text(c, tempooPick("正在获取节点状态…", "Checking model health…")).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			return
		}

		ui.Row(c.Key("models")).Wrap().Gap(5).Children(func() {
			for _, m := range st.Models {
				dotCol := monkStatusDotColor(p, m.Status)
				ui.Row(c.Key("m-"+m.ID)).Padding(2, 7).Gap(5).Radius(6).AlignItems(ui.Center).
					Background(p.Muted.Alpha(0.55)).Tooltip(monkStatusChipTip(m)).Children(func() {
					ui.Box(c).Size(5.5, 5.5).Radius(999).Background(dotCol)
					ui.Text(c, m.ID).FontSize(11).LineHeight(1.3).TextColor(p.Foreground).NoWrap()
				})
			}
		})
	})
}

// monkAboutEcosystemCard renders a calm Monk Universe group on Settings → About.
func (a *App) monkAboutEcosystemCard(c *ui.Context, p *theme.Palette) {
	sGroup(c.Key("monk-universe"), p, tempooPick("Monk 宇宙", "Monk Universe"), func() {
		sRowOf(c.Key("monk-eco-links"), p, sRowSpec{
			title: tempooPick("Monk 生态入口", "Monk Ecosystem"),
			desc: tempooPick(
				"同一把 sk-monk-* Key 可在 Tempoo 与 Monk 生态工具间互通。",
				"Use one sk-monk-* key across Tempoo and Monk Universe tools.",
			),
			below: func() {
				type ecoLink struct{ key, label, url string }
				links := []ecoLink{
					{"home", "monk.party", monkHomeURL},
					{"universe", tempooPick("Monk 宇宙星图", "Monk Universe"), monkUniverseURL},
					{"pro", tempooPick("控制台 & Pro 钱包", "Console & Pro Wallet"), monkProURL},
					{"help", tempooPick("帮助文档", "Docs"), monkHelpURL},
				}
				ui.Row(c).Wrap().Gap(sgInlineX).Children(func() {
					for _, l := range links {
						if sButton(c.Key("eco-"+l.key), p, btnOutlineSm, l.label, false).Clicked() {
							openExternal(l.url)
						}
					}
				})
			},
		})
	})
}
