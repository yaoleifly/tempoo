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
	tierTone int // 0 = muted (monthly/free), 1 = monk orange (live Pro), 2 = muted Pro (upcoming)
}

var monkModelTable = map[string]monkModelMeta{
	"monk": {
		rank: 0, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "均衡主力 · 自动容灾", roleEN: "Balanced default · Auto-fallback",
	},
	"monk-coding": {
		rank: 1, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "编码 Agent · 工具调用", roleEN: "Coding agent · Tool use",
	},
	"monk-fast": {
		rank: 2, badgeZH: "月卡", badgeEN: "Monthly",
		roleZH: "低延迟 · 轻量快答", roleEN: "Low latency · Fast replies",
	},
	"monk-opus": {
		rank: 3, pro: true, tierTone: 1, badgeZH: "Pro · 3折", badgeEN: "Pro · 30%",
		roleZH: "Claude Opus 5.5 · 规划与长程编码", roleEN: "Claude Opus 5.5 · Planning & coding",
	},
	"monk-astra": {
		rank: 4, pro: true, tierTone: 1, badgeZH: "Pro · 5折", badgeEN: "Pro · 50%",
		roleZH: "ChatGPT Astra · 前沿推理", roleEN: "ChatGPT Astra · Frontier reasoning",
	},
	"monk-neon": {
		rank: 5, pro: true, tierTone: 2, badgeZH: "Pro", badgeEN: "Pro",
		roleZH: "Gemini Neon · 超长上下文", roleEN: "Gemini Neon · Long context",
	},
	"monk-free": {
		rank: 6, badgeZH: "免费", badgeEN: "Free",
		roleZH: "免费模型池 · 轻度任务", roleEN: "Free pool · Light tasks",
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
