package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A deleted thread leaves the sidebar at once but the server only when its
// toast is gone: until then the toast's Undo brings it back, as Gmail's
// does — better than T3Code's confirm-first dialog, which asks every time
// and still can't take a slip back. Deletes in one burst (Select Mode's
// batch) share one toast and one Undo.

// ux7Burst is how close deletes must come to share a toast.
const ux7Burst = 600 * time.Millisecond

// ux7Poll is how often a pending group checks whether its toast has gone.
var ux7Poll = 400 * time.Millisecond

type ux7Group struct {
	ids     []string
	current string // the open thread among them, reopened on Undo
	at      time.Time
	toast   *toastItem
	done    bool
}

type ux7State struct {
	groups []*ux7Group
}

// deleteThread hides the thread now and deletes it once Undo has passed.
func (a *App) deleteThread(id string) {
	title := ""
	if t := a.threadByID(id); t != nil {
		title = sbTitle(t)
	}
	wasCurrent := a.current == id
	a.removeThread(id)
	now := time.Now()
	var g *ux7Group
	if n := len(a.ux7.groups); n > 0 {
		if last := a.ux7.groups[n-1]; !last.done && now.Sub(last.at) < ux7Burst && last.toast != nil && last.toast.removed.IsZero() {
			g = last
		}
	}
	if g == nil {
		g = &ux7Group{}
		a.ux7.groups = append(a.ux7.groups, g)
		g.toast = a.pushToast(toastSuccess, "", "")
		g.toast.action = i18n.T("common.undo", "Undo")
		grp := g
		g.toast.onAction = func() { a.ux7Undo(grp) }
		a.ux7Watch(g)
	}
	g.at = now
	g.ids = append(g.ids, id)
	if wasCurrent {
		g.current = id
	}
	if len(g.ids) == 1 {
		g.toast.title = i18n.T("common.threadDeleted", "Thread deleted")
		g.toast.desc = title
	} else {
		g.toast.title = strings.ReplaceAll(i18n.T("common.threadsDeleted", "{{count}} threads deleted"), "{{count}}", strconv.Itoa(len(g.ids)))
		g.toast.desc = ""
	}
	g.toast.left = toastLifetime + 1000*time.Millisecond // a little longer to reach Undo
}

// ux7Watch commits g once its toast has left the screen.
func (a *App) ux7Watch(g *ux7Group) {
	time.AfterFunc(ux7Poll, func() {
		a.update(func() {
			if g.done {
				return
			}
			if g.toast.removed.IsZero() && slices.Contains(a.toasts, g.toast) {
				a.ux7Watch(g)
				return
			}
			a.ux7Commit(g)
		})
	})
}

// ux7Commit sends g's deletes to the server.
func (a *App) ux7Commit(g *ux7Group) {
	if g.done {
		return
	}
	g.done = true
	a.ux7Drop(g)
	for _, id := range g.ids {
		a.uxDraftForget(id)
	}
	c, ids := a.client, slices.Clone(g.ids)
	go func() {
		for _, id := range ids {
			if err := c.DeleteThread(a.ctx, id); err != nil {
				a.update(func() { a.showError(err.Error()); a.fetchThreads() })
				return
			}
		}
	}()
}

// ux7Undo brings g's threads back, and the open one back into view.
func (a *App) ux7Undo(g *ux7Group) {
	if g.done {
		return
	}
	g.done = true
	a.ux7Drop(g)
	for _, id := range g.ids {
		delete(a.goneThreads, id)
		a.ux34Undelete(id)
	}
	a.fetchThreads()
	if g.current != "" && a.current == "" {
		a.navigate(g.current)
	}
}

func (a *App) ux7Drop(g *ux7Group) {
	if i := slices.Index(a.ux7.groups, g); i >= 0 {
		a.ux7.groups = slices.Delete(a.ux7.groups, i, i+1)
	}
}

// ux7Flush deletes what is still pending, before the app quits.
func (a *App) ux7Flush() {
	if a.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, g := range a.ux7.groups {
		if g.done {
			continue
		}
		g.done = true
		for _, id := range g.ids {
			a.uxDraftForget(id)
			_ = a.client.DeleteThread(ctx, id)
		}
	}
	a.ux7.groups = nil
}
