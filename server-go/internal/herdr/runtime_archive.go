package herdr

// Archiving a chat by hand (index.ts archivePane, keepWorkspace, and the
// work of DELETE /api/herdr/archive/:id), with keep-workspace.ts.

import (
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// archiveCallTimeout is this.call's default timeoutMs.
const archiveCallTimeout = 10 * time.Second

// KeepWorkspaceParams is keepWorkspaceParams (keep-workspace.ts): the
// tab.create params that keep tabID's workspace once that tab closes, or
// nil when the workspace has another tab (or isn't known). herdr drops a
// workspace whose last tab closes, and the Past chats row with it.
func KeepWorkspaceParams(snapshot any, tabID string, folder string) *jsonx.Object {
	tabs := asAnyList(ccGet(snapshot, "tabs"))
	panes := asAnyList(ccGet(snapshot, "panes"))
	// tabs.find(...)?.workspace_id ?? panes.find(...)?.workspace_id
	widIn := func(list []any) any {
		for _, v := range list {
			if o := objOf(v); o != nil && jsSame(o.Val("tab_id"), tabID) {
				return o.Val("workspace_id")
			}
		}
		return nil
	}
	wid := widIn(tabs)
	if wid == nil {
		wid = widIn(panes)
	}
	if !jsonx.Truthy(wid) {
		return nil
	}
	var ids []any
	add := func(list []any) {
		for _, v := range list {
			o := objOf(v)
			if o == nil || !jsSame(o.Val("workspace_id"), wid) {
				continue
			}
			id := o.Val("tab_id")
			if jsSame(id, tabID) {
				continue // ids.delete(tabId)
			}
			ids = append(ids, id)
		}
	}
	add(tabs)
	add(panes)
	if len(ids) > 0 {
		return nil
	}
	params := obj("workspace_id", wid, "focus", false)
	if folder != "" {
		params.Set("cwd", folder)
	}
	return params
}

// keepWorkspace is keepWorkspace: opens a terminal in tabID's workspace
// when that tab is its last, so closing it leaves the workspace listed.
func (r *Runtime) keepWorkspace(tabID string, far bool) error {
	snap := r.snapshot()
	keep := KeepWorkspaceParams(snap, tabID, "")
	if keep == nil {
		return nil
	}
	if s, ok := parseSnap(snap); ok {
		wid := jsonx.ToString(keep.Val("workspace_id"))
		for _, w := range listWorkspaces(s) {
			if w.id == wid {
				if w.folder != "" {
					keep.Set("cwd", w.folder)
					if !far {
						keep.Set("cwd", hereDir(w.folder))
					}
				}
				break
			}
		}
	}
	_, err := r.Calls.Call("tab.create", keep, archiveCallTimeout)
	return err
}

// ArchivePane is archivePane: closes a chat's tab and keeps what opens it
// again (its agent, session, flags and folder). The user's doing (Archive
// in a chat's menu).
func (r *Runtime) ArchivePane(paneID string) (*jsonx.Object, error) {
	return r.archivePane(paneID, "manual")
}

// archivePane is ArchivePane for a reason: "manual", or ArchivedForRoom when
// Alma archived a sleeping chat to free its terminal (ptyroom.go).
func (r *Runtime) archivePane(paneID, reason string) (*jsonx.Object, error) {
	p := r.PaneSession(paneID)
	if p == nil {
		return nil, &RPCError{Code: "not_found", Message: "no herdr chat " + paneID}
	}
	agent := resumableAgentOf(p)
	session := routeField(p, "agent_session", "value")
	if agent == "" || !isResumable(agent) {
		name := "a shell"
		if a := p.Val("agent"); a != nil {
			name = jsonx.ToString(a)
		}
		return nil, &RPCError{Code: "unsupported_agent", Message: name + " can't be opened again later, so it can't be archived"}
	}
	if !jsonx.Truthy(session) {
		return nil, &RPCError{Code: "no_agent_session", Message: "the agent has no session to open again"}
	}
	if r.Router.elsewhere(paneID) != "" {
		return nil, &RPCError{Code: "unsupported", Message: "chats on another computer stay open"}
	}
	snap := r.snapshot()
	var workspace, folder any = "", nil
	if s, ok := parseSnap(snap); ok {
		wid := p.Val("workspace_id")
		for _, w := range listWorkspaces(s) {
			if jsSame(w.id, wid) {
				workspace, folder = w.label, nullable(w.folder)
				break
			}
		}
	}
	var tab any = ""
	for _, v := range asAnyList(ccGet(snap, "tabs")) {
		if t := objOf(v); t != nil && jsSame(t.Val("tab_id"), p.Val("tab_id")) {
			if l := t.Val("label"); l != nil {
				tab = l
			}
			break
		}
	}
	// A sleeping chat's pane holds a shell: its launch was kept when it went to sleep.
	var args, launchCwd any
	if slept := r.Sleep.Get(paneID); slept != nil && jsonx.Truthy(slept.Val("asleep")) {
		args, launchCwd = slept.Val("args"), slept.Val("cwd")
	} else {
		flags, cwd := LaunchOf(AgentDeps{Call: r.Calls.Call}, paneID, agent)
		l := make([]any, 0, len(flags))
		for _, f := range flags {
			l = append(l, f)
		}
		args, launchCwd = l, cwd
	}
	r.Use.SetClosing(paneID, true)
	chat := obj(
		"archived_at", r.o.Now(),
		"reason", reason,
		"workspace_id", p.Val("workspace_id"),
		"workspace", workspace,
		"folder", folder,
		"tab", tab,
		"title", firstTruthy(p.Val("turn_title"), p.Val("terminal_title_stripped"), ""),
		"agent", agent,
		"session", session,
		"cwd", firstTruthy(launchCwd, p.Val("foreground_cwd"), p.Val("cwd"), nil),
	)
	if args != nil {
		chat.Set("args", args) // JSON.stringify leaves an undefined out
	}
	var last any
	if at, ok := r.paneLastActive(p); ok {
		last = at
	}
	chat.Set("last_active_at", last)
	entry := r.Archive.Add(chat)
	defer r.o.After(30_000, func() { r.Use.SetClosing(paneID, false) })
	tabID := jsonx.ToString(p.Val("tab_id"))
	err := r.keepWorkspace(tabID, false)
	if err == nil {
		_, err = r.Calls.Call("tab.close", obj("tab_id", p.Val("tab_id")), archiveCallTimeout)
	}
	if err != nil {
		r.Archive.Remove(jsonx.ToString(entry.Val("id")))
		return nil, err
	}
	// Off the sleeping list with its tab: left there, the chat read as open
	// (openAsleep) and counted as a terminal held (limitAsleep).
	r.Sleep.Remove(paneID)
	r.Use.ForgetUse(paneID)
	r.Hub.Kick()
	r.ArchiveChanged()
	return entry, nil
}

// ForgetArchived is DELETE /api/herdr/archive/:id: forgets an archived
// chat (its session stays on disk); a past session is hidden for good.
// Whether there was one.
func (r *Runtime) ForgetArchived(id string) bool {
	var past *jsonx.Object
	if IsPastID(id) {
		for _, c := range r.PastChats() {
			if jsSame(c.Val("id"), id) {
				past = c
				break
			}
		}
	}
	if past != nil {
		r.Archive.Hide(jsonx.ToString(past.Val("agent")), jsonx.ToString(past.Val("session")))
	}
	removed := r.Archive.Remove(id) || past != nil
	if removed {
		r.ArchiveChanged()
	}
	return removed
}

// firstTruthy is a || b || ... || last.
func firstTruthy(vs ...any) any {
	for _, v := range vs[:len(vs)-1] {
		if jsonx.Truthy(v) {
			return v
		}
	}
	return vs[len(vs)-1]
}
