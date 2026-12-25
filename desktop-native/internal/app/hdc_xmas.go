package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The Christmas easter egg (chatview_christmas.go) in a herdr chat. Alma
// asks its own model for a marker; a herdr agent is Claude Code, Codex and
// the like, whose prompt Alma doesn't write, so a herdr chat snows when someone in it says Merry Christmas: the user, or
// the agent. The stocking, with the snow and music toggles, hangs under
// the first reply from the greeting on.

// hdcXmasGreetRe is a Christmas greeting, in the languages Alma speaks and
// a few more.
var hdcXmasGreetRe = lazyre.New(`(?i)\b(merry|happy)\s+(christmas|xmas|x-mas)\b|圣诞快乐|聖誕快樂|聖诞快乐|メリー\s*クリスマス|メリクリ|메리\s*크리스마스|feliz\s+navidad|joyeux\s+no[eë]l|frohe\s+weihnachten|buon\s+natale|feliz\s+natal|<!?--\s*christmas\s*-->|<span\s+christmas\s*/?>`)

// hdcXmasScan is a chat's scan, rerun only when its items change.
type hdcXmasScan struct {
	sig int
	on  bool   // someone said it
	at  string // the reply the stocking hangs under; "" until there is one
}

// hdcXmasSig changes when items do: their count and the last one's text.
func hdcXmasSig(items []herdr.ChatItem) int {
	sig := len(items)
	if n := len(items); n > 0 {
		sig = sig*31 + len(items[n-1].Text)
		if items[n-1].Streaming {
			sig = sig*31 + 1
		}
	}
	return sig
}

// hdcXmasFind is the scan: whether a user or agent text greets, and the
// first finished reply at or after the first greeting.
func hdcXmasFind(items []herdr.ChatItem) (on bool, at string) {
	for i := range items {
		it := &items[i]
		if it.Kind != herdr.KindUser && it.Kind != herdr.KindAssistant {
			continue
		}
		if !on && hdcXmasGreetRe.MatchString(it.Text) {
			on = true
		}
		if on && it.Kind == herdr.KindAssistant && !it.Streaming && strings.TrimSpace(it.Text) != "" {
			return true, it.ID
		}
	}
	return on, ""
}

// hdcXmasEffect scans the chat on screen (hdcChatView), keeping what it
// found under the pane's key for the window's snow, music and stocking.
func (a *App) hdcXmasEffect(ps *hdcPaneSt, items []herdr.ChatItem) {
	if !cvIsChristmasTime() {
		return
	}
	x := a.cvXmas()
	if x.hd == nil {
		x.hd = map[string]hdcXmasScan{}
	}
	sig := hdcXmasSig(items)
	if s, ok := x.hd[ps.key]; ok && s.sig == sig {
		return
	}
	on, at := hdcXmasFind(items)
	x.hd[ps.key] = hdcXmasScan{sig: sig, on: on, at: at}
}

// hdcXmasScanOf is the scan of the herdr chat the main area shows, if any.
func (a *App) hdcXmasScanOf() (hdcXmasScan, bool) {
	if !a.artHdMode() {
		return hdcXmasScan{}, false
	}
	sel := a.hdcSelection()
	if sel == nil {
		return hdcXmasScan{}, false
	}
	s, ok := a.cvXmas().hd[sel.HostID+":"+sel.Pane.ID]
	return s, ok
}

// hdcChristmasChat is cvChristmasThread for the herdr chat on screen.
func (a *App) hdcChristmasChat() bool {
	if !cvIsChristmasTime() {
		return false
	}
	s, _ := a.hdcXmasScanOf()
	return s.on
}

// hdcXmasStocking hangs the stocking under the reply id, when it is the
// one the scan picked.
func (a *App) hdcXmasStocking(c *ui.Context, ps *hdcPaneSt, id string) {
	if id == "" || !cvIsChristmasTime() {
		return
	}
	if s := a.cvXmas().hd[ps.key]; s.on && s.at == id {
		a.cvChristmasControl(c, "hd-"+ps.key+"-"+id)
	}
}
