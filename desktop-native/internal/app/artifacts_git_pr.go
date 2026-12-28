package app

// A worktree's GitHub side: GitHubStatusWarning, GitPRSection (with its
// chat-driven Create PR / Commit & Push / Push / Fix CI, and Update /
// Merge), PostMergeDialog and ConflictResolutionPanel.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The prompts GitPRSection sends to the workspace's chat.
const (
	artGPromptCreatePR = "Please help me create commits and submit a PR using git and gh CLI. Follow conventional commit format (e.g., feat:, fix:, refactor:). Create multiple commits if the changes are logically separate. Use `gh pr create` to create the pull request."
	artGPromptCommit   = "Please help me commit the current changes and push to the remote branch using git. Follow conventional commit format (e.g., feat:, fix:, refactor:). Create multiple commits if the changes are logically separate."
	artGPromptPush     = "Please push the current branch to the remote repository using git."
)

func artGPromptFixCI(n int, path string) string {
	return "The CI checks are failing for PR #" + itoa(n) + ". I've downloaded the failure logs to: " + path + "\n\n" +
		"Please read this file to understand the CI failures, then make the necessary code changes to fix them. After fixing, commit and push the changes using git."
}

// ---- GitHubStatusWarning ----

func (a *App) artGGitHubWarning(c *ui.Context, p *theme.Palette, gh *api.ArtGitHubStatus) {
	if gh.IsInstalled && gh.IsAuthenticated {
		return
	}
	ui.Row(c.Key("art-git-ghwarn")).Margin(6.5, 9.75).Padding(9.75).Gap(6.5).AlignItems(ui.Center).Radius(radiusMd).
		Border(1, p.Destructive.Alpha(0.3)).Background(p.Destructive.Alpha(0.1)).Shrink(0).Children(func() {
		ui.Icon(c, artGITriangleAlert).Size(13, 13).TextColor(p.Destructive).Shrink(0)
		if !gh.IsInstalled {
			ui.Row(c).Grow(1).Gap(6.5).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, i18n.T("artifactsUi.ghNotInstalled", "GitHub CLI is not installed")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
				if artGBtn(c.Key("install"), p, artGOutline, 19.5, 8.45, true, artGIExternalLink, false, i18n.T("artifactsUi.install", "Install"), false).Clicked() {
					openExternal("https://cli.github.com/")
				}
			})
			return
		}
		ui.Column(c).Gap(4.875).Children(func() {
			ui.Text(c, i18n.T("artifactsUi.ghNotAuthed", "GitHub CLI is not authenticated")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			ui.Text(c, "gh auth login").Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
				Background(p.Muted).Padding(1.625, 4.875).Radius(radiusXs).AlignSelf(ui.Start)
		})
	})
}

// ---- GitPRSection ----

// artGSendChat is useArtifactWorkspaceContext's sendMessage: the text goes
// to the workspace's thread through the app's normal send path.
func (a *App) artGSendChat(s *artState, text string) bool {
	th := s.threadID
	if th == "" {
		th = a.current
	}
	if artIsHd(th) {
		// hd_art.go: a failed send stops the button's spinner.
		if !a.artHdSendThen(th, text, func() { s.gitp.prAction, s.gitp.prSent = "", false }) {
			return false
		}
		s.gitp.prSent, s.gitp.prSawGen = true, false
		return true
	}
	if th == "" || a.client == nil {
		return false
	}
	a.sendTo(th, text)
	s.gitp.prSent, s.gitp.prSawGen = true, false
	return true
}

func (st *artGitState) artGChatBusy(a *App, s *artState) bool {
	th := s.threadID
	if th == "" {
		th = a.current
	}
	return st.prSent && a.artGenerating(th)
}

// artGLoadPR is the workspace-pr SWR.
func (a *App) artGLoadPR(s *artState) {
	st := &s.gitp
	if st.prBusy {
		return
	}
	st.prBusy = true
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		pr, err := cl.ArtPR(a.ctx, ws)
		return func() {
			st.prBusy = false
			st.prLoaded = true
			if err == nil {
				prev := st.pr
				st.pr = pr
				if pr != nil && pr.State == "MERGED" && prev != nil && prev.State != "MERGED" {
					a.artRefreshBadges()
				}
			}
			now := time.Now()
			switch {
			case st.prRetry > 0 && st.pr == nil:
				st.prRetry--
				st.prAt = now.Add(2 * time.Second)
			case st.pr != nil && st.pr.State == "OPEN" && artGStr(st.pr.ChecksStatus) != "SUCCESS":
				st.prRetry = 0
				st.prAt = now.Add(time.Minute)
			case st.pr != nil && st.pr.State == "OPEN":
				st.prRetry = 0
				st.prAt = now.Add(5 * time.Minute)
			default:
				st.prRetry = 0
				st.prAt = time.Time{}
			}
		}
	})
}

func (a *App) artGPRSection(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	g := st.status
	hasChanges := len(g.Staged)+len(g.Unstaged) > 0
	if !st.prLoaded && !st.prBusy {
		a.artGLoadPR(s)
	} else if !st.prAt.IsZero() && !st.prBusy {
		if d := time.Until(st.prAt); d <= 0 {
			a.artGLoadPR(s)
		} else {
			c.After(d)
		}
	}
	// A chat-driven action stays busy until its turn finishes, then the PR
	// and the status refresh (Create PR retries the PR fetch 3 times).
	th := s.threadID
	if th == "" {
		th = a.current
	}
	if st.prSent {
		if a.artGenerating(th) {
			st.prSawGen = true
		} else if st.prSawGen {
			wasCreate := st.prAction == "create"
			st.prSent, st.prSawGen, st.prAction = false, false, ""
			if wasCreate {
				st.prRetry = 3
			}
			a.artGLoadPR(s)
			a.artGChanged(s)
		}
	}
	// Ahead of the remote with nothing to commit: poll the status every 5s.
	a.e1PRAheadPoll(c, s, st.pr != nil && st.pr.State == "OPEN" && g.Ahead > 0 && !hasChanges)
	busy := st.artGChatBusy(a, s)
	card := func(fn func()) {
		ui.Column(c.Key("art-git-pr")).FillWidth().Radius(9.75).Border(1, p.Border).Clip().MinWidth(0).Children(fn)
	}
	if !st.prLoaded {
		card(func() {
			ui.Row(c).Padding(11.375).Gap(8.125).AlignItems(ui.Center).Children(func() {
				artGIcon(c, artGILoader2, 13, p.MutedForeground, true)
				ui.Text(c, i18n.T("artifactsUi.loadingPRStatus", "Loading PR status...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
		})
		return
	}
	pr := st.pr
	if pr == nil {
		card(func() {
			ui.Row(c).Padding(11.375).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Gap(8.125).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, artGIGitPullRequest).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.7))
					ui.Text(c, i18n.T("artifactsUi.noPullRequest", "No pull request")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
				on := busy && st.prAction == "create"
				if artGBtn(c.Key("create"), p, artGPrimary, 26, 8.45, true, nilIf(on, artGILoader2), on,
					i18n.T("artifactsUi.createPRShort", "Create PR"), on).Clicked() && !on {
					if a.artGSendChat(s, artGPromptCreatePR) {
						st.prAction = "create"
					}
				}
			})
		})
		return
	}
	dark := p.Dark
	tone := func(light, dk ui.Color) ui.Color {
		if dark {
			return dk
		}
		return light
	}
	green := tone(artGEmerald600, artGEmerald400.Alpha(0.8))
	red := tone(artGRose600, artGRose400.Alpha(0.8))
	amber := tone(ui.Hex("#b28a71"), ui.Hex("#d3bb93").Alpha(0.8))
	card(func() {
		// Header
		ui.Row(c.Key("hdr")).FillWidth().Padding(8.125, 11.375).Gap(6.5).AlignItems(ui.Center).
			Background(p.Muted.Alpha(0.2)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).MinWidth(0).Children(func() {
			ui.Icon(c, artGIGitPullRequest).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, "#"+itoa(pr.Number)).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground.Alpha(0.9)).Shrink(0)
			ui.Text(c, pr.Title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(0.8)).MaxLines(1).Shrink(1).MinWidth(0)
			var bc ui.Color
			switch pr.State {
			case "OPEN":
				bc = artGEmerald500
			case "MERGED":
				bc = ui.Hex("#857ba9")
			default:
				bc = artGRose500
			}
			fg := tone(artGEmerald600, artGEmerald400.Alpha(0.8))
			if pr.State == "MERGED" {
				fg = tone(artGViolet600, artGViolet400.Alpha(0.8))
			} else if pr.State != "OPEN" {
				fg = red
			}
			artGBadge(c, pr.State, fg, bc.Alpha(0.1), bc.Alpha(0.2))
			if pr.IsDraft {
				artGBadge(c, i18n.T("artifactsUi.draftBadge", "Draft"), p.MutedForeground, ui.Color{}, p.MutedForeground.Alpha(0.3))
			}
			if artGIconBtn(c.Key("open"), p, 19.5, 19.5, artGIExternalLink, 11.375, p.MutedForeground, false,
				i18n.T("artifactsUi.openInBrowser", "Open in Browser"), false).Clicked() && pr.URL != "" {
				openExternal(pr.URL)
			}
		})
		// Stats
		ui.Column(c.Key("stats")).FillWidth().Padding(8.125, 11.375).Gap(4.875).Children(func() {
			row := func(label string, right func()) {
				ui.Row(c.Key("r-" + label)).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.8))
					ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(right)
				})
			}
			t := func(s string, col ui.Color) ui.Element {
				return ui.Text(c, s).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(col)
			}
			row(i18n.T("artifactsUi.changes", "Changes"), func() {
				ui.Row(c).Children(func() {
					t("+"+itoa(pr.Additions), tone(artGEmerald600, artGEmerald400.Alpha(0.7)))
					t("/", p.MutedForeground.Alpha(0.5)).Margin(0, 3.25)
					t("-"+itoa(pr.Deletions), tone(artGRose600, artGRose400.Alpha(0.7)))
					t("("+i18n.T("artifactsUi.filesCount", "{{n}} files", "n", pr.ChangedFiles)+")", p.MutedForeground.Alpha(0.7)).Margin(0, 0, 0, 4.875)
				})
			})
			row(i18n.T("artifactsUi.statusLabel", "Status"), func() {
				switch pr.Mergeable {
				case "MERGEABLE":
					ui.Icon(c, artGICheck).Size(9.75, 9.75).TextColor(green)
					t(i18n.T("artifactsUi.canBeMerged", "Can be merged"), green).Margin(0, 0, 0, -3.25)
				case "CONFLICTING":
					ui.Icon(c, artGITriangleAlert).Size(9.75, 9.75).TextColor(amber)
					t(i18n.T("artifactsUi.hasConflicts", "Has conflicts"), amber).Margin(0, 0, 0, -3.25)
				default:
					t(i18n.T("artifactsUi.unknownStatus", "Unknown"), p.MutedForeground)
				}
			})
			if cs := artGStr(pr.ChecksStatus); cs != "" {
				row(i18n.T("artifactsUi.checksLabel", "Checks"), func() {
					col := amber
					switch cs {
					case "SUCCESS":
						col = green
					case "FAILURE":
						col = red
					}
					t(cs, col)
					if cs == "FAILURE" && pr.State == "OPEN" {
						a.artGFixCI(c, p, s, red)
					}
				})
			}
			if rd := artGStr(pr.ReviewDecision); rd != "" {
				col := amber
				switch rd {
				case "APPROVED":
					col = green
				case "CHANGES_REQUESTED":
					col = red
				}
				row(i18n.T("artifactsUi.reviewLabel", "Review"), func() { t(strings.Replace(rd, "_", " ", 1), col) })
			}
		})
		if st.prErr != "" {
			ui.Text(c, st.prErr).FontSize(textXs).LineHeight(lhXs).TextColor(red).Wrap().Padding(0, 11.375, 6.5, 11.375)
		}
		if pr.State == "OPEN" {
			a.artGPRActions(c, p, s, pr, hasChanges, busy)
		}
	})
}

// nilIf is icon when on, else nil.
func nilIf(on bool, icon *ui.SVG) *ui.SVG {
	if on {
		return icon
	}
	return nil
}

// artGBadge is Badge variant="outline" at text-[10px] px-1.5 py-0.
func artGBadge(c *ui.Context, label string, fg, bg, border ui.Color) {
	b := ui.Row(c).Padding(0, 4.875).Radius(radiusMd).Border(1, border).AlignItems(ui.Center).Shrink(0)
	if bg != (ui.Color{}) {
		b.Background(bg)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(fg).NoWrap()
	})
}

// artGFixCI is the Checks row's Fix: download the CI logs, then ask the
// chat to fix them.
func (a *App) artGFixCI(c *ui.Context, p *theme.Palette, s *artState, red ui.Color) {
	st := &s.gitp
	on := st.prAction == "fix"
	b := ui.ButtonBase(c.Key("art-git-fixci")).Gap(3.25).AlignItems(ui.Center).Label(i18n.T("artifactsUi.fix", "Fix")).Disabled(on)
	fg := red
	if b.Hovered() && !on {
		fg = tone2(p, artGRose500, ui.Hex("#d8acb0").Alpha(0.8))
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		artGIcon(c, artGIWrench, 9.75, fg, on)
		ui.Text(c, i18n.T("artifactsUi.fix", "Fix")).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(fg)
	})
	if !b.Clicked() || on || st.pr == nil {
		return
	}
	st.prAction, st.prErr = "fix", ""
	n := st.pr.Number
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		_, path, err := cl.ArtCILogs(a.ctx, ws)
		return func() {
			if err != nil {
				st.prAction = ""
				st.prErr = errText(err, i18n.T("artifactsUi.failedGetCILogs", "Failed to get CI logs"))
				return
			}
			if !a.artGSendChat(s, artGPromptFixCI(n, path)) {
				st.prAction = ""
			}
		}
	})
}

func tone2(p *theme.Palette, light, dark ui.Color) ui.Color {
	if p.Dark {
		return dark
	}
	return light
}

// artGPRActions is an open PR's footer: Commit & Push with changes, Push
// when ahead, otherwise Update (rebase on the base) and Merge (squash).
func (a *App) artGPRActions(c *ui.Context, p *theme.Palette, s *artState, pr *api.ArtPRInfo, hasChanges, busy bool) {
	st := &s.gitp
	ahead := st.status.Ahead
	ui.Row(c.Key("art-git-pr-actions")).FillWidth().Padding(8.125, 11.375).Gap(6.5).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		chat := busy && st.prAction == "commit"
		icon := func(on bool, idle *ui.SVG) *ui.SVG {
			if on {
				return artGILoader2
			}
			return idle
		}
		switch {
		case hasChanges:
			if artGBtn(c.Key("cp"), p, artGPrimary, 26, 8.45, true, icon(chat, artGIGitCommitHorizontal), chat,
				i18n.T("artifactsUi.commitAndPush", "Commit & Push"), chat).Grow(1).Clicked() && !chat {
				if a.artGSendChat(s, artGPromptCommit) {
					st.prAction = "commit"
				}
			}
		case ahead > 0:
			if artGBtn(c.Key("push"), p, artGPrimary, 26, 8.45, true, icon(chat, artGIArrowUp), chat,
				i18n.T("artifactsUi.push", "Push"), chat).Grow(1).Clicked() && !chat {
				if a.artGSendChat(s, artGPromptPush) {
					st.prAction = "commit"
				}
			}
		default:
			upd, mrg := st.prAction == "update", st.prAction == "merge"
			if artGBtn(c.Key("upd"), p, artGOutline, 26, 8.45, true, icon(upd, artGIRefreshCw), upd,
				i18n.T("common.update", "Update"), upd || mrg).Grow(1).Clicked() && !upd && !mrg {
				st.prAction, st.prErr = "update", ""
				current := *pr
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					res, err := cl.ArtUpdatePR(a.ctx, ws, current)
					return func() {
						st.prAction = ""
						if err != nil {
							st.prErr = errText(err, i18n.T("artifactsUi.failedUpdateFromMain", "Failed to update from main"))
							return
						}
						if res == nil || !res.HasConflicts {
							a.artGLoadPR(s)
						}
						a.artGChanged(s)
						st.rebase = nil
						a.artGRebaseStatus(s)
					}
				})
			}
			if artGBtn(c.Key("merge"), p, artGPrimary, 26, 8.45, true, icon(mrg, artGIGitMerge), mrg,
				i18n.T("artifactsUi.merge", "Merge"), pr.Mergeable != "MERGEABLE" || mrg || upd).Grow(1).Clicked() &&
				pr.Mergeable == "MERGEABLE" && !mrg && !upd {
				st.prAction, st.prErr = "merge", ""
				num := pr.Number
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtMergePR(a.ctx, ws, "squash")
					return func() {
						st.prAction = ""
						if err != nil {
							st.prErr = w2MergeErrText(err)
							return
						}
						st.postMerge, st.postMergeNum, st.postMergeErr = true, num, ""
						a.artGLoadPR(s)
						a.artRefreshBadges()
					}
				})
			}
		}
	})
}

// artGRebaseStatus refetches whether a rebase is in progress.
func (a *App) artGRebaseStatus(s *artState) {
	st := &s.gitp
	if st.rebaseBusy {
		return
	}
	st.rebaseBusy = true
	a.artGGo(s, func(cl *api.Client, ws string) func() {
		rb, err := cl.ArtGitRebaseStatus(a.ctx, ws)
		return func() {
			st.rebaseBusy = false
			if err == nil {
				st.rebase = rb
				st.conflictsDone = false
			}
		}
	})
}

// ---- PostMergeDialog ----

func (a *App) artGPostMergeDialog(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	open := st.postMerge
	if !st.postMergePres.shown(open) {
		return
	}
	busy := st.postMergeBusy != ""
	closeDlg := func() {
		if !busy {
			st.postMerge = false
		}
	}
	bg, border, fg, tfg, dfg := dataSDlgColors(p)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("art-git-postmerge")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := st.postMergePres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			closeDlg()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			if back.Clicked() && open {
				closeDlg()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				panel := ui.Column(c).Width(450).Radius(12.125).Border(1, border).Background(bg).Clip().TextColor(fg).TransformOrigin(0.5, 0.5)
				if p.Dark {
					panel.Shadow(n1DlgShadow(p.Dark))
				} else {
					panel.Shadow(n1DlgShadow(p.Dark))
				}
				st.postMergePres.dialogPanel(panel, open)
				panel.Children(func() {
					ui.Column(c).Padding(16.25, 16.25, 9.75, 16.25).Gap(4.875).Children(func() {
						ui.Text(c, i18n.T("artifactsUi.prMerged", "PR #{{number}} Merged", "number", st.postMergeNum)).
							FontSize(14.625).FontWeight(500).LineHeight(1.4).LetterSpacing(-0.025 * 14.625).TextColor(tfg)
						ui.Text(c, i18n.T("artifactsUi.prMergedDesc", "Your pull request has been successfully merged. What would you like to do with this worktree?")).
							FontSize(textSm).LineHeight(lhSm).TextColor(dfg).Wrap()
					})
					ui.Column(c).Padding(13, 19.5).Gap(6.5).Children(func() {
						x := a.artConvOf(s) // art_conv.go: a herdr chat's dock deletes nothing
						opt := func(action string, icon *ui.SVG, title string, desc func()) {
							on := st.postMergeBusy == action
							ok, why := x.supports(artPostMergeAct(action))
							b := ui.ButtonBase(c.Key("pm-"+action)).Justify(ui.Start).FillWidth().Padding(9.75, 13).Gap(9.75).AlignItems(ui.Center).
								Radius(radiusXl).Label(title).Disabled(busy)
							artGOutlineBg(p, b, b.Hovered() && !busy && ok)
							if !ok {
								a.artUnsupported(b, why)
							}
							// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
							b.Transition(colorFade(hoverDuration))
							b.Children(func() {
								artGIcon(c, icon, 16.25, p.Foreground, on)
								ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
									ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
									desc()
								})
							})
							if ok && b.Clicked() && !busy {
								st.postMergeBusy, st.postMergeErr = action, ""
								a.artGGo(s, func(cl *api.Client, ws string) func() {
									err := x.cleanupWorktree(cl, ws, action)
									return func() {
										st.postMergeBusy = ""
										if err != nil {
											st.postMergeErr = errText(err, i18n.T("artifactsUi.failedProcess", "Failed to process"))
											return
										}
										st.postMerge = false
										if action != "keep" {
											a.artGChanged(s)
										}
									}
								})
							}
						}
						small := func(t string) { ui.Text(c, t).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap() }
						opt("keep", artGIFolderOpen, i18n.T("artifactsUi.keepWorktree", "Keep worktree"), func() {
							small(i18n.T("artifactsUi.continueWorktree", "Continue working in this worktree"))
						})
						opt("delete", artGITrash2, i18n.T("artifactsUi.deleteWorktree", "Delete worktree"), func() {
							ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
								small(i18n.T("artifactsUi.removeWorktreeAndBranch", "Remove the worktree and branch"))
								ui.Text(c, st.wtBranch).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
									Background(p.Muted).Padding(0, 3.25).Radius(radiusXs)
							})
						})
						opt("archive", artGIArchive, i18n.T("artifactsUi.deleteArchiveThread", "Delete and archive thread"), func() {
							small(i18n.T("artifactsUi.removeWorktreeArchiveDesc", "Remove worktree and archive associated conversations"))
						})
						if st.postMergeErr != "" {
							ui.Text(c, st.postMergeErr).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Margin(6.5, 0, 0, 0).Wrap()
						}
					})
					ui.Row(c).Padding(9.75, 16.25, 16.25, 16.25).Gap(6.5).Justify(ui.End).Children(func() {
						if artGBtn(c.Key("later"), p, artGGhost, 29.25, 13, false, nil, false, i18n.T("artifactsUi.decideLater", "Decide later"), busy).Clicked() {
							closeDlg()
						}
					})
				})
			})
		})
	})
}

// ---- ConflictResolutionPanel ----

func (a *App) artGConflicts(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	if st.resolutions == nil {
		st.resolutions, st.resolving, st.conflictOpen = map[string]*api.ArtConflictResolution{}, map[string]bool{}, map[string]bool{}
	}
	if !st.conflictsDone && !st.conflictsBusy {
		st.conflictsBusy = true
		a.artGGo(s, func(cl *api.Client, ws string) func() {
			files, err := cl.ArtGitConflicts(a.ctx, ws)
			return func() {
				st.conflictsBusy, st.conflictsDone = false, true
				if err == nil {
					st.conflicts = files
				}
			}
		})
	}
	done := func() {
		st.rebase = nil
		st.conflicts, st.conflictsDone = nil, false
		st.resolutions = map[string]*api.ArtConflictResolution{}
		a.artGRebaseStatus(s)
		a.artGChanged(s)
	}
	if !st.conflictsDone {
		artGFill(c, i18n.T("artifactsUi.loadingConflicts", "Loading conflicts..."), p)
		return
	}
	if len(st.conflicts) == 0 {
		ui.Column(c).Grow(1).FillWidth().Padding(13).Gap(9.75).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, artGICheck).Size(26, 26).TextColor(artGGreen500)
			ui.Text(c, i18n.T("artifactsUi.noConflicts", "No conflicts to resolve")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			if artGBtn(c.Key("cont"), p, artGPrimary, 29.25, 13, false, nil, false, i18n.T("common.continue", "Continue"), false).Clicked() {
				done()
			}
		})
		return
	}
	allResolved := true
	resolvingOne := false
	for _, f := range st.conflicts {
		if st.resolutions[f.Path] == nil {
			allResolved = false
		}
		if st.resolving[f.Path] {
			resolvingOne = true
		}
	}
	// Header
	ui.Column(c.Key("art-git-cf-hdr")).FillWidth().Padding(6.5, 9.75).Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, artGITriangleAlert).Size(13, 13).TextColor(artGYellow500)
				ui.Text(c, i18n.T("artifactsUi.conflictsCount", "{{n}} conflict(s)", "n", len(st.conflicts))).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
			})
			icon := artGIWandSparkles
			if st.resolvingAll {
				icon = artGILoader2
			}
			if artGBtn(c.Key("all"), p, artGPrimary, 22.75, 8.45, false, icon, st.resolvingAll,
				i18n.T("artifactsUi.resolveAllWithAI", "Resolve All with AI"), st.resolvingAll || resolvingOne || allResolved).Clicked() &&
				!(st.resolvingAll || resolvingOne || allResolved) {
				st.resolvingAll, st.conflictErr = true, ""
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					res, _, err := cl.ArtGitResolveAllConflictsAI(a.ctx, ws, nil)
					return func() {
						st.resolvingAll = false
						if err != nil {
							st.conflictErr = errText(err, "Failed to resolve conflicts")
							return
						}
						for i := range res {
							r := res[i]
							st.resolutions[r.FilePath] = &r
						}
					}
				})
			}
		})
		if st.resolvingAll {
			ui.Column(c).FillWidth().Margin(6.5, 0, 0, 0).Gap(3.25).Children(func() {
				ui.Box(c).FillWidth().Height(3.25).Radius(9999).Background(p.Primary.Alpha(0.2))
				ui.Text(c, i18n.T("artifactsUi.resolvingProgress", "Resolving {{current}} of {{total}}...", "current", 0, "total", len(st.conflicts))).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
	})
	// List
	ui.Scroll(c.Key("art-git-cf-list")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(9.75).Gap(6.5).Children(func() {
			for _, f := range st.conflicts {
				a.artGConflictItem(c.Key("cf-"+f.Path), p, s, f)
			}
		})
	})
	if st.conflictErr != "" {
		ui.Text(c, st.conflictErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Wrap().FillWidth().Padding(6.5, 9.75).
			Background(p.Destructive.Alpha(0.1)).BorderWidth(1, 0, 0, 0).BorderColor(p.Destructive.Alpha(0.2)).Shrink(0)
	}
	// Footer
	ui.Row(c.Key("art-git-cf-ftr")).FillWidth().Padding(6.5, 9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.SpaceBetween).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		busy := st.continuing || st.aborting
		ab := artGIX
		if st.aborting {
			ab = artGILoader2
		}
		if artGBtn(c.Key("abort"), p, artGOutline, 26, 8.45, false, ab, st.aborting, i18n.T("artifactsUi.abortRebase", "Abort Rebase"), busy).Clicked() && !busy {
			st.aborting, st.conflictErr = true, ""
			a.artGGo(s, func(cl *api.Client, ws string) func() {
				err := cl.ArtGitRebaseAbort(a.ctx, ws)
				return func() {
					st.aborting = false
					if err != nil {
						st.conflictErr = errText(err, "Failed to abort rebase")
						return
					}
					done()
				}
			})
		}
		cn := artGICheck
		if st.continuing {
			cn = artGILoader2
		}
		if artGBtn(c.Key("continue"), p, artGPrimary, 26, 8.45, false, cn, st.continuing, i18n.T("artifactsUi.continueRebase", "Continue Rebase"),
			!allResolved || busy).Clicked() && allResolved && !busy {
			st.continuing, st.conflictErr = true, ""
			a.artGGo(s, func(cl *api.Client, ws string) func() {
				res, err := cl.ArtGitRebaseContinue(a.ctx, ws)
				return func() {
					st.continuing = false
					if err != nil {
						st.conflictErr = errText(err, "Failed to continue rebase")
						return
					}
					if res != nil && res.HasConflicts {
						st.conflictsDone = false
						st.resolutions = map[string]*api.ArtConflictResolution{}
						return
					}
					done()
				}
			})
		}
	})
}

// artGConflictItem is ConflictFileItem: a collapsible row with its AI
// wand, then the resolution's confidence and explanation.
func (a *App) artGConflictItem(c *ui.Context, p *theme.Palette, s *artState, f api.ArtConflictedFile) {
	st := &s.gitp
	res := st.resolutions[f.Path]
	open := st.conflictOpen[f.Path]
	box := ui.Column(c).FillWidth().Radius(radiusMd).Clip()
	if res != nil {
		box.Border(1, artGGreen500.Alpha(0.3)).Background(artGGreen500.Alpha(0.05))
	} else {
		box.Border(1, p.Border).Background(p.Muted.Alpha(0.3))
	}
	box.Children(func() {
		b := ui.ButtonBase(c.Key("trig")).Justify(ui.Start).FillWidth().Padding(6.5, 9.75).Gap(6.5).AlignItems(ui.Center).Label(f.Path)
		if b.Hovered() {
			b.Background(rowHover(p))
		}
		skip := false
		b.Children(func() {
			chev := artGIChevronRight
			if open {
				chev = artGIChevronDown
			}
			ui.Icon(c, chev).Size(11.375, 11.375).TextColor(p.Foreground).Shrink(0)
			ui.Text(c, f.Path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Grow(1).Shrink(1).MinWidth(0)
			if res != nil {
				col := artGRed500
				switch res.Confidence {
				case "high":
					col = artGGreen500
				case "medium":
					col = artGYellow500
				}
				ui.Row(c).Gap(3.25).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, artGICheck).Size(11.375, 11.375).TextColor(col)
					ui.Text(c, res.Confidence).FontSize(textXs).LineHeight(lhXs).TextColor(col)
				})
				return
			}
			on := st.resolving[f.Path]
			wb := ui.ButtonBase(c.Key("wand")).Height(19.5).Padding(0, 6.5).Radius(radiusXl).AlignItems(ui.Center).
				Label(i18n.T("artifactsUi.clickWandToResolve", "Click the wand icon to resolve this conflict with AI")).Disabled(on).Shrink(0)
			if wb.Hovered() && !on {
				wb.Background(rowHover(p))
				skip = true
			}
			wb.Children(func() { artGIcon(c, artGIWandSparkles, 9.75, p.Foreground, on) })
			if wb.Clicked() && !on {
				skip = true
				path := f.Path
				st.resolving[path], st.conflictErr = true, ""
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					r, err := cl.ArtGitResolveConflictAI(a.ctx, ws, path, nil)
					return func() {
						delete(st.resolving, path)
						if err != nil {
							st.conflictErr = "Failed to resolve " + path + ": " + errText(err, "Unknown error")
							return
						}
						st.resolutions[path] = r
					}
				})
			}
		})
		if b.Clicked() && !skip {
			st.conflictOpen[f.Path] = !open
		}
		if open {
			ui.Column(c).FillWidth().Padding(0, 9.75, 9.75, 9.75).Gap(6.5).Children(func() {
				if res != nil {
					ui.Column(c).Children(func() {
						ui.Text(c, i18n.T("artifactsUi.resolutionLabel", "Resolution:")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 3.25, 0)
						ui.Text(c, res.Explanation).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Wrap()
					})
				} else {
					ui.Text(c, i18n.T("artifactsUi.clickWandToResolve", "Click the wand icon to resolve this conflict with AI")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
				}
			})
		}
	})
}
