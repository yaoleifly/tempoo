package app

// GitCommitSection, GitChangesSection (with GitFileItem), GitStashSection
// and GitHistorySection (with GitCommitItem).

import (
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- GitCommitSection ----

// artGCommitBox is the message box with its AI wand, the Commit button
// and the hints under it (space-y-2).
func (a *App) artGCommitBox(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	hasStaged := len(st.status.Staged) > 0
	canCommit := func() bool {
		return strings.TrimSpace(st.msg) != "" && hasStaged && !st.branchBusy() && !st.generating
	}
	commit := func() {
		if !canCommit() {
			return
		}
		st.committing = true
		st.commitErr = ""
		msg := strings.TrimSpace(st.msg)
		branch := artGStr(st.status.Branch)
		a.artGGo(s, func(cl *api.Client, ws string) func() {
			result, err := cl.ArtGitCommit(a.ctx, ws, msg)
			return func() {
				st.committing = false
				failure, _ := errors.AsType[*api.Error](err)
				switch {
				case failure != nil && failure.Message == "The commit was saved locally, but Git could not read it back.":
					st.unpushed = nil
					st.commitErr = artGCheckHistory()
				case err != nil:
					st.commitErr = errText(err, i18n.T("artifactsUi.failedCreateCommit", "Failed to create commit"))
					return
				case result.PushError != "" || (result.Pushed != nil && !*result.Pushed):
					// A post-commit hook can switch branches before the next status poll.
					if branch == "" || branch == "HEAD (detached)" || branch != artGStr(st.status.Branch) || result.PushError == artGBranchChanged {
						st.pushBranchChanged()
					} else {
						st.unpushed = &artGUnpushed{branch: branch, reason: result.PushError}
					}
				case result.Pushed != nil:
					st.unpushed = nil
				}
				st.msg = ""
				a.artGChanged(s)
			}
		})
	}
	ui.Column(c.Key("art-git-commit")).FillWidth().Gap(6.5).Children(func() {
		ui.Box(c).FillWidth().Children(func() {
			ta := ui.TextAreaBase(c.Key("art-git-msg"), &st.msg).Lines(3, 12).MinHeight(72).FillWidth().
				Placeholder(i18n.T("artifactsUi.commitMessagePlaceholder", "Commit message...")).PlaceholderColor(p.MutedForeground).
				TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
				Padding(6.5, 29.25, 6.5, 9.75).Radius(radiusMd).Border(1, p.Input).Disabled(st.committing || st.generating).
				Label(i18n.T("artifactsUi.commitMessagePlaceholder", "Commit message..."))
			if st.committing || st.generating {
				ta.Opacity(0.5) // disabled:opacity-50 (w2: read-only while the AI message generates)
			}
			if p.Dark {
				ta.Background(p.Input.Alpha(0.3))
			}
			if ta.Focused() {
				ta.BorderColor(p.Ring).InsetShadow(0, 0, 0, 1, p.Ring)
			}
			if st.focusMsg {
				st.focusMsg = false
				ta.Focus()
			}
			ta.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && (k.Mods&ui.Cmd != 0 || k.Mods&ui.Ctrl != 0) {
					st.msg = k.Text()
					commit()
					return true
				}
				return false
			})
			// The wand: absolute top-2 right-2, size-4.
			wandOff := !hasStaged || st.generating || st.committing
			wb := ui.ButtonBase(c.Key("art-git-wand")).Absolute().Top(6.5).Right(6.5).Size(13, 13).
				Label(i18n.T("artifactsUi.generateCommitMessage", "Generate commit message with AI")).
				Tooltip(i18n.T("artifactsUi.generateCommitMessage", "Generate commit message with AI")).Disabled(wandOff)
			fg := p.MutedForeground
			if wb.Hovered() && !wandOff {
				fg = p.Foreground
			}
			fg = fadeColor(wb, fgKey{}, fg, hoverDuration)
			wb.Children(func() { artGIcon(c, artGIWandSparkles, 13, fg, st.generating) })
			if wb.Clicked() && !wandOff {
				st.generating = true
				st.commitErr = ""
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					msg, err := cl.ArtGitGenerateCommitMessage(a.ctx, ws)
					return func() {
						st.generating = false
						if err != nil {
							st.commitErr = errText(err, i18n.T("artifactsUi.failedGenerateCommitMessage", "Failed to generate commit message"))
							return
						}
						st.msg = msg
						st.focusMsg = true
					}
				})
			}
		})
		if st.commitErr != "" {
			ui.Text(c, st.commitErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Wrap()
		}
		label := i18n.T("artifactsUi.commit", "Commit")
		if st.committing {
			label = i18n.T("artifactsUi.committing", "Committing...")
		}
		b, fg := mgBtnShell(c.Key("art-git-commit-btn"), p, btnPrimary, true, !canCommit(), label) // mgBtn plus the ⌘↵ chip
		b.FillWidth()
		b.Children(func() {
			if st.committing {
				artGIcon(c, artGILoader2, 13, fg, true)
			}
			ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).NoWrap()
			if !st.committing {
				// kbd ml-2 h-5 rounded border bg-muted px-1.5 font-mono text-[10px].
				ui.Row(c).Margin(0, 0, 0, 1.625).Height(16.25).Padding(0, 4.875).Gap(3.25).AlignItems(ui.Center).
					Radius(radiusXs).Border(1, p.Border).Background(p.Muted).Children(func() {
					ui.Text(c, strings.TrimSuffix(ux3Mod(), "+")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					ui.Text(c, "↵").Font(theme.FontMono).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(p.MutedForeground)
				})
			}
		})
		if b.Clicked() {
			commit()
		}
		if !hasStaged && strings.TrimSpace(st.msg) != "" {
			ui.Text(c, i18n.T("artifactsUi.stageToCommit", "Stage changes to commit")).FontSize(textXs).LineHeight(lhXs).
				TextColor(p.MutedForeground).FillWidth().TextAlign(ui.Center)
		}
	})
}

// errText is an error's message, or fallback when it has none.
func errText(err error, fallback string) string {
	if err == nil || err.Error() == "" {
		return fallback
	}
	return err.Error()
}

// ---- GitChangesSection ----

func (a *App) artGChanges(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	g := st.status
	if len(g.Staged)+len(g.Unstaged)+len(g.Conflicted) == 0 {
		ui.Text(c, i18n.T("artifactsUi.noUncommitted", "No uncommitted changes")).FontSize(textSm).LineHeight(lhSm).
			TextColor(p.MutedForeground).FillWidth().TextAlign(ui.Center).Padding(13, 0)
		return
	}
	if st.fileBusy == nil {
		st.fileBusy, st.discarding, st.sectionBusy = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	ui.Column(c.Key("art-git-changes")).FillWidth().Gap(9.75).MinWidth(0).Children(func() {
		if len(g.Conflicted) > 0 {
			a.artGSection(c.Key("conflicts"), p, s, i18n.T("artifactsUi.conflicts", "Conflicts"), len(g.Conflicted), &st.conflictClosed, nil, "", func(col ui.Element) {
				a.artGRows(c, s, col, len(g.Conflicted), func(i int) {
					f := g.Conflicted[i]
					ui.Row(c.Key(f.Path)).FillWidth().Height(artGRowH).Shrink(0).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
						Background(artGOrange500.Alpha(0.1)).Children(func() {
						ui.Icon(c, artGITriangleAlert).Size(11.375, 11.375).TextColor(artGOrange500).Shrink(0)
						ui.Text(c, f.Path).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
					})
				})
			})
		}
		if len(g.Staged) > 0 {
			a.artGSection(c.Key("staged"), p, s, i18n.T("artifactsUi.stagedChanges", "Staged Changes"), len(g.Staged), &st.stagedClosed, g.Staged, "staged", func(col ui.Element) {
				a.artGRows(c, s, col, len(g.Staged), func(i int) {
					a.artGFileItem(c.Key("s:"+g.Staged[i].Path), p, s, g.Staged[i])
				})
			})
		}
		if len(g.Unstaged) > 0 {
			a.artGSection(c.Key("unstaged"), p, s, i18n.T("artifactsUi.changes", "Changes"), len(g.Unstaged), &st.changesClosed, g.Unstaged, "unstaged", func(col ui.Element) {
				a.artGRows(c, s, col, len(g.Unstaged), func(i int) {
					a.artGFileItem(c.Key("u:"+g.Unstaged[i].Path), p, s, g.Unstaged[i])
				})
			})
		}
	})
}

// artGSelectAll is a section's select-all checkbox clicked: with every
// file checked it unstages them all; with none, it stages them all; with
// some, it stages the rest of the section's files. key is the section's
// busy flag.
func (a *App) artGSelectAll(s *artState, key string, files []api.ArtGitChange) {
	st := &s.gitp
	if st.sectionBusy[key] {
		return
	}
	var rest []string
	for _, f := range files {
		if !f.Staged {
			rest = append(rest, f.Path)
		}
	}
	st.sectionBusy[key] = true
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		var err error
		switch len(rest) {
		case 0:
			err = cl.ArtGitUnstageAll(a.ctx, ws)
		case len(files):
			err = cl.ArtGitStageAll(a.ctx, ws)
		default:
			err = cl.ArtGitStage(a.ctx, ws, rest)
		}
		return func() {
			st.sectionBusy[key] = false
			if err != nil {
				a.showError(err.Error())
			}
			a.artGChanged(s)
		}
	})
}

// artGSectionHeader is a collapsible section's caption button: the
// chevron, the title and its icon, text-xs font-medium muted, hover
// text-foreground.
func artGSectionHeader(c *ui.Context, p *theme.Palette, title, count string, icon *ui.SVG, open bool, grow bool) ui.Element {
	b := ui.ButtonBase(c).Justify(ui.Start).Gap(3.25).AlignItems(ui.Center).Label(title).MinWidth(0)
	if grow {
		b.Grow(1).Shrink(1)
	}
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	return b.Children(func() {
		chev := artGIChevronRight
		if open {
			chev = artGIChevronDown
		}
		ui.Icon(c, chev).Size(11.375, 11.375).TextColor(fg).Shrink(0)
		if icon != nil {
			ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg).Shrink(0)
		}
		ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg).MaxLines(1).Shrink(1).MinWidth(0)
		if count != "" {
			ui.Text(c, count).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		}
	})
}

// artGSection is CollapsibleSection: the header over the ml-1 rows. With
// files, the header leads with their select-all checkbox, in the rows'
// checkbox column: checked when every file is, a minus when some are.
// Without, the same space keeps the section titles in one column.
func (a *App) artGSection(c *ui.Context, p *theme.Palette, s *artState, title string, n int, closed *bool, files []api.ArtGitChange, key string, rows func(col ui.Element)) {
	ui.Column(c).FillWidth().Gap(3.25).MinWidth(0).Children(func() {
		// pl = the rows' ml-1 + px-2, gap-2 as theirs.
		ui.Row(c).FillWidth().Padding(0, 0, 0, 9.75).Gap(6.5).AlignItems(ui.Center).MinWidth(0).Children(func() {
			switch {
			case files == nil:
				ui.Box(c).Size(11.375, 11.375).Shrink(0)
			case s.gitp.sectionBusy[key]:
				artGIcon(c, artGILoader2, 11.375, p.MutedForeground, true)
			default:
				on := 0
				for _, f := range files {
					if f.Staged {
						on++
					}
				}
				all, mixed := on == len(files), on > 0 && on < len(files)
				label := i18n.T("artifactsUi.selectAllFiles", "Select all {{n}} files", "n", len(files))
				if all {
					label = i18n.T("artifactsUi.unselectAllFiles", "Unselect all {{n}} files", "n", len(files))
				}
				if artGCheckbox3(c.Key("all"), p, all, mixed, false, label) {
					a.artGSelectAll(s, key, files)
				}
			}
			if artGSectionHeader(c.Key("hdr"), p, title, " ("+itoa(n)+")", nil, !*closed, true).Clicked() {
				*closed = !*closed
			}
		})
		if !*closed {
			col := ui.Column(c.Key("rows")).FillWidth().Margin(0, 0, 0, 3.25).MinWidth(0)
			col.Children(func() { rows(col) })
		}
	})
}

// artGRowH is the height of a file's row in the Commit tab: every row has
// it, its words' 17.5 and 3.25 above and below them.
const artGRowH = 24

// artGWindowMin is how many rows a section builds in full; past it, only
// those near the view.
var artGWindowMin = 60 // a variable for the tests, which compare with a list built whole

// artGRows builds a section's n rows in col, those near the view only, and
// empty boxes of the others' height above and below them. A repository with
// a build folder that isn't ignored lists tens of thousands of files, and
// every frame built and laid out all of them (#349: 7 s for the first one,
// 0.4 s for each one after).
//
// Where the rows start is known from the last frame. Should something above
// them have changed so much since that an empty box comes into view,
// painting it asks for the next frame.
func (a *App) artGRows(c *ui.Context, s *artState, col ui.Element, n int, row func(i int)) {
	lo, hi := 0, n
	st := &s.gitp
	if n > artGWindowMin {
		view := st.sc.Bounds(c).H
		if view <= 0 {
			view = 1200
		}
		top := min(st.sc.Y, st.sc.MaxY)
		if b := col.LayoutBounds(); b.H > 0 {
			top -= b.Y - st.contentY
		}
		per := int(view/artGRowH) + 1
		lo = min(max(0, int(top/artGRowH)-per), n)
		hi = min(n, max(int(top/artGRowH), 0)+2*per)
	}
	if st.rowsSeen == nil {
		services := c.Services()
		st.rowsSeen = func(*ui.Painter, ui.Rect) { services.Invalidate() }
	}
	if lo > 0 {
		ui.Box(c.Key("art-git-above")).Height(float32(lo) * artGRowH).FillWidth().Shrink(0).Draw(st.rowsSeen)
	}
	for i := lo; i < hi; i++ {
		row(i)
	}
	if hi < n {
		ui.Box(c.Key("art-git-below")).Height(float32(n-hi) * artGRowH).FillWidth().Shrink(0).Draw(st.rowsSeen)
	}
	st.rowsBuilt += hi - lo
}

// artGFileItem is GitFileItem: the checkbox, the status letter, the name
// and directory (a click opens the diff) and, for a tracked unstaged
// file, the discard button.
func (a *App) artGFileItem(c *ui.Context, p *theme.Palette, s *artState, f api.ArtGitChange) {
	st := &s.gitp
	busy := st.fileBusy[f.Path]
	row := ui.Row(c).FillWidth().Height(artGRowH).Shrink(0).Padding(3.25, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).MinWidth(0)
	hov := row.Hovered()
	if hov {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration))
	if busy {
		row.Opacity(0.5)
	}
	letter, color := artGStatus(f.Status)
	name, dir := artGSplitPath(f.Path)
	row.Children(func() {
		if artGCheckbox(c.Key("cb"), p, f.Staged, busy, f.Path) {
			st.fileBusy[f.Path] = true
			path, staged := f.Path, f.Staged
			a.artGGo(s, func(cl *api.Client, ws string) func() {
				var err error
				if staged {
					err = cl.ArtGitUnstage(a.ctx, ws, []string{path})
				} else {
					err = cl.ArtGitStage(a.ctx, ws, []string{path})
				}
				return func() {
					delete(st.fileBusy, path)
					if err != nil {
						a.showError(err.Error())
					}
					a.artGChanged(s)
				}
			})
		}
		nb := ui.ButtonBase(c.Key("name")).Justify(ui.Start).Grow(1).Shrink(1).MinWidth(0).Gap(4.875).AlignItems(ui.Center).
			Label(f.Path).Tooltip(f.Path)
		nb.Children(func() {
			ui.Text(c, letter).Font(theme.FontMono).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(color).Shrink(0)
			ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
			if dir != "" {
				ui.Text(c, dir).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(1).MinWidth(0)
			}
		})
		nb.ContextMenu(func(m *ui.Menu) { artPathMenu(c, m, s, f.Path) })
		if nb.Clicked() {
			ff := f
			st.selFile = &ff
			st.fileFor = ""
		}
		if !f.Staged && f.Status != "untracked" {
			disc := st.discarding[f.Path]
			db := ui.ButtonBase(c.Key("discard")).Size(16.25, 16.25).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
				Label(i18n.T("artifactsUi.discardChanges", "Discard changes")).Tooltip(i18n.T("artifactsUi.discardChanges", "Discard changes")).
				Disabled(disc)
			op := float32(0)
			switch {
			case db.Hovered():
				op = 1
				db.Background(p.Muted)
			case hov || disc:
				op = 0.7
			}
			if op = fadeValue(db, dimKey{}, op, hoverDuration); op < 1 {
				db.Opacity(op)
			}
			db.Children(func() { artGIcon(c, artGIRotateCcw, 9.75, p.MutedForeground, disc) })
			if db.Clicked() && !disc {
				st.discarding[f.Path] = true
				path := f.Path
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtGitDiscard(a.ctx, ws, []string{path})
					return func() {
						delete(st.discarding, path)
						if err != nil {
							a.showError(err.Error())
						}
						a.artGChanged(s)
					}
				})
			}
		}
	})
}

// ---- GitStashSection ----

// artGLoadStashes is the git-stashes SWR, fetched while the list is open.
func (a *App) artGLoadStashes(s *artState) {
	st := &s.gitp
	if st.stashBusy {
		return
	}
	st.stashBusy = true
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		list, err := cl.ArtGitStashes(a.ctx, ws)
		return func() {
			st.stashBusy = false
			st.stashLoaded = true
			if err == nil {
				st.stashes = list
			}
		}
	})
}

func (a *App) artGStash(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	if st.stashOpBusy == nil {
		st.stashOpBusy = map[int]bool{}
	}
	ui.Column(c.Key("art-git-stash")).FillWidth().Gap(3.25).MinWidth(0).Children(func() {
		ui.Row(c).FillWidth().Gap(3.25).AlignItems(ui.Center).Children(func() {
			count := ""
			if len(st.stashes) > 0 {
				count = " (" + itoa(len(st.stashes)) + ")"
			}
			if artGSectionHeader(c.Key("hdr"), p, i18n.T("artifactsUi.stashes", "Stashes"), count, artGIArchive, st.stashOpen, false).Clicked() {
				st.stashOpen = !st.stashOpen
				if st.stashOpen {
					a.artGLoadStashes(s)
				}
			}
			ui.Spacer(c)
			a.artGStashPush(c, p, s)
		})
		if !st.stashOpen {
			return
		}
		ui.Column(c).FillWidth().Margin(0, 0, 0, 3.25).Gap(1.625).MinWidth(0).Children(func() {
			switch {
			case !st.stashLoaded:
				ui.Row(c).FillWidth().Padding(6.5, 0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					artGIcon(c, artGILoader2, 9.75, p.MutedForeground, true).Margin(0, 4.875, 0, 0)
					ui.Text(c, i18n.T("artifactsUi.loadingStashes", "Loading stashes...")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			case len(st.stashes) == 0:
				ui.Text(c, i18n.T("artifactsUi.noStashes", "No stashes")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					FillWidth().TextAlign(ui.Center).Padding(6.5, 0)
			default:
				now := time.Now()
				for _, sh := range st.stashes {
					a.artGStashRow(c.Key("stash-"+itoa(sh.Index)), p, s, sh, now)
				}
			}
		})
	})
}

// artGStashRow is one stash: its message and date, pop and drop on hover.
func (a *App) artGStashRow(c *ui.Context, p *theme.Palette, s *artState, sh api.ArtGitStash, now time.Time) {
	st := &s.gitp
	row := ui.Row(c).FillWidth().Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).MinWidth(0)
	hov := row.Hovered()
	if hov {
		row.Background(rowHover(p))
	}
	row.Children(func() {
		msg := sh.Message
		if msg == "" {
			msg = "stash@{" + itoa(sh.Index) + "}"
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Tooltip(sh.Message)
			ui.Text(c, artGTimeAgo(artGParseTime(sh.Date), now)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		busy := st.stashOpBusy[sh.Index]
		anyBusy := len(st.stashOpBusy) > 0 // w2: loadingIndex !== null disables every row
		btns := ui.Row(c).Gap(1.625).AlignItems(ui.Center).Shrink(0)
		op := float32(0)
		if hov || busy {
			op = 1
		}
		if op = fadeValue(btns, dimKey{}, op, hoverDuration); op < 1 {
			btns.Opacity(op)
		}
		btns.Children(func() {
			idx := sh.Index
			run := func(kind string) {
				st.stashOpBusy[idx] = true
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtGitStashOp(a.ctx, ws, kind, idx, "")
					return func() {
						delete(st.stashOpBusy, idx)
						if err != nil {
							a.showError(err.Error())
						}
						a.artGLoadStashes(s)
						if kind == "pop" {
							a.artGChanged(s)
						}
					}
				})
			}
			if artGIconBtn(c.Key("pop"), p, 16.25, 16.25, artGIArchiveRestore, 9.75, p.Foreground, busy,
				i18n.T("artifactsUi.popStash", "Pop stash"), anyBusy).Clicked() && !anyBusy {
				run("pop")
			}
			if artGIconBtn(c.Key("drop"), p, 16.25, 16.25, artGITrash2, 9.75, p.Destructive, false,
				i18n.T("artifactsUi.dropStash", "Drop stash"), anyBusy).Clicked() && !anyBusy {
				run("drop")
			}
		})
	})
}

// artGStashPush is the "+" trigger and its w-64 p-2 popover: an optional
// message and the Stash Changes button.
func (a *App) artGStashPush(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	label := i18n.T("artifactsUi.stashChanges", "Stash Changes")
	b := ui.ButtonBase(c.Key("art-git-stash-add")).Size(26, 16.25).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label).Shrink(0)
	if b.Hovered() || st.stashPop {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() { ui.Icon(c, artGIPlus).Size(9.75, 9.75).TextColor(p.Foreground) })
	if b.Clicked() {
		st.stashPop = !st.stashPop
	}
	open := st.stashPop
	shown := st.stashPres.shown(open)
	if !shown {
		return
	}
	push := func() {
		if st.stashing {
			return
		}
		st.stashing = true
		msg := strings.TrimSpace(st.stashMsg)
		a.artGGo(s, func(cl *api.Client, ws string) func() {
			err := cl.ArtGitStashOp(a.ctx, ws, "push", -1, msg)
			return func() {
				st.stashing = false
				if err != nil {
					a.showError(err.Error())
					return
				}
				st.stashMsg = ""
				st.stashPop = false
				a.artGLoadStashes(s)
				a.artGChanged(s)
			}
		})
	}
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0)
		st.stashPres.radix(panel, open, 0, -slide, 1, 0)
		popShadow(panel.Width(208).Padding(6.5).Gap(6.5).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			in := artGInput(c.Key("art-git-stashmsg"), p, &st.stashMsg, i18n.T("artifactsUi.stashMessagePlaceholder", "Stash message (optional)"), 22.75).
				FillWidth().OnSubmit(push)
			if open && st.stashPres.entering {
				in.Focus()
			}
			lb := label
			if st.stashing {
				lb = i18n.T("artifactsUi.stashing", "Stashing...")
			}
			if artGBtn(c.Key("go"), p, artGPrimary, 22.75, 8.45, false, nil, false, lb, st.stashing).FillWidth().Clicked() {
				push()
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.stashPop = false
		}
	})
}

// ---- GitHistorySection ----

func (a *App) artGHistory(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	ui.Column(c.Key("art-git-history")).FillWidth().Gap(3.25).MinWidth(0).Children(func() {
		if artGSectionHeader(c.Key("hdr"), p, "HEAD", "", artGIHistory, !st.histClosed, false).AlignSelf(ui.Start).Clicked() {
			st.histClosed = !st.histClosed
		}
		if st.histClosed {
			return
		}
		ui.Column(c).FillWidth().Margin(0, 0, 0, 3.25).Gap(1.625).MinWidth(0).Children(func() {
			switch {
			case !st.histLoaded && len(st.commits) == 0:
				artGLoading(c, p, i18n.T("artifactsUi.loadingHistory", "Loading history..."))
			case len(st.commits) == 0:
				ui.Text(c, i18n.T("artifactsUi.noCommits", "No commits yet")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).FillWidth().TextAlign(ui.Center).Padding(13, 0)
			default:
				now := time.Now()
				for _, cm := range st.commits {
					a.artGCommitItem(c.Key("c-"+cm.Hash), p, s, cm, now)
				}
				if len(st.commits) == st.histLimit {
					label := i18n.T("artifactsUi.loadMore", "Load more")
					if st.histBusy {
						label = i18n.T("common.loading", "Loading...")
					}
					mb := ui.ButtonBase(c.Key("more")).FillWidth().Height(22.75).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).
						Label(label).Disabled(st.histBusy)
					if mb.Hovered() {
						mb.Background(rowHover(p))
					}
					mb.Children(func() {
						if st.histBusy {
							artGIcon(c, artGILoader2, 9.75, p.MutedForeground, true).Margin(0, 3.25, 0, 0)
						}
						ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
					if mb.Clicked() && !st.histBusy {
						st.histLimit += 20
						st.histAt = time.Time{}
						a.artGLoadHistory(s)
					}
				}
			}
		})
	})
}

// artGCommitItem is GitCommitItem: the short hash, the message and
// "author · time ago".
func (a *App) artGCommitItem(c *ui.Context, p *theme.Palette, s *artState, cm api.ArtGitCommit, now time.Time) {
	st := &s.gitp
	b := ui.ButtonBase(c).Justify(ui.Start).FillWidth().Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Start).MinWidth(0).
		Label(cm.Message).Clip()
	switch {
	case st.selCommit == cm.Hash:
		b.Background(p.Primary.Alpha(0.1))
	case b.Hovered():
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Text(c, cm.ShortHash).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary.Alpha(0.8)).Shrink(0)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, cm.Message).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Tooltip(cm.Message)
			ui.Row(c).MinWidth(0).Children(func() {
				ui.Text(c, cm.Author).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(1).MinWidth(0)
				// "·" is 1.7 wider here than in the web font: mx-1 less half
				// of that each side keeps the glyph and the time in place.
				ui.Text(c, "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 2.4).Shrink(0)
				ui.Text(c, artGTimeAgo(artGParseTime(cm.Date), now)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Shrink(1).MinWidth(0)
			})
		})
	})
	if b.Clicked() {
		st.selCommit = cm.Hash
		st.detailFor = ""
	}
}
