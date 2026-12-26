package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type monkLocalPrefs struct {
	ProAlertCNY         float64 `json:"proAlertCNY"`
	NewChatMonthlyGuard *bool   `json:"newChatMonthlyGuard,omitempty"`
}

const monkDefaultProAlertCNY = 10

var (
	monkPrefsMu     sync.Mutex
	monkPrefsLoaded bool
	monkPrefs       = monkLocalPrefs{ProAlertCNY: monkDefaultProAlertCNY}
	monkPrefsPath   = func() string {
		dir := sidecar.DataDir()
		if dir == "" {
			return ""
		}
		return filepath.Join(dir, "tempoo-monk-prefs.json")
	}
)

func monkGetProAlertCNY() float64 {
	monkPrefsMu.Lock()
	defer monkPrefsMu.Unlock()
	if !monkPrefsLoaded {
		monkPrefsLoaded = true
		if p := monkPrefsPath(); p != "" {
			if raw, err := os.ReadFile(p); err == nil {
				var loaded monkLocalPrefs
				if json.Unmarshal(raw, &loaded) == nil && loaded.ProAlertCNY >= 0 {
					monkPrefs = loaded
				}
			}
		}
	}
	return monkPrefs.ProAlertCNY
}

func monkSetProAlertCNY(v float64) {
	if v < 0 {
		v = 0
	}
	monkPrefsMu.Lock()
	monkPrefsLoaded = true
	monkPrefs.ProAlertCNY = v
	path := monkPrefsPath()
	data, err := json.MarshalIndent(monkPrefs, "", "  ")
	monkPrefsMu.Unlock()
	if err == nil && path != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, data, 0o600)
	}
}

// monkGetNewChatMonthlyGuard reports whether starting a new chat should
// automatically reset a pay-as-you-go Monk Pro model back to the monthly combo.
// Defaults to true to prevent accidental Pro wallet spend on casual chats.
func monkGetNewChatMonthlyGuard() bool {
	_ = monkGetProAlertCNY() // ensures prefs loaded
	monkPrefsMu.Lock()
	defer monkPrefsMu.Unlock()
	if monkPrefs.NewChatMonthlyGuard == nil {
		return true
	}
	return *monkPrefs.NewChatMonthlyGuard
}

func monkSetNewChatMonthlyGuard(v bool) {
	_ = monkGetProAlertCNY()
	monkPrefsMu.Lock()
	monkPrefsLoaded = true
	val := v
	monkPrefs.NewChatMonthlyGuard = &val
	path := monkPrefsPath()
	data, err := json.MarshalIndent(monkPrefs, "", "  ")
	monkPrefsMu.Unlock()
	if err == nil && path != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, data, 0o600)
	}
}

// monkApplyNewChatMonthlyGuard resets the new-chat draft model from a Monk Pro
// model back to a monthly combo when the guard preference is enabled.
func (a *App) monkApplyNewChatMonthlyGuard() {
	if !monkGetNewChatMonthlyGuard() {
		return
	}
	cur := a.pickModelFor("")
	if !isMonkProModelKey(cur) {
		return
	}
	if monthly := monkPreferredMonthlyModel(a.cmp.models, cur); monthly != "" {
		a.draftModel = monthly
	}
}

// monkWalletBelowThreshold reports whether the cached Monk Pro wallet balance
// is at or below the user's configured CNY alert line (0 disables alerts).
func monkWalletBelowThreshold(me *monkMeSummary, thresholdCNY float64) bool {
	if me == nil || !me.HasWallet || thresholdCNY <= 0 {
		return false
	}
	if me.HasWalletCNY {
		return me.WalletCNY <= thresholdCNY
	}
	if me.HasWalletUSD {
		return me.WalletUSD*7.2 <= thresholdCNY
	}
	return false
}

// monk_status_pill.go renders an ultra-clean 22px Monk status/wallet pill in
// the shared sidebar footer (sbFooterPad) ONLY when Monk is configured.
// Non-Monk users see nothing (0px) and incur zero network requests.

type monkPillState struct {
	open bool
	pres presence

	mu         sync.Mutex
	credAsked  bool
	credAt     time.Time
	credProvID string
	credRoot   string
	credKey    string
}

var monkPills = map[*App]*monkPillState{}

func (a *App) monkPill() *monkPillState {
	st := monkPills[a]
	if st == nil {
		st = &monkPillState{}
		monkPills[a] = st
	}
	return st
}

// monkConfiguredProviderID returns the provider ID of an active Monk provider
// if one is present in the loaded model lists, else "".
func (a *App) monkConfiguredProviderID() string {
	for i := range a.cmp.models {
		if m := &a.cmp.models[i]; isMonkCmpModel(m) {
			if m.ProviderID != "" {
				return m.ProviderID
			}
			return "monk"
		}
	}
	for _, m := range a.models {
		if m.ProviderID == "monk" || m.ProviderIcon == provMonkIconID {
			if m.ProviderID != "" {
				return m.ProviderID
			}
			return "monk"
		}
	}
	return ""
}

// monkPillEnsureTelemetry lazily resolves the Monk provider's baseURL & apiKey
// via ProvList once (5m TTL) and refreshes monkLive (/v1/status & /v1/me).
func (a *App) monkPillEnsureTelemetry(provID string, force bool) {
	if a.client == nil || !a.connected {
		return
	}
	st := a.monkPill()
	st.mu.Lock()
	needCred := force || (!st.credAsked && st.credRoot == "") || time.Since(st.credAt) >= monkStatusStale
	root, key := st.credRoot, st.credKey
	if needCred && !st.credAsked {
		st.credAsked = true
	} else if needCred && !force {
		needCred = false
	}
	st.mu.Unlock()

	if !needCred {
		if root != "" {
			a.monkLiveFetchRoot(root, key, force)
		}
		return
	}

	cl, ctx := a.client, a.ctx
	go func() {
		ps, err := cl.ProvList(ctx)
		var foundRoot, foundKey, foundID string
		if err == nil {
			for i := range ps {
				if isMonkProv(&ps[i]) && ps[i].Enabled {
					foundID = ps[i].ID
					foundRoot = monkAPIRoot(ps[i].BaseURL)
					foundKey = strings.TrimSpace(ps[i].APIKey)
					break
				}
			}
		}
		st.mu.Lock()
		st.credAsked = false
		st.credAt = time.Now()
		if foundRoot != "" {
			st.credProvID = foundID
			st.credRoot = foundRoot
			st.credKey = foundKey
		} else if st.credRoot == "" {
			st.credProvID = provID
			st.credRoot = monkAPIRoot(monkGatewayBaseURL)
		}
		r, k := st.credRoot, st.credKey
		st.mu.Unlock()

		a.monkLiveFetchRoot(r, k, force)
	}()
}

// monkPillSummary chooses the single highest-signal metric for the 22px pill:
// Pro wallet balance > expiry warning (<=5d) > degraded/down anomaly > quiet icon-only.
func monkPillSummary(st *monkStatusResp, me *monkMeSummary, activeModelID string) (label, alertStatus string, accentIcon bool) {
	return monkPillSummaryWithThreshold(st, me, activeModelID, monkGetProAlertCNY())
}

func monkPillSummaryWithThreshold(st *monkStatusResp, me *monkMeSummary, activeModelID string, alertCNY float64) (label, alertStatus string, accentIcon bool) {
	if st != nil {
		ov := strings.ToLower(strings.TrimSpace(st.Overall))
		if ov == "down" || ov == "degraded" {
			alertStatus = ov
		}
	}
	accentIcon = isMonkProModelID(activeModelID) || (me != nil && me.HasWallet)
	lowWallet := monkWalletBelowThreshold(me, alertCNY)
	if lowWallet && alertStatus == "" {
		alertStatus = "degraded"
	}

	switch {
	case me != nil && me.HasDaysLeft && me.DaysLeft <= 0:
		return tempooPick("已到期", "Expired"), "down", false
	case me != nil && me.HasDaysLeft && me.DaysLeft <= 5:
		return fmt.Sprintf(tempooPick("剩%d天", "%dd"), me.DaysLeft), "degraded", accentIcon
	case me != nil && me.HasWallet && me.WalletShort != "":
		return me.WalletShort, alertStatus, true
	case alertStatus != "":
		return "Monk", alertStatus, false
	default:
		return "", "", accentIcon
	}
}

func (a *App) monkActiveModelID() string {
	cur := a.pickModel()
	if i := strings.IndexByte(cur, ':'); i >= 0 {
		return cur[i+1:]
	}
	return cur
}

// monkFooterPill renders the subtle Monk status/wallet pill in sbFooterPad.
func (a *App) monkFooterPill(c *ui.Context, p *theme.Palette) {
	provID := a.monkConfiguredProviderID()
	if provID == "" {
		return
	}
	a.monkPillEnsureTelemetry(provID, false)

	monkLive.mu.Lock()
	loading := monkLive.loading
	st := monkLive.status
	me := monkLive.me
	monkLive.mu.Unlock()

	label, alertStatus, accentIcon := monkPillSummary(st, me, a.monkActiveModelID())
	ps := a.monkPill()

	tip := "Monk"
	if me != nil && me.WalletLine != "" {
		tip = tempooPick("Monk Pro 钱包 ", "Monk Pro ") + me.WalletLine
	} else if me != nil && me.PlanLine != "" {
		tip = "Monk · " + me.PlanLine
	}

	b := ui.ButtonBase(c.Key("monk-foot-pill")).Height(22).Radius(radiusMd).
		Padding(0, 6).Gap(4).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(tip).Tooltip(tip)
	if label == "" && alertStatus == "" {
		b.Padding(0, 5)
	}
	if b.Hovered() || ps.open {
		b.Background(rowHover(p))
	}
	iconColor := p.MutedForeground
	if accentIcon || b.Hovered() || ps.open {
		iconColor = monkAccent(p)
	}
	b.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Icon(c, provMonkIcon).Size(11.5, 11.5).Shrink(0).TextColor(iconColor)
		if alertStatus != "" {
			ui.Box(c).Size(5, 5).Radius(999).Shrink(0).Background(monkStatusDotColor(p, alertStatus))
		}
		if label != "" {
			fg := p.MutedForeground
			if b.Hovered() || ps.open {
				fg = p.Foreground
			}
			if alertStatus == "down" {
				fg = p.Destructive
			} else if alertStatus == "degraded" && (strings.HasPrefix(label, "剩") || strings.HasSuffix(label, "d")) {
				fg = monkAmber
			}
			ui.Text(c, label).FontSize(11).FontWeight(500).LineHeight(1.2).FontFeatures("tnum").TextColor(fg).NoWrap()
		}
	})
	if b.Clicked() {
		ps.open = !ps.open
		if ps.open {
			a.monkPillEnsureTelemetry(provID, false)
		}
	}

	a.monkFooterPopover(c, p, b, ps, provID, loading, st, me)
}

func (a *App) monkFooterPopover(c *ui.Context, p *theme.Palette, anchor ui.Element, ps *monkPillState, provID string, loading bool, st *monkStatusResp, me *monkMeSummary) {
	open := ps.open
	shown := ps.pres.shown(open)
	if !shown {
		return
	}
	ui.PopoverBase(c.Key("monk-foot-pop"), anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 6, 0)
		menuPanel(panel, p, 248).Padding(10)
		ps.pres.menuPop(panel, open, 0, slide, 0, 1)
		panel.Children(func() {
			ui.Column(c).Gap(8).Children(func() {
				// Header
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(5.5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, provMonkIcon).Size(12.5, 12.5).Shrink(0).TextColor(monkAccent(p))
						ui.Text(c, "Monk").FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.PopoverForeground)
						if st != nil && st.Overall != "" && !strings.EqualFold(st.Overall, "ok") {
							dotCol := monkStatusDotColor(p, st.Overall)
							ui.Box(c).Size(5.5, 5.5).Radius(999).Background(dotCol)
							ui.Text(c, strings.ToLower(st.Overall)).FontSize(10.5).FontWeight(500).TextColor(dotCol)
						}
					})
					rb := ui.ButtonBase(c.Key("pop-refresh")).Size(20, 20).Radius(radiusSm).
						Justify(ui.Center).AlignItems(ui.Center).Label("Refresh").Disabled(loading)
					if rb.Hovered() && !loading {
						rb.Background(rowHover(p))
					}
					rb.Children(func() {
						if loading {
							provSpinner(c, rb, brOaIRefreshCw, 11, p.MutedForeground)
						} else {
							ui.Icon(c, brOaIRefreshCw).Size(11, 11).TextColor(p.MutedForeground)
						}
					})
					if rb.Clicked() {
						a.monkPillEnsureTelemetry(provID, true)
					}
				})

				// Active model routing & fallback clarity
				if activeID := a.monkActiveModelID(); monkModelRouteSummary(activeID) != "" {
					ui.Column(c.Key("pop-route")).Gap(2).Padding(6, 7).Radius(6).Background(p.Muted.Alpha(0.45)).Children(func() {
						ui.Text(c, tempooPick("当前路由 · ", "Active route · ")+activeID).
							FontSize(10.5).FontWeight(500).LineHeight(1.3).TextColor(p.PopoverForeground)
						ui.Text(c, monkModelRouteSummary(activeID)).
							FontSize(10.5).LineHeight(1.35).TextColor(p.MutedForeground).Wrap()
					})
				}

				// Account & Pro Wallet
				alertCNY := monkGetProAlertCNY()
				lowWallet := monkWalletBelowThreshold(me, alertCNY)
				if me != nil && (me.PlanLine != "" || me.WalletLine != "") {
					ui.Column(c.Key("pop-me")).Gap(3).Children(func() {
						if me.PlanLine != "" {
							ui.Text(c, me.PlanLine).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
						}
						if me.WalletLine != "" {
							ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tempooPick("Monk Pro 钱包", "Pro Wallet")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
								col := monkAccent(p)
								if lowWallet {
									col = monkAmber
								}
								ui.Text(c, me.WalletLine).FontSize(textXs).FontWeight(500).FontFeatures("tnum").LineHeight(lhXs).TextColor(col)
							})
						}
					})
				}

				// Pro low-balance alert threshold control
				if (me != nil && me.HasWallet) || isMonkProModelID(a.monkActiveModelID()) {
					ui.Column(c.Key("pop-budget")).Gap(4).Children(func() {
						ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tempooPick("Pro 余额提醒", "Pro alert")).FontSize(10.5).LineHeight(1.3).TextColor(p.MutedForeground)
							ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
								presets := []struct {
									val   float64
									label string
								}{
									{0, tempooPick("关", "Off")},
									{10, "¥10"},
									{30, "¥30"},
									{100, "¥100"},
								}
								for _, pr := range presets {
									on := alertCNY == pr.val
									pb := ui.ButtonBase(c.Key(pr.label)).Padding(1, 5).Radius(4).Label(pr.label)
									fg := p.MutedForeground
									if on {
										pb.Background(monkAccent(p).Alpha(0.16))
										fg = monkAccent(p)
									} else if pb.Hovered() {
										pb.Background(rowHover(p))
										fg = p.PopoverForeground
									}
									if pb.Clicked() {
										monkSetProAlertCNY(pr.val)
									}
									pb.Children(func() {
										ui.Text(c, pr.label).FontSize(10).FontWeight(500).LineHeight(1.3).TextColor(fg).NoWrap()
									})
								}
							})
						})
						if lowWallet {
							ui.Text(c, fmt.Sprintf(
								tempooPick("Pro 余额低于 ¥%.0f 提醒线，长程任务建议切回月卡组或先充值。", "Pro wallet is below ¥%.0f — switch to a monthly combo or top up."),
								alertCNY,
							)).FontSize(10.5).LineHeight(1.35).TextColor(monkAmber).Wrap()
						}
						guardOn := monkGetNewChatMonthlyGuard()
						ui.Row(c.Key("pop-monthly-guard")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tempooPick("新对话默认回月卡", "Monthly on new chat")).FontSize(10.5).LineHeight(1.3).TextColor(p.MutedForeground)
							lbl := tempooPick("已开", "On")
							fg := monkAccent(p)
							if !guardOn {
								lbl = tempooPick("已关", "Off")
								fg = p.MutedForeground
							}
							gb := ui.ButtonBase(c.Key("guard-tog")).Padding(1, 6).Radius(4).Label(lbl)
							if guardOn {
								gb.Background(monkAccent(p).Alpha(0.16))
							} else if gb.Hovered() {
								gb.Background(rowHover(p))
							}
							if gb.Clicked() {
								monkSetNewChatMonthlyGuard(!guardOn)
							}
							gb.Children(func() {
								ui.Text(c, lbl).FontSize(10).FontWeight(500).LineHeight(1.3).TextColor(fg).NoWrap()
							})
						})
					})
				}

				if me != nil && len(me.Notices) > 0 {
					for i, n := range me.Notices {
						ui.Text(c.Key(i), n).FontSize(textXs).LineHeight(lhXs).TextColor(monkAmber).Wrap()
					}
				}

				// 15m Model Health
				if st != nil && len(st.Models) > 0 {
					ui.Row(c.Key("pop-models")).Wrap().Gap(4).Children(func() {
						for _, m := range st.Models {
							dotCol := monkStatusDotColor(p, m.Status)
							ui.Row(c.Key("pm-"+m.ID)).Padding(1.5, 6).Gap(4.5).Radius(5).AlignItems(ui.Center).
								Background(p.Muted.Alpha(0.55)).Tooltip(monkStatusChipTip(m)).Children(func() {
								ui.Box(c).Size(5, 5).Radius(999).Background(dotCol)
								ui.Text(c, m.ID).FontSize(10.5).LineHeight(1.3).TextColor(p.PopoverForeground).NoWrap()
							})
						}
					})
				}

				// Quiet footer actions
				ui.Box(c).Height(1).FillWidth().Background(p.Border)
				ui.Row(c.Key("pop-acts")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6).Children(func() {
					if provTextLink(c.Key("skills"), p, tempooPick("技能市场", "Skills"), false).Clicked() {
						ps.open = false
						a.monkOpenSkillMarket()
					}
					if provTextLink(c.Key("console"), p, tempooPick("控制台", "Console"), true).Clicked() {
						ps.open = false
						openExternal(monkProURL)
					}
					if provTextLink(c.Key("settings"), p, tempooPick("设置", "Settings"), false).Clicked() {
						ps.open = false
						a.monkOpenProviderSettings(provID)
					}
				})
			})
		})
	})
	if open && !shown {
		ps.open = false
	}
}

func (a *App) monkOpenSkillMarket() {
	a.openSettingsTab("skills", "")
	st := pageState[skState](&a.sw, "skills")
	st.marketTab = true
	if !st.market.asked {
		st.market.asked = true
		a.monkSkillLoadCatalog(&st.market, false)
	}
}

func (a *App) monkOpenProviderSettings(provID string) {
	if provID == "" {
		provID = "monk"
	}
	st := a.provState()
	st.active, st.activeInit = provID, true
	a.showSettings("providers", "")
}
