package app

import (
	"encoding/json"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// n3a: origin catch-up 23312a0f..2d30b65a, the chat side.
//
//   - 95ca25c0 Telegram-style replies (n3a_reply.go): the right-click
//     menu on a message, the quote a reply carries, the composer strip,
//     and replyTo on the send (f3d16436: assistant rows carry one too).
//   - 9954ba5b emoji reactions (n3a_reactions.go): the hover toolbar's
//     picker and the chips under the bubble, with a per-card optimistic
//     overlay that never touches thread state (useMessageReactions.ts).
//   - 43f548c6 herdr chat cards (n3a_herdrcards.go) at the end of a
//     personal-agent reply.

// n3aReplyTo is ChatMessageReplyTo: the message a reply points at, with a
// snapshot of its text.
type n3aReplyTo struct {
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId"`
	Role      string `json:"role"`
	Excerpt   string `json:"excerpt"`
	// cite is the first passage a Quote picked (ct_cite.go): sent beside the
	// reply as metadata.cite; cites holds all passages when more than one
	// quote is stacked (sent as metadata.cites).
	cite  *msgCite
	cites []*msgCite
}

// allCites returns every pending/stored cite on rt, in order.
func (rt *n3aReplyTo) allCites() []*msgCite {
	if rt == nil {
		return nil
	}
	if len(rt.cites) > 0 {
		return rt.cites
	}
	if rt.cite != nil {
		return []*msgCite{rt.cite}
	}
	return nil
}

// syncPrimaryCite aligns rt's primary replyTo fields and cite with rt.cites[0].
func (rt *n3aReplyTo) syncPrimaryCite() {
	if rt == nil || len(rt.cites) == 0 {
		return
	}
	first := rt.cites[0]
	rt.cite = first
	rt.MessageID = first.MessageID
	if first.ThreadID != "" {
		rt.ThreadID = first.ThreadID
	}
	if first.Role == "user" || first.Role == "assistant" {
		rt.Role = first.Role
	}
	rt.Excerpt = n3aReplyExcerpt(first.Text)
}

// n3aAddCite stacks rt's cite onto threadID's pending quotes (deduplicating
// identical passages), or sets it when no quotes are pending yet.
func (a *App) n3aAddCite(threadID string, rt *n3aReplyTo) {
	if rt == nil {
		return
	}
	s := a.n3aS()
	cur := s.pending[threadID]
	if cur == nil || len(cur.allCites()) == 0 || rt.cite == nil {
		if rt.cite != nil && len(rt.cites) == 0 {
			rt.cites = []*msgCite{rt.cite}
		}
		s.pending[threadID] = rt
		return
	}
	if len(cur.cites) == 0 && cur.cite != nil {
		cur.cites = []*msgCite{cur.cite}
	}
	for _, existing := range cur.cites {
		if existing.MessageID == rt.cite.MessageID && existing.Text == rt.cite.Text &&
			existing.Prefix == rt.cite.Prefix && existing.Suffix == rt.cite.Suffix {
			return
		}
	}
	if len(cur.cites) == 1 && strings.TrimSpace(cur.cites[0].Note) == "" && strings.TrimSpace(a.draft[threadID]) != "" {
		// With one quote the composer holds its reply; the second gives
		// each passage a box of its own, so that reply moves into the
		// first one's rather than staying behind as if it were for both
		// (Discord: 一个喷嚏是思念).
		cur.cites[0].Note = strings.TrimSpace(a.draft[threadID])
		a.draft[threadID] = ""
	}
	cur.cites = append(cur.cites, rt.cite)
	cur.syncPrimaryCite()
}

// n3aDropCite removes the cite at idx from threadID's pending quotes, or
// clears the pending reply when no cites remain.
func (a *App) n3aDropCite(threadID string, idx int) {
	s := a.n3aS()
	cur := s.pending[threadID]
	if cur == nil {
		return
	}
	cites := cur.allCites()
	if idx < 0 || idx >= len(cites) {
		delete(s.pending, threadID)
		return
	}
	next := make([]*msgCite, 0, len(cites)-1)
	next = append(next, cites[:idx]...)
	next = append(next, cites[idx+1:]...)
	if len(next) == 0 {
		delete(s.pending, threadID)
		return
	}
	cur.cites = next
	cur.syncPrimaryCite()
}

// n3aState is everything n3a keeps; App.n3a.
type n3aState struct {
	// pending is pendingReplyAtom: the reply the composer is making, by
	// thread.
	pending map[string]*n3aReplyTo
	// next is the reply the next cmpSend of nextKey carries; queued the
	// reply of each queued composer row, by its id.
	next    *n3aReplyTo
	nextKey string
	queued  map[string]*n3aReplyTo
	// focus asks the composer of a thread for the caret (Reply puts it
	// there, like Telegram).
	focus map[string]bool

	menu  *n3aMenu
	flash *n3aFlash

	// The reactions overlay, by message id then emoji, and each message's
	// requests, one at a time.
	react   map[string]map[string]n3aReactOp
	reactQ  map[string][]n3aReactReq
	reactOn map[string]bool
	reactAt int64
	// picker is the message whose quick-pick popover is open.
	picker     string
	pickerPres map[string]*presence

	herdrW map[string]float32 // the herdr card grid's width, by message

	// focusKey is the composer with the keyboard focus, "" for none.
	focusKey string
}

func (a *App) n3aS() *n3aState {
	s := &a.n3a
	if s.pending == nil {
		s.pending = map[string]*n3aReplyTo{}
		s.queued = map[string]*n3aReplyTo{}
		s.focus = map[string]bool{}
		s.react = map[string]map[string]n3aReactOp{}
		s.reactQ = map[string][]n3aReactReq{}
		s.reactOn = map[string]bool{}
		s.pickerPres = map[string]*presence{}
		s.herdrW = map[string]float32{}
	}
	return s
}

// n3aReplyExcerptMax is REPLY_EXCERPT_MAX.
const n3aReplyExcerptMax = 280

var (
	n3aReQuote    = lazyre.New(`<quote>[\s\S]*?</quote>`)
	n3aReAppshot  = lazyre.New(`<appshot\b[^>]*>[\s\S]*?</appshot>`)
	n3aRePicked   = lazyre.New(`<picked-element\b[^>]*>[\s\S]*?</picked-element>`)
	n3aReReminder = lazyre.New(`<system-reminder>[\s\S]*?</system-reminder>`)
	n3aReThink    = lazyre.New(`<think>[\s\S]*?(</think>|$)`)
	n3aReMention  = lazyre.New(`@\[([^\]\n]+)\]\(alma://[^)\s]+\)`)
	n3aReFence    = lazyre.New("```[^\\n]*\\n?")
	n3aReLead     = lazyre.New(`(?m)^\s{0,3}(#{1,6}|>|[-*+]|\d+\.)\s+`)
	n3aReSpace    = lazyre.New(`[\s\p{Zs}\x{feff}]+`)
)

// n3aReplyExcerpt is replyExcerpt: plain one-line text for a quote.
func n3aReplyExcerpt(text string) string {
	s := strings.ReplaceAll(text, "\uFFFC", "")
	s = n3aReQuote.ReplaceAllString(s, " ")
	s = n3aReAppshot.ReplaceAllString(s, " ")
	s = n3aRePicked.ReplaceAllString(s, " ")
	s = n3aReReminder.ReplaceAllString(s, " ")
	s = n3aReThink.ReplaceAllString(s, " ")
	s = n3aReMention.ReplaceAllString(s, "@$1")
	s = n3aReFence.ReplaceAllString(s, " ")
	s = n3aReLead.ReplaceAllString(s, "")
	s = strings.TrimSpace(n3aReSpace.ReplaceAllString(s, " "))
	if _, more := clipChars(s, n3aReplyExcerptMax); !more {
		return s
	}
	cut, _ := clipChars(s, n3aReplyExcerptMax-1)
	return strings.TrimRight(cut, " \t\n") + "…"
}

// n3aBuildReplyTo is buildReplyTo: nil for an optimistic bubble or a role
// other than user and assistant.
func n3aBuildReplyTo(threadID string, m *api.Message, text string) *n3aReplyTo {
	if m.ID == "" || strings.HasPrefix(m.ID, "optimistic-") {
		return nil
	}
	role := m.Role()
	if role != "user" && role != "assistant" {
		return nil
	}
	return &n3aReplyTo{MessageID: m.ID, ThreadID: threadID, Role: role, Excerpt: n3aReplyExcerpt(text)}
}

// n3aMsgReplyTo is a row's metadata.replyTo, normalized
// (normalizeReplyTo), or nil.
func n3aMsgReplyTo(m *api.Message) *n3aReplyTo {
	raw, ok := m.Metadata.Extra["replyTo"]
	if !ok {
		return nil
	}
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return nil
	}
	str := func(k string) string { s, _ := v[k].(string); return s }
	id, th := strings.TrimSpace(str("messageId")), strings.TrimSpace(str("threadId"))
	if id == "" || len(id) > 200 || len(th) > 200 || strings.HasPrefix(id, "optimistic-") {
		return nil
	}
	role := "assistant"
	if str("role") == "user" {
		role = "user"
	}
	rt := &n3aReplyTo{MessageID: id, ThreadID: th, Role: role, Excerpt: n3aReplyExcerpt(str("excerpt"))}
	if cites := msgCitesOf(m); len(cites) > 0 {
		if len(cites) > 1 || cites[0].MessageID == id {
			rt.cites = cites
			rt.cite = cites[0]
		}
	}
	return rt
}

// n3aPlainText is ChatMessageCard's plainText: the text parts and the
// AttemptCompletion answer, blank-line joined.
func n3aPlainText(m *api.Message) string {
	var out []string
	for i := range m.Message.Parts {
		if s := n3aPartText(m, i); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

// n3aPartText is what part i adds to n3aPlainText.
func n3aPartText(m *api.Message, i int) string {
	pt := &m.Message.Parts[i]
	if pt.Type == "text" {
		if m.Role() == "assistant" {
			return cvXmasPlain(pt.Text)
		}
		return pt.Text
	}
	if (pt.Type == "dynamic-tool" || strings.HasPrefix(pt.Type, "tool-")) && msgIsCompletion(msgToolName(pt)) {
		return n3aCompletionResult(pt)
	}
	return ""
}

// n3aHasText: n3aPlainText is not blank. The buttons under a reply ask it in
// every frame; putting the words together is for their click. The answer
// stands last, so it looks from the end.
func n3aHasText(m *api.Message) bool {
	for i := len(m.Message.Parts) - 1; i >= 0; i-- {
		if strings.TrimSpace(n3aPartText(m, i)) != "" {
			return true
		}
	}
	return false
}

// n3aCompletionResult is getCompletionResult: input.result, else
// output.result.
func n3aCompletionResult(pt *api.Part) string {
	if s, _ := msgInput(pt)["result"].(string); s != "" {
		return s // read once, not in every frame
	}
	for _, raw := range []json.RawMessage{pt.Input, pt.Output} {
		var v map[string]any
		if json.Unmarshal(raw, &v) == nil {
			if s, ok := v["result"].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// ---- send hooks (composer_state.go, messages_edit.go) ----

// n3aReplyTake moves the thread's pending reply onto the turn being
// submitted (clearComposerAfterSubmit clears it).
func (a *App) n3aReplyTake(key string) {
	s := a.n3aS()
	s.next, s.nextKey = nil, ""
	if r := s.pending[key]; r != nil && key != "" {
		s.next, s.nextKey = r, key
		delete(s.pending, key)
	}
}

// n3aReplyQueued gives the row cmpEnqueue just parked the reply
// (enqueueMessage's replyTo).
func (a *App) n3aReplyQueued(key string) {
	s := a.n3aS()
	q := a.cmp.queue[key]
	if s.next != nil && s.nextKey == key && len(q) > 0 {
		s.queued[q[len(q)-1].id] = s.next
	}
	s.next, s.nextKey = nil, ""
}

// n3aReplyFromQueue: one turn carries one reply, the first queued row's.
func (a *App) n3aReplyFromQueue(key string, rows []*cmpQueued) {
	s := a.n3aS()
	s.next, s.nextKey = nil, ""
	for _, r := range rows {
		if rt := s.queued[r.id]; rt != nil {
			s.next, s.nextKey = rt, key
			return
		}
	}
}

// n3aReplyAttach puts the staged reply on the turn: the optimistic
// bubble's metadata and userMessageMetadata.replyTo.
func (a *App) n3aReplyAttach(key string, meta map[string]any, opt *api.Message) {
	s := a.n3aS()
	rt := s.next
	if rt == nil || s.nextKey != key {
		return
	}
	s.next, s.nextKey = nil, ""
	meta["replyTo"] = rt
	b, _ := json.Marshal(rt)
	if opt.Metadata.Extra == nil {
		opt.Metadata.Extra = map[string]json.RawMessage{}
	}
	opt.Metadata.Extra["replyTo"] = b
	if cites := rt.allCites(); len(cites) > 0 {
		ctTrimNotes(cites) // ct_cite.go
		meta["cite"] = cites[0]
		cb, _ := json.Marshal(cites[0])
		opt.Metadata.Extra["cite"] = cb
		if ctSendCites(cites) {
			meta["cites"] = cites
			csb, _ := json.Marshal(cites)
			opt.Metadata.Extra["cites"] = csb
		}
	}
}

// n3aReplyEdit is the edit's replyToSnapshot: the pending reply, else the
// one the edited message made; it goes on the edited bubble.
func (a *App) n3aReplyEdit(threadID string, orig, edited *api.Message) *n3aReplyTo {
	s := a.n3aS()
	rt := s.pending[threadID]
	delete(s.pending, threadID)
	if rt == nil {
		rt = n3aMsgReplyTo(orig)
	}
	extra := map[string]json.RawMessage{}
	for k, v := range edited.Metadata.Extra {
		extra[k] = v
	}
	delete(extra, "replyTo")
	delete(extra, "cite")
	delete(extra, "cites")
	if rt != nil {
		b, _ := json.Marshal(rt)
		extra["replyTo"] = b
		if cites := rt.allCites(); len(cites) > 0 {
			ctTrimNotes(cites)
			extra["cite"], _ = json.Marshal(cites[0])
			if ctSendCites(cites) {
				extra["cites"], _ = json.Marshal(cites)
			}
		}
	}
	edited.Metadata.Extra = extra
	return rt
}

// n3aReplyPut adds the reply to a generate_response payload's
// userMessageMetadata.
func n3aReplyPut(payload map[string]any, rt *n3aReplyTo) {
	if rt == nil {
		return
	}
	if meta, ok := payload["userMessageMetadata"].(map[string]any); ok {
		meta["replyTo"] = rt
		if cites := rt.allCites(); len(cites) > 0 {
			ctTrimNotes(cites)
			meta["cite"] = cites[0]
			if ctSendCites(cites) {
				meta["cites"] = cites
			}
		}
	}
}

// n3aTakeFocus reports whether the composer of key is to take the caret.
func (a *App) n3aTakeFocus(key string) bool {
	s := a.n3aS()
	if !s.focus[key] {
		return false
	}
	delete(s.focus, key)
	return true
}
