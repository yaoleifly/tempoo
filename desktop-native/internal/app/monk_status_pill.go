package app

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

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
	if st != nil {
		ov := strings.ToLower(strings.TrimSpace(st.Overall))
		if ov == "down" || ov == "degraded" {
			alertStatus = ov
		}
	}
	accentIcon = isMonkProModelID(activeModelID) || (me != nil && me.HasWallet)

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

				// Account & Pro Wallet
				if me != nil && (me.PlanLine != "" || me.WalletLine != "") {
					ui.Column(c.Key("pop-me")).Gap(3).Children(func() {
						if me.PlanLine != "" {
							ui.Text(c, me.PlanLine).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
						}
						if me.WalletLine != "" {
							ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tempooPick("Monk Pro 钱包", "Pro Wallet")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
								ui.Text(c, me.WalletLine).FontSize(textXs).FontWeight(500).FontFeatures("tnum").LineHeight(lhXs).TextColor(monkAccent(p))
							})
						}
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
				ui.Row(c.Key("pop-acts")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					if provTextLink(c.Key("console"), p, tempooPick("控制台与充值", "Console & Top up"), true).Clicked() {
						ps.open = false
						openExternal(monkProURL)
					}
					if provTextLink(c.Key("settings"), p, tempooPick("Monk 设置", "Monk Settings"), false).Clicked() {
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

func (a *App) monkOpenProviderSettings(provID string) {
	if provID == "" {
		provID = "monk"
	}
	st := a.provState()
	st.active, st.activeInit = provID, true
	a.showSettings("providers", "")
}
