package app

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// One grid for every group of the sidebar: Bots, Rooms, Pinned, the smart
// categories, projects, GTD's lists, Herdr's groups. Each header used to
// bring its own padding, arrow, icon slot, height and type size, so two
// groups under one another never lined up (user feedback: 「这里都没有靠左
// 对齐呀」). A header is built from the pieces here and never sets its own
// numbers:
//
//	4.5    16.5    24      40  47                          R-8
//	 |  ›   |      | icon  |   | Name                   12 |
//	    ┆          | a row under it: its mark or title     |
//	  10┆  16 the row's capsule                            R
//
// The left column holds the arrow and nothing else; the second one the
// group's icon and the first thing of each row under it; what ends a
// header or a row ends on R-8. sb_head_grid_test.go measures it.
const (
	sbHeadIconX  = 24 // the icon column; rows under a header start here too
	sbHeadChevW  = 12 // the arrow's box
	sbHeadGlyph  = 13 // an icon in the icon column
	sbHeadEnd    = 8  // from the right edge to what ends a header or a row
	sbHeadBtn    = 20 // a button that shows on hover; its 12px icon ends on the same line
	sbHeadBtnOut = 4  // how far that button's box reaches past the line
	sbHeadFold   = 200 * time.Millisecond

	// A chat's × has 3.25 of box around its icon: this far from the row's
	// end, the icon ends on the headers' line.
	sbRowBtnEnd = sbHeadEnd - 3.25
)

// sbHeadH is a header's height; sbHeadUnder the air to the next header.
func sbHeadH() float32     { return w3Num(mgRowH, 23.5) }
func sbHeadUnder() float32 { return w3Num(2, 3.25) }

// sbHeadPad is the arrow column's start: its middle, X 10.5, is where the
// rule down the rows under the header stands (12 for a retro theme's rail).
func sbHeadPad() float32 { return w3Num(4.5, 6) }

// sbHeadIconW is the icon column's width, 18 for the retro folder.
func sbHeadIconW() float32 { return w3Num(16, 18) }

// sbHeadNameX is where a group's name starts, and the title of a row that
// has a mark in the icon column.
func sbHeadNameX() float32 { return sbHeadIconX + sbHeadIconW() + w3Num(7, 6) }

// sbHeadRow lays an element out as a group's header: one height, corner and
// pair of edges in every mode.
func sbHeadRow(row ui.Element) ui.Element {
	return row.Height(sbHeadH()).Radius(mgRowRadius).PaddingStart(sbHeadPad()).PaddingEnd(sbHeadEnd).AlignItems(ui.Center)
}

type sbHeadChevKey struct{}

// sbHeadChev is the arrow of a group that folds: right when shut, down when
// open. Retro themes draw Explorer's [+] box in its place.
func sbHeadChev(c *ui.Context, p *theme.Palette, open bool) ui.Element {
	return ui.Box(c.Key("chev-col")).Size(sbHeadChevW, sbHeadChevW).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		if w3On() {
			w3Expander(c, !open)
			return
		}
		ch := ui.Icon(c.Key("chev"), sbIChevronRight).Size(sbHeadChevW, sbHeadChevW).TextColor(p.MutedForeground.Alpha(0.7))
		rot := float32(0)
		if open {
			rot = 90
		}
		if rot = ch.AnimateWith(sbHeadChevKey{}, rot, sbHeadFold, sbHeadEase); rot != 0 {
			ch.Rotate(rot)
		}
	})
}

var sbHeadEase = ui.CubicBezier(.23, 1, .32, 1)

// sbHeadLead draws a header's two left columns: the arrow, then icon in its
// slot.
func sbHeadLead(c *ui.Context, p *theme.Palette, open bool, icon func()) {
	sbHeadChev(c, p, open)
	w := sbHeadIconW()
	ui.Box(c.Key("icon-col")).Size(w, w).Shrink(0).MarginStart(sbHeadIconX - sbHeadPad() - sbHeadChevW).
		MarginEnd(sbHeadNameX() - sbHeadIconX - w).Justify(ui.Center).AlignItems(ui.Center).Children(icon)
}

// sbHeadLeadBare is the arrow of a group with no icon of its own: its name
// starts in the icon column.
func sbHeadLeadBare(c *ui.Context, p *theme.Palette, open bool) {
	sbHeadChev(c, p, open).MarginEnd(sbHeadIconX - sbHeadPad() - sbHeadChevW)
}

// sbHeadIcon is a group's icon as an outline in quiet ink.
func sbHeadIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG) {
	ui.Icon(c.Key("ic"), icon).Size(sbHeadGlyph, sbHeadGlyph).TextColor(p.MutedForeground.Alpha(0.75))
}

// sbHeadName is a group's name.
func sbHeadName(c *ui.Context, p *theme.Palette, name string) ui.Element {
	return ui.Text(c, name).FontSize(sbProjHeaderFs).LineHeight(1.4).FontWeight(sbProjHeaderWeight()).
		TextColor(sbProjHeaderFg(p)).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
}

// sbHeadCount is how many rows a group holds.
func sbHeadCount(c *ui.Context, p *theme.Palette, n int) ui.Element {
	return ui.Text(c, strconv.Itoa(n)).FontSize(mgTextLabel).LineHeight(1.43).FontFeatures("tnum").
		TextColor(p.MutedForeground.Alpha(0.8)).Shrink(0).NoWrap()
}

// sbHeadButton is a button at a header's end, there under the pointer. Its
// box stands sbHeadBtnOut past the line so the icon in it ends on the line;
// a second one before it takes MarginEnd(0).
func sbHeadButton(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Size(sbHeadBtn, sbHeadBtn).Radius(5).Shrink(0).MarginEnd(-sbHeadBtnOut).
		Justify(ui.Center).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground.Alpha(0.8)
	if b.Hovered() {
		b.Background(p.Foreground.Alpha(0.07))
		fg = p.Foreground
	}
	b.Children(func() { ui.Icon(c, icon).Size(12, 12).TextColor(fg) })
	return b
}

// sbHeadAction is a header's button in words (Manage, Reclassify): the words
// end on the line, the wash under the pointer reaches past it.
func sbHeadAction(c *ui.Context, p *theme.Palette, key, label string, icon *ui.SVG) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(sbHeadBtn).PaddingX(sbHeadBtnOut).MarginEnd(-sbHeadBtnOut).Gap(4).Radius(5).
		Shrink(0).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Foreground.Alpha(0.07))
		fg = p.Foreground
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(11, 11).Shrink(0).TextColor(fg)
		}
		ui.Text(c, label).FontSize(12).LineHeight(1.4).TextColor(fg).NoWrap().Unselectable()
	})
	return b
}

// sbHeadMark stands a row's mark in the icon column of the header over it, so
// the title after it, gap on, starts under the group's name.
func sbHeadMark(c *ui.Context, gap float32, mark func()) {
	w := sbHeadIconW()
	ui.Box(c.Key("mark-col")).Size(w, w).Shrink(0).MarginEnd(sbHeadNameX() - sbHeadIconX - w - gap).
		Justify(ui.Center).AlignItems(ui.Center).Children(mark)
}

// sbHeadRule is the hairline down the rows under a header, from its arrow.
// A retro theme draws its own rail.
func sbHeadRule(c *ui.Context, p *theme.Palette, bottom float32) {
	if w3On() {
		return
	}
	ui.Box(c.Key("navsub")).Absolute().Left(sbNavSubRuleX).Top(0).Bottom(bottom).Width(1).Background(lineSoft(p)).PassThrough()
}

// sbHeadKidIn and sbHeadKidLine stand the rows of a group with no icon of its
// own (a chat group) under its header: on the same rule and inset, or on the
// tree's branches in a retro theme.
func sbHeadKidIn() float32 { return w3Num(sbNavSubInset, hdsKidIndent) }

func sbHeadKidLine(c *ui.Context, p *theme.Palette, above float32, last bool) {
	if w3On() {
		hdsKidLink(c, p, above, last)
		return
	}
	sbHeadRule(c, p, 0)
}

// sbHeadUnderRow stands a row of a virtualized list under its group's
// header, on the rule its siblings share; the last one leaves the group's
// air under it.
func sbHeadUnderRow(c *ui.Context, p *theme.Palette, key any, last bool, row func()) {
	bot := float32(0)
	if last {
		bot = sbNavSubGap
	}
	ui.Column(c.Key(key)).Shrink(0).Padding(0, 0, bot, sbHeadInset()).Children(func() {
		sbHeadRule(c, p, bot)
		row()
	})
}

// sbHeadInset is where the capsule of a row under a header starts: its
// content, sbNavSubPad in, stands in the icon column.
func sbHeadInset() float32 { return w3Num(sbNavSubInset, 26) }
