package app

// ---- ux54: Check out a pull request ----
//
// T3Code starts a thread from a pull request: paste its URL, a checkout
// command or #42, see which PR that is, and start in a worktree on its
// branch or in the project's own checkout. Alma could only work on a PR
// by asking the agent to fetch it. The palette's Check out pull request…
// opens the same dialog for the open chat's project; Worktree (Enter)
// checks the PR out in a new worktree, Local in the project itself, and
// a new chat opens there.

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var ux54 struct {
	open     bool
	pres     presence
	ws, name string // the project
	ref      string
	focus    bool
	edited   time.Time
	pr       *api.ArtPRInfo // the PR ref names, once looked up
	prN      int            // the number pr (or err) is for
	looking  int            // the number being looked up
	err      string
	busy     string // the mode being checked out
}

func init() {
	palHooks["action:checkout-pr"] = func(a *App) { a.ux54Open() }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:checkout-pr", labelKey: "prCheckout.title", label: "Check out pull request",
			keywords: []string{"pr", "pull", "request", "checkout", "review", "branch", "github"}, icon: artGIGitPullRequest})
}

var ux54Num = lazyre.New(`(?:^#?|/pull/|pr checkout\s+#?)(\d+)\b`)

// ux54Parse is the PR number in ref: 42, #42, a PR URL or `gh pr
// checkout 42`; 0 for none.
func ux54Parse(ref string) int {
	m := ux54Num.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// ux54Project is the project a PR is checked out in: the open chat's, or
// the new chat's choice, or the one the list keeps to.
func (a *App) ux54Project() string {
	if t := a.threadByID(a.current); t != nil && t.WorkspaceID != nil && *t.WorkspaceID != "" {
		if ws := a.sbWorkspace(a.ux39Root(*t.WorkspaceID)); ws != nil && !ws.IsTemporary {
			return ws.ID
		}
	}
	if a.current == "" {
		if id := a.cmpWsSelection("").id; id != "" {
			if ws := a.sbWorkspace(a.ux39Root(id)); ws != nil && !ws.IsTemporary {
				return ws.ID
			}
		}
	}
	return a.ux39Active()
}

// ux54Open opens the dialog, or says why it can't.
func (a *App) ux54Open() {
	id := a.ux54Project()
	ws := a.sbWorkspace(id)
	if ws == nil {
		a.showToast(i18n.T("prCheckout.noProject", "Open a chat in a project first"))
		return
	}
	ux54.open, ux54.ws, ux54.name, ux54.focus = true, id, sbWsName(ws), true
	ux54.ref, ux54.pr, ux54.prN, ux54.looking, ux54.err, ux54.busy = "", nil, 0, 0, "", ""
}

// ux54Lookup asks gh about PR n, once the typing has paused.
func (a *App) ux54Lookup(c *ui.Context, n int) {
	if n == 0 || n == ux54.prN || n == ux54.looking || a.client == nil {
		return
	}
	if wait := 350*time.Millisecond - time.Since(ux54.edited); wait > 0 {
		c.After(wait)
		return
	}
	ux54.looking = n
	cl, ctx, ws := a.client, a.ctx, ux54.ws
	go func() {
		pr, err := cl.ArtPRByNumber(ctx, ws, n)
		a.update(func() {
			if ux54.looking != n || ux54.ws != ws {
				return
			}
			ux54.looking, ux54.prN, ux54.pr, ux54.err = 0, n, pr, ""
			if err != nil {
				ux54.pr, ux54.err = nil, i18n.T("prCheckout.notFound", "No pull request #{{number}} in this project", "number", itoa(n))
			}
		})
	}()
}

// ux54Checkout checks the PR out and opens a new chat there.
func (a *App) ux54Checkout(mode string) {
	pr := ux54.pr
	if pr == nil || ux54.busy != "" || a.client == nil {
		return
	}
	ux54.busy, ux54.err = mode, ""
	cl, ctx, ws, n := a.client, a.ctx, ux54.ws, pr.Number
	go func() {
		id, err := cl.ArtCheckoutPR(ctx, ws, n, mode)
		a.update(func() {
			ux54.busy = ""
			if err != nil {
				ux54.err = err.Error()
				return
			}
			ux54.open = false
			a.sbFetchWorkspaces()
			if id == "" {
				id = ws
			}
			a.sbNewThreadIn(id)
		})
	}()
}

func (a *App) ux54Dialog(c *ui.Context, p *theme.Palette) {
	cancel := func() {
		if ux54.busy == "" {
			ux54.open = false
		}
	}
	n := ux54Parse(ux54.ref)
	if ux54.open {
		a.ux54Lookup(c, n)
	}
	pr := ux54.pr
	if ux54.prN != n {
		pr = nil
	}
	ready := pr != nil && ux54.busy == ""
	msgDialog(c, p, "ux54-pr", &ux54.pres, ux54.open, cancel, 460, func() {
		g4DlgHeader(c, p, i18n.T("prCheckout.title", "Check out pull request"), ux54.name)
		ui.Column(c).Gap(9.75).Padding(sgStep6, sgStep16).Children(func() {
			in := g3Input(c.Key("ux54-ref"), p, &ux54.ref, i18n.T("prCheckout.placeholder", "PR URL or #42")).
				FillWidth().Radius(swCardRadius).Height(swControlH)
			if in.Changed() {
				ux54.edited = time.Now()
			}
			if ux54.focus && ux54.pres.entering {
				ux54.focus = false
				in.Focus()
			}
			if in.Submitted() && ready {
				a.ux54Checkout("worktree")
			}
			switch {
			case pr != nil:
				ux54Card(c, p, pr)
			case n != 0 && ux54.looking == n || n != 0 && ux54.prN != n && ux54.err == "":
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
					g5Spinner(c, 13, p.MutedForeground)
					ui.Text(c, i18n.T("prCheckout.looking", "Looking up #{{number}}…", "number", itoa(n))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			}
			if ux54.err != "" && (ux54.prN == n || ux54.busy == "" && pr != nil) {
				ui.Text(c, ux54.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel"), disabled: ux54.busy != ""}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("prCheckout.local", "Local"), spin: ux54.busy == "local", disabled: !ready}).Clicked() {
				a.ux54Checkout("local")
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("prCheckout.worktree", "Worktree"), spin: ux54.busy == "worktree", disabled: !ready}).Clicked() {
				a.ux54Checkout("worktree")
			}
		})
	})
}

// ux54Card is the PR the reference names: its title, number and branches,
// and its state.
func ux54Card(c *ui.Context, p *theme.Palette, pr *api.ArtPRInfo) {
	state, col := ux54State(p, pr)
	ui.Row(c.Key("ux54-card")).FillWidth().Padding(9.75, 11.375).Gap(9.75).AlignItems(ui.Start).Radius(swCardRadius).
		Border(1, p.Border.Alpha(0.7)).Background(p.Muted.Alpha(0.24)).Children(func() {
		ui.Icon(c, artGIGitPullRequest).Size(14, 14).TextColor(col).Shrink(0).Margin(2, 0, 0, 0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			ui.Text(c, pr.Title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
			ui.Text(c, "#"+itoa(pr.Number)+" · "+pr.HeadRefName+" → "+pr.BaseRefName).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
		ui.Text(c, state).FontSize(textXs).LineHeight(lhXs).TextColor(col).Shrink(0)
	})
}

// ux54State is the PR's state as shown, and its color.
func ux54State(p *theme.Palette, pr *api.ArtPRInfo) (string, ui.Color) {
	tone := func(light, dark ui.Color) ui.Color {
		if p.Dark {
			return dark
		}
		return light
	}
	switch {
	case pr.State == "MERGED":
		return i18n.T("prCheckout.merged", "Merged"), tone(artGViolet600, artGViolet400.Alpha(0.9))
	case pr.State == "CLOSED":
		return i18n.T("prCheckout.closed", "Closed"), p.MutedForeground
	case pr.IsDraft:
		return i18n.T("artifactsUi.draftBadge", "Draft"), p.MutedForeground
	}
	return i18n.T("prCheckout.open", "Open"), tone(artGEmerald600, artGEmerald400.Alpha(0.9))
}
