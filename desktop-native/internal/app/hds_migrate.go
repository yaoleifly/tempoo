package app

// The note at the top of the agents list while chats could move between the
// herdr TUI and Herdr Core (herdr/migrate.go): one line and a button. Every
// move of all of them is asked about first (hdsMoveAllDialog), and can be
// taken back the same way. Once the chats of the TUI are moving, the host
// moves those at work by themselves as each settles, so the note says how
// many will still move and which can't. Closed, it stays closed
// (alma.herdr.migrateClosed.<host>); the list's More menu has both moves.

import (
	"context"
	"fmt"
	"log"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsMigrateShown says whether the note shows for this host's state.
func hdsMigrateShown(m herdr.Migration, closed bool) bool {
	if closed || !m.Known || m.Core == string(herdr.SetupUnsupported) || m.Core == "" {
		return false
	}
	return m.Busy() || m.Legacy > 0 && !m.Stay || m.Started && m.Finished || m.Back.Started && m.Back.Finished
}

// hdsMigrateClosed: the user closed the note about this host.
func (s *hdsState) hdsMigrateClosed(host string) bool {
	if v, ok := s.migrateClosed[host]; ok {
		return v
	}
	var v string
	artPrefGet("alma.herdr.migrateClosed."+host, &v)
	if s.migrateClosed == nil {
		s.migrateClosed = map[string]bool{}
	}
	s.migrateClosed[host] = v == "1"
	return v == "1"
}

// hdsMigrateWhy is a reason a chat stayed, in the user's words.
func hdsMigrateWhy(reason string) string {
	switch reason {
	case "busy":
		return i18n.T("herdr.migrate.busy", "at work")
	case "running":
		return i18n.T("herdr.migrate.running", "running a program")
	case "unsupported":
		return i18n.T("herdr.migrate.unsupported", "can't reopen its session")
	case "account":
		return i18n.T("herdr.migrate.account", "on another account")
	}
	return i18n.T("herdr.migrate.failed", "didn't move")
}

// hdsFollowMove shows a moved chat's new pane in place of its old one.
func (a *App) hdsFollowMove(sel hdsSel) {
	if sel.Host == nil {
		return
	}
	pane := hdsActivePane(sel, a.cvRoute())
	if pane == "" || sel.State.Snapshot.FindPane(pane) != nil {
		return
	}
	if to := sel.State.MovedTo(pane); to != "" && sel.State.Snapshot.FindPane(to) != nil {
		a.hdsReplace(herdr.PaneRoute(sel.Host.ID, to))
	}
}

// hdsMoveNote is what the note says of a move, and the moves it offers.
type hdsMoveNote struct {
	title, detail string
	busy          bool
	left          []herdr.MigrateSkipped // those that stayed, and why
	button        string
	ask           string // the button asks first: "moveAllCore" or "moveAllTui"
	tui           bool   // the button moves the rest into the TUI, not into Core
}

// hdsMoveNoteOf is the note for m; onTui is whether new workspaces open in
// the herdr TUI.
func hdsMoveNoteOf(m herdr.Migration, onTui bool) hdsMoveNote {
	if m.Back.Started {
		return hdsMoveBackNote(m, onTui)
	}
	// What is left: those that will move by themselves, and those that won't.
	n := hdsMoveNote{busy: m.Running}
	waiting, left := m.Waiting(), m.Skipped
	if m.Auto {
		left = m.Stuck
	}
	over := m.Started && m.Finished
	all := over && m.Error == "" && m.Legacy == 0
	switch {
	case m.Running:
		n.title = i18n.T("herdr.migrate.moving", "Moving to Herdr Core… {{done}}/{{total}}",
			"done", strconv.Itoa(m.Done), "total", strconv.Itoa(m.Total))
		n.detail = m.Current
	case over && m.Error != "":
		n.title, n.detail = i18n.T("herdr.migrate.error", "Couldn't move to Herdr Core"), m.Error
	case all:
		n.title = i18n.T("herdr.migrate.all", "Every chat is on Herdr Core")
	case waiting > 0:
		n.title = i18n.T("herdr.migrate.waiting", "{{count}} chats will move to Herdr Core", "count", strconv.Itoa(waiting))
		n.detail = i18n.T("herdr.migrate.waitingWhy", "Each moves once it has been idle for a few minutes.")
	case m.Auto:
		n.title = i18n.T("herdr.migrate.stuck", "{{count}} chats can't move to Herdr Core", "count", strconv.Itoa(len(left)))
	case over:
		n.title = i18n.T("herdr.migrate.done", "Moved {{count}} to Herdr Core", "count", strconv.Itoa(m.Moved))
		if len(m.Skipped) > 0 {
			n.detail = i18n.T("herdr.migrate.left", "{{count}} stayed; they can move once they're idle:", "count", strconv.Itoa(len(m.Skipped)))
		}
	default:
		n.title = hdcPlural("herdr.migrate.prompt", "{{count}} chat is in the herdr TUI", "{{count}} chats are in the herdr TUI", m.Legacy)
		n.detail = i18n.T("herdr.migrate.why", "Herdr Core fits each terminal to the window, and each chat reopens with its conversation. Moved chats leave the herdr TUI: in a terminal, run hc to attach to them.")
	}
	if !m.Running && !all && (m.Finished || m.Auto) {
		n.left = left
	}
	switch {
	case m.Running:
	case !m.Auto && m.CanStart() && m.Started:
		n.button = i18n.T("herdr.migrate.again", "Move the rest")
	case !m.Auto && m.CanStart():
		n.button, n.ask = i18n.T("herdr.migrate.start", "Move to Herdr Core…"), "moveAllCore"
	case m.CanReturn() && (m.Started || m.Auto):
		n.button, n.ask = i18n.T("herdr.migrate.back", "Move back…"), "moveAllTui"
	}
	return n
}

// hdsMoveBackNote is the note of a move back into the herdr TUI.
func hdsMoveBackNote(m herdr.Migration, onTui bool) hdsMoveNote {
	b := m.Back
	n := hdsMoveNote{busy: b.Running, tui: true}
	switch {
	case b.Running:
		n.title = i18n.T("herdr.moveToTui.moving", "Moving to the herdr TUI… {{done}}/{{total}}",
			"done", strconv.Itoa(b.Done), "total", strconv.Itoa(b.Total))
		n.detail = b.Current
		return n
	case b.Error != "":
		n.title, n.detail = i18n.T("herdr.moveToTui.error", "Couldn't move to the herdr TUI"), b.Error
	default:
		n.title = i18n.T("herdr.moveToTui.moved", "Moved {{count}} to the herdr TUI", "count", strconv.Itoa(b.Moved))
		if len(b.Skipped) > 0 {
			n.detail = i18n.T("herdr.moveToTui.left", "{{count}} stayed on Herdr Core:", "count", strconv.Itoa(len(b.Skipped)))
		} else if !onTui {
			n.detail = i18n.T("herdr.moveToTui.newOnes", "New workspaces still open in Herdr Core. Settings → General changes that.")
		}
	}
	n.left = b.Skipped
	if m.CanReturn() {
		n.button = i18n.T("herdr.migrate.again", "Move the rest")
	}
	return n
}

// hdsNewOnTui: new workspaces on this host open in the herdr TUI. Another
// computer's own setting isn't known here, so nothing is said about it.
func (a *App) hdsNewOnTui(sel hdsSel) bool {
	if sel.Host == nil || sel.Host.Remote {
		return true
	}
	g, _ := a.localTree()["general"].(map[string]any)
	return g["herdrNewWorkspacesOnTui"] == true
}

// hdsMoveAll starts moving every chat of the host, into the herdr TUI or
// into Herdr Core. The note shows how it goes, though it was closed before.
func (a *App) hdsMoveAll(sel hdsSel, tui bool) {
	if sel.Host == nil || sel.Store == nil {
		return
	}
	s, store := &a.hds, sel.Store
	if s.hdsMigrateClosed(sel.Host.ID) {
		s.migrateClosed[sel.Host.ID] = false
		artPrefSet("alma.herdr.migrateClosed."+sel.Host.ID, "")
	}
	go func() {
		move, to := store.Migrate, "Herdr Core"
		if tui {
			move, to = store.AllToTui, "the herdr TUI"
		}
		if err := move(context.Background()); err != nil {
			log.Printf("herdr: moving into %s: %v", to, err)
		}
	}()
}

// hdsMoveAllItems are the More menu's two moves: into Herdr Core while the
// note doesn't offer it (closed, or the user keeps chats in the TUI; X:
// @Orz_C), and back into the herdr TUI (X: @darkodeve).
func (a *App) hdsMoveAllItems(c *ui.Context, p *theme.Palette, sel hdsSel) {
	if sel.Host == nil || sel.Store == nil {
		return
	}
	s, m := &a.hds, sel.State.Migration
	if m.CanStart() && (m.Stay || s.hdsMigrateClosed(sel.Host.ID)) {
		if hdsPopItem(c, p, "migrate", hdsILayers, i18n.T("herdr.migrate.menu", "Move all to Herdr Core…"), p.Foreground, false).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsAsk(&hdsPending{kind: "moveAllCore"})
		}
	}
	if m.CanReturn() {
		if hdsPopItem(c, p, "migrate-back", luTerminal, i18n.T("herdr.moveToTui.menu", "Move all to herdr TUI…"), p.Foreground, false).Clicked() && s.moreMenu {
			s.moreMenu = false
			a.hdsAsk(&hdsPending{kind: "moveAllTui"})
		}
	}
}

// hdsMoveAllDialog asks before every chat moves: a click on the note used
// to move them all at once, and the user found their herdr TUI empty.
func (a *App) hdsMoveAllDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s, m, tui := &a.hds, sel.State.Migration, pd.kind == "moveAllTui"
	title := hdcPlural("herdr.migrate.askTitle", "Move {{count}} chat to Herdr Core?", "Move {{count}} chats to Herdr Core?", m.Legacy)
	desc := i18n.T("herdr.migrate.askWhy", "They leave the herdr TUI, and each reopens on Herdr Core with its conversation. In a terminal, run hc to attach to them. You can move them back at any time.")
	if tui {
		title = hdcPlural("herdr.moveToTui.askTitle", "Move {{count}} chat to the herdr TUI?", "Move {{count}} chats to the herdr TUI?", m.OnCore)
		desc = i18n.T("herdr.moveToTui.askWhy", "Each reopens there with its conversation. Those at work stay on Herdr Core, and split panes come back as separate tabs.")
	}
	if open {
		s.moveAllTitle = title
	}
	cancel := func() { s.pending = nil }
	// While it leaves, the counts already change.
	g3AlertDialog(c, p, "hds-move-all", &s.moveAllPres, open, cancel, s.moveAllTitle, desc, func() {
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if mgBtn(c.Key("ok"), p, btnOpt{V: btnPrimary, Label: i18n.T("herdr.migrate.ok", "Move")}).Clicked() && open {
			s.pending = nil
			a.hdsMoveAll(sel, tui)
		}
	})
}

func (a *App) hdsMigrateNote(c *ui.Context, p *theme.Palette, sel hdsSel) {
	if sel.Host == nil || sel.Store == nil {
		return
	}
	s := &a.hds
	if !hdsMigrateShown(sel.State.Migration, s.hdsMigrateClosed(sel.Host.ID)) {
		return
	}
	host := sel.Host.ID
	n := hdsMoveNoteOf(sel.State.Migration, a.hdsNewOnTui(sel))
	muted := p.MutedForeground
	ui.Column(c.Key("hds-migrate")).Shrink(0).Margin(4, 0, 6, 0).Padding(9, 10).Gap(3).Radius(8).
		Background(p.Muted.Alpha(0.5)).Border(1, p.Border).Transition(hdsItem()).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
			if n.busy {
				hdsSpin(ui.Icon(c, hdsILoader2).Size(12, 12).Shrink(0).Margin(2.5, 0, 0, 0).TextColor(muted))
			}
			ui.Text(c, n.title).Grow(1).FontSize(12).FontWeight(500).LineHeight(1.45).TextColor(p.Foreground)
			if !n.busy {
				x := ui.ButtonBase(c.Key("hds-migrate-x")).Size(18, 18).Radius(5).AlignItems(ui.Center).Justify(ui.Center).
					Label(i18n.T("common.close", "Close"))
				fg := muted
				if x.Hovered() {
					fg = p.Foreground
				}
				x.Children(func() { ui.Icon(c, hdsIX).Size(11, 11).TextColor(fg) })
				if x.Clicked() {
					s.migrateClosed[host] = true
					artPrefSet("alma.herdr.migrateClosed."+host, "1")
				}
			}
		})
		if n.detail != "" {
			ui.Text(c, n.detail).FontSize(textXs).LineHeight(1.5).TextColor(muted).MaxLines(4).Ellipsis("…")
		}
		for i, sk := range n.left {
			if i == 4 {
				ui.Text(c, fmt.Sprintf("+%d", len(n.left)-i)).FontSize(textXs).LineHeight(1.5).TextColor(muted)
				break
			}
			hdsMigrateLine(c, p, a, sel, i, sk)
		}
		if n.button != "" && g4Btn(c, p, g4B{v: g4Outline, sm: true, label: n.button}).Margin(6, 0, 0, 0).Clicked() {
			if n.ask != "" {
				a.hdsAsk(&hdsPending{kind: n.ask})
			} else {
				a.hdsMoveAll(sel, n.tui)
			}
		}
	})
}

// hdsMigrateLine is a chat that stayed: its workspace, its title and why.
// Clicked, it opens the chat, so the user can find it.
func hdsMigrateLine(c *ui.Context, p *theme.Palette, a *App, sel hdsSel, i int, sk herdr.MigrateSkipped) {
	text := hdsMigrateLineText(sel.State.Snapshot, sk)
	pane := sel.State.Snapshot.FindPane(sk.PaneID)
	if pane == nil {
		ui.Text(c, text).FontSize(textXs).LineHeight(1.5).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		return
	}
	b := ui.ButtonBase(c.Key("hds-migrate-line-" + strconv.Itoa(i))).FillWidth().Justify(ui.Start).Radius(4).Label(text)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	b.Children(func() {
		ui.Text(c, text).FontSize(textXs).LineHeight(1.5).TextColor(fg).MaxLines(1).Ellipsis("…")
	})
	if b.Clicked() {
		a.hdsOpenPane(sel.Host.ID, sk.PaneID)
	}
}

func hdsMigrateLineText(snap herdr.Snapshot, sk herdr.MigrateSkipped) string {
	text := sk.Title + " · " + hdsMigrateWhy(sk.Reason)
	if pane := snap.FindPane(sk.PaneID); pane != nil {
		if ws := snap.SpaceOf(pane.WorkspaceID); ws != nil && ws.Label != "" {
			text = ws.Title() + " · " + text
		}
	}
	return text
}
