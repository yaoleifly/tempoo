package app

// A conversation's link, as Codex copies a thread's deep link (X:
// @Xezn_w): Copy Link in a thread's menu puts alma://thread/<id> on the
// clipboard. Opened from anywhere (a browser, a note, a chat), the link
// brings Alma forward on that conversation (menusDeliverLink); pasted on
// its own into a composer, it goes in as the conversation's reference, the
// chip "@ Title" that Alma reads it by. A message's link
// (alma://thread/<id>/message/<slot>) opens on that message.

import (
	"net/url"
	"strings"
)

// sessionLink is a conversation's link.
func sessionLink(id string) string { return "alma://thread/" + a1EncodeSegment(id) }

// sessionLinkParse reads alma://thread/<id> or
// alma://thread/<id>/message/<slot>: the conversation and the message.
func sessionLinkParse(raw string) (id, slot string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (!strings.EqualFold(u.Scheme, "alma") && !strings.EqualFold(u.Scheme, "tempoo")) || u.Host != "thread" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", false
	}
	segs := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	switch {
	case len(segs) == 1:
	case len(segs) == 3 && segs[1] == "message" && segs[2] != "":
		if slot, err = url.PathUnescape(segs[2]); err != nil {
			return "", "", false
		}
	default:
		return "", "", false
	}
	if id, err = url.PathUnescape(segs[0]); err != nil || id == "" {
		return "", "", false
	}
	return id, slot, true
}

// sessionLinkCopy is Copy Link.
func (a *App) sessionLinkCopy(id string) { a.ux37Copy(sessionLink(id)) } // ux37_copy_thread.go

// sessionLinkOpen opens a conversation's link: the conversation, and the
// message when the link names one.
func (a *App) sessionLinkOpen(raw string) bool {
	id, slot, ok := sessionLinkParse(raw)
	if !ok {
		return false
	}
	a.srcJumpTo(id, slot) // src_overlays.go
	return true
}

// sessionLinkPaste turns a conversation's link, pasted on its own into
// key's composer, into the conversation's reference. A link to a
// conversation this list does not have stays text.
func (a *App) sessionLinkPaste(key, text string) bool {
	id, slot, ok := sessionLinkParse(text)
	if !ok {
		return false
	}
	t := a.threadByID(id)
	if t == nil {
		return false
	}
	uri := sessionLink(id)
	if slot != "" {
		uri += "/message/" + a1EncodeSegment(slot)
	}
	a.cmpRefInsertExternal(key, a.threadName(t), uri, true) // composer_refs.go
	return true
}
