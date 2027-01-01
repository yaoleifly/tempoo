package app

// HerdrDialogs: rename a tab or workspace, confirm closing one, open a new
// workspace. Adding and managing computers are in hdm_dialogs.go.

import (
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsAsk opens the rename or close dialog for pd.
func (a *App) hdsAsk(pd *hdsPending) {
	s := &a.hds
	if pd.host == "" {
		pd.host = s.askHost
	}
	s.pending = pd
	s.renameErr, s.renameBusy, s.renameSelected, s.closeSkip, s.deleteRecord = "", false, false, false, false
	switch pd.kind {
	case "renameTab":
		// origin prefills the raw label: an unnamed tab opens empty.
		s.renameText = pd.tab.Label
	case "renameWorkspace":
		s.renameText = pd.ws.Label
	case "newGroup":
		s.renameText = ""
	case "renameGroup":
		s.renameText = pd.group.Name
	case "renameSmartCat":
		s.renameText = pd.smartCat.Name
	}
}

// hdsOpenNewWorkspace opens the new-workspace dialog on the selected
// computer's store.
func (a *App) hdsOpenNewWorkspace(sel hdsSel) {
	s := &a.hds
	if sel.Store == nil {
		return
	}
	s.newWs, s.newWsStore = true, sel.Store
	s.newWsFolder, s.newWsName = "", ""
	s.newWsAgent = a.hdsFallbackAgent(sel.State.Installed)
	sel.Store.RefreshAgents()
	s.newWsBusy, s.newWsErr = false, ""
	s.newWsDirs, s.newWsDirIn, s.newWsDirsOpen = nil, "", false
	s.browse.open = false
	s.newWsMachine = ""
	a.hdsLoadMachines(sel.Store)
}

// hdsInstalled is st's installed agents; nil (every kind) without a store.
func hdsInstalled(st *herdr.Store) []herdr.AgentKind {
	if st == nil {
		return nil
	}
	return st.State().Installed
}

func (a *App) hdsDialogs(c *ui.Context, p *theme.Palette, sel hdsSel) {
	a.hdsChatDialogs(c, p, sel)
	a.hdmDialogs(c, p, sel)
}

// hdsDialogsAlone draws them with the sidebar closed, which else does: ⌘W
// and the chat's other keys ask there too.
func (a *App) hdsDialogsAlone(c *ui.Context, p *theme.Palette) {
	a = a.rcRoot()
	if pr := &a.hds.closePres; a.hds.pending != nil || pr.was || pr.leaving {
		a.hdsChatDialogs(c, p, a.hdsSelected())
	}
}

// hdsChatDialogs is hdsDialogs but the computers' (hdmDialogs), for the
// agents in Alma's sidebar (hds_merge.go).
func (a *App) hdsChatDialogs(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	if s.pending != nil {
		s.pendingShown = s.pending
	}
	pd := s.pendingShown
	if pd != nil {
		sel = a.hdsOnHost(sel, pd.host)
	}
	renaming := s.pending != nil && (strings.HasPrefix(s.pending.kind, "rename") || s.pending.kind == "newGroup")
	closing := s.pending != nil && strings.HasPrefix(s.pending.kind, "close")
	// The one last asked about stays shown while it leaves.
	if pd != nil && (strings.HasPrefix(pd.kind, "rename") || pd.kind == "newGroup") {
		a.hdsRenameDialog(c, p, sel, *pd, renaming)
	}
	if pd != nil && strings.HasPrefix(pd.kind, "close") {
		a.hdsCloseDialog(c, p, sel, *pd, closing)
	}
	if pd != nil && pd.kind == "deleteChat" {
		a.hdsDeleteDialog(c, p, sel, *pd, s.pending != nil && s.pending.kind == "deleteChat")
	}
	if pd != nil && pd.kind == "mergePR" {
		a.hdsMergeDialog(c, p, sel, *pd, s.pending != nil && s.pending.kind == "mergePR")
	}
	if pd != nil && strings.HasPrefix(pd.kind, "moveAll") {
		a.hdsMoveAllDialog(c, p, sel, *pd, s.pending != nil && strings.HasPrefix(s.pending.kind, "moveAll"))
	}
	if pd != nil && pd.kind == "archiveAllDone" {
		a.hdsArchiveAllDoneDialog(c, p, sel, *pd, s.pending != nil && s.pending.kind == "archiveAllDone")
	}
	a.hdsNewWorkspaceDialog(c, p, sel)
	a.hdsFoldersDialog(c, p, sel)
	a.hdsWorktreeDialog(c, p, sel)
	a.hdsArchiveDialog(c, p, sel)
}

// hdsRenameDialog is RenameDialog: max-w-[400px], one field, Enter renames.
func (a *App) hdsRenameDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s := &a.hds
	title := i18n.T("herdr.rename.tabTitle", "Rename tab")
	confirmLbl := i18n.T("herdr.rename.rename", "Rename")
	placeholder := i18n.T("herdr.rename.placeholder", "Name")
	switch pd.kind {
	case "renameWorkspace":
		title = i18n.T("herdr.rename.workspaceTitle", "Rename workspace")
	case "newGroup":
		title = i18n.T("herdr.groups.newTitle", "New group")
		confirmLbl = i18n.T("common.create", "Create")
		placeholder = i18n.T("herdr.groups.namePlaceholder", "Group name")
	case "renameGroup":
		title = i18n.T("herdr.groups.renameTitle", "Rename group")
		placeholder = i18n.T("herdr.groups.namePlaceholder", "Group name")
	case "renameSmartCat":
		title = i18n.T("sidebar.smart.renameCategoryTitle", "Rename category")
		placeholder = i18n.T("sidebar.smart.namePlaceholder", "Category name")
	}
	cancel := func() {
		if !s.renameBusy {
			s.pending = nil
		}
	}
	submit := func() {
		if s.renameBusy {
			return
		}
		label := strings.TrimSpace(s.renameText)
		if pd.kind == "renameSmartCat" {
			if label == "" {
				s.renameErr = i18n.T("sidebar.smart.emptyName", "Enter a category name")
				return
			}
			hostID := ""
			if sel.Host != nil {
				hostID = sel.Host.ID
			}
			a.hdsSmartRename(hostID, pd.smartCat.ID, label)
			s.pending = nil
			return
		}
		if pd.kind == "newGroup" || pd.kind == "renameGroup" {
			cleanName := herdr.CleanThreadGroupName(label)
			if cleanName == "" {
				s.renameErr = i18n.T("herdr.groups.emptyName", "Enter a group name")
				return
			}
			hostID := ""
			if sel.Host != nil {
				hostID = sel.Host.ID
			}
			if pd.kind == "newGroup" {
				g := herdr.ThreadGroup{ID: herdr.NewThreadGroupID(), Name: cleanName}
				a.hdsSetTabGroup(hostID, pd.tab.ID, &g)
			} else {
				a.hdsRenameGroup(hostID, pd.group.ID, cleanName)
			}
			s.pending = nil
			return
		}
		st := sel.Store
		if st == nil {
			return
		}
		s.renameBusy, s.renameErr = true, ""
		go func() {
			var err error
			if pd.kind == "renameWorkspace" {
				err = st.RenameWorkspace(a.ctx, pd.ws, label)
			} else {
				err = st.RenameTab(a.ctx, pd.tab, label)
			}
			a.update(func() {
				s.renameBusy = false
				if err != nil {
					s.renameErr = err.Error()
					return
				}
				s.pending = nil
			})
		}()
	}
	msgDialog(c, p, "hds-rename", &s.renamePres, open, cancel, 400, func() {
		g4DlgHeader(c, p, title, "")
		ui.Column(c).Gap(6.5).Padding(sgStep6, sgStep16).Children(func() {
			in := g3Input(c.Key("rename-in"), p, &s.renameText, placeholder)
			if s.renamePres.entering {
				in.Focus()
				if !s.renameSelected {
					// HerdrDialogs' onFocus select(): typing replaces the name.
					s.renameSelected = true
					in.SetTextSelection(0, len([]rune(s.renameText)))
				}
			}
			if in.Submitted() {
				submit()
			}
			if pd.kind == "renameTab" {
				a.hdsSessionTitles(c, p, herdr.SessionTitles(sel.State.Snapshot, pd.tab), func(t string) {
					s.renameText = t
					submit()
				})
			}
			if s.renameErr != "" {
				g4Xs(c, s.renameErr, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			// A named tab goes back to the name its agent and its latest
			// turn give it: the label is cleared (Discord: Lifesign).
			if pd.kind == "renameTab" && strings.TrimSpace(pd.tab.Label) != "" {
				if g4Btn(c.Key("hds-rename-auto"), p, g4B{v: g4Ghost, label: i18n.T("herdr.rename.auto", "Name automatically"), disabled: s.renameBusy}).Clicked() {
					s.renameText = ""
					submit()
				}
				ui.Spacer(c)
			}
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: confirmLbl, disabled: s.renameBusy}).Clicked() {
				submit()
			}
		})
	})
}

// hdsCloseDialog is CloseConfirm. Closing what the main area shows goes
// back to /agents.
func (a *App) hdsCloseDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s := &a.hds
	name := herdr.TabDisplayName(pd.tab)
	desc := i18n.T("herdr.close.tabDescription", "The agent in this tab quits. Its session stays on the computer.")
	action := i18n.T("herdr.close.tabAction", "Close tab")
	if pd.kind == "closeWorkspace" {
		name = pd.ws.Label
		desc = i18n.T("herdr.close.workspaceDescription", "Every tab in this workspace closes, and their agents quit.")
		action = i18n.T("herdr.close.workspaceAction", "Close workspace")
	}
	title := i18n.T("herdr.close.title", "Close {{name}}?", "name", name)
	if pd.kind == "closeWorktree" {
		title = i18n.T("herdr.worktree.removeTitle", "Remove the worktree {{name}}?", "name", pd.ws.Title())
		desc = i18n.T("herdr.worktree.removeDescription", "Its folder is deleted, with the files git ignores in it (such as .env), and the workspace closes. The branch stays.")
		action = i18n.T("herdr.worktree.remove", "Remove worktree")
	}
	cancel := func() { s.pending = nil }
	g3AlertDialog(c, p, "hds-close", &s.closePres, open, cancel, title, desc, func() {
		if pd.kind == "closeTab" {
			ui.Row(c).Grow(1).AlignSelf(ui.Center).Children(func() {
				if sCheckbox(c, p, i18n.T("sidebar.deleteConfirm.dontAskAgain", "Don't ask again"), s.closeSkip, false) {
					s.closeSkip = !s.closeSkip
				}
			})
		}
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if g3AlertButton(c.Key("ok"), p, true, action).Clicked() && open {
			s.pending = nil
			if pd.kind == "closeTab" && s.closeSkip {
				hdsCloseConfirmSet(false)
			}
			a.hdsClose(sel, pd)
		}
	})
}

func (a *App) hdsArchiveAllDoneDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s := &a.hds
	n := len(pd.archivePanes)
	title := i18n.T("sidebar.done.archiveAllTitle", "Archive the {{count}} done chats?", "count", n)
	if n == 1 {
		title = i18n.T("sidebar.done.archiveAllTitleOne", "Archive the done chat?")
	}
	desc := i18n.T("herdr.done.archiveAllDesc", "They stay available in Past chats.")
	cancel := func() { s.pending = nil }
	g3AlertDialog(c, p, "hds-archive-all-done", &s.archiveAllPres, open, cancel, title, desc, func() {
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if g3AlertButton(c.Key("confirm"), p, false, i18n.T("common.confirm", "Confirm")).Clicked() && open {
			panes := append([]string(nil), pd.archivePanes...)
			s.pending = nil
			a.hdsArchiveAllDone(sel, panes)
		}
	})
}

// hdsCloseShown is ⌘W on an agent's chat: its tab closes as from its row's
// menu, asking first unless told not to (X: @OipsAnthony). It reports
// whether there is such a chat.
func (a *App) hdsCloseShown() bool {
	sel, ok := a.convHerdrOpen()
	if !ok {
		return false
	}
	tab := sel.State.Snapshot.FindTab(sel.Pane.TabID)
	if tab == nil {
		return false
	}
	pd := hdsPending{kind: "closeTab", tab: *tab, host: sel.Host.ID}
	if hdsCloseConfirmOn() {
		a.hdsAsk(&pd)
	} else {
		a.hdsClose(sel, pd) // "Don't ask again" (hds_closeskip.go)
	}
	return true
}

// hdsClose closes the tab or workspace pd names. Closing what the main
// area shows goes back to /agents.
func (a *App) hdsClose(sel hdsSel, pd hdsPending) {
	st := sel.Store
	if st == nil {
		return
	}
	shown := a.hds.shownPane
	go func() {
		var err error
		switch pd.kind {
		case "closeWorktree":
			if err = st.RemoveWorktree(a.ctx, pd.ws); err != nil {
				a.hdsFail("herdr.worktree.removeFailed", "Couldn't remove the worktree: {{error}}", hdsWorktreeWhy(err))
				return
			}
		case "closeWorkspace":
			err = st.CloseWorkspace(a.ctx, pd.ws)
		default:
			err = st.CloseTab(a.ctx, pd.tab)
		}
		if err != nil {
			a.hdsFail("herdr.close.failed", "Couldn't close it: {{error}}", err)
			return
		}
		a.update(func() {
			if shown == "" || shown != a.hds.shownPane {
				return
			}
			pane := sel.State.Snapshot.FindPane(shown)
			if pane != nil && (pane.TabID == pd.tab.ID || pd.ws.Has(pane.WorkspaceID) && pd.kind != "closeTab") {
				a.navigate("/agents")
			}
		})
	}()
}

// hdsRecentFolders is the workspace folders currently open (falling back
// to pane cwd when a workspace reports no configured folder), busiest first;
// those of the computer itself, not of the ones it reaches over ssh.
func hdsRecentFolders(snap herdr.Snapshot) []string { return hdsRecentFoldersOn(snap, "") }

// hdsRecentFoldersOn is hdsRecentFolders of one of those.
func hdsRecentFoldersOn(snap herdr.Snapshot, machine string) []string {
	counts := map[string]int{}
	for _, pn := range snap.Panes {
		dir, on := pn.Cwd, ""
		if ws := snap.SpaceOf(pn.WorkspaceID); ws != nil {
			on = ws.Machine
			if ws.Folder != "" {
				dir = ws.Folder
			}
		}
		if on != machine {
			continue
		}
		if dir != "" {
			counts[dir]++
		}
	}
	for _, ws := range snap.Workspaces {
		if ws.Folder != "" && ws.Machine == machine && counts[ws.Folder] == 0 {
			counts[ws.Folder] = 1
		}
	}
	out := make([]string, 0, len(counts))
	for k := range counts {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if counts[out[i]] != counts[out[j]] {
			return counts[out[i]] > counts[out[j]]
		}
		return out[i] < out[j]
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// hdsEnterSpace shows a workspace just made, by its first shell pane: a
// chat agent on its new chat page, which starts it there on the first send
// (hds_launch.go), any other started already, or the shell itself.
func (a *App) hdsEnterSpace(host string, st *herdr.Store, pane string, agent herdr.AgentKind, cwd, permMode string) {
	chat := herdr.AgentHasChat(string(agent))
	snap := st.State().Snapshot
	var ws *herdr.Workspace
	if p := snap.FindPane(pane); p != nil {
		ws = snap.FindWorkspace(p.WorkspaceID)
		if ws != nil && ws.Folder != "" {
			cwd = ws.Folder
		} else if p.Cwd != "" {
			cwd = p.Cwd
		}
	}
	if !chat || ws == nil {
		if chat {
			go st.StartAgentWithPerm(agent, pane, permMode)
		}
		a.hdsOpenNewPane(host, pane)
		return
	}
	cr := &hdsCreating{id: hdsCreatingID(), host: host, store: st, ws: *ws, agent: agent, cwd: cwd, lazy: true, pane: pane}
	cr.draft = &hdcDraft{caret: -1, hov: -1, focus: true}
	a.hds.creating = cr
	a.navigate(herdr.PaneRoute(host, cr.id))
}

// hdsNewWorkspaceDialog is NewWorkspaceDialog: max-w-[480px]; a folder, a
// name, what to start in it.
func (a *App) hdsNewWorkspaceDialog(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	st := s.newWsStore
	if st == nil {
		return
	}
	cancel := func() {
		switch {
		case s.browse.naming:
			s.browse.naming = false // Escape drops the new folder's name first
		case s.browse.open:
			s.browse.open = false // then leaves the browser, not the dialog
		case !s.newWsBusy:
			s.newWs = false
		}
	}
	host := ""
	if sel.Host != nil {
		host = sel.Host.ID
	}
	// Whether the agent chosen is on an ssh computer isn't known yet.
	asking := func() bool { _, known := a.hdsNewWsKinds(st); return !known && s.newWsAgent != "" }
	create := func() {
		if s.newWsBusy || asking() {
			return
		}
		s.newWsBusy, s.newWsErr = true, ""
		label, folder, agent := strings.TrimSpace(s.newWsName), strings.TrimSpace(s.newWsFolder), s.newWsAgent
		dirs, machine := hdsDirsWithTyped(s.newWsDirs, s.newWsDirIn), s.newWsMachine
		// A chat agent waits on its new chat page, where the model and
		// thinking level are picked; the first send starts it in the
		// workspace's first shell (hds_launch.go).
		chat := herdr.AgentHasChat(string(agent))
		start := agent
		if chat {
			start = ""
		}
		permMode := hdsSavedPermMode(agent)
		go func() {
			pane, err := st.NewWorkspaceOn(a.ctx, machine, label, folder, start, dirs, permMode)
			a.update(func() {
				s.newWsBusy = false
				if err != nil {
					s.newWsErr = err.Error()
					return
				}
				s.newWs = false
				if agent == "" || pane == "" {
					return
				}
				a.hdsEnterSpace(host, st, pane, agent, folder, permMode)
			})
		}()
	}
	label := func(t string) {
		g4Text(c, t, textXs, 13, 500, p.Foreground)
	}
	msgDialog(c, p, "hds-newws", &s.newWsPres, s.newWs, cancel, 480, func() {
		if s.browse.open {
			choose := func() {
				if s.browse.path != "" {
					s.newWsFolder, s.browse.open = s.browse.chosen(), false
				}
			}
			g4DlgHeader(c, p, i18n.T("herdr.newWorkspace.chooseTitle", "Choose a folder"), "")
			a.hdsBrowseBody(c, p, st, choose)
			g4DlgFooter(c, func() {
				if g4Btn(c, p, g4B{v: g4Ghost, icon: artFIFolderPlus, iconSize: 13, label: i18n.T("herdr.newWorkspace.newFolder", "New Folder"),
					disabled: s.browse.path == "" || s.browse.naming}).Clicked() {
					a.hdsStartNewFolder()
				}
				ui.Box(c).Grow(1)
				if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.back", "Back")}).Clicked() {
					s.browse.open = false
				}
				if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("herdr.newWorkspace.choose", "Choose"), disabled: s.browse.path == ""}).Clicked() {
					choose()
				}
			})
			return
		}
		g4DlgHeader(c, p, i18n.T("herdr.newWorkspace.title", "New workspace"), "")
		ui.Column(c).Gap(11.375).Padding(sgStep6, sgStep16).Children(func() {
			a.hdsNewWsMachines(c, p, st, sel.Host) // hds_machines.go
			ui.Column(c).Gap(4.875).Children(func() {
				label(i18n.T("herdr.newWorkspace.folder", "Folder"))
				a.d1HdsFolderRow(c, p, st, s.newWsMachine == "" && (sel.Host == nil || !sel.Host.Remote), func() { // d1_hds_browse.go: Input + Browse (f660c43b)
					in := g3Input(c.Key("folder"), p, &s.newWsFolder, "~/projects/app")
					in.Font(theme.FontMono).FontSize(textXs).Grow(1).MinWidth(0)
					if s.newWsPres.entering && !s.browse.open {
						in.Focus()
					}
					if in.Submitted() {
						create()
					}
				})
				g4Text(c, i18n.T("herdr.newWorkspace.folderHint", "A folder on that computer. Leave it empty for the home folder."), 11, 15, 0, p.MutedForeground)
			})
			if s.newWsMachine == "" {
				a.hdsNewWsDirs(c, p, sel)
			}
			if recent := hdsRecentFoldersOn(st.State().Snapshot, s.newWsMachine); len(recent) > 0 {
				ui.Column(c).Gap(3.25).Children(func() {
					mgLabelText(c, p, i18n.T("herdr.newWorkspace.recent", "Recent"))
					ui.Scroll(c.Key("recent")).MaxHeight(104).Children(func() {
						for _, cwd := range recent {
							cwd := cwd
							b := ui.ButtonBase(c.Key("cwd:"+cwd)).FillWidth().Height(22.75).Gap(6.5).Radius(radiusMd).Padding(0, 6.5).AlignItems(ui.Center).Label(cwd)
							if b.Hovered() {
								b.Background(rowHover(p))
							}
							b.Children(func() {
								// 480 dialog − its padding − 2×6.5 row padding − check icon + gap.
								ui.Text(c, hdsHeadEllipsis(c, herdr.ShortCwd(cwd), textXs, 480-2*sgStep16-13-18)).Grow(1).Shrink(1).MinWidth(0).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).
									TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
								if s.newWsFolder == cwd {
									ui.Icon(c, hdsICheck).Size(11.375, 11.375).TextColor(p.Primary)
								}
							})
							if b.Clicked() {
								s.newWsFolder = cwd
							}
						}
					})
				})
			}
			ui.Column(c).Gap(4.875).Children(func() {
				ui.Row(c).Gap(3.25).Children(func() {
					label(i18n.T("herdr.newWorkspace.name", "Name"))
					g4Text(c, "· "+i18n.T("herdr.add.optional", "optional"), textXs, 13, 0, p.MutedForeground)
				})
				ph := strings.TrimRight(strings.TrimSpace(s.newWsFolder), `/\`)
				if i := strings.LastIndexAny(ph, `/\`); i >= 0 {
					ph = ph[i+1:]
				}
				if ph == "" {
					ph = i18n.T("herdr.newWorkspace.name", "Name")
				}
				if in := g3Input(c.Key("name"), p, &s.newWsName, ph); in.Submitted() {
					create()
				}
			})
			ui.Column(c).Gap(4.875).Children(func() {
				label(i18n.T("herdr.newWorkspace.start", "Start"))
				ui.Row(c).Gap(4.875).Wrap().AlignItems(ui.Center).Children(func() {
					installed, known := a.hdsNewWsKinds(st)
					kinds := []herdr.AgentKindInfo{{Kind: "", Title: i18n.T("herdr.newWorkspace.nothing", "Nothing")}}
					if known {
						kinds = append(kinds, herdr.InstalledKinds(installed)...)
					}
					for _, k := range kinds {
						if hdsChip(c, p, "start:"+string(k.Kind), k.Title, s.newWsAgent == k.Kind).Clicked() {
							s.newWsAgent = k.Kind
						}
					}
					if !known {
						ic := ui.Icon(c, hdsILoader2).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
						ic.TransformOrigin(.5, .5).Spinning("spin", time.Second)
					}
				})
			})
			if s.newWsErr != "" {
				g4Xs(c, s.newWsErr, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel"), disabled: s.newWsBusy}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("herdr.newWorkspace.create", "Create"), disabled: s.newWsBusy || asking(), spin: s.newWsBusy, icon: hdsILoader2Opt(s.newWsBusy), iconSize: 11.375}).Clicked() {
				create()
			}
		})
	})
}

// hdsILoader2Opt is the Create button's spinner while it works.
func hdsILoader2Opt(on bool) *ui.SVG {
	if on {
		return hdsILoader2
	}
	return nil
}

// hdsITextCursor is SF Symbols' text.cursor, the mark iOS gives each title.
var hdsITextCursor = lucide(`<path d="M17 22h-1a4 4 0 0 1-4-4V6a4 4 0 0 1 4-4h1"></path><path d="M7 22h1a4 4 0 0 0 4-4v-1"></path><path d="M7 2h1a4 4 0 0 1 4 4v1"></path>`)

// hdsSessionTitles offers the tab's session titles as the RenameTabSheet
// does on iOS: one click renames the tab to it.
func (a *App) hdsSessionTitles(c *ui.Context, p *theme.Palette, titles []string, pick func(string)) {
	if len(titles) == 0 {
		return
	}
	if len(titles) > 3 {
		titles = titles[:3]
	}
	ui.Column(c.Key("rename-titles")).Gap(1.625).Margin(3.25, 0, 0, 0).Children(func() {
		g4Xs(c, i18n.T("herdr.rename.sessionTitle", "Session title"), p.MutedForeground).Padding(0, 8.125)
		for i, t := range titles {
			b := ui.ButtonBase(c.Key(i)).Height(29.25).Padding(0, 8.125).Radius(swCardRadius).AlignItems(ui.Center).Label(t)
			if b.Hovered() {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			b.Gap(8.125).Children(func() {
				ui.Icon(c, hdsITextCursor).Size(14, 14).TextColor(p.Primary).Shrink(0)
				ui.Text(c, t).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
			})
			if b.Clicked() {
				pick(t)
			}
		}
	})
}
