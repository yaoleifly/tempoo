package app

// Herdr chats split by dragging, as Alma's threads do (chatview_split.go
// cvSplitDropTarget, w8_dnd.go): a sidebar row dragged out over a chat
// lights the half it would open in, and letting go there opens it beside
// that chat. A row that reorders its space lifts and moves among its
// neighbours while the pointer stays over the sidebar, and turns into the
// dragged chip once the pointer leaves it. Under a row in a group, the
// partner line names the chats beside it, and hovering it offers Ungroup.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsSplitDrag is a sidebar row pressed, and where its drag would open it.
type hdsSplitDrag struct {
	id           string // hdcSplitID of the row's pane
	title, agent string
	dx, dy       float32 // how far the pointer moved since the press
	moved        bool    // past the few DIPs that start a drag
	lift         bool    // the row reorders its space while over it
	out          bool    // the pointer left the row's column
	leaf, zone   string  // the chat under the pointer and the side lit
	pal          *theme.Palette

	// frame is the last one that built the row still pressed. The list may
	// go on without it: its agent ends, moves to another section, the
	// computer reconnects.
	frame uint64
}

// free is whether the drag carries the chat now (the chip shows and the
// chats take it), rather than reordering the sidebar.
func (d *hdsSplitDrag) free() bool {
	return d != nil && d.moved && (d.out || !d.lift)
}

// hdsSplitDragging is whether a row is being dragged out as a chat.
func (a *App) hdsSplitDragging() bool { return a.hds.split.free() }

// hdsSplitDragRow follows a press on a sidebar row (b) for a split, and on
// release opens the chat on the side lit.
func (a *App) hdsSplitDragRow(c *ui.Context, b ui.Element, p *theme.Palette, hostID string, cv herdr.Conversation, agent string) {
	s := &a.hds
	if hostID == "" || cv.Pane.ID == "" {
		return
	}
	id := hdcSplitID(hostID, cv.Pane.ID)
	d := s.split
	dx, dy, pressed := b.Dragged()
	if !pressed {
		// Another row of the same chat, or this one built elsewhere, while
		// the button is down: hdsSplitGhost ends the drag.
		if d != nil && d.id == id && !c.PointerHeld() {
			a.hdsSplitEnd()
		}
		return
	}
	if d == nil || d.id != id {
		d = &hdsSplitDrag{id: id, title: cv.Title, agent: agent}
		s.split = d
	}
	d.pal, d.lift, d.frame = p, s.liftRows, c.Frame()
	d.dx += dx
	d.dy += dy
	if !d.moved && d.dx*d.dx+d.dy*d.dy >= 16 {
		d.moved = true
	}
	x, _, _ := b.PointerPosition()
	d.out = d.moved && (x < -8 || x > b.Bounds().W+8)
}

// hdsSplitEnd ends the drag as the button is let go: over a chat's lit side,
// it opens there.
func (a *App) hdsSplitEnd() {
	s := &a.hds
	d := s.split
	s.split = nil
	if d.moved {
		s.dragged = time.Now()
	}
	if d.free() && d.leaf != "" && d.zone != "" {
		a.hdcSplitDrop(d.leaf, d.id, d.zone)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// hdcSplitDrop opens id on side of anchor, a chat on screen.
func (a *App) hdcSplitDrop(anchor, id, side string) {
	if anchor == "" || id == "" || anchor == id || !cvSplitSideOK(side) {
		return
	}
	a.hdcSplitSet(cvSplitInsert(a.hdcSplit().trees, anchor, id, side))
}

// hdcSplitDropZone is cvSplitDropTarget over a chat on screen (leaf, in
// the group of cur, the routed chat): built last in el, it lights the half
// the dragged row would open in, or only the frame over the middle.
func (a *App) hdcSplitDropZone(c *ui.Context, p *theme.Palette, el ui.Element, leaf, cur string) {
	d := a.hds.split
	if !d.free() {
		return
	}
	x, y, _ := el.PointerPosition()
	r := el.Bounds()
	if x < 0 || y < 0 || x > r.W || y > r.H {
		if d.leaf == leaf {
			d.leaf, d.zone = "", ""
		}
		return
	}
	var allowed [4]bool
	trees := a.hdcSplit().trees
	if d.id != leaf {
		for i, side := range [4]string{"left", "right", "top", "bottom"} {
			allowed[i] = cvSplitRoom(trees, cur, leaf, side, d.id)
		}
	}
	zone := cvSplitZoneAt(x, y, r.W, r.H, allowed)
	d.leaf, d.zone = leaf, zone

	var l, t, rr, bb float32 // insets, as fractions of the pane
	switch zone {
	case "left":
		rr = 0.5
	case "right":
		l = 0.5
	case "bottom":
		t = 0.5
	case "top":
		bb = 0.5
	}
	o := ui.Box(c.Key("hdc-split-drop")).Absolute().PassThrough().Radius(radiusMd).Border(1, p.Primary)
	d150 := hoverDuration
	l = fadeValue(o, cvSplitInsetKey{0}, l, d150)
	t = fadeValue(o, cvSplitInsetKey{1}, t, d150)
	rr = fadeValue(o, cvSplitInsetKey{2}, rr, d150)
	bb = fadeValue(o, cvSplitInsetKey{3}, bb, d150)
	o.LeftPercent(l * 100).TopPercent(t * 100).RightPercent(rr * 100).BottomPercent(bb * 100)
	bg := ui.Transparent
	if zone != "" {
		bg = p.Primary.Alpha(0.08)
	}
	o.Background(bg).Transition(colorFade(d150))
}

// hdsSplitGhost is the dragged chat's chip under the pointer, as a
// project's "+" drags one (w8PlusChip): its agent and title, held at
// (12, h/2). The root's last overlay, it also ends a drag whose row the
// frame did not build: only the row used to, and the chip then stuck to the
// pointer for good (postmortem/528).
func (a *App) hdsSplitGhost(c *ui.Context) {
	s := &a.hds
	if s.drag != nil && !c.PointerHeld() {
		s.drag = nil // a row that moved among its neighbours, gone too
	}
	d := s.split
	if d != nil && d.frame != c.Frame() {
		if !c.PointerHeld() {
			a.hdsSplitEnd()
			return
		}
		d.lift = false // no row left to move in the list
	}
	if !d.free() || d.pal == nil {
		return
	}
	p := d.pal
	layer := ui.Box(c.Key("hds-split-ghost")).Absolute().PassThrough().Left(0).Top(0).Right(0).Bottom(0)
	px, py, _ := layer.PointerPosition()
	const h = 26.5
	layer.Children(func() {
		chip := ui.Row(c.Key("chip")).Absolute().PassThrough().Left(px-12).Top(py-h/2).
			Height(h).MaxWidth(220).Gap(6.5).AlignItems(ui.Center).Radius(8.125).Border(1, p.Border.Alpha(0.6)).
			Background(p.Background).Padding(3.25, 8.125, 3.25, 6.5).
			Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
		chip.Children(func() {
			hdsAgentMark(c, p, d.agent, true, false)
			ui.Text(c, d.title).Shrink(1).MaxLines(1).Ellipsis("…").FontSize(12).LineHeight(1.5).FontWeight(500).
				TextColor(p.Foreground.Alpha(0.85))
		})
	})
}

// hdsSplitPartners is a row's partner line text: the other chats in its
// group, in their order, joined by " · ", and whether it sits on top of
// its neighbours (Rows2) rather than beside them (Columns2). ok is false
// for a chat in no group.
func (a *App) hdsSplitPartners(id string) (title string, column, ok bool) {
	tree := cvSplitTreeOf(a.hdcSplit().trees, id)
	if tree == nil {
		return "", false, false
	}
	var names []string
	for _, leaf := range cvSplitLeaves(cvSplitNode{br: tree}, nil) {
		if leaf == id {
			continue
		}
		if name := a.hdsSplitTitle(leaf); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", false, false
	}
	br, _ := cvSplitContainerOf(tree, id)
	return strings.Join(names, " · "), br != nil && br.axis == "column", true
}

// hdsSplitTitle is a group member's conversation title, from its host's
// snapshot.
func (a *App) hdsSplitTitle(id string) string {
	hostID, paneID := hdcSplitParts(id)
	if hdcSplitTestSel != nil {
		if sel := hdcSplitTestSel(a, hostID, paneID); sel != nil {
			return sel.Pane.ConversationTitle()
		}
		return ""
	}
	if a.hds.reg == nil {
		return ""
	}
	st, _ := a.hdsWatch(hostID)
	snap := st.State().Snapshot
	raw := snap.FindPane(paneID)
	if raw == nil {
		raw = a.hdsFresh(hostID, paneID)
	}
	if raw == nil {
		return ""
	}
	return herdr.ChatPaneOf(snap, *raw).ConversationTitle()
}

// hdsSplitPartnerLine is cvSplitPartnerLine under a herdr row.
func hdsSplitPartnerLine(c *ui.Context, p *theme.Palette, title string, column bool, dimOp float32) {
	icon := cvsiColumns2
	if column {
		icon = cvsiRows2
	}
	fg := p.MutedForeground.Alpha(0.6 * dimOp)
	ui.Row(c).Margin(0.8125, 0, 0, 0).Gap(3.25).AlignItems(ui.Center).MinWidth(0).
		Tooltip(i18n.T("chat.splitPane.pairedWith", "Opens in a split with “{{title}}”", "title", title)).Children(func() {
		ui.Icon(c, icon).Size(10, 10).Shrink(0).TextColor(fg)
		ui.Text(c, title).FontSize(10).LineHeight(1.4286).TextColor(fg).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
	})
}

// hdsSplitUngroup is cvSplitUngroupButton on a herdr row in a group: the
// Ungroup icon at the row's end while it is hovered. It reports a click.
func (a *App) hdsSplitUngroup(c *ui.Context, p *theme.Palette, id string, hovered bool) bool {
	tree := cvSplitTreeOf(a.hdcSplit().trees, id)
	if tree == nil {
		return false
	}
	label := i18n.T("chat.splitPane.ungroup", "Ungroup split")
	if cvSplitCount(cvSplitNode{br: tree}) > 2 {
		label = i18n.T("chat.splitPane.leaveGroup", "Leave split group")
	}
	const iconSize = 13
	g := ghostIcon{w: iconSize + 6.5, h: iconSize + 6.5, radius: radiusMd, icon: iconSize, fg: p.MutedForeground.Alpha(0.4),
		hoverFg: p.Foreground.Alpha(0.75), hoverBg: ui.Transparent, dur: rowDuration}
	if !hovered {
		g.dim = 0.001
	}
	if g.build(c.Key("hds-ungroup"), p, cvsiUngroup, label).Clicked() {
		a.hdcSplitClose(id)
		return true
	}
	return false
}
