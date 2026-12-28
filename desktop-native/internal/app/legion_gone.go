package app

import (
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A Legion outlives its commander: the server keeps the operation when the
// commander's chat is deleted, so its members stayed folded under a row
// that opened nothing and had no menu, with no way to clear them away
// (Discord: 毛丁). A Legion whose commander is gone is not grouped: its
// members are plain rows again, each with its own menu.

const lgGoneRetry = time.Minute

// lgThreadGone reports whether chat id is known to be deleted. Not being in
// the list proves nothing (channel, team and routine chats are left out of
// it), so the server is asked, once, and only its 404 counts.
func (a *App) lgThreadGone(id string) bool {
	switch {
	case id == "":
		return false
	case a.goneThreads[id]:
		return true
	case !a.threadsReady || a.client == nil:
		return false
	}
	h := a.leadHub()
	if at, ok := h.goneAsked[id]; ok && (at.IsZero() || time.Since(at) < lgGoneRetry) {
		return false
	}
	if a.threadByID(id) != nil {
		return false
	}
	if h.goneAsked == nil {
		h.goneAsked = map[string]time.Time{}
	}
	h.goneAsked[id] = time.Now()
	c := a.client
	go func() {
		_, err := c.ThreadWindow(a.ctx, id, 1, "", 0)
		a.update(func() {
			if a.client != c {
				return
			}
			var e *api.Error
			switch {
			case err == nil:
				h.goneAsked[id] = time.Time{} // there, only not listed: settled
			case errors.As(err, &e) && e.Status == 404 && a.threadByID(id) == nil:
				delete(h.goneAsked, id)
				a.goneThreads[id] = true
				h.allVer++
				a.sbTouch()
			}
		})
	}()
	return false
}

// lgCommanderGone reports whether a Legion's commander is known to be gone:
// its chat deleted, or its herdr pane absent from what a connected herdr
// says it has now.
func (a *App) lgCommanderGone(ref string) bool {
	if id, ok := strings.CutPrefix(ref, "alma:"); ok {
		return a.lgThreadGone(id)
	}
	host, pane := hdsLeadPane(ref)
	if pane == "" || a.hds.reg == nil || a.rcRemote() { // another computer's refs name its own panes
		return false
	}
	st := a.hds.reg.Running(host)
	if st == nil {
		return false
	}
	return lgPaneGone(st.State(), pane)
}

func lgPaneGone(st herdr.State, pane string) bool {
	return st.HerdrOnline && st.Connected && st.Live && len(st.Snapshot.Panes) > 0 && st.Snapshot.FindPane(pane) == nil
}

// lgThreadMenuOn opens chat id's menu on a right click of b, a row standing
// for it on the herdr side.
func (a *App) lgThreadMenuOn(b ui.Element, id string) {
	if id == "" || !b.RightClicked() || a.threadByID(id) == nil {
		return
	}
	r := b.Bounds()
	x, y, _ := b.PointerPosition()
	a.sbOpenMenu(id, r.X+x, r.Y+y)
	if a.sb.menu != nil {
		a.sb.menu.brief = true
	}
}

// lgBriefMenuItems is a chat's menu on the herdr side: what needs no row in
// Alma's own list (renaming and selecting happen in one).
func (a *App) lgBriefMenuItems(c *ui.Context, p *theme.Palette, t *api.Thread, item func(string, *ui.SVG, ui.Color, string, ui.Color) bool, close func()) {
	if item("link", luLink2, p.Foreground, i18n.T("sidebar.contextMenu.copyLink", "Copy Link"), p.Foreground) {
		a.sessionLinkCopy(t.ID)
		close()
	}
	if a.ux38CanArchive(t) {
		if item("archive", sbIArchive, p.Foreground, i18n.T("sidebar.contextMenu.archive", "Archive"), p.Foreground) {
			a.ux38Archive(t.ID)
			close()
		}
	}
	if item("del", luTrash2, p.Destructive, i18n.T("sidebar.contextMenu.delete", "Delete"), p.Destructive) {
		a.sbMenuDelete(t.ID)
	}
}
