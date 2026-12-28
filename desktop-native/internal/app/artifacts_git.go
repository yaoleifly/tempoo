package app

// The Commit tab: GitPanel and its sections (git/GitPanel.tsx). The
// sections live in artifacts_git_*.go; this file holds the tab's state,
// its 5s refresh and the dispatch between GitPanel's views.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artGitPoll is GitPanel's and GitHistorySection's refreshInterval.
const artGitPoll = 5 * time.Second

// artGitState is the tab's own state.
type artGitState struct {
	ws   string // the workspace this state is for
	repo string // the repository inside it, "" for the folder itself (artifacts_git_repos.go)

	repos      []api.ArtGitRepo
	reposBusy  bool
	reposKnown bool      // the first answer is in, whatever it was
	reposAt    time.Time // when they were last asked for
	repoOpen   bool
	repoPres   presence

	// status (useSWR git-status)
	status     *api.ArtGitStatus
	statusErr  bool
	statusBusy bool
	statusAt   time.Time // next refresh
	lastBranch string

	// workspace / GitHub / rebase (worktree only)
	worktree   bool
	wtBranch   string
	gh         *api.ArtGitHubStatus
	rebase     *api.ArtRebaseStatus
	rebaseBusy bool

	// GitBranchSection
	branchOpen    bool
	branchPres    presence
	branches      []api.ArtGitBranch
	branchesBusy  bool
	newBranch     string
	creating      bool
	checkingOut   string
	fetchBusy     bool
	pullBusy      bool
	pushBusy      bool
	branchFocused bool

	// GitCommitSection
	msg        string
	committing bool
	generating bool
	commitErr  string
	unpushed   *artGUnpushed
	focusMsg   bool

	// GitChangesSection
	stagedClosed   bool
	changesClosed  bool
	conflictClosed bool
	fileBusy       map[string]bool
	discarding     map[string]bool
	sectionBusy    map[string]bool

	// GitStashSection
	stashOpen    bool
	stashes      []api.ArtGitStash
	stashLoaded  bool
	stashBusy    bool
	stashPop     bool
	stashPres    presence
	stashMsg     string
	stashing     bool
	stashOpBusy  map[int]bool
	stashFocused bool

	// GitHistorySection
	histClosed bool
	commits    []api.ArtGitCommit
	histLoaded bool
	histBusy   bool
	histLimit  int
	histAt     time.Time

	// GitCommitDetail
	selCommit  string
	detail     *api.ArtGitCommitDetail
	detailErr  bool
	detailBusy bool
	detailFor  string
	detailSc   ui.ScrollState
	detailY    float32 // where detailSc's content starts in the window, last frame
	detailXs   map[string]*ui.ScrollState // how far each file is scrolled sideways
	fileSc     ui.ScrollState
	detailJump string  // the file block to scroll to
	// detailFiles is detail's diff parsed, once per detail (detailOf).
	detailFiles []artGDiffFile
	detailOf    *api.ArtGitCommitDetail
	detailLoad  map[string]bool // large files whose diff was asked for
	fileOf      string          // fileParsed's source: the diff text
	fileParsed  artGDiffFile
	fileLoad    bool // a large file diff was asked for
	detailVW   float32 // a file box's width, last frame
	fileVW     float32 // the file diff's viewport width, last frame

	// GitFileDiff
	selFile     *api.ArtGitChange
	fileDiff    string
	fileDiffErr bool
	fileBusy2   bool
	fileFor     string

	// GitPRSection
	pr       *api.ArtPRInfo
	prLoaded bool
	prBusy   bool
	prAt     time.Time
	prAction string // "merge", "update", "fix", "send"
	prErr    string
	prSent   bool // a chat send is in flight: busy until generation ends
	prSawGen bool // the sent turn has started generating
	prRetry  int  // Create PR's follow-up PR fetches left

	// ConflictResolutionPanel
	conflicts     []api.ArtConflictedFile
	conflictsDone bool
	conflictsBusy bool
	resolutions   map[string]*api.ArtConflictResolution
	resolving     map[string]bool
	resolvingAll  bool
	resolveCur    int
	conflictErr   string
	conflictOpen  map[string]bool
	continuing    bool
	aborting      bool

	// PostMergeDialog
	postMerge     bool
	postMergeNum  int
	postMergePres presence
	postMergeBusy string
	postMergeErr  string

	sc ui.ScrollState
	// contentY is where sc's content starts in the window, from the last
	// frame; rowsSeen asks for a frame when an empty box is painted, and
	// rowsBuilt counts the files' rows built (artGRows).
	contentY  float32
	rowsSeen  func(*ui.Painter, ui.Rect)
	rowsBuilt int
}

func (st *artGitState) bind(a *App, s *artState) {
	*st = artGitState{ws: s.wsID, repo: s.gitRepo(s.wsID), status: s.git, histLimit: 10}
	if s.git != nil {
		st.lastBranch = artGStr(s.git.Branch)
	}
	st.loadWorkspace(a, s)
	a.artGLoadRepos(s)
}

func (st *artGitState) leave(a *App, s *artState) {
	*st = artGitState{}
}

// fileChanged refreshes the status sooner: a file write changes it.
func (st *artGitState) fileChanged(a *App, s *artState, path, event string) {
	if st.ws == "" {
		return
	}
	if d := time.Until(st.statusAt); d > 500*time.Millisecond {
		st.statusAt = time.Now().Add(500 * time.Millisecond)
	}
}

func artGStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// artGGo runs work off the UI thread for the workspace the tab is on, and
// the repository chosen in it, and applies what it returns there, unless the
// dock left that one.
func (a *App) artGGo(s *artState, work func(c *api.Client, ws string) func()) {
	c := s.cl(a)
	ws, repo := s.wsID, s.gitp.repo
	if c == nil || ws == "" {
		return
	}
	go func() {
		apply := artGWork(work, c.InRepo(repo), ws)
		a.update(func() {
			if s.wsID != ws || s.gitp.ws != ws || s.gitp.repo != repo || apply == nil {
				return
			}
			apply()
		})
	}()
}

// loadWorkspace reads isWorktree / worktreeBranch, then gh's status and
// the rebase state for a worktree.
func (st *artGitState) loadWorkspace(a *App, s *artState) {
	if st.repo != "" {
		return // a worktree is a repository's own workspace
	}
	a.artGGo(s, func(c *api.Client, ws string) func() {
		info, err := c.ArtWorktree(a.ctx, ws)
		if err != nil || info == nil || !info.IsWorktree {
			return nil
		}
		gh, _ := c.ArtGitHubStatus(a.ctx)
		rb, _ := c.ArtGitRebaseStatus(a.ctx, ws)
		return func() {
			st.worktree = true
			st.wtBranch = artGStr(info.WorktreeBranch)
			st.gh = gh
			st.rebase = rb
		}
	})
}

// refresh refetches the status (with a fetch, for a worktree's Refresh)
// and the history, and hands the badge the new status.
func (a *App) artGRefresh(s *artState, fetch bool) {
	st := &s.gitp
	if s.cl(a) == nil {
		st.statusErr = st.status == nil
		return
	}
	if st.statusBusy {
		st.statusAt = time.Time{}
		return
	}
	st.statusBusy = true
	st.statusAt = time.Now().Add(artGitPoll)
	worktree := st.worktree
	unpushed := st.unpushed
	a.artGGo(s, func(c *api.Client, ws string) func() {
		g, err := c.ArtGitStatus(a.ctx, ws, fetch)
		var rb *api.ArtRebaseStatus
		if worktree {
			rb, _ = c.ArtGitRebaseStatus(a.ctx, ws)
		}
		return func() {
			st.statusBusy = false
			if err != nil {
				if st.status == nil {
					st.statusErr = true
				}
				return
			}
			if rb != nil {
				st.rebase = rb
			}
			// Both servers answer a git status that failed or timed out with
			// no branch. What the last one said still holds.
			if g.IsGitRepo && g.Branch == nil && st.status != nil {
				return
			}
			st.statusErr = false
			st.status = g
			s.git = g
			if b := artGStr(g.Branch); b != "" && b != st.lastBranch {
				if st.lastBranch != "" {
					st.histAt = time.Time{}
				}
				st.unpushed = nil
				st.lastBranch = b
			}
			// Pushed from somewhere else. A status asked for before the
			// commit doesn't know of it yet.
			if st.unpushed == unpushed && artGStr(g.Upstream) != "" && g.Ahead == 0 {
				st.unpushed = nil
			}
		}
	})
}

// artGChanged is handleRefresh after a change: status and history now.
func (a *App) artGChanged(s *artState) {
	s.gitp.statusAt = time.Time{}
	s.gitp.histAt = time.Time{}
	s.gitp.branches = nil
	if s.gitp.stashOpen {
		a.artGLoadStashes(s)
	}
	a.artRefreshBadges()
}

// artGLoadHistory is the git-log SWR.
func (a *App) artGLoadHistory(s *artState) {
	st := &s.gitp
	if st.histBusy {
		return
	}
	st.histBusy = true
	st.histAt = time.Now().Add(artGitPoll)
	limit := st.histLimit
	a.artGGo(s, func(c *api.Client, ws string) func() {
		commits, err := c.ArtGitLog(a.ctx, ws, limit, 0)
		return func() {
			st.histBusy = false
			st.histLoaded = true
			if err == nil {
				st.commits = commits
			}
		}
	})
}

// artGPoll keeps the status and history fresh while the tab shows.
func (a *App) artGPoll(c *ui.Context, s *artState) {
	st := &s.gitp
	now := time.Now()
	if !st.statusBusy && !now.Before(st.statusAt) {
		a.artGRefresh(s, false)
	}
	if st.status != nil && st.status.IsGitRepo && !st.histBusy && !now.Before(st.histAt) {
		a.artGLoadHistory(s)
	}
	// A repository may be cloned into a folder that isn't one.
	if st.status != nil && !st.status.IsGitRepo && now.Sub(st.reposAt) > artGReposEvery {
		a.artGLoadRepos(s)
	}
	next := st.statusAt
	if st.histAt.Before(next) && !st.histAt.IsZero() {
		next = st.histAt
	}
	if d := next.Sub(now); d > 0 {
		c.After(d)
	}
}

func (a *App) artCommitTab(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	if st.ws != s.wsID {
		st.bind(a, s)
	}
	if s.branchReq && s.wsID != "" { // ⌘⇧G (ux17_dock.go)
		s.branchReq = false
		st.selFile, st.selCommit = nil, ""
		st.branchOpen, st.branches, st.newBranch = true, nil, ""
	}
	if s.wsID == "" {
		ui.Column(c).Grow(1).FillWidth().Padding(13).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, i18n.T("artifactsUi.noWorkspaceSelected", "No workspace selected")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		})
		return
	}
	a.artGPoll(c, s)
	if st.selFile == nil && st.selCommit == "" {
		a.artGRepoRow(c, p, s)
	}
	switch {
	case st.status == nil && !st.statusErr,
		st.status != nil && !st.status.IsGitRepo && !st.reposKnown:
		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			artGIcon(c, artGILoader2, 13, p.MutedForeground, true).Margin(0, 6.5, 0, 0)
			ui.Text(c, i18n.T("artifactsUi.loadingGitStatus", "Loading git status...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		})
	case st.status == nil:
		ui.Column(c).Grow(1).FillWidth().Padding(13).Gap(6.5).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, i18n.T("artifactsUi.failedLoadGitStatus", "Failed to load git status")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			if artGBtn(c.Key("retry"), p, artGOutline, 26, 8.45, false, artGIRefreshCw, false, i18n.T("artifactsUi.retry", "Retry"), false).Clicked() {
				st.statusErr = false
				a.artGRefresh(s, st.worktree)
			}
		})
	case !st.status.IsGitRepo:
		ui.Column(c).Grow(1).FillWidth().Padding(13).Gap(9.75).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, artGIGitBranch).Size(26, 26).TextColor(p.MutedForeground).Opacity(0.5)
			ui.Text(c, i18n.T("artifactsUi.notGitRepo", "Not a git repository")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			if artGBtn(c.Key("init"), p, artGOutline, 26, 8.45, false, nil, false, i18n.T("artifactsUi.initializeRepository", "Initialize Repository"), false).Clicked() {
				a.artGGo(s, func(cl *api.Client, ws string) func() {
					err := cl.ArtGitInit(a.ctx, ws)
					return func() {
						if err != nil {
							a.showError(err.Error())
						}
						a.artGChanged(s)
					}
				})
			}
		})
	case st.selFile != nil:
		a.artGFileDiff(c, p, s)
	case st.selCommit != "":
		a.artGCommitDetail(c, p, s)
	case st.rebase != nil && st.rebase.InProgress:
		a.artGConflicts(c, p, s)
	default:
		a.artGMain(c, p, s)
	}
	a.artGPostMergeDialog(c, p, s)
}

// artGMain is GitPanel's main view: the branch row, the GitHub warning
// and the scrolling sections.
func (a *App) artGMain(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	a.artGBranchRow(c, p, s)
	if st.worktree && st.gh != nil {
		a.artGGitHubWarning(c, p, st.gh)
	}
	canPR := st.worktree && st.gh != nil && st.gh.IsAuthenticated
	ui.Scroll(c.Key("art-git-scroll")).TrackScroll(&st.sc).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
		in := ui.Column(c).FillWidth().Padding(9.75).Gap(13).MinWidth(0)
		st.contentY = in.LayoutBounds().Y
		in.Children(func() {
			if st.unpushed != nil {
				a.artGPushNotice(c, p, s)
			}
			if canPR && st.wtBranch != "" {
				a.artGPRSection(c, p, s)
			}
			if !canPR {
				a.artGCommitBox(c, p, s)
			}
			a.artGChanges(c, p, s)
			a.artGStash(c, p, s)
			a.artGHistory(c, p, s)
		})
	})
}
