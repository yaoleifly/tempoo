package app

// The translate button's menu, under a reply: how agent replies are shown
// (original, translation or bilingual) and the language they are translated
// into. The button used to step through the three modes, with nothing
// telling which came next. The choice is the setting's, so it is every
// reply's, and Settings → Chat shows the same one.

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	ltMenuID   = "lt-menu"
	ltMenuW    = 208
	ltMenuSubW = 156
	ltMenuGap  = 4
)

// ltMenuState is the one menu of a window: key is the reply it belongs to,
// kept while the menu leaves.
type ltMenuState struct {
	open   bool
	key    string
	pres   presence
	x, y   float32 // where it stands, kept while it leaves: the reply under it reflows
	ox, oy float32
	sub    string
	coyote subCoyoteState
	frame  int // the store's, when it was last built
}

// ltMenuOpen reports whether the reply key's menu is open: its toolbar stays
// though the pointer is on the menu.
func (a *App) ltMenuOpen(key string) bool {
	m := &a.lt().menu
	return m.open && m.key == key
}

// ltMenuFrame begins a frame: a menu whose reply left the screen (scrolled
// away, another chat) is closed, not waiting there for its return.
func (st *ltStore) ltMenuFrame() {
	if m := &st.menu; m.key != "" && m.frame < st.frame-3 {
		*m = ltMenuState{}
		m1SubReset(ltMenuID)
	}
}

// ltButton is the toolbar's translate button and its menu; key is the reply's.
func (a *App) ltButton(c *ui.Context, p *theme.Palette, btn ghostIcon, key string) {
	m := &a.lt().menu
	mode := a.ltMode()
	open := a.ltMenuOpen(key)
	b := btn
	if mode != ltOriginal {
		b.fg = p.Primary
	}
	b.noTip = open
	el := b.build(c.Key("lt-btn"), p, msgIcLanguages, i18n.T("liveTranslate.title", "Live translation")+": "+ltModeLabel(mode))
	if open && !el.Hovered() {
		el.Background(p.Muted.Alpha(.5))
	}
	if el.Clicked() {
		if m.key != key {
			*m = ltMenuState{key: key} // another reply's may still be leaving
			m1SubReset(ltMenuID)
		}
		m.open = !open
	}
	if m.key == key {
		a.ltMenu(c, p, m, el)
	}
}

// ltMenuPlace is where a w×h menu stands for the button at in a ww×wh
// window: under it, or over it where it fits better, with (ox, oy) the
// point it grows from.
func ltMenuPlace(ww, wh float32, at ui.Rect, w, h float32) (x, y, ox, oy float32) {
	below, above := wh-(at.Y+at.H)-ltMenuGap-mrCtxPad, at.Y-ltMenuGap-mrCtxPad
	y = at.Y + at.H + ltMenuGap
	if below < h && above > below {
		y, oy = at.Y-ltMenuGap-h, 1
	}
	y = max(mrCtxPad, min(y, wh-h-mrCtxPad))
	x = max(mrCtxPad, min(at.X, ww-w-mrCtxPad))
	ox = max(0, min((at.X+at.W/2-x)/w, 1))
	return float32(math.Round(float64(x))), float32(math.Round(float64(y))), ox, oy
}

func (a *App) ltMenu(c *ui.Context, p *theme.Palette, m *ltMenuState, anchor ui.Element) {
	if !m.open && !m.pres.was && !m.pres.leaving {
		*m = ltMenuState{}
		m1SubReset(ltMenuID)
		return
	}
	m.frame = a.lt().frame
	at := anchor.Bounds()
	ui.Overlay(c, func() {
		ww, wh := c.Size()
		open := m.open
		panel := ctxMenuPanel(c, ltMenuID+m.key, p, ltMenuW).Absolute().Role(ui.RoleMenu)
		if h := panel.LayoutBounds().H; h > 0 {
			if open {
				m.x, m.y, m.ox, m.oy = ltMenuPlace(ww, wh, at, ltMenuW, h)
			}
			m.pres.shown(open)
			dy := float32(-slide)
			if m.oy == 1 {
				dy = slide
			}
			m.pres.menuPop(panel, open, 0, dy, m.ox, m.oy)
		} else {
			// Laid out unseen first: which way it opens takes its height.
			panel.Opacity(0).PassThrough().IgnoreInput(true)
			c.AnimationFrame()
		}
		panel.Left(m.x).Top(m.y).FocusGroup(ui.Vertical)
		hover := m.coyote.over(c, panel, &m.sub)
		_, target := a.ltLangs()
		var subAt ui.Rect
		panel.Children(func() {
			cur := a.ltMode()
			for _, mode := range []string{ltOriginal, ltTranslation, ltBilingual} {
				if ltMenuChoice(c, p, mode, ltModeLabel(mode), mode == cur) && open {
					m.open = false
					if mode != cur {
						a.ltSetMode(mode)
					}
				}
			}
			hdsPopSep(c, p)
			b := sbMenuItemSingleLine(c, p, "target", nil, p.Foreground, i18n.T("liveTranslate.target", "Translate into"), p.Foreground, func() {
				ui.Text(c, ltTargetLabel(target)).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
				ui.Icon(c, sbIChevronRight).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
			}).Role(ui.RoleMenuItem)
			hover.trigger("target", b, open)
			if m.sub != "" {
				b.Background(p.Muted)
				subAt = b.Bounds()
			}
		})
		hover.rest(open)
		var sub ui.Element
		if open && m.sub != "" && subAt.W > 0 {
			x, y := m.x+ltMenuW-4, subAt.Y-menuPanelPad-menuPanelBorder
			sub = ctxMenuPanel(c, ltMenuID+"-sub", p, ltMenuSubW).Absolute().Left(x).Top(y).Role(ui.RoleMenu).FocusGroup(ui.Vertical)
			sub.Children(func() {
				for _, o := range ltTargets {
					if ltMenuChoice(c, p, o.value, o.label, o.value == target) {
						m.open = false
						a.ltSetTarget(o.value)
					}
				}
			})
			m1SubPlace(c, ltMenuID, m.sub, sub, subAt, x, y)
		} else {
			m1SubGone(ltMenuID)
		}
		hover.panel(sub)
		if open && panel.OverlayShortcut(0, ui.KeyEscape) {
			m.open = false
		}
		// A press on the button is the button's: its click closes it.
		if open && !anchor.Hovered() && panel.PressedOutside() && (sub == (ui.Element{}) || sub.PressedOutside()) {
			m.open = false
		}
	})
	if !m.open {
		m.sub = ""
		m.coyote.reset()
		c.AnimationFrame()
	}
}

// ltMenuChoice is one of a menu's choices, checked if on; it reports a click.
func ltMenuChoice(c *ui.Context, p *theme.Palette, key, label string, on bool) bool {
	var check func()
	if on {
		check = func() { ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground) }
	}
	return sbMenuItemSingleLine(c, p, key, nil, p.Foreground, label, p.Foreground, check).Role(ui.RoleMenuItemRadio).Checked(on).Clicked()
}

// ltTargetLabel is a target language in its own words.
func ltTargetLabel(code string) string {
	for _, o := range ltTargets {
		if o.value == code {
			return o.label
		}
	}
	return code
}
