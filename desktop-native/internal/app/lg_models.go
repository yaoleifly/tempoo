package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Each unit picks its own model from its agent's list and its own thinking
// effort, as a board card does (Discord: jym): the list and the efforts are
// GET /api/herdr/models on this computer.

// lgAlmaEfforts are the efforts an Alma unit's chat takes (alma lead spawn --effort).
var lgAlmaEfforts = []string{"off", "low", "medium", "high", "xhigh", "max"}

// lgUnitCwd is the folder unit serves in: the open squad's when it is in it
// or in none, else its first squad's. "" is a unit still to be recruited.
func (st *lgState) lgUnitCwd(unit string) string {
	in := func(s *api.LegionSquad) bool {
		return slices.ContainsFunc(s.Slots, func(sl api.LegionSlot) bool { return sl.UnitID == unit })
	}
	open := st.squad()
	if open != nil && (unit == "" || in(open)) {
		return open.Cwd
	}
	for i := range st.squads {
		if unit != "" && in(&st.squads[i]) {
			return st.squads[i].Cwd
		}
	}
	if open != nil {
		return open.Cwd
	}
	return ""
}

// lgLaunch is what agent starts on in cwd, asked of the Legion's own computer
// (lgClient: a remembered computer's server, not this one's); ok is false
// until it comes. An answer with no models (a listing still running, or a
// tunnel not up yet) or a failed ask is asked again after lgLaunchRetry, so
// the model and effort pickers come once the computer can answer (Discord:
// jym — none on a remote computer, and omp's never came). A squad's folder in
// WSL has the distro's agents: without it Windows' own were asked, where omp
// wasn't installed (Discord: jym).
func (a *App) lgLaunch(x *lgxState, cwd, agent string) (herdr.AgentLaunch, bool) {
	key := lgLaunchKey(cwd, agent)
	l, have := x.launches[key]
	if have && !lgLaunchStale(l) {
		return l, true
	}
	cl := a.lgClient()
	if cl == nil || x.launchAsked[key] || time.Now().Before(x.launchRetry[key]) {
		return l, have
	}
	if x.launchAsked == nil {
		x.launchAsked = map[string]bool{}
	}
	x.launchAsked[key] = true
	go func() {
		raw, err := cl.HerdrAgentModels(a.ctx, agent, cwd)
		a.update(func() {
			x.launchAsked[key] = false
			if x.launchRetry == nil {
				x.launchRetry = map[string]time.Time{}
			}
			if err != nil {
				x.launchRetry[key] = time.Now().Add(lgLaunchRetry)
				return
			}
			l := herdr.ParseAgentLaunch(raw)
			if x.launches == nil {
				x.launches = map[string]herdr.AgentLaunch{}
			}
			x.launches[key] = l
			if lgLaunchStale(l) {
				x.launchRetry[key] = time.Now().Add(lgLaunchRetry)
			}
		})
	}()
	return l, have
}

// lgLaunchKey is where agent's launch in cwd is kept.
func lgLaunchKey(cwd, agent string) string {
	if cwd == "" {
		return agent
	}
	return agent + "\n" + cwd
}

// lgLaunchRetry is how long an empty or failed models answer stands.
const lgLaunchRetry = 15 * time.Second

// lgLaunchStale is whether a models answer is worth asking for again.
func lgLaunchStale(l herdr.AgentLaunch) bool { return len(l.Models) == 0 || l.Loading }

// lgModelPicker is a CLI agent's model as a searchable list that also takes
// a name as typed; false while the agent has no list, for a text field instead.
func (a *App) lgModelPicker(c *ui.Context, p *theme.Palette, x *lgxState, key, cwd, agent, value string, choose func(string)) bool {
	l, ok := a.lgLaunch(x, cwd, agent)
	if !ok || len(l.Models) == 0 {
		return false
	}
	if x.modelPick == nil {
		x.modelPick = map[string]*chModelPick{}
	}
	pk := x.modelPick[key]
	if pk == nil {
		pk = &chModelPick{}
		x.modelPick[key] = pk
	}
	a.agentModelSelect(c, p, key, pk, agent, value, bdModelOpts(l.Models), choose)
	return true
}

// lgModelProblem is why agent has no list, under the text field that stands
// in for it (Discord: jym — omp's was just missing).
func (a *App) lgModelProblem(c *ui.Context, p *theme.Palette, x *lgxState, cwd, agent string) {
	l, _ := a.lgLaunch(x, cwd, agent)
	if why := hdsLaunchProblem(l); why != "" {
		ui.Text(c.Key("model-problem"), why).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	}
}

// lgEfforts are the efforts agent takes on model, "" (its default) first,
// plus value when it is none of them; nil when there is nothing to pick.
func (a *App) lgEfforts(x *lgxState, cwd, agent, model, value string) []string {
	var levels []string
	if agent == "alma" {
		levels = lgAlmaEfforts
	} else if l, ok := a.lgLaunch(x, cwd, agent); ok {
		levels = l.EffortsFor(model)
	}
	if len(levels) == 0 && value == "" {
		return nil
	}
	opts := append([]string{""}, levels...)
	if value != "" && !slices.Contains(opts, value) {
		opts = append(opts, value)
	}
	return opts
}

// lgEffortOK is whether effort still fits agent on model; unknown counts as fitting.
func (a *App) lgEffortOK(x *lgxState, cwd, agent, model, effort string) bool {
	if effort == "" {
		return true
	}
	if agent == "alma" {
		return slices.Contains(lgAlmaEfforts, effort)
	}
	l, ok := x.launches[lgLaunchKey(cwd, agent)]
	return !ok || slices.Contains(l.EffortsFor(model), effort)
}

// lgEffortRow is the effort chips for a unit, nothing when its agent has none.
func (a *App) lgEffortRow(c *ui.Context, p *theme.Palette, x *lgxState, cwd, agent, model, value string, choose func(string)) bool {
	opts := a.lgEfforts(x, cwd, agent, model, value)
	if opts == nil {
		return false
	}
	effortChips(c, p, opts, value, choose)
	return true
}
