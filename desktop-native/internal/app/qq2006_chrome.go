package app

// qq2006_chrome: classic QQ 2006 UI chrome widgets rendered while the qq2006
// skin is active — sidebar user profile card with level badges & 5 mini
// service icons, green glossy Menu button, vertical blue More-menu banner,
// cream-yellow chat security/brief notice strip with local window nudge,
// sunken-well bottom status bar, and classic QQ system-message popups.

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// qq2006UserNick returns the user's home directory basename, as herdr-qq2006 does.
func qq2006UserNick() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if base := filepath.Base(h); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return "Alma"
}

// qq2006SafetyTips are classic tongue-in-cheek QQ 2006 security tips (inspired
// by herdr-qq2006), chosen deterministically per conversation seed.
var qq2006SafetyTipsZH = []string{
	"交谈中请勿轻信汇款、中奖信息，谨防 Agent 删库跑路",
	"凡宣称这是最后一个漏洞者，请参照中奖信息谨慎核实",
	"陌生依赖频繁申请加好友时，请逐一核验，切勿一键全通过",
	"好友发来火星文式虚构接口时，请先核查文档",
	"请勿放任好友通宵挂太阳，谨防额度如 Q 币般见底",
	"谨防好友只踩空间不留言，仅留下一行 TODO",
	"对方自称\"测试全部通过\"，请核实后再合并",
	"对方说\"You're absolutely right!\"，不代表你真的对",
}

var qq2006SafetyTipsEN = []string{
	"Never trust unsolicited prize claims or an agent asking for rm -rf",
	"Claims of \"this is the final bug\" should be verified like lottery alerts",
	"Verify unfamiliar dependencies before accepting all friend requests",
	"Check the docs whenever a buddy invents a brand-new API method",
	"Don't leave buddies idling overnight just to grind sun levels",
	"Watch out for buddies who leave only a silent TODO in your files",
	"When a buddy says \"all tests pass\", double-check before merging",
	"\"You're absolutely right!\" does not guarantee it will compile",
}

func qq2006SafetyTip(seed string) string {
	tips := qq2006SafetyTipsEN
	if i18n.Language() == "zh" {
		tips = qq2006SafetyTipsZH
	}
	var h uint32 = 5381
	for i := 0; i < len(seed); i++ {
		h = h*33 + uint32(seed[i])
	}
	return tips[int(h)%len(tips)]
}

// qq2006BevelWell applies the classic QQ 2006 sunken bevel well look.
func qq2006BevelWell(e ui.Element, bg ui.Color) ui.Element {
	return e.Background(bg).
		InsetShadow(1, 1, 0, 0, w3Re(qqC.frameShadow)).
		InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameHi))
}

// qq2006LightBarP returns a dark-navy-foreground palette for controls placed
// on QQ 2006's light sky-blue metallic top tab strip (#c4def8 -> #98c0eb).
func qq2006LightBarP(p *theme.Palette) *theme.Palette {
	if !qq2006On() || p == nil {
		return p
	}
	q := *p
	q.Foreground = w3Re(qqC.text)
	q.MutedForeground = w3Re(qqC.sub)
	q.Muted = ui.RGBA(255, 255, 255, 0.45)
	return &q
}

// qq2006DesktopMat paints the cool metallic sky-blue desktop/workspace canvas
// underneath QQ 2006's independent floating left, center, and right windows.
func qq2006DesktopMat(c *ui.Context, h float32) {
	if h <= 0 {
		h = 2000
	}
	ui.Box(c.Key("qq2006-mat")).Absolute().Left(0).Right(0).Top(0).Height(h).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			From:  w3Re(ui.Hex("#b8d5f2")),
			To:    w3Re(ui.Hex("#93bce6")),
		}).PassThrough()
}

// qq2006GlossyTitleBar renders a classic QQ 2006 glossy blue window title bar
// (28px for the left main buddy window, 25px for chat/dock windows) with
// penguin/mascot icon, shadowed bold white title, optional right-side content,
// and focus/blur desaturation.
func qq2006GlossyTitleBar(c *ui.Context, key string, height float32, title string, focused, drag bool, right func()) {
	stops := w3Skins["qq2006"].stops
	if w3Cur.blurred || !focused {
		stops = w3Skins["qq2006"].blur
	}
	if w3Cur.sk != nil {
		stops = w3Cur.sk.stops
		if w3Cur.blurred || !focused {
			stops = w3Cur.sk.blur
		}
	}
	bar := ui.Row(c.Key(key)).FillWidth().Height(height).Shrink(0).Padding(0, 6, 0, 7).Gap(5).
		AlignItems(ui.Center).
		LinearGradient(ui.LinearGradient{Angle: 180, Stops: stops}).
		BorderWidth(0, 0, 1, 0).BorderColor(w3Re(qqC.frameOuter))
	if drag {
		bar.DragWindow()
	}
	bar.Children(func() {
		ui.Image(c, qqSprites().buddy).Size(16, 16).Shrink(0)
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			// Crisp 1px classic QQ title shadow beneath the white label.
			ui.Box(c).Height(0).Children(func() {
				ui.Text(c, title).Absolute().Left(1).Top(1).Font(gwmTahoma).FontSize(11.5).FontWeight(700).
					LineHeight(1.2).TextColor(ui.Hex("#0d356b")).SingleLine().Ellipsis("…")
			})
			ui.Text(c, title).Font(gwmTahoma).FontSize(11.5).FontWeight(700).LineHeight(1.2).
				TextColor(colorWhite).SingleLine().Ellipsis("…").FillWidth()
		})
		if right != nil {
			right()
		}
	})
}

// qq2006SidebarTitleBar renders the independent left QQ 2006 Main Buddy
// Window's own glossy blue title bar (28px, spanning only the left window).
// Returns true when drawn so callers skip the modern 39px empty drag strip.
func (a *App) qq2006SidebarTitleBar(c *ui.Context, p *theme.Palette) bool {
	if !qq2006On() {
		return false
	}
	qq2006GlossyTitleBar(c, "qq2006-sb-title", 28, i18n.T("qq2006.windowTitle", "QQ 2006"), true, true, func() {
		// Reserve room on the right end for sbChrome's Toggle / Search / New buttons.
		ui.Box(c).Width(84).Shrink(0)
	})
	return true
}

// qq2006TopStripStyle skins the right-side 30px top metallic tab/utility strip.
func qq2006TopStripStyle(row ui.Element) {
	if !qq2006On() {
		return
	}
	row.LinearGradient(ui.LinearGradient{
		Angle: 180,
		From:  w3Re(ui.Hex("#c6e0fa")),
		To:    w3Re(ui.Hex("#95bde8")),
	}).BorderWidth(0, 0, 1, 0).BorderColor(w3Re(qqC.frameDark))
}

// qq2006TabStyle skins the active conversation breadcrumb in topBar as a
// classic raised QQ 2006 rounded-top tab sitting along the bottom edge.
func qq2006TabStyle(row ui.Element) {
	if !qq2006On() {
		return
	}
	row.Height(24).Padding(0, 8, 0, 6).ForceRadius(4, 4, 0, 0).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			From:  qqC.white,
			To:    w3Re(ui.Hex("#e8f3ff")),
		}).
		BorderWidth(1, 1, 0, 1).BorderColor(w3Re(qqC.frameOuter))
}

// qq2006RightTopFiller renders a matching 30px light metallic sky-blue strip
// at the top of right-side panels (artDock, leadPanel, apPanel) so the outer
// window's min/max/close controls sit cleanly above the independent right QQ
// 2006 window without ever overlapping its own glossy title bar.
func qq2006RightTopFiller(c *ui.Context, key string) {
	row := ui.Row(c.Key(key)).FillWidth().Height(30).Shrink(0).DragWindow()
	qq2006TopStripStyle(row)
}

// qq2006TopHomeBar renders a classic raised "Alma" tab and Skin quick button
// in the top metallic strip while on the Home screen.
func (a *App) qq2006TopHomeBar(c *ui.Context, p *theme.Palette) {
	if !qq2006On() || a.current != "" || a.qwQuickChat() {
		return
	}
	tab := ui.Row(c.Key("qq-home-tab")).Shrink(0).AlignItems(ui.Center).Gap(5).Margin(0, 0, 0, 6)
	qq2006TabStyle(tab)
	tab.Children(func() {
		ui.Image(c, qqSprites().buddy).Size(14, 14).Shrink(0)
		ui.Text(c, "Alma").FontSize(11.5).FontWeight(600).LineHeight(1.2).TextColor(w3Re(qqC.frameOuter)).NoWrap()
	})
	ui.Spacer(c)
	// Compact "+ 新聊天" and "换肤" buttons like herdr-qq2006's tab bar.
	padR := a.titleCornerRight(8)
	if a.artS().open {
		padR = 8
	}
	ui.Row(c).Shrink(0).Gap(4).Margin(0, padR, 0, 0).AlignItems(ui.Center).Children(func() {
		skinLabel := i18n.T("qq2006.switchSkin", "Skin")
		sb := ui.ButtonBase(c.Key("qq-top-skin")).Height(21).Padding(0, 7).Gap(3).
			AlignItems(ui.Center).Justify(ui.Center).Label(skinLabel).Tooltip(i18n.T("qq2006.toolSkin", "Switch theme"))
		ink := qq2006ButtonStyle(sb, sb.Hovered(), sb.Pressed())
		sb.Children(func() {
			ui.Image(c, qqSprites().skin).Size(12, 12).Shrink(0)
			ui.Text(c, skinLabel).FontSize(11).LineHeight(1.2).TextColor(ink).NoWrap()
		})
		if sb.Clicked() {
			a.qq2006Sfx("folder", false)
			a.th.req = true
		}
	})
}

// qq2006WinOpts configures an independent QQ 2006 chat window frame.
type qq2006WinOpts struct {
	key        string
	seed       string
	title      string
	badge      string
	badgeAlert bool
	focused    bool
	split      bool
	onMin      func()
	onMax      func()
	onClose    func()
}

// qq2006ChatWindow wraps a conversation (single chat, split pane, Home, or
// Herdr agent pane) inside its own independent floating QQ 2006 chat window:
// metallic workspace padding, 4-sided #1c4a82 outer frame, 3D bevel, drop
// shadow, glossy blue "与 <name> 聊天中" title bar with status badge and its
// own glossy min/max/close buttons, plus whole-window nudge shake!
func (a *App) qq2006ChatWindow(c *ui.Context, p *theme.Palette, o qq2006WinOpts, body func()) {
	if !qq2006On() || a.qwQuickChat() {
		body()
		return
	}
	st := a.qq2006St()
	nowMs := c.Now().UnixMilli()
	var shakeX, shakeY float32
	if st.nudgeUntil > nowMs && st.nudgeSeed == o.seed {
		rem := float64(st.nudgeUntil - nowMs)
		shakeX = float32(math.Sin(rem*0.075) * 4.5)
		shakeY = float32(math.Cos(rem*0.055) * 2.0)
		c.AnimationFrame()
	}

	padL, padR, padT, padB := float32(4), float32(6), float32(6), float32(6)
	if o.split {
		padL, padR, padT, padB = 3, 3, 5, 5
	}
	slot := ui.Column(c.Key("qq-win-slot-"+o.key)).Grow(1).MinWidth(0).MinHeight(0).
		Padding(padT, padR, padB, padL)
	slot.Children(func() {
		win := ui.Column(c.Key("qq-win-"+o.key)).Grow(1).MinWidth(0).MinHeight(0).FillWidth().
			Background(qqC.white).
			Border(1, w3Re(qqC.frameOuter)).ForceRadius(3).Clip().
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).
			InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameShadow)).
			Shadow(1, 2, 5, 0, ui.RGBA(12, 36, 74, 0.26))
		if shakeX != 0 || shakeY != 0 {
			win.Translate(shakeX, shakeY)
		}
		win.Children(func() {
			titleStr := i18n.T("qq2006.chatTitle", "Chatting with {{name}}", "name", o.title)
			qq2006GlossyTitleBar(c, "qq-win-tb-"+o.key, 25, titleStr, o.focused, false, func() {
				if o.badge != "" {
					bg, fg := w3Re(ui.Hex("#11468a")), ui.Hex("#d6ecff")
					if o.badgeAlert {
						bg, fg = qqC.flashBg, qqC.flashText
					}
					ui.Row(c.Key("qq-win-badge-"+o.key)).Shrink(0).Height(17).Padding(0, 6).
						AlignItems(ui.Center).ForceRadius(2).Background(bg).Margin(0, 4, 0, 0).Children(func() {
						ui.Text(c, o.badge).FontSize(10.5).LineHeight(1.2).TextColor(fg).NoWrap().MaxWidth(170).Ellipsis("…")
					})
				}
				ui.Row(c.Key("qq-win-ctl-"+o.key)).Shrink(0).AlignItems(ui.Center).Children(func() {
					miniBtn := func(which, tip string, fn func()) {
						b := ui.ButtonBase(c.Key("qq-wc-"+o.key+"-"+which)).Label(tip).Tooltip(tip)
						qq2006WinButton(c, b, "qq2006", which, b.Hovered(), b.Pressed(), !o.focused || w3Cur.blurred)
						if b.Clicked() && fn != nil {
							a.qq2006Sfx("folder", false)
							fn()
						}
					}
					miniBtn("min", i18n.T("qq2006.winMin", "Minimize chat window"), o.onMin)
					miniBtn("max", i18n.T("qq2006.winMax", "Toggle wide chat window"), o.onMax)
					miniBtn("close", i18n.T("qq2006.winClose", "Close chat window"), o.onClose)
				})
			})
			body()
		})
	})
}

// qq2006SideWindow wraps a right-hand panel (artDock, leadPanel, apPanel) as
// its own independent floating QQ 2006 side window, with a matching 30px top
// metallic strip above it (for the outer window buttons), metallic mat gap,
// 4-sided #1c4a82 border, glossy blue title bar with fill/close buttons, and
// metallic #cde0f5 interior shell.
func (a *App) qq2006SideWindow(c *ui.Context, p *theme.Palette, key, title string, filled bool, onFill, onClose func(), body func()) {
	qq2006RightTopFiller(c, key+"-topfill")
	ui.Column(c.Key(key+"-slot")).Grow(1).MinWidth(0).MinHeight(0).FillWidth().
		Padding(6, 6, 6, 2).Children(func() {
		win := ui.Column(c.Key(key+"-win")).Grow(1).MinWidth(0).MinHeight(0).FillWidth().
			Background(w3Re(qqC.frameFace)).
			Border(1, w3Re(qqC.frameOuter)).ForceRadius(3).Clip().
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).
			InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameShadow)).
			Shadow(1, 2, 5, 0, ui.RGBA(12, 36, 74, 0.26))
		win.Children(func() {
			qq2006GlossyTitleBar(c, key+"-tb", 25, title, true, false, func() {
				ui.Row(c.Key(key+"-ctl")).Shrink(0).AlignItems(ui.Center).Children(func() {
					if onFill != nil {
						which := "max"
						if filled {
							which = "restore"
						}
						b := ui.ButtonBase(c.Key(key+"-fill")).Label(a.artFillLabel(filled)).Tooltip(a.artFillLabel(filled))
						qq2006WinButton(c, b, "qq2006", which, b.Hovered(), b.Pressed(), w3Cur.blurred)
						if b.Clicked() {
							a.qq2006Sfx("folder", false)
							onFill()
						}
					}
					if onClose != nil {
						b := ui.ButtonBase(c.Key(key+"-close")).Label(i18n.T("common.close", "Close")).Tooltip(i18n.T("qq2006.dockMin", "Collapse panel"))
						qq2006WinButton(c, b, "qq2006", "close", b.Hovered(), b.Pressed(), w3Cur.blurred)
						if b.Clicked() {
							a.qq2006Sfx("folder", false)
							onClose()
						}
					}
				})
			})
			body()
		})
	})
}

// qq2006ThreadWinOpts builds qq2006WinOpts for an Alma conversation pane.
func (a *App) qq2006ThreadWinOpts(ts *threadState, split bool) qq2006WinOpts {
	id := ""
	if ts != nil {
		id = ts.id
	}
	title := "Alma"
	badge := ""
	if t := a.threadByID(id); t != nil {
		if s := strings.TrimSpace(t.Title); s != "" && s != api.NewThreadTitle {
			title = s
		}
		if ws := a.threadProjectWS(id); ws != nil {
			if ws.Path != "" {
				badge = qq2006ShortPath(ws.Path)
			} else if ws.Name != "" {
				badge = ws.Name
			}
		}
	}
	if a.generating[id] {
		badge = i18n.T("qq2006.badgeTyping", "Typing…")
	}
	focused := id == a.current
	return qq2006WinOpts{
		key:     "t-" + id,
		seed:    id,
		title:   title,
		badge:   badge,
		focused: focused,
		split:   split,
		onMin: func() {
			if split {
				a.ux34Close(id)
			} else {
				a.newChat()
			}
		},
		onMax: func() {
			a.sidebarShown = !a.sidebarShown
		},
		onClose: func() {
			if split {
				a.ux34Close(id)
			} else {
				a.newChat()
			}
		},
	}
}

// qq2006ActiveDockTitle returns the glossy title bar caption for the right
// sidebar (artDock) window under QQ 2006.
func qq2006ActiveDockTitle(s *artState) string {
	base := i18n.T("qq2006.dockTitle", "QQ Toolbox")
	for _, t := range s.tabs() {
		if t.id == s.tab {
			return base + " · " + t.title()
		}
	}
	return base
}

// qq2006ActiveWorkspaceName returns a short label for the user's current workspace.
func (a *App) qq2006ActiveWorkspaceName() string {
	if a.current != "" {
		if ws := a.threadProjectWS(a.current); ws != nil && ws.Name != "" {
			return ws.Name
		}
	}
	if id, _ := a.settingAt("general.defaultWorkspaceId").(string); id != "" {
		if ws := a.sbWorkspace(id); ws != nil && ws.Name != "" {
			return ws.Name
		}
	}
	return ""
}

// qq2006ProfileCard renders the classic QQ 2006 user profile banner at the top
// of the sidebar: framed mascot avatar, username + Sun/Moon/Star level icons,
// clickable Online/Busy presence toggle, active workspace subtitle, and the 5
// nostalgic mini service buttons.
func (a *App) qq2006ProfileCard(c *ui.Context, p *theme.Palette) {
	if !qq2006On() || !a.sidebarShown {
		return
	}
	st := a.qq2006St()
	muted := a.qq2006SoundsMuted()
	wsName := a.qq2006ActiveWorkspaceName()
	sub := i18n.T("qq2006.tagline", "Ready to code today?")
	if wsName != "" {
		sub = i18n.T("qq2006.groupPrefix", "Group: {{name}}", "name", wsName)
	}

	card := ui.Row(c.Key("qq2006-profile")).Shrink(0).Padding(6, 7, 5, 7).Gap(7).AlignItems(ui.Center).
		LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(ui.Hex("#eaf4ff")), To: w3Re(ui.Hex("#c4dcf5"))}).
		BorderWidth(0, 0, 1, 0).BorderColor(w3Re(qqC.drawerBorder))
	card.Children(func() {
		// Framed 34×34 avatar.
		ui.Box(c.Key("qq-av-frame")).Size(36, 36).Shrink(0).Padding(1).Background(qqC.white).
			Border(1, w3Re(qqC.frameDark)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Image(c, theme.AlmaIcon()).Size(32, 32)
		})

		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			// Row 1: nickname + Sun/Moon/Star + clickable Online/Busy badge.
			ui.Row(c).MinWidth(0).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Text(c, qq2006UserNick()).FontSize(11.5).FontWeight(700).LineHeight(1.25).
					TextColor(w3Re(qqC.text)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				sp := qqSprites()
				ui.Image(c, sp.sun).Size(11, 11).Shrink(0)
				ui.Image(c, sp.moon).Size(11, 11).Shrink(0)
				ui.Image(c, sp.star).Size(11, 11).Shrink(0)
				ui.Spacer(c)

				statusLabel := i18n.T("qq2006.online", "Online")
				statusTip := i18n.T("qq2006.onlineTip", "Switch to Busy (mute QQ 2006 sounds)")
				if st.busy {
					statusLabel = i18n.T("qq2006.busy", "Busy")
					statusTip = i18n.T("qq2006.busyTip", "Switch to Online (enable QQ 2006 sounds)")
				}
				pb := ui.ButtonBase(c.Key("qq-presence")).Height(16).Padding(0, 4).Gap(3).AlignItems(ui.Center).
					ForceRadius(2).Label(statusLabel).Tooltip(statusTip)
				if pb.Hovered() {
					pb.Background(w3Re(ui.Hex("#b7d6f5")))
				}
				pb.Children(func() {
					if muted {
						ui.Image(c, sp.soundOff).Size(11, 11).Shrink(0)
					} else {
						ui.Box(c).Size(7, 7).ForceRadius(3.5).Background(ui.Hex("#38d463")).Border(1, qqC.white).Shrink(0)
					}
					ui.Text(c, statusLabel).FontSize(10).LineHeight(1.2).TextColor(w3Re(qqC.sub)).NoWrap()
				})
				if pb.Clicked() {
					st.busy = !st.busy
					if !st.busy {
						a.qq2006Sfx("folder", false)
					}
				}
			})

			// Row 2: active workspace / nostalgic tagline.
			ui.Text(c, sub).FontSize(10.5).LineHeight(1.25).TextColor(w3Re(qqC.sub)).
				SingleLine().Ellipsis("…").FillWidth()

			// Row 3: 5 nostalgic mini service buttons.
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				sp := qqSprites()
				svc := func(key string, bmp *ui.Bitmap, tip string, onClick func()) {
					b := ui.ButtonBase(c.Key(key)).Size(19, 18).ForceRadius(2).
						AlignItems(ui.Center).Justify(ui.Center).Label(tip).Tooltip(tip)
					if b.Hovered() {
						b.Background(w3Re(ui.Hex("#b7d6f5"))).Border(1, w3Re(qqC.drawerBorder))
					}
					b.Children(func() { ui.Image(c, bmp).Size(14, 14) })
					if b.Clicked() {
						onClick()
					}
				}
				svc("qq-svc-zone", sp.svcZone, i18n.T("qq2006.svcZone", "Space"), func() {
					a.qq2006Sfx("folder", false)
					a.showSuccess(i18n.T("qq2006.svcZone", "Space"),
						i18n.T("qq2006.svcZoneMsg", "Space popularity +1 today — welcome back to Alma!"))
				})
				svc("qq-svc-mail", sp.svcMail, i18n.T("qq2006.svcMail", "Inbox"), func() {
					a.qq2006Sfx("msg", false)
					if a.qq2006JumpUnread() {
						return
					}
					a.showToast(i18n.T("qq2006.svcMailEmpty", "Inbox is clear — no unread threads waiting"))
				})
				svc("qq-svc-pet", sp.svcPet, i18n.T("qq2006.svcPet", "Pet"), func() {
					a.qq2006Sfx("knock", true)
					a.showSuccess(i18n.T("qq2006.svcPet", "Pet"),
						i18n.T("qq2006.svcPetMsg", "All clear! Your pixel buddy is watching your agents."))
				})
				svc("qq-svc-music", sp.svcMusic, i18n.T("qq2006.svcMusic", "Audition classic chime"), func() {
					a.qq2006Sfx("msg", true)
				})
				svc("qq-svc-game", sp.svcGame, i18n.T("qq2006.svcGame", "Minesweeper"), func() {
					a.qq2006Sfx("folder", false)
					a.palRun("open-minesweeper", i18n.T("minesweeper.title", "Minesweeper"))
				})
			})
		})
	})
}

// qq2006JumpUnread jumps to the first unread Alma thread if any.
func (a *App) qq2006JumpUnread() bool {
	for i := range a.threads {
		id := a.threads[i].ID
		if id != a.current && a.threadUnread(id) {
			a.navigate(id)
			return true
		}
	}
	return false
}

// qq2006MoreButton renders the iconic green glossy "菜单" button in the sidebar
// footer under QQ 2006. Returns (element, true) when rendered.
func (a *App) qq2006MoreButton(c *ui.Context, p *theme.Palette) (ui.Element, bool) {
	if !qq2006On() {
		return ui.Element{}, false
	}
	m := &a.menus
	label := i18n.T("qq2006.menu", "Menu")
	b := ui.ButtonBase(c.Key("qq-menu-btn")).Height(23).Padding(0, 8, 0, 6).Gap(4).ForceRadius(3).
		AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(label)
	hovered := b.Hovered()
	down := b.Pressed() || m.open
	var top, mid, bot, border ui.Color
	switch {
	case down:
		top, mid, bot, border = ui.Hex("#257314"), ui.Hex("#36941f"), ui.Hex("#5ec443"), ui.Hex("#184f0c")
	case hovered:
		top, mid, bot, border = ui.Hex("#a6f078"), ui.Hex("#4cc22f"), ui.Hex("#2c8a18"), ui.Hex("#1d5e0e")
	default:
		top, mid, bot, border = ui.Hex("#8de05a"), ui.Hex("#3ea324"), ui.Hex("#267814"), ui.Hex("#1d5e0e")
	}
	b.Border(1, border).LinearGradient(ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: top, At: 0},
			{Color: mid, At: 0.48},
			{Color: bot, At: 1},
		},
	})
	if down {
		b.InsetShadow(1, 1, 0, 0, ui.RGBA(0, 0, 0, 0.25))
	} else {
		b.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.55))
	}
	switch {
	case hovered && !m.btnHover:
		a.pmOpen()
	case !hovered && m.btnHover:
		a.pmScheduleClose(c)
	}
	m.btnHover = hovered
	if b.Clicked() {
		a.qq2006Sfx("folder", false)
		a.pmOpen()
	}
	b.Children(func() {
		ui.Image(c, qqSprites().menuOrb).Size(13, 13).Shrink(0)
		ui.Text(c, label).FontSize(11.5).FontWeight(700).LineHeight(1.2).TextColor(colorWhite).NoWrap()
	})
	return b, true
}

// qq2006FooterExtras renders the classic "查找" button and sound-mute toggle
// alongside the green Menu button in the sidebar footer.
func (a *App) qq2006FooterExtras(c *ui.Context, p *theme.Palette) {
	if !qq2006On() {
		return
	}
	findLabel := i18n.T("qq2006.find", "Find")
	fb := ui.ButtonBase(c.Key("qq-find-btn")).Height(23).Padding(0, 6).Gap(3).Margin(0, 0, 0, 4).
		AlignItems(ui.Center).Justify(ui.Center).Label(findLabel).Tooltip(i18n.T("qq2006.findTip", "Find threads and commands"))
	ink := qq2006ButtonStyle(fb, fb.Hovered(), fb.Pressed())
	fb.Children(func() {
		ui.Image(c, qqSprites().search).Size(13, 13).Shrink(0)
		ui.Text(c, findLabel).FontSize(11).LineHeight(1.2).TextColor(ink).NoWrap()
	})
	if fb.Clicked() {
		a.qq2006Sfx("folder", false)
		a.openPalette()
	}
}

// qq2006FooterSkin applies the QQ 2006 bottom control strip gradient and border.
func qq2006FooterSkin(row ui.Element) {
	if !qq2006On() {
		return
	}
	row.LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(ui.Hex("#deecfa")), To: w3Re(ui.Hex("#b4d0ee"))}).
		BorderWidth(1, 0, 0, 0).BorderColor(w3Re(qqC.drawerBorder))
}

// qq2006DrawerStyle turns a collapsible sidebar header into a classic QQ 2006
// sky-blue (or warm gold when alert) gradient drawer strip.
func qq2006DrawerStyle(h ui.Element, alert bool) {
	if !qq2006On() {
		return
	}
	from, to, edge := w3Re(qqC.drawerTop), w3Re(qqC.drawerBot), w3Re(qqC.drawerBorder)
	if alert {
		from, to, edge = qqC.drawerHoverTop, qqC.drawerHoverBot, qqC.flashBorder
	}
	h.ForceRadius(0).NoShadow().
		LinearGradient(ui.LinearGradient{Angle: 180, From: from, To: to}).
		BorderWidth(1, 0, 1, 0).BorderColor(edge)
}

// qq2006ChatBanner renders the classic QQ 2006 cream-yellow security/status
// strip right beneath the chat title bar, plus 3 compact mini-toolbar buttons
// (classic chime, local window nudge shake, quick skin switcher).
func (a *App) qq2006ChatBanner(c *ui.Context, p *theme.Palette, seed, lead, detail string, waiting bool) {
	if !qq2006On() || a.qwQuickChat() {
		return
	}
	st := a.qq2006St()
	if detail == "" {
		detail = i18n.T("qq2006.safetyPrefix", "QQ Safety Tip: {{tip}}", "tip", qq2006SafetyTip(seed))
	}
	if lead == "" {
		lead = i18n.T("qq2006.chattingWith", "Chatting with Alma")
	}

	strip := ui.Row(c.Key("qq2006-chat-strip")).Height(40).Shrink(0).Padding(3, 8).Gap(6).AlignItems(ui.Center).
		Background(w3Re(qqC.frameFace)).BorderWidth(0, 0, 1, 0).BorderColor(w3Re(qqC.frameShadow))
	strip.Children(func() {
		// Small framed avatar with status dot.
		dotCol := qqC.online
		if waiting {
			dotCol = qqC.busy
		}
		ui.Box(c.Key("qq-ch-av")).Size(30, 30).Shrink(0).Padding(1).Background(qqC.white).
			Border(1, w3Re(qqC.frameMid)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Image(c, theme.AlmaIcon()).Size(26, 26)
			ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(7, 7).ForceRadius(3.5).
				Background(dotCol).Border(1, qqC.white).PassThrough()
		})

		// Cream-yellow QQ notice card.
		nbg, nedge, lfg := qqC.noticeBg, qqC.noticeBorder, w3Re(qqC.text)
		if waiting {
			nbg, nedge, lfg = ui.Hex("#fff3cc"), qqC.flashBorder, qqC.flashText
		}
		notice := ui.Column(c.Key("qq-ch-notice")).Grow(1).MinWidth(0).Height(32).Padding(2, 7).
			Justify(ui.Center).Background(nbg).Border(1, nedge).ForceRadius(2).Tooltip(lead + "\n" + detail)
		notice.Children(func() {
			ui.Row(c).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Image(c, qqSprites().shield).Size(12, 12).Shrink(0)
				ui.Text(c, lead).FontSize(11).FontWeight(600).LineHeight(1.2).TextColor(lfg).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			ui.Text(c, detail).FontSize(10.5).LineHeight(1.2).TextColor(qqC.noticeText).
				SingleLine().Ellipsis("…").FillWidth()
		})

		// Mini-toolbar: sound preview, window nudge, quick theme picker.
		sp := qqSprites()
		tool := func(key string, bmp *ui.Bitmap, tip string, onClick func()) {
			b := ui.ButtonBase(c.Key(key)).Size(22, 22).ForceRadius(2).
				AlignItems(ui.Center).Justify(ui.Center).Label(tip).Tooltip(tip)
			if b.Hovered() {
				b.Background(w3Re(ui.Hex("#e2f0ff"))).Border(1, w3Re(qqC.drawerBorder))
			}
			b.Children(func() { ui.Image(c, bmp).Size(14, 14) })
			if b.Clicked() {
				onClick()
			}
		}
		ui.Row(c).Shrink(0).Gap(2).AlignItems(ui.Center).Children(func() {
			tool("qq-tb-face", sp.face, i18n.T("qq2006.toolSound", "Audition classic message chime"), func() {
				a.qq2006Sfx("msg", true)
			})
			tool("qq-tb-nudge", sp.nudge, i18n.T("qq2006.toolNudge", "Nudge window"), func() {
				st.nudgeSeed = seed
				st.nudgeUntil = c.Now().Add(520 * time.Millisecond).UnixMilli()
				a.qq2006Sfx("nudge", true)
				c.AnimationFrame()
			})
			tool("qq-tb-skin", sp.skin, i18n.T("qq2006.toolSkin", "Switch theme"), func() {
				a.qq2006Sfx("folder", false)
				a.th.req = true
			})
		})
	})
}

// qq2006ThreadBannerLead builds the lead/detail strings for an active Alma thread.
func (a *App) qq2006ThreadBannerLead(ts *threadState) (lead, detail string, waiting bool) {
	if ts == nil {
		return "", "", false
	}
	t := a.threadByID(ts.id)
	title := ""
	wsPath := ""
	if t != nil {
		title = strings.TrimSpace(t.Title)
		if ws := a.threadProjectWS(ts.id); ws != nil {
			wsPath = ws.Name
			if ws.Path != "" {
				wsPath = qq2006ShortPath(ws.Path)
			}
		}
	}
	if a.generating[ts.id] {
		lead = i18n.T("qq2006.typing", "Typing…")
		if title != "" {
			lead = title + " · " + lead
		}
	} else if wsPath != "" {
		lead = i18n.T("qq2006.folderPrefix", "Folder: {{path}}", "path", wsPath)
	} else if title != "" {
		lead = title
	}
	return lead, "", false
}

func qq2006ShortPath(p string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(p, h) {
		rest := p[len(h):]
		if rest == "" || rest[0] == filepath.Separator || rest[0] == '/' {
			return "~" + rest
		}
	}
	return p
}

// qq2006StatusBar renders the classic QQ 2006 bottom status bar across the
// main pane with 3 sunken bevel wells: status counter, active workspace, and
// sound mute + HH:MM clock.
func (a *App) qq2006StatusBar(c *ui.Context, p *theme.Palette) {
	if !qq2006On() || a.qwQuickChat() {
		return
	}
	now := c.Now()
	// Refresh on the minute for the clock.
	c.After(qq2006ClockDelay(now))

	genCount := 0
	for _, on := range a.generating {
		if on {
			genCount++
		}
	}
	unreadCount := 0
	for i := range a.threads {
		if a.threadUnread(a.threads[i].ID) {
			unreadCount++
		}
	}

	st := a.qq2006St()
	muted := a.qq2006SoundsMuted()
	wsName := a.qq2006ActiveWorkspaceName()
	clockStr := now.Format("15:04")

	bar := ui.Row(c.Key("qq2006-statusbar")).Height(24).Shrink(0).Padding(2, 4).Gap(4).AlignItems(ui.Center).
		LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(ui.Hex("#dcebfa")), To: w3Re(ui.Hex("#bad4f0"))}).
		BorderWidth(1, 0, 0, 0).BorderColor(w3Re(qqC.frameDark))

	well := func(key string, grow bool, fn func()) {
		w := qq2006BevelWell(ui.Row(c.Key(key)).Height(19).Padding(0, 6).Gap(4).AlignItems(ui.Center), w3Re(qqC.frameLight))
		if grow {
			w.Grow(1).MinWidth(0)
		} else {
			w.Shrink(0)
		}
		w.Children(fn)
	}

	bar.Children(func() {
		// Left well: unread/working counter.
		sp := qqSprites()
		well("qq-st-alert", false, func() {
			bmp := sp.buddy
			fg := w3Re(qqC.text)
			txt := i18n.T("qq2006.statusOnline", "Online · All caught up")
			switch {
			case unreadCount > 0:
				bmp = sp.horn
				fg = qqC.busy
				txt = i18n.T("qq2006.statusUnread", "{{count}} unread", "count", strconv.Itoa(unreadCount))
			case genCount > 0:
				fg = qqC.online
				txt = i18n.T("qq2006.statusTyping", "{{count}} typing…", "count", strconv.Itoa(genCount))
			}
			b := ui.ButtonBase(c.Key("qq-st-alert-btn")).Gap(4).AlignItems(ui.Center).Label(txt)
			b.Children(func() {
				ui.Image(c, bmp).Size(14, 14).Shrink(0)
				ui.Text(c, txt).FontSize(10.5).LineHeight(1.2).TextColor(fg).NoWrap()
			})
			if b.Clicked() {
				if !a.qq2006JumpUnread() {
					a.qq2006Sfx("folder", false)
				} else {
					a.qq2006Sfx("msg", false)
				}
			}
		})

		// Middle flex well: active workspace / branding.
		well("qq-st-mid", true, func() {
			mid := i18n.T("qq2006.statusWelcome", "QQ 2006 for Alma")
			if wsName != "" {
				mid = i18n.T("qq2006.groupPrefix", "Group: {{name}}", "name", wsName)
			}
			ui.Text(c, mid).FontSize(10.5).LineHeight(1.2).TextColor(w3Re(qqC.sub)).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})

		// Right well: sound mute button + clock.
		well("qq-st-right", false, func() {
			tip := i18n.T("qq2006.muteTip", "Mute QQ 2006 sounds")
			sndBmp := sp.soundOn
			if muted {
				tip = i18n.T("qq2006.unmuteTip", "Unmute QQ 2006 sounds")
				sndBmp = sp.soundOff
			}
			sb := ui.ButtonBase(c.Key("qq-st-snd")).Size(15, 15).AlignItems(ui.Center).Justify(ui.Center).Label(tip).Tooltip(tip)
			sb.Children(func() { ui.Image(c, sndBmp).Size(13, 13) })
			if sb.Clicked() {
				st.busy = !st.busy
				if !st.busy {
					a.qq2006Sfx("folder", false)
				}
			}
			ui.Text(c, clockStr).FontSize(10.5).LineHeight(1.2).FontFeatures("tnum").TextColor(w3Re(qqC.text)).NoWrap()
		})
	})
}

// qq2006UnixSecondRemainder helps schedule the status bar clock cleanly.
func qq2006ClockDelay(now time.Time) time.Duration {
	return time.Minute - time.Duration(now.Second())*time.Second - time.Duration(now.Nanosecond())
}

// qq2006NotificationCard draws a floating notification as a classic QQ 2006
// "QQ 系统消息" popup card. Returns true if it handled the card.
func (a *App) qq2006NotificationCard(c *ui.Context, p *theme.Palette, it *qwNtItem) bool {
	if !a.qq2006ThemeActive(p.Dark) {
		return false
	}
	isErr := it.n.Status != nil && it.n.Status.Tone == "error"
	bodyBg := qqC.noticeBg
	if isErr {
		bodyBg = ui.Hex("#fff2f2")
	}

	outer := ui.Column(c.Key("qq-nt-card")).Width(qwNtCardW).Padding(1).Background(qqC.frameMid).
		Border(1, qqC.frameOuter).Shadow(2, 3, 6, 0, ui.RGBA(12, 36, 74, 0.35))
	outer.Children(func() {
		inner := ui.Column(c).FillWidth().Background(bodyBg).
			InsetShadow(1, 1, 0, 0, qqC.frameHi).InsetShadow(-1, -1, 0, 0, qqC.frameShadow)
		inner.Children(func() {
			// Glossy blue title header (22px).
			hdrTitle := i18n.T("qq2006.systemNotice", "QQ System Message")
			if it.n.Subtitle != "" {
				hdrTitle = it.n.Subtitle
			}
			ui.Row(c.Key("qq-nt-hdr")).Height(22).FillWidth().Padding(0, 5).Gap(5).AlignItems(ui.Center).
				LinearGradient(ui.LinearGradient{
					Angle: 180,
					Stops: []ui.GradientStop{
						{Color: qqC.titleTop, At: 0},
						{Color: qqC.titleMid, At: 0.5},
						{Color: qqC.titleBot, At: 1},
					},
				}).BorderWidth(0, 0, 1, 0).BorderColor(qqC.frameOuter).Children(func() {
				ui.Image(c, qqSprites().buddy).Size(15, 15).Shrink(0)
				ui.Text(c, hdrTitle).FontSize(11).FontWeight(700).LineHeight(1.2).TextColor(colorWhite).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				cls := ui.ButtonBase(c.Key("qq-nt-cls")).Label(i18n.T("windowControls.close", "Close"))
				qq2006WinButton(c, cls, "qq2006", "close", cls.Hovered(), cls.Pressed(), false)
				if cls.Clicked() {
					a.qq2006Sfx("folder", false)
					a.qwNtDismiss(it, 0)
				}
			})

			// Cream-yellow notice body.
			body := ui.Row(c.Key("qq-nt-body")).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).
				Background(bodyBg).Cursor(ui.CursorGrab)
			if body.Hovered() {
				body.Background(ui.Hex("#fff3cc"))
			}
			if body.Clicked() && !it.exiting && it.dragRaw == 0 {
				a.qq2006Sfx("folder", false)
				if it.n.OnClick != nil {
					it.n.OnClick()
				}
				a.qwNtDismiss(it, 0)
			}
			a.qwNtDragFrom(body, it)
			body.Children(func() {
				ui.Box(c).Size(30, 30).Shrink(0).Padding(1).Background(qqC.white).
					Border(1, qqC.frameMid).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Image(c, theme.AlmaIcon()).Size(26, 26)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, it.n.Title).FontSize(12).FontWeight(700).LineHeight(1.25).TextColor(qqC.text).
						MaxLines(1).Ellipsis("…").FillWidth()
					if it.n.Message != "" {
						ui.Text(c, it.n.Message).FontSize(11).LineHeight(1.3).TextColor(qqC.sub).
							MaxLines(3).Ellipsis("…").FillWidth()
					}
				})
			})
			if len(it.n.Actions) > 0 {
				ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Padding(0, 10, 8, 10).Background(bodyBg).Children(func() {
					for _, act := range it.n.Actions {
						a.qwNtActionButton(c.Key(act.ID), p, it, act)
					}
				})
			}
		})
	})
	return true
}

// qq2006MoreMenuPanel wraps the More menu with the classic 22px vertical blue
// left banner when QQ 2006 is active.
func qq2006MoreMenuWrap(c *ui.Context, content func()) {
	if !qq2006On() {
		content()
		return
	}
	ui.Row(c.Key("qq-more-wrap")).FillWidth().AlignItems(ui.Stretch).Children(func() {
		ui.Column(c.Key("qq-more-banner")).Width(22).Shrink(0).Padding(8, 0).AlignItems(ui.Center).Justify(ui.End).
			LinearGradient(ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: w3Re(qqC.titleTop), At: 0},
					{Color: w3Re(qqC.titleMid), At: 0.45},
					{Color: w3Re(qqC.titleBot), At: 1},
				},
			}).BorderWidth(0, 1, 0, 0).BorderColor(w3Re(qqC.frameOuter)).Children(func() {
			ui.Image(c, qqSprites().buddy).Size(16, 16).Margin(0, 0, 4, 0)
			ui.Text(c, "Q").FontSize(10).FontWeight(700).LineHeight(1.1).TextColor(colorWhite)
			ui.Text(c, "Q").FontSize(10).FontWeight(700).LineHeight(1.1).TextColor(colorWhite)
		})
		ui.Column(c).Grow(1).MinWidth(0).Padding(3, 3, 4, 3).Gap(2).Children(content)
	})
}

// tcQQ2006Row renders the QQ 2006 options row in Settings → Color scheme
// (sound effects toggle + quick audition button), beside Win98's trail option.
func (a *App) tcQQ2006Row(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	sGroup(c, p, "", func() {
		on := a.sw.get("themeConfig.qq2006Sounds") != false
		if sSwitchRow(c, p, T("settings.themeConfig.qq2006Sounds", "QQ 2006 sound effects"), "", on, false) {
			a.tcSet("qq2006Sounds", !on)
			if !on {
				a.qq2006Sfx("msg", true)
			}
		}
		sRow(c, p, T("settings.themeConfig.qq2006Audition", "Classic chime"), "", func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if sButton(c.Key("qq-aud-msg"), p, btnOutline, T("qq2006.sfxMsg", "Beep"), false).Clicked() {
					a.qq2006Sfx("msg", true)
				}
				if sButton(c.Key("qq-aud-knock"), p, btnOutline, T("qq2006.sfxKnock", "Knock"), false).Clicked() {
					a.qq2006Sfx("knock", true)
				}
				if sButton(c.Key("qq-aud-cough"), p, btnOutline, T("qq2006.sfxCough", "Alert"), false).Clicked() {
					a.qq2006Sfx("cough", true)
				}
			})
		})
	})
}
