package app

// Archived chats (electron/herdr/archive.ts): chats the user archived, kept
// on a list to open again. Here: Archive in a chat's context menu and the
// list (More → Archived chats, or the row under the chats). Alma never
// archives a chat by itself (postmortem/356): idle chats go to sleep.

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hdsArchive struct {
	open         bool
	pres         presence
	store        *herdr.Store
	loadingStore *herdr.Store
	seq          int // linearizability fence: drops older reads and blocks resurrection after mutations
	host         string
	loading      bool
	loaded       bool
	count   int // State.Archived when the list was read
	tried   int // State.Archived when the row last read the list itself
	// ws is the workspace the list was opened from: only its chats show.
	// "" is every workspace's, under a heading each.
	ws   string
	err  string
	list []herdr.ArchivedChat
	busy map[string]bool // chats being reopened or forgotten
	prev hdsArchPreview  // read-only history preview (hdc_archive_preview.go)
	find hdsArchSearch   // the search field (hds_archive_search.go)
}

// hdsArchivablePane is the pane a tab's Archive acts on: the tab's only
// pane, with an agent that can open its session again; "" otherwise. A chat
// on a computer added over SSH stays open there: its session could not be
// opened again from here.
func hdsArchivablePane(snap herdr.Snapshot, tabID string) string {
	var only *herdr.Pane
	for i := range snap.Panes {
		if snap.Panes[i].TabID != tabID {
			continue
		}
		if only != nil {
			return ""
		}
		only = &snap.Panes[i]
	}
	if only == nil || only.SessionID == "" || hdsPaneMachine(snap, *only) != "" {
		return ""
	}
	agent := only.Agent
	if agent != "omp" && only.SessionAgent != "" {
		agent = only.SessionAgent
	}
	if !herdr.Archivable(herdr.AgentKind(agent)) {
		return ""
	}
	return only.ID
}

// hdsPaneMachine names the added computer a chat runs on; "" for the one its
// list is read from (a WSL distro is that one's own).
func hdsPaneMachine(snap herdr.Snapshot, pane herdr.Pane) string {
	if ws := snap.FindWorkspace(pane.WorkspaceID); ws != nil {
		return ws.Machine
	}
	return ""
}

// hdsArchivePane archives a chat: its tab closes, and it goes on the list.
func (a *App) hdsArchivePane(sel hdsSel, paneID string) {
	st := sel.Store
	if st == nil || paneID == "" {
		return
	}
	shown := a.hds.shownPane
	snap := st.State().Snapshot
	go func() {
		if err := st.ArchivePane(a.ctx, paneID); err != nil {
			a.hdsFail("herdr.archive.failed", "Couldn't archive it: {{error}}", err)
			return
		}
		a.update(func() {
			if sel.Host != nil {
				a.hdsUnpinArchived(sel.Host.ID, snap, paneID)
				a.hdsUnlaterArchived(sel.Host.ID, snap, paneID)
			}
			if shown == paneID && a.hds.shownPane == paneID {
				a.navigate("/agents")
			}
		})
	}()
}

// hdsOpenArchive shows the archived chats of the selected computer.
func (a *App) hdsOpenArchive(sel hdsSel) {
	if sel.Store == nil || sel.Host == nil {
		return
	}
	s := &a.hds.arch
	ws := ""
	if w := a.hdsProjectOf(sel); w != nil {
		ws = w.ID
	}
	// Back from a chat's preview, the search it was found by still stands.
	if _, _, back := herdr.ArchivePreviewRoute(a.cvRoute()); !back || s.store != sel.Store || s.ws != ws {
		s.find.reset()
	}
	if s.store != sel.Store {
		s.list, s.loaded, s.err = nil, false, ""
	}
	s.open, s.store, s.host, s.ws = true, sel.Store, sel.Host.ID, ws
	s.find.focus = true
	a.hdsArchiveLoad()
}

// hdsArchivePrefetch reads the list for the row under a workspace's chats,
// which counts only that workspace's, once per change in the total.
func (a *App) hdsArchivePrefetch(sel hdsSel) {
	s := &a.hds.arch
	if s.store != sel.Store {
		s.list, s.loaded, s.err, s.tried = nil, false, "", -1
		s.loading, s.loadingStore = false, nil
		s.store, s.host = sel.Store, sel.Host.ID
		s.seq++
	}
	n := sel.State.Archived
	if (s.loading && s.loadingStore == sel.Store) || s.tried == n || (s.loaded && s.count == n) {
		return
	}
	s.tried = n
	a.hdsArchiveLoad()
}

// hdsArchIn: whether an archived chat was in workspace w — by its id, or,
// when herdr no longer has that id, by its label.
func hdsArchIn(ch herdr.ArchivedChat, w *herdr.Workspace, snap *herdr.Snapshot) bool {
	if ch.WorkspaceID != "" && w.Has(ch.WorkspaceID) {
		return true
	}
	return ch.Workspace != "" && ch.Workspace == w.Label &&
		(ch.WorkspaceID == "" || snap.FindWorkspace(ch.WorkspaceID) == nil)
}

func (a *App) hdsArchiveLoad() {
	s := &a.hds.arch
	st := s.store
	if st == nil || (s.loading && s.loadingStore == st) {
		return
	}
	s.seq++
	seq := s.seq
	s.loading, s.loadingStore = true, st
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		list, err := st.Archive(ctx)
		a.update(func() {
			if s.seq != seq || s.store != st {
				return
			}
			s.loading, s.loadingStore = false, nil
			if err != nil {
				s.err, _ = uxSplitError(err.Error())
				return
			}
			s.err, s.loaded, s.list, s.count = "", true, list, len(list)
		})
	}()
}

func (a *App) hdsArchiveBusy(id string, on bool) {
	s := &a.hds.arch
	if s.busy == nil {
		s.busy = map[string]bool{}
	}
	if on {
		s.busy[id] = true
	} else {
		delete(s.busy, id)
	}
}

func (a *App) hdsArchiveDrop(id string) {
	s := &a.hds.arch
	for i, ch := range s.list {
		if ch.ID == id {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			break
		}
	}
	s.count = len(s.list)
}

// hdsArchiveReopen opens a chat again in a new tab and shows it.
func (a *App) hdsArchiveReopen(ch herdr.ArchivedChat) {
	s := &a.hds.arch
	a.hdsArchiveReopenOn(s.store, s.host, ch, false)
}

func (a *App) hdsArchiveReopenOn(st *herdr.Store, host string, ch herdr.ArchivedChat, fromPreview bool) {
	s := &a.hds.arch
	if st == nil || host == "" || s.busy[ch.ID] {
		return
	}
	a.hdsArchiveBusy(ch.ID, true)
	s.err = ""
	if fromPreview {
		s.prev.reopenErr = ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		pane, err := st.ReopenArchived(ctx, ch.ID)
		a.update(func() {
			a.hdsArchiveBusy(ch.ID, false)
			if err != nil {
				headline, _ := uxSplitError(err.Error())
				msg := i18n.T("herdr.archive.reopenFailed", "Couldn't open it again: {{error}}", "error", headline)
				if fromPreview {
					s.prev.reopenErr = msg
				} else {
					s.err = msg
				}
				return
			}
			if s.store == st {
				s.seq++
				s.loading, s.loadingStore = false, nil
				a.hdsArchiveDrop(ch.ID)
			}
			s.open = false
			if _, archID, isArch := herdr.ArchivePreviewRoute(a.cvRoute()); isArch && archID == ch.ID {
				n3bRequestPaneFocus(pane, time.Now())
				a.hdsReplace(herdr.PaneRoute(host, pane))
				a.hdsFollowPane(host, pane)
				return
			}
			a.hdsOpenPane(host, pane)
		})
	}()
}

func (a *App) hdsArchiveForget(ch herdr.ArchivedChat) {
	s := &a.hds.arch
	st := s.store
	if st == nil || s.busy[ch.ID] {
		return
	}
	// Optimistic removal with exact rollback snapshot + write-barrier seq so
	// an older in-flight Archive() fetch cannot resurrect the forgotten item.
	idx := -1
	for i, it := range s.list {
		if it.ID == ch.ID {
			idx = i
			break
		}
	}
	s.seq++
	s.loading, s.loadingStore = false, nil
	s.err = ""
	if idx >= 0 {
		a.hdsArchiveDrop(ch.ID)
	}
	a.hdsArchiveBusy(ch.ID, true)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		err := st.ForgetArchived(ctx, ch.ID)
		a.update(func() {
			a.hdsArchiveBusy(ch.ID, false)
			if err != nil {
				if s.store == st && idx >= 0 {
					present := false
					for _, it := range s.list {
						if it.ID == ch.ID {
							present = true
							break
						}
					}
					if !present {
						pos := min(idx, len(s.list))
						next := make([]herdr.ArchivedChat, 0, len(s.list)+1)
						next = append(next, s.list[:pos]...)
						next = append(next, ch)
						next = append(next, s.list[pos:]...)
						s.list, s.count = next, len(next)
					}
				}
				s.err, _ = uxSplitError(err.Error())
				return
			}
			if host, archID, isArch := herdr.ArchivePreviewRoute(a.cvRoute()); isArch && archID == ch.ID {
				a.hdsArchiveClosePreview(host)
			}
		})
	}()
}

// hdsArchivedRow is the row under the chats that opens the list, while
// the computer has archived chats.
func (a *App) hdsArchivedRow(c *ui.Context, p *theme.Palette, sel hdsSel) {
	n := sel.State.Archived
	if n <= 0 || sel.Store == nil {
		return
	}
	// Under one workspace's chats it counts that workspace's archived ones.
	if w := a.hdsProjectOf(sel); w != nil {
		a.hdsArchivePrefetch(sel)
		s := &a.hds.arch
		if !s.loaded || s.store != sel.Store {
			return
		}
		n = 0
		for _, ch := range s.list {
			if hdsArchIn(ch, w, &sel.State.Snapshot) {
				n++
			}
		}
		if n == 0 {
			return
		}
	}
	label := i18n.T("herdr.archive.title", "Past chats")
	h := ui.ButtonBase(c.Key("hds-archived")).FillWidth().Gap(6).Radius(6).Padding(3, 8).Margin(7, 0, 0, 0).AlignItems(ui.Center).Label(label)
	fg := hdsPick(p.MutedForeground, p.Foreground.Alpha(0.45))
	if h.Hovered() {
		fg = hdsPick(mgCtlFg(p), p.Foreground.Alpha(0.7))
	}
	fg = fadeColor(h, fgKey{}, fg, 150*time.Millisecond)
	h.Children(func() {
		ui.Icon(c, artGIArchive).Size(w3Num(11, 12), w3Num(11, 12)).Shrink(0).TextColor(fg)
		if w3On() {
			ui.Text(c, label).FontSize(11.5).FontWeight(600).LineHeight(17.0 / 11.5).TextColor(fg)
		} else {
			hdsGroupLabel(c, p, label, fg) // .nav-gl
		}
		ui.Box(c).Grow(1)
		ui.Text(c, strconv.Itoa(n)).FontSize(hdsSubFs()).LineHeight(17.0 / 11.5).FontFeatures("tnum").TextColor(fg)
	})
	if h.Clicked() {
		a.hdsOpenArchive(sel)
	}
}

// hdsArchiveDialog is the list: each chat with Reopen and Remove.
func (a *App) hdsArchiveDialog(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds.arch
	open := s.open
	if open && sel.Store != s.store {
		s.open, open = false, false // another computer was picked
	}
	if open && s.loaded && !s.loading && sel.State.Archived != s.count {
		a.hdsArchiveLoad() // archived or reopened elsewhere
	}
	if !open {
		s.find.pause()
	}
	closeIt := func() { s.open = false }
	msgDialog(c, p, "hds-archive", &s.pres, open, closeIt, 460, func() {
		var w *herdr.Workspace
		if s.ws != "" {
			w = sel.State.Snapshot.FindWorkspace(s.ws)
		}
		desc := ""
		if w != nil {
			desc = w.Title()
		}
		g4DlgHeader(c, p, i18n.T("herdr.archive.title", "Past chats"), desc)
		ui.Column(c).Gap(9.75).Padding(0, 16.25).Children(func() {
			a.hdsArchiveList(c, p, open, w, &sel.State.Snapshot)
			a.hdsArchiveNote(c, p)
			if s.err != "" {
				g4Xs(c, s.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.close", "Close")}).Clicked() && open {
				closeIt()
			}
		})
	})
}

func (a *App) hdsArchiveList(c *ui.Context, p *theme.Palette, open bool, w *herdr.Workspace, snap *herdr.Snapshot) {
	s := &a.hds.arch
	if !s.loaded {
		if s.err == "" {
			g4Sm(c, i18n.T("common.loading", "Loading…"), p.MutedForeground).Padding(9.75, 0)
		}
		return
	}
	groups := hdsArchiveGroups(s.list, w, snap)
	if len(groups) == 0 {
		msg := i18n.T("herdr.archive.empty", "No past chats")
		if w != nil && len(s.list) > 0 {
			msg = i18n.T("herdr.archive.emptyWorkspace", "No past chats in this workspace")
		}
		g4Sm(c, msg, p.MutedForeground).Padding(9.75, 0)
		return
	}
	var chats []herdr.ArchivedChat
	for _, g := range groups {
		chats = append(chats, g.chats...)
	}
	f := &s.find
	if len(chats) >= hdsArchSearchFrom || f.q != "" {
		a.hdsArchiveField(c, p)
		if open {
			a.hdsArchiveSearch(c, chats)
		}
		groups = f.filter(groups, w == nil)
	} else if f.typed != "" || f.focus {
		f.reset() // too few chats are left for a field
	}
	now := time.Now().UnixMilli()
	list := ui.Scroll(c.Key("arch-list")).FillWidth().MaxHeight(340).Margin(3.25, -6.5, 0, -6.5)
	if f.typed == "" {
		f.listH = list.LayoutBounds().H
	} else if f.listH > 0 {
		list.Height(f.listH) // the dialog keeps its size while its list narrows
	}
	list.Children(func() {
		if len(groups) == 0 {
			msg := i18n.T("commandPalette.noResults", "No results found.")
			if f.busy {
				msg = i18n.T("herdr.archive.searching", "Searching…")
			}
			g4Sm(c, msg, p.MutedForeground).Padding(6.5)
			return
		}
		ui.Column(c.Key("arch-in")).FillWidth().Gap(1.625).Children(func() {
			for i, g := range groups {
				if w == nil {
					top := float32(9.75)
					if i == 0 {
						top = 0
					}
					g4Xs(c, g.label, p.MutedForeground).FontWeight(600).MaxLines(1).Ellipsis("…").Padding(top, 6.5, 3.25, 6.5)
				}
				for _, ch := range g.chats {
					a.hdsArchiveItem(c, p, ch, now, open)
				}
			}
		})
	})
}

type hdsArchGroup struct {
	label string
	chats []herdr.ArchivedChat
}

// hdsArchiveGroups is the list as it shows: only w's chats when w is set,
// else every chat under its workspace, in the sidebar's workspace order
// (workspaces herdr no longer has last), newest first within each.
func hdsArchiveGroups(list []herdr.ArchivedChat, w *herdr.Workspace, snap *herdr.Snapshot) []hdsArchGroup {
	if w != nil {
		var in []herdr.ArchivedChat
		for _, ch := range list {
			if hdsArchIn(ch, w, snap) {
				in = append(in, ch)
			}
		}
		if len(in) == 0 {
			return nil
		}
		return []hdsArchGroup{{label: w.Title(), chats: in}}
	}
	var out []hdsArchGroup
	at := map[string]int{}
	for i := range snap.Workspaces {
		ws := &snap.Workspaces[i]
		at["id:"+ws.ID] = len(out)
		out = append(out, hdsArchGroup{label: ws.Title()})
	}
	for _, ch := range list {
		key := "id:" + ch.WorkspaceID
		if _, ok := at[key]; !ok || ch.WorkspaceID == "" {
			key = "label:" + ch.Workspace
		}
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			label := ch.Workspace
			if label == "" {
				label = i18n.T("herdr.archive.noWorkspace", "Other")
			}
			out = append(out, hdsArchGroup{label: label})
		}
		out[i].chats = append(out[i].chats, ch)
	}
	kept := out[:0]
	for _, g := range out {
		if len(g.chats) > 0 {
			kept = append(kept, g)
		}
	}
	return kept
}

func (a *App) hdsArchiveItem(c *ui.Context, p *theme.Palette, ch herdr.ArchivedChat, now int64, open bool) {
	s := &a.hds.arch
	busy := s.busy[ch.ID]
	row := ui.Row(c.Key(ch.ID)).FillWidth().Gap(9.75).Padding(6.5, 6.5).Radius(swCardRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		preview := ui.ButtonBase(c.Key("preview")).Column().Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Start).Gap(1.625).
			Label(ch.Name()).Tooltip(i18n.T("herdr.archive.previewTip", "Preview read-only history"))
		preview.Children(func() {
			ui.Text(c, ch.Name()).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			// The workspace is the heading above it, or the dialog's.
			meta := hdsShortTime(ch.ArchivedAt.UnixMilli(), now)
			ui.Row(c).FillWidth().MinWidth(0).Gap(6.5).Children(func() {
				at := g4Xs(c, meta, p.MutedForeground).Shrink(0).MaxLines(1).Ellipsis("…")
				if said := s.find.said[ch.ID]; said != "" {
					at.LineHeight(lhXs) // on the words' line
					ui.Column(c.Key("said")).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						a.palSnippet(c, p, said, s.find.typed)
					})
				}
			})
		})
		if preview.Clicked() && open {
			a.hdsArchiveOpenHit(ch)
		}
		if g4Btn(c.Key("reopen"), p, g4B{v: g4Outline, sm: true, icon: artGIArchiveRestore,
			label: i18n.T("herdr.archive.reopen", "Reopen"), disabled: busy}).Clicked() && open {
			a.hdsArchiveReopen(ch)
		}
		if g4Btn(c.Key("forget"), p, g4B{v: g4Ghost, sm: true, icon: hdsIX, iconOnly: true,
			tip: i18n.T("herdr.archive.forget", "Remove from list"), disabled: busy, fg: p.MutedForeground}).Clicked() && open {
			a.hdsArchiveForget(ch)
		}
	})
}
