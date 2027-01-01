package app

// T3Code's Archive thread (threadActionMenu, ArchivedThreadsPanel): a
// thread kept but out of the way. In Alma only GTD mode had an Archived
// status; Chats and Projects had Delete or nothing. Now:
//
//   - the thread menu has Archive (not while it runs), the toast has Undo;
//     the palette archives the open thread;
//   - an archived thread is gone from Chats and Projects (GTD keeps
//     showing it under Archived, since it is the same status); the
//     footer's Archived pill lists them, each opened by a click or brought
//     back by Unarchive;
//   - an archived thread that is opened says so in a banner with
//     Unarchive, and a message sent in it brings it back.
//
// The status is metadata.gtdStatus = "archived", so GTD mode and every
// device read the same thing; Unarchive restores the status it had.

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ux38Shelf is the Archived pill's popover.
var ux38Shelf struct {
	open   bool
	pres   presence
	closed map[string]bool // Projects mode: the project groups folded in the list
	q      string          // the filter over a long list (Discord: WuSix)
	focusQ bool            // the filter takes the keys as the list opens
}

// ux38FilterFrom is how many archived threads bring a filter field to the
// top of the list: past a screenful, scrolling for one is a chore.
const ux38FilterFrom = 8

// ux38Filter keeps the threads whose title or project holds q, any case.
func (a *App) ux38Filter(list []*api.Thread, q string) []*api.Thread {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []*api.Thread
	for _, t := range list {
		if strings.Contains(strings.ToLower(sbTitle(t)), q) || strings.Contains(strings.ToLower(a.threadProject(t.ID)), q) {
			out = append(out, t)
		}
	}
	return out
}

// ux38Group is one project's archived threads in the Projects-mode list
// (Discord: Lifesign — in Projects the archived chats keep the tree: each
// under its project, a project folding like the sidebar's).
type ux38Group struct {
	id, name string
	threads  []*api.Thread
}

// ux38Groups groups list by project, in the order a project's newest
// archived thread comes; uncategorized chats come last.
func (a *App) ux38Groups(list []*api.Thread) []ux38Group {
	var out []ux38Group
	at := map[string]int{}
	var uncat []*api.Thread
	for _, t := range list {
		ws := a.threadProjectWS(t.ID)
		if ws == nil || sbProjChats(ws) { // the plain chats, under one heading as in the sidebar
			uncat = append(uncat, t)
			continue
		}
		i, ok := at[ws.ID]
		if !ok {
			i = len(out)
			at[ws.ID] = i
			out = append(out, ux38Group{id: ws.ID, name: sbWsName(ws)})
		}
		out[i].threads = append(out[i].threads, t)
	}
	if len(uncat) > 0 {
		out = append(out, ux38Group{id: sbUncat, name: mvUncatLabel(), threads: uncat})
	}
	return out
}

// ux38GroupHeader is a project's header in the grouped list; a click folds
// or opens it.
func (a *App) ux38GroupHeader(c *ui.Context, p *theme.Palette, g *ux38Group) {
	sh := &ux38Shelf
	closed := sh.closed[g.id]
	h := ui.ButtonBase(c.Key("arg-"+g.id)).MinHeight(26).Radius(radiusSm).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(g.name)
	if h.Hovered() || h.FocusVisible() {
		h.Background(p.Muted)
	}
	h.Children(func() {
		ch := ui.Icon(c, luChevronRight).Size(11.375, 11.375).TextColor(p.MutedForeground)
		if !closed {
			ch.Rotate(90)
		}
		ui.Text(c, g.name).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Grow(1).MinWidth(0)
		ui.Text(c, itoa(len(g.threads))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
	})
	if h.Clicked() {
		if sh.closed == nil {
			sh.closed = map[string]bool{}
		}
		sh.closed[g.id] = !closed
	}
}

func init() {
	palHooks["action:archive-thread"] = func(a *App) { a.ux38Archive(a.current) }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:archive-thread", labelKey: "sidebar.contextMenu.archive", label: "Archive",
			keywords: []string{"archive", "hide", "shelve", "put away"}, icon: sbIArchive, needsThread: true})
}

// ux38Archived reports whether t is archived.
func ux38Archived(t *api.Thread) bool { return sbThreadMeta(t).GtdStatus == "archived" }

// ux38Hides reports whether the sidebar's mode leaves archived threads out.
func (a *App) ux38Hides() bool { return a.sidebarMode != "gtd" }

func (a *App) ux38CanArchive(t *api.Thread) bool { return a.ux38CanArchiveBut(t, a.ux38Held()) }

func (a *App) ux38CanArchiveBut(t *api.Thread, held map[string]bool) bool {
	return t != nil && !sbIsCron(t) && !ux38Archived(t) && !a.sbBusy(t.ID) && !held[t.ID]
}

// ux38CanArchiveAny reports whether Archive would do something for ids.
func (a *App) ux38CanArchiveAny(ids []string) bool {
	held := a.ux38Held()
	return slices.ContainsFunc(ids, func(id string) bool { return a.ux38CanArchiveBut(a.threadByID(id), held) })
}

// ux38AllWorking reports whether every one of ids is at work, itself or
// below it: the Archived status is not for those either.
func (a *App) ux38AllWorking(ids []string) bool {
	held := a.ux38Held()
	return !slices.ContainsFunc(ids, func(id string) bool { return !a.sbBusy(id) && !held[id] })
}

// A child waiting for input can still be generating even when its Lead
// reports no work. Cache the edges, not the busy state: it changes live.
func (a *App) ux38Held() map[string]bool {
	if len(a.generating) == 0 && len(a.cv.compactingIDs) == 0 && len(a.cmp.compacting) == 0 && !a.sbHasAnyActiveSubagent() {
		return nil
	}
	held, parents := map[string]bool{}, a.threadSets().parents
	var hold func(id string)
	hold = func(id string) {
		for _, up := range parents[id] {
			if !held[up] {
				held[up] = true
				hold(up)
			}
		}
	}
	for id := range parents {
		if a.sbBusy(id) {
			hold(id)
		}
	}
	return held
}

// ux38Archive archives id.
func (a *App) ux38Archive(id string) {
	t := a.threadByID(id)
	if t == nil || ux38Archived(t) || a.sbBusy(id) || a.ux38Held()[id] {
		return
	}
	prev := sbThreadMeta(t).GtdStatus
	a.sbPatchMeta(id, map[string]any{"gtdStatus": "archived", "archivedFrom": prev})
	undoFn := func() { a.ux38Unarchive(id) }
	a.sbPushUndo(false, i18n.T("sidebar.undo.archived", "Archived"), undoFn)
	it := a.pushToast(toastSuccess, i18n.T("sidebar.archive.done", "Archived"), "")
	it.action = i18n.T("common.undo", "Undo")
	it.onAction = undoFn
}

// ux38ArchiveMany archives several threads at once (Select Mode's Archive
// Selected, a project's Archive All Conversations): one toast, whose Undo
// brings them all back. A thread still working (itself, or a chat it
// leads), a scheduled one, or one already archived is left as it is.
func (a *App) ux38ArchiveMany(ids []string) int {
	var can []string
	held := a.ux38Held()
	for _, id := range ids {
		if a.ux38CanArchiveBut(a.threadByID(id), held) {
			can = append(can, id)
		}
	}
	var done []string
	for _, id := range ux38LeadsFirst(can, a.sbLeadParentMap()) {
		t := a.threadByID(id)
		if !a.ux38CanArchiveBut(t, held) {
			continue
		}
		a.sbPatchMeta(id, map[string]any{"gtdStatus": "archived", "archivedFrom": sbThreadMeta(t).GtdStatus})
		done = append(done, id)
	}
	if len(done) == 0 {
		return 0
	}
	n := 0
	for _, id := range can {
		if t := a.threadByID(id); t != nil && ux38Archived(t) {
			n++
		}
	}
	undoFn := func() {
		for _, id := range done {
			a.ux38Unarchive(id)
		}
	}
	a.sbPushUndo(false, i18n.T("sidebar.undo.archivedCount", "Archived {{count}}", "count", n), undoFn)
	it := a.pushToast(toastSuccess, i18n.T("sidebar.archive.doneCount", "Archived {{count}} conversations", "count", n), "")
	it.action = i18n.T("common.undo", "Undo")
	it.onAction = undoFn
	return n
}

func ux38LeadsFirst(ids []string, parentOf map[string]string) []string {
	picked, above := make(map[string]bool, len(ids)), make(map[string]int, len(ids))
	for _, id := range ids {
		picked[id] = true
	}
	for _, id := range ids {
		for up, d := parentOf[id], 0; up != "" && d < len(parentOf); up, d = parentOf[up], d+1 {
			if picked[up] {
				above[id]++
			}
		}
	}
	out := slices.Clone(ids)
	slices.SortStableFunc(out, func(x, y string) int { return cmp.Compare(above[x], above[y]) })
	return out
}

func (a *App) ux38ArchiveSelected(ids []string) {
	if a.ux38ArchiveMany(ids) > 0 {
		a.sbLeaveSelect()
	}
}

// ux38ProjectThreads is what a project's Archive All Conversations takes:
// the project's listed threads that can be archived now.
func (a *App) ux38ProjectThreads(wsID string) []string {
	var out []string
	held := a.ux38Held()
	// The built-in Default project's heading, Chats, holds the chats of no
	// project too.
	loose, scope := sbProjChats(a.sbWorkspace(wsID)), a.ux39ScopeKey()
	for i := range a.threads {
		t := &a.threads[i]
		in := t.WorkspaceID != nil && *t.WorkspaceID == wsID ||
			loose && a.threadProjectWS(t.ID) == nil && !a.ux39Out(t, scope)
		if !in || hiddenFromThreadList(*t) ||
			bgRunTucked(t) || !a.ux38CanArchiveBut(t, held) {
			continue
		}
		out = append(out, t.ID)
	}
	return out
}

// ux38Unarchive puts id back under the status it had.
func (a *App) ux38Unarchive(id string) {
	t := a.threadByID(id)
	if t == nil || !ux38Archived(t) {
		return
	}
	to := "inbox"
	var m struct {
		From string `json:"archivedFrom"`
	}
	if raw := t.Metadata; len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	if m.From != "" && m.From != "archived" {
		to = m.From
	}
	a.sbPatchMeta(id, map[string]any{"gtdStatus": to, "archivedFrom": nil})
}

// ux38Revive is a message sent in an archived thread: it comes back.
func (a *App) ux38Revive(id string) {
	if t := a.threadByID(id); t != nil && ux38Archived(t) {
		a.ux38Unarchive(id)
	}
}

// ux38List is the archived threads, newest first (a.threads' order).
func (a *App) ux38List() []*api.Thread {
	k := a.sbListKeyNow(false)
	if k == a.sb.arKey && a.sb.arVis != nil {
		return a.sb.arVis
	}
	a.sb.arKey = k
	out := a.sb.arVis[:0]
	for i := range a.threads {
		if t := &a.threads[i]; !hiddenFromThreadList(*t) && ux38Archived(t) {
			out = append(out, t)
		}
	}
	clear(out[len(out):cap(out)])
	if out == nil {
		out = []*api.Thread{}
	}
	a.sb.arVis = out
	return out
}

// ux38Banner is the open archived thread's banner.
func (a *App) ux38Banner(c *ui.Context, p *theme.Palette, id string) {
	t := a.threadByID(id)
	if t == nil || !ux38Archived(t) {
		return
	}
	cvBanner(c, p, "cvb-archived", sbIArchive, func() {
		ui.Text(c, i18n.T("sidebar.archive.banner", "Archived")).
			FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		if cvBannerAction(c, p, "cvb-unarchive", i18n.T("sidebar.archive.unarchive", "Unarchive")) {
			a.ux38Unarchive(id)
		}
	})
}

// ux38Pill is the footer's Archived N, in Chats and Projects.
func (a *App) ux38Pill(c *ui.Context, p *theme.Palette) {
	sh := &ux38Shelf
	var list []*api.Thread
	if a.ux38Hides() {
		list = a.ux38List()
	}
	if len(list) == 0 {
		sh.open = false
		return
	}
	label := i18n.T("sidebar.archive.shelf", "Archived") + " " + itoa(len(list))
	ui.Box(c).Width(4.875).Shrink(0)
	b := ui.ButtonBase(c.Key("ux38-pill")).Shrink(0).Gap(4.875).AlignItems(ui.Center).Label(label)
	if a.sbmoPillLook(c, p, b, sbIArchive, label) {
		b.Tooltip(label)
	}
	if b.Clicked() {
		sh.open = !sh.open
		sh.focusQ = sh.open
	}
	if !sh.pres.shown(sh.open) {
		return
	}
	keep := true
	ui.PopoverBase(c, b, &keep, func(panel ui.Element) {
		// Wider and taller than a menu: it holds every archived thread,
		// and they only pile up (Discord: WuSix).
		menuPanel(panel, p, 300).MaxHeight(480)
		panel.AttachTo(b, ui.AnchorTopLeft, ui.AnchorBottomLeft).Margin(0, 0, 6.5, 0)
		v := sh.pres.progress(panel, sh.open, radixDuration, ui.CubicBezier(.23, 1, .32, 1))
		sc := .95 + .05*v
		panel.TransformOrigin(0, 1).Opacity(v).Scale(sc, sc)
		if !sh.open {
			panel.IgnoreInput(true)
		}
		panel.Children(func() {
			if len(list) > ux38FilterFrom {
				ui.Box(c.Key("ux38-q")).Shrink(0).Padding(1.625, 1.625, 4.875, 1.625).Children(func() {
					in := ui.TextInputBase(c.Key("in"), &sh.q).FillWidth().Height(26).Radius(radiusSm).
						Background(p.Muted.Alpha(0.6)).Padding(0, 8.125).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
						Placeholder(i18n.T("common.searchThreads", "Search threads")).PlaceholderColor(p.MutedForeground).
						Label(i18n.T("common.searchThreads", "Search threads"))
					if sh.focusQ {
						sh.focusQ = false
						in.Focus()
					}
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape && sh.q != "" {
							sh.q = ""
							return true
						}
						return false
					})
				})
			} else {
				sh.q = ""
			}
			list := a.ux38Filter(list, sh.q)
			ui.Scroll(c.Key("ux38-list")).Grow(1).Shrink(1).Children(func() {
				if len(list) == 0 {
					ui.Text(c, i18n.T("commandPalette.noResults", "No results found.")).Padding(6.5).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					return
				}
				if a.sidebarMode != "project" {
					for _, t := range list {
						a.ux38Row(c, p, t, false)
					}
					return
				}
				for _, g := range a.ux38Groups(list) {
					a.ux38GroupHeader(c, p, &g)
					if ux38Shelf.closed[g.id] {
						continue
					}
					for _, t := range g.threads {
						a.ux38Row(c, p, t, true)
					}
				}
			})
		})
	})
	if !keep {
		sh.open = false
	}
}

// ux38Row is one archived thread in the pill's list: a click opens it;
// on hover, Unarchive brings it back and Delete deletes it (ux56).
// grouped: under its project's header, indented, without the project name.
func (a *App) ux38Row(c *ui.Context, p *theme.Palette, t *api.Thread, grouped bool) {
	id := t.ID
	title := sbTitle(t)
	// Fixed height with zero vertical padding so mounting Delete on hover
	// (22px icon, 26px armed pill) never grows the row.
	r := ui.ButtonBase(c.Key("ar-"+id)).Height(30).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(title)
	if grouped {
		r.Padding(0, 6.5, 0, 22.75)
	}
	hov := r.Hovered()
	if hov || r.FocusVisible() {
		r.Background(p.Muted)
	}
	back, del := false, false
	r.Children(func() {
		ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Grow(1).MinWidth(0)
		// The project it was filed under (Discord: Lifesign).
		if pj := a.threadProject(id); pj != "" && !grouped {
			ui.Text(c, pj).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(120)
		}
		lbl := i18n.T("sidebar.archive.unarchive", "Unarchive")
		w := ui.ButtonBase(c.Key("unarchive")).Shrink(0).Padding(1.625, 6.5).Radius(999).Label(lbl)
		if w.Hovered() {
			w.Background(p.Foreground.Alpha(0.08))
		}
		w.Opacity(boolf(hov || w.FocusVisible()))
		w.Children(func() {
			ui.Text(c, lbl).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
		})
		back = w.Clicked()
		// ux56: Delete beside Unarchive, as T3Code's archive deletes its
		// threads: the sidebar's two-click delete, with Undo.
		if hov || a.armedDelete == id {
			del = a.deleteButton(c, p, id)
		}
	})
	switch {
	case back:
		a.ux38Unarchive(id)
	case del:
	case r.Clicked():
		ux38Shelf.open = false
		a.navigate(id)
	}
}

// sbArchiveButton is the row's hover Archive, beside Delete: archiving is
// done often, and only the right-click menu had it (Discord: xiaoyumuxi).
// Not on a scheduled thread or one already archived, as the menu. It
// reports a click.
func (a *App) sbArchiveButton(c *ui.Context, p *theme.Palette, t *api.Thread) bool {
	if !a.ux38CanArchive(t) {
		return false
	}
	lbl := i18n.T("sidebar.contextMenu.archive", "Archive")
	b := ui.ButtonBase(c.Key("sbArchive")).Size(22, 22).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
	mpFadePresence(b, rowDuration)
	col := p.MutedForeground.Alpha(0.4)
	if b.Hovered() {
		col = p.Foreground.Alpha(0.75)
	}
	col = fadeColor(b, mpDelFgKey{}, col, rowDuration)
	b.Children(func() { ui.Icon(c, sbIArchive).Size(13, 13).TextColor(col) })
	if !b.Clicked() {
		return false
	}
	a.ux38Archive(t.ID)
	return true
}
