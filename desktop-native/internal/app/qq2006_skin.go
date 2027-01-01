package app

// qq2006: classic early-2000s QQ 2006 metallic blue-silver retro skin
// inspired by wilbeibi/herdr-qq2006, built with original pixel-art SVGs,
// 3D beveled controls, glossy blue/red window buttons, and synthesized retro
// sound effects. Every hook is a no-op outside the qq2006 chrome.

import (
	"github.com/egoist/mygo/ui"
)

// qq2006Palette holds the metallic blue-silver QQ 2006 tokens.
var qqC = struct {
	frameOuter, frameMid, frameFace, frameLight, frameHi, frameShadow, frameDark ui.Color
	titleTop, titleMid, titleBot, titleOffTop, titleOffBot                       ui.Color
	drawerTop, drawerBot, drawerHoverTop, drawerHoverBot, drawerBorder           ui.Color
	listBg, listHover, listSelBg, listSelText                                    ui.Color
	noticeBg, noticeBorder, noticeText                                           ui.Color
	flashBg, flashBorder, flashText                                              ui.Color
	userBubbleBg, userBubbleBorder                                               ui.Color
	text, sub, dim, white                                                        ui.Color
	online, busy, done                                                           ui.Color
}{
	frameOuter:  ui.Hex("#1c4a82"),
	frameMid:    ui.Hex("#4d82be"),
	frameFace:   ui.Hex("#cde0f5"),
	frameLight:  ui.Hex("#eef6ff"),
	frameHi:     ui.Hex("#ffffff"),
	frameShadow: ui.Hex("#7da2cc"),
	frameDark:   ui.Hex("#365f91"),

	titleTop:    ui.Hex("#6ab5ff"),
	titleMid:    ui.Hex("#1e6dd0"),
	titleBot:    ui.Hex("#0f4da3"),
	titleOffTop: ui.Hex("#9ab7d9"),
	titleOffBot: ui.Hex("#6b8db8"),

	drawerTop:      ui.Hex("#eff7ff"),
	drawerBot:      ui.Hex("#c2dbf5"),
	drawerHoverTop: ui.Hex("#fff8db"),
	drawerHoverBot: ui.Hex("#ffe49e"),
	drawerBorder:   ui.Hex("#6a95c4"),

	listBg:      ui.Hex("#f5faff"),
	listHover:   ui.Hex("#d8ecff"),
	listSelBg:   ui.Hex("#2874d4"),
	listSelText: ui.Hex("#ffffff"),

	noticeBg:     ui.Hex("#fffbe6"),
	noticeBorder: ui.Hex("#e2c46d"),
	noticeText:   ui.Hex("#664900"),

	flashBg:     ui.Hex("#ffeb99"),
	flashBorder: ui.Hex("#e08e00"),
	flashText:   ui.Hex("#9e3800"),

	userBubbleBg:     ui.Hex("#e8f7e4"),
	userBubbleBorder: ui.Hex("#8ec290"),

	text:   ui.Hex("#0b2545"),
	sub:    ui.Hex("#39597d"),
	dim:    ui.Hex("#6885a6"),
	white:  ui.Hex("#ffffff"),
	online: ui.Hex("#16a34a"),
	busy:   ui.Hex("#e11d48"),
	done:   ui.Hex("#ea580c"),
}

// qq2006Colors refines Alma's semantic palette tokens for the qq2006 theme
// beyond what base_30 maps automatically, matching herdr-qq2006/themes/qq2006.json.
var qq2006Colors = map[string]string{
	"background":              "#ffffff",
	"foreground":              "#0b2545",
	"card":                    "#ffffff",
	"cardForeground":          "#0b2545",
	"popover":                 "#f2f8ff",
	"popoverForeground":       "#0b2545",
	"primary":                 "#1560bd",
	"primaryForeground":       "#ffffff",
	"secondary":               "#e4f0fc",
	"secondaryForeground":     "#0b2545",
	"muted":                   "#e4f0fc",
	"mutedForeground":         "#39597d",
	"accent":                  "#cce2fa",
	"accentForeground":        "#0b2545",
	"destructive":             "#d92b2b",
	"border":                  "#5b89bf",
	"input":                   "#3a6ca8",
	"ring":                    "#1560bd",
	"sidebar":                 "#cde0f5",
	"sidebarForeground":       "#0b2545",
	"sidebarAccent":           "#2874d4",
	"sidebarAccentForeground": "#ffffff",
	"sidebarBorder":           "#5b89bf",
	"chatUserBg":              "#e8f7e4",
	"chatUserForeground":      "#0b2545",
	"codeBlockBg":             "#f5faff",
}

// qq2006On reports whether the current frame is drawn with the QQ 2006 chrome.
func qq2006On() bool { return w3On() && w3Cur.name == "qq2006" }

// qq2006ThemeActive reports whether a's active light or dark slot uses qq2006.
func (a *App) qq2006ThemeActive(dark bool) bool {
	return a.gwmRetroName(dark) == "qq2006"
}

// qq2006WinButton skins a window control button (min/max/close) in classic
// QQ 2006 glossy blue (close: coral red) style with top white gloss, hover
// brighten, pressed inset, and unfocused desaturation.
func qq2006WinButton(c *ui.Context, b ui.Element, name, which string, hovered, down, blurred bool) bool {
	if name != "qq2006" {
		return false
	}
	blurred = blurred && !hovered && !down
	sat := func(col ui.Color) ui.Color {
		if blurred {
			return wxSaturate(col, 0.45)
		}
		return col
	}

	var top, mid, bot, border ui.Color
	if which == "close" {
		switch {
		case down:
			top, mid, bot, border = ui.Hex("#b8291d"), ui.Hex("#d43a2b"), ui.Hex("#e86656"), ui.Hex("#75170f")
		case hovered:
			top, mid, bot, border = ui.Hex("#ffb8ab"), ui.Hex("#f2614f"), ui.Hex("#c93022"), ui.Hex("#8a1c12")
		default:
			top, mid, bot, border = ui.Hex("#ff9c8a"), ui.Hex("#e04f3e"), ui.Hex("#b8291d"), ui.Hex("#7d1a11")
		}
	} else {
		switch {
		case down:
			top, mid, bot, border = ui.Hex("#144c94"), ui.Hex("#1d64bd"), ui.Hex("#3d8ce6"), ui.Hex("#0e386e")
		case hovered:
			top, mid, bot, border = ui.Hex("#a8d8ff"), ui.Hex("#479bf5"), ui.Hex("#1e6dd0"), ui.Hex("#144482")
		default:
			top, mid, bot, border = ui.Hex("#85c5ff"), ui.Hex("#2b7cd8"), ui.Hex("#1658b0"), ui.Hex("#144482")
		}
	}

	b.Size(17, 16).ForceRadius(2).Border(1, sat(border)).Margin(0, 0, 0, 2).Padding(0).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: sat(top), At: 0},
				{Color: sat(mid), At: 0.48},
				{Color: sat(bot), At: 1},
			},
		})
	if down {
		b.InsetShadow(1, 1, 0, 0, ui.RGBA(0, 0, 0, 0.32)).Padding(1, 0, 0, 0)
	} else {
		b.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.55))
	}
	if blurred {
		b.Opacity(0.82)
	}
	var icon *ui.SVG
	var iw, ih float32 = 8, 7
	switch which {
	case "min":
		icon = gwmW98Min
	case "max":
		icon, iw, ih = gwmW98Max, 9, 8
	default:
		icon = gwmW98Close
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(iw, ih).TextColor(colorWhite)
	})
	return true
}

// qq2006ButtonStyle skins a settings/dialog button in QQ 2006 beveled sky-blue
// gradient with warm gold hover and sunken press.
func qq2006ButtonStyle(b ui.Element, hovered, down bool) ui.Color {
	b.ForceRadius(2).NoShadow().Background(ui.Transparent)
	if down {
		b.Border(1, w3Re(qqC.frameDark)).
			LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(qqC.drawerBot), To: w3Re(qqC.drawerTop)}).
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameShadow)).InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameHi))
		return w3Re(qqC.text)
	}
	if hovered {
		b.Border(1, qqC.flashBorder).
			LinearGradient(ui.LinearGradient{Angle: 180, From: qqC.drawerHoverTop, To: qqC.drawerHoverBot}).
			InsetShadow(1, 1, 0, 0, qqC.frameHi).InsetShadow(-1, -1, 0, 0, qqC.noticeBorder)
		return qqC.flashText
	}
	b.Border(1, w3Re(qqC.drawerBorder)).
		LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(qqC.drawerTop), To: w3Re(qqC.drawerBot)}).
		InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameShadow))
	return w3Re(qqC.text)
}
