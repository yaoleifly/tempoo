package app

import (
	"encoding/json"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Codex has a speed above Fast for some models and plans: Ultrafast
// (Discord: jimmy). The chat's fastMode stays true for it, so a client that
// doesn't know it shows Fast; the thread's metadata.ultrafast raises it. The
// server drops that mark with any fastMode sent alone, so one request
// carries both.

func cmpSupportsUltra(m *api.CmpModel) bool {
	return m != nil && m.ProviderType == "acp" && m.Capabilities.AcpFastMode && m.Capabilities.AcpUltrafast
}

// cmpUltra: the composer runs at Ultrafast with this model.
func (a *App) cmpUltra(key string, m *api.CmpModel) bool {
	return cmpSupportsUltra(m) && a.cmpFast(key, m) && a.cmpUltraSet(key)
}

// cmpUltraSet follows cmpFastSet: the choice made here, then the chat's own.
func (a *App) cmpUltraSet(key string) bool {
	if a.cmp.fast[key] != nil {
		return a.cmp.ultra[key]
	}
	if base, ok := ux34DraftBase(key); ok {
		return a.cmpUltraSet(base)
	}
	if key == "" {
		return a.cmp.lastUltra
	}
	d := a.cmpThreadData(key)
	if d == nil || d.FastMode == nil || len(d.Metadata) == 0 {
		return false
	}
	var meta struct {
		Ultrafast any `json:"ultrafast"`
	}
	return json.Unmarshal(d.Metadata, &meta) == nil && meta.Ultrafast == true
}

// cmpUltraPatch adds Ultrafast to a thread update that carries fastMode.
func cmpUltraPatch(patch map[string]any) {
	meta, _ := patch["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
		patch["metadata"] = meta
	}
	meta["ultrafast"] = true
}

func (a *App) cmpSetSpeed(key string, fast, ultra bool) {
	ultra = ultra && fast
	a.cmp.fast[key] = &fast
	a.cmp.ultra[key] = ultra
	a.cmp.lastFast = &fast
	a.cmp.lastUltra = ultra
	if key != "" {
		if ts := a.states[key]; ts != nil && ts.data != nil {
			next := *ts.data
			b := fast
			next.FastMode = &b
			ts.data = &next
		}
		if t := a.threadByID(key); t != nil {
			b := fast
			t.FastMode = &b
		}
	}
	a.cmpWritePrefs()
	patch := map[string]any{"fastMode": fast}
	if ultra {
		cmpUltraPatch(patch)
	}
	a.cmpPatchThread(key, patch)
}

// cmpSpeedRow is the card's foot for a model with Ultrafast: Standard, Fast
// and Ultrafast side by side, in place of the Fast switch.
func (a *App) cmpSpeedRow(c *ui.Context, p *theme.Palette, key string, m *api.CmpModel, disabled bool) {
	on := 0
	switch {
	case a.cmpUltra(key, m):
		on = 2
	case a.cmpFast(key, m):
		on = 1
	}
	title := i18n.T("reasoning.speed", "Speed")
	ui.Column(c).Padding(9.75, 13).Gap(6.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).AlignItems(ui.Start).Children(func() {
		ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
		i, _ := hdcSegmentsOpts(c, p, "cmp-speed", title,
			[]string{i18n.T("reasoning.standard", "Standard"), i18n.T("reasoning.fast", "Fast"), i18n.T("reasoning.ultrafast", "Ultrafast")},
			[]string{"", i18n.T("reasoning.fastDesc", "About 1.5× faster, uses plan limits faster. Subagents follow it."),
				i18n.T("reasoning.ultrafastDesc", "The fastest there is, for work that can't wait.")},
			[]bool{disabled, disabled, disabled}, on, false)
		if i >= 0 && i != on && !disabled {
			a.cmpSetSpeed(key, i > 0, i == 2)
		}
	})
}
