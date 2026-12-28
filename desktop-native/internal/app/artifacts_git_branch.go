package app

// GitBranchSection: the branch picker (checkout, create, delete), the
// ahead/behind counts and fetch / pull / push (git/GitBranchSection.tsx).

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artGInput is the shadcn Input at h px tall in text-xs: border-input,
// rounded-md, px-3, shadow-xs, dark bg-input/30, a ring when focused.
func artGInput(c *ui.Context, p *theme.Palette, v *string, placeholder string, h float32) ui.Element {
	return artGInputSz(c, p, v, placeholder, h, textXs, lhXs)
}

// artGInputSz is artGInput at another text size: the branch picker's
// h-7 text-xs Input renders 29.25 tall in text-sm at compact density.
func artGInputSz(c *ui.Context, p *theme.Palette, v *string, placeholder string, h, fs, lh float32) ui.Element {
	in := ui.TextInputBase(c, v).Placeholder(placeholder).PlaceholderColor(p.MutedForeground.Alpha(0.6)).
		TextColor(p.Foreground).FontSize(fs).LineHeight(lh).Height(h).Padding(0, 9.75).Radius(radiusMd).
		Border(1, p.Input).MinWidth(0)
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	if in.Focused() {
		in.BorderColor(p.Ring.Alpha(0.25)).InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.125))
	}
	return in
}

// artGBranchRow is the row over the sections: px-3 py-2, border-b,
// bg-muted/30.
func (a *App) artGBranchRow(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	g := st.status
	branch := artGStr(g.Branch)
	upstream := artGStr(g.Upstream)
	ui.Row(c.Key("art-git-branchrow")).FillWidth().Shrink(0).Padding(6.5, 9.75).Gap(4.875).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		a.artGBranchPicker(c, p, s, branch)
		if upstream != "" && (g.Ahead > 0 || g.Behind > 0) {
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Shrink(0).Children(func() {
				if g.Ahead > 0 {
					ui.Row(c).Gap(1.625).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, artGIArrowUp).Size(9.75, 9.75).TextColor(p.MutedForeground)
						ui.Text(c, itoa(g.Ahead)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
				if g.Behind > 0 {
					ui.Row(c).Gap(1.625).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, artGIArrowDown).Size(9.75, 9.75).TextColor(p.MutedForeground)
						ui.Text(c, itoa(g.Behind)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
			})
		}
		ui.Spacer(c)
		ui.Row(c).Gap(1.625).AlignItems(ui.Center).Shrink(0).Children(func() {
			if artGIconBtn(c.Key("fetch"), p, 22.75, 22.75, artGIRefreshCw, 11.375, p.Foreground, st.fetchBusy,
				i18n.T("artifactsUi.fetch", "Fetch"), st.fetchBusy).Clicked() {
				st.fetchBusy = true
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtGitFetch(a.ctx, ws, true)
					return func() {
						st.fetchBusy = false
						if err != nil {
							a.showError(err.Error())
						}
						a.artGChanged(s)
					}
				})
			}
			pullLabel := i18n.T("artifactsUi.pull", "Pull")
			if upstream == "" {
				pullLabel = i18n.T("artifactsUi.noUpstream", "No upstream set")
			}
			if artGIconBtn(c.Key("pull"), p, 22.75, 22.75, artGIArrowDown, 11.375, p.Foreground, st.pullBusy,
				pullLabel, st.pullBusy || upstream == "").Clicked() {
				st.pullBusy = true
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtGitPull(a.ctx, ws)
					return func() {
						st.pullBusy = false
						if err != nil {
							a.showError(err.Error())
						}
						a.artGChanged(s)
					}
				})
			}
			pushLabel := i18n.T("artifactsUi.push", "Push")
			if upstream == "" {
				pushLabel = i18n.T("artifactsUi.pushSetUpstream", "Push and set upstream")
			}
			if artGIconBtn(c.Key("push"), p, 22.75, 22.75, artGIArrowUp, 11.375, p.Foreground, st.pushBusy,
				pushLabel, st.branchBusy()).Clicked() {
				a.artGPush(s)
			}
		})
	})
}

// The commit endpoint returns these messages instead of Git's stderr.
const (
	artGBranchChanged = "No branch is checked out or the branch changed during the commit."
	artGPushFailed    = "The commit was saved locally. Push failed."
)

type artGUnpushed struct {
	branch string
	reason string // empty when there's no remote
}

func (st *artGitState) pushBranchChanged() {
	st.unpushed = nil
	st.commitErr = artGCheckBranch()
}

// What a commit that was made still asks for before a push.
func artGCheckBranch() string {
	return i18n.T("artifactsUi.commitBranchChanged", "Committed locally. Check the branch before pushing.")
}

func artGCheckHistory() string {
	return i18n.T("artifactsUi.commitReadFailed", "Committed locally. Check Git history before pushing.")
}

func (st *artGitState) branchBusy() bool {
	return st.committing || st.pushBusy || st.creating || st.checkingOut != ""
}

// Both Push buttons retry only the push. A checkout outside Alma can make
// the last status poll stale, so check the branch again before retrying.
func (a *App) artGPush(s *artState) {
	st := &s.gitp
	if st.branchBusy() || st.ws != s.wsID {
		return
	}
	st.pushBusy = true
	pending := st.unpushed
	status := st.status
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		var err error
		if pending != nil {
			status, err = cl.ArtGitStatus(a.ctx, ws, false)
			if err == nil && status.Branch == nil { // not read, which is not a checkout
				err = errors.New(i18n.T("artifactsUi.failedLoadGitStatus", "Failed to load git status"))
			}
		}
		changed := err == nil && pending != nil && artGStr(status.Branch) != pending.branch
		if err == nil && !changed {
			err = cl.ArtGitPush(a.ctx, ws, "", "", artGStr(status.Upstream) == "")
		}
		return func() {
			st.pushBusy = false
			switch {
			case changed:
				st.pushBranchChanged()
			case err == nil:
				st.unpushed = nil
				if st.commitErr == artGCheckBranch() || st.commitErr == artGCheckHistory() {
					st.commitErr = ""
				}
			case st.unpushed != nil:
				st.unpushed.reason = err.Error()
			default:
				a.showError(err.Error())
			}
			a.artGChanged(s)
		}
	})
}

func (a *App) artGPushNotice(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	if st.ws != s.wsID || st.unpushed.branch != artGStr(st.status.Branch) || st.creating || st.checkingOut != "" {
		return
	}
	ui.Column(c.Key("art-git-unpushed")).FillWidth().Gap(6.5).Children(func() {
		if reason := st.unpushed.reason; reason != "" {
			ui.Text(c, i18n.T("artifactsUi.commitPushFailed", "Committed locally. Push failed.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Wrap()
			if reason != artGPushFailed {
				ui.Text(c, reason).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
			}
		} else {
			ui.Text(c, i18n.T("artifactsUi.commitNotPushed", "Committed locally. Add a Git remote before pushing.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Wrap()
		}
		if artGBtn(c.Key("retry-push"), p, artGOutline, 26, 8.45, true, artGIArrowUp, st.pushBusy,
			i18n.T("artifactsUi.retryPush", "Retry push"), st.branchBusy()).Clicked() {
			a.artGPush(s)
		}
	})
}

// artGLoadBranches is the git-branches SWR, fetched while the picker is
// open.
func (a *App) artGLoadBranches(s *artState) {
	st := &s.gitp
	if st.branchesBusy {
		return
	}
	st.branchesBusy = true
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		bs, err := cl.ArtGitBranches(a.ctx, ws)
		return func() {
			st.branchesBusy = false
			if err == nil {
				if bs == nil {
					bs = []api.ArtGitBranch{}
				}
				st.branches = bs
			}
		}
	})
}

// artGBranchPicker is the h-7 ghost trigger and its w-64 popover.
func (a *App) artGBranchPicker(c *ui.Context, p *theme.Palette, s *artState, branch string) {
	st := &s.gitp
	name := branch
	if name == "" {
		name = i18n.T("artifactsUi.noBranch", "No branch")
	}
	b := ui.ButtonBase(c.Key("art-git-branch")).Height(22.75).Padding(0, 8.125).Gap(4.875).Radius(radiusXl).
		AlignItems(ui.Center).Shrink(0).Label(name)
	if b.Hovered() || st.branchOpen {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Icon(c, artGIGitBranch).Size(11.375, 11.375).TextColor(p.Foreground)
		ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxWidth(97.5).MaxLines(1)
		ui.Icon(c, artGIChevronDown).Size(9.75, 9.75).TextColor(p.Foreground)
	})
	if b.Clicked() {
		st.branchOpen = !st.branchOpen
		if st.branchOpen {
			st.branches = nil
		}
	}
	open := st.branchOpen
	if open && st.branches == nil {
		a.artGLoadBranches(s)
	}
	shown := st.branchPres.shown(open)
	if !shown {
		return
	}
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		// align="start" sideOffset=4.
		panel.AttachTo(b, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(4, 0, 0, 0)
		st.branchPres.radix(panel, open, 0, -slide, 0, 0)
		popShadow(panel.Width(208).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).Clip(), p)
		panel.Children(func() {
			ui.Row(c).FillWidth().Padding(6.5).Gap(4.875).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				create := func() {
					nm := strings.TrimSpace(st.newBranch)
					if nm == "" || st.branchBusy() {
						return
					}
					// The box finds as well: a name that is already a branch
					// checks it out.
					for _, br := range st.branches {
						if br.Name == nm {
							if !br.Current {
								a.artGCheckout(s, nm)
							}
							return
						}
					}
					st.creating = true
					a.artGGo(s, func(cl *api.Client, ws string) func() {
						err := cl.ArtGitCreateBranch(a.ctx, ws, nm, true)
						return func() {
							st.creating = false
							if err != nil {
								a.showError(err.Error())
								return
							}
							st.unpushed = nil
							st.newBranch = ""
							st.branchOpen = false
							a.artGChanged(s)
						}
					})
				}
				in := artGInputSz(c.Key("art-git-newbranch"), p, &st.newBranch, i18n.T("artifactsUi.findOrCreateBranch", "Find or create a branch..."), 29.25, textSm, lhSm).
					Grow(1).OnSubmit(create)
				if open && st.branchPres.entering {
					in.Focus()
				}
				if artGIconBtn(c.Key("create"), p, 28.25, 26, artGIPlus, 11.375, p.Foreground, st.creating,
					i18n.T("artifactsUi.createBranch", "Create branch"), strings.TrimSpace(st.newBranch) == "" || st.creating).Clicked() {
					create()
				}
			})
			ui.Scroll(c.Key("art-git-branches")).FillWidth().MaxHeight(300).Children(func() {
				var local, remote []api.ArtGitBranch
				q := strings.ToLower(strings.TrimSpace(st.newBranch))
				for _, br := range st.branches {
					if q != "" && !strings.Contains(strings.ToLower(br.Name), q) {
						continue
					}
					if br.Remote {
						remote = append(remote, br)
					} else {
						local = append(local, br)
					}
				}
				if len(local) > 0 {
					a.artGBranchGroup(c.Key("local"), p, s, i18n.T("artifactsUi.local", "Local"), local, false)
				}
				if len(remote) > 0 {
					a.artGBranchGroup(c.Key("remote"), p, s, i18n.T("artifactsUi.remote", "Remote"), remote, true)
				}
			})
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.branchOpen = false
		}
	})
}

// artGBranchGroup is a p-1 block of branch rows under its caption.
func (a *App) artGBranchGroup(c *ui.Context, p *theme.Palette, s *artState, title string, list []api.ArtGitBranch, remote bool) {
	st := &s.gitp
	box := ui.Column(c).FillWidth().Padding(3.25)
	if remote {
		box.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
	}
	box.Children(func() {
		ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).Padding(3.25, 6.5)
		for i, br := range list {
			br := br
			row := ui.ButtonBase(c.Key(br.Name)).Justify(ui.Start).FillWidth().Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).
				Label(br.Name).Disabled(st.checkingOut != "" && !br.Current) // the current row stays undimmed
			if i < len(list)-1 {
				row.Margin(0, 0, 1.625, 0)
			}
			hov := row.Hovered()
			if br.Current || hov {
				row.Background(p.Muted)
			}
			skip := false
			fg := p.Foreground
			if remote {
				fg = p.MutedForeground
			}
			row.Children(func() {
				switch {
				case br.Current:
					ui.Icon(c, artGICheck).Size(11.375, 11.375).TextColor(p.Primary).Shrink(0)
				case st.checkingOut == br.Name:
					artGIcon(c, artGILoader2, 11.375, fg, true)
				default:
					ui.Box(c).Size(11.375, 11.375).Shrink(0)
				}
				ui.Text(c, br.Name).FontSize(textSm).LineHeight(lhSm).TextColor(fg).Grow(1).Shrink(1).MinWidth(0).MaxLines(1)
				// Not in Electron: a local branch other than the current one
				// can be deleted from its row.
				if !remote && !br.Current && hov {
					del := artGIconBtn(c.Key("del"), p, 16.25, 16.25, artGITrash2, 9.75, p.Destructive, false,
						i18n.T("artifactsUi.deleteBranch", "Delete branch"), false)
					if del.Clicked() {
						skip = true
						name := br.Name
						a.artGGo(s, func(cl *api.Client, ws string) func() {
							err := cl.ArtGitDeleteBranch(a.ctx, ws, name, false)
							return func() {
								if err != nil {
									a.showError(err.Error())
								}
								st.branches = nil
							}
						})
					}
				}
			})
			if row.Clicked() && !skip && !br.Current {
				a.artGCheckout(s, br.Name)
			}
		}
	})
}

// artGCheckout checks out the branch name and closes the picker.
func (a *App) artGCheckout(s *artState, name string) {
	st := &s.gitp
	if st.branchBusy() {
		return
	}
	st.checkingOut = name
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		err := cl.ArtGitCheckout(a.ctx, ws, name)
		return func() {
			st.checkingOut = ""
			if err != nil {
				a.showError(err.Error())
				return
			}
			st.unpushed = nil
			st.branchOpen = false
			st.newBranch = ""
			a.artGChanged(s)
		}
	})
}
