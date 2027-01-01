package app

// Port of origin herdr/PaneView.tsx: one pane, its chat when the agent keeps
// a transcript Alma can read, its terminal otherwise, and a switch between
// the two; on a remote computer, a way to its whole screen too.

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type (
	hdcThumbXKey  struct{}
	hdcThumbWKey  struct{}
	hdcModeFadeK  struct{}
	hdcSegStKey   struct{}
	hdcHoverBgKey struct{}
	hdcHeadStKey  struct{}
)

const hdcHeadGap = 9.75

type hdcHeadSt struct {
	winW    float32
	mainNow float32
	simDock bool
}

const hdcViewModePref = "alma.herdr.viewMode"

// hdcViewModeGet returns the saved Herdr main-pane view preference ("chat" or "terminal").
func hdcViewModeGet() string {
	var v string
	if artPrefGet(hdcViewModePref, &v) && v == "terminal" {
		return "terminal"
	}
	return "chat"
}

// hdcViewModeSet persists the Herdr main-pane view preference ("chat" or "terminal").
func hdcViewModeSet(mode string) {
	if mode == "screen" || mode == "terminal" {
		artPrefSet(hdcViewModePref, "terminal")
		return
	}
	artPrefSet(hdcViewModePref, "chat")
}

// hdcPaneHasLiveTerminal reports whether the pane currently has a live
// terminal screen that can be rendered in the main view. Sleeping panes and
// archived read-only previews have no live PTY.
func hdcPaneHasLiveTerminal(sel *hdcSel, ps *hdcPaneSt) bool {
	if sel == nil || sel.Backend == nil || sel.Pane.ID == "" {
		return false
	}
	if ps != nil && ps.readOnly {
		return false
	}
	return !sel.Pane.Sleeping
}

// hdcPaneEffectiveMode resolves whether a Herdr pane renders its chat ("chat")
// or its full-pane terminal ("screen") in the main area.
func hdcPaneEffectiveMode(sel *hdcSel, ps *hdcPaneSt, chatCapable bool) string {
	if !chatCapable {
		return "screen"
	}
	if !hdcPaneHasLiveTerminal(sel, ps) {
		return "chat"
	}
	if ps != nil && (ps.mode == "chat" || ps.mode == "screen") {
		return ps.mode
	}
	if hdcViewModeGet() == "terminal" {
		return "screen"
	}
	return "chat"
}

// hdcMainShowsScreen reports whether sel's terminal is currently mounted (or
// transitioning to/from mounted) in the main Herdr pane rather than the dock.
// When true, the right dock yields its duplicate agent terminal session so the
// same PTY screen is never rendered in two places at once.
func (a *App) hdcMainShowsScreen(sel *hdcSel) bool {
	if sel == nil || sel.Backend == nil || a.bpFocusActive() {
		return false
	}
	s := a.hdcSt()
	ps := s.panes[sel.HostID+":"+sel.Pane.ID]
	chatCapable := sel.Pane.OpensAsChat() || a.hdcRestartOf(sel).Running()
	if hdcPaneEffectiveMode(sel, ps, chatCapable) == "screen" {
		return true
	}
	return ps != nil && ps.shown == "screen"
}

// hdcSetPaneMode switches a chat-capable Herdr pane between "chat" and
// full-pane "screen" (Terminal), optionally persisting the view preference.
// Moving to full-pane Terminal yields the right dock's agent terminal session
// so the same PTY is never mounted twice simultaneously.
func (a *App) hdcSetPaneMode(sel *hdcSel, ps *hdcPaneSt, next string, persist bool) {
	if sel == nil || ps == nil {
		return
	}
	if next == "terminal" {
		next = "screen"
	}
	if next != "chat" && next != "screen" {
		return
	}
	if next == "screen" && !hdcPaneHasLiveTerminal(sel, ps) {
		return
	}
	ps.mode = next
	if persist {
		hdcViewModeSet(next)
	}
	if next == "screen" {
		if dock := a.artS(); dock.hd {
			dock.term.agentWant = false
			if dock.term.active == artTermAgentID {
				if len(dock.term.sessions) > 0 {
					dock.term.active = dock.term.sessions[0].id
				} else {
					dock.term.active = ""
					if dock.open && dock.tab == artTabTerminal {
						a.artSetOpen(false)
					}
				}
			}
		}
		if tp := a.hdtPaneOf(sel); tp != nil {
			st := a.hdtScreenFor(tp)
			st.focusReq = true
			if st.hadSize {
				st.remounted = true
			}
		}
		ps.screenFocused = sel.Pane.ID
	} else {
		ps.screenFocused = ""
		ps.focusComposer = true
	}
}

// hdcPane is the selected herdr pane: header, then its chat or terminal.
func (a *App) hdcPane(c *ui.Context, p *theme.Palette) {
	sel := a.hdcSelection()
	if sel == nil || sel.Backend == nil {
		a.hdcLeave()
		return
	}
	s, ps := a.hdcSync(sel)
	pane := sel.Pane
	a.hdcNewArrive(sel, ps) // hdc_newline.go: before it is marked read
	// Read while it is open: on arrival and whenever it moves.
	a.hdcSeen(sel)
	if seen := pane.ID + "\x00" + pane.AgentStatus; ps.seen != seen {
		ps.seen = seen
		a.hdsMarkSeen(sel.HostID, pane.ID)
	}
	restart := a.hdcRestartOf(sel)
	// herdr forgets the session for a moment while a restart has the agent
	// quit: stay on the chat through it.
	chatCapable := pane.OpensAsChat() || restart.Running()
	current := hdcPaneEffectiveMode(sel, ps, chatCapable)
	if ps.shown == "" {
		ps.shown = current
	}

	tp := a.hdtPaneOf(sel)
	// No gutter for the dock's rail: its tools are in the header
	// (hdcStripTools), not floating over the pane.
	root := ui.Row(c.Key("hdc-root")).Grow(1).FillWidth().FillHeight().MinHeight(0)
	root.Children(func() {
		ui.Column(c.Key("hdc-main")).Grow(1).FillHeight().MinHeight(0).MinWidth(0).Children(func() {
			var info *herdr.AgentSettings
			home := ""
			if chatCapable && s.store != nil {
				st := s.store.State()
				info, home = st.Settings, st.Home
			}
			a.hdcHeader(c, p, sel, ps, restart, chatCapable, current, info, home)
			renderAgentBody := func() {
				if qq2006On() {
					lead := hdcSubtitle(pane)
					if lead == "" {
						lead = pane.ConversationTitle()
					}
					a.qq2006ChatBanner(c, p, pane.ID, lead, "", pane.AgentStatus == string(herdr.StatusBlocked))
				}
				// Other chats opened beside this one share the area under the
				// header (hdc_split.go), as Alma's threads do.
				a.hdcSplitHost(c, p, sel, func() {
					// Chat and screen hand over with a quick crossfade (AnimatePresence
					// mode="wait": 0.08s out, then 0.18s in); moving between panes
					// does not animate.
					body := ui.Column(c.Key("hdc-body")).Grow(1).MinWidth(0).MinHeight(0).FillWidth()
					var o float32 = 1
					if ps.shown != current {
						o = body.AnimateWith(hdcModeFadeK{}, 0, 80*time.Millisecond, hdcEaseOut)
						if body.Settled(hdcModeFadeK{}) {
							ps.shown = current
						}
					} else {
						o = body.AnimateWith(hdcModeFadeK{}, 1, 180*time.Millisecond, hdcEaseOut)
					}
					body.Opacity(o)
					a.n3bTakePaneFocus(c, ps, tp, pane.ID, current) // n3b: a sidebar pick
					body.Children(func() {
						if ps.shown == "chat" {
							ps.screenFocused = ""
							a.hdcChatView(c.Key("hdc-chat-"+pane.ID), p, s, ps, restart)
						} else {
							// PaneView passes autoFocus to the screen: picking Terminal, or
							// a pane opening on it, puts the typing there at once.
							if ps.screenFocused != pane.ID {
								ps.screenFocused = pane.ID
								a.hdtScreenFor(tp).focusReq = true
							}
							a.hdtScreen(c.Key("hdc-screen-"+pane.ID), p, tp)
						}
					})
				})
			}
			if qq2006On() {
				badge := hdcSubtitle(pane)
				alert := pane.AgentStatus == string(herdr.StatusBlocked)
				if alert {
					badge = i18n.T("qq2006.badgeWaiting", "Waiting for reply!")
				} else if pane.AgentStatus == string(herdr.StatusWorking) {
					badge = i18n.T("qq2006.badgeTyping", "Typing…")
				}
				a.qq2006ChatWindow(c, p, qq2006WinOpts{
					key:        "hd-" + pane.ID,
					seed:       pane.ID,
					title:      pane.ConversationTitle(),
					badge:      badge,
					badgeAlert: alert,
					focused:    true,
					onMin:      func() { a.sidebarShown = !a.sidebarShown },
					onMax:      func() { a.sidebarShown = !a.sidebarShown },
					onClose:    func() { a.navigate("/agents") },
				}, renderAgentBody)
			} else {
				renderAgentBody()
			}
		})
		// The docked simulator sits right of the pane column (PaneView).
		a.hdtSimulatorDock(c.Key("hdc-dock"), p, tp)
	})
}

// hdcSubtitle is the title's tooltip: workspace · status · folder.
func hdcSubtitle(pane herdr.ChatPane) string {
	var parts []string
	if pane.WorkspaceLabel != "" {
		parts = append(parts, pane.WorkspaceLabel)
	}
	if pane.Agent != "" || pane.Disconnected != nil {
		parts = append(parts, hdcPaneStatusLabel(pane))
	}
	if cwd := herdr.ChatShortCwd(pane.Cwd); cwd != "" {
		parts = append(parts, cwd)
	}
	return strings.Join(parts, " · ")
}

func hdcPaneStatusLabel(pane herdr.ChatPane) string {
	if pane.Disconnected != nil {
		return i18n.T("herdr.status.disconnected", "Disconnected")
	}
	if pane.UsageLimit != nil {
		return i18n.T("herdr.status.usageLimit", "Usage limit")
	}
	return hdcStatusLabel(pane.AgentStatus)
}

func hdcStatusLabel(status string) string {
	switch status {
	case "blocked":
		return i18n.T("herdr.status.blocked", "Needs input")
	case "working":
		return i18n.T("herdr.status.working", "Working")
	case "done":
		return i18n.T("herdr.status.done", "Done")
	case "idle":
		return i18n.T("herdr.status.idle", "Idle")
	}
	return i18n.T("herdr.status.unknown", "—")
}

// hdcPaneAgent returns the effective agent kind for a Herdr pane's mark:
// the active/session agent (preserving omp over pi), falling back to a
// disconnected session's agent. Returns "" for plain shells.
func hdcPaneAgent(pane herdr.ChatPane) string {
	if a := herdr.SlashAgent(pane.Agent, pane.SessionAgent); a != "" {
		return a
	}
	if pane.Disconnected != nil && pane.Disconnected.Agent != "" {
		return pane.Disconnected.Agent
	}
	return ""
}

// hdcHeaderAgentMark renders the current agent's brand mark right before the
// conversation title in a Herdr pane header. Plain shells and unknown agents
// render nothing so no blank gap appears after "/".
func hdcHeaderAgentMark(c *ui.Context, p *theme.Palette, pane herdr.ChatPane) ui.Element {
	agent := hdcPaneAgent(pane)
	if !hdsHasAgentMark(agent) {
		return ui.Element{}
	}
	return hdsAgentMark(c.Key("hdc-agent-mark"), p, agent, false, false).MarginEnd(-1.5)
}

// hdcHeaderSpaceW is what the project's mark takes of the title's row: the
// mark, its gap and its margin.
const hdcHeaderSpaceW = hdsRowMarkW + 6.5 - 1.5

// hdcHeaderSpace starts a herdr header's title: the project's mark as its
// rows in the sidebar wear it (its logo, else its letter), its name and "/".
// It tells whether there was a mark; a space no longer there has none.
func (a *App) hdcHeaderSpace(c *ui.Context, p *theme.Palette, sel hdsSel, id, name string) bool {
	var l hdsWsLook
	if sel.Store != nil && id != "" {
		a.hdsPollWsIcons(sel) // the sidebar may be on another computer
		l = a.hdsWsLookOf(sel, id)
	}
	marked := l.img != nil || l.letter != ""
	if marked {
		hdsWsMark(c.Key("hdc-space-mark"), p, l, hdsRowMarkW, 1).MarginEnd(-1.5)
	}
	ui.Text(c, name).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).SingleLine()
	ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(.5)).Shrink(0)
	return marked
}

func (a *App) hdcHeader(c *ui.Context, p *theme.Palette, sel *hdcSel, ps *hdcPaneSt, restart *hdcRestart, chatCapable bool, current string, info *herdr.AgentSettings, home string) {
	pane := sel.Pane
	// h-12 pr-[18px] pl-[22px] gap-3. The title is leading-5 (16.25; m2).
	a.hdcBoardEffect(ps) // bd_chatlink.go
	padStart, padEnd := float32(22), float32(18)
	head := ui.Row(c.Key("hdc-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(hdcHeadGap)
	if a.cv.barStart > 0 && sbNavInCluster() {
		// Up in the window's top strip, past back and forward, on the line
		// of the dock's tabs (art-tabbar: 39 high from the window's top),
		// rather than on a row of its own under the strip: the
		// conversation gets that height back. Its middle is the strip's
		// line (chromeMid), level with the traffic lights and the cluster.
		padStart = max(a.cv.barStart, 22)
		padEnd = a.hdcHeadEnd(p.Dark)
		head.Margin(-topBarH+chromeMid-39/2, 0, 0, 0).DragWindow()
	}
	head.PaddingStart(padStart).PaddingEnd(padEnd)
	head.Children(func() {
		// Compute the dock tools' available room strictly from head's width and
		// non-shrinking siblings (plus fixed minimums for title and branch),
		// never from tb-tools' own prior width or spacer/title bounds — feeding
		// tb-tools' 2-frame-lagged width back into itself oscillated between
		// folded and overflowing every frame in narrow windows.
		siblings := 0
		fixedW := float32(0)
		unmeasured := false
		addFixed := func(el ui.Element, marginX float32) {
			if el == (ui.Element{}) {
				return
			}
			siblings++
			if b := el.LayoutBounds(); b.H <= 0 {
				unmeasured = true
			} else {
				fixedW += b.W + marginX
			}
		}

		boardEl := a.hdcBoardCrumb(c, p, sel, ps) // a card's chat: its board, in the workspace's place
		onBoard := boardEl != (ui.Element{})
		addFixed(boardEl, -3.25)

		title := func() {
			ui.Row(c).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(6.5).Children(func() {
				if pane.WorkspaceLabel != "" && !onBoard {
					on := a.hdsOnHost(a.hdsSelected(), sel.HostID)
					if on.Host == nil || on.Host.ID != sel.HostID {
						on = hdsSel{} // another computer's space can have the same id
					}
					if a.hdcHeaderSpace(c, p, on, pane.WorkspaceID, pane.WorkspaceLabel) {
						fixedW += hdcHeaderSpaceW // the title keeps its least beside it
					}
				}
				hdcHeaderAgentMark(c, p, pane)
				ui.Text(c, pane.ConversationTitle()).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if pane.CanRestart() {
					ui.Icon(c, hdciChevronDown).Size(9.75, 9.75).Margin(0, 0, 0, -3.25).TextColor(p.MutedForeground.Alpha(.6)).Shrink(0)
				}
			})
		}
		if pane.CanRestart() {
			// Restarting lives here too, for an agent that is idle but stuck.
			b := ui.ButtonBase(c.Key("hdc-title")).MinWidth(0).Shrink(1).ClipX().Margin(0, 0, 0, -6.5).Padding(3.25, 6.5).Radius(radiusMd).
				AlignItems(ui.Center).Label(pane.ConversationTitle())
			szTitleTip(c, p, b, hdcSubtitle(pane)) // z6: title=, the system tooltip
			if b.Hovered() || ps.menuOpen {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(title)
			if b.Clicked() {
				ps.menuOpen = !ps.menuOpen
			}
			a.hdcRestartMenu(c, p, b, sel, ps, restart)
			fixedW += cvCrumbMinW - 6.5
		} else {
			z6Title(c, p, ui.Row(c.Key("hdc-title")).MinWidth(0).Shrink(1).ClipX(), hdcSubtitle(pane)).Children(title) // z6: title=, the system tooltip
			fixedW += cvCrumbMinW
		}
		siblings++

		if hdcBranch(c, p, info, home) { // hdc_sessioninfo.go: the branch, by the title
			siblings++
			fixedW += hdcBranchMinW
		}
		addFixed(a.hdcOngoingChip(c, p, sel, ps), 0) // hd_ongoing.go: the goal and loop
		ui.Spacer(c.Key("hdc-head-spacer")).Grow(1)
		siblings++
		if len(sel.Siblings) > 1 {
			on := 0
			labels := make([]string, len(sel.Siblings))
			tips := make([]string, len(sel.Siblings))
			for i, sib := range sel.Siblings {
				labels[i], tips[i] = strconv.Itoa(i+1), sib.Title
				if sib.ID == pane.ID {
					on = i
				}
			}
			i, segEl := hdcSegmentsOpts(c, p, "hdc-siblings", "", labels, tips, nil, on, true)
			addFixed(segEl, 0)
			if i >= 0 && i != on {
				a.navigate(herdr.PaneRoute(sel.HostID, sel.Siblings[i].ID)) // n3b: a Link, which asks for no focus
			}
		}
		// First-class Chat / Terminal view switcher in the main pane header
		// (Discord: tovelo): lets users read the full-width agent terminal
		// directly in the main area without needing the right sidebar dock.
		if chatCapable {
			hasLiveTerm := hdcPaneHasLiveTerminal(sel, ps)
			on := 0
			if current == "screen" {
				on = 1
			}
			labels := []string{i18n.T("herdr.pane.chat", "Chat"), i18n.T("herdr.pane.screen", "Terminal")}
			termTip := i18n.T("herdr.pane.screenTip", "Terminal view")
			if !hasLiveTerm {
				termTip = i18n.T("herdr.pane.terminalUnavailable", "Terminal is unavailable while this session is sleeping")
			}
			tips := []string{i18n.T("herdr.pane.chatTip", "Chat view"), termTip}
			disabled := []bool{false, !hasLiveTerm}
			i, modeEl := hdcSegmentsOpts(c, p, "hdc-mode", i18n.T("herdr.pane.view", "View"), labels, tips, disabled, on, false)
			addFixed(modeEl, 0)
			if i >= 0 {
				a.hdcSetPaneMode(sel, ps, []string{"chat", "screen"}[i], true)
			}
		}
		addFixed(a.hdtSimulatorButton(c.Key("hdc-sim"), p, a.hdtPaneOf(sel)), -4.875)
		if sel.Remote && !a.hdsNoDisplay(sel.HostID) {
			tip := i18n.T("herdr.remoteScreen.open", "See and control {{name}}'s screen", "name", sel.HostName)
			b := ghostIcon{w: 26, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground}.build(c.Key("hdc-remote"), p, hdciMonitor, tip)
			b.Margin(0, -4.875, 0, 0)
			addFixed(b, -4.875)
			if b.Clicked() {
				a.hdtOpenRemoteScreen(sel)
			}
		}

		winW, _ := c.Size()
		simDock := a.hdt().dock != nil && a.hdt().dock.Host == sel.HostID
		hst := ui.Local(head, hdcHeadStKey{}, func() hdcHeadSt {
			return hdcHeadSt{winW: winW, mainNow: a.pc.mainNow, simDock: simDock}
		})
		geomChanged := hst.winW != winW || hst.mainNow != a.pc.mainNow || hst.simDock != simDock
		if geomChanged {
			hst.winW, hst.mainNow, hst.simDock = winW, a.pc.mainNow, simDock
		}
		headB := head.LayoutBounds()
		room := float32(0)
		if headB.H > 0 && !unmeasured {
			headW := headB.W
			if geomChanged {
				if a.pc.mainNow > 0 {
					if !simDock || headW > a.pc.mainNow {
						headW = a.pc.mainNow
					}
				} else if winW > 0 && headW > winW {
					headW = winW
				}
			}
			room = max(0, headW-padStart-padEnd-fixedW-float32(siblings)*hdcHeadGap)
		}
		a.hdcStripTools(c, p, room, headB.H <= 0 || unmeasured || geomChanged) // tb_strip.go: the dock's tools, as a conversation's strip has them
	})
}

// hdcHeadEnd is the room the herdr header leaves at its end once it is up
// in the window's top strip: on Windows and Linux the window's own buttons
// sit there, unless the dock (which pads its tab bar for them) is open.
// Its tools ran under minimize and maximize (Discord: 羡鱼).
func (a *App) hdcHeadEnd(dark bool) float32 {
	room := a.gwmChromeRightPadding(dark)
	if room == 0 || a.artS().open {
		return 18
	}
	return room + 18
}

type hdcSegSt struct {
	init bool
}

// hdcSegments is the SEGMENTS group with its sliding Thumb (layoutId on
// SPRING); it returns the segment clicked, or -1. A radio name makes it
// origin's role="radiogroup" aria-label={radio} of role="radio" buttons.
func hdcSegments(c *ui.Context, p *theme.Palette, key, radio string, labels, tips []string, on int, tabular bool) int {
	i, _ := hdcSegmentsOpts(c, p, key, radio, labels, tips, nil, on, tabular)
	return i
}

func hdcSegmentsOpts(c *ui.Context, p *theme.Palette, key, radio string, labels, tips []string, disabled []bool, on int, tabular bool) (int, ui.Element) {
	clicked := -1
	row := ui.Row(c.Key(key)).Shrink(0).AlignItems(ui.Center).Radius(7).Background(p.Foreground.Alpha(.045)).Padding(1.625)
	if radio != "" { // fa4
		row.Role(ui.RoleRadioGroup).Label(radio)
	}
	st := ui.Local(row, hdcSegStKey{}, func() hdcSegSt { return hdcSegSt{} })
	segs := make([]ui.Element, len(labels))
	row.Children(func() {
		thumb := ui.Box(c.Key("thumb")).Absolute().Top(1.625).Height(22).Radius(5).PassThrough()
		if p.Dark {
			thumb.Background(p.Foreground.Alpha(.1))
		} else {
			thumb.Background(p.Background).Shadow(0, 0, 0, .5, p.Border).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .05))
		}
		// Absolute children paint above their siblings, so the segments
		// sit in an absolute row over the thumb; clear copies in the flow
		// give the group its size.
		for i, label := range labels {
			ui.Box(c.Key("size"+strconv.Itoa(i))).Height(22).Padding(0, 8.125).AlignItems(ui.Center).PassThrough().Children(func() {
				t := ui.Text(c, label).FontSize(12).LineHeight(1.4).TextColor(ui.RGBA(0, 0, 0, 0))
				if tabular {
					t.FontFeatures("tnum")
				}
			})
		}
		ui.Row(c.Key("segs")).Absolute().Left(1.625).Top(1.625).Bottom(1.625).Right(1.625).AlignItems(ui.Center).Children(func() {
			for i, label := range labels {
				dis := disabled != nil && i < len(disabled) && disabled[i]
				b := ui.ButtonBase(c.Key(i)).Height(22).Radius(5).Padding(0, 8.125).AlignItems(ui.Center).Label(label).Disabled(dis)
				if radio != "" { // fa4
					b.Role(ui.RoleRadio).Checked(i == on)
				}
				if tips != nil && i < len(tips) && tips[i] != "" {
					szTitleTip(c, p, b, tips[i]) // z6: title=, the system tooltip
				}
				fg := p.MutedForeground
				if i == on || (!dis && b.Hovered()) {
					fg = p.Foreground
				}
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Children(func() {
					t := ui.Text(c, label).FontSize(12).LineHeight(1.4).TextColor(fg) // m2: the reference's 16.8
					if tabular {
						t.FontFeatures("tnum")
					}
				})
				if !dis && b.Clicked() {
					clicked = i
				}
				segs[i] = b
			}
		})
		// Window coordinates, the previous frame's: the thumb is placed
		// within the row.
		r, rr := segs[on].LayoutBounds(), row.LayoutBounds()
		if r.W > 0 && rr.W > 0 {
			x, w := r.X-rr.X, r.W
			if !st.init {
				st.init = true
				thumb.Jump(hdcThumbXKey{}, x)
				thumb.Jump(hdcThumbWKey{}, w)
			}
			x = thumb.Spring(hdcThumbXKey{}, x, hdcSpring)
			w = thumb.Spring(hdcThumbWKey{}, w, hdcSpring)
			thumb.Left(x).Width(w)
		} else {
			thumb.Hidden(true)
			c.Invalidate() // laid out by the next frame
		}
	})
	return clicked, row
}

// hdcRestartMenu is the title's popover: Restart, and Restart & Continue.
func (a *App) hdcRestartMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, sel *hdcSel, ps *hdcPaneSt, restart *hdcRestart) {
	open := ps.menuOpen
	shown := ps.menuPres.shown(open)
	if !shown {
		return
	}
	busy := restart.Running()
	name := sel.Pane.AgentName()
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(4, 0, 0, 0)
		ps.menuPres.radix(panel, open, 0, 0, 0, 0)
		menuPanel(panel, p, 208)
		panel.Children(func() {
			item := func(key, title, detail, then string) {
				b := ui.ButtonBase(c.Key(key)).FillWidth().Column().AlignItems(ui.Start).Gap(1.625).Radius(radiusMd).
					Padding(4.875, 8.125).Label(title).Disabled(busy)
				// While busy, Disabled is the opacity-50 (mygo's ownAlpha).
				if !busy && b.Hovered() {
					b.Background(p.Muted)
				}
				b.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6.5).Children(func() {
						ui.Icon(c, hdciRotateCw).Size(11.375, 11.375).TextColor(p.MutedForeground)
						ui.Text(c, title).FontSize(13).TextColor(p.Foreground)
					})
					ui.Text(c, detail).FontSize(11.5).TextColor(p.MutedForeground).PaddingStart(17.875).TextAlign(ui.Start) // pl-[22px], under the title past its icon
				})
				if b.Clicked() && open && !busy {
					a.hdcRestartAgent(sel, then)
					ps.menuOpen = false
				}
			}
			item("restart", i18n.T("herdr.restart.restart", "Restart {{name}}", "name", name),
				i18n.T("herdr.restart.restartDetail", "Quit and open the same session"), "")
			item("continue", i18n.T("herdr.restart.continue", "Restart & Continue"),
				i18n.T("herdr.restart.continueDetail", "Then send “{{prompt}}”", "prompt", hdcContinuePrompt()), hdcContinuePrompt())
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			ps.menuOpen = false
		}
	})
}

// hdcContinuePrompt is what "Restart & Continue" sends, in the UI language
// (Discord: humorce; it was always "继续").
func hdcContinuePrompt() string {
	return i18n.T("herdr.restart.continuePrompt", "Continue")
}
