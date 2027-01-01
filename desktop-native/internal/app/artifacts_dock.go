package app

// The dock itself (ArtifactSidebar.tsx's "Main sidebar"): the width/opacity
// transition, the left-edge resize handle, the tab bar (compact mode, the
// "…" fold menu, pin and close) and the content area.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type (
	artWidthKey   struct{}
	artOpacityKey struct{}
	artGripKey    struct{}
)

type artTab struct {
	id    string
	key   string
	label string
	icon  *ui.SVG
}

var artAllTabs = []artTab{
	{artTabFiles, "artifactsUi.tabFiles", "Files", artIFolderTree},
	{artTabDiff, "artifactsUi.tabChanges", "Changes", artIFileDiff},
	{artTabCommit, "artifactsUi.tabCommit", "Commit", artIGitCommitHorizontal},
	{artTabTerminal, "artifactsUi.tabTerminal", "Terminal", artITerminal},
	{artTabPreview, "artifactsUi.tabBrowser", "Browser", artIGlobe},
	{artTabOutputs, "outputs.files", "Outputs", outIPanel},
	{artTabAgents, "outputs.subagents", "Subagents", hdciUsers}, // dock_agents.go
	{artTabBoard, "board.title", "Boards", bdIKanban},           // bd_dock.go
	{artTabLegion, "legion.tab", "Legion", lgIFlag},             // lg_battle.go
	{artTabSideChat, "chat.sideChat.label", "Side chat", piMessagesSquare}, // ux34_side_chat.go
	{artTabMentions, "mentions.tab", "Mentions", artIAtSign},
}

// artTabs is the tab list: mentions only while the composer has something
// attached (never in a herdr chat), Subagents only once the chat started
// one, Boards in an Alma chat only when its project has a board (each, or
// while it is the tab shown).
func (s *artState) tabs() []artTab {
	out := s.tabList[:0]
	for _, t := range artAllTabs {
		switch {
		case t.id == artTabMentions && (s.hd || !s.mentionsVisible):
			continue
		case t.id == artTabAgents && !s.agentsVisible && s.tab != artTabAgents:
			continue
		case t.id == artTabBoard && !s.hd && !s.boardVisible && s.tab != artTabBoard:
			continue
		case t.id == artTabLegion && !s.legionVisible && s.tab != artTabLegion:
			continue
		case t.id == artTabSideChat && s.sideChatHidden && s.tab != artTabSideChat:
			continue
		case s.featTabHidden(t.id): // features_shown.go
			continue
		}
		out = append(out, t)
	}
	out = append(out, s.pluginTabs...) // plp_panel.go
	s.tabList = out
	return out
}

func (t artTab) title() string {
	if t.key == "" { // a plugin's name for its panel
		return t.label
	}
	return i18n.T(t.key, t.label)
}

// artSidebarOccupied is sidebarOccupied: the main sidebar card plus its
// 10px overhang (none under a retro theme), 0 while collapsed. It is the
// width sbLayer gives the sidebar: the stale a.sidebarWidth (260 whatever
// the sidebar was dragged to) made the filled dock wider than the room
// left by a wider sidebar, and the window cut its tab bar's restore and
// close buttons off.
func (a *App) artSidebarOccupied() float32 {
	if !a.sidebarShown {
		return 0
	}
	w := a.sbLaidW()
	if qq2006On() {
		return w + 8
	}
	return w3Num(w+10, w)
}

// sbLaidW is the sidebar's width as sbLayer lays it out (settings.ui.
// sidebarWidth, dragged), a.sidebarWidth before the sidebar has one.
func (a *App) sbLaidW() float32 {
	if a.sb.width > 0 {
		return a.sb.width
	}
	return a.sidebarWidth
}

// artManualMax is dockManualMaxWidth (the legacy artifact panel's width is
// artPanelW, 0 while it is closed).
func (a *App) artManualMax(winW float32) float32 {
	return a.artManualMaxWith(winW, a.artPanelW()+a.leadPanelW())
}

func (a *App) artManualMaxWith(winW, panel float32) float32 {
	reserve := float32(artCollapsedReserve)
	if a.sidebarShown {
		reserve = a.artSidebarOccupied()
	}
	max := winW - (reserve + artMinChatColumn) - panel
	floor := winW - panel
	if a.sidebarShown {
		floor -= a.artSidebarOccupied()
	}
	if floor < 0 {
		floor = 0
	}
	if floor > artMinWidth {
		floor = artMinWidth
	}
	if max < floor {
		return floor
	}
	return max
}

// artDockAnimating reports whether the dock's outer width is mid-slide.
func (a *App) artDockAnimating() bool { return a.artS().animating }

// artEffectiveWidth is resolveDockWidth outside focus mode.
func (a *App) artEffectiveWidth(winW float32) float32 {
	return a.artEffectiveWidthWith(winW, a.artPanelW()+a.leadPanelW())
}

func (a *App) artEffectiveWidthWith(winW, panels float32) float32 {
	if a.bpFocusActive() {
		return max(0, winW-a.artSidebarOccupied()-panels)
	}
	s := a.artS()
	w := s.width
	if m := a.artManualMaxWith(winW, panels); w > m {
		w = m
	}
	return w
}

// artSyncWidth takes settings.ui.artifactPanelWidth once settings arrive.
func (a *App) artSyncWidth() {
	s := a.artS()
	if s.widthFromSet || a.settingsTree == nil {
		return
	}
	s.widthFromSet = true
	if u, ok := a.settingsTree["ui"].(map[string]any); ok {
		if w, ok := u["artifactPanelWidth"].(float64); ok && w >= artMinWidth {
			s.width = float32(w)
		}
	}
}

// artSaveWidth persists the width (setWidth's settings write). Alma Chat's
// dock and Herdr Chat's are one dock with one width: both take it.
func (a *App) artSaveWidth(w float32) {
	s := a.artS()
	s.width = w
	artStatesMu.Lock()
	for _, o := range []*artState{artStates[a], artHdStates[a]} {
		if o != nil && o != s {
			o.width, o.widthFromSet = w, true
		}
	}
	artStatesMu.Unlock()
	if a.settingsTree != nil {
		if u, ok := a.settingsTree["ui"].(map[string]any); ok {
			u["artifactPanelWidth"] = float64(w)
		}
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"ui": map[string]any{"artifactPanelWidth": w}}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// artDock builds the dock, the Row's last child after the main pane.
func (a *App) artDock(c *ui.Context, p *theme.Palette) {
	s := a.artS()
	a.f6.inDock = false
	a.artSyncWidth()
	a.artThreadSwitch()
	a.artHealBinding()
	a.artPoll()
	a.artHdFrame()     // hd_art.go
	wasAgents := s.agentsVisible
	a.artAgentsFrame() // dock_agents.go
	if s.agentsVisible != wasAgents {
		c.Invalidate()
	}
	a.artBoardFrame()  // bd_dock.go
	a.lgDockFrame()    // lg_battle.go
	a.ux34DockFrame()  // ux34_side_chat.go
	a.artHdReap()      // hd_art.go
	a.c1ArtFrame(c)    // c1_art_session.go
	now := c.Now()
	if s.contentFlip {
		s.contentFlip = false
		d := artAnimDuration
		if s.open {
			d = artContentDelay
		}
		s.contentAt = now.Add(d)
	}
	if !s.contentAt.IsZero() {
		if now.Before(s.contentAt) {
			c.After(s.contentAt.Sub(now))
		} else {
			s.contentVisible = s.open
			s.contentAt = time.Time{}
		}
	}
	a.plpDockFrame(c, s) // plp_panel.go
	snap := s.hdSnap // another chat's dock (hd_dock_keep.go)
	if snap {
		s.hdSnap = false
		s.contentVisible, s.contentAt = s.open, time.Time{}
		c.Invalidate() // the title strip was drawn beside the dock before
	}
	open := s.open && a.artOwner() != ""
	winW, _ := c.Size()
	effW := a.artEffectiveWidth(winW)
	minW := float32(0)
	target := float32(0)
	if open {
		target = effW
		minW = effW
		if minW > artMinWidth {
			minW = artMinWidth
		}
	}
	box := ui.Column(c.Key("art-dock"))
	s.hovered = open && box.Hovered()
	var w float32
	switch {
	case s.resizing && s.snapping:
		w = box.AnimateWith(artWidthKey{}, target, 200*time.Millisecond, twEaseOut)
	case s.resizing || snap:
		w = box.Jump(artWidthKey{}, target)
	default:
		w = box.AnimateWith(artWidthKey{}, target, artAnimDuration, twEaseOut)
	}
	if w < minW {
		w = minW
	}
	wasAnimating := s.animating
	s.widthSettled = w > target-0.5 && w < target+0.5
	s.animating = !s.resizing && !s.widthSettled
	if wasAnimating && !s.animating {
		// artDock runs after main; request one settled frame so main panes
		// (like hdtScreen) read their final laid-out width.
		c.Invalidate()
	}
	op := float32(0)
	if open {
		op = 1
	}
	if snap {
		op = box.Jump(artOpacityKey{}, op)
	} else {
		op = box.AnimateWith(artOpacityKey{}, op, artAnimDuration, twEaseOut)
	}
	// The content is laid out at the width the dock settles at, not the
	// animated one, and the box clips it (the TSX's overflow-hidden): a
	// reflow of every tab's contents at each frame's width (the file tree,
	// the terminal grid) is what made the open and
	// close animation drop frames on a big thread. Dragging the edge jumps
	// the width (box.Jump), so there the two are the same.
	cw := artContentWidth(w, effW)
	s.renderedW = cw
	s.targetW = target
	if w < 0.5 && !open {
		s.curW = 0
		// Closed and settled: nothing to draw, but the terminal and its
		// sockets stay alive in their state.
		return
	}
	s.curW = w
	if qq2006On() {
		box.Width(w).FillHeight().Shrink(0).Clip().Background(ui.Transparent).BorderWidth(0)
	} else {
		box.Width(w).FillHeight().Shrink(0).Clip().Background(vbDockFill(p)).
			BorderWidth(0, 0, 0, 1).BorderColor(p.Border)
	}
	if op < 1 {
		box.Opacity(op)
	}
	box.Children(func() {
		if s.contentVisible {
			renderBody := func(innerW float32) {
				ui.Column(c.Key("art-dock-content")).Width(max(innerW, 0)).Grow(1).MinHeight(0).Shrink(0).Clip().Children(func() {
					a.artTabBar(c, p, s, winW, effW)
					wrapContent := func(fn func()) {
						if !qq2006On() {
							fn()
							return
						}
						qq2006BevelWell(
							ui.Column(c.Key("qq-art-well")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).
								Margin(4, 4, 4, 4).Clip(),
							qqC.white,
						).Children(fn)
					}
					wrapContent(func() {
						if s.tab == artTabBoard { // needs no workspace
							a.artBoardTab(c, p, s)
							return
						}
						if s.tab == artTabLegion { // needs no workspace
							a.lgDockTab(c, p)
							return
						}
						if s.tab == artTabSideChat { // needs no workspace (ux34_side_chat.go)
							a.ux34DockTab(c, p, s)
							return
						}
						if _, plug := plpTabPanel(s.tab); plug { // needs no workspace (plp_panel.go)
							a.plpDockTab(c, p, s)
							return
						}
						if !a.artReady() {
							if !s.hd && ((s.tab == artTabOutputs || s.tab == artTabAgents) && a.artChatThread(s) != "" ||
								s.tab == artTabFiles && (c1ArtIsAbs(s.files.pending) || c1ArtIsAbs(s.files.view.path)) ||
								s.tab == artTabPreview && s.wsID == "" && len(a.bpWorkspace("").tabs) > 0) {
								a.artContent(c, p, s)
								return
							}
							if s.hd && s.hdErr != "" && s.hdMach == nil && s.threadID == a.artOwner() &&
								s.tab == artTabFiles && (c1ArtIsAbs(s.files.pending) || c1ArtIsAbs(s.files.view.path)) {
								a.artContent(c, p, s)
								return
							}
							if a.artHdUnbound(c, p, s) { // hd_term.go
								return
							}
							if s.hd && s.hdMach != nil && s.hdMach.owner == a.artOwner() {
								a.hdMachFiles(c, p, s) // hd_machine_files.go
								return
							}
							if s.hd && s.hdErr != "" {
								a.artHdUnavailable(c, p, s.hdErr) // hd_art.go
								return
							}
							if a.artNoWorkspace(s) {
								a.artNoWorkspaceView(c, p)
								return
							}
							a.artPreparing(c, p)
							return
						}
						a.artContent(c, p, s)
					})
				})
			}
			if qq2006On() {
				filled := a.bpFocusActive()
				a.qq2006SideWindow(c, p, "qq-art-dock", qq2006ActiveDockTitle(s), filled,
					func() { a.artSetFill(!filled) },
					func() { a.artSetOpen(false) },
					func() { renderBody(cw - 10) },
				)
			} else {
				// Left 1 is the box's border.
				renderBody(cw - 1)
			}
		}
		a.artResizeHandle(c, p, s, winW, open)
	})
	a.f6.inDock = box.FocusWithin() // F6 (ux19_focus.go)
}

// artContentWidth is the width the dock's content is laid out at: the
// settled width, effW, while the box animates towards or away from it.
func artContentWidth(w, effW float32) float32 {
	if effW < 0.5 {
		return w
	}
	return effW
}

// artPreparing is the "Preparing workspace…" placeholder.
func (a *App) artPreparing(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(9.75).Children(func() {
		ic := ui.Icon(c.Key("art-prep-spin"), artILoader2).Size(16.25, 16.25).TextColor(p.MutedForeground)
		ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
		ui.Text(c, i18n.T("artifactsUi.preparingWorkspace", "Preparing workspace...")).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}

// artNoWorkspace reports whether the dock's bind finished and the chat has
// no workspace at all, as opposed to one still being fetched or prepared.
func (a *App) artNoWorkspace(s *artState) bool {
	return !s.hd && s.wsID == "" && s.threadID == a.artOwner()
}

// artNoWorkspaceView is the dock's empty state for a chat with no
// workspace: it says so and offers the composer's Select Directory flow
// (cmpWsPickDirectory) to bind one.
func (a *App) artNoWorkspaceView(c *ui.Context, p *theme.Palette) {
	w := a.cmpWs()
	ui.Column(c.Key("art-no-workspace")).Grow(1).FillWidth().Shrink(1).MinHeight(0).MinWidth(0).
		AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(6).Children(func() {
		ui.Icon(c, artIFolderTree).Size(24, 24).TextColor(p.MutedForeground.Alpha(0.8)).Margin(0, 0, 4, 0)
		ui.Text(c, i18n.T("artifactsUi.noWorkspaceTitle", "No workspace yet")).
			FontSize(14).LineHeight(1.35).FontWeight(600).TextColor(p.Foreground).TextAlign(ui.Center)
		ui.Text(c, i18n.T("artifactsUi.noWorkspaceDetail", "This chat isn't connected to a folder. Choose one to browse files, see changes, and use the terminal.")).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(260)
		if mgBtn(c.Key("art-no-workspace-pick"), p, btnOpt{V: btnOutlineSm, Icon: luFolder,
			Label: i18n.T("artifactsUi.noWorkspaceAction", "Choose Folder…"), Disabled: w.picking}).
			Margin(4, 0, 0, 0).Clicked() && !w.picking {
			a.cmpWsPickDirectory(a.artOwner())
		}
	})
}

// artContent is the active tab's body. The terminal and the browser slot
// stay built while hidden, as the TSX keeps them mounted.
func (a *App) artContent(c *ui.Context, p *theme.Palette, s *artState) {
	ui.Column(c).Grow(1).FillWidth().Shrink(1).MinHeight(0).MinWidth(0).Clip().Children(func() {
		switch s.tab {
		case artTabFiles:
			a.artFilesTab(c, p, s)
		case artTabDiff:
			a.artChangesTab(c, p, s)
		case artTabCommit:
			a.artCommitTabSafe(c, p, s)
		case artTabMentions:
			a.artMentionsTab(c, p, s)
		case artTabOutputs:
			a.artOutputsTab(c, p, s)
		case artTabAgents:
			a.artAgentsTab(c, p, s) // dock_agents.go
		}
		ui.Column(c.Key("art-term-host")).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Hidden(s.tab != artTabTerminal).Children(func() {
			a.artTerminalTab(c, p, s, s.tab == artTabTerminal)
		})
		ui.Column(c.Key("art-brw-host")).Grow(1).FillWidth().MinHeight(0).Hidden(s.tab != artTabPreview).Children(func() {
			a.artBrowserTab(c, p, s, s.tab == artTabPreview)
		})
	})
}

// sbDividerHint is origin's layout.dividerHint, the resize strips' title.
func sbDividerHint() string {
	return i18n.T("layout.dividerHint", "Double-click to restore the default width")
}

// artResizeHandle is the w-1 col-resize strip at the dock's left edge,
// with its GripVertical chip.
func (a *App) artResizeHandle(c *ui.Context, p *theme.Palette, s *artState, winW float32, open bool) {
	h := ui.Box(c.Key("art-resize")).Absolute().Left(0).Top(0).Bottom(0).Width(3.25).
		Cursor(ui.CursorResizeColumn)
	// Filled, the dock has no edge to drag: its width is the one it goes
	// back to on Restore.
	filled := a.bpFocusActive()
	if open && !s.resizing && !filled {
		szTitleTip(c, p, h, sbDividerHint())
	}
	if !open || filled {
		h.IgnoreInput(true)
	}
	switch {
	case s.resizing:
		h.Background(p.Primary.Alpha(0.3))
	case h.Hovered():
		h.Background(p.Primary.Alpha(0.2))
	}
	if h.DoubleClicked() && !filled {
		s.resizing, s.snapping = false, false
		a.artSaveWidth(artDefaultWidth)
	}
	if dx, _, ok := h.Dragged(); ok && open && !filled {
		if !s.resizing {
			s.resizing = true
			s.resizeStartW = a.artEffectiveWidth(winW)
			s.resizeStartX = 0
			s.resizeMax = a.artManualMax(winW)
		}
		s.resizeStartX += dx
		avail := s.resizeMax
		minW := float32(artMinWidth)
		if avail < minW {
			minW = avail
		}
		nw := s.resizeStartW - s.resizeStartX
		if nw > avail {
			nw = avail
		}
		if nw < minW {
			nw = minW
		}
		startedAtMax := s.resizeStartW >= avail-10
		s.snapping = !startedAtMax && nw >= 0.8*avail
		if s.snapping {
			nw = avail
		}
		s.width = nw
	}
	if _, _, ended := h.DragEnded(); ended && s.resizing {
		s.resizing, s.snapping = false, false
		a.artSaveWidth(s.width)
	}
	h.Children(func() {
		chip := ui.Box(c.Key("art-grip")).Absolute().Left(-6.5).TopPercent(50).Margin(-6.5, 0, 0, 0).
			Padding(1.625).Radius(radiusXs).Background(p.Muted)
		o := float32(0)
		if chip.Hovered() {
			o = 1
		}
		if o = fadeValue(chip, artGripKey{}, o, hoverDuration); o < 1 {
			chip.Opacity(o)
		}
		chip.Children(func() {
			ui.Icon(c, artIGripVertical).Size(9.75, 9.75).TextColor(p.MutedForeground)
		})
	})
}

// ---- tab bar ----

const (
	artTabGap     = 1.625 // gap-0.5
	artCompactTab = 26    // px-2 + size-4
	artBadgeDot   = 6.5   // the unseen-changes dot
)

// artTabWidths measures the labelled (full) and icon-only (compact) tab
// widths, cached by what changes them.
func (a *App) artTabWidths(c *ui.Context, s *artState) (full float32, compact []float32) {
	tabs := s.tabs()
	key := c.Locale() + "|" + itoa(len(tabs))
	for _, t := range tabs {
		key += "|" + t.id
		if t.key == "" {
			key += "=" + t.label
		}
		if artBadgeFresh(s, t.id, artTabCount(s, t.id)) {
			key += "|" + t.id
		}
	}
	if key == s.tabMeasureKey {
		return s.tabFullW, s.tabCompactW
	}
	s.tabMeasureKey = key
	s.tabCompactW = s.tabCompactW[:0]
	full = 0
	for i, t := range tabs {
		badge := float32(0)
		if artBadgeFresh(s, t.id, artTabCount(s, t.id)) {
			badge = 4.875 + artBadgeDot
		}
		lw, _ := c.MeasureText(0, ui.Span{Text: t.title(), Size: textXs, Weight: 500})
		full += 8.125 + 11.375 + 4.875 + lw + badge + 8.125
		if t.key == "" {
			full += plpTabXW
		}
		if i > 0 {
			full += artTabGap
		}
		s.tabCompactW = append(s.tabCompactW, artCompactTab+badge)
	}
	s.tabFullW = full
	return full, s.tabCompactW
}

// artTabCount is a tab's badge count: uncommitted files on Commit, AI file
// writes on Changes.
func artTabCount(s *artState, id string) int {
	if s.hd && s.threadID != s.lastCurrent {
		return 0 // the counts are the chat's the dock was last opened in
	}
	switch id {
	case artTabCommit:
		return s.uncommitted()
	case artTabDiff:
		return artDiffFileCount(s.fileWrites)
	}
	return 0
}

// artDiffFileCount is the Changes badge: files changed, as the tab's rows
// (one a file), not tool calls. Cached on the slice, which is replaced,
// never appended to in place, when a fetch lands.
var artDiffCountMemo struct {
	first  *byte
	n, out int
}

func artDiffFileCount(raw []json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var first *byte
	if len(raw[0]) > 0 {
		first = &raw[0][0]
	}
	m := &artDiffCountMemo
	if m.first == first && m.n == len(raw) && first != nil {
		return m.out
	}
	seen := map[string]bool{}
	for _, r := range raw {
		var ch struct {
			FilePath string `json:"filePath"`
		}
		if json.Unmarshal(r, &ch) != nil || ch.FilePath == "" {
			continue
		}
		seen[ch.FilePath] = true
	}
	m.first, m.n, m.out = first, len(raw), len(seen)
	return m.out
}

func (a *App) artTabBar(c *ui.Context, p *theme.Palette, s *artState, winW, effW float32) {
	padL := float32(12)
	if !a.sidebarShown && !qq2006On() {
		if v := 175 - (winW - effW); v > padL {
			padL = v
		}
	}
	// px-3, or windowChromeRightPadding where the window's own controls
	// sit over the dock's top-right corner (gwmine_controls.go).
	// Under QQ 2006, the outer window controls sit above in the 30px top
	// metallic strip and the dock's fill/close buttons sit in its own glossy
	// blue title bar.
	padR := float32(9.75)
	ctl := false // the window's controls end this row (gwmCtlDivider)
	if qq2006On() {
		padL, padR = 6, 6
	} else if v := a.gwmChromeRightPadding(p.Dark); v > 0 {
		padR, ctl = v, true
	}
	// The strip's room: the dock less the padding, the border, the
	// Outputs & Sources slot and the pin and close buttons.
	right := float32(22.75*2) + a.srcResourcesDockSlotW()
	if qq2006On() {
		right = a.srcResourcesDockSlotW()
	}
	if ctl {
		right += gwmCtlDividerW
	}
	if a.current != "" {
		right += 22.75
	}
	avail := effW - 1 - padL - padR - right
	full, cw := a.artTabWidths(c, s)
	if s.compact {
		s.compact = avail < full+24
	} else {
		s.compact = avail < full
	}
	tabs := s.tabs()
	visible, folded := tabs, []artTab(nil)
	if s.compact {
		fit := len(tabs)
		all := float32(0)
		for i, w := range cw {
			if i > 0 {
				all += artTabGap
			}
			all += w
		}
		if all > avail {
			budget := avail - artCompactTab - artTabGap
			used := float32(0)
			fit = 0
			for _, w := range cw {
				next := used + w
				if fit > 0 {
					next += artTabGap
				}
				if next > budget {
					break
				}
				used, fit = next, fit+1
			}
		}
		if fit < len(tabs) {
			visible = append(s.tabVisBuf[:0], tabs[:fit]...)
			folded = append(s.tabFoldBuf[:0], tabs[fit:]...)
			s.tabVisBuf, s.tabFoldBuf = visible, folded
			for i, t := range folded {
				if t.id == s.tab && len(visible) > 0 {
					visible[len(visible)-1], folded[i] = folded[i], visible[len(visible)-1]
					break
				}
			}
		}
	}
	if len(folded) == 0 {
		s.tabMenuOpen = false
	}
	// Its middle is the title strip's line (chromeMid), where the traffic
	// lights, the chat's title and Herdr's chat header are.
	bar := ui.Row(c.Key("art-tabbar")).FillWidth().Height(w3Num(2*chromeMid, 39)).Shrink(0).AlignItems(ui.Center).
		Padding(0, padR, 0, padL).BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
	if qq2006On() {
		bar.Height(28).AlignItems(ui.End).Padding(3, padR, 0, padL).
			LinearGradient(ui.LinearGradient{Angle: 180, From: w3Re(ui.Hex("#dcebfa")), To: w3Re(ui.Hex("#bad4f0"))}).
			BorderColor(w3Re(qqC.drawerBorder))
	}
	bar.Children(func() {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			strip := ui.Row(c.Key("art-tabstrip")).MaxWidthPercent(100).AlignItems(ui.Center).Gap(artTabGap).Clip()
			var on ui.Element
			strip.Children(func() {
				for _, t := range visible {
					if b := a.artTabButton(c, p, s, t); s.tab == t.id {
						on = b
					}
				}
				if len(folded) > 0 {
					if b := a.artMoreTabs(c, p, s, folded); on == (ui.Element{}) {
						on = b
					}
				}
			})
			a.artTabThumb(c, strip, p, s, on)
		})
		a.srcResourcesDockSlot(c, p) // src_resources.go: [data-dock-header-slot]
		if a.current != "" {
			pinned := artThreadPinned(a.current)
			g := ghostIcon{w: 22.75, h: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}
			icon, label := artIPin, i18n.T("artifactsUi.dockPin", "Keep open for this chat")
			if pinned {
				g.fg, g.hoverBg = p.Foreground, p.Muted
				icon, label = artIPinOff, i18n.T("artifactsUi.dockUnpin", "Stop keeping open for this chat")
			}
			b := g.build(c.Key("art-dock-pin"), p, icon, label)
			if pinned && !b.Hovered() {
				b.Background(rowHover(p))
			}
			if b.Clicked() {
				artSetThreadPinned(a.current, !pinned)
			}
		}
		// Fill and restore (bp_focus.go): the dock takes the content area;
		// filled, the same button gives the chat its room back.
		// Under QQ 2006, these live in the dock window's own glossy blue titlebar.
		if !qq2006On() {
			filled := a.bpFocusActive()
			// The toggle's tip stays away until the pointer leaves the button:
			// as the dock grows or shrinks the button slides out from under the
			// pointer and back, which brought the other state's tip back up
			// over it, and the first Esc only closed that tip.
			fill := ghostIcon{w: 22.75, h: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5), noTip: s.fillTipHold}
			ficon := bpIMaximize2
			if filled {
				ficon = bpIMinimize2
			}
			fb := fill.build(c.Key("art-dock-fill"), p, ficon, a.artFillLabel(filled))
			if s.fillTipHold && s.widthSettled && !fb.Hovered() {
				s.fillTipHold = false
			}
			if fb.Clicked() {
				a.artSetFill(!filled)
			}
			close := ghostIcon{w: 22.75, h: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}
			cicon := gwmPanelCloseIcon(ctl, artIX) // beside the window's ×: the panel's own glyph, then a divider
			if close.build(c.Key("art-dock-close"), p, cicon, i18n.T("common.close", "Close")).Clicked() {
				a.artSetOpen(false)
			}
			if ctl {
				gwmCtlDivider(c, p)
			}
		}
	})
}

// artTabBody is renderTabBody: icon, label (full mode) and count badge.
func (a *App) artTabBody(c *ui.Context, p *theme.Palette, s *artState, t artTab, compact bool, fg ui.Color) {
	isz := float32(11.375)
	if compact {
		isz = 13
	}
	ui.Icon(c, t.icon).Size(isz, isz).TextColor(fg)
	if !compact {
		ui.Text(c, t.title()).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).NoWrap()
	}
	// A dot, as on the rail: the "99+" / "242" pills never went away
	// (Discord: sukkk). It marks changes not yet looked at and clears once
	// the tab is opened; the count is in the tab's tooltip.
	if artBadgeFresh(s, t.id, artTabCount(s, t.id)) {
		bg := p.Primary
		if t.id == artTabDiff {
			bg = p.MutedForeground.Alpha(0.8)
		}
		ui.Box(c).Size(artBadgeDot, artBadgeDot).Radius(artBadgeDot / 2).Background(bg).Shrink(0).PassThrough()
	}
}

// artTabThumb draws the open tab's fill behind the strip's buttons, from
// their last layout: it slides from the tab left to the one opened, and
// follows the tabs at once when they only move (the dock resized, the
// labels folded to icons).
func (a *App) artTabThumb(c *ui.Context, strip ui.Element, p *theme.Palette, s *artState, on ui.Element) {
	if qq2006On() {
		return // QQ 2006 draws classic raised tabs directly in artTabButton
	}
	r, sr := on.LayoutBounds(), strip.LayoutBounds()
	if on == (ui.Element{}) || r.W <= 0 || sr.W <= 0 {
		if on != (ui.Element{}) {
			c.Invalidate() // laid out by the next frame
		}
		s.thumbFor = ""
		return
	}
	x, w := r.X-sr.X, r.W
	if s.thumbFor != s.tab {
		// The first placement is where the tab is; a later tab slides.
		s.thumbSliding = s.thumbFor != ""
		s.thumbFor = s.tab
	}
	if s.thumbSliding && !c.Preferences().ReduceMotion && !w3On() {
		x = strip.Spring(artThumbXKey{}, x, artTabSpring)
		w = strip.Spring(artThumbWKey{}, w, artTabSpring)
		s.thumbSliding = !strip.Settled(artThumbXKey{}) || !strip.Settled(artThumbWKey{})
	} else {
		strip.Jump(artThumbXKey{}, x)
		strip.Jump(artThumbWKey{}, w)
		s.thumbSliding = false
	}
	fill := artThumbFill(p)
	strip.Draw(func(pa *ui.Painter, b ui.Rect) {
		pa.Fill(ui.Rect{X: b.X + x, Y: r.Y - sr.Y + b.Y, W: w, H: r.H}, fill, radiusMd)
	})
}

// artThumbFill is the open tab's ground, and artTabHoverFill a closed
// tab's under the pointer: a step fainter, so the pressed tab does not take
// a ground of its own the moment it is clicked while the open one's slides
// over to it. p.Muted was the ground before, the dock's own tint at full
// strength: on the light look it was all but invisible, and the hover fill
// was the only one seen, at once.
func artThumbFill(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Foreground.Alpha(0.11)
	}
	return p.Foreground.Alpha(0.075)
}

func artTabHoverFill(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Foreground.Alpha(0.055)
	}
	return p.Foreground.Alpha(0.035)
}

type artThumbXKey struct{}
type artThumbWKey struct{}

// artThumbSlide is the test window's reference duration; artTabSpring settles
// well inside it across wide dock tab jumps while staying interruptible.
const artThumbSlide = 220 * time.Millisecond

var artTabSpring = hdsFramerSpring(280*time.Millisecond, 0)

// artTabButton is a tab; the open one's fill is the strip's (artTabThumb).
func (a *App) artTabButton(c *ui.Context, p *theme.Palette, s *artState, t artTab) ui.Element {
	active := s.tab == t.id
	px := float32(8.125)
	if s.compact {
		px = 6.5
	}
	b := ui.ButtonBase(c.Key("art-tab-"+t.id)).Height(22.75).Padding(0, px).Gap(4.875).Radius(radiusMd).
		AlignItems(ui.Center).Shrink(0).Label(t.title())
	tip := t.title()
	if n := artTabCount(s, t.id); n > 0 {
		tip += " (" + itoa(n) + ")"
	}
	if k := a.kbTipKeys(artTabBinding[t.id]); k != "" {
		b.Tooltip(tip + "  " + k) // as the rail's tips name the tab's keys
	} else if tip != t.title() || s.compact {
		b.Tooltip(tip)
	}
	fg := p.MutedForeground
	if qq2006On() {
		top, bot, edge := w3Re(qqC.drawerTop), w3Re(qqC.drawerBot), w3Re(qqC.drawerBorder)
		fg = w3Re(qqC.text)
		if active {
			top, bot, edge, fg = qqC.white, w3Re(qqC.listBg), w3Re(qqC.frameOuter), w3Re(qqC.frameOuter)
		} else if b.Hovered() {
			top, bot = qqC.drawerHoverTop, qqC.drawerHoverBot
		}
		b.Height(23).ForceRadius(3, 3, 0, 0).BorderWidth(1, 1, 0, 1).BorderColor(edge).
			LinearGradient(ui.LinearGradient{Angle: 180, From: top, To: bot})
	} else {
		switch {
		case active:
			fg = p.Foreground
		case b.Hovered():
			fg = p.Foreground
			b.Background(artTabHoverFill(p))
		}
	}
	if active && a.f6.tabReq { // F6 (ux19_focus.go)
		a.f6.tabReq = false
		b.FocusFromKeyboard()
	}
	mgPress(b, .97, b.Pressed() && !active)
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	shut := false
	id, plug := plpTabPanel(t.id)
	b.Children(func() {
		a.artTabBody(c, p, s, t, s.compact, fg)
		if plug && !s.compact {
			shut = plpTabX(c, p, active || b.Hovered())
		}
	})
	if plug {
		a.plpTabMenu(b, t.id)
		if shut || b.MiddleClicked() {
			a.plpCloseTab(id)
			return b
		}
	}
	if b.Clicked() {
		a.artSetTab(t.id)
		a.artUnfoldOnFiles(s, t.id)
	}
	return b
}

// artMoreTabs is the "…" button and the popover of the folded tabs.
// It returns the button when the open tab is one of the folded ones.
func (a *App) artMoreTabs(c *ui.Context, p *theme.Palette, s *artState, folded []artTab) (on ui.Element) {
	foldedActive := false
	for _, t := range folded {
		if t.id == s.tab {
			foldedActive = true
		}
	}
	b := ui.ButtonBase(c.Key("art-tab-more")).Height(22.75).Padding(0, 6.5).Radius(radiusMd).
		AlignItems(ui.Center).Shrink(0).Label(i18n.T("artifactsUi.moreTabs", "More tabs"))
	fg := p.MutedForeground
	switch {
	case foldedActive:
		fg = p.Foreground
		on = b
	case b.Hovered():
		fg = p.Foreground
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, artIEllipsis).Size(13, 13).TextColor(fg) })
	if b.Clicked() {
		s.tabMenuOpen = !s.tabMenuOpen
	}
	open := s.tabMenuOpen
	shown := s.tabMenuPres.shown(open)
	if !shown {
		return
	}
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		// align="end" sideOffset=6, Radix's popover animation.
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0)
		s.tabMenuPres.radix(panel, open, 0, -slide, 1, 0)
		popShadow(panel.MinWidth(117).Padding(3.25).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			for _, t := range folded {
				active := s.tab == t.id
				row := ui.ButtonBase(c.Key("art-fold-"+t.id)).FillWidth().Padding(4.875, 6.5).Gap(6.5).
					Radius(radiusMd).AlignItems(ui.Center).Label(t.title())
				rfg := p.MutedForeground
				switch {
				case active:
					rfg = p.Foreground
					row.Background(p.Muted)
				case row.Hovered():
					rfg = p.Foreground
					row.Background(rowHover(p))
				}
				row.Transition(colorFade(hoverDuration))
				rfg = fadeColor(row, fgKey{}, rfg, hoverDuration)
				row.Children(func() { a.artTabBody(c, p, s, t, false, rfg) })
				if row.Clicked() && open {
					a.artSetTab(t.id)
					a.artUnfoldOnFiles(s, t.id)
					s.tabMenuOpen = false
				}
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.tabMenuOpen = false
		}
	})
	return
}

// artOpenChatFile is a chat's file link: an HTML page of the workspace
// opens in the built-in browser, as its preview (Discord, Lifesign), and
// any other file on Files, as artOpenFile.
func (a *App) artOpenChatFile(path string) {
	rel := a.c1ArtFilePath(strings.TrimPrefix(path, "./"))
	if artIsHTML(rel) && c1ArtIsAbs(rel) && a.artOpenAbsHTML(rel) {
		return
	}
	if s := a.artS(); artIsHTML(rel) && !c1ArtIsAbs(rel) && s.wsID != "" && s.cl(a) != nil {
		a.artOpen(artTabPreview)
		a.artBrowserOpenHTML(s, rel)
		return
	}
	a.artOpenFile(path)
}

// artOpenAbsHTML opens an HTML page outside the workspace in the dock's
// browser, served from its own folder by the panel's loopback server
// (apServer.absPageURL); false when that cannot be done, and the file
// shows as source instead.
func (a *App) artOpenAbsHTML(abs string) bool {
	s := a.artS()
	cl := s.client
	if s.hd && cl == nil {
		if sel := a.hdcSelection(); sel != nil && sel.Remote {
			var err error
			cl, err = a.artHdClient(s, sel)
			if err != nil || cl == nil {
				return false
			}
		}
	}
	return a.artOpenAbsHTMLOn(cl, abs)
}

func (a *App) artOpenAbsHTMLOn(cl *api.Client, abs string) bool {
	if (a.client == nil && cl == nil) || a.win == nil {
		return false
	}
	srv := a.apServe()
	if srv == nil {
		return false
	}
	a.brOpenInDock(srv.absPageURLOn(cl, abs)) // a remote herdr pane's file is on its computer
	return true
}

// artOpenFile opens the dock on Files with path selected (the palette's
// and the chat's file links). Set pending before artOpen so any workspace
// bind triggered by opening the dock sees pending (keeping artTabFiles and
// preserving it across files.bind).
func (a *App) artOpenFile(path string) {
	s := a.artS()
	p := strings.TrimPrefix(path, "./")
	if s.threadID == a.artOwner() {
		p = a.c1ArtFilePath(p)
	}
	s.files.extClient = nil
	s.files.pending = p
	a.artOpen(artTabFiles)
}
