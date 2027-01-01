package herdr

// Deleting a chat (index.ts deletePane): closes its pane (its tab when the
// pane is the tab's last), forgets it everywhere, and, when asked, deletes
// the agent's own record of its session (deletechat.go).

import (
	"context"
	"log"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// DeletePane is deletePane: what of the session's record was removed.
// Pins are the Service's: unpin (nil: none) is pins.set(tab, false), for
// the tab closed with the chat's last pane.
func (r *Runtime) DeletePane(ctx context.Context, paneID string, sessionRecord bool, unpin func(tab string)) ([]string, error) {
	p := r.PaneSession(paneID)
	if p == nil {
		return nil, &RPCError{Code: "not_found", Message: "no herdr chat " + paneID}
	}
	// Its agent runs on another computer: it closes there, the folder kept
	// open is that computer's, and its session's record isn't in this one's.
	far := r.Router.elsewhere(paneID) != ""
	// p.agent === 'omp' ? 'omp' : (p.agent_session?.agent ?? p.agent ?? null)
	agent := p.Val("agent")
	if agent != "omp" {
		if a := routeField(p, "agent_session", "agent"); a != nil {
			agent = a
		}
	}
	var slept any
	if s := r.Sleep.Get(paneID); s != nil {
		slept = routeField(s, "agent_session", "value")
	}
	session := firstTruthy(routeField(p, "agent_session", "value"), slept, "")
	tabID := p.Val("tab_id")
	others := 0
	for _, v := range asAnyList(ccGet(r.snapshot(), "panes")) {
		if q := objOf(v); q != nil && jsSame(q.Val("tab_id"), tabID) && !jsSame(q.Val("pane_id"), paneID) {
			others++
		}
	}
	r.Use.SetClosing(paneID, true)
	err := func() error {
		defer r.o.After(30_000, func() { r.Use.SetClosing(paneID, false) })
		if others == 0 {
			if err := r.keepWorkspace(jsonx.ToString(tabID), far); err != nil {
				return err
			}
			_, err := r.Calls.Call("tab.close", obj("tab_id", tabID), archiveCallTimeout)
			return err
		}
		_, err := r.Calls.Call("pane.close", obj("pane_id", paneID), archiveCallTimeout)
		return err
	}()
	if err != nil {
		return nil, err
	}
	r.Sleep.Remove(paneID)
	r.Use.ForgetUse(paneID)
	if others == 0 && unpin != nil {
		unpin(jsonx.ToString(tabID))
	}
	if jsonx.Truthy(agent) && jsonx.Truthy(session) {
		for _, c := range r.Archive.List() {
			if jsSame(c.Val("agent"), agent) && jsSame(c.Val("session"), session) {
				r.Archive.Remove(jsonx.ToString(c.Val("id")))
			}
		}
		r.Archive.Hide(jsonx.ToString(agent), jsonx.ToString(session))
	}
	r.Hub.Kick()
	r.ArchiveChanged()
	removed := []string{}
	name, _ := agent.(string)
	sess, _ := session.(string)
	if sessionRecord && !far && sess != "" && hasSessionRecord(name) {
		// The agent writes its session as it quits: wait for it to be gone.
		r.Calls.pause(1_500)
		removed = DeleteSessionRecord(name, sess, SessionRecordPlaces{
			Claude: r.ClaudeDirs.Dirs(ctx),
			Agy:    herdrtranscript.AgyDataDirs(r.o.Home, r.o.Getenv),
			Home:   r.o.Home,
		})
		log.Printf("[herdr] deleted %s session %s: %d path(s)", name, sess, len(removed))
	}
	return removed, nil
}
