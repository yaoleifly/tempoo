package herdr

// Automatic failover / handoff for watched Herdr coding chats that hit a
// usage limit, get logged out, or have their account banned/suspended/out of
// billing credits:
//
//  1. DetectFailoverSignal extracts a structured FailoverSignal from pane
//     health metadata (account_error / usage_limit), the chat's last reply,
//     or its visible screen tail.
//  2. EvaluateFailover applies the smart threshold policy:
//     - logged_out / banned / billing-without-reset / weekly or monthly limit
//       / unknown reset / wait > 15 minutes / auto-resume off -> handoff now.
//     - short resettable usage limit (<= 15 minutes) with auto-resume armed ->
//       wait for ResumeScheduler to wake the pane.
//  3. SelectFailoverCandidates ranks viable fallback targets:
//     - same agent's alternate signed-in account with remaining quota first;
//     - then other installed agents, preferring quota-verified healthy logins
//       ordered by highest remaining quota percentage, then other installed
//       coding agents.
//     - excludes the current (agent, account), any previously failed targets
//       in this task's failover chain, and logins known to be exhausted (>=99%).

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// FailoverWaitThreshold is the maximum reset wait for which a watched
	// pane prefers its auto-resume timer over immediately handing off to
	// another account or agent.
	FailoverWaitThreshold = 15 * time.Minute

	// MaxAutoHandoffs caps consecutive automatic failovers for one watched
	// task so broken credentials or universal outages never loop forever.
	MaxAutoHandoffs = 3

	// quotaExhaustedPct is the used-percent threshold at or above which a
	// quota window is considered exhausted for failover selection.
	quotaExhaustedPct = 99.0
)

// ErrNoFailoverCandidate is returned when no healthy alternate agent/account
// is available to take over a blocked watched chat.
var ErrNoFailoverCandidate = errors.New("no available failover agent or account")

// FailoverSignal describes why a watched chat cannot proceed on its current
// agent/account.
type FailoverSignal struct {
	Kind            string // "logged_out" | "banned" | "billing" | "usage_limit"
	Message         string
	UsageLimit      *UsageLimitInfo
	AccountError    *AccountErrorInfo
	ScheduledResume *ScheduledResume
}

// FailoverDecision is what EvaluateFailover prescribes for a signal.
type FailoverDecision struct {
	Action       string        // "none" | "wait_resume" | "handoff"
	Reason       string        // human-readable explanation
	WaitDuration time.Duration // > 0 when Action == "wait_resume"
}

// QuotaSnapshot is the minimal quota summary failover selection needs from
// quotas.Service (kept decoupled so internal/herdr does not import quotas).
type QuotaSnapshot struct {
	Provider       string  // "claude", "codex", "agy", ...
	Label          string  // "" for default login, else AgentAccount.Name
	MinLeftPercent float64 // minimum remaining % across active windows (0..100)
	Unlimited      bool
	Exhausted      bool
	ResetsAt       string // earliest or blocking reset ISO timestamp, optional
}

// FailoverCandidate is one (agent, account) option considered for handoff.
type FailoverCandidate struct {
	Agent          string  `json:"agent"`
	AccountID      string  `json:"accountId,omitempty"`
	AccountName    string  `json:"accountName,omitempty"`
	SameAgent      bool    `json:"sameAgent,omitempty"`
	Verified       bool    `json:"verified,omitempty"`
	QuotaKnown     bool    `json:"quotaKnown,omitempty"`
	MinLeftPercent float64 `json:"minLeftPercent,omitempty"`
	Unlimited      bool    `json:"unlimited,omitempty"`
	Exhausted      bool    `json:"exhausted,omitempty"`
	ResetsAt       string  `json:"resetsAt,omitempty"`
	ExcludedReason string  `json:"excludedReason,omitempty"`
}

// JSON encodes FailoverCandidate as a *jsonx.Object.
func (c FailoverCandidate) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("agent", c.Agent)
	if c.AccountID != "" {
		o.Set("accountId", c.AccountID)
	}
	if c.AccountName != "" {
		o.Set("accountName", c.AccountName)
	}
	if c.SameAgent {
		o.Set("sameAgent", true)
	}
	if c.Verified {
		o.Set("verified", true)
	}
	if c.QuotaKnown {
		o.Set("quotaKnown", true)
		o.Set("minLeftPercent", math.Round(c.MinLeftPercent))
	}
	if c.Unlimited {
		o.Set("unlimited", true)
	}
	if c.Exhausted {
		o.Set("exhausted", true)
	}
	if c.ResetsAt != "" {
		o.Set("resetsAt", c.ResetsAt)
	}
	if c.ExcludedReason != "" {
		o.Set("excludedReason", c.ExcludedReason)
	}
	return o
}

// TargetKey uniquely identifies one (agent, accountID) pair in failedTargets.
func TargetKey(agent, accountID string) string {
	a := strings.ToLower(strings.TrimSpace(agent))
	acc := strings.TrimSpace(accountID)
	if acc == "" {
		return a
	}
	return a + ":" + acc
}

// HandoffPaneInput asks the server (lead.Service.Handoff) to continue an
// existing Herdr pane on another agent/account with a continuation brief.
type HandoffPaneInput struct {
	FromPane    string
	ToAgent     string
	ToAccountID string
	Model       string
	Effort      string
	Note        string
}

// HandoffPaneOutput is the new Herdr pane opened by HandoffPane.
type HandoffPaneOutput struct {
	PaneID      string
	Agent       string
	AccountID   string
	AccountName string
	Workspace   string
	WorkspaceID string
	Tab         string
	Cwd         string
}

// HandoffPaneFunc executes a Herdr-to-Herdr handoff (wired to lead.Service.Handoff).
type HandoffPaneFunc func(ctx context.Context, in HandoffPaneInput) (*HandoffPaneOutput, error)

// parseUsageLimitObj reconstructs UsageLimitInfo from a pane snapshot's usage_limit object.
func parseUsageLimitObj(o *jsonx.Object) *UsageLimitInfo {
	if o == nil {
		return nil
	}
	msg, _ := o.Val("message").(string)
	rt, _ := o.Val("reset_text").(string)
	wk, _ := o.Val("window_kind").(string)
	var resetAt int64
	if f, ok := o.Val("reset_at").(float64); ok && f > 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		resetAt = int64(f)
	}
	if msg == "" && rt == "" && resetAt == 0 && wk == "" {
		return nil
	}
	if msg == "" {
		msg = "Usage limit reached"
	}
	return &UsageLimitInfo{
		Message:    msg,
		ResetText:  rt,
		ResetAt:    resetAt,
		WindowKind: wk,
	}
}

// parseAccountErrorObj reconstructs AccountErrorInfo from a pane snapshot's account_error object.
func parseAccountErrorObj(o *jsonx.Object) *AccountErrorInfo {
	if o == nil {
		return nil
	}
	kind, _ := o.Val("kind").(string)
	msg, _ := o.Val("message").(string)
	if kind == "" && msg == "" {
		return nil
	}
	if kind == "" {
		kind = AccountErrorLoggedOut
	}
	return &AccountErrorInfo{Kind: kind, Message: msg}
}

// parseScheduledResumeObj reconstructs ScheduledResume from a pane snapshot's scheduled_resume object.
func parseScheduledResumeObj(paneID string, o *jsonx.Object) *ScheduledResume {
	if o == nil {
		return nil
	}
	sendAt, ok := o.Val("send_at").(float64)
	if !ok || sendAt <= 0 || math.IsNaN(sendAt) {
		return nil
	}
	text, _ := o.Val("text").(string)
	reason, _ := o.Val("reason").(string)
	wk, _ := o.Val("window_kind").(string)
	auto, _ := o.Val("auto").(bool)
	return &ScheduledResume{
		PaneID:     paneID,
		SendAt:     int64(sendAt),
		Text:       text,
		Auto:       auto,
		Reason:     reason,
		WindowKind: wk,
	}
}

// DetectFailoverSignal extracts a structured failover signal from pane snapshot
// health fields, the chat's last reply, or its visible screen text.
func DetectFailoverSignal(paneObj *jsonx.Object, lastReply, screen string, sched *ScheduledResume, now time.Time) *FailoverSignal {
	paneID := ""
	if paneObj != nil {
		paneID, _ = paneObj.Val("pane_id").(string)
		if sched == nil {
			sched = parseScheduledResumeObj(paneID, objOf(paneObj.Val("scheduled_resume")))
		}
		if ae := parseAccountErrorObj(objOf(paneObj.Val("account_error"))); ae != nil {
			return &FailoverSignal{
				Kind:         ae.Kind,
				Message:      ae.Message,
				AccountError: ae,
			}
		}
		if ul := parseUsageLimitObj(objOf(paneObj.Val("usage_limit"))); ul != nil {
			kind := "usage_limit"
			if IsBillingQuotaWithoutReset(ul) {
				kind = AccountErrorBilling
			}
			return &FailoverSignal{
				Kind:            kind,
				Message:         ul.Message,
				UsageLimit:      ul,
				ScheduledResume: sched,
			}
		}
	}
	if lastReply != "" {
		if ae := ParseAccountErrorText(lastReply, false); ae != nil {
			return &FailoverSignal{
				Kind:         ae.Kind,
				Message:      ae.Message,
				AccountError: ae,
			}
		}
		if ul := ParseUsageLimitText(lastReply, now, false); ul != nil {
			kind := "usage_limit"
			if IsBillingQuotaWithoutReset(ul) {
				kind = AccountErrorBilling
			}
			return &FailoverSignal{
				Kind:            kind,
				Message:         ul.Message,
				UsageLimit:      ul,
				ScheduledResume: sched,
			}
		}
	}
	if screen != "" {
		if ae := ParseScreenAccountError(screen); ae != nil {
			return &FailoverSignal{
				Kind:         ae.Kind,
				Message:      ae.Message,
				AccountError: ae,
			}
		}
		if ul := ParseScreenUsageLimit(screen, now); ul != nil {
			kind := "usage_limit"
			if IsBillingQuotaWithoutReset(ul) {
				kind = AccountErrorBilling
			}
			return &FailoverSignal{
				Kind:            kind,
				Message:         ul.Message,
				UsageLimit:      ul,
				ScheduledResume: sched,
			}
		}
	}
	return nil
}

// EvaluateFailover applies the smart failover policy:
//   - logged_out, banned, billing-without-reset -> handoff immediately
//   - weekly / monthly usage limit -> handoff immediately
//   - usage limit with ResetAt within <= FailoverWaitThreshold AND auto-resume
//     armed -> wait_resume (let ResumeScheduler wake the pane)
//   - usage limit with ResetAt > FailoverWaitThreshold, unknown ResetAt, or
//     auto-resume off/unarmed -> handoff immediately
func EvaluateFailover(sig *FailoverSignal, autoResumeEnabled bool, now time.Time) FailoverDecision {
	if sig == nil {
		return FailoverDecision{Action: "none"}
	}
	switch sig.Kind {
	case AccountErrorLoggedOut:
		return FailoverDecision{Action: "handoff", Reason: "agent is logged out or authentication expired"}
	case AccountErrorBanned:
		return FailoverDecision{Action: "handoff", Reason: "agent account is banned, suspended, or blocked"}
	case AccountErrorBilling:
		return FailoverDecision{Action: "handoff", Reason: "agent billing balance or credits are exhausted"}
	}
	ul := sig.UsageLimit
	if ul == nil {
		return FailoverDecision{Action: "handoff", Reason: "usage limit reached"}
	}
	if IsBillingQuotaWithoutReset(ul) {
		return FailoverDecision{Action: "handoff", Reason: "billing quota exhausted without reset window"}
	}
	wk := NormalizeWindowKind(ul.WindowKind)
	if wk == UsageLimitWindowWeekly || wk == UsageLimitWindowMonthly {
		return FailoverDecision{Action: "handoff", Reason: wk + " usage limit reached"}
	}
	if ul.ResetAt > 0 {
		wait := time.UnixMilli(ul.ResetAt).Sub(now)
		if wait <= FailoverWaitThreshold {
			if autoResumeEnabled && sig.ScheduledResume != nil {
				if wait < 0 {
					wait = 0
				}
				return FailoverDecision{
					Action:       "wait_resume",
					Reason:       fmt.Sprintf("usage limit resets in %s (within %s) with auto-resume armed", wait.Round(time.Second), FailoverWaitThreshold),
					WaitDuration: wait,
				}
			}
			return FailoverDecision{Action: "handoff", Reason: "usage limit reached and auto-resume is not armed"}
		}
		return FailoverDecision{
			Action: "handoff",
			Reason: fmt.Sprintf("usage limit resets in %s (exceeds %s threshold)", wait.Round(time.Minute), FailoverWaitThreshold),
		}
	}
	if wk == UsageLimitWindowDaily {
		return FailoverDecision{Action: "handoff", Reason: "daily usage limit reached"}
	}
	return FailoverDecision{Action: "handoff", Reason: "usage limit reached with unknown reset time"}
}

// canonicalAgentOrder defines the preferred tie-breaker ordering among coding
// agents when selecting a failover target.
var canonicalAgentOrder = []string{
	"claude", "codex", "agy", "pi", "omp", "amp", "opencode", "devin", "hermes", "grok", "codebuddy",
}

func agentRank(agent string) int {
	if idx := slices.Index(canonicalAgentOrder, strings.ToLower(agent)); idx >= 0 {
		return idx
	}
	return len(canonicalAgentOrder)
}

func normalizeQuotaProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude", "codex":
		return strings.ToLower(strings.TrimSpace(provider))
	case "agy", "agy-tui", "antigravity":
		return "agy"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

// matchQuota finds the local quota snapshot for (agent, accountName).
func matchQuota(agent, accountName string, quotas []QuotaSnapshot) (QuotaSnapshot, bool) {
	a := strings.ToLower(strings.TrimSpace(agent))
	lbl := strings.TrimSpace(accountName)
	for _, q := range quotas {
		if normalizeQuotaProvider(q.Provider) != a {
			continue
		}
		ql := strings.TrimSpace(q.Label)
		if lbl == "" && ql == "" {
			return q, true
		}
		if lbl != "" && strings.EqualFold(lbl, ql) {
			return q, true
		}
	}
	return QuotaSnapshot{}, false
}

// SelectFailoverCandidates computes the ranked list of viable failover
// candidates and the skipped/excluded candidates (with reasons).
//
// Ranking priority:
//  1. SameAgent == true before false (prefer alternate login of the same agent)
//  2. Verified (quota-known or known signed-in) before unverified PATH binaries
//  3. Within QuotaKnown: Unlimited first, then higher MinLeftPercent
//  4. Canonical coding agent preference order
func SelectFailoverCandidates(
	currentAgent, currentAccountID string,
	failedTargets []string,
	installed []string,
	accounts []AgentAccount,
	quotas []QuotaSnapshot,
	signedInAccount func(AgentAccount) bool,
	signedInDefault map[string]bool,
) (viable []FailoverCandidate, skipped []FailoverCandidate) {
	curAgent := strings.ToLower(strings.TrimSpace(currentAgent))
	curAcc := strings.TrimSpace(currentAccountID)
	curKey := TargetKey(curAgent, curAcc)

	failedSet := map[string]bool{}
	for _, f := range failedTargets {
		if k := strings.ToLower(strings.TrimSpace(f)); k != "" {
			failedSet[k] = true
		}
	}

	instSet := map[string]bool{}
	var instList []string
	for _, raw := range installed {
		a := strings.ToLower(strings.TrimSpace(raw))
		if a == "" || a == "alma" || instSet[a] {
			continue
		}
		if !slices.Contains(taskAgents, a) {
			continue
		}
		instSet[a] = true
		instList = append(instList, a)
	}
	// If installed probe returned nothing (unknown), still allow accounts' agents
	// and quota-backed agents so failover works even when PATH probe is empty.
	if len(instList) == 0 {
		for _, q := range quotas {
			a := normalizeQuotaProvider(q.Provider)
			if slices.Contains(taskAgents, a) && !instSet[a] {
				instSet[a] = true
				instList = append(instList, a)
			}
		}
		for _, acc := range accounts {
			a := strings.ToLower(strings.TrimSpace(acc.Agent))
			if slices.Contains(taskAgents, a) && !instSet[a] {
				instSet[a] = true
				instList = append(instList, a)
			}
		}
	}

	consider := func(c FailoverCandidate) {
		key := TargetKey(c.Agent, c.AccountID)
		if key == curKey {
			return
		}
		if failedSet[key] {
			c.ExcludedReason = "already failed on this task"
			skipped = append(skipped, c)
			return
		}
		if q, ok := matchQuota(c.Agent, c.AccountName, quotas); ok {
			c.QuotaKnown = true
			c.Verified = true
			c.MinLeftPercent = q.MinLeftPercent
			c.Unlimited = q.Unlimited
			c.Exhausted = q.Exhausted
			c.ResetsAt = q.ResetsAt
			if q.Exhausted && !q.Unlimited {
				c.ExcludedReason = "quota exhausted"
				skipped = append(skipped, c)
				return
			}
		}
		viable = append(viable, c)
	}

	for _, ag := range instList {
		// 1. Default login for this agent.
		consider(FailoverCandidate{
			Agent:     ag,
			SameAgent: ag == curAgent,
			Verified:  signedInDefault[ag],
		})
		// 2. Extra configured accounts for this agent (claude / codex).
		for _, acc := range accounts {
			if !strings.EqualFold(acc.Agent, ag) {
				continue
			}
			c := FailoverCandidate{
				Agent:       ag,
				AccountID:   acc.ID,
				AccountName: acc.Name,
				SameAgent:   ag == curAgent,
			}
			signedIn := true
			if signedInAccount != nil {
				signedIn = signedInAccount(acc)
			}
			if !signedIn {
				if TargetKey(c.Agent, c.AccountID) != curKey {
					c.ExcludedReason = "not signed in"
					skipped = append(skipped, c)
				}
				continue
			}
			c.Verified = true
			consider(c)
		}
	}

	sort.SliceStable(viable, func(i, j int) bool {
		a, b := viable[i], viable[j]
		if a.SameAgent != b.SameAgent {
			return a.SameAgent
		}
		if a.Verified != b.Verified {
			return a.Verified
		}
		if a.QuotaKnown != b.QuotaKnown {
			return a.QuotaKnown
		}
		if a.QuotaKnown && b.QuotaKnown {
			if a.Unlimited != b.Unlimited {
				return a.Unlimited
			}
			if math.Abs(a.MinLeftPercent-b.MinLeftPercent) >= 1.0 {
				return a.MinLeftPercent > b.MinLeftPercent
			}
		}
		ra, rb := agentRank(a.Agent), agentRank(b.Agent)
		if ra != rb {
			return ra < rb
		}
		// Prefer default login before extra account only on exact tie among other agents;
		// for same-agent, current was already excluded.
		return a.AccountName < b.AccountName
	})
	return viable, skipped
}

// BuildFailoverNote constructs the continuation note sent to the new coding
// agent during automatic failover so it picks up seamlessly without repeating
// already-completed work.
func BuildFailoverNote(originalTask, fromAgent, fromAccountName string, sig *FailoverSignal) string {
	who := fromAgent
	if who == "" {
		who = "the previous coding agent"
	}
	if fromAccountName != "" {
		who += " (" + fromAccountName + ")"
	}
	why := "stopped due to an account/usage error"
	if sig != nil {
		switch sig.Kind {
		case AccountErrorLoggedOut:
			why = "was logged out / lost authentication"
		case AccountErrorBanned:
			why = "was blocked / suspended"
		case AccountErrorBilling:
			why = "ran out of billing credits"
		case "usage_limit":
			why = "hit its usage limit"
		}
		if sig.Message != "" {
			why += ": " + clipUTF16(sig.Message, 220)
		}
	}
	var lines []string
	lines = append(lines,
		fmt.Sprintf("[Automatic failover handoff] %s %s while executing this coding task. You are taking over in the same workspace.", who, why),
		"",
		"Original task (must be completed end-to-end):",
		strings.TrimSpace(originalTask),
		"",
		DoneMeans,
		"",
		"Start by checking the current workspace state (`git status`, `git diff`, recent commits, and the handoff summary above) so you continue from where the previous agent left off without redoing finished work. Complete the entire remaining task.",
	)
	return strings.Join(lines, "\n")
}

// formatCandidateLabel renders "claude (work)" or "codex".
func formatCandidateLabel(c FailoverCandidate) string {
	s := c.Agent
	if c.AccountName != "" {
		s += " (" + c.AccountName + ")"
	} else if c.AccountID != "" {
		s += " (" + c.AccountID + ")"
	}
	if c.QuotaKnown {
		if c.Unlimited {
			s += " — unlimited"
		} else {
			s += fmt.Sprintf(" — %.0f%% left", math.Max(0, math.Round(c.MinLeftPercent)))
		}
	} else if c.Verified {
		s += " — signed in"
	}
	return s
}

// formatCandidateCmd renders the CLI command for StopBrief.
func formatCandidateCmd(pane string, c FailoverCandidate) string {
	cmd := "alma herdr handoff --pane " + pane + " --to " + c.Agent
	if c.AccountID != "" {
		cmd += " --account " + c.AccountID
	}
	return cmd
}
