package app

// The pull request each agent's folder is on (GET /api/herdr/prs): `#N` on
// its sidebar row, coloured by its checks, and Open / Fix CI / Merge in the
// row's context menu. The phone shows the same (AgentPR.swift).

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsPR is one PR as the host's Alma reports it.
type hdsPR struct {
	Number    int
	URL       string
	Title     string
	State     string // OPEN, MERGED, CLOSED
	Draft     bool
	Branch    string
	Base      string
	Checks    string // pending, success, failure, "" for none
	Mergeable string // MERGEABLE, CONFLICTING, UNKNOWN
}

func (pr hdsPR) open() bool    { return pr.State == "OPEN" }
func (pr hdsPR) failing() bool { return pr.open() && pr.Checks == "failure" }

// canMerge: open, ready, not in conflict, and the checks passed (or none).
func (pr hdsPR) canMerge() bool {
	return pr.open() && !pr.Draft && pr.Mergeable != "CONFLICTING" && (pr.Checks == "" || pr.Checks == "success")
}

func hdsParsePR(v any) (hdsPR, bool) {
	m, _ := v.(map[string]any)
	n, _ := m["number"].(float64)
	u, _ := m["url"].(string)
	if n <= 0 || !strings.HasPrefix(u, "https://") {
		return hdsPR{}, false
	}
	s := func(k string) string { v, _ := m[k].(string); return v }
	d, _ := m["draft"].(bool)
	pr := hdsPR{Number: int(n), URL: u, Title: s("title"), State: s("state"), Draft: d, Branch: s("branch"), Base: s("base"), Checks: s("checks"), Mergeable: s("mergeable")}
	if pr.State == "" {
		pr.State = "OPEN"
	}
	return pr, true
}

// hdsPRHost is what is known of one computer's PRs.
type hdsPRHost struct {
	byPane  map[string]hdsPR
	at      time.Time // last asked
	folders string    // the pane folders last asked about
	busy    bool
	off     bool // the host's Alma doesn't have the route
}

const hdsPREvery = 60 * time.Second

// hdsPRFolders is the host's pane folders, as one string to compare.
func hdsPRFolders(snap herdr.Snapshot) string {
	seen := map[string]bool{}
	var l []string
	for _, p := range snap.Panes {
		if p.Cwd != "" && !seen[p.Cwd] {
			seen[p.Cwd] = true
			l = append(l, p.Cwd)
		}
	}
	sort.Strings(l)
	return strings.Join(l, "\x00")
}

// hdsPollPRs asks the selected computer once a minute, and at once when a
// pane opens in a folder not asked about yet. Called each frame.
func (a *App) hdsPollPRs(sel hdsSel) {
	if sel.Host == nil || sel.Store == nil || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	s := &a.hds
	if s.prs == nil {
		s.prs = map[string]*hdsPRHost{}
	}
	h := s.prs[sel.Host.ID]
	if h == nil {
		h = &hdsPRHost{}
		s.prs[sel.Host.ID] = h
	}
	folders := hdsPRFolders(sel.State.Snapshot)
	if h.busy || h.off || (time.Since(h.at) < hdsPREvery && !hdsPRNewFolder(h.folders, folders)) {
		return
	}
	h.busy, h.at, h.folders = true, time.Now(), folders
	be := sel.Store.Backend
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/herdr/prs")
		a.update(func() {
			h.busy = false
			switch {
			case err != nil:
			case hdsNoRoute(r):
				h.off = true // an older Alma
			case r.OK && r.JSON != nil:
				m, _ := r.JSON.(map[string]any)
				raw, _ := m["prs"].(map[string]any)
				next := map[string]hdsPR{}
				for pane, v := range raw {
					if pr, ok := hdsParsePR(v); ok {
						next[pane] = pr
					}
				}
				h.byPane = next
			}
		})
		// Ask again in a minute even if nothing else redraws the window.
		time.AfterFunc(hdsPREvery+time.Second, func() { a.update(func() {}) })
	}()
}

// hdsPRNewFolder: now has a folder was doesn't.
func hdsPRNewFolder(was, now string) bool {
	if was == now {
		return false
	}
	old := map[string]bool{}
	for _, f := range strings.Split(was, "\x00") {
		old[f] = true
	}
	for _, f := range strings.Split(now, "\x00") {
		if f != "" && !old[f] {
			return true
		}
	}
	return false
}

// hdsPRAgain asks again on the next frame: after a merge.
func (a *App) hdsPRAgain(host string) {
	if h := a.hds.prs[host]; h != nil {
		h.at = time.Time{}
	}
}

// hdsPRFor is the PR on a tab's row: its agent's pane's, else any pane's.
func (a *App) hdsPRFor(sel hdsSel, tabID string) (hdsPR, herdr.Pane, bool) {
	if sel.Host == nil {
		return hdsPR{}, herdr.Pane{}, false
	}
	h := a.hds.prs[sel.Host.ID]
	if h == nil || len(h.byPane) == 0 {
		return hdsPR{}, herdr.Pane{}, false
	}
	var other *herdr.Pane
	for i := range sel.State.Snapshot.Panes {
		p := &sel.State.Snapshot.Panes[i] // no copies: every row looks
		if p.TabID != tabID {
			continue
		}
		if pr, ok := h.byPane[p.ID]; ok {
			if p.Agent != "" {
				return pr, *p, true
			}
			if other == nil {
				other = p
			}
		}
	}
	if other != nil {
		return h.byPane[other.ID], *other, true
	}
	return hdsPR{}, herdr.Pane{}, false
}

var hdsRed500 = ui.Hex("#b17d78")

// hdsPRTint: green when the checks passed, red when they failed, orange
// while they run, violet once merged, grey for a draft or a closed one.
func hdsPRTint(p *theme.Palette, pr hdsPR) ui.Color {
	switch {
	case pr.State == "MERGED":
		return hdsPRMerged(p)
	case !pr.open() || pr.Draft:
		return p.Foreground.Alpha(0.45)
	case pr.Checks == "failure":
		return hdsRed500
	case pr.Checks == "pending":
		return hdsOrange500
	}
	return hdsEmerald500
}

// hdsPRMerged is a merged PR's quiet lavender, the phone's: merged is done,
// so it steps back from the states that want a look (the system violet
// glared on every row).
func hdsPRMerged(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#9E94C2")
	}
	return ui.Hex("#7b7494")
}

// hdsPRBadge is `#N` on a row.
func hdsPRBadge(c *ui.Context, p *theme.Palette, pr hdsPR) ui.Element {
	tint := hdsPRTint(p, pr)
	bg := tint.Alpha(0.14)
	if pr.State == "MERGED" {
		bg = tint.Alpha(0.1)
	}
	if !w3On() { // Magpie has no chips: the number alone, in its state's tint
		return ui.Row(c.Key("pr")).Shrink(0).AlignItems(ui.Center).Height(16).Children(func() {
			ui.Text(c, "#"+strconv.Itoa(pr.Number)).FontSize(mgTextLabel).LineHeight(16.0 / 11).FontFeatures("tnum").TextColor(tint.Alpha(.85)).NoWrap()
		})
	}
	return ui.Row(c.Key("pr")).Shrink(0).AlignItems(ui.Center).Height(16).Padding(0, 5).Radius(8).Background(bg).Children(func() {
		ui.Text(c, "#"+strconv.Itoa(pr.Number)).FontSize(10.5).FontWeight(600).LineHeight(16.0 / 10.5).FontFeatures("tnum").TextColor(tint).NoWrap()
	})
}

// hdsPRMenuItems are a row's PR actions, in its context menu.
func (a *App) hdsPRMenuItems(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, open bool) {
	if m.pr == nil || m.prPane == nil {
		return
	}
	s := &a.hds
	pr, pane := *m.pr, *m.prPane
	menuSeparator(c, p)
	if sbMenuItem(c, p, "pr-open", artGIGitPullRequest, p.Foreground, i18n.T("herdr.pr.open", "Open PR #{{number}}", "number", strconv.Itoa(pr.Number)), p.Foreground, nil).Clicked() && open {
		s.ctxMenu = nil
		openExternalWeb(pr.URL)
	}
	if pr.failing() && pane.Agent != "" && sel.Store != nil {
		if sbMenuItem(c, p, "pr-fix", artGIWrench, p.Foreground, i18n.T("herdr.pr.fixCI", "Fix CI"), p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			st := sel.Store
			go func() {
				ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
				defer cancel()
				if _, err := st.Prompt(ctx, pane, hdsFixCIPrompt(pr)); err != nil {
					a.hdsFail("herdr.pr.fixFailed", "Couldn't ask the agent: {{error}}", err)
				}
			}()
		}
	}
	if pr.canMerge() && sel.Store != nil {
		if sbMenuItem(c, p, "pr-merge", artGIGitMerge, p.Foreground, i18n.T("herdr.pr.merge", "Merge PR…"), p.Foreground, nil).Clicked() && open {
			s.ctxMenu = nil
			a.hdsAsk(&hdsPending{kind: "mergePR", pr: pr, pane: pane})
		}
	}
}

// hdsFixCIPrompt is what Fix CI asks the pane's agent (the phone's too).
func hdsFixCIPrompt(pr hdsPR) string {
	n := strconv.Itoa(pr.Number)
	return "The CI checks are failing on PR #" + n + ". Find the failed run with `gh pr checks " + n +
		"` and read its log with `gh run view <run-id> --log-failed`, fix what broke, then commit and push to this branch."
}

// hdsMergeDialog asks before a merge, then has the host's Alma merge it the
// way its repository allows.
func (a *App) hdsMergeDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s := &a.hds
	cancel := func() { s.pending = nil }
	n := strconv.Itoa(pd.pr.Number)
	desc := pd.pr.Title
	if pd.pr.Branch != "" && pd.pr.Base != "" {
		desc += "\n" + pd.pr.Branch + " → " + pd.pr.Base
	}
	g3AlertDialog(c, p, "hds-merge", &s.mergePres, open, cancel, i18n.T("herdr.pr.mergeTitle", "Merge pull request #{{number}}?", "number", n), desc, func() {
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if g3AlertButton(c.Key("ok"), p, false, i18n.T("herdr.pr.mergeAction", "Merge")).Clicked() && open {
			s.pending = nil
			st, host := sel.Store, sel.Host
			if st == nil || host == nil {
				return
			}
			hostID := host.ID
			go func() {
				ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
				defer cancel()
				r, err := st.Backend.Post(ctx, "/api/herdr/pr/merge", map[string]any{"pane": pd.pane.ID, "number": pd.pr.Number})
				if err == nil {
					m, _ := r.JSON.(map[string]any)
					e, _ := m["error"].(string)
					if eo, ok := m["error"].(map[string]any); ok {
						e, _ = eo["message"].(string)
					}
					if e != "" {
						err = &herdr.AgentError{Message: e}
					} else if ok, _ := m["ok"].(bool); !ok {
						err = &herdr.AgentError{Message: "HTTP " + strconv.Itoa(r.Status)}
					}
				}
				if err != nil {
					a.hdsFail("herdr.pr.mergeFailed", "Couldn't merge: {{error}}", err)
					return
				}
				a.update(func() {
					a.hdsPRAgain(hostID)
					a.showSuccess(i18n.T("herdr.pr.merged", "Merged pull request #{{number}}", "number", n), "")
				})
			}()
		}
	})
}
