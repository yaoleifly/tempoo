package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Two ways to copy with the pointer alone, both off until turned on in
// Settings → Chat (X: @OipsAnthony): what a drag or a double click selects
// is copied as the button is let go, in chats and both terminals
// (chat.copyOnSelect), and a click on inline code copies it
// (chat.clickCodeToCopy), with Cmd/Ctrl-click opening the file or the
// address the code names.

// chatPointerSetting is a switch of Settings → Chat about this computer's
// pointer: another computer's chats, shown here, follow it too, and so
// does a computer that is only a client.
func (a *App) chatPointerSetting(key string) bool {
	chat, _ := a.rcRoot().localTree()["chat"].(map[string]any)
	return truthy(chat[key])
}

func (a *App) copiesOnSelect() bool { return a.chatPointerSetting("copyOnSelect") }

// codeClicks is markdown.Options.CodeClick: codeClick with the setting on.
func (a *App) codeClicks() func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool) {
	if !a.chatPointerSetting("clickCodeToCopy") {
		return nil
	}
	return a.codeClick
}

// codeClick takes a click on inline code, dest being what the code links
// to ("" for nothing): it copies the code. A click with Cmd/Ctrl held is
// left to the link, which opens as a plain click opens it without the
// setting. So is every click on code that is a web link's label, which
// says nothing of where it goes.
func (a *App) codeClick(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool) {
	web := codeWebDest(dest)
	if mods&(ui.Super|ui.Ctrl) != 0 {
		if !web { // on a web address they pick the browser (mxOpenHTTP)
			mods &^= ui.Super | ui.Ctrl
		}
		return mods, false
	}
	code = strings.TrimSpace(code)
	if code == "" || web && !strings.HasSuffix(strings.TrimRight(dest, "/"), strings.TrimRight(code, "/")) {
		return mods, false
	}
	c.WriteClipboard(code)
	a.showToast(i18n.T("common.copied", "Copied"))
	return mods, true
}

func codeWebDest(dest string) bool {
	low := strings.ToLower(strings.TrimSpace(dest))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}
