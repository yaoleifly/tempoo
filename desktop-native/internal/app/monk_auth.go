package app

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// monk_auth.go implements one-click Monk account connection via tempoo://auth
// with cryptographic state verification so untrusted webpages cannot silently
// overwrite an API key.

const (
	monkAuthConnectURL = "https://monk.party/me/?client=tempoo"
	monkAuthStateTTL   = 10 * time.Minute
)

var monkAuthState struct {
	mu      sync.Mutex
	pending string
	at      time.Time
}

var monkAuthOpenExternal = openExternal

func monkAuthGenerateState() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}

// monkAuthBuildURL creates a fresh state nonce and returns the monk.party/me/
// authorization URL for Tempoo.
func monkAuthBuildURL() string {
	state := monkAuthGenerateState()
	monkAuthState.mu.Lock()
	monkAuthState.pending = state
	monkAuthState.at = time.Now()
	monkAuthState.mu.Unlock()
	return monkAuthConnectURL + "&state=" + url.QueryEscape(state)
}

// monkAuthConsumeState validates and consumes a pending state nonce.
func monkAuthConsumeState(got string) bool {
	got = strings.TrimSpace(got)
	if got == "" {
		return false
	}
	monkAuthState.mu.Lock()
	defer monkAuthState.mu.Unlock()
	if monkAuthState.pending == "" || time.Since(monkAuthState.at) > monkAuthStateTTL {
		monkAuthState.pending = ""
		return false
	}
	if got != monkAuthState.pending {
		return false
	}
	monkAuthState.pending = ""
	return true
}

func monkAuthAllowedBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "monk.party" || strings.HasSuffix(host, ".monk.party") {
		return strings.TrimRight(raw, "/")
	}
	return ""
}

func (a *App) monkAuthStart() {
	monkAuthOpenExternal(monkAuthBuildURL())
}

// monkQuickSetupConnectRow renders a calm one-click Monk account connect row
// above the API key paste field on the empty home quick-setup card.
func (a *App) monkQuickSetupConnectRow(c *ui.Context, p *theme.Palette, st *frQsState) {
	ui.Row(c.Key("qs-monk-oauth")).Height(44).Padding(0, 6.5, 0, 13).Gap(9.75).AlignItems(ui.Center).
		Radius(swCardRadius).Border(1, monkAccent(p).Alpha(0.32)).Background(monkAccent(p).Alpha(0.05)).Children(func() {
		ui.Icon(c, provMonkIcon).Size(16, 16).Shrink(0).TextColor(monkAccent(p))
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, tempooPick("Monk 账号一键连接", "Connect Monk Account")).
				FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).NoWrap()
			ui.Text(c, tempooPick("浏览器确认后自动回填，免复制 Key", "Authorize in browser without copying keys")).
				FontSize(11).LineHeight(1.25).TextColor(p.MutedForeground).NoWrap()
		})
		if st.busy == "monk" {
			ui.Spinner(c).FontSize(textSm).TextColor(monkAccent(p)).Margin(0, 9.75)
			return
		}
		if sButton(c.Key("qs-monk-signin"), p, btnPrimary, tempooPick("一键连接", "Connect"), st.busy != "").Clicked() && st.busy == "" {
			a.monkAuthStart()
		}
	})
}

// monkDeliverAuthLink processes tempoo://auth?key=sk-monk-...&state=...
// Validated state nonces connect immediately; unsolicited deep links stage the
// key for explicit user confirmation instead of silently replacing credentials.
func (a *App) monkDeliverAuthLink(u *url.URL) {
	if u == nil {
		return
	}
	q := u.Query()
	key := strings.TrimSpace(q.Get("key"))
	if key == "" {
		key = strings.TrimSpace(q.Get("api_key"))
	}
	if !strings.HasPrefix(key, "sk-monk-") || len(key) < 16 {
		a.showToast(tempooPick("无效的 Monk 授权链接（需要 sk-monk-* Key）", "Invalid Monk auth link (expected sk-monk-* key)"))
		return
	}
	baseURL := monkAuthAllowedBaseURL(q.Get("base_url"))
	verified := monkAuthConsumeState(q.Get("state"))

	if !verified {
		a.cv.qs.key = key
		a.cv.qs.pick = "monk"
		a.cv.qs.err = ""
		if a.monkConfiguredProviderID() != "" {
			a.monkOpenProviderSettings(a.monkConfiguredProviderID())
		}
		a.showToast(tempooPick("已收到 Monk Key，请确认后点击连接", "Received Monk key — review and click Connect"))
		return
	}

	a.monkAuthApplyKey(key, baseURL)
}

func (a *App) monkAuthApplyKey(apiKey, baseURL string) {
	cl := a.client
	if cl == nil {
		a.cv.qs.key = apiKey
		a.cv.qs.pick = "monk"
		a.showToast(tempooPick("服务正在启动，已填入 Monk Key", "Server starting — Monk key prefilled"))
		return
	}
	st := &a.cv.qs
	st.busy, st.err = "monk", ""
	go func() {
		ps, err := cl.ProvList(a.ctx)
		if err == nil {
			for i := range ps {
				if isMonkProv(&ps[i]) {
					patch := map[string]any{"apiKey": apiKey, "enabled": true}
					if baseURL != "" {
						patch["baseUrl"] = baseURL
					}
					if _, uerr := cl.ProvUpdate(a.ctx, ps[i].ID, patch); uerr != nil {
						a.update(func() {
							st.busy = ""
							a.showToast(tempooPick("更新 Monk Key 失败：", "Failed to update Monk key: ") + uerr.Error())
						})
						return
					}
					a.update(func() {
						st.busy, st.key, st.pick = "", "", ""
						a.provModelsChanged()
						a.monkPillEnsureTelemetry(ps[i].ID, true)
						a.showToast(tempooPick("已通过 Monk 账号更新连接", "Monk account connected"))
					})
					return
				}
			}
		}

		// No Monk provider yet: create via standard quick-setup flow.
		d := provPredefByID("monk")
		if d == nil {
			a.update(func() {
				st.busy = ""
				a.showToast(tempooPick("未找到 Monk 预设配置", "Monk preset not found"))
			})
			return
		}
		cp := *d
		if baseURL != "" {
			cp.baseURL = baseURL
		}
		a.update(func() {
			a.frQsConnect(&cp, apiKey)
			a.showToast(tempooPick("正在连接 Monk 账号…", "Connecting Monk account…"))
		})
	}()
}
