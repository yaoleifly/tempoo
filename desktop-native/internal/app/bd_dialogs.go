package app

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	bdDlgIn  = 220 * time.Millisecond
	bdDlgOut = 150 * time.Millisecond
)

func bdPickReady() bool { return mygo.App.IsReady() }

// bdPickDir is the folder panel, a sheet on win: an app-modal panel run
// from the board's dialog could stay hidden behind it and hang the app
// (Discord: Sloan).
func bdPickDir(win *mygo.Window) string {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, CreateDirectories: true})
	if err != nil || len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// bdDialog is a centred dialog at width w: the app's frosted backdrop and
// panel, coming in on a strong ease-out from 96% and going a little faster.
func bdDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onClose func(), w float32, fn func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		d := bdDlgIn
		if !open {
			d = bdDlgOut
		}
		v := pres.progress(root, open, d, bdEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3))
			if open && back.Clicked() {
				onClose()
			}
			w := min(w, ww-26)
			bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#1e2939"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.25)
			if p.Dark {
				bg, fg, edge = ui.Hex("#262626"), ui.Hex("#f3f4f6"), ui.Hex("#404040").Alpha(0.5)
				shadow = ui.RGBA(0, 0, 0, 0.3)
			}
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).MaxHeight(wh*0.9).Radius(radiusXl).Border(1, edge).Background(bg).
				TextColor(fg).Shadow(n1DlgShadow(p.Dark, shadow)).TransformOrigin(0.5, 0.5).Clip()
			if h == 0 {
				c.After(time.Millisecond)
			}
			if v < 1 {
				sc := .96 + .04*v
				panel.Opacity(v).Scale(sc, sc)
			}
			panel.Children(func() {
				ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(fn)
			})
		})
	})
}

// bdDialogSheet is a centred settings/inspector dialog with a pinned header,
// scrollable body on p.Background (so sGroup cards float cleanly), and pinned
// footer separated by crisp hairlines.
func bdDialogSheet(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onClose func(), w float32, header, body, footer func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		d := bdDlgIn
		if !open {
			d = bdDlgOut
		}
		v := pres.progress(root, open, d, bdEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3))
			if open && back.Clicked() {
				onClose()
			}
			pw := min(w, ww-26)
			shadow := ui.RGBA(0, 0, 0, 0.22)
			if p.Dark {
				shadow = ui.RGBA(0, 0, 0, 0.42)
			}
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-pw)/2).Top((wh-h)/2).Width(pw).MaxHeight(wh*0.86).Radius(radiusXl).
				Border(1, p.Border).Background(p.Background).TextColor(p.Foreground).
				Shadow(n1DlgShadow(p.Dark, shadow)).TransformOrigin(0.5, 0.5).Clip()
			if h == 0 {
				c.After(time.Millisecond)
			}
			if v < 1 {
				sc := .96 + .04*v
				panel.Opacity(v).Scale(sc, sc)
			}
			panel.Children(func() {
				if header != nil {
					ui.Column(c.Key("head")).FillWidth().Shrink(0).Background(p.Card).Children(header)
					ui.Box(c).Height(1).FillWidth().Shrink(0).Background(p.Border.Alpha(.75))
				}
				ui.Scroll(c.Key("scroll")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(body)
				if footer != nil {
					ui.Box(c).Height(1).FillWidth().Shrink(0).Background(p.Border.Alpha(.75))
					ui.Row(c.Key("foot")).FillWidth().Shrink(0).Background(p.Card).Padding(12, 18).AlignItems(ui.Center).Gap(8).Children(footer)
				}
			})
		})
	})
}

func bdStepper(c *ui.Context, p *theme.Palette, key string, v *int, minV, maxV int) {
	ui.Row(c.Key(key)).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
		g := ghostIcon{w: 24, radius: radiusMd, icon: 12, fg: p.MutedForeground, hoverFg: p.Foreground}
		g.disabled = *v <= minV
		if g.build(c.Key(key+"-dec"), p, bdIMinus, i18n.T("board.parallelFewer", "Fewer")).Clicked() && *v > minV {
			*v--
		}
		ui.Text(c, strconv.Itoa(*v)).Width(22).Shrink(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center).FontFeatures("tnum")
		g.disabled = *v >= maxV
		if g.build(c.Key(key+"-inc"), p, bdIPlus, i18n.T("board.parallelMore", "More")).Clicked() && *v < maxV {
			*v++
		}
	})
}

// ---- board: new, settings, delete ----

func (a *App) bdOpenNewBoard() {
	st := a.bdSt()
	st.form = bdForm{parallel: bdDefaultParallel, place: a.bdHere(st).place()}
	st.newBoard, st.settings = true, false
}

func (a *App) bdOpenSettings() {
	st := a.bdSt()
	bd := st.board()
	if bd == nil {
		return
	}
	st.form = bdForm{name: bd.Name, place: bdPlaceOf(bd.Workspace, bd.SpaceDir, bd.Cwd), agent: bd.Agent, model: bd.Model, parallel: bd.Parallel, pause: bd.Pause, follow: bd.Follow, archiveDone: bd.ArchiveDone, worktrees: bd.Worktrees, project: bd.ProjectDir != ""}
	bdFillVerifyForm(&st.form, bd.Verify, bd.Autopilot, bd.WorktreeBase, "")
	bdIssuesForm(&st.form, bd.Issues)
	bdProjectForm(&st.form, bd.ProjectSync)
	st.settings, st.newBoard = true, false
}

// bdBoardBody is what New board (POST) and Board settings (PATCH) send.
// project goes only when on for a new board and only when changed for an
// existing one, and never as true without a place to find the project by.
func bdBoardBody(f *bdForm, name string, creating, wasProject bool) map[string]any {
	model := strings.TrimSpace(f.model)
	body := map[string]any{"name": name, "workspace": "", "cwd": "", "agent": f.agent, "model": model, "parallel": f.parallel, "pause": strings.TrimSpace(f.pause), "follow": f.follow, "archiveDone": f.archiveDone, "worktrees": f.worktrees}
	hasPlace := strings.TrimSpace(f.place) != ""
	if creating {
		delete(body, "workspace")
		delete(body, "cwd")
		delete(body, "agent")
		delete(body, "model")
		if f.agent != "" {
			body["agent"] = f.agent
		}
		if model != "" {
			body["model"] = model
		}
		if f.project && hasPlace {
			body["project"] = true
		}
	} else if f.project != wasProject && (hasPlace || !f.project) {
		body["project"] = f.project
	}
	bdPutPlace(body, f.place)
	if wb := strings.TrimSpace(f.worktreeBase); wb != "" {
		body["worktreeBase"] = wb
	} else if !creating {
		body["worktreeBase"] = ""
	}
	if v := bdFormVerifySpec(f); v != nil {
		body["verify"] = v
	} else if !creating && f.verifyLoadedFor != "" {
		body["verify"] = nil
	}
	if pol := bdFormAutopilotPolicy(f); pol != nil {
		body["autopilot"] = pol
	}
	return body
}

// bdBoardDialog is New board and Board settings: name and where its chats
// open; agent, auto-run and the personal agent under Advanced.
func (a *App) bdBoardDialog(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	f := &st.form
	creating := st.newBoard
	open := st.newBoard || st.settings
	pres := &st.setPres
	if creating || (!open && st.newPres.was) {
		pres = &st.newPres
	}
	close := func() { st.newBoard, st.settings = false, false }
	save := func() {
		name := strings.TrimSpace(f.name)
		if name == "" || f.busy {
			return
		}
		wasProject := false
		var wasIssues *bdIssues
		var wasLink *bdProjectLink
		if bd := st.board(); bd != nil && !creating {
			wasProject = bd.ProjectDir != ""
			wasIssues = bd.Issues
			wasLink = bd.ProjectSync
		}
		body := bdBoardBody(f, name, creating, wasProject)
		if !creating {
			if v, ok := bdIssuesBody(f, wasIssues); ok {
				body["issues"] = v
			}
			if v, ok := bdProjectBody(f, wasLink); ok {
				body["projectSync"] = v
			}
		}
		f.busy, f.err = true, ""
		method, path := http.MethodPost, bdPath()
		if !creating {
			method, path = http.MethodPatch, bdPath(st.boardID)
		}
		go func() {
			var out struct {
				Board bdBoard `json:"board"`
			}
			err := a.bdCall(st, method, path, body, &out)
			a.update(func() {
				f.busy = false
				if err != nil {
					f.err = err.Error()
					return
				}
				close()
				found := false
				for i := range st.boards {
					if st.boards[i].ID == out.Board.ID {
						st.boards[i], found = out.Board, true
					}
				}
				if !found {
					st.boards = append(st.boards, out.Board)
				}
				if creating {
					a.bdSelectOf(st, out.Board.ID)
				}
				a.bdRefreshListOf(st)
			})
		}()
	}
	title := i18n.T("board.settings", "Board settings")
	if creating {
		title = i18n.T("board.new", "New board")
	}
	tab := f.tab
	if tab == "" {
		if f.adv {
			tab = "adv"
		} else {
			tab = "general"
		}
	}
	bdDialogSheet(c, p, "bd-board-dlg", pres, open, close, 520,
		func() {
			ui.Row(c).FillWidth().Padding(14, 18).AlignItems(ui.Center).Gap(12).Children(func() {
				g4Text(c, title, swTitleSize, swTitleLH, 600, p.Foreground)
				ui.Spacer(c).Grow(1)
				opts := []selOpt{
					{value: "general", label: i18n.T("board.dlg.tabGeneral", "General")},
					{value: "adv", label: i18n.T("settings.advanced.title", "Advanced")},
					{value: "autopilot", label: i18n.T("board.runs.startAutopilot", "Autopilot")},
				}
				if next, ok := sSegmented(c, p, "bd-dlg-tabs", tab, opts); ok {
					f.tab = next
					if next == "adv" {
						f.adv = true
					}
				}
			})
		},
		func() {
			ui.Column(c.Key("bd-dlg-body")).FillWidth().Padding(14, 18, 16, 18).Gap(16).Children(func() {
				switch tab {
				case "adv":
					was := 0
					if bd := st.board(); bd != nil && !creating {
						was = bd.Parallel
					}
					sGroup(c, p, i18n.T("board.dlg.scheduling", "Scheduling"), func() {
						sRow(c, p, i18n.T("board.autoRun", "Auto-run To do"), i18n.T("board.dlg.autoRunDesc", "Pick up To do cards automatically"), func() {
							if cmpSwitch(c, p, i18n.T("board.autoRun", "Auto-run To do"), f.parallel > 0, false) {
								switch {
								case f.parallel > 0:
									f.parallel = 0
								case was > 0:
									f.parallel = was
								default:
									f.parallel = bdDefaultParallel
								}
							}
						})
						if f.parallel > 0 {
							sRow(c, p, i18n.T("board.parallel", "At once"), "", func() {
								bdStepper(c, p, "bd-par", &f.parallel, 1, bdMaxParallel)
							})
							sRow(c, p, i18n.T("board.pauseHours", "Pause during"), i18n.T("board.dlg.pauseDesc", "Skip auto-run during peak hours"), func() {
								in := g3Input(c.Key("bd-pause-in"), p, &f.pause, "14:00-18:00")
								in.Width(180)
								if in.Submitted() {
									save()
								}
							})
						}
						sRow(c, p, i18n.T("board.follow", "Personal agent follows"), i18n.T("board.dlg.followDesc", "Track progress and report updates"), func() {
							if cmpSwitch(c, p, i18n.T("board.follow", "Personal agent follows"), f.follow, false) {
								f.follow = !f.follow
							}
						})
					})

					sGroup(c, p, "Git", func() {
						wtLabel := i18n.T("board.worktrees", "A Git worktree for each card")
						sRow(c, p, wtLabel, i18n.T("board.dlg.worktreesDesc", "Isolate parallel edits on separate branches"), func() {
							if cmpSwitch(c, p, wtLabel, f.worktrees, false) {
								f.worktrees = !f.worktrees
							}
						})
						if f.worktrees {
							sRow(c, p, i18n.T("board.dlg.worktreeBase", "Base ref"), i18n.T("board.dlg.worktreeBaseDesc", "Starting ref for new worktrees"), func() {
								in := g3Input(c.Key("bd-wt-base-in"), p, &f.worktreeBase, "origin/main")
								in.Font(theme.FontMono).Width(180)
							})
						}
					})

					if bd := st.board(); bd != nil && !creating && (bd.IssueRemote != nil || bd.ProjectSync != nil) {
						sGroup(c, p, i18n.T("board.dlg.sync", "Sync"), func() {
							ui.Column(c).Padding(sgRowPadY, sgCardPadX).Gap(10).Children(func() {
								if bd.IssueRemote != nil {
									bdIssuesFields(c, p, f, save)
								}
								a.bdProjectField(c, p, st, bd, f)
							})
						})
					}

				case "autopilot":
					a.bdVerifyAutopilotGroups(c, p, st, f, "bd-board", a.bdPlaceCwd(f, false), st.boardID)

				default:
					sGroup(c, p, i18n.T("board.dlg.basics", "Basics"), func() {
						sRow(c, p, i18n.T("board.name", "Name"), "", func() {
							in := g3Input(c.Key("bd-name"), p, &f.name, i18n.T("board.namePlaceholder", "Alma 0.5"))
							in.Width(260)
							if pres.entering {
								in.Focus()
							}
							if in.Submitted() {
								save()
							}
						})
						sRow(c, p, i18n.T("board.place", "Workspace or folder"), "", func() {
							a.bdPlaceControl(c, p, "bd-place-sel", f, false, 260)
						})
					})

					sGroup(c, p, i18n.T("board.dlg.defaults", "Defaults"), func() {
						sRow(c, p, i18n.T("board.agent", "Agent"), "", func() {
							a.bdAgentSelectControl(c, p, "bd-agent-sel", f, false, 220)
						})
						sRow(c, p, i18n.T("board.model", "Model"), "", func() {
							a.bdModelControl(c, p, "bd-model", f, false, 220)
						})
					})

					sGroup(c, p, i18n.T("board.dlg.storage", "Storage"), func() {
						if strings.TrimSpace(f.place) != "" {
							sRow(c, p, i18n.T("board.storeInProject", "Store in project"), ".alma/boards.json", func() {
								if cmpSwitch(c, p, i18n.T("board.storeInProject", "Store in project"), f.project, false) {
									f.project = !f.project
								}
							})
						}
						sRow(c, p, i18n.T("board.archiveDone", "Archive a card's chat once it's done"), "", func() {
							if cmpSwitch(c, p, i18n.T("board.archiveDone", "Archive a card's chat once it's done"), f.archiveDone, false) {
								f.archiveDone = !f.archiveDone
							}
						})
					})
				}

				if f.err != "" {
					g4Xs(c, f.err, p.Destructive)
				}
			})
		},
		func() {
			if !creating {
				if g4Btn(c.Key("bd-del-board"), p, g4B{v: g4Ghost, icon: bdITrash, iconSize: 13, fg: p.Destructive, label: i18n.T("board.deleteBoard", "Delete board")}).Clicked() {
					st.delBoard = true
				}
			}
			ui.Spacer(c).Grow(1)
			if g4Btn(c.Key("bd-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				close()
			}
			ok := i18n.T("common.save", "Save")
			if creating {
				ok = i18n.T("board.create", "Create board")
			}
			if g4Btn(c.Key("bd-save"), p, g4B{v: g4Primary, label: ok, spin: f.busy, disabled: strings.TrimSpace(f.name) == "" || f.busy}).Clicked() {
				save()
			}
		},
	)
}

// bdDefaultParallel is how many cards auto-run keeps in progress when it is
// switched on: the server's DEFAULT_PARALLEL (electron/board/board.ts).
const bdDefaultParallel = 5

// bdMaxParallel is the server's cap on `parallel` (electron/board/board.ts).
const bdMaxParallel = 20

var bdIMinus = lucide(`<path d="M5 12h14"/>`)

// bdParallel is auto-run: a switch (off is 0; on keeps the board's own
// count, else bdDefaultParallel) and, while it is on, how many cards it
// keeps in progress at once, 1 to bdMaxParallel. With only the switch a
// board started five chats at a time and that could not be lowered
// (Discord: lwaay).
func bdParallel(c *ui.Context, p *theme.Palette, v *int, was int) {
	ui.Row(c.Key("bd-parallel")).FillWidth().Gap(9.75).AlignItems(ui.Center).Children(func() {
		label := i18n.T("board.autoRun", "Auto-run To do")
		ui.Text(c, label).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
		if cmpSwitch(c, p, label, *v > 0, false) {
			switch {
			case *v > 0:
				*v = 0
			case was > 0:
				*v = was
			default:
				*v = bdDefaultParallel
			}
		}
	})
	if *v <= 0 {
		return
	}
	ui.Row(c.Key("bd-parallel-n")).FillWidth().Gap(9.75).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("board.parallel", "At once")).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
		g := ghostIcon{w: 24, radius: radiusMd, icon: 12, fg: p.MutedForeground, hoverFg: p.Foreground}
		g.disabled = *v <= 1
		if g.build(c.Key("bd-par-dec"), p, bdIMinus, i18n.T("board.parallelFewer", "Fewer")).Clicked() && *v > 1 {
			*v--
		}
		ui.Text(c, strconv.Itoa(*v)).Width(22).Shrink(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center).FontFeatures("tnum")
		g.disabled = *v >= bdMaxParallel
		if g.build(c.Key("bd-par-inc"), p, bdIPlus, i18n.T("board.parallelMore", "More")).Clicked() && *v < bdMaxParallel {
			*v++
		}
	})
}

func (a *App) bdDeleteBoardDialog(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	bd := st.board()
	name := ""
	if bd != nil {
		name = bd.Name
	}
	cancel := func() { st.delBoard = false }
	g3AlertDialog(c, p, "bd-del-board-dlg", &st.delBoardPres, st.delBoard, cancel,
		i18n.T("board.deleteBoardTitle", "Delete “{{name}}”?", "name", name),
		i18n.T("board.deleteBoardDesc", "Its cards go too. Their chats stay open."), func() {
			if g3AlertButton(c.Key("no"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				cancel()
			}
			if g3AlertButton(c.Key("yes"), p, true, i18n.T("common.delete", "Delete")).Clicked() {
				id := st.boardID
				st.delBoard, st.settings = false, false
				go func() {
					err := a.bdCall(st, http.MethodDelete, bdPath(id), nil, nil)
					a.update(func() {
						if err != nil {
							a.pushToast(toastError, i18n.T("board.toast.deleteFailed", "Couldn't delete: {{error}}", "error", err.Error()), "")
							return
						}
						var rest []bdBoard
						for _, b := range st.boards {
							if b.ID != id {
								rest = append(rest, b)
							}
						}
						st.boards = rest
						a.bdPickBoardOf(st)
						a.bdRefreshListOf(st)
					})
				}()
			}
		})
}

// ---- a card's details ----

func (a *App) bdOpenCard(id string) {
	st := a.bdSt()
	cd := st.card(id)
	if cd == nil {
		return
	}
	st.detail, st.detFor = id, id
	st.detForm = bdForm{name: cd.Title, body: cd.Body, place: bdPlaceOf(cd.Workspace, cd.SpaceDir, cd.Cwd), agent: cd.Agent, model: cd.Model, effort: cd.ReasoningEffort}
	bdFillVerifyForm(&st.detForm, cd.Verify, cd.Autopilot, cd.WorktreeBase, cd.WorktreeMode)
	st.note, st.noteOn = "", false
	st.detEdit, st.detFocus, st.detFocused = false, false, false // bd_text.go: it opens rendered
}

// bdCardEdits is what the details changed, as PATCH fields.
func (st *bdState) cardEdits(cd *bdCard) map[string]any {
	f := &st.detForm
	m := map[string]any{}
	if t := strings.TrimSpace(f.name); t != "" && t != cd.Title {
		m["title"] = t
	}
	if f.body != cd.Body {
		m["body"] = f.body
	}
	if f.place != bdPlaceOf(cd.Workspace, cd.SpaceDir, cd.Cwd) {
		m["workspace"], m["cwd"] = "", ""
		bdPutPlace(m, f.place)
	}
	if f.agent != cd.Agent {
		m["agent"] = f.agent
	}
	if model := strings.TrimSpace(f.model); model != cd.Model {
		m["model"] = model
	}
	if effort := strings.TrimSpace(f.effort); effort != cd.ReasoningEffort {
		m["reasoningEffort"] = effort
	}
	if wb := strings.TrimSpace(f.worktreeBase); wb != cd.WorktreeBase {
		m["worktreeBase"] = wb
	}
	if f.worktreeMode != cd.WorktreeMode {
		m["worktreeMode"] = f.worktreeMode
	}
	if v := bdFormVerifySpec(f); v != nil {
		m["verify"] = v
	} else if cd.Verify != nil && strings.TrimSpace(f.verifyCmd) == "" {
		m["verify"] = nil
	}
	if pol := bdFormAutopilotPolicy(f); pol != nil {
		m["autopilot"] = pol
	}
	return m
}

// bdCardDialog is a card's details: its title and text to edit, its
// chat, its last reply, and what can be done with it from its column.
func (a *App) bdCardDialog(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	open := st.detail != ""
	cd := st.card(st.detFor)
	if cd == nil {
		if open {
			st.detail = "" // gone from the board
		}
		open = false
		if !st.detailPres.was {
			return
		}
		cd = &bdCard{}
	}
	f := &st.detForm
	edits := func() map[string]any {
		if cd.ID == "" {
			return nil
		}
		return st.cardEdits(cd)
	}
	close := func() {
		if m := edits(); len(m) > 0 {
			a.bdMutate(http.MethodPatch, bdPath("cards", cd.ID), m, nil)
		}
		st.detail = ""
	}
	// act sends the edits with a column change (Start, Accept) and closes.
	act := func(kind string, extra map[string]any) {
		m := edits()
		if m == nil {
			m = map[string]any{}
		}
		for k, v := range extra {
			m[k] = v
		}
		st.acting = kind
		id := cd.ID
		a.bdMutate(http.MethodPatch, bdPath("cards", id), m, func(_ *bdCard, startErr string, err error) {
			st.acting = ""
			if err != nil {
				a.pushToast(toastError, i18n.T("board.toast.moveFailed", "Couldn't move the card: {{error}}", "error", err.Error()), "")
				return
			}
			if st.detail == id && startErr == "" {
				st.detail = ""
			}
		})
	}
	sendBack := func() {
		note := strings.TrimSpace(st.note)
		if note == "" || st.acting != "" {
			return
		}
		id := cd.ID
		if m := edits(); len(m) > 0 {
			a.bdMutate(http.MethodPatch, bdPath("cards", id), m, nil)
		}
		st.acting = "send"
		a.bdMutate(http.MethodPost, bdPath("cards", id, "send"), map[string]any{"text": note}, func(_ *bdCard, _ string, err error) {
			st.acting = ""
			if err != nil {
				a.pushToast(toastError, i18n.T("board.toast.sendFailed", "Couldn't send: {{error}}", "error", err.Error()), "")
				return
			}
			st.note, st.noteOn = "", false
			if st.detail == id {
				st.detail = ""
			}
		})
	}
	// Files: dropped anywhere on the details, pasted into its text, or
	// picked; each is the card's once it has arrived.
	cardID := cd.ID
	up := func(u *bdUp) { a.bdAttachUp(st, cardID, u) }
	paste := func(string) bool { return cardID != "" && a.bdPaste(st, f, len(cd.Attachments), up) }
	bdDialog(c, p, "bd-card-dlg", &st.detailPres, open, close, 520, func() {
		body := ui.Column(c.Key("bd-det-body-col")).Gap(11.375).Padding(16.25, 19.5, 6.5, 19.5).Radius(radiusXl)
		bdDropRing(body, p, body.FileDragOver())
		if paths := body.DroppedFiles(); len(paths) > 0 && cardID != "" {
			a.bdAddFiles(st, f, bdPathFiles(paths), len(cd.Attachments), up)
		}
		body.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Height(20).Padding(0, 7).Radius(10).Background(p.Foreground.Alpha(.06)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, bdColumnTitle(cd.Column)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground.Alpha(.8)).NoWrap()
				})
				if cd.NeedsYou {
					ui.Row(c).Gap(4.875).AlignItems(ui.Center).Padding(0, 7).Height(20).Radius(10).Background(hdsOrange500.Alpha(.14)).Children(func() {
						hdsStatusDot(c, p, herdr.StatusBlocked, "bdd:"+cd.ID)
						ui.Text(c, i18n.T("board.needsYou", "Needs you")).FontSize(textXs).LineHeight(lhXs).FontWeight(600).TextColor(hdsOrange500).NoWrap()
					})
				}
				if cd.RunSummary != nil {
					if g4Btn(c.Key("bd-det-view-run"), p, g4B{v: g4Outline, sm: true, icon: bdIRuns, iconSize: 12, label: i18n.T("board.runs.viewRun", "View Run")}).Clicked() {
						st.detail = ""
						a.bdOpenCardRuns(st, cd.ID)
					}
				} else if cd.ID != "" {
					if g4Btn(c.Key("bd-det-start-ap"), p, g4B{v: g4Outline, sm: true, icon: bdIRuns, iconSize: 12, label: i18n.T("board.runs.startAutopilot", "Autopilot"), spin: st.runActing == "start"}).Clicked() {
						if m := edits(); len(m) > 0 {
							a.bdMutate(http.MethodPatch, bdPath("cards", cd.ID), m, func(_ *bdCard, _ string, err error) {
								if err == nil {
									a.bdStartCardRun(st, cd.ID)
								}
							})
						} else {
							a.bdStartCardRun(st, cd.ID)
						}
					}
				}
				ui.Box(c).Grow(1)
				bdIssueLink(c, p, "bd-det-issue", cd.Issue, textSm)
			})
			title := g3Input(c.Key("bd-det-title"), p, &f.name, i18n.T("board.cardTitle", "Title"))
			title.FontSize(13).FontWeight(500).OnPaste(paste)
			a.bdCardBody(c, p, st, f, paste) // bd_text.go: Markdown, its source behind a pencil
			if cardID != "" {
				a.bdCardFiles(c, p, cd, up) // bd_files.go
				if f.err != "" {
					g4Xs(c, f.err, p.Destructive)
				}
			}
			if cd.Error != "" {
				ui.Row(c).Gap(6.5).AlignItems(ui.Start).Padding(8, 9.75).Radius(8).Background(p.Destructive.Alpha(.08)).Children(func() {
					ui.Icon(c, bdIAlert).Size(13, 13).Margin(1.5, 0, 0, 0).Shrink(0).TextColor(p.Destructive)
					ui.Text(c, cd.Error).Grow(1).MinWidth(0).Selectable().FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).TextAlign(ui.Start)
				})
			}
			if cd.Chat != nil {
				a.bdChatRow(c, p, cd)
			}
			if cd.LastReply != "" {
				ui.Column(c.Key("bd-reply")).Gap(4.875).Children(func() {
					bdFieldLabel(c, p, i18n.T("board.lastReply", "Last reply"))
					ui.Scroll(c.Key("bd-reply-scroll")).MaxHeight(180).Radius(8).Background(p.Foreground.Alpha(.04)).Children(func() {
						a.bdReplyBody(c, p, cd.LastReply) // bd_text.go
					})
				})
			}
			if cd.Column == "review" && st.noteOn {
				in := g3Textarea(c.Key("bd-note"), p, &st.note, i18n.T("board.notePlaceholder", "What's still missing?"), 6)
				if g3Mounted(in) {
					in.Focus()
				}
			}
			a.bdAdvanced(c, p, "bd-det-adv", &f.adv, func() {
				sGroup(c, p, "", func() {
					sRow(c, p, i18n.T("board.place", "Workspace or folder"), "", func() {
						a.bdPlaceControl(c, p, "bd-det-place", f, true, 240)
					})
					prevAgent := f.agent
					sRow(c, p, i18n.T("board.agent", "Agent"), "", func() {
						a.bdAgentSelectControl(c, p, "bd-det-agent", f, true, 220)
					})
					if f.agent != prevAgent {
						a.bdClampEffort(st, f, true)
					}
					sRow(c, p, i18n.T("board.model", "Model"), "", func() {
						a.bdModelControl(c, p, "bd-det-model", f, true, 220)
					})
				})
				a.bdEffortField(c, p, "bd-det-effort", f, true)
				a.bdVerifyAutopilotGroups(c, p, st, f, "bd-det", a.bdPlaceCwd(f, true), cd.BoardID)
			})
		})
		g4DlgFooter(c, func() {
			if g4Btn(c.Key("bd-det-del"), p, g4B{v: g4Ghost, icon: bdITrash, iconSize: 13, fg: p.Destructive, iconOnly: true,
				tip: i18n.T("board.deleteCard", "Delete card")}).Clicked() {
				st.delCard = true
			}
			if a.bdCanCreateIssue(st, cd) {
				if g4Btn(c.Key("bd-det-issue-new"), p, g4B{v: g4Ghost, label: i18n.T("board.createIssue", "Create issue"),
					spin: st.acting == "issue", disabled: st.acting != ""}).Clicked() {
					a.bdCreateIssue(st, cd.ID)
				}
			}
			if a.bdCanAddItem(st, cd) {
				if g4Btn(c.Key("bd-det-item-new"), p, g4B{v: g4Ghost, label: i18n.T("board.addToProject", "Add to Project"),
					spin: st.acting == "item", disabled: st.acting != ""}).Clicked() {
					a.bdAddItem(st, cd.ID)
				}
			}
			if cd.RunSummary != nil {
				if g4Btn(c.Key("bd-det-view-run-ft"), p, g4B{v: g4Outline, sm: true, icon: bdIRuns, iconSize: 12, label: i18n.T("board.runs.viewRun", "View Run")}).Clicked() {
					st.detail = ""
					a.bdOpenCardRuns(st, cd.ID)
				}
			} else if cd.ID != "" {
				if g4Btn(c.Key("bd-det-start-ap-ft"), p, g4B{v: g4Outline, sm: true, icon: bdIRuns, iconSize: 12, label: i18n.T("board.runs.startAutopilot", "Autopilot"), spin: st.runActing == "start"}).Clicked() {
					if m := edits(); len(m) > 0 {
						a.bdMutate(http.MethodPatch, bdPath("cards", cd.ID), m, func(_ *bdCard, _ string, err error) {
							if err == nil {
								a.bdStartCardRun(st, cd.ID)
							}
						})
					} else {
						a.bdStartCardRun(st, cd.ID)
					}
				}
			}
			ui.Box(c).Grow(1)
			switch cd.Column {
			case "todo":
				if g4Btn(c.Key("bd-start"), p, g4B{v: g4Primary, icon: bdIPlay, iconSize: 10, label: i18n.T("board.start", "Start"),
					spin: st.acting == "start", disabled: st.acting != ""}).Clicked() {
					act("start", map[string]any{"column": "doing"})
				}
			case "review":
				if st.noteOn {
					if g4Btn(c.Key("bd-note-cancel"), p, g4B{v: g4Ghost, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
						st.noteOn = false
					}
					if g4Btn(c.Key("bd-send"), p, g4B{v: g4Primary, icon: bdISendBack, iconSize: 13, label: i18n.T("board.sendBack", "Send back"),
						spin: st.acting == "send", disabled: strings.TrimSpace(st.note) == "" || st.acting != ""}).Clicked() {
						sendBack()
					}
					return
				}
				if g4Btn(c.Key("bd-sendback"), p, g4B{v: g4Outline, icon: bdISendBack, iconSize: 13, label: i18n.T("board.sendBackNote", "Send back with a note")}).Clicked() {
					st.noteOn = true
				}
				if g4Btn(c.Key("bd-accept"), p, g4B{v: g4Primary, icon: bdICheck, iconSize: 13, label: i18n.T("board.accept", "Accept"),
					spin: st.acting == "accept", disabled: st.acting != ""}).Clicked() {
					act("accept", map[string]any{"column": "done"})
				}
			default:
				if g4Btn(c.Key("bd-done"), p, g4B{v: g4Outline, label: i18n.T("common.close", "Close")}).Clicked() {
					close()
				}
			}
		})
	})
}

// bdChatRow is the card's chat: its status and turn, and Open chat.
func (a *App) bdChatRow(c *ui.Context, p *theme.Palette, cd *bdCard) {
	ch := cd.Chat
	ui.Row(c.Key("bd-chat")).FillWidth().Gap(9.75).AlignItems(ui.Center).Padding(8, 9.75).Radius(8).Border(1, p.Border).Children(func() {
		hdsAgentMark(c, p, ch.Agent, true, false)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			t := ch.Title
			if t == "" {
				t = ch.Workspace
			}
			if t != "" {
				ui.Text(c, t).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			}
			if label, status, ok := bdStatus(cd); ok {
				ui.Row(c).Gap(5.5).AlignItems(ui.Center).Children(func() {
					bdStatusMark(c, p, status, "c"+cd.ID)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
				})
			}
		})
		if ch.Status != "gone" && ch.PaneID != "" {
			if g4Btn(c.Key("bd-open-chat"), p, g4B{v: g4Outline, sm: true, icon: bdIChat, iconSize: 12, label: i18n.T("board.openChat", "Open chat")}).Clicked() {
				st := a.bdSt()
				st.detail = ""
				a.hdsOpenPane(st.host, ch.PaneID) // on the computer the board lives on
			}
		}
	})
}

func (a *App) bdDeleteCardDialog(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	cancel := func() { st.delCard = false }
	name := ""
	if cd := st.card(st.detFor); cd != nil {
		name = cd.Title
	}
	g3AlertDialog(c, p, "bd-del-card-dlg", &st.delPres, st.delCard, cancel,
		i18n.T("board.deleteCardTitle", "Delete “{{name}}”?", "name", name),
		i18n.T("board.deleteCardDesc", "Its chat stays open."), func() {
			if g3AlertButton(c.Key("no"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				cancel()
			}
			if g3AlertButton(c.Key("yes"), p, true, i18n.T("common.delete", "Delete")).Clicked() {
				id := st.detFor
				st.delCard, st.detail = false, ""
				var rest []bdCard
				for _, cd := range st.cards {
					if cd.ID != id {
						rest = append(rest, cd)
					}
				}
				st.cards = rest
				a.bdMutate(http.MethodDelete, bdPath("cards", id), nil, func(_ *bdCard, _ string, err error) {
					if err != nil {
						a.pushToast(toastError, i18n.T("board.toast.deleteFailed", "Couldn't delete: {{error}}", "error", err.Error()), "")
					}
				})
			}
		})
}

var _ = strconv.Itoa
