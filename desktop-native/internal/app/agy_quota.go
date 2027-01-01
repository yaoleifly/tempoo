package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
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
	provQuotaGroup(c.Key("agy-quota"), p, s.loading, func() { a.agyQuotaFetch(s) }, func() {
		for i, w := range s.windows {
			provQuotaRow(c, p, fmt.Sprint("q", i), agyQuotaWindowLabel(w), w.ResetsAt, 100-max(0, min(100, w.Remaining)))
		}
		switch {
		case len(s.windows) > 0:
		case s.loading:
			sLoadingRow(c.Key("qload"), p)
		default:
			sEmptyRow(c.Key("qfail"), p, brOaClT("agyQuotaFailed", "Couldn’t read agy’s usage. Sign in to agy, then refresh."), "")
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
