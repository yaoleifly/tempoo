package herdr

// The archived and sleeping chats' routes (index.ts: GET /api/herdr/archive,
// PUT /api/herdr/archive/settings, POST /api/herdr/archive, POST
// /api/herdr/archive/reopen, DELETE /api/herdr/archive/:id, GET
// /api/herdr/sleeping, POST /api/herdr/sleep and /api/herdr/wake) on the Go
// runtime. They are registered only for a Service whose Runtime is set,
// with Hub its RuntimeHub: with Node's herdr service the archive is Node's.

import (
	"context"
	"errors"
	"net/http"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) registerRuntime(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/archive", Group, false, s.archiveList)
	r.Handle(http.MethodGet, "/api/herdr/archive/chat", Group, false, s.archiveChatPage)
	r.Handle(http.MethodGet, "/api/herdr/archive/subagent", Group, false, s.archiveSubagentPage)
	r.Handle(http.MethodPut, "/api/herdr/archive/settings", Group, true, s.archiveSettings)
	r.Handle(http.MethodPost, "/api/herdr/archive", Group, true, s.archiveChat)
	r.Handle(http.MethodPost, "/api/herdr/archive/search", Group, true, s.archiveSearch)
	r.Handle(http.MethodPost, "/api/herdr/delete", Group, true, s.deleteChat)
	r.Handle(http.MethodPost, "/api/herdr/archive/reopen", Group, true, s.archiveReopen)
	r.Handle(http.MethodDelete, "/api/herdr/archive/:id", Group, true, s.archiveForget)
	r.Handle(http.MethodGet, "/api/herdr/sleeping", Group, false, s.sleepingList)
	r.Handle(http.MethodPost, "/api/herdr/sleep", Group, true, s.paneAction(func(pane string) error { return s.Runtime.Calls.SleepPane(pane) }))
	r.Handle(http.MethodPost, "/api/herdr/wake", Group, true, s.paneAction(func(pane string) error { return s.Runtime.Calls.WakePane(pane) }))
	r.Handle(http.MethodGet, "/api/herdr/accounts", Group, false, s.accountsList)
	r.Handle(http.MethodPost, "/api/herdr/accounts", Group, true, s.accountAdd)
	r.Handle(http.MethodPut, "/api/herdr/accounts/:id", Group, true, s.accountRename)
	r.Handle(http.MethodDelete, "/api/herdr/accounts/:id", Group, true, s.accountRemove)
	s.registerWorkspaceRoutes(r)
	s.registerOngoingRoutes(r)
	s.registerSetupRoutes(r) // G148
}

// archiveSettingsOut is {...settings, enabled: false}: apps from before
// auto-archive was removed read a missing switch as on.
func archiveSettingsOut(st ArchiveSettings) *jsonx.Object {
	o := st.Object()
	o.Set("enabled", false)
	return o
}

func (s *Service) archiveList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rt := s.Runtime
	chats := []any{}
	for _, c := range rt.Archive.List() {
		chats = append(chats, c)
	}
	for _, c := range rt.PastChats() {
		chats = append(chats, c)
	}
	httpx.JSON(w, r, http.StatusOK, obj("settings", archiveSettingsOut(rt.Archive.Settings()), "chats", chats))
	return nil
}

func (s *Service) archiveSettings(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	change := jsonx.NewObject()
	// enabled / max_tabs / idle_hours (auto-archive, removed) are ignored.
	for _, k := range []string{"sleep_enabled", "sleep_minutes", "reap_enabled", "reap_minutes"} {
		v := b.Val(k)
		switch v.(type) {
		case bool:
			if k == "sleep_enabled" || k == "reap_enabled" {
				change.Set(k, v)
			}
		case float64:
			if k == "sleep_minutes" || k == "reap_minutes" {
				change.Set(k, v)
			}
		}
	}
	// A time picked for idle chats is task chats' too: Settings sends
	// sleep_minutes alone, and task chats kept their own 10 minutes, so
	// one waiting hours on a script slept after 10 whatever was picked
	// (Discord: ylorn). reap_minutes given with it still wins.
	if m, ok := b.Val("sleep_minutes").(float64); ok {
		if _, given := b.Val("reap_minutes").(float64); !given {
			change.Set("reap_minutes", m)
		}
	}
	httpx.JSON(w, r, http.StatusOK, obj("settings", archiveSettingsOut(s.Runtime.Archive.SetSettings(change))))
	if s.SweepSleep != nil {
		go s.SweepSleep()
	}
	return nil
}

// runtimeFailed is herdrError: an RPC error as itself (200, or 502 for
// herdr_unavailable), anything else herdr_unavailable with String(err).
func runtimeFailed(w http.ResponseWriter, r *http.Request, err error) error {
	var re *RPCError
	if !errors.As(err, &re) {
		var he *hubError
		if errors.As(err, &he) || errors.Is(err, errHubDefer) || errors.Is(err, errHubGone) || errors.Is(err, errHubSlow) {
			return hubFailed(w, r, err)
		}
		re = &RPCError{Code: "herdr_unavailable", Message: "Error: " + err.Error()}
	}
	status := http.StatusOK
	if re.Code == "herdr_unavailable" {
		status = http.StatusBadGateway
	}
	rpcError(w, r, status, re.Code, re.Message)
	return nil
}

// runtimeOffline is the 502 for herdr not answering.
func (s *Service) runtimeOffline(w http.ResponseWriter, r *http.Request) {
	msg := "herdr is not running"
	if why, ok := s.Runtime.Hub.WhyOffline(); ok && why != "" {
		msg = why
	}
	rpcError(w, r, http.StatusBadGateway, "herdr_unavailable", msg)
}

func (s *Service) archiveChat(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := trimmedStr(b.Val("pane"))
	if pane == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane}")
		return nil
	}
	if !s.Runtime.Hub.Online() {
		s.runtimeOffline(w, r)
		return nil
	}
	tab := routeField(s.Runtime.PaneSession(pane), "tab_id")
	hasOtherInTab := false
	if tid := jsonx.ToString(tab); tid != "" {
		if snap := s.Runtime.Hub.CurrentSnapshot(); snap != nil {
			if panes, ok := snap.Val("panes").([]any); ok {
				for _, x := range panes {
					if o, ok := jsonx.AsObject(x); ok && jsonx.ToString(o.Val("tab_id")) == tid && jsonx.ToString(o.Val("pane_id")) != pane {
						hasOtherInTab = true
						break
					}
				}
			}
		}
	}
	chat, err := s.Runtime.ArchivePane(pane)
	if err != nil {
		return runtimeFailed(w, r, err)
	}
	if tid := jsonx.ToString(tab); tid != "" && !hasOtherInTab {
		if s.LaterChanged != nil {
			s.unlater(tid)
		}
		if s.DoneChanged != nil {
			s.undone(tid)
		}
	}
	if s.Crew != nil {
		if crew := s.Crew(pane); len(crew) > 0 {
			s.Runtime.crews.Go(func() { s.Runtime.archiveCrew(jsonx.ToString(tab), crew) })
		}
	}
	httpx.JSON(w, r, http.StatusOK, obj("chat", chat))
	return nil
}

// deleteChat is POST /api/herdr/delete {pane, session_record?}: closes the
// chat and forgets it; session_record true deletes the agent's own record
// of its session too.
func (s *Service) deleteChat(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := trimmedStr(b.Val("pane"))
	if pane == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane}")
		return nil
	}
	if !s.Runtime.Hub.Online() {
		s.runtimeOffline(w, r)
		return nil
	}
	var unpin func(string)
	if s.PinsChanged != nil || s.GroupsChanged != nil || s.LaterChanged != nil || s.DoneChanged != nil {
		unpin = func(tab string) {
			if s.PinsChanged != nil {
				s.unpin(tab)
			}
			if s.GroupsChanged != nil {
				s.ungroupTab(tab)
			}
			if s.LaterChanged != nil {
				s.unlater(tab)
			}
			if s.DoneChanged != nil {
				s.undone(tab)
			}
		}
	}
	removed, err := s.Runtime.DeletePane(context.WithoutCancel(r.Context()), pane, b.Val("session_record") == true, unpin)
	if err != nil {
		return runtimeFailed(w, r, err)
	}
	httpx.JSON(w, r, http.StatusOK, obj("ok", true, "removed", stringsAny(removed)))
	return nil
}

// findArchived returns the archived chat or past session with id, or nil.
func (rt *Runtime) findArchived(id string) *jsonx.Object {
	if id == "" {
		return nil
	}
	if chat := rt.Archive.Get(id); chat != nil {
		return chat
	}
	if IsPastID(id) {
		for _, c := range rt.PastChats() {
			if jsSame(c.Val("id"), id) {
				return c
			}
		}
	}
	return nil
}

// archiveTranscript resolves an archived chat's transcript file on disk
// without starting a terminal or changing archived state.
func (s *Service) archiveTranscript(w http.ResponseWriter, r *http.Request) (q map[string]string, t *herdrtranscript.Transcript, sessionID string, ok bool) {
	q, ok = paneQuery(r)
	if !ok {
		return nil, nil, "", false
	}
	rt := s.Runtime
	chat := rt.findArchived(q["id"])
	if chat == nil {
		rpcError(w, r, http.StatusNotFound, "not_found", "no such archived chat")
		return nil, nil, "", true
	}
	agent := jsonx.ToString(chat.Val("agent"))
	session, _ := chat.Val("session").(string)
	where, _ := firstTruthy(chat.Val("cwd"), chat.Val("folder"), "").(string)
	found := rt.Transcripts.ForSession(agent, session, where)
	if found.Code != "" {
		httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", found.Code, "message", "no chat transcript for this archived chat")))
		return nil, nil, "", true
	}
	if !chatFormat(found.Format) {
		httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", "unsupported_agent", "message", "no chat transcript for this archived chat")))
		return nil, nil, "", true
	}
	found, err := rt.Transcripts.Unpacked(found)
	if err != nil {
		archiveReadFailed(w, r, err)
		return nil, nil, "", true
	}
	s.chatInit()
	return q, &herdrtranscript.Transcript{Path: found.Path, Format: found.Format, Images: s.chat.images}, found.SessionID, true
}

func archiveReadFailed(w http.ResponseWriter, r *http.Request, err error) error {
	msg := "read failed"
	if err != nil {
		msg = err.Error()
	}
	httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", "read_failed", "message", msg)))
	return nil
}

// archiveChatPage is GET /api/herdr/archive/chat?id=&before=&limit=: reads
// an archived chat's transcript from disk, read-only.
func (s *Service) archiveChatPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, t, sessionID, ok := s.archiveTranscript(w, r)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		return nil
	}
	h := s.Runtime.o.Home
	if h == "" {
		h = home()
	}
	if h == "" {
		return archiveReadFailed(w, r, errors.New("no home folder"))
	}
	if t.Format == herdrtranscript.Agy {
		if _, err := t.AgyIndexed(herdrtranscript.AgyIndexEntry(t.Path), nil); err != nil {
			return archiveReadFailed(w, r, err)
		}
	}
	page, err := t.ReadBefore(beforeOf(q), clampInt(q, "limit", 60, 1, 400))
	if err != nil {
		return archiveReadFailed(w, r, err)
	}
	if t.Format == herdrtranscript.Claude {
		if _, err := herdrtranscript.SettleBackgroundSubagents(t.Path, page.Items, s.clock()); err != nil {
			return archiveReadFailed(w, r, err)
		}
	}
	settings, err := t.AgentSettings()
	if err != nil {
		return archiveReadFailed(w, r, err)
	}
	if sessionID, err = branchSession(t, sessionID); err != nil {
		return archiveReadFailed(w, r, err)
	}
	httpx.JSON(w, r, http.StatusOK, obj(
		"session_id", sessionID,
		"page", page.JS(),
		"settings", settings.JS(nil),
		"home", h,
		"file", t.Path,
	))
	return nil
}

// archiveSubagentPage is GET /api/herdr/archive/subagent?id=&tool=&before=&limit=.
func (s *Service) archiveSubagentPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, t, _, ok := s.archiveTranscript(w, r)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		return nil
	}
	pi := t.Format == herdrtranscript.Pi
	find := herdrtranscript.FindClaudeSubagent
	if pi {
		find = herdrtranscript.FindPiSubagent
	}
	agent, err := find(t.Path, q["tool"])
	if err != nil {
		return archiveReadFailed(w, r, err)
	}
	if agent == nil {
		httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", "subagent_not_found", "message", "no transcript for this subagent")))
		return nil
	}
	sub := &herdrtranscript.Transcript{Path: agent.File, Sidechain: true, Images: s.chat.images}
	if pi {
		sub = &herdrtranscript.Transcript{Path: agent.File, Format: herdrtranscript.Pi, Images: s.chat.images}
	}
	page, err := sub.ReadBefore(beforeOf(q), clampInt(q, "limit", 200, 1, 400))
	if err != nil {
		return archiveReadFailed(w, r, err)
	}
	httpx.JSON(w, r, http.StatusOK, obj("agent", agent.JS(), "page", page.JS()))
	return nil
}

func (s *Service) archiveReopen(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	rt := s.Runtime
	id, _ := b.Val("id").(string)
	chat := rt.findArchived(id)
	if chat == nil {
		rpcError(w, r, http.StatusNotFound, "not_found", "no such archived chat")
		return nil
	}
	agent := jsonx.ToString(chat.Val("agent"))
	if !isResumable(agent) {
		rpcError(w, r, http.StatusOK, "unsupported_agent", agent+" can't be opened again")
		return nil
	}
	if !rt.EnsureOnline() {
		s.runtimeOffline(w, r)
		return nil
	}
	where, _ := firstTruthy(chat.Val("cwd"), chat.Val("folder"), "").(string)
	h := s.session(r)
	snapV, err := h.snapshot()
	if err != nil {
		return runtimeFailed(w, r, err)
	}
	snap, ok := parseSnap(snapV)
	if !ok {
		return httpx.ErrDefer
	}
	wid, _ := chat.Val("workspace_id").(string)
	ws, ok := homeWorkspace(snap, wid, where)
	if !ok {
		return httpx.ErrDefer
	}
	workspace := ""
	if ws != nil {
		workspace = ws.id
	} else if l, isStr := chat.Val("workspace").(string); isStr {
		workspace = l
	}
	var flags []string
	for _, a := range asAnyList(chat.Val("args")) {
		if str, isStr := a.(string); isStr {
			flags = append(flags, str)
		}
	}
	title, _ := chat.Val("tab").(string)
	session, _ := chat.Val("session").(string)
	result, err := h.sendTask(taskRequest{
		workspace:    workspace,
		cwd:          where,
		agent:        agent,
		title:        title,
		args:         resumeArgs(agent, flags, session),
		newWorkspace: true,
	})
	if err != nil {
		return runtimeFailed(w, r, err)
	}
	if IsPastID(jsonx.ToString(chat.Val("id"))) {
		rt.NotePastReopened(chat)
	} else {
		rt.Archive.Remove(jsonx.ToString(chat.Val("id")))
	}
	rt.ArchiveChanged()
	rt.Use.Used(result.pane)
	out := obj("ok", true, "id", chat.Val("id"), "pane_id", result.pane)
	if result.tabID != nil {
		out.Set("tab_id", *result.tabID)
	}
	out.Set("workspace_id", result.wsID)
	out.Set("workspace", result.ws)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func (s *Service) archiveForget(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, obj("ok", s.Runtime.ForgetArchived(router.Param(r, "id"))))
	return nil
}

func (s *Service) sleepingList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	panes := []any{}
	for _, p := range s.Runtime.Sleep.List() {
		if jsonx.Truthy(p.Val("asleep")) {
			panes = append(panes, p)
		}
	}
	httpx.JSON(w, r, http.StatusOK, obj("panes", panes))
	return nil
}

// paneAction is POST /api/herdr/sleep and /api/herdr/wake: {pane}, then
// {ok: true} once act is done.
func (s *Service) paneAction(act func(pane string) error) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		b, ok := b88Body(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		pane := trimmedStr(b.Val("pane"))
		if pane == "" {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane}")
			return nil
		}
		if err := act(pane); err != nil {
			return runtimeFailed(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, obj("ok", true))
		return nil
	}
}
