package app

// Deleting a chat (Delete… in a chat row's menu; Discord: flydreamu2, #898):
// its pane closes and Alma forgets it — off the archive and the past
// sessions. "Also delete the session", off by default, deletes the agent's
// own record of it too (Claude Code, Antigravity, pi), so it can't be
// resumed afterwards.

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func (a *App) hdsDeleteDialog(c *ui.Context, p *theme.Palette, sel hdsSel, pd hdsPending, open bool) {
	s := &a.hds
	name := herdr.TabDisplayName(pd.tab)
	desc := i18n.T("herdr.delete.description", "The agent quits and the chat leaves Alma, its archive and past sessions included.")
	// Its record is on the computer it runs on, which Alma leaves alone.
	record := herdr.HasSessionRecord(pd.pane) && hdsPaneMachine(sel.State.Snapshot, pd.pane) == ""
	cancel := func() { s.pending = nil }
	g3AlertDialog(c, p, "hds-delete", &s.deletePres, open, cancel, i18n.T("herdr.delete.title", "Delete {{name}}?", "name", name), desc, func() {
		if record {
			ui.Row(c).Grow(1).AlignSelf(ui.Center).Children(func() {
				label := i18n.T("herdr.delete.sessionRecord", "Also delete {{agent}}'s session", "agent", herdr.PaneAgentName(pd.pane))
				if sCheckbox(c, p, label, s.deleteRecord, false) {
					s.deleteRecord = !s.deleteRecord
				}
			})
		}
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if g3AlertButton(c.Key("ok"), p, true, i18n.T("herdr.delete.action", "Delete")).Clicked() && open {
			s.pending = nil
			a.hdsDeletePane(sel, pd.pane.ID, record && s.deleteRecord)
		}
	})
}

// hdsDeletePane deletes the chat; deleting the one on screen goes back to /agents.
func (a *App) hdsDeletePane(sel hdsSel, paneID string, record bool) {
	st := sel.Store
	if st == nil || paneID == "" {
		return
	}
	if a.hds.deleting == nil {
		a.hds.deleting = map[string]bool{}
	}
	if a.hds.deleting[paneID] {
		return
	}
	a.hds.deleting[paneID] = true
	a.uxCommitHaptic()
	shown := a.hds.shownPane
	snap := st.State().Snapshot
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		err := st.DeletePane(ctx, paneID, record)
		a.update(func() {
			delete(a.hds.deleting, paneID)
			if err != nil {
				headline, _ := uxSplitError(err.Error())
				a.showToast(i18n.T("herdr.delete.failed", "Couldn't delete it: {{error}}", "error", headline))
				return
			}
			if sel.Host != nil {
				a.hdsUnpinArchived(sel.Host.ID, snap, paneID)
			}
			if shown == paneID && a.hds.shownPane == paneID {
				a.navigate("/agents")
			}
		})
	}()
}
