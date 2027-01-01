package herdr

// POST /api/herdr/launch: a new chat's first message, from the phone, made
// here from start to end. The phone used to drive it one call at a time
// (tab.create, agent.start until the shell is up, agent.prompt until the
// agent takes it), so a phone that went to its Home Screen, or lost its
// link, in the seconds Claude takes to start left a tab with no agent, or
// an agent that never got the message, and a page that said it failed.
// Now the phone asks once, under an id of its own; the computer runs the
// steps whatever happens to the phone, and the same id asked again is
// answered with how the run is going, or how it ended. Steps go out as
// worktree_progress under that id, as a worktree's do.
//
// The steps are the phone's (AgentsModel.newAgentTabAndPrompt), each the
// call POST /api/herdr/rpc makes (s.RPC). Mirrors launch.ts.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// launchWait is how long a POST waits for its run before answering
	// "running": under the phone's 30 s request timeout.
	launchWait = 20 * time.Second
	// launchKeep is how long an ended run's answer is kept for a phone
	// that comes back.
	launchKeep = 12 * time.Hour
	// launchPromptSettle is the phone's promptSettle: how long an agent
	// still starting is waited on before the message is pasted in.
	launchPromptSettle = 30 * time.Second
)

type launchRun struct {
	done chan struct{}
	at   time.Time // when it ended

	pane        string
	promptError string
	// typed: the message is in the agent's box, so the phone does not
	// hand it back to be sent again.
	typed bool
	// failure: no tab was made ({code, message}).
	failure *jsonx.Object
}

type launchState struct {
	mu   sync.Mutex
	runs map[string]*launchRun

	launchRPC     func(method string, params *jsonx.Object) (any, *RPCError) // tests
	launchNote    func(msg *jsonx.Object)                                    // tests
	launchWaitFor time.Duration                                              // tests
	launchSettle  time.Duration                                              // tests
	launchBoxWait time.Duration                                              // tests
}

type launchReq struct {
	id, workspace, cwd, agent, agentName, account, prompt string
	worktree                                     bool
	args                                         []string
	permissionMode                               string
	group                                        *ThreadGroup
}
// launchCall is one call as POST /api/herdr/rpc makes it: its result, or
// herdr's error (code, message), or the bridge's.
func (s *Service) launchCall(method string, params *jsonx.Object) (any, *RPCError) {
	if s.launches.launchRPC != nil {
		return s.launches.launchRPC(method, params)
	}
	// Not the request's context: the run outlives the phone's POST.
	a, found, err := s.RPC(context.Background(), method, params, true)
	if err != nil || !found || a == nil {
		msg := "Alma's server could not reach herdr"
		if err != nil {
			msg = err.Error()
		}
		return nil, &RPCError{Code: "herdr_unavailable", Message: msg}
	}
	v, perr := jsonx.Parse([]byte(a.Body))
	o, ok := jsonx.AsObject(v)
	if perr != nil || !ok {
		return nil, &RPCError{Code: "herdr_unavailable", Message: "herdr answered with HTTP " + jsonx.FormatNumber(float64(a.Status))}
	}
	if e, ok := jsonx.AsObject(o.Val("error")); ok {
		code, _ := e.Val("code").(string)
		msg, _ := e.Val("message").(string)
		return nil, &RPCError{Code: code, Message: msg}
	}
	return o.Val("result"), nil
}

func (s *Service) launchNotify(msg *jsonx.Object) {
	if s.launches.launchNote != nil {
		s.launches.launchNote(msg)
		return
	}
	if s.Runtime != nil && s.Runtime.Hub != nil {
		s.Runtime.Hub.Notify(msg)
	}
}

func (s *Service) launchSleep(d time.Duration) {
	s.pause(int(d / time.Millisecond))
}

// launchRoute is POST /api/herdr/launch {id, workspace_id, cwd?,
// worktree?, agent?, agent_name?, account?, args?, prompt}.
func (s *Service) launchRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		rpcError(w, r, 400, "bad_request", "expected a JSON object")
		return nil
	}
	req := launchReq{
		id:        trimmedStr(b.Val("id")),
		workspace: trimmedStr(b.Val("workspace_id")),
		cwd:       trimmedStr(b.Val("cwd")),
		agent:     trimmedStr(b.Val("agent")),
		agentName: trimmedStr(b.Val("agent_name")),
		account:   trimmedStr(b.Val("account")),
		worktree:  b.Val("worktree") == true,
		args:      taskArgs(b.Val("args")),
	}
	if rawPerm, has := b.Get("permission_mode"); has && rawPerm != nil {
		rawStr, _ := rawPerm.(string)
		req.permissionMode = ParsePermissionMode(rawStr)
		if req.permissionMode == "" {
			rpcError(w, r, 400, "bad_request", "permission_mode must be ask or bypass")
			return nil
		}
	}
	if g, ok := parseThreadGroupObj(b.Val("group")); ok {
		req.group = &g
	}
	req.prompt, _ = b.Val("prompt").(string)
	if req.id == "" || utf8.RuneCountInString(req.id) > 64 || req.workspace == "" {
		rpcError(w, r, 400, "bad_request", "expected {id, workspace_id, prompt}")
		return nil
	}
	if req.agent != "" && !slices.Contains(taskAgents, req.agent) {
		rpcError(w, r, 400, "bad_request", "agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy")
		return nil
	}
	if req.agentName == "" {
		req.agentName = req.agent
	}
	s.launches.mu.Lock()
	if s.launches.runs == nil {
		s.launches.runs = map[string]*launchRun{}
	}
	now := time.Now()
	for k, run := range s.launches.runs {
		if !run.at.IsZero() && now.Sub(run.at) > launchKeep {
			delete(s.launches.runs, k)
		}
	}
	run := s.launches.runs[req.id]
	if run == nil {
		run = &launchRun{done: make(chan struct{})}
		s.launches.runs[req.id] = run
		go s.runLaunch(run, req)
	}
	s.launches.mu.Unlock()

	wait := launchWait
	if s.launches.launchWaitFor > 0 {
		wait = s.launches.launchWaitFor
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-run.done:
	case <-t.C:
	case <-r.Context().Done():
		return nil // the phone is gone; the run goes on
	}
	httpx.JSON(w, r, 200, s.launchAnswer(run))
	return nil
}

func (s *Service) launchAnswer(run *launchRun) *jsonx.Object {
	s.launches.mu.Lock()
	defer s.launches.mu.Unlock()
	if run.at.IsZero() {
		return obj("state", "running")
	}
	if run.failure != nil {
		return obj("state", "failed", "error", run.failure)
	}
	o := obj("state", "done")
	if run.pane != "" {
		o.Set("pane_id", run.pane)
	}
	if run.promptError != "" {
		o.Set("prompt_error", run.promptError)
		o.Set("typed", run.typed)
	}
	return o
}

func (s *Service) runLaunch(run *launchRun, req launchReq) {
	pane, promptError, typed, failure := s.launchSteps(req)
	s.launches.mu.Lock()
	run.pane, run.promptError, run.typed, run.failure = pane, promptError, typed, failure
	run.at = time.Now()
	s.launches.mu.Unlock()
	close(run.done)
}

func (s *Service) launchSteps(req launchReq) (pane, promptError string, typed bool, failure *jsonx.Object) {
	say := func(step, detail string) {
		s.launchNotify(obj("type", "worktree_progress", "id", req.id, "step", step, "detail", detail))
	}
	p := obj("workspace_id", req.workspace, "focus", false)
	if req.cwd != "" {
		p.Set("cwd", req.cwd)
	}
	if req.worktree {
		// The worktree's own steps go out under the same id.
		p.Set("worktree", obj("progress", req.id))
	} else {
		say("open", "")
	}
	made, e := s.launchCall("tab.create", p)
	if e != nil {
		return "", "", false, obj("code", e.Code, "message", e.Message)
	}
	pane, _ = firstPaneID(made)
	if pane == "" {
		return "", "", false, nil
	}
	if req.group != nil && s.GroupsChanged != nil {
		if tid, ok := firstTabID(made); ok && tid != "" {
			s.setTabGroup(tid, req.group)
		}
	}
	target := pane
	if req.agent != "" {
		say("agent", req.agentName)
		args := req.args
		if req.permissionMode != "" {
			args = ApplyPermissionMode(req.agent, args, req.permissionMode)
		} else if s.skipPermissions(context.Background()) {
			args = withSkipPermissions(req.agent, args)
		}
		if req.agent == "pi" && req.permissionMode != "" {
			WritePiPermissionMode("", pane, req.permissionMode)
		}
		name, err := s.launchStart(pane, req.agent, req.account, args, req.permissionMode)
		if err != "" {
			promptError = err
		} else if name != "" {
			target = name
		}
	}
	if promptError == "" && req.prompt != "" {
		say("send", "")
		if req.agent == "agy" && s.launchInputBox(pane) {
			promptError = AgentAsksFirst
		} else {
			promptError, typed = s.launchPrompt(pane, target, req.prompt)
		}
	}
	return pane, promptError, typed, nil
}

// launchStart is the phone's startAndWait(fallbackOnTimeout: false): herdr
// refuses agent.start while the new shell still reads its rc, so it is
// asked again until the prompt is up. A herdr without agent.start gets the
// command typed, and the message stays with the phone.
func (s *Service) launchStart(pane, agent, account string, args []string, permMode string) (name, failed string) {
	name = agent + "-" + s.randHex()
	p := obj("name", name, "kind", agent, "pane_id", pane)
	if len(args) > 0 {
		p.Set("args", strs(args))
	}
	if permMode != "" && SupportsPermissionMode(agent) {
		p.Set("permission_mode", permMode)
	}
	if account != "" {
		p.Set("account", account)
	}
	var last *RPCError
	for attempt := 0; attempt < 60; attempt++ {
		_, e := s.launchCall("agent.start", p)
		if e == nil {
			return name, ""
		}
		shellNotReady := strings.Contains(e.Message, "not an available shell")
		if shellNotReady && attempt < 59 {
			last = e
			s.launchSleep(500 * time.Millisecond)
			continue
		}
		if launchLacksMethod(e) || (shellNotReady && !strings.Contains(e.Message, "the shell asks")) {
			last = e
			break
		}
		return "", e.Message
	}
	if last == nil {
		return "", ""
	}
	if launchLacksMethod(last) {
		// Without agent.start nobody can tell when the agent is up: the
		// tab opens with the message left to send.
		_, _ = s.launchCall("pane.send_text", obj("pane_id", pane, "text", commandLine(agent, args)))
		_, _ = s.launchCall("pane.send_keys", obj("pane_id", pane, "keys", keysOf("enter")))
	}
	return "", last.Message
}

func launchLacksMethod(e *RPCError) bool {
	return strings.Contains(e.Message, "unknown variant") || strings.Contains(e.Message, "not available from the phone")
}

// launchInputBox waits for agy's input box in the pane. agy drops what is
// typed before its TUI is up, and nothing else holds the message back
// until then: herdr counts agy as started once the process runs, and
// agent.prompt's wait for quiet output counts from the shell's start, so
// in a shell open a while it doesn't wait at all (Discord: Cerk). No box
// by the end of the wait: the message goes anyway.
//
// asks: a dialog stands in the box's place on two reads in a row (agy's
// "Do you trust the contents of this project?" in a folder new to it).
// The message is held then: herdr-core refuses it while agy waits ("t30 is
// blocked (permission)"), and typed in it would answer the question
// (Discord: HuanCheng Bai).
func (s *Service) launchInputBox(pane string) (asks bool) {
	return waitInputBox(func() (any, bool) {
		r, e := s.launchCall("pane.read", obj("pane_id", pane, "source", "visible", "format", "text"))
		return r, e == nil
	}, s.launchSleep, s.inputBoxWait())
}

func (s *Service) inputBoxWait() time.Duration {
	if s.launches.launchBoxWait > 0 {
		return s.launches.launchBoxWait
	}
	return 15 * time.Second
}

// waitInputBox is launchInputBox over any way to read the pane.
func waitInputBox(read func() (any, bool), sleep func(time.Duration), wait time.Duration) (asks bool) {
	const poll = 150 * time.Millisecond
	seen := 0
	for i := time.Duration(0); i < wait/poll; i++ {
		if r, ok := read(); ok {
			if text, ok := paneReadText(r); ok {
				if InputBoxShows(text) {
					return false
				}
				if DialogShows(text) {
					if seen++; seen >= 2 {
						return true
					}
				} else {
					seen = 0
				}
			}
		}
		sleep(poll)
	}
	return false
}

// AgentAsksFirst is the launch's prompt_error, and the restart's error, when
// the agent asks the person something before it takes a message
// (launchInputBox).
const AgentAsksFirst = "Antigravity asks something before it starts. Answer it, then send your message."

// launchPrompt is the phone's promptStarted: agent.prompt, asked again
// while the agent is still starting; one herdr never calls ready gets it
// pasted in and Enter pressed. typed: it is in the agent's box, but Enter
// may not have reached it.
func (s *Service) launchPrompt(pane, target, text string) (failed string, typed bool) {
	deadline := time.Now().Add(launchPromptSettle)
	if s.launches.launchSettle > 0 {
		deadline = time.Now().Add(s.launches.launchSettle)
	}
	for {
		_, e := s.launchCall("agent.prompt", obj("target", target, "text", text))
		if e == nil {
			return "", false
		}
		warming := e.Code == "agent_not_ready" || ((e.Code == "unavailable" || e.Code == "") && strings.Contains(e.Message, "still starting"))
		if warming && time.Now().Before(deadline) {
			s.launchSleep(500 * time.Millisecond)
			continue
		}
		if warming || notActiveAgent.MatchString(e.Message) {
			if _, e := s.launchCall("pane.send_text", obj("pane_id", pane, "text", "\x1b[200~"+PlainPrompt(text)+"\x1b[201~")); e != nil {
				return e.Message, false
			}
			s.launchSleep(150 * time.Millisecond)
			if _, e := s.launchCall("pane.send_keys", obj("pane_id", pane, "keys", keysOf("enter"))); e != nil {
				return e.Message, true
			}
			return "", false
		}
		return e.Message, false
	}
}
