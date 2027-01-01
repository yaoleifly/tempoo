package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func (a *App) main(c *ui.Context, p *theme.Palette) {
	if a.bpFocusActive() { // bp_focus.go: the dock has the area, the composer floats
		a.hdcFillFrame() // hd_term.go
		return
	}
	// Layout.tsx's flex-1 min-w-0 overflow-hidden: without MinWidth(0) the
	// column kept its content's min-content width (the composer toolbar, a
	// wide image), so in a narrow window it pushed the dock past the
	// window's right edge instead of giving up room to it.
	pane := ui.Column(c).Grow(1).MinWidth(0).Clip().FillHeight()
	if qq2006On() {
		pane.Background(ui.Transparent) // show w3Root's classic QQ metallic desktop mat behind independent chat windows
	} else if p == paletteLightCanvas || vbMica {
		pane.Background(vbMainFill(p)) // light paper canvas, opaque over Mica, or smoked glass on macOS Dark
	}
	a.tcBgPaint(pane, p)                                    // tc_bg.go: the theme's background image
	a.cgRevealFade(c, pane, cgRevContent).Children(func() { // cg_reveal.go
		defer a.swipeHandle(c, p, pane) // two-finger back/forward (ux11_swipe.go)
		// The socket dropped: Reconnecting… (ux4_conn.go). Built after
		// everything else: coming and going, it never moves the
		// conversation and the composer to other places in the pane, which
		// built them afresh and lost what was being typed (Discord:
		// tangcuyu, over the relay).
		defer a.ux4ConnBanner(c, p)
		defer a.relaySignInBanner(c, p) // relay_signin.go: over the pane too, for the same reason
		defer a.qq2006StatusBar(c, p)   // qq2006_chrome.go: classic bottom status bar
		a.topBar(c, p)
		if a.backendErr != "" || a.bkStuck() {
			a.bkPanel(c, p) // bk_wait.go: Retry, Open Log Folder
			return
		}
		if a.current == "" {
			if a.cvPage(c, p) {
				return
			}
			if qq2006On() {
				a.qq2006ChatWindow(c, p, qq2006WinOpts{
					key:     "home",
					seed:    "home",
					title:   "Alma",
					badge:   a.qq2006ActiveWorkspaceName(),
					focused: true,
					onMin:   func() { a.sidebarShown = !a.sidebarShown },
					onMax:   func() { a.sidebarShown = !a.sidebarShown },
					onClose: func() { a.sidebarShown = true },
				}, func() {
					a.qq2006ChatBanner(c, p, "home", i18n.T("qq2006.chattingWith", "Chatting with Alma"), "", false)
					a.home(c, p)
				})
				return
			}
			a.home(c, p)
			return
		}
		a.cv.page = ""
		// Files dropped anywhere on the conversation, not only on the
		// composer, attach to it (Discord: Been, Windows): the composer is a
		// narrow target at the window's bottom, and a drop over the messages
		// was refused. Inner targets (the composer, a herdr pane) still win.
		a.cmp.paneDrop = pane.FileDragOver()
		if files := pane.DroppedFiles(); len(files) > 0 && a.pickModel() != "" {
			k := a.current
			go func() {
				for _, f := range files {
					a.cmpAddPath(k, f)
				}
			}()
		}
		a.cvSplitHost(c, p, func(ts *threadState) { // chatview_split.go
			if a.tdShowing(ts.id) { // td_today.go: Today in the messages' and the composer's place
				a.tdPage(c, p)
				return
			}
			split := cvSplitTreeOf(a.cvs.trees, a.current) != nil
			a.qq2006ChatWindow(c, p, a.qq2006ThreadWinOpts(ts, split), func() {
				if qq2006On() {
					lead, detail, waiting := a.qq2006ThreadBannerLead(ts)
					a.qq2006ChatBanner(c, p, ts.id, lead, detail, waiting)
				}
				a.botRoomBanner(c, p, ts)                                 // bots_chat.go: multi-bot room header & Goal Board
				a.chatOrBotIM(c, p, ts)                                   // bots_im.go: a bot room's or a bot DM's bubble stream
				col := ui.Column(c).Shrink(0).Padding(0, 9.1, 9.75, 9.75) // p1: pb-3 is 9.75 (was 9.8)
				if !a.qwQuickChat() {
					w := a.paneComposerW(col, split)
					if ts != nil && a.botIMThread(ts.id) {
						cmpInBotIMColumnW(col, a.ccwMaxW(), w)
					} else {
						cmpInColumnW(col, a.t2ListPadR(col, ts, cgListPadR), a.ccwMaxW(), w)
					}
				}
				a.cgRevealFade(c, col, cgRevInput).Children(func() { // cg_reveal.go
					a.a1GenErrorBanner(c, p, ts) // a1_main.go: first in the composer column, as in Chat.tsx
					a.botTypingBanner(c, p, ts)  // bots_chat.go: speaking bot indicator
					a.cvIndAbove(c, p, ts)       // chatview_indicators.go
					a.msgAboveComposer(c, p, ts)
					if !a.lgSquadBar(c, p, leadAlmaRef(ts.id), 0) { // lg_battle.go
						a.leadStrip(c, p, leadAlmaRef(ts.id), 0) // lead_ui.go
					}
					a.composer(c, p, false)
				})
			})
		})
	})
}

// topBar is the main pane's title strip (TitleBar): the scrolled shadow,
// the strip buttons when the sidebar is hidden, HistoryNav, and the
// centered title / ThreadMetaSummary (chatview_title.go).
func (a *App) topBar(c *ui.Context, p *theme.Palette) {
	start := a.sbTopBarStart()
	a.cv.barStart = start
	if qq2006On() {
		p = qq2006LightBarP(p)
		row := ui.Row(c).Height(30).Shrink(0).Padding(0, 0, 0, max(start, 6)).AlignItems(ui.End).DragWindow()
		qq2006TopStripStyle(row)
		row.Children(func() {
			nav := !sbNavInCluster()
			if nav {
				ui.Row(c).Shrink(0).Padding(0, 0, 2, 0).AlignItems(ui.Center).Children(func() {
					if a.cvNavButton(c, p, luChevronLeft, true).Clicked() {
						a.goBack()
					}
					if a.cvNavButton(c, p, luChevronRight, false).Clicked() {
						a.goForward()
					}
				})
			}
			a.tbStrip(c, p, nav)
			a.qq2006TopHomeBar(c, p)
			a.cvTitleCenter(c, p)
			a.cvCrewPill(c, p)
			a.srcResourcesButton(c, p)
		})
		return
	}
	p = w3BandP(p) // w3_retro.go: on the title band
	ui.Row(c).Height(w3Num(topBarH, 31)).Shrink(0).Padding(w3Num(chromeTop, 3.625), 0, 0, start).AlignItems(ui.Start).DragWindow().Children(func() {
		a.cvTitleShadow(c, p)
		nav := !sbNavInCluster()
		if nav { // else they are in the cluster (sidebar_layer.go)
			if a.cvNavButton(c, p, luChevronLeft, true).Clicked() {
				a.goBack()
			}
			if a.cvNavButton(c, p, luChevronRight, false).Clicked() {
				a.goForward()
			}
		}
		a.tbStrip(c, p, nav) // tb_strip.go: the breadcrumb, the meta, the dock's tools
		a.cvTitleCenter(c, p)
		a.cvCrewPill(c, p) // chatview_crew.go: AgentCrewPanel
		// src_resources.go: ThreadResourcesButton
		a.srcResourcesButton(c, p)
	})
}

// home is the new-chat hero: avatar, serif heading, subtitle, composer.
func (a *App) home(c *ui.Context, p *theme.Palette) {
	host := a.w8HomeDrop(ui.Column(c)).Grow(1)
	host.AlignItems(ui.Center).Justify(ui.Center).Padding(w3Num(0.9, 0.9+fa7RetroGap), 26, 9.1, 26).Children(func() { // fa7: +8 under the 31px retro band; m3: hero centre at Electron's (heading y 388.7)
		logo := a.mpHeroFade(c, ui.Image(c, tempooHeroIcon()).Size(78, 78).Label("Tempoo")) // mp_messages.go: hero-fade
		// The hero is centred: the room its composer can grow into is as
		// much again below as above the logo (composer_expand.go).
		a.cmp.expand.free = max(0, 2*(logo.LayoutBounds().Y-host.LayoutBounds().Y)) + .01
		a.mpHeroFade(c, ui.Text(c, tempooHeroTitle()).Font(theme.FontSerif).FontSize(29.25).FontWeight(600).
			LineHeight(32.5/29.25).LetterSpacing(-0.73).TextColor(p.Foreground).Margin(19.5, 0, 0, 0))
		a.mpHeroFade(c, ui.Text(c, tempooHeroSubtitle()).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Margin(9.7, 0, 0, 0))
		// Tempoo: when no provider is configured yet, keep the empty home screen
		// focused on the single Monk / API key activation card instead of stacking
		// a disabled chat composer above a second key input.
		if !(a.client != nil && a.cv.provNone) {
			// Main.tsx's w-full inside max-w-2xl px-8: as wide as 494 where
			// there is room, narrower with the window. A fixed Width(494) kept
			// the composer at 494 in a narrow window, past the pane's edge.
			a.mpHeroFade(c, ui.Column(c).WidthPercent(100).MaxWidth(494).MinWidth(0).Margin(26, 0, 0, 0)).Children(func() {
				a.composer(c, p, true)
			})
			a.a1HomeSuggestions(c, p) // a1_main.go
		}
		a.cvNoModelCTA(c, p)      // chatview_home.go: no usable model guidance
		if a.client == nil {
			ui.Row(c).Gap(6.5).Margin(13, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).FontSize(textSm).LineHeight(lhSm)
				ui.Text(c, tempooServerStartingText()).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
		}
	})
}

// chatShowsLoadState reports whether the chat pane should render chatLoading
// (spinner / load error + Retry) rather than the message list: either no
// snapshot has landed yet, or ts.data is an empty shell whose fetch errored
// (or the watchdog gave up) while nothing is fetching or generating.
func (a *App) chatShowsLoadState(ts *threadState) bool {
	if ts.data == nil {
		return true
	}
	return len(ts.data.Messages) == 0 && !a.generating[ts.id] && (ts.gaveUp || (ts.err != "" && ts.fetching == 0))
}

func (a *App) chat(c *ui.Context, p *theme.Palette, ts *threadState) {
	// sf_frames.go: this chat's deltas redraw
	a.sfDrawn(c, ts.id)
	if ts.stale && ts.fetching == 0 { // app.go refetchLive
		a.fetchThread(ts.id)
	}
	if a.chatShowsLoadState(ts) {
		a.chatLoading(c, p, ts)
		return
	}
	if a.chatListState(ts).AtEnd() && ts.unseenBelow > 0 {
		ts.unseenBelow = 0
	}
	a.uxCheckStreamLiveness(ts, time.Now())
	a.tdJumpTick(c, ts)                           // td_today.go: a Today row's message
	a.cvTlJumpTick(c, ts)                         // chatview_list.go: a rail click further back
	msgs := a.y2VisibleMsgs(ts, ts.data.Messages) // y2_retry.go: retryingMessageId
	if skip := ux34SkipCount(ts, len(msgs)); skip > 0 {
		msgs = msgs[skip:]
	}
	generating := a.generating[ts.id]
	a.fa7RetroListGap(c, ts) // fa7_retro.go
	// lead_ui.go: Led by, Continued from / in
	a.leadBannersView(c, p, leadAlmaRef(ts.id), 9.75, 9.75)
	pane := ui.Box(c.Key("cv-list-pane")).Grow(1).MinHeight(0)
	a.cmpNoteFree(pane)            // composer_expand.go
	a.mpThreadFade(c, pane, ts.id) // mp_messages.go: the 120ms content fade
	pane.Children(func() {
		a.chatListSafe(c, p, ts, msgs, generating, pane)
		if a.qwQcOverlays(c, p, ts) { // Quick Chat: its own floater only (qw_qc_compact.go)
			return
		}
		a.cvScrollButton(c, p, ts)
		a.ltSpinner(c, p, ts)     // lt_window.go
		a.findBar(c, p, ts, msgs) // ux12_find.go
		if !a.ux34DockBuilding() {
			a.cvTimelineView(c, p, ts, pane)
		}
		if !a.cvTeamPaneBuilding() && !a.ux34DockBuilding() { // chatview_team_pane.go / ux34_side_chat.go: embedded panes never split
			a.cvSplitDropTarget(c, p, ts, pane) // chatview_split.go
		}
		a.cvDebugPanel(c, p, ts) // chatview_debug.go
	})
}

// chatListFailed is the last panic the chat list recovered from, by
// thread, so that a panic every frame logs once.
var chatListFailed = map[string]string{}

// chatListSafe is the list's error boundary: a panic building it (outside
// the rows' own boundary in msgRow) is logged with its stack to native.log
// and the pane says so, instead of the panic taking the app down. The next
// frame tries again: a list that builds clears the error.
func (a *App) chatListSafe(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, generating bool, pane ui.Element) {
	failed := false
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			failed = true
			msg := fmt.Sprint(r)
			if chatListFailed[ts.id] != msg {
				chatListFailed[ts.id] = msg
				log.Printf("chat list %s (%d messages): panic: %s\n%s", ts.id, len(msgs), msg, debug.Stack())
			}
		}()
		a.chatList(c, p, ts, msgs, generating, pane)
	}()
	if !failed {
		delete(chatListFailed, ts.id)
		return
	}
	ui.Column(c.Key("cv-list-failed")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Padding(26).Children(func() {
		ui.Text(c, i18n.T("chat.renderFailed.title", "This message could not be displayed.")).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
	})
	c.After(time.Second) // try again: streaming or a refetch may have fixed the data
}

// chatList is the virtualized message list.
func (a *App) chatList(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, generating bool, pane ui.Element) {
	jumpRow := a.czJumpRow(ts) // a smooth scroll to a message (cz_jump.go)
	var list ui.Element
	// n1: 93e4024b a pending steer is not the live tail
	tail := n1LiveTailIndex(msgs, generating)
	if !a.ux34DockBuilding() {
		a.ltLoadEarlier(c, ts, msgs) // lt_window.go: the top reached pages back
	}
	split := cvSplitTreeOf(a.cvs.trees, a.current) != nil
	dockChat := a.ux34DockBuilding()
	ls := a.chatListState(ts)
	atEnd := ls.AtEnd() && jumpRow < 0                                    // msg_toolcull.go: rows above stay above
	lt, lrDef, lb, ll := a.qwQcListPad(8.25, cgListPadR, 6.5, cgListPadL) // cg_align.go
	if dockChat {
		lrDef, ll = 4, 4
	}
	var holdRowW, curListW float32
	if !dockChat {
		holdRowW, curListW = a.paneHoldRowW(pane, ts, split, ll, lrDef)
	}
	list = ui.List(c, ls, len(msgs), func(i int) {
		defer a.msgCullAtEnd(atEnd)()
		if ryJoined(msgs, i) { // ry_retrychain.go: drawn inside the reply it resumed
			ui.Column(c)
			if i == len(msgs)-1 {
				a.w6ListFooter(c, p, ts, msgs, generating)
			}
			return
		}
		end := ryChainEnd(msgs, i)
		last := i <= tail && tail <= end
		var row ui.Element
		if dockChat {
			row = ui.Column(c).Padding(0, 10, chatBlock, 10)
		} else {
			row = ui.Column(c).Padding(a.qwQcRowPad(0, 39, chatBlock, 19.5)) // qw_qc_compact.go
		}
		// pane_chrome.go: hold row width while any horizontal sidebar/panel moves.
		if holdRowW > 0 {
			row.Width(holdRowW)
		} else if !dockChat {
			a.paneNoteRestRow(pane, row)
		}
		hovered := row.Hovered()
		a.mpRowSmoke(c, row, msgs[i].ID) // mp_messages.go
		a.x1TxRow(row, msgs[i].ID)       // x1_translate.go: data-message-id
		// n3a_reply.go: reply menu, jump flash
		a.n3aRow(c, p, ts, row, msgs, i, last && generating)
		row.Children(func() {
			a.msgRow(c, p, ts, msgs, i, last && generating, hovered)
		})
		if i == len(msgs)-1 { // w6_imagegen.go: List lays out only its rows
			a.w6ListFooter(c, p, ts, msgs, generating)
		}
	})
	// Chat.tsx's top breath (pt-3 pb-2 above the list, 47+8.25 = 39+16.25;
	// p1: was 8.3, which put every row 0.05 low and, with the LayoutUnit
	// floor of an 18.2px line above, the mermaid box past a device-px
	// rounding edge: one device px low)
	// sits outside the scroller: rows scroll under the title strip's edge
	// clipped at the spacer, not into it. Quick Chat keeps its padding.
	if !a.qwQuickChat() {
		list.FillWidth().Grow(1).Margin(lt, 0, 0, 0)
		lt = 0
	} else {
		list.Fill()
	}
	// t2_listpad.go: the open dock drops the rail's clearance
	lr := a.t2ListPadR(list, ts, lrDef)
	a.czJumpList(c, ts)           // cz_jump.go
	a.msgSelNoteList(ts.id, list) // messages_chrome_select.go: the selection pill stays inside it
	a.z5ActWheel(list)            // z5_actwheel.go: any wheel ends a segment's anchor
	// w6_cardjump.go: a crew jump lands on its Task card
	a.w6CardJumpList(c, ts, list, lt)
	listW := list.Bounds().W
	if !dockChat && curListW > 0 && a.pc.animating && !split {
		listW = curListW
	}
	el, er := ccwExtra(listW, a.ccwMaxW(), ll, lr) // ccw_chatwidth.go
	if !dockChat {
		a.paneNoteRestGutter(pane, list.Bounds().W, ll, lr, el, er)
	}
	list.Padding(lt, lr+er, lb, ll+el).Justify(ui.Start)
	list.FontSmoothing(false) // messages_markdown.go: thin glyphs, as a browser's antialiased text
}

func (a *App) message(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, streaming, hovered bool) {
	if m.Role() == "user" {
		ui.Column(c).AlignItems(ui.End).Children(func() {
			for _, pt := range m.Message.Parts {
				if pt.Type == "file" {
					ui.Row(c).Gap(6.5).Padding(6.5, 9.75).Margin(0, 0, 4, 0).Radius(radiusXl).Border(1, p.Border).Background(p.Card).Children(func() {
						ui.Icon(c, luPaperclip).Size(iconSize, iconSize).TextColor(p.MutedForeground)
						name := pt.Filename
						if name == "" {
							name = pt.MediaType
						}
						ui.Text(c, name).FontSize(textSm).LineHeight(lhSm)
					})
				}
			}
			if txt := messageText(m); txt != "" {
				ui.Text(c, txt).Selectable().FontSize(textBody).LineHeight(czDenLH()).
					Padding(9.7, 13).Radius(24, 4, 24, 24).
					Background(p.ChatUserBg).TextColor(p.ChatUserFg).MaxWidthPercent(80)
			}
			row := ui.Row(c).Height(iconBtn).Margin(9.75, 0, 0, 0).Gap(3.25).AlignItems(ui.Center)
			toolbarFade(row, hovered || a.msgMenu == m.ID)
			row.Children(func() {
				a.versionNav(c, p, ts, m)
				if (ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}).build(c, p, luCopy, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
					c.WriteClipboard(messageText(m))
				}
			})
		})
		return
	}
	ui.Column(c).Padding(12.1, 13, 0, 15).Children(func() {
		for i := range m.Message.Parts {
			pt := &m.Message.Parts[i]
			lastPart := i == len(m.Message.Parts)-1
			switch {
			case pt.Type == "text":
				if strings.TrimSpace(pt.Text) == "" {
					continue
				}
				ui.Column(c).Margin(0, 0, 9.75, 0).Children(func() {
					if streaming && lastPart && pt.State != "done" {
						markdown.Stream(c, pt.Text, &a.md)
					} else {
						markdown.View(c, pt.Text, &a.md)
					}
				})
			case pt.Type == "reasoning":
				a.reasoning(c, p, m.ID, i, pt, streaming && lastPart)
			case pt.IsTool():
				a.toolBlock(c, p, pt)
			}
		}
		if !streaming {
			a.assistantActions(c, p, ts, m, hovered)
		}
	})
}

type toolbarKey struct{}

// toolbarFade is the message footer's [transition:opacity_150ms]: it
// fades in on hover, and out (the visibility held 150ms) after, along
// CSS's ease; the menu it opened keeps it shown.
func toolbarFade(row ui.Element, shown bool) {
	if o := row.AnimateWith(toolbarKey{}, boolf(shown), hoverDuration, cssEase); o < 1 {
		row.Opacity(o)
	}
}

func boolf(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

func (a *App) reasoning(c *ui.Context, p *theme.Palette, msgID string, idx int, pt *api.Part, live bool) {
	key := fmt.Sprintf("%s#r%d", msgID, idx)
	open, set := a.openTools[key]
	if !set {
		open = live && !truthy(a.settingAt("chat.autoCollapseReasoning")) // auto-collapse once done, or while streaming when enabled
	}
	label := i18n.T("reasoning.thought", "Thought")
	if live {
		label = i18n.T("reasoning.thinking", "Thinking...")
	}
	ui.Column(c).Gap(4).Margin(0, 0, 9.75, 0).Children(func() {
		h := ui.ButtonBase(c).Gap(4.9).AlignItems(ui.Center).Label(label)
		if h.Clicked() {
			a.openTools[key] = !open
		}
		h.Children(func() {
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			ic := luChevronRight
			if open {
				ic = luChevronDown
			}
			ui.Icon(c, ic).Size(11.4, 11.4).TextColor(p.MutedForeground)
		})
		if open && strings.TrimSpace(pt.Text) != "" {
			ui.Column(c).PaddingStart(9.75).BorderWidth(0, 0, 0, 2).BorderColor(p.Border).Children(func() {
				ui.Text(c, pt.Text).Selectable().FontSize(textSm).LineHeight(1.6).TextColor(p.MutedForeground)
			})
		}
	})
}

func (a *App) toolBlock(c *ui.Context, p *theme.Palette, pt *api.Part) {
	key := "tool:" + pt.ToolCallID
	open := a.openTools[key]
	status := map[string]string{
		"input-streaming":  "Pending",
		"input-available":  "Running",
		"output-available": "Done",
		"output-error":     "Error",
		"output-denied":    "Denied",
	}[pt.State]
	ui.Column(c).Radius(radiusXl).Border(1, p.CodeBlockEdge).Background(p.Card).Clip().Children(func() {
		h := ui.ButtonBase(c).Height(29.3).PaddingX(9.75).Gap(6.5).AlignItems(ui.Center).Label(pt.Tool())
		if h.Hovered() {
			h.Background(rowHover(p))
		}
		if h.Clicked() {
			a.openTools[key] = !open
		}
		h.Children(func() {
			ui.Icon(c, luWrench).Size(iconSize, iconSize).TextColor(p.MutedForeground)
			ui.Text(c, pt.Tool()).FontSize(textSm).LineHeight(lhSm).FontWeight(500).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			if pt.State == "input-streaming" || pt.State == "input-available" {
				ui.Spinner(c).FontSize(textXs).LineHeight(lhXs)
			}
			col := p.MutedForeground
			if pt.State == "output-error" {
				col = p.Destructive
			}
			ui.Text(c, status).FontSize(textXs).LineHeight(lhXs).TextColor(col)
			ic := luChevronRight
			if open {
				ic = luChevronDown
			}
			ui.Icon(c, ic).Size(11.4, 11.4).TextColor(p.MutedForeground)
		})
		if open {
			ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(p.CodeBlockEdge).Padding(chatBlock).Gap(chatStep).Children(func() {
				a.toolBlockBody(c, p, pt)
			})
		}
	})
}

// toolBlockBody is ToolContent outside the segment rail
// (ChatMessageCard's non-headless branch): Bash as BashToolContent,
// Edit/Write under a Changes/Content heading, ACP diffs under File
// Changes, anything else Arguments then Result.
func (a *App) toolBlockBody(c *ui.Context, p *theme.Palette, pt *api.Part) {
	pt = y1StripPart(pt) // y1_origin.go: model-only markers
	name := msgToolName(pt)
	switch {
	case name == "Bash":
		in := msgInput(pt)
		if cmd := msgStr(in["command"]); cmd != "" {
			msgToolSection(c).Children(func() {
				a.msgSectionTitle(c, p, "toolBlock.command", "Command")
				a.msgCodeBox(c, p, "cmd:"+pt.ToolCallID, cmd, "bash")
			})
		}
		a.msgBashBare(c, p, pt)
	case name == "Edit" || name == "Write":
		if a.w6EditBlock(c, p, pt, name) { // w6_diff.go
			a.msgResult(c, p, pt)
			return
		}
		key, fb := "toolBlock.changes", "Changes"
		if name == "Write" {
			key, fb = "toolBlock.content", "Content"
		}
		msgToolSection(c).Children(func() {
			a.msgSectionTitle(c, p, key, fb)
			if fp := msgStr(msgInput(pt)["file_path"]); fp != "" {
				ui.Text(c, fp).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
			}
			a.msgDiffBare(c, p, pt, name)
		})
		a.msgResult(c, p, pt)
	default:
		if diffs := toolACPDiffs(pt.Output); len(diffs) > 0 {
			msgToolSection(c).Children(func() {
				a.msgSectionTitle(c, p, "toolBlock.fileChanges", "File Changes")
				for i, d := range diffs {
					ui.Column(c.Key(fmt.Sprint("acpdiff", i))).Gap(3.25).Children(func() {
						ui.Text(c, d.Path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
						a.w6ACPDiff(c, p, pt.ToolCallID, i, d.Path, d.OldText, d.NewText) // w6_diff.go
					})
				}
			})
			return
		}
		a.msgArguments(c, p, pt)
		a.msgResult(c, p, pt)
	}
}

type toolACPDiff struct {
	Path    string `json:"path"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

// toolACPDiffs is tool.tsx's diffContents: an ACP tool output's
// {type:"diff", path, oldText, newText} entries: an array of them, or one.
func toolACPDiffs(out json.RawMessage) []toolACPDiff {
	if len(out) == 0 || !bytes.Contains(out, []byte(`"diff"`)) {
		return nil
	}
	return ltDecodeOnce(out, "acp", func() []toolACPDiff { return toolACPDiffsOf(out) })
}

func toolACPDiffsOf(out json.RawMessage) []toolACPDiff {
	type item struct {
		Type string `json:"type"`
		toolACPDiff
	}
	var list []item
	if json.Unmarshal(out, &list) != nil {
		var one item
		if json.Unmarshal(out, &one) != nil {
			return nil
		}
		list = []item{one}
	}
	var r []toolACPDiff
	for _, it := range list {
		if it.Type == "diff" && it.NewText != "" {
			r = append(r, it.toolACPDiff)
		}
	}
	return r
}

// assistantActions is the hover footer: copy, read aloud, regenerate,
// more, version switcher, then the time.
func (a *App) assistantActions(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, hovered bool) {
	// variant="ghost" as is: hover:bg-muted/50.
	btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}
	row := ui.Row(c).Height(iconBtn).Margin(16.25, 0, 6.5, -6.5).Gap(3.25).AlignItems(ui.Center)
	toolbarFade(row, hovered || a.msgMenu == m.ID)
	row.Children(func() {
		// Copy turns into a green check at scale-110 for 1.5s, the
		// button's transition-all duration-200 easing it in and out.
		copied := a.copiedMsg == m.ID && c.Now().Before(a.copiedUntil)
		if copied {
			c.After(a.copiedUntil.Sub(c.Now()))
		}
		cb, icon := btn, luCopy
		cb.dur = 200 * time.Millisecond
		if copied {
			cb.fg, cb.scale, icon = ui.Hex("#709476"), 1.1, luCheck
			if p.Dark {
				cb.fg = ui.Hex("#9ac3a4")
			}
		}
		if cb.build(c, p, icon, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
			c.WriteClipboard(messageText(m))
			a.copiedMsg, a.copiedUntil = m.ID, c.Now().Add(1500*time.Millisecond)
		}
		btn.build(c, p, luVolume2, "Read aloud")
		rb := btn
		rb.disabled = a.pickModel() == ""
		if rb.build(c, p, luRotateCcw, a1RegenLabel(rb.disabled)).Clicked() && !rb.disabled {
			a.regenerate(ts.id, m.ID)
		}
		more := btn.build(c, p, luEllipsis, i18n.T("chat.messageMenu.more", "More"))
		if more.Clicked() {
			a.msgMenu = m.ID
		}
		a.messageMenu(c, p, ts, m, more)
		a.versionNav(c, p, ts, m)
		at := m.CreatedAt
		if at == "" {
			at = m.Timestamp
		}
		if s := clockTime(at); s != "" {
			ui.MarkBlock(ui.Text(c, s).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).MarginStart(3.25), true) // z6: a <span>, no capture candidate
		}
	})
}

// versionNav is "‹ 2/2 ›" of a message with other versions: a reply that was
// regenerated, or a question that was edited. It shows without a hover, as on
// the phones: after Regenerate nothing else says the old reply is still there
// (X: @heyiwei5). It waits while a turn runs, as there.
func (a *App) versionNav(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message) {
	vc, vi := m.Metadata.VersionCount, m.Metadata.VersionIndex
	if vc == nil || *vc <= 1 || vi == nil {
		return
	}
	btn := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.4, fg: p.MutedForeground}
	busy := a.generating[ts.id]
	ui.Row(c.Key("msg-versions")).AlignItems(ui.Center).Shrink(0).Children(func() {
		b := btn
		b.disabled = *vi <= 0 || busy
		if b.build(c, p, luChevronLeft, i18n.T("chat.messageMenu.previousVersion", "Previous version")).Clicked() && !b.disabled {
			a.switchVersion(ts.id, m.ID, "prev")
		}
		ui.Text(c, fmt.Sprintf("%d/%d", *vi+1, *vc)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		b = btn
		b.disabled = *vi >= *vc-1 || busy
		if b.build(c, p, luChevronRight, i18n.T("chat.messageMenu.nextVersion", "Next version")).Clicked() && !b.disabled {
			a.switchVersion(ts.id, m.ID, "next")
		}
	})
}

// ---- markdown ----

// applyMarkdownTheme styles assistant Markdown as the Electron renderer:
// 13px at 1.6, Ioskeley Mono code, shiki one-light / one-dark-pro.
func (a *App) applyMarkdownTheme(p *theme.Palette) {
	a.mdPal = p
	codeFont := a.uiCodeFont()
	if a.w2MdSchemeStale(p) || (a.md.Theme != nil && a.md.Theme.CodeFont != codeFont) {
		a.md.Theme = nil
		a.msgUI.mdReady = false
	}
	if a.mdDark == p.Dark && a.md.Theme != nil {
		return
	}
	a.mdDark = p.Dark
	a.md.CodeClick = a.codeClicks // copy_on_select.go
	th := p.UI()
	ct := editor.DefaultTheme(th)
	tok := func(k editor.TokenKind, hex string, italic bool) {
		ct.Tokens[k] = editor.TokenStyle{Color: ui.Hex(hex), Italic: italic}
	}
	if p.Dark {
		ct.Text = ui.Hex("#abb2bf")
		tok(editor.TokenText, "#abb2bf", false)
		tok(editor.TokenKeyword, "#c678dd", false)
		tok(editor.TokenType, "#e5c07b", false)
		tok(editor.TokenFunction, "#61afef", false)
		tok(editor.TokenVariable, "#e06c75", false)
		tok(editor.TokenProperty, "#61afef", false)
		tok(editor.TokenConstant, "#d19a66", false)
		tok(editor.TokenNumber, "#d19a66", false)
		tok(editor.TokenString, "#98c379", false)
		tok(editor.TokenEscape, "#56b6c2", false)
		tok(editor.TokenRegexp, "#56b6c2", false)
		tok(editor.TokenComment, "#7f848e", true)
		tok(editor.TokenOperator, "#56b6c2", false)
		tok(editor.TokenPunctuation, "#abb2bf", false)
		tok(editor.TokenTag, "#e06c75", false)
		tok(editor.TokenAttribute, "#d19a66", false)
		tok(editor.TokenMeta, "#61afef", false)
	} else {
		ct.Text = ui.Hex("#383a42")
		tok(editor.TokenText, "#383a42", false)
		tok(editor.TokenKeyword, "#a626a4", false)
		tok(editor.TokenType, "#c18401", false)
		tok(editor.TokenFunction, "#4078f2", false)
		tok(editor.TokenVariable, "#e45649", false)
		tok(editor.TokenProperty, "#4078f2", false)
		tok(editor.TokenConstant, "#986801", false)
		tok(editor.TokenNumber, "#986801", false)
		tok(editor.TokenString, "#50a14f", false)
		tok(editor.TokenEscape, "#0184bc", false)
		tok(editor.TokenRegexp, "#0184bc", false)
		tok(editor.TokenComment, "#a0a1a7", true)
		tok(editor.TokenOperator, "#383a42", false)
		tok(editor.TokenPunctuation, "#383a42", false)
		tok(editor.TokenTag, "#e45649", false)
		tok(editor.TokenAttribute, "#986801", false)
		tok(editor.TokenMeta, "#4078f2", false)
	}
	a.w2MdSchemeTokens(p, ct)
	a.md.Theme = &markdown.Theme{
		FontSize:       textBody,
		CodeFont:       codeFont,
		LineHeight:     1.6,
		CodeLineHeight: 1.5,
		Text:           p.Foreground,
		Muted:          p.MutedForeground,
		Link:           p.Primary,
		Strong:         p.Foreground,
		StrongWeight:   600,
		CodeSize:       textSm / textBody,
		BlockSpacing:   0.75,
		ItemSpacing:    0.25,
		ListIndent:     1.7,
		// .alma-prose + Streamdown: list-inside markers in the text color,
		// ol/ul padding-left 0.5rem, li padding-block 0.125rem, nested
		// lists margin-left 1.5rem and margin-block 0.25rem.
		InsideMarkers:       true,
		Marker:              p.Foreground,
		ListPadding:         0.5,
		ListItemPadding:     0.125,
		NestedListIndent:    1.5,
		NestedListSpacing:   0.25,
		CodeBlockBackground: p.CodeBlockBg,
		CodeBlockBorder:     p.CodeBlockEdge,
		CodeBlockRadius:     radiusXl,
		CodeBlockPadding:    1, // p-4
		CodeColors:          ct,
	}
	a.md.CodeBlock = a.codeBlock
	a.md.Theme.RuleSpacing = fb1ProseRule // fb1_markdown.go
}

// codeBlock is the Electron CodeBlock: a 28px header (language, copy)
// over a divider, then the highlighted code.
func (a *App) codeBlock(c *ui.Context, b *markdown.CodeBlockView) {
	if a.w5CodeBlock(c, b) { // w5_codeblock.go
		return
	}
	p := paletteLight
	if a.mdDark {
		p = paletteDark
	}
	p = a.w2CodeBlockPal(p) // w2_mdtheme.go: the themed palette
	ui.Column(c).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Radius(radiusXl).Clip().Children(func() {
		ui.Row(c).Height(27).PaddingStart(6.5).PaddingEnd(3.25).Gap(4.875).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.CodeBlockEdge).Children(func() {
			if b.Language != "" {
				if ic := langIcon(b.Language); ic != nil {
					ui.Image(c, ic).Size(12, 12)
				}
				ui.Text(c, b.Language).Font(a.uiCodeFont()).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Unselectable()
			}
			ui.Spacer(c)
			key := fmt.Sprintf("code:%p:%d", &a.md, b.Index)
			copied := !a.copiedAt[key].IsZero() && c.Now().Sub(a.copiedAt[key]) < 2*time.Second
			icon := luCopy
			if copied {
				icon = luCheck
			}
			btn := ghostIcon{w: 19.5, radius: radiusXs, icon: 11.4, fg: p.MutedForeground}.build(c, p, icon, "Copy code")
			if btn.Clicked() && !b.Open {
				c.WriteClipboard(strings.TrimSuffix(b.Code(), "\n"))
				a.copiedAt[key] = c.Now()
				c.After(2 * time.Second)
			}
		})
		// pre p-4: Body pads em(0.25) on top, so add the rest.
		// z6: the <pre> (a capture candidate) holds that padding too.
		pre := ui.Column(c).Padding(13-3.25, 0, 0, 0)
		ui.MarkBlock(pre, false)
		pre.Children(func() {
			// p1: the pre is text-sm (rem), not the theme's code-span size
			// (.alma-prose's 0.9em, 11.7px) the Body takes.
			b.Body(c).FontSize(textSm)
		})
	})
}

// chatLoading is the pane before a thread's first fetch lands: a spinner;
// "Still loading…" once the watchdog has fired; and when a fetch failed or
// the watchdog gave up, what happened and Retry — never an endless spinner.
func (a *App) chatLoading(c *ui.Context, p *theme.Palette, ts *threadState) {
	ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Padding(0, 26, 0, 26).Children(func() {
		failed := ts.gaveUp || (ts.err != "" && ts.fetching == 0)
		if !failed {
			ui.Spinner(c).FontSize(textBody)
			if ts.slow {
				ui.Text(c, i18n.T("chat.loadSlow", "Still loading this conversation…")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
			return
		}
		ui.Text(c, i18n.T("chat.loadFailed", "Couldn't load this conversation")).FontSize(textBody).FontWeight(500).TextColor(p.Foreground)
		ui.Text(c, chatLoadDetail(ts)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxWidth(420).TextAlign(ui.Center)
		if ui.Button(c, i18n.T("chat.loadRetry", "Retry")).Margin(4, 0, 0, 0).Clicked() {
			a.retryThreadLoad(ts.id)
		}
	})
}

// retryThreadLoad starts over: a fresh fetch and, for the open thread, a
// fresh watchdog with its full patience.
func (a *App) retryThreadLoad(id string) {
	ts := a.state(id)
	ts.err, ts.gaveUp, ts.slow, ts.blockRetries = "", false, false, 0
	if ts.data != nil && len(ts.data.Messages) == 0 && !a.generating[id] {
		ts.data = nil
	}
	if ts.fetching == 0 {
		a.fetchThread(id)
	}
	if a.current == id {
		a.gb1Watch(id)
	}
}

// chatLoadDetail says why a thread didn't load, in words rather than Go's
// transport errors.
func chatLoadDetail(ts *threadState) string {
	e := ts.err
	switch {
	case e == "", strings.Contains(e, "deadline exceeded"), strings.Contains(e, "Timeout"):
		return i18n.T("chat.loadTimedOut", "Alma's server didn't answer in time.")
	case strings.Contains(e, "connection refused"), strings.Contains(e, "EOF"), strings.Contains(e, "connection reset"):
		return i18n.T("chat.loadNoServer", "Alma's server isn't answering. It may be restarting.")
	}
	return e
}

// The composer stands in the messages' column, as T3 Code's does (its
// composer and messages share one --chat-content-max-width): its left edge
// on a reply's text (cmpColAlign), its right edge on
// a user bubble's, which follows the dock opening (listR is the list's
// right padding, t2_listpad.go), and a pb-4 of air under it rather than
// hugging the window's bottom corner.
const (
	cmpColPadL = cgListPadL + 19.5 + cmpColAlign // the list's inset and a row's px
	// cmpColAlign brings the box's left edge in to the reply text's, so
	// the composer stands under the column it writes into: its left edge
	// on the reply text's, its right on the user bubble's.
	cmpColAlign = 13
	cmpColPadR  = 39 // a row's right px, past the list's
	cmpColPadB  = 13 // pb-4
)

// A narrow pane (a small window, the dock open, a wide sidebar) gives the
// composer's toolbar the room instead: below 720 it keeps the old 9.75
// insets, from 960 it stands in the column, and between it eases from one
// to the other, so a resize never makes it jump.
// maxW is Chat Width's column (ccw_chatwidth.go): the composer takes the
// same extra margins as the list, so its edges stay on the rows'.
func cmpInColumn(col ui.Element, listR, maxW float32) {
	cmpInColumnW(col, listR, maxW, col.Bounds().W)
}

func cmpInColumnW(col ui.Element, listR, maxW, w float32) {
	f := float32(1)
	if w > 0 {
		f = min(max((w-720)/240, 0), 1)
	}
	lerp := func(a, b float32) float32 { return a + (b-a)*f }
	el, er := ccwExtra(w, maxW, cgListPadL, listR)
	col.Padding(0, lerp(9.1, listR+cmpColPadR)+er, lerp(9.75, cmpColPadB), lerp(9.75, cmpColPadL)+el)
}

// cmpInBotIMColumnW stands the composer on a bot room's or bot DM's IM
// bubble column (bots_im.go): the stream has no timeline rail and no
// extra row padding (its bubbles span [botIMPadX+el, w-botIMPadX-er]),
// so the composer takes the same column instead of chatList's deeper
// insets (which left it narrower than the bubbles). Below 560pt (where
// ccwExtra is always 0) it eases back toward the 9.75/9.1 insets so the
// toolbar keeps its room and the composer is never narrower than the
// stream.
func cmpInBotIMColumnW(col ui.Element, maxW, w float32) {
	f := float32(1)
	if w > 0 {
		f = min(max((w-380)/180, 0), 1)
	}
	lerp := func(a, b float32) float32 { return a + (b-a)*f }
	el, er := ccwExtra(w, maxW, botIMPadX, botIMPadX)
	col.Padding(0, lerp(9.1, botIMPadX)+er, lerp(9.75, cmpColPadB), lerp(9.75, botIMPadX)+el)
}
