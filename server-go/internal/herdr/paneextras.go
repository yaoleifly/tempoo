package herdr

// Alma's own fields on each pane of the snapshot (index.ts setPaneExtras):
// a sleeping chat shown as it was, a held pi session, a just-woken chat's
// carried session, the person asked or the agent at work where herdr
// misread it, sessions herdr doesn't know (agy, omp, OpenCode, Grok), the
// turn title, the last activity and the core the terminal lives on.

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// AgyTurnState is agyTurnOf's answer: agy asks the person (its ask_question
// tool), is at work on its next step, or has a call of its waiting.
type AgyTurnState struct{ Asks, Busy, Pending bool }

// PaneExtras is the paneExtras HerdrService gives the hub. A nil hook
// answers nothing (false, "", none).
type PaneExtras struct {
	Asleep *HerdrSleep
	// Far is the list of another computer's sleeping chats for a pane there,
	// nil for a pane here (SleepOf; nil: no other computers).
	Far     func(paneID string) *HerdrSleep
	CoreIds *HerdrCoreIds // nil without herdr-core
	// HeldPi is heldPi.get: the session a pi or omp holds open.
	HeldPi func(paneID string) (session string, ok bool)
	// ClaudeAttached is the session a local Claude whose agent_session is
	// session shows after /resume opened a background job ("" for that one);
	// asleep says no Claude is running in the pane.
	ClaudeAttached func(session, cwd string, asleep bool) string
	// AsksPerson, PiAsksOnScreen, AgyBoxOnScreen and PiRunsByTranscript
	// are the methods of those names; Agy is agy.get; AgyTurnOf is
	// agyTurnOf (session nil for none).
	AsksPerson         func(p *jsonx.Object) bool
	PiAsksOnScreen     func(paneID string, p *jsonx.Object) bool
	Agy                func(paneID string) (session string, sure, ok bool)
	AgyTurnOf          func(paneID string, p *jsonx.Object, session any) AgyTurnState
	AgyBoxOnScreen     func(paneID string, p *jsonx.Object) bool
	PiRunsByTranscript func(paneID string, p *jsonx.Object) bool
	// PiGoalGoesOn is piGoalGoesOn: omp in goal mode only between rounds.
	PiGoalGoesOn func(paneID string, p *jsonx.Object) bool
	// SubagentsRunning reports whether an idle/done pane still has active
	// background subagents or teammates working in its session.
	SubagentsRunning func(paneID string, p *jsonx.Object, session any) bool
	// OpencodeSince and GrokSince are opencodeStarts.since and
	// grokStarts.since; OpencodeSession and GrokSession opencodeSessionFor
	// and grokSessionFor ("" for none); GrokResolve resolveGrokSession, a
	// local Grok pane's session with the claims that keep folder-mates apart.
	OpencodeSince     func(paneID string, agent any) float64
	OpencodeSession   func(cwd string, since float64) string
	OpencodeResolve   func(paneID, cwd, title string, since float64) string
	GrokSince         func(paneID string, agent any) float64
	GrokSession       func(cwd string, since float64) string
	GrokResolve       func(paneID, cwd string, since float64) string
	RemoteGrokSession func(paneID, cwd string, since float64) string
	SharedFolderAgent func(paneID, agent, cwd string) bool
	// TurnTitle is paneTurns.get (session nil for none); SessionTitle is
	// sessionTitle (the agent's own session name from disk for omp/pi/agy,
	// "" for none); LastActive is lastActiveMinute; RemoteAddress is
	// remoteAddress ("" for this computer's).
	TurnTitle     func(paneID string, session any) string
	SessionTitle  func(paneID string, p *jsonx.Object, session any) string
	LastActive    func(paneID string) (float64, bool)
	RemoteAddress func(paneID string) string
	// PaneHealth reports abnormal states (usage limit, disconnected agent).
	PaneHealth func(paneID string, p *jsonx.Object) (*UsageLimitInfo, *DisconnectedInfo)
	// PaneAccountError reports non-transient account/auth errors (logged out, banned, billing).
	PaneAccountError func(paneID string, p *jsonx.Object) *AccountErrorInfo
	// AsleepScreen is PaneReaders.AsleepScreen: whether the pane's screen
	// ends at Alma's sleep notice.
	AsleepScreen func(paneID string) (info *DisconnectedInfo, asleep, known bool)
	// StaleBlocked reports when a "blocked" pane's screen is a bare shell prompt.
	StaleBlocked func(paneID string, p *jsonx.Object) bool
	// ObserveUsageLimit auto-arms a scheduled resume when a pane hits a usage limit.
	ObserveUsageLimit func(paneID string, info *UsageLimitInfo) *ScheduledResume
	// ScheduledResume reports a pending auto-resume send for a usage-limited pane.
	ScheduledResume func(paneID string) *ScheduledResume
	// ScheduledSend is the user's scheduled send for a pane (sched_send.go).
	ScheduledSend func(paneID string) *ScheduledSend
	// PermissionMode reports the pane's observed permission tier ("ask" | "auto" | "bypass").
	PermissionMode func(paneID string, p *jsonx.Object) string
	// Account is the further login the pane's agent is on (accounts.go).
	Account func(paneID string, p *jsonx.Object) (AgentAccount, bool)
}

func isCoreID(id string) bool { return strings.HasPrefix(id, CorePrefix) }

func call1(f func(string, *jsonx.Object) bool, id string, p *jsonx.Object) bool {
	return f != nil && f(id, p)
}

// merged is {...a, ...b}.
func merged(a, b *jsonx.Object) *jsonx.Object { return jsonx.Assign(a, b) }

// paneFolderOf is the folder of the pane: foreground_cwd, else cwd, else empty.
func paneFolderOf(p *jsonx.Object) any {
	if fg := p.Val("foreground_cwd"); jsonx.Truthy(fg) {
		return fg
	}
	if c, has := p.Get("cwd"); has && c != nil {
		return c
	}
	return ""
}

// Extras is the paneExtras function: the fields to add to raw, nil for none.
func (x *PaneExtras) Extras(id string, raw *jsonx.Object) *jsonx.Object {
	sleep := sleepIn(x.Asleep, x.Far, id)
	// A sleeping chat shows its agent and session as they were.
	overlay, woke := sleep.Overlay(id, raw)
	if woke && x.AsleepScreen != nil && raw.Val("agent_status") != "working" {
		// herdr names an agent again, but a screen that still ends at the
		// sleep notice says it is a stale report, not a wake; until the
		// screen is read the chat stays asleep (Discord: lzyleo.).
		_, asleep, known := x.AsleepScreen(id)
		if !known && x.PaneHealth != nil {
			x.PaneHealth(id, raw) // reads the screen
			_, asleep, known = x.AsleepScreen(id)
		}
		if asleep || !known {
			if ov := sleep.AsleepOverlay(id); ov != nil {
				overlay, woke = ov, false
			}
		}
	}
	if woke {
		sleep.Wake(id, -1)
	}
	if overlay == nil && !woke && x.AsleepScreen != nil && raw.Val("agent_status") != "working" {
		// Asleep on screen with no entry for it: filed again, so it shows
		// sleeping and wakes into its session.
		if info, asleep, _ := x.AsleepScreen(id); asleep && info != nil {
			if a, _ := routeField(raw, "agent").(string); a == "" || a == info.Agent {
				if sleep.Adopt(id, info.Agent, info.SessionID, paneFolderOf(raw), -1) {
					overlay, _ = sleep.Overlay(id, raw)
					if overlay == nil {
						overlay = sleep.AsleepOverlay(id)
					}
				}
			}
		}
	}
	pane := raw
	if overlay != nil {
		pane = merged(raw, overlay)
	}
	agent := pane.Val("agent")
	agentStr, _ := agent.(string)
	// The session a pi or omp holds open, where herdr was told another.
	held, isHeld := "", false
	if herdrtranscript.IsPiAgent(agentStr) && x.HeldPi != nil {
		held, isHeld = x.HeldPi(id)
	}
	var heldSession *jsonx.Object
	if isHeld && !jsSame(held, routeField(pane, "agent_session", "value")) {
		heldSession = obj("source", "alma:held", "agent", agent, "kind", "id", "value", held)
		pane = pane.Clone()
		pane.Set("agent_session", heldSession)
	}
	// A Claude whose /resume opened a job running in the background shows
	// that job's session; herdr still names the one before /resume.
	if agentStr == "claude" && x.ClaudeAttached != nil && (x.RemoteAddress == nil || x.RemoteAddress(id) == "") {
		if was, _ := routeField(pane, "agent_session", "value").(string); was != "" {
			cwd, _ := paneFolderOf(pane).(string)
			if shown := x.ClaudeAttached(was, cwd, overlay != nil); shown != "" && shown != was {
				pane = pane.Clone()
				pane.Set("agent_session", obj("source", "alma:attached", "agent", agent, "kind", "id", "value", shown))
			}
		}
	}
	// A chat just woken keeps its session and title until its agent reports them.
	if carried := sleep.Carry(id, pane, !herdrtranscript.IsPiAgent(agentStr) || isHeld, -1); carried != nil {
		pane = merged(pane, carried)
	}
	p := pane
	value := func() any { return routeField(p, "agent_session", "value") }
	status := p.Val("agent_status")
	claudeAsks := x.AsksPerson != nil && x.AsksPerson(p)
	piAsks := call1(x.PiAsksOnScreen, id, p)
	agy := ""
	if agentStr == "agy" && x.Agy != nil {
		if found, sure, ok := x.Agy(id); ok && (sure || !jsonx.Truthy(value())) {
			agy = found
		}
	}
	remote := func() bool { return x.RemoteAddress != nil && x.RemoteAddress(id) != "" }
	folder := func() string { s, _ := paneFolderOf(pane).(string); return s }
	var ocSince, grokSince float64
	if x.OpencodeSince != nil {
		ocSince = x.OpencodeSince(id, agent)
	}
	oc := ""
	if agentStr == "opencode" && !remote() && !jsonx.Truthy(value()) {
		f := folder()
		if x.OpencodeResolve != nil {
			title, _ := pane.Val("terminal_title_stripped").(string)
			oc = x.OpencodeResolve(id, f, title, ocSince)
		} else if x.OpencodeSession != nil && (x.SharedFolderAgent == nil || !x.SharedFolderAgent(id, "opencode", f)) {
			oc = x.OpencodeSession(f, ocSince)
		}
	}
	if x.GrokSince != nil {
		grokSince = x.GrokSince(id, agent)
	}
	grok := ""
	if agentStr == "grok" {
		if !remote() {
			if !jsonx.Truthy(value()) && x.GrokResolve != nil {
				grok = x.GrokResolve(id, folder(), grokSince)
			} else if !jsonx.Truthy(value()) && x.GrokSession != nil {
				if f := folder(); x.SharedFolderAgent == nil || !x.SharedFolderAgent(id, "grok", f) {
					grok = x.GrokSession(f, grokSince)
				}
			}
		} else if !jsonx.Truthy(value()) && x.RemoteGrokSession != nil {
			grok = x.RemoteGrokSession(id, folder(), grokSince)
		}
	}
	session := value()
	if agy != "" {
		session = agy
	}
	var agyNow AgyTurnState
	if x.AgyTurnOf != nil {
		agyNow = x.AgyTurnOf(id, p, session)
	}
	agyAsking := agyNow.Asks
	// A dialog Alma read off agy's screen after its turn (the quota
	// limit's) is up whatever the transcript says (corestatus.go).
	agyBusy := !agyAsking && agyNow.Busy && status == "blocked" && p.Val("screen_ask") != true
	agyIdle := !agyAsking && !agyBusy && !agyNow.Pending && call1(x.AgyBoxOnScreen, id, p)
	asks := (claudeAsks || piAsks || agyAsking) && status != "blocked"
	mainRuns := !asks && (agyBusy || call1(x.PiRunsByTranscript, id, p) || call1(x.PiGoalGoesOn, id, p))
	kind := ""
	switch {
	case agyAsking:
		kind = "ask"
	case !isCoreID(id) && !agyBusy && !agyIdle && (asks || status == "blocked"):
		kind = "approve"
		if claudeAsks {
			kind = "ask"
		}
	}
	// omp's chat opens as pi's.
	var omp *jsonx.Object
	if agy == "" {
		if as := objOf(pane.Val("agent_session")); as != nil && as.Val("agent") == "omp" && jsonx.Truthy(as.Val("value")) {
			omp = as.Clone()
			omp.Set("agent", "pi")
		}
	}
	// omp/pi/agy's own session title from disk, falling back to omp's
	// terminal title as pi's, which the clients read (X: @Orz_C).
	titleOverride, hasTitleOverride := "", false
	if x.SessionTitle != nil {
		if sn := x.SessionTitle(id, p, session); sn != "" {
			titleOverride, hasTitleOverride = sn, true
		}
	}
	if !hasTitleOverride && agentStr == "omp" {
		title, _ := pane.Val("terminal_title_stripped").(string)
		cwd, _ := pane.Val("foreground_cwd").(string)
		if cwd == "" {
			cwd, _ = pane.Val("cwd").(string)
		}
		titleOverride, hasTitleOverride = herdrtranscript.OmpTitle(title, cwd)
	}
	title := ""
	if x.TurnTitle != nil {
		title = x.TurnTitle(id, session)
	}
	active, hasActive := 0.0, false
	if x.LastActive != nil {
		active, hasActive = x.LastActive(id)
	}
	// The core the terminal lives on: a phone paired with several computers
	// of one hc mesh lists it once.
	machineID := ""
	if isCoreID(id) && x.CoreIds != nil {
		machineID = x.CoreIds.Of(fromCoreID(id))
	}
	var usageLimit *UsageLimitInfo
	var disconnected *DisconnectedInfo
	var accountError *AccountErrorInfo
	if x.PaneHealth != nil {
		usageLimit, disconnected = x.PaneHealth(id, p)
	}
	if disconnected == nil && usageLimit == nil && x.PaneAccountError != nil {
		accountError = x.PaneAccountError(id, p)
	}
	sleeping := jsonx.Truthy(pane.Val("sleeping"))
	staleBlocked := disconnected == nil && usageLimit == nil && accountError == nil && !sleeping && status == "blocked" && call1(x.StaleBlocked, id, p)
	if staleBlocked {
		asks = false
		kind = ""
	}
	subRuns := false
	if x.SubagentsRunning != nil && !asks && !mainRuns && !sleeping && !staleBlocked && agentStr != "" &&
		disconnected == nil && usageLimit == nil && accountError == nil &&
		status != "working" && (status != "blocked" || agyIdle) {
		subRuns = x.SubagentsRunning(id, p, session)
	}
	runs := mainRuns || subRuns
	var schedResume *ScheduledResume
	if disconnected == nil && usageLimit != nil && status != "working" && !runs && !asks && x.ObserveUsageLimit != nil {
		schedResume = x.ObserveUsageLimit(id, usageLimit)
	}
	if schedResume == nil && x.ScheduledResume != nil {
		schedResume = x.ScheduledResume(id)
	}
	var schedSend *ScheduledSend
	if x.ScheduledSend != nil {
		schedSend = x.ScheduledSend(id)
	}
	permMode := ""
	if x.PermissionMode != nil {
		permMode = ParseObservedPermissionMode(x.PermissionMode(id, p))
	}
	var account AgentAccount
	onAccount := false
	if x.Account != nil {
		account, onAccount = x.Account(id, p)
	}
	if !onAccount && title == "" && !asks && !runs && !agyIdle && !staleBlocked && heldSession == nil && kind == "" && agy == "" && omp == nil && oc == "" && grok == "" && !hasTitleOverride && overlay == nil && !hasActive && machineID == "" && usageLimit == nil && disconnected == nil && accountError == nil && schedResume == nil && schedSend == nil && permMode == "" {
		return nil
	}
	// The overlay is this call's own: pane was merged from a copy of it.
	out := overlay
	if out == nil {
		out = jsonx.NewObject()
	}
	if machineID != "" {
		out.Set("machine_id", machineID)
	}
	if heldSession != nil {
		out.Set("agent_session", heldSession)
	}
	if hasActive {
		out.Set("last_active", active)
	}
	if hasTitleOverride && !jsSame(titleOverride, pane.Val("terminal_title_stripped")) {
		out.Set("terminal_title_stripped", titleOverride)
	}
	if title != "" {
		out.Set("turn_title", title)
	}
	switch {
	case asks:
		out.Set("agent_status", "blocked")
	case runs:
		out.Set("agent_status", "working")
	}
	if agyIdle && !subRuns {
		out.Set("agent_status", "idle")
	}
	if kind != "" {
		out.Set("blocked_kind", kind)
	}
	if staleBlocked && !runs {
		out.Set("agent_status", "idle")
		out.Set("blocked_kind", nil)
	}
	if agy != "" {
		out.Set("agent_session", obj("agent", "agy", "kind", "id", "value", agy))
	}
	if omp != nil {
		out.Set("agent_session", omp)
	}
	if oc != "" {
		out.Set("agent_session", obj("agent", "opencode", "kind", "id", "value", oc))
	}
	if grok != "" {
		out.Set("agent_session", obj("agent", "grok", "kind", "id", "value", grok))
	}
	if disconnected != nil {
		out.Delete("sleeping")
		if disconnected.Agent != "" {
			out.Set("agent", disconnected.Agent)
		}
		if disconnected.SessionID != "" && !jsonx.Truthy(value()) {
			out.Set("agent_session", obj("agent", disconnected.Agent, "kind", "id", "value", disconnected.SessionID))
		}
		out.Set("agent_status", "blocked")
		out.Set("blocked_kind", "disconnected")
		out.Set("disconnected", disconnected.JSON())
	} else if usageLimit != nil && status != "working" && !runs && !asks {
		out.Set("agent_status", "blocked")
		out.Set("blocked_kind", "usage_limit")
		out.Set("usage_limit", usageLimit.JSON())
	} else if accountError != nil && status != "working" && !runs && !asks {
		out.Set("agent_status", "blocked")
		out.Set("blocked_kind", "account_error")
		out.Set("account_error", accountError.JSON())
	}
	if schedResume != nil {
		out.Set("scheduled_resume", schedResume.JSON())
	}
	if schedSend != nil {
		out.Set("scheduled_send", schedSend.JSON())
	}
	if permMode != "" {
		out.Set("permission_mode", permMode)
	}
	if onAccount {
		out.Set("account", account.paneJSON())
	}
	return out
}
