package herdr

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// A message sent again (Retry) or changed (Edit) takes the place of itself
// and of all that came after it. The computer has to take the conversation
// back first, which can be two minutes when the agent has to be stopped and
// opened again; the old reply stayed on screen all that time, and then
// everything changed at once (postmortem/803). So the store takes it away
// at the press, for every view that reads State, and shows the message as
// sent. The transcript itself isn't touched: when the computer refuses,
// State has it all back.

// chatRedoFor bounds how long what the computer took back stays away while
// the transcript still has it. A var for tests.
var chatRedoFor = 30 * time.Second

type chatRedo struct {
	id      string // the message; it and what follows are away
	pending string // what it shows as meanwhile, in Sending
	// back: the computer took the conversation back. last is the last item
	// there was then: what comes after it is new, and shows.
	back bool
	last string
}

// Redo takes message msgID and what follows it off the chat and shows text
// as sent in its place; the id is for RedoBack, or Unsend.
func (s *ChatStore) Redo(msgID, text string) string {
	id := "sending:" + strconv.FormatInt(chatSendSeq.Add(1), 10)
	s.set(func(st *ChatState) {
		s.redo = &chatRedo{id: msgID, pending: id}
		if at, ok := s.index[msgID]; ok && at > 0 {
			if s.sentAfter == nil {
				s.sentAfter = map[string]string{}
			}
			s.sentAfter[id] = st.Items[at-1].ID
		}
		// A slash command shows as its echo or on the terminal (hdcPromptBy).
		if text = strings.TrimSpace(text); text != "" && !strings.HasPrefix(text, "/") {
			st.Sending = append(slices.Clone(st.Sending), ChatItem{ID: id, Kind: KindUser, Text: text, Time: time.Now()})
		}
		st.AppendCount++
	})
	return id
}

// RedoBack: the computer took the conversation back, and text is what goes
// to the agent now.
func (s *ChatStore) RedoBack(pending, text string) {
	s.set(func(st *ChatState) {
		r := s.redo
		if r == nil || r.pending != pending {
			return
		}
		r.back = true
		// When the transcript is the cut one already there is nothing left
		// to take away (redoSettle).
		if n, at := len(st.Items), s.index[r.id]; n > 0 && at < n && st.Items[at].ID == r.id {
			r.last = st.Items[n-1].ID
		}
		// What was sent after the message went with it.
		st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool {
			if it.ID != pending {
				delete(s.sentAfter, it.ID)
			}
			return it.ID != pending
		})
		for i := range st.Sending {
			if text != "" {
				st.Sending[i].Text = text // as the computer has it
			}
		}
		time.AfterFunc(chatRedoFor, func() { s.redoOver(r) })
	})
}

func (s *ChatStore) redoOver(r *chatRedo) {
	s.mu.Lock()
	on := s.redo == r
	s.mu.Unlock()
	if on {
		s.set(func(*ChatState) {
			if s.redo == r {
				s.redo = nil
			}
		})
	}
}

// span is the part of items that is away: from the message on, and once
// the conversation went back, to the last item there was then.
func (r *chatRedo) span(items []ChatItem, index map[string]int) (from, to int, ok bool) {
	from, ok = index[r.id]
	if !r.back {
		return from, len(items), ok && from < len(items)
	}
	if !ok {
		from = 0 // only the end of the old transcript was read: all of it follows the message
	}
	last, ok := index[r.last]
	return from, last + 1, ok && from <= last && last < len(items)
}

// shownLocked is st as the views get it. Under s.mu.
func (s *ChatStore) shownLocked(st ChatState) ChatState {
	r := s.redo
	if r == nil {
		return st
	}
	st.Redo = r.pending
	if from, to, ok := r.span(st.Items, s.index); ok {
		// Capped: what a view appends mustn't land in the store's items.
		st.Items = append(st.Items[:from:from], st.Items[to:]...)
	}
	if !r.back && len(st.Sending) > 0 && st.Sending[0].ID != r.pending {
		st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool { return it.ID != r.pending })
	}
	return st
}

// redoAway tells whether the item at i is of the turn the computer took
// back, so not the one sent since in the same words. redoWaits tells
// whether the message shown as id can't have come yet: the computer hasn't
// gone back, so those words in the transcript are the old message's. Under
// s.mu.
func (s *ChatStore) redoAway(items []ChatItem, i int) bool {
	if s.redo == nil || !s.redo.back {
		return false
	}
	from, to, ok := s.redo.span(items, s.index)
	return ok && i >= from && i < to
}

func (s *ChatStore) redoWaits(id string) bool {
	return s.redo != nil && !s.redo.back && s.redo.pending == id
}

// redoFailed: the message shown as id didn't go. Before the computer went
// back nothing has changed there, so what was taken away is in the chat
// again. Under s.mu.
func (s *ChatStore) redoFailed(id string) {
	if s.redoWaits(id) {
		s.redo = nil
	}
}

// redoSettle ends it once the transcript no longer has the old turn. Under
// s.mu, after each change.
func (s *ChatStore) redoSettle() {
	if r := s.redo; r != nil && r.back {
		if _, ok := s.index[r.last]; !ok {
			s.redo = nil
		}
	}
}
