package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// HooksSettings.tsx: the hooks.json editor. Edits go to a local copy
// (Discard / Save in the header while it differs), Reload re-reads the
// file, Open Config opens it.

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
	newEvent      string
	hl            int               // the highlighted item in the event list
	drafts        map[string]string // NumberField drafts
	numFocus      string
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
		st.expanded, st.drafts = map[string]bool{}, map[string]string{}
		st.cfg.Rules, st.edit.Rules = map[string][]api.HKRule{}, map[string][]api.HKRule{}
	}
	if !st.asked && a.client != nil {
		st.asked = true
		a.hkLoad(st)
	}
	if !st.loaded {
		sgSpinner(c, p, 26)
		return
	}
	cfg := &st.edit
	totalRules := 0
	for _, ev := range cfg.Events {
		totalRules += len(cfg.Rules[ev])
	}

	sgStack(c, func() {
		// Header
		sgToolbar(c, func() {
			ui.Row(c).AlignItems(ui.Center).Gap(sgChipIconX).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				if len(cfg.Events) == 0 {
					g4Sm(c, T("settings.hooks.noHooks", "No hooks configured"), p.MutedForeground)
				} else {
					g4Sm(c, T("settings.hooks.hooksCount", "", "count", len(cfg.Events)), p.MutedForeground)
				}
				if totalRules > 0 {
					g4Sm(c, "("+i18n.Counted(strconv.Itoa(totalRules), T("settings.hooks.rules", "rule(s)"))+")", p.MutedForeground)
				}
			})
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
				if st.dirty {
					if g4Btn(c.Key("hk-discard"), p, g4B{v: g4Outline, sm: true, px: 9.75, label: "Discard"}).Clicked() {
						st.edit, st.dirty = st.cfg.Clone(), false
					}
					o := g4B{v: g4Primary, sm: true, px: 9.75, label: "Save", disabled: st.saving}
					if st.saving {
						o.icon, o.spin, o.iconSize, o.px, o.gap = siLoaderCircle, true, 13, 8.45, 8.125
					}
					if g4Btn(c.Key("hk-save"), p, o).Clicked() {
						a.hkSave(st)
					}
				}
				if g4Btn(c.Key("hk-reload"), p, g4B{v: g4Outline, sm: true, icon: siHKRefreshCw, gap: 8.125, spin: st.reloading,
					label: T("settings.hooks.reload", "Reload"), disabled: st.reloading}).Clicked() {
					a.hkReload(st)
				}
				if g4Btn(c.Key("hk-open"), p, g4B{v: g4Outline, sm: true, icon: siHKFolderOpen, gap: 8.125,
					label: T("settings.hooks.openFile", "Open Config"), disabled: st.path == ""}).Clicked() {
					openExternal("file://" + st.path)
				}
			})
		})

		// Protocol hint, and the config file's path under it: text in line
		// with the cards' text.
		sgInset(c, func() {
			g4Xs(c, T("settings.hooks.protocol", ""), p.MutedForeground)
			if st.path != "" {
				ui.Box(c).Padding(sgCodePadY, sgCodePadX).Radius(sgCodeRadius).Background(p.Muted).AlignSelf(ui.Start).Shrink(1).MinWidth(0).Children(func() {
					g4Xs(c, st.path, p.MutedForeground).Font(theme.FontMono).MaxLines(1).Ellipsis("…")
				})
			}
		}).Gap(sgFieldY)

		if len(cfg.Events) == 0 {
			sgEmpty(c, func() {
				sgEmptyIcon(c, p, siHKWebhook, 48)
				g4Text(c, T("settings.hooks.noHooksHint", ""), 13, dnLH(13), 0, p.MutedForeground).Margin(0, 0, sgEmptyTextY, 0)
				g4Xs(c, T("settings.hooks.addHooksHint", ""), p.MutedForeground)
			})
		} else {
			sgList(c, func() {
				for _, ev := range cfg.Events {
					a.hkEventCard(c.Key("ev-"+ev), p, st, ev)
				}
			})
		}

		// Add hook event
		var avail []string
		for _, h := range hkEvents {
			if _, ok := cfg.Rules[h.value]; !ok {
				avail = append(avail, h.value)
			}
		}
		if len(avail) > 0 {
			if st.newEvent != "" && !hkHas(avail, st.newEvent) {
				st.newEvent = ""
			}
			sgToolbar(c, func() {
				ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					if v, ok := a.hkEventSelect(c, p, st, avail); ok {
						st.newEvent = v
					}
				})
				if g4Btn(c.Key("hk-add-event"), p, g4B{v: g4Outline, sm: true, icon: siHKPlus, gap: 8.125,
					label: T("settings.hooks.addHookEvent", "Add Hook Event"), disabled: st.newEvent == ""}).Clicked() && st.newEvent != "" {
					ev := st.newEvent
					if _, ok := cfg.Rules[ev]; !ok {
						cfg.Events = append(cfg.Events, ev)
						cfg.Rules[ev] = []api.HKRule{}
					}
					hkTouch(st)
					st.newEvent = ""
					st.expanded[ev] = true
				}
			})
		}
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

func hkHas(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

type hkChevKey struct{}

// hkEventCard is renderHookEvent: Card gap-2 py-3 holding the
// Collapsible header (chevron, event code chip, label, rules badge) and,
// open, its rules and Add Rule.
func (a *App) hkEventCard(c *ui.Context, p *theme.Palette, st *hkState, ev string) {
	T := g4T
	open := st.expanded[ev]
	rules := st.edit.Rules[ev]
	sCard(c, p, func() {
		ui.Column(c).Children(func() {
			h := ui.ButtonBase(c.Key("hk-trig")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgInlineX).Label(ev)
			rot := float32(0)
			if open {
				rot = 180
			}
			rot = fadeValue(h, hkChevKey{}, rot, hoverDuration)
			h.Children(func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
					ui.Icon(c, siHKChevronDown).Size(14, 14).TextColor(p.Foreground).Rotate(rot)
					ui.Box(c).Padding(sgChipPadY, sgCodePadX).Radius(sgCodeRadius).Background(p.Muted).Children(func() {
						g4Text(c, ev, textXs, 13, 600, p.Foreground).Font(theme.FontMono).MaxLines(1)
					})
					g4Sm(c, hkLabel(ev), p.MutedForeground).MaxLines(1)
				})
				g4Badge(c, p, g4BadgeSecondary, i18n.Counted(strconv.Itoa(len(rules)), T("settings.hooks.rules", "rule(s)")), nil)
			})
			if h.Clicked() {
				st.expanded[ev] = !open
			}
			if !open {
				return
			}
			ui.Column(c).Padding(sgStackY, 0, 0, 0).Gap(sgFieldY).Children(func() {
				ui.Column(c).Gap(sgFieldY).Children(func() {
					for ri := range rules {
						a.hkRule(c.Key(strconv.Itoa(ri)), p, st, ev, ri)
					}
				})
				if g4Btn(c.Key("hk-add-rule"), p, g4B{v: g4Outline, sm: true, icon: siHKPlus, gap: 8.125, fs: textXs,
					label: T("settings.hooks.addRule", "Add Rule")}).AlignSelf(ui.Start).Clicked() {
					st.edit.Rules[ev] = append(st.edit.Rules[ev], api.HKRule{Matcher: hkStr(".*"), Hooks: []api.HKCommand{}})
					hkTouch(st)
				}
			})
		})
	})
}

func hkStr(s string) *string { return &s }

// hkInput is Input className="h-8 text-xs font-mono": the density's
// 29.25 control at md:text-sm, in the mono face when mono.
func hkInput(c *ui.Context, p *theme.Palette, v *string, placeholder string, mono bool) ui.Element {
	in := g4Input(c, p, v, placeholder)
	if mono {
		in.Font(theme.FontMono)
	}
	return in
}

// hkTrash is the ghost size="icon" h-7 w-7 delete button: Trash2 12 in
// muted-foreground, red-500 on hover.
func hkTrash(c *ui.Context, p *theme.Palette, label string) bool {
	d := ui.ButtonBase(c).Size(sgIconBtn, sgIconBtn).Radius(sgCodeRadius).Center().Label(label).Shrink(0)
	fg := p.MutedForeground
	if d.Hovered() {
		fg = g4Red500
		d.Background(hoverFill(p))
	}
	d.Transition(colorFade(hoverDuration))
	d.Children(func() { ui.Icon(c, siHKTrash2).Size(13, 13).TextColor(fadeColor(d, g4BtnFgKey{}, fg, hoverDuration)) })
	return d.Clicked()
}

// hkRule is renderRule: the matcher with its hint, the commands badge
// and delete, the commands, and Add Command.
func (a *App) hkRule(c *ui.Context, p *theme.Palette, st *hkState, ev string, ri int) {
	T := g4T
	rule := &st.edit.Rules[ev][ri]
	hint := hkHint(ev)
	ui.Column(c).Gap(sgNestGap).Padding(sgNestPad).Border(sgRule, p.Border).Radius(sgNestRadius).Children(func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				var in ui.Element
				if rule.Matcher != nil {
					in = hkInput(c.Key("matcher"), p, rule.Matcher, T("settings.hooks.matcher", ""), true)
				} else {
					// A rule without one shows ".*" and keeps none until edited.
					m := ".*"
					in = hkInput(c.Key("matcher"), p, &m, T("settings.hooks.matcher", ""), true)
					if m != ".*" || in.Changed() {
						rule.Matcher = hkStr(m)
					}
				}
				if in.Changed() {
					hkTouch(st)
				}
				if hint != "" {
					g4Xs(c, T("settings.hooks.matcherHint", "")+": "+hint, p.MutedForeground).Margin(sgChipGap, 0, 0, 0)
				}
			})
			g4Badge(c, p, g4BadgeSecondary, i18n.Counted(strconv.Itoa(len(rule.Hooks)), T("settings.hooks.commands", "command(s)")), nil)
			if hkTrash(c.Key("del-rule"), p, T("settings.hooks.deleteRule", "Delete Rule")) {
				st.delT = hkDelTarget{rule: true, ev: ev, ri: ri}
				st.del.open = true
			}
		})
		// Commands
		ui.Column(c).Gap(sgChipGap).Padding(0, 0, 0, sgIconX).Children(func() {
			if len(rule.Hooks) == 0 {
				g4Xs(c, T("settings.hooks.noCommands", ""), p.MutedForeground).Italic().Padding(sgCodePadY, 0)
				return
			}
			for ci := range rule.Hooks {
				a.hkCommand(c.Key("cmd"+strconv.Itoa(ci)), p, st, ev, ri, ci)
			}
		})
		if g4Btn(c.Key("add-cmd"), p, g4B{v: g4Ghost, sm: true, icon: siHKPlus, gap: 8.125, fs: textXs,
			label: T("settings.hooks.addCommand", "Add Command")}).AlignSelf(ui.Start).Clicked() {
			to, on := 10000, true
			rule.Hooks = append(rule.Hooks, api.HKCommand{Type: "command", Command: "", Timeout: &to, Enabled: &on})
			hkTouch(st)
		}
	})
}

// hkCommand is renderCommand: Terminal, the command, the timeout
// NumberField, the enabled Switch and delete, on bg-muted/30.
func (a *App) hkCommand(c *ui.Context, p *theme.Palette, st *hkState, ev string, ri, ci int) {
	T := g4T
	cmd := &st.edit.Rules[ev][ri].Hooks[ci]
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgIconX).Radius(sgCodeRadius).Background(p.Muted.Alpha(0.3)).Children(func() {
		ui.Icon(c, siHKTerminal).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
		in := hkInput(c.Key("command"), p, &cmd.Command, T("settings.hooks.commandHint", ""), true).Grow(1).Shrink(1).MinWidth(0)
		if in.Changed() {
			hkTouch(st)
		}
		timeout := 10000
		if cmd.Timeout != nil {
			timeout = *cmd.Timeout
		}
		key := fmt.Sprintf("%s/%d/%d", ev, ri, ci)
		if v, ok := hkNumberField(c.Key("timeout"), p, st, key, timeout, 1); ok {
			cmd.Timeout = &v
			hkTouch(st)
		}
		on := cmd.Enabled == nil || *cmd.Enabled
		if sSwitch(c.Key("enabled"), p, T("settings.hooks.enabled", "Enabled"), on) {
			v := !on
			cmd.Enabled = &v
			hkTouch(st)
		}
		if hkTrash(c.Key("del-cmd"), p, T("settings.hooks.deleteCommand", "Delete Command")) {
			st.delT = hkDelTarget{ev: ev, ri: ri, ci: ci}
			st.del.open = true
		}
	})
}

// hkNumberField is NumberField className="w-20 h-8": a typed draft that
// applies once complete and in range, clamped (or reverted when empty)
// on blur or Enter.
func hkNumberField(c *ui.Context, p *theme.Palette, st *hkState, key string, value, lo int) (int, bool) {
	shown := strconv.Itoa(value)
	d, ok := st.drafts[key]
	if !ok || st.numFocus != key {
		d = shown
	}
	in := g4Input(c, p, &d, "").Width(65).Shrink(0).Tooltip(g4T("settings.hooks.timeout", "Timeout (ms)"))
	st.drafts[key] = d
	out, changed := value, false
	parse := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		return n, err == nil
	}
	if in.Changed() {
		if n, ok := parse(d); ok && n >= lo && n != value {
			out, changed = n, true
		}
	}
	if n, ok := x2NumStepped(in, float64(lo), x2Inf, func(s string) { st.drafts[key] = s }); ok && int(n) != value { // x2_numstep.go
		out, changed = int(n), true
	}
	commit := func() {
		n, ok := parse(d)
		if !ok {
			st.drafts[key] = shown
			return
		}
		n = max(n, lo)
		st.drafts[key] = strconv.Itoa(n)
		if n != value {
			out, changed = n, true
		}
	}
	switch {
	case in.Focused():
		if st.numFocus != key {
			st.numFocus = key
		}
		if in.Submitted() {
			commit()
		}
	case st.numFocus == key:
		st.numFocus = ""
		commit()
	}
	return out, changed
}

// hkEventSelect is the Select of events not yet configured: SelectTrigger
// flex-1 h-8 text-xs with the selectEvent placeholder, its items the mono
// event and its muted label.
func (a *App) hkEventSelect(c *ui.Context, p *theme.Palette, st *hkState, avail []string) (string, bool) {
	s := &a.sw
	ss := s.selState("hk-event")
	T := g4T
	trig := ui.ButtonBase(c.Key("hk-event")).Height(swControlH).Padding(0, sgInputPadX).Radius(swCardRadius).
		Border(sgRule, p.Input).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgIconX).
		Label(T("settings.hooks.selectEvent", "Select hook event"))
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if trig.Hovered() {
			bg = p.Input.Alpha(0.5)
		}
		trig.Background(bg)
	}
	trig.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			if st.newEvent == "" {
				g4Xs(c, T("settings.hooks.selectEvent", "Select hook event"), p.MutedForeground).MaxLines(1)
				return
			}
			hkEventItem(c, p, st.newEvent)
		})
		ui.Icon(c, siChevronDown).Size(13, 13).TextColor(p.MutedForeground).Opacity(0.5)
	})
	if trig.Clicked() {
		ss.open = !ss.open
		st.hl = 0
		for i, v := range avail {
			if v == st.newEvent {
				st.hl = i
			}
		}
	}
	picked, ok := "", false
	shown := mpSelectShown(&ss.pres, ss.open) // mp_settings.go
	if !shown {
		return picked, ok
	}
	open := ss.open
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuOffset, 0, 0, 0)
		tw := trig.Bounds().W
		popShadow(panel.MinWidth(max(tw+2, 104)).MaxHeight(300).Padding(sgStep4).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			ss.h = h
		}
		if ss.h > 0 && ab.Y+ab.H+7.25+ss.h > wh {
			ss.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			ss.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		if open {
			if panel.OverlayShortcut(0, ui.KeyDown) {
				st.hl = min(st.hl+1, len(avail)-1)
			}
			if panel.OverlayShortcut(0, ui.KeyUp) {
				st.hl = max(st.hl-1, 0)
			}
			if panel.OverlayShortcut(0, ui.KeyEnter) && st.hl < len(avail) {
				picked, ok = avail[st.hl], true
				ss.open = false
			}
		}
		panel.Children(func() {
			ui.Scroll(c).Children(func() {
				for i, v := range avail {
					it := ui.ButtonBase(c.Key(v)).Padding(sgMenuItemPadY, sgMenuCheckX, sgMenuItemPadY, sgMenuItemPadX).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Start).Label(v)
					if i < len(avail)-1 {
						it.Margin(0, 0, sgStep2, 0)
					}
					if it.Hovered() {
						st.hl = i
					}
					hi := float32(0.15)
					if p.Dark {
						hi = 0.25
					}
					if st.hl == i {
						it.Background(p.Primary.Alpha(hi))
					}
					it.Transition(colorFade(hoverDuration))
					it.Children(func() {
						hkEventItem(c, p, v)
						if v == st.newEvent {
							ui.Icon(c, siCheck).Size(13, 13).TextColor(p.MutedForeground).Absolute().Right(6.5).Top(4.875)
						}
					})
					if it.Clicked() && open {
						picked, ok = v, true
						ss.open = false
					}
				}
			})
		})
	})
	if open && !shown {
		ss.open = false
	}
	return picked, ok
}

// hkEventItem is an item's text: the mono event, then its muted label.
func hkEventItem(c *ui.Context, p *theme.Palette, ev string) {
	ui.Row(c).AlignItems(ui.Center).Gap(sgStackY).MinWidth(0).Children(func() {
		g4Xs(c, ev, p.Foreground).Font(theme.FontMono).MaxLines(1)
		g4Xs(c, hkLabel(ev), p.MutedForeground).MaxLines(1)
	})
}
