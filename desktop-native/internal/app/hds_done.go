package app

// Done herdr chats: one the user is finished with goes to a folded "Done"
// section under everything else, newest first. Only the user puts a chat
// there, never the clock, and only once it has stopped; the computer brings
// it back by itself as soon as it works or asks again, or a message is sent
// to it. It counts nowhere as unread meanwhile. The word is the one Alma's
// own chats use (⌘⇧S, ux17_settle.go).
//
// Synced across desktop, iOS and Android via GET/PUT /api/herdr/done and
// /ws/herdr {"type":"done","tabs":{...}}. A computer whose Alma keeps none
// (State.DoneTabs nil) is offered none.

import (
	"cmp"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdsDoneLabel() string    { return i18n.T("herdr.done.menu", "Done") }
func hdsDoneSecLabel() string { return i18n.T("herdr.done.section", "Done") }

// hdsDoneTabs is host's tab -> when it was marked Done, nil when its Alma
// keeps none.
func (a *App) hdsDoneTabs(host string) map[string]int64 {
	if a.hds.reg == nil || host == "" {
		return nil
	}
	if st := a.hds.reg.Running(host); st != nil {
		return st.State().DoneTabs
	}
	return nil
}

// hdsCanDone is whether cv's chat can be put away: a row of its own that
// neither works nor waits, nor does any agent beside it in its tab.
func hdsCanDone(sel hdsSel, cv herdr.Conversation) bool {
	if sel.State.DoneTabs == nil || cv.Tab.ID == "" || !hdsIsLead(cv) || cv.Under != "" {
		return false
	}
	for _, pn := range sel.State.Snapshot.PanesOf(cv.Tab.ID) {
		if pn.Agent != "" && pn.UsageLimit == nil && (pn.AgentStatus == herdr.StatusWorking || pn.AgentStatus == herdr.StatusBlocked) {
			return false
		}
	}
	return true
}

// hdsSetDone marks tab Done, with Undo, or puts it back in the list.
func (a *App) hdsSetDone(sel hdsSel, tabID string, done bool) {
	if sel.Host == nil || tabID == "" {
		return
	}
	if !done {
		a.hdsPutDone(sel, tabID, 0, false)
		return
	}
	now := time.Now().UnixMilli()
	later, _ := a.hdsTabLaterUntil(sel.Host.ID, tabID, now)
	a.hdsPutDone(sel, tabID, now, false)
	undoFn := func() {
		if later > time.Now().UnixMilli() {
			a.hdsSetLater(sel, tabID, later) // it was put off: Later takes it out of Done
			return
		}
		a.hdsPutDone(sel, tabID, 0, false)
	}
	a.sbPushUndo(true, i18n.T("sidebar.undo.done", "Done"), undoFn)
	it := a.pushToast(toastSuccess, i18n.T("chat.settled", "Marked as Done"), "")
	it.action = i18n.T("common.undo", "Undo")
	it.onAction = undoFn
}

func (a *App) hdsPutDone(sel hdsSel, tabID string, at int64, again bool) {
	st := sel.Store
	if st == nil || st.State().DoneTabs == nil {
		return
	}
	go func() {
		ctx, cancel := hdsLaterCtx()
		defer cancel()
		if err := st.SetDone(ctx, tabID, at, again); err != nil {
			a.hdsFail("herdr.done.changeFailed", "Couldn't update Done: {{error}}", err)
		}
	}()
}

// hdsSettleOpen is ⌘⇧S on the open agent chat, as ux17Settle on a thread:
// Done, and on to the next chat that wants a look; again, it is put back.
func (a *App) hdsSettleOpen() {
	sel, ok := a.convHerdrOpen() // ux_convkeys.go
	if !ok || sel.State.DoneTabs == nil {
		return
	}
	act := sel.Activity.State()
	list := a.hdsConversations(sel, &act, "")
	tab := ""
	for i := range list {
		if list[i].Pane.ID == sel.Pane.ID {
			if tab = list[i].Tab.ID; list[i].Under != "" {
				tab = list[i].Under // a worker goes with its main chat
			}
		}
	}
	if tab == "" {
		return
	}
	if sel.State.DoneTabs[tab] > 0 {
		a.hdsSetDone(sel, tab, false)
		a.showToast(i18n.T("herdr.done.back", "Back in the list"))
		return
	}
	for i := range list {
		if cv := &list[i]; cv.Tab.ID == tab && hdsIsLead(*cv) && !hdsCanDone(sel, *cv) {
			a.showToast(i18n.T("herdr.done.busy", "This chat isn't finished yet"))
			return
		}
	}
	a.hdsSetDone(sel, tab, true)
	now := time.Now().UnixMilli()
	_, rest := hdsSplitSnoozed(list, now)
	_, rest = hdsSplitLater(a.hdsLaterTabs(sel.Host.ID), rest, now)
	for _, cv := range hdsQueue(rest) {
		if cv.Tab.ID != tab && cv.Under != tab {
			a.hdsOpenPane(sel.Host.ID, cv.Pane.ID)
			return
		}
	}
}

// hdsSplitDone separates the units marked Done, the last one marked first.
// list itself comes back when there are none.
func hdsSplitDone(done map[string]int64, list []herdr.Conversation) (doneRows, rest []herdr.Conversation) {
	if len(done) == 0 || len(list) == 0 {
		return nil, list
	}
	type item struct {
		rows []herdr.Conversation
		at   int64
	}
	var put []item
	buf := hdsUnitsTemp(list)
	defer hdsUnitsDone(buf)
	units := *buf
	for i := range units {
		if at := done[units[i].Lead.Tab.ID]; at > 0 {
			put = append(put, item{units[i].rows(), at})
		}
	}
	if len(put) == 0 {
		return nil, list
	}
	for i := range units {
		if done[units[i].Lead.Tab.ID] <= 0 {
			rest = units[i].appendRows(rest)
		}
	}
	slices.SortStableFunc(put, func(x, y item) int { return cmp.Compare(y.at, x.at) })
	for _, it := range put {
		doneRows = append(doneRows, it.rows...)
	}
	return doneRows, rest
}

// hdsDoneSection is the folded "Done" section, last in the sidebar, with a
// compact hover/inline "Archive all" action when archivable chats are in Done.
func (a *App) hdsDoneSection(c *ui.Context, p *theme.Palette, sel hdsSel, rows []herdr.Conversation, showProject bool, activeTab string, nowMs int64) {
	units := hdsUnits(rows)
	if len(units) == 0 {
		return
	}
	var archPanes []string
	if sel.State.CanArchive && sel.Host != nil {
		for _, u := range units {
			if pane := hdsArchivablePane(sel.State.Snapshot, u.Lead.Tab.ID); pane != "" {
				archPanes = append(archPanes, pane)
			}
		}
	}
	var action func(hov bool) bool
	if len(archPanes) > 0 {
		action = func(hov bool) bool {
			lbl := i18n.T("sidebar.done.archiveAll", "Archive all")
			b := ui.ButtonBase(c.Key("dn-arch-all")).Size(20, 20).Radius(radiusSm).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			o := float32(0)
			if hov || b.Hovered() || !a.hds.doneFolded {
				o = 1
			}
			if o = b.AnimateWith(hdsDimKey{}, o, 150*time.Millisecond, twEaseOut); o < 1 {
				b.Opacity(o)
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() { ui.Icon(c, sbIArchive).Size(12, 12).TextColor(fg) })
			if b.Clicked() {
				a.hdsAsk(&hdsPending{kind: "archiveAllDone", archivePanes: archPanes, host: sel.Host.ID})
				return true
			}
			return false
		}
	}
	s := &a.hds
	a.hdsFoldSectionWithAction(c, p, "dn", hdsDoneSecLabel(), len(units), false, &s.doneFolded, "alma.herdr.doneFolded", action, func() {
		ui.Column(c.Key("dn-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
			a.hdsDoneRows(c, p, sel, "dn", units, showProject, activeTab, nowMs)
		})
	})
}

// hdsArchiveAllDone archives all archivable Done panes at once and shows a
// quiet confirmation cue in the sidebar footer.
func (a *App) hdsArchiveAllDone(sel hdsSel, paneIDs []string) {
	st := sel.Store
	if st == nil || len(paneIDs) == 0 {
		return
	}
	shown := a.hds.shownPane
	snap := st.State().Snapshot
	go func() {
		archived := 0
		var donePanes []string
		for _, pid := range paneIDs {
			if err := st.ArchivePane(a.ctx, pid); err == nil {
				archived++
				donePanes = append(donePanes, pid)
			}
		}
		if archived == 0 {
			return
		}
		a.update(func() {
			for _, pid := range donePanes {
				if sel.Host != nil {
					a.hdsUnpinArchived(sel.Host.ID, snap, pid)
					a.hdsUnlaterArchived(sel.Host.ID, snap, pid)
				}
				if shown == pid && a.hds.shownPane == pid {
					a.navigate("/agents")
				}
			}
			a.pushToast(toastSuccess, i18n.T("sidebar.archive.doneCount", "Archived {{count}} conversations", "count", archived), "")
		})
	}()
}

func (a *App) hdsDoneRows(c *ui.Context, p *theme.Palette, sel hdsSel, key string, units []hdsUnit, showProject bool, activeTab string, nowMs int64) {
	s := &a.hds
	w := s.accW
	s.doneRows, s.accW = true, hdsAccWidthUnits(c, units, nowMs)
	a.hdsRenderBlocks(c, p, sel, key, units, showProject, activeTab, nowMs, true, false)
	s.doneRows, s.accW = false, w
}

// hdsAllDone is every computer's Done chats, last in All computers.
func (a *App) hdsAllDone(c *ui.Context, p *theme.Palette, hss []hdsSel, rows []hdsAllRows, now int64) {
	s := &a.hds
	count := 0
	for _, r := range rows {
		count += len(hdsUnits(r.done))
	}
	if count == 0 {
		return
	}
	ui.Column(c.Key("all-done")).Shrink(0).FillWidth().Padding(w3Num(10, 7), 0, 0, 0).Children(func() {
		a.hdsFoldSection(c, p, "dn", hdsDoneSecLabel(), count, false, &s.doneFolded, "alma.herdr.doneFolded", func() {
			ui.Column(c.Key("dn-rows")).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
				for i, r := range rows {
					if len(r.done) == 0 {
						continue
					}
					key := "dn:" + hss[i].Host.ID
					ui.Column(c.Key(key)).Shrink(0).FillWidth().Children(func() {
						a.hdsDoneRows(c, p, hss[i], key, hdsUnits(r.done), true, r.activeTab, now)
					})
				}
			})
		})
	})
}
