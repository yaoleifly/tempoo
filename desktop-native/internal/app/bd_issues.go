package app

// A board's GitHub or Gitea issues (docs/board.md, Issues; X: @JonahFu):
// the server syncs them through the user's own gh / gt / tea, so this side
// only turns the sync on under Advanced (when the board's folder has a
// recognised remote), shows a card's #123, opens an issue from a card, and
// asks for a sync when the board is shown or its sync button is pressed.

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bdIssueRepo is a GitHub or Gitea repo: github.com/acme/app.
type bdIssueRepo struct {
	Provider string `json:"provider"` // "github" | "gitea"
	Host     string `json:"host"`
	Repo     string `json:"repo"`
}

// bdIssues is a board's issue sync.
type bdIssues struct {
	bdIssueRepo
	Label string `json:"label,omitempty"` // only issues with it come in
	Close *bool  `json:"close,omitempty"` // false: Done leaves the issue open
	Skip  []int  `json:"skip,omitempty"`  // issues whose cards were deleted
}

// bdIssue is the issue a card stands for.
type bdIssue struct {
	bdIssueRepo
	Number int    `json:"number"`
	URL    string `json:"url"`
	Sig    string `json:"sig"`
	Closed bool   `json:"closed,omitempty"`
}

var bdISync = lucide(`<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/>`)

// bdIssuesForm fills the form's issue fields from a board's sync.
func bdIssuesForm(f *bdForm, is *bdIssues) {
	f.issues, f.issueLabel, f.closeIssues = is != nil, "", true
	if is != nil {
		f.issueLabel = is.Label
		f.closeIssues = is.Close == nil || *is.Close
	}
}

// bdIssuesBody is the `issues` Board settings sends: false to turn it off,
// { label, close } to turn it on or change it, nothing (ok false) when it
// is as it was — a PATCH carrying issues starts a sync.
func bdIssuesBody(f *bdForm, was *bdIssues) (any, bool) {
	if !f.issues {
		return false, was != nil
	}
	label := strings.TrimSpace(f.issueLabel)
	if was != nil {
		wasClose := was.Close == nil || *was.Close
		if label == was.Label && f.closeIssues == wasClose {
			return nil, false
		}
	}
	return map[string]any{"label": label, "close": f.closeIssues}, true
}

// bdIssuesFields is Sync issues under the board's Advanced, with its label
// and whether Done closes the issue while it is on.
func bdIssuesFields(c *ui.Context, p *theme.Palette, f *bdForm, save func()) {
	ui.Row(c.Key("bd-issues")).FillWidth().Gap(9.75).AlignItems(ui.Center).Children(func() {
		label := i18n.T("board.syncIssues", "Sync issues")
		ui.Text(c, label).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
		if cmpSwitch(c, p, label, f.issues, false) {
			f.issues = !f.issues
		}
	})
	if !f.issues {
		return
	}
	ui.Column(c.Key("bd-issue-label")).Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.issueLabel", "Only with label"))
		if g3Input(c.Key("bd-issue-label-in"), p, &f.issueLabel, i18n.T("board.issueLabelPh", "Any label")).Submitted() {
			save()
		}
	})
	ui.Row(c.Key("bd-close-issues")).FillWidth().Gap(9.75).AlignItems(ui.Center).Children(func() {
		label := i18n.T("board.closeIssues", "Close issues when done")
		ui.Text(c, label).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
		if cmpSwitch(c, p, label, f.closeIssues, false) {
			f.closeIssues = !f.closeIssues
		}
	})
}

// bdIssueLink is a card's #123, opening the issue; closed ones are struck
// through.
func bdIssueLink(c *ui.Context, p *theme.Palette, key string, is *bdIssue, size float32) {
	if is == nil || is.Number <= 0 {
		return
	}
	text := fmt.Sprintf("#%d", is.Number)
	b := ui.ButtonBase(c.Key(key)).Shrink(0).Padding(0, 2).Radius(radiusSm).AlignItems(ui.Center).Label(text)
	if is.URL != "" {
		b.Tooltip(is.Repo + text)
	}
	fg := p.MutedForeground
	if b.Hovered() && is.URL != "" {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		t := ui.Text(c, text).FontSize(size).TextColor(fg).NoWrap()
		if is.Closed {
			t.Strikethrough()
		}
	})
	if b.Clicked() && is.URL != "" {
		go openExternal(is.URL)
	}
}

// bdIssuesError is the board's last failed sync, under its header: what
// went wrong and the command that fixes it.
func bdIssuesError(c *ui.Context, p *theme.Palette, bd *bdBoard) {
	if bd == nil {
		return
	}
	if bd.Issues != nil {
		bdSyncError(c, p, "bd-issues-err", bd.IssuesError)
	}
	if bd.ProjectSync != nil && bd.ProjectSyncError != bd.IssuesError {
		bdSyncError(c, p, "bd-project-err", bd.ProjectSyncError)
	}
}

// bdSyncIssues asks the server to sync the shown board's issues and its
// project now (bd_projects.go), the issues first so their cards are there
// for the project's items; the board it answers with (its issuesError,
// projectSyncError) replaces the one shown. said: the user pressed sync,
// so a failure is a toast too.
func (a *App) bdSyncIssues(st *bdState, said bool) {
	bd := st.board()
	if bd == nil || (bd.Issues == nil && bd.ProjectSync == nil) || st.syncing || a.bdBackend(st) == nil {
		return
	}
	id, issues, project := bd.ID, bd.Issues != nil, bd.ProjectSync != nil
	st.syncing = true
	go func() {
		var out struct {
			Board bdBoard `json:"board"`
		}
		var err error
		failed, fallback := "board.toast.syncFailed", "Couldn't sync issues: {{error}}"
		if issues {
			err = a.bdCall(st, http.MethodPost, bdPath(id, "issues", "sync"), nil, &out)
		}
		if err == nil && project {
			err = a.bdCall(st, http.MethodPost, bdPath(id, "project", "sync"), nil, &out)
			failed, fallback = "board.toast.projectSyncFailed", "Couldn't sync with the project: {{error}}"
		}
		a.update(func() {
			st.syncing = false
			if err != nil {
				if said {
					a.pushToast(toastError, i18n.T(failed, fallback, "error", err.Error()), "")
				}
				return
			}
			for i := range st.boards {
				if st.boards[i].ID == id && out.Board.ID == id {
					st.boards[i] = out.Board
				}
			}
			if st.boardID == id {
				a.bdFetchBoardOf(st)
			}
		})
	}()
}

// bdGather asks the server to put every agent chat no card holds on the
// shown board and send a chat to fill their cards in (docs/board.md, From
// the agents); the board is fetched again, and what went wrong is a toast.
func (a *App) bdGather(st *bdState) {
	bd := st.board()
	if bd == nil || st.gathering || a.bdBackend(st) == nil {
		return
	}
	id := bd.ID
	st.gathering = true
	go func() {
		var out struct {
			Error string `json:"error"`
		}
		err := a.bdCall(st, http.MethodPost, bdPath(id, "gather"), map[string]any{}, &out)
		a.update(func() {
			st.gathering = false
			msg := out.Error
			if err != nil {
				msg = err.Error()
			}
			if msg != "" {
				a.pushToast(toastError, i18n.T("board.toast.gatherFailed", "Couldn't sync from agents: {{error}}", "error", msg), "")
			}
			if st.boardID == id {
				a.bdFetchBoardOf(st)
			}
		})
	}()
}

// bdCanCreateIssue: a card with no issue, on a board whose folder has a
// repo to open it in.
func (a *App) bdCanCreateIssue(st *bdState, cd *bdCard) bool {
	if cd == nil || cd.ID == "" || cd.Issue != nil {
		return false
	}
	for i := range st.boards {
		if st.boards[i].ID == cd.BoardID {
			return st.boards[i].IssueRemote != nil || st.boards[i].Issues != nil
		}
	}
	return false
}

// bdCreateIssue opens an issue from the card's title and body and links
// the two.
func (a *App) bdCreateIssue(st *bdState, id string) {
	st.acting = "issue"
	a.bdPostSavedCard(st, id, "issue", func(_ *bdCard, _ string, err error) {
		st.acting = ""
		if err != nil {
			a.pushToast(toastError, i18n.T("board.toast.issueFailed", "Couldn't create the issue: {{error}}", "error", err.Error()), "")
		}
	})
}

func (a *App) bdPostSavedCard(st *bdState, id, action string, done func(cd *bdCard, startErr string, err error)) {
	post := func() { a.bdMutateOf(st, http.MethodPost, bdPath("cards", id, action), nil, done) }
	var edits map[string]any
	if cd := st.card(id); cd != nil && st.detail == id {
		edits = st.cardEdits(cd)
	}
	if len(edits) == 0 {
		post()
		return
	}
	a.bdMutateOf(st, http.MethodPatch, bdPath("cards", id), edits, func(cd *bdCard, startErr string, err error) {
		if err != nil {
			done(cd, startErr, err)
			return
		}
		post()
	})
}
