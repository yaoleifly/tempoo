package app

// ux42. T3Code filters its thread list from a project combobox: a search
// field over its projects, a click keeps to one, Shift+click adds or
// drops one and keeps the list open, and All projects clears it. Alma's
// scope (ux39) came only from a thread's menu, one project at a time.
// Now the sidebar footer carries the filter: an icon while every project
// shows, the project's name (or how many) once the list keeps to some.

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var luListFilter = lucide(`<path d="M2 5h20"></path><path d="M6 12h12"></path><path d="M9 19h6"></path>`)

type ux42State struct {
	open, focused bool
	pres          presence
	q             string
	hi            int
	// ux72: the workspace row being named ("+new" for a new one,
	// "proj:<id>" for a project), its text, and the workspace whose
	// delete waits for a second click.
	editing, edit string
	editFocused   bool
	armed         string
	// ux73: the project whose right-click menu (rename, workspaces) is open.
	menu string
}

var ux42 ux42State

// ux42Projects are the projects to pick from, as the sidebar orders them:
// no worktrees (they file under their project), no temporary folders and
// no archived projects. The list is fetched with the archived ones, which
// the sidebar hides; this picker showed them still, so a project gone
// from All projects could be checked into a workspace (Discord: Lifesign).
func (a *App) ux42Projects(q string) []*api.Workspace {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []*api.Workspace
	for i := range a.sb.workspaces {
		ws := &a.sb.workspaces[i]
		if ws.IsWorktree || ws.IsTemporary || sbWsArchived(ws) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sbWsName(ws)), q) {
			continue
		}
		out = append(out, ws)
	}
	return out
}

// ux42Pick is a click on an item: "" for All, "space:<id>" a workspace
// (ux72), "+new" to name a new one, else a project. A project with Shift
// adds or drops it and the list stays open; while a workspace is picked
// a project checks in or out of it.
func (a *App) ux42Pick(id string, shift bool) {
	switch {
	case id == "":
		a.ux39SetAll(nil)
	case id == "+new":
		ux42.editing, ux42.edit, ux42.editFocused = "+new", "", false
		return
	case strings.HasPrefix(id, "space:"):
		a.ux72Select(strings.TrimPrefix(id, "space:"))
	case a.ux72Cur() != nil:
		a.ux72Toggle(id)
		return
	case shift:
		sc := a.ux39Scopes()
		out := sc[:0:0]
		for _, s := range sc {
			if s != id {
				out = append(out, s)
			}
		}
		if len(out) == len(sc) {
			out = append(out, id)
		}
		a.ux39SetAll(out)
		return
	default:
		a.ux39SetAll([]string{id})
	}
	ux42.open = false
}

// ux42Commit ends naming a workspace: a new one is made and picked, an
// old one renamed.
func (a *App) ux42Commit() {
	st := &ux42
	switch st.editing {
	case "":
		return
	case "+new":
		a.ux72Create(st.edit)
	default:
		if id, ok := strings.CutPrefix(st.editing, "proj:"); ok {
			if n := strings.TrimSpace(st.edit); n != "" && n != a.ux42Name(id) {
				a.pjPatchWorkspace(id, map[string]any{"name": n}, func(w *api.Workspace) { w.Name = n })
			}
			break
		}
		a.ux72Rename(st.editing, st.edit)
	}
	st.editing, st.edit = "", ""
}

// ux42Label is the trigger's text: "" for all, else the workspace, the
// project or how many.
func (a *App) ux42Label() string {
	if sp := a.ux72Cur(); sp != nil {
		name, _ := clipChars(sp.Name, 18)
		return name
	}
	sc := a.ux39Scopes()
	switch len(sc) {
	case 0:
		return ""
	case 1:
		name, _ := clipChars(a.ux42Name(sc[0]), 18)
		return name
	}
	return i18n.T("sidebar.contextMenu.projectsCount", "{{count}} projects", "count", fmt.Sprint(len(sc)))
}

// ux42Filter is the footer's trigger and its list.
func (a *App) ux42Filter(c *ui.Context, p *theme.Palette) {
	label := a.ux42Label()
	if label == "" && len(a.ux42Projects("")) < 2 && len(a.ux72Spaces()) == 0 && !ux42.open {
		return
	}
	title := i18n.T("sidebar.contextMenu.spaceTitle", "Workspaces and projects")
	var b ui.Element
	if label != "" {
		icon := luFolderTree
		if a.ux72Cur() != nil {
			icon = luLayers
		}
		ui.Box(c).Width(4.875).Shrink(0)
		b = ui.ButtonBase(c.Key("ux42-trigger")).Shrink(0).Gap(4.875).AlignItems(ui.Center).Label(title).Tooltip(title)
		a.sbmoPillLook(c, p, b, icon, label)
	} else {
		a.sbFootGap(c)
		b = footIcon(c, p, "ux42-trigger", luLayers, title, ux42.open, nil)
	}
	if b.Clicked() {
		ux42.open = !ux42.open
		if ux42.open {
			ux42.q, ux42.hi, ux42.focused = "", 0, false
			ux42.editing, ux42.edit, ux42.armed, ux42.menu = "", "", "", ""
		}
	}
	a.ux42Popover(c, p, b)
}

// ux42Items are the list's items in order: All, the workspaces and New
// workspace (none while searching), then the projects.
func (a *App) ux42Items(q string) []string {
	var ids []string
	if strings.TrimSpace(q) == "" {
		ids = append(ids, "")
		for _, sp := range a.ux72Spaces() {
			ids = append(ids, "space:"+sp.ID)
		}
		ids = append(ids, "+new")
	}
	for _, ws := range a.ux42Projects(q) {
		ids = append(ids, ws.ID)
	}
	// Uncategorized, the chats of no project, files into a workspace like a
	// project (Discord: Lifesign, 工作区无法绑定未分类).
	if t := strings.ToLower(strings.TrimSpace(q)); t == "" || strings.Contains(strings.ToLower(mvUncatLabel()), t) {
		ids = append(ids, sbUncat)
	}
	return ids
}

// ux42Name is a scope member's name: a project's, or Uncategorized.
func (a *App) ux42Name(id string) string {
	if id == sbUncat {
		return mvUncatLabel()
	}
	return sbWsName(a.sbWorkspace(id))
}

func (a *App) ux42Popover(c *ui.Context, p *theme.Palette, trig ui.Element) {
	st := &ux42
	open := st.open
	shown := st.pres.shown(open)
	if !shown {
		return
	}
	ids := a.ux42Items(st.q)
	st.hi = min(max(st.hi, 0), max(len(ids)-1, 0))
	cur := a.ux72Cur()
	all := cur == nil && len(a.ux39Scopes()) == 0
	names := map[string]ux72Space{}
	for _, sp := range a.ux72Spaces() {
		names[sp.ID] = sp
	}
	unread := a.ux42Unread()
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(0, 0, 4, 0)
		popShadow(panel.Width(234).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		st.pres.radix(panel, open, 0, slide, 0, 1)
		panel.Children(func() {
			ui.Row(c).Padding(0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, luSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				ph := i18n.T("workspace.searchProjects", "Search projects…")
				in := ui.TextInputBase(c.Key("ux42-search"), &st.q).PlainSelection().Placeholder(ph).Label(ph).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, 6.5).Background(ui.Transparent).BorderWidth(0)
				if !st.focused {
					in.Focus()
					st.focused = true
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods&^ui.Shift != 0 || k.Mods == ui.Shift && k.Key != ui.KeyEnter {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						st.hi = min(st.hi+1, len(ids)-1)
					case ui.KeyUp:
						st.hi = max(st.hi-1, 0)
					case ui.KeyEnter:
						if st.hi < len(ids) {
							a.ux42Pick(ids[st.hi], k.Mods == ui.Shift)
						}
					case ui.KeyEscape:
						st.open = false
					default:
						return false
					}
					return true
				})
			})
			if len(ids) == 0 {
				ui.Text(c, i18n.T("workspace.searchNoResults", "No matching projects")).Padding(19.5, 0).TextAlign(ui.Center).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				return
			}
			ui.Scroll(c.Key("ux42-list")).MaxHeight(360).Padding(3.25).Children(func() {
				projects := false
				for i, id := range ids {
					spID, isSpace := strings.CutPrefix(id, "space:")
					if st.editing != "" && (id == "+new" && st.editing == "+new" || isSpace && st.editing == spID || st.editing == "proj:"+id) {
						a.ux42EditRow(c, p)
						continue
					}
					name, on, icon, fg := i18n.T("sidebar.contextMenu.allProjects", "All projects"), all, luListFilter, p.Foreground
					isProject := !isSpace && id != "" && id != "+new"
					switch {
					case isSpace:
						name, on, icon = names[spID].Name, cur != nil && cur.ID == spID, luLayers
					case id == "+new":
						name, on, icon, fg = i18n.T("sidebar.contextMenu.spaceNew", "New workspace"), false, sbIPlus, p.MutedForeground
					case id != "":
						if !projects {
							projects = true
							if i > 0 {
								ui.Box(c).Height(1).Background(p.Border).Margin(3.25, -3.25)
							}
						}
						name, icon = a.ux42Name(id), luFolder
						if cur != nil {
							on = a.ux72SpaceOf(id) == cur.ID
						} else {
							on = a.ux39In(id)
						}
					}
					it := ui.ButtonBase(c.Key("ux42-"+id)).Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).Label(name)
					if i == st.hi {
						it.Background(p.Muted)
					}
					hov := it.Hovered()
					if hov && st.hi != i {
						st.hi = i
					}
					acted := false
					it.Children(func() {
						ui.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
						ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).TextAlign(ui.Start)
						if id == "" && len(unread) > 0 || isSpace && ux42SpaceUnread(names[spID], unread) || isProject && unread[id] {
							ui.Box(c).Size(6, 6).Radius(3).Background(sbNewsInk(p)).Shrink(0)
						}
						if isSpace && (hov || st.armed == spID) {
							acted = a.ux42SpaceActions(c, p, names[spID])
							return
						}
						if isSpace && !on {
							ui.Text(c, a.ux72Count(names[spID])).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
							return
						}
						// ux73: a project in another workspace says which.
						if isProject {
							if in := a.ux72SpaceOf(id); in != "" && (cur == nil || cur.ID != in) {
								tag, _ := clipChars(names[in].Name, 10)
								ui.Text(c, tag).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(0)
							}
						}
						if isProject && cur == nil {
							acted = a.ux42Check(c, p, id, name, on, hov || i == st.hi || !all)
							return
						}
						op := float32(0)
						if on {
							op = 1
						}
						ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
					})
					if isProject && it.RightClicked() && (id != sbUncat || len(names) > 0) {
						st.menu = id
					}
					if isProject && st.menu == id {
						a.ux42SpaceMenu(c, p, it, id)
					}
					if isSpace && !hov && st.armed == spID && !acted {
						st.armed = ""
					}
					if it.Clicked() && open && !acted {
						a.ux42Pick(id, it.ClickModifiers()&ui.Shift != 0)
					}
				}
			})
			if len(unread) > 0 {
				ft := ui.Row(c).Padding(3.25).BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
				ft.Children(func() {
					mb := ui.ButtonBase(c.Key("ux42-markread")).Grow(1).Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).Label(ux42MarkAllLabel())
					if mb.Hovered() {
						mb.Background(p.Muted)
					}
					mb.Children(func() {
						ui.Icon(c, luCheckCheck).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
						ui.Text(c, ux42MarkAllLabel()).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1).Grow(1).TextAlign(ui.Start)
					})
					if mb.Clicked() && open {
						a.ux42MarkAllRead()
					}
				})
			}
		})
	})
	if open && !shown {
		st.open = false
	}
}

// ux42Check is a project row's box: a click adds the project to the
// filter or drops it, and the list stays open, as Shift+click does; the
// row itself still keeps to that one project. Shift+click alone hid
// picking several (Discord: EC). The empty box shows on the row under the
// pointer and on every row once some are picked. It reports whether it
// was clicked.
func (a *App) ux42Check(c *ui.Context, p *theme.Palette, id, name string, on, show bool) bool {
	label := i18n.T("sidebar.contextMenu.filterAdd", "Add {{name}} to the filter", "name", name)
	if on {
		label = i18n.T("sidebar.contextMenu.filterDrop", "Take {{name}} out of the filter", "name", name)
	}
	b := ui.ButtonBase(c.Key("ux42-chk-"+id)).Size(19.5, 19.5).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(label).Tooltip(label)
	hov := b.Hovered()
	b.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(3.25).Justify(ui.Center).AlignItems(ui.Center)
		switch {
		case on:
			box.Background(p.Primary).Children(func() {
				ui.Icon(c, luCheck).Size(10, 10).TextColor(p.PrimaryForeground)
			})
		case show || hov:
			fg := p.MutedForeground.Alpha(0.6)
			if hov {
				fg = p.Foreground
			}
			box.Border(1, fg)
		}
	})
	if b.Clicked() && ux42.open {
		a.ux42Pick(id, true)
		return true
	}
	return false
}

// ux42SpaceMenu is a project's right-click menu in the list (ux73):
// Rename, which names it in place, then the workspaces to move it to
// beside the row, its own checked; a click there takes it out of that
// workspace (Discord: jym asked to rename projects here).
func (a *App) ux42SpaceMenu(c *ui.Context, p *theme.Palette, row ui.Element, project string) {
	st := &ux42
	shown := true
	in := a.ux72SpaceOf(project)
	ui.PopoverBase(c, row, &shown, func(panel ui.Element) {
		panel.AttachTo(row, ui.AnchorEnd, ui.AnchorStart).MarginStart(6)
		popShadow(panel.Width(176).Padding(3.25).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			if project != sbUncat && sbMenuItem(c, p, "ux73-rename", luPencil, p.MutedForeground, i18n.T("sidebar.contextMenu.rename", "Rename"), p.Foreground, nil).Clicked() && st.menu == project {
				st.editing, st.edit, st.editFocused, st.armed = "proj:"+project, a.ux42Name(project), false, ""
				st.menu = ""
			}
			spaces := a.ux72Spaces()
			if len(spaces) == 0 {
				return
			}
			if project != sbUncat {
				ui.Box(c).Height(1).Background(p.Border).Margin(3.25, -3.25)
			}
			ui.Text(c, i18n.T("sidebar.contextMenu.spaceMove", "Workspace")).Padding(4.875, 6.5).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
			for _, sp := range spaces {
				var tr func()
				if sp.ID == in {
					tr = func() { ui.Icon(c, luCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0).MarginStart(6.5) }
				}
				if sbMenuItem(c, p, "ux73-"+sp.ID, luLayers, p.MutedForeground, sp.Name, p.Foreground, tr).Clicked() && st.menu == project {
					to := sp.ID
					if sp.ID == in {
						to = ""
					}
					a.ux72Move(project, to)
					st.menu = ""
				}
			}
		})
	})
	if !shown {
		st.menu = ""
	}
}

// ux42SpaceActions are a hovered workspace's rename and delete; delete
// asks for a second click. It reports whether one was clicked.
func (a *App) ux42SpaceActions(c *ui.Context, p *theme.Palette, sp ux72Space) bool {
	st := &ux42
	btn := func(key string, icon *ui.SVG, label string, fg, bg ui.Color) bool {
		b := ui.ButtonBase(c.Key(key)).Size(19.5, 19.5).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(label).Tooltip(label)
		if b.Hovered() && bg == (ui.Color{}) {
			bg = p.Foreground.Alpha(0.08)
		}
		b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg)
		})
		return b.Clicked()
	}
	if btn("ren", luPencil, i18n.T("sidebar.contextMenu.spaceRename", "Rename"), p.MutedForeground, ui.Color{}) {
		st.editing, st.edit, st.editFocused, st.armed = sp.ID, sp.Name, false, ""
		return true
	}
	if st.armed == sp.ID {
		if btn("del", luTrash2, i18n.T("common.confirmDelete", "Click again to confirm"), colorWhite, p.Destructive) {
			st.armed = ""
			a.ux72Delete(sp.ID)
			return true
		}
		return false
	}
	if btn("del", luTrash2, i18n.T("common.delete", "Delete"), p.MutedForeground, ui.Color{}) {
		st.armed = sp.ID
		return true
	}
	return false
}

// ux42EditRow names a workspace in place: Enter keeps the name, Escape
// drops it.
func (a *App) ux42EditRow(c *ui.Context, p *theme.Palette) {
	st := &ux42
	ph := i18n.T("sidebar.contextMenu.spaceName", "Workspace name")
	if strings.HasPrefix(st.editing, "proj:") {
		ph = i18n.T("sidebar.contextMenu.rename", "Rename")
	}
	ui.Row(c.Key("ux42-edit-row")).Padding(1.625, 3.25).Gap(6.5).AlignItems(ui.Center).Children(func() {
		in := ui.TextInputBase(c.Key("ux42-edit"), &st.edit).Placeholder(ph).Label(ph).
			PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
			Grow(1).Height(26).Padding(0, 6.5).Radius(radiusSm).Background(p.Background).Border(1, p.Ring)
		if !st.editFocused {
			in.Focus()
			st.editFocused = true
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyEnter:
				a.ux42Commit()
			case ui.KeyEscape:
				st.editing, st.edit = "", ""
			default:
				return false
			}
			return true
		})
	})
}
