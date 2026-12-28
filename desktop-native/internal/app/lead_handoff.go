package app

// Hand off… (docs/lead.md, Clients 4): a real modal — Agent (the installed
// ones), Computer (this one and the paired ones, when there are any),
// Folder (for coding agents: prefilled and under Advanced on this computer;
// on another one shown, as that computer reads it, with a browser of its
// folders) and a note. Hand off starts the target and opens it.

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type leadHandoff struct {
	open bool
	pres presence
	from string

	targets      *api.LeadTargets
	loading      bool
	err          string
	agent        string
	computer     string // "" = this computer
	fromComputer string // "" = this computer (where the source conversation lives)
	cwd          string
	sourceCwd    string // the folder the source conversation lives in (on fromComputer)
	note         string
	advanced     bool
	busy         bool
	browsing     bool // choosing a folder on h.computer (a.hds.browse)
	seq          uint64
	cancel       context.CancelFunc
	probed       map[string]bool // computers already probed on demand this dialog open
}

// leadHandoffAgents are the agents offered on this computer: the installed ones.
func leadHandoffAgents(t *api.LeadTargets) []api.LeadTargetAgent {
	if t == nil {
		return nil
	}
	var out []api.LeadTargetAgent
	for _, ag := range t.Agents {
		if ag.Installed {
			out = append(out, ag)
		}
	}
	return out
}

// leadHandoffAgentsFor are the agents offered when computer is chosen
// ("" = this computer). For a paired computer, its own installed coding agents
// (from t.Computers[i].Agents, or its live herdr store when already loaded)
// replace the local computer's coding agents while keeping Alma available.
func leadHandoffAgentsFor(t *api.LeadTargets, computer string, storeInstalled []herdr.AgentKind) []api.LeadTargetAgent {
	if t == nil {
		return nil
	}
	if computer == "" {
		return leadHandoffAgents(t)
	}
	var alma *api.LeadTargetAgent
	for i := range t.Agents {
		if t.Agents[i].ID == "alma" && t.Agents[i].Installed {
			a := t.Agents[i]
			alma = &a
			break
		}
	}
	for _, pc := range t.Computers {
		if pc.ID != computer {
			continue
		}
		if len(pc.Agents) > 0 {
			out := make([]api.LeadTargetAgent, 0, len(pc.Agents)+1)
			if alma != nil {
				out = append(out, *alma)
			}
			for _, ag := range pc.Agents {
				if ag.Installed && ag.ID != "alma" {
					out = append(out, ag)
				}
			}
			return out
		}
		break
	}
	if len(storeInstalled) > 0 {
		kinds := herdr.InstalledKinds(storeInstalled)
		out := make([]api.LeadTargetAgent, 0, len(kinds)+1)
		if alma != nil {
			out = append(out, *alma)
		}
		for _, k := range kinds {
			out = append(out, api.LeadTargetAgent{ID: string(k.Kind), Label: k.Title, Installed: true})
		}
		return out
	}
	return leadHandoffAgents(t)
}

// leadHandoffComputers are the paired computers (this one is the "" choice
// the dialog always has).
func leadHandoffComputers(t *api.LeadTargets) []api.LeadTargetComputer {
	if t == nil {
		return nil
	}
	var out []api.LeadTargetComputer
	for _, pc := range t.Computers {
		if pc.ID == "" || pc.ID == herdr.LocalHostID {
			continue
		}
		out = append(out, pc)
	}
	return out
}

// leadHandoffDefault is the agent chosen first: the targets' default when
// installed, else the first installed one.
func leadHandoffDefault(t *api.LeadTargets) string {
	return leadHandoffDefaultFor(t, "", nil)
}

func leadHandoffDefaultFor(t *api.LeadTargets, computer string, storeInstalled []herdr.AgentKind) string {
	ags := leadHandoffAgentsFor(t, computer, storeInstalled)
	if computer != "" {
		// When a remote computer is preselected, stay on a coding agent so the
		// Computer and Folder choices remain in view even if local defaultAgent is "alma".
		if t != nil && leadCoding(t.DefaultAgent) {
			for _, ag := range ags {
				if ag.ID == t.DefaultAgent {
					return ag.ID
				}
			}
		}
		for _, ag := range ags {
			if leadCoding(ag.ID) {
				return ag.ID
			}
		}
	} else {
		for _, ag := range ags {
			if ag.ID == t.DefaultAgent {
				return ag.ID
			}
		}
	}
	if len(ags) > 0 {
		return ags[0].ID
	}
	return ""
}

// leadHandoffReconcileAgent keeps current when it is offered on computer;
// otherwise, when switching computers for a coding agent, picks a coding agent
// available there so the Computer picker stays visible.
func leadHandoffReconcileAgent(t *api.LeadTargets, current, computer string, storeInstalled []herdr.AgentKind) string {
	ags := leadHandoffAgentsFor(t, computer, storeInstalled)
	if computer == "" || leadCoding(current) {
		for _, ag := range ags {
			if ag.ID == current {
				return current
			}
		}
	}
	if computer != "" || leadCoding(current) {
		if t != nil && leadCoding(t.DefaultAgent) {
			for _, ag := range ags {
				if ag.ID == t.DefaultAgent {
					return ag.ID
				}
			}
		}
		for _, ag := range ags {
			if leadCoding(ag.ID) {
				return ag.ID
			}
		}
	}
	return leadHandoffDefaultFor(t, computer, storeInstalled)
}

// leadHandoffTo is the body's "to" from the dialog's choices: the computer
// and the folder only for a coding agent.
func leadHandoffTo(agent, computer, cwd string) api.LeadTo {
	to := api.LeadTo{Agent: agent}
	if leadCoding(agent) { // an Alma chat runs on this computer (Discord: jym)
		to.Computer = computer
		to.Cwd = strings.TrimSpace(cwd)
	}
	return to
}

// leadRefComputer is the paired computer id of a herdr ref
// (herdr:<computerId>/<pane>), or "" for a conversation on this computer.
func leadRefComputer(ref string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(ref), "herdr:")
	if !ok {
		return ""
	}
	host, pane, ok := strings.Cut(rest, "/")
	if !ok || host == "" || pane == "" || host == herdr.LocalHostID {
		return ""
	}
	return host
}

// leadRefPane is the pane id of a herdr ref (local or remote), or "".
func leadRefPane(ref string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(ref), "herdr:")
	if !ok || rest == "" {
		return ""
	}
	if _, pane, ok := strings.Cut(rest, "/"); ok {
		return pane
	}
	return rest
}

func leadHasComputer(pcs []api.LeadTargetComputer, id string) bool {
	for _, pc := range pcs {
		if pc.ID == id {
			return true
		}
	}
	return false
}

// leadRemoteCwd is a folder of this computer as another one should read it,
// as remoteCwd in electron/lead/core.ts: one under home goes as ~/…, which
// that computer takes as its own home (Discord: jym).
func leadRemoteCwd(cwd, home string) string {
	h := strings.TrimRight(home, `/\`)
	if h == "" || cwd == "" {
		return cwd
	}
	win := len(h) >= 2 && h[1] == ':'
	same := func(a, b string) bool {
		if win {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	if same(strings.TrimRight(cwd, `/\`), h) {
		return "~"
	}
	if len(cwd) > len(h) && same(cwd[:len(h)], h) && (cwd[len(h)] == '/' || cwd[len(h)] == '\\') {
		return "~/" + strings.TrimRight(strings.ReplaceAll(cwd[len(h)+1:], `\`, "/"), "/")
	}
	return cwd
}

// leadOtherComputerCwd turns a folder from fromComputer into a portable
// ~/… suggestion for a different computer. When fromComputer is "" (this
// computer), localHome is exact; when fromComputer is another computer
// whose home directory may differ, common macOS/Linux/Windows home
// prefixes are mapped to ~/… too.
func leadOtherComputerCwd(cwd, fromComputer, localHome string) string {
	if cwd == "" {
		return ""
	}
	if cwd == "~" || strings.HasPrefix(cwd, "~/") || strings.HasPrefix(cwd, `~\`) {
		return strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	}
	if r := leadRemoteCwd(cwd, localHome); r != cwd {
		return r
	}
	if fromComputer == "" {
		return cwd
	}
	return leadGuessHomeCwd(cwd)
}

// leadGuessHomeCwd turns /Users/<u[/…]>, /home/<u[/…]> or
// <Drive>:\Users\<u[\…]> into ~ or ~/… when we don't know that other
// computer's home path.
func leadGuessHomeCwd(cwd string) string {
	norm := strings.ReplaceAll(cwd, `\`, "/")
	var rest string
	switch {
	case strings.HasPrefix(norm, "/Users/"):
		rest = norm[len("/Users/"):]
	case strings.HasPrefix(norm, "/home/"):
		rest = norm[len("/home/"):]
	case len(norm) >= 9 && norm[1] == ':' && strings.EqualFold(norm[2:9], "/Users/"):
		rest = norm[9:]
	default:
		return cwd
	}
	user, tail, hasTail := strings.Cut(rest, "/")
	if user == "" || strings.EqualFold(user, "Shared") || strings.EqualFold(user, "Public") || strings.EqualFold(user, "Default") {
		return cwd
	}
	tail = strings.TrimRight(tail, "/")
	if !hasTail || tail == "" {
		return "~"
	}
	return "~/" + tail
}

// applyTargets loads GET /api/lead/targets into the dialog: selects the
// source conversation's own computer (when paired) and prefills its folder.
func (h *leadHandoff) applyTargets(t *api.LeadTargets, fallbackCwd, localHome string) {
	h.applyTargetsWithInstalled(t, fallbackCwd, localHome, nil)
}

func (h *leadHandoff) applyTargetsWithInstalled(t *api.LeadTargets, fallbackCwd, localHome string, storeInstalled func(string) []herdr.AgentKind) {
	h.targets = t
	fromComp := leadRefComputer(h.from)
	if fromComp == "" && t != nil && t.Computer != nil {
		c := strings.TrimSpace(*t.Computer)
		if c != herdr.LocalHostID {
			fromComp = c
		}
	}
	cwd := ""
	if t != nil && t.Cwd != nil {
		cwd = strings.TrimSpace(*t.Cwd)
	}
	if cwd == "" {
		cwd = strings.TrimSpace(fallbackCwd)
	}
	h.fromComputer = fromComp
	h.sourceCwd = cwd
	if fromComp != "" && leadHasComputer(leadHandoffComputers(t), fromComp) {
		h.computer = fromComp
		h.cwd = cwd
	} else {
		h.computer = ""
		if fromComp != "" {
			h.cwd = leadOtherComputerCwd(cwd, fromComp, localHome)
		} else {
			h.cwd = cwd
		}
	}
	var inst []herdr.AgentKind
	if storeInstalled != nil && h.computer != "" {
		inst = storeInstalled(h.computer)
	}
	h.agent = leadHandoffDefaultFor(t, h.computer, inst)
}

// setComputer picks where the agent runs. The folder the dialog came with
// follows: exact on the source's own computer, ~/… on another; a folder
// typed or chosen stays.
func (h *leadHandoff) setComputer(id string) {
	home, _ := os.UserHomeDir()
	h.setComputerWithHome(id, home)
}

func (h *leadHandoff) setComputerWithHome(id, home string) {
	h.setComputerWithInstalled(id, home, nil)
}

func (h *leadHandoff) setComputerWithInstalled(id, home string, storeInstalled []herdr.AgentKind) {
	if id == h.computer {
		return
	}
	other := leadOtherComputerCwd(h.sourceCwd, h.fromComputer, home)
	switch {
	case id == h.fromComputer && (h.cwd == other || h.cwd == h.sourceCwd):
		h.cwd = h.sourceCwd
	case id != h.fromComputer && (h.cwd == h.sourceCwd || h.cwd == other):
		h.cwd = other
	}
	h.computer, h.browsing = id, false
	if h.targets != nil {
		h.agent = leadHandoffReconcileAgent(h.targets, h.agent, id, storeInstalled)
	}
}

// leadRefCwd reads a herdr pane's folder from the registry's live snapshot,
// as a fallback when /api/lead/targets had none (e.g. an older server or a
// transient remote fetch failure).
func (a *App) leadRefCwd(ref string) string {
	paneID := leadRefPane(ref)
	if paneID == "" || a.hds.reg == nil {
		return ""
	}
	hostID := leadRefComputer(ref)
	if hostID == "" {
		hostID = herdr.LocalHostID
	}
	st := a.hds.reg.Store(hostID)
	if st == nil {
		return ""
	}
	snap := st.State().Snapshot
	pn := snap.FindPane(paneID)
	if pn == nil {
		return ""
	}
	if pn.Cwd != "" {
		return pn.Cwd
	}
	if pn.WorkspaceID != "" {
		if ws := snap.SpaceOf(pn.WorkspaceID); ws != nil && ws.Folder != "" {
			return ws.Folder
		}
		for _, p := range snap.Panes {
			if p.WorkspaceID == pn.WorkspaceID && p.Cwd != "" {
				return p.Cwd
			}
		}
	}
	return ""
}

// leadHandoffStore is the herdr store of computer id ("" = this computer),
// which lists its folders; nil before herdr starts.
func (a *App) leadHandoffStore(id string) *herdr.Store {
	if leadHandoffStoreHook != nil {
		return leadHandoffStoreHook(id)
	}
	reg := a.rcRoot().hds.reg
	if reg == nil {
		return nil
	}
	if id == "" {
		return reg.Store(a.rcHostID())
	}
	return reg.Store(id)
}

// leadHandoffStoreHook stands in for the computers, in tests.
var leadHandoffStoreHook func(id string) *herdr.Store

func (a *App) leadHandoffInstalled(id string) []herdr.AgentKind {
	if id == "" {
		return nil
	}
	if leadHandoffStoreHook != nil {
		if st := leadHandoffStoreHook(id); st != nil {
			return st.State().Installed
		}
		return nil
	}
	reg := a.rcRoot().hds.reg
	if reg == nil {
		return nil
	}
	if st := reg.Running(id); st != nil {
		return st.State().Installed
	}
	return nil
}

// leadHandoffSelectComputer switches the dialog's target computer and, when
// that computer's installed agents were not included in the initial targets
// payload (e.g. an idle tunnel), probes them on demand.
func (a *App) leadHandoffSelectComputer(id string) {
	h := &a.leadHub().handoff
	home, _ := os.UserHomeDir()
	h.setComputerWithInstalled(id, home, a.leadHandoffInstalled(id))
	if id == "" || h.targets == nil || a.client == nil {
		return
	}
	for _, pc := range h.targets.Computers {
		if pc.ID == id && len(pc.Agents) > 0 {
			return
		}
	}
	if h.probed == nil {
		h.probed = map[string]bool{}
	}
	if h.probed[id] {
		return
	}
	h.probed[id] = true
	seq, from, c := h.seq, h.from, a.client
	go func() {
		t, err := c.LeadTargetsFor(a.ctx, from, id)
		if err != nil || t == nil {
			return
		}
		a.update(func() {
			if h.seq != seq || !h.open || h.targets == nil {
				return
			}
			for _, fresh := range t.Computers {
				if fresh.ID != id || len(fresh.Agents) == 0 {
					continue
				}
				for i := range h.targets.Computers {
					if h.targets.Computers[i].ID == id {
						h.targets.Computers[i].Agents = fresh.Agents
						break
					}
				}
				if h.computer == id {
					h.agent = leadHandoffReconcileAgent(h.targets, h.agent, id, a.leadHandoffInstalled(id))
				}
				return
			}
		})
	}()
}

// leadHandoffBrowse shows h.computer's folders, from the one typed (home
// when that computer has no such folder).
func (a *App) leadHandoffBrowse() {
	h := &a.leadHub().handoff
	st := a.leadHandoffStore(h.computer)
	if st == nil {
		return
	}
	b := &a.hds.browse
	*b = hdsBrowse{open: true, seq: b.seq}
	h.browsing = true
	dir := strings.TrimSpace(h.cwd)
	if hdsTypedPath(dir) == "" {
		dir = ""
	}
	a.hdsBrowseLoad(st, dir, "", true)
}

// leadHandoffClose closes the dialog and cancels any in-flight targets or
// handoff request so a stale completion cannot mutate state or navigate.
func (a *App) leadHandoffClose() {
	h := &a.leadHub().handoff
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.seq++
	h.open, h.loading, h.busy, h.browsing = false, false, false, false
}

// leadHandoffOpen opens the dialog for ref.
func (a *App) leadHandoffOpen(ref string) {
	c := a.client
	if c == nil || ref == "" {
		return
	}
	h := &a.leadHub().handoff
	if h.cancel != nil {
		h.cancel()
	}
	seq := h.seq + 1
	ctx, cancel := context.WithCancel(a.ctx)
	*h = leadHandoff{open: true, pres: h.pres, from: ref, loading: true, seq: seq, cancel: cancel}
	go func() {
		defer cancel()
		t, err := c.LeadTargets(ctx, ref)
		a.update(func() {
			if h.seq != seq {
				return
			}
			h.cancel = nil
			h.loading = false
			if err != nil {
				h.err = leadErrText(err)
				return
			}
			home, _ := os.UserHomeDir()
			h.applyTargetsWithInstalled(t, a.leadRefCwd(ref), home, a.leadHandoffInstalled)
		})
	}()
}

func (a *App) leadHandoffSubmit() {
	h := &a.leadHub().handoff
	c := a.client
	if c == nil || h.busy || h.agent == "" {
		return
	}
	if h.cancel != nil {
		h.cancel()
	}
	seq := h.seq + 1
	ctx, cancel := context.WithCancel(a.ctx)
	h.seq, h.cancel = seq, cancel
	h.busy, h.err = true, ""
	from, to, note := h.from, leadHandoffTo(h.agent, h.computer, h.cwd), strings.TrimSpace(h.note)
	go func() {
		defer cancel()
		res, err := c.LeadHandoff(ctx, from, to, note)
		a.update(func() {
			if h.seq != seq {
				return
			}
			h.cancel = nil
			h.busy = false
			if err != nil {
				if errors.Is(err, context.Canceled) && !h.open {
					return
				}
				h.err = leadErrText(err) // another computer's folder is in view, to change
				return
			}
			h.open = false
			a.leadRefresh(from)
			a.leadRefreshAll()
			if res.Target.Open.Pane != "" {
				_, host, pane := leadOpenTarget(res.Target.Open)
				if a.rcRemote() && res.Target.Open.Computer == nil {
					host = a.rcHostID()
				}
				root := a.rcRoot()
				if root.hds.reg != nil {
					if st := root.hds.reg.Store(host); st == nil || st.State().Snapshot.FindPane(pane) == nil {
						artHdDockDrop(host, pane)
						root.hds.fresh = herdr.Pane{ID: pane, Cwd: to.Cwd, Agent: res.Target.Agent, Scrollback: -1}
						root.hds.freshHost = host
						root.hds.freshUntil = time.Now().Add(hdsFreshFor)
						time.AfterFunc(hdsFreshFor, func() { root.update(func() {}) })
					}
				}
			}
			a.leadOpen(res.Target.Open)
		})
	}()
}

// leadHandoffDialog draws the dialog (view.go, over everything).
func (a *App) leadHandoffDialog(c *ui.Context, p *theme.Palette) {
	h := &a.leadHub().handoff
	br := &a.hds.browse
	var st *herdr.Store
	if h.browsing && br.open {
		st = a.leadHandoffStore(h.computer)
	}
	browsing := st != nil
	cancel := func() {
		switch {
		case browsing && br.naming:
			br.naming = false // Escape drops the new folder's name first
		case browsing:
			h.browsing = false // then leaves the browser, not the dialog
		case !h.busy:
			a.leadHandoffClose()
		}
	}
	g3Dialog(c, p, "lead-handoff", &h.pres, h.open, cancel, func() {
		if browsing {
			choose := func() {
				if br.path != "" {
					h.cwd, h.browsing = br.chosen(), false
				}
			}
			g3DialogHeader(c, p, i18n.T("herdr.newWorkspace.chooseTitle", "Choose a folder"))
			ui.Column(c.Key("browse")).Padding(0, sgStep16, 0, sgStep16).Children(func() {
				a.hdsBrowseBody(c, p, st, choose)
			})
			g3DialogFooter(c, func() {
				if g4Btn(c, p, g4B{v: g4Ghost, icon: artFIFolderPlus, iconSize: 13, label: i18n.T("herdr.newWorkspace.newFolder", "New Folder"),
					disabled: br.path == "" || br.naming}).Clicked() {
					a.hdsStartNewFolder()
				}
				ui.Box(c).Grow(1)
				if g3Button(c, p, false, i18n.T("common.back", "Back"), false).Clicked() {
					h.browsing = false
				}
				if mgBtn(c, p, btnOpt{V: btnPrimary, Label: i18n.T("herdr.newWorkspace.choose", "Choose"), Disabled: br.path == ""}).Clicked() {
					choose()
				}
			})
			return
		}
		g3DialogHeader(c, p, i18n.T("lead.handoff.title", "Hand off"))
		ui.Column(c.Key("form")).Padding(0, sgStep16, 0, sgStep16).Gap(13).Disabled(h.busy).Children(func() {
			switch {
			case h.loading:
				ui.Row(c.Key("load")).Height(58).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).FontSize(textSm).TextColor(p.MutedForeground)
				})
				return
			case h.targets == nil:
				ui.Text(c.Key("err"), h.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).TextAlign(ui.Start)
				return
			}
			t := h.targets
			ags := leadHandoffAgentsFor(t, h.computer, a.leadHandoffInstalled(h.computer))
			leadField(c.Key("agent"), p, i18n.T("lead.handoff.agent", "Agent"), func() {
				if len(ags) == 0 {
					ui.Text(c, i18n.T("lead.handoff.noAgents", "No agents installed")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					return
				}
				ui.Row(c.Key("chips")).Wrap().Gap(6.5).Children(func() {
					for _, ag := range ags {
						label := ag.Label
						if label == "" {
							label = leadAgentLabel(ag.ID)
						}
						if leadChip(c.Key("a-"+ag.ID), p, label, h.agent == ag.ID, func() { leadAgentMark(c, p, ag.ID, 14) }).Clicked() {
							h.agent = ag.ID
						}
					}
				})
			})
			hasCoding := false
			for _, ag := range ags {
				if leadCoding(ag.ID) {
					hasCoding = true
					break
				}
			}
			// Another computer runs coding agents; an Alma chat runs here. Keep
			// Computer visible when the selected computer has no coding agents
			// installed so the user can still pick another computer.
			if pcs := leadHandoffComputers(t); len(pcs) > 0 && (leadCoding(h.agent) || !hasCoding) {

				leadField(c.Key("computer"), p, i18n.T("lead.handoff.computer", "Computer"), func() {
					ui.Row(c.Key("chips")).Wrap().Gap(6.5).Children(func() {
						if leadChip(c.Key("pc-here"), p, i18n.T("lead.handoff.thisComputer", "This computer"), h.computer == "", nil).Clicked() {
							a.leadHandoffSelectComputer("")
						}
						for _, pc := range pcs {
							if leadChip(c.Key("pc-"+pc.ID), p, pc.Label, h.computer == pc.ID, nil).Clicked() {
								a.leadHandoffSelectComputer(pc.ID)
							}
						}
					})
				})
			}
			// Show the folder up front (with Choose…) on a remote computer or
			// when handing off to a different computer from the source.
			showFolder := leadCoding(h.agent) && (h.computer != "" || h.computer != h.fromComputer)
			if showFolder {
				leadField(c.Key("folder"), p, i18n.T("lead.handoff.folder", "Folder"), func() {
					ui.Row(c.Key("folder-row")).FillWidth().Gap(6.5).AlignItems(ui.Center).Children(func() {
						g3Input(c, p, &h.cwd, "~/src/project").Grow(1).Font(theme.FontMono)
						if a.leadHandoffStore(h.computer) != nil {
							if g4Btn(c, p, g4B{v: g4Outline, icon: cmpFolderOpen, iconSize: 11.375, label: i18n.T("herdr.newWorkspace.browse", "Choose…")}).Clicked() {
								a.leadHandoffBrowse()
							}
						}
					})
				})
			}
			leadField(c.Key("note"), p, i18n.T("lead.handoff.note", "Note"), func() {
				g3Textarea(c, p, &h.note, i18n.T("lead.handoff.notePlaceholder", "Anything the next agent should know"), 6).FillWidth()
			})
			if leadCoding(h.agent) && !showFolder {
				b := ui.ButtonBase(c.Key("adv")).AlignSelf(ui.Start).Justify(ui.Start).AlignItems(ui.Center).Gap(4.875).Height(22).Label(i18n.T("lead.handoff.advanced", "Advanced"))
				fg := p.MutedForeground
				if b.Hovered() {
					fg = p.Foreground
				}
				b.Children(func() {
					ic := ui.Icon(c.Key("chev"), leadIcChevronR).Size(12, 12).TextColor(fg).Shrink(0)
					ic.Rotate(ic.AnimateWith(leadChevKey{}, 90*boolf(h.advanced), 180*time.Millisecond, ui.CubicBezier(.77, 0, .175, 1)))
					ui.Text(c, i18n.T("lead.handoff.advanced", "Advanced")).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
				})
				if b.Clicked() {
					h.advanced = !h.advanced
				}
				hdcReveal(c, "adv-body", h.advanced, func() {
					leadField(c.Key("folder"), p, i18n.T("lead.handoff.folder", "Folder"), func() {
						g3Input(c, p, &h.cwd, "~/src/project").FillWidth().Font(theme.FontMono)
					})
				})
			}
			if h.err != "" {
				ui.Text(c.Key("err"), h.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).TextAlign(ui.Start)
			}
		})
		g3DialogFooter(c, func() {
			if g3Button(c, p, false, i18n.T("common.cancel", "Cancel"), false).Clicked() {
				a.leadHandoffClose()
			}
			ok := h.targets != nil && h.agent != "" && !h.busy
			submitLabel := i18n.T("lead.handoff.submit", "Hand off")
			if h.busy {
				submitLabel = i18n.T("lead.handoff.submitting", "Handing off…")
			}
			if mgBtn(c.Key("submit"), p, btnOpt{V: btnPrimary, Label: submitLabel, Spin: h.busy, Disabled: !ok}).Clicked() && ok {
				a.leadHandoffSubmit()
			}
		})
	})
}

// leadField is a labelled field: the label over the control.
func leadField(c *ui.Context, p *theme.Palette, label string, fn func()) {
	ui.Column(c).FillWidth().Gap(6.5).Children(func() {
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
		fn()
	})
}

// leadChip is one choice of a few: a hairline pill, the chosen one filled
// in the muted tone with its words in the foreground.
func leadChip(c *ui.Context, p *theme.Palette, label string, on bool, lead func()) ui.Element {
	b := ui.ButtonBase(c).Height(28).Padding(0, 10.5).Radius(8).AlignItems(ui.Center).Gap(6.5).Label(label).Shrink(0)
	border, fg, bg := p.Border, p.MutedForeground, ui.Transparent
	switch {
	case on:
		border, fg, bg = p.Foreground.Alpha(.55), p.Foreground, p.Muted.Alpha(.7)
	case b.Hovered():
		fg, bg = p.Foreground, p.Muted.Alpha(.4)
	}
	b.Border(1, border).Background(bg).Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.97, .97)
	}
	b.Children(func() {
		if lead != nil {
			lead()
		}
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).SingleLine()
	})
	return b
}
