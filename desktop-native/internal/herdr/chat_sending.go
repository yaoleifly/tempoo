package herdr

import (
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
	has := slices.ContainsFunc(s.state.Sending, func(it ChatItem) bool { return it.ID == id })
	s.mu.Unlock()
	if !has {
		return
	}
	s.set(func(st *ChatState) {
		st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool { return it.ID == id })
	})
}

// newUserTexts is the text of each user item in fresh the store doesn't
// have yet. Under s.mu, before fresh goes in.
func (s *ChatStore) newUserTexts(fresh []ChatItem) []string {
	var out []string
	for _, it := range fresh {
		if _, ok := s.index[it.ID]; !ok && it.Kind == KindUser && !it.OnTerminal {
			out = append(out, it.Text)
		}
	}
	return out
}

// newQueuedTexts is the text of each queued message in fresh that old
// didn't have.
func newQueuedTexts(old, fresh []QueuedMessage) []string {
	var out []string
	for _, q := range fresh {
		if !slices.ContainsFunc(old, func(o QueuedMessage) bool { return o.ID == q.ID }) {
			out = append(out, q.Text)
		}
	}
	return out
}

// arrivedLocked: those messages are here, so the ones shown for them go.
// The transcript may have reworded one (a paste, a path), so failing a
// match the oldest goes. Under s.mu.
func (s *ChatStore) arrivedLocked(st *ChatState, texts []string) {
	for _, t := range texts {
		if len(st.Sending) == 0 {
			return
		}
		key := chatSendKey(t)
		i := slices.IndexFunc(st.Sending, func(it ChatItem) bool { return chatSendKey(it.Text) == key })
		if i < 0 {
			i = 0
		}
		st.Sending = slices.Delete(slices.Clone(st.Sending), i, i+1)
	}
}

// saidLocked: a whole page came in; a message shown as sent goes when one
// of the page's last 20 user items says it. Under s.mu.
func (s *ChatStore) saidLocked(st *ChatState) {
	if len(st.Sending) == 0 {
		return
	}
	said := map[string]bool{}
	for i, n := len(st.Items)-1, 0; i >= 0 && n < 20; i-- {
		if it := &st.Items[i]; it.Kind == KindUser {
			said[chatSendKey(it.Text)] = true
			n++
		}
	}
	st.Sending = slices.DeleteFunc(slices.Clone(st.Sending), func(it ChatItem) bool { return said[chatSendKey(it.Text)] })
}

var chatPastedRe = lazyre.New(`</?pasted_content[^>]*>`)

// chatSendKey is text as compared: no <pasted_content> tags, whitespace
// runs as one space.
func chatSendKey(text string) string {
	return strings.Join(strings.Fields(chatPastedRe.ReplaceAllString(text, "")), " ")
}
