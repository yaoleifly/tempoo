package app

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// kbLabel is how a binding reads where Alma shows it (tooltips, the
// palette): on macOS the modifier glyphs in Apple's order, ⌃⌥⇧⌘, with no
// separators, and its key glyphs; elsewhere Ctrl+Alt+Shift+Win+Key. A
// binding that doesn't parse reads as it is stored.
func kbLabel(v string) string { return kbLabelFor(runtime.GOOS, v) }

func kbLabelFor(goos, v string) string {
	mods, key, ok := kbSParse(v)
	if !ok {
		return v
	}
	name := kbSKeyNames[key]
	mac := goos == "darwin"
	if g, ok := kbKeyGlyphs[name]; ok {
		name = g
	}
	if !mac {
		if g, ok := kbPcKeyNames[name]; ok { // the names printed on the keys
			name = g
		}
	}
	if mac {
		if g, ok := kbMacKeyGlyphs[name]; ok {
			name = g
		}
		var b strings.Builder
		for _, m := range [...]struct {
			mod   ui.Modifiers
			glyph string
		}{{ui.Ctrl, "⌃"}, {ui.Alt, "⌥"}, {ui.Shift, "⇧"}, {ui.Super, "⌘"}} {
			if mods&m.mod != 0 {
				b.WriteString(m.glyph)
			}
		}
		return b.String() + name
	}
	var parts []string
	if mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if mods&ui.Super != 0 {
		if goos == "windows" {
			parts = append(parts, "Win")
		} else {
			parts = append(parts, "Super")
		}
	}
	return strings.Join(append(parts, name), "+")
}

// kbKeyGlyphs are the key names every platform shows shorter.
var kbKeyGlyphs = map[string]string{
	"ArrowUp": "↑", "ArrowDown": "↓", "ArrowLeft": "←", "ArrowRight": "→", "Escape": "Esc",
}

// kbPcKeyNames are the keys Windows and Linux spell as their keycaps do,
// not as KeyboardEvent.key runs them together.
var kbPcKeyNames = map[string]string{
	"PageUp": "PgUp", "PageDown": "PgDn", "ContextMenu": "Menu",
}

// kbMacKeyGlyphs are the keys macOS menus draw as glyphs.
var kbMacKeyGlyphs = map[string]string{
	"Enter": "↩", "Backspace": "⌫", "Delete": "⌦", "Tab": "⇥", "Esc": "⎋",
	"PageUp": "⇞", "PageDown": "⇟", "Home": "↖", "End": "↘", "Space": "Space",
}

// kbTipKeys is binding id's keys as a tooltip shows them, "" when it is
// cleared: every button whose action has a shortcut names it in its tip
// (Discord: humorce).
func (a *App) kbTipKeys(id string) string {
	if v, ok := a.palBinding(id); ok {
		return kbLabel(v)
	}
	return ""
}

// tipText is a tooltip's label, then keys in a keycap when there are any.
func tipText(c *ui.Context, p *theme.Palette, label, keys string) {
	if keys == "" {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
		return
	}
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
		ui.Column(c).Padding(1.625, 4.875).Radius(radiusXs).Background(p.Muted.Alpha(.5)).Children(func() {
			ui.Text(c, keys).Font(theme.FontMono).FontSize(13 * 2 / 3.0).LineHeight(1.3).TextColor(p.MutedForeground).NoWrap()
		})
	})
}

// kbKeycap draws binding id as a palette row's keycap, nothing when it is
// cleared.
func (a *App) kbKeycap(c *ui.Context, p *theme.Palette, id string) {
	v, ok := a.palBinding(id)
	if !ok {
		return
	}
	keycap(c, kbLabel(v), p.MutedForeground.Alpha(0.8), p.Muted.Alpha(0.5))
}

// keycap draws keys, as kbLabel spells them, on a key's ground.
func keycap(c *ui.Context, keys string, fg, bg ui.Color) {
	ui.Text(c, keys).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap().
		Padding(1.625, 4.875).Radius(radiusXs).Background(bg).Shrink(0)
}

// palKeyOf is the binding a palette item runs, "" for none.
var palKeyOf = map[string]string{
	"action:new-chat":       "newChatThread",
	"action:retry-turn":     "retryTurn",
	"action:quick-chat":     "quickChat",
	"action:find-file":      "filePicker",
	"action:project-search": "projectSearch",
	"action:choose-theme":   "themePicker",
	"general.theme":         "cycleTheme",
	"usage":                 "openUsage",
}
