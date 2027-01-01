package app

// The browser tab strip's menus and chips as PreviewContainer.tsx sizes
// them: the tab menu is ContextMenuContent min-w-48 (content-sized, 156 at
// least), the plus menu w-48 (156), the "Open in environment" submenu
// ContextMenuSubContent min-w-44 max-w-64 (143 … 208, content-sized) and
// animates in and out as Radix sub content does; a pinned tab's pin is
// its unpin button.

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	bzMenuMinW   = 156                                                   // min-w-48 / w-48
	bzSubMinW    = 143                                                   // min-w-44
	bzSubMaxW    = 208                                                   // max-w-64
	bzMenuChrome = menuPanelPad*2 + menuPanelBorder*2 + sbMenuWidthSlack // menuPanel Padding(4) + 1px border + slack
	bzItemPadX   = sbMenuItemPadX * 2                                    // px-2
	bzBarCompact = 390                                                   // @max-[30rem]: the address row takes its own line
)

func bzTextW(c *ui.Context, s string) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: s, Size: textSm})
	return w
}

// bzTabMenuW is the tab menu's width: its widest row, 156 at least; the
// plus menu (t == nil) is w-48.
func (a *App) bzTabMenuW(c *ui.Context, t *bpTab) float32 {
	if t == nil {
		return bzMenuMinW
	}
	pin := i18n.T("artifactsUi.pinTab", "Pin tab")
	if t.pinned {
		pin = i18n.T("artifactsUi.unpinTab", "Unpin tab")
	}
	sub := i18n.T("artifactsUi.envOpenIn", "Open in environment")
	if t.url == "" {
		sub = i18n.T("artifactsUi.envSwitchTo", "Switch environment")
	}
	icon := float32(14 + 6.5)
	w := max(bzTextW(c, pin), bzTextW(c, i18n.T("artifactsUi.closeTab", "Close tab"))) + icon
	w = max(w, bzTextW(c, sub)+icon+6.5+13) // the nowrap trigger and its chevron
	return max(bzMenuMinW, float32(int(w+bzItemPadX+bzMenuChrome+.999)))
}

// bzSubMenuW is the submenu's width: its widest row in 143 … 208.
func (a *App) bzSubMenuW(c *ui.Context, t *bpTab, envs []bpEnv) float32 {
	w := bzTextW(c, i18n.T("artifactsUi.envNewEllipsis", "New environment…")) + 14 + 6.5
	cur := ""
	if t != nil {
		cur = t.envID
	}
	if t == nil || cur != "" {
		w = max(w, bzTextW(c, i18n.T("artifactsUi.envDefault", "Default"))+6.5+6.5)
	}
	for _, e := range envs {
		if t != nil && e.ID == cur {
			continue
		}
		w = max(w, bzTextW(c, e.Name)+6.5+6.5)
	}
	return min(bzSubMaxW, max(bzSubMinW, float32(int(w+bzItemPadX+bzMenuChrome+.999))))
}

// bzSubShown runs the submenu's presence: built while open and while it
// plays its exit.
func (a *App) bzSubShown(open bool) bool { return a.bzS().subPres.shown(open) }

// bzSubMotion is the sub content's animate-in / animate-out: zoom from
// its anchor corner, sliding in from the side it opens on.
func (a *App) bzSubMotion(panel ui.Element, open, left bool) {
	if left {
		a.bzS().subPres.radix(panel, open, slide, 0, 1, 0)
		return
	}
	a.bzS().subPres.radix(panel, open, -slide, 0, 0, 0)
}

// bzUnpinBtn is a pinned tab's pin: a size-4 button, muted-foreground/70,
// hover:bg-muted hover:text-foreground, that unpins the tab.
func (a *App) bzUnpinBtn(c *ui.Context, p *theme.Palette, wsID string, w *bpWs, t *bpTab) {
	label := i18n.T("artifactsUi.unpinTab", "Unpin tab")
	bt := ui.ButtonBase(c.Key("unpin")).Size(13, 13).Shrink(0).Radius(3.25).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label)
	fg := p.MutedForeground.Alpha(0.7)
	if bt.Hovered() {
		bt.Background(p.Muted)
		fg = p.Foreground
	}
	bt.Transition(colorFade(hoverDuration))
	if bt.Clicked() {
		a.bpSetPinned(w, wsID, t, false)
	}
	bt.Children(func() {
		ui.Icon(c, bpIPin).Size(8.125, 8.125).TextColor(fadeColor(bt, "fg", fg, hoverDuration)) // size-2.5
	})
}

// bzPlusHover is the plus button's hover:bg-muted/60 hover:text-foreground;
// it returns the icon's colour.
func bzPlusHover(plus ui.Element, p *theme.Palette) ui.Color {
	if !plus.Hovered() {
		return p.MutedForeground
	}
	plus.Background(p.Muted.Alpha(0.6))
	return p.Foreground
}

// adaptiveTabCap computes the per-tab max width for a "tabs make room" strip:
// tabs sit at their natural width up to maxW when there is space, flex-shrink
// smoothly down to minW so every tab stays visible together without overflow,
// and give the active/hovered tab a gentle width boost to display its title
// and close button. overflow is true only when even minW exceeds stripW.
func adaptiveTabCap(stripW float32, count int, minW, maxW, gap float32, boosted bool) (capW float32, overflow bool) {
	if count <= 0 || stripW <= 0 {
		return maxW, false
	}
	n := float32(count)
	gaps := gap * max(0, n-1)
	avail := (stripW - gaps) / n
	if avail >= maxW {
		return maxW, false
	}
	if avail < minW {
		if boosted {
			return min(maxW, minW+28), true
		}
		return minW, true
	}
	if count > 1 {
		// Reserve one boosted (active) tab's extra room from the remaining
		// tabs' budget so all n tabs still fit inside stripW without clipping.
		maxBoost := stripW - gaps - avail - (n-1)*minW
		boost := min(min(float32(28), maxW-avail), maxBoost)
		if boost > 0 {
			if boosted {
				return avail + boost, false
			}
			return (stripW - gaps - (avail + boost)) / (n - 1), false
		}
	}
	return avail, false
}
