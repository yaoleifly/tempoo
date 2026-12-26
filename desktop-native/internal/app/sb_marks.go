package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A row's star and pin take a click, which takes the mark off, and the open
// chat's title strip has a star (and, in the project sidebar, a pin) to
// switch on or off, so neither needs the row's long menu (Discord: Been).

// sbMarkButton draws a row's mark as a button. It gives the icon, for the
// row's light, and whether it was clicked; hovered, the mark is at full ink.
func sbMarkButton(c *ui.Context, key string, icon *ui.SVG, size float32, ink, hot ui.Color, tip string) (sbInk, bool) {
	b := ui.ButtonBase(c.Key(key)).Size(size+3, size+3).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).Margin(-1.5).Label(tip).Tooltip(tip)
	if b.Hovered() {
		ink = hot
	}
	ink = fadeColor(b, fgKey{}, ink, hoverDuration)
	var el ui.Element
	b.Children(func() {
		el = ui.Icon(c, icon).Size(size, size).TextColor(ink)
	})
	return sbInk{el, ink}, b.Clicked()
}

// sbStarMark is a favourite row's star: a click unfavourites it.
func (a *App) sbStarMark(c *ui.Context, id string, size float32) (sbInk, bool) {
	m, clicked := sbMarkButton(c, "sb-star", sbIStarFill, size, sbAmber.Alpha(0.5), sbAmber,
		i18n.T("sidebar.contextMenu.unfavorite", "Remove from Favorites"))
	if clicked {
		a.sbToggleFavorite(id)
	}
	return m, clicked
}

// cvMark draws one of the open chat's marks: among the title strip's tools
// it has their box, icon and hover fill, so it stands level with the folder
// beside it (Discord: INNOKSADK); in the centred title it is a row's mark.
func (a *App) cvMark(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, ink, hot ui.Color, tip string) bool {
	l := a.cvMetaLook()
	if !l.strip {
		_, clicked := sbMarkButton(c, key, icon, 11, ink, hot, tip)
		return clicked
	}
	b := ui.ButtonBase(c.Key(key)).AlignItems(ui.Center).Shrink(0).Label(tip).Tooltip(tip)
	l.box(b, p, false)
	if b.Hovered() {
		ink = hot
	}
	ink = fadeColor(b, fgKey{}, ink, hoverDuration)
	b.Children(func() {
		ui.Icon(c, icon).Size(l.icon, l.icon).TextColor(ink)
	})
	return b.Clicked()
}

// cvMarks is the open chat's star, and its sidebar pin in the project
// sidebar, at the start of the title strip's meta row.
func (a *App) cvMarks(c *ui.Context, p *theme.Palette) {
	t := a.threadByID(a.current)
	if t == nil || t.IsIncognito || a.persThread(t.ID) {
		return
	}
	id := t.ID
	quiet, hot := p.MutedForeground.Alpha(0.6), p.Foreground
	icon, ink, tip := luStar, quiet, i18n.T("sidebar.contextMenu.favorite", "Add to Favorites")
	if t.IsFavorited {
		icon, ink, hot, tip = sbIStarFill, sbAmber.Alpha(0.6), sbAmber, i18n.T("sidebar.contextMenu.unfavorite", "Remove from Favorites")
	}
	if a.cvMark(c, p, "cv-star", icon, ink, hot, tip) {
		a.sbToggleFavorite(id)
	}
	if a.sidebarMode != "project" {
		return
	}
	pinned := t.SidebarPinSlot != nil
	free := a.sbFreePinSlot()
	if !pinned && free == 0 {
		return
	}
	icon, ink, hot, tip = sbIPin, quiet, p.Foreground, i18n.T("sidebar.pinned.pin", "Pin to sidebar")
	if pinned {
		icon, ink, hot, tip = sbIPinFill, p.Primary.Alpha(0.7), p.Primary, i18n.T("sidebar.pinned.unpin", "Unpin from sidebar")
	}
	if a.cvMark(c, p, "cv-pin", icon, ink, hot, tip) {
		if pinned {
			a.sbSetPin(id, 0)
		} else {
			a.sbSetPin(id, free)
		}
	}
}
