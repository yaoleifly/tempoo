package app

// The palette's agent chats: the sidebar's search opens the same panel on
// both sides, so the panel finds the chats of both. An agent's chat is found
// by its name, task, project, agent and folder as you type, and by what was
// said in it once typing pauses (GET /api/herdr/search, hds_contentsearch.go).
//
// The chats found by name lead on the herdr side and follow the threads on
// Alma's. Those found only by what they said have a group of their own at the
// end: their answer comes late, and must not push down what is being read.

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	palAgentMax       = 20 // rows in each of the two groups
	palAgentRecentMax = 5  // as ux6RecentMax
	// palSnippetLead is how much of a snippet stands before its first
	// marked word: the row has one line, and the word must be on it.
	palSnippetLead = 24
)

// palAgentHit is one agent chat as a palette row.
type palAgentHit struct {
	host, pane  string
	title, sub  string // sub: what matched, when the title doesn't show it
	said        bool   // sub is a snippet of the chat
	agent, from string // from: its project, and its computer when not this one
	at          time.Time
}

// palAgentAsk is what the computers answered for q: host → pane → snippet.
type palAgentAsk struct {
	q    string
	hits map[string]map[string]string
	left int // computers yet to answer
}

// palHerdrSide: the panel was opened over the herdr side's list.
func (a *App) palHerdrSide() bool {
	r := a.rcRoot()
	return r.hds.reg != nil && r.hdsSidebarOn()
}

// palAgentHosts is the computers searched: the selected one and those
// already followed. Opening the panel connects to nothing new.
func (a *App) palAgentHosts() []hdsSel {
	r := a.rcRoot()
	if r.hds.reg == nil {
		return nil
	}
	sel := r.hdsSelected()
	if !sel.Hosts.Ready {
		return nil
	}
	var out []hdsSel
	for i := range sel.Hosts.Hosts {
		h := sel.Hosts.Hosts[i]
		if h.ID != sel.Hosts.Selected && !r.hds.watched[h.ID] {
			continue
		}
		st, act := r.hdsWatch(h.ID)
		hs := hdsSel{Reg: sel.Reg, Hosts: sel.Hosts, Host: &h, Store: st, Activity: act, State: st.State()}
		if hs.State.Available != herdr.AvailYes || !hs.State.HerdrOnline {
			continue
		}
		out = append(out, hs)
	}
	return out
}

// palAgentCount changes when chats come or go while the panel is open.
func (a *App) palAgentCount() int {
	n := 0
	for _, hs := range a.palAgentHosts() {
		n += 1 + len(hs.State.Snapshot.Panes)
	}
	return n
}

func (a *App) palAgentRow(hs hdsSel, cv herdr.Conversation) palRow {
	agent := cv.Pane.SessionAgent
	if agent == "" {
		agent = cv.Pane.Agent
	}
	t := &palAgentHit{host: hs.Host.ID, pane: cv.Pane.ID, title: cv.Title, agent: agent}
	if ws := hs.State.Snapshot.FindWorkspace(cv.Tab.WorkspaceID); ws != nil {
		t.from = ws.Title()
	}
	if hs.Host.Remote {
		t.from = strings.TrimPrefix(t.from+" · "+hdsHostName(hs.Host), " · ")
	}
	if cv.Time > 0 {
		t.at = time.UnixMilli(cv.Time)
	}
	return palRow{value: "agent:" + hs.Host.ID + ":" + cv.RowID(), kind: palAgent, agent: t}
}

// palAgentRows is the chats named by query, and those that only said it.
func (a *App) palAgentRows(query string) (named, said []palRow) {
	r, q := a.rcRoot(), strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	ask := &a.pal.agentAsk
	inTitle := map[string]bool{}
	for _, hs := range a.palAgentHosts() {
		act, snap := hs.Activity.State(), hs.State.Snapshot
		list := r.hdsConversations(hs, &act, "")
		var by []herdr.Conversation
		for _, cv := range list {
			hay := hdsConvHay(snap, cv)
			if !hdsSearchMatch(q, hay...) {
				continue
			}
			by = append(by, cv)
			row := a.palAgentRow(hs, cv)
			if hdsSearchMatch(q, cv.Title) {
				inTitle[row.value] = true
			} else {
				row.agent.sub = palAgentWhy(q, cv)
			}
			named = append(named, row)
		}
		hits := ask.hits[hs.Host.ID]
		if ask.q != q {
			hits = palHitsStill(hits, q)
		}
		all, snips := hdsWithHits(snap, list, by, hits)
		for _, cv := range all[len(by):] {
			row := a.palAgentRow(hs, cv)
			row.agent.sub, row.agent.said = snips[cv.RowID()], true
			said = append(said, row)
		}
	}
	newest := func(rows []palRow) func(i, j int) bool {
		return func(i, j int) bool {
			if x, y := inTitle[rows[i].value], inTitle[rows[j].value]; x != y {
				return x
			}
			return rows[i].agent.at.After(rows[j].agent.at)
		}
	}
	sort.SliceStable(named, newest(named))
	sort.SliceStable(said, newest(said))
	return named[:min(len(named), palAgentMax)], said[:min(len(said), palAgentMax)]
}

// palAgentWhy is the line that shows why a chat not named by q was found:
// its task or its folder. "" when it was the project or the agent, which the
// row shows already.
func palAgentWhy(q string, cv herdr.Conversation) string {
	for _, s := range []string{herdr.LatestTask(cv.Pane, cv.Title), herdr.ShortCwd(cv.Pane.Cwd)} {
		for _, w := range strings.Fields(q) {
			if s != "" && hdsSearchMatch(w, s) {
				return s
			}
		}
	}
	return ""
}

// palHitsStill is an earlier query's hits that hold for q too: they stand
// while the computers are asked again, so the list doesn't blink.
func palHitsStill(hits map[string]string, q string) map[string]string {
	out := map[string]string{}
	for pane, s := range hits {
		if hdsSearchMatch(q, s) {
			out[pane] = s
		}
	}
	return out
}

// palRecentAgents is the empty panel on the herdr side, as ux6RecentThreads
// is on Alma's: the chats opened last, then the newest, never the open one.
func (a *App) palRecentAgents() []palRow {
	r := a.rcRoot()
	type chat struct {
		hs hdsSel
		cv herdr.Conversation
	}
	var all []chat
	byKey := map[string]chat{}
	hosts := a.palAgentHosts()
	for _, hs := range hosts {
		act := hs.Activity.State()
		for _, cv := range r.hdsConversations(hs, &act, "") {
			x := chat{hs, cv}
			all = append(all, x)
			byKey[hs.Host.ID+"\x00"+cv.RowID()] = x
		}
	}
	key := func(route string) string {
		host, pane, ok := herdr.AgentsRoute(route)
		if !ok || pane == "" {
			return ""
		}
		for _, hs := range hosts {
			if hs.Host.ID == host {
				return host + "\x00" + herdr.ConversationRowID(hs.State.Snapshot, pane)
			}
		}
		return ""
	}
	seen := map[string]bool{key(r.cvRoute()): true, "": true}
	var rows []palRow
	add := func(k string) {
		x, ok := byKey[k]
		if !ok || seen[k] || len(rows) >= palAgentRecentMax {
			return
		}
		seen[k] = true
		rows = append(rows, a.palAgentRow(x.hs, x.cv))
	}
	for i := len(r.navBack) - 1; i >= 0; i-- {
		add(key(r.navBack[i]))
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].cv.Time > all[j].cv.Time })
	for _, x := range all {
		add(x.hs.Host.ID + "\x00" + x.cv.RowID())
	}
	return rows
}

func palAgentsHeading() string {
	return i18n.T("commandPalette.group.agentChats", "Agent chats")
}

func palAgentsSaidHeading() string {
	return i18n.T("commandPalette.group.agentChatsSaid", "In agent chats")
}

func palRecentAgentsHeading() string {
	return i18n.T("commandPalette.group.recentAgentChats", "Recent agent chats")
}

// palAskAgents asks the computers which chats said q; seq is the search the
// answers belong to. An empty or one-letter q asks nothing.
func (a *App) palAskAgents(ctx context.Context, q string, seq int) {
	s := &a.pal
	if len([]rune(q)) < 2 {
		s.agentAsk = palAgentAsk{}
		return
	}
	hosts := a.palAgentHosts()
	s.agentAsk.left = len(hosts)
	if len(hosts) == 0 {
		return
	}
	fresh := map[string]map[string]string{}
	for _, hs := range hosts {
		id, be := hs.Host.ID, hs.Store.Backend
		go func() {
			hits := hdsAskHits(ctx, be, q)
			a.update(func() {
				if a.pal.seq != seq {
					return
				}
				if s.agentAsk.q != q { // the first answer: the last query's go
					s.agentAsk.q, s.agentAsk.hits = q, fresh
				}
				fresh[id] = hits
				s.agentAsk.left--
				s.gen++
			})
		}()
	}
}

// palOpenAgent opens the chat, at the words that found it.
func (a *App) palOpenAgent(t *palAgentHit, query string) {
	r := a.rcRoot()
	a.hdsHoldCurrentSideForCrossOpen(true)
	r.hdsOpenPane(t.host, t.pane)
	// The chat's find bar looks for the words together.
	if q := strings.TrimSpace(query); t.said && q != "" && strings.Contains(hdsFold(t.sub), hdsFold(q)) {
		r.ux48FindOn("hdc:"+t.host+":"+t.pane, q) // hdcFindKey
	}
}

func (a *App) palAgentRowView(c *ui.Context, p *theme.Palette, t *palAgentHit, selected bool) {
	hdsAgentMarkSized(c, p, t.agent, iconSize, !selected)
	ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
		ui.Text(c, t.title).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		if t.sub != "" {
			a.palSnippet(c, p, t.sub, a.pal.query)
		}
	})
	palFrom(c, p, t.from)
	palAgo(c, p, t.at)
}

// Cache only text runs. Theme colors still come from the current frame.
type palSnippetCache struct {
	query string
	rows  map[string][]hdsMark
}

func (s *palSnippetCache) marks(text, query string) []hdsMark {
	if s.query != query || s.rows == nil {
		s.query = query
		s.rows = make(map[string][]hdsMark)
	}
	if marks, ok := s.rows[text]; ok {
		return marks
	}
	marks := hdsSnippetSpans(oneLine(text), query)
	if len(marks) > 1 && !marks[0].On {
		if lead := []rune(marks[0].Text); len(lead) > palSnippetLead {
			marks[0].Text = "…" + strings.TrimLeft(string(lead[len(lead)-palSnippetLead:]), " …")
		}
	}
	// Bound retention even when results change under the same query.
	if len(s.rows) >= 256 {
		clear(s.rows)
	}
	s.rows[text] = marks
	return marks
}

// palSnippet is a row's second line, the query's words picked out.
func (a *App) palSnippet(c *ui.Context, p *theme.Palette, text, query string) {
	marks := a.pal.snippets.marks(text, query)
	spans := make([]ui.Span, 0, len(marks))
	for _, m := range marks {
		sp := ui.Span{Text: m.Text, Size: textXs, Color: p.MutedForeground}
		if m.On {
			sp.Weight, sp.Color = 600, p.Foreground
		}
		spans = append(spans, sp)
	}
	ui.RichText(c, spans...).TextAlign(ui.Start).FontSize(textXs).LineHeight(lhXs).MaxLines(1).Ellipsis("…")
}

// palFrom is a chat's project, at the row's end.
func palFrom(c *ui.Context, p *theme.Palette, text string) {
	if text == "" {
		return
	}
	muted := p.MutedForeground
	ui.Row(c).Shrink(0).MaxWidth(140).Gap(3.25).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, apIFolder).Size(11.375, 11.375).TextColor(muted.Alpha(0.7)).Shrink(0)
		ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(muted).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
	})
}

// palAgo is when a chat last moved: it tells chats of one name apart
// (Discord: ɴᴇᴋᴏ).
func palAgo(c *ui.Context, p *theme.Palette, at time.Time) {
	if ago := sbShortAgo(at, time.Now()); ago != "" {
		ui.Text(c, ago).FontSize(10).LineHeight(1.0 / 0.7).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0).MinWidth(22).TextAlign(ui.End)
	}
}
