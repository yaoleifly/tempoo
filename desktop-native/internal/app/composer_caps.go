package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// CapabilitiesAction (src/components/CapabilitiesAction.tsx): the
// "Tools & Skills" composer action and its popover, holding the embedded
// ToolSelectorPanel (with the MCP server section) and SkillSelectorPanel,
// the shared search box and the bottom tab strip.

type (
	cmpCapsFgKey  struct{}
	cmpCapsGrad   struct{}
	cmpMCPHKey    struct{}
	cmpMCPOKey    struct{}
	cmpMCPChevKey struct{}
	cmpSpinKey    struct{}
	cmpTabFgKey   struct{}
)

// The popover's fixed geometry: h-[min(560px, available)] w-80,
// sideOffset 10, collisionPadding 16.
const (
	cmpCapsW      = 260
	cmpCapsMaxH   = 560
	cmpCapsOffset = 10
	cmpCapsPad    = 16
)

var (
	cmpMCPEase    = ui.CubicBezier(.33, 1, .68, 1) // the MCP section's height/opacity
	cmpFramerEase = ui.CubicBezier(.25, .1, .35, 1)
	// cmpGradEase is the list fade's framer tween, 200ms after a 100ms
	// delay, as one 300ms curve.
	cmpGradEase = func(t float32) float32 {
		u := (t*300 - 100) / 200
		if u <= 0 {
			return 0
		}
		if u >= 1 {
			return 1
		}
		return cmpFramerEase(u)
	}
	cmpEmerald = ui.RGBA(100, 140, 121, 0.7) // text-emerald-600/70
	cmpRed500  = ui.RGBA(177, 125, 120, 1)
)

var cmpToolIcons = map[string]*ui.SVG{
	"Glob": cmpFileSearch, "Grep": luSearch, "Read": cmpFileText, "Edit": cmpFileEdit, "Write": cmpFilePen,
	"NotebookEdit": cmpFileCode, "Bash": cmpSquareTerminal, "BashOutput": cmpScrollText, "KillShell": luCircleX,
	"WebFetch": luGlobe, "WebSearch": luSearch, "Task": cmpListChecks, "TodoWrite": cmpClipboardList,
	"EnterPlanMode": cmpPlayCircle, "ExitPlanMode": cmpStopCircle, "Skill": cmpZap, "SlashCommand": cmpSlash,
	"ToolSearch": luWrench,
}

var cmpToolGroupIcons = map[string]*ui.SVG{"workspace": cmpFolderOpen, "shell": luTerminal, "web": luGlobe, "planning": cmpListTodo}

// cmpSkillGroups is SkillSelectorPanel's source order.
var cmpSkillGroups = []struct {
	source, key, fallback string
	icon                  *ui.SVG
}{
	{"bundled", "chat.skills.bundled", "Built-in", cmpPackage},
	{"personal", "chat.skills.personal", "Personal skills", cmpUser},
	{"claude-code", "chat.skills.claudeCode", "Claude Code skills", luTerminal},
	{"codex", "chat.skills.codex", "Codex CLI", luTerminal},
	{"marketplace", "chat.skills.marketplace", "Marketplace skills", cmpStore},
	{"project", "chat.skills.project", "Project skills", cmpFolderGit2},
}

// cmpCaps is the trigger and its popover, a hover card of the composer's
// bar (composer_cards.go); opened from the + menu it is a click
// popover instead, hung from More, until an outside press or Escape.
func (a *App) cmpCaps(c *ui.Context, p *theme.Palette, key string, disabled bool, more ui.Element) {
	tools, skills := a.cmpTools(key), a.cmpSkills(key)
	total, toolCount, skillCount := a.cmpCapsCounts(key)
	h := &a.cmp.capsP
	if !h.open {
		a.cmp.capsPinned = false
	}

	// The trigger shows while a pick is made; with every tool on auto it
	// lives in the + menu (composer_more.go), whose button the card
	// then hangs from.
	b := more
	if total > 0 {
		b = cmpAction(c, p, i18n.T("chat.capabilities.button", "Tools & Skills"), disabled)
		fg := p.Foreground.Alpha(0.85)
		if b.Hovered() && !disabled {
			fg = p.Foreground
		}
		fg = fadeColor(b, cmpCapsFgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, luSlidersHorizontal).Size(13, 13).TextColor(fg)
			ui.Text(c, itoa(total)).FontSize(11).FontWeight(500).LineHeight(1).TextColor(fg)
		})
		if a.cmp.capsPinned {
			b = more
		}
	}
	trigger := total > 0 && !a.cmp.capsPinned
	if !h.claim(key, trigger && b.Hovered() && !disabled) {
		return
	}

	if trigger {
		in := (b.Hovered() && !disabled) || (h.open && a.cmp.capsIn)
		h.track(a, c, b, in, b.Clicked() && !disabled)
	}
	if disabled {
		h.open = false
	}
	if !h.open {
		a.cmp.capsQ = ""
		a.cmp.capsMCPOpen = false
	} else {
		a.cmpLoadLists()
	}

	// h-[min(560px, available-height)]: below while 560 fits there, else
	// over the trigger, as tall as fits.
	_, wh := c.Size()
	ab := b.Bounds()
	hh := float32(cmpCapsMaxH)
	if below := wh - (ab.Y + ab.H) - cmpCapsOffset - cmpCapsPad; below < cmpCapsMaxH {
		hh = max(min(cmpCapsMaxH, ab.Y-cmpCapsOffset-cmpCapsPad), 120)
	}

	panel := a.cmpCard(c, p, b, h, cmpCapsW, cmpCapsOffset, func(panel ui.Element) {
		panel.Height(hh)
		panel.Children(func() {
			if a.cmp.capsTab == "skills" {
				a.cmpSkillsPanel(c, p, key, skills, disabled)
			} else {
				a.cmpToolsPanel(c, p, key, tools, disabled, h.pres.entering)
			}
			a.cmpCapsSearch(c, p)
			a.cmpCapsTabs(c, p, key, toolCount, skillCount)
		})
	})
	a.cmp.capsIn = panel.Hovered()
}

// cmpCapsCounts is how many tools and skills the thread picked by hand
// (none while each list is on auto).
func (a *App) cmpCapsCounts(key string) (total, toolCount, skillCount int) {
	tools, skills := a.cmpTools(key), a.cmpSkills(key)
	if !tools.auto {
		toolCount = len(tools.ids) + len(a.cmp.mcp[key])
	}
	if !skills.auto {
		skillCount = len(skills.ids)
	}
	return toolCount + skillCount, toolCount, skillCount
}

func (a *App) cmpCapsSearch(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Shrink(0).Padding(6.5, 9.75).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		in := ui.TextInputBase(c, &a.cmp.capsQ).PlainSelection().TextColor(p.Foreground).
			Placeholder(i18n.T("chat.capabilities.searchPlaceholder", "Search tools & skills...")).
			Height(22.75).Padding(0, 6.5, 0, 22.75).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent).
			FontSize(textSm).LineHeight(lhSm)
		if in.Focused() {
			in.InsetShadow(0, 0, 0, 1, p.Ring)
		}
		ui.Icon(c, luSearch).Size(11.375, 11.375).TextColor(p.MutedForeground).
			Absolute().Left(16.25).Top(6.5 + (22.75-11.375)/2)
	})
}

func (a *App) cmpCapsTabs(c *ui.Context, p *theme.Palette, key string, toolCount, skillCount int) {
	ui.Row(c).Shrink(0).Padding(0, 6.5).Gap(3.25).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		tabs := []struct {
			id, label string
			count     int
		}{
			{"tools", i18n.T("chat.tools.button", "Tools"), toolCount},
			{"skills", i18n.T("chat.skills.title", "Skills"), skillCount},
		}
		for _, t := range tabs {
			active := a.cmp.capsTab == t.id
			tb := ui.ButtonBase(c.Key("cap-tab-"+t.id)).Padding(6.5, 8.125, 8.125, 8.125).AlignItems(ui.Baseline).Label(t.label)
			col := p.MutedForeground
			if active || tb.Hovered() {
				col = p.Foreground
			}
			col = fadeColor(tb, cmpTabFgKey{}, col, hoverDuration)
			count := t.count
			label := t.label
			tb.Children(func() {
				ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(col)
				if count > 0 {
					ui.Text(c, itoa(count)).FontSize(11).LineHeight(lhSm*textSm/11).TextColor(p.MutedForeground).Margin(0, 0, 0, 3.25)
				}
				if active {
					ui.Box(c).Absolute().Top(-1).Left(8.125).Right(8.125).Height(1.625).Radius(0.8125).Background(p.Foreground)
				}
			})
			if tb.Clicked() && !active {
				a.cmp.capsTab = t.id
				a.cmp.capsMCPOpen = false
			}
		}
		if a.cmp.capsTab == "tools" {
			ui.Spacer(c)
			compact := a.cmpCompactView(key)
			ic := cmpLayoutGrid
			if compact {
				ic = cmpLayoutList
			}
			lb := ghostIcon{w: 22.75, radius: radiusXl, icon: 13, fg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}.
				build(c, p, ic, i18n.T("chat.tools.switchLayout", "Switch layout"))
			lb.Margin(0, 1.625, 0, 0)
			if lb.Clicked() {
				a.cmpSetCompactView(key, !compact)
			}
		}
	})
}

// cmpPillButton is Button size="sm" (h-8 → 26 under the UI density, px-3,
// a pill at that height) in the default, secondary, outline or ghost
// variant, with text at size fs.
func cmpPillButton(c *ui.Context, p *theme.Palette, variant, label string, fs float32, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).Padding(0, 9.75).Radius(13).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Disabled(disabled).Shrink(0)
	polDenBtn(b, 26, false)
	hovered := b.Hovered() && !disabled
	fg := p.Foreground
	switch variant {
	case "default":
		bg := p.Primary
		if hovered {
			bg = p.Primary.Alpha(0.9)
		}
		b.Background(bg)
		fg = p.PrimaryForeground
	case "secondary":
		bg := p.Secondary
		if hovered {
			bg = p.Secondary.Alpha(0.8)
		}
		b.Background(bg)
		fg = p.SecondaryFg
	case "outline":
		if p.Dark {
			bg := p.Input.Alpha(0.3)
			if hovered {
				bg = p.Input.Alpha(0.5)
			}
			b.Background(bg).Border(1, p.Input)
		} else {
			b.Border(1, p.Border)
			if hovered {
				b.Background(hoverFill(p))
			}
		}
	default: // ghost
		if hovered {
			b.Background(p.Muted.Alpha(0.5))
		}
	}
	b.Transition(colorFade(hoverDuration))
	lh := float32(lhSm)
	if fs != textSm {
		lh = lhXs
	}
	return b.Children(func() {
		ui.Text(c, label).FontSize(fs).FontWeight(500).LineHeight(lh).TextColor(fg).MaxLines(1)
	})
}

// ---- ToolSelectorPanel ----

type cmpCapsTool struct {
	id, label, desc string
	icon            *ui.SVG
}

func (a *App) cmpToolsPanel(c *ui.Context, p *theme.Palette, key string, sel cmpSel, disabled, freshGrad bool) {
	q := strings.ToLower(strings.TrimSpace(a.cmp.capsQ))
	compact := a.cmpCompactView(key)
	on := map[string]bool{}
	if !sel.auto {
		for _, id := range sel.ids {
			on[id] = true
		}
	}
	// MCP tools of the selected servers (matched by server name, as
	// ToolSelectorPanel does).
	selSrv := map[string]bool{}
	for _, id := range a.cmp.mcp[key] {
		selSrv[id] = true
	}
	var mcpTools []api.CmpMCPTool
	for _, t := range a.cmp.mcpTools {
		if selSrv[t.ServerName] {
			mcpTools = append(mcpTools, t)
		}
	}

	// header: Auto | Select all | Clear all
	ui.Column(c).Shrink(0).Padding(9.75, 13).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		a.qwQcToolsTitle(c, p, key) // standalone header in Quick Chat (qw_qc_compact.go)
		ui.Row(c).Wrap().Gap(6.5).AlignItems(ui.Center).Children(func() {
			v := "outline"
			if sel.auto {
				v = "default"
			}
			if cmpPillButton(c.Key("t-auto"), p, v, i18n.T("chat.tools.auto", "Auto"), textSm, false).Clicked() {
				a.cmpSetTools(key, cmpSel{auto: true})
			}
			if cmpPillButton(c.Key("t-all"), p, "secondary", i18n.T("chat.tools.selectAll", "Select all"), textSm, false).Clicked() {
				ids := append([]string(nil), cmpAllToolKeys...)
				for _, t := range mcpTools {
					ids = append(ids, t.ID)
				}
				a.cmpSetTools(key, cmpSel{ids: ids})
			}
			if cmpPillButton(c.Key("t-none"), p, "ghost", i18n.T("chat.tools.clearAll", "Clear all"), textSm, false).Clicked() {
				if sel.auto || len(sel.ids) > 0 {
					a.cmpSetTools(key, cmpSel{})
				}
			}
		})
		if sel.auto {
			ui.Text(c, i18n.T("chat.tools.autoDescription", "Let Alma automatically select the most relevant tools based on your message.")).
				FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(6.5, 0, 0, 0)
		}
	})

	// the groups
	type group struct {
		id, label string
		icon      *ui.SVG
		mcp       bool
		tools     []cmpCapsTool
	}
	var groups []group
	for _, g := range cmpToolGroupOrder {
		gr := group{id: g, label: i18n.T("chat.tools.groups."+g, g), icon: cmpToolGroupIcons[g]}
		for _, d := range cmpToolDefs {
			if d.group != g {
				continue
			}
			t := cmpCapsTool{id: d.key, label: i18n.T("chat.tools.items."+d.key+".label", d.key),
				desc: i18n.T("chat.tools.items."+d.key+".description", ""), icon: cmpToolIcons[d.key]}
			if q != "" && !strings.Contains(strings.ToLower(t.label+" "+t.desc+" "+t.id), q) {
				continue
			}
			gr.tools = append(gr.tools, t)
		}
		if len(gr.tools) > 0 || q == "" {
			groups = append(groups, gr)
		}
	}
	for _, t := range mcpTools {
		if q != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description+" "+t.ServerName), q) {
			continue
		}
		desc := t.Description
		if desc == "" {
			desc = "MCP tool"
		}
		ct := cmpCapsTool{id: t.ID, label: t.Name, desc: desc, icon: cmpPlug}
		if n := len(groups); n > 0 && groups[n-1].mcp && groups[n-1].id == t.ServerName {
			groups[n-1].tools = append(groups[n-1].tools, ct)
			continue
		}
		groups = append(groups, group{id: t.ServerName, label: t.ServerName, icon: cmpServer, mcp: true, tools: []cmpCapsTool{ct}})
	}

	ui.Column(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
		sc := ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0)
		a.qwQcToolsListMax(sc, key) // max-h-[260px] in Quick Chat
		if compact {
			sc.Padding(9.75)
		} else {
			sc.Padding(6.5, 6.5, 6.5, 0)
		}
		sc.Children(func() {
			for gi, g := range groups {
				a.cmpToolGroup(c.Key("tg-"+g.id), p, key, sel, on, g.label, g.icon, g.mcp, g.tools, compact, disabled, gi == len(groups)-1)
			}
		})
		if !compact {
			gr := ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(26)
			if freshGrad {
				gr.Jump(cmpCapsGrad{}, 0)
			}
			o := gr.AnimateWith(cmpCapsGrad{}, 1, 300*time.Millisecond, cmpGradEase)
			gr.LinearGradient(ui.LinearGradient{From: p.Popover.Alpha(0), To: p.Popover, Angle: 180}).Opacity(o)
		}
	})
	a.cmpCapsMCP(c, p, key, disabled, q)
}

func (a *App) cmpToolGroup(c *ui.Context, p *theme.Palette, key string, sel cmpSel, on map[string]bool,
	label string, icon *ui.SVG, mcp bool, tools []cmpCapsTool, compact, disabled, last bool) {
	ids := make([]string, len(tools))
	all := !sel.auto && len(tools) > 0
	some := false
	for i, t := range tools {
		ids[i] = t.id
		if on[t.id] {
			some = true
		} else {
			all = false
		}
	}
	g := ui.Column(c)
	if compact {
		if !last {
			g.Margin(0, 0, 9.75, 0)
		}
	} else {
		g.Padding(6.5, 13)
	}
	g.Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6.5).Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Shrink(1).Children(func() {
				is, fs, lh := float32(11.375), float32(textXs), float32(lhXs)
				if compact {
					is, fs, lh = 9.75, 10.5, 1.4
				}
				ui.Icon(c, icon).Size(is, is).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(c, label).FontSize(fs).FontWeight(500).LineHeight(lh).TextColor(p.MutedForeground).MaxLines(1)
				if mcp {
					ui.Box(c).Padding(1.625, 3.25).Radius(3.25).Background(p.Muted).Children(func() {
						ui.Text(c, "MCP").FontSize(9).FontWeight(500).LineHeight(1.4).TextColor(p.MutedForeground)
					})
				}
			})
			gl := i18n.T("chat.tools.selectGroup", "Select group")
			gi := luSquareCheckBig
			if all {
				gl, gi = i18n.T("chat.tools.clearGroup", "Clear group"), cmpSquareMinus
			}
			w, is := float32(22.75), float32(13)
			if compact {
				w, is = 16.25, 9.75
			}
			gb := ghostIcon{w: w, radius: radiusMd, icon: is, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5), disabled: disabled}.
				build(c, p, gi, gl)
			if gb.Clicked() && !disabled {
				if all && some {
					a.cmpClearToolGroup(key, sel, ids)
				} else {
					a.cmpSelectToolGroup(key, sel, ids)
				}
			}
		})
		box := ui.Column(c).Gap(6.5).Margin(6.5, 0, 0, 0)
		if compact {
			box = ui.Row(c).Wrap().Gap(8.125).Margin(4.875, 0, 0, 0)
		}
		box.Children(func() {
			for _, t := range tools {
				if compact {
					a.cmpToolCell(c.Key("tc-"+t.id), p, key, sel, t, on[t.id], disabled)
				} else {
					a.cmpToolRow(c.Key("tr-"+t.id), p, key, sel, t, on[t.id], disabled)
				}
			}
		})
	})
}

func (a *App) cmpToolRow(c *ui.Context, p *theme.Palette, key string, sel cmpSel, t cmpCapsTool, checked, disabled bool) {
	row := ui.ButtonBase(c).Margin(0, -6.5).Padding(4.875, 6.5).Gap(9.75).Radius(radiusMd).AlignItems(ui.Start).
		Label(t.label).Disabled(disabled)
	if row.Hovered() && !disabled {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration)).Children(func() {
		cmpCheckBox(c, p, checked)
		ui.Column(c).Grow(1).Shrink(1).Children(func() {
			ui.Text(c, t.label).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
			ui.Text(c, t.desc).FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground)
		})
	})
	if row.Clicked() && !disabled {
		a.cmpToggleTool(key, sel, t.id, !checked)
	}
}

func (a *App) cmpToolCell(c *ui.Context, p *theme.Palette, key string, sel cmpSel, t cmpCapsTool, checked, disabled bool) {
	cell := ui.ButtonBase(c).Size(26, 26).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
		Label(t.label).Disabled(disabled)
	a.mrTooltip(c, p, cell, "tool|"+t.id, mrBottom, 156, !disabled, func() { // mr_tips.go
		ui.Column(c).Children(func() {
			ui.Text(c, t.label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.PopoverForeground)
			ui.Text(c, t.desc).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
	})
	fg := p.MutedForeground
	if checked {
		fg = p.Primary
		cell.Background(p.Primary.Alpha(0.2)).Shadow(0, 0, 0, 1, p.Primary.Alpha(0.3))
	}
	if cell.Hovered() && !disabled {
		cell.Background(rowHover(p))
	}
	cell.Transition(colorFade(rowDuration))
	fg = fadeColor(cell, fgKey{}, fg, rowDuration)
	cell.Children(func() { ui.Icon(c, t.icon).Size(13, 13).TextColor(fg) })
	if cell.Clicked() && !disabled {
		a.cmpToggleTool(key, sel, t.id, !checked)
	}
}

// cmpToggleTool is handleToggle: from auto a toggle picks just that tool.
func (a *App) cmpToggleTool(key string, sel cmpSel, id string, value bool) {
	if sel.auto {
		if value {
			a.cmpSetTools(key, cmpSel{ids: []string{id}})
		} else {
			a.cmpSetTools(key, cmpSel{})
		}
		return
	}
	has := false
	out := make([]string, 0, len(sel.ids)+1)
	for _, t := range sel.ids {
		if t == id {
			has = true
			if !value {
				continue
			}
		}
		out = append(out, t)
	}
	if has == value {
		return
	}
	if value {
		out = append(out, id)
	}
	a.cmpSetTools(key, cmpSel{ids: out})
}

func (a *App) cmpSelectToolGroup(key string, sel cmpSel, ids []string) {
	cmpSelectGroup(sel, ids, func(s cmpSel) { a.cmpSetTools(key, s) })
}

func (a *App) cmpClearToolGroup(key string, sel cmpSel, ids []string) {
	cmpClearGroup(sel, ids, func(s cmpSel) { a.cmpSetTools(key, s) })
}

// cmpSelectGroup adds a group's ids to a selection (Auto becomes just the
// group), for tools and skills alike.
func cmpSelectGroup(sel cmpSel, ids []string, set func(cmpSel)) {
	if sel.auto {
		set(cmpSel{ids: append([]string(nil), ids...)})
		return
	}
	have := map[string]bool{}
	for _, t := range sel.ids {
		have[t] = true
	}
	out := append([]string(nil), sel.ids...)
	for _, id := range ids {
		if !have[id] {
			out = append(out, id)
		}
	}
	if len(out) != len(sel.ids) {
		set(cmpSel{ids: out})
	}
}

func cmpClearGroup(sel cmpSel, ids []string, set func(cmpSel)) {
	if sel.auto {
		return
	}
	drop := map[string]bool{}
	for _, id := range ids {
		drop[id] = true
	}
	out := make([]string, 0, len(sel.ids))
	for _, t := range sel.ids {
		if !drop[t] {
			out = append(out, t)
		}
	}
	if len(out) != len(sel.ids) {
		set(cmpSel{ids: out})
	}
}

// ---- the MCP server section ----

func (a *App) cmpCapsMCP(c *ui.Context, p *theme.Palette, key string, disabled bool, q string) {
	open := a.cmp.capsMCPOpen
	selected := a.cmp.mcp[key]
	ui.Column(c).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		hdr := ui.Row(c).AlignItems(ui.Center).Padding(0, 13, 0, 0)
		if hdr.Hovered() {
			hdr.Background(rowHover(p))
		}
		hdr.Transition(colorFade(hoverDuration)).Children(func() {
			tg := ui.ButtonBase(c).Grow(1).Padding(8.125, 0, 8.125, 13).Gap(4.875).Justify(ui.Start).AlignItems(ui.Center).
				Label(i18n.T("chat.mcp.title", "MCP servers")).Children(func() {
				ch := ui.Icon(c, luChevronRight).Size(11.375, 11.375).TextColor(p.MutedForeground)
				rot := float32(0)
				if open {
					rot = 90
				}
				ch.Rotate(ch.AnimateWith(cmpMCPChevKey{}, rot, rowDuration, twDefault))
				ui.Icon(c, cmpPlug).Size(11.375, 11.375).TextColor(p.MutedForeground)
				ui.Text(c, i18n.T("chat.mcp.title", "MCP servers")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if n := len(selected); n > 0 {
					ui.Text(c, itoa(n)).FontSize(11).FontWeight(500).LineHeight(1).TextColor(p.MutedForeground).Margin(0, 0, 0, 3.25)
				}
			})
			if tg.Clicked() {
				a.cmp.capsMCPOpen = !open
			}
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
				rl := i18n.T("chat.mcp.refresh", "Refresh MCP servers")
				rb := ui.ButtonBase(c).Size(19.5, 19.5).Radius(9.75).Justify(ui.Center).AlignItems(ui.Center).
					Label(rl).Disabled(a.cmp.capsRefresh)
				a.mrTooltip(c, p, rb, "mcp-refresh", mrBottom, 0, !a.cmp.capsRefresh, func() { mrTipText(c, p, rl) }) // mr_tips.go
				if rb.Hovered() && !a.cmp.capsRefresh {
					rb.Background(rowHover(p))
				}
				spin := a.cmp.capsRefresh
				rb.Transition(colorFade(hoverDuration)).Children(func() {
					ic := ui.Icon(c, cmpRefreshCw).Size(11.375, 11.375).TextColor(p.Foreground)
					if spin {
						ic.Spinning(cmpSpinKey{}, time.Second)
					}
				})
				if rb.Clicked() && !a.cmp.capsRefresh {
					a.cmpRefreshMCP()
				}
				sl := i18n.T("chat.mcp.openSettings", "Open MCP Settings")
				sb := ghostIcon{w: 19.5, radius: 9.75, icon: 11.375, fg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}.build(c, p, cmpSettings, sl)
				if sb.Clicked() {
					a.openSettingsTab("mcp", "")
				}
			})
		})

		body := ui.Column(c).Clip()
		natural := a.cmp.capsMCPH
		if natural == 0 {
			natural = 150
		}
		target, op := float32(0), float32(0)
		if open {
			target, op = natural, 1
		}
		hv := body.AnimateWith(cmpMCPHKey{}, target, 250*time.Millisecond, cmpMCPEase)
		ov := body.AnimateWith(cmpMCPOKey{}, op, 250*time.Millisecond, cmpMCPEase)
		body.Height(hv).Opacity(ov)
		if open || hv > 0.01 {
			body.Children(func() {
				inner := ui.Column(c).Shrink(0).Padding(9.75, 13)
				inner.Children(func() { a.cmpCapsMCPBody(c, p, key, disabled, q) })
				if bh := inner.Bounds().H; bh > 0 {
					a.cmp.capsMCPH = bh
				}
			})
		}
	})
}

func (a *App) cmpCapsMCPBody(c *ui.Context, p *theme.Palette, key string, disabled bool, q string) {
	ui.Text(c, i18n.T("chat.mcp.description", "Select MCP servers to enable for this conversation.")).
		FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
	var enabled []api.MCServer
	for _, s := range a.cmp.mcpServers {
		if s.Enabled {
			enabled = append(enabled, s)
		}
	}
	switch {
	case a.cmp.listsAt.IsZero():
		ui.Row(c).Justify(ui.Center).Padding(13, 0).Children(func() {
			ic := ui.Icon(c, cmpLoader2).Size(16.25, 16.25).TextColor(p.MutedForeground)
			ic.Spinning(cmpSpinKey{}, time.Second)
		})
	case len(enabled) == 0:
		ui.Column(c).AlignItems(ui.Center).Padding(9.75, 0).Children(func() {
			ui.Icon(c, cmpServer).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 6.5, 0)
			ui.Text(c, i18n.T("chat.mcp.noServers", "No MCP servers installed")).FontSize(textXs).LineHeight(lhXs).
				TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
			if cmpPillButton(c, p, "outline", i18n.T("chat.mcp.installServers", "Install Servers"), textXs, false).Clicked() {
				a.openSettingsTab("mcp", "")
			}
		})
	default:
		ui.Row(c).Wrap().Gap(6.5).Margin(0, 0, 6.5, 0).Children(func() {
			if cmpPillButton(c.Key("m-all"), p, "secondary", i18n.T("chat.mcp.selectAll", "Select all"), textXs, disabled).Clicked() {
				ids := make([]string, len(enabled))
				for i, s := range enabled {
					ids[i] = s.ID
				}
				a.cmpSetMCP(key, ids)
				if len(a.cmp.mcpTools) == 0 {
					a.cmpReloadLists()
				}
			}
			if cmpPillButton(c.Key("m-none"), p, "ghost", i18n.T("chat.mcp.clearAll", "Clear all"), textXs, disabled).Clicked() {
				a.cmpSetMCP(key, []string{})
			}
		})
		sel := map[string]bool{}
		for _, id := range a.cmp.mcp[key] {
			sel[id] = true
		}
		ui.Scroll(c).MaxHeight(120).Children(func() {
			ui.Column(c).Gap(3.25).Children(func() {
				for _, s := range enabled {
					if q != "" && !strings.Contains(strings.ToLower(s.Name), q) {
						continue
					}
					a.cmpMCPRow(c.Key("mcp-"+s.ID), p, key, s, sel[s.ID], disabled)
				}
			})
		})
	}
}

func (a *App) cmpMCPRow(c *ui.Context, p *theme.Palette, key string, s api.MCServer, on, disabled bool) {
	row := ui.Row(c).Gap(8.125).Padding(4.875, 6.5).Radius(radiusMd).AlignItems(ui.Center)
	switch {
	case row.Hovered():
		row.Background(rowHover(p))
	case on:
		row.Background(p.Muted.Alpha(0.6))
	}
	toggled := false
	row.Transition(colorFade(hoverDuration)).Children(func() {
		if cmpSwitch(c, p, s.Name, on, disabled) {
			toggled = true
		}
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(4.875).AlignItems(ui.Center).Children(func() {
			switch s.Status {
			case "connected":
				ui.Icon(c, cmpCheckCircle).Size(9.75, 9.75).TextColor(cmpEmerald).Shrink(0)
			case "connecting":
				ic := ui.Icon(c, cmpLoader2).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
				ic.Spinning(cmpSpinKey{}, time.Second)
			case "error":
				ui.Icon(c, luCircleAlert).Size(9.75, 9.75).TextColor(cmpRed500).Shrink(0)
			default:
				ui.Icon(c, cmpServer).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
			}
			ui.Text(c, s.Name).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
		})
		if s.Status == "error" && s.LastError != "" {
			ui.Box(c).Padding(0, 3.25).Radius(radiusMd).Background(p.Destructive).Children(func() {
				ui.Text(c, i18n.T("chat.mcp.error", "Error")).FontSize(9).FontWeight(500).LineHeight(1.4).TextColor(ui.RGBA(255, 255, 255, 1))
			})
		}
	})
	if !toggled {
		return
	}
	cur := a.cmp.mcp[key]
	if !on {
		a.cmpSetMCP(key, append(append([]string(nil), cur...), s.ID))
		if len(a.cmp.mcpTools) == 0 {
			a.cmpReloadLists()
		}
		return
	}
	out := make([]string, 0, len(cur))
	for _, id := range cur {
		if id != s.ID {
			out = append(out, id)
		}
	}
	a.cmpSetMCP(key, out)
}

// cmpReloadLists refetches the servers, skills and MCP tools now (SWR's
// mutate), past the 5s dedupe.
func (a *App) cmpReloadLists() {
	if a.cmp.listsLoading {
		return
	}
	a.cmp.listsAt, a.cmp.listsBy = time.Time{}, nil
	a.cmpLoadLists()
}

// cmpRefreshMCP is handleRefreshMCP: reconnect every server, then reload
// the servers and their tools.
func (a *App) cmpRefreshMCP() {
	if a.client == nil {
		return
	}
	a.cmp.capsRefresh = true
	cl := a.client
	go func() {
		_ = cl.CmpMCPRefresh(a.ctx)
		a.update(func() {
			a.cmp.capsRefresh = false
			a.cmpReloadLists()
		})
	}()
}

// ---- SkillSelectorPanel ----

func (a *App) cmpSkillsPanel(c *ui.Context, p *theme.Palette, key string, sel cmpSel, disabled bool) {
	q := strings.ToLower(strings.TrimSpace(a.cmp.capsQ))
	var all, shown []api.SKSkill
	for _, s := range a.cmp.skillList {
		if !s.Enabled {
			continue
		}
		all = append(all, s)
		if q == "" || strings.Contains(strings.ToLower(s.Name+" "+s.Description), q) {
			shown = append(shown, s)
		}
	}
	on := map[string]bool{}
	if !sel.auto {
		for _, id := range sel.ids {
			on[id] = true
		}
	}
	// header: Auto | Select all | Clear all, the same as the tools tab's
	// (X: @zhangwj9991).
	ui.Column(c).Shrink(0).Padding(9.75, 13).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Wrap().Gap(6.5).AlignItems(ui.Center).Children(func() {
			v := "outline"
			if sel.auto {
				v = "default"
			}
			if cmpPillButton(c.Key("s-auto"), p, v, i18n.T("chat.skills.auto", "Auto"), textSm, disabled).Clicked() && !disabled {
				a.cmpSetSkills(key, cmpSel{auto: true})
			}
			if cmpPillButton(c.Key("s-all"), p, "secondary", i18n.T("chat.skills.selectAll", "Select all"), textSm, disabled).Clicked() && !disabled {
				ids := make([]string, len(all))
				for i, s := range all {
					ids[i] = s.ID
				}
				a.cmpSetSkills(key, cmpSel{ids: ids})
			}
			if cmpPillButton(c.Key("s-none"), p, "ghost", i18n.T("chat.skills.clearAll", "Clear all"), textSm, disabled).Clicked() && !disabled {
				a.cmpSetSkills(key, cmpSel{ids: []string{}})
			}
		})
		if sel.auto {
			ui.Text(c, i18n.T("chat.skills.autoDesc", "Let Alma automatically select the most relevant skills based on your message.")).
				FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(6.5, 0, 0, 0)
		}
	})
	ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Padding(6.5, 6.5, 6.5, 0).Children(func() {
		for _, g := range cmpSkillGroups {
			var items []api.SKSkill
			for _, s := range shown {
				if s.Source == g.source {
					items = append(items, s)
				}
			}
			if len(items) == 0 {
				continue
			}
			a.cmpSkillGroup(c.Key("sg-"+g.source), p, key, sel, on, i18n.T(g.key, g.fallback), g.icon, items, disabled)
		}
		if len(shown) == 0 {
			ui.Text(c, i18n.T("chat.skills.noSkills", "No skills available")).FontSize(textSm).LineHeight(lhSm).
				TextColor(p.MutedForeground).TextAlign(ui.Center).Padding(13, 0)
		}
	})
}

// cmpSkillGroup is a group of skills laid out as the tools tab's groups:
// the same heading and the same select-group button (X: @zhangwj9991).
func (a *App) cmpSkillGroup(c *ui.Context, p *theme.Palette, key string, sel cmpSel, on map[string]bool,
	label string, icon *ui.SVG, items []api.SKSkill, disabled bool) {
	ids := make([]string, len(items))
	all := !sel.auto
	some := false
	for i, s := range items {
		ids[i] = s.ID
		if on[s.ID] {
			some = true
		} else {
			all = false
		}
	}
	ui.Column(c).Padding(6.5, 13).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6.5).Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Shrink(1).Children(func() {
				ui.Icon(c, icon).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
				mgLabelText(c, p, label).MaxLines(1)
			})
			gl := i18n.T("chat.tools.selectGroup", "Select group")
			gi := luSquareCheckBig
			if all {
				gl, gi = i18n.T("chat.tools.clearGroup", "Clear group"), cmpSquareMinus
			}
			gb := ghostIcon{w: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5), disabled: disabled}.
				build(c, p, gi, gl)
			if gb.Clicked() && !disabled {
				if all && some {
					cmpClearGroup(sel, ids, func(s cmpSel) { a.cmpSetSkills(key, s) })
				} else {
					cmpSelectGroup(sel, ids, func(s cmpSel) { a.cmpSetSkills(key, s) })
				}
			}
		})
		ui.Column(c).Gap(6.5).Margin(6.5, 0, 0, 0).Children(func() {
			for _, s := range items {
				a.cmpSkillRow(c.Key("sk-"+s.ID), p, key, sel, s, on[s.ID], disabled)
			}
		})
	})
}

func (a *App) cmpSkillRow(c *ui.Context, p *theme.Palette, key string, sel cmpSel, s api.SKSkill, checked, disabled bool) {
	row := ui.ButtonBase(c).Margin(0, -6.5).Padding(4.875, 6.5).Gap(9.75).Radius(radiusMd).AlignItems(ui.Start).
		Label(s.Name).Disabled(disabled)
	if row.Hovered() && !disabled {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration)).Children(func() {
		cmpCheckBox(c, p, checked)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.Name).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
				if s.License != "" && len(s.License) <= 15 {
					ui.Box(c).Height(13).Padding(0, 3.25).Radius(radiusMd).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, s.License).FontSize(10).FontWeight(500).LineHeight(1.1).TextColor(p.Foreground)
					})
				}
			})
			ui.Text(c, s.Description).FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		})
	})
	if row.Clicked() && !disabled {
		cur := sel.ids
		if sel.auto {
			cur = nil
		}
		out := make([]string, 0, len(cur)+1)
		for _, id := range cur {
			if id != s.ID {
				out = append(out, id)
			}
		}
		if !checked {
			out = append(out, s.ID)
		}
		a.cmpSetSkills(key, cmpSel{ids: out})
	}
}
