package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Agents section: the crew's switches, the roster, and the selected
// profile's editor.

func init() {
	settingsPages["agents"] = (*App).settingsAgents
}

// agState is the Agents section's own state.
type agState struct {
	selected    string
	modelsAsked bool
	loading     bool
	models      []chModelOpt
	pick        chModelPick
	drafts      map[string]*agDraft
	steps       g3NumDraft // Advanced → Steps per sub-agent run
}

// agDraft keeps a text field's typed text while it has focus, since every
// commit is normalized (trimmed) as the TSX's controlled inputs are.
type agDraft struct {
	text    string
	focused bool
}

func (st *agState) draft(key, value string) *agDraft {
	if st.drafts == nil {
		st.drafts = map[string]*agDraft{}
	}
	d := st.drafts[key]
	if d == nil {
		d = &agDraft{}
		st.drafts[key] = d
	}
	if !d.focused {
		d.text = value
	}
	return d
}

const (
	agInherit       = "__agent_inherit_parent_model__"
	agEffortDefault = "__agent_provider_default_effort__"
)

// agCommit is commitAgents: onUpdate with the normalized settings.
func (a *App) agCommit(next agSettings) {
	a.sw.set("agents", agToJSON(agNormalize(agToJSON(next))))
}

func (a *App) agUpdateProfile(o agSettings, id string, fn func(p *agProfile)) {
	next := o
	next.profiles = nil
	for _, p := range o.profiles {
		p = p.clone()
		if p.id == id {
			fn(&p)
		}
		next.profiles = append(next.profiles, p)
	}
	a.agCommit(next)
}

func (a *App) settingsAgents(c *ui.Context, p *theme.Palette) {
	st := pageState[agState](&a.sw, "agents")
	o := agNormalize(a.sw.get("agents"))
	var sel *agProfile
	for i := range o.profiles {
		if o.profiles[i].id == st.selected {
			sel = &o.profiles[i]
		}
	}
	if sel == nil && len(o.profiles) > 0 {
		sel = &o.profiles[0]
		st.selected = sel.id
	}
	sgStack(c, func() {
		a.agOverview(c.Key("overview"), p, o)
		a.agRoster(c.Key("roster"), p, st, o, sel)
		if sel != nil {
			a.agDetail(c.Key("detail"), p, st, o, *sel)
		}
		sAdvanced(c, p, "agents", agAdvancedAnchors, func() { a.agAdvanced(c, p, st, o) })
	})
}

// agAdvancedAnchors are the rows inside Agents' Advanced fold.
var agAdvancedAnchors = map[string]bool{"settings-agents-subagents": true, "settings-agents-max-steps": true}

// agAdvanced is the rarely changed: sub-agents for every chat, which the
// server enforces by leaving the Task tool out.
func (a *App) agAdvanced(c *ui.Context, p *theme.Palette, st *agState, o agSettings) {
	T := i18n.T
	title := T("settings.agents.subagents", "Sub-agents")
	a2Mark(c, p, "settings-agents-subagents", sRowOf(c.Key("subagents"), p, sRowSpec{
		title: title,
		desc:  T("settings.agents.subagentsDesc", "Off, every chat does all the work itself."),
		control: func() {
			if sSwitch(c, p, title, o.subagents) {
				o.subagents = !o.subagents
				a.agCommit(o)
			}
		}}))
	// The step budget of one sub-agent run; over its last fifth the agent is
	// told how many are left, and the last step writes its report
	// (alma-releases#71, Discord: Sloan).
	maxSteps := T("settings.agents.maxSteps", "Steps per sub-agent run")
	a2Mark(c, p, "settings-agents-max-steps", sRowOf(c.Key("max-steps"), p, sRowSpec{
		title: maxSteps,
		desc:  T("settings.agents.maxStepsDesc", "Near the limit it wraps up and reports."),
		control: func() {
			sNumUnit(c, p, "", agStepsMax, func() (in ui.Element) {
				if v, ok := g3NumberInputStyled(c, p, &st.steps, float64(o.maxSteps), agStepsMin, agStepsMax, true, false, func(e ui.Element) { in = e.Label(maxSteps) }); ok {
					o.maxSteps = int(v)
					a.agCommit(o)
				}
				return in
			})
		}}))
}

func agOutlineLook(b ui.Element, p *theme.Palette) {
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if b.Hovered() {
			bg = p.Input.Alpha(0.5)
		}
		b.Background(bg).Border(1, p.Input)
	} else {
		b.Border(1, p.Border)
		if b.Hovered() {
			b.Background(hoverFill(p))
		}
	}
	b.Transition(colorFade(hoverDuration))
}

// agOverview is the switches that govern the whole crew.
func (a *App) agOverview(c *ui.Context, p *theme.Palette, o agSettings) {
	T := i18n.T
	sGroup(c, p, "", func() {
		if sSwitchRow(c.Key("enabled"), p, T("settings.agents.enabled", "Use the agent crew"),
			T("settings.agents.enabledDesc", "Alma hands work to the agents below when it suits them."), o.enabled, false) {
			o.enabled = !o.enabled
			a.agCommit(o)
		}
		if sSwitchRow(c.Key("delegation"), p, T("settings.agents.allowDelegation", "Agents can pass work to each other"), "", o.allowDelegation, !o.enabled) {
			o.allowDelegation = !o.allowDelegation
			a.agCommit(o)
		}
		sRow(c.Key("fast"), p, T("settings.agents.subagentFast", "Fast for sub-agents"),
			T("settings.agents.subagentFastDesc", "On models with a fast tier. Uses plan limits faster."), func() {
				if v, ok := a.sw.rowSelect(c, p, "ag-subagent-fast", o.fastMode, []selOpt{
					{"inherit", T("settings.agents.subagentFastInherit", "Follow chat")},
					{"off", T("settings.agents.subagentFastOff", "Off")},
					{"on", T("settings.agents.subagentFastOn", "On")},
				}); ok {
					o.fastMode = v
					a.agCommit(o)
				}
			})
	})
}

func (a *App) agRoster(c *ui.Context, p *theme.Palette, st *agState, o agSettings, sel *agProfile) {
	T := i18n.T
	custom := 0
	for _, pr := range o.profiles {
		if !pr.builtIn {
			custom++
		}
	}
	acts := func() {
		if sAct(c.Key("restore"), p, siAgRotateCcw, T("settings.agents.restoreBuiltIns", "Restore built-in agents")) {
			next := o
			next.profiles = nil
			for _, d := range agDefaults {
				next.profiles = append(next.profiles, d.clone())
			}
			for _, pr := range o.profiles {
				if !pr.builtIn {
					next.profiles = append(next.profiles, pr.clone())
				}
			}
			a.agCommit(next)
		}
		if sAct(c.Key("add"), p, siChPlus, T("settings.agents.addCustom", "New agent")) {
			cand := agNewCustom("custom-agent-" + strconv.Itoa(custom+1))
			next := o
			next.profiles = nil
			for _, pr := range o.profiles {
				next.profiles = append(next.profiles, pr.clone())
			}
			next.profiles = append(next.profiles, cand)
			st.selected = cand.id
			a.agCommit(agNormalize(agToJSON(next)))
		}
	}
	sGroupActs(c, p, T("settings.agents.rosterTitle", "Crew"), strconv.Itoa(len(o.profiles)), acts, func() {
		// The names start where the rows' titles do; the fill reaches past them.
		ui.Column(c).Gap(sgTextY).Padding(sgCardPadX - sgListItemPad).Children(func() {
			for _, pr := range o.profiles {
				pr := pr
				a.agRosterItem(c.Key(pr.id), p, pr, sel != nil && sel.id == pr.id, func() { st.selected = pr.id })
			}
		})
	})
}

// agRosterItem is one profile of the roster: its color, name and what it
// owns; the selected one is filled.
func (a *App) agRosterItem(c *ui.Context, p *theme.Palette, pr agProfile, selected bool, pick func()) {
	T := i18n.T
	pr = agShown(pr)
	it := ui.ButtonBase(c).Padding(sgIconX, sgListItemPad).Gap(sgListItemPad).Radius(radiusMd).AlignItems(ui.Center).Label(pr.name)
	switch {
	case selected:
		it.Background(p.Muted)
	case it.Hovered():
		it.Background(rowHover(p))
	}
	it.Transition(colorFade(hoverDuration))
	it.Children(func() {
		ui.Box(c).Size(sgDot, sgDot).Radius(sgDot / 2).Shrink(0).Background(ui.Hex(pr.color))
		ui.Text(c, pr.name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Shrink(0)
		ui.Text(c, pr.summary).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		if !pr.enabled {
			ui.Text(c, T("settings.agents.disabledPill", "Paused")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		}
	})
	if it.Clicked() {
		pick()
	}
}

// agTextArea is Textarea: field-sizing-content over min-h, px-3 py-2,
// border-input, shadow-xs, the focus ring.
func agTextArea(c *ui.Context, p *theme.Palette, value *string, minH float32) ui.Element {
	if !x2TaInner { // x2_textarea.go: the resizer
		return x2TaGrip(c, p, minH, func() ui.Element { return agTextArea(c, p, value, minH) })
	}
	ta := ui.TextAreaBase(c, value).Lines(1, 1000).MinHeight(minH).Padding(sgIconX, sgInputPadX).Radius(radiusMd).Border(sgRule, p.Input).
		FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).PlaceholderColor(p.MutedForeground)
	if p.Dark {
		ta.Background(p.Input.Alpha(0.3))
	} else {
		ta.Background(ui.Transparent)
	}
	g2FocusRing(ta, p, ta.Focused())
	return ta
}

func (a *App) agDetail(c *ui.Context, p *theme.Palette, st *agState, o agSettings, sel agProfile) {
	T := i18n.T
	update := func(fn func(pr *agProfile)) { a.agUpdateProfile(o, sel.id, fn) }
	acts := func() {
		if sel.builtIn {
			if sAct(c.Key("reset"), p, siAgRotateCcw, T("settings.agents.resetBuiltIn", "Reset this agent")) {
				if d, ok := agDefault(sel.id); ok {
					update(func(pr *agProfile) { *pr = d.clone() })
				}
			}
			return
		}
		if !sAct(c.Key("delete"), p, siSKTrash2, T("settings.agents.deleteAgent", "Delete agent")) {
			return
		}
		next := o
		next.profiles = nil
		for _, pr := range o.profiles {
			if pr.id != sel.id {
				next.profiles = append(next.profiles, pr.clone())
			}
		}
		n := agNormalize(agToJSON(next))
		st.selected = ""
		if len(n.profiles) > 0 {
			st.selected = n.profiles[0].id
		}
		a.agCommit(n)
	}
	sGroupActs(c, p, agShown(sel).name, "", acts, func() { a.agEditor(c, p, st, o, sel, update) })
}

// agEditor is the rows of the picked agent: how it runs, then what it is
// told.
func (a *App) agEditor(c *ui.Context, p *theme.Palette, st *agState, o agSettings, sel agProfile, update func(func(*agProfile))) {
	T := i18n.T
	text := func(field, value string, build func(d *agDraft) ui.Element, set func(pr *agProfile, v string)) {
		d := st.draft(sel.id+":"+field, value)
		e := build(d)
		if e.Changed() {
			v := d.text
			update(func(pr *agProfile) { set(pr, v) })
		}
		d.focused = e.Focused()
	}
	shown := agShown(sel)
	name := T("settings.agents.name", "Name")
	sRow(c.Key("row-name"), p, name, "", func() {
		text("name", shown.name, func(d *agDraft) ui.Element {
			return g2Input(c.Key("name"), p, &d.text, "", 0).Label(name).Width(sTextW)
		}, func(pr *agProfile, v string) { pr.name = v })
	})
	if sSwitchRow(c.Key("row-on"), p, T("settings.agents.availableForRouting", "Available for work"), "", sel.enabled, false) {
		update(func(pr *agProfile) { pr.enabled = !pr.enabled })
	}
	sRow(c.Key("row-mode"), p, T("settings.agents.executionMode", "Works as"), agMode(sel.mode).desc, func() {
		var opts []selOpt
		for _, m := range agModes {
			opts = append(opts, selOpt{m.id, agModeShown(m.id, m.agMeta).label})
		}
		if v, ok := a.sw.rowSelect(c, p, "ag-mode", sel.mode, opts); ok {
			update(func(pr *agProfile) { pr.mode = v })
		}
	})
	a.agModelRows(c, p, st, sel, update)
	sRow(c.Key("row-fast"), p, T("settings.agents.profileFast", "Fast"), "", func() {
		fast := sel.fast
		if fast == "" {
			fast = "inherit"
		}
		if v, ok := a.sw.rowSelect(c, p, "ag-profile-fast", fast, []selOpt{
			{"inherit", T("settings.agents.profileFastInherit", "Same as sub-agents")},
			{"off", T("settings.agents.subagentFastOff", "Off")},
			{"on", T("settings.agents.subagentFastOn", "On")},
		}); ok {
			update(func(pr *agProfile) {
				pr.fast = ""
				if v == "on" || v == "off" {
					pr.fast = v
				}
			})
		}
	})
	sAreaRow(c.Key("row-summary"), p, T("settings.agents.summary", "What it does"), T("settings.agents.summaryDesc", "One sentence."), func() {
		text("summary", shown.summary, func(d *agDraft) ui.Element { return agTextArea(c.Key("summary"), p, &d.text, 52) },
			func(pr *agProfile, v string) { pr.summary = v })
	})
	sAreaRow(c.Key("row-focus"), p, T("settings.agents.focusAreas", "Good at"), T("settings.agents.focusAreasDesc", "One per line."), func() {
		text("focus", strings.Join(shown.focus, "\n"), func(d *agDraft) ui.Element { return agTextArea(c.Key("focus"), p, &d.text, 78) },
			func(pr *agProfile, v string) { pr.focus = agParseLines(v) })
	})
	sAreaRow(c.Key("row-delegates"), p, T("settings.agents.delegatesTo", "Can pass work to"), "", func() {
		ui.Row(c).Wrap().Gap(sgIconX).Children(func() {
			for _, pr := range o.profiles {
				if pr.id == sel.id {
					continue
				}
				id := pr.id
				if sCheckChip(c.Key("chip-"+id), p, agShown(pr).name, agIn(sel.delegatesTo, id)) {
					update(func(pr *agProfile) {
						if agIn(pr.delegatesTo, id) {
							var keep []string
							for _, t := range pr.delegatesTo {
								if t != id {
									keep = append(keep, t)
								}
							}
							pr.delegatesTo = keep
						} else {
							pr.delegatesTo = append(pr.delegatesTo, id)
						}
					})
				}
			}
		})
	})
	sAreaRow(c.Key("row-prompt"), p, T("settings.agents.prompt", "Instructions"), "", func() {
		text("prompt", sel.prompt, func(d *agDraft) ui.Element { return agTextArea(c.Key("prompt"), p, &d.text, 130) },
			func(pr *agProfile, v string) { pr.prompt = v })
	})
}

// ---- AgentModelSelector ----

var agEffortLabels = map[string]string{
	"off": "Off", "low": "Low", "medium": "Medium", "high": "High", "xhigh": "Extra High", "max": "Max", "ultra": "Ultra", "persistent": "Persistent",
}

func (a *App) agLoadModels(st *agState) {
	if st.modelsAsked || a.client == nil {
		return
	}
	st.modelsAsked, st.loading = true, true
	a.chFetchAgentModels(func(opts []chModelOpt) { st.models, st.loading = opts, false })
}

// agModelRows is the agent's own model, the composer's combobox dressed as
// a pick (with an "Inherit" option grouped under Defaults), and for a
// pinned model that can think, how hard.
func (a *App) agModelRows(c *ui.Context, p *theme.Palette, st *agState, sel agProfile, update func(func(*agProfile))) {
	T := i18n.T
	a.agLoadModels(st)
	inherit := T("settings.agents.preferredModelPlaceholder", "Same as the chat")
	opts := []chModelOpt{{value: agInherit, label: inherit, providerName: T("settings.agents.modelDefaultsGroup", "Defaults")}}
	opts = append(opts, st.models...)
	value := sel.model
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
	effective := value
	if effective == "" {
		effective = agInherit
	}
	display := inherit
	if picked != nil {
		display = picked.label
	}
	sRow(c.Key("row-model"), p, T("settings.agents.preferredModel", "Model"), "", func() {
		ui.Column(c).Width(sTextW).Children(func() {
			if st.loading && len(opts) == 1 {
				mgPick(c, p, "model-loading", pickOpt{label: T("common.loading", "Loading…"), empty: true, spin: true, disabled: true})
				return
			}
			pk := &st.pick
			trig := mgPick(c, p, "model-trigger", pickOpt{label: display, open: pk.open, disabled: st.loading})
			if trig.Clicked() {
				pk.open = !pk.open
				if pk.open {
					pk.search, pk.hi, pk.focused = "", 0, false
				}
			}
			a.modelTip(c, p, trig, "agent", picked, pk.open) // model_tip.go
			a.chModelPopover(c, p, pk, trig, opts, effective, T("settings.agents.searchModels", "Search models…"), T("settings.agents.noModels", "No models found"),
				func(v string) {
					if v == agInherit {
						v = ""
					}
					update(func(pr *agProfile) {
						if v != pr.model {
							pr.effort = ""
						}
						pr.model = v
					})
				})
		})
	})
	if picked == nil || !picked.reasoning {
		return
	}
	set := map[string]bool{}
	for _, l := range picked.levels {
		set[l] = true
	}
	levels := []string{}
	for _, e := range agEfforts[1:] {
		if set[e] {
			levels = append(levels, e)
		}
	}
	if len(levels) == 0 {
		levels = []string{"low", "medium", "high", "xhigh"}
	}
	list := append([]string{"off"}, levels...)
	if sel.effort != "" && !agIn(list, sel.effort) {
		list = append(list, sel.effort)
	}
	eopts := []selOpt{{agEffortDefault, T("settings.agents.reasoningEffortDefault", "Provider default")}}
	for _, e := range list {
		eopts = append(eopts, selOpt{e, agEffortLabels[e]})
	}
	cur := sel.effort
	if cur == "" {
		cur = agEffortDefault
	}
	sRow(c.Key("row-effort"), p, T("settings.agents.reasoningEffort", "Reasoning effort"), "", func() {
		if v, ok := a.sw.rowSelect(c, p, "ag-effort", cur, eopts); ok {
			if v == agEffortDefault {
				v = ""
			}
			update(func(pr *agProfile) { pr.effort = v })
		}
	})
}
