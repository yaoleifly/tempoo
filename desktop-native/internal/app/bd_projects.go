package app

// A board synced with a GitHub Project or a Gitea project board
// (docs/board.md, Projects; X: @JonahFu): the server moves cards and items
// through the user's own gh / gt / tea, so this side only picks the project
// under Advanced (when the board's folder has a recognised remote), adds a
// card to it, shows the last failed sync, and asks for a sync with the
// issues'.

import (
	"fmt"
	"net/http"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bdProjectLink is the project a board syncs with.
type bdProjectLink struct {
	Provider string            `json:"provider"` // "github" | "gitea"
	Host     string            `json:"host"`
	Owner    string            `json:"owner"`
	Number   int               `json:"number"`
	Repo     string            `json:"repo,omitempty"` // a Gitea repo's own board
	Title    string            `json:"title,omitempty"`
	Field    string            `json:"field,omitempty"` // the single-select field columns map to (CLI: --project-field)
	Map      map[string]string `json:"map,omitempty"`   // column → option (CLI: --project-map)
	Skip     []string          `json:"skip,omitempty"`  // items whose cards were deleted
}

// bdItem is a card's item in the board's project.
type bdItem struct {
	ID      string `json:"id"`
	Status  string `json:"status,omitempty"`
	MovedAt string `json:"movedAt,omitempty"`
	Sig     string `json:"sig,omitempty"`
}

// bdProject is one of GET /api/boards/:id/projects.
type bdProject struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo,omitempty"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url,omitempty"`
	Closed bool   `json:"closed,omitempty"`
}

// bdProjectOff is the picker's Off ("" is tcSelect's placeholder).
const bdProjectOff = "\x01off"

func bdProjectKey(owner, repo string, number int) string {
	return fmt.Sprintf("%s|%s|%d", owner, repo, number)
}

func (l *bdProjectLink) key() string {
	if l == nil {
		return ""
	}
	return bdProjectKey(l.Owner, l.Repo, l.Number)
}

func (p bdProject) key() string { return bdProjectKey(p.Owner, p.Repo, p.Number) }

// bdProjectForm fills the form's project from the board's link; the list
// comes when the field first shows.
func bdProjectForm(f *bdForm, l *bdProjectLink) {
	f.proj, f.projects, f.projLoading, f.projLoaded, f.projErr = l.key(), nil, false, false, ""
}

// bdProjectBody is the `projectSync` Board settings sends: false to unlink,
// { owner, number, repo, title } for the project picked, nothing (ok false)
// when it is as it was. A PATCH carrying it starts a sync.
func bdProjectBody(f *bdForm, was *bdProjectLink) (any, bool) {
	if f.proj == was.key() {
		return nil, false
	}
	if f.proj == "" {
		return false, was != nil
	}
	for _, pr := range f.projects {
		if pr.key() == f.proj {
			body := map[string]any{"owner": pr.Owner, "number": pr.Number, "title": pr.Title}
			if pr.Repo != "" {
				body["repo"] = pr.Repo
			}
			return body, true
		}
	}
	return nil, false
}

// bdProjectItems is the picker's list: Off, then the projects, the linked
// one kept when the list lacks it (closed, another owner's).
func bdProjectItems(f *bdForm, was *bdProjectLink) []tcSelItem {
	items := []tcSelItem{{value: bdProjectOff, label: i18n.T("board.projectOff", "Off")}}
	seen := false
	for _, pr := range f.projects {
		label := pr.Title
		if label == "" {
			label = fmt.Sprintf("%s #%d", pr.Owner, pr.Number)
		}
		seen = seen || pr.key() == was.key()
		items = append(items, tcSelItem{value: pr.key(), label: label})
	}
	if was != nil && !seen {
		label := was.Title
		if label == "" {
			label = fmt.Sprintf("%s #%d", was.Owner, was.Number)
		}
		items = append(items, tcSelItem{value: was.key(), label: label})
	}
	switch {
	case f.projLoading:
		items = append(items, tcSelItem{header: true, mt: 3.25, label: i18n.T("board.projectsLoading", "Loading…")})
	case f.projLoaded && f.projErr == "" && len(f.projects) == 0:
		items = append(items, tcSelItem{header: true, mt: 3.25, label: i18n.T("board.noProjects", "No projects")})
	}
	return items
}

// bdProjectField is Sync with Project under the board's Advanced: a picker
// of the projects its folder's owner (and the user) can see. A failed list
// shows its message, which names the command that fixes it.
func (a *App) bdProjectField(c *ui.Context, p *theme.Palette, st *bdState, bd *bdBoard, f *bdForm) {
	if !f.projLoaded && !f.projLoading {
		a.bdFetchProjects(st, bd.ID)
	}
	ui.Column(c.Key("bd-proj")).FillWidth().Gap(4.875).Children(func() {
		bdFieldLabel(c, p, i18n.T("board.syncProject", "Sync with Project"))
		cur := f.proj
		if cur == "" {
			cur = bdProjectOff
		}
		v, ok := tcSelect(c.Key("sel"), p, &f.projSel, cur, "", -1, bdProjectItems(f, bd.ProjectSync))
		if ok {
			f.projSel.open = false
			if v == bdProjectOff {
				v = ""
			}
			f.proj = v
		}
		if f.projErr != "" {
			g4Xs(c, f.projErr, p.Destructive)
		}
	})
}

// bdFetchProjects lists the projects the board can sync with into the open
// settings' form.
func (a *App) bdFetchProjects(st *bdState, id string) {
	if a.bdBackend(st) == nil {
		return
	}
	st.form.projLoading = true
	go func() {
		var out struct {
			Projects []bdProject `json:"projects"`
		}
		err := a.bdCall(st, http.MethodGet, bdPath(id, "projects"), nil, &out)
		a.update(func() {
			f := &st.form
			if !st.settings || st.boardID != id {
				return
			}
			f.projLoading, f.projLoaded = false, true
			if err != nil {
				f.projErr = err.Error()
				return
			}
			f.projects, f.projErr = out.Projects, ""
		})
	}()
}

// bdCanAddItem: a card not yet in the project its board syncs with.
func (a *App) bdCanAddItem(st *bdState, cd *bdCard) bool {
	if cd == nil || cd.ID == "" || cd.Item != nil {
		return false
	}
	for i := range st.boards {
		if st.boards[i].ID == cd.BoardID {
			return st.boards[i].ProjectSync != nil
		}
	}
	return false
}

// bdAddItem adds the card to the board's project: a draft on GitHub, its
// issue's item where it has one.
func (a *App) bdAddItem(st *bdState, id string) {
	st.acting = "item"
	a.bdPostSavedCard(st, id, "item", func(_ *bdCard, _ string, err error) {
		st.acting = ""
		if err != nil {
			a.pushToast(toastError, i18n.T("board.toast.itemFailed", "Couldn't add to the project: {{error}}", "error", err.Error()), "")
		}
	})
}

// bdSyncError is a board's last failed sync under its header: what went
// wrong and the command that fixes it.
func bdSyncError(c *ui.Context, p *theme.Palette, key, msg string) {
	if msg == "" {
		return
	}
	ui.Row(c.Key(key)).Shrink(0).Gap(6.5).AlignItems(ui.Start).Padding(0, 18, 6.5, 22).Children(func() {
		ui.Icon(c, bdIAlert).Size(11, 11).Margin(1.5, 0, 0, 0).Shrink(0).TextColor(p.Destructive)
		ui.Text(c, msg).Grow(1).MinWidth(0).Selectable().FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).TextAlign(ui.Start).MaxLines(3).Ellipsis("…")
	})
}
