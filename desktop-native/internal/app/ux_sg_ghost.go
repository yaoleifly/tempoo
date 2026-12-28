package app

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// The first quick reply suggestion is also the empty composer's
// placeholder, and Tab puts it in the field to send or change, as Codex
// shows its next step in the message box (Discord: JoeyBase). The others
// are chips over the composer. The first was one of them too, the same
// words twice an inch apart (X: @eiyuuzaki2333); it is one now only while
// the box can't show it.

// sgGhost is the suggestion an empty composer on key offers, or "".
func (a *App) sgGhost(key, text string) string {
	if strings.TrimSpace(text) != "" || a.cmp.submitting {
		return ""
	}
	return a.sgFirst(key)
}

// sgFirst is the suggestion that is the box's rather than a chip, typed
// over or not: a chip that came with the first letter would push the chat
// up as one types.
func (a *App) sgFirst(key string) string {
	if key == "" || key != a.current || a.ux34DockBuilding() || a.ux64CanEnterContinue(key, "") {
		return "" // the side chat's box and a failed turn's say something else
	}
	if v, ok := a.settingAt("chat.autoSuggestions.enabled").(bool); ok && !v {
		return ""
	}
	if a.msgEditing(key) != "" || len(a.cmp.atts[key]) > 0 || a.x1QuoteFor(key) {
		return ""
	}
	list := a.msgSuggestionList(a.state(key))
	if len(list) == 0 {
		return ""
	}
	return strings.TrimSpace(msgPlainInline(list[0]))
}

// sgPlaceholder shows the suggestion, with the key that takes it.
func (a *App) sgPlaceholder(ph, key string) string {
	if g := a.sgGhost(key, a.draft[key]); g != "" {
		return g + "   Tab ⇥"
	}
	return ph
}

// sgTabKey takes Tab on the empty composer: the suggestion becomes its text.
func (a *App) sgTabKey(key string, k ui.TextKey) bool {
	if k.Key != ui.KeyTab || k.Mods != 0 {
		return false
	}
	g := a.sgGhost(key, k.Text())
	if g == "" {
		return false
	}
	k.SetText(g)
	a.draft[key] = g
	a.cmp.caret, a.cmp.caretKey = utf8.RuneCountInString(g), key
	a.update(func() {})
	return true
}
