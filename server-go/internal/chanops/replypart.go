package chanops

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ReplyPart follows the parts of a reply while a turn streams it. A bridge
// keeps the reply as one string, so a part that says nothing but NO_REPLY has
// to be known by where it starts: three of them went to a group as
// "NO_REPLYNO_REPLYNO_REPLY", and one in front of an answer went out with it
// (Discord: doraemon).
type ReplyPart struct {
	// before is the reply ahead of the part being written, text the part.
	before, text string
	message      string
}

// Add is reply with piece, more of the given message, at its end; starts says
// that piece opens a new part. A part that is only the sentinel stays out of
// the reply, unless there is nothing else in it: then the reply is that
// sentinel, and IsSilentReply knows it.
func (p *ReplyPart) Add(reply, message, piece string, starts bool) string {
	if reply != p.reply() { // the bridge has put another text in its place
		p.before, p.text = reply, ""
	}
	if starts || message != p.message {
		p.before, p.text = p.reply(), ""
		if IsSilentReply(p.before) {
			p.before = ""
		}
	}
	p.message = message
	p.text += piece
	return p.reply()
}

// AddFrame is reply with what a full message brings beyond the first counted
// bytes of its text; texts are its text parts.
func (p *ReplyPart) AddFrame(reply, message string, texts []string, counted int) string {
	at := 0
	for _, t := range texts {
		from := max(counted-at, 0)
		if from < len(t) {
			reply = p.Add(reply, message, t[from:], from == 0)
		}
		at += len(t)
	}
	return reply
}

func (p *ReplyPart) reply() string {
	if jsonx.TrimJS(p.before) != "" && IsSilentReply(p.text) {
		return p.before
	}
	return p.before + p.text
}

// JoinParts is a stored reply's text: its parts joined by "\n" and trimmed,
// without those that are only the sentinel. One that says nothing else is the
// sentinel.
func JoinParts(texts []string) string {
	kept, silent := make([]string, 0, len(texts)), ""
	for _, t := range texts {
		if IsSilentReply(t) {
			if silent == "" {
				silent = t
			}
			continue
		}
		kept = append(kept, t)
	}
	if text := jsonx.TrimJS(strings.Join(kept, "\n")); text != "" {
		return text
	}
	return jsonx.TrimJS(silent)
}
