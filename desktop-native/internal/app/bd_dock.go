package app

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The board in the dock: this computer's board beside a chat, its cards
// dragged into the composer to fill it with what the card says, added from
// a field atop them, or run in the open Alma chat with their play button
// (Discord: Sloan).

const artTabBoard = "board"

// bdTextDrag is a card dragged out of the dock: what it fills a composer
// with.
type bdTextDrag struct{ id, text string }

type bdDockSwitchKey struct{}

// bdCardText is what a card puts in the composer: its title, then its
// details.
func bdCardText(cd *bdCard) string {
	t := strings.TrimSpace(cd.Title)
	if b := strings.TrimSpace(cd.Body); b != "" {
		if t != "" {
			t += "\n\n"
		}
		t += b
	}
	return t
}

// bdJoinText puts add after what the composer already holds, a blank line
// between.
func bdJoinText(cur, add string) string {
	if strings.TrimSpace(cur) == "" {
		return add
	}
	return strings.TrimRight(cur, " \t\n") + "\n\n" + add
}

// bdComposerDrop fills Alma's composer with a card dropped on it, and
// outlines it while one is over it. true when it took the drop.
func (a *App) bdComposerDrop(p *theme.Palette, form ui.Element, key string, fileOver bool, text *string) bool {
	if d, ok := ui.Drop[bdTextDrag](form); ok {
		if d.text == "" {
			return true
		}
		next := bdJoinText(a.draft[key], d.text)
		a.draft[key] = next
		*text = next // the composer writes its text back at the end
		k := key
		a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus = utf8.RuneCountInString(next), key, &k
		return true
	}
	if _, ok := ui.DragOver[bdTextDrag](form); ok && !fileOver {
		form.Border(1, p.Primary)
	}
	return false
}

// bdDockSt is this computer's boards, without making them the ones the
// sidebar shows.
func (a *App) bdDockSt() *bdState {
	if st := a.bd.by[herdr.LocalHostID]; st != nil {
		return st
	}
	cur := a.bd.cur
	st := a.bdUse(herdr.LocalHostID)
	if cur != nil {
		a.bd.cur = cur
	}
	return st
}

// artBoardFrame works out whether an Alma chat's dock shows Boards: only
// when the chat's project has a board — its own, or the one last picked
// there. Every Alma chat showed this computer's boards, which are the
// coding agents' work, and a herdr board beside an Alma chat read as the
// wrong place to work it (Discord: Lifesign). A herdr chat always shows
// them.
func (a *App) artBoardFrame() {
	s := a.artS()
	if s.hd || !s.open {
		return
	}
	h := a.bdDockHere(s)
	if h.ws == "" && h.cwd == "" {
		s.boardVisible, s.boardKey = false, ""
		return
	}
	st := a.bdDockSt()
	if !st.probed {
		a.bdProbeOf(st)
		s.boardVisible = false
		return
	}
	scope := bdDockScope(false, h)
	key := scope + "\x00" + strconv.Itoa(len(st.boards))
	if key == s.boardKey {
		return
	}
	s.boardKey = key
	var remembered string
	artPrefGet(bdDockPrefKey(scope), &remembered)
	s.boardVisible = bdDockPick(st.boards, remembered, h) != ""
}

// artBoardTab is the dock's Boards tab: the board's switcher, and its
// cards by column, each one dragged into the composer.
func (a *App) artBoardTab(c *ui.Context, p *theme.Palette, s *artState) {
	st := a.bdDockSt()
	if !st.probed {
		a.bdProbeOf(st)
	}
	root := ui.Column(c.Key("art-board")).Grow(1).FillWidth().MinHeight(0)
	if g3Mounted(root) && st.probed { // shown again: catch up
		a.bdRefreshListOf(st)
		a.bdFetchBoardOf(st)
	}
	a.bdDockFollow(st, s)
	root.Children(func() {
		switch {
		case !st.probed:
			hdsEmpty(c, p, nil, true, i18n.T("herdr.empty.connecting", "Connecting…"), "")
		case !st.avail:
			hdsEmpty(c, p, bdIKanban, false, i18n.T("board.unavailable", "Boards aren't available"), "")
		case len(st.boards) == 0:
			a.bdDockEmpty(c, p, s, st)
		case st.dockNone: // boards, none of them this chat's
			a.bdDockHeader(c, p, st)
			a.bdDockEmpty(c, p, s, st)
		default:
			a.bdDockHeader(c, p, st)
			a.bdDockCards(c, p, st)
		}
	})
	if a.cvRoute() != bdRoute { // the board page has these already
		a.bdDockWith(st, func() {
			a.bdCardDialog(c, p)
			a.bdDeleteCardDialog(c, p)
			a.bdLightbox(c, p)
		})
	}
}

// bdDockEmpty is the dock with no board for its chat: New board, its place
// the chat's workspace or folder.
func (a *App) bdDockEmpty(c *ui.Context, p *theme.Palette, s *artState, st *bdState) {
	ui.Column(c.Key("bd-dock-none")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(13).Padding(24).Children(func() {
		ui.Icon(c, bdIKanban).Size(20, 20).TextColor(p.MutedForeground.Alpha(0.7))
		ui.Text(c, i18n.T("board.empty.title", "Plan work for your agents")).FontSize(13).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground)
		if g4Btn(c.Key("bd-dock-new"), p, g4B{v: g4Primary, icon: bdIPlus, label: i18n.T("board.new", "New board")}).Clicked() {
			place := a.bdDockHere(s).place() // read before the route leaves the chat
			a.bdDockOpenPage("")
			a.bdOpenNewBoard()
			if place != "" {
				st.form.place = place
			}
		}
	})
}

// bdDockOpenPage opens the board page on this computer's boards, on card
// id's details when one is given.
func (a *App) bdDockOpenPage(id string) {
	st := a.bdUse(herdr.LocalHostID)
	a.navigate(bdRoute)
	if id != "" && st.card(id) != nil {
		a.bdOpenCard(id)
	}
}

// bdDockHere is where the dock's chat is: a herdr chat's own pane, the one
// the dock belongs to; an Alma chat's own project — never the herdr
// conversation last shown, which made every Alma chat show the board of
// whatever herdr pane was open last (Discord: Sloan).
func (a *App) bdDockHere(s *artState) bdHereAt {
	if s.hd {
		return a.bdDockHereHd()
	}
	if ws := a.threadProjectWS(a.current); ws != nil && ws.RemoteHostID == nil {
		return bdHereAt{ws: ws.Name, dir: ws.Path, cwd: ws.Path}
	}
	return bdHereAt{}
}

// bdDockHereHd is the herdr chat the dock is beside: the pane the dock
// belongs to (hdcSelection), not bdHere's pane last seen live on this
// computer, which stayed on the conversation before for one not listed
// yet and never moved for one on another computer, so the dock kept the
// board of the workspace before (X: @JonahFu).
func (a *App) bdDockHereHd() bdHereAt {
	sel := a.hdcSelection()
	if sel == nil {
		return bdHereAt{}
	}
	var snap herdr.Snapshot
	if sel.Store != nil {
		snap = sel.Store.State().Snapshot
	}
	return bdPaneHere(snap, sel.HostID, sel.Raw)
}

// bdPaneHere is where a herdr pane is: its workspace's name and its
// folder. A pane on another computer is keyed by that computer too, and
// its folders, which are there, are left out.
func bdPaneHere(snap herdr.Snapshot, host string, pn herdr.Pane) bdHereAt {
	h := bdHereAt{cwd: pn.Cwd}
	if w := snap.SpaceOf(pn.WorkspaceID); w != nil {
		h.ws, h.dir = w.Label, w.Folder
	}
	if host != "" && host != herdr.LocalHostID {
		h.host, h.dir, h.cwd = host, "", ""
	}
	return h
}

// bdDockScope keys the board the dock remembers: one per Alma project,
// one per herdr workspace, Alma's and herdr's apart.
func bdDockScope(hd bool, h bdHereAt) string {
	k := "alma:"
	if hd {
		k = "herdr:"
	}
	if h.host != "" {
		k += "host:" + h.host + ":"
	}
	if h.ws != "" {
		return k + "ws:" + h.ws
	}
	if d := bdCleanDir(h.cwd); d != "" {
		return k + "dir:" + d
	}
	return k
}

func bdDockPrefKey(scope string) string { return "alma.board.dock." + scope }

// bdDockPick is the board the dock shows for a chat: the one last picked
// there, else the one whose place is that project, else "" (none: the
// dock says so, rather than keep the board of the chat before). One picked
// for another project of the same name is not this one's.
func bdDockPick(boards []bdBoard, remembered string, h bdHereAt) string {
	if remembered != "" {
		for _, bd := range boards {
			if bd.ID == remembered && !bdOther(bd, h) {
				return remembered
			}
		}
	}
	return bdBoardHere(boards, h)
}

// bdDockFollow puts the dock on the board of the chat it is beside, each
// time it moves to another project or between Alma and herdr, or the
// boards first arrive. With none there the dock shows none: it kept the
// board of the workspace before, which read as this one's (X: @JonahFu).
func (a *App) bdDockFollow(st *bdState, s *artState) {
	if id := st.dockFollow(s.hd, a.bdDockHere(s), bdDockRecall); id != "" && id != st.boardID {
		a.bdSelectOf(st, id)
	}
}

func bdDockRecall(scope string) string {
	var id string
	artPrefGet(bdDockPrefKey(scope), &id)
	return id
}

// dockFollow works out the dock's board for a chat at h, when its scope or
// the boards changed: the board to show, "" with dockNone set when the
// chat has none, "" as well when nothing changed.
func (st *bdState) dockFollow(hd bool, h bdHereAt, recall func(scope string) string) string {
	if !st.probed || len(st.boards) == 0 {
		return ""
	}
	scope := bdDockScope(hd, h)
	if scope == st.dockScope && st.dockFollowN == len(st.boards) {
		return ""
	}
	st.dockScope, st.dockFollowN = scope, len(st.boards)
	id := bdDockPick(st.boards, recall(scope), h)
	st.dockNone = id == ""
	return id
}

func (a *App) bdDockHeader(c *ui.Context, p *theme.Palette, st *bdState) {
	bd := st.board()
	ui.Row(c.Key("bd-dock-head")).Height(36).Shrink(0).AlignItems(ui.Center).Gap(6).Padding(0, 8, 0, 8).Children(func() {
		name, nameFg := "", p.Foreground
		if bd != nil && !st.dockNone {
			name = bd.Name
		} else {
			name, nameFg = i18n.T("board.switch", "Switch board"), p.MutedForeground
		}
		sw := ui.ButtonBase(c.Key("bd-dock-switch")).MinWidth(0).Shrink(1).Padding(3.25, 6.5).Gap(4.875).Radius(radiusMd).
			AlignItems(ui.Center).Label(i18n.T("board.switch", "Switch board"))
		if sw.Hovered() || st.dockSwitcher {
			sw.Background(p.Foreground.Alpha(.05))
		}
		sw.Transition(colorFade(hoverDuration))
		sw.Children(func() {
			ui.Text(c, name).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(nameFg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			rot := float32(0)
			if st.dockSwitcher {
				rot = 180
			}
			ic := ui.Icon(c, bdIChevron).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
			ic.Rotate(ic.AnimateWith(bdDockSwitchKey{}, rot, 180*time.Millisecond, bdEaseOut))
		})
		if sw.Clicked() {
			st.dockSwitcher = !st.dockSwitcher
		}
		hdsPopover(c, p, sw, &st.dockSwitcher, &st.dockSwitcherPres, 220, false, func() {
			for _, b := range st.boards {
				b := b
				it := hdsPopItem(c, p, "bd-dsw:"+b.ID, nil, b.Name, p.Foreground, false)
				it.Children(func() {
					if b.Counts.NeedsYou > 0 {
						bdNeedsCount(c, p, b.Counts.NeedsYou)
					}
					if b.ID == st.boardID && !st.dockNone {
						ui.Icon(c, bdICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
					}
				})
				if it.Clicked() {
					st.dockSwitcher, st.dockNone = false, false
					a.bdSelectOf(st, b.ID)
					if st.dockScope != "" {
						artPrefSet(bdDockPrefKey(st.dockScope), b.ID)
					}
				}
			}
		})
		ui.Spacer(c).Grow(1)
		g := ghostIcon{w: 26, radius: radiusMd, icon: 14, fg: p.MutedForeground, hoverFg: p.Foreground}
		if g.build(c.Key("bd-dock-open"), p, bdIKanban, i18n.T("board.title", "Boards")).Clicked() {
			a.bdDockOpenPage("")
		}
	})
}

// bdDockCards is the board's cards, a column after another; empty
// columns are left out.
func (a *App) bdDockCards(c *ui.Context, p *theme.Palette, st *bdState) {
	ui.Scroll(c.Key("bd-dock-cards")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c.Key("bd-dock-in")).FillWidth().Gap(4).Padding(0, 10, 12, 10).Children(func() {
			a.bdDockAdd(c, p, st)
			shown := false
			for _, col := range bdColumns {
				cards := st.column(col)
				if len(cards) == 0 {
					continue
				}
				shown = true
				ui.Row(c.Key("bd-dock-col:"+col)).Height(28).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(4, 2, 0, 2).Children(func() {
					ui.Text(c, bdColumnTitle(col)).FontSize(textXs).LineHeight(lhXs).FontWeight(600).TextColor(p.MutedForeground).NoWrap()
					ui.Text(c, strconv.Itoa(len(cards))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.7)).NoWrap()
				})
				for i := range cards {
					a.bdDockTile(c, p, st, &cards[i])
				}
			}
			if !shown {
				ui.Text(c, i18n.T("board.empty.title", "Plan work for your agents")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).Padding(24, 4).FillWidth().TextAlign(ui.Center)
			}
		})
	})
}

// bdDockTile is a card in the dock: dragged, it fills the composer it is
// dropped on; clicked, it switches the chat beside it to the card's own
// chat when it has one (the open one is marked), else opens its details.
// A card in Review is accepted or sent back from here, as on the board
// (Discord: edc, "右侧看板每一行能不能加点击切换左侧对话").
func (a *App) bdDockTile(c *ui.Context, p *theme.Palette, st *bdState, cd *bdCard) {
	b := ui.ButtonBase(c.Key("bd-dock-card:"+cd.ID)).FillWidth().Shrink(0).Column().Gap(4).Padding(7.5, 9.75).Radius(8).
		AlignItems(ui.Stretch).Label(cd.Title)
	b.Drag(bdTextDrag{cd.ID, bdCardText(cd)})
	b.ContextMenu(func(m *ui.Menu) { a.bdCardMenu(m, st, cd.ID) })
	bg, edge := p.Background, p.Border.Alpha(.8)
	if p.Dark {
		bg, edge = p.Foreground.Alpha(.06), p.Foreground.Alpha(.07)
	}
	chat := bdDockChat(cd)
	open := chat != "" && a.hds.shownPane == chat && a.cvRoute() == herdr.PaneRoute(st.host, chat)
	if b.Hovered() && !b.Dragging() {
		edge = p.Foreground.Alpha(.18)
	}
	if open {
		bg, edge = p.Foreground.Alpha(.05), p.Foreground.Alpha(.3)
		if p.Dark {
			bg = p.Foreground.Alpha(.1)
		}
	}
	if cd.NeedsYou {
		edge = hdsOrange500.Alpha(.55)
	}
	b.Background(bg).Border(1, edge).Transition(colorFade(hoverDuration))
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
	ran := false
	b.Children(func() {
		title := func() ui.Element {
			return ui.Text(c, cd.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(2).Ellipsis("…")
		}
		if a.bdDockCanRun(cd) {
			ui.Row(c).Gap(4.875).AlignItems(ui.Start).Children(func() {
				title().Grow(1).MinWidth(0)
				g := ghostIcon{w: 22, radius: 6, icon: 10, fg: p.MutedForeground, hoverFg: p.Foreground}
				rb := g.build(c.Key("bd-dock-run"), p, bdIPlay, i18n.T("board.runHere", "Run in this chat"))
				rb.Margin(-2.5, -5, -2.5, 0)
				if rb.Clicked() {
					ran = true
					a.bdDockRun(st, *cd)
				}
			})
		} else {
			title()
		}
		if body := bdPlain(cd.Body); body != "" {
			ui.Text(c, body).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start).MaxLines(2).Ellipsis("…")
		}
		if label, status, ok := bdStatus(cd); ok {
			ui.Row(c).Gap(5.5).AlignItems(ui.Center).Children(func() {
				bdStatusMark(c, p, status, "dock:"+cd.ID)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			})
		}
		if cd.Column == "review" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Margin(2, 0, 0, 0).Children(func() {
				ui.Box(c).Grow(1)
				if g4Btn(c.Key("bd-dock-back"), p, g4B{v: g4Ghost, sm: true, icon: bdISendBack, iconSize: 12, label: i18n.T("board.sendBack", "Send back"),
					disabled: st.dockActing != ""}).Clicked() {
					ran = true
					a.bdDockSendBack(st, cd.ID)
				}
				if g4Btn(c.Key("bd-dock-accept"), p, g4B{v: g4Outline, sm: true, icon: bdICheck, iconSize: 12, label: i18n.T("board.accept", "Accept"),
					spin: st.dockActing == cd.ID, disabled: st.dockActing != ""}).Clicked() {
					ran = true
					a.bdDockAccept(st, cd.ID)
				}
			})
		}
	})
	if b.Clicked() && !ran {
		id := cd.ID
		if chat != "" {
			a.hdsOpenPane(st.host, chat)
		} else {
			a.bdDockWith(st, func() { a.bdOpenCard(id) })
		}
	}
}

// bdDockChat is the pane of the card's chat while it is there, else "".
func bdDockChat(cd *bdCard) string {
	if ch := cd.Chat; ch != nil && ch.PaneID != "" && ch.Status != "gone" {
		return ch.PaneID
	}
	return ""
}

// bdDockAccept moves a card in Review to Done, as Accept in its details.
func (a *App) bdDockAccept(st *bdState, id string) {
	if st.dockActing != "" {
		return
	}
	st.dockActing = id
	a.bdMutateOf(st, http.MethodPatch, bdPath("cards", id), map[string]any{"column": "done"}, func(_ *bdCard, _ string, err error) {
		st.dockActing = ""
		if err != nil {
			a.pushToast(toastError, i18n.T("board.toast.moveFailed", "Couldn't move the card: {{error}}", "error", err.Error()), "")
		}
	})
}

// bdDockSendBack opens the card's details with the note to send it back
// already open.
func (a *App) bdDockSendBack(st *bdState, id string) {
	a.bdDockWith(st, func() { a.bdOpenCard(id) })
	if st.detail == id {
		st.note, st.noteOn = "", true
	}
}

// bdCardMenu is a card's right-click menu, on the board and in the dock:
// Edit opens its details, Delete card asks first (Discord: Sloan, "左键右键
// 都没法去修改内容").
func (a *App) bdCardMenu(m *ui.Menu, st *bdState, id string) {
	if cd := st.card(id); cd != nil {
		if chat := bdDockChat(cd); chat != "" && m.Item(i18n.T("board.openChat", "Open chat")).Chosen() {
			a.hdsOpenPane(st.host, chat)
		}
		if cd.Column == "review" && m.Item(i18n.T("board.accept", "Accept")).Chosen() {
			a.bdDockAccept(st, id)
		}
		if cd.Issue != nil && cd.Issue.URL != "" && m.Item(fmt.Sprintf("#%d", cd.Issue.Number)).Chosen() {
			go openExternal(cd.Issue.URL)
		}
		if a.bdCanCreateIssue(st, cd) && m.Item(i18n.T("board.createIssue", "Create issue")).Chosen() {
			a.bdCreateIssue(st, id)
		}
		if a.bdCanAddItem(st, cd) && m.Item(i18n.T("board.addToProject", "Add to Project")).Chosen() {
			a.bdAddItem(st, id)
		}
	}
	if m.Item(i18n.T("common.edit", "Edit")).Chosen() {
		a.bdDockWith(st, func() { a.bdOpenCard(id) })
	}
	if m.Item(i18n.T("board.deleteCard", "Delete card")).Chosen() {
		st.detail, st.detFor, st.delCard = "", id, true
	}
}

// bdDockWith runs fn on st as the boards its dialogs act on: a dock card
// opens its details over the chat, to edit there, on this computer's
// boards whichever the board page shows (Discord: Sloan, "看板这里可以支持
// 重新编辑修改"). Dialogs build and click in the frame, so the swap holds
// for all they do.
func (a *App) bdDockWith(st *bdState, fn func()) {
	prev := a.bd.cur
	a.bd.cur = st
	defer func() { a.bd.cur = prev }()
	fn()
}

// bdDockAdd is the field atop the dock's cards: Enter puts what it says in
// the board's To do, so a board is filled from beside the chat (Discord:
// Sloan).
func (a *App) bdDockAdd(c *ui.Context, p *theme.Palette, st *bdState) {
	label := i18n.T("board.addCard", "Add card")
	in := g3Input(c.Key("bd-dock-add"), p, &st.dockAdd, label)
	in.FillWidth().Margin(0, 0, 4, 0).Label(label)
	if in.Submitted() {
		a.bdDockAddCard(st)
	}
}

// bdDockAddCard sends the field's text as a new To do card. The field is
// cleared at once, and given back if the card could not be made.
func (a *App) bdDockAddCard(st *bdState) {
	title := strings.TrimSpace(st.dockAdd)
	if title == "" || st.dockAddBusy || st.boardID == "" {
		return
	}
	st.dockAddBusy = true
	st.dockAdd = ""
	a.bdMutateOf(st, http.MethodPost, bdPath(st.boardID, "cards"), map[string]any{"title": title}, func(_ *bdCard, _ string, err error) {
		st.dockAddBusy = false
		if err != nil {
			if strings.TrimSpace(st.dockAdd) == "" {
				st.dockAdd = title
			}
			a.pushToast(toastError, err.Error(), "")
		}
	})
}

// bdDockCanRun is whether a card can be run in the open Alma chat: there is
// one, the card is not done, and no herdr chat is already working on it.
func (a *App) bdDockCanRun(cd *bdCard) bool {
	if a.current == "" || cd.Column == "done" || bdCardText(cd) == "" {
		return false
	}
	if ch := cd.Chat; ch != nil && ch.PaneID != "" && ch.Status != "gone" {
		return false
	}
	return true
}

// bdDockRun sends the card's task to the open Alma chat — queued behind a
// reply still coming, as the composer would — and a card from To do moves
// to Review, out of what is left to do. Moving it to In progress would
// start a herdr agent on it; the chat is doing the work here.
func (a *App) bdDockRun(st *bdState, cd bdCard) {
	key, text := a.current, bdCardText(&cd)
	if key == "" || text == "" {
		return
	}
	if a.client == nil || a.socket == nil {
		a.showToast(i18n.T("chat.notConnectedYet", "Not connected to the Alma server yet"))
		return
	}
	if a.pickModelFor(key) == "" {
		return
	}
	if a.generating[key] {
		a.cmpEnqueue(key, text, nil)
	} else {
		a.cmpSend(key, "generate_response", text, nil, nil)
	}
	if cd.Column == "todo" {
		a.bdMutateOf(st, http.MethodPatch, bdPath("cards", cd.ID), map[string]any{"column": "review"}, nil)
	}
}
