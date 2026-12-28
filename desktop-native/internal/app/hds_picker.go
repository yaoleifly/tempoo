package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The model and thinking pickers of a herdr chat's composer, one look for
// both kinds of chat: a new chat's (hds_launch.go), whose picks are
// remembered and go on the agent's command line, and a running chat's
// (hdc_picker.go), whose picks are sent to the agent as its own /model and
// /effort. Both list what GET /api/herdr/models says the agent takes:
// grouped, searchable, the recent picks over a long list, and an id typed
// in to use as is; and both name what the agent is really on, never just
// "Default" where the agent's config says.

// hdsPicker is the pickers' drawing state: the two popovers and the
// model list's search.
type hdsPicker struct {
	mpop, epop cmpHover
	search     string
	hi         int
	scroll     bool
	focused    bool
}

// hdsPickerAction is a row under the model list for something else the
// chip offered before it was a picker (Compact context, More in Codex…).
type hdsPickerAction struct {
	key, label string
	icon       *ui.SVG
	do         func()
}

// hdsPickerView is what one frame of the pickers shows and what a pick
// does.
type hdsPickerView struct {
	agent herdr.AgentKind
	opts  herdr.AgentLaunch
	// launch: a new chat's pickers, where model and effort are the picks
	// and "" is the agent's own default (the Default rows, named by what
	// its config says); else a running chat's, where they are what the
	// agent is on ("" = not known).
	launch        bool
	model, effort string
	// checked is the listed entry checked: the pick, or the one the
	// running model is (the alias a transcript names in full).
	checked string
	levels  []string
	busy    bool
	// defaultLevel: a running chat's levels start with Default too, checked
	// when the agent is on none ("").
	defaultLevel bool
	// modelTitle is the model chip's tooltip; fallback its name when no
	// model is known.
	modelTitle, fallback string
	setModel, setEffort  func(string)
	actions              []hdsPickerAction
}

// hdsLaunchPref is what's remembered of an agent's last pick.
type hdsLaunchPref struct {
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	PermissionMode string   `json:"permissionMode,omitempty"`
	Account        string   `json:"account,omitempty"`
	Recent         []string `json:"recent,omitempty"`
}

func hdsLaunchPrefKey(agent herdr.AgentKind) string { return "herdr.launch." + string(agent) }

// hdsLaunchRecentN is how many recent models the picker keeps on top.
const hdsLaunchRecentN = 4

// hdsLaunchShown is how many of a long list (pi's, omp's: hundreds) the
// picker shows before a search narrows it.
const hdsLaunchShown = 120

// hdsPushRecent puts id first among pref's recent picks.
func hdsPushRecent(pref *hdsLaunchPref, id string) {
	if id == "" {
		return
	}
	pref.Recent = append([]string{id}, slices.DeleteFunc(pref.Recent, func(m string) bool { return m == id })...)
	if len(pref.Recent) > hdsLaunchRecentN {
		pref.Recent = pref.Recent[:hdsLaunchRecentN]
	}
}

// hdsRememberRecent keeps a running chat's pick among the agent's recent
// ones, leaving what a new chat starts on alone.
func hdsRememberRecent(agent herdr.AgentKind, id string) {
	var pref hdsLaunchPref
	artPrefGet(hdsLaunchPrefKey(agent), &pref)
	hdsPushRecent(&pref, id)
	artPrefSet(hdsLaunchPrefKey(agent), pref)
}

// modelID is the model the chip names: the pick or what the agent is on;
// for a new chat with no pick, what its config starts it on.
func (v *hdsPickerView) modelID() string {
	if v.launch {
		return v.opts.StartModel(v.model)
	}
	return v.model
}

// modelName is the model as the chip says it.
func (v *hdsPickerView) modelName() string {
	if id := v.modelID(); id != "" {
		return v.opts.ModelName(id)
	}
	return v.fallback
}

// effortShown is the level the chip shows: the pick or the one in use,
// else (a new chat) the one the agent will start on.
func (v *hdsPickerView) effortShown() string {
	if v.launch {
		return v.opts.StartEffort(v.model, v.effort)
	}
	return v.effort
}

// defaultEffort is the level a new chat's Default stands for.
func (v *hdsPickerView) defaultEffort() string {
	return v.opts.StartEffort(v.model, "")
}

// defaultModelName is a new chat's Default row: "Default · Opus" where the
// agent's config names its model.
func (v *hdsPickerView) defaultModelName() string {
	if cur := v.opts.CurrentModel; cur != "" {
		return i18n.T("herdr.launch.defaultModelOf", "Default · {{model}}", "model", v.opts.ModelName(cur))
	}
	return i18n.T("herdr.launch.defaultModel", "Default model")
}

var hdsEffortNames = map[string]string{
	"off": "Off", "none": "None", "minimal": "Minimal", "low": "Low", "medium": "Medium",
	"high": "High", "xhigh": "Extra high", "max": "Max", "ultra": "Ultra", "persistent": "Persistent", "auto": "Auto",
}

func hdsEffortName(e string) string {
	if en, ok := hdsEffortNames[e]; ok {
		return i18n.T("herdr.launch.effort."+e, en)
	}
	return e
}

// hdsEffortBars is how many of the meter's four bars level fills among levels.
func hdsEffortBars(levels []string, level string) int {
	if level == "" || level == "off" || level == "none" {
		return 0
	}
	i := slices.Index(levels, level)
	if i < 0 {
		return 2
	}
	n := len(levels)
	if len(levels) > 0 && (levels[0] == "off" || levels[0] == "none") {
		i, n = i-1, n-1
	}
	if n <= 0 {
		return 0
	}
	return min(4, max(1, (i+1)*4/n+min(1, ((i+1)*4)%n)))
}

// hdsEffortMeter is four rising bars, filled to the level.
func hdsEffortMeter(c *ui.Context, p *theme.Palette, filled int, fg ui.Color) {
	ui.Row(c.Key("meter")).Height(10).Gap(1.5).AlignItems(ui.End).Shrink(0).PassThrough().Children(func() {
		for i := 0; i < 4; i++ {
			col := fg.Alpha(.22)
			if i < filled {
				col = fg
			}
			ui.Box(c.Key(fmt.Sprint("b", i))).Size(2.5, 4+float32(i)*2).Radius(1).Background(col)
		}
	})
}

// hdsLaunchChip is a tool-row chip that opens one of the pickers. A new
// chat's chip set off its default reads in the text colour; a busy one
// (the agent at work) takes no click.
func hdsLaunchChip(c *ui.Context, p *theme.Palette, key, label, title string, open, set, busy bool, lead func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(22.75).Padding(0, 6.5).Gap(4.875).Radius(radiusMd).AlignItems(ui.Center).MinWidth(0).Shrink(1).Label(label)
	fg := p.MutedForeground
	if set {
		fg = p.Foreground.Alpha(.85)
	}
	if busy {
		b.Cursor(ui.CursorDefault)
	} else if b.Hovered() || open {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	z6Title(c, p, b, title).Children(func() {
		if lead != nil {
			lead()
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).MaxWidth(180)
		ui.Icon(c, siChevronDown).Size(10.5, 10.5).Shrink(0).TextColor(fg).Opacity(.55)
	})
	return b
}

// hdsPickers are the model and level chips of a composer's tool row and
// their popovers.
func (a *App) hdsPickers(c *ui.Context, p *theme.Palette, s *hdsPicker, v hdsPickerView) {
	if v.busy {
		s.mpop.open, s.epop.open = false, false
	}
	if !v.launch && v.modelID() == "" && v.busy {
		return // nothing known, and nothing to switch to
	}
	T := i18n.T
	ui.Row(c.Key("hds-pickers")).AlignItems(ui.Center).Gap(1.625).MinWidth(0).Shrink(1).Children(func() {
		mb := hdsLaunchChip(c, p, "model", v.modelName(), v.modelTitle, s.mpop.open, v.launch && v.model != "", v.busy, nil)
		if mb.Clicked() && !v.busy {
			s.mpop.open = !s.mpop.open
			s.epop.open = false
			if s.mpop.open {
				s.search, s.hi, s.focused, s.scroll = "", -1, false, true // -1: on the checked row
			}
		}
		s.mpop.top = true
		a.cmpCard(c, p, mb, &s.mpop, 340, 6, func(panel ui.Element) { a.hdsPickerModelList(c, p, s, &v) })

		if len(v.levels) == 0 {
			s.epop.open = false
			return
		}
		shown := v.effortShown()
		label := hdsEffortName(shown)
		if shown == "" {
			label = T("herdr.launch.defaultEffort", "Default")
		}
		set := v.launch && v.effort != ""
		eb := hdsLaunchChip(c, p, "effort", label, T("herdr.launch.effortTitle", "Thinking effort"), s.epop.open, set, v.busy, func() {
			fg := p.MutedForeground
			if set {
				fg = p.Foreground.Alpha(.8)
			}
			hdsEffortMeter(c, p, hdsEffortBars(v.levels, shown), fg)
		})
		if eb.Clicked() && !v.busy {
			s.epop.open = !s.epop.open
			s.mpop.open = false
		}
		s.epop.top = true
		a.cmpCard(c, p, eb, &s.epop, 220, 6, func(panel ui.Element) { a.hdsPickerEffortList(c, p, s, &v) })
	})
}

// hdsLaunchRow is one line of the model list.
type hdsLaunchRow struct {
	header string
	id     string
	model  *herdr.AgentModelOption
	custom bool
	def    bool
}

// hdsLaunchRows is the model list for the search q: a new chat's Default,
// the recent picks (no search), the listed models by group, and q itself
// to use as typed when it names none of them; a model in use that the
// host doesn't list is there too, checked.
func hdsLaunchRows(v *hdsPickerView, q string, recent []string) (rows []hdsLaunchRow, more int) {
	q = strings.ToLower(strings.TrimSpace(q))
	opts := &v.opts
	if v.launch && (q == "" || modelMatch(q, i18n.T("herdr.launch.defaultModel", "Default model"), v.defaultModelName())) {
		rows = append(rows, hdsLaunchRow{def: true})
	}
	if q == "" {
		var rec []hdsLaunchRow
		for _, id := range recent {
			if m := opts.Model(id); m != nil {
				rec = append(rec, hdsLaunchRow{id: id, model: m})
			}
		}
		if len(rec) > 0 && len(opts.Models) > 8 {
			rows = append(rows, hdsLaunchRow{header: i18n.T("herdr.launch.recent", "Recent")})
			rows = append(rows, rec...)
		}
	}
	groups := 0
	last := "\x00"
	for _, m := range opts.Models {
		if m.Group != last {
			groups++
			last = m.Group
		}
	}
	last, shown := "\x00", 0
	exact := false
	for i := range opts.Models {
		m := &opts.Models[i]
		if !modelMatch(q, m.Name(), m.ID, m.Group, m.Description) {
			continue
		}
		if strings.EqualFold(m.ID, q) {
			exact = true
		}
		if shown >= hdsLaunchShown && m.ID != v.checked {
			more++
			continue
		}
		shown++
		if groups > 1 && m.Group != last {
			last = m.Group
			h := m.Group
			if h == "" {
				h = i18n.T("herdr.launch.other", "Other")
			}
			rows = append(rows, hdsLaunchRow{header: h})
		}
		rows = append(rows, hdsLaunchRow{id: m.ID, model: m})
	}
	typed := strings.TrimSpace(q)
	if v.checked != "" && opts.Model(v.checked) == nil && (typed == "" || modelMatch(typed, v.checked, opts.ModelName(v.checked))) {
		rows = append(rows, hdsLaunchRow{header: i18n.T("herdr.launch.custom", "Custom")}, hdsLaunchRow{id: v.checked, custom: true})
	} else if typed != "" && !exact && herdr.ValidLaunchModel(typed) && !strings.EqualFold(typed, v.checked) {
		rows = append(rows, hdsLaunchRow{header: i18n.T("herdr.launch.custom", "Custom")}, hdsLaunchRow{id: typed, custom: true})
	}
	return rows, more
}

// hdsRowName is how the model list names r.
func hdsRowName(v *hdsPickerView, r hdsLaunchRow) string {
	switch {
	case r.def:
		return v.defaultModelName()
	case r.model != nil:
		return r.model.Name()
	case r.id == v.checked:
		return v.opts.ModelName(r.id)
	}
	return i18n.T("herdr.launch.useTyped", "Use “{{model}}”", "model", r.id)
}

func (a *App) hdsPickerModelList(c *ui.Context, p *theme.Palette, s *hdsPicker, v *hdsPickerView) {
	T := i18n.T
	var pref hdsLaunchPref
	artPrefGet(hdsLaunchPrefKey(v.agent), &pref)
	// The search as typed: its case is the id's (custom ids are passed on as is).
	rows, more := hdsLaunchRows(v, s.search, pref.Recent)
	if typed := strings.TrimSpace(s.search); typed != "" {
		for i := range rows {
			if rows[i].custom && rows[i].id != v.checked && strings.EqualFold(rows[i].id, typed) {
				rows[i].id = typed
			}
		}
	}
	var sel []int
	for i, r := range rows {
		if r.header == "" {
			sel = append(sel, i)
		}
	}
	if s.hi < 0 { // just opened: the highlight starts on the checked row
		s.hi = 0
		for idx, i := range sel {
			if rows[i].id == v.checked {
				s.hi = idx
				break
			}
		}
	}
	if s.hi >= len(sel) {
		s.hi = max(len(sel)-1, 0)
	}
	pick := func(r hdsLaunchRow) {
		s.mpop.open = false
		if v.launch || r.id != v.checked {
			v.setModel(r.id)
		}
	}
	ui.Row(c.Key("search")).Padding(0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.7)).Children(func() {
		ui.Icon(c, siSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(.45)
		in := ui.TextInputBase(c.Key("q"), &s.search).PlainSelection().Placeholder(T("herdr.launch.search", "Search models")).
			PlaceholderColor(p.MutedForeground.Alpha(.8)).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
			Grow(1).Height(34).Padding(0, 6.5).Background(ui.Transparent).BorderWidth(0)
		if !s.focused {
			in.Focus()
			s.focused = true
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Composing() || k.Mods&^ui.Shift != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				s.hi, s.scroll = min(s.hi+1, len(sel)-1), true
			case ui.KeyUp:
				s.hi, s.scroll = max(s.hi-1, 0), true
			case ui.KeyEnter:
				if s.hi < len(sel) {
					pick(rows[sel[s.hi]])
				}
			case ui.KeyEscape:
				s.mpop.open = false
			default:
				s.hi, s.scroll = 0, true
				return false
			}
			return true
		})
	})
	why := hdsLaunchProblem(v.opts)
	if len(sel) == 0 {
		if why == "" {
			ui.Text(c.Key("empty"), T("herdr.launch.noModels", "No models found")).Padding(16.25, 0).TextAlign(ui.Center).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		}
	} else {
		ui.Scroll(c.Key("list")).MaxHeight(340).Padding(4).Children(func() {
			si := 0
			for i, r := range rows {
				if r.header != "" {
					ui.Text(c.Key(fmt.Sprint("h", i)), r.header).Padding(7, 8, 3.25, 8).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
						TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
					continue
				}
				idx := si
				si++
				name := hdsRowName(v, r)
				it := ui.ButtonBase(c.Key(fmt.Sprint("r", i, r.id))).FillWidth().Padding(5.5, 8).Gap(7).Radius(7).AlignItems(ui.Start).Label(name)
				if idx == s.hi {
					it.Background(hoverFill(p))
				}
				if it.Hovered() && s.hi != idx {
					s.hi = idx
				}
				it.Children(func() {
					op := float32(0)
					if r.id == v.checked && (r.def || r.id != "") {
						op = 1
					}
					ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).Margin(1.5, 0, 0, 0).TextColor(p.Foreground).Opacity(op)
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1.625).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if r.model != nil && r.model.Label != "" {
								ui.Text(c, r.model.ID).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.6)).
									SingleLine().Ellipsis("…").Grow(1).Shrink(2).MinWidth(0).TextAlign(ui.End)
							}
						})
						if r.model != nil && r.model.Description != "" {
							ui.Text(c, r.model.Description).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…").TextAlign(ui.Start)
						}
					})
				})
				if idx == s.hi && s.scroll {
					it.ScrollIntoView()
					s.scroll = false
				}
				if it.Clicked() {
					pick(r)
				}
			}
			if more > 0 {
				ui.Text(c.Key("more"), T("herdr.launch.more", "{{count}} more — search to find them", "count", fmt.Sprint(more))).
					Padding(6.5, 8).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.8))
			}
		})
	}
	if why != "" {
		ui.Text(c.Key("problem"), why).Padding(8, 12, 10, 12).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	}
	if len(v.actions) == 0 {
		return
	}
	ui.Column(c.Key("actions")).FillWidth().Padding(4).Gap(1).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.7)).Children(func() {
		for _, act := range v.actions {
			it := ui.ButtonBase(c.Key("act-"+act.key)).FillWidth().Height(30).Padding(0, 8).Gap(7).Radius(7).AlignItems(ui.Center).Label(act.label)
			if it.Hovered() {
				it.Background(hoverFill(p))
			}
			it.Children(func() {
				ui.Icon(c, act.icon).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
				ui.Text(c, act.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
			if it.Clicked() {
				s.mpop.open = false
				act.do()
			}
		}
	})
}

func (a *App) hdsPickerEffortList(c *ui.Context, p *theme.Palette, s *hdsPicker, v *hdsPickerView) {
	T := i18n.T
	ui.Column(c.Key("efforts")).Padding(4).Gap(1).Children(func() {
		row := func(key, level, label, hint string) {
			it := ui.ButtonBase(c.Key(key)).FillWidth().Height(30).Padding(0, 8).Gap(8).Radius(7).AlignItems(ui.Center).Label(label)
			fg := p.Foreground
			if it.Hovered() {
				it.Background(hoverFill(p))
			}
			it.Children(func() {
				shown := level
				if level == "" {
					if v.launch {
						shown = v.defaultEffort()
					}
					fg = p.MutedForeground
				}
				hdsEffortMeter(c, p, hdsEffortBars(v.levels, shown), fg)
				ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if hint != "" {
					ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Shrink(0)
				}
				op := float32(0)
				if v.effort == level {
					op = 1
				}
				ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
			})
			if it.Clicked() {
				s.epop.open = false
				if v.launch || level != v.effort {
					v.setEffort(level)
				}
			}
		}
		if v.launch || v.defaultLevel {
			hint := ""
			if d := v.defaultEffort(); v.launch && d != "" {
				hint = hdsEffortName(d)
			}
			row("default", "", T("herdr.launch.defaultEffort", "Default"), hint)
			ui.Box(c.Key("sep")).FillWidth().Height(1).Margin(3, 4).Background(p.Border.Alpha(.6))
		}
		for _, lv := range v.levels {
			row("e-"+lv, lv, hdsEffortName(lv), "")
		}
	})
}
