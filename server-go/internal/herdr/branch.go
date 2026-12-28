package herdr

// POST /api/herdr/branch: fork a herdr chat into a new tab at a message
// boundary, leaving the original chat untouched. Mirrors index.ts branch.

import (
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Branch forks pane's session at message into a new tab in the same
// workspace and cwd. mode "after" (default) keeps turns through message
// (or the whole session when message is empty / the last turn); mode
// "before" cuts before user message and returns its text for the composer.
func (r *Runtime) Branch(pane, message, mode string) (*jsonx.Object, error) {
	p := r.PaneSession(pane)
	if p == nil {
		return nil, &RPCError{Code: "pane_not_found", Message: "no such pane"}
	}
	if r.Router.remoteAddress(pane) != "" {
		return nil, &RPCError{Code: "unsupported", Message: "chats on another computer can't be branched yet"}
	}
	agent, hasAgent := rewindAgent(p)
	if !hasAgent || !isResumable(agent) || agent == "agy" {
		name := "this agent"
		if hasAgent && agent != "" {
			name = agent
		}
		return nil, &RPCError{Code: "unsupported_agent", Message: name + " can't be branched"}
	}
	found := r.Transcripts.For(pane)
	if found.Code != "" {
		return nil, &RPCError{Code: found.Code, Message: "the chat has no session to branch"}
	}
	t := found.Reader(r.Images)
	if t == nil {
		return nil, errRewindDefer
	}
	points, err := RewindPoints(t)
	if err != nil {
		return nil, errRewindDefer
	}
	var cutBefore *RewindPoint
	fresh := false
	hasText := false
	text := ""
	if mode == "before" {
		idx := -1
		for i, pt := range points {
			if pt.ID == message {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, &RPCError{Code: "message_not_found", Message: "that message is not in the chat any more"}
		}
		text, hasText = points[idx].Text, true
		if idx == 0 {
			fresh = true
		} else {
			pt := points[idx]
			cutBefore = &pt
		}
	} else if message != "" {
		idx := -1
		for i, pt := range points {
			if pt.ID == message {
				idx = i
				break
			}
		}
		if idx >= 0 {
			if idx+1 < len(points) {
				pt := points[idx+1]
				cutBefore = &pt
			}
		} else {
			page, perr := t.ReadBefore(-1, math.MaxInt32)
			if perr != nil {
				return nil, errRewindDefer
			}
			pos := -1
			for i, it := range page.Items {
				if it.ID == message {
					pos = i
					break
				}
			}
			if pos < 0 {
				return nil, &RPCError{Code: "message_not_found", Message: "that message is not in the chat any more"}
			}
			for _, it := range page.Items[pos+1:] {
				if it.Kind == "user" && !it.Queued {
					for i := range points {
						if points[i].ID == it.ID {
							pt := points[i]
							cutBefore = &pt
							break
						}
					}
					break
				}
			}
		}
	}

	d := AgentDeps{Call: r.Calls.Call, Pause: r.Calls.pause, Kill: r.Calls.Kill, SessionOf: r.Calls.SessionOf}
	flags, liveCwd := LaunchOf(d, pane, agent)
	cwd := liveCwd
	if cwd == "" {
		cwd = rewindCwd(p)
	}
	wsID, _ := p.Val("workspace_id").(string)
	if wsID == "" {
		if got, err := r.Calls.Call("pane.get", obj("pane_id", pane), 5*time.Second); err == nil {
			if s, ok := routeField(got, "pane", "workspace_id").(string); ok {
				wsID = s
			}
		}
	}
	if wsID == "" {
		return nil, &RPCError{Code: "branch_failed", Message: "no workspace for this chat"}
	}

	file := t.Path
	now := time.UnixMilli(int64(r.o.Now()))
	var fork *Fork
	if !fresh {
		var f Fork
		switch t.Format {
		case herdrtranscript.Pi:
			if cutBefore != nil {
				f, err = ForkPi(file, cutBefore.ID, "", now)
			} else {
				f, err = ForkPiTail(file, "", now)
			}
		default:
			var cutAt int64
			if cutBefore != nil {
				cutAt = cutBefore.At
			} else {
				st, serr := os.Stat(file)
				if serr != nil {
					return nil, serr
				}
				cutAt = st.Size()
			}
			if t.Format == herdrtranscript.Codex {
				f, err = ForkCodex(file, cutAt, "", now)
			} else {
				f, err = ForkClaude(file, cutAt, "")
			}
		}
		if err != nil {
			return nil, err
		}
		fork = &f
		log.Printf("[herdr] branch %s: %s forked %s → %s", pane, agent, filepath.Base(file), filepath.Base(fork.File))
	}

	cleanup := func(newPane string) {
		if fork != nil {
			_ = os.Remove(fork.File)
		}
		if newPane != "" {
			_, _ = r.Calls.Call("pane.close", obj("pane_id", newPane), 5*time.Second)
		}
	}

	tp := obj("workspace_id", wsID, "focus", false)
	if cwd != "" {
		tp.Set("cwd", cwd)
	}
	made, err := r.Calls.Call("tab.create", tp, 15*time.Second)
	if err != nil {
		cleanup("")
		return nil, err
	}
	newPane, _ := firstPaneID(made)
	newTab, _ := firstTabID(made)
	if newPane == "" {
		cleanup("")
		return nil, &RPCError{Code: "branch_failed", Message: "could not open a new tab for the branch"}
	}

	launchedAt := r.o.Now()
	args := flags
	if fork != nil {
		args = resumeArgs(agent, flags, fork.Session)
	}
	start := obj("name", agent+"-"+r.Calls.randHex(), "kind", agent, "pane_id", newPane, "timeout_ms", float64(startTimeoutMS))
	if len(args) > 0 {
		start.Set("args", strs(args))
	}
	if x, ok := r.paneAccount(pane, p); ok {
		start.Set("account", x.ID)
	}
	var startErr error
	for attempt := 0; attempt < 30; attempt++ {
		_, startErr = r.Calls.Call("agent.start", start, (startTimeoutMS+10_000)*time.Millisecond)
		if startErr == nil {
			break
		}
		if attempt < 29 && notAvailableShell.MatchString(startErr.Error()) {
			r.Calls.pause(500)
			continue
		}
		break
	}
	if startErr != nil {
		cleanup(newPane)
		return nil, &RPCError{Code: "start_failed", Message: startErr.Error()}
	}
	if fork != nil {
		var report *jsonx.Object
		switch agent {
		case "claude":
			report = herdrtranscript.ClaudeSessionReport(newPane, fork.SessionID, r.o.Now())
		case "codex":
			report = obj("pane_id", newPane, "source", "herdr:codex", "agent", "codex", "seq", r.o.Now()*1_000_000, "agent_session_id", fork.SessionID)
		default:
			ag := "pi"
			if agent == "omp" {
				ag = "omp"
			}
			report = herdrtranscript.PiSessionReport(newPane, fork.SessionID, launchedAt*1000, ag)
		}
		if _, err := r.Calls.Call("pane.report_agent_session", report, 2*time.Second); err != nil {
			log.Printf("[herdr] branch %s: naming the branched session failed: %v", pane, err)
		}
	}
	r.Hub.Kick()
	out := obj("ok", true, "pane_id", newPane)
	if newTab != "" {
		out.Set("tab_id", newTab)
	}
	if fork != nil {
		out.Set("session_id", fork.SessionID)
	}
	if hasText {
		out.Set("text", text)
	}
	return out, nil
}

// branchRoute is POST /api/herdr/branch {pane_id, message_id?, mode?}.
func (s *Service) branchRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	message, _ := b.Val("message_id").(string)
	mode := "after"
	if m, _ := b.Val("mode").(string); m == "before" {
		mode = "before"
	}
	if pane == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane_id, message_id?, mode?}")
		return nil
	}
	srcTab := s.tabIDForPane(pane)
	s.Runtime.Transcripts.Prepare(pane)
	out, err := s.Runtime.Branch(pane, message, mode)
	if errors.Is(err, errRewindDefer) {
		return httpx.ErrDefer
	}
	if err != nil {
		re := &RPCError{}
		if !errors.As(err, &re) {
			re = &RPCError{Code: "branch_failed", Message: err.Error()}
		}
		log.Printf("[herdr] branch %s failed: %s %s", pane, re.Code, re.Message)
		status := http.StatusOK
		if re.Code == "herdr_unavailable" {
			status = http.StatusBadGateway
		}
		rpcError(w, r, status, re.Code, re.Message)
		return nil
	}
	if s.GroupsChanged != nil && srcTab != "" {
		if newTab, ok := out.Val("tab_id").(string); ok && newTab != "" {
			if g, ok := s.tabGroupOf(srcTab); ok {
				s.setTabGroup(newTab, &g)
			}
		}
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
