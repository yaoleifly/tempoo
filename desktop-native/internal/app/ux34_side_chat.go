package app

// Side chat (旁聊, Codex-style right-dock tool): a quick conversation beside
// the main thread, carrying its context without interrupting or cluttering it.
//
//   - A dedicated "Side chat" tab in the right dock (artTabSideChat) opens
//     blank by default ("Ask follow-up questions here without interrupting the
//     main chat"), with no backend thread created until the first question is
//     sent;
//   - Selecting text in the main thread and picking "Ask in side chat"
//     (messages_chrome_select.go) opens the dock's Side chat tab and attaches
//     the selection as a compact quote chip above the composer ("1 selected
//     snippet ×" with a hover preview popover and click-to-expand cards),
//     never pasting raw "> " Markdown into the textarea. Selecting more text
//     stacks additional snippets cleanly;
//   - On the first submit, Alma lazily branches from the main thread's latest
//     message (or creates a thread if the main thread has no messages yet),
//     transfers the pending quote chips / model / effort / fast choices, and
//     shows only the side chat's own turns (messages after Base) in the dock;
//   - Several stay open at once, as tabs (ux34_side_tabs.go);
//   - A coding agent's session has them too (ux34_side_agent.go);
//   - "Bring back" hands the side chat's Q&A back to the main thread's
//     composer as a snippet reference;
//   - `/side`, `/btw`, Command Palette, and ⌘⌥S all open/toggle this dock tab;
//   - A side chat does not start another.

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artTabSideChat is the Side chat tab in the right dock.
const artTabSideChat = "side-chat"

// ux34DraftPrefix tags a virtual composer key for a blank side chat whose
// backend thread has not been created yet.
const ux34DraftPrefix = "__ux34_side__:"

// ux34Side is a side chat: its main thread and how many messages it was
// copied with.
type ux34Side struct {
	Parent string `json:"parent"`
	Base   int    `json:"base"`
	// Run lets this side chat run commands and change files; off, a side
	// question only reads (Discord: xiaoyumuxi).
	Run bool `json:"run,omitempty"`
	// Title is its first question, what its tab says (ux34TabName).
	Title string `json:"title,omitempty"`
	// Shown is its place among the open tabs, from 1; 0 is a closed one.
	Shown int `json:"shown,omitempty"`
	// At is when it was last looked at, in ms.
	At int64 `json:"at,omitempty"`
	// Agent is the coding agent's session it is about, nil for a thread's.
	Agent *ux34Agent `json:"agent,omitempty"`
	// Shared: the server has Parent, Base and Run as they are here, for the
	// phones to read (ux34_side_sync.go).
	Shared bool `json:"shared,omitempty"`
}

// ux34DockState hangs off artState so every App instance (and test) has
// isolated dock side-chat state.
type ux34DockState struct {
	// tabs is a main thread's open side chats in order, thread IDs and
	// draft keys; active is the one on screen (ux34_side_tabs.go).
	tabs   map[string][]string
	active map[string]string
	// reveal is a tab to scroll into the strip's view.
	reveal      string
	historyOpen bool
	historyPres presence
	// removed keeps the records of deleted side chats for Undo.
	removed map[string]*ux34Side
	// models holds an explicit model override chosen in a blank side chat
	// before the backend thread exists, keyed by draft key.
	models map[string]string
	// run is the "Can run commands" switch of a blank side chat, keyed by
	// draft key, carried onto its ux34Side when the thread is made.
	run map[string]bool
	// panes holds the per-key swapped chat view state for dock rendering.
	panes map[string]*cvSplitPane
	// lists gives the dock Side chat its own ListState per side-chat thread so
	// it never collides with ts.list if the thread is also open in a split pane.
	lists map[string]*ui.ListState
	// building is true while ux34DockTab is rendering the side chat inside the
	// dock so chat()/composer() apply dock-specific presentation.
	building bool
	// citeExpanded toggles the inline expanded quote cards for a composer key.
	citeExpanded map[string]bool

	// ux34_side_agent.go: the sessions seen, by parent key and by pane; each
	// side chat's sends in line and the session as last read, by parent; and
	// a side chat waiting for its session's page.
	agents    map[string]*ux34Agent
	last      map[string]*ux34Agent
	line      map[string]*ux34Ticket
	read      map[string]string
	opening   string
	openingAt time.Time

	sync ux34Sync // ux34_side_sync.go

	// ux34_side_home.go: what is known of the other computers' own side
	// chats, and the parents whose side chat here was on screen; in a dock
	// App, the parents whose typed questions were taken over, and those
	// showing a side chat from before.
	homes   map[string]*ux34Home
	shown   map[string]bool
	settled map[string]bool
	old     map[string]bool
}

const ux34Key = "alma:side-chats"

var (
	ux34Sides  map[string]*ux34Side
	ux34Prompt = map[string]string{}                          // a /side question waiting for its thread to load
	ux34Quote  = map[string]string{}                          // legacy pending quote text (kept for tests/cleanup)
	ux34Busy   = map[string]bool{}                            // a draft key whose side chat is being made, or a side chat being brought back
	ux34SideRE = lazyre.New(`(?i)^\s*/(?:side|btw)(?:\s+|$)`) // /btw as in Claude Code (Discord: xiaoyumuxi)
)

var (
	piMessagesSquare    = lucide(`<path d="M14 9a2 2 0 0 1-2 2H6l-4 4V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2z"></path><path d="M18 9h2a2 2 0 0 1 2 2v11l-4-4h-6a2 2 0 0 1-2-2v-1"></path>`)
	piMessageCirclePlus = lucide(`<path d="M7.9 20A9 9 0 1 0 4 16.1L2 22Z"></path><path d="M8 12h8"></path><path d="M12 8v8"></path>`)
	piSidePlus          = lucide(`<path d="M5 12h14"></path><path d="M12 5v14"></path>`)
)

var ux34NavHook func(*App, string) bool

func init() {
	ux34NavHook = (*App).ux34OpenSide
	ux34DockNavHook = (*App).ux34DockNavigate
	palHooks["action:side-chat"] = func(a *App) { a.ux34Open(a.ux34Parent(), "") }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:side-chat", labelKey: "settings.keybindings.sideChat.label", label: "Side Chat",
			keywords: []string{"side", "chat", "aside", "question", "branch", "fork", "btw"}, icon: piMessagesSquare, needsThread: true})
}
func ux34Load() map[string]*ux34Side {
	if ux34Sides == nil {
		ux34Sides = map[string]*ux34Side{}
		if s, ok := cvLocalGet(ux34Key); ok {
			_ = json.Unmarshal([]byte(s), &ux34Sides)
		}
	}
	return ux34Sides
}

func ux34Save() {
	b, _ := json.Marshal(ux34Load())
	cvLocalSet(ux34Key, string(b))
}

// ux34Of is threadID's side chat record, nil for a main thread.
func ux34Of(threadID string) *ux34Side { return ux34Load()[threadID] }

func ux34DraftKey(parentID string) string { return ux34DraftPrefix + parentID }

func ux34DraftParent(key string) (string, bool) {
	if !strings.HasPrefix(key, ux34DraftPrefix) {
		return "", false
	}
	p, _, _ := strings.Cut(strings.TrimPrefix(key, ux34DraftPrefix), ux34DraftSep)
	return p, p != ""
}

func ux34IsDraftKey(key string) bool {
	_, ok := ux34DraftParent(key)
	return ok
}

// ux34SideCommand reads a `/side` or `/btw` message: whether it is one, and its
// question.
func ux34SideCommand(text string) (string, bool) {
	loc := ux34SideRE.FindStringIndex(text)
	if loc == nil {
		return "", false
	}
	return strings.TrimSpace(text[loc[1]:]), true
}

// ux34QuoteText formats sel as a Markdown blockquote (retained helper).
func ux34QuoteText(sel string) string {
	lines := strings.Split(strings.TrimSpace(sel), "\n")
	for i, l := range lines {
		lines[i] = "> " + strings.TrimRight(l, " \t\r")
	}
	return strings.Join(lines, "\n") + "\n\n"
}

// ux34DockFrame keeps the Side chat dock tab visibility aligned with the
// current thread: hidden in Quick Chat, inside a side chat itself, and in a
// herdr chat without a session.
func (a *App) ux34DockFrame() {
	a.ux34OpeningFrame()
	s := a.artS()
	parent := a.ux34Parent()
	hidden := a.qwQuickChat() || ux34Of(parent) != nil || s.hd && parent == ""
	s.sideChatHidden = hidden
	if ref := a.ux34Ref(parent); a.ux34Remote(ref) && a.featOn(featSideChat) {
		a.ux34AskHome(ref) // known by the time the tab is opened
	}
	s.featHidden = a.featHidden() // features_shown.go
	if hidden && s.tab == artTabSideChat {
		s.tab = artTabFiles
	}
}

// ux34DockBuilding reports whether the right-dock Side chat tab is currently
// building its embedded chat list / composer.
func (a *App) ux34DockBuilding() bool {
	return a.ux34S().building
}

func (a *App) ux34DockList(ts *threadState) *ui.ListState {
	s := a.artSFor(false)
	if s.side.lists == nil {
		s.side.lists = map[string]*ui.ListState{}
	}
	ls := s.side.lists[ts.id]
	if ls == nil {
		ls = &ui.ListState{
			FollowEnd:       true,
			FollowAnimation: &ui.Smooth,
			FollowFrameRate: sfStreamFPS,
			Estimate:        cvRowEstimate,
		}
		s.side.lists[ts.id] = ls
	}
	if ls.Key == nil {
		ls.Key = func(i int) any {
			return ts.rowKey(ux34SkipCount(ts, ts.msgCount()) + i)
		}
	}
	return ls
}

func (a *App) chatListState(ts *threadState) *ui.ListState {
	if a.ux34DockBuilding() {
		return a.ux34DockList(ts)
	}
	return &ts.list
}

func (a *App) ux34DraftModel(key string) string {
	if !ux34IsDraftKey(key) {
		return ""
	}
	s := a.artSFor(false)
	if s.side.models == nil {
		return ""
	}
	return s.side.models[key]
}

func (a *App) ux34SetDraftModel(key, model string) {
	if !ux34IsDraftKey(key) {
		return
	}
	s := a.artSFor(false)
	if s.side.models == nil {
		s.side.models = map[string]string{}
	}
	s.side.models[key] = model
}

// ux34IsOpenSide reports whether id is the side chat currently open in the
// right-dock Side chat tab beside the active thread, without allocating
// artState if the dock has never been opened.
func (a *App) ux34IsOpenSide(id string) bool {
	if id == "" || a.current == "" || ux34Of(id) == nil || a.artHdMode() || a.cv.page != "" {
		return false
	}
	artStatesMu.Lock()
	s := artStates[a]
	artStatesMu.Unlock()
	if s == nil || !s.open || s.sideChatHidden || s.tab != artTabSideChat {
		return false
	}
	return a.ux34ActiveSide(a.current) == id
}

// ux34NewBlank opens a fresh blank side chat beside parentID's others.
func (a *App) ux34NewBlank(parentID string) {
	if parentID == "" {
		return
	}
	a.ux34SetActiveSide(parentID, "")
	k := a.ux34ActiveKey(parentID)
	a.cmp.refFocus = &k
	a.n3aS().focus[k] = true
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ux34SkipCount is how many leading messages in ts.data.Messages belong to
// the parent thread's copied history and must stay hidden from the side chat UI.
func ux34SkipCount(ts *threadState, total int) int {
	if ts == nil {
		return 0
	}
	side := ux34Of(ts.id)
	if side == nil || side.Base <= 0 {
		return 0
	}
	skip := side.Base - ts.lt.earlier
	if skip <= 0 {
		return 0
	}
	if skip > total {
		return total
	}
	return skip
}

// ux34OpenSide opens a saved side chat in the right-dock Side chat tab
// beside its parent thread rather than replacing the main conversation pane
// (Discord: 南京最清纯). Returns false if sideID is not a known side chat or
// its parent thread no longer exists.
func (a *App) ux34OpenSide(sideID string) bool {
	side := ux34Of(sideID)
	if side == nil || side.Parent == "" || side.Parent == sideID {
		return false
	}
	if side.Agent != nil {
		return a.ux34OpenAgentSide(sideID, side)
	}
	if a.threadByID(side.Parent) == nil {
		return false
	}
	s := a.artSFor(false)
	s.keepTab = true
	if a.current != side.Parent || a.cv.page != "" {
		a.navigate(side.Parent)
	}
	a.artThreadSwitch()
	a.ux34SetActiveSide(side.Parent, sideID)
	a.ux34DockFrame()
	s.keepTab = true
	a.artOpen(artTabSideChat)
	a.rsRead(sideID)
	ux36Held = ""
	a.ux34Ask(sideID, "")
	return true
}

// ux34OnRemoveThread drops a removed side chat, its tab with it. The record
// is kept for the delete's Undo (ux34Undelete).
func (a *App) ux34OnRemoveThread(id string) {
	side := ux34Of(id)
	if side == nil {
		return
	}
	a.ux34CloseTab(side.Parent, id)
	delete(ux34Load(), id)
	ux34Save()
	st := a.ux34S()
	if st.removed == nil {
		st.removed = map[string]*ux34Side{}
	}
	st.removed[id] = side
	delete(st.panes, id)
	delete(st.lists, id)
}

// ux34Undelete makes a thread brought back by Undo a side chat again: without
// its record it was a copy of the main conversation.
func (a *App) ux34Undelete(id string) {
	st := a.ux34S()
	side := st.removed[id]
	if side == nil || ux34Of(id) != nil {
		return
	}
	delete(st.removed, id)
	ux34Load()[id] = side
	ux34Save()
}

// ux34Delete deletes a side chat from the list of closed ones.
func (a *App) ux34Delete(id string) {
	name := a.ux34TabName(id)
	a.deleteThread(id)
	if n := len(a.ux7.groups); n > 0 {
		if g := a.ux7.groups[n-1]; len(g.ids) == 1 && g.ids[0] == id {
			g.toast.desc = name
		}
	}
}

// ux34Toggle is the ⌘⌥S shortcut: closes the dock when already on Side chat,
// otherwise opens it.
func (a *App) ux34Toggle(parentID string) {
	if parentID == "" {
		return
	}
	if ux34Of(parentID) != nil {
		a.showToast(i18n.T("chat.sideChat.noNesting", "Side chats cannot start side chats."))
		return
	}
	s := a.artS()
	if s.open && s.tab == artTabSideChat {
		a.artSetOpen(false)
		return
	}
	a.ux34Open(parentID, "")
}

// ux34Open opens parentID's Side chat tab in the right dock, on the side chat
// last looked at; prompt, when there is one, is asked at once in a new one.
func (a *App) ux34Open(parentID, prompt string) {
	if parentID == "" {
		return
	}
	if ux34Of(parentID) != nil {
		a.showToast(i18n.T("chat.sideChat.noNesting", "Side chats cannot start side chats."))
		return
	}
	if a.ux34Routed(parentID, func(o *App, p string) { o.ux34Open(p, prompt) }) {
		return
	}
	s := a.artS()
	s.keepTab = !s.hd // artHdBind keeps it by itself
	a.artOpen(artTabSideChat)
	if strings.TrimSpace(prompt) == "" {
		if o, _, key := a.ux34OnScreen(parentID); o != a {
			o.ux34Ask(key, "")
			return
		}
	}
	a.ux34ShowOlder(parentID, false)
	key := a.ux34ActiveKey(parentID)
	prompt = strings.TrimSpace(prompt)
	if prompt != "" && (!ux34IsDraftKey(key) || ux34Busy[key] || strings.TrimSpace(a.draft[key]) != "") {
		// A question is a side chat of its own; what is open stays as it is.
		a.ux34SetActiveSide(parentID, "")
		key = a.ux34ActiveKey(parentID)
	}
	a.ux34Ask(key, "")
	if prompt != "" && !a.ux34SubmitBlank(parentID, key, prompt) && strings.TrimSpace(a.draft[key]) == "" {
		a.uxDraftTake(key, prompt) // not connected, or no model yet: it is not lost
	}
}

// ux34AskSelection opens parentID's dock Side chat tab and attaches sel as a
// selected-text quote chip above the side chat composer (never pasted verbatim
// into the textarea).
func (a *App) ux34AskSelection(parentID, sel string) {
	a.ux34AskSelectionCite(a.states[parentID], parentID, "", sel, nil)
}

// ux34AskSelectionCite is the selection pill's "Ask in side chat": attaches
// the selected passage (with message ID & surrounding context when available)
// as a stackable quote chip on the right-dock Side chat composer.
func (a *App) ux34AskSelectionCite(ts *threadState, parentID, msgID, sel string, parts []ui.SelectedText) {
	sel = strings.TrimSpace(strings.ReplaceAll(sel, "\uFFFC", ""))
	if sel == "" || parentID == "" {
		return
	}
	if ux34Of(parentID) != nil {
		a.showToast(i18n.T("chat.sideChat.noNesting", "Side chats cannot start side chats."))
		return
	}
	if a.ux34Routed(parentID, func(o *App, p string) { o.ux34AskSelectionCite(nil, p, msgID, sel, parts) }) {
		return
	}
	rt := ctBuild(ts, msgID, sel, parts)
	if rt == nil {
		rt = ux34FallbackCite(ts, parentID, sel)
	}
	if rt == nil {
		return
	}
	s := a.artS()
	s.keepTab = !s.hd // artHdBind keeps it by itself
	a.artOpen(artTabSideChat)
	a.ux34ShowOlder(parentID, false)
	targetKey := a.ux34ActiveKey(parentID)
	a.n3aAddCite(targetKey, rt)
	a.n3aS().focus[targetKey] = true
	a.ux34Ask(targetKey, "")
}

// ux34FallbackCite builds a valid quote cite when selection text came without
// a specific saved message ID (e.g. tool output or synthetic callers).
func ux34FallbackCite(ts *threadState, parentID, sel string) *n3aReplyTo {
	sel = strings.TrimSpace(strings.ReplaceAll(sel, "\uFFFC", ""))
	if sel == "" {
		return nil
	}
	msgID, role := "selection", "assistant"
	if ts != nil && ts.data != nil {
		for i := len(ts.data.Messages) - 1; i >= 0; i-- {
			m := &ts.data.Messages[i]
			if m.ID != "" && !strings.HasPrefix(m.ID, "optimistic-") {
				msgID = m.ID
				if r := m.Role(); r == "user" || r == "assistant" {
					role = r
				}
				break
			}
		}
	}
	clipped := sel
	if r := []rune(clipped); len(r) > ctTextMax {
		clipped = string(r[:ctTextMax-1]) + "…"
	}
	ct := &msgCite{MessageID: msgID, ThreadID: parentID, Role: role, Text: clipped}
	return &n3aReplyTo{
		MessageID: msgID,
		ThreadID:  parentID,
		Role:      role,
		Excerpt:   n3aReplyExcerpt(clipped),
		cite:      ct,
		cites:     []*msgCite{ct},
	}
}

// cvSplitPaneOpen reports whether threadID shows as a split pane.
func (a *App) cvSplitPaneOpen(threadID string) bool {
	a.cvSplitLoad()
	return cvSplitTreeOf(a.cvs.trees, threadID) != nil
}

// ux34Ask focuses the side chat's composer and, with a question, sends it
// once the pane has loaded the thread (ux34Pane).
func (a *App) ux34Ask(sideID, prompt string) {
	if prompt != "" {
		ux34Prompt[sideID] = prompt
	}
	k := sideID
	a.cmp.refFocus = &k
	a.n3aS().focus[sideID] = true
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ux34Pane runs in a side chat's pane while it is the thread being built:
// the waiting question goes as soon as the copied history is there.
func (a *App) ux34Pane(ts *threadState) {
	q, ok := ux34Prompt[ts.id]
	if !ok || ts.data == nil || a.generating[ts.id] {
		return
	}
	delete(ux34Prompt, ts.id)
	a.cmpSubmit(ts.id, q)
}

// ux34SubmitBlank handles the first submit from a blank right-dock side chat:
// lazily creates the side-chat thread (branching from parentID's latest real
// message so it carries the full main-thread context, or creating a fresh
// thread if parentID has no messages yet), migrates draft choices and pending
// quote chips onto the new thread, and sends the turn.
func (a *App) ux34SubmitBlank(parentID, draftKey, text string) bool {
	if parentID == "" || ux34Busy[draftKey] {
		return false
	}
	a.cmpInit()
	if a.attFailedBlocks(draftKey) {
		return false
	}
	if a.ux24Uploading(draftKey) && strings.TrimSpace(strings.ToLower(text)) != "/compact" {
		a.ux24Hold(draftKey, text)
		return true
	}
	if a.client == nil || a.socket == nil {
		a.showToast(i18n.T("chat.notConnectedYet", "Not connected to the Alma server yet"))
		return false
	}
	if _, ok := ux34SideCommand(text); ok {
		a.showToast(i18n.T("chat.sideChat.noNesting", "Side chats cannot start side chats."))
		return true
	}
	if strings.TrimSpace(strings.ToLower(text)) == "/compact" {
		a.showError(i18n.T("chat.compact.error", "Failed to compact conversation"))
		return true
	}
	atts := a.cmpTakeReadyAtts(draftKey, false)
	model := a.pickModelFor(draftKey)
	if (strings.TrimSpace(text) == "" && len(atts) == 0) || model == "" {
		return false
	}
	question := ux34NameOf(text) // before a reference turns into its link
	text = a.cmpRefMaterialize(draftKey, text)
	a.cmpRefSent(draftKey)
	atts = a.cmpTakeReadyAtts(draftKey, true)
	text = a.asInject(text, atts)

	s := a.artSFor(false)
	n3 := a.n3aS()
	pendingReply := n3.pending[draftKey]
	delete(n3.pending, draftKey)
	if s.side.citeExpanded != nil {
		delete(s.side.citeExpanded, draftKey)
	}
	a.draft[draftKey] = ""

	// Inherit effort/fast/tools/skills/mcp chosen on the draft key or from
	// what it is beside.
	base, _ := ux34DraftBase(draftKey)
	effort, hasEffort := a.cmp.effort[draftKey]
	if !hasEffort {
		if pe, ok := a.cmp.effort[base]; ok {
			effort, hasEffort = pe, true
		}
	}
	var fastVal *bool
	ultra := a.cmpUltra(draftKey, a.cmpModel(model))
	if f := a.cmp.fast[draftKey]; f != nil {
		v := *f
		fastVal = &v
	} else if f := a.cmp.fast[base]; f != nil {
		v := *f
		fastVal = &v
	}
	var toolsSel, skillsSel *cmpSel
	if t := a.cmp.tools[draftKey]; t != nil {
		cp := *t
		toolsSel = &cp
	}
	if sk := a.cmp.skills[draftKey]; sk != nil {
		cp := *sk
		skillsSel = &cp
	}
	var mcpCopy []string
	if m, ok := a.cmp.mcp[draftKey]; ok {
		mcpCopy = append([]string(nil), m...)
	}

	// Find last real message in parentID to branch from.
	lastMsgID := ""
	if pts := a.states[parentID]; pts != nil && pts.data != nil {
		for i := len(pts.data.Messages) - 1; i >= 0; i-- {
			if id := pts.data.Messages[i].ID; id != "" && !strings.HasPrefix(id, "optimistic-") {
				lastMsgID = id
				break
			}
		}
	}
	parentThread := a.threadByID(parentID)
	title := ""
	if parentThread != nil {
		title = strings.TrimSpace(parentThread.Title)
	}
	ref := a.ux34Ref(parentID) // a coding agent's session, ux34_side_agent.go
	if ref != nil {
		title = strings.TrimSpace(ref.Title)
	}
	name := question
	switch {
	case name != "":
	case title != "":
		name = i18n.T("chat.sideChat.title", "Side chat · {{title}}", "title", title)
	default:
		name = i18n.T("chat.sideChat.label", "Side chat")
	}

	ux34Busy[draftKey] = true
	cl := a.client
	run := s.side.run[draftKey]
	var wsID string
	if parentThread != nil && parentThread.WorkspaceID != nil {
		wsID = *parentThread.WorkspaceID
	}

	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		var tw *api.ThreadWithMessages
		var err error
		if lastMsgID != "" {
			tw, err = cl.BranchSideChat(ctx, parentID, lastMsgID, name, run)
		} else {
			body := map[string]any{"title": name, "model": model}
			if ref != nil {
				body["sideChat"] = ref
				body["side"] = map[string]any{"run": run}
				if !ref.Away && ref.Cwd != "" {
					if ws, werr := cl.ArtWorkspaceForPath(ctx, ref.Cwd); werr == nil && ws != nil {
						wsID = ws.ID // the session's folder, for Read and its like
					}
				}
			}
			if wsID != "" {
				body["workspaceId"] = wsID
			} else if ref != nil {
				body["noProject"] = true
			}
			t, cerr := cl.CreateThread(ctx, body)
			err = cerr
			if cerr == nil && t != nil {
				tw = &api.ThreadWithMessages{Thread: *t}
			}
		}
		if err == nil && tw != nil {
			patch := map[string]any{}
			if model != "" && tw.Model != model {
				patch["model"] = model
				tw.Model = model
			}
			if hasEffort && effort != "" {
				patch["reasoningEffort"] = effort
				tw.ReasoningEffort = effort
			}
			if fastVal != nil {
				patch["fastMode"] = *fastVal
				v := *fastVal
				tw.FastMode = &v
				if ultra {
					cmpUltraPatch(patch)
				}
			}
			if len(patch) > 0 {
				if u, perr := cl.UpdateThread(ctx, tw.ID, patch); perr == nil && u != nil {
					tw.Thread = *u
				}
			}
		}
		a.update(func() {
			delete(ux34Busy, draftKey)
			if err != nil || tw == nil {
				if err != nil {
					a.pushToast(toastError, i18n.T("chat.sideChat.failed", "Couldn't open the side chat"), err.Error())
				}
				// Restore draft, attachments, and quote chips so nothing is lost.
				if strings.TrimSpace(a.draft[draftKey]) == "" {
					a.draft[draftKey] = text
				}
				if len(atts) > 0 {
					a.cmp.atts[draftKey] = append(atts, a.cmp.atts[draftKey]...)
				}
				if pendingReply != nil && a.n3aS().pending[draftKey] == nil {
					a.n3aS().pending[draftKey] = pendingReply
				}
				return
			}
			if hasEffort {
				a.cmp.effort[tw.ID] = effort
			}
			if fastVal != nil {
				v := *fastVal
				a.cmp.fast[tw.ID] = &v
				a.cmp.ultra[tw.ID] = ultra
			}
			if toolsSel != nil {
				a.cmp.tools[tw.ID] = toolsSel
			}
			if skillsSel != nil {
				a.cmp.skills[tw.ID] = skillsSel
			}
			if mcpCopy != nil {
				a.cmp.mcp[tw.ID] = mcpCopy
			}
			ts := a.state(tw.ID)
			ts.data = tw
			side := &ux34Side{Parent: parentID, Base: len(tw.Messages), Run: s.side.run[draftKey], Title: question, At: nowMs(), Agent: ref}
			side.Shared = ux34Same(side, ux34RecordOf(tw.Metadata))
			ux34Load()[tw.ID] = side
			a.mergeThreadMeta(tw.Thread)
			if !side.Shared { // an older server, or the switch flipped meanwhile
				a.ux34Put(tw.ID)
			}
			a.ux34TabBecame(parentID, draftKey, tw.ID)
			cmpHistory.Rename(draftKey, tw.ID)
			if pendingReply != nil {
				a.n3aS().pending[tw.ID] = pendingReply
				a.n3aReplyTake(tw.ID)
			}
			a.fetchThreads()
			a.cmpSend(tw.ID, "generate_response", text, atts, nil)
			// What was typed, attached or quoted meanwhile is for the next turn.
			if t := a.draft[draftKey]; strings.TrimSpace(t) != "" {
				a.draft[tw.ID] = t
			}
			if at := a.cmp.atts[draftKey]; len(at) > 0 {
				a.cmp.atts[tw.ID] = at
			}
			if rt := a.n3aS().pending[draftKey]; rt != nil {
				a.n3aS().pending[tw.ID] = rt
			}
			a.ux34DropDraft(draftKey)
			if k := tw.ID; a.ux34ActiveSide(parentID) == k {
				a.cmp.refFocus = &k
			}
		})
	}()
	return true
}

// ux34Transcript is what the side chat added after its copied history,
// as the main thread's model will read it.
func ux34Transcript(msgs []api.Message) (text, question, lastID string) {
	var b strings.Builder
	for i := range msgs {
		m := &msgs[i]
		t := strings.TrimSpace(messageText(m))
		if t == "" || recoveryInjected(m) {
			continue
		}
		who := "Assistant"
		if m.Role() == "user" {
			who = "User"
			if question == "" {
				question = t
			}
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(who + ": " + t)
		lastID = m.ID
	}
	return b.String(), question, lastID
}

// ux34Added is what sideID added after the copied history.
func (a *App) ux34Added(sideID string) []api.Message {
	ts := a.states[sideID]
	if ux34Of(sideID) == nil || ts == nil || ts.data == nil {
		return nil
	}
	skip := ux34SkipCount(ts, len(ts.data.Messages))
	if skip >= len(ts.data.Messages) {
		return nil
	}
	return ts.data.Messages[skip:]
}

// ux34BringBack puts the side chat into its main thread's composer as a
// snippet reference and closes its pane or tab.
func (a *App) ux34BringBack(sideID string) {
	s := ux34Of(sideID)
	if s == nil || ux34Busy[sideID] || a.client == nil {
		return
	}
	if s.Agent != nil {
		a.ux34BringBackAgent(sideID, s)
		return
	}
	text, q, lastID := ux34Transcript(a.ux34Added(sideID))
	if text == "" {
		return
	}
	name, _ := clipChars(strings.SplitN(q, "\n", 2)[0], 40)
	label := cmpRefLabel(i18n.T("chat.sideChat.refLabel", "Side chat: {{question}}", "question", name))
	ux34Busy[sideID] = true
	cl, ctx, parent := a.client, a.ctxOrBg(), s.Parent
	go func() {
		snip, err := cl.MsgCreateSnippet(ctx, sideID, lastID, text, label)
		a.update(func() {
			delete(ux34Busy, sideID)
			if err != nil {
				a.showError(msgErrText(err))
				return
			}
			a.ux34Brought(parent, sideID)
			a.msgInsertRef(parent, label, snip.URI)
			a.showSuccess(i18n.T("chat.sideChat.broughtBack", "Side chat brought back"),
				i18n.T("chat.sideChat.broughtBackDesc", "The main thread gets it with your next message there."))
		})
	}()
}

// ux34Close is the split pane's close for a side chat: one nobody wrote in is
// deleted, as it was only ever a view of its main thread.
func (a *App) ux34Close(sideID string) {
	a.cvSplitClose(sideID)
	if ux34Of(sideID) == nil || a.generating[sideID] || len(a.ux34Added(sideID)) > 0 || ux34Prompt[sideID] != "" {
		return
	}
	if ts := a.states[sideID]; ts == nil || ts.data == nil {
		return // never loaded: nothing says it is empty
	}
	a.removeThread(sideID)
	delete(a.ux34S().removed, sideID)
	if cl := a.client; cl != nil {
		ctx := a.ctxOrBg()
		go func() { _ = cl.DeleteThread(ctx, sideID) }()
	}
}

// ux34Header draws Bring back in a side chat's pane or dock tab.
func (a *App) ux34Header(c *ui.Context, p *theme.Palette, sideID string) {
	if len(a.ux34Added(sideID)) == 0 || !a.ux34CanBringBack(sideID) {
		return
	}
	ready := !a.generating[sideID] && !ux34Busy[sideID]
	label := i18n.T("chat.sideChat.bringBack", "Bring back")
	b := ui.ButtonBase(c.Key("ux34-bring-back")).Shrink(0).Padding(1.6, 6.5).Radius(radiusMd).Label(label)
	fg := p.MutedForeground
	if !ready {
		fg = fg.Alpha(0.5)
	} else if b.Hovered() {
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(150 * time.Millisecond)).Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
	})
	if ready && b.Clicked() {
		a.ux34BringBack(sideID)
	}
}

// ---- right-dock Side chat tab ----

func (a *App) ux34DockPane(key string) *cvSplitPane {
	st := a.ux34S()
	if st.panes == nil {
		st.panes = map[string]*cvSplitPane{}
	}
	pc := st.panes[key]
	if pc == nil {
		pc = &cvSplitPane{}
		st.panes[key] = pc
	}
	return pc
}

// ux34DockTab renders the right-dock Side chat tab: a clean blank empty state
// by default, switching to the live side-chat turns once the user sends a
// question, with a compact composer pinned to the bottom.
func (a *App) ux34DockTab(c *ui.Context, p *theme.Palette, s *artState) {
	cp := canvasPalette(p)
	parentID := a.ux34Parent()
	if parentID == "" {
		ui.Column(c.Key("ux34-dock-empty-root")).Grow(1).FillWidth().Background(cp.Background).Children(func() {
			a.ux34EmptyState(c, cp, "")
		})
		return
	}
	if ux34Of(parentID) != nil {
		ui.Column(c.Key("ux34-dock-nonest")).Grow(1).FillWidth().Background(cp.Background).
			AlignItems(ui.Center).Justify(ui.Center).Padding(24).Children(func() {
			ui.Text(c, i18n.T("chat.sideChat.noNesting", "Side chats cannot start side chats.")).
				FontSize(textSm).LineHeight(lhSm).TextColor(cp.MutedForeground).TextAlign(ui.Center)
		})
		return
	}

	owner, parentID, wait := a.ux34HomeOf(parentID) // ux34_side_home.go
	if wait != nil {
		ui.Column(c.Key("ux34-dock-asking")).Grow(1).FillWidth().Background(cp.Background).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() { msgSpin(c, 14, cp.MutedForeground) })
		return
	}
	if owner != a {
		owner.applyMarkdownTheme(p)
	}
	owner.ux34DockChats(c, cp, s, parentID)
}

// ux34DockChats draws parentID's strip and the side chat on screen, in the App
// they run in.
func (a *App) ux34DockChats(c *ui.Context, cp *theme.Palette, s *artState, parentID string) {
	a.ux34Refresh(parentID)
	tabs := a.ux34Tabs(parentID)
	if old := a.ux34OlderTabs(parentID); len(old) > 0 {
		tabs = append(slices.Clone(tabs), old...)
	}
	_, _, active := a.ux34OnScreen(parentID)
	a.ux34Strip(c, cp, parentID, tabs, active)
	o, parent, key := a.ux34OnScreen(parentID) // the strip may have moved it
	o.ux34DockBody(c, cp, s, parent, key)
}

// ux34DockBody draws the side chat at activeKey and its composer.
func (a *App) ux34DockBody(c *ui.Context, cp *theme.Palette, s *artState, parentID, activeKey string) {
	sideID := ""
	if !ux34IsDraftKey(activeKey) {
		sideID = activeKey
		a.ux34NoteShown(parentID)
	}
	pc := a.ux34DockPane(activeKey)

	var ts *threadState
	if sideID != "" {
		a.rsRead(sideID) // it is on screen
		if pc.ts == nil || a.states[sideID] != pc.ts {
			ts = a.state(sideID)
			if ts.data == nil {
				ts.raiseEntryFence()
				a.fetchThread(sideID)
			}
			pc.ts = ts
		}
		ts = pc.ts
		ts.usedAt = nowMs()
	}

	ui.Column(c.Key("ux34-dock-body")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Background(cp.Background).Children(func() {
		routed := a.current
		a.cvSplitSwap(pc, activeKey)
		prevRouted := a.routed
		a.routed = routed
		st := a.ux34S()
		st.building = true
		if s.hd {
			// The page is the herdr chat's still: what is opened from in here
			// goes to its dock (artHdMode).
			a.sideHd = s.threadID
		}

		if sideID == "" {
			a.ux34EmptyState(c, cp, parentID)
		} else {
			a.ux34Pane(ts)
			if a.chatShowsLoadState(ts) {
				a.chatLoading(c, cp, ts)
			} else if len(a.ux34Added(sideID)) == 0 && !a.generating[sideID] {
				a.ux34EmptyState(c, cp, parentID)
			} else {
				a.chat(c, cp, ts)
			}
		}

		ui.Column(c.Key("ux34-dock-cmp")).Shrink(0).FillWidth().Padding(0, 10, 10, 10).Children(func() {
			if ts != nil {
				a.a1GenErrorBanner(c, cp, ts)
				a.cvIndAbove(c, cp, ts)
			}
			a.ux34RunRow(c, cp, activeKey)
			a.composer(c, cp, false)
		})

		st.building = false
		a.sideHd = ""
		a.routed = prevRouted
		moved := a.current
		a.cvSplitSwap(pc, routed)
		if moved != activeKey {
			a.current = moved
		}
	})
}

// ux34EmptyState is Codex's quiet centered blank state: icon, title, subtitle.
func (a *App) ux34EmptyState(c *ui.Context, p *theme.Palette, parentID string) {
	sub := i18n.T("chat.sideChat.emptySubtitle", "Ask follow-up questions here without interrupting the main chat")
	if ref := a.ux34Ref(parentID); ref != nil && ref.Agent != "" {
		sub = i18n.T("chat.sideChat.emptySubtitleAgent", "Ask about this session without interrupting {{agent}}", "agent", ref.Agent)
	}
	empty := ui.Column(c.Key("ux34-empty")).Grow(1).FillWidth().MinHeight(0)
	a.cmpNoteFree(empty) // composer_expand.go
	empty.AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(6).Children(func() {
		ui.Icon(c, piMessageCirclePlus).Size(24, 24).TextColor(p.MutedForeground.Alpha(0.8)).Margin(0, 0, 4, 0)
		ui.Text(c, i18n.T("chat.sideChat.label", "Side chat")).
			FontSize(14).LineHeight(1.35).FontWeight(600).TextColor(p.Foreground).TextAlign(ui.Center)
		ui.Text(c, sub).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(260)
	})
}

// ---- Codex-style compact selected-text quote chip in side chat composer ----

func ux34SnippetLabel(n int) string {
	if n == 1 {
		return i18n.T("chat.sideChat.selectedSnippets", "{{count}} selected snippet", "count", strconv.Itoa(n))
	}
	return i18n.T("chat.sideChat.selectedSnippetsPlural", "{{count}} selected snippets", "count", strconv.Itoa(n))
}

// ux34CiteBar renders pending selected-text quotes in the Side chat composer as
// a compact pill ("1 selected snippet ×") with a hover preview popover above it
// and click-to-expand individual quote cards.
func (a *App) ux34CiteBar(c *ui.Context, p *theme.Palette, key string, rt *n3aReplyTo) {
	cites := rt.allCites()
	if len(cites) == 0 {
		return
	}
	s := a.artSFor(false)
	n3 := a.n3aS()
	expanded := s.side.citeExpanded != nil && s.side.citeExpanded[key]

	var ts *threadState
	if key != "" && !ux34IsDraftKey(key) {
		ts = a.states[key]
	}

	ui.Column(c.Key("ux34-cite-wrap")).FillWidth().Children(func() {
		if expanded {
			for i, ct := range cites {
				idx, item := i, ct
				rowKey := "ux34-cite-exp-" + strconv.Itoa(idx)
				cardKey := "ux34-cite-card-" + strconv.Itoa(idx)
				ui.Column(c.Key(rowKey)).FillWidth().Children(func() {
					ctPendingBar(c, p, func() {
						a.ctCard(c, p, ts, cardKey, item, p.Foreground)
					}, func() {
						a.n3aDropCite(key, idx)
						if a.n3aS().pending[key] == nil && s.side.citeExpanded != nil {
							delete(s.side.citeExpanded, key)
						}
						n3.focus[key] = true
					})
				})
			}
		}

		label := ux34SnippetLabel(len(cites))
		ui.Row(c.Key("ux34-cite-row")).Margin(6.5, 6.5, 0, 6.5).AlignItems(ui.Center).Children(func() {
			bg := p.Muted.Alpha(0.4)
			if p.Dark {
				bg = p.Muted.Alpha(0.55)
			}
			pill := ui.Row(c.Key("ux34-cite-pill")).AlignItems(ui.Center).Radius(radiusMd).
				Border(1, p.Border.Alpha(0.75)).Background(bg).Height(24).Clip()
			pill.Children(func() {
				tog := ui.ButtonBase(c.Key("ux34-cite-toggle")).Height(24).Padding(0, 6, 0, 7).Gap(5).
					AlignItems(ui.Center).Label(label)
				if tog.Hovered() {
					tog.Background(p.Muted.Alpha(0.65))
				}
				tog.Transition(colorFade(hoverDuration))
				tog.Children(func() {
					ui.Icon(c, tkQuoteIcon).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).
						TextColor(p.Foreground.Alpha(0.88)).NoWrap()
				})
				if tog.Clicked() {
					if s.side.citeExpanded == nil {
						s.side.citeExpanded = map[string]bool{}
					}
					s.side.citeExpanded[key] = !expanded
				}
				if !expanded {
					mrTipBase(c, tog, "ux34-cite-tip:"+key, 0.5, 1, 0, slide, func(tip ui.Element) {
						tipShadow(tip.AttachTo(pill, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 6, 0).
							MaxWidth(340).Padding(8, 10).Radius(radiusXl).
							Background(p.Popover).Border(1, p.Border), p)
						tip.Children(func() {
							ui.Column(c).Gap(6).FillWidth().Children(func() {
								shown := cites
								if len(shown) > 4 {
									shown = shown[:4]
								}
								for i, item := range shown {
									if i > 0 {
										ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(0.5))
									}
									txt := "“" + ctFlat(strings.TrimSpace(item.Text)) + "”"
									maxL := 4
									if len(shown) > 1 {
										maxL = 2
									}
									ui.Text(c, txt).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).
										MaxLines(maxL).Ellipsis("…").TextAlign(ui.Start)
								}
								if len(cites) > 4 {
									ui.Text(c, "+"+strconv.Itoa(len(cites)-4)).FontSize(textXs).LineHeight(lhXs).
										TextColor(p.MutedForeground)
								}
							})
						})
					})
				}

				clearLabel := i18n.T("chat.sideChat.clearSnippets", "Clear selected snippets")
				x := ui.ButtonBase(c.Key("ux34-cite-clear")).Size(22, 24).AlignItems(ui.Center).Justify(ui.Center).
					Label(clearLabel).Tooltip(clearLabel)
				xFg := p.MutedForeground
				if x.Hovered() {
					x.Background(p.Muted.Alpha(0.75))
					xFg = p.Foreground
				}
				x.Transition(colorFade(hoverDuration))
				x.Children(func() {
					ui.Icon(c, luX).Size(10.5, 10.5).TextColor(xFg)
				})
				if x.Clicked() {
					delete(n3.pending, key)
					if s.side.citeExpanded != nil {
						delete(s.side.citeExpanded, key)
					}
					n3.focus[key] = true
				}
			})
		})
	})
}

// ux34CanRun says whether the side chat at key (a side thread or a blank
// one's draft key) may run commands and change files.
func (a *App) ux34CanRun(key string) bool {
	if ux34Away(a.ux34RefOf(key)) {
		return false
	}
	if sd := ux34Of(key); sd != nil {
		return sd.Run
	}
	if ux34IsDraftKey(key) {
		return a.artSFor(false).side.run[key]
	}
	return false
}

// ux34SetCanRun flips the side chat at key between read-only and able to run.
func (a *App) ux34SetCanRun(key string, on bool) {
	if sd := ux34Of(key); sd != nil {
		sd.Run = on
		ux34Save()
		a.ux34Put(key)
		return
	}
	s := a.artSFor(false)
	if s.side.run == nil {
		s.side.run = map[string]bool{}
	}
	if on {
		s.side.run[key] = true
	} else {
		delete(s.side.run, key)
	}
}

// ux34RunRow is the one switch above the side chat's composer: off (the
// default), a side question only reads; on, it may run commands and edit
// files beside the main chat without touching it (Discord: xiaoyumuxi).
// Bring back is at its other end once there is something to bring.
func (a *App) ux34RunRow(c *ui.Context, p *theme.Palette, key string) {
	away := ux34Away(a.ux34RefOf(key)) // nothing to run there
	if away && (len(a.ux34Added(key)) == 0 || !a.ux34CanBringBack(key)) {
		return
	}
	on := a.ux34CanRun(key)
	label := i18n.T("chat.sideChat.canRun", "Can run commands")
	ui.Row(c.Key("ux34-run-row")).FillWidth().Height(28).AlignItems(ui.Center).Justify(ui.End).Gap(8).Padding(0, 2).Children(func() {
		a.ux34Header(c, p, key)
		ui.Box(c.Key("ux34-run-gap")).Grow(1)
		if away {
			return
		}
		// The words flip it too, as a label does its checkbox.
		l := ui.ButtonBase(c.Key("ux34-run-label")).Shrink(1).MinWidth(0)
		fg := p.MutedForeground
		if l.Hovered() {
			fg = p.Foreground
		}
		l.Transition(colorFade(hoverDuration)).Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…")
		})
		b := ui.ButtonBase(c.Key("ux34-run-switch")).Label(label).Shrink(0)
		switchIn(c, p, b, on)
		if b.Clicked() || l.Clicked() {
			a.ux34SetCanRun(key, !on)
		}
	})
}
