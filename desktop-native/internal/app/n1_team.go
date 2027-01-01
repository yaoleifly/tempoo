package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// n1TeamModelState is the Team page's AgentModelSelector state.
type n1TeamModelState struct {
	asked   bool
	loading bool
	models  []chModelOpt
	pick    chModelPick
}

// n1TeamDefaultModel is chat.defaultModel, the model a team-channel @alma
// answer and a background turn use when the thread has none. Automatic
// clears it ("").
func (a *App) n1TeamDefaultModel(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := &a.n1.team
	if !st.asked && a.client != nil {
		st.asked, st.loading = true, true
		a.chFetchModels(func(opts []chModelOpt) { st.models, st.loading = opts, false })
	}
	sRow(c.Key("n1-s-defmodel"), p, T("team.settings.defaultModel", "Default model"), T("team.settings.defaultModelHint", ""),
		func() {
			ui.Column(c).Width(sTextW).Children(func() { a.n1TeamModelCombo(c, p, st) })
		})
}

// n1TeamModelCombo is AgentModelSelector without the effort select (the
// Team page passes no reasoningEffort): the "Automatic" placeholder under
// Defaults, the ready providers' models, and an Unavailable entry for a
// stored model that is gone.
func (a *App) n1TeamModelCombo(c *ui.Context, p *theme.Palette, st *n1TeamModelState) {
	T := i18n.T
	auto := T("team.settings.defaultModelAutomatic", "Automatic")
	opts := []chModelOpt{{value: agInherit, label: auto, providerName: T("settings.agents.modelDefaultsGroup", "Defaults")}}
	opts = append(opts, st.models...)
	value := strings.TrimSpace(a.sw.str("chat.defaultModel"))
	var picked *chModelOpt
	for i := range opts {
		if value != "" && opts[i].value == value {
			picked = &opts[i]
		}
	}
	if value != "" && picked == nil {
		id := value
		if i := strings.Index(value, ":"); i >= 0 {
			id = value[i+1:]
		}
		opts = append(opts, chModelOpt{value: value, label: id, modelID: id, providerName: T("settings.agents.unavailableModelGroup", "Unavailable")})
		picked = &opts[len(opts)-1]
	}
	if st.loading && len(opts) == 1 {
		mgPick(c, p, "n1-tm-loading", pickOpt{label: T("common.loading", "Loading…"), empty: true, spin: true, disabled: true})
		return
	}
	effective := value
	if effective == "" {
		effective = agInherit
	}
	display := auto
	if picked != nil {
		display = picked.label
	}
	pk := &st.pick
	trig := mgPick(c, p, "n1-tm-trigger", pickOpt{label: display, open: pk.open, disabled: st.loading})
	if trig.Clicked() {
		pk.open = !pk.open
		if pk.open {
			pk.search, pk.hi, pk.focused = "", 0, false
		}
	}
	a.modelTip(c, p, trig, "team", picked, pk.open) // model_tip.go
	a.chModelPopover(c, p, pk, trig, opts, effective, T("settings.agents.searchModels", "Search models…"), T("settings.agents.noModels", "No models found"),
		func(v string) {
			if v == agInherit {
				v = ""
			}
			a.sw.set("chat.defaultModel", v)
		})
}
