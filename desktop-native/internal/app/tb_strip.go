package app

// The title strip of a conversation says where it is and holds its tools:
// a breadcrumb (project / title) at its start, and at its end the
// conversation's facts (ThreadMetaSummary, muted) and the dock's tools as a
// row of icon buttons. The tools used to float in a rail over the messages'
// right edge; in the strip they cover nothing, so the message list no
// longer keeps a gutter for them (t2_listpad.go). The herdr page keeps its
// rail (artifacts_rail.go). Retro themes keep their centred title band.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	cvCrumbFs    = 13  // the breadcrumb's size, as a message's text
	cvCrumbLH    = 1.4 // its line height
	cvCrumbProj  = 220 // the project part's max width
	cvCrumbMinW  = 120 // what the breadcrumb keeps before tools fold into "…"
	cvCrumbTitle = 48  // the title's part of it, before the project truncates
	tbToolW      = 24  // a tool button's box
	tbToolIcon   = 14  // its icon
	tbToolGap    = 2
)

type tbStripOpKey struct{}

// tbStripRects is where the strip's tool buttons were last laid out, in
// order, the "…" button last: the e2e harness clicks them
// (artRailButtonAt).
var tbStripRects []ui.Rect

// hdcStripTools draws the dock's tools at the end of a herdr chat's
// header, as a conversation's title strip has them: room is derived
// strictly from the header's width and non-tool siblings (hdc_pane.go),
// so the visible tool count never feeds back into its own budget. The
// floating rail steps aside for them (artRail), and the pane keeps no
// gutter for it (hd_term.go).
func (a *App) hdcStripTools(c *ui.Context, p *theme.Palette, room float32, needMeasure bool) {
	s := a.artS()
	if !s.hd || a.artOwner() == "" {
		return
	}
	s.stripAt = c.Now()
	if needMeasure && !s.open {
		c.Invalidate()
	}
	a.tbTools(c, p, room)
}

// tbStripOn tells whether the conversation's strip (breadcrumb, meta,
// tools) is built: a thread open, outside Quick Chat. Under a retro theme
// it sits on the title band, as the default theme's sits in its title row
// (Discord: Alex).
func (a *App) tbStripOn() bool {
	return a.current != "" && !a.qwQuickChat()
}

// tbStrip is the breadcrumb, the meta and the tools, in the title row
// after the back/forward buttons. It fills the row up to what the crew
// pill and the Outputs & Sources button take at its end.
func (a *App) tbStrip(c *ui.Context, p *theme.Palette, navShown bool) {
	if !a.tbStripOn() {
		tbStripRects = nil
		return
	}
	t := a.threadByID(a.current)
	ts := a.states[a.current]
	row := ui.Row(c.Key("tb-strip")).Grow(1).MinWidth(0).Height(iconBtn).AlignItems(ui.Center).Gap(8).
		MarginEnd(a.tbStripEnd())
	if qq2006On() {
		row.Height(28).AlignItems(ui.End)
	}
	if navShown {
		row.MarginStart(6.5)
	}
	rowR := row.Bounds()
	rowW, laid := rowR.W, rowR.H > 0 // a pane dragged over the row leaves it no width at all
	row.Children(func() {
		sliver := laid && rowW < cvCrumbTitle+8+tbToolW // beside a panel dragged this wide: the title alone
		a.cvCrumb(c, p, t, !laid || rowW >= cvCrumbTitle+8+tbToolW+48, sliver)
		ui.Box(c).Grow(1).MinWidth(0)
		// Alma's own conversation has Chat | Today in the middle
		// (cvTitleCenter): its meta and tools stay right of it, the meta
		// left out where it would not fit (Discord: ian). They used to be
		// left out altogether, so the conversation most people chat in
		// had no Outputs, Changes, Files, Terminal or Browser buttons.
		avail := float32(-1) // what the meta and the tools may take; -1 is no limit
		if sw := a.td.switchR; a.tdPersonal() && laid && sw.W > 0 {
			avail = max(0, rowR.X+rowW-(sw.X+sw.W)-16)
		}
		metaW := float32(0)
		if avail < 0 {
			fit := float32(-1)
			if laid {
				fit = rowW - cvCrumbMinW - 2*8
				if !a.artS().open {
					fit -= 8 + tbToolW // "…"
				}
				fit = max(0, fit)
			}
			metaW = a.tbMeta(c, p, t, ts, fit)
		} else if a.td.metaW+8+13+2*tbToolW <= avail {
			meta := ui.Row(c.Key("tb-meta")).Shrink(0).AlignItems(ui.Center)
			meta.Children(func() { a.cvMeta(c, p, t != nil && t.IsIncognito, ts) })
			metaW = meta.Bounds().W
			a.td.metaW = metaW
		}
		// What the meta and the title's least leave for the tools; past
		// that they fold into "…".
		// Not measured yet on the first frame: -1 shows every tool. Once
		// measured, a row with no room left folds them all into "…" —
		// shown in full they ran on under the window's own buttons
		// (Discord: Taichi94).
		room := float32(-1)
		if laid {
			room = max(0, rowW-cvCrumbMinW-metaW-3*8)
		}
		if avail >= 0 {
			room = max(0, min(room, avail-metaW-8))
		}
		if sliver && !a.artS().open {
			tbStripRects = nil
			return
		}
		a.tbTools(c, p, room)
	})
}

// tbMetaState is what the strip's meta takes, and how much of it shows.
type tbMetaState struct {
	key    string  // the conversation and workspace the widths are for
	frames int     // built since key changed; its bounds are the last frame's
	last   int     // the level it was last built at
	level  int     // the level that shows
	leanW  float32 // its width without the count
}

const (
	tbMetaFull = iota
	tbMetaLean // no "N messages"
	tbMetaNone
)

// tbMeta is the meta in the strip, as much of it as fits in room (less
// than 0: not known yet): a narrow row loses the message count, then the
// rest. It never shrank, so beside a wide panel it lay over the
// breadcrumb (Discord: saber_er_48191). It returns the width it takes.
func (a *App) tbMeta(c *ui.Context, p *theme.Palette, t *api.Thread, ts *threadState, room float32) float32 {
	m := &a.cv.stripMeta
	key := a.current + "\x00" + a.sidebarMode
	if ws := a.cvThreadWorkspace(); ws != nil {
		key += "\x00" + ws.Path + "\x00" + ws.Name
	}
	if key != m.key {
		m.key, m.frames, m.leanW = key, 0, 0
	}
	countW := a.cvMetaCountW(c, ts)
	if m.leanW > 0 && room >= 0 {
		level := tbMetaNone
		switch {
		case m.leanW+countW <= room:
			level = tbMetaFull
		case m.leanW <= room:
			level = tbMetaLean
		}
		if level != m.level {
			m.level = level
			c.Invalidate()
		}
	}
	if m.level == tbMetaNone && m.leanW > 0 {
		return 0
	}
	row := ui.Row(c.Key("tb-meta")).Shrink(0).AlignItems(ui.Center)
	if qq2006On() {
		row.Margin(0, 0, 2, 0)
	}
	if m.level == tbMetaNone { // another conversation's: measure it first
		row.Opacity(0).PassThrough()
	}
	a.cv.metaLean = m.level != tbMetaFull
	row.Children(func() { a.cvMeta(c, p, t != nil && t.IsIncognito, ts) })
	a.cv.metaLean = false
	w := row.Bounds().W
	switch {
	case m.frames == 0:
		c.Invalidate() // its width is there next frame
	case !a.mrMetaSettling():
		lean := w
		if m.last == tbMetaFull {
			lean -= countW
		}
		if lean = max(1, lean); lean != m.leanW {
			m.leanW = lean
			c.Invalidate()
		}
	}
	m.last = m.level
	m.frames++
	return w
}

// tbStripEnd is the room the row's end leaves for the window buttons
// (Windows, Linux), the crew pill and the Outputs & Sources button, all
// placed absolutely in the row.
func (a *App) tbStripEnd() float32 {
	end := a.titleCornerRight(16) // the window buttons
	if a.artS().open {
		end = 16
	}
	if r := a.cvCrewReserve(); r > 0 {
		end = max(end, r)
	}
	if rr, ok := a.srcResRight(); ok {
		end = max(end, rr+22.75+8)
	}
	return end
}

// cvCrumb is the breadcrumb: the project (muted, a link to it in the
// Projects sidebar) and the thread's title, which truncates first, down to
// cvCrumbTitle; then the project does. A row with no room for a readable project goes
// without it (proj); in a sliver the title gives way altogether.
func (a *App) cvCrumb(c *ui.Context, p *theme.Palette, t *api.Thread, proj, sliver bool) {
	if t == nil {
		return
	}
	pers := a.persThread(t.ID)
	bot := a.botTitled(t.ID)          // its face and name alone, as a messenger's header
	room := a.botRoomFor(t.ID) != nil // so is a room: its project is where the bots work, not where it is
	row := ui.Row(c.Key("cv-crumb")).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(6)
	qq2006TabStyle(row)
	row.Children(func() {
		if qq2006On() {
			ui.Image(c, qqSprites().buddy).Size(14, 14).Shrink(0)
		}
		if ws := a.threadProjectWS(t.ID); ws != nil && !pers && bot == nil && !room && proj {
			name := sbWsName(ws)
			label := sbShowInProjectLabel()
			b := ui.ButtonBase(c.Key("cv-crumb-proj")).Shrink(1).MinWidth(0).MaxWidth(cvCrumbProj).Label(name).Description(label).
				Padding(1, 4).Margin(0, -4, 0, -4).Radius(radiusSm).AlignItems(ui.Center)
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			b.Children(func() {
				a.gwcRedact(ui.Text(c, name).FontSize(cvCrumbFs).LineHeight(cvCrumbLH).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0), fg, gwcBar)
			})
			mrTipBase(c, b, "cv-crumb-proj", .5, 0, 0, -slide, func(tip ui.Element) {
				tbTipLook(c, p, tip, b, label, "")
			})
			if b.Clicked() {
				a.sbReveal(t.ID, true) // sb_reveal.go
			}
			ui.Text(c, "/").FontSize(cvCrumbFs).LineHeight(cvCrumbLH).TextColor(p.MutedForeground.Alpha(.5)).Shrink(0)
		}
		if pers {
			ui.Text(c, persName()).FontSize(cvCrumbFs).LineHeight(cvCrumbLH).FontWeight(500).TextColor(p.Foreground).
				MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			return
		}
		if bot != nil {
			least := float32(0)
			if !sliver {
				natural, _ := c.MeasureText(0, ui.Span{Text: bot.Name, Size: cvCrumbFs, Weight: 500})
				least = min(cvCrumbTitle, natural)
			}
			botTitleFace(c, p, bot, 18, "crumb")
			a.gwcRedact(ui.Text(c.Key("cv-crumb-title"), bot.Name).FontSize(cvCrumbFs).LineHeight(cvCrumbLH).FontWeight(500).
				TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1000).MinWidth(least), p.Foreground, gwcBar)
			return
		}
		if room {
			ui.Icon(c.Key("cv-crumb-room"), luHash).Size(14, 14).TextColor(p.MutedForeground).Margin(0, -1, 0, 0) // its mark in the sidebar
		}
		title := t.Title
		if title == "New Chat" || title == "" {
			title = i18n.T("chat.newChat", "New Chat")
		}
		text := m1TitleText(c, t.ID, title)
		least := float32(0)
		if !sliver {
			natural, _ := c.MeasureText(0, ui.Span{Text: text, Size: cvCrumbFs, Weight: 500})
			least = min(cvCrumbTitle, natural)
		}
		tt := ui.Text(c.Key("cv-crumb-title"), text).FontSize(cvCrumbFs).LineHeight(cvCrumbLH).FontWeight(500).
			TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1000).MinWidth(least)
		m1TitleDecorate(c, p, tt, t.ID, title, true, false) // m1_title.go: the pulse while it thinks, the caret
		a.gwcRedact(tt, p.Foreground, gwcBar)
	})
	// A right click on the title opens the thread's menu, as on its row
	// in the sidebar: Rename, Regenerate title… (Discord: lxcontract).
	if !pers && row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sbOpenMenu(t.ID, b.X+x, b.Y+y)
	}
}

// tbTools is the dock's tools while it is closed: one icon button a tab,
// with its badge, and "…" holding the ones there is no room for and the
// auto-hide choice. Unpinned (auto-hide), the buttons show while the
// pointer is over them, "…" always.
func (a *App) tbTools(c *ui.Context, p *theme.Palette, room float32) {
	s := a.artS()
	if s.open {
		tbStripRects = nil
		s.stripMenuOpen = false
		s.stripFit = 0
		return
	}
	artBadgeSeen(s)
	a.ux34DockFrame()    // ux34_side_chat.go
	a.plpDockFrame(c, s) // plp_panel.go
	tabs := s.tabs()
	fit := len(tabs)
	if room >= 0 {
		// the divider, then each button; "…" is always there
		n := int((room - 13 - tbToolW) / (tbToolW + tbToolGap))
		fit = max(0, min(fit, n))
	}
	if s.stripFit != fit+1 {
		s.stripFit = fit + 1
		c.Invalidate()
	}
	shown, folded := tabs[:fit], tabs[fit:]
	now := c.Now()
	if !s.railPeekOff.IsZero() {
		if now.Before(s.railPeekOff) {
			c.After(s.railPeekOff.Sub(now))
		} else {
			s.railPeek, s.railPeekOff = false, time.Time{}
		}
	}
	grp := ui.Row(c.Key("tb-tools")).Shrink(0).AlignItems(ui.Center).Gap(tbToolGap)
	if qq2006On() {
		grp.Margin(0, 0, 2, 0)
	}
	if !s.railPinned {
		a.artPeekHover(c, s, grp.Hovered() || s.stripMenuOpen, "strip")
	}
	var rects []ui.Rect
	grp.Children(func() {
		if len(shown) > 0 {
			div := ui.Box(c).Size(1, 13).Margin(0, 6, 0, 0).Background(p.Border.Alpha(.7)).Shrink(0)
			icons := ui.Row(c.Key("tb-tools-icons")).AlignItems(ui.Center).Gap(tbToolGap)
			op := float32(1)
			if !s.railPinned && !s.railPeek {
				op = 0
			}
			if op = icons.AnimateWith(tbStripOpKey{}, op, 150*time.Millisecond, twEaseOut); op < 1 {
				icons.Opacity(op)
				div.Opacity(op)
			}
			icons.Children(func() {
				for _, t := range shown {
					b := a.artRailButtonIn(c, p, s, t, true)
					rects = append(rects, b.Bounds())
				}
			})
		}
		m := a.tbMore(c, p, s, folded)
		rects = append(rects, m.Bounds())
	})
	tbStripRects = rects
}

// tbMore is the strip's "…": the tools that did not fit, and whether the
// tools hide until pointed at.
func (a *App) tbMore(c *ui.Context, p *theme.Palette, s *artState, folded []artTab) ui.Element {
	label := i18n.T("artifactsUi.moreTabs", "More tabs")
	b := a.artRailIconIn(c.Key("tb-more"), p, artIEllipsis, tbToolIcon, p.MutedForeground, label, true, nil)
	if s.stripMenuOpen {
		b.Background(p.Muted.Alpha(0.7))
	}
	if b.Clicked() {
		s.stripMenuOpen = !s.stripMenuOpen
	}
	open := s.stripMenuOpen
	if !s.stripMenuPres.shown(open) {
		return b
	}
	shown := true
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0)
		s.stripMenuPres.radix(panel, open, 0, -slide, 1, 0)
		popShadow(panel.MinWidth(160).Padding(3.25).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		item := func(key string, label string, body func(fg ui.Color)) bool {
			row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(4.875, 6.5).Gap(6.5).
				Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Start).Label(label)
			fg := p.MutedForeground
			if row.Hovered() {
				fg = p.Foreground
				row.Background(rowHover(p))
			}
			row.Transition(colorFade(hoverDuration))
			fg = fadeColor(row, fgKey{}, fg, hoverDuration)
			row.Children(func() { body(fg) })
			return row.Clicked() && open
		}
		panel.Children(func() {
			for _, t := range folded {
				if item("tb-fold-"+t.id, t.title(), func(fg ui.Color) { a.artTabBody(c, p, s, t, false, fg) }) {
					if _, plug := plpTabPanel(t.id); plug {
						a.plpKeepTab(s)
					}
					a.artSetTab(t.id)
					a.artUnfoldOnFiles(s, t.id)
					a.artSetOpen(true)
					s.stripMenuOpen = false
				}
			}
			if len(folded) > 0 {
				ui.Box(c).FillWidth().Height(1).Margin(3.25, 0).Background(p.Border.Alpha(.7))
			}
			icon, pl := artIPin, i18n.T("artifactsUi.railPin", "Pin the panel bar")
			if s.railPinned {
				icon, pl = artIPinOff, i18n.T("artifactsUi.railUnpin", "Auto-hide the panel bar")
			}
			if item("tb-pin", pl, func(fg ui.Color) {
				ui.Icon(c, icon).Size(11.375, 11.375).TextColor(fg)
				ui.Text(c, pl).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).NoWrap()
			}) {
				s.railPinned = !s.railPinned
				artPrefSet("alma:artifact-rail-pinned", s.railPinned)
				s.stripMenuOpen = false
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.stripMenuOpen = false
		}
	})
	return b
}

// tbTip is a strip button's tooltip: below it, Radix's enter and exit.
func tbTip(c *ui.Context, p *theme.Palette, anchor ui.Element, label, keys string) {
	mrTipBase(c, anchor, "tb:"+label, .5, 0, 0, -slide, func(tip ui.Element) {
		tbTipLook(c, p, tip, anchor, label, keys)
	})
}

func tbTipLook(c *ui.Context, p *theme.Palette, tip, anchor ui.Element, label, keys string) {
	tipShadow(tip.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6.2, 0, 0, 0).
		Padding(4.875, 9.75).Radius(6.125).Background(p.Popover).Border(1, p.Border), p)
	tip.Children(func() { tipText(c, p, label, keys) }) // ux20_keylabel.go
}
