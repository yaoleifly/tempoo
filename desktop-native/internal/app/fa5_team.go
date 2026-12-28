package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// fa5TeamDeep marks a Team page whose join link came from a deep link
// (TeamLanding's defaultLink): the name field takes the focus then, the
// link field otherwise.
var fa5TeamDeep = map[*cvTeamState]bool{}

// fa5TeamLang is the UI language the Team rows were last laid out in.
var fa5TeamLang = map[*cvTeamState]string{}

// fa5TeamLangCheck is TeamMessages' re-render on a language change: the
// day rules, "Used N tools" and the search summary follow the new language.
func (a *App) fa5TeamLangCheck(st *cvTeamState) {
	lang := i18n.Catalog()
	prev, seen := fa5TeamLang[st]
	fa5TeamLang[st] = lang
	if !seen || prev == lang {
		return
	}
	st.rowsDirty = true
	if st.searchOn && st.hitsQ != "" && !st.searchBusy {
		a.cvTeamSearch(st, st.hitsQ)
	}
}

// fa5TeamGhost is cvTeamGhostIcon with Button's separate aria-label and
// title, and its disabled state (disabled:opacity-50, no hover, no click).
func fa5TeamGhost(c *ui.Context, p *theme.Palette, icon *ui.SVG, label, tip string, size, iconPx float32, disabled bool) bool {
	b := ui.ButtonBase(c).Size(size, size).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(tip).Shrink(0).Disabled(disabled)
	fg := p.MutedForeground
	if b.Hovered() && !disabled {
		bg := hoverFill(p)
		b.Background(bg)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, icon).Size(iconPx, iconPx).TextColor(fg) })
	return b.Clicked() && !disabled
}
