package herdr

// failover_routes.go serves:
//   - GET  /api/herdr/failover-candidates?pane=...&agent=...&account=...
//   - POST /api/herdr/handoff
//
// Both allow Alma's Personal Agent, Bots, and users (via `alma herdr handoff`
// and `alma herdr candidates`) to inspect available failover agents/accounts
// and hand a Herdr chat off to another agent/account while atomically moving
// any active TaskWatches follow onto the new pane.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const handoffRouteTimeout = 90 * time.Second

// FailoverCandidates computes viable and skipped failover candidates for a
// pane (or explicit agent/account) on this computer.
func (s *Service) FailoverCandidates(ctx context.Context, paneID, agent, accountID string) (curAgent, curAcc string, viable, skipped []FailoverCandidate) {
	return s.failoverCandidatesFor(ctx, paneID, agent, accountID)
}

// failoverCandidatesFor computes viable and skipped failover candidates for a
// pane (or explicit agent/account) on this computer.
func (s *Service) failoverCandidatesFor(ctx context.Context, paneID, agent, accountID string) (curAgent, curAcc string, viable, skipped []FailoverCandidate) {
	curAgent = strings.ToLower(strings.TrimSpace(agent))
	curAcc = strings.TrimSpace(accountID)
	var failedTargets []string

	if s.Runtime != nil && paneID != "" {
		if p := s.Runtime.PaneSession(paneID); p != nil {
			if curAgent == "" {
				curAgent = strings.ToLower(strings.TrimSpace(agentOf(p)))
			}
			if curAcc == "" {
				if accObj := objOf(p.Val("account")); accObj != nil {
					curAcc, _ = accObj.Val("id").(string)
				}
			}
		}
		if w := s.Runtime.Watches.Get(paneID); w != nil {
			if curAgent == "" {
				curAgent, _ = w.Val("agent").(string)
				curAgent = strings.ToLower(strings.TrimSpace(curAgent))
			}
			if curAcc == "" {
				curAcc, _ = w.Val("account").(string)
			}
			failedTargets = watchFailedTargets(w)
		}
	}

	var installed []string
	if s.Runtime != nil && s.Runtime.Installed != nil {
		installed = s.Runtime.Installed.Kinds()
	}
	var accounts []AgentAccount
	if s.Runtime != nil && s.Runtime.Accounts != nil {
		accounts = s.Runtime.Accounts.List()
	}
	var quotas []QuotaSnapshot
	if s.QuotaAccounts != nil {
		quotas = s.QuotaAccounts(ctx)
	}
	signedInDefault := map[string]bool{}
	if s.DefaultSignedIn != nil {
		signedInDefault = s.DefaultSignedIn(ctx)
	}
	// Also inspect default ~/.claude and ~/.codex login hints directly if home is known.
	if s.Runtime != nil && s.Runtime.o.Home != "" {
		if !signedInDefault["claude"] {
			if ok, _ := accountLogin(AgentAccount{Agent: "claude", Dir: s.Runtime.o.Home + "/.claude"}); ok {
				signedInDefault["claude"] = true
			}
		}
		if !signedInDefault["codex"] {
			if ok, _ := accountLogin(AgentAccount{Agent: "codex", Dir: s.Runtime.o.Home + "/.codex"}); ok {
				signedInDefault["codex"] = true
			}
		}
	}

	viable, skipped = SelectFailoverCandidates(
		curAgent, curAcc, failedTargets, installed, accounts, quotas,
		func(a AgentAccount) bool { ok, _ := accountLogin(a); return ok },
		signedInDefault,
	)
	return curAgent, curAcc, viable, skipped
}

// HandoffAndTransferWatch performs a Herdr-to-Herdr handoff for oldPane to
// (toAgent, toAccountID) and atomically migrates any TaskWatches follow (plus
// cancels oldPane's pending ResumeScheduler and follow timers).
// When toAgent is "", the top-ranked viable failover candidate is picked.
func (s *Service) HandoffAndTransferWatch(
	ctx context.Context,
	oldPane, toAgent, toAccountID, model, effort, note, reason string,
	sig *FailoverSignal,
) (*HandoffPaneOutput, *jsonx.Object, error) {
	if s.HandoffPane == nil {
		return nil, nil, errors.New("handoff service is not ready")
	}
	if s.Runtime == nil {
		return nil, nil, errors.New("herdr runtime is not ready")
	}
	oldPane = normalizePaneRef(strings.TrimSpace(oldPane))
	if oldPane == "" {
		return nil, nil, errors.New("pane is required")
	}
	p := s.Runtime.PaneSession(oldPane)
	w := s.Runtime.Watches.Get(oldPane)
	if p == nil && w == nil {
		return nil, nil, fmt.Errorf("no chat %s; see alma herdr chats", oldPane)
	}

	fromAgent := ""
	fromAccountID := ""
	fromAccountName := ""
	if p != nil {
		fromAgent = strings.ToLower(strings.TrimSpace(agentOf(p)))
		if accObj := objOf(p.Val("account")); accObj != nil {
			fromAccountID, _ = accObj.Val("id").(string)
			fromAccountName, _ = accObj.Val("name").(string)
		}
	}
	if w != nil {
		if fromAgent == "" {
			fromAgent, _ = w.Val("agent").(string)
			fromAgent = strings.ToLower(strings.TrimSpace(fromAgent))
		}
		if fromAccountID == "" {
			fromAccountID, _ = w.Val("account").(string)
		}
	}

	targetAgent := strings.ToLower(strings.TrimSpace(toAgent))
	targetAccount := strings.TrimSpace(toAccountID)
	targetAccountName := ""
	if targetAgent == "" {
		_, _, viable, _ := s.failoverCandidatesFor(ctx, oldPane, fromAgent, fromAccountID)
		if len(viable) == 0 {
			return nil, nil, ErrNoFailoverCandidate
		}
		pick := viable[0]
		targetAgent = pick.Agent
		targetAccount = pick.AccountID
		targetAccountName = pick.AccountName
	} else if targetAccount != "" && s.Runtime.Accounts != nil {
		// Allow specifying an account either by ID or by friendly name.
		for _, a := range s.Runtime.Accounts.List() {
			if strings.EqualFold(a.Agent, targetAgent) && (a.ID == targetAccount || strings.EqualFold(a.Name, targetAccount)) {
				targetAccount = a.ID
				targetAccountName = a.Name
				break
			}
		}
	}

	if note == "" {
		origTask := ""
		if w != nil {
			origTask, _ = w.Val("task").(string)
		}
		if sig != nil || origTask != "" {
			note = BuildFailoverNote(origTask, fromAgent, fromAccountName, sig)
		} else {
			note = "Continue this task in the same workspace from where the previous agent stopped. Inspect git status/diff and complete the remaining work."
		}
	}

	out, err := s.HandoffPane(ctx, HandoffPaneInput{
		FromPane:    oldPane,
		ToAgent:     targetAgent,
		ToAccountID: targetAccount,
		Model:       model,
		Effort:      effort,
		Note:        note,
	})
	if err != nil {
		return nil, nil, err
	}
	if out.AccountName == "" && targetAccountName != "" {
		out.AccountName = targetAccountName
	}
	if out.AccountID == "" {
		out.AccountID = targetAccount
	}

	// Cancel any pending auto-resume and retry/stop timers on the old pane.
	if s.Runtime.Resume != nil {
		s.Runtime.Resume.Cancel(oldPane)
	}
	if s.Runtime.Retries != nil {
		s.Runtime.Retries.Reset(oldPane)
	}
	if s.Runtime.Follow != nil {
		s.Runtime.Follow.CancelTimers(oldPane)
	}
	// Mark the newly opened pane as task-spawned so idle sleep works normally.
	if out.PaneID != "" {
		s.markSpawned(out.PaneID)
	}

	// Atomically migrate TaskWatches if the old pane was followed.
	var newWatch *jsonx.Object
	if w != nil && out.PaneID != "" {
		if reason == "" {
			if sig != nil {
				reason = sig.Kind
			} else {
				reason = "handoff"
			}
		}
		newWatch = s.Runtime.Watches.Transfer(oldPane, out.PaneID, out.Agent, out.AccountID, out.Workspace, out.WorkspaceID, fromAgent, fromAccountID, reason)
		log.Printf("[HerdrFailover] %s [%s] -> %s [%s%s] (reason=%s, handoffs=%v)",
			oldPane, fromAgent, out.PaneID, out.Agent,
			func() string {
				if out.AccountName != "" {
					return ":" + out.AccountName
				}
				if out.AccountID != "" {
					return ":" + out.AccountID
				}
				return ""
			}(),
			reason, newWatch.Val("handoffCount"))
	}
	if s.OnPaneHandedOff != nil && out.PaneID != "" {
		s.OnPaneHandedOff(ctx, oldPane, out.PaneID)
	}
	s.Runtime.Hub.Kick()
	return out, newWatch, nil
}

// failoverCandidatesRoute is GET /api/herdr/failover-candidates.
func (s *Service) failoverCandidatesRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Runtime == nil {
		return httpx.ErrDefer
	}
	q := r.URL.Query()
	pane := normalizePaneRef(strings.TrimSpace(q.Get("pane")))
	agent := strings.TrimSpace(q.Get("agent"))
	account := strings.TrimSpace(q.Get("account"))
	curAgent, curAcc, viable, skipped := s.failoverCandidatesFor(r.Context(), pane, agent, account)
	vList := make([]any, 0, len(viable))
	for _, c := range viable {
		vList = append(vList, c.JSON())
	}
	sList := make([]any, 0, len(skipped))
	for _, c := range skipped {
		sList = append(sList, c.JSON())
	}
	out := jsonx.NewObject()
	if pane != "" {
		out.Set("pane", pane)
	}
	if curAgent != "" {
		out.Set("currentAgent", curAgent)
	}
	if curAcc != "" {
		out.Set("currentAccount", curAcc)
	}
	out.Set("candidates", vList)
	out.Set("skipped", sList)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// handoffRoute is POST /api/herdr/handoff.
func (s *Service) handoffRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Runtime == nil {
		return httpx.ErrDefer
	}
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := normalizePaneRef(trimmedStr(b.Val("pane")))
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "pane is required")
		return nil
	}
	toAgent := trimmedStr(b.Val("to"))
	if toAgent == "" {
		toAgent = trimmedStr(b.Val("agent"))
	}
	if toAgent != "" && !isTaskAgent(toAgent) {
		rpcError(w, r, 400, "bad_request", "to agent must be one of claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy")
		return nil
	}
	account := trimmedStr(b.Val("account"))
	model := trimmedStr(b.Val("model"))
	effort := trimmedStr(b.Val("effort"))
	if effort == "" {
		effort = trimmedStr(b.Val("reasoningEffort"))
	}
	note := trimmedStr(b.Val("note"))
	reason := trimmedStr(b.Val("reason"))

	ctx, cancel := context.WithTimeout(r.Context(), handoffRouteTimeout)
	defer cancel()
	out, newWatch, err := s.HandoffAndTransferWatch(ctx, pane, toAgent, account, model, effort, note, reason, nil)
	if errors.Is(err, ErrNoFailoverCandidate) {
		_, _, _, skipped := s.failoverCandidatesFor(r.Context(), pane, "", "")
		sList := make([]any, 0, len(skipped))
		for _, c := range skipped {
			sList = append(sList, c.JSON())
		}
		o := jsonx.NewObject()
		e := jsonx.NewObject()
		e.Set("code", "no_failover_candidate")
		e.Set("message", "no other installed coding agent or account with remaining quota is available")
		o.Set("error", e)
		o.Set("skipped", sList)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	if err != nil {
		rpcError(w, r, 400, "handoff_failed", err.Error())
		return nil
	}
	var cwdPtr *string
	if out.Cwd != "" {
		cwdPtr = &out.Cwd
	}
	res := &taskResult{
		pane:  out.PaneID,
		agent: out.Agent,
		ws:    out.Workspace,
		wsID:  out.WorkspaceID,
		cwd:   cwdPtr,
	}
	resp := jsonx.NewObject()
	resp.Set("ok", true)
	resp.Set("from", obj("pane_id", pane))
	toObj := obj("pane_id", out.PaneID, "agent", out.Agent, "workspace", out.Workspace, "workspace_id", out.WorkspaceID)
	if out.AccountID != "" {
		toObj.Set("account", out.AccountID)
	}
	if out.AccountName != "" {
		toObj.Set("account_name", out.AccountName)
	}
	if out.Cwd != "" {
		toObj.Set("cwd", out.Cwd)
	}
	resp.Set("to", toObj)
	resp.Set("result", res.json())
	resp.Set("line", taskLine(res))
	resp.Set("followed", newWatch != nil)
	if newWatch != nil {
		if hc := numOf(newWatch, "handoffCount"); hc > 0 {
			resp.Set("handoffCount", hc)
		}
	}
	httpx.JSON(w, r, http.StatusOK, resp)
	return nil
}

func isTaskAgent(agent string) bool {
	a := strings.ToLower(strings.TrimSpace(agent))
	for _, k := range taskAgents {
		if k == a {
			return true
		}
	}
	return false
}
