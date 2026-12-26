package app

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// monk_models.go provides restrained Monk combo metadata, canonical ordering,
// tier badges, and anomaly-only health dots inside the Model Picker and chip.

type monkModelMeta struct {
	rank     int
	pro      bool
	badgeZH  string
	badgeEN  string
	roleZH   string
	roleEN   string
	routeZH  string
	routeEN  string
	tierTone int // 0 = muted (monthly/free), 1 = monk orange (live Pro), 2 = muted Pro (upcoming)
}

var monkModelTable = map[string]monkModelMeta{
	"monk": {
		rank: 0, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "日常主力 · 固定顺序自动容灾", roleEN: "Everyday default · Auto-fallback",
		routeZH: "月卡组 · 多上游自动顺序容灾，不扣 Pro 钱包", routeEN: "Monthly pool · Ordered auto-fallback, zero Pro spend",
	},
	"monk-coding": {
		rank: 1, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "写代码首选 · 多节点自动容灾", roleEN: "Best for coding · Auto-fallback",
		routeZH: "月卡编码组 · 工具调用优先，失败自动顺延", routeEN: "Monthly coding pool · Tool-use priority, auto-fallback",
	},
	"monk-fast": {
		rank: 2, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "低延迟快答 · 自动容灾", roleEN: "Low latency · Fast auto-fallback",
		routeZH: "月卡极速组 · 低延迟节点自动切换", routeEN: "Monthly fast pool · Low-latency auto-fallback",
	},
	"monk-opus": {
		rank: 3, pro: true, tierTone: 1, badgeZH: "Pro · 3折", badgeEN: "Pro · 30%",
		roleZH: "Claude Opus 5.5 · 规划与长程编码", roleEN: "Claude Opus 5.5 · Planning & coding",
		routeZH: "Monk Pro 按量扣费 · 约官方 3 折，独立余额池", routeEN: "Monk Pro pay-as-you-go · ~30% official, Pro wallet",
	},
	"monk-astra": {
		rank: 4, pro: true, tierTone: 1, badgeZH: "Pro · 5折", badgeEN: "Pro · 50%",
		roleZH: "ChatGPT Astra · 前沿推理", roleEN: "ChatGPT Astra · Frontier reasoning",
		routeZH: "Monk Pro 按量扣费 · 约官方 5 折，独立余额池", routeEN: "Monk Pro pay-as-you-go · ~50% official, Pro wallet",
	},
	"monk-neon": {
		rank: 5, pro: true, tierTone: 2, badgeZH: "Pro", badgeEN: "Pro",
		roleZH: "Gemini Neon · 超长上下文", roleEN: "Gemini Neon · Long context",
		routeZH: "Monk Pro 池 · 超长上下文与多模态（上线状态以 /v1/status 为准）", routeEN: "Monk Pro pool · Long context (see /v1/status)",
	},
	"monk-free": {
		rank: 6, badgeZH: "免费", badgeEN: "Free",
		roleZH: "免费模型池 · 轻度任务自动切换", roleEN: "Free pool · Light auto-fallback",
		routeZH: "免费池 · 节点受限时自动切至下一个免费节点", routeEN: "Free pool · Auto-switches across free nodes",
	},
}

func isMonkCmpModel(m *api.CmpModel) bool {
	if m == nil {
		return false
	}
	return m.ProviderID == "monk" || cmpIcon(m) == provMonkIconID
}

func isMonkProModelID(id string) bool {
	meta, ok := monkModelTable[strings.ToLower(strings.TrimSpace(id))]
	return ok && meta.pro
}

func isMonkProModelKey(key string) bool {
	_, id := monkSplitModelKey(key)
	return isMonkProModelID(id)
}

// monkSplitBillingTiers partitions a Monk provider's models into monthly/free
// combos vs pay-as-you-go Monk Pro models while preserving canonical ranking.
func monkSplitBillingTiers(ms []*api.CmpModel) (monthly, pro []*api.CmpModel) {
	if len(ms) == 0 || !isMonkCmpModel(ms[0]) {
		return nil, nil
	}
	for _, m := range ms {
		if isMonkProModelID(m.ID) {
			pro = append(pro, m)
		} else {
			monthly = append(monthly, m)
		}
	}
	monkSortGroup(monthly)
	monkSortGroup(pro)
	return monthly, pro
}

// monkPreferredMonthlyModel returns the best monthly combo key for the same
// Monk provider as curKey (preferring monk -> monk-coding -> monk-fast).
func monkPreferredMonthlyModel(models []api.CmpModel, curKey string) string {
	provID, _ := monkSplitModelKey(curKey)
	for _, want := range []string{"monk", "monk-coding", "monk-fast"} {
		for i := range models {
			m := &models[i]
			if !isMonkCmpModel(m) {
				continue
			}
			if provID != "" && m.ProviderID != "" && m.ProviderID != provID {
				continue
			}
			if strings.EqualFold(m.ID, want) {
				return m.Key()
			}
		}
	}
	return ""
}

// monkChipProBadge draws a subtle Monk-orange "Pro" micro-pill on the composer
// model chip when a pay-as-you-go Monk Pro model is active.
func monkChipProBadge(c *ui.Context, p *theme.Palette, picon, modelID string) {
	if picon != provMonkIconID || !isMonkProModelID(modelID) {
		return
	}
	acc := monkAccent(p)
	ui.Box(c.Key("monk-chip-pro")).MarginStart(4.5).Padding(0.5, 4).Radius(3.5).Background(acc.Alpha(0.14)).Shrink(0).Children(func() {
		ui.Text(c, "Pro").FontSize(9.5).FontWeight(600).LineHeight(1.25).TextColor(acc).NoWrap()
	})
}

// monkModelRouteSummary returns a single-line routing / fallback explanation
// for the given Monk model ID, or "" for non-Monk models.
func monkModelRouteSummary(id string) string {
	meta, ok := monkModelTable[strings.ToLower(strings.TrimSpace(id))]
	if !ok {
		return ""
	}
	return tempooPick(meta.routeZH, meta.routeEN)
}

// monkChipLogoColor returns Monk orange when the active composer model is a
// pay-as-you-go Monk Pro model, otherwise delegates to cmpChipLogoColor.
func monkChipLogoColor(p *theme.Palette, ptype, picon, modelID string) ui.Color {
	if picon == provMonkIconID && isMonkProModelID(modelID) {
		return monkAccent(p)
	}
	return cmpChipLogoColor(p, ptype, picon)
}

func monkModelRank(id string) int {
	if meta, ok := monkModelTable[strings.ToLower(strings.TrimSpace(id))]; ok {
		return meta.rank
	}
	return 100
}

// monkSortGroup places Monk's combos in canonical order (monthly drivers -> Pro -> free).
func monkSortGroup(ms []*api.CmpModel) {
	if len(ms) < 2 || !isMonkCmpModel(ms[0]) {
		return
	}
	sort.SliceStable(ms, func(i, j int) bool {
		return monkModelRank(ms[i].ID) < monkModelRank(ms[j].ID)
	})
}

// monkModelDesc returns the model's explicit description, or a concise Monk role hint.
func monkModelDesc(m *api.CmpModel) string {
	if m == nil {
		return ""
	}
	if d, ok := m.Description.(string); ok && strings.TrimSpace(d) != "" {
		return d
	}
	if !isMonkCmpModel(m) {
		return ""
	}
	if meta, ok := monkModelTable[strings.ToLower(strings.TrimSpace(m.ID))]; ok {
		return tempooPick(meta.roleZH, meta.roleEN)
	}
	return ""
}

// monkModelTierBadge renders a restrained Monthly / Free / Monk Pro pill beside the model label.
func monkModelTierBadge(c *ui.Context, p *theme.Palette, m *api.CmpModel) {
	if !isMonkCmpModel(m) {
		return
	}
	meta, ok := monkModelTable[strings.ToLower(strings.TrimSpace(m.ID))]
	if !ok {
		return
	}
	label := tempooPick(meta.badgeZH, meta.badgeEN)
	bg := p.Muted.Alpha(0.75)
	fg := p.MutedForeground
	if meta.tierTone == 1 || (meta.tierTone == 2 && monkLiveModelHealth(m.ID) == "ok") {
		acc := monkAccent(p)
		bg = acc.Alpha(0.13)
		fg = acc
	}
	ui.Box(c.Key("monk-tier")).Padding(1, 5).Radius(4).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(10).FontWeight(500).LineHeight(1.25).TextColor(fg).NoWrap()
	})
}

// monkModelHealthDot draws a quiet 5px dot only when cached /v1/status reports
// degraded or down for a Monk model (silent when ok or unknown).
func monkModelHealthDot(c *ui.Context, p *theme.Palette, m *api.CmpModel) {
	if !isMonkCmpModel(m) {
		return
	}
	st := monkLiveModelHealth(m.ID)
	if st != "degraded" && st != "down" {
		return
	}
	tip := tempooPick("节点波动 (15m)", "Degraded (15m)")
	if st == "down" {
		tip = tempooPick("节点暂不可用", "Currently down")
	}
	ui.Box(c.Key("monk-hlth")).Size(5.5, 5.5).Radius(999).Shrink(0).
		Background(monkStatusDotColor(p, st)).Tooltip(tip)
}
