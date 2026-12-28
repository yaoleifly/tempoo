package app

// A chat row's hover buttons (Discord: xiaoyumuxi), at the row's end in the
// place of its time, as Alma's thread rows have them. A main chat offers
// what is done to one all day: Later, with its times, and Done
// (hds_done.go); Archive and Delete… are in its menu. A chat under another,
// and every chat of a computer whose Alma keeps no Done, has Archive and
// Delete, which do what the menu's do; Delete still asks first, with its
// "Also delete the session" box.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsRowActsShown: the buttons stand in for a settled row's time (or its
// done dot) while it is hovered; a working or waiting row keeps its status,
// as Alma's running thread keeps its spinner.
func (a *App) hdsRowActsShown(sel hdsSel, cv herdr.Conversation, hov, inSplit bool, acc string) bool {
	if !hov || inSplit || a.hds.drag != nil || sel.Host == nil || cv.Pane.ID == "" || a.hds.deleting[cv.Pane.ID] ||
		!sel.State.CanArchive && !hdsRowSettles(sel, cv) {
		return false
	}
	return acc == "time" || acc == string(herdr.StatusDone)
}

// hdsRowSettles: cv's buttons are Later and Done.
func hdsRowSettles(sel hdsSel, cv herdr.Conversation) bool {
	return sel.State.DoneTabs != nil && cv.Tab.ID != "" && cv.Under == "" && hdsIsLead(cv)
}

// hdsLaterMenuOf: the clock at cv's row's end has its times open, so the
// buttons stay under them.
func (a *App) hdsLaterMenuOf(cv herdr.Conversation) bool {
	m := a.hds.ctxMenu
	return m != nil && m.laterOnly && m.laterTabID == cv.Tab.ID && hdsIsLead(cv)
}

// hdsRowActions draws the buttons and reports a click, so the row under
// them does not open.
func (a *App) hdsRowActions(c *ui.Context, p *theme.Palette, sel hdsSel, cv herdr.Conversation) (clicked bool) {
	if hdsRowSettles(sel, cv) {
		return a.hdsRowSettle(c, p, sel, cv)
	}
	ui.Row(c.Key("row-acts")).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		if pane := hdsArchivablePane(sel.State.Snapshot, cv.Tab.ID); pane != "" {
			lbl := i18n.T("herdr.menu.archive", "Archive")
			b := ui.ButtonBase(c.Key("hdsArchive")).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
			mpFadePresence(b, rowDuration)
			col := p.MutedForeground.Alpha(0.4)
			if b.Hovered() {
				col = p.Foreground.Alpha(0.75)
			}
			col = fadeColor(b, mpDelFgKey{}, col, rowDuration)
			b.Children(func() { ui.Icon(c, sbIArchive).Size(13, 13).TextColor(col) })
			if b.Clicked() {
				clicked = true
				a.hdsArchivePane(sel, pane)
			}
		}
		lbl := i18n.T("common.delete", "Delete")
		b := ui.ButtonBase(c.Key("hdsDel")).Height(22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).PaddingX(3.25).Label(lbl).Tooltip(lbl)
		mpFadePresence(b, rowDuration)
		col := p.MutedForeground.Alpha(0.4)
		if b.Hovered() {
			col = p.Destructive.Alpha(0.75)
		}
		col = fadeColor(b, mpDelFgKey{}, col, rowDuration)
		b.Children(func() { ui.Icon(c, luCircleX).Size(14, 14).TextColor(col) })
		if b.Clicked() {
			clicked = true
			a.hdsAsk(&hdsPending{kind: "deleteChat", tab: cv.Tab, pane: cv.Pane, host: sel.Host.ID})
		}
	})
	return clicked
}

// hdsRowSettle draws Later and Done.
func (a *App) hdsRowSettle(c *ui.Context, p *theme.Palette, sel hdsSel, cv herdr.Conversation) (clicked bool) {
	btn := func(key, lbl string, icon *ui.SVG, on bool) ui.Element {
		b := ui.ButtonBase(c.Key(key)).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
		mpFadePresence(b, rowDuration)
		col := p.MutedForeground.Alpha(0.5)
		if b.Hovered() || on {
			col = p.Foreground.Alpha(0.8)
		}
		col = fadeColor(b, mpDelFgKey{}, col, rowDuration)
		b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(col) })
		return b
	}
	ui.Row(c.Key("row-acts")).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		if b := btn("hdsLater", i18n.T("herdr.later.menu", "Later"), sbIClock, a.hdsLaterMenuOf(cv)); b.Clicked() {
			clicked = true
			t, r := cv.Tab, b.Bounds()
			a.hdsOpenCtx(&hdsCtxMenu{host: sel.Host.ID, tab: &t, laterTabID: t.ID, laterOnly: true, x: r.X, y: r.Y + r.H + 4})
		}
		if hdsCanDone(sel, cv) {
			if btn("hdsDone", hdsDoneLabel(), sbICircleCheck, false).Clicked() {
				clicked = true
				a.hdsSetDone(sel, cv.Tab.ID, true)
			}
		}
	})
	return clicked
}
