package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjCardState is ProjectCardDialog: the card fields, the run-config
// editor, the consult pane and ProjectIdentity.
type pjCardState struct {
	open    bool
	pres    presence
	ws      string
	seq     int
	data    *api.PjCardResult
	loadErr string

	brief, focus  string
	resume        []api.PjResume
	dirty, saving bool
	drafting      bool
	newRes        string
	resQuery      string
	resWasFocused bool
	szRes         szPjResume     // the ReferencePicker (sz_pj_resume.go)
	folders       pjFoldersState // pj_folders.go

	consultOpen bool
	consult     pjConsultState

	cfgEditing, cfgSaving bool
	cfgModel, cfgEffort   string
	cfgFast               bool
	cfgAgents, cfgSkills  []string
	rTools, rMcp, rModels []string
	rAgents, rSkills      []string
	cfgTemplates          []api.PjTemplate
	pick                  map[string]*pjPicker

	optsLoaded bool
	tools      []api.PjTool
	skills     []api.SKSkill
	mcp        []api.ProvMCPServer

	ident pjIdentState
}

func (st *pjCardState) picker(k string) *pjPicker {
	if st.pick == nil {
		st.pick = map[string]*pjPicker{}
	}
	if st.pick[k] == nil {
		st.pick[k] = &pjPicker{}
	}
	return st.pick[k]
}

// pjOpenProjectCard opens the card for a workspace (sidebar IdCard).
func (a *App) pjOpenProjectCard(ws string) {
	st := &a.pj().card
	*st = pjCardState{open: true, pres: st.pres, ws: ws, consult: pjConsultState{pres: st.consult.pres}, ident: pjIdentState{pres: st.ident.pres}}
	a.pjCardLoad(true)
}

// pjCardLoad is the ['project-card', wsId] SWR fetch; reset copies the
// card into the fields (the open effect).
func (a *App) pjCardLoad(reset bool) {
	st := &a.pj().card
	if a.client == nil {
		return
	}
	st.seq++
	seq, cl, ws := st.seq, a.client, st.ws
	go func() {
		r, err := cl.PjProjectCard(a.ctx, ws)
		a.update(func() {
			if st.seq != seq || st.ws != ws {
				return
			}
			if err != nil {
				st.loadErr = pjErr(err)
				return
			}
			old := st.data
			st.data = &r
			cardChanged := old == nil || pjCardJSON(old.Card) != pjCardJSON(r.Card)
			if reset || (cardChanged && !st.dirty) {
				st.brief, st.focus, st.resume, st.dirty, st.newRes = "", "", nil, false, ""
				if r.Card != nil {
					st.brief, st.focus = r.Card.Brief, r.Card.Focus
					st.resume = append([]api.PjResume(nil), r.Card.Resume...)
				}
			}
		})
	}()
}

func pjCardJSON(c *api.PjCard) string {
	b, _ := json.Marshal(c)
	return string(b)
}

// pjCardOnEvent: the card has no socket event of its own; a workspace
// change (rename/icon from elsewhere) re-reads the sidebar list already.
func (a *App) pjCardOnEvent(ev api.Event) {
	st := &a.pj().card
	if !st.open {
		return
	}
	switch ev.Type {
	case "workspace_updated", "project_card_updated":
		a.pjCardLoad(false)
	}
}

// pjCardLoadOpts loads the pick lists (skills, MCP servers, tool catalog)
// when the editor or consult first needs them.
func (a *App) pjCardLoadOpts() {
	st := &a.pj().card
	if st.optsLoaded || a.client == nil {
		return
	}
	st.optsLoaded = true
	cl := a.client
	wsPath := ""
	if w := a.sbWorkspace(st.ws); w != nil {
		wsPath = w.Path
	}
	go func() {
		tools, _ := cl.PjToolCatalog(a.ctx)
		skills, _ := cl.SzSkillsIn(a.ctx, wsPath) // useSkills(workspace.path)
		mcp, _ := cl.ProvMCPServers(a.ctx)
		a.update(func() { st.tools, st.skills, st.mcp = tools, skills, mcp })
	}()
}

var pjMcpRe = lazyre.New(`[^a-z0-9-]+`)
var pjDashRe = lazyre.New(`-+`)

// pjMcpPrefix is mcpServerToolPrefix.
func pjMcpPrefix(id string) string {
	s := pjMcpRe.ReplaceAllString(strings.ToLower(id), "-")
	return strings.Trim(pjDashRe.ReplaceAllString(s, "-"), "-")
}

// pjCardOptions are the pickers' option lists (also what the consultant sees).
func (a *App) pjCardOptions() (models, agents, skills, tools, mcp []pjListOpt, modelSel []pjListOpt) {
	st := &a.pj().card
	T := i18n.T
	type m struct{ value, label, prov string }
	var all []m
	for _, x := range a.models {
		lbl := x.ID
		if x.Name != "" && x.Name != x.ID {
			lbl = x.Name
		}
		prov := x.ProviderName
		if prov == "" {
			prov = x.ProviderID
		}
		all = append(all, m{x.ProviderID + ":" + x.ID, lbl, prov})
	}
	seen := map[string]bool{}
	modelSel = []pjListOpt{{value: "", label: T("projectCard.noDefault", "(none)")}}
	var fav []m
	for _, f := range a.favoriteModel {
		for _, x := range all {
			if x.value == f {
				fav = append(fav, x)
			}
		}
	}
	addGroup := func(label string, list []m) {
		modelSel = append(modelSel, pjListOpt{label: label, header: true})
		for _, x := range list {
			modelSel = append(modelSel, pjListOpt{value: x.value, label: x.label})
			if !seen[x.value] {
				seen[x.value] = true
				models = append(models, pjListOpt{value: x.value, label: x.label, hint: x.prov})
			}
		}
	}
	if len(fav) > 0 {
		addGroup("★ "+T("chat.modelPicker.favorites", "Favorites"), fav)
	}
	var order []string
	by := map[string][]m{}
	for _, x := range all {
		if _, ok := by[x.prov]; !ok {
			order = append(order, x.prov)
		}
		by[x.prov] = append(by[x.prov], x)
	}
	for _, pv := range order {
		addGroup(pv, by[pv])
	}
	for _, pr := range agNormalize(a.settingsTree["agents"]).profiles {
		o := pjListOpt{value: pr.id, label: pr.name}
		if pr.id != pr.name {
			o.hint = pr.id
		}
		agents = append(agents, o)
	}
	sk := map[string]bool{}
	for _, s := range st.skills {
		k := strings.ToLower(s.Name)
		if sk[k] {
			continue
		}
		sk[k] = true
		skills = append(skills, pjListOpt{value: s.Name, hint: s.Source})
	}
	for _, t := range st.tools {
		if strings.Contains(t.Name, "__") {
			continue
		}
		h := t.Description
		if i := strings.IndexAny(h, ".\n"); i >= 0 {
			h = h[:i]
		}
		tools = append(tools, pjListOpt{value: t.Name, hint: string([]rune(h)[:min(60, len([]rune(h)))])})
	}
	for _, s := range st.mcp {
		mcp = append(mcp, pjListOpt{value: pjMcpPrefix(s.ID), label: s.Name})
	}
	return
}

func (a *App) pjCardClose() {
	st := &a.pj().card
	st.open = false
	st.ident.pop = false
}

func (a *App) pjBeginCfgEdit() {
	st := &a.pj().card
	var cf api.PjConfig
	if st.data != nil && st.data.Config != nil {
		cf = *st.data.Config
	}
	r := api.PjRestricted{}
	if cf.Restricted != nil {
		r = *cf.Restricted
	}
	cp := func(v []string) []string { return append([]string{}, v...) }
	st.cfgModel, st.cfgEffort, st.cfgFast = cf.DefaultModel, cf.DefaultReasoningEffort, cf.DefaultFastMode
	st.cfgAgents, st.cfgSkills = cp(cf.PreferredAgents), cp(cf.PreferredSkills)
	st.rTools, st.rMcp, st.rModels, st.rAgents, st.rSkills = cp(r.Tools), cp(r.MCPServers), cp(r.Models), cp(r.Agents), cp(r.Skills)
	st.cfgTemplates = append([]api.PjTemplate{}, cf.CompletionTemplates...)
	st.cfgEditing = true
	a.pjCardLoadOpts()
}

func pjDedupe(v []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, x := range v {
		x = strings.TrimSpace(x)
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// pjCfgDraft is the editor's state as a ProjectConfig.
func (st *pjCardState) pjCfgDraft() api.PjConfig {
	var tps []api.PjTemplate
	for _, tp := range st.cfgTemplates {
		if strings.TrimSpace(tp.Name) != "" && strings.TrimSpace(tp.Condition) != "" {
			tps = append(tps, tp)
		}
	}
	if tps == nil {
		tps = []api.PjTemplate{}
	}
	return api.PjConfig{
		PreferredAgents: pjDedupe(st.cfgAgents), PreferredSkills: pjDedupe(st.cfgSkills),
		DefaultModel: st.cfgModel, DefaultReasoningEffort: st.cfgEffort, DefaultFastMode: st.cfgFast,
		Restricted: &api.PjRestricted{Tools: pjDedupe(st.rTools), MCPServers: pjDedupe(st.rMcp), Models: pjDedupe(st.rModels),
			Agents: pjDedupe(st.rAgents), Skills: pjDedupe(st.rSkills)},
		CompletionTemplates: tps,
	}
}

func (a *App) pjCfgSave() {
	st := &a.pj().card
	if st.cfgSaving || a.client == nil {
		return
	}
	st.cfgSaving = true
	cl, ws, cfg := a.client, st.ws, st.pjCfgDraft()
	go func() {
		err := cl.PjSaveProjectConfig(a.ctx, ws, cfg)
		a.update(func() {
			st.cfgSaving = false
			if err != nil {
				a.showError(pjErr(err))
				return
			}
			a.showSuccess(i18n.T("projectCard.configSaved", "Run configuration saved"), "")
			st.cfgEditing = false
			a.pjCardLoad(false)
		})
	}()
}

func (a *App) pjCardSave() {
	st := &a.pj().card
	if st.saving || a.client == nil {
		return
	}
	st.saving = true
	cl, ws := a.client, st.ws
	brief, focus, resume := strings.TrimSpace(st.brief), strings.TrimSpace(st.focus), append([]api.PjResume(nil), st.resume...)
	go func() {
		err := cl.PjSaveProjectCard(a.ctx, ws, brief, focus, resume)
		a.update(func() {
			st.saving = false
			if err != nil {
				a.showError(pjErr(err))
				return
			}
			a.showSuccess(i18n.T("projectCard.saved", "Project card saved"), "")
			st.dirty = false
			a.pjCardLoad(false)
		})
	}()
}

func (a *App) pjResolveProposal(accept bool) {
	st := &a.pj().card
	if a.client == nil {
		return
	}
	cl, ws := a.client, st.ws
	go func() {
		err := cl.PjResolveProposal(a.ctx, ws, accept)
		a.update(func() {
			if err != nil {
				a.showError(pjErr(err))
				return
			}
			a.pjCardLoad(accept && !st.dirty)
		})
	}()
}

var (
	pjThreadURI  = lazyre.New(`^alma://thread/([^/]+)`)
	pjMessageURI = lazyre.New(`^alma://message/([^/]+)/`)
)

func (a *App) pjOpenURI(c *ui.Context, uri string) {
	if m := pjThreadURI.FindStringSubmatch(uri); m != nil {
		a.navigate(m[1])
		a.pjCardClose()
		return
	}
	if m := pjMessageURI.FindStringSubmatch(uri); m != nil {
		a.navigate(m[1])
		a.pjCardClose()
		return
	}
	c.WriteClipboard("@[" + uri + "](" + uri + ")")
	a.showSuccess(i18n.T("projectCard.uriCopied", "Reference copied — paste it into a message"), "")
}

// pjChronology is useProjectChronology over the workspace's threads.
func (a *App) pjChronology(ws string) (first, last time.Time, complete bool) {
	complete = true
	n := 0
	for _, th := range a.threads {
		if th.WorkspaceID == nil || *th.WorkspaceID != ws {
			continue
		}
		n++
		var md struct {
			Chronology *struct {
				First    string `json:"firstUserMessageAt"`
				Last     string `json:"lastUserMessageAt"`
				Coverage string `json:"coverage"`
			} `json:"chronology"`
		}
		_ = json.Unmarshal(th.Metadata, &md)
		ch := md.Chronology
		if ch == nil || ch.Coverage != "active-path" {
			complete = false
		}
		if ch == nil {
			continue
		}
		if t := pjParseTime(ch.First); !t.IsZero() && (first.IsZero() || t.Before(first)) {
			first = t
		}
		if t := pjParseTime(ch.Last); !t.IsZero() && t.After(last) {
			last = t
		}
	}
	if !complete {
		first = time.Time{}
	}
	return
}

// pjOutlineSm is Button variant=outline size=sm with an optional icon.
func pjOutlineSm(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Label: label, Disabled: disabled}).Shrink(0)
}

// pjPrimarySmIcon is mgBtn primary Sm with an optional leading icon.
func pjPrimarySmIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnPrimary, Sm: true, Icon: icon, Label: label, Disabled: disabled}).Shrink(0)
}

func pjAmber(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#d3bf95")
	}
	return ui.Hex("#b08b70")
}

func (a *App) pjProjectCardDialog(c *ui.Context, p *theme.Palette) {
	st := &a.pj().card
	ws := a.sbWorkspace(st.ws)
	if ws == nil {
		if st.open && len(a.sb.workspaces) > 0 {
			st.open = false
		}
		return
	}
	_, wh := c.Size()
	o := pjDlgOpts{w: 560, top: -1}
	if st.consultOpen {
		o.w, o.fixedH = 960, min(wh*0.85, 760)
	}
	pjDialog(c, p, "pj-card", &st.pres, st.open, a.pjCardClose, o, func() {
		ui.Row(c).Grow(1).MinHeight(0).Shrink(1).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c.Key("left")).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Children(func() {
				ui.Scroll(c.Key("scroll")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
					a.pjCardHeader(c, p, ws)
					a.pjCardBody(c, p, ws)
				})
				a.pjCardFooter(c, p)
			})
			if st.consultOpen {
				a.pjConsultPane(c, p, ws)
			}
		})
	})
	a.pjConsultClearDialog(c, p)
}

func (a *App) pjCardHeader(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	T := i18n.T
	ui.Column(c).Padding(16.25, 16.25, 13, 16.25).Gap(4.875).Children(func() {
		a.pjIdentity(c, p, ws)
		ui.Text(c, ws.Path).FontSize(textXs).LineHeight(lhXs).TextColor(pjDescColor(p)).MaxLines(1).Ellipsis("…")
		first, last, complete := a.pjChronology(ws.ID)
		parts := []string{T("conversationTime.created", "Created") + " " + pjDate(pjParseTime(ws.CreatedAt))}
		if !first.IsZero() {
			parts = append(parts, T("conversationTime.firstConversation", "First conversation")+" "+pjDate(first))
		}
		if !last.IsZero() {
			k, fb := "conversationTime.lastKnownConversation", "Last known conversation"
			if complete {
				k, fb = "conversationTime.lastConversation", "Last conversation"
			}
			parts = append(parts, T(k, fb)+" "+pjDateTime(last))
		}
		if !complete {
			parts = append(parts, T("conversationTime.partialCoverage", ""))
		}
		ui.Text(c, strings.Join(parts, " · ")).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).Wrap()
	})
}

func pjFieldLabel(c *ui.Context, p *theme.Palette, s string) {
	ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
}

func (a *App) pjCardBody(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	st := &a.pj().card
	T := i18n.T
	var proposal *api.PjProposal
	if st.data != nil && st.data.Card != nil {
		proposal = st.data.Card.Proposal
	}
	ui.Column(c).Gap(19.5).Padding(0, 16.25, 6.5, 16.25).Children(func() {
		if st.data == nil {
			ui.Row(c).Justify(ui.Center).Padding(13).Children(func() {
				if st.loadErr != "" {
					ui.Text(c, st.loadErr).FontSize(textXs).TextColor(p.Destructive)
				} else {
					pjSpinner(c, 13, p.MutedForeground)
				}
			})
		}
		if proposal != nil {
			ui.Column(c.Key("proposal")).Gap(6.5).Padding(9.75).Radius(radiusMd).Border(1, p.Border).Children(func() {
				ui.Text(c, T("projectCard.pendingProposal", "")).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(pjAmber(p)).Wrap()
				line := func(label, v string) {
					ui.Row(c).Wrap().Children(func() {
						ui.Text(c, label+": ").FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
						ui.Text(c, v).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Wrap().Shrink(1)
					})
				}
				if proposal.Brief != "" {
					line(T("projectCard.brief", "What this project is"), proposal.Brief)
				}
				if proposal.Focus != "" {
					line(T("projectCard.focus", "Current focus"), proposal.Focus)
				}
				if len(proposal.Resume) > 0 {
					var ls []string
					for _, r := range proposal.Resume {
						ls = append(ls, r.Label)
					}
					line(T("projectCard.resume", "Resume from"), strings.Join(ls, " · "))
				}
				reason := proposal.Reason
				if proposal.Source == "draft" && reason == "Drafted from your consultation" {
					reason = T("projectCard.draftedFromConsult", reason)
				}
				ui.Text(c, reason).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
				ui.Row(c).Justify(ui.End).Gap(6.5).Padding(3.25, 0, 0, 0).Children(func() {
					if pjOutlineSm(c.Key("dismiss"), p, pjiX, T("projectCard.dismiss", "Dismiss"), false).Clicked() {
						a.pjResolveProposal(false)
					}
					if pjPrimarySmIcon(c.Key("accept"), p, pjiCheck, T("projectCard.accept", "Accept"), false).Clicked() {
						a.pjResolveProposal(true)
					}
				})
			})
		}
		if st.data != nil && proposal == nil && st.brief == "" && st.focus == "" && !st.consultOpen {
			ui.Row(c.Key("intro")).Wrap().AlignItems(ui.Center).Gap(3.25).Children(func() {
				ui.Text(c, T("projectCard.draftIntro", "New project? The card is still empty.")).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground)
				b := ui.ButtonBase(c.Key("draft-consult")).AlignItems(ui.Center).Gap(3.25).Label(T("projectCard.draftOpenConsult", ""))
				fg := p.Foreground.Alpha(0.8)
				if b.Hovered() {
					fg = p.Foreground
				}
				b.Children(func() {
					ui.Icon(c, pjiWand2).Size(8.9, 8.9).TextColor(fg)
					t := ui.Text(c, T("projectCard.draftOpenConsult", "Have Alma draft it in Consult")).FontSize(textXs).FontWeight(500).LineHeight(1.625).TextColor(fg)
					if b.Hovered() {
						t.Underline()
					}
				})
				if b.Clicked() {
					a.pjOpenConsult()
				}
			})
		}
		ui.Column(c.Key("brief")).Children(func() {
			szPjLabel(c, p, T("projectCard.brief", "What this project is")).Margin(0, 0, 9.75, 0)
			old := st.brief
			g3Textarea(c.Key("ta"), p, &st.brief, T("projectCard.briefPlaceholder", ""), 0) // z6: field-sizing-content, unbounded like origin
			if st.brief != old {
				st.dirty = true
			}
		})
		ui.Column(c.Key("focus")).Children(func() {
			szPjLabel(c, p, T("projectCard.focus", "Current focus")).Margin(0, 0, 9.75, 0)
			old := st.focus
			g3Textarea(c.Key("ta"), p, &st.focus, T("projectCard.focusPlaceholder", ""), 0) // z6: unbounded like origin
			if st.focus != old {
				st.dirty = true
			}
		})
		a.pjResumeSection(c, p, ws)
		a.pjStarredSection(c, p, ws)
		a.pjFoldersSection(c, p, ws)
		a.pjRunConfig(c, p)
	})
}

func (a *App) pjResumeSection(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	st := &a.pj().card
	T := i18n.T
	ui.Column(c.Key("resume")).Children(func() {
		szPjLabel(c, p, T("projectCard.resume", "Resume from")).Margin(0, 0, 9.75, 0)
		ui.Column(c).Margin(0, -6.5, map[bool]float32{true: 6.5}[len(st.resume) > 0], -6.5).Children(func() {
			for i := 0; i < len(st.resume); i++ {
				r := st.resume[i]
				idx := i
				row := ui.Row(c.Key(fmt.Sprint("r", i, r.URI))).Height(26).Padding(0, 6.5).Gap(6.5).Radius(radiusMd).AlignItems(ui.Center)
				hov := row.Hovered()
				if hov {
					row.Background(p.Muted)
				}
				row.Children(func() {
					lb := ui.ButtonBase(c.Key("open")).Grow(1).Shrink(1).MinWidth(0).Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).Label(r.Label).Tooltip(r.URI)
					lb.Children(func() {
						ui.Icon(c, pjiExternalLink).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
						lbl := r.Label
						if lbl == "" {
							lbl = r.URI
						}
						ui.Text(c, lbl).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).TextAlign(ui.Start)
					})
					if lb.Clicked() {
						a.pjOpenURI(c, r.URI)
					}
					del := pjIconBtn(c.Key("del"), p, pjiTrash2, 13, T("common.delete", "Delete"), false)
					del.Opacity(fadeValue(del, fgKey{}, map[bool]float32{true: 1, false: 0}[hov], hoverDuration))
					if del.Clicked() {
						st.resume = append(st.resume[:idx:idx], st.resume[idx+1:]...)
						st.dirty = true
					}
				})
			}
		})
		raw := strings.TrimSpace(st.newRes)
		isURI := strings.HasPrefix(raw, "alma://")
		add := func() {
			uri := strings.TrimSpace(st.newRes)
			if !strings.HasPrefix(uri, "alma://") {
				a.showError(T("projectCard.invalidUri", "Enter an alma:// URI"))
				return
			}
			st.resume = append(st.resume, api.PjResume{URI: uri, Label: strings.Replace(uri, "alma://", "@", 1)})
			st.newRes, st.dirty = "", true
		}
		pick := func(cand api.CmpRefCandidate) {
			for _, x := range st.resume {
				if x.URI == cand.URI {
					st.newRes = ""
					return
				}
			}
			lbl := cand.Title
			if lbl == "" {
				lbl = strings.Replace(cand.URI, "alma://", "@", 1)
			}
			st.resume = append(st.resume, api.PjResume{URI: cand.URI, Label: lbl})
			st.newRes, st.dirty = "", true
		}
		var in, anchor ui.Element
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			anchor = szPjResumeAnchor(c) // the ReferencePicker's anchor (sz_pj_resume.go)
			in = g3Input(c.Key("in"), p, &st.newRes, T("projectCard.resumeSearchPlaceholder", "")).Grow(1).FontSize(textSm)
			if isURI && pjOutlineSm(c.Key("add"), p, pjiPlus, T("projectCard.addResume", "Add pointer"), false).Height(swControlH).Clicked() {
				add()
			}
		})
		focused := in.Focused()
		if focused && !st.resWasFocused {
			st.szRes.open = true // onFocus
		}
		st.resWasFocused = focused
		if raw != st.resQuery {
			st.resQuery = raw
			st.szRes.open = true // onChange
		}
		// The picker is anchored to the field itself (same top-left corner as
		// the TSX's PopoverAnchor span) so a press on the field is "within"
		// the popover, as ReferencePicker's onInteractOutside exempts inputRef.
		anchor = in
		a.szPjResumeKeys(in, &st.szRes, &st.newRes, isURI, add, pick)               // sz_pj_resume.go
		a.szPjResumePicker(c, p, anchor, &st.szRes, ws.ID, &st.newRes, isURI, pick) // sz_pj_resume.go
		if len(st.resume) == 0 {
			ui.Text(c, T("projectCard.resumeEmpty", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap().Margin(6.5, 0, 0, 0)
		}
	})
}

func (a *App) pjStarredSection(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	var starred []api.Thread
	for _, th := range a.threads {
		if th.IsFavoritePinned && th.WorkspaceID != nil && *th.WorkspaceID == ws.ID {
			starred = append(starred, th)
		}
	}
	if len(starred) == 0 {
		return
	}
	ui.Column(c.Key("starred")).Children(func() {
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Margin(0, 0, 9.75, 0).Children(func() {
			ui.Icon(c, pjiStar).Size(12, 12).TextColor(ui.Hex("#c8a986"))
			szPjLabel(c, p, i18n.T("projectCard.starred", "Added threads"))
		})
		ui.Column(c).Margin(0, -6.5).Children(func() {
			for _, th := range starred {
				b := ui.ButtonBase(c.Key("s"+th.ID)).Height(26).Padding(0, 6.5).Gap(6.5).Radius(radiusMd).AlignItems(ui.Center).Label(th.Title)
				if b.Hovered() {
					b.Background(p.Muted)
				}
				b.Children(func() {
					ui.Text(c, th.Title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
				})
				if b.Clicked() {
					a.navigate(th.ID)
					a.pjCardClose()
				}
			}
		})
	})
}

func (a *App) pjRunConfig(c *ui.Context, p *theme.Palette) {
	st := &a.pj().card
	T := i18n.T
	ui.Column(c.Key("runcfg")).Gap(9.75).Padding(16.25, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			szPjLabel(c, p, T("projectCard.runConfig", "Run configuration"))
			if !st.cfgEditing && pjIconBtn(c.Key("edit"), p, pjiPencil, 13, T("projectCard.editConfig", "Edit run configuration"), st.data == nil).Clicked() {
				a.pjBeginCfgEdit()
			}
		})
		if !st.cfgEditing {
			a.pjConfigView(c, p)
			return
		}
		a.pjConfigEditor(c, p)
	})
}

func (a *App) pjConfigView(c *ui.Context, p *theme.Palette) {
	st := &a.pj().card
	T := i18n.T
	var cf api.PjConfig
	if st.data != nil && st.data.Config != nil {
		cf = *st.data.Config
	}
	models, _, _, _, _, _ := a.pjCardOptions()
	modelLabel := func(v string) string {
		for _, o := range models {
			if o.value == v {
				return o.text()
			}
		}
		return v
	}
	type kv struct{ k, v string }
	var rows []kv
	if len(cf.PreferredAgents) > 0 {
		rows = append(rows, kv{T("projectCard.residents", "Resident collaborators"), strings.Join(cf.PreferredAgents, ", ")})
	}
	if len(cf.PreferredSkills) > 0 {
		rows = append(rows, kv{T("projectCard.preferredSkills", "Preferred skills"), strings.Join(cf.PreferredSkills, ", ")})
	}
	if cf.DefaultModel != "" || cf.DefaultReasoningEffort != "" || cf.DefaultFastMode {
		v := modelLabel(cf.DefaultModel)
		bits := []string{cf.DefaultReasoningEffort}
		if cf.DefaultFastMode {
			bits = append(bits, T("reasoning.fast", "Fast"))
		}
		for _, bit := range bits {
			if bit == "" {
				continue
			}
			if v != "" {
				v += " · "
			}
			v += bit
		}
		rows = append(rows, kv{T("projectCard.defaults", "Defaults"), v})
	}
	if r := cf.Restricted; r != nil {
		var bits []string
		add := func(l string, v []string) {
			if len(v) > 0 {
				bits = append(bits, l+": "+strings.Join(v, ", "))
			}
		}
		add(T("projectCard.tools", "tools"), r.Tools)
		add("MCP", r.MCPServers)
		add(T("projectCard.models", "models"), r.Models)
		add(T("projectCard.agents", "agents"), r.Agents)
		add(T("projectCard.skillsLabel", "skills"), r.Skills)
		if len(bits) > 0 {
			rows = append(rows, kv{T("projectCard.boundary", "Boundary (only these allowed)"), strings.Join(bits, " · ")})
		}
	}
	if len(cf.CompletionTemplates) > 0 {
		var ns []string
		for _, tp := range cf.CompletionTemplates {
			ns = append(ns, tp.Name)
		}
		rows = append(rows, kv{T("projectCard.templates", "Completion templates"), strings.Join(ns, ", ")})
	}
	if len(rows) == 0 {
		ui.Text(c, T("projectCard.noConfig", "No defaults or boundary set.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		return
	}
	// dl grid-cols-[max-content_1fr]: the label column is as wide as its
	// widest label.
	lw := float32(0)
	for _, r := range rows {
		w, _ := c.MeasureText(0, ui.Span{Text: r.k, Size: textSm})
		lw = max(lw, w)
	}
	lw = min(lw+1, 260)
	ui.Column(c).Gap(6.5).Children(func() {
		for i, r := range rows {
			ui.Row(c.Key(fmt.Sprint("cv", i))).Gap(19.5).AlignItems(ui.Start).Children(func() {
				ui.Text(c, r.k).Width(lw).Shrink(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				ui.Text(c, r.v).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Wrap()
			})
		}
	})
}

func (a *App) pjConfigEditor(c *ui.Context, p *theme.Palette) {
	st := &a.pj().card
	T := i18n.T
	models, agents, skills, tools, mcp, modelSel := a.pjCardOptions()
	ui.Column(c).Gap(13).Children(func() {
		ui.Row(c).Gap(9.75).Children(func() {
			ui.Column(c.Key("model")).Grow(1).Basis(0).MinWidth(0).Children(func() {
				pjFieldLabel(c, p, T("projectCard.defaultModel", "Default model"))
				a.pjSelect(c, p, st.picker("model"), st.cfgModel, modelSel, func(v string) { st.cfgModel = v })
			})
			ui.Column(c.Key("effort")).Grow(1).Basis(0).MinWidth(0).Children(func() {
				pjFieldLabel(c, p, T("projectCard.defaultEffort", "Default reasoning effort"))
				eff := []pjListOpt{{value: "", label: T("projectCard.noDefault", "(none)")}}
				for _, e := range []string{"off", "low", "medium", "high", "xhigh", "max"} {
					eff = append(eff, pjListOpt{value: e})
				}
				a.pjSelect(c, p, st.picker("effort"), st.cfgEffort, eff, func(v string) { st.cfgEffort = v })
			})
		})
		// New chats in the project start in Fast mode (Discord: Lifesign).
		ui.Row(c.Key("fast")).Gap(6.5).AlignItems(ui.Center).Children(func() {
			label := T("reasoning.fast", "Fast")
			if cmpSwitch(c, p, label, st.cfgFast, false) {
				st.cfgFast = !st.cfgFast
			}
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		})
		ui.Column(c.Key("agents")).Children(func() {
			pjFieldLabel(c, p, T("projectCard.residents", "Resident collaborators"))
			a.pjListPicker(c, p, st.picker("agents"), st.cfgAgents, agents, T("projectCard.picker.pickAgents", "Pick collaborators…"), func(v []string) { st.cfgAgents = v })
		})
		ui.Column(c.Key("skills")).Children(func() {
			pjFieldLabel(c, p, T("projectCard.preferredSkills", "Preferred skills"))
			a.pjListPicker(c, p, st.picker("skills"), st.cfgSkills, skills, T("projectCard.picker.pickSkills", "Pick skills…"), func(v []string) { st.cfgSkills = v })
		})
		ui.Column(c.Key("boundary")).Children(func() {
			pjFieldLabel(c, p, T("projectCard.boundaryEditor", ""))
			un := T("projectCard.picker.unrestricted", "unrestricted")
			type br struct {
				key, label string
				val        *[]string
				opts       []pjListOpt
			}
			rows := []br{
				{"tools", T("projectCard.tools", "tools"), &st.rTools, tools},
				{"mcp", "MCP", &st.rMcp, mcp},
				{"models", T("projectCard.models", "models"), &st.rModels, models},
				{"ragents", T("projectCard.agents", "agents"), &st.rAgents, agents},
				{"rskills", T("projectCard.skillsLabel", "skills"), &st.rSkills, skills},
			}
			ui.Column(c).Gap(6.5).Children(func() {
				for _, r := range rows {
					ui.Row(c.Key(r.key)).Gap(6.5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, r.label).Width(45.5).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							val := r.val
							a.pjListPicker(c, p, st.picker(r.key), *val, r.opts, un, func(v []string) { *val = v })
						})
					})
				}
			})
			ui.Text(c, T("projectCard.boundaryEditorHint", "")).Margin(6.5, 0, 0, 0).FontSize(8.9375).LineHeight(1.625).TextColor(p.MutedForeground).Wrap()
		})
		ui.Column(c.Key("templates")).Children(func() {
			pjFieldLabel(c, p, T("projectCard.templates", "Completion templates"))
			ui.Column(c).Gap(6.5).Children(func() {
				for i := 0; i < len(st.cfgTemplates); i++ {
					idx := i
					ui.Row(c.Key(fmt.Sprint("tp", i))).Gap(6.5).AlignItems(ui.Center).Children(func() {
						g3Input(c.Key("n"), p, &st.cfgTemplates[idx].Name, T("projectCard.templateName", "Name")).Width(104).Shrink(0)
						g3Input(c.Key("c"), p, &st.cfgTemplates[idx].Condition, T("projectCard.templateCondition", "")).Grow(1).MinWidth(0)
						if pjIconBtn(c.Key("del"), p, pjiTrash2, 11.375, T("common.delete", "Delete"), false).Clicked() {
							st.cfgTemplates = append(st.cfgTemplates[:idx:idx], st.cfgTemplates[idx+1:]...)
						}
					})
					if idx >= len(st.cfgTemplates) {
						break
					}
				}
				if pjGhostSm(c.Key("addtp"), p, pjiPlus, T("projectCard.addTemplate", "Add template"), false).AlignSelf(ui.Start).Clicked() {
					st.cfgTemplates = append(st.cfgTemplates, api.PjTemplate{})
				}
			})
		})
	})
}

func (a *App) pjCardFooter(c *ui.Context, p *theme.Palette) {
	st := &a.pj().card
	T := i18n.T
	ui.Row(c.Key("footer")).Shrink(0).Padding(9.75, 16.25, 16.25, 16.25).Gap(6.5).AlignItems(ui.Center).Children(func() {
		if !st.consultOpen {
			if pjGhostSm(c.Key("consult"), p, pjiMessagesSquare, T("projectCard.consult.title", "Consult"), false).
				Tooltip(T("projectCard.consult.paneSubtitle", "")).Clicked() {
				a.pjOpenConsult()
			}
		}
		ui.Spacer(c)
		if st.cfgEditing {
			if pjOutlineSm(c.Key("cancel"), p, nil, T("projectCard.cancel", "Cancel"), st.cfgSaving).Height(swControlH).Padding(0, 13).Radius(radiusXl).Clicked() {
				st.cfgEditing = false
			}
			if pjPrimaryBtn(c.Key("saveConfig"), p, T("projectCard.saveConfig", "Save configuration"), st.cfgSaving, st.cfgSaving, false).Clicked() {
				a.pjCfgSave()
			}
			return
		}
		if pjOutlineSm(c.Key("close"), p, nil, T("projectCard.close", "Close"), false).Height(swControlH).Padding(0, 13).Radius(radiusXl).Clicked() {
			a.pjCardClose()
		}
		label := T("projectCard.confirmSave", "Confirm & save")
		if pjPrimaryBtn(c.Key("save"), p, label, !st.dirty || st.saving, st.saving, false).Clicked() {
			a.pjCardSave()
		}
	})
}
