package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// lgFolderID marks the place of a folder that is no project yet.
const lgFolderID = "\x01dir:"

// lgFolderOf is the folder of such a place.
func lgFolderOf(id string) (string, bool) { return strings.CutPrefix(id, lgFolderID) }

// lgFolders are the folders of the agents' workspaces on the computer whose
// Legion is shown that no project there holds: a workspace made on the
// agents' side was not to be had for a squad, and the page took another
// project instead (X: @Gordo_Cheung).
func (a *App) lgFolders() []api.Workspace {
	if a.hds.reg == nil {
		return nil
	}
	host := a.lgHost()
	if host == "" {
		host = herdr.LocalHostID
	}
	s := a.hds.reg.Store(host)
	if s == nil {
		return nil
	}
	return lgFoldersIn(s.State().Snapshot, a.lgProjects())
}

func lgFoldersIn(snap herdr.Snapshot, projects []api.Workspace) []api.Workspace {
	var out []api.Workspace
	for _, w := range snap.Workspaces {
		dir := lgSpaceFolder(snap, w)
		held := func(p api.Workspace) bool { return lgUnder(dir, p.Path) }
		if dir == "" || slices.ContainsFunc(projects, held) || slices.ContainsFunc(out, func(p api.Workspace) bool { return p.Path == dir }) {
			continue
		}
		name := w.Label
		if name == "" {
			name = rcBase(dir)
		}
		out = append(out, api.Workspace{ID: lgFolderID + dir, Path: dir, Name: name})
	}
	return out
}

// lgSpaceFolder is the folder a workspace's agents work in: its own, else
// the one all its chats share. "" for none, for a home folder or a whole
// drive, for a worktree (its repository is the project) and for one on
// another machine.
func lgSpaceFolder(snap herdr.Snapshot, w herdr.Workspace) string {
	if w.Machine != "" || w.WorktreeOf != "" {
		return ""
	}
	dir := w.Folder
	if dir == "" {
		for _, pn := range snap.Panes {
			if pn.Cwd == "" || !w.Has(pn.WorkspaceID) {
				continue
			}
			if dir != "" && dir != pn.Cwd {
				return ""
			}
			dir = pn.Cwd
		}
	}
	if herdr.ShortCwd(dir) == "~" || dir == hdcHome() || strings.Trim(dir, `/\`) == "" || strings.HasSuffix(strings.TrimRight(dir, `/\`), ":") {
		return ""
	}
	return dir
}

// lgPaneFolder is the folder of the workspace the shown agent is in, as a
// place; "" when its folder makes none.
func (a *App) lgPaneFolder(host, pane string) string {
	if a.hds.reg == nil {
		return ""
	}
	s := a.hds.reg.Store(host)
	if s == nil {
		return ""
	}
	snap := s.State().Snapshot
	pn := snap.FindPane(pane)
	if pn == nil {
		return ""
	}
	if ws := snap.SpaceOf(pn.WorkspaceID); ws != nil {
		if dir := lgSpaceFolder(snap, *ws); dir != "" {
			return lgFolderID + dir
		}
	}
	return ""
}

// lgPlace is the project (or the agents' folder) a new squad is for.
func (a *App) lgPlace() *api.Workspace {
	st := a.lg()
	ps := a.lgProjects()
	dir, folder := lgFolderOf(st.place)
	for i := range ps {
		if ps[i].ID == st.place || (folder && ps[i].Path == dir) {
			st.place = ps[i].ID
			return &ps[i]
		}
	}
	fs := a.lgFolders()
	if folder {
		for i := range fs {
			if fs[i].Path == dir {
				return &fs[i]
			}
		}
		return &api.Workspace{ID: st.place, Path: dir, Name: rcBase(dir)} // its workspace was closed meanwhile
	}
	if ps = append(ps, fs...); len(ps) > 0 {
		st.place = ps[0].ID
		return &ps[0]
	}
	return nil
}

// lgPlaceMenu lists the projects, then the agents' folders, then the way
// to add another.
func (a *App) lgPlaceMenu(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	ps, fs := a.lgProjects(), a.lgFolders()
	names := map[string]int{}
	for _, w := range append(slices.Clone(ps), fs...) {
		names[sbWsName(&w)]++
	}
	row := func(w api.Workspace) {
		label := sbWsName(&w)
		if names[label] > 1 {
			label += " · " + herdr.ShortCwd(w.Path)
		}
		it := hdsPopItem(c, p, "lg-pl:"+w.ID, nil, label, p.Foreground, false)
		it.Children(func() {
			if w.ID == st.place {
				ui.Icon(c, bdICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
			}
		})
		if it.Clicked() {
			st.placeOpen = false
			st.place = w.ID
		}
	}
	ui.Scroll(c.Key("lg-pl-list")).FillWidth().MaxHeight(312).Children(func() {
		for _, w := range ps {
			row(w)
		}
		if len(ps) > 0 && len(fs) > 0 {
			hdsPopSep(c, p)
		}
		for _, w := range fs {
			row(w)
		}
	})
	hdsPopSep(c, p)
	if hdsPopItem(c, p, "lg-pl-add", sbIFolderPlus, i18n.T("workspace.addWorkspace", "Add Project"), p.Foreground, false).Clicked() {
		st.placeOpen = false
		a.lgAddProject()
	}
}

// lgMake makes a squad at pl. A folder that is no project yet is added as
// one first: an Alma member's chat works in its project's folder.
func (a *App) lgMake(name string, pl api.Workspace, run func(ctx context.Context, cl *api.Client, project, cwd string) (*api.LegionSquad, error)) {
	st, target := a.lg(), a.lgApp()
	var made *api.LegionSquad
	var added *api.Workspace
	a.lgDo(name, func(ctx context.Context, cl *api.Client) (err error) {
		id, cwd := pl.ID, ""
		if dir, ok := lgFolderOf(pl.ID); ok {
			ws, err := cl.CreateWorkspace(ctx, dir, pl.Name)
			var ae *api.Error
			switch {
			case err == nil:
				id, added = ws.ID, ws
			case errors.As(err, &ae) && ae.Status == http.StatusConflict:
				id, cwd = "", dir // known there, only not in this list
			default:
				return err
			}
		}
		made, err = run(ctx, cl, id, cwd)
		return err
	}, func(err error) {
		if added != nil {
			lgAdded(st, target, added)
		}
		if err == nil {
			a.lgPutOf(st, made)
		}
	})
}

// lgAdded shows a project just made, before the list with it is read again:
// until then the page took the first project of the old list for it.
func lgAdded(st *lgState, target *App, ws *api.Workspace) {
	if !slices.ContainsFunc(target.sb.workspaces, func(w api.Workspace) bool { return w.ID == ws.ID }) {
		target.sb.workspaces = append(slices.Clone(target.sb.workspaces), *ws)
	}
	target.ux72Joined(ws.ID) // ux72_spaces.go: into the workspace in view
	st.place = ws.ID
	target.sbFetchWorkspaces()
}
