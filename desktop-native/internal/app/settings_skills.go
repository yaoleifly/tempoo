package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// SkillsSettings.tsx: Auto Skill Extraction, the count + Refresh / Open
// Folder row, the search box, the skills grouped by source in a 500-high
// scroller, each a card with its Switch, View Content and PathChip, and
// the Delete Skill AlertDialog.

func init() { settingsPages["skills"] = (*App).settingsSkills }

type skState struct {
	asked, loaded bool
	sockOn        bool
	skills        []api.SKSkill
	path          string
	refreshing    bool
	query         string
	src           string // the source chip picked; "" is All (Discord DM: Been)
	focus         int    // FocusBind: 1 asks for the search box
	expanded      string
	content       map[string]string
	loading       string
	del           g4Dlg
	delSkill      api.SKSkill
	deleting      bool
	marketTab     bool
	market        monkSkillMarketState
}

// skSources is the sections in order: source, title key, fallback, icon.
var skSources = []struct {
	src, key, fb string
	icon         *ui.SVG
}{
	{"bundled", "settings.skills.bundledSkills", "Built-in skills", siSKPackage},
	{"personal", "settings.skills.personalSkills", "Personal skills", siSKUser},
	{"claude-code", "settings.skills.claudeCodeSkills", "Claude Code skills", siSKTerminal},
	{"codex", "settings.skills.codexSkills", "Codex CLI", siSKTerminal},
	{"marketplace", "settings.skills.marketplaceSkills", "Marketplace skills", siSKStore},
	{"project", "settings.skills.projectSkills", "Project skills", siSKFolderGit2},
}

func (a *App) skLoad(st *skState) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	go func() {
		list, err := client.SKSkills(ctx)
		path, _ := client.SKPath(ctx)
		a.update(func() {
			if err == nil {
				st.skills = list
			}
			st.loaded = true
			st.path = path
		})
	}()
	if !st.sockOn {
		// useSkills' skillsSyncClient: changes made elsewhere.
		st.sockOn = true
		sock := &api.Socket{URL: client.WSURL("/ws/skills")}
		sock.OnEvent = func(ev api.Event) { a.update(func() { skApplyEvent(st, ev) }) }
		go sock.Run(ctx)
	}
}

func skApplyEvent(st *skState, ev api.Event) {
	switch ev.Type {
	case "skills_refreshed":
		var list []api.SKSkill
		if json.Unmarshal(ev.Data, &list) == nil {
			st.skills = list
		}
	case "skill_updated":
		var sk api.SKSkill
		if json.Unmarshal(ev.Data, &sk) == nil {
			skReplace(st, sk)
		}
	case "skill_deleted":
		var d struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(ev.Data, &d) == nil {
			skRemove(st, d.ID)
		}
	}
}

func skReplace(st *skState, sk api.SKSkill) {
	for i := range st.skills {
		if st.skills[i].ID == sk.ID {
			st.skills[i] = sk
		}
	}
}

func skRemove(st *skState, id string) {
	out := st.skills[:0:0]
	for _, s := range st.skills {
		if s.ID != id {
			out = append(out, s)
		}
	}
	st.skills = out
}

func (a *App) skToggle(st *skState, id string, on bool) {
	client, ctx := a.client, a.ctx
	go func() {
		sk, err := client.SKSetEnabled(ctx, id, on)
		a.update(func() {
			if err != nil {
				// toast.error, then re-sync the list.
				a.showError(d6ErrText(err))
				a.skLoad(st)
				return
			}
			skReplace(st, sk)
		})
	}()
}

// skAgentsOffered: a built-in skill can go to the coding agents, all but
// the four Settings → General already gives them as alma-* skills.
func skAgentsOffered(sk api.SKSkill) bool {
	if sk.Source != "bundled" {
		return false
	}
	switch filepath.Base(sk.Path) {
	case "send-file", "lead", "legion", "computer-use", ".", "":
		return false
	}
	return true
}

// skAgentsCheck is the card's "Coding agents" check, text-xs muted beside
// the path chip. It reports whether it was toggled.
func skAgentsCheck(c *ui.Context, p *theme.Palette, on bool) bool {
	label := g4T("settings.skills.codingAgents", "Coding agents")
	row := ui.ButtonBase(c.Key("sk-agents")).Height(sgTinyBtn).Padding(0, sgTinyPad).Radius(sgCodeRadius).Gap(sgIconX).AlignItems(ui.Center).Label(label).Shrink(0)
	if row.Hovered() {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		box := ui.Box(c).Size(12, 12).Radius(3).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		if on {
			box.Background(p.Primary).Border(1, p.Primary)
		} else {
			box.Border(1, p.Foreground.Alpha(0.5))
			if p.Dark {
				box.Background(p.Input.Alpha(0.3))
			}
		}
		box.Transition(colorFade(hoverDuration))
		mcCheckMark(c, box, siCheck, 10, p.PrimaryForeground, on)
		g4Text(c, label, textXs, 13, 500, p.MutedForeground)
	})
	return row.Clicked()
}

// skSetAgents copies the built-in skill into the coding agents' skills
// folders, or takes Alma's copies back (Discord: royce).
func (a *App) skSetAgents(st *skState, id string, on bool) {
	client, ctx := a.client, a.ctx
	go func() {
		sk, err := client.SKSetAgents(ctx, id, on)
		a.update(func() {
			if err != nil {
				a.showError(d6ErrText(err))
				a.skLoad(st)
				return
			}
			skReplace(st, sk)
		})
	}()
}

func (a *App) skRefresh(st *skState) {
	if st.refreshing {
		return
	}
	st.refreshing = true
	client, ctx := a.client, a.ctx
	go func() {
		// Refresh with a 500ms floor so the spin shows.
		start := time.Now()
		list, err := client.SKRefresh(ctx)
		if d := 500*time.Millisecond - time.Since(start); d > 0 {
			time.Sleep(d)
		}
		a.update(func() {
			st.refreshing = false
			if err == nil {
				st.skills = list
			}
		})
	}()
}

func (a *App) skDelete(st *skState) {
	if st.deleting {
		return
	}
	st.deleting = true
	id := st.delSkill.ID
	client, ctx := a.client, a.ctx
	go func() {
		err := client.SKDelete(ctx, id)
		a.update(func() {
			if err == nil {
				skRemove(st, id)
			}
			st.deleting = false
			st.del.open = false
		})
	}()
}

func (a *App) skLoadContent(st *skState, id string) {
	if st.content == nil {
		st.content = map[string]string{}
	}
	if _, ok := st.content[id]; ok {
		return
	}
	st.loading = id
	client, ctx := a.client, a.ctx
	go func() {
		sk, err := client.SKGet(ctx, id)
		a.update(func() {
			if err != nil {
				st.content[id] = "(Failed to load content)"
			} else {
				st.content[id] = sk.Content
			}
			if st.loading == id {
				st.loading = ""
			}
		})
	}()
}

func skMatch(s api.SKSkill, q string) bool {
	return strings.Contains(strings.ToLower(s.Name), q) || strings.Contains(strings.ToLower(s.Description), q) ||
		strings.Contains(strings.ToLower(s.Path), q)
}

func (a *App) settingsSkills(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[skState](s, "skills")
	T := g4T
	if !st.asked && a.client != nil {
		st.asked = true
		a.skLoad(st)
	}
	if !st.loaded {
		// isLoading: Loader2 h-8 w-8 centred in py-12.
		sgSpinner(c, p, 26)
		return
	}
	// "/" (outside a text field) or ⌘F focuses the search.
	if c.Shortcut(0, ui.KeySlash) || c.Shortcut(ui.Cmd, ui.KeyF) {
		st.focus = 1
	}

	q := strings.ToLower(strings.TrimSpace(st.query))
	groups := make([][]api.SKSkill, len(skSources))
	have := make([]int, len(skSources)) // per source, before the search
	shown := 0                          // sources that have skills
	for i, src := range skSources {
		for _, sk := range st.skills {
			if sk.Source == src.src && a.n1SkillFolderOn(sk.Source) {
				have[i]++
			}
		}
		if have[i] > 0 {
			shown++
		} else if st.src == src.src {
			st.src = "" // its folder went away or was switched off
		}
	}
	total := 0
	for _, sk := range st.skills {
		for i, src := range skSources {
			if sk.Source == src.src && a.n1SkillFolderOn(sk.Source) && (st.src == "" || st.src == src.src) && (q == "" || skMatch(sk, q)) {
				groups[i] = append(groups[i], sk)
				total++
			}
		}
	}

	sgStack(c, func() {
		a.skRenderModeTabs(c, p, st, &st.market)
		if st.marketTab {
			a.skMarketView(c, p, st, &st.market)
			return
		}
		a.skExtraction(c, p)
		a.n1SkillFoldersFold(c, p) // n1: other tools' skill folders (a38188b1)

		// Search, with the list's two actions after it.
		sgToolbar(c, func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				if len(st.skills) == 0 {
					return
				}
				g4Input(c.Key("sk-search"), p, &st.query, T("settings.skills.searchPlaceholder", "Search skills")).
					Padding(sgInputPadY, sgInputPadX, sgInputPadY, sgInputIconPad).FocusBind(&st.focus, 1)
				ui.Icon(c, siSKSearch).Size(14, 14).TextColor(p.MutedForeground).Absolute().Left(sgInputPadX).Top((swControlH - 14) / 2)
				if st.query != "" {
					g4Xs(c, fmt.Sprintf("%d/%d", total, skPool(st, have)), p.MutedForeground).Absolute().Right(sgInputPadX).Top((swControlH - 13) / 2)
				}
			})
			ui.Row(c).Gap(sgStep2).AlignItems(ui.Center).Shrink(0).Children(func() {
				if st.refreshing {
					ui.Box(c).Size(swControlH, swControlH).Center().Children(func() {
						ic := ui.Icon(c, siSKRefreshCw).Size(14, 14).TextColor(p.MutedForeground)
						g4Spin(ic, ic)
					})
				} else if sIconButton(c.Key("sk-refresh"), p, siSKRefreshCw, T("settings.skills.refresh", "Refresh"), swControlH, swControlH).Clicked() {
					a.skRefresh(st)
				}
				if st.path != "" && sIconButton(c.Key("sk-folder"), p, siSKFolderOpen, T("settings.skills.openFolder", "Open folder"), swControlH, swControlH).Clicked() {
					openExternal("file://" + st.path)
				}
			})
		})

		// The sources as one row of chips, like the Plugins page's
		// categories: one picked shows only its skills (Discord DM: Been).
		if shown > 1 {
			sgToolbar(c, func() {
				if plChip(c.Key("sk-src-all"), p, T("settings.plugins.categoryAll", "All"), st.src == "") {
					st.src = ""
				}
				for i, src := range skSources {
					if have[i] == 0 {
						continue
					}
					if plChip(c.Key("sk-src-"+src.src), p, T(src.key, src.fb), st.src == src.src) {
						st.src = src.src
					}
				}
			}).Wrap().Gap(sgChipGap).Shrink(0)
		}

		if len(st.skills) == 0 {
			sgEmpty(c, func() {
				sgEmptyIcon(c, p, siSKSparkles, 32)
				g4Text(c, T("settings.skills.noSkillsHint", "No skills yet"), 13, 18.2, 500, p.Foreground).Margin(0, 0, sgEmptyTextY, 0)
				g4Xs(c, T("settings.skills.addSkillsHint", ""), p.MutedForeground)
			})
			return
		}
		if q != "" && total == 0 {
			sgEmpty(c, func() {
				g4Sm(c, T("settings.skills.noResults", ""), p.MutedForeground)
			})
			return
		}
		for i, src := range skSources {
			if len(groups[i]) == 0 {
				continue
			}
			sGroupNote(c.Key("sk-sec-"+src.src), p, T(src.key, src.fb), strconv.Itoa(len(groups[i])), func() {
				for _, sk := range groups[i] {
					a.skRow(c.Key(sk.ID), p, st, sk)
				}
			})
		}
	})

	a.g4Modal(c, p, "sk-delete", &st.del, true, func(panel ui.Element) {
		g4AlertHeader(c, p, T("settings.skills.deleteConfirmTitle", "Delete skill"), func() {
			g4Sm(c, T("settings.skills.deleteConfirmDesc", "", "name", st.delSkill.Name), p.MutedForeground)
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("sk-del-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: st.deleting}).Clicked() {
				st.del.open = false
			}
			ic := siSKTrash2
			if st.deleting {
				ic = siLoaderCircle
			}
			if g4Btn(c.Key("sk-del-ok"), p, g4B{v: g4Danger, icon: ic, spin: st.deleting, gap: 13, label: T("common.delete", "Delete"),
				disabled: st.deleting}).Clicked() && st.del.open {
				a.skDelete(st)
			}
		})
	})
}

// skExtraction is the skills Alma writes itself, out of long chats: the
// switch, and while it is on, how long is long and whether each is kept
// without asking (off, the default, leaves it a suggestion its message's
// card creates or dismisses).
func (a *App) skExtraction(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	if s.local == nil { // rendered only with settings && onUpdate
		return
	}
	T := g4T
	enabled := s.get("skillExtraction.enabled") != false
	minCalls := 5.0
	if v, ok := s.get("skillExtraction.minToolCalls").(float64); ok {
		minCalls = v
	} else if v, ok := s.get("skillExtraction.minToolCalls").(int); ok {
		minCalls = float64(v)
	}
	autoSave := s.get("skillExtraction.autoSave") == true
	update := func(field string, v any) {
		m := map[string]any{}
		if cur, ok := s.get("skillExtraction").(map[string]any); ok {
			for k, x := range cur {
				m[k] = x
			}
		}
		m["enabled"] = enabled
		m["minToolCalls"] = minCalls
		m[field] = v
		s.set("skillExtraction", m)
	}
	sGroup(c, p, "", func() {
		if sSwitchRow(c.Key("sk-extract"), p, T("settings.skills.extraction.title", ""), "", enabled, false) {
			update("enabled", !enabled)
		}
		if !enabled {
			return
		}
		if v, ok := sSliderRow(c.Key("sk-min"), p, T("settings.skills.extraction.minToolCalls", ""), T("settings.skills.extraction.minToolCallsHint", ""),
			minCalls, 3, 15, 1, func(v float64) string { return strconv.Itoa(int(v)) }); ok {
			update("minToolCalls", v)
		}
		if sSwitchRow(c.Key("sk-autosave"), p, T("settings.skills.extraction.autoSave", ""), "", autoSave, false) {
			update("autoSave", !autoSave)
		}
	})
}

// skPool is how many skills the search looks through: the picked
// source's, or every listed one.
func skPool(st *skState, have []int) int {
	n := 0
	for i, src := range skSources {
		if st.src == "" || st.src == src.src {
			n += have[i]
		}
	}
	return n
}

// skRow is one skill: its name over one line of what it does, and its
// switch. The text opens it: the whole description, where it lives and
// its SKILL.md.
func (a *App) skRow(c *ui.Context, p *theme.Palette, st *skState, sk api.SKSkill) {
	open := st.expanded == sk.ID
	it := sItem{keep: open}
	it.body = func() {
		if sItemOpener(c.Key("sk-view"), p, g4T("settings.skills.viewContent", "View content"), open, sItem{name: sk.Name, sub: sk.Description}) {
			if open {
				st.expanded = ""
			} else {
				st.expanded = sk.ID
				a.skLoadContent(st, sk.ID)
			}
		}
	}
	it.tail = func() {
		if sSwitch(c.Key("sk-sw"), p, sk.Name, sk.Enabled) {
			a.skToggle(st, sk.ID, !sk.Enabled)
		}
	}
	if open {
		it.below = func() { a.skOpen(c, p, st, sk) }
	}
	sItemRow(c, p, "", it)
}

// skOpen is an opened skill: where it lives and its licence, what can be
// done with it, and its text.
func (a *App) skOpen(c *ui.Context, p *theme.Palette, st *skState, sk api.SKSkill) {
	T := g4T
	ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgInlineX).Children(func() {
		ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			g4PathChip(c, p, sk.Path, 320)
			if sk.License != "" {
				g4Xs(c, sk.License, p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		ui.Row(c).Gap(sgChipGap).AlignItems(ui.Center).Shrink(0).Children(func() {
			if skAgentsOffered(sk) && skAgentsCheck(c, p, sk.Agents) {
				a.skSetAgents(st, sk.ID, !sk.Agents)
			}
			if sk.Source == "personal" && sIconButton(c.Key("sk-trash"), p, siSKTrash2, T("common.delete", "Delete"), sgActH, sgActH).Clicked() {
				st.delSkill = sk
				st.del.open = true
			}
		})
	})
	ui.Box(c).Radius(sgNestRadius).Background(p.Muted.Alpha(0.5)).MaxHeight(200).Clip().Children(func() {
		ui.Scroll(c.Key("sk-content")).MaxHeight(200).Children(func() {
			ui.Box(c).Padding(sgNestPad).Children(func() {
				if st.loading == sk.ID {
					ic := ui.Icon(c, siLoaderCircle).Size(13, 13).TextColor(p.MutedForeground)
					g4Spin(ic, ic)
					return
				}
				text, ok := st.content[sk.ID]
				if !ok {
					text = sk.Content
				}
				g4Xs(c, text, p.Foreground).Font(theme.FontMono)
			})
		})
	})
}
