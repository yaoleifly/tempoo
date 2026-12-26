package herdr

// The runtime's restore of auto-archived chats (index.ts
// restoreAutoArchived and openAsleep): Alma no longer archives by itself
// (archive.ts), and each chat its old idle sweep archived opens again in a
// new tab of its workspace, asleep.

import (
	"context"
	"log"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// numberedTab is a tab herdr only numbered ("9"): it gets a new number.
var numberedTab = lazyre.New(`^\d+$`)

// RestoreAutoArchived opens again every chat the old idle sweep archived,
// each in a new tab of its workspace, asleep: the tab is back in the list,
// and its agent starts only when someone types into it, so no process
// comes back with it. Each is tried once a run; one that can't open (its
// folder is gone) stays on the archived list, to reopen by hand. Returns
// how many came back.
func (r *Runtime) RestoreAutoArchived() int {
	r.restoreMu.Lock()
	todo := []*jsonx.Object{}
	for _, c := range r.Archive.List() {
		if c.Val("reason") == "auto" && !r.restoreTried[jsonx.ToString(c.Val("id"))] {
			todo = append(todo, c)
		}
	}
	if len(todo) == 0 || r.restoring || !r.Hub.Online() || !r.maySweep() {
		r.restoreMu.Unlock()
		return 0
	}
	// No panes yet: herdr is starting, and every workspace would look gone.
	if len(asAnyList(ccGet(r.snapshot(), "panes"))) == 0 {
		r.restoreMu.Unlock()
		return 0
	}
	r.restoring = true
	r.restoreMu.Unlock()
	n := 0
	defer func() {
		r.restoreMu.Lock()
		r.restoring = false
		r.restoreMu.Unlock()
		if n > 0 {
			r.ArchiveChanged()
		}
	}()
	for _, chat := range todo {
		id := jsonx.ToString(chat.Val("id"))
		r.restoreMu.Lock()
		r.restoreTried[id] = true
		r.restoreMu.Unlock()
		if err := r.openAsleep(chat); err != nil {
			msg := err.Error()
			if e, ok := err.(*hubError); ok && e.rpc {
				msg = e.message
			}
			log.Printf("[herdr] restore archived %s: %s", id, msg)
			continue
		}
		n++
	}
	if n > 0 {
		s := "s"
		if n == 1 {
			s = ""
		}
		log.Printf("[herdr] reopened %d auto-archived chat%s, asleep", n, s)
	}
	return n
}

// openAsleep is an archived chat in a new tab with only a shell, asleep
// on its session.
func (r *Runtime) openAsleep(chat *jsonx.Object) error {
	session := jsonx.ToString(chat.Val("session"))
	// Open again already (by hand, or asleep in some tab): only the list
	// entry goes. A chat asleep in a tab that is gone isn't open.
	open := false
	panes := map[string]bool{}
	for _, v := range asAnyList(ccGet(r.snapshot(), "panes")) {
		p := objOf(v)
		if p == nil || r.Calls.Router.remoteAddress(jsonx.ToString(p.Val("pane_id"))) != "" {
			continue
		}
		panes[jsonx.ToString(p.Val("pane_id"))] = true
		if s, ok := ccGet(p.Val("agent_session"), "value").(string); ok && s == session {
			open = true
			break
		}
	}
	for _, e := range r.Sleep.List() {
		if s, ok := ccGet(e.Val("agent_session"), "value").(string); ok && s == session && panes[jsonx.ToString(e.Val("pane_id"))] {
			open = true
			break
		}
	}
	if !open {
		where, _ := chat.Val("cwd").(string)
		if where == "" {
			where, _ = chat.Val("folder").(string)
		}
		req := taskRequest{cwd: where, asleep: true, newWorkspace: true}
		snap, _ := parseSnap(r.snapshot())
		if snap == nil {
			snap = &herdrSnap{}
		}
		if ws, _ := homeWorkspace(snap, jsonx.ToString(chat.Val("workspace_id")), where); ws != nil {
			req.workspace = ws.id
		} else if w, _ := chat.Val("workspace").(string); w != "" {
			req.workspace = w
		}
		if tab, _ := chat.Val("tab").(string); tab != "" && !numberedTab.MatchString(jsTrim(tab)) {
			req.title = tab
		}
		h := &hubSession{s: r.taskService(), ctx: context.Background()}
		result, err := h.sendTask(req)
		if err != nil {
			return err
		}
		if result.tabID == nil || *result.tabID == "" {
			return rpcErr("open_failed", "the new tab never showed up")
		}
		agent := chat.Val("agent")
		kind := "id"
		if strings.HasPrefix(session, "/") {
			kind = "path"
		}
		entry := obj("pane_id", result.pane, "tab_id", *result.tabID, "workspace_id", result.wsID, "agent", agent,
			"agent_session", obj("agent", agent, "kind", kind, "value", session))
		if args, ok := chat.Get("args"); ok {
			entry.Set("args", args)
		}
		if cwd, ok := chat.Get("cwd"); ok {
			entry.Set("cwd", cwd)
		}
		var title any
		if t, _ := chat.Val("title").(string); t != "" {
			title = t
		}
		entry.Set("terminal_title", title)
		entry.Set("slept_at", r.o.Now())
		entry.Set("asleep", true)
		r.Sleep.Add(entry)
		r.Hub.Kick()
	}
	r.Archive.Remove(jsonx.ToString(chat.Val("id")))
	return nil
}

// taskService is the herdr service openAsleep's sendTask runs on: this
// runtime's snapshot and kick, its calls straight to herdr (callDirect:
// going through call would wake chats), its waits the sleep calls'.
func (r *Runtime) taskService() *Service {
	s := &Service{Hub: r.RuntimeHub(RuntimeHubOptions{direct: true})}
	s.sleep = r.Calls.pause
	return s
}
