package app

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The curves boards move along: entering and leaving, and what the person
// started, on a strong ease-out; a card moving on the board on a strong
// ease-in-out.
var (
	bdEaseOut   = ui.CubicBezier(.23, 1, .32, 1)
	bdEaseInOut = ui.CubicBezier(.77, 0, .175, 1)
)

const (
	bdColMinW  = 236
	bdColGap   = 10
	bdCardGap  = 6
	bdMoveDur  = 240 * time.Millisecond
	bdPressDur = 120 * time.Millisecond
)

var (
	bdIKanban   = lucide(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M8 7v7"/><path d="M12 7v4"/><path d="M16 7v9"/>`)
	bdIPlus     = lucide(`<path d="M5 12h14"/><path d="M12 5v14"/>`)
	bdIChevron  = lucide(`<path d="m6 9 6 6 6-6"/>`)
	bdISettings = lucide(`<path d="M20 7h-9"/><path d="M14 17H5"/><circle cx="17" cy="17" r="3"/><circle cx="7" cy="7" r="3"/>`)
	bdIAlert    = lucide(`<circle cx="12" cy="12" r="10"/><line x1="12" x2="12" y1="8" y2="12"/><line x1="12" x2="12.01" y1="16" y2="16"/>`)
	bdICheck    = lucide(`<path d="M20 6 9 17l-5-5"/>`)
	bdIPlay     = lucide(`<polygon points="6 3 20 12 6 21 6 3"/>`)
	bdIChat     = lucide(`<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/>`)
	bdISendBack = lucide(`<polyline points="9 14 4 9 9 4"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/>`)
	bdITrash    = lucide(`<path d="M3 6h18"/><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/><line x1="10" x2="10" y1="11" y2="17"/><line x1="14" x2="14" y1="11" y2="17"/>`)
	bdIBot      = lucide(`<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>`)
	bdIFolder   = lucide(`<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"/>`)
)

type (
	bdDrag      struct{ id string }
	bdCardMatch struct{ id string }
	bdPressKey  struct{}
	bdChevKey   struct{}
)

func bdColumnTitle(col string) string {
	switch col {
	case "todo":
		return i18n.T("board.column.todo", "To do")
	case "doing":
		return i18n.T("board.column.doing", "In progress")
	case "review":
		return i18n.T("board.column.review", "Review")
	}
	return i18n.T("board.column.done", "Done")
}

// bdStatus is how a card's chat is doing, in words and as herdr's dot.
func bdStatus(cd *bdCard) (string, herdr.AgentStatus, bool) {
	if cd.Chat == nil {
		return "", "", false
	}
	switch cd.Chat.Status {
	case "working":
		return i18n.T("board.status.working", "Working"), herdr.StatusWorking, true
	case "blocked":
		return i18n.T("board.status.blocked", "Waits on you"), herdr.StatusBlocked, true
	case "done", "idle":
		return i18n.T("board.status.stopped", "Stopped"), herdr.StatusDone, true
	case "gone":
		return i18n.T("board.status.gone", "Chat closed"), herdr.StatusUnknown, true
	}
	return "", "", false
}

// bdStatusMark is the status's dot: the working matrix while it works.
func bdStatusMark(c *ui.Context, p *theme.Palette, status herdr.AgentStatus, id string) {
	if status == herdr.StatusWorking {
		hdsWorking(c, p.MutedForeground, 10)
		return
	}
	if status == herdr.StatusUnknown {
		ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Border(1, p.MutedForeground.Alpha(.6))
		return
	}
	hdsStatusDot(c, p, status, "bd:"+id)
}

// ---- the sidebar's entry ----

// bdEntry is Boards in the herdr sidebar's foot: shown once the server of
// the computer the sidebar shows has answered with boards (a remembered
// computer's own Alma, through the tunnel). It says whether it is there.
func (a *App) bdEntry(c *ui.Context, p *theme.Palette, sel hdsSel) bool {
	if !a.featOn(featBoards) { // features_shown.go
		return false
	}
	host := herdr.LocalHostID
	if sel.Host != nil {
		host = sel.Host.ID
	}
	st := a.bdUse(host)
	if !st.probed {
		a.bdProbeOf(st)
	}
	if !st.avail {
		return false
	}
	needs := 0
	for _, bd := range st.boards {
		needs += bd.Counts.NeedsYou
	}
	b := footIcon(c, p, "bd-entry", bdIKanban, i18n.T("board.title", "Boards"), a.cvRoute() == bdRoute, func() {
		if needs > 0 { // a card waits on you
			ui.Box(c.Key("needs")).Absolute().Top(4).Right(4).Size(5, 5).Radius(999).Background(hdsOrange500).PassThrough()
		}
	})
	if b.Clicked() {
		if id := bdBoardHere(st.boards, a.bdHere(st)); id != "" {
			a.bdSelectOf(st, id)
		}
		a.navigate(bdRoute)
	}
	return true
}

// bdNeedsCount is a small orange count of cards waiting on the person.
func bdNeedsCount(c *ui.Context, p *theme.Palette, n int) {
	ui.Box(c).Height(16.25).MinWidth(16.25).Padding(0, 4.875).Radius(8.125).Background(hdsOrange500).
		Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, strconv.Itoa(n)).FontSize(10).FontWeight(600).LineHeight(1).TextColor(ui.Hex("#ffffff"))
	})
}

// ---- the page ----

// bdPage is the main area on /agents/boards: the board's header and its
// four columns.
func (a *App) bdPage(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	a.hds.shownPane = "" // no conversation is open in the sidebar
	root := ui.Column(c.Key("bd-page")).Grow(1).MinHeight(0).FillWidth()
	if g3Mounted(root) && st.probed { // entered: catch up with what changed while away
		a.bdRefreshList()
		a.bdFetchBoard()
		a.bdSyncIssues(st, false) // and with its issues and project
	}
	if !st.probed {
		a.bdProbe()
	}
	root.Children(func() {
		switch {
		case !st.probed:
			hdsEmpty(c, p, nil, true, i18n.T("herdr.empty.connecting", "Connecting…"), "")
		case !st.avail:
			hdsEmpty(c, p, bdIKanban, false, i18n.T("board.unavailable", "Boards aren't available"), "")
		case len(st.boards) == 0:
			a.bdNoBoards(c, p)
		default:
			a.bdHeader(c, p)
			bdIssuesError(c, p, st.board())
			switch st.view {
			case "runs":
				a.bdRunsView(c, p, root.LayoutBounds().W)
			case "overview":
				a.bdOverviewView(c, p)
			default:
				a.bdColumns(c, p, root.LayoutBounds().W)
			}
		}
	})
	a.bdBoardDialog(c, p)
	a.bdDeleteBoardDialog(c, p)
	a.bdCardDialog(c, p)
	a.bdDeleteCardDialog(c, p)
	a.bdRunDiffDialog(c, p)
	a.bdLightbox(c, p) // bd_files.go: a card's image, over all of it
}

func (a *App) bdNoBoards(c *ui.Context, p *theme.Palette) {
	ui.Column(c.Key("bd-none")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(13).Padding(32).Children(func() {
		ui.Icon(c, bdIKanban).Size(22, 22).TextColor(p.MutedForeground.Alpha(0.7))
		ui.Text(c, i18n.T("board.empty.title", "Plan work for your agents")).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground)
		if g4Btn(c.Key("bd-new-first"), p, g4B{v: g4Primary, icon: bdIPlus, label: i18n.T("board.new", "New board")}).Clicked() {
			a.bdOpenNewBoard()
		}
	})
}

// bdHeader is the board's strip: the switcher with its name, and its
// settings.
func (a *App) bdHeader(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	bd := st.board()
	ui.Row(c.Key("bd-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5).PaddingStart(16).PaddingEnd(18).Children(func() {
		name := ""
		if bd != nil {
			name = bd.Name
		}
		sw := ui.ButtonBase(c.Key("bd-switch")).MinWidth(0).Shrink(1).Padding(3.25, 6.5).Gap(4.875).Radius(radiusMd).
			AlignItems(ui.Center).Label(i18n.T("board.switch", "Switch board"))
		if sw.Hovered() || st.switcher {
			sw.Background(p.Foreground.Alpha(.05))
		}
		sw.Transition(colorFade(hoverDuration))
		sw.Children(func() {
			ui.Text(c, name).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			rot := float32(0)
			if st.switcher {
				rot = 180
			}
			ic := ui.Icon(c, bdIChevron).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
			ic.Rotate(ic.AnimateWith(bdChevKey{}, rot, 180*time.Millisecond, bdEaseOut))
		})
		if sw.Clicked() {
			st.switcher = !st.switcher
		}
		a.bdSwitcher(c, p, sw)
		if bd != nil && bd.Parallel > 0 {
			z6Title(c, p, ui.Row(c.Key("bd-auto")).Shrink(0).Gap(4).AlignItems(ui.Center).Padding(0, 6.5).Height(20).Radius(10).
				Background(p.Foreground.Alpha(.05)), i18n.T("board.autoRunTip", "Starts the cards in To do by itself")).Children(func() {
				ui.Icon(c, bdIPlay).Size(8, 8).TextColor(p.MutedForeground)
				ui.Text(c, i18n.T("board.autoRunOn", "Auto-run")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			})
		}
		// Board | Runs segmented switch (zero new sidebar top-level items).
		ui.Row(c.Key("bd-view-seg")).Shrink(0).Height(24).Padding(2).Radius(7).Background(p.Foreground.Alpha(.05)).Gap(2).AlignItems(ui.Center).Children(func() {
			seg := func(id, label string, activeDot bool) {
				on := (id == "board" && (st.view == "" || st.view == "board")) || st.view == id
				sb := ui.ButtonBase(c.Key("bd-seg:"+id)).Height(20).Padding(0, 8).Radius(5).Gap(4).AlignItems(ui.Center).Label(label)
				fg := p.MutedForeground
				if on {
					sb.Background(p.Card).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .06))
					fg = p.Foreground
				} else if sb.Hovered() {
					fg = p.Foreground
				}
				sb.Children(func() {
					if activeDot {
						ui.Box(c).Size(5.5, 5.5).Radius(2.75).Background(bdKeptColor(p)).Shrink(0)
					}
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).NoWrap()
				})
				if sb.Clicked() {
					st.view = id
					if id == "runs" {
						a.bdFetchBoardRunsOf(st)
					}
				}
			}
			seg("board", i18n.T("board.view.board", "Board"), false)
			seg("runs", i18n.T("board.view.runs", "Runs"), st.runsOv != nil && st.runsOv.ActiveRuns > 0)
		})
		if len(st.boards) > 1 {
			onOv := st.view == "overview"
			ovb := ui.ButtonBase(c.Key("bd-ov-btn")).Height(24).Padding(0, 8).Radius(7).Gap(4).AlignItems(ui.Center).Label(i18n.T("board.overview.short", "All"))
			fg := p.MutedForeground
			if onOv {
				ovb.Background(p.Foreground.Alpha(.08))
				fg = p.Foreground
			} else if ovb.Hovered() {
				ovb.Background(p.Foreground.Alpha(.05))
				fg = p.Foreground
			}
			ovb.Children(func() {
				ui.Icon(c, bdILayers).Size(11, 11).TextColor(fg)
				ui.Text(c, i18n.T("board.overview.short", "All")).FontSize(textXs).TextColor(fg).NoWrap()
			})
			if ovb.Clicked() {
				if onOv {
					st.view = "board"
				} else {
					st.view = "overview"
					a.bdFetchOverviewOf(st)
				}
			}
		}
		ui.Spacer(c).Grow(1)
		g := ghostIcon{w: 26, radius: radiusMd, icon: 14, fg: p.MutedForeground, hoverFg: p.Foreground}
		if bd != nil && (bd.Issues != nil || bd.ProjectSync != nil) {
			tip := i18n.T("board.syncNow", "Sync issues now")
			if bd.Issues == nil {
				tip = i18n.T("board.syncProjectNow", "Sync with Project now")
			}
			sb := g.build(c.Key("bd-sync"), p, bdISync, tip)
			if st.syncing {
				sb.Opacity(.5)
			}
			if sb.Clicked() {
				a.bdSyncIssues(st, true)
			}
		}
		if bd != nil {
			gb := g.build(c.Key("bd-gather"), p, bdIBot, i18n.T("board.gather", "Sync from agents"))
			if st.gathering {
				gb.Opacity(.5)
			}
			if gb.Clicked() {
				a.bdGather(st)
			}
		}
		if g.build(c.Key("bd-settings"), p, bdISettings, i18n.T("board.settings", "Board settings")).Clicked() && bd != nil {
			a.bdOpenSettings()
		}
	})
}

// bdSwitcher is the switcher's popover: every board, then New board.
func (a *App) bdSwitcher(c *ui.Context, p *theme.Palette, anchor ui.Element) {
	st := a.bdSt()
	hdsPopover(c, p, anchor, &st.switcher, &st.switcherPres, 240, false, func() {
		for _, bd := range st.boards {
			bd := bd
			it := hdsPopItem(c, p, "bd-sw:"+bd.ID, nil, bd.Name, p.Foreground, false)
			it.Children(func() {
				if bd.Counts.NeedsYou > 0 {
					bdNeedsCount(c, p, bd.Counts.NeedsYou)
				}
				if bd.ID == st.boardID {
					ui.Icon(c, bdICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
				}
			})
			if it.Clicked() {
				st.switcher = false
				a.bdSelect(bd.ID)
			}
		}
		hdsPopSep(c, p)
		if hdsPopItem(c, p, "bd-sw-new", bdIPlus, i18n.T("board.new", "New board"), p.Foreground, false).Clicked() {
			st.switcher = false
			a.bdOpenNewBoard()
		}
	})
}

// bdColumns lays the four columns side by side, sharing the width, and
// scrolls them sideways once they reach their narrowest.
func (a *App) bdColumns(c *ui.Context, p *theme.Palette, pageW float32) {
	st := a.bdSt()
	const padX = 14
	w := float32(bdColMinW)
	if pageW > 0 {
		w = max(w, (pageW-2*padX-3*bdColGap)/4)
	}
	if st.rects == nil {
		st.rects = map[string]bdRect{}
	}
	over, overIdx := "", 0
	ui.ScrollHorizontal(c.Key("bd-cols")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Row(c.Key("bd-cols-in")).FillHeight().Gap(bdColGap).Padding(2, padX, 14, padX).AlignItems(ui.Stretch).Children(func() {
			for _, col := range bdColumns {
				if o, i, ok := a.bdColumn(c, p, col, w); ok {
					over, overIdx = o, i
				}
			}
		})
	})
	if over != st.overCol || overIdx != st.overIdx {
		st.overCol, st.overIdx = over, overIdx
		c.Invalidate()
	}
}

// bdSlot is where a card dragged to window y would land in col: its
// index among the column's other cards.
func (st *bdState) slot(col, dragged string, y float32) int {
	n := 0
	for _, cd := range st.column(col) {
		if cd.ID == dragged {
			continue
		}
		r, ok := st.rects[cd.ID]
		if ok && y > r.y+r.h/2 {
			n++
		}
	}
	return n
}

// bdColumn is one column: its title and count, its cards, and in To do
// the card composer. It reports where a card dragged over it would land.
func (a *App) bdColumn(c *ui.Context, p *theme.Palette, col string, w float32) (string, int, bool) {
	st := a.bdSt()
	el := ui.Column(c.Key("bd-col:"+col)).Width(w).Shrink(0).MinHeight(0).Radius(10).Padding(0, 6, 6, 6)
	if d, ok := ui.Drop[bdDrag](el); ok {
		_, py, _ := el.PointerPosition()
		a.bdMove(d.id, col, st.slot(col, d.id, el.LayoutBounds().Y+py))
		st.overCol, st.dropped = "", d.id
		c.Invalidate()
	}
	cards := st.column(col)
	bg := p.Foreground.Alpha(0.028)
	if p.Dark {
		bg = p.Foreground.Alpha(0.035)
	}
	dragged, dragging := ui.DraggedValue[bdDrag](c)
	v, hovering := ui.DragOver[bdDrag](el)
	idx := 0
	if hovering {
		_, py, _ := el.PointerPosition()
		idx = st.slot(col, v.id, el.LayoutBounds().Y+py)
		bg = p.Foreground.Alpha(0.055)
	}
	el.Background(bg).Transition(colorFade(120 * time.Millisecond))
	// Where the dragged card sits now, so a drop back in place shows no line.
	cur := -1
	if dragging {
		k := 0
		for _, cd := range cards {
			if cd.ID == dragged.id {
				cur = k
			}
			if cd.ID != dragged.id {
				k++
			}
		}
	}
	line := hovering && !(cur >= 0 && cur == idx)
	el.Children(func() {
		ui.Row(c).Height(34).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 6).Children(func() {
			ui.Text(c, bdColumnTitle(col)).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground.Alpha(.85)).NoWrap()
			if len(cards) > 0 {
				ui.Text(c, strconv.Itoa(len(cards))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			}
		})
		ui.Scroll(c.Key("cards")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c.Key("cards-in")).FillWidth().Gap(bdCardGap).Padding(0, 0, 2, 0).Children(func() {
				k := 0
				for i := range cards {
					cd := &cards[i]
					if line && k == idx && cd.ID != dragged.id {
						bdDropLine(c, p)
					}
					a.bdCardTile(c, p, cd)
					if cd.ID != dragged.id {
						k++
					}
				}
				if line && k == idx {
					bdDropLine(c, p)
				}
				if col == "todo" {
					a.bdAddCard(c, p)
				}
			})
		})
	})
	return col, idx, hovering
}

// bdDropLine marks where the card lands: it takes no room (its margins
// give back its height and the gap it adds).
func bdDropLine(c *ui.Context, p *theme.Palette) {
	m := -(float32(bdCardGap) + 2) / 2
	ui.Box(c.Key("bd-line")).Height(2).FillWidth().Margin(m, 2, m, 2).Radius(1).Background(p.Primary.Alpha(.7)).PassThrough()
}

// bdCardTile is a card on the board: its title, the chat's status, and
// what needs the person.
func (a *App) bdCardTile(c *ui.Context, p *theme.Palette, cd *bdCard) {
	st := a.bdSt()
	b := ui.ButtonBase(c.Key("bd-card:"+cd.ID)).FillWidth().Shrink(0).Column().Gap(6.5).Padding(9.75, 11.375).Radius(9).
		AlignItems(ui.Stretch).Label(cd.Title)
	b.Drag(bdDrag{cd.ID})
	b.ContextMenu(func(m *ui.Menu) { a.bdCardMenu(m, st, cd.ID) })
	if st.dropped == cd.ID && cd.Column != "" {
		st.dropped = "" // shown in its new place this frame, from the next one it moves again
	} else if !b.Dragging() {
		b.Transition(ui.ElementTransition{Duration: bdMoveDur, Ease: bdEaseInOut, Position: true, Match: bdCardMatch{cd.ID},
			Enter: &ui.Motion{Opacity: 0, Scale: .97}, Exit: &ui.Motion{Opacity: 0, Scale: .97}})
	}
	bg, edge := p.Background, p.Border.Alpha(.8)
	if p.Dark {
		bg, edge = p.Foreground.Alpha(.06), p.Foreground.Alpha(.07)
	}
	if b.Hovered() && !b.Dragging() {
		edge = p.Foreground.Alpha(.18)
	}
	if cd.NeedsYou {
		edge = hdsOrange500.Alpha(.55)
	}
	b.Background(bg).Border(1, edge).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .04))
	if b.Dragging() {
		b.Opacity(.35)
	}
	sc := float32(1)
	if b.Pressed() && !b.Dragging() {
		sc = .98
	}
	if sc = b.AnimateWith(bdPressKey{}, sc, bdPressDur, bdEaseOut); sc != 1 {
		b.TransformOrigin(.5, .5).Scale(sc, sc)
	}
	lb := b.LayoutBounds()
	st.rects[cd.ID] = bdRect{lb.Y, lb.H}
	b.Children(func() {
		if cd.NeedsYou {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Shrink(0).Padding(0, 6.5).Height(18).Radius(9).Background(hdsOrange500.Alpha(.14)).
				AlignSelf(ui.Start).Children(func() {
				hdsStatusDot(c, p, herdr.StatusBlocked, "bdn:"+cd.ID)
				ui.Text(c, i18n.T("board.needsYou", "Needs you")).FontSize(textXs).LineHeight(lhXs).FontWeight(600).TextColor(hdsOrange500).NoWrap()
			})
		}
		if ch := cd.Chat; ch != nil && ch.PaneID != "" && ch.Status != "gone" {
			// A card at work opens its chat in one click; the card itself, its details.
			ui.Row(c).Gap(4.875).AlignItems(ui.Start).Children(func() {
				ui.Text(c, cd.Title).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(3).Ellipsis("…")
				g := ghostIcon{w: 22, radius: 6, icon: 12, fg: p.MutedForeground, hoverFg: p.Foreground}
				ob := g.build(c.Key("bd-card-chat"), p, bdIChat, i18n.T("board.openChat", "Open chat"))
				ob.Margin(-2.5, -5, -2.5, 0)
				if ob.Clicked() {
					st.detail = ""
					a.hdsOpenPane(st.host, ch.PaneID) // on the computer the board lives on
				}
			})
		} else {
			ui.Text(c, cd.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(3).Ellipsis("…")
		}
		if cd.Error != "" {
			ui.Row(c).Gap(4.875).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, bdIAlert).Size(11, 11).Margin(1.5, 0, 0, 0).Shrink(0).TextColor(p.Destructive)
				ui.Text(c, cd.Error).Grow(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).TextAlign(ui.Start).MaxLines(2).Ellipsis("…")
			})
		}
		a.bdTileFiles(c, p, cd) // bd_files.go
		// Live tool-level progress on active doing cards (#252).
		if cd.Column == "doing" && cd.Chat != nil && cd.Chat.Progress != nil && cd.Chat.Progress.Tool != "" {
			pl := cd.Chat.Progress.Tool
			if cd.Chat.Progress.Target != "" {
				pl += " · " + cd.Chat.Progress.Target
			}
			ui.Text(c, pl).Font(theme.FontMono).FontSize(10.5).LineHeight(1.3).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		}
		// Compact Autopilot Run pill when this card has a run.
		if rs := cd.RunSummary; rs != nil {
			rb := ui.ButtonBase(c.Key("bd-card-run:"+cd.ID)).AlignSelf(ui.Start).Height(20).Padding(0, 7).Radius(6).Gap(5).AlignItems(ui.Center).
				Background(p.Secondary).Border(1, p.Border.Alpha(.65)).Label("Run")
			rb.Children(func() {
				dotCol := p.MutedForeground
				if rs.Status == "running" || rs.Status == "completed" {
					dotCol = bdKeptColor(p)
				} else if rs.Status == "needs_you" {
					dotCol = hdsOrange500
				}
				ui.Box(c).Size(5.5, 5.5).Radius(2.75).Background(dotCol).Shrink(0)
				txt := fmt.Sprintf("%d/%d %s", rs.KeptCount, rs.TotalAttempts, i18n.T("board.runs.kept", "kept"))
				if rs.MetricName != "" && rs.BestMetric != nil {
					txt += " · " + bdFormatMetricVal(*rs.BestMetric, rs.MetricUnit)
				}
				ui.Text(c, txt).FontSize(10.5).LineHeight(1).TextColor(p.SecondaryFg).FontFeatures("tnum").NoWrap()
			})
			if rb.Clicked() {
				a.bdOpenCardRuns(st, cd.ID)
			}
		}
		if cd.Column == "review" && cd.LastReply != "" {
			ui.Text(c, bdPlain(cd.LastReply)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start).MaxLines(2).Ellipsis("…")
		}
		label, status, ok := bdStatus(cd)
		ok = ok && !cd.NeedsYou
		if ok || cd.Issue != nil {
			ui.Row(c).Gap(5.5).AlignItems(ui.Center).Children(func() {
				if ok {
					bdStatusMark(c, p, status, cd.ID)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
				}
				ui.Box(c).Grow(1)
				bdIssueLink(c, p, "bd-card-issue", cd.Issue, textXs)
			})
		}
	})
	if b.Clicked() {
		a.bdOpenCard(cd.ID)
	}
}

func bdOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ---- adding a card ----

// bdAddCard is To do's foot: "Add card", which opens a composer in place.
func (a *App) bdAddCard(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	f := &st.addForm
	if !st.adding {
		label := i18n.T("board.addCard", "Add card")
		b := ui.ButtonBase(c.Key("bd-add")).FillWidth().Height(30).Gap(6).Padding(0, 6).Radius(7).AlignItems(ui.Center).Label(label)
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(p.Foreground.Alpha(.05))
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, bdIPlus).Size(13, 13).TextColor(fg)
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
		})
		// N opens it from anywhere on the board (as Trello), when nothing
		// is being typed into and no dialog is up (Discord: edc).
		if b.Clicked() || (!c.TextFocused() && !a.pal.open && !st.newBoard && !st.settings && !st.switcher && st.detail == "" && c.Shortcut(0, ui.KeyN)) {
			st.adding = true
			*f = bdForm{}
		}
		return
	}
	box := ui.Column(c.Key("bd-compose")).FillWidth().Gap(6.5).Padding(8).Radius(9).Background(p.Background).Border(1, p.Border).
		Transition(ui.ElementTransition{Duration: 180 * time.Millisecond, Ease: bdEaseOut, Enter: &ui.Motion{Opacity: 0, Y: -4}})
	if p.Dark {
		box.Background(p.Foreground.Alpha(.06)).Border(1, p.Foreground.Alpha(.1))
	}
	submit := func() {
		title := strings.TrimSpace(f.name)
		if !bdCanAdd(f) {
			return
		}
		// No title, only details: the server names the card from them
		// (its tool model, else their first line).
		body := map[string]any{}
		if title != "" {
			body["title"] = title
		}
		if ids := f.staged(); len(ids) > 0 {
			body["attach"] = ids
		}
		if s := strings.TrimSpace(f.body); s != "" {
			body["body"] = s
		}
		bdPutPlace(body, f.place)
		if f.agent != "" {
			body["agent"] = f.agent
		}
		if model := strings.TrimSpace(f.model); model != "" {
			body["model"] = model
		}
		if effort := strings.TrimSpace(f.effort); effort != "" {
			body["reasoningEffort"] = effort
		}
		f.busy = true
		a.bdMutate(http.MethodPost, bdPath(st.boardID, "cards"), body, func(_ *bdCard, _ string, err error) {
			f.busy = false
			if err != nil {
				f.err = err.Error()
				return
			}
			adv, place, agent, model, effort := f.adv, f.place, f.agent, f.model, f.effort
			*f = bdForm{adv: adv, place: place, agent: agent, model: model, effort: effort} // the next card goes to the same place
			a.bdClampEffort(st, f, true)
			f.err = ""
			st.adding = true
		})
	}
	cancel := func() { st.adding = false }
	if box.Shortcut(0, ui.KeyEscape) { // anywhere in the composer
		cancel()
	}
	// Files: dropped on the composer, pasted into it, or picked.
	bdDropRing(box, p, box.FileDragOver())
	if paths := box.DroppedFiles(); len(paths) > 0 {
		a.bdAddFiles(st, f, bdPathFiles(paths), 0, nil)
	}
	paste := func(string) bool { return a.bdPaste(st, f, 0, nil) }
	box.Children(func() {
		in := g3Input(c.Key("bd-add-title"), p, &f.name, i18n.T("board.cardTitle", "Title"))
		in.OnPaste(paste)
		if g3Mounted(box) {
			in.Focus()
		}
		if in.Submitted() {
			submit()
		}
		ta := g3Textarea(c.Key("bd-add-body"), p, &f.body, i18n.T("board.cardBody", "Details"), 6)
		ta.OnPaste(paste)
		ta.OnTextKey(func(k ui.TextKey) bool { // Cmd/Ctrl+Enter adds it
			if k.Key == ui.KeyEnter && (k.Mods&ui.Cmd != 0 || k.Mods&ui.Ctrl != 0) {
				f.body = k.Text()
				submit()
				return true
			}
			return false
		})
		a.bdComposerFiles(c, p, f)
		a.bdAdvanced(c, p, "bd-add-adv", &f.adv, func() {
			a.bdPlaceField(c, p, "bd-add-place", f, true)
			prevAgent := f.agent
			bdAgentChips(c, p, "bd-add-agent", &f.agent, a.bdInstalled(f, true))
			if f.agent != prevAgent {
				a.bdClampEffort(st, f, true)
			}
			a.bdModelField(c, p, "bd-add-model", f, true)
			a.bdEffortField(c, p, "bd-add-effort", f, true)
		})
		if f.err != "" {
			g4Xs(c, f.err, p.Destructive)
		}
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			if g4Btn(c.Key("bd-add-ok"), p, g4B{v: g4Primary, sm: true, label: i18n.T("board.addCard", "Add card"), spin: f.busy,
				disabled: !bdCanAdd(f)}).Clicked() {
				submit()
			}
			if g4Btn(c.Key("bd-add-cancel"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("bd-add-file"), p, g4B{v: g4Ghost, sm: true, icon: bdIClip, iconSize: 13, iconOnly: true, fg: p.MutedForeground,
				tip: i18n.T("board.files.add", "Add files")}).Clicked() {
				a.bdPickFiles(func(paths []string) { a.bdAddFiles(st, f, bdPathFiles(paths), 0, nil) })
			}
		})
	})
}

// bdCanAdd is whether the composer can add its card: a title, or details
// for the server to name it from, and no file still going up.
func bdCanAdd(f *bdForm) bool {
	return (strings.TrimSpace(f.name) != "" || strings.TrimSpace(f.body) != "") && !f.busy && !f.uploading()
}

// ---- form pieces ----

// bdAdvanced is a folded Advanced section: its rows show once unfolded.
func (a *App) bdAdvanced(c *ui.Context, p *theme.Palette, key string, open *bool, fn func()) {
	ui.Column(c.Key(key)).FillWidth().Gap(8).Children(func() {
		label := i18n.T("settings.advanced.title", "Advanced")
		b := ui.ButtonBase(c.Key("fold")).AlignSelf(ui.Start).Height(20).Gap(3.25).Padding(0, 2).Radius(radiusSm).AlignItems(ui.Center).Label(label)
		fg := p.MutedForeground
		if b.Hovered() {
			fg = p.Foreground
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).NoWrap()
			rot := float32(-90)
			if *open {
				rot = 0
			}
			ic := ui.Icon(c, bdIChevron).Size(10, 10).TextColor(fg)
			ic.Rotate(ic.AnimateWith(bdChevKey{}, rot, 150*time.Millisecond, bdEaseOut))
		})
		if b.Clicked() {
			*open = !*open
		}
		if *open {
			ui.Column(c.Key("rows")).FillWidth().Gap(10).
				Transition(ui.ElementTransition{Duration: 180 * time.Millisecond, Ease: bdEaseOut,
					Enter: &ui.Motion{Opacity: 0, Collapse: true}, Exit: &ui.Motion{Opacity: 0, Collapse: true}}).
				Children(fn)
		}
	})
}

// bdFieldLabel is a form row's label.
func bdFieldLabel(c *ui.Context, p *theme.Palette, s string) {
	g4Text(c, s, textXs, 13, 500, p.Foreground)
}

// bdPlaceField is "Workspace or folder": a Select of the herdr workspaces
// on the board's computer, then the folders its chats run in, then (on
// this computer) Choose folder…. A card's empty value is the board's place.
func (a *App) bdPlaceControl(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool, width float32) {
	const pick = "\x01pick"
	st := a.bdSt()
	var snap herdr.Snapshot
	if a.hds.reg != nil {
		if s := a.hds.reg.Store(st.host); s != nil {
			snap = s.State().Snapshot
		}
	}
	var projects []string
	if st.host == herdr.LocalHostID {
		projects = a.bdProjectDirs()
	}
	items := bdPlaceItems(snap, f.place, card, projects)
	if st.host == herdr.LocalHostID {
		items = append(items, tcSelItem{value: pick, label: i18n.T("board.placePick", "Choose folder…"), mt: 3.25})
	}
	ph := i18n.T("board.placePh", "Choose a workspace")
	v, ok := tcSelect(c.Key(key), p, &f.placeSel, bdPlaceNow(snap, f.place), ph, width, items)
	if !ok {
		return
	}
	f.placeSel.open = false
	if v == pick {
		a.bdPickFolder(&f.place)
		return
	}
	f.place = v
}

func (a *App) bdPlaceField(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool) {
	ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.place", "Workspace or folder"))
		a.bdPlaceControl(c, p, "sel", f, card, -1)
	})
}

// bdPlaceNow is the place as the list has it: a workspace set by its name
// alone, or its id, is the open one it names.
func bdPlaceNow(snap herdr.Snapshot, place string) string {
	ws, folder, _ := bdPlace(place)
	if ws == "" || folder != "" {
		return place
	}
	var at *herdr.Workspace
	for i := range snap.Workspaces {
		w := &snap.Workspaces[i]
		if w.ID == ws {
			return bdSpacePlace(w.Label, w.Folder)
		}
		if w.Label != ws {
			continue
		}
		if at != nil && at.Folder != w.Folder {
			return place // two of that name: which one isn't known
		}
		at = w
	}
	if at == nil {
		return place
	}
	return bdSpacePlace(at.Label, at.Folder)
}

// bdPlaceItems lists the places: (for a card) the board's, the
// workspaces by name (and folder, when two share one), then the folders
// chats run in, busiest first. A value set elsewhere (the CLI, a closed
// workspace) stays listed.
func bdPlaceItems(snap herdr.Snapshot, cur string, card bool, projects []string) []tcSelItem {
	var items []tcSelItem
	if card {
		items = append(items, tcSelItem{value: "", label: i18n.T("board.placeBoard", "Same as the board")})
	}
	seen := map[string]bool{}
	var ws []tcSelItem
	for _, w := range snap.Workspaces {
		v := bdSpacePlace(w.Label, w.Folder)
		if w.Label == "" || seen[v] {
			continue
		}
		seen[v] = true
		ws = append(ws, tcSelItem{value: v, label: w.Label})
	}
	var dirs []tcSelItem
	for _, d := range hdsRecentFolders(snap) {
		seen[d] = true
		dirs = append(dirs, tcSelItem{value: d, label: herdr.ShortCwd(d)})
	}
	// Then the Alma projects', so the list is not empty without herdr.
	for _, d := range projects {
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, tcSelItem{value: d, label: herdr.ShortCwd(d)})
		}
	}
	if cur = bdPlaceNow(snap, strings.TrimSpace(cur)); cur != "" && !seen[cur] {
		if w, _, d := bdPlace(cur); w != "" {
			ws = append([]tcSelItem{{value: cur, label: w}}, ws...)
		} else {
			dirs = append([]tcSelItem{{value: d, label: herdr.ShortCwd(d)}}, dirs...)
		}
	}
	named := map[string]int{}
	for _, it := range ws {
		named[it.label]++
	}
	for i := range ws {
		if _, folder, _ := bdPlace(ws[i].value); folder != "" && named[ws[i].label] > 1 {
			ws[i].label += " · " + herdr.ShortCwd(folder)
		}
	}
	if len(ws) > 0 {
		items = append(items, tcSelItem{header: true, label: i18n.T("board.placeWorkspaces", "Workspaces"), mt: bdHeadGap(items)})
		items = append(items, ws...)
	}
	if len(dirs) > 0 {
		items = append(items, tcSelItem{header: true, label: i18n.T("board.placeFolders", "Folders"), mt: bdHeadGap(items)})
		items = append(items, dirs...)
	}
	return items
}

// bdHeadGap is a group label's top margin: none at the top of the list.
func bdHeadGap(items []tcSelItem) float32 {
	if len(items) == 0 {
		return 0
	}
	return 3.25
}

// bdPickFolder opens the native folder picker for v.
func (a *App) bdPickFolder(v *string) {
	if d1HdsPickHook != nil {
		if path := d1HdsPickHook(); path != "" {
			*v = path
		}
		return
	}
	if !bdPickReady() {
		return
	}
	win := a.win
	go func() {
		if path := bdPickDir(win); path != "" {
			a.update(func() { *v = path })
		}
	}()
}

// bdModelField is the model the agent starts on (its --model): empty is the
// agent's own default. Where the agent's computer lists its models
// (GET /api/herdr/models: Claude Code's aliases, Codex's catalog, pi's
// providers) it's a searchable list, which also takes a name as typed;
// elsewhere, and until the list comes, a text field (Discord: Lifesign).
// card: the agent left empty is the board's.
func bdEffectiveAgent(st *bdState, f *bdForm, card bool) string {
	if f.agent != "" {
		return f.agent
	}
	if card {
		if bd := st.board(); bd != nil {
			return bd.Agent
		}
	}
	return ""
}

func bdEffectiveModel(st *bdState, f *bdForm, card bool) string {
	if m := strings.TrimSpace(f.model); m != "" {
		return m
	}
	if card {
		if bd := st.board(); bd != nil && (f.agent == "" || f.agent == bd.Agent) {
			return bd.Model
		}
	}
	return ""
}

func (a *App) bdClampEffort(st *bdState, f *bdForm, card bool) {
	if f.effort == "" {
		f.effortPending = false
		return
	}
	agent := bdEffectiveAgent(st, f, card)
	launch, ok := a.bdAgentLaunch(st, a.bdPlaceCwd(f, card), agent)
	if !ok {
		f.effortPending = true
		return
	}
	f.effortPending = false
	if !slices.Contains(launch.EffortsFor(bdEffectiveModel(st, f, card)), f.effort) {
		f.effort = ""
	}
}

func (a *App) bdModelControl(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool, width float32) {
	T := i18n.T
	st := a.bdSt()
	agent := bdEffectiveAgent(st, f, card)
	models := a.bdAgentModels(st, a.bdPlaceCwd(f, card), agent)
	if len(models) == 0 {
		prev := f.model
		in := g3Input(c.Key(key+"-in"), p, &f.model, T("board.modelPh", "Default · e.g. opus"))
		if width > 0 {
			in.Width(width)
		}
		if card && f.model != prev {
			a.bdClampEffort(st, f, true)
		}
		return
	}
	if st.modelPick == nil {
		st.modelPick = map[string]*chModelPick{}
	}
	pk := st.modelPick[key]
	if pk == nil {
		pk = &chModelPick{}
		st.modelPick[key] = pk
	}
	wrap := ui.Box(c.Key(key + "-w"))
	if width > 0 {
		wrap.Width(width)
	} else {
		wrap.FillWidth()
	}
	wrap.Children(func() {
		a.agentModelSelect(c, p, key, pk, agent, f.model, models, func(v string) {
			f.model = v
			if card {
				a.bdClampEffort(st, f, true)
			}
		})
	})
}

func (a *App) bdAgentSelectControl(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool, width float32) {
	kinds := bdBoardKinds(a.bdInstalled(f, card), f.agent)
	defLabel := i18n.T("board.agentDefault", "Default")
	items := make([]tcSelItem, 0, len(kinds)+1)
	items = append(items, tcSelItem{value: "\x00default", label: defLabel})
	for _, k := range kinds {
		items = append(items, tcSelItem{value: string(k.Kind), label: k.Title})
	}
	cur := f.agent
	if cur == "" {
		cur = "\x00default"
	}
	v, ok := tcSelect(c.Key(key), p, &f.agentSel, cur, defLabel, width, items)
	if !ok {
		return
	}
	f.agentSel.open = false
	if v == "\x00default" {
		v = ""
	}
	f.agent = v
}

func (a *App) bdModelField(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool) {
	ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.model", "Model"))
		a.bdModelControl(c, p, key, f, card, 0)
	})
}

// agentModelSelect is a CLI agent's model list as a searchable picker that
// also takes a name as typed; value "" is the agent's own default. The
// board's cards and Legion's units share it.
func (a *App) agentModelSelect(c *ui.Context, p *theme.Palette, key string, pk *chModelPick, agent, value string, models []chModelOpt, choose func(string)) {
	T := i18n.T
	group := T("board.agentDefault", "Default")
	for _, k := range herdr.AgentKinds {
		if string(k.Kind) == agent && agent != "" {
			group = k.Title
		}
	}
	def := T("board.agentDefault", "Default")
	opts := []chModelOpt{{value: "", label: def, providerName: group}}
	known := false
	q := strings.ToLower(strings.TrimSpace(pk.search))
	shown := 0
	for _, m := range models {
		if m.value == value {
			known = true
		}
		// pi lists hundreds: the search narrows them, the list shows the first ones.
		if m.value != value && (shown >= bdModelsShown || !modelMatch(q, m.value, m.label)) {
			continue
		}
		shown++
		if m.providerName == "" {
			m.providerName = group
		}
		opts = append(opts, m)
	}
	typed := T("board.modelTyped", "Custom")
	if value != "" && !known {
		opts = append(opts, chModelOpt{value: value, label: value, providerName: typed})
	}
	if s := strings.TrimSpace(pk.search); s != "" && s != value && !slices.ContainsFunc(models, func(m chModelOpt) bool { return m.value == s }) {
		opts = append(opts, chModelOpt{value: s, label: s, providerName: typed})
	}
	display := def
	var picked *chModelOpt
	for i := range opts {
		if value != "" && opts[i].value == value {
			picked = &opts[i]
		}
	}
	if value != "" {
		display = value
		for _, m := range models {
			if m.value == value && m.label != "" {
				display = m.label
			}
		}
	}
	trig := mgPick(c, p, key+"-trigger", pickOpt{label: display, open: pk.open, empty: value == ""}).FillWidth()
	if trig.Clicked() {
		pk.open = !pk.open
		if pk.open {
			pk.search, pk.hi, pk.focused = "", 0, false
		}
	}
	a.modelTip(c, p, trig, key, picked, pk.open) // model_tip.go
	a.chModelPopover(c, p, pk, trig, opts, value, T("settings.agents.searchModels", "Search models…"), T("settings.agents.noModels", "No models found"), choose)
}

// bdEffortField picks an optional reasoning effort for a card's run: empty is
// the agent/model default. Supported levels come from GET /api/herdr/models'
// AgentLaunch for the effective agent+model; hidden when none are supported
// and no effort is currently set.
func (a *App) bdEffortField(c *ui.Context, p *theme.Palette, key string, f *bdForm, card bool) {
	st := a.bdSt()
	agent := bdEffectiveAgent(st, f, card)
	model := bdEffectiveModel(st, f, card)
	launch, ok := a.bdAgentLaunch(st, a.bdPlaceCwd(f, card), agent)
	var levels []string
	if ok {
		levels = launch.EffortsFor(model)
		if f.effortPending {
			f.effortPending = false
			if f.effort != "" && !slices.Contains(levels, f.effort) {
				f.effort = ""
			}
		}
	}
	if len(levels) == 0 && f.effort == "" {
		// An agent that takes a level on a model that takes none (pi's
		// "thinking no", its default model included) says so, so the row
		// isn't missing (Discord: Taichi94).
		if ok && len(launch.EffortArgs) > 0 && len(launch.Efforts) > 0 {
			if id := launch.StartModel(model); id != "" {
				ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
					bdFieldLabel(c, p, i18n.T("board.reasoningEffort", "Thinking effort"))
					g4Xs(c, i18n.T("board.reasoningEffortNone", "{{model}} takes no thinking effort", "model", launch.ModelName(id)), p.MutedForeground)
				})
			}
		}
		return
	}
	opts := make([]string, 0, len(levels)+2)
	opts = append(opts, "")
	opts = append(opts, levels...)
	if f.effort != "" && !slices.Contains(opts, f.effort) {
		opts = append(opts, f.effort)
	}
	ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.reasoningEffort", "Thinking effort"))
		effortChips(c, p, opts, f.effort, func(lv string) {
			f.effort = lv
			f.effortPending = false
		})
	})
}

// effortChips is a row of thinking efforts to pick from, "" first as the
// agent's default. The board's cards and Legion's units share it.
func effortChips(c *ui.Context, p *theme.Palette, opts []string, value string, choose func(string)) {
	ui.Row(c).FillWidth().Gap(4.875).Wrap().Children(func() {
		for _, lv := range opts {
			lv := lv
			title := i18n.T("board.reasoningEffortDefault", "Default")
			if lv != "" {
				title = hdsEffortName(lv)
			}
			on := value == lv
			b := ui.ButtonBase(c.Key("effort:"+lv)).Height(22.75).Padding(0, 8.125).Radius(radiusMd).AlignItems(ui.Center).Label(title)
			fg := p.MutedForeground
			if on {
				b.Border(1, p.Primary.Alpha(0.6)).Background(p.Primary.Alpha(0.1))
				fg = p.Foreground
			} else {
				b.Border(1, p.Border)
				if b.Hovered() {
					fg = p.Foreground
				}
			}
			b.Transition(colorFade(hoverDuration))
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			b.Children(func() {
				ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
			})
			if b.Clicked() {
				choose(lv)
			}
		}
	})
}

// bdModelsShown is how many of an agent's models the list shows before a search.
const bdModelsShown = 150

func bdModelOpts(models []herdr.AgentModelOption) []chModelOpt {
	opts := make([]chModelOpt, 0, len(models))
	for _, m := range models {
		label := m.Label
		if label == "" {
			label = m.ID
		}
		o := chModelOpt{value: m.ID, label: label, providerName: m.Group}
		if label != m.ID {
			o.modelID = m.ID
		}
		opts = append(opts, o)
	}
	return opts
}

// bdAgentModels is the models agent ("" = the computer's default agent)
// starts on in cwd, from the board's computer; nil while unknown or when it
// has no list. Asked once per folder and agent.
func (a *App) bdAgentModels(st *bdState, cwd, agent string) []chModelOpt {
	key := lgLaunchKey(cwd, agent)
	if m, ok := st.models[key]; ok {
		return m
	}
	if l, ok := st.launches[key]; ok {
		return bdModelOpts(l.Models)
	}
	if st.models == nil {
		st.models = map[string][]chModelOpt{}
	}
	st.models[key] = nil
	path := "/api/herdr/models?agent=" + url.QueryEscape(agent)
	if cwd != "" {
		path += "&cwd=" + url.QueryEscape(cwd)
	}
	go func() {
		var raw any
		if err := a.bdCall(st, "GET", path, nil, &raw); err != nil {
			a.update(func() { delete(st.models, key) })
			return
		}
		launch := herdr.ParseAgentLaunch(raw)
		opts := bdModelOpts(launch.Models)
		a.update(func() {
			if st.launches == nil {
				st.launches = map[string]herdr.AgentLaunch{}
			}
			st.launches[key] = launch
			st.models[key] = opts
		})
		// A list still loading or empty (a remote computer's agent CLI
		// slow to answer) is asked again, or the board kept no model
		// picker and no efforts for it (Discord: jym).
		if lgLaunchStale(launch) {
			time.Sleep(lgLaunchRetry)
			a.update(func() {
				delete(st.models, key)
				delete(st.launches, key)
			})
		}
	}()
	return nil
}

// bdAgentLaunch returns the full AgentLaunch options for agent in cwd on
// st's computer, triggering a fetch if not yet requested.
func (a *App) bdAgentLaunch(st *bdState, cwd, agent string) (herdr.AgentLaunch, bool) {
	key := lgLaunchKey(cwd, agent)
	if l, ok := st.launches[key]; ok {
		return l, true
	}
	if _, ok := st.models[key]; !ok {
		a.bdAgentModels(st, cwd, agent)
	}
	return herdr.AgentLaunch{}, false
}

// bdFormPlace is the place form f's agent would start in, a card's own or its
// board's: the workspace it names while it is open, else the folder or name.
func bdFormPlace(st *bdState, s *herdr.Store, f *bdForm, card bool) (string, herdr.Workspace) {
	place := f.place
	if card && place == "" {
		if bd := st.board(); bd != nil {
			place = bdPlaceOf(bd.Workspace, bd.SpaceDir, bd.Cwd)
		}
	}
	snap := s.State().Snapshot
	name, folder, cwd := bdPlace(bdPlaceNow(snap, place))
	if name == "" {
		return cwd, herdr.Workspace{}
	}
	for _, w := range snap.Workspaces {
		if w.Label == name && (folder == "" || w.Folder == folder) {
			return name, w
		}
	}
	if folder != "" {
		return folder, herdr.Workspace{}
	}
	return name, herdr.Workspace{}
}

// bdPlaceCwd is that place's folder, "" when it isn't known: one inside WSL
// has the distro's agents and models, not Windows' (Discord: jym).
func (a *App) bdPlaceCwd(f *bdForm, card bool) string {
	st := a.bdSt()
	if a.hds.reg == nil {
		return ""
	}
	s := a.hds.reg.Store(st.host)
	if s == nil {
		return ""
	}
	place, w := bdFormPlace(st, s, f, card)
	if w.ID != "" {
		return w.Folder
	}
	if strings.HasPrefix(place, "/") || strings.HasPrefix(place, `\\`) || len(place) > 2 && place[1] == ':' {
		return place
	}
	return ""
}

// bdInstalled is the agents installed where form f's agent would start:
// the place's computer, or the WSL distro a place on Windows is in. It
// asks again when the place changes; nil while unknown.
func (a *App) bdInstalled(f *bdForm, card bool) []herdr.AgentKind {
	st := a.bdSt()
	if a.hds.reg == nil {
		return nil
	}
	s := a.hds.reg.Store(st.host)
	if s == nil {
		return nil
	}
	place, w := bdFormPlace(st, s, f, card)
	ws := w.ID
	key := "ws:" + ws
	if ws == "" {
		key = "dir:" + place
	}
	if st.agentsFor != key {
		st.agentsFor = key
		if ws != "" {
			s.RefreshAgentsIn(ws)
		} else {
			s.RefreshAgentsAt(place)
		}
	}
	return s.State().Installed
}

// bdBoardKinds is the coding agents a board runs (all Herdr coding agents),
// narrowed to the ones installed when that is known (Discord: jym); the
// one already chosen stays.
func bdBoardKinds(installed []herdr.AgentKind, cur string) []herdr.AgentKindInfo {
	var all, have []herdr.AgentKindInfo
	for _, k := range herdr.AgentKinds {
		if k.Kind == "" {
			continue
		}
		all = append(all, k)
		if slices.Contains(installed, k.Kind) || string(k.Kind) == cur {
			have = append(have, k)
		}
	}
	if installed == nil || !slices.ContainsFunc(have, func(k herdr.AgentKindInfo) bool { return slices.Contains(installed, k.Kind) }) {
		return all
	}
	return have
}

// bdAgentChips picks the agent: the setting's (none), or one of the
// ones boards run that is installed there.
func bdAgentChips(c *ui.Context, p *theme.Palette, key string, v *string, installed []herdr.AgentKind) {
	ui.Column(c.Key(key)).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.agent", "Agent"))
		ui.Row(c).Gap(4.875).Wrap().Children(func() {
			kinds := append([]herdr.AgentKindInfo{{Kind: "", Title: i18n.T("board.agentDefault", "Default")}}, bdBoardKinds(installed, *v)...)
			for _, k := range kinds {
				k := k
				on := *v == string(k.Kind)
				b := ui.ButtonBase(c.Key("agent:"+string(k.Kind))).Height(22.75).Padding(0, 8.125).Radius(radiusMd).AlignItems(ui.Center).Label(k.Title)
				fg := p.MutedForeground
				if on {
					b.Border(1, p.Primary.Alpha(0.6)).Background(p.Primary.Alpha(0.1))
					fg = p.Foreground
				} else {
					b.Border(1, p.Border)
					if b.Hovered() {
						fg = p.Foreground
					}
				}
				b.Transition(colorFade(hoverDuration))
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Children(func() {
					ui.Text(c, k.Title).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
				})
				if b.Clicked() {
					*v = string(k.Kind)
				}
			}
		})
	})
}
