package app

// fa7: retro-theme pixel residuals against Electron 8a708b01.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// fa7RetroListGap is the extra breath above a thread's first message
// under the retro themes: win98.css shrinks .main-titlebar-frame to 31px
// but Chat.tsx's 20px top spacer keeps its full height, so Electron's
// first bubble sits 8px lower under the 31px band than the modern lift
// (topBarH) leaves it here.
func (a *App) fa7RetroListGap(c *ui.Context, ts *threadState) {
	if !w3On() || a.qwQuickChat() || ts == nil || ts.id != a.current {
		return
	}
	ui.Box(c.Key("fa7-retro-gap")).Height(fa7RetroGap).Shrink(0)
}

const fa7RetroGap = 8

// fa7RetroSubmit is win98.css's .prompt-submit-button under the retro
// themes: the theme's ordinary bevelled button (raised silver under 98,
// the gradient pill-less button under XP and Longhorn), the glyph in the
// window ink. Streaming keeps its destructive glyph; a disabled send keeps
// the muted one. Returns bg and fg unchanged outside the retro themes.
func fa7RetroSubmit(b ui.Element, status string, disabled, hovered bool, bg, fg ui.Color) (ui.Color, ui.Color) {
	if !w3On() {
		return bg, fg
	}
	ink := w3Button(b, btnOutline, hovered, b.Pressed() && !disabled, fg)
	bg = ui.Transparent
	if w3Cur.poi != nil {
		// POI's button says its state with the accent, the stop glyph too.
		bg, ink = w3Cur.poi.button(hovered && !disabled, b.Pressed() && !disabled)
		if !disabled {
			fg = ink
		}
		return bg, fg
	}
	if w3Cur.name == "win98" {
		bg = w3Cur.t.surface
	}
	if status != "streaming" && !disabled {
		fg = ink
	}
	return bg, fg
}

// fa7RetroHeroForm is the hero composer's bg-muted/40 wrapper, which the
// retro sheets leave in place once w3Composer has dropped the form's card.
func fa7RetroHeroForm(form ui.Element, p *theme.Palette, home bool) {
	if !w3On() || !home {
		return
	}
	form.Background(p.Muted.Alpha(0.4))
}
