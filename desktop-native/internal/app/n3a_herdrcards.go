package app

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// 43f548c6 herdr chat cards: lib/herdr/taskCards.ts (which chats a turn
// handed coding work to) and components/herdr/HerdrChatCards.tsx.

// n3aHerdrChat is HerdrChatMade.
type n3aHerdrChat struct {
	paneID, agent, workspace string
	reused                   bool
	// shown: only shown (`alma herdr card`, a chat that may be busy), nothing sent.
	shown bool
	// computer is the remembered computer the chat was opened on
	// (`alma herdr --computer`): its host id, "" for the turn's own.
	computer string
	// workspaceID: the chat's workspace by id, when it comes from a
	// report's metadata (n3aNoticeChat) rather than a printed line, which
	// names the workspace by label.
	workspaceID string
}

// n3aHerdrLine is the fixed line `alma herdr new|send` prints, and
// `alma herdr card` with no verb (`Herdr chat: …`) for a chat it only shows.
// `alma herdr --computer` adds ` on "<name>" (<host id>)`; `card` a ` — <tab>`.
var n3aHerdrLine = lazyre.New(`Herdr chat(?: (started|continued))?: (\S+) \[([a-z]+)\] in "([^"\n]*)"(?: on "[^"\n]*" \(([a-f0-9]{16})\))?`)

// n3aTextOf is textOf: strings, arrays and object values, line-joined.
// Object keys go in sorted order (Go maps have none).
func n3aTextOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, it := range x {
			parts[i] = n3aTextOf(it)
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = n3aTextOf(x[k])
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// n3aHerdrChats is herdrChatsInMessage: every chat the turn's tool calls
// handed work to, in order, each once.
func n3aHerdrChats(m *api.Message) []n3aHerdrChat {
	var out []n3aHerdrChat
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if !(strings.HasPrefix(pt.Type, "tool-") || pt.Type == "dynamic-tool") || len(pt.Output) == 0 || !ltHasHerdrLine(pt.Output) {
			continue
		}
		var v any
		if json.Unmarshal(pt.Output, &v) != nil {
			continue
		}
		for _, mt := range n3aHerdrLine.FindAllStringSubmatch(y1ANSI.ReplaceAllString(n3aTextOf(v), ""), -1) {
			dup := false
			for _, o := range out {
				dup = dup || (o.paneID == mt[2] && o.computer == mt[5])
			}
			if !dup {
				out = append(out, n3aHerdrChat{paneID: mt[2], agent: mt[3], workspace: mt[4], reused: mt[1] != "started", shown: mt[1] == "", computer: mt[5]})
			}
		}
	}
	return out
}

// n3aChatsMemo is what n3aHerdrChats read last. Every frame asks it of
// every reply on screen, and a long one holds megabytes of output (#814):
// they are read again when a step's output changes.
type n3aChatsMemo struct {
	sig   uint64
	chats []n3aHerdrChat
}

var n3aChatsKept = struct {
	sync.Mutex
	m map[string]n3aChatsMemo
}{m: map[string]n3aChatsMemo{}}

func n3aChatsOf(m *api.Message) []n3aHerdrChat {
	sig := srcPartsSig(m)
	n3aChatsKept.Lock()
	defer n3aChatsKept.Unlock()
	k, ok := n3aChatsKept.m[m.ID]
	if !ok || k.sig != sig || m.ID == "" {
		chats := n3aHerdrChats(m)
		k = n3aChatsMemo{sig: sig, chats: chats[:len(chats):len(chats)]}
		if len(n3aChatsKept.m) > 2000 {
			clear(n3aChatsKept.m)
		}
		n3aChatsKept.m[m.ID] = k
	}
	return k.chats
}

// n3aNoticeChat is the herdr chat a personal-agent report is about: the
// follow-up on a chat Alma follows posts its report into the main
// conversation as text, with no tool call of its own there, so no card line
// to read; its metadata names the chat (herdrPaneId). Every report about a
// chat carries that chat's card, as every reply that mentions one does
// (the herdr skill's rule); the phone's session chip opens the same chat.
func n3aNoticeChat(m *api.Message) (n3aHerdrChat, bool) {
	var meta api.D6NoticeMeta
	if !m.Metadata.Get("personal", &meta) || meta.HerdrPaneID == "" || meta.Type == "approval" {
		return n3aHerdrChat{}, false
	}
	return n3aHerdrChat{paneID: meta.HerdrPaneID, workspaceID: meta.HerdrWorkspaceID, reused: true, shown: true}, true
}

// n3aMessageChats: the chats the turn's tool calls printed, then the one a
// report is about, each once.
func n3aMessageChats(m *api.Message, chats []n3aHerdrChat) []n3aHerdrChat {
	if nc, ok := n3aNoticeChat(m); ok {
		for _, ch := range chats {
			if ch.paneID == nc.paneID && ch.computer == "" {
				return chats
			}
		}
		chats = append(chats, nc)
	}
	return chats
}

// n3aHerdrCards shows, at the end of a reply, the chats it handed work to or
// points at: a row each (reply_rows.go).
func (a *App) n3aHerdrCards(c *ui.Context, p *theme.Palette, m *api.Message) {
	if m.Role() != "assistant" {
		return
	}
	chats := n3aMessageChats(m, n3aChatsOf(m))
	if len(chats) == 0 {
		return
	}
	replyRows(c.Key("n3a-herdr-cards"), p, len(chats), func(i int) {
		ch := chats[i]
		host, st := a.n3aCardHost(ch)
		a.n3aHerdrCard(c.Key(ch.computer+"/"+ch.paneID), p, ch, host, st)
	})
}

// n3aCardHost is the computer whose herdr holds the card's chat, and its
// state. The chat lives on the herdr of whichever Alma ran the turn: the
// computer this chat is on (a remote chat's, when the Alma side shows
// another computer) comes first, then the computer picked on the Herdr
// side, then this one, then the other computers already connected. A pane
// id (w2:p31) repeats across computers, so its workspace's name has to
// match too. Nothing known yet: the computer this chat is on.
//
// The herdr registry is this computer's App's: a remote chat has none of
// its own (rc_host.go), which is why a card in a remote chat used to open
// This computer.
func (a *App) n3aCardHost(ch n3aHerdrChat) (string, *herdr.State) {
	if z6CardState != nil { // z6: a test's live herdr
		return herdr.LocalHostID, z6CardState()
	}
	home := a.rcHostID()
	r := a.rcRoot()
	reg := r.hds.reg
	if reg == nil || !reg.State().Ready {
		if ch.computer != "" {
			return ch.computer, nil
		}
		return home, nil
	}
	hs := reg.State()
	order := n3aCardHostOrder(home, hs, func(id string) bool { return reg.Running(id) != nil })
	if ch.computer != "" { // opened there with --computer: that computer, whether or not it is dialled yet
		order = append([]string{ch.computer}, order...)
	}
	var homeSt *herdr.State
	if ch.computer != "" {
		home = ch.computer // nothing holds it yet (its snapshot is still loading): still that computer
	}
	for _, id := range order {
		store, _ := r.hdsWatch(id)
		st := store.State()
		if id == home {
			homeSt = &st
		}
		if n3aHoldsChat(st.Snapshot, ch) {
			return id, &st
		}
	}
	return home, homeSt
}

// n3aCardHostOrder is the order n3aCardHost looks in: home (the computer
// the chat is on), the Herdr side's pick, this computer, then the other
// remembered computers already running, each once.
func n3aCardHostOrder(home string, hs herdr.HostsState, running func(string) bool) []string {
	order := make([]string, 0, len(hs.Hosts)+2)
	add := func(id string) {
		if id == "" {
			return
		}
		for _, o := range order {
			if o == id {
				return
			}
		}
		order = append(order, id)
	}
	add(home)
	add(hs.Selected)
	add(herdr.LocalHostID)
	for _, h := range hs.Hosts {
		if h.Remote && running(h.ID) {
			add(h.ID)
		}
	}
	return order
}

// n3aHoldsChat: snap has the chat's pane, in a workspace of its name.
func n3aHoldsChat(snap herdr.Snapshot, ch n3aHerdrChat) bool {
	for _, pn := range snap.Panes {
		if pn.ID != ch.paneID {
			continue
		}
		if ch.workspaceID != "" {
			return pn.WorkspaceID == ch.workspaceID || n3aWorkspaceOf(snap, pn.WorkspaceID).Has(ch.workspaceID)
		}
		if ws := n3aWorkspaceOf(snap, pn.WorkspaceID); ws.ID != "" {
			return ch.workspace == "" || ws.Label == ch.workspace
		}
		return true
	}
	return false
}

// n3aWorkspaceOf is the workspace a pane's tab shows under (zero when none).
func n3aWorkspaceOf(snap herdr.Snapshot, id string) herdr.Workspace {
	for _, ws := range snap.Workspaces {
		if ws.Has(id) {
			return ws
		}
	}
	return herdr.Workspace{}
}

// n3aChatGone: the computer's herdr is up and its live snapshot doesn't
// list the chat's pane, so the card says the chat is closed and opens
// nothing. A herdr with no panes at all counts too: `alma herdr close`
// shuts the workspace it opened along with its last chat, and when that
// was the only one the card stayed "New herdr chat" and opened an empty
// Agents side (Discord: Lifesign).
func n3aChatGone(st *herdr.State, pane *herdr.Pane) bool {
	return st != nil && st.Live && st.HerdrOnline && pane == nil
}

// n3aHerdrCard is one chat's row: the agent's mark, the chat's name, its
// workspace, and how it stands now.
func (a *App) n3aHerdrCard(c *ui.Context, p *theme.Palette, ch n3aHerdrChat, host string, st *herdr.State) {
	var pane *herdr.Pane
	if st != nil {
		for i := range st.Snapshot.Panes {
			if st.Snapshot.Panes[i].ID == ch.paneID {
				pane = &st.Snapshot.Panes[i]
			}
		}
	}
	gone := n3aChatGone(st, pane)
	status := herdr.AgentStatus("unknown")
	agent := ch.agent
	if pane != nil {
		if pane.AgentStatus != "" {
			status = pane.AgentStatus
		}
		if pane.Agent != "" {
			agent = pane.Agent
		}
	}
	if ch.workspace == "" && pane != nil && st != nil { // a report's chat: named by id, labelled from herdr
		ch.workspace = n3aWorkspaceOf(st.Snapshot, pane.WorkspaceID).Label
	}
	title := n3aHerdrTitle(st, pane, ch.agent, status, gone)
	word := n3aHerdrWord(pane, status, gone)
	about := ch.workspace
	if word != "" && about != "" {
		about += ", "
	}
	label := title
	if !gone {
		label = i18n.T("chat.herdrChat.open", "Open {{title}}", "title", title)
	}
	it := replyItem{
		mark:   func() { hdsAgentMarkSized(c, p, agent, replyMark, false) },
		title:  title,
		tip:    func(t ui.Element) { szTitleTip(c, p, t, title) },
		place:  ch.workspace,
		label:  label,
		about:  about + word,
		closed: gone,
	}
	if word != "" {
		it.state = func() { n3aHerdrState(c, p, status, word, gone) }
	}
	if replyRowView(c, p, it) {
		a.hdsOpenPane(host, ch.paneID)
	}
}

// n3aHerdrWord is how the chat stands: what its agent is doing, or when a
// quiet one last did something. "" when herdr doesn't say.
func n3aHerdrWord(pane *herdr.Pane, status herdr.AgentStatus, gone bool) string {
	switch {
	case gone:
		return i18n.T("chat.herdrChat.status.closed", "Closed")
	case pane == nil || status == "unknown":
		return ""
	case status == herdr.StatusIdle && pane.LastActive > 0:
		return hdsRowTime(pane.LastActive, time.Now())
	}
	return i18n.T("chat.herdrChat.status."+string(status), string(status))
}

// n3aHerdrState draws that word with the sidebar's marks and colours.
func n3aHerdrState(c *ui.Context, p *theme.Palette, status herdr.AgentStatus, word string, gone bool) {
	fg := p.MutedForeground
	if !gone {
		switch status {
		case herdr.StatusWorking:
			hdsWorking(c, p.Foreground.Alpha(.7), 12)
		case herdr.StatusBlocked:
			ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(hdsOrange500)
			fg = p.Foreground.Alpha(.86)
		case herdr.StatusDone:
			ui.Icon(c, luCheck).Size(12, 12).Shrink(0).TextColor(hdsEmerald500)
		}
	}
	replyWord(c, word, fg)
}

// n3aHerdrTitle is the card's headline: the name the chat's tab was given
// (`alma herdr new --title`, as `alma herdr chats` shows it), else the
// pane's, else the pane's latest turn once named, else its title, else which
// agent it is (herdr.HeadlineTitle). A turn named after a paste placeholder
// (`<pasted content id="bb30"`) is no name at all. "… is on it" only while
// it is (or before herdr has shown the pane): a pane with no title of its
// own (claude through a .ps1 shim on Windows) otherwise read "Claude Code is
// on it" long after it had finished.
func n3aHerdrTitle(st *herdr.State, pane *herdr.Pane, agent string, status herdr.AgentStatus, gone bool) string {
	if pane != nil {
		var snap herdr.Snapshot
		if st != nil {
			snap = st.Snapshot
		}
		if t := herdr.HeadlineTitle(snap, *pane); t != "" {
			return t
		}
	}
	who := agent
	switch who {
	case "claude":
		who = "Claude Code"
	case "codex":
		who = "Codex"
	case "agy":
		who = "Antigravity"
	}
	if status == herdr.StatusWorking || (pane == nil && !gone) {
		return i18n.T("chat.herdrChat.onIt", "{{agent}} is on it", "agent", who)
	}
	return who
}
