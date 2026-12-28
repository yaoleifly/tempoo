package app

// Side chats about a coding agent's session (a herdr chat: Claude Code,
// Codex, …), in the same dock tab as a thread's (ux34_side_chat.go).
//
//   - They belong to the session, not to its pane: the parent is
//     "agent:<host>:<session>", so /clear starts a fresh set, and a session
//     resumed in another tab finds its own again;
//   - A session is no Alma thread, so there is nothing to branch from. The
//     side chat is a thread of its own, left out of the thread list
//     (metadata.sideChat), and each question carries the session as it
//     stands at that moment (GET /api/herdr/chat/context) as the turn's
//     ephemeralContext: read, answered from, never stored;
//   - The agent is not asked, told or interrupted;
//   - A session on another computer comes through its tunnel. Its files are
//     not here, so its side chats have no tools: a path that also exists on
//     this computer is another file;
//   - "Bring back" quotes the side chat in the agent's composer.

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ux34AgentPrefix starts the parent key of an agent session's side chats.
const ux34AgentPrefix = "agent:"

const (
	// ux34ReadFor is how long a question waits for its session's record.
	ux34ReadFor = 8 * time.Second
	// ux34BackMax is the characters of a side chat brought back to an agent.
	ux34BackMax = 20000
	// ux34OpenFor is how long a side chat being opened waits for its
	// session's page.
	ux34OpenFor = 10 * time.Second
)

// ux34Agent is the session a side chat is about.
type ux34Agent struct {
	Host    string `json:"host"`
	Pane    string `json:"pane"`
	Session string `json:"session"`
	Agent   string `json:"agent,omitempty"` // its name: Claude, Codex
	Cwd     string `json:"cwd,omitempty"`
	Title   string `json:"title,omitempty"`
	// Away: it runs on another computer, whose files are not here.
	Away bool `json:"away,omitempty"`

	// remote: on a remembered computer, reached through its own Alma;
	// machine: on one Herdr reaches (hc), which has none. Known of a pane on
	// screen, not of a saved side chat (ux34_side_home.go).
	remote, machine bool
}

func (r *ux34Agent) parent() string { return ux34AgentPrefix + r.Host + ":" + r.Session }

func ux34IsAgentParent(parentID string) bool { return strings.HasPrefix(parentID, ux34AgentPrefix) }

// ux34SessionOf is the session a pane's chat is in, "" with none.
func ux34SessionOf(p *herdr.ChatPane) string {
	if p.Disconnected != nil && p.Disconnected.SessionID != "" {
		return p.Disconnected.SessionID
	}
	if p.HasChat() {
		return p.SessionID
	}
	return ""
}

// ux34AgentOf is the session of sel's pane, nil with none: a shell, or an
// agent whose chat has not started.
func (a *App) ux34AgentOf(sel *hdcSel) *ux34Agent {
	if sel == nil {
		return nil
	}
	st := a.ux34S()
	at := sel.HostID + ":" + sel.Pane.ID
	session, agent := ux34SessionOf(&sel.Pane), sel.Pane.AgentName()
	if session == "" {
		// A snapshot can miss the session for a moment (an agent
		// restarting): the side chats on screen stay.
		if last := st.last[at]; last != nil && sel.Pane.Agent != "" && last.Agent == agent {
			return last
		}
		return nil
	}
	ref := &ux34Agent{Host: sel.HostID, Pane: sel.Pane.ID, Session: session, Agent: agent,
		Cwd: sel.Pane.Cwd, Title: sel.Pane.ConversationTitle(), Away: sel.Remote || sel.Machine != "",
		remote: sel.Remote, machine: sel.Machine != ""}
	if a.rc.dock { // the session is on this App's own computer
		ref.Host, ref.Away, ref.remote = herdr.LocalHostID, ref.machine, false
	}
	if old := st.last[at]; old != nil && *old == *ref {
		return old
	}
	if st.last == nil {
		st.last, st.agents = map[string]*ux34Agent{}, map[string]*ux34Agent{}
	}
	st.last[at], st.agents[ref.parent()] = ref, ref
	return ref
}

// ux34Parent is what the dock's side chats belong to: the open thread, or on
// the herdr page the session of the chat shown; "" when it has none.
func (a *App) ux34Parent() string {
	if !a.artHdMode() {
		return a.artThread()
	}
	sel := a.hdcSelection()
	if sel == nil || sel.Pane.Cwd == "" { // no dock without a folder (artOwner)
		return ""
	}
	if ref := a.ux34AgentOf(sel); ref != nil {
		return ref.parent()
	}
	return ""
}

// ux34ParentOf is ux34Parent for a chat drawn on the herdr page: "" for one
// that is not the page's own (its dock is another's), or with side chats off.
func (a *App) ux34ParentOf(sel *hdcSel) string {
	now := a.hdcSelection()
	if sel == nil || now == nil || sel.HostID != now.HostID || sel.Pane.ID != now.Pane.ID ||
		!a.artHdMode() || !a.featOn(featSideChat) {
		return ""
	}
	return a.ux34Parent()
}

// ux34SlashCommands is an agent's "/" list with Alma's own /side in it.
func (a *App) ux34SlashCommands(sel *hdcSel, cmds []herdr.SlashCommand) []herdr.SlashCommand {
	if len(cmds) == 0 || a.ux34ParentOf(sel) == "" {
		return cmds
	}
	return append(slices.Clone(cmds), herdr.SlashCommand{Name: "side", Source: "builtin",
		Description: i18n.T("chat.sideChat.commandDescription", "Ask a side question with this chat's context, apart from it")})
}

// ux34Ref is the session behind an agent parent, nil for a thread's.
func (a *App) ux34Ref(parentID string) *ux34Agent {
	if !ux34IsAgentParent(parentID) {
		return nil
	}
	if ref := a.ux34S().agents[parentID]; ref != nil {
		return ref
	}
	for _, sd := range ux34Load() {
		if sd != nil && sd.Parent == parentID && sd.Agent != nil {
			return sd.Agent
		}
	}
	return nil
}

// ux34RefOf is the session the side chat at key (its thread or a draft) is
// about, nil for a thread's side chat and for what is no side chat.
func (a *App) ux34RefOf(key string) *ux34Agent {
	if p, ok := ux34DraftParent(key); ok {
		return a.ux34Ref(p)
	}
	if sd := ux34Of(key); sd != nil && sd.Agent != nil {
		if ref := a.ux34Ref(sd.Parent); ref != nil {
			return ref // its pane and title as they are now
		}
		return sd.Agent
	}
	return nil
}

// ux34DraftBase is where a blank side chat's choices (model, effort, tools)
// come from: its main thread, or for an agent's session, which has none of
// Alma's, a new chat's (""). ok is false for any other key.
func ux34DraftBase(key string) (base string, ok bool) {
	p, ok := ux34DraftParent(key)
	if ux34IsAgentParent(p) {
		p = ""
	}
	return p, ok
}

// ux34AgentPane finds the pane the session is open in now.
func (a *App) ux34AgentPane(ref *ux34Agent) (cb *herdr.ChatBackend, pane string, ok bool) {
	if ref == nil {
		return nil, "", false
	}
	host := ref.Host
	if a.rcRemote() { // another computer's chat: its sessions are in this window's herdr
		if host != herdr.LocalHostID {
			return nil, "", false
		}
		host, a = a.rc.host, a.rc.parent
	}
	if sel := a.hdcSelection(); sel != nil && sel.HostID == host && ux34SessionOf(&sel.Pane) == ref.Session {
		return sel.Backend, sel.Pane.ID, true
	}
	if a.hds.reg == nil {
		return nil, "", false
	}
	store := a.hds.reg.Running(host)
	if store == nil {
		return nil, "", false
	}
	snap := store.State().Snapshot
	found := ""
	for i := range snap.Panes {
		cp := herdr.ChatPaneOf(snap, snap.Panes[i])
		if ux34SessionOf(&cp) != ref.Session {
			continue
		}
		if found == "" || cp.ID == ref.Pane {
			found = cp.ID
		}
	}
	if found == "" {
		return nil, "", false
	}
	return a.hdg().chatOf(store.Backend), found, true
}

// ---- what a question carries ----

// ux34Ticket is one send's place in its side chat's line.
type ux34Ticket struct {
	done chan struct{}
	skip context.CancelFunc // stops waiting for the session's record
}

// ux34Sender is sock.Send for the thread at key. A question about an agent's
// session takes the session along, read just before it goes; what the thread
// sends meanwhile (a stop, a steer) waits its turn, so a stop never
// overtakes its question. Call it on the UI thread and run what it returns
// off it.
func (a *App) ux34Sender(key string, sock *api.Socket, typ string, payload map[string]any) func() error {
	write := func() error { return sock.Send(a.ctx, typ, payload) }
	if typ != "stop_generation" {
		back, sent := a.held.hold(key) // send_hold.go
		write = func() error {
			defer sent()
			return sock.SendWait(a.ctx, back, typ, payload)
		}
	}
	ref := a.ux34RefOf(key)
	if ref == nil {
		return write
	}
	st := a.ux34S()
	if st.line == nil {
		st.line, st.read = map[string]*ux34Ticket{}, map[string]string{}
	}
	ctx, cancel := context.WithTimeout(a.ctxOrBg(), ux34ReadFor)
	prev, mine := st.line[key], &ux34Ticket{done: make(chan struct{}), skip: cancel}
	st.line[key] = mine
	asks := typ != "stop_generation"
	if !asks && prev != nil {
		prev.skip()
	}
	parent := ref.parent()
	cb, pane, open := a.ux34AgentPane(ref)
	last := st.read[parent]
	about := *ref
	return func() error {
		defer close(mine.done)
		defer cancel()
		if prev != nil {
			<-prev.done
		}
		if asks {
			text := ""
			if open && cb != nil {
				text = ux34ReadSession(ctx, cb, pane, !about.Away)
			}
			if text != "" {
				a.update(func() { st.read[parent] = text })
			} else {
				text = ux34Unread(&about, last)
			}
			payload["ephemeralContext"] = text
		}
		return write()
	}
}

// ux34ReadSession asks the pane's computer for its session as a side chat's
// model reads it, "" when it cannot say: a read that failed, or a computer
// older than the route. files has it name the record on disk, for a model
// that can open it.
func ux34ReadSession(ctx context.Context, cb *herdr.ChatBackend, pane string, files bool) string {
	q := url.Values{"pane": {pane}}
	if files {
		q.Set("files", "1")
	}
	r, err := cb.Get(ctx, "/api/herdr/chat/context?"+q.Encode())
	if err != nil || !r.OK {
		return ""
	}
	j, _ := r.JSON.(map[string]any)
	if j == nil || j["error"] != nil {
		return ""
	}
	text, _ := j["text"].(string)
	return strings.TrimSpace(text)
}

// ux34Unread is what a question carries when the session could not be read:
// how it last stood, or that it cannot be seen.
func ux34Unread(ref *ux34Agent, last string) string {
	if last != "" {
		return "(The session could not be read just now. This is how it stood when it was last read.)\n\n" + last
	}
	agent := ref.Agent
	if agent == "" {
		agent = "a coding agent"
	}
	var b strings.Builder
	b.WriteString("# Side chat about a coding agent's session\n")
	b.WriteString("The user is asking about a session of " + agent)
	if ref.Title != "" {
		b.WriteString(", \"" + ref.Title + "\"")
	}
	if ref.Cwd != "" {
		b.WriteString(", in the folder " + ref.Cwd)
	}
	b.WriteString(". You are not that agent. The session's record could not be read just now: " +
		"answer from what was said in this chat, and when the question needs the session itself, say plainly that you cannot see it right now.")
	return b.String()
}

// ux34Restrict limits what a side chat's turn may do. A side question reads
// to answer and runs nothing — no shell, no edits, no MCP
// (electron/readOnlyTurn.ts gates it too) — unless its "Can run commands"
// switch is on. About a session on another computer it has no tools at all.
func (a *App) ux34Restrict(key string, payload map[string]any) {
	sd := ux34Of(key)
	switch {
	case sd == nil:
	case ux34Away(a.ux34RefOf(key)):
		payload["noTools"] = true
		payload["tools"] = []string{}
		payload["enabledMCPServerIds"] = []string{}
	case !a.ux34CanRun(key):
		payload["readOnly"] = true
		payload["tools"] = []string{"Read", "Grep", "Glob"}
		payload["enabledMCPServerIds"] = []string{}
	}
}

func ux34Away(ref *ux34Agent) bool { return ref != nil && ref.Away }

// ---- opening ----

// ux34OpenAgentSide opens a saved side chat (from the search, say) beside its
// session, when that is open in a pane; false when it is not, and the side
// chat opens as a page of its own.
func (a *App) ux34OpenAgentSide(sideID string, side *ux34Side) bool {
	ref := a.ux34RefOf(sideID)
	if a.rcRemote() && !a.rc.dock { // found in another computer's chat: it opens in the dock
		if h := a.rc.parent.ux34S().homes[a.rc.host]; h == nil || !h.yes {
			return false
		}
		d := a.ux34Dock(a.rc.host)
		return d != nil && d.ux34OpenAgentSide(sideID, side)
	}
	_, pane, ok := a.ux34AgentPane(ref)
	if !ok {
		return false
	}
	st := a.ux34S()
	st.opening, st.openingAt = sideID, time.Now()
	h, host := a.artHost(), ref.Host
	if h != a {
		host = a.rc.host
	}
	if sel := h.hdcSelection(); !h.artHdMode() || sel == nil || sel.HostID != host || sel.Pane.ID != pane {
		h.hdsOpenPane(host, pane)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	return true
}

// ux34OpeningFrame puts the side chat being opened on screen once its
// session's page is there.
func (a *App) ux34OpeningFrame() {
	st := a.ux34S()
	id := st.opening
	if id == "" {
		return
	}
	side := ux34Of(id)
	if side == nil || time.Since(st.openingAt) > ux34OpenFor {
		st.opening = ""
		return
	}
	if !a.artHdMode() || a.ux34Parent() != side.Parent {
		return
	}
	st.opening = ""
	a.artOpen(artTabSideChat)
	a.ux34SetActiveSide(side.Parent, id)
	a.ux34ShowOlder(side.Parent, false)
	a.ux34NoteShown(side.Parent)
	if d, parent, _ := a.ux34HomeOf(side.Parent); d != a {
		d.ux34ShowOlder(parent, true) // one from before its computer kept them
	}
	a.rsRead(id)
	a.ux34Ask(id, "")
}

// ux34AgentTurn reads `/side question` sent in an agent's composer: it opens
// a side chat with it, its quotes along, and the agent hears nothing. Only
// /side: /btw is Claude Code's own. False when this is not one, or the pane
// has no session to ask about.
func (a *App) ux34AgentTurn(ps *hdcPaneSt, d *hdcDraft) bool {
	q, ok := ux34SideCommand(d.text)
	if !ok || !strings.EqualFold(strings.Fields(d.text)[0], "/side") {
		return false
	}
	parent := a.ux34ParentOf(ps.sel)
	if parent == "" {
		return false
	}
	hdcHistory.Add(ps.key, d.text)
	cites := d.cites
	d.text, d.cites, d.caret, d.interrupt = "", nil, 0, false
	artPrefDel(hdcDraftKey(ps.key))
	ask := func(a *App, parent string) { a.ux34AskCited(parent, q, cites) }
	if !a.ux34Routed(parent, ask) {
		ask(a, parent)
	}
	return true
}

// ux34AskCited opens parent's side chat with q, asked with what cites quote.
func (a *App) ux34AskCited(parent, q string, cites []*hdcCite) {
	if len(cites) == 0 {
		a.ux34Open(parent, q)
		return
	}
	a.ux34Open(parent, "")
	if q != "" || !a.ux34Untouched(a.ux34ActiveKey(parent)) {
		a.ux34SetActiveSide(parent, "")
	}
	key := a.ux34ActiveKey(parent)
	for _, cs := range cites {
		if rt := ux34FallbackCite(nil, parent, cs.ct.Text); rt != nil {
			rt.cite.Note = cs.ct.Note
			a.n3aAddCite(key, rt)
		}
	}
	a.ux34Ask(key, "")
	if q != "" {
		a.ux34SubmitBlank(parent, key, q)
	}
}

// ---- bringing back ----

// ux34BringBackAgent quotes the side chat in its agent's composer.
func (a *App) ux34BringBackAgent(sideID string, side *ux34Side) {
	ref := a.ux34RefOf(sideID)
	_, pane, ok := a.ux34AgentPane(ref)
	text, _, lastID := ux34Transcript(a.ux34Added(sideID))
	if !ok || text == "" {
		return
	}
	if t, cut := clipChars(text, ux34BackMax); cut {
		text = t + "…"
	}
	h, host := a.artHost(), ref.Host
	if h != a {
		host = a.rc.host
	}
	h.hdcSt().draft(host + ":" + pane).addCite(&hdcCite{ct: msgCite{
		MessageID: lastID, ThreadID: side.Parent, Role: "assistant",
		Text: "From a side chat about this session:\n\n" + text,
	}})
	a.ux34Brought(side.Parent, sideID)
	a.showSuccess(i18n.T("chat.sideChat.broughtBack", "Side chat brought back"),
		i18n.T("chat.sideChat.broughtBackAgent", "{{agent}} gets it with your next message.", "agent", ref.Agent))
}

// ux34CanBringBack: a session no longer open in any pane has no composer.
func (a *App) ux34CanBringBack(sideID string) bool {
	sd := ux34Of(sideID)
	if sd == nil || sd.Agent == nil {
		return sd != nil
	}
	_, _, ok := a.ux34AgentPane(a.ux34RefOf(sideID))
	return ok
}

// ux34Brought closes a side chat brought back, and the dock after the last.
func (a *App) ux34Brought(parentID, sideID string) {
	a.cvSplitClose(sideID)
	a.ux34CloseTab(parentID, sideID)
	if slices.ContainsFunc(a.ux34OpenTabs(parentID), func(k string) bool { return !a.ux34Untouched(k) }) ||
		len(a.ux34OlderTabs(parentID)) > 0 {
		return
	}
	if ds := a.artS(); ds.open && ds.tab == artTabSideChat && a.ux34Parent() == parentID {
		a.artSetOpen(false) // the last one: back to the main chat
	}
}

// ux34SessionMoved carries a session's side chats over to the session Alma
// cut out of it (a rewind reopens the agent on a new one).
func (a *App) ux34SessionMoved(host, from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	if d := a.rc.docks[host]; d != nil {
		d.ux34SessionMoved(herdr.LocalHostID, from, to)
	}
	old, next := (&ux34Agent{Host: host, Session: from}).parent(), (&ux34Agent{Host: host, Session: to}).parent()
	tabs, active := a.ux34OpenTabs(old), a.ux34ActiveKey(old)
	st := a.ux34S()
	var kept []string
	for _, k := range tabs {
		if !ux34IsDraftKey(k) { // a blank one is where it was typed
			kept = append(kept, k)
		}
	}
	moved := false
	for id, sd := range ux34Load() {
		if sd == nil || sd.Parent != old {
			continue
		}
		moved = true
		defer a.ux34Put(id) // once it says the session it is with now
		sd.Parent = next
		if sd.Agent != nil {
			ref := *sd.Agent
			ref.Session = to
			sd.Agent = &ref
		}
	}
	if !moved {
		return
	}
	delete(st.tabs, old)
	delete(st.active, old)
	st.tabs[next] = append(slices.Clone(st.tabs[next]), kept...)
	if slices.Contains(kept, active) {
		if st.active == nil {
			st.active = map[string]string{}
		}
		st.active[next] = active
	}
	a.ux34SaveTabs(next)
}
