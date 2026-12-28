package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Find in an agent's chat: ⌘F over a herdr chat shows the thread's find
// bar (ux12_find.go) on the agent's conversation, what the user said and
// what the agent answered. It counts and marks the matches, and Enter /
// Shift+Enter step through them, scrolling each into view.

// hdcFindKey is the find state's thread for the pane.
func hdcFindKey(ps *hdcPaneSt) string { return "hdc:" + ps.key }

// hdcFindText is what the bar searches in an item: the text its bubble or
// reply shows; nothing for steps, notices and the like.
func hdcFindText(it *herdr.ChatItem) string {
	switch it.Kind {
	case herdr.KindUser:
		if relayNoteOf(it.Text) != nil { // relay_note.go: a folded pill
			return ""
		}
		return hdcUserText(it.Text)
	case herdr.KindAssistant:
		return it.Text
	}
	return ""
}

func hdcFindSig(key, q string, items []herdr.ChatItem) string {
	var b strings.Builder
	b.WriteString(key)
	b.WriteByte(0)
	b.WriteString(q)
	for i := range items {
		b.WriteByte(0)
		b.WriteString(items[i].ID)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(items[i].Text)))
	}
	return b.String()
}

// hdcFindUpdate counts the matches in items when they may have changed.
func (a *App) hdcFindUpdate(ps *hdcPaneSt, items []herdr.ChatItem) {
	f := &a.find
	q := strings.TrimSpace(f.query)
	sig := hdcFindSig(hdcFindKey(ps), q, items)
	if sig == f.sig {
		return
	}
	queryChanged := q != f.lastQ
	f.sig, f.lastQ = sig, q
	f.bases, f.next = map[string]int{}, map[string]int{}
	var prev findHit
	if f.idx >= 0 && f.idx < len(f.hits) {
		prev = f.hits[f.idx]
	}
	f.hits = f.hits[:0]
	if q == "" {
		f.idx = 0
		return
	}
	for i := range items {
		for k := range findRanges(hdcFindText(&items[i]), q) {
			f.hits = append(f.hits, findHit{row: i, id: items[i].ID, occ: k})
		}
	}
	if !queryChanged {
		// The agent wrote more: stay on the same match.
		for i, h := range f.hits {
			if h.id == prev.id && h.occ == prev.occ {
				f.idx = i
				return
			}
		}
	}
	// A chat is read from its end: at the end, the search starts at the
	// latest match; scrolled up, at the first.
	f.idx = 0
	if ps.atBottom && len(f.hits) > 0 {
		f.idx = len(f.hits) - 1
	}
	a.hdcFindReveal(ps)
}

// hdcFindReveal scrolls the current match into view as its paragraph
// builds, and lets the chat stop following its end so it stays there.
func (a *App) hdcFindReveal(ps *hdcPaneSt) {
	if len(a.find.hits) == 0 {
		return
	}
	a.find.reveal = true
	ps.following = false
}

func (a *App) hdcFindStep(ps *hdcPaneSt, d int) {
	f := &a.find
	n := len(f.hits)
	if n == 0 {
		return
	}
	f.idx = ((f.idx+d)%n + n) % n
	a.hdcFindReveal(ps)
}

// hdcFindBar is the bar over the agent's chat.
func (a *App) hdcFindBar(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, items []herdr.ChatItem) {
	f := &a.find
	f.hdcNow = ps
	key := hdcFindKey(ps)
	if !f.open {
		f.thread = key
		return
	}
	if f.thread != key {
		if f.thread != "" {
			a.findClose()
		}
		f.thread = key
		if !f.open {
			return
		}
	}
	f.dark = p.Dark
	a.hdcFindUpdate(ps, items)
	f.notePop()
	a.findBarView(c, p, 39 /* the messages' right edge */, i18n.T("herdr.chat.find", "Find in chat"), func(d int) { a.hdcFindStep(ps, d) })
}

// hdcFindFrame, at the end of a frame, remembers whether an agent's chat
// was built in it, for ⌘F in the next.
func (a *App) hdcFindFrame() {
	f := &a.find
	f.hdcLast, f.hdcNow = f.hdcNow, nil
	if f.hdcLast == nil && f.open && strings.HasPrefix(f.thread, "hdc:") {
		a.findClose()
		f.thread = ""
	}
}

// hdcFindRoom is the room the bar takes over the chat's top while it is
// open, so the first message is not under it.
func (a *App) hdcFindRoom(ps *hdcPaneSt) float32 {
	if a.find.open && a.find.thread == hdcFindKey(ps) {
		return 39
	}
	return 0
}
