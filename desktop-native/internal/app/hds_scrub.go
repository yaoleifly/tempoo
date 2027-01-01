package app

// What floats over the agents list (iOS AgentsHomeView's scrollingList and
// AgentScrubber.swift): the queue pill once Needs you has scrolled away,
// and the time × project scrubber at the list's right edge. Click its
// handle and a grid opens beside the sidebar and stays, as a menu does, the
// times down its first column and a column per project going right, the
// busiest nearest. A click on a cell shows that project (or all), unfolds
// the chat's section and scrolls to the newest chat in the cell; a click
// elsewhere, on the handle again, or Escape closes it. (The phones hold the
// handle: a finger has no hover to pick with.) As with a menu, pressing the
// handle and dragging to a cell picks it too.

import (
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdsScrubAllW  = 128
	hdsScrubColW  = 28
	hdsScrubGap   = 4
	hdsScrubHeadH = 22
	hdsScrubPad   = 6
	// hdsScrubMin is how many settled chats make the list long enough to
	// need the scrubber.
	hdsScrubMin = 12
)

type hdsScrub struct {
	// grid is this frame's, on while the list shows it; allPage when it
	// was built across every project (a pick then chooses one).
	grid    hdsScrubGrid
	on      bool
	allPage bool
	times   map[string]int64
	// fed is what grid, allPage and times were last worked out from, and
	// whether that made a grid worth showing.
	fed hdsScrubFed
	// open: the panel is up. held: the handle is still pressed, the
	// pointer now at px, py (window DIPs).
	open, held bool
	px, py     float32
	// built is the frame the scrubber was last built in.
	built uint64
	// The cell under the pointer (row -1 for none).
	row, col int
	pres     presence
	// What the panel shows, kept while it leaves: its cell, its grid (a
	// pick may leave the list one project's), its frame and row height.
	shownR, shown int
	drawn         hdsScrubGrid
	frame         ui.Rect
	rowH          float32
	// handle is where the handle was in the last frame (window DIPs).
	handle ui.Rect
}

type hdsScrubFed struct {
	ok      bool
	units   []hdsUnit
	project string
	all     bool
	day     hdsDayKey
	on      bool
}

// hdsLand is a row to bring into view once the list has laid it out after
// an unfold or a project change.
type hdsLand struct {
	id     string
	at     time.Time
	lastY  float32
	stable int
}

// hdsScrubFeed builds the grid over the settled chats when there are enough
// of them and the computer says when they moved (hdsAttention).
func (a *App) hdsScrubFeed(snap herdr.Snapshot, project *herdr.Workspace, settled []herdr.Conversation, now int64) {
	a.hdsScrubFeedUnits(snap, project, hdsUnits(settled), hdsDayKeyOf(time.UnixMilli(now)), now)
}

// hdsScrubFeedUnits is hdsScrubFeed of the settled chats' units, whose times
// and places are snap's: the same units again are the same grid.
func (a *App) hdsScrubFeedUnits(snap herdr.Snapshot, project *herdr.Workspace, units []hdsUnit, day hdsDayKey, now int64) {
	sc := &a.hds.scrub
	// One item a unit (hds_nest.go): the row it lands on is the lead's.
	if len(units) < hdsScrubMin || !hdsKnowsTimes(snap) {
		return
	}
	pid := ""
	if project != nil {
		pid = project.ID
	}
	if f := &sc.fed; f.ok && f.day == day && f.project == pid && f.all == (project == nil) && sameList(f.units, units) {
		sc.on = sc.on || f.on
		return
	}
	sc.fed = hdsScrubFed{ok: true, units: units, project: pid, all: project == nil, day: day}
	items := make([]hdsScrubItem, len(units))
	if sc.times == nil {
		sc.times = map[string]int64{}
	}
	clear(sc.times)
	for i := range units {
		u := &units[i]
		space := u.Lead.Tab.WorkspaceID
		if w := snap.SpaceOf(space); w != nil {
			space = w.ID
		}
		items[i] = hdsScrubItem{ID: u.Lead.RowID(), Space: space, Time: u.time()}
		sc.times[items[i].ID] = items[i].Time
	}
	var spaces []herdr.Workspace
	if project == nil {
		spaces = snap.Workspaces
	}
	g := hdsNewScrubGrid(items, spaces, 6, time.UnixMilli(now))
	if len(g.Rows) <= 1 && len(g.Cols) <= 1 {
		return
	}
	sc.grid, sc.on, sc.allPage = g, true, project == nil
	sc.fed.on = true
}

// hdsTrayPill stands in at the top for Needs you once it scrolled away:
// how many wait on you, how many finished unread. A click goes back up to
// Needs you, or, with nothing waiting, to the newest finished chat.
func (a *App) hdsTrayPill(c *ui.Context, p *theme.Palette, blocked, done int) {
	s := &a.hds
	open := s.trayGone && blocked+done > 0
	if !s.trayPres.shown(open) {
		return
	}
	ui.Row(c.Key("hds-tray-row")).Absolute().Left(0).Right(0).Top(6).Justify(ui.Center).PassThrough().Children(func() {
		label := i18n.T("herdr.sidebar.queuePill", "{{blocked}} waiting on you, {{done}} finished", "blocked", strconv.Itoa(blocked), "done", strconv.Itoa(done))
		b := ui.ButtonBase(c.Key("hds-tray")).Height(28).Radius(14).Padding(0, 12).Gap(10).AlignItems(ui.Center).Label(label)
		d := hdcLeaveD
		if open {
			d = hdcEnterD
		}
		v := s.trayPres.progress(b, open, d, hdcEaseOut)
		sc := .95 + .05*v
		b.TransformOrigin(.5, 0).Opacity(v).Scale(sc, sc)
		// Translucent tinted pill without BackdropBlur so scrolling the
		// sidebar underneath never splits the Metal render pass or runs
		// offscreen blur passes per frame.
		bg, hbg, ring := p.Popover.Alpha(.94), p.Popover, p.Border.Alpha(.75)
		shadow := ui.RGBA(0, 0, 0, .12)
		if p.Dark {
			bg, hbg, ring = p.Muted.Alpha(.94), p.Muted, p.Input.Alpha(.75)
			shadow = ui.RGBA(0, 0, 0, .45)
		}
		if b.Hovered() {
			bg = hbg
		}
		b.Background(bg).Border(1, ring).Shadow(0, 2, 10, 0, shadow).Transition(colorFade(150 * time.Millisecond))
		b.Children(func() {
			count := func(key string, st herdr.AgentStatus, n int) {
				if n == 0 {
					return
				}
				ui.Row(c.Key(key)).Gap(5).AlignItems(ui.Center).Children(func() {
					hdsStatusDot(c, p, st, "tray-"+key)
					ui.Text(c, strconv.Itoa(n)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Foreground)
				})
			}
			count("blocked", herdr.StatusBlocked, blocked)
			count("done", herdr.StatusDone, done)
			ui.Icon(c, hdciArrowUp).Size(12, 12).TextColor(p.MutedForeground)
		})
		if b.Clicked() && open {
			if s.folded {
				s.folded = false
				hdsPrefFlag("alma.herdr.needsYouFolded", false)
			}
			s.land = nil
			if blocked == 0 && s.trayDoneID != "" {
				if _, folded, pref := a.hdsTimeFold(hdsTimeSection(s.trayDoneTime, time.Now())); *folded {
					*folded = false
					hdsPrefFlag(pref, false)
				}
				s.land = &hdsLand{id: s.trayDoneID, at: time.Now(), lastY: float32(math.NaN())}
			} else {
				s.navScroll.ScrollTo(0, 0, ui.Animation{Duration: 280 * time.Millisecond, Ease: hdcEaseInOut})
			}
		}
	})
}

// hdsScrubber is the handle at the list's right edge and, once clicked,
// the grid beside the sidebar. A pick may leave too few chats for a handle:
// the grid still plays its exit.
func (a *App) hdsScrubber(c *ui.Context, p *theme.Palette, sel hdsSel) {
	sc := &a.hds.scrub
	// The sidebar was away (folded, another view) with the grid open: it
	// comes back without it.
	if f := c.Frame(); f != sc.built {
		if f > sc.built+1 {
			sc.open, sc.held, sc.pres = false, false, presence{}
		}
		sc.built = f
	}
	own := false
	if sc.on {
		own = a.hdsScrubHandle(c, p, sel)
	} else {
		sc.open, sc.held = false, false
	}
	if sc.pres.shown(sc.open) {
		ui.Overlay(c, func() { a.hdsScrubPanel(c, p, sel, own) })
	}
}

// hdsScrubHandle is the handle, and whether the pointer presses it (or
// clicked it) in this frame.
func (a *App) hdsScrubHandle(c *ui.Context, p *theme.Palette, sel hdsSel) bool {
	sc := &a.hds.scrub
	g := sc.grid
	label := i18n.T("herdr.scrub.label", "Jump by time and project")
	h := ui.Box(c.Key("hds-scrub")).Absolute().Right(1).TopPercent(50).Margin(-36, 0, 0, 0).Size(14, 72).
		Justify(ui.Center).AlignItems(ui.Center).Role(ui.RoleButton).Label(label)
	hb := h.Bounds()
	sc.handle = hb
	// Dragged's ok holds for as long as the press does, on the handle or
	// off it; a press let go within one frame is only a click.
	clicked := h.Clicked()
	dx, dy, held := h.Dragged()
	switch {
	case (held || clicked) && !sc.held:
		x, y, _ := h.PointerPosition()
		sc.open, sc.row = !sc.open, -1
		sc.px, sc.py = hb.X+x, hb.Y+y
	case held && sc.open:
		sc.px += dx
		sc.py += dy
		sc.row, sc.col = -1, 0
		if f := sc.frame; sc.px >= f.X && sc.px < f.X+f.W && sc.py >= f.Y && sc.py < f.Y+f.H {
			sc.row, sc.col = hdsScrubHit(g, f, sc.rowH, sc.px, sc.py)
		}
	case sc.held && sc.open && sc.row >= 0: // let go on a cell
		sc.open = false
		a.hdsScrubLand(sel, sc.row, sc.col)
	}
	sc.held = held
	if sc.open {
		sc.frame, sc.drawn = a.hdsScrubFrame(c, hb), g
	}
	fg := p.Foreground.Alpha(.22)
	if sc.open || h.Hovered() {
		fg = p.Foreground.Alpha(.45)
	}
	fg = fadeColor(h, fgKey{}, fg, 150*time.Millisecond)
	h.Children(func() {
		ui.Box(c.Key("grip")).Size(4, 36).Radius(2).Background(fg)
	})
	return held || clicked
}

// hdsScrubPick is the pointer on the open panel: the cell under it, a click
// on one, and what closes the panel. own is while the handle is pressed:
// that press is the handle's, not one outside the panel.
func (a *App) hdsScrubPick(panel ui.Element, sel hdsSel, own bool) {
	sc := &a.hds.scrub
	x, y, over := panel.PointerPosition()
	if !own {
		sc.row, sc.col = -1, 0
		if over {
			sc.row, sc.col = hdsScrubHit(sc.drawn, sc.frame, sc.rowH, sc.frame.X+x, sc.frame.Y+y)
		}
	}
	sc.shownR, sc.shown = sc.row, sc.col
	switch {
	case panel.Clicked() && sc.row >= 0:
		sc.open = false
		a.hdsScrubLand(sel, sc.row, sc.col)
	case !own && panel.PressedOutside(), panel.OverlayShortcut(0, ui.KeyEscape):
		sc.open = false
	}
}

// hdsScrubFrame places the panel: just right of the sidebar, level with
// the handle, inside the window.
func (a *App) hdsScrubFrame(c *ui.Context, hb ui.Rect) ui.Rect {
	sc := &a.hds.scrub
	g := sc.grid
	_, winH := c.Size()
	head := hdsScrubHead(g)
	w := hdsScrubColX(len(g.Cols)) + hdsScrubPad
	if len(g.Cols) == 1 {
		w = hdsScrubPad*2 + hdsScrubAllW
	}
	rows := float32(max(len(g.Rows), 1))
	sc.rowH = min(28, max(18, (winH-80-head)/rows))
	ht := 2*hdsScrubPad + head + sc.rowH*rows
	y := hb.Y + hb.H/2 - ht/2
	y = max(8, min(y, winH-ht-8))
	return ui.Rect{X: hb.X + hb.W + 10, Y: y, W: w, H: min(ht, winH-16)}
}

// hdsScrubHead is the header's height: project names over their columns,
// none when the times are the only column.
func hdsScrubHead(g hdsScrubGrid) float32 {
	if len(g.Cols) > 1 {
		return hdsScrubHeadH
	}
	return 0
}

// hdsScrubHit is the cell under the pointer: the row by height, the column
// by how far right of the panel's edge; an empty cell gives way to the
// nearest one filled. row is -1 for none.
func hdsScrubHit(g hdsScrubGrid, f ui.Rect, rowH, x, y float32) (row, col int) {
	if rowH <= 0 || len(g.Cols) == 0 {
		return -1, 0
	}
	r := int(math.Floor(float64((y - f.Y - hdsScrubPad - hdsScrubHead(g)) / rowH)))
	from := x - f.X - hdsScrubColX(1)
	col = 0
	if from >= 0 && len(g.Cols) > 1 {
		col = min(len(g.Cols)-1, 1+int(from/hdsScrubColW))
	}
	return g.nearestFilled(r, col), col
}

// hdsScrubColX is a column's left edge in the panel: the times, then the
// projects after a gap.
func hdsScrubColX(c int) float32 {
	if c == 0 {
		return hdsScrubPad
	}
	return hdsScrubPad + hdsScrubAllW + hdsScrubGap + float32(c-1)*hdsScrubColW
}

// hdsScrubPanel reads like a menu: a row per stretch of time with its
// count, the row under the pointer lit across the panel, and a small heat
// square per project where that project had chats.
func (a *App) hdsScrubPanel(c *ui.Context, p *theme.Palette, sel hdsSel, own bool) {
	sc := &a.hds.scrub
	g, f, open := sc.drawn, sc.frame, sc.open
	head := hdsScrubHead(g)
	peak := 1
	for _, r := range g.Counts {
		for ci := 1; ci < len(r); ci++ {
			peak = max(peak, r[ci])
		}
	}
	panel := ui.Box(c.Key("hds-scrub-panel")).Absolute().Left(f.X).Top(f.Y).Size(f.W, f.H).Radius(12).Clip().
		BackdropBlur(24)
	if open {
		a.hdsScrubPick(panel, sel, own)
	} else {
		panel.PassThrough()
	}
	row, col := sc.shownR, sc.shown
	d := hdcLeaveD
	if open {
		d = 200 * time.Millisecond
	}
	v := sc.pres.progress(panel, open, d, hdcEaseOut)
	s := .95 + .05*v
	panel.TransformOrigin(0, .5).Opacity(v).Scale(s, s)
	bg, ring, lit := p.Popover.Alpha(.92), p.Border.Alpha(.7), p.Foreground.Alpha(.07)
	shadow := ui.RGBA(0, 0, 0, .18)
	if p.Dark {
		bg, ring, lit = p.Muted.Alpha(.92), p.Input.Alpha(.7), p.Foreground.Alpha(.1)
		shadow = ui.RGBA(0, 0, 0, .5)
	}
	panel.Background(bg).Border(1, ring).Shadow(0, 6, 18, 0, shadow)
	accent := p.Primary
	rowY := func(ri int) float32 { return hdsScrubPad + head + float32(ri)*sc.rowH }
	panel.Children(func() {
		if row >= 0 && row < len(g.Rows) {
			band := ui.Box(c.Key("lit")).Absolute().Left(hdsScrubPad).Top(rowY(row)).Size(f.W-2*hdsScrubPad, sc.rowH).Radius(6).Background(lit)
			band.Transition(ui.ElementTransition{Animation: &ui.Animation{Duration: 90 * time.Millisecond, Ease: hdcEaseInOut}})
		}
		for ci, cl := range g.Cols {
			x0 := hdsScrubColX(ci)
			on := ci == col
			if head > 0 {
				hfg := p.MutedForeground
				if on {
					hfg = p.Foreground
				}
				if ci == 0 {
					ui.Text(c.Key("h0"), cl.Title).FontSize(10.5).TextColor(hfg).MaxLines(1).
						Absolute().Left(x0 + 8).Top(hdsScrubPad).Width(hdsScrubAllW - 16).Height(head).LineHeight(head / 10.5)
				} else {
					ui.Text(c.Key("h"+strconv.Itoa(ci)), hdsShortName(cl.Title)).FontSize(10.5).TextColor(hfg).MaxLines(1).TextAlign(ui.Center).
						Absolute().Left(x0).Top(hdsScrubPad).Width(hdsScrubColW).Height(head).LineHeight(head / 10.5)
				}
			}
			for ri, rw := range g.Rows {
				n := g.Counts[ri][ci]
				y0 := rowY(ri)
				key := c.Key("c" + strconv.Itoa(ri) + "-" + strconv.Itoa(ci))
				if ci == 0 {
					fg := p.Foreground
					if n == 0 {
						fg = p.MutedForeground
					}
					ui.Row(key).Absolute().Left(x0).Top(y0).Size(hdsScrubAllW, sc.rowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
						t := ui.Text(c, rw.Title).Grow(1).FontSize(12.5).TextColor(fg).MaxLines(1).Ellipsis("…")
						if ri == row && col == 0 {
							t.FontWeight(600)
						}
						if n > 0 {
							ui.Text(c, strconv.Itoa(n)).FontSize(11.5).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
						}
					})
					continue
				}
				cell := ui.Box(key).Absolute().Left(x0).Top(y0).Size(hdsScrubColW, sc.rowH).Justify(ui.Center).AlignItems(ui.Center)
				cell.Children(func() {
					if n == 0 {
						ui.Box(c.Key("dot")).Size(3, 3).Radius(1.5).Background(p.MutedForeground.Alpha(.3))
						return
					}
					sz := min(sc.rowH-10, hdsScrubColW-10)
					sq := ui.Box(c.Key("sq")).Size(sz, sz).Radius(4).Background(accent.Alpha(.3 + .7*float32(n)/float32(peak)))
					if ri == row && on {
						sq.Border(1.5, p.Foreground)
					}
				})
			}
		}
	})
	if col <= 0 || row < 0 || row >= len(g.Rows) || col >= len(g.Cols) {
		return
	}
	// On a project, the bubble beyond the panel's far side names it in
	// full (its header holds a short name), level with the row.
	n := g.Counts[row][col]
	text := g.Cols[col].Title + " · " + i18n.T("herdr.scrub.chats", "{{count}} chats", "count", strconv.Itoa(n))
	y := f.Y + rowY(row) + sc.rowH/2 - 14
	bub := ui.Row(c.Key("hds-scrub-bubble")).Absolute().Left(f.X+f.W+8).Top(y).Height(28).Radius(14).Padding(0, 11).
		AlignItems(ui.Center).PassThrough().BackdropBlur(24).Background(bg).Border(1, ring).Shadow(0, 3, 10, 0, shadow).Opacity(v)
	bub.Transition(ui.ElementTransition{Animation: &ui.Animation{Duration: 90 * time.Millisecond, Ease: hdcEaseInOut}})
	bub.Children(func() {
		ui.Text(c, text).FontSize(12).FontWeight(500).TextColor(p.Foreground).NoWrap()
	})
}

// hdsScrubLand is where the scrubber let go: that project shown (or every
// one), the section holding the chat unfolded, and the chat brought into
// view.
func (a *App) hdsScrubLand(sel hdsSel, row, col int) {
	s := &a.hds
	g := s.scrub.grid
	if row < 0 || row >= len(g.Rows) || col < 0 || col >= len(g.Cols) {
		return
	}
	id := g.First[row][col]
	if id == "" {
		return
	}
	if s.scrub.allPage && sel.Host != nil && a.hdsProject(sel.Host.ID) != g.Cols[col].Space {
		a.hdsSetProject(sel.Host.ID, g.Cols[col].Space)
	}
	sec := hdsTimeSection(s.scrub.times[id], time.Now())
	if _, folded, pref := a.hdsTimeFold(sec); *folded {
		*folded = false
		hdsPrefFlag(pref, false)
	}
	s.land = &hdsLand{id: id, at: time.Now(), lastY: float32(math.NaN())}
}

// hdsLandTick scrolls to the row hdsScrubLand picked once the list has laid
// it out and it holds still (an unfold or a project change moves it a few
// frames).
func (a *App) hdsLandTick(c *ui.Context) {
	s := &a.hds
	l := s.land
	if l == nil {
		return
	}
	y, ok := s.rowAt[l.id]
	if ok && math.Abs(float64(y-l.lastY)) < .5 {
		l.stable++
	} else {
		l.stable = 0
	}
	l.lastY = y
	age := time.Since(l.at)
	switch {
	case ok && !s.folding && (l.stable >= 2 || age > 600*time.Millisecond):
		s.navScroll.ScrollTo(0, max(0, y-s.navInY-4), ui.Animation{Duration: 280 * time.Millisecond, Ease: hdcEaseInOut})
		s.land = nil
	case age > 1500*time.Millisecond:
		s.land = nil
	default:
		c.Invalidate()
	}
}
