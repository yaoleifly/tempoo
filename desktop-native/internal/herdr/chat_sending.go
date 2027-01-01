package herdr

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// What's sent from here shows the moment it's sent (iOS's AgentChatModel
// send/sent/unsend): a pending user item, until the transcript or the
// queue has the message. A new chat's first message would otherwise wait
// behind "No conversation yet" until the agent wrote its transcript.

// ChatSentLinger is how long a message the Mac took stays shown when
// neither the transcript nor the queue ever has it (a pane with no
// transcript). A var for tests.
var ChatSentLinger = 20 * time.Second

var chatSendSeq atomic.Int64

// Send shows text as sent; the id is for Sent or Unsend.
func (s *ChatStore) Send(text string) string {
	id := "sending:" + strconv.FormatInt(chatSendSeq.Add(1), 10)
	s.set(func(st *ChatState) {
		if n := len(st.Items); n > 0 {
			if s.sentAfter == nil {
				s.sentAfter = map[string]string{}
			}
			s.sentAfter[id] = st.Items[n-1].ID
		}
		st.Sending = append(slices.Clone(st.Sending), ChatItem{ID: id, Kind: KindUser, Text: text, Time: time.Now()})
		st.AppendCount++
	})
	return id
}

// Sent: the Mac took it. It stays until the transcript or the queue shows
// it, or ChatSentLinger in case neither ever does.
func (s *ChatStore) Sent(id string) {
	time.AfterFunc(ChatSentLinger, func() { s.Unsend(id) })
}

// Unsend: the Mac didn't take it.
func (s *ChatStore) Unsend(id string) {
	s.mu.Lock()
	has := s.redoWaits(id) || slices.ContainsFunc(s.state.Sending, func(it ChatItem) bool { return it.ID == id })
	s.mu.Unlock()
	if !has {
		return
	}
	s.set(func(st *ChatState) {
		s.redoFailed(id)
		delete(s.sentAfter, id)
		st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool { return it.ID == id })
	})
}

// chatArrival is a message the transcript or the queue has now: its id
// there, and its text.
type chatArrival struct{ id, text string }

// newUserItems is each user item in fresh the store doesn't have yet.
// Under s.mu, before fresh goes in.
func (s *ChatStore) newUserItems(fresh []ChatItem) []chatArrival {
	var out []chatArrival
	for _, it := range fresh {
		if _, ok := s.index[it.ID]; !ok && it.Kind == KindUser && !it.OnTerminal {
			out = append(out, chatArrival{it.ID, it.Text})
		}
	}
	return out
}

// newQueued is each queued message in fresh that old didn't have.
func newQueued(old, fresh []QueuedMessage) []chatArrival {
	var out []chatArrival
	for _, q := range fresh {
		if !slices.ContainsFunc(old, func(o QueuedMessage) bool { return o.ID == q.ID }) {
			out = append(out, chatArrival{q.ID, q.Text})
		}
	}
	return out
}

// arrivedLocked: those messages are here, so the ones shown for them go.
// The transcript may have reworded one (a paste, a path), so failing a
// match the oldest goes, unless it is one the agent had queued: that one is
// taken in, and what was sent since is still out. Under s.mu.
func (s *ChatStore) arrivedLocked(st *ChatState, news []chatArrival) {
	for _, n := range news {
		if len(st.Sending) == 0 {
			return
		}
		key := chatSendKey(n.text)
		i := slices.IndexFunc(st.Sending, func(it ChatItem) bool { return chatSendKey(it.Text) == key && !s.redoWaits(it.ID) })
		if i < 0 {
			if slices.ContainsFunc(st.Queued, func(q QueuedMessage) bool { return chatSendKey(q.Text) == key }) {
				continue
			}
			i = slices.IndexFunc(st.Sending, func(it ChatItem) bool { return !s.redoWaits(it.ID) })
			if i < 0 {
				continue
			}
		}
		sentAsLocked(st, n.id, st.Sending[i].ID)
		delete(s.sentAfter, st.Sending[i].ID)
		st.Sending = slices.Delete(slices.Clone(st.Sending), i, i+1)
	}
}

// sentAsLocked notes that id, of the transcript or the queue, is the
// message shown as sent till now. The map is the views' too: a new one
// each time.
func sentAsLocked(st *ChatState, id, sent string) {
	m := maps.Clone(st.SentAs)
	if m == nil {
		m = map[string]string{}
	}
	m[id] = sent
	st.SentAs = m
}

// saidLocked: a whole page came in; a message shown as sent goes when the
// page has a user item of the same words after what the chat held when it
// was sent (anywhere in the page when it held nothing, or the page starts
// past it), each item standing for one, as on the phones. Under s.mu.
func (s *ChatStore) saidLocked(st *ChatState) {
	st.SentAs = keptSentAs(st)
	if len(st.Sending) == 0 {
		return
	}
	st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool {
		if s.redoWaits(it.ID) {
			return false
		}
		from := 0
		if after, ok := s.sentAfter[it.ID]; ok {
			from = slices.IndexFunc(st.Items, func(o ChatItem) bool { return o.ID == after }) + 1
		}
		key := chatSendKey(it.Text)
		for i := from; i < len(st.Items); i++ {
			o := &st.Items[i]
			if _, other := st.SentAs[o.ID]; !other && !s.redoAway(st.Items, i) && o.Kind == KindUser && chatSendKey(o.Text) == key {
				sentAsLocked(st, o.ID, it.ID)
				delete(s.sentAfter, it.ID)
				return true
			}
		}
		return false
	})
}

// keptSentAs is what of st.SentAs is about what st has, a whole page put
// in: a reload of the same history keeps what its messages were sent as,
// another history starts with none.
func keptSentAs(st *ChatState) map[string]string {
	var out map[string]string
	keep := func(id string) {
		if sent, ok := st.SentAs[id]; ok {
			if out == nil {
				out = map[string]string{}
			}
			out[id] = sent
		}
	}
	for i := range st.Items {
		keep(st.Items[i].ID)
	}
	for i := range st.Queued {
		keep(st.Queued[i].ID)
	}
	return out
}

var (
	chatPastedRe  = lazyre.New(`</?pasted_content[^>]*>`)
	chatPictureRe = lazyre.New(`\[Image #\d+\]`)
)

// chatSendKey is text as compared, however the agent wrote it down: Claude
// Code puts a paste in <pasted_content> tags, and a message of only pictures
// has [Image #1] where each path stood. Whitespace runs are one space.
func chatSendKey(text string) string {
	text = chatPastedRe.ReplaceAllString(text, "")
	if strings.Contains(text, "uploads") {
		text = reUploadImage.ReplaceAllString(text, " [Image] ")
	}
	text = chatPictureRe.ReplaceAllString(text, " [Image] ")
	return strings.Join(strings.Fields(text), " ")
}

// SendKey is the words of a message as compared between where it waits and
// where it lands (chatSendKey).
func SendKey(text string) string { return chatSendKey(text) }

// ShownAs is the id the item or queued message id has been on screen
// under: the one it was sent under here, else its own.
func (st *ChatState) ShownAs(id string) string {
	if sent, ok := st.SentAs[id]; ok {
		return sent
	}
	return id
}

// Landed tells whether the message sent under id has come, as an item or
// in the queue.
func (st *ChatState) Landed(id string) bool {
	for _, sent := range st.SentAs {
		if sent == id {
			return true
		}
	}
	return false
}
