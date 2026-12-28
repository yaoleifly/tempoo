package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Show in Project (Discord: Lifesign — with many projects open, a chat found
// by search or in Chats/GTD could not be placed in the Projects tree): the
// sidebar goes to Projects, the chat's project opens (its fold too, when
// the chat sits past the recent few), the list scrolls to the row, and the
// chat is opened so the row carries the selection. A thread opened from
// the palette while in Projects is revealed the same way, without the mode
// change.

func init() {
	palHooks["action:show-in-project"] = func(a *App) { a.sbReveal(a.current, true) }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:show-in-project", labelKey: "sidebar.contextMenu.showInProject", label: "Show in Project",
			keywords: []string{"reveal", "locate", "find in sidebar", "project tree", "show in sidebar", "定位", "所属项目"}, icon: luTarget, needsThread: true})
}

// sbShowInProjectLabel is the thread menu's item.
func sbShowInProjectLabel() string {
	return i18n.T("sidebar.contextMenu.showInProject", "Show in Project")
}

// sbReveal shows id in the Projects tree; toProjects switches the sidebar
// there first (it does nothing in another mode otherwise).
func (a *App) sbReveal(id string, toProjects bool) {
	t := a.threadByID(id)
	if t == nil || ux38Archived(t) {
		return
	}
	if a.sidebarMode != "project" {
		if !toProjects {
			return
		}
		a.setSidebarMode("project")
	}
	a.sidebarShown = true
	if a.current != id {
		a.navigate(id)
	}
	a.sb.revealID = id
	a.sb.proj.rev++
}

// sbRevealPrep runs in sbProjBuild once the groups are known and before
// the items are flattened: it opens what hides the thread. It reports
// whether the thread was found.
func (a *App) sbRevealPrep(groups []sbProjGroup, idleFrom int) bool {
	s := &a.sb
	id := s.revealID
	for gi := range groups {
		g := &groups[gi]
		for k, ti := range g.threads {
			if a.sbThread(ti).ID != id {
				continue
			}
			if s.projCollapsed[g.id] {
				delete(s.projCollapsed, g.id)
				a.sbSaveCollapsed()
			}
			if s.mo.closeID == g.id {
				s.mo.closeID = ""
			}
			nested := id != a.current && a.sbRevealUnfold(g, a.sbThread(ti)) // the open chat is never folded away
			if n := a.sbRecentN(); k >= n || nested && len(g.threads) > n {
				if s.projRevealed == nil {
					s.projRevealed = map[string]bool{}
				}
				s.projRevealed[g.id] = true
			}
			if gi >= idleFrom {
				s.projIdleShown = true
			}
			return true
		}
	}
	return false
}

// sbRevealUnfold opens t's chat group and the Leads it sits under in g. It
// reports whether t sits under one: its place in the list is then its
// Lead's, not its own.
func (a *App) sbRevealUnfold(g *sbProjGroup, t *api.Thread) bool {
	if tg := sbGroupOf(t); tg != nil && a.sbGroupCollapsed(tg.ID) {
		a.sbToggleGroupCollapsed(tg.ID)
	}
	listed := make(map[string]bool, len(g.threads))
	for _, ti := range g.threads {
		listed[a.sbThread(ti).ID] = true
	}
	nest, parentOf := &a.leadHub().nest, a.sbNestParents()
	up := parentOf[t.ID]
	nested := listed[up]
	for d := 0; listed[up] && d <= len(listed); up, d = parentOf[up], d+1 {
		if a.leadFolded(up) {
			if nest.folded == nil {
				nest.folded = map[string]bool{}
			}
			nest.folded[up] = false
		}
	}
	return nested
}

// sbRevealScroll runs after the items are flattened: the list scrolls to
// the row, centred.
func (a *App) sbRevealScroll() {
	s := &a.sb
	id := s.revealID
	s.revealID = ""
	for i := range s.projItems {
		it := &s.projItems[i]
		if it.kind == sbPKRow && a.sbThread(it.ti).ID == id {
			s.projList.ScrollTo(i+s.projLead, ui.Center)
			return
		}
	}
}

// sbProjectAdded follows adding dir as a project: made is the new one, nil
// when the folder was one already. The list goes to it and lights its
// header. The projects are by name and a new one has no chat, so it came
// out of sight in a long list, and a folder added before did nothing at
// all: people added the same project over and over (X: @Gordo_Cheung).
func (a *App) sbProjectAdded(dir string, made *api.Workspace) {
	if made != nil {
		a.ux72Joined(made.ID) // ux72_spaces.go: into the workspace in view
	}
	a.sbFetchWorkspacesThen(func() {
		ws := made
		if ws == nil {
			ws = openPathMatchDir(a.sb.workspaces, dir)
		}
		if ws != nil {
			a.sbRevealProject(a.ux39Root(ws.ID))
		}
	})
}

// sbRevealProject shows the project id's header in the Projects tree. What
// keeps the list to other projects gives way: the picked workspace to the
// project's own, a one-off filter to all.
func (a *App) sbRevealProject(id string) {
	if id == "" || a.sidebarMode != "project" {
		return
	}
	if a.ux39ScopeKey() != "" && !a.ux39In(id) {
		if a.ux72Cur() != nil {
			a.ux72Select(a.ux72SpaceOf(id))
		} else {
			a.ux39SetAll(nil)
		}
	}
	a.sb.revealProj = id
	a.sb.proj.rev++
}

// sbRevealProjPrep opens the empty projects' fold when the project to show
// is in it.
func (a *App) sbRevealProjPrep(groups []sbProjGroup, idleFrom int) {
	s := &a.sb
	if s.revealProj == "" {
		return
	}
	for gi := idleFrom; gi < len(groups); gi++ {
		if groups[gi].id == s.revealProj {
			s.projIdleShown = true
			return
		}
	}
}

// sbRevealProjScroll scrolls to the project's header, centred, and lights it.
func (a *App) sbRevealProjScroll() {
	s := &a.sb
	id := s.revealProj
	if id == "" {
		return
	}
	s.revealProj = ""
	for i := range s.projItems {
		it := &s.projItems[i]
		if it.kind == sbPKHeader && s.proj.groups[it.g].id == id {
			s.projList.ScrollTo(i+s.projLead, ui.Center)
			s.mo.hlProj, s.mo.hlProjAt = id, time.Time{} // the next frame starts it
			return
		}
	}
}
