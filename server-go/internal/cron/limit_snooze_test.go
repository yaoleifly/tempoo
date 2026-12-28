package cron

import (
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestCronLimitSnoozeAndWatchdogGrace(t *testing.T) {
	h := newHarness(t)
	defer h.s.Stop()

	// Seed a job and open run.
	job := mkObj("id", "j1", "name", "Morning check", "enabled", true, "executionMode", "isolated", "prompt", "check status")
	h.s.jobs = []any{job}
	runID := h.s.startRun("j1")
	nowMS := h.clock.Load()
	resetISO := time.UnixMilli(nowMS + 10*60_000).UTC().Format(time.RFC3339)

	// 1. cronLimitInfo detects recoverable 429 with resetAt and flags billing quota without reset.
	lim, resetMS, quota := cronLimitInfo(mkObj("details", mkObj("statusCode", float64(429), "resetAt", resetISO)))
	if !lim || resetMS != nowMS+10*60_000 || quota {
		t.Fatalf("cronLimitInfo 429 = (%v, %d, %v)", lim, resetMS, quota)
	}
	limQ, resetQ, quotaQ := cronLimitInfo(mkObj("details", mkObj("code", "insufficient_quota")))
	if !limQ || resetQ != 0 || !quotaQ {
		t.Fatalf("billing quota without resetAt = (%v, %d, %v)", limQ, resetQ, quotaQ)
	}

	// 2. Usage-limit generation_error snoozes the active run instead of failing it.
	info := &activeGen{
		jobID:          "j1",
		threadID:       "th1",
		runID:          runID,
		startedAt:      nowMS,
		lastActivityAt: nowMS,
	}
	jk := mapKey("j1")
	h.s.active[jk] = info

	h.s.onGenerationError(info, mkObj(
		"threadId", "th1",
		"error", "Usage limit reached",
		"details", mkObj("statusCode", float64(429), "resetAt", resetISO),
	))

	if info.limitRetries != 1 {
		t.Fatalf("limitRetries = %d, want 1", info.limitRetries)
	}
	wantWake := nowMS + 10*60_000 + cronLimitMarginMS
	if info.snoozedUntil != wantWake {
		t.Fatalf("snoozedUntil = %d, want %d", info.snoozedUntil, wantWake)
	}
	if h.s.retry[jk] == nil {
		t.Fatalf("expected snooze retry timer to be armed")
	}
	// Run record carries snoozedUntil and remains open (completedAt == nil).
	var runRec *jsonx.Object
	for _, r := range h.s.runs {
		if get(r, "id") == runID {
			runRec, _ = jsonx.AsObject(r)
		}
	}
	if runRec == nil || runRec.Val("completedAt") != nil || runRec.Val("snoozeReason") != "usage_limit" || runRec.Val("snoozedUntil") == nil {
		t.Fatalf("expected open snoozed run record, got %v", runRec)
	}

	// 3. Watchdog evaluateRun must NOT fail or time out a snoozed run even after 9 minutes.
	if v := h.s.evaluateRun(info, nowMS+9*60_000); v != nil {
		t.Fatalf("watchdog should skip snoozed run, got %+v", v)
	}

	// 4. cronAutoResumeOn respects general.autoResumeUsageLimit (default true).
	if !cronAutoResumeOn(mkObj("general", mkObj())) {
		t.Fatalf("expected cronAutoResumeOn default true")
	}
	if cronAutoResumeOn(mkObj("general", mkObj("autoResumeUsageLimit", false))) {
		t.Fatalf("expected cronAutoResumeOn false when disabled")
	}
}

func TestCronLimitSnoozeOnTextOnlyACPUsageLimit(t *testing.T) {
	h := newHarness(t)
	defer h.s.Stop()

	// A captured stream error from an ACP adapter (Codex's -32603 Internal
	// error) reaches cron as formatted text only: no details, no statusCode,
	// no code. It must still count as a usage limit.
	acpErr := "Error: Internal error: You have hit your usage limit.\n" +
		"Error: Internal error: You have hit your usage limit."
	lim, resetMS, quota := cronLimitInfo(mkObj("threadId", "th1", "error", acpErr))
	if !lim || resetMS != 0 || quota {
		t.Fatalf("text-only usage limit = (%v, %d, %v), want (true, 0, false)", lim, resetMS, quota)
	}
	// Used-up credit has no reset to wait for: it is said at once.
	if lim, resetMS, quota := cronLimitInfo(mkObj("error", "Error: Internal error: Your workspace is out of credits. Add credits to continue.")); !lim || resetMS != 0 || !quota {
		t.Fatalf("text-only out of credits = (%v, %d, %v), want (true, 0, true)", lim, resetMS, quota)
	}
	if lim, _, _ := cronLimitInfo(mkObj("error", "Error: boom")); lim {
		t.Fatal("a plain error is not a usage limit")
	}

	job := mkObj("id", "j1", "name", "Check in", "enabled", true, "executionMode", "main", "prompt", "check")
	h.s.jobs = []any{job}
	runID := h.s.startRun("j1")
	nowMS := h.clock.Load()
	info := &activeGen{
		jobID:          "j1",
		threadID:       "th1",
		runID:          runID,
		startedAt:      nowMS,
		lastActivityAt: nowMS,
	}
	jk := mapKey("j1")
	h.s.active[jk] = info

	h.s.onGenerationError(info, mkObj("threadId", "th1", "error", acpErr))

	if info.limitRetries != 1 || info.snoozedUntil != nowMS+cronLimitBackoffMS[0] || h.s.retry[jk] == nil {
		t.Fatalf("text-only usage limit did not snooze: limitRetries=%d snoozedUntil=%d timer=%v",
			info.limitRetries, info.snoozedUntil, h.s.retry[jk] != nil)
	}
	for _, r := range h.s.runs {
		if get(r, "id") == runID {
			rec, _ := jsonx.AsObject(r)
			if rec == nil || rec.Val("completedAt") != nil || rec.Val("snoozeReason") != "usage_limit" {
				t.Fatalf("expected open snoozed run record, got %v", rec)
			}
		}
	}
}
