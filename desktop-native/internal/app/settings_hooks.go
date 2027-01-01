package app

import (
	"fmt"
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The hooks.json editor: the events something runs at, each opening to
// its rules. Edits go to a local copy (Discard / Save in the caption
// while it differs), Reload re-reads the file.

func init() { settingsPages["hooks"] = (*App).settingsHooks }

// hkEvents is AVAILABLE_HOOKS: event and match-hint key.
var hkEvents = []struct{ value, hint string }{
	{"chat.message.willSend", "hooks.matchHints.messageContent"},
	{"chat.message.didReceive", ""},
	{"chat.system.transform", ""},
	{"chat.params.transform", ""},
	{"tool.willExecute", "hooks.matchHints.toolName"},
	{"tool.didExecute", "hooks.matchHints.toolName"},
	{"tool.onError", "hooks.matchHints.toolName"},
	{"thread.created", ""},
	{"thread.deleted", ""},
	{"thread.activated", ""},
	{"app.ready", ""},
	{"app.willQuit", ""},
}

func hkLabel(ev string) string {
	for _, h := range hkEvents {
		if h.value == ev {
			return g4T("hooks.events."+ev, ev)
		}
	}
	return ev
}

func hkHint(ev string) string {
	for _, h := range hkEvents {
		if h.value == ev && h.hint != "" {
			return g4T(h.hint, "")
		}
	}
	return ""
}

type hkDelTarget struct {
	rule   bool
	ev     string
	ri, ci int
}

type hkState struct {
	asked, loaded bool
	cfg           api.HKConfig // the server's
	edit          api.HKConfig // localConfig ?? config, bound to the inputs
	dirty         bool         // localConfig !== null
	path          string
	expanded      map[string]bool
	reloading     bool
	saving        bool
	del           g4Dlg
	delT          hkDelTarget
	drafts        map[string]*g3NumDraft // the timeout fields'
}

func (a *App) hkLoad(st *hkState) {
	client, ctx := a.client, a.ctx
	go func() {
		cfg, path, err := client.HKGet(ctx)
		a.update(func() {
			st.loaded = true
			if err != nil {
				return
			}
			st.cfg, st.path = cfg, path
			if !st.dirty {
				st.edit = cfg.Clone()
			}
		})
	}()
}

func (a *App) hkSave(st *hkState) {
	if !st.dirty || st.saving {
		return
	}
	st.saving = true
	client, ctx := a.client, a.ctx
	cfg := st.edit.Clone()
	go func() {
		out, err := client.HKPut(ctx, cfg)
		a.update(func() {
			st.saving = false
			if err != nil {
				// The renderer only logs it; the edits stay unsaved.
				return
			}
			st.cfg, st.edit, st.dirty = out, out.Clone(), false
		})
	}()
}

func (a *App) hkReload(st *hkState) {
	if st.reloading {
		return
	}
	st.reloading = true
	client, ctx := a.client, a.ctx
	go func() {
		out, err := client.HKReload(ctx)
		a.update(func() {
			st.reloading = false
			if err != nil {
				return
			}
			st.cfg, st.edit, st.dirty = out, out.Clone(), false
		})
	}()
}

// hkTouch marks the local copy edited (updateLocalConfig).
func hkTouch(st *hkState) { st.dirty = true }

func hkDeleteConfirm(st *hkState) {
	t := st.delT
	rules := st.edit.Rules[t.ev]
	if t.rule {
		if t.ri < len(rules) {
			rules = append(rules[:t.ri:t.ri], rules[t.ri+1:]...)
		}
		if len(rules) == 0 {
			delete(st.edit.Rules, t.ev)
			ev := st.edit.Events[:0:0]
			for _, e := range st.edit.Events {
				if e != t.ev {
					ev = append(ev, e)
				}
			}
			st.edit.Events = ev
		} else {
			st.edit.Rules[t.ev] = rules
		}
	} else if t.ri < len(rules) {
		cmds := rules[t.ri].Hooks
		if t.ci < len(cmds) {
			rules[t.ri].Hooks = append(cmds[:t.ci:t.ci], cmds[t.ci+1:]...)
		}
	}
	hkTouch(st)
	st.del.open = false
}

func (a *App) settingsHooks(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[hkState](s, "hooks")
	T := g4T
	if st.expanded == nil {
		st.expanded, st.drafts = map[string]bool{}, map[string]*g3NumDraft{}
		st.cfg.Rules, st.edit.Rules = map[string][]api.HKRule{}, map[string][]api.HKRule{}
	}
	if !st.asked && a.client != nil {
		st.asked = true
		a.hkLoad(st)
	}
	cfg := &st.edit
	count := ""
	if n := len(cfg.Events); n > 0 {
		count = strconv.Itoa(n)
	}
	sgStack(c, func() {
		sGroupActs(c.Key("hooks"), p, T("settings.hooks.title", "Hooks"), count, func() {
			if st.dirty {
				if sActText(c.Key("discard"), p, btnGhost, nil, T("hooks.discard", "Discard"), false) {
					st.edit, st.dirty = st.cfg.Clone(), false
				}
				if sActText(c.Key("save"), p, btnPrimary, nil, T("hooks.save", "Save"), st.saving) {
					a.hkSave(st)
				}
			}
			if sAct(c.Key("reload"), p, siHKRefreshCw, T("settings.hooks.reload", "Reload")) {
				a.hkReload(st)
			}
			if st.path != "" && sAct(c.Key("open"), p, siHKFolderOpen, T("settings.hooks.openFile", "Open hooks.json")) {
				openExternal("file://" + st.path)
			}
		}, func() {
			if !st.loaded {
				sLoadingRow(c, p)
				return
			}
			if len(cfg.Events) == 0 {
				sEmptyRow(c, p, T("settings.hooks.noHooks", "No hooks yet"), T("settings.hooks.noHooksHint", ""))
			}
			for _, ev := range cfg.Events {
				a.hkEvent(c.Key("ev-"+ev), p, st, ev)
			}
			a.hkAddEvent(c, p, st)
		})
		sgInset(c, func() { sDesc(c, p, T("settings.hooks.protocol", ""), 0) })
	})

	a.g4Modal(c, p, "hk-delete", &st.del, true, func(panel ui.Element) {
		title, desc := T("settings.hooks.deleteCommandConfirm", ""), T("settings.hooks.deleteCommandDesc", "")
		if st.delT.rule {
			title, desc = T("settings.hooks.deleteRuleConfirm", ""), T("settings.hooks.deleteRuleDesc", "")
		}
		g4AlertHeader(c, p, title, func() { g4Sm(c, desc, p.MutedForeground) })
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("hk-del-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel")}).Clicked() {
				st.del.open = false
			}
			if g4Btn(c.Key("hk-del-ok"), p, g4B{v: g4Danger, px: 13, label: T("common.delete", "Delete")}).Clicked() && st.del.open {
				hkDeleteConfirm(st)
			}
		})
	})
}

type hkChevKey struct{}

// hkTimeoutMax is the longest a command can be given here, in seconds.
const hkTimeoutMax = 3600

func hkStr(s string) *string { return &s }

// hkRule is one rule: what it is for, where the event has something to
// match, and the commands it runs.
func (a *App) hkRule(c *ui.Context, p *theme.Palette, st *hkState, ev string, ri int) {
	T := g4T
	rule := &st.edit.Rules[ev][ri]
	hint := hkHint(ev)
	matcher := ".*"
	if rule.Matcher != nil {
		matcher = *rule.Matcher
	}
	del := func() {
		if sItemDel(c.Key("del-rule"), p, siHKTrash2, T("settings.hooks.deleteRule", "Delete rule"), 1) {
			st.delT = hkDelTarget{rule: true, ev: ev, ri: ri}
			st.del.open = true
		}
	}
	ui.Column(c).Gap(sgNestGap).Padding(sgNestPad).Border(sgRule, p.Border).Radius(sgNestRadius).Children(func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			label := T("settings.hooks.everyTime", "Every time")
			// An event with nothing to match runs the rules that match "".
			match := hint != "" || matcher != "" && matcher != ".*"
			if match {
				label = T("settings.hooks.matcher", "Matches")
			}
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(0)
			if !match {
				ui.Box(c).Grow(1)
				del()
				return
			}
			m := matcher
			in := g4Input(c.Key("matcher"), p, &m, hint).Font(theme.FontMono).Label(T("settings.hooks.matcherHint", "")).
				Tooltip(T("settings.hooks.matcherHint", "")).Grow(1).Shrink(1).MinWidth(0)
			if in.Changed() && m != matcher {
				rule.Matcher = hkStr(m)
				hkTouch(st)
			}
			del()
		})
		for ci := range rule.Hooks {
			a.hkCommand(c.Key("cmd"+strconv.Itoa(ci)), p, st, ev, ri, ci)
		}
		if hkAdd(c.Key("add-cmd"), p, T("settings.hooks.addCommand", "Add command"), 0) {
			rule.Hooks = append(rule.Hooks, hkNewCommand())
			hkTouch(st)
		}
	})
}

// hkCommand is a rule's command: what to run, how long it may take, and
// whether it runs.
func (a *App) hkCommand(c *ui.Context, p *theme.Palette, st *hkState, ev string, ri, ci int) {
	T := g4T
	cmd := &st.edit.Rules[ev][ri].Hooks[ci]
	ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
		in := g4Input(c.Key("command"), p, &cmd.Command, T("settings.hooks.commandHint", "")).Font(theme.FontMono).Grow(1).Shrink(1).MinWidth(0)
		if in.Changed() {
			hkTouch(st)
		}
		timeout := 10000
		if cmd.Timeout != nil {
			timeout = *cmd.Timeout
		}
		key := fmt.Sprintf("%s/%d/%d", ev, ri, ci)
		d := st.drafts[key]
		if d == nil {
			d = &g3NumDraft{}
			st.drafts[key] = d
		}
		sNumUnit(c.Key("timeout"), p, T("settings.network.seconds", "seconds"), hkTimeoutMax, func() ui.Element {
			var in ui.Element
			label := T("settings.hooks.timeout", "Timeout")
			if v, ok := g3NumberInputStyled(c.Key("n"), p, d, float64(timeout)/1000, .001, hkTimeoutMax, false, false,
				func(e ui.Element) { in = e.Label(label).Tooltip(label) }); ok {
				ms := int(math.Round(v * 1000))
				cmd.Timeout = &ms
				hkTouch(st)
			}
			return in
		})
		on := cmd.Enabled == nil || *cmd.Enabled
		if sSwitch(c.Key("enabled"), p, T("settings.hooks.enabled", "Enabled"), on) {
			v := !on
			cmd.Enabled = &v
			hkTouch(st)
		}
		if sItemDel(c.Key("del-cmd"), p, siHKTrash2, T("settings.hooks.deleteCommand", "Delete command"), 1) {
			st.delT = hkDelTarget{ev: ev, ri: ri, ci: ci}
			st.del.open = true
		}
	})
}

// hkAddEvent is the group's last row: the events nothing runs at yet.
// Choosing one adds it with a rule to fill in.
func (a *App) hkAddEvent(c *ui.Context, p *theme.Palette, st *hkState) {
	cfg := &st.edit
	var opts []selOpt
	for _, h := range hkEvents {
		if _, ok := cfg.Rules[h.value]; !ok {
			opts = append(opts, selOpt{h.value, hkLabel(h.value)})
		}
	}
	if len(opts) == 0 {
		return
	}
	sRow(c, p, g4T("settings.hooks.addHookEvent", "Add an event"), "", func() {
		a.sw.selState("hk-event").hint = g4T("settings.hooks.selectEvent", "Choose…")
		ev, ok := a.sw.rowSelect(c, p, "hk-event", "", opts)
		if !ok {
			return
		}
		cfg.Events = append(cfg.Events, ev)
		cfg.Rules[ev] = []api.HKRule{hkNewRule()}
		st.expanded[ev] = true
		hkTouch(st)
	})
}

// hkNewRule is a rule for everything, with one command to fill in.
func hkNewRule() api.HKRule {
	return api.HKRule{Matcher: hkStr(".*"), Hooks: []api.HKCommand{hkNewCommand()}}
}

func hkNewCommand() api.HKCommand {
	to, on := 10000, true
	return api.HKCommand{Type: "command", Timeout: &to, Enabled: &on}
}

// hkEvent is an event as a row: when it is, its name in hooks.json, how
// many commands run at it. Open, its rules are under it.
func (a *App) hkEvent(c *ui.Context, p *theme.Palette, st *hkState, ev string) {
	T := g4T
	open := st.expanded[ev]
	rules := st.edit.Rules[ev]
	n := 0
	for _, r := range rules {
		n += len(r.Hooks)
	}
	sgRowRule(c, p)
	h := ui.ButtonBase(c.Key("hk-trig")).AlignItems(ui.Center).Gap(sgInlineX).Padding(sgRowPadY, sgCardPadX).MinHeight(sgRowH).Label(ev)
	rot := float32(0)
	if open {
		rot = 180
	}
	rot = fadeValue(h, hkChevKey{}, rot, hoverDuration)
	fg := p.MutedForeground
	if h.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(h, fgKey{}, fg, hoverDuration)
	h.Children(func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, hkLabel(ev)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Shrink(0)
			ui.Text(c, ev).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		})
		ui.Text(c, strconv.Itoa(n)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Shrink(0)
		ui.Icon(c, siHKChevronDown).Size(13, 13).Shrink(0).TextColor(fg).Rotate(rot)
	})
	if h.Clicked() {
		st.expanded[ev] = !open
	}
	if !open {
		return
	}
	ui.Column(c).Padding(0, sgCardPadX, sgCardPadY, sgCardPadX).Gap(sgNestGap).Children(func() {
		for ri := range rules {
			a.hkRule(c.Key(strconv.Itoa(ri)), p, st, ev, ri)
		}
		if hkAdd(c.Key("hk-add-rule"), p, T("settings.hooks.addRule", "Add rule"), sgNestPad) {
			st.edit.Rules[ev] = append(st.edit.Rules[ev], hkNewRule())
			hkTouch(st)
		}
	})
}

// hkAdd is a quiet "add" at the end of a list, its icon in line with the
// fields above it, inset from where it is put.
func hkAdd(c *ui.Context, p *theme.Palette, label string, inset float32) bool {
	return mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Icon: siHKPlus, Label: label}).AlignSelf(ui.Start).
		Margin(0, 0, 0, inset-sgButtonSmX).Clicked()
}
