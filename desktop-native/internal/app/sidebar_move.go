package app

// Move to project (Discord, Lifesign): a conversation went into a project
// only from the CLI (`alma project assign`). The thread menu now has a
// Move to project submenu listing the projects, the most recently used
// first and the thread's own checked; the same list moves a selection
// from the menu of a picked row in Select Mode (GTD's batch menu
// included). A move is the CLI's PUT /api/threads/:id {workspaceId}: the
// server broadcasts thread_updated, so other windows and phones follow.
//
// Back to Uncategorized (Discord, Lifesign): once in a project a thread
// could not leave it. The submenu ends with Uncategorized whenever a
// thread it moves is in a project; picking it is PUT {workspaceId: null},
// which both the Go server and Node's updateThread write as NULL.
//
// Into a new project (Discord, Lifesign): the submenu has New project…,
// which picks a folder as the sidebar's add-project does, creates the
// project and moves the threads into it; a folder that already is a
// project takes them as it is. A single chat still in its own folder
// (Uncategorized) instead becomes the project at the folder picked, its
// files moved there (mvAdopt, POST /api/workspaces/:id/make-project).

import (
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var luFolderInput = lucide(`<path d="M2 9V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H20a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-1"></path><path d="M2 13h10"></path><path d="m9 16 3-3-3-3"></path>`)

var luFolderMinus = lucide(`<path d="M9 13h6"></path><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"></path>`)

func mvLabel() string { return i18n.T("sidebar.contextMenu.moveToProject", "Move to project") }

// mvProjects are the projects a thread can move to, the most recently
// used first: a project's last thread activity, else its own update. No
// worktrees, temporary folders or archived projects.
func (a *App) mvProjects() []*api.Workspace {
	last := map[string]time.Time{}
	for i := range a.threads {
		t := &a.threads[i]
		if t.WorkspaceID == nil || *t.WorkspaceID == "" {
			continue
		}
		id := a.ux39Root(*t.WorkspaceID)
		if at := sbParseTime(t.UpdatedAt); at.After(last[id]) {
			last[id] = at
		}
	}
	var out []*api.Workspace
	for _, ws := range a.ux42Projects("") {
		if _, ok := last[ws.ID]; !ok {
			last[ws.ID] = sbParseTime(ws.UpdatedAt)
		}
		out = append(out, ws)
	}
	sort.SliceStable(out, func(i, j int) bool { return last[out[i].ID].After(last[out[j].ID]) })
	return out
}

// mvCurrent is the project t files under, "" for none.
func (a *App) mvCurrent(t *api.Thread) string {
	if t == nil || t.WorkspaceID == nil || *t.WorkspaceID == "" {
		return ""
	}
	return a.ux39Root(*t.WorkspaceID)
}

// mvInProject reports whether t files under a project it can leave for
// Uncategorized: a listed one, not a chat's temporary folder.
func (a *App) mvInProject(t *api.Thread) bool {
	cur := a.mvCurrent(t)
	if cur == "" {
		return false
	}
	ws := a.sbWorkspace(cur)
	return ws != nil && !ws.IsTemporary
}

// mvAnyInProject reports whether a thread of ids is in a project.
func (a *App) mvAnyInProject(ids []string) bool {
	for _, id := range ids {
		if a.mvInProject(a.threadByID(id)) {
			return true
		}
	}
	return false
}

// mvOffer reports whether t's menu has Move to project: always, as New
// project… is there even before any project exists. Hidden until a
// project existed or while a turn ran, it read as a missing feature
// (Discord: xiaoyumuxi); a running thread gets it dimmed (mvBusy).
func (a *App) mvOffer(t *api.Thread) bool {
	return t != nil
}

// mvBusy reports whether t is mid-turn: its folder can't change under a
// running agent, so Move to project waits for the reply to end.
func (a *App) mvBusy(t *api.Thread) bool {
	return t != nil && a.generating[t.ID]
}

// mvBusyLabel says why Move to project is dimmed.
func mvBusyLabel() string {
	return i18n.T("sidebar.contextMenu.moveWhenIdle", "Can be moved once the reply ends")
}

// mvNewID is the pick of New project… in mvItems.
const mvNewID = "\x00new"

// mvNewProject picks a folder, makes it a project (or finds the one it
// already is) and moves ids into it.
func (a *App) mvNewProject(ids []string) {
	c := a.client
	if c == nil {
		return
	}
	ids = append([]string(nil), ids...)
	own := a.mvOwnFolder(ids)
	a.rcPickDir(func(path string) { // rc_browse.go: the chat's computer's folders
		go func() {
			if own == "" || !a.mvAdopt(own, path) {
				a.mvCreateAndMove(ids, path, "", nil)
			}
		}()
	}, nil)
}

// mvOwnFolder is the hidden folder of the one thread in ids when it is
// that thread's alone (a per-chat session workspace or a hidden temporary
// one), "" otherwise.
func (a *App) mvOwnFolder(ids []string) string {
	if len(ids) != 1 || a.sb.workspaces == nil {
		return ""
	}
	t := a.threadByID(ids[0])
	if t == nil || t.WorkspaceID == nil || *t.WorkspaceID == "" || a.generating[t.ID] {
		return ""
	}
	id := *t.WorkspaceID
	if a.sbWorkspace(id) != nil || a.mvShared(t.ID, id) {
		return ""
	}
	return id
}

// mvAdopt makes a chat's own folder ws the project at path, its files
// moved there (Discord: Lifesign: they stayed in the day folder when the
// chat moved to a new project): the same workspace, so the thread and its
// Outputs need no refiling. False leaves it to mvCreateAndMove: the folder
// is a project already, or the server predates make-project. Off the UI
// thread.
func (a *App) mvAdopt(ws, path string) bool {
	c := a.client
	if c == nil {
		return false
	}
	name := rcBase(path)
	if name == "" || name == "." {
		name = path
	}
	out, err := ux41Make(a.ctx, c, ws, name, path)
	var ae *api.Error
	if errors.As(err, &ae) && (ae.Status == 409 || ae.Status == 404 && ae.Message != "Workspace not found") {
		return false
	}
	a.update(func() {
		if err != nil {
			a.showError(err.Error())
			return
		}
		a.ux41Made(ws, true)
		desc := ""
		if n := len(out.Left); n > 0 {
			desc = i18n.T("sidebar.contextMenu.filesLeftBehind", "{{count}} items stayed in the old folder", "count", n)
		}
		a.showSuccess(i18n.T("sidebar.contextMenu.movedToProject", "Moved to {{name}}", "name", name), desc)
	})
	return true
}

// mvCreateAndMove makes path a project, named name ("" for its folder's),
// and moves ids into it, off the UI thread. moved (may be nil) gets the
// project once they are in, on the UI thread.
func (a *App) mvCreateAndMove(ids []string, path, name string, moved func(wsID string)) {
	c := a.client
	if c == nil {
		return
	}
	if name == "" {
		name = rcBase(path)
	}
	if name == "" || name == "." {
		name = path
	}
	ws, err := c.CreateWorkspace(a.ctx, path, name)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		a.update(func() { a.showError(err.Error()) })
		return
	}
	list, lerr := c.Workspaces(a.ctx, true, true)
	a.update(func() {
		if lerr == nil {
			a.sb.workspaces = list
		}
		id := ""
		if err == nil && ws != nil {
			id = ws.ID
			if a.sbWorkspace(id) == nil {
				a.sb.workspaces = append(a.sb.workspaces, *ws)
			}
		} else {
			id = a.mvByPath(path)
		}
		a.sbTouch()
		if id != "" {
			a.mvMove(ids, id)
			if moved != nil {
				moved(id)
			}
		}
	})
}

// mvByPath is the project at path, "" for none.
func (a *App) mvByPath(path string) string {
	clean := strings.TrimRight(path, `/\`)
	for i := range a.sb.workspaces {
		if strings.TrimRight(a.sb.workspaces[i].Path, `/\`) == clean {
			return a.ux39Root(a.sb.workspaces[i].ID)
		}
	}
	return ""
}

// mvMove moves threads to project wsID ("" for Uncategorized, mvNewID for
// a new one), here at once and on the server; a move of the selection
// leaves Select Mode.
func (a *App) mvMove(ids []string, wsID string) {
	if wsID == mvNewID {
		if a.selectMode {
			a.sbLeaveSelect()
		}
		a.mvNewProject(ids)
		return
	}
	var ws *api.Workspace
	if wsID != "" {
		if ws = a.sbWorkspace(wsID); ws == nil {
			return
		}
	}
	n := 0
	for _, id := range ids {
		t := a.threadByID(id)
		if t == nil || a.generating[id] {
			continue
		}
		var v *string
		var patch any // null: no project
		if wsID == "" {
			if !a.mvInProject(t) {
				continue
			}
		} else {
			if a.mvCurrent(t) == wsID {
				continue
			}
			s := wsID
			v, patch = &s, wsID
		}
		from := ""
		if t.WorkspaceID != nil {
			from = *t.WorkspaceID
		}
		t.WorkspaceID = v
		if ts := a.states[id]; ts != nil && ts.data != nil {
			next := *ts.data
			next.WorkspaceID = v
			ts.data = &next
		}
		if ws != nil && from != "" && from != wsID {
			a.mvRefile(id, from, ws, a.mvShared(id, from), patch)
		} else if ws == nil && from != "" {
			var msgs []api.Message
			if ts := a.states[id]; ts != nil && ts.data != nil {
				msgs = append([]api.Message(nil), ts.data.Messages...)
			}
			a.mvRefileToUncategorized(id, t.Title, from, msgs)
		} else {
			a.sbUpdateThread(id, map[string]any{"workspaceId": patch, "skipUpdatedAt": true})
		}
		n++
	}
	if a.selectMode && (len(ids) > 1 || len(ids) == 1 && a.selected[ids[0]]) {
		a.sbLeaveSelect()
	}
	if n == 0 {
		return
	}
	a.sbTouch()
	name := mvUncatLabel()
	if ws != nil {
		name = sbWsName(ws)
	}
	a.showSuccess(i18n.T("sidebar.contextMenu.movedToProject", "Moved to {{name}}", "name", name), "")
}

// mvUncatLabel names the chats of no project, as their heading does.
func mvUncatLabel() string { return i18n.T("sidebar.project.chats", "Chats") }

// mvItems lists the projects, cur checked and not pickable, then
// New project…, and Uncategorized when uncat; pick gets the chosen one
// ("" Uncategorized, mvNewID New project…).
// wrap lets the caller hook each item (keyboard focus).
func (a *App) mvItems(c *ui.Context, p *theme.Palette, cur string, uncat bool, wrap func(key string, b ui.Element) ui.Element, pick func(id string)) {
	list := a.mvProjects()
	maxH := float32(300)
	if ctxH := mrCtxMaxH(c); ctxH > 0 {
		maxH = min(maxH, max(60, ctxH-96))
	}
	ui.Scroll(c.Key("mv-list")).MaxHeight(maxH).Children(func() {
		for _, ws := range list {
			on := ws.ID == cur
			fg, iconFg := p.Foreground, p.MutedForeground
			var tr func()
			if on {
				fg = p.MutedForeground
				tr = func() { ui.Icon(c, luCheck).Size(13, 13).TextColor(p.MutedForeground).Shrink(0).MarginStart(6.5) }
			}
			key := "mv-" + ws.ID
			b := wrap(key, sbMenuItem(c, p, key, luFolder, iconFg, sbWsName(ws), fg, tr).Disabled(on))
			if !on && b.Clicked() {
				pick(ws.ID)
			}
		}
	})
	if len(list) > 0 {
		menuSeparator(c, p)
	}
	if wrap("mv-new", sbMenuItem(c, p, "mv-new", luFolderPlus, p.MutedForeground, i18n.T("sidebar.contextMenu.moveToNewProject", "New project…"), p.Foreground, nil)).Clicked() {
		pick(mvNewID)
	}
	if uncat {
		if wrap("mv-uncat", sbMenuItem(c, p, "mv-uncat", luFolderMinus, p.MutedForeground, mvUncatLabel(), p.Foreground, nil)).Clicked() {
			pick("")
		}
	}
}

// mvSelRowMenu opens the selection's menu on a Select Mode row's
// right-click, picking the row first.
func (a *App) mvSelRowMenu(row ui.Element, id string) {
	if !row.RightClicked() {
		return
	}
	a.selected[id] = true
	b := row.Bounds()
	x, y, _ := row.PointerPosition()
	a.sbOpenMenu(id, b.X+x, b.Y+y)
}

// mvBatchItems is the selection's menu outside GTD (which has its own):
// Move to project, the bar's Favorite and Delete.
func (a *App) mvBatchItems(c *ui.Context, p *theme.Palette, item func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool, sub func(key string, icon *ui.SVG, label string), close func()) {
	ids := a.sbSelectedIDs()
	sub("bmove", luFolderInput, mvLabel())
	sub("bgroup", luLayers, i18n.T("sidebar.groups.group", "Group"))
	if item("bfav", luStar, p.Foreground, sbSelFavLabel(a.sbAllFavorited(ids)), p.Foreground) {
		a.sbFavoriteSelected(ids)
		close()
	}
	if a.ux38CanArchiveAny(ids) &&
		item("barchive", sbIArchive, p.Foreground, i18n.T("sidebar.contextMenu.archiveSelected", "Archive Selected", "count", len(ids)), p.Foreground) { // ux38_archive.go
		a.ux38ArchiveSelected(ids)
		close()
	}
	menuSeparator(c, p)
	label := i18n.T("sidebar.gtd.deleteSelected", "Delete Selected", "count", len(ids))
	if sbMenuItem(c, p, "bdel", luTrash2, p.Destructive, label, p.Destructive, nil).Margin(0).Clicked() && a.sb.menu != nil {
		a.sb.batch = true
		close()
	}
}

// mvRefile moves thread id's outputs from its own chat folder into ws
// (mv_outputs.go), then files the thread under ws.
func (a *App) mvRefile(id, from string, ws *api.Workspace, shared bool, patch any) {
	c := a.client
	if c == nil {
		return
	}
	to := *ws
	go func() {
		mvCarryOutputs(a.ctx, c, from, &to, shared)
		if _, err := c.UpdateThread(a.ctx, id, map[string]any{"workspaceId": patch, "skipUpdatedAt": true}); err != nil {
			a.update(func() {
				a.showError(err.Error())
				a.fetchThreads()
			})
			return
		}
		a.update(func() {
			if a.current == id {
				a.artBind(id)
			}
		})
	}()
}

// mvRefileToUncategorized moves a thread out of a project into Uncategorized:
// when the thread has generated outputs in a local project folder and the
// server supports POST /api/workspaces/session, it provisions an uncategorized
// date folder (<sessionRoot>/<YYYY-MM-DD>/<slug>), moves those outputs into
// its outputs/ (leaving links behind), and assigns that session workspace to
// the thread (Discord: Lifesign). Otherwise it clears workspaceId to null.
func (a *App) mvRefileToUncategorized(id, title, from string, msgs []api.Message) {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		var patch any
		var newWS *api.Workspace
		if src, err := c.ArtWorkspace(a.ctx, from); err == nil && src != nil && src.RemoteHostID == nil && src.Path != "" {
			if len(msgs) == 0 {
				if tw, err := c.Thread(a.ctx, id); err == nil && tw != nil {
					msgs = tw.Messages
				}
			}
			if files := mvThreadOutputFiles(src.Path, msgs); len(files) > 0 {
				if ws, err := c.CreateSessionWorkspace(a.ctx, title, ""); err == nil && ws != nil && ws.ID != "" && ws.Path != "" {
					mvMoveFileList(src.Path, files, filepath.Join(ws.Path, mvOutputsDir))
					patch = ws.ID
					newWS = ws
				}
			}
		}
		if _, err := c.UpdateThread(a.ctx, id, map[string]any{"workspaceId": patch, "skipUpdatedAt": true}); err != nil {
			a.update(func() {
				a.showError(err.Error())
				a.fetchThreads()
			})
			return
		}
		a.update(func() {
			if newWS != nil {
				sid := newWS.ID
				if th := a.threadByID(id); th != nil {
					th.WorkspaceID = &sid
				}
				if ts := a.states[id]; ts != nil && ts.data != nil {
					next := *ts.data
					next.WorkspaceID = &sid
					ts.data = &next
				}
				if a.current == id {
					a.artBind(id)
				}
			} else if s := a.artS(); !s.hd && s.threadID == id {
				a.artWorkspaceLeft()
				s.wsID, s.wsPath, s.wsRemoteHostID = "", "", ""
			}
		})
	}()
}

// mvShared reports whether a listed thread other than id works in
// workspace from too.
func (a *App) mvShared(id, from string) bool {
	for i := range a.threads {
		t := &a.threads[i]
		if t.ID != id && t.WorkspaceID != nil && *t.WorkspaceID == from {
			return true
		}
	}
	return false
}
