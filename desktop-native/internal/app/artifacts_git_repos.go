package app

// A workspace folder that holds several repositories: the Commit tab works
// in one of them, chosen in a row at its top (#228).

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artGReposEvery is how often a folder without a repository is looked
// through again while the tab shows.
const artGReposEvery = 30 * time.Second

// artGReposKey keeps the repository picked in each workspace.
const artGReposKey = "alma:workspace-git-repos"

// gitRepo is the repository the workspace's git is about, "" for its folder.
func (s *artState) gitRepo(ws string) string {
	if r, ok := s.gitRepos[ws]; ok {
		return r
	}
	var kept map[string]string
	artPrefGet(artGReposKey, &kept)
	s.setGitRepo(ws, kept[ws])
	return kept[ws]
}

func (s *artState) setGitRepo(ws, repo string) {
	if s.gitRepos == nil {
		s.gitRepos = map[string]string{}
	}
	s.gitRepos[ws] = repo
}

// artGLoadRepos asks which repositories the workspace has.
func (a *App) artGLoadRepos(s *artState) {
	st := &s.gitp
	if st.reposBusy {
		return
	}
	st.reposBusy = true
	st.reposAt = time.Now()
	a.artGGo(s, func(c *api.Client, ws string) func() {
		repos, err := c.ArtGitRepos(a.ctx, ws)
		return func() {
			st.reposBusy, st.reposKnown = false, true
			if err != nil {
				return
			}
			st.repos = repos
			if repo := artGDefaultRepo(repos, st.repo); repo != st.repo {
				a.artGShowRepo(s, repo)
			}
		}
	})
}

// artGDefaultRepo is cur while it is there, else the workspace folder, the
// first repository with changes, or the first.
func artGDefaultRepo(repos []api.ArtGitRepo, cur string) string {
	at := func(p string) bool {
		return slices.ContainsFunc(repos, func(r api.ArtGitRepo) bool { return r.Path == p })
	}
	if at(cur) {
		return cur
	}
	if len(repos) == 0 || at("") {
		return ""
	}
	if i := slices.IndexFunc(repos, func(r api.ArtGitRepo) bool { return r.Changes > 0 }); i >= 0 {
		return repos[i].Path
	}
	return repos[0].Path
}

// artGShowRepo turns the tab to repo, afresh as for another workspace.
func (a *App) artGShowRepo(s *artState, repo string) {
	st := &s.gitp
	repos, at, open, pres := st.repos, st.reposAt, st.repoOpen, st.repoPres
	s.setGitRepo(s.wsID, repo)
	s.git = nil
	*st = artGitState{ws: s.wsID, repo: repo, histLimit: 10, repos: repos, reposKnown: true, reposAt: at, repoOpen: open, repoPres: pres}
	st.loadWorkspace(a, s)
	a.artRefreshBadges()
}

// artGPickRepo is a click on one: remembered for the workspace.
func (a *App) artGPickRepo(s *artState, repo string) {
	s.gitp.repoOpen = false
	if repo == s.gitp.repo {
		return
	}
	kept := map[string]string{}
	artPrefGet(artGReposKey, &kept)
	kept[s.wsID] = repo
	artPrefSet(artGReposKey, kept)
	a.artGShowRepo(s, repo)
}

// artGRepoName is what a repository is called in the row and the list.
func (s *artState) artGRepoName(repo string) string {
	if repo == "" {
		return filepath.Base(s.wsPath)
	}
	return repo
}

// artGRepoRow is the row that names the repository and picks another. A
// folder that is one, with none below, has no such row.
func (a *App) artGRepoRow(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	if len(st.repos) == 0 || len(st.repos) == 1 && st.repos[0].Path == "" {
		return
	}
	many := len(st.repos) > 1
	ui.Row(c.Key("art-git-reporow")).FillWidth().Shrink(0).Padding(6.5, 9.75).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		name := s.artGRepoName(st.repo)
		b := ui.ButtonBase(c.Key("art-git-repo")).Height(22.75).Padding(0, 8.125).Gap(4.875).Radius(radiusXl).
			AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(name).Disabled(!many)
		if many && (b.Hovered() || st.repoOpen) {
			b.Background(rowHover(p))
		}
		b.Transition(colorFade(hoverDuration))
		b.Children(func() {
			ui.Icon(c, sbIFolder).Size(11.375, 11.375).TextColor(p.Foreground).Shrink(0)
			ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Shrink(1).MinWidth(0).MaxLines(1)
			if many {
				ui.Icon(c, artGIChevronDown).Size(9.75, 9.75).TextColor(p.Foreground).Shrink(0)
			}
		})
		if many && b.Clicked() {
			if st.repoOpen = !st.repoOpen; st.repoOpen {
				a.artGLoadRepos(s)
			}
		}
		a.artGRepoList(c, p, s, b)
	})
}

// artGRepoList is the row's popover.
func (a *App) artGRepoList(c *ui.Context, p *theme.Palette, s *artState, b ui.Element) {
	st := &s.gitp
	open := st.repoOpen
	shown := st.repoPres.shown(open)
	if !shown {
		return
	}
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(4, 0, 0, 0)
		st.repoPres.radix(panel, open, 0, -slide, 0, 0)
		popShadow(panel.Width(260).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).Clip(), p)
		panel.Children(func() {
			ui.Scroll(c.Key("art-git-repos")).FillWidth().MaxHeight(300).Children(func() {
				ui.Column(c).FillWidth().Padding(3.25).Gap(1.625).Children(func() {
					for _, r := range st.repos {
						a.artGRepoItem(c.Key("repo-"+r.Path), p, s, r)
					}
				})
			})
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.repoOpen = false
		}
	})
}

func (a *App) artGRepoItem(c *ui.Context, p *theme.Palette, s *artState, r api.ArtGitRepo) {
	cur, name := r.Path == s.gitp.repo, s.artGRepoName(r.Path)
	row := ui.ButtonBase(c).Justify(ui.Start).FillWidth().Padding(4.875, 6.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).Label(name)
	if cur || row.Hovered() {
		row.Background(p.Muted)
	}
	row.Children(func() {
		if cur {
			ui.Icon(c, artGICheck).Size(11.375, 11.375).TextColor(p.Primary).Shrink(0)
		} else {
			ui.Box(c).Size(11.375, 11.375).Shrink(0)
		}
		ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1)
		if r.Changes > 0 {
			ui.Text(c, itoa(r.Changes)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		}
	})
	if row.Clicked() {
		a.artGPickRepo(s, r.Path)
	}
}
