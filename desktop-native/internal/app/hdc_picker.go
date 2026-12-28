package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A running chat's model and thinking pickers: the new chat's
// (hds_picker.go), the same chips and the same lists, for an agent that
// switches model mid-chat. A pick is sent as the agent's own command:
// Claude Code's and agy's /model <id> and /effort <level>, Codex's
// "/model <slug> --reasoning=<level>". A bare /model opened the agent's
// own picker on the terminal, which the chat doesn't show, so the chip
// seemed to do nothing (Discord: edc, Miracle-).

// hdcPicker is a running chat's pickers: their drawing state, and what
// the host said the agent takes, asked again every few minutes.
type hdcPicker struct {
	hdsPicker
	opts              herdr.AgentLaunch
	askFor            string
	askAt             time.Time
	continueAfterPick bool
	pendingModel      string
	pendingEffort     string
	pendingAt         time.Time
}

// hdcSwitchContinueSettle is the brief pause between sending /model and
// sending "Continue" when triggered from the usage-limit Switch model button.
var hdcSwitchContinueSettle = 600 * time.Millisecond

// hdcFetchModels asks the computer what the agent takes (GET
// /api/herdr/models, its catalog and what its config starts it on).
func (a *App) hdcFetchModels(ps *hdcPaneSt, d *hdcDraft, agent, cwd string) {
	b := ps.sel.Backend
	account := ""
	if agent == "codex" {
		account = ps.sel.Raw.Account.ID
	}
	key := hdsLaunchCacheKey(b.HostID, agent, cwd, account)
	k := &d.picker
	if k.askFor == key && time.Since(k.askAt) < 5*time.Minute {
		return
	}
	if k.askFor != key {
		if cached, ok := a.hdsLaunchCached(b.HostID, agent, cwd, account); ok {
			k.opts = cached
		} else {
			k.opts = herdr.AgentLaunch{} // another agent's list never shows for this one
		}
	}
	k.askFor, k.askAt = key, time.Now()
	hostID := b.HostID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		opts, ok := b.AgentLaunchOfFast(ctx, agent, cwd, account)
		cancel()
		a.update(func() {
			if ok {
				a.hdsLaunchPut(hostID, agent, cwd, account, opts)
				if k.askFor == key && !(opts.Loading && len(k.opts.Models) > 0 && len(opts.Models) == 0) {
					k.opts = opts
				}
			}
		})
		for n := 0; ok && opts.Loading && n < hdsLaunchAsks; n++ {
			ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
			full, ok2 := b.AgentLaunchOf(ctx2, agent, cwd, account)
			cancel2()
			if ok2 {
				a.update(func() {
					a.hdsLaunchPut(hostID, agent, cwd, account, full)
					if k.askFor == key {
						k.opts = full
					}
				})
			}
			opts, ok = full, ok2
		}
	}()
}

// hdcClaudeModels is Claude Code's list as its /model takes it: the
// host's (its aliases, else ours), each alias named with the model the
// user pointed it at ("Sonnet → glm-4.6"; a newer host has named it
// already, "Sonnet · glm-4.6"), then the other models set up, unless the
// list has none of the aliases: a `modelPicker` that replaces them is the
// whole list.
func hdcClaudeModels(l herdr.AgentLaunch, st *herdr.AgentSettings) herdr.AgentLaunch {
	models := l.Models
	if len(models) == 0 {
		for _, m := range herdr.ClaudeModelAliases {
			models = append(models, herdr.AgentModelOption{ID: m.Alias, Label: m.Name})
		}
	}
	out := make([]herdr.AgentModelOption, 0, len(models)+len(st.Configured))
	seen := map[string]bool{}
	for _, t := range st.Aliases {
		seen[strings.ToLower(t)] = true
	}
	builtIn := false
	for _, m := range models {
		builtIn = builtIn || slices.ContainsFunc(herdr.ClaudeModelAliases, func(a struct{ Alias, Name string }) bool { return a.Alias == m.ID })
		if t, ok := st.Aliases[m.ID]; ok && !strings.Contains(m.Label, " · ") {
			m.Label = m.Name() + " → " + herdr.ModelDisplayName(t)
		}
		seen[strings.ToLower(m.ID)] = true
		out = append(out, m)
	}
	for _, id := range st.Configured {
		if !builtIn || seen[strings.ToLower(id)] || strings.ContainsAny(id, " \t") {
			continue
		}
		seen[strings.ToLower(id)] = true
		o := herdr.AgentModelOption{ID: id}
		if n := herdr.ModelDisplayName(id); n != id {
			if l.ListedVersion(id) != nil {
				continue // the alias the host names by this version
			}
			o.Label = n
		}
		out = append(out, o)
	}
	l.Models = out
	return l
}

// hdcCheckedModel is the entry of l a running model is: the one listed
// by its id, else (Claude Code) the alias it is or is of, as the phone's
// menu checks it; else the model itself, listed as Custom.
func hdcCheckedModel(l herdr.AgentLaunch, st *herdr.AgentSettings, cur string, claude bool) string {
	if cur == "" {
		return ""
	}
	if m := l.Listed(cur); m != nil {
		return m.ID
	}
	// pi/omp catalogs use "provider/model" (including gateway models with
	// nested slashes like "magpie/workbuddy-ai/deepseek-v4.1-flash"); match a
	// model id without its leading provider prefix when unique, or disambiguate
	// using the agent's configured default provider (Discord: Taichi94).
	suffix := "/" + strings.ToLower(cur)
	var matches []string
	for _, m := range l.Models {
		if strings.HasSuffix(strings.ToLower(m.ID), suffix) {
			matches = append(matches, m.ID)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(matches) > 1 {
		// The configured model itself first: its gateway prefix may be more
		// than one segment ("mini-gpt/codex/gpt-6.3-astra").
		for _, id := range matches {
			if strings.EqualFold(id, l.CurrentModel) {
				return id
			}
		}
		if prov, _, ok := strings.Cut(strings.ToLower(l.CurrentModel), "/"); ok && prov != "" {
			want := prov + suffix
			for _, id := range matches {
				if strings.ToLower(id) == want {
					return id
				}
			}
		}
	}
	if claude {
		aliased := slices.ContainsFunc(herdr.ClaudeModelAliases, func(a struct{ Alias, Name string }) bool { return strings.EqualFold(st.Aliases[a.Alias], cur) })
		if m := l.ListedVersion(cur); m != nil && !aliased {
			return m.ID
		}
		s := *st
		s.Model = cur
		for _, ch := range s.ModelChoices() {
			if ch.Checked && ch.Argument != "" {
				if m := l.Listed(ch.Argument); m != nil && (aliased || !m.RunsOther(cur)) {
					return m.ID
				}
			}
		}
	}
	return cur
}

// hdcDefaultEffort is what the host takes for no level: the model's own
// default (OpenCode's session without a variant).
const hdcDefaultEffort = "default"

// hdcModelPickers draws the running chat's pickers for any agent with an
// in-session model-switch capability (Claude Code, Codex, agy, pi, omp, grok;
// Discord: Taichi94; OpenCode where the host switches it, X: @elespitter);
// false for any other, whose chip stays hdcComposerInfo's. While the agent
// works the chips still name its model, and take no click. onModel is the
// agent's own model screen, nil for one that has none in its "/" list.
func (a *App) hdcModelPickers(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, d *hdcDraft, pane herdr.ChatPane, st *herdr.AgentSettings,
	onModel, onCompact func(), onSent func(string)) bool {
	agent := herdr.SlashAgent(pane.Agent, pane.SessionAgent)
	spec, ok := herdr.AgentModelSwitch(agent)
	if !ok || ps.sel == nil || ps.sel.Backend == nil {
		return false
	}
	if st == nil {
		st = &herdr.AgentSettings{} // a new session: nothing in its transcript yet
	}
	cwd := st.Cwd
	if cwd == "" {
		cwd = pane.Cwd
	}
	a.hdcFetchModels(ps, d, agent, cwd)
	opts := d.picker.opts
	if spec.HostSwitches && !opts.Switch {
		return false // the host can't switch it (OpenCode 1, an older Alma)
	}
	// The transcript's model and effort (before a reply, what the session
	// was started with), else what the agent's config starts it on. Apply
	// optimistic pendingModel/pendingEffort for up to 10s so the chips reflect
	// a switch immediately before the next transcript poll.
	cur := st.CurrentModel()
	known := cur != ""
	switch {
	case !known:
		cur = opts.CurrentModel
	case spec.HostSwitches && st.ModelProvider != "":
		cur = st.ModelProvider + "/" + cur // two providers may have the same model
	}
	effort := st.CurrentEffort()
	// OpenCode's session says when it is on no level: its model's default.
	if effort == "" && !(spec.HostSwitches && known) {
		effort = opts.StartEffort(cur, "")
	}
	if !d.picker.pendingAt.IsZero() && time.Since(d.picker.pendingAt) < 10*time.Second {
		// Built again when the choice expires unconfirmed, not on whatever
		// rebuilds the window next.
		c.After(10*time.Second - time.Since(d.picker.pendingAt) + 5*time.Millisecond)
		if d.picker.pendingModel != "" {
			if cur != "" && (strings.EqualFold(cur, d.picker.pendingModel) || strings.HasSuffix(strings.ToLower(d.picker.pendingModel), "/"+strings.ToLower(cur))) {
				d.picker.pendingModel = ""
			} else {
				cur = d.picker.pendingModel
			}
		}
		if d.picker.pendingEffort != "" {
			want := d.picker.pendingEffort
			if want == hdcDefaultEffort {
				want = ""
			}
			if strings.EqualFold(effort, want) {
				d.picker.pendingEffort = ""
			} else {
				effort = want
			}
		}
	} else {
		d.picker.pendingModel = ""
		d.picker.pendingEffort = ""
	}
	title := i18n.T("herdr.info.modelSection", "Model")
	if cur != "" {
		title = i18n.T("herdr.info.model", "Model: {{model}}", "model", cur)
	}
	v := hdsPickerView{
		agent: herdr.AgentKind(agent), model: cur, effort: effort, busy: hdcPaneBusy(pane), defaultLevel: spec.HostSwitches,
		modelTitle: title, fallback: i18n.T("herdr.info.modelSection", "Model"),
	}
	pickEffort := func(lv string) {
		name := hdsEffortName(lv)
		if lv == "" { // the Default row
			lv, name = hdcDefaultEffort, i18n.T("herdr.launch.defaultEffort", "Default")
		}
		cmd := spec.EffortCommand(lv)
		a.hdcPrompt(ps, cmd, false, func(err error) {
			if err != nil {
				a.showError(err.Error())
				return
			}
			d.picker.pendingEffort = lv
			d.picker.pendingAt = time.Now()
			onSent(cmd)
			a.showToast(i18n.T("herdr.info.effortSwitched", "Thinking: {{level}}", "level", name))
		})
	}
	pickModel := func(id string) {
		hdsRememberRecent(v.agent, id)
		shouldContinue := d.picker.continueAfterPick
		d.picker.continueAfterPick = false
		hadLimit := pane.UsageLimit != nil
		limitKey := hdcHealthKey(pane)
		hadSched := pane.ScheduledResume != nil
		b, paneID := ps.sel.Backend, pane.ID
		modelLabel := opts.ModelName(id)
		cmd := spec.ModelCommand(id)
		a.hdcPrompt(ps, cmd, false, func(err error) {
			if err != nil {
				a.showError(err.Error())
				return
			}
			d.picker.pendingModel = id
			d.picker.pendingEffort = ""
			d.picker.pendingAt = time.Now()
			onSent(cmd)
			if hadLimit && limitKey != "" {
				ps.dismissedHealth = limitKey
			}
			if shouldContinue {
				a.showToast(i18n.T("herdr.health.switchedAndContinuing", "Switched to {{model}} — continuing…", "model", modelLabel))
				a.hdcContinueAfterModelSwitch(ps, agent, paneID, b)
				return
			}
			a.showToast(i18n.T("herdr.info.model", "Model: {{model}}", "model", modelLabel))
			if hadSched && b != nil {
				go func() {
					ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
					defer cancel()
					_ = b.CancelScheduledResume(ctx, paneID)
				}()
			}
		})
	}
	switch agent {
	case "agy":
		// agy lists a model once per level; the chip names it once, its
		// level on the effort chip (X: @liukaybee).
		v.opts, v.checked, v.levels = herdr.AgyRunningModels(opts, cur, effort)
		if v.checked != "" {
			v.model = v.checked
		} else if effort != "" {
			v.levels = spec.DefaultEfforts // a model agy doesn't list (yet)
		}
		v.setModel = pickModel
		v.setEffort = pickEffort
	case "claude":
		v.opts = hdcClaudeModels(opts, st)
		v.checked = hdcCheckedModel(v.opts, st, cur, true)
		v.levels = spec.DefaultEfforts // what /effort takes
		v.setModel = pickModel
		v.setEffort = pickEffort
	case "codex":
		v.opts = opts
		v.checked = hdcCheckedModel(opts, st, cur, false)
		// The transcript names a gateway's model without its prefix, and
		// /model takes only the listed name: levels and the switch go by the
		// entry (Discord: 尉迟恭).
		if v.checked != "" {
			v.levels = opts.Levels(v.checked, spec.DefaultEfforts) // /model needs the model a level goes with
		}
		switchTo := a.hdcCodexSwitchOpt(ps, opts)
		v.setModel = func(id string) {
			hdsRememberRecent(v.agent, id)
			shouldContinue := d.picker.continueAfterPick
			d.picker.continueAfterPick = false
			switchTo(id, "", shouldContinue)
		}
		v.setEffort = func(lv string) { switchTo(v.checked, lv, false) }
		if onModel != nil {
			v.actions = append(v.actions, hdsPickerAction{key: "more", label: i18n.T("herdr.info.moreModels", "More in Codex…"), icon: hdciSquareTerminal, do: onModel})
		}
	default:
		// Unified native scrollable/searchable model & thinking picker for pi, omp, grok, OpenCode.
		v.opts = opts
		if spec.HostSwitches && known && opts.Listed(cur) == nil && d.picker.pendingModel == "" {
			v.model = st.CurrentModel() // the chip has room for its name only
		}
		v.checked = hdcCheckedModel(opts, st, cur, false)
		v.levels = opts.Levels(v.checked, spec.DefaultEfforts)
		v.setModel = pickModel
		v.setEffort = pickEffort
		if spec.MoreInAgent && onModel != nil {
			v.actions = append(v.actions, hdsPickerAction{
				key:   "more",
				label: i18n.T("herdr.info.moreModelsAgent", "More in {{name}}…", "name", pane.AgentName()),
				icon:  hdciSquareTerminal,
				do:    onModel,
			})
		}
	}
	if onCompact != nil {
		v.actions = append(v.actions, hdsPickerAction{key: "compact", label: i18n.T("herdr.info.compactLabel", "Compact context"), icon: hdciLayers, do: onCompact})
	}
	a.hdsPickers(c, p, &d.picker.hdsPicker, v)
	if !d.picker.mpop.open {
		d.picker.continueAfterPick = false
	}
	return true
}

// hdcContinueAfterModelSwitch waits briefly for an agent to apply its /model
// command and then calls ResumeNow (cancelling auto-snooze, clearing cached
// health, and sending "Continue") to resume the interrupted task (Discord: Taichi94).
func (a *App) hdcContinueAfterModelSwitch(ps *hdcPaneSt, agent, paneID string, b *herdr.ChatBackend) {
	continueText := hdcContinuePrompt()
	settle := hdcSwitchContinueSettle
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		if settle > 0 && !hdcSleep(ctx, settle) {
			return
		}
		// pi may refresh model catalogs asynchronously when resolving an uncached model.
		if agent == "pi" && b != nil {
			for i := 0; i < 10; i++ {
				scr, err := b.Screen(ctx, paneID, false)
				if err != nil || !strings.Contains(scr, "Refreshing model catalogs") {
					break
				}
				if !hdcSleep(ctx, 400*time.Millisecond) {
					return
				}
			}
		}
		if b != nil {
			err := b.ResumeNow(ctx, paneID, continueText, true)
			a.update(func() {
				if err != nil {
					a.showError(err.Error())
				} else if ps.sel != nil && ps.sel.Pane.ID == paneID {
					ps.sent++
					ps.following, ps.wheelLeft = true, false
				}
			})
			return
		}
		a.update(func() {
			if ps.sel == nil || ps.sel.Pane.ID != paneID {
				return
			}
			a.hdcPrompt(ps, continueText, false, func(err error) {
				if err != nil {
					a.showError(err.Error())
				}
			})
		})
	}()
}

// hdcCodexSwitch sends Codex's "/model <slug> --reasoning=<level>", which
// codex takes without opening its picker; More in Codex… opens codex's own
// picker without popping open the sidebar terminal.
func (a *App) hdcCodexSwitch(ps *hdcPaneSt, opts herdr.AgentLaunch) func(model, effort string) {
	sw := a.hdcCodexSwitchOpt(ps, opts)
	return func(model, effort string) { sw(model, effort, false) }
}

func (a *App) hdcCodexSwitchOpt(ps *hdcPaneSt, opts herdr.AgentLaunch) func(model, effort string, shouldContinue bool) {
	return func(model, effort string, shouldContinue bool) {
		b, paneID := ps.sel.Backend, ps.sel.Pane.ID
		pane := ps.sel.Pane
		hadLimit := pane.UsageLimit != nil
		limitKey := hdcHealthKey(pane)
		hadSched := pane.ScheduledResume != nil
		cmd := herdr.CodexModelCommand(model, effort)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			before, _ := b.Screen(ctx, paneID, false)
			a.update(func() {
				a.hdcPrompt(ps, cmd, false, func(err error) {
					if err != nil {
						a.showError(err.Error())
						return
					}
					ps.sent++
					ps.following, ps.wheelLeft = true, false
					if hadLimit && limitKey != "" && model != "" {
						ps.dismissedHealth = limitKey
					}
					if hadSched && !shouldContinue && model != "" && b != nil {
						go func() {
							cctx, ccancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
							defer ccancel()
							_ = b.CancelScheduledResume(cctx, paneID)
						}()
					}
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
						defer cancel()
						ok := false
						for i := 0; i < 6 && !ok; i++ {
							if !hdcSleep(ctx, 400*time.Millisecond) {
								break
							}
							if after, err := b.Screen(ctx, paneID, false); err == nil {
								ok = herdr.CodexModelSwitched(before, after)
							}
						}
						a.update(func() {
							if ok {
								name := opts.ModelName(model)
								if effort != "" {
									name += " · " + hdsEffortName(effort)
								}
								if shouldContinue {
									a.showToast(i18n.T("herdr.health.switchedAndContinuing", "Switched to {{model}} — continuing…", "model", name))
								} else {
									a.showToast(i18n.T("herdr.info.model", "Model: {{model}}", "model", name))
								}
							}
						})
						if shouldContinue && b != nil {
							err := b.ResumeNow(ctx, paneID, hdcContinuePrompt(), true)
							a.update(func() {
								if err != nil {
									a.showError(err.Error())
								} else if ps.sel != nil && ps.sel.Pane.ID == paneID {
									ps.sent++
									ps.following, ps.wheelLeft = true, false
								}
							})
						}
					}()
				})
			})
		}()
	}
}
