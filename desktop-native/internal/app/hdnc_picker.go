package app

// ⌘N on the herdr side starts a new chat, not an Alma one: a floating
// panel over the window picks the agent — the ones installed on the
// computer in view, then Terminal — in the workspace in view, ←/→ for
// another. ↑↓ and ↵, 1–9, or a click start it; the last pick is the next
// one's default. On Remote Desktop ⌘N opens the new-workspace dialog, as
// the sidebar's pen does there.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdncState is the picker's state, kept in hdsState.
type hdncState struct {
	open bool
	was  bool
	ws   string // the workspace the chat starts in
	sel  int    // the highlighted row
	// asked is the workspace whose agents were last asked for: one inside
	// WSL lists the distro's (Discord: jym).
	asked string
	// group is the sidebar group the chat goes in (New chat in group).
	group *herdr.ThreadGroup
	// The pointer selects a row only once it moves: a still pointer under
	// the panel as it opens is not a choice.
	ptrX, ptrY float32
	ptrKnown   bool
}

const (
	hdncWidth    = 400
	hdncRowH     = 34
	hdncInDur    = 140 * time.Millisecond // seen many times a day: short
	hdncOutDur   = 100 * time.Millisecond
	hdncPrefKind = "alma.herdr.newChatAgent"
	hdncTerminal = "terminal" // the pref's name for Terminal's empty kind
)

type hdncFadeKey struct{}

// hdncEase is the strong ease-out entrances and user-started motion take.
var hdncEase = ui.CubicBezier(.23, 1, .32, 1)

// hdncNewChat handles ⌘N; false when the window is on Alma's side.
func (a *App) hdncNewChat() bool {
	r := a.rcRoot()
	if r.hds.reg == nil || !r.hdsOn() {
		return false
	}
	s := &r.hds
	if s.nc.open {
		s.nc.open = false
		return true
	}
	sel := r.hdsSelected()
	if sel.Store == nil || sel.Host == nil || !sel.State.HerdrOnline {
		return true // nothing to start on: the side says why
	}
	if _, _, screen := hdsRouteOf(r.cvRoute()); screen || len(sel.State.Snapshot.Workspaces) == 0 {
		r.hdsOpenNewWorkspace(sel)
		return true
	}
	s.newTabMenu, s.moreMenu, s.hostMenu = false, false, false
	r.hdncNewChatIn(sel, r.hdncWorkspace(sel), nil)
	return true
}

// hdncNewChatIn starts a chat in ws, and in group unless it is nil: with
// the default agent when one is set and installed there, else the picker
// asks. Whatever starts a chat without listing the agents itself goes
// through here, so "Ask every time" means every time (Discord: Felix).
func (a *App) hdncNewChatIn(sel hdsSel, ws herdr.Workspace, group *herdr.ThreadGroup) {
	s := &a.hds
	if kind, ok := a.hdsDefaultAgent(); ok && ws.ID != "" && hdsAgentUsable(sel.State.Installed, kind) {
		a.hdsNewTabWithGroup(sel, ws, kind, group)
		return
	}
	s.newTabMenu = false
	s.nc = hdncState{open: true, ws: ws.ID, group: group}
	rows := hdncRows(sel.State.Installed)
	var last string
	artPrefGet(hdncPrefKind, &last)
	for i, k := range rows {
		if last != "" && (string(k.Kind) == last || k.Kind == "" && last == hdncTerminal) {
			s.nc.sel = i
		}
	}
}

// hdncWorkspace is the workspace in view: the sidebar's project, else the
// open pane's, else the first.
func (a *App) hdncWorkspace(sel hdsSel) herdr.Workspace {
	snap := sel.State.Snapshot
	if w := a.hdsProjectOf(sel); w != nil {
		return *w
	}
	if pane := snap.FindPane(hdsActivePane(sel, a.cvRoute())); pane != nil {
		if w := snap.FindWorkspace(pane.WorkspaceID); w != nil {
			return *w
		}
	}
	if spaces := a.hdsSortedSpaces(sel); len(spaces) > 0 {
		return spaces[0]
	}
	return herdr.Workspace{}
}

// hdncRows is the installed agents, then Terminal.
func hdncRows(installed []herdr.AgentKind) []herdr.AgentKindInfo {
	kinds := herdr.InstalledKinds(installed)
	rows := make([]herdr.AgentKindInfo, 0, len(kinds)+1)
	rows = append(rows, kinds...)
	return append(rows, herdr.AgentKindInfo{Kind: "", Title: i18n.T("herdr.newTab.terminal", "Terminal")})
}

// hdncStep moves to the next (or previous) workspace, wrapping.
func (s *hdncState) step(wss []herdr.Workspace, dir int) {
	if len(wss) < 2 {
		return
	}
	i := 0
	for j := range wss {
		if wss[j].ID == s.ws {
			i = j
		}
	}
	n := len(wss)
	s.ws = wss[((i+dir)%n+n)%n].ID
}

// hdncStart starts kind in the picked workspace and closes the picker.
func (a *App) hdncStart(sel hdsSel, kind herdr.AgentKind) {
	s := &a.hds
	s.nc.open = false
	snap := sel.State.Snapshot
	ws := snap.FindWorkspace(s.nc.ws)
	if ws == nil {
		if len(snap.Workspaces) == 0 {
			return
		}
		ws = &snap.Workspaces[0]
	}
	name := string(kind)
	if kind == "" {
		name = hdncTerminal
	}
	artPrefSet(hdncPrefKind, name)
	a.hdsNewTabWithGroup(sel, *ws, kind, s.nc.group)
}

// hdncPicker draws the picker while it is open, and while it leaves.
func (a *App) hdncPicker(c *ui.Context, p *theme.Palette) {
	if a.rc.parent != nil {
		return // the herdr side is the root window's
	}
	s := &a.hds
	open := s.nc.open
	if open {
		if sel := a.hdsSelected(); sel.Store == nil || !sel.State.HerdrOnline || !a.hdsOn() {
			s.nc.open, open = false, false
		}
	}
	entering := open && !s.nc.was
	if !open && !s.nc.was {
		return
	}
	sel := a.hdsSelected()
	snap := sel.State.Snapshot
	rows := hdncRows(sel.State.Installed)
	s.nc.sel = min(max(s.nc.sel, 0), len(rows)-1)
	spaces := a.hdsSortedSpaces(sel)
	ws := snap.FindWorkspace(s.nc.ws)
	if ws == nil && len(spaces) > 0 {
		ws = &spaces[0]
		s.nc.ws = ws.ID
	}
	if open && s.nc.asked != s.nc.ws {
		s.nc.asked = s.nc.ws
		sel.Store.RefreshAgentsIn(s.nc.ws)
	}

	ww, wh := c.Size()
	pw := min(float32(hdncWidth), ww-26)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("hdnc")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		if entering {
			root.Jump(hdncFadeKey{}, 0)
		}
		d, target := hdncInDur, float32(1)
		if !open {
			d, target = hdncOutDur, 0
		}
		v := root.AnimateWith(hdncFadeKey{}, target, d, hdncEase)
		s.nc.was = open || !root.Settled(hdncFadeKey{})
		if v < 1 {
			root.Opacity(v)
		}
		if open {
			a.hdncKeys(root, sel, rows, spaces)
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, 0.2))
			if open && back.Clicked() {
				s.nc.open = false
			}
			panel := ui.Column(c).Absolute().Left((ww-pw)/2).Top(wh*0.2).Width(pw).Radius(palRadius).Clip().
				Border(1, ui.RGBA(255, 255, 255, 0.2)).Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25)).TransformOrigin(0.5, 0.5)
			if v < 1 {
				sc := .97 + .03*v
				panel.Scale(sc, sc)
			}
			moved := false
			if x, y, over := panel.PointerPosition(); over && v >= 1 {
				moved = s.nc.ptrKnown && (x != s.nc.ptrX || y != s.nc.ptrY)
				s.nc.ptrX, s.nc.ptrY, s.nc.ptrKnown = x, y, true
			} else {
				s.nc.ptrKnown = false
			}
			tint := ui.RGBA(255, 255, 255, 0.7)
			if p.Dark {
				tint = ui.Hex("#171717").Alpha(0.7)
			}
			frost(panel, v >= 1, 24, tint)
			if open {
				// The panel holds the keys, not a row: a focused button
				// would take ↵ before the picker sees it.
				panel.Focus().FocusRing(false)
				// Tab turns the workspace's worktree on or off: the panel
				// takes it before it moves the focus.
				if panel.Shortcut(0, ui.KeyTab) && ws != nil && ws.GitRepo {
					a.hdsSetWorktree(sel.Store, ws.ID, !ws.Worktree.On)
				}
			}
			panel.Children(func() {
				ui.Column(c).Width(pw - 2).Radius(radiusMd).Background(p.Popover).Clip().TextColor(p.PopoverForeground).Children(func() {
					a.hdncHeader(c, p, sel, ws, spaces, open)
					ui.Box(c).Height(1).Shrink(0).Background(p.Border)
					ui.Column(c.Key("rows")).Padding(4.875).Children(func() {
						for i, k := range rows {
							if k.Kind == "" && i > 0 {
								ui.Box(c).Height(1).Shrink(0).Margin(3.25, 4.875).Background(p.Border.Alpha(0.6))
							}
							if a.hdncRow(c, p, i, k, moved) && open {
								a.hdncStart(sel, k.Kind)
							}
						}
					})
					a.hdncFooter(c, p, len(spaces) > 1)
				})
			})
		})
	})
}

// hdncKeys reads the picker's keys: ↑↓ (and ⌃P/⌃N, ⌃K/⌃J), ↵, 1–9, ←→
// for the workspace, Esc, and ⌘N again to close.
func (a *App) hdncKeys(root ui.Element, sel hdsSel, rows []herdr.AgentKindInfo, wss []herdr.Workspace) {
	s := &a.hds
	move := func(d int) {
		n := len(rows)
		s.nc.sel = ((s.nc.sel+d)%n + n) % n
	}
	switch {
	case root.OverlayShortcut(0, ui.KeyEscape):
		s.nc.open = false
		return
	case root.OverlayShortcut(0, ui.KeyDown), root.OverlayShortcut(ui.Ctrl, ui.KeyN), root.OverlayShortcut(ui.Ctrl, ui.KeyJ):
		move(1)
	case root.OverlayShortcut(0, ui.KeyUp), root.OverlayShortcut(ui.Ctrl, ui.KeyP), root.OverlayShortcut(ui.Ctrl, ui.KeyK):
		move(-1)
	case root.OverlayShortcut(0, ui.KeyHome):
		s.nc.sel = 0
	case root.OverlayShortcut(0, ui.KeyEnd):
		s.nc.sel = len(rows) - 1
	case root.OverlayShortcut(0, ui.KeyRight):
		s.nc.step(wss, 1)
	case root.OverlayShortcut(0, ui.KeyLeft):
		s.nc.step(wss, -1)
	case root.OverlayShortcut(0, ui.KeyEnter):
		a.hdncStart(sel, rows[s.nc.sel].Kind)
		return
	}
	for i, k := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9} {
		if i < len(rows) && root.OverlayShortcut(0, k) {
			a.hdncStart(sel, rows[i].Kind)
			return
		}
	}
	if v, ok := a.palBinding("newChatThread"); ok {
		if mods, key, ok := kbSParse(v); ok && root.OverlayShortcut(mods, key) {
			s.nc.open = false
		}
	}
}

// hdncHeader is the title and, on the right, the workspace's worktree
// switch when its folder is a git repository (Tab, hds_worktree.go) and
// the workspace the chat
// starts in; with more than one, the chevrons (and ←→) go round them.
func (a *App) hdncHeader(c *ui.Context, p *theme.Palette, sel hdsSel, ws *herdr.Workspace, wss []herdr.Workspace, open bool) {
	s := &a.hds
	ui.Row(c.Key("head")).Height(42).Padding(0, 8.125, 0, 13).Gap(6.5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("herdr.newTab.title", "New chat")).Shrink(0).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).NoWrap()
		if g := s.nc.group; g != nil {
			ui.Text(c, g.Name).Shrink(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		}
		ui.Box(c).Grow(1)
		if ws == nil {
			return
		}
		if ws.GitRepo {
			on := ws.Worktree.On
			label := i18n.T("herdr.worktree.toggle", "Worktree")
			b := ui.Row(c.Key("worktree")).Height(22).Shrink(0).Padding(0, 5).Margin(0, 4, 0, 0).Radius(radiusSm).Gap(5).AlignItems(ui.Center).Label(label)
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				ui.Icon(c, hdciGitBranch).Size(12, 12).Shrink(0).TextColor(fg)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
				hdsSmallSwitch(c, p, on)
			})
			if b.Clicked() && open {
				a.hdsSetWorktree(sel.Store, ws.ID, !on)
			}
		}
		many := len(wss) > 1
		chev := func(key string, icon *ui.SVG, dir int) {
			b := ui.Row(c.Key(key)).Size(22, 22).Shrink(0).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("herdr.newTab.hintWorkspace", "workspace"))
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
			if b.Clicked() && open {
				s.nc.step(wss, dir)
			}
		}
		if many {
			chev("ws-prev", hdcaChevronLeft, -1)
		}
		ui.Row(c.Key("ws")).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, hdciFolder).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
			ui.Text(c, hdsWsTitle(sel.State.Snapshot, sel.Host, ws)).Shrink(1).MinWidth(0).MaxWidth(200).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		})
		if many {
			chev("ws-next", hdciChevronRight, 1)
		}
	})
}

// The rows and chevrons are rows that click, not buttons: nothing in the
// panel takes the focus from it (hdncPicker).

// hdncRow is one agent: its mark, its name and, for the first nine, the
// digit that starts it.
func (a *App) hdncRow(c *ui.Context, p *theme.Palette, i int, k herdr.AgentKindInfo, moved bool) bool {
	s := &a.hds
	row := ui.Row(c.Key("agent-"+string(k.Kind))).FillWidth().Height(hdncRowH).Radius(radiusMd).Padding(0, 9.75).Gap(9.75).
		AlignItems(ui.Center).Label(k.Title)
	if row.Hovered() && moved {
		s.nc.sel = i
	}
	on := s.nc.sel == i
	if on {
		row.Background(p.Muted)
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		if k.Kind == "" {
			ui.Box(c).Size(16, 16).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, hdciSquareTerminal).Size(15, 15).TextColor(p.Foreground.Alpha(0.7))
			})
		} else {
			hdsAgentMarkSized(c, p, string(k.Kind), 16, false)
		}
		ui.Text(c, k.Title).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
			MaxLines(1).Ellipsis("…")
		if i < 9 {
			fg := p.MutedForeground.Alpha(0.55)
			if on {
				fg = p.MutedForeground
			}
			ui.Text(c, itoa(i+1)).Shrink(0).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(fg)
		}
	})
	return row.Clicked()
}

// hdncFooter is the hint strip, as the command palette's.
func (a *App) hdncFooter(c *ui.Context, p *theme.Palette, many bool) {
	tx := palT()
	edge := ui.RGBA(0, 0, 0, 0.05)
	if p.Dark {
		edge = ui.RGBA(255, 255, 255, 0.1)
	}
	fg := p.MutedForeground.Alpha(0.7)
	hint := func(key string, kw float32, text string) {
		ui.Row(c).Height(15.4).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Width(kw).Height(palKbdH).Margin(-0.65, 0, 0, 0).Radius(radiusXs).Border(1, p.Border.Alpha(0.5)).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Text(c, key).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(fg)
			})
			ui.Text(c, " "+text).FontSize(11).LineHeight(1.4).TextColor(fg)
		})
	}
	ui.Row(c.Key("foot")).Padding(palFooterPadY, palFooterPadX).Gap(9.75).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(edge).Children(func() {
		hint("↑↓", 32.5, tx.hintNavigate)
		if many {
			hint("←→", 32.5, i18n.T("herdr.newTab.hintWorkspace", "workspace"))
		}
		hint("↵", 20.5, i18n.T("herdr.newTab.hintStart", "start"))
		hint("esc", 26.5, tx.hintClose)
	})
}
