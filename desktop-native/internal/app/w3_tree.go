package app

// w3: the project sidebar as an Explorer tree under the retro themes
// (win98.css "Explorer tree connectors", "Bottom status bar", "98 tree
// expander", ProjectSidebar's Folder98): flat group headers with a [+]/[−]
// box and a yellow folder, dotted rails down to each thread, and a status
// bar with the project and thread counts.

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w3TreeHeader flattens a project header: 98 tree nodes are flat rows.
func w3TreeHeader(h ui.Element) {
	if !w3On() {
		return
	}
	if qq2006On() {
		qq2006DrawerStyle(h, false)
		return
	}
	h.Background(ui.Transparent).Border(0, ui.Transparent).NoShadow()
}

// w3Rect is one pixel rectangle of an icon: x, y, w, h and its colour.
type w3Rect struct {
	x, y, w, h float32
	c          ui.Color
}

var (
	w3Ink   = ui.Hex("#0a0a0a")
	w3Pale  = ui.Hex("#fdf5a2")
	w3Amber = ui.Hex("#fce97c")
	// Folder98, open and closed (ProjectSidebar.tsx's 18×15 SVG).
	w3FolderOpen = []w3Rect{
		{0, 2, 8, 2, w3Ink}, {1, 3, 6, 1, w3Pale}, {0, 4, 15, 10, w3Ink}, {1, 5, 13, 8, w3Amber},
		{1, 5, 13, 2, w3Pale}, {3, 7, 14, 7, w3Ink}, {4, 8, 12, 5, w3Pale},
	}
	w3FolderShut = []w3Rect{
		{1, 2, 8, 2, w3Ink}, {2, 3, 6, 1, w3Pale}, {1, 4, 16, 10, w3Ink}, {2, 5, 14, 8, w3Amber}, {2, 5, 14, 2, w3Pale},
	}
)

// w3Expander is Explorer's 11×11 [+] / [−] box: a retro theme's arrow
// (sidebar_head.go). Under qq2006 it renders the glossy green circular
// QQ 2006 accordion drawer button.
func w3Expander(c *ui.Context, closed bool) {
	if qq2006On() {
		bmp := qqSprites().drawerOpen
		if closed {
			bmp = qqSprites().drawerClosed
		}
		ui.Image(c.Key("qq-drawer-ic"), bmp).Size(12, 12).Shrink(0)
		return
	}
	t := w3Cur.t
	ui.Box(c.Key("w3-exp")).Size(11, 11).Shrink(0).Background(w3FieldBg()).InsetShadow(0, 0, 0, 1, t.shadow).Children(func() {
		ui.Box(c).Absolute().Left(3).Top(5).Size(5, 1).Background(t.frame)
		if closed {
			ui.Box(c).Absolute().Left(5).Top(3).Size(1, 5).Background(t.frame)
		}
	})
}

// w3Folder is Folder98, a project's icon under the retro themes.
func w3Folder(c *ui.Context, closed bool) {
	rects := w3FolderOpen
	if closed {
		rects = w3FolderShut
	}
	ui.Box(c.Key("w3-folder")).Size(18, 15).Shrink(0).Children(func() {
		for _, r := range rects {
			ui.Box(c).Absolute().Left(r.x).Top(r.y).Size(r.w, r.h).Background(r.c)
		}
	})
}

// w3TreePad is a thread row's start padding: the row moves 8 right to
// make room for the rail's stub.
func w3TreePad(modern float32) float32 { return w3Num(modern, modern+8) }

// w3TreeRail draws a thread row's connectors in its wrapper box: a dotted
// rail 14 left of the row that bleeds 9 up over the gap, ending at the
// stub on the group's last row (└), and the stub across to the row.
func w3TreeRail(c *ui.Context, box ui.Element, last bool) {
	if !w3On() {
		return
	}
	col := w3Cur.t.shadow
	x := w3TreePad(18) - 14
	box.Children(func() {
		rail := ui.Box(c.Key("w3-rail")).Absolute().Left(x).Top(-9).Width(1).
			BorderWidth(0, 0, 0, 1).BorderColor(col).BorderStyle(ui.BorderDotted).PassThrough()
		if last {
			rail.Height(26)
		} else {
			rail.Bottom(0)
		}
		z6rRail(rail, col, true) // z6: Longhorn 1-on-2-off
		stub := ui.Box(c.Key("w3-stub")).Absolute().Left(x).Top(16).Width(14).Height(1).
			BorderWidth(1, 0, 0, 0).BorderColor(col).BorderStyle(ui.BorderDotted).PassThrough()
		z6rRail(stub, col, false) // z6
	})
}

// w3TreeListPad is the list's bottom padding: room for the status bar.
func w3TreeListPad(modern float32) float32 {
	if w3On() && w3Cur.name != "longhorn-dark" && w3Cur.name != "qq2006" {
		return 26
	}
	return modern
}

// w3StatusText caches the status bar's two strings by their counts.
var w3StatusText struct {
	projects, threads int
	p, t              string
}

// w3TreeStatus is the Explorer status bar at the foot of the list column:
// "N projects" | "N threads" in sunken cells (none under longhorn-dark).
func (a *App) w3TreeStatus(c *ui.Context, p *theme.Palette) {
	if !w3On() || w3Cur.name == "longhorn-dark" || w3Cur.name == "qq2006" {
		return
	}
	nP, nT := 0, 0
	for i := range a.sb.proj.groups {
		g := &a.sb.proj.groups[i]
		if g.ws != nil {
			nP++
		}
		nT += len(g.threads)
	}
	st := &w3StatusText
	if st.p == "" || st.projects != nP || st.threads != nT {
		st.projects, st.threads = nP, nT
		st.p = strconv.Itoa(nP) + " projects"
		if nP == 1 {
			st.p = "1 project"
		}
		st.t = strconv.Itoa(nT) + " threads"
		if nT == 1 {
			st.t = "1 thread"
		}
	}
	t := w3Cur.t
	ui.Row(c.Key("w3-status")).Absolute().Left(sidebarMargin).Right(sidebarMargin+2).Bottom(sidebarMargin).
		Gap(2).Padding(3, 2, 0, 2).Background(t.surface).Children(func() {
		cell := func(s string, grow bool) {
			e := ui.Box(c).Padding(2, 7).InsetShadow(1, 1, 0, 0, t.shadow).InsetShadow(-1, -1, 0, 0, t.highlight)
			if grow {
				e.Grow(1)
			}
			e.Children(func() {
				ui.Text(c, s).FontSize(10).LineHeight(1.4).TextColor(ui.Hex("#333333")).NoWrap()
			})
		}
		cell(st.p, true)
		cell(st.t, false)
	})
}
