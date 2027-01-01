package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A message sent to an agent is one thing on screen from the press of Send
// on: the bubble that comes up as it goes out is the one that stays when
// the transcript has it, and the one that waits when the agent queues it
// (postmortem/629). The store says which is which (herdr.ChatState.SentAs);
// here is what the view keeps for it.

// hdcFollow is how a chat read at its end moves up for what comes below:
// the rows glide to their new place.
var hdcFollow = ui.Animation{Spring: hdcSpring}

type hdcSendMotion struct {
	// rest is, by the id of a message shown as sent, whether the agent
	// rested when it went out.
	rest map[string]bool
	// held is on while such a message is out: the agent that starts to
	// work is on it, not on the turn before, which stays the finished one
	// it was — its footer went and came back, and the chat jumped by it
	// twice.
	held bool
	// kept is the messages shown as sent, and those that failed on their
	// way out.
	kept hdcKept[herdr.ChatItem]
	// queued is when the words of a queued message were last on screen as
	// such.
	queued map[string]time.Time
	// rows is, by id, the messages last drawn as sent in a row of their own.
	rows map[string]hdcSentRow
	// joined is the messages shown as sent among those queued, this frame.
	joined map[string]bool
	// lifted is how many messages the agent took in with this frame.
	lifted int
}

type hdcSentRow struct {
	h  float32
	at time.Time
}

// hdcSendQueuedFor is how long after it was last seen in the queue a
// message still comes from there.
const hdcSendQueuedFor = 300 * time.Millisecond

// hdcSendTakenFor is how long after a message came into the transcript the
// queue may still have it: the server says the one before the other.
const hdcSendTakenFor = time.Second

// hdcQueuedLift is how far below its stack's top the first queued message
// stands: the head's line and the gap under it.
const hdcQueuedLift = 11.5*1.4 + 4.875

// hdcQueuedChip is how much room a queued message of one line takes, with
// the gap under it.
const hdcQueuedChip = 13*1.4 + 2*6.5 + 4.875

// hdcQueuedRoom is how long a message that joins others waits for them to
// make room: it comes where the last of them stood.
const hdcQueuedRoom = 70 * time.Millisecond

// hdcSentRowH is the height of a sent message of one line.
const hdcSentRowH = 14*1.55 + 2*8.125

// hdcQueuedHead is the queue's head among its messages' keys.
const hdcQueuedHead = "\x00head"

// note takes in the frame's messages.
func (m *hdcSendMotion) note(st *herdr.ChatState, working bool, now time.Time) {
	m.held, m.lifted = false, 0
	for id := range m.rest {
		if hdcItemIndex(st.Sending, id) < 0 {
			delete(m.rest, id)
		}
	}
	for i := range st.Sending {
		id := st.Sending[i].ID
		rest, ok := m.rest[id]
		if !ok {
			if m.rest == nil {
				m.rest = map[string]bool{}
			}
			// One sent again: the turn at work is gone, those on screen
			// have ended.
			rest = !working || id == st.Redo
			m.rest[id] = rest
		}
		m.held = m.held || rest
	}
	for k, at := range m.queued {
		if now.Sub(at) > hdcSendQueuedFor {
			delete(m.queued, k)
		}
	}
	for i := range st.Queued {
		m.inQueue(st.Queued[i].Text, now)
	}
	for id, r := range m.rows {
		if now.Sub(r.at) > hdcSendQueuedFor {
			delete(m.rows, id)
		}
	}
}

// asked is when the turn now at work was asked for, last being the last
// message the transcript has. The agent is at work a moment before the
// transcript has the message that set it to work, and last started the turn
// before: its age stood in the bar for that moment (5:10, then 0:01).
func (m *hdcSendMotion) asked(st *herdr.ChatState, last time.Time) time.Time {
	for i := range st.Sending {
		if it := &st.Sending[i]; m.rest[it.ID] && it.Time.After(last) {
			last = it.Time
		}
	}
	return last
}

func (m *hdcSendMotion) inQueue(text string, now time.Time) {
	if m.queued == nil {
		m.queued = map[string]time.Time{}
	}
	m.queued[herdr.SendKey(text)] = now
}

// row notes that message id shows as sent, in e.
func (m *hdcSendMotion) row(id string, e ui.Element, now time.Time) {
	if m.rows == nil {
		m.rows = map[string]hdcSentRow{}
	}
	m.rows[id] = hdcSentRow{e.LayoutBounds().H, now}
}

// wasRow tells whether message id showed as sent till just now.
func (m *hdcSendMotion) wasRow(id string) bool {
	_, ok := m.rows[id]
	return ok
}

// hdcWaiting is what the queue shows: the agent's own, less those the
// transcript has already, and after them the messages just sent, which are
// the last of them from the start.
func (ps *hdcPaneSt) hdcWaiting(c *ui.Context, st *herdr.ChatState) []herdr.QueuedMessage {
	m := &ps.send
	clear(m.joined)
	if len(st.Queued) == 0 {
		return nil
	}
	out := slices.Clone(st.Queued)
	if left := ps.takenIn(st); len(left) > 0 {
		out = slices.DeleteFunc(out, func(q herdr.QueuedMessage) bool {
			key := herdr.SendKey(q.Text)
			left[key]--
			return left[key] >= 0
		})
	}
	if len(out) == 0 {
		return nil
	}
	for i := range st.Sending {
		it := &st.Sending[i]
		if len(it.Images) > 0 || hdcDisplayQueued(it.Text) == "" {
			continue // the queue shows words only
		}
		if m.joined == nil {
			m.joined = map[string]bool{}
		}
		m.joined[it.ID] = true
		m.inQueue(it.Text, c.Now())
		out = append(out, herdr.QueuedMessage{ID: it.ID, Text: it.Text})
	}
	return out
}

// passed tells whether the transcript has one of the queue's kept messages
// that is on its way out.
func (m *hdcSendMotion) passed(kept []hdcShown[herdr.QueuedMessage], taken func(herdr.QueuedMessage) bool) bool {
	for _, k := range kept {
		if k.Leaving && taken(k.V) {
			return true
		}
	}
	return false
}

// fromQueue tells whether a message with these words was in the queue till
// just now.
func (m *hdcSendMotion) fromQueue(text string) bool {
	_, ok := m.queued[herdr.SendKey(text)]
	return ok
}

// out returns the messages to show as sent: st.Sending, and for the time
// of an exit those that went without landing.
func (m *hdcSendMotion) out(c *ui.Context, st *herdr.ChatState) []hdcShown[herdr.ChatItem] {
	cur := st.Sending
	if len(m.joined) > 0 {
		cur = slices.DeleteFunc(slices.Clone(cur), func(it herdr.ChatItem) bool { return m.joined[it.ID] })
	}
	all := hdcKeep(c, &m.kept, cur, func(it herdr.ChatItem) string { return it.ID }, hdcLeaveD)
	out := all[:0:0]
	for _, k := range all {
		if m.joined[k.Key] || k.Leaving && st.Landed(k.Key) {
			continue // it's the transcript's row now, or the queue's
		}
		out = append(out, k)
	}
	return out
}

type hdcHandKey struct{}

// hdcHandover returns how far e, built for the first time in place of
// another drawing of the same message, is on its way from there: 0 to 1,
// and always 1 unless from.
func hdcHandover(e ui.Element, from bool) float32 {
	first := ui.Local(e, hdcHandKey{}, func() bool { return true })
	if *first {
		*first = false
		e.Jump(hdcHandKey{}, 1-boolf(from))
	}
	return e.AnimateTo(hdcHandKey{}, 1, ui.Animation{Duration: hdcEnterD, Ease: hdcEaseInOut})
}

type hdcLiftKey struct{}

// lift is how far below its place in the transcript e's message stood in
// the queue, one of those the agent took in together.
func (m *hdcSendMotion) lift(e ui.Element) float32 {
	return *ui.Local(e, hdcLiftKey{}, func() float32 {
		m.lifted++
		return hdcQueuedLift - float32(m.lifted-1)*(hdcSentRowH+18-hdcQueuedChip)
	})
}

type hdcHeadKey struct{}

// hdcQueuedHeadIn is the opacity of the queue's head: it goes and comes
// back when a message passes over it.
func hdcQueuedHeadIn(head ui.Element, passed bool) float32 {
	type st struct{ passed bool }
	s := ui.Local(head, hdcHeadKey{}, func() st { return st{} })
	if passed && !s.passed {
		head.Jump(hdcHeadKey{}, 0)
	}
	s.passed = passed
	v := head.AnimateTo(hdcHeadKey{}, 1, ui.Animation{Duration: hdcEnterD, Ease: ui.Linear})
	return max(1-v*5, (v-.35)/.65)
}

// takenIn is the messages with these words that came into the transcript
// just now, by their key: how many.
func (ps *hdcPaneSt) takenIn(st *herdr.ChatState) map[string]int {
	var in map[string]int
	for i := len(st.Items) - 1; i >= max(0, len(st.Items)-24); i-- {
		it := &st.Items[i]
		if it.Kind != herdr.KindUser {
			continue
		}
		if at, ok := ps.arrivedAt[it.ID]; ok && time.Since(at) < hdcSendTakenFor {
			if in == nil {
				in = map[string]int{}
			}
			in[herdr.SendKey(it.Text)]++
		}
	}
	return in
}

// hdcHandedSteps is the steps a new chat's page showed under its first
// message (hdsLazyCard), as the chat takes over.
type hdcHandedSteps struct {
	cr *hdsCreating
	at time.Time // handed over; then first shown in the chat
	on bool
}

func (s *hdcState) handCard(key string, cr *hdsCreating) {
	if s.handedCard == nil {
		s.handedCard = map[string]*hdcHandedSteps{}
	}
	s.handedCard[key] = &hdcHandedSteps{cr: cr, at: time.Now()}
}

// hdcHandedCard fades them out where they stood.
func (a *App) hdcHandedCard(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt) {
	h := s.handedCard[ps.key]
	if h == nil {
		return
	}
	now := c.Now()
	if !h.on && now.Sub(h.at) < time.Second {
		h.on, h.at = true, now
	}
	left := hdcLeaveD - now.Sub(h.at)
	if !h.on || left <= 0 || h.cr.ps == nil {
		delete(s.handedCard, ps.key)
		return
	}
	hdcFadeOut(ui.Column(c.Key("hdc-handed-card")).Shrink(0)).Children(func() { a.hdsLazyCard(c, p, h.cr, h.cr.ps.sel.Pane) })
	c.After(left)
}

// hdcFadeOut takes e, built from now on only to go, from there to gone.
func hdcFadeOut(e ui.Element) ui.Element {
	first := ui.Local(e, hdcExitStKey{}, func() bool { return true })
	if *first {
		*first = false
		e.Jump(hdcExitKey{}, 1)
	}
	return e.Opacity(e.AnimateWith(hdcExitKey{}, 0, hdcLeaveD, hdcEaseOut)).IgnoreInput(true)
}
