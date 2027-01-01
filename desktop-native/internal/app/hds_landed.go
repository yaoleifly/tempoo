package app

// Whether each chat's work has landed in the remote's default branch (GET
// /api/herdr/landed): a mark on its sidebar row, so a chat whose changes
// were never committed, merged and released doesn't slip by. Orange branch:
// uncommitted changes, or commits origin's default branch lacks. Quiet
// merge: nothing outstanding. A chat outside a repository with a remote
// gets no mark.

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsLanded is one folder's state, as the host's Alma reports it.
type hdsLanded struct {
	State   string // dirty, ahead, landed
	Branch  string
	Base    string // e.g. origin/main
	Ahead   int
	Changes int
}

func hdsParseLanded(v any) (hdsLanded, bool) {
	m, _ := v.(map[string]any)
	st, _ := m["state"].(string)
	if st != "dirty" && st != "ahead" && st != "landed" {
		return hdsLanded{}, false
	}
	l := hdsLanded{State: st}
	l.Branch, _ = m["branch"].(string)
	l.Base, _ = m["base"].(string)
	if n, ok := m["ahead"].(float64); ok {
		l.Ahead = int(n)
	}
	if n, ok := m["changes"].(float64); ok {
		l.Changes = int(n)
	}
	return l, true
}

// hdsLandedHost is what is known of one computer's folders.
type hdsLandedHost struct {
	byPane  map[string]hdsLanded
	at      time.Time
	folders string
	busy    bool
	off     bool // the host's Alma doesn't have the route
}

// git alone, no network: cheap enough to ask often, so a commit or a push
// shows within a few seconds' wait.
const hdsLandedEvery = 20 * time.Second

// hdsPollLanded asks the selected computer every 20 seconds, and at once
// when a pane opens in a folder not asked about yet. Called each frame.
func (a *App) hdsPollLanded(sel hdsSel) {
	if sel.Host == nil || sel.Store == nil || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	s := &a.hds
	if s.landed == nil {
		s.landed = map[string]*hdsLandedHost{}
	}
	h := s.landed[sel.Host.ID]
	if h == nil {
		h = &hdsLandedHost{}
		s.landed[sel.Host.ID] = h
	}
	folders := hdsPRFolders(sel.State.Snapshot)
	if h.busy || h.off || (time.Since(h.at) < hdsLandedEvery && !hdsPRNewFolder(h.folders, folders)) {
		return
	}
	h.busy, h.at, h.folders = true, time.Now(), folders
	be := sel.Store.Backend
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/herdr/landed")
		a.update(func() {
			h.busy = false
			switch {
			case err != nil:
			case hdsNoRoute(r):
				h.off = true // an older Alma
			case r.OK && r.JSON != nil:
				m, _ := r.JSON.(map[string]any)
				raw, _ := m["landed"].(map[string]any)
				next := map[string]hdsLanded{}
				for pane, v := range raw {
					if l, ok := hdsParseLanded(v); ok {
						next[pane] = l
					}
				}
				h.byPane = next
			}
		})
		time.AfterFunc(hdsLandedEvery+time.Second, func() { a.update(func() {}) })
	}()
}

// hdsLandedFor is the state on a row: its pane's folder's, else any of the
// tab's panes'.
func (a *App) hdsLandedFor(sel hdsSel, cv herdr.Conversation) (hdsLanded, bool) {
	if sel.Host == nil {
		return hdsLanded{}, false
	}
	h := a.hds.landed[sel.Host.ID]
	if h == nil || len(h.byPane) == 0 {
		return hdsLanded{}, false
	}
	if l, ok := h.byPane[cv.Pane.ID]; ok && cv.Pane.ID != "" {
		return l, true
	}
	for i := range sel.State.Snapshot.Panes {
		if p := &sel.State.Snapshot.Panes[i]; p.TabID == cv.Tab.ID {
			if l, ok := h.byPane[p.ID]; ok {
				return l, true
			}
		}
	}
	return hdsLanded{}, false
}

// hdsLandedShown is what the row says, given the PR badge beside it: a PR's
// badge already tells an open branch (unmerged) and a merged one (landed,
// even before origin's ref is fetched), so only uncommitted changes add a
// mark to it.
func hdsLandedShown(l hdsLanded, hasPR bool) bool {
	if !hasPR {
		return true
	}
	return l.State == "dirty"
}

func hdsLandedTip(l hdsLanded) string {
	base := l.Base
	if base == "" {
		base = "origin"
	}
	switch l.State {
	case "dirty":
		return i18n.T("herdr.landed.dirty", "Uncommitted changes in {{count}} files, not in {{base}} yet", "count", strconv.Itoa(l.Changes), "base", base)
	case "ahead":
		return i18n.T("herdr.landed.ahead", "Not merged into {{base}}: {{count}} commits ahead", "count", strconv.Itoa(l.Ahead), "base", base)
	}
	return i18n.T("herdr.landed.landed", "Merged into {{base}}", "base", base)
}

// hdsLandedMark is the row's mark: an orange branch while work is out of
// the default branch, a faint merge once it is in.
func hdsLandedMark(c *ui.Context, p *theme.Palette, l hdsLanded) ui.Element {
	tip := hdsLandedTip(l)
	ink := hdsPRMerged(p).Alpha(.6)
	icon := artGIGitMerge
	if l.State != "landed" {
		ink, icon = hdsOrange500, artGIGitBranch
	}
	return ui.Row(c.Key("landed")).Shrink(0).AlignItems(ui.Center).Tooltip(tip).Children(func() {
		ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(ink).Label(tip)
	})
}
