package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// 1:1 alignment constants and hooks (the cg pass).

// The main window's message list padding, outside Quick Chat. Electron's
// Virtuoso scroller spans 275.75..1228 at 1280 wide (the pane's 9.75 inset
// on the left, the artifact rail's 52 on the right) and the rows add
// `px` 19.5 / 39 inside it: user bubbles end at 1189, assistant text runs
// 308.25..1176 (MessageContent px-4 = 13 each side).
const (
	cgListPadL float32 = 9.75
	cgListPadR float32 = 52
)

// cgToolbarPadL is the composer toolbar's left padding: PromptInputToolbar's
// p-1 (3.3 with the tools' -m-1/p-1) in the main window, QuickChat.tsx's
// `px-2 py-1` (3.2 more) in Quick Chat.
func (a *App) cgToolbarPadL(def float32) float32 {
	if a.qwQuickChat() {
		return def + 3.2
	}
	return def
}

// cgTlRight is the timeline rail's right inset: Chat.tsx's `right: 12px`,
// plus 1 because the Electron pane it is placed in ends 1 DIP short of the
// window edge (markers end at 1267, the card starts at 975, the selection
// bar's pill ends at 1267 in the 1280-wide references).
const cgTlRight = 13

// cgDocLang is the language the window's text is shaped in, as
// src/lib/i18n.ts documentLangFor sets <html lang>.
func cgDocLang() string {
	switch i18n.Language() {
	case "ja":
		return "ja"
	case "ko":
		return "ko"
	case "zh":
		return fxDocLang() // fx_locale.go: zh-TW for a traditional tag
	}
	return "en"
}

// cgDocFonts is index.css's --font-sans for :root:lang(zh-CN) / lang(ja):
// the system UI face for Latin, then a named CJK face for what it lacks.
// Without it Core Text falls back through the system font's own cascade,
// which draws Han and kana at 0.95em (no language) or 0.923em (ja) of the
// font size (10.5px kana measure 9.975 / 9.695 wide, Chromium's Hiragino
// Sans 10.5), so Japanese lines held a glyph more than Electron's and wrapped
// elsewhere (the sidebar's pin hint).
var cgDocFonts = map[string]string{
	"zh-CN": "system-ui, PingFang SC, Hiragino Sans GB, Microsoft YaHei UI, Microsoft YaHei, Noto Sans CJK SC, Noto Sans SC, Source Han Sans SC, WenQuanYi Micro Hei, sans-serif",
	"ja":    "system-ui, Hiragino Sans, Hiragino Kaku Gothic ProN, Yu Gothic UI, Meiryo, Noto Sans CJK JP, Noto Sans JP, Source Han Sans JP, sans-serif",
	"ko":    "system-ui, Apple SD Gothic Neo, Malgun Gothic, Noto Sans CJK KR, Noto Sans KR, Source Han Sans KR, sans-serif",
}

// cgDocRoot gives the window's root the document language and its font
// stack for CJK languages. English keeps the window's own (the system
// locale's), as before.
func cgDocRoot(e ui.Element) ui.Element { return cgDocRootFont(e, "") }

// cgDocRootFont is cgDocRoot with the User Interface font (ui.fontFamily,
// "" for none) ahead of the CJK stack, as the theme's font it would
// otherwise hide: with a Chinese or Japanese UI the stack is set on the
// root, so every text without its own font — the sidebar, the composer,
// the title bar, tool cards — took the system face and only messages
// (which name the theme's font) followed the setting. The stack still
// supplies what the chosen font lacks.
func cgDocRootFont(e ui.Element, font string) ui.Element {
	if lang, f := cgDocFont(font); f != "" {
		e.Lang(lang).Font(f)
	}
	return e
}

// Lines break between Korean words only in text marked Korean (mygo's keepHangulWords).
func cgKoreanRoot(e ui.Element) ui.Element {
	if cgDocLang() == "ko" {
		e.Lang("ko")
	}
	return e
}

// cgDocFont returns the document language and the root's font list for a
// CJK UI with font first; "" leaves the root's font to the theme.
func cgDocFont(font string) (lang, family string) {
	lang = cgDocLang()
	f := cgDocFonts[lang]
	if f == "" {
		return lang, ""
	}
	if font != "" {
		f = font + ", " + f
	}
	return lang, f
}
