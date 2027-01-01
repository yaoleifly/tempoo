package herdr

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestParseAccountErrorTextAndScreen(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		knownError bool
		wantKind   string
	}{
		{"claude not logged in", "Not logged in · Please run /login", false, AccountErrorLoggedOut},
		{"claude api auth failed", "API Error: 401 authentication_failed: Invalid bearer token", true, AccountErrorLoggedOut},
		{"oauth expired", "Your OAuth token has expired. Please run /login to continue.", false, AccountErrorLoggedOut},
		{"claude banned replies", "API Error: Your account can't receive replies from Claude right now.", false, AccountErrorBanned},
		{"account suspended", "Error: Your account has been suspended due to policy violation.", false, AccountErrorBanned},
		{"region blocked", "unsupported_country_region_territory: not available in your region", false, AccountErrorBanned},
		{"billing low", "Your credit balance is too low to access the Anthropic API.", false, AccountErrorBilling},
		{"billing with reset is not account error", "insufficient_quota: resets at 5:00 PM", false, ""},
		{"normal code discussion login", "I fixed the login handler and updated the 401 test assertion.", false, ""},
		{"normal code discussion banned", "Added a banned_users column to the SQLite schema.", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseAccountErrorText(tc.text, tc.knownError)
			if tc.wantKind == "" {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil || got.Kind != tc.wantKind {
				t.Fatalf("got %+v, want kind %q", got, tc.wantKind)
			}
		})
	}

	screen := "────────────────────────────\nNot logged in · Please run /login\n────────────────────────────\n❯ \n"
	if got := ParseScreenAccountError(screen); got == nil || got.Kind != AccountErrorLoggedOut {
		t.Fatalf("ParseScreenAccountError = %+v, want logged_out", got)
	}

	// Transcript detection across Claude, Codex, and pi.
	claudeLines := []string{
		`{"type":"user","message":{"role":"user","content":"fix bug"}}`,
		`{"type":"assistant","isApiErrorMessage":true,"apiError":"authentication_failed","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]}}`,
	}
	if got := TranscriptAccountError("claude", claudeLines); got == nil || got.Kind != AccountErrorLoggedOut {
		t.Fatalf("claude transcript = %+v", got)
	}
	// Newer user turn clears prior error.
	claudeRecovered := append(append([]string(nil), claudeLines...), `{"type":"user","message":{"role":"user","content":"retry"}}`)
	if got := TranscriptAccountError("claude", claudeRecovered); got != nil {
		t.Fatalf("claude recovered should be nil, got %+v", got)
	}

	codexLines := []string{
		`{"type":"event_msg","payload":{"type":"error","message":"403 Forbidden: Your account has been suspended."}}`,
	}
	if got := TranscriptAccountError("codex", codexLines); got == nil || got.Kind != AccountErrorBanned {
		t.Fatalf("codex transcript = %+v", got)
	}

	piLines := []string{
		`{"type":"message","message":{"role":"assistant","stopReason":"error","errorMessage":"401 Unauthorized: invalid api key"}}`,
	}
	if got := TranscriptAccountError("pi", piLines); got == nil || got.Kind != AccountErrorLoggedOut {
		t.Fatalf("pi transcript = %+v", got)
	}
}

func TestEvaluateFailoverSmartThreshold(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	// 1. Logged out / banned / billing -> immediate handoff regardless of auto-resume.
	for _, kind := range []string{AccountErrorLoggedOut, AccountErrorBanned, AccountErrorBilling} {
		dec := EvaluateFailover(&FailoverSignal{Kind: kind, Message: "err"}, true, now)
		if dec.Action != "handoff" {
			t.Fatalf("kind %s: got %+v, want handoff", kind, dec)
		}
	}

	// 2. Short 5h limit (<= 15m) WITH auto-resume armed -> wait_resume.
	shortLimit := &FailoverSignal{
		Kind: "usage_limit",
		UsageLimit: &UsageLimitInfo{
			Message:    "5-hour limit reached",
			WindowKind: UsageLimitWindow5h,
			ResetAt:    now.Add(10 * time.Minute).UnixMilli(),
		},
		ScheduledResume: &ScheduledResume{PaneID: "p1", SendAt: now.Add(10*time.Minute + 30*time.Second).UnixMilli(), Auto: true},
	}
	if dec := EvaluateFailover(shortLimit, true, now); dec.Action != "wait_resume" {
		t.Fatalf("short limit with auto-resume: got %+v, want wait_resume", dec)
	}

	// 3. Same short limit when auto-resume is OFF or not armed -> handoff.
	if dec := EvaluateFailover(shortLimit, false, now); dec.Action != "handoff" {
		t.Fatalf("short limit auto-resume off: got %+v, want handoff", dec)
	}
	shortNoSched := *shortLimit
	shortNoSched.ScheduledResume = nil
	if dec := EvaluateFailover(&shortNoSched, true, now); dec.Action != "handoff" {
		t.Fatalf("short limit without scheduled resume: got %+v, want handoff", dec)
	}

	// 4. Long limit (> 15m) -> handoff immediately.
	longLimit := &FailoverSignal{
		Kind: "usage_limit",
		UsageLimit: &UsageLimitInfo{
			Message:    "5-hour limit reached",
			WindowKind: UsageLimitWindow5h,
			ResetAt:    now.Add(25 * time.Minute).UnixMilli(),
		},
		ScheduledResume: &ScheduledResume{PaneID: "p1", SendAt: now.Add(25 * time.Minute).UnixMilli(), Auto: true},
	}
	if dec := EvaluateFailover(longLimit, true, now); dec.Action != "handoff" {
		t.Fatalf("long limit: got %+v, want handoff", dec)
	}

	// 5. Weekly / monthly limit -> handoff even if reset is 5m away.
	weeklyLimit := &FailoverSignal{
		Kind: "usage_limit",
		UsageLimit: &UsageLimitInfo{
			Message:    "weekly limit reached",
			WindowKind: UsageLimitWindowWeekly,
			ResetAt:    now.Add(5 * time.Minute).UnixMilli(),
		},
		ScheduledResume: &ScheduledResume{PaneID: "p1", SendAt: now.Add(5 * time.Minute).UnixMilli(), Auto: true},
	}
	if dec := EvaluateFailover(weeklyLimit, true, now); dec.Action != "handoff" {
		t.Fatalf("weekly limit: got %+v, want handoff", dec)
	}

	// 6. Unknown reset time -> handoff.
	unknownLimit := &FailoverSignal{
		Kind:       "usage_limit",
		UsageLimit: &UsageLimitInfo{Message: "You've hit your usage limit."},
	}
	if dec := EvaluateFailover(unknownLimit, true, now); dec.Action != "handoff" {
		t.Fatalf("unknown reset: got %+v, want handoff", dec)
	}
}

func TestSelectFailoverCandidatesPriority(t *testing.T) {
	installed := []string{"claude", "codex", "agy", "pi"}
	accounts := []AgentAccount{
		{ID: "acc_work", Name: "work", Agent: "claude", Dir: "/tmp/claude-work"},
		{ID: "acc_off", Name: "signedout", Agent: "claude", Dir: "/tmp/claude-off"},
		{ID: "acc_cx2", Name: "cx2", Agent: "codex", Dir: "/tmp/codex-2"},
	}
	quotas := []QuotaSnapshot{
		{Provider: "claude", Label: "", MinLeftPercent: 0, Exhausted: true},
		{Provider: "claude", Label: "work", MinLeftPercent: 40, Exhausted: false},
		{Provider: "codex", Label: "", MinLeftPercent: 90, Exhausted: false},
		{Provider: "codex", Label: "cx2", MinLeftPercent: 0, Exhausted: true},
		{Provider: "agy", Label: "", MinLeftPercent: 95, Exhausted: false},
	}
	signedIn := func(a AgentAccount) bool { return a.ID != "acc_off" }

	viable, skipped := SelectFailoverCandidates("claude", "", []string{"agy"}, installed, accounts, quotas, signedIn, map[string]bool{"claude": true, "codex": true})
	// Expected order:
	// 1. claude (work) — same agent alternate signed-in account FIRST (even though codex has 90%!)
	// 2. codex (default) — verified with 90% left
	// 3. pi (default) — unverified installed fallback
	if len(viable) != 3 {
		t.Fatalf("viable = %+v (len %d), want 3; skipped = %+v", viable, len(viable), skipped)
	}
	if viable[0].Agent != "claude" || viable[0].AccountID != "acc_work" || !viable[0].SameAgent {
		t.Fatalf("expected claude:acc_work first, got %+v", viable[0])
	}
	if viable[1].Agent != "codex" || viable[1].AccountID != "" {
		t.Fatalf("expected codex default second, got %+v", viable[1])
	}
	if viable[2].Agent != "pi" {
		t.Fatalf("expected pi third, got %+v", viable[2])
	}

	// Skipped should include: agy (already failed), claude:acc_off (not signed in), codex:acc_cx2 (quota exhausted).
	skipReasons := map[string]string{}
	for _, s := range skipped {
		skipReasons[TargetKey(s.Agent, s.AccountID)] = s.ExcludedReason
	}
	if skipReasons["agy"] != "already failed on this task" ||
		skipReasons["claude:acc_off"] != "not signed in" ||
		skipReasons["codex:acc_cx2"] != "quota exhausted" {
		t.Fatalf("unexpected skipped reasons: %+v", skipReasons)
	}
}

func TestTaskWatchesTransferPreservesTaskAndBotMeta(t *testing.T) {
	now := 1_700_000_000_000.0
	changes := 0
	ws := NewTaskWatches(filepath.Join(t.TempDir(), "watches.json"), func() float64 { return now }, func() { changes++ })
	ws.Watch(obj(
		"paneId", "w1:p1",
		"threadId", "room-1",
		"botId", "bot-dev",
		"roomThreadId", "room-1",
		"task", "Fix auth flow and merge",
		"workspace", "Alma",
		"workspaceId", "w1",
		"agent", "claude",
		"projectId", "proj-1",
	))
	now += 5000
	moved := ws.Transfer("w1:p1", "w1:p9", "codex", "acc_2", "Alma", "w1", "claude", "", "usage_limit")
	if moved == nil {
		t.Fatal("Transfer returned nil")
	}
	if ws.Get("w1:p1") != nil {
		t.Fatal("old pane still watched")
	}
	cur := ws.Get("w1:p9")
	if cur == nil {
		t.Fatal("new pane not watched")
	}
	if cur.Val("threadId") != "room-1" || cur.Val("botId") != "bot-dev" || cur.Val("roomThreadId") != "room-1" ||
		cur.Val("task") != "Fix auth flow and merge" || cur.Val("agent") != "codex" || cur.Val("account") != "acc_2" ||
		watchHandoffCount(cur) != 1 {
		t.Fatalf("transferred watch mismatch: %s", jsonx.MarshalString(cur))
	}
	if failed := watchFailedTargets(cur); len(failed) != 1 || failed[0] != "claude" {
		t.Fatalf("failedTargets = %v", failed)
	}
	if changes < 2 {
		t.Fatalf("expected onChange fired, got %d", changes)
	}
}

func TestTaskFollowAutoFailoverAndShortLimitWait(t *testing.T) {
	now := float64(time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC).UnixMilli())
	ws := NewTaskWatches("", func() float64 { return now }, nil)
	ws.Watch(obj("paneId", "p1", "threadId", "main", "task", "Ship feature", "workspace", "Alma", "workspaceId", "w1", "agent", "claude"))

	var mu sync.Mutex
	var stops []TaskStop
	var failovers []string
	var sched *ScheduledResume
	var paneObj *jsonx.Object
	autoFailoverErr := error(nil)
	var timers []func()

	tf := NewTaskFollow(TaskFollowOptions{
		Watches: ws,
		Retries: &TransportRetries{},
		OnStop:  func(s TaskStop) { mu.Lock(); stops = append(stops, s); mu.Unlock() },
		Snapshot: func() any {
			return obj("panes", []any{obj("pane_id", "p1", "agent_status", "blocked")})
		},
		Online: func() bool { return true },
		PaneSession: func(paneID string) *jsonx.Object {
			return paneObj
		},
		Items: func(string) ([]any, bool) { return nil, false },
		ReadScreen: func(string) (string, error) {
			return "", nil
		},
		AutoResumeOn:    func() bool { return true },
		ScheduledResume: func(string) *ScheduledResume { return sched },
		AutoFailover: func(w *jsonx.Object, sig *FailoverSignal) (string, error) {
			failovers = append(failovers, sig.Kind)
			if autoFailoverErr != nil {
				return "", autoFailoverErr
			}
			ws.Transfer("p1", "p2", "codex", "", "Alma", "w1", "claude", "", sig.Kind)
			return "p2", nil
		},
		ListCandidates: func(string) ([]FailoverCandidate, []FailoverCandidate) {
			return nil, []FailoverCandidate{{Agent: "codex", ExcludedReason: "quota exhausted"}}
		},
		Now: func() float64 { return now },
		After: func(_ float64, fn func()) func() {
			timers = append(timers, fn)
			return func() {}
		},
		Log: func(string, ...any) {},
	})

	// Case 1: Short 5h limit (8m) with auto-resume armed -> waits silently, no failover, no OnStop.
	resetSoon := int64(now) + int64((8*time.Minute)/time.Millisecond)
	paneObj = obj("pane_id", "p1", "agent", "claude", "agent_status", "blocked", "usage_limit", obj("message", "5-hour limit reached", "window_kind", "5h", "reset_at", float64(resetSoon)))
	sched = &ScheduledResume{PaneID: "p1", SendAt: resetSoon + 30_000, Auto: true}
	tf.Follow(obj("pane_id", "p1", "from", "working", "to", "blocked"))
	timers[len(timers)-1]()
	if len(failovers) != 0 || len(stops) != 0 {
		t.Fatalf("short limit should wait silently: failovers=%v stops=%d", failovers, len(stops))
	}

	// Case 2: Logged out -> immediate silent auto-handoff to p2!
	paneObj = obj("pane_id", "p1", "agent", "claude", "agent_status", "blocked", "account_error", obj("kind", AccountErrorLoggedOut, "message", "Not logged in · Please run /login"))
	sched = nil
	tf.Follow(obj("pane_id", "p1", "from", "working", "to", "blocked"))
	timers[len(timers)-1]()
	if len(failovers) != 1 || failovers[0] != AccountErrorLoggedOut || len(stops) != 0 {
		t.Fatalf("logged_out should silently auto-handoff: failovers=%v stops=%d", failovers, len(stops))
	}
	if ws.Get("p1") != nil || ws.Get("p2") == nil {
		t.Fatalf("expected watch transferred to p2")
	}

	// Case 3: No candidate left -> falls through to OnStop with FailoverSignal in StopBrief!
	ws.Watch(obj("paneId", "p1", "threadId", "main", "task", "Ship feature", "workspace", "Alma", "workspaceId", "w1", "agent", "claude"))
	autoFailoverErr = ErrNoFailoverCandidate
	tf.Follow(obj("pane_id", "p1", "from", "working", "to", "blocked"))
	timers[len(timers)-1]()
	if len(stops) != 1 || stops[0].FailoverSignal == nil || stops[0].FailoverSignal.Kind != AccountErrorLoggedOut {
		t.Fatalf("expected escalation stop with FailoverSignal, got %+v", stops)
	}
	brief := StopBrief(stops[0])
	if !strings.Contains(brief, "was logged out / failed authentication") || !strings.Contains(brief, "NO backup coding agent or account is available") {
		t.Fatalf("StopBrief missing failover guidance:\n%s", brief)
	}
}

func TestHandoffAndCandidatesRoutes(t *testing.T) {
	now := 1_700_000_000_000.0
	rt := &Runtime{
		Watches: NewTaskWatches("", func() float64 { return now }, nil),
		Retries: &TransportRetries{},
		Resume:  &ResumeScheduler{},
		Hub:     NewHerdrHub(nil, nil, HerdrHubOptions{}),
	}
	rt.Watches.Watch(obj("paneId", "w1:p1", "threadId", "main", "task", "Finish API", "workspace", "Alma", "workspaceId", "w1", "agent", "claude"))
	rt.Resume.Schedule("w1:p1", int64(now)+3600_000, "Continue")

	var gotIn HandoffPaneInput
	var handedOff [2]string
	svc := &Service{
		Runtime: rt,
		QuotaAccounts: func(context.Context) []QuotaSnapshot {
			return []QuotaSnapshot{
				{Provider: "claude", Label: "", MinLeftPercent: 0, Exhausted: true},
				{Provider: "codex", Label: "", MinLeftPercent: 80, Exhausted: false},
			}
		},
		HandoffPane: func(_ context.Context, in HandoffPaneInput) (*HandoffPaneOutput, error) {
			gotIn = in
			return &HandoffPaneOutput{
				PaneID:      "w1:p9",
				Agent:       in.ToAgent,
				AccountID:   in.ToAccountID,
				Workspace:   "Alma",
				WorkspaceID: "w1",
				Cwd:         "/tmp/alma",
			}, nil
		},
		OnPaneHandedOff: func(_ context.Context, oldPane, newPane string) {
			handedOff = [2]string{oldPane, newPane}
		},
	}

	r := router.New("")
	svc.registerB88(r)

	// 1. GET /api/herdr/failover-candidates?pane=w1:p1
	candBody := jsonx.MarshalString(routetest.Obj(t, r, "GET", "/api/herdr/failover-candidates?pane=w1:p1", "", 200))
	if !strings.Contains(candBody, `"agent":"codex"`) {
		t.Fatalf("expected codex candidate, got %s", candBody)
	}

	// 2. POST /api/herdr/handoff (auto-picks codex, transfers watch, cancels old resume)
	body := jsonx.MarshalString(routetest.Obj(t, r, "POST", "/api/herdr/handoff", `{"pane":"w1:p1"}`, 200))
	if !strings.Contains(body, `"pane_id":"w1:p9"`) || !strings.Contains(body, `"followed":true`) || !strings.Contains(body, `Herdr chat started: w1:p9 [codex] in \"Alma\"`) {
		t.Fatalf("unexpected handoff body: %s", body)
	}
	if gotIn.FromPane != "w1:p1" || gotIn.ToAgent != "codex" {
		t.Fatalf("unexpected HandoffPaneInput: %+v", gotIn)
	}
	if handedOff != [2]string{"w1:p1", "w1:p9"} {
		t.Fatalf("OnPaneHandedOff = %v", handedOff)
	}
	if rt.Watches.Get("w1:p1") != nil || rt.Watches.Get("w1:p9") == nil {
		t.Fatalf("watch not transferred cleanly")
	}
	if rt.Resume.Get("w1:p1") != nil {
		t.Fatalf("old pane ResumeScheduler was not cancelled")
	}
}
