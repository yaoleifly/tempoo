package threadshttp

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Quote is a message a user row replies to, or quotes a passage of.
type Quote struct {
	MessageID string
	Role      string // user | assistant
	Text      string // the passage, on one line ("" = no text in it)
	Note      string // what the user wrote under the passage
}

// QuotesOf is what a user row's metadata replies to or quotes: the messages
// replyOrCitesNote tells the model about, for a caller that words it itself
// (a bot room names each message's author; "your earlier message" is wrong
// for every member but one).
func QuotesOf(meta *jsonx.Object) []Quote {
	if meta == nil {
		return nil
	}
	reply, hasReply := quoteOf(meta.Val("replyTo"), "excerpt", "assistant")
	role := "assistant"
	if hasReply {
		role = reply.Role
	}
	var cites []Quote
	noted := false
	arr, _ := meta.Val("cites").([]any)
	for _, v := range arr {
		if q, ok := quoteOf(v, "text", role); ok && q.Text != "" {
			noted = noted || q.Note != ""
			cites = append(cites, q)
		}
	}
	switch {
	case len(cites) > 1 || noted:
		return cites
	case hasReply:
		return []Quote{reply}
	}
	return nil
}

func quoteOf(v any, textKey, role string) (Quote, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return Quote{}, false
	}
	str := func(k string) string {
		s, _ := o.Val(k).(string)
		return jsonx.TrimJS(s)
	}
	q := Quote{MessageID: str("messageId"), Role: role, Note: str("note")}
	if q.MessageID == "" || utf16Len(q.MessageID) > 200 || strings.HasPrefix(q.MessageID, "optimistic-") {
		return Quote{}, false
	}
	if r := str("role"); r == "user" || r == "assistant" {
		q.Role = r
	}
	if r := []rune(q.Note); len(r) > citeNoteMax {
		q.Note = string(r[:citeNoteMax])
	}
	raw, _ := o.Val(textKey).(string)
	if q.Text, ok = replyExcerpt(raw); !ok {
		// An excerpt JavaScript would cut inside an emoji: cut it here.
		q.Text = strings.Join(strings.Fields(strings.ToValidUTF8(raw, "")), " ")
		if r := []rune(q.Text); len(r) > replyExcerptMax {
			q.Text = string(r[:replyExcerptMax-1]) + "…"
		}
	}
	return q, true
}
