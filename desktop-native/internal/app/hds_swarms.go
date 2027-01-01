package app

// A swarm's workers are tabs of their own (electron/swarm), shown in the
// swarm strip over their coordinator's chat. In the agents list each
// worker's tab sits under the coordinator's row, as its further agents do
// (hds_nest.go), not again as a row beside it (X: Miaouqb5l). Who works
// for whom is read from GET /api/herdr/swarms: every 30 seconds, and soon
// after a tab opens or closes (a swarm adding workers opens their tabs).

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsSwarmTeam is one swarm as the list needs it: its coordinator's pane
// and its live members' panes.
type hdsSwarmTeam struct {
	Lead  string
	Panes []string
}

// hdsSwarmHost is what is known of one computer's swarms.
type hdsSwarmHost struct {
	teams []hdsSwarmTeam
	at    time.Time // last asked
	tabs  string    // the tabs when last asked
	busy  bool
	off   bool // the host's Alma has no swarms
	// seen and seenKey are the tab ids last read, in order, and their
	// hdsSwarmTabs: a build whose tabs are the same, as nearly all are,
	// skips sorting and joining them again.
	seen    []string
	seenKey string
}

// tabsOf is hdsSwarmTabs(snap), remembered while the tabs stay the same.
func (h *hdsSwarmHost) tabsOf(snap herdr.Snapshot) string {
	same := h.seen != nil && len(h.seen) == len(snap.Tabs)
	for i := 0; same && i < len(snap.Tabs); i++ {
		same = h.seen[i] == snap.Tabs[i].ID
	}
	if !same {
		h.seen = h.seen[:0]
		for _, t := range snap.Tabs {
			h.seen = append(h.seen, t.ID)
		}
		h.seenKey = hdsSwarmTabs(snap)
	}
	return h.seenKey
}

const (
	hdsSwarmEvery = 30 * time.Second
	// hdsSwarmSoon: after the tabs change, once the swarm saved its members.
	hdsSwarmSoon = 2 * time.Second
)

// hdsSwarmTabs is the host's tabs, as one string to compare.
func hdsSwarmTabs(snap herdr.Snapshot) string {
	ids := make([]string, 0, len(snap.Tabs))
	for _, t := range snap.Tabs {
		ids = append(ids, t.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, "\x00")
}

// hdsPollSwarms asks the selected computer every 30 seconds, and two
// seconds after its tabs change. Called each frame.
func (a *App) hdsPollSwarms(sel hdsSel) {
	if sel.Host == nil || sel.Store == nil || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	s := &a.hds
	if s.swarms == nil {
		s.swarms = map[string]*hdsSwarmHost{}
	}
	h := s.swarms[sel.Host.ID]
	if h == nil {
		h = &hdsSwarmHost{}
		s.swarms[sel.Host.ID] = h
	}
	if h.busy || h.off {
		return
	}
	tabs := h.tabsOf(sel.State.Snapshot)
	wait := hdsSwarmEvery
	if tabs != h.tabs {
		wait = 0
		if !h.at.IsZero() {
			wait = hdsSwarmSoon
		}
	}
	if time.Since(h.at) < wait {
		return
	}
	h.busy, h.tabs = true, tabs
	be, parent := sel.Store.Backend, a.ctx
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		if wait == hdsSwarmSoon {
			time.Sleep(hdsSwarmSoon)
		}
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/herdr/swarms")
		a.update(func() {
			h.busy, h.at = false, time.Now()
			switch {
			case err != nil:
			case hdsNoRoute(r):
				h.off = true // an older Alma
			case r.OK && r.JSON != nil:
				h.teams = hdsParseSwarms(r.JSON)
			}
		})
		time.AfterFunc(hdsSwarmEvery+time.Second, func() { a.update(func() {}) })
	}()
}

// hdsParseSwarms reads GET /api/herdr/swarms: {swarms: [{coordinatorPane, panes}]}.
func hdsParseSwarms(v any) []hdsSwarmTeam {
	m, _ := v.(map[string]any)
	list, _ := m["swarms"].([]any)
	var out []hdsSwarmTeam
	for _, x := range list {
		sm, _ := x.(map[string]any)
		lead, _ := sm["coordinatorPane"].(string)
		if lead == "" {
			continue
		}
		t := hdsSwarmTeam{Lead: lead}
		ps, _ := sm["panes"].([]any)
		for _, p := range ps {
			if id, _ := p.(string); id != "" && id != lead {
				t.Panes = append(t.Panes, id)
			}
		}
		out = append(out, t)
	}
	return out
}

// hdsSwarmUnder maps each worker's tab to its coordinator's tab, both in
// snap. A tab the coordinator is in itself stays its own.
func hdsSwarmUnder(snap herdr.Snapshot, teams []hdsSwarmTeam) map[string]string {
	var under map[string]string
	for _, t := range teams {
		lead := snap.FindPane(t.Lead)
		if lead == nil {
			continue
		}
		for _, id := range t.Panes {
			if p := snap.FindPane(id); p != nil && p.TabID != lead.TabID {
				if under == nil {
					under = map[string]string{}
				}
				if _, ok := under[p.TabID]; !ok {
					under[p.TabID] = lead.TabID
				}
			}
		}
	}
	return under
}

// hdsLeadTeams is each lead on host whose members are herdr chats there,
// from GET /api/lead/all (leadHub.all): a legion commander's members sit
// under the commander's row, as a swarm's workers do, not as rows of their
// own beside it (Discord: 毛丁). Sorted by ref, so the first lead to claim
// a tab is always the same one.
func hdsLeadTeams(all map[string]api.LeadSummary, hostID string) []hdsSwarmTeam {
	refs := make([]string, 0, len(all))
	for ref := range all {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	var out []hdsSwarmTeam
	for _, ref := range refs {
		host, lead := hdsLeadPane(ref)
		if lead == "" || host != hostID {
			continue
		}
		t := hdsSwarmTeam{Lead: lead}
		for _, c := range all[ref].Children {
			if h, p := hdsLeadPane(c); p != "" && p != lead && h == hostID {
				t.Panes = append(t.Panes, p)
			}
		}
		if len(t.Panes) > 0 {
			out = append(out, t)
		}
	}
	return out
}

// hdsLegionTeams extracts herdr commander → herdr member teams directly from
// Legion ops so members nest even before /api/lead/all refreshes.
func hdsLegionTeams(ops map[string]api.LegionOp, hostID string) []hdsSwarmTeam {
	if len(ops) == 0 {
		return nil
	}
	refs := make([]string, 0, len(ops))
	for ref := range ops {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	var out []hdsSwarmTeam
	for _, ref := range refs {
		host, lead := hdsLeadPane(ref)
		if lead == "" || host != hostID {
			continue
		}
		t := hdsSwarmTeam{Lead: lead}
		for _, m := range ops[ref].Members {
			if h, p := hdsLeadPane(m.Ref); p != "" && p != lead && h == hostID {
				t.Panes = append(t.Panes, p)
			}
		}
		if len(t.Panes) > 0 {
			out = append(out, t)
		}
	}
	return out
}

// hdsLeadPane is a herdr ref's computer and pane: herdr:<pane> is this
// computer's, herdr:<computerId>/<pane> another's. An Alma ref has none.
func hdsLeadPane(ref string) (host, pane string) {
	rest, ok := strings.CutPrefix(ref, "herdr:")
	if !ok || rest == "" {
		return "", ""
	}
	if h, p, ok := strings.Cut(rest, "/"); ok {
		return h, p
	}
	return herdr.LocalHostID, rest
}

// hdsParentUnder maps each tab whose primary pane was started by a pane in
// another tab (`parent_pane_id`) to that parent pane's tab, so subagent
// processes placed in tabs of their own still nest under their parent's row
// instead of splitting into flat top-level rows (X: @Orz_C).
func hdsParentUnder(snap herdr.Snapshot) map[string]string {
	// Only a tab holding a pane started from another tab's pane can be
	// under one: most snapshots have none, and finding every tab's lead
	// for nothing cost each build of the list half a millisecond at 480
	// agents.
	var cand map[string]bool
	var tabOf map[string]string
	for i := range snap.Panes {
		p := &snap.Panes[i]
		if p.Parent == "" {
			continue
		}
		if tabOf == nil {
			tabOf = make(map[string]string, len(snap.Panes))
			for j := range snap.Panes {
				if _, ok := tabOf[snap.Panes[j].ID]; !ok {
					tabOf[snap.Panes[j].ID] = snap.Panes[j].TabID
				}
			}
		}
		if pt, ok := tabOf[p.Parent]; ok && pt != p.TabID {
			if cand == nil {
				cand = map[string]bool{}
			}
			cand[p.TabID] = true
		}
	}
	if len(cand) == 0 {
		return nil
	}
	lead := func(i int) *herdr.Pane { return herdr.PrimaryPane(snap, snap.Tabs[i]) }
	if len(cand) > 8 {
		leads := herdr.Leads(snap)
		lead = func(i int) *herdr.Pane { return leads[i] }
	}
	var under map[string]string
	for i, t := range snap.Tabs {
		if !cand[t.ID] {
			continue
		}
		p := lead(i)
		if p == nil || p.Parent == "" {
			continue
		}
		par := snap.FindPane(p.Parent)
		if par == nil || par.TabID == "" || par.TabID == t.ID || snap.FindTab(par.TabID) == nil {
			continue
		}
		if under == nil {
			under = map[string]string{}
		}
		under[t.ID] = par.TabID
	}
	for id := range under {
		seen := map[string]bool{id: true}
		cur := under[id]
		for cur != "" {
			if seen[cur] {
				delete(under, id)
				break
			}
			seen[cur] = true
			cur = under[cur]
		}
	}
	return under
}

// hdsConversations is herdr.Conversations with each swarm worker's, lead
// member's, and child terminal's rows marked Under its parent/coordinator tab.
// It is the list as kept (hds_convmemo.go): to read and never change.
func (a *App) hdsConversations(sel hdsSel, act *herdr.ActivityState, pid string) []herdr.Conversation {
	a.hdsPollSwarms(sel)
	a.hdsPollLeads(sel)
	ent := a.hds.convs.at(sel, act, pid)
	var teams []hdsSwarmTeam
	if sel.Host != nil {
		if h := a.hds.swarms[sel.Host.ID]; h != nil {
			teams = append(teams, h.teams...)
		}
		lh := a.leadHub()
		teams = append(teams, hdsLeadTeams(lh.all, sel.Host.ID)...)
		teams = append(teams, hdsLegionTeams(lh.legionOps, sel.Host.ID)...)
		teams = append(teams, a.hdsRemoteLeadTeamsOf(sel)...)
	}
	var under map[string]string
	if len(teams) > 0 {
		under = hdsSwarmUnder(sel.State.Snapshot, teams)
	}
	if parentUnder := ent.parentUnder(sel.State.Snapshot); len(parentUnder) > 0 {
		if under == nil {
			under = parentUnder
		} else {
			for k, v := range parentUnder {
				if _, ok := under[k]; !ok {
					under[k] = v
				}
			}
		}
	}
	return ent.underOf(under)
}
