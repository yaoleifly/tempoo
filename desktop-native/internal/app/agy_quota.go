package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// agyQuotaState is what `agy usage` last said: each model group's
// five-hour and weekly limits, shown under an Antigravity ACP provider as
// the Claude Pro/Max card shows its quota (Discord: GuanM).
type agyQuotaState struct {
	asked   bool
	loading bool
	failed  bool
	windows []api.AgyUsageWindow
}

// isAgyACP is electron/acp-launch.ts isAgyCommand: agy itself (agy acp) or
// the older agy-acp adapter.
func isAgyACP(command string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(command, `\`, "/")))
	for _, ext := range []string{".cmd", ".exe", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base == "agy" || base == "agy-acp"
}

func (a *App) agyQuotaFetch(s *agyQuotaState) {
	if a.client == nil || s.loading {
		return
	}
	s.asked, s.loading = true, true
	client, ctx := a.client, a.ctx
	go func() {
		w, err := client.AgyUsage(ctx)
		a.update(func() {
			s.loading = false
			s.failed = err != nil || len(w) == 0
			if !s.failed {
				s.windows = w
			}
		})
	}()
}

// agyQuotaWindowLabel names a row: "Gemini Models · 5-hour".
func agyQuotaWindowLabel(w api.AgyUsageWindow) string {
	win := w.Window
	switch win {
	case "fiveHour":
		win = brOaClT("fiveHour", "5-hour")
	case "weekly":
		win = brOaClT("weekly", "Weekly")
	}
	return w.Group + " · " + win
}

func (a *App) agyQuotaBox(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	if prov == nil || !isAgyACP(prov.AcpCommand) {
		return
	}
	s := &st.agyQuota
	if !s.asked {
		a.agyQuotaFetch(s)
	}
	brOaBox(c.Key("agy-quota"), p, false, 9.75, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, brOaClT("usageQuota", "Usage Quota")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
			rb := ui.ButtonBase(c.Key("refresh")).Size(22.75, 22.75).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("common.refresh", "Refresh")).Disabled(s.loading)
			if rb.Hovered() && !s.loading {
				rb.Background(rowHover(p))
			}
			if s.loading {
				rb.Opacity(0.5)
			}
			rb.Children(func() {
				if s.loading {
					provSpinner(c, rb, brOaIRefreshCw, 11.375, p.Foreground)
				} else {
					ui.Icon(c, brOaIRefreshCw).Size(11.375, 11.375).TextColor(p.Foreground)
				}
			})
			if rb.Clicked() {
				a.agyQuotaFetch(s)
			}
		})
		switch {
		case len(s.windows) > 0:
			ui.Column(c.Key("rows")).Gap(sgCardListGap).Children(func() {
				for i, w := range s.windows {
					used := 100 - max(0, min(100, w.Remaining))
					ui.Column(c.Key(fmt.Sprint("q", i))).Gap(sgTight).Children(func() {
						ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
							ui.Text(c, agyQuotaWindowLabel(w)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
							ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
								ui.Text(c, brOaClT("left", "{{pct}} left", "pct", brOaPct(w.Remaining))).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground)
								if w.ResetsAt != "" {
									ui.Text(c, brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(w.ResetsAt, time.Now()))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
								}
							})
						})
						frac := float32(1 - used/100) // filled to what is left, as the label reads
						ui.Row(c).Height(6.5).Radius(999).Background(p.Primary.Alpha(0.2)).Clip().Children(func() {
							ui.Box(c).Height(6.5).Grow(frac).Background(brOaQuotaColor(used))
							ui.Box(c).Height(6.5).Grow(1 - frac)
						})
					})
				}
			})
		case s.loading:
			r := ui.Row(c.Key("qload")).Padding(sgIconX, 0).Gap(sgIconX).AlignItems(ui.Center)
			r.Children(func() {
				provSpinner(c, r, brOaILoaderCircle, 13, p.MutedForeground)
				ui.Text(c, brOaClT("loadingQuota", "Loading quota...")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		default:
			ui.Text(c.Key("qfail"), brOaClT("agyQuotaFailed", "Couldn't read agy usage.")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Padding(sgTextY, 0).Wrap()
		}
	})
}

// ccQuotaState is the Claude Pro/Max quota shown under a Claude Code ACP
// provider: Claude Code signs in with the same account, and the quota
// endpoint reads the CLI's login first (Discord: xiaoyumuxi).
type ccQuotaState struct {
	asked   bool
	loading bool
	quota   *api.BrOaClaudeQuota
}

var claudeCodeACPRe = lazyre.New(`(?i)claude-(?:code|agent)-acp|acp-extension-claude`)

// isClaudeCodeACP is electron/acp-context-window.ts isClaudeCodeAcp.
func isClaudeCodeACP(command string, args []string) bool {
	if command == "claude-code-acp" {
		return true
	}
	return claudeCodeACPRe.MatchString(strings.Join(append([]string{command}, args...), " "))
}

func (a *App) ccQuotaFetch(s *ccQuotaState) {
	if a.client == nil || s.loading {
		return
	}
	s.asked, s.loading = true, true
	client, ctx := a.client, a.ctx
	go func() {
		q, err := client.BrOaClaudeQuotaGet(ctx)
		a.update(func() {
			s.loading = false
			s.quota = nil
			if err == nil && (q.FiveHour != nil || q.SevenDay != nil) {
				s.quota = &q
			}
		})
	}()
}

func (a *App) ccQuotaBox(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	if prov == nil || !isClaudeCodeACP(prov.AcpCommand, prov.AcpArgs) {
		return
	}
	s := &st.ccQuota
	if !s.asked {
		a.ccQuotaFetch(s)
	}
	brOaClQuotaBox(c.Key("cc-quota"), p, s.quota, s.loading, func() { a.ccQuotaFetch(s) })
}
