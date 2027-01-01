package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A chat's permission mode (X: @LockUrLep, GitHub #438): whether Alma's own
// tools ask in this chat, as a coding agent's chat has it (hds_perm.go). Its
// shield stands in the composer's row, and nowhere else.

const cmpPermW = 236

// cmpPermModes are the choices, in the order of the agents' menus.
var cmpPermModes = []string{herdr.PermissionModeAsk, herdr.PermissionModeAuto, herdr.PermissionModeBypass}

func cmpPermDetail(mode string) string {
	switch mode {
	case herdr.PermissionModeBypass:
		return i18n.T("chat.toolPermission.bypassDetail", "Nothing asks in this chat")
	case herdr.PermissionModeAuto:
		return i18n.T("chat.toolPermission.autoDetail", "Only dangerous commands ask")
	}
	return i18n.T("chat.toolPermission.askDetail", "Tools ask before they run")
}

// cmpPermMode is the mode of key's chat; "" is the next new chat's.
func (a *App) cmpPermMode(key string) string {
	if key == "" && a.cmp.permPending != "" {
		return a.cmp.permPending
	}
	return a.cgModeOf(key)
}

// cmpPermAsks is whether a mode means anything in this chat: the server
// knows modes, and its tools can ask here.
func (a *App) cmpPermAsks(key string) bool {
	if ux34IsDraftKey(key) {
		return false // a side chat not started yet has no thread to set it on
	}
	if a.sb.toolModes == nil || a.settingAt("security.autoApproveToolRequests") == true {
		return false
	}
	if pr := a.tpProjectOf(key); pr != nil && a.tpTrusted(pr.ID) {
		return false
	}
	return a.sb.toolAsks[key]
}

// cmpPermWatch asks the server about a chat when its composer comes up, and
// again as its card opens: the answer turns with a setting or a trusted project.
func (a *App) cmpPermWatch(key string) {
	if a.client == nil || ux34IsDraftKey(key) {
		return
	}
	open := a.cmp.permP.open && a.cmp.permP.owner == key
	if a.cmp.permSeen == nil || a.cmp.permClient != a.client {
		a.cmp.permSeen, a.cmp.permClient = map[string]bool{}, a.client
	}
	was, seen := a.cmp.permSeen[key]
	if !seen || open && !was {
		a.cgLoad(a.client, key)
	}
	if !seen || open != was {
		a.cmp.permSeen[key] = open
	}
}

type cmpPermFg struct{}

// cmpPermAction is the shield and the card with the three modes. The shield
// alone says the mode, its words are the tooltip's. Hidden as a feature it
// still shows where a chat does not ask for everything.
func (a *App) cmpPermAction(c *ui.Context, p *theme.Palette, key string) {
	a.cmpPermWatch(key)
	h := &a.cmp.permP
	mode := a.cmpPermMode(key)
	if !a.cmpPermAsks(key) || mode == herdr.PermissionModeAsk && !a.featOn(featPermission) {
		if h.owner == key {
			h.open = false
		}
		return
	}
	mine := h.open && h.owner == key
	b := ui.ButtonBase(c.Key("cmp-perm")).Size(29.3, iconBtn).Radius(radiusMd).Shrink(0).
		Justify(ui.Center).AlignItems(ui.Center).Label(hdsPermTip(mode))
	if b.Hovered() || mine {
		b.Background(p.Muted)
	}
	b.Transition(colorFade(hoverDuration))
	a.mrTooltip(c, p, b, "perm|"+key, mrTop, 0, !mine, func() { mrTipText(c, p, hdsPermTip(mode)) })
	fg := fadeColor(b, cmpPermFg{}, hdsPermInk(p, mode, false), hoverDuration)
	b.Children(func() { ui.Icon(c, hdsPermIcon(mode)).Size(iconSize, iconSize).TextColor(fg).Shrink(0) })
	if b.Clicked() {
		if a.cmp.permSkipClick {
			a.cmp.permSkipClick = false
		} else {
			h.open = !h.open || h.owner != key
			h.owner = key
			h.gen++
		}
	}
	if h.owner != key {
		return // another composer's card (a side chat's, or the main thread's)
	}
	wasOpen := h.open
	h.top = true
	a.cmpCard(c, p, b, h, cmpPermW, 4, func(ui.Element) {
		cmpPermBody(c, p, mode, func(next string) {
			h.open = false
			h.gen++
			if key != "" {
				a.cgSetMode(key, next)
				return
			}
			a.cmp.permPending = next
			if next == a.cgModeOf("") {
				a.cmp.permPending = ""
			}
		})
	})
	if wasOpen && !h.open && b.Hovered() {
		// the press on the shield already closed it as an outside press
		a.cmp.permSkipClick = true
	}
}

// cmpPermBody is the three modes, drawn as the agents' menu draws its two.
func cmpPermBody(c *ui.Context, p *theme.Palette, current string, onPick func(mode string)) {
	ui.Column(c.Key("perm-pop")).FillWidth().Padding(4, 4).Gap(1).Children(func() {
		hdsSection(c, p, i18n.T("herdr.permission.title", "Permission mode"), 3.25)
		for _, mode := range cmpPermModes {
			b := ui.ButtonBase(c.Key("opt-"+mode)).FillWidth().Column().AlignItems(ui.Start).Gap(1.5).Radius(radiusMd).
				Padding(5, 7.5).Label(hdsPermLabel(mode))
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, hdsPermIcon(mode)).Size(12, 12).Shrink(0).TextColor(hdsPermPickInk(p, mode))
					ui.Text(c, hdsPermLabel(mode)).FontSize(12.5).LineHeight(16.0 / 12.5).FontWeight(500).
						TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).SingleLine().Ellipsis("…")
					if current == mode {
						ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
					}
				})
				ui.Text(c, cmpPermDetail(mode)).FontSize(11).LineHeight(14.5 / 11).TextColor(p.MutedForeground).
					PaddingStart(18).TextAlign(ui.Start)
			})
			if b.Clicked() {
				onPick(mode)
			}
		}
	})
}

const cmpPermDefaultPath = "security.defaultToolMode"
