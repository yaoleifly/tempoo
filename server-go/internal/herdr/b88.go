package herdr

// B88: GET /api/herdr/info and /api/herdr/workspaces, PUT and DELETE
// /api/herdr/live-activity, POST /api/herdr/task, /follow, /answer and
// /restart-agent. The routes run here: their checks, the task's steps
// (sendTask, task.go), the answer's keys (parsePrompt and answerSteps,
// prompt.go), the restart's sequence (restartAgent, restart.go) and the
// answers. Node's herdr service keeps only its own state, one bridge op at
// a time (Hub, electron/go-b88-bridge.ts): the hub's online state and
// snapshot, a hub call, the kick, the followed chats, the conversation
// options and the Live Activity registration.
//
// Before anything is written (a hub call that is not a read, a watch, the
// Live Activity), a request the port can't match defers to Node: a body or
// answer with a \uD8xx–\uDFxx escape, a snapshot or answer shape task.ts
// would read differently, a lowering Go does differently, a screen whose
// graphemes this port doesn't split as Intl.Segmenter does, an unreachable
// bridge. After a write it answers 502 herdr_unavailable instead: a task
// must not be typed twice. Screens and snapshots read after a write are
// taken as they are.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"math"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Hub is one op on Node's herdr service (nodebridge.Client.HerdrB88):
// found is false before Node registered the herdr routes.
type Hub func(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, bool, error)

var (
	// errHubDefer: nothing was written yet; Node serves the request.
	errHubDefer = errors.New("herdr: defer to Node")
	// errHubGone: the bridge failed after a write.
	errHubGone = errors.New("herdr: Node's herdr service is unreachable")
	// errHubSlow: a status read ran past its deadline (readSession). Node
	// is stalled, so deferring to it would hang the request the same way.
	errHubSlow = errors.New("herdr: Node's herdr service did not answer in time")
)

// statusReadDeadline bounds GET /api/herdr/info and /api/herdr/setup: past
// it they answer 503 herdr_unverified rather than hold the client with
// nothing (alma-releases#794: both hung past a 12 s client deadline while
// Herdr Core was up). info's ping has 3 s of its own; a var for tests.
var statusReadDeadline = 8 * time.Second

// hubError is an error thrown in Node (svc.call) or by the ported code:
// rpc for a HerdrRpcError, message is err.message, text String(err).
type hubError struct {
	rpc     bool
	code    any
	message string
	text    string
}

func (e *hubError) Error() string { return e.text }

func (e *hubError) isCode(c string) bool { return e.rpc && e.code == c }

func rpcErr(code, msg string) *hubError {
	return &hubError{rpc: true, code: code, message: msg, text: "Error: " + msg}
}

// jsError is a TypeError and the like, as String(err) has it.
func jsError(text string) *hubError {
	msg := text
	if k := strings.Index(text, ": "); k >= 0 {
		msg = text[k+2:]
	}
	return &hubError{message: msg, text: text}
}

// notSent is a bridge error from before the request left.
func notSent(err error) bool {
	var op *net.OpError
	return (errors.As(err, &op) && op.Op == "dial") || strings.Contains(err.Error(), "Node server is not running")
}

func isReadMethod(m string) bool {
	return m == "ping" || m == "pane.read" || m == "pane.process_info" || readMethod.MatchString(m)
}

type hubSession struct {
	s     *Service
	ctx   context.Context
	wrote bool
}

func (s *Service) session(r *http.Request) *hubSession {
	return &hubSession{s: s, ctx: context.WithoutCancel(r.Context())}
}

// readSession is a session for a status read: every op shares one
// deadline, and one past it is errHubSlow. cancel releases it.
func (s *Service) readSession(r *http.Request) (*hubSession, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), statusReadDeadline)
	return &hubSession{s: s, ctx: ctx}, cancel
}

func (h *hubSession) op(op string, args *jsonx.Object, write bool) (*jsonx.Object, error) {
	o, found, err := h.s.Hub(h.ctx, op, args)
	if err != nil && !write && errors.Is(h.ctx.Err(), context.DeadlineExceeded) {
		return nil, errHubSlow
	}
	if err != nil {
		if !h.wrote && (!write || notSent(err)) {
			return nil, errHubDefer
		}
		h.wrote = h.wrote || write
		return nil, errHubGone
	}
	if !found {
		if !h.wrote {
			return nil, errHubDefer
		}
		return nil, errHubGone
	}
	if write {
		h.wrote = true
	}
	return o, nil
}

// parseText is a value Node sent as JSON text; ok is false for one with a
// lone surrogate.
func parseText(t string) (any, bool) {
	if hasSurrogateEscape([]byte(t)) {
		return nil, false
	}
	v, err := jsonx.Parse([]byte(t))
	if err != nil {
		return nil, false
	}
	return v, true
}

// call is svc.call(method, params, timeoutMs); timeout 0 leaves Node's
// default. has is false for an undefined answer.
func (h *hubSession) call(method string, params *jsonx.Object, timeout int) (any, bool, error) {
	a := jsonx.NewObject()
	a.Set("method", method)
	a.Set("params", params)
	if timeout > 0 {
		a.Set("timeoutMs", float64(timeout))
	}
	o, err := h.op("call", a, !isReadMethod(method))
	if err != nil {
		return nil, false, err
	}
	if e, ok := jsonx.AsObject(o.Val("error")); ok {
		he := &hubError{code: e.Val("code")}
		he.rpc, _ = e.Val("rpc").(bool)
		he.message, _ = e.Val("message").(string)
		he.text, _ = e.Val("text").(string)
		return nil, false, he
	}
	t, has := o.Val("result").(string)
	if !has {
		return nil, false, nil
	}
	v, ok := parseText(t)
	if !ok {
		if !h.wrote {
			return nil, false, errHubDefer
		}
		v, _ = jsonx.Parse([]byte(t))
	}
	return v, true, nil
}

// kick is svc.hub.kick(): a poll of the hub, so its failure is nobody's.
func (h *hubSession) kick() {
	if _, _, err := h.s.Hub(h.ctx, "kick", nil); err != nil {
		log.Printf("[herdr] kick: %v", err)
	}
}

// markRestarting is the restarting op: Node's svc.restarting add or
// delete. An older Node answers it 400; nothing else depends on it.
func (h *hubSession) markRestarting(pane string, on bool) {
	args := jsonx.NewObject()
	args.Set("pane", pane)
	args.Set("on", on)
	if _, _, err := h.s.Hub(h.ctx, "restarting", args); err != nil {
		log.Printf("[herdr] restarting %s: %v", pane, err)
	}
}

func (h *hubSession) snapshot() (any, error) {
	o, err := h.op("snapshot", nil, false)
	if err != nil {
		return nil, err
	}
	return h.snapText(o)
}

func (h *hubSession) snapText(o *jsonx.Object) (any, error) {
	t, _ := o.Val("snapshot").(string)
	v, ok := parseText(t)
	if !ok {
		if !h.wrote {
			return nil, errHubDefer
		}
		v, _ = jsonx.Parse([]byte(t))
	}
	return v, nil
}

type hubState struct {
	online   bool
	why      *string
	snapshot any
	followed []string
	host     any
}

func (h *hubSession) state(snapshot, followed, host bool) (*hubState, error) {
	a := jsonx.NewObject()
	if snapshot {
		a.Set("snapshot", true)
	}
	if followed {
		a.Set("followed", true)
	}
	if host {
		a.Set("host", true)
	}
	o, err := h.op("state", a, false)
	if err != nil {
		return nil, err
	}
	st := &hubState{host: o.Val("host")}
	st.online, _ = o.Val("online").(bool)
	if w, ok := o.Val("why").(string); ok {
		st.why = &w
	}
	if snapshot {
		if st.snapshot, err = h.snapText(o); err != nil {
			return nil, err
		}
	}
	if followed {
		fs, _ := o.Val("followed").([]any)
		for _, f := range fs {
			s, ok := f.(string)
			if !ok {
				return nil, errHubDefer
			}
			st.followed = append(st.followed, s)
		}
	}
	return st, nil
}

type followerInfo struct {
	stops        bool
	follower     string
	botID        string
	roomThreadID string
}

// follower is who follows thread's chats: stops says chats are followed at
// all (onTaskStopped); follower "" is null.
func (h *hubSession) follower(thread string) (followerInfo, error) {
	a := jsonx.NewObject()
	a.Set("thread", thread)
	o, err := h.op("follower", a, false)
	if err != nil {
		return followerInfo{}, err
	}
	var fi followerInfo
	fi.stops, _ = o.Val("stops").(bool)
	switch f := o.Val("follower").(type) {
	case nil:
	case string:
		fi.follower = f
	default:
		return followerInfo{}, errHubDefer
	}
	if b, ok := o.Val("botId").(string); ok {
		fi.botID = b
	}
	if r, ok := o.Val("roomThreadId").(string); ok {
		fi.roomThreadID = r
	}
	return fi, nil
}

type taskWatch struct {
	pane, thread, task, workspace, workspaceID, agent string
	botID, roomThreadID, account                      string
	opts                                              watchOptions // G141: the follow's
}

func (h *hubSession) watch(w taskWatch) error {
	o := jsonx.NewObject()
	o.Set("paneId", w.pane)
	o.Set("threadId", w.thread)
	o.Set("task", w.task)
	o.Set("workspace", w.workspace)
	o.Set("workspaceId", w.workspaceID)
	o.Set("agent", w.agent)
	if w.botID != "" {
		o.Set("botId", w.botID)
	}
	if w.roomThreadID != "" {
		o.Set("roomThreadId", w.roomThreadID)
	}
	if w.account != "" {
		o.Set("account", w.account)
	}
	if w.opts.hasNudge {
		o.Set("nudgeMs", w.opts.nudgeMs)
	}
	if w.opts.hasMax {
		o.Set("maxNudges", w.opts.maxNudges)
	}
	if w.opts.projectID != "" {
		o.Set("projectId", w.opts.projectID)
	}
	a := jsonx.NewObject()
	a.Set("watch", o)
	_, err := h.op("watch", a, true)
	return err
}

// hubFailed answers an error from the hub session, or says to defer.
func hubFailed(w http.ResponseWriter, r *http.Request, err error) error {
	switch {
	case errors.Is(err, errHubDefer):
		return httpx.ErrDefer
	case errors.Is(err, errHubGone):
		rpcError(w, r, 502, "herdr_unavailable", "Alma's server could not reach herdr")
		return nil
	case errors.Is(err, errHubSlow):
		// Not "offline": nobody could tell. Clients retry a 5xx.
		rpcError(w, r, http.StatusServiceUnavailable, "herdr_unverified", "Alma couldn't check on herdr in time")
		return nil
	}
	var he *hubError
	if !errors.As(err, &he) {
		rpcError(w, r, 502, "herdr_unavailable", err.Error())
		return nil
	}
	var code any = "herdr_unavailable"
	msg := he.text
	if he.rpc {
		code, msg = he.code, he.message
	}
	status := 200
	if code == "herdr_unavailable" {
		status = 502
	}
	e := jsonx.NewObject()
	e.Set("code", code)
	e.Set("message", msg)
	o := jsonx.NewObject()
	o.Set("error", e)
	httpx.JSON(w, r, status, o)
	return nil
}

// body is req.body as the routes read it: {} for none, ok false for a body
// to defer.
func b88Body(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	if len(body) == 0 && !over {
		return jsonx.NewObject(), true
	}
	if hasSurrogateEscape(body) || !utf8.Valid(body) {
		return nil, false
	}
	return httpx.JSONBody(r, body, over)
}

func offline(w http.ResponseWriter, r *http.Request, st *hubState) {
	msg := "herdr is not running"
	if st.why != nil && *st.why != "" {
		msg = *st.why
	}
	rpcError(w, r, 502, "herdr_unavailable", msg)
}

func (s *Service) pause(ms int) {
	if s.sleep != nil {
		s.sleep(ms)
		return
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

// randHex is Math.random().toString(16).slice(2, 10).
func (s *Service) randHex() string {
	if s.randName != nil {
		return s.randName()
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) killGroup(group float64, sig string) {
	if s.kill != nil {
		s.kill(group, sig)
		return
	}
	if group != math.Trunc(group) || math.IsInf(group, 0) {
		return // process.kill throws, and restart.ts ignores it
	}
	_ = killProcessGroup(int(group), sig) // restart.ts ignores a failed kill
}

func (s *Service) registerB88(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/info", Group, false, s.info)
	r.Handle(http.MethodGet, "/api/herdr/workspaces", Group, false, s.workspaces)
	r.Handle(http.MethodPut, "/api/herdr/live-activity", Group, true, s.putLiveActivity)
	r.Handle(http.MethodDelete, "/api/herdr/live-activity", Group, false, s.deleteLiveActivity)
	r.Handle(http.MethodPost, "/api/herdr/task", Group, true, s.task)
	r.Handle(http.MethodPost, "/api/herdr/follow", Group, true, s.follow)
	r.Handle(http.MethodPost, "/api/herdr/handoff", Group, true, s.handoffRoute)
	r.Handle(http.MethodGet, "/api/herdr/failover-candidates", Group, false, s.failoverCandidatesRoute)
	r.Handle(http.MethodPost, "/api/herdr/answer", Group, true, s.answer)
	r.Handle(http.MethodPost, "/api/herdr/restart-agent", Group, true, s.restartAgentRoute)
	r.Handle(http.MethodPost, "/api/herdr/permission-mode", Group, true, s.permissionModeRoute)
	r.Handle(http.MethodPost, "/api/herdr/close", Group, true, s.closeChat)
	r.Handle(http.MethodPost, "/api/herdr/schedule-resume", Group, true, s.scheduleResumeRoute)
	r.Handle(http.MethodDelete, "/api/herdr/schedule-resume", Group, true, s.cancelScheduleResumeRoute)
	r.Handle(http.MethodPost, "/api/herdr/cancel-resume", Group, true, s.cancelScheduleResumeRoute)
	r.Handle(http.MethodPost, "/api/herdr/resume-now", Group, true, s.resumeNowRoute)
	r.Handle(http.MethodGet, "/api/herdr/scheduled-send", Group, false, s.getSchedSendRoute)
	r.Handle(http.MethodPut, "/api/herdr/scheduled-send", Group, true, s.putSchedSendRoute)
	r.Handle(http.MethodDelete, "/api/herdr/scheduled-send", Group, true, s.deleteSchedSendRoute)
}

// info is GET /api/herdr/info.
func (s *Service) info(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if o, ok := s.infoIdle(r.Context()); ok {
		httpx.JSON(w, r, 200, o)
		return nil
	}
	h, cancel := s.readSession(r)
	defer cancel()
	st, err := h.state(false, false, true)
	if err != nil {
		return hubFailed(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("online", st.online)
	o.Set("host", st.host)
	if !st.online && st.why != nil {
		o.Set("offline_reason", *st.why)
	}
	p := jsonx.NewObject()
	v, has, err := h.call("ping", p, 3000)
	var he *hubError
	switch {
	case errors.As(err, &he):
		o.Set("herdr_error", he.message)
	case err != nil:
		return hubFailed(w, r, err)
	case has:
		o.Set("herdr", v)
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

// workspaces is GET /api/herdr/workspaces.
func (s *Service) workspaces(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	h := s.session(r)
	st, err := h.state(true, true, false)
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !st.online {
		offline(w, r, st)
		return nil
	}
	snap, ok := parseSnap(st.snapshot)
	if !ok {
		return httpx.ErrDefer
	}
	followed := map[string]bool{}
	for _, p := range st.followed {
		followed[p] = true
	}
	out := []any{}
	for _, ws := range listWorkspaces(snap) {
		out = append(out, ws.json(followed))
	}
	o := jsonx.NewObject()
	o.Set("workspaces", out)
	httpx.JSON(w, r, 200, o)
	return nil
}

func isHexToken(t string) bool {
	if len(t) < 64 || len(t) > 200 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// putLiveActivity is PUT /api/herdr/live-activity: the phone's Live
// Activity push token.
func (s *Service) putLiveActivity(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	token, _ := b.Val("token").(string)
	token = asciiLower(token) // a token with anything else is no hex token either way
	if !isHexToken(token) {
		rpcError(w, r, 400, "bad_request", "token is required")
		return nil
	}
	env := "production"
	if b.Val("environment") == "development" {
		env = "development"
	}
	a := jsonx.NewObject()
	a.Set("token", token)
	a.Set("environment", env)
	if _, err := s.session(r).op("activity", a, true); err != nil {
		return hubFailed(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, 200, o)
	return nil
}

// deleteLiveActivity is DELETE /api/herdr/live-activity.
func (s *Service) deleteLiveActivity(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	a := jsonx.NewObject()
	if t, has := q["token"]; has {
		for i := 0; i < len(t); i++ {
			if t[i] >= 0x80 {
				return httpx.ErrDefer // toLowerCase beyond ASCII
			}
		}
		a.Set("token", asciiLower(t))
	}
	if _, err := s.session(r).op("activity-off", a, true); err != nil {
		return hubFailed(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, 200, o)
	return nil
}

// trimmedStr is task's str(): a string with something in it, trimmed.
func trimmedStr(v any) string {
	if s, ok := v.(string); ok {
		return jsTrim(s)
	}
	return ""
}

func followRefusal(thread, follower string) *jsonx.Object {
	e := jsonx.NewObject()
	switch {
	case thread == "":
		e.Set("code", "missing_thread")
		e.Set("message", "missing ALMA_THREAD_ID: this command was not run from an Alma conversation, so no conversation can follow the chat")
	case follower == "":
		e.Set("code", "not_followed")
		e.Set("message", "only the personal agent's conversations follow herdr chats (this is "+thread+")")
	default:
		return nil
	}
	return e
}

// taskAgents are the kinds a herdr tab can start (electron/herdr/installed-agents.ts
// HERDR_AGENT_KINDS), so `alma herdr new --agent omp` opens what the New Tab
// menu does (Discord: morosoph).
var taskAgents = []string{"claude", "codex", "pi", "omp", "amp", "opencode", "devin", "hermes", "agy", "grok", "codebuddy"}

// task is POST /api/herdr/task: a task for a herdr chat.
func (s *Service) task(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	agent := trimmedStr(b.Val("agent"))
	if agent != "" && !slices.Contains(taskAgents, agent) {
		rpcError(w, r, 400, "bad_request", "agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy")
		return nil
	}
	h := s.session(r)
	st, err := h.state(false, false, false)
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !st.online {
		offline(w, r, st)
		return nil
	}
	o, result, err := s.startTask(h, b, nil)
	if errors.Is(err, httpx.ErrDefer) {
		return err
	}
	if err != nil {
		return hubFailed(w, r, err)
	}
	// A chat opened for a task (not one opened empty, for the user) is
	// Alma's own: its agent quits soon after the task is over (spawned.go).
	if text, _ := b.Val("text").(string); !result.reused && jsTrim(text) != "" {
		s.markSpawned(result.pane)
	}
	// Put a newly opened tab in the requested group, or inherit the caller
	// pane's group so a captain spawning workers groups them automatically
	// (unless the caller opted out with no_group).
	if !result.reused && result.tabID != nil && *result.tabID != "" && s.GroupsChanged != nil {
		if g, ok := parseThreadGroupObj(b.Val("group")); ok {
			s.setTabGroup(*result.tabID, &g)
		} else if b.Val("no_group") != true {
			if caller := trimmedStr(b.Val("caller_pane")); caller != "" {
				if callerTab := s.tabIDForPane(caller); callerTab != "" {
					if cg, ok := s.tabGroupOf(callerTab); ok {
						s.setTabGroup(*result.tabID, &cg)
					}
				}
			}
		}
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

// startTask is startHerdrTask: the files the user sent with the turn, the
// chat continued or opened with the task, and its follower told (the task
// it follows is followTask when given). out is {result, line, followed,
// notFollowed}; err is the hub's, or httpx.ErrDefer for Node's.
func (s *Service) startTask(h *hubSession, b *jsonx.Object, followTask *string) (out *jsonx.Object, result *taskResult, err error) {
	text, _ := b.Val("text").(string)
	thread := trimmedStr(b.Val("thread_id"))
	if jsTrim(text) != "" && thread != "" {
		a := jsonx.NewObject()
		a.Set("thread", thread)
		if m := trimmedStr(b.Val("message_id")); m != "" {
			a.Set("message", m)
		}
		o, err := h.op("attachments", a, false)
		if err != nil {
			return nil, nil, err
		}
		if has, _ := o.Val("has").(bool); has {
			if msg, isErr := o.Get("error"); isErr {
				log.Printf("[herdr] task attachments: %v", jsonx.ToString(msg))
			} else {
				list, isArr, ok := parseAttachments(o.Val("attachments"))
				switch {
				case !ok:
					return nil, nil, httpx.ErrDefer
				case !isArr:
					log.Printf("[herdr] task attachments: attachments.filter is not a function")
				default:
					text = appendAttachmentPaths(text, list)
				}
			}
		}
	}
	agent := trimmedStr(b.Val("agent"))
	if agent == "" {
		agent = s.defaultAgent(h.ctx)
	}
	pane := normalizePaneRef(trimmedStr(b.Val("pane")))
	cwd := trimmedStr(b.Val("cwd"))
	args := taskArgs(b.Val("args"))
	effort := trimmedStr(b.Val("reasoningEffort"))
	if effort == "" {
		effort = trimmedStr(b.Val("reasoning_effort"))
	}
	if pane == "" && effort != "" {
		if extra := s.effortLaunchArgs(agent, cwd, effort, args); len(extra) > 0 {
			args = append(slices.Clone(args), extra...)
		}
	}
	callerWorkspace := trimmedStr(b.Val("caller_workspace"))
	if callerWorkspace == "" {
		callerWorkspace = trimmedStr(b.Val("callerWorkspace"))
	}
	callerPane := trimmedStr(b.Val("caller_pane"))
	if callerPane == "" {
		callerPane = trimmedStr(b.Val("callerPane"))
	}
	newWorkspace := b.Val("new_workspace") == true || b.Val("newWorkspace") == true
	worktreeBase := trimmedStr(b.Val("worktree_base"))
	if worktreeBase == "" {
		worktreeBase = trimmedStr(b.Val("worktreeBase"))
	}
	result, err = h.sendTask(taskRequest{
		text:            text,
		pane:            pane,
		workspace:       trimmedStr(b.Val("workspace")),
		cwd:             cwd,
		agent:           agent,
		title:           trimmedStr(b.Val("title")),
		args:            args,
		newWorkspace:    newWorkspace,
		worktree:        b.Val("worktree") == true,
		worktreeBase:    worktreeBase,
		account:         trimmedStr(b.Val("account")),
		env:             sanitizeAgentEnv(b.Val("env")),
		callerWorkspace: callerWorkspace,
		callerPane:      callerPane,
		parentPane:      normalizePaneRef(trimmedStr(b.Val("parent_pane"))),
	})
	if err != nil {
		return nil, nil, err
	}
	var fi followerInfo
	if jsTrim(text) != "" {
		if fi, err = h.follower(thread); err != nil {
			log.Printf("[herdr] task %s: who follows it: %v", result.pane, err)
			fi = followerInfo{}
		}
		if !fi.stops {
			fi.follower = ""
		}
	}
	stops, follower := fi.stops, fi.follower
	if follower != "" {
		task := text
		if followTask != nil {
			task = *followTask
		}
		err := h.watch(taskWatch{
			pane:         result.pane,
			thread:       follower,
			task:         task,
			workspace:    result.ws,
			workspaceID:  result.wsID,
			agent:        result.agent,
			botID:        fi.botID,
			roomThreadID: fi.roomThreadID,
			account:      trimmedStr(b.Val("account")),
		})
		if err != nil {
			log.Printf("[herdr] task %s: follow: %v", result.pane, err)
		}
	}
	h.kick()
	out = jsonx.NewObject()
	out.Set("result", result.json())
	out.Set("line", taskLine(result))
	out.Set("followed", follower != "")
	if jsTrim(text) != "" && stops {
		if nf := followRefusal(thread, follower); nf != nil {
			out.Set("notFollowed", nf)
		}
	}
	return out, result, nil
}

// taskArgs is b.args when it is a list of strings (nil otherwise).
func taskArgs(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	args := make([]string, 0, len(list))
	for _, a := range list {
		s, ok := a.(string)
		if !ok {
			return nil
		}
		args = append(args, s)
	}
	return args
}

// follow is POST /api/herdr/follow: follow a chat, or stop.
func (s *Service) follow(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := ""
	if p, ok := b.Val("pane").(string); ok {
		pane = normalizePaneRef(jsTrim(p))
	}
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane, task?, stop?, thread_id}")
		return nil
	}
	h := s.session(r)
	reply := func(followed bool) {
		o := jsonx.NewObject()
		o.Set("ok", true)
		o.Set("followed", followed)
		httpx.JSON(w, r, 200, o)
	}
	if b.Val("stop") == true {
		a := jsonx.NewObject()
		a.Set("pane", pane)
		if _, err := h.op("unwatch", a, true); err != nil {
			return hubFailed(w, r, err)
		}
		reply(false)
		return nil
	}
	thread, _ := b.Val("thread_id").(string)
	var fi followerInfo
	if thread != "" {
		got, err := h.follower(thread)
		if err != nil {
			return hubFailed(w, r, err)
		}
		if got.stops {
			fi = got
		}
	}
	follower := fi.follower
	if refusal := followRefusal(thread, follower); refusal != nil {
		o := jsonx.NewObject()
		o.Set("error", refusal)
		httpx.JSON(w, r, 200, o)
		return nil
	}
	task := ""
	if t, ok := b.Val("task").(string); ok {
		task = jsTrim(t)
	}
	if task == "" {
		rpcError(w, r, 400, "bad_request", "say what the chat is doing and what done means")
		return nil
	}
	raw, err := h.snapshot()
	if err != nil {
		return hubFailed(w, r, err)
	}
	snap, ok := parseSnap(raw)
	if !ok {
		return httpx.ErrDefer
	}
	var p *snapPane
	for i := range snap.panes {
		if snap.panes[i].id == pane {
			p = &snap.panes[i]
			break
		}
	}
	if p == nil {
		o := jsonx.NewObject()
		e := jsonx.NewObject()
		e.Set("code", "pane_not_found")
		e.Set("message", "no chat "+pane+"; see alma herdr chats")
		o.Set("error", e)
		httpx.JSON(w, r, 200, o)
		return nil
	}
	label := ""
	for _, ws := range snap.workspaces {
		if ws.id == p.workspace {
			label = ws.label
			break
		}
	}
	if label == "" {
		label = p.workspace
	}
	agent := p.agent
	if agent == "" {
		agent = "agent"
	}
	opts, refusal, err := followOptions(b, s.projectOf(r.Context())) // G141
	if err != nil {
		return httpx.ErrDefer
	}
	if refusal != nil {
		o := jsonx.NewObject()
		o.Set("error", refusal)
		httpx.JSON(w, r, 200, o)
		return nil
	}
	if err := h.watch(taskWatch{
		pane:         pane,
		thread:       follower,
		task:         task,
		workspace:    label,
		workspaceID:  p.workspace,
		agent:        agent,
		botID:        fi.botID,
		roomThreadID: fi.roomThreadID,
		opts:         opts,
	}); err != nil {
		return hubFailed(w, r, err)
	}
	reply(true)
	return nil
}

const writeInShut = "the write-in field did not open, so nothing was typed"

// screenShows waits a moment for words on the pane's screen.
func (s *Service) screenShows(h *hubSession, pane, words string) (bool, error) {
	for i := 0; i < 12; i++ {
		v, has, err := h.call("pane.read", paneRead(pane), 3000)
		if err != nil {
			return false, err
		}
		if has && v != nil {
			if screen, typeErr := readText(v); !typeErr && strings.Contains(screen, words) {
				return true, nil
			}
		}
		s.pause(150)
	}
	return false, nil
}

// readPrompt is answer's read(): the choice on the pane's screen. ok is
// false where answer's read() throws (no answer, a screen that is not a
// string); hard says the screen is one parsePrompt here may split
// differently.
func (h *hubSession) readPrompt(pane string) (p *pendingPrompt, ok, hard bool, err error) {
	v, has, err := h.call("pane.read", paneRead(pane), 3000)
	if err != nil {
		return nil, false, false, err
	}
	if !has || v == nil {
		return nil, false, false, nil
	}
	screen, typeErr := readText(v)
	if typeErr {
		return nil, false, false, nil
	}
	return parsePrompt(screen), true, strings.ContainsAny(screen, "│┃║") && promptHard(screen), nil
}

// answerOption is answer's option: a number, else parseInt of String(it).
// ok is false for what the port doesn't read as JavaScript does; n 0 is
// none (NaN, ±Infinity, nothing).
func answerOption(v any) (n float64, ok bool) {
	switch x := v.(type) {
	case float64:
		if x != math.Trunc(x) && !math.IsInf(x, 0) {
			return 0, false // options[i] of a fraction
		}
		return x, true
	case nil:
		return 0, true
	case bool:
		return 0, true
	case string:
		return jsParseInt(x), true
	}
	return 0, false
}

// jsParseInt is Number.parseInt(s, 10); 0 for NaN.
func jsParseInt(s string) float64 {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n := 0.0
	digits := 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return 0
	}
	n = jsonx.StringToNumber(s[:digits])
	if neg {
		n = -n
	}
	return n
}

// answer is POST /api/herdr/answer: the keys for a choice on a chat's
// screen.
func (s *Service) answer(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := ""
	if p, ok := b.Val("pane").(string); ok {
		pane = normalizePaneRef(jsTrim(p))
	}
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane, option?, text?, submit?}")
		return nil
	}
	h := s.session(r)
	st, err := h.state(false, false, false)
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !st.online {
		offline(w, r, st)
		return nil
	}
	opt, ok := answerOption(b.Val("option"))
	if !ok {
		return httpx.ErrDefer
	}
	prompt, ok, hard, err := h.readPrompt(pane)
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !ok || hard {
		return httpx.ErrDefer
	}
	if prompt == nil {
		e := jsonx.NewObject()
		e.Set("code", "no_prompt")
		e.Set("message", "no choice is waiting on "+pane+"'s screen; to answer what it asked in its reply, use alma herdr send")
		o := jsonx.NewObject()
		o.Set("error", e)
		httpx.JSON(w, r, 200, o)
		return nil
	}
	option := 0
	if opt >= 1 && opt <= float64(len(prompt.options)) {
		option = int(opt)
	}
	var text *string
	if t, ok := b.Val("text").(string); ok {
		text = &t
	}
	steps, why := answerSteps(prompt, option, text, b.Val("submit") == true)
	if why != "" {
		e := jsonx.NewObject()
		e.Set("code", "bad_answer")
		e.Set("message", why)
		o := jsonx.NewObject()
		o.Set("error", e)
		o.Set("prompt", prompt.json())
		httpx.JSON(w, r, 200, o)
		return nil
	}
	for _, st := range steps {
		if st.until != "" {
			open, err := s.screenShows(h, pane, st.until)
			if err != nil {
				return hubFailed(w, r, err)
			}
			if !open {
				e := jsonx.NewObject()
				e.Set("code", "bad_answer")
				e.Set("message", writeInShut)
				o := jsonx.NewObject()
				o.Set("error", e)
				o.Set("prompt", prompt.json())
				httpx.JSON(w, r, 200, o)
				return nil
			}
			continue
		}
		var err error
		switch {
		case st.isText:
			_, _, err = h.call("pane.send_text", paneParams(pane, "text", st.text), 0)
		case len(st.keys) > 0:
			_, _, err = h.call("pane.send_keys", paneParams(pane, "keys", keysOf(st.keys...)), 0)
		}
		if err != nil {
			return hubFailed(w, r, err)
		}
		s.pause(150)
	}
	s.pause(400)
	h.kick()
	o := jsonx.NewObject()
	o.Set("ok", true)
	if option > 0 {
		o.Set("chosen", prompt.options[option-1].label)
	} else {
		o.Set("chosen", nil)
	}
	next, ok, _, err := h.readPrompt(pane)
	if err != nil || !ok || next == nil {
		o.Set("next", nil)
	} else {
		o.Set("next", next.json())
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

type restartRun struct {
	done    chan struct{}
	session string
	err     error
}

// restartAgentRoute is POST /api/herdr/restart-agent; one restart per
// pane, and asking again while it runs gets the same answer.
func (s *Service) restartAgentRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	then := ""
	if t, ok := b.Val("then_prompt").(string); ok && jsTrim(t) != "" {
		then = t
	}
	fallbackAgent, _ := b.Val("agent").(string)
	fallbackSession, _ := b.Val("session_id").(string)
	permMode := ""
	if rawPerm, has := b.Get("permission_mode"); has && rawPerm != nil {
		rawStr, _ := rawPerm.(string)
		permMode = ParsePermissionMode(rawStr)
		if permMode == "" {
			rpcError(w, r, 400, "bad_request", "permission_mode must be ask or bypass")
			return nil
		}
	}
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane_id, then_prompt?}")
		return nil
	}
	s.restartMu.Lock()
	if s.restarting == nil {
		s.restarting = map[string]*restartRun{}
	}
	run := s.restarting[pane]
	if run == nil {
		run = &restartRun{done: make(chan struct{})}
		s.restarting[pane] = run
		h := s.session(r)
		go func() {
			// Node's watcher keeps the agent's exit for the restart, not
			// for noteAgentExits (svc.restarting).
			h.markRestarting(pane, true)
			if s.Runtime != nil {
				if s.Runtime.Sources != nil {
					s.Runtime.Sources.Readers.ClearPaneHealth(pane)
				}
				if s.Runtime.Sleep != nil {
					s.Runtime.SleepOf(pane).Wake(pane, -1)
				}
			}
			run.session, run.err = h.restartAgentWithOptions(pane, then, fallbackAgent, fallbackSession, permMode)
			if run.err == nil && permMode != "" && s.Runtime != nil {
				s.Runtime.SetPanePermHint(pane, permMode)
			}
			s.restartMu.Lock()
			delete(s.restarting, pane)
			s.restartMu.Unlock()
			h.markRestarting(pane, false)
			if !errors.Is(run.err, errHubDefer) {
				h.kick()
			}
			close(run.done)
		}()
	}
	s.restartMu.Unlock()
	<-run.done
	if run.err != nil {
		if !errors.Is(run.err, errHubDefer) {
			log.Printf("[herdr] restart %s failed: %v", pane, run.err)
		}
		return hubFailed(w, r, run.err)
	}
	res := jsonx.NewObject()
	res.Set("session_id", run.session)
	o := jsonx.NewObject()
	o.Set("result", res)
	httpx.JSON(w, r, 200, o)
	return nil
}

// permissionModeRoute is POST /api/herdr/permission-mode: switches a supported
// coding agent pane between "ask" (confirm actions) and "bypass" (skip all
// permission prompts). Sleeping panes update their stored launch args
// immediately; live panes restart on the same session with updated flags.
func (s *Service) permissionModeRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	rawMode, _ := b.Val("mode").(string)
	mode := ParsePermissionMode(rawMode)
	fallbackAgent, _ := b.Val("agent").(string)
	fallbackSession, _ := b.Val("session_id").(string)
	if fallbackSession == "" && s.Runtime != nil {
		fallbackSession = s.Runtime.SessionInSnapshot(pane)
	}
	if pane == "" || mode == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane_id, mode: \"ask\" | \"bypass\"}")
		return nil
	}
	if s.Runtime != nil && s.Runtime.Sleep != nil {
		updated, err := s.Runtime.SleepOf(pane).SetPermissionMode(pane, mode)
		if err != nil {
			return hubFailed(w, r, err)
		}
		if updated {
			s.Runtime.SetPanePermHint(pane, mode)
			if s.Runtime.Hub != nil {
				s.Runtime.Hub.Redecorate()
				s.Runtime.Hub.Kick()
			}
			res := jsonx.NewObject()
			res.Set("permission_mode", mode)
			res.Set("sleeping", true)
			o := jsonx.NewObject()
			o.Set("result", res)
			httpx.JSON(w, r, 200, o)
			return nil
		}
	}
	s.restartMu.Lock()
	if s.restarting == nil {
		s.restarting = map[string]*restartRun{}
	}
	run := s.restarting[pane]
	if run == nil {
		run = &restartRun{done: make(chan struct{})}
		s.restarting[pane] = run
		h := s.session(r)
		go func() {
			h.markRestarting(pane, true)
			if s.Runtime != nil && s.Runtime.Sources != nil {
				s.Runtime.Sources.Readers.ClearPaneHealth(pane)
			}
			run.session, run.err = h.restartAgentWithOptions(pane, "", fallbackAgent, fallbackSession, mode)
			if run.err == nil && s.Runtime != nil {
				s.Runtime.SetPanePermHint(pane, mode)
			}
			s.restartMu.Lock()
			delete(s.restarting, pane)
			s.restartMu.Unlock()
			h.markRestarting(pane, false)
			if !errors.Is(run.err, errHubDefer) {
				h.kick()
			}
			close(run.done)
		}()
	}
	s.restartMu.Unlock()
	<-run.done
	if run.err != nil {
		if !errors.Is(run.err, errHubDefer) {
			log.Printf("[herdr] permission-mode %s (%s) failed: %v", pane, mode, run.err)
		}
		return hubFailed(w, r, run.err)
	}
	res := jsonx.NewObject()
	res.Set("session_id", run.session)
	res.Set("permission_mode", mode)
	o := jsonx.NewObject()
	o.Set("result", res)
	httpx.JSON(w, r, 200, o)
	return nil
}

// scheduleResumeRoute is POST /api/herdr/schedule-resume: arms an auto-resume
// "Continue" send or manual snooze for a Herdr pane at send_at (Unix ms).
func (s *Service) scheduleResumeRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	sendAtF, hasSendAt := numAt(b, "send_at")
	if pane == "" || !hasSendAt || sendAtF <= 0 {
		rpcError(w, r, 400, "bad_request", "expected {pane_id, send_at, text?, reason?}")
		return nil
	}
	if s.Runtime == nil || s.Runtime.Resume == nil {
		return httpx.ErrDefer
	}
	reason, _ := b.Val("reason").(string)
	if reason != ResumeReasonManual {
		reason = ResumeReasonUsageLimit
	}
	text, _ := b.Val("text").(string)
	text = strings.TrimSpace(text)
	if text == "" && reason != ResumeReasonManual {
		text = "Continue"
	}
	info := s.Runtime.Resume.ScheduleWithOptions(pane, int64(sendAtF), text, ScheduleResumeOptions{
		Reason: reason,
	})
	o := jsonx.NewObject()
	o.Set("result", info.JSON())
	httpx.JSON(w, r, 200, o)
	return nil
}

// cancelScheduleResumeRoute is DELETE /api/herdr/schedule-resume?pane_id=...
// and POST /api/herdr/cancel-resume {pane_id}.
func (s *Service) cancelScheduleResumeRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	pane := ""
	if q, ok := query(r); ok {
		pane = q["pane_id"]
		if pane == "" {
			pane = q["pane"]
		}
	}
	if pane == "" && len(body) > 0 {
		if b, ok := b88Body(r, body, over); ok {
			pane, _ = b.Val("pane_id").(string)
		}
	}
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected ?pane_id= or {pane_id}")
		return nil
	}
	if s.Runtime == nil || s.Runtime.Resume == nil {
		return httpx.ErrDefer
	}
	cancelled := s.Runtime.Resume.Cancel(pane)
	o := jsonx.NewObject()
	o.Set("cancelled", cancelled)
	httpx.JSON(w, r, 200, o)
	return nil
}

// resumeNowRoute is POST /api/herdr/resume-now: cancels any scheduled snooze
// and immediately sends "Continue" (unless send: false for manual wake).
func (s *Service) resumeNowRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane_id, text?, send?}")
		return nil
	}
	if s.Runtime == nil || s.Runtime.Resume == nil {
		return httpx.ErrDefer
	}
	text, _ := b.Val("text").(string)
	text = strings.TrimSpace(text)
	sendPrompt := true
	if v, has := b.Get("send"); has && v == false {
		sendPrompt = false
	}
	had, err := s.Runtime.Resume.ResumeNow(pane, text, sendPrompt)
	if err != nil {
		return hubFailed(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("resumed", true)
	o.Set("had_schedule", had)
	httpx.JSON(w, r, 200, o)
	return nil
}

// b88State is the Service's state for the B88 routes.
type b88State struct {
	restartMu  sync.Mutex
	restarting map[string]*restartRun

	sleep    func(ms int)                    // tests
	randName func() string                   // tests
	kill     func(group float64, sig string) // tests
}
