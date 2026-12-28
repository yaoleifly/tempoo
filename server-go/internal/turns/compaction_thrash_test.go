package turns

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// Single-flight compaction lock: concurrent callers on the same thread wait
// for the in-flight compaction instead of running duplicate compactions or
// reading stale uncompacted history (Discord: iamguantik).
func TestThreadCompactionSingleFlight(t *testing.T) {
	const tid = "th-singleflight-test"
	rel1, waited1, err := AcquireThreadCompaction(context.Background(), tid)
	if err != nil || waited1 {
		t.Fatalf("first acquire: waited=%v err=%v", waited1, err)
	}

	// TryAcquire reports busy and provides a waiter channel.
	if _, waiter, ok := TryAcquireThreadCompaction(tid); ok || waiter == nil {
		t.Fatalf("expected TryAcquire to see busy compaction")
	}

	// Second acquire blocks until first releases, and reports waited=true.
	done := make(chan bool, 1)
	go func() {
		rel2, waited2, err := AcquireThreadCompaction(context.Background(), tid)
		if err != nil {
			t.Errorf("second acquire failed: %v", err)
			done <- false
			return
		}
		rel2()
		done <- waited2
	}()

	select {
	case <-done:
		t.Fatal("second acquire returned before first released")
	case <-time.After(30 * time.Millisecond):
	}

	rel1()

	select {
	case waited2 := <-done:
		if !waited2 {
			t.Fatal("expected second acquire to report waited=true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second acquire did not unblock after first released")
	}

	// Context cancellation unblocks waiting caller cleanly.
	rel3, _, err := AcquireThreadCompaction(context.Background(), tid)
	if err != nil {
		t.Fatal(err)
	}
	defer rel3()
	cctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, waited, err := AcquireThreadCompaction(cctx, tid); err == nil || !waited {
		t.Fatalf("expected deadline error with waited=true, got waited=%v err=%v", waited, err)
	}
}

// Mid-turn convergence breaker: when real provider usage after a mid-turn
// compaction is still >= trigger, suspend mid-turn auto-compaction instead of
// looping every 2 steps and invalidating the prompt cache (Discord: iamguantik).
func TestMidTurnCompactionConvergenceCircuitBreaker(t *testing.T) {
	turnprep.ForgetWireStates()
	defer turnprep.ForgetWireStates()

	const tid = "th-midturn-breaker"
	cw := 1_000_000.0
	gate := newCompactGate(json.RawMessage(`{"enabled":true,"threshold":70}`), &cw, nil, false)
	if gate == nil {
		t.Fatal("nil gate")
	}
	last := 1.0
	bridgeCalls := 0
	c := &midTurnCompaction{
		turnID:   "turn-breaker",
		enabled:  true,
		gate:     gate,
		overhead: &overheadModel{systemTokens: 1000},
		apply:    &compactApply{threadID: tid},
		bridge: &fakeCompactBridge{answers: []func(nodebridge.TurnCompactRequest) *nodebridge.TurnCompactResponse{
			func(nodebridge.TurnCompactRequest) *nodebridge.TurnCompactResponse {
				bridgeCalls++
				return &nodebridge.TurnCompactResponse{Kind: "none"}
			},
		}},
		state: nodebridge.TurnCompactState{
			LastCompactionStep:    &last,
			VerifyAfterCompaction: true,
		},
	}

	// Step 3 (past 2-step spacing) receives real provider usage of 765k >= 700k trigger.
	inTok := 765_000
	outTok := 1_000
	out, _ := c.step(context.Background(), ai.PrepareStepOptions{
		StepNumber: 3,
		Steps:      []*ai.StepResult{{Usage: ai.Usage{InputTokens: &inTok, OutputTokens: &outTok}}},
	}, []ai.ModelMessage{{Role: "user", Content: "hi"}}, nil, func() {})
	if out != nil {
		t.Fatalf("expected breaker to skip compaction, got %d messages", len(out))
	}
	if bridgeCalls != 0 {
		t.Fatalf("expected zero bridge calls after breaker tripped, got %d", bridgeCalls)
	}
	if !c.state.Suspended || c.state.VerifyAfterCompaction {
		t.Fatalf("expected Suspended=true, VerifyAfterCompaction=false; got %+v", c.state)
	}
	if c.due(5) {
		t.Fatal("expected due(5) to be false once suspended")
	}
	if got := turnprep.ThrashFor(tid); got != "suspended" {
		t.Fatalf("expected thread thrash state suspended, got %v", got)
	}
	if got := turnprep.ThrashSuspendedAtFor(tid); got != 766_000 {
		t.Fatalf("expected suspended baseline 766000, got %v", got)
	}
}

// Threshold-aware compaction target mirrors electron/context-compactor.ts so
// lower user thresholds (e.g. 65%) leave real headroom below the threshold
// instead of targeting 60% and tripping the breaker (Discord: Fragile Heart).
func TestCompactionTargetTokenLimitWithThreshold(t *testing.T) {
	cases := []struct {
		name      string
		cw, fixed float64
		ratio     float64
		threshold float64
		want      float64
	}{
		{"65% on 272k no overhead", 272_000, 0, 1, 65, 132_600},
		{"65% on 272k with overhead", 272_000, 10_000, 1, 65, 122_600},
		{"65% on 272k with 2x ratio", 272_000, 10_000, 2, 65, 56_300},
		{"80% unchanged", 200_000, 0, 1, 80, 120_000},
		{"90% unchanged", 200_000, 0, 1, 90, 120_000},
		{"20% floor scales down", 200_000, 40_000, 1, 20, 15_000},
		{"0 defaults to 80%", 200_000, 0, 1, 0, 120_000},
	}
	for _, tc := range cases {
		if got := compactionTargetTokenLimitWithThreshold(tc.cw, tc.fixed, tc.ratio, tc.threshold); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Mid-turn convergence verification runs during the 2-step cooldown (step 2
// after compacting at step 1), suspends with baseline on failure, clears stale
// thrash on convergence, and re-arms once context grows meaningfully above the
// suspended baseline (Discord: Fragile Heart).
func TestMidTurnVerifyCooldownAndSuspendedReArm(t *testing.T) {
	turnprep.ForgetWireStates()
	defer turnprep.ForgetWireStates()

	const tid = "th-midturn-rearm"
	cw := 272_000.0
	gate := newCompactGate(json.RawMessage(`{"enabled":true,"threshold":65}`), &cw, nil, false)
	if gate == nil {
		t.Fatal("nil gate")
	}
	var thrashEvents []struct {
		phase string
		at    float64
	}
	last := 1.0
	bridgeCalls := 0
	c := &midTurnCompaction{
		turnID:   "turn-rearm",
		threadID: tid,
		enabled:  true,
		gate:     gate,
		overhead: &overheadModel{systemTokens: 1000},
		onThrash: func(phase string, suspendedAt float64) {
			thrashEvents = append(thrashEvents, struct {
				phase string
				at    float64
			}{phase, suspendedAt})
		},
		bridge: &fakeCompactBridge{answers: []func(nodebridge.TurnCompactRequest) *nodebridge.TurnCompactResponse{
			func(nodebridge.TurnCompactRequest) *nodebridge.TurnCompactResponse {
				bridgeCalls++
				return &nodebridge.TurnCompactResponse{Kind: "none"}
			},
		}},
		state: nodebridge.TurnCompactState{
			LastCompactionStep:    &last,
			VerifyAfterCompaction: true,
		},
	}

	// Step 2 is inside the 2-step cooldown (2-1 < 2), so due(2) is false,
	// yet shouldCheckStep(2) MUST be true so VerifyAfterCompaction runs.
	if c.due(2) {
		t.Fatal("expected due(2) to be false inside 2-step cooldown")
	}
	if !c.shouldCheckStep(2) {
		t.Fatal("expected shouldCheckStep(2) to be true when VerifyAfterCompaction is set")
	}

	// Step 2 measures 180k (>= 65% of 272k = 176,800): trips breaker with baseline 180k.
	in180 := 180_000
	out0 := 0
	c.step(context.Background(), ai.PrepareStepOptions{
		StepNumber: 2,
		Steps:      []*ai.StepResult{{Usage: ai.Usage{InputTokens: &in180, OutputTokens: &out0}}},
	}, []ai.ModelMessage{{Role: "user", Content: "hi"}}, nil, func() {})
	if !c.state.Suspended || c.state.SuspendedAtTokens != 180_000 || c.state.VerifyAfterCompaction {
		t.Fatalf("expected suspended at 180000, got %+v", c.state)
	}
	if turnprep.ThrashFor(tid) != "suspended" || turnprep.ThrashSuspendedAtFor(tid) != 180_000 {
		t.Fatalf("unexpected thread thrash state: %v @ %v", turnprep.ThrashFor(tid), turnprep.ThrashSuspendedAtFor(tid))
	}
	if len(thrashEvents) != 1 || thrashEvents[0].phase != "suspended" || thrashEvents[0].at != 180_000 {
		t.Fatalf("unexpected onThrash events: %+v", thrashEvents)
	}

	// Step 3 (past cooldown) is flat at 195k (< re-arm threshold 207,200): stays suspended, zero bridge calls.
	if !c.shouldCheckStep(3) {
		t.Fatal("expected shouldCheckStep(3) to be true past cooldown even while suspended")
	}
	in195 := 195_000
	c.step(context.Background(), ai.PrepareStepOptions{
		StepNumber: 3,
		Steps:      []*ai.StepResult{{Usage: ai.Usage{InputTokens: &in195, OutputTokens: &out0}}},
	}, []ai.ModelMessage{{Role: "user", Content: "hi"}}, nil, func() {})
	if !c.state.Suspended || bridgeCalls != 0 {
		t.Fatalf("expected still suspended with 0 bridge calls, suspended=%v calls=%d", c.state.Suspended, bridgeCalls)
	}

	// Step 4 grew to 210k (>= 207,200): re-arms, deletes thread thrash, and proceeds to compaction bridge.
	in210 := 210_000
	c.step(context.Background(), ai.PrepareStepOptions{
		StepNumber: 4,
		Steps:      []*ai.StepResult{{Usage: ai.Usage{InputTokens: &in210, OutputTokens: &out0}}},
	}, []ai.ModelMessage{{Role: "user", Content: "hi"}}, nil, func() {})
	if c.state.Suspended || c.state.SuspendedAtTokens != 0 {
		t.Fatalf("expected re-armed after growth, got %+v", c.state)
	}
	if bridgeCalls != 1 {
		t.Fatalf("expected compaction bridge call after re-arm, got %d", bridgeCalls)
	}
	if turnprep.ThrashFor(tid) != nil || turnprep.ThrashSuspendedAtFor(tid) != 0 {
		t.Fatalf("expected thread thrash cleared, got %v @ %v", turnprep.ThrashFor(tid), turnprep.ThrashSuspendedAtFor(tid))
	}
	if len(thrashEvents) != 2 || thrashEvents[1].phase != "delete" {
		t.Fatalf("expected delete thrash event, got %+v", thrashEvents)
	}

	// When VerifyAfterCompaction succeeds (< trigger), stale thread thrash is cleared.
	turnprep.RecordPresendStateWithBaseline(tid, 0, false, "suspended", 180_000)
	c.state.VerifyAfterCompaction = true
	in120 := 120_000
	c.step(context.Background(), ai.PrepareStepOptions{
		StepNumber: 5,
		Steps:      []*ai.StepResult{{Usage: ai.Usage{InputTokens: &in120, OutputTokens: &out0}}},
	}, []ai.ModelMessage{{Role: "user", Content: "hi"}}, nil, func() {})
	if c.state.VerifyAfterCompaction || c.state.Suspended {
		t.Fatalf("expected clean verification, got %+v", c.state)
	}
	if turnprep.ThrashFor(tid) != nil {
		t.Fatalf("expected stale thread thrash cleared on verify pass, got %v", turnprep.ThrashFor(tid))
	}
}

func TestTurnNoteAndTakeThrashUpdate(t *testing.T) {
	tr := &turn{p: &nodebridge.TurnPrepareResponse{TurnID: "t1"}}
	tr.noteThrashUpdate("suspended", 180_000)
	got := tr.takeThrashUpdate()
	if got == nil || got.Phase != "suspended" || got.SuspendedAtTokens != 180_000 {
		t.Fatalf("unexpected thrash update: %+v", got)
	}
	if again := tr.takeThrashUpdate(); again != nil {
		t.Fatalf("expected takeThrashUpdate to consume once, got %+v", again)
	}
	tr.noteThrashUpdate("delete", 0)
	got = tr.takeThrashUpdate()
	if got == nil || got.Phase != "delete" || got.SuspendedAtTokens != 0 {
		t.Fatalf("unexpected delete thrash update: %+v", got)
	}
}

func TestNewCompactionSeedsThreadSuspendedState(t *testing.T) {
	tid := "thrash-seed-midturn"
	turnprep.RecordPresendStateWithBaseline(tid, 0, false, "suspended", 180_000)
	t.Cleanup(func() { turnprep.RecordPresendState(tid, 0, false, "delete") })

	cw := 272_000.0
	tr := &turn{
		r: &Runner{Bridge: &fakeCompactBridge{}},
		p: &nodebridge.TurnPrepareResponse{
			TurnID:              "turn-seed",
			ThreadID:            tid,
			AutoCompactSettings: json.RawMessage(`{"enabled":true,"threshold":65}`),
			ContextWindow:       &cw,
			HasSummaryModel:     true,
		},
	}
	c := tr.newCompaction(nil, nil)
	if !c.state.Suspended || c.state.SuspendedAtTokens != 180_000 {
		t.Fatalf("expected newCompaction to seed suspended@180000 from thread state, got %+v", c.state)
	}
}

// Cross-model family switch (e.g. Gemini 510k -> Claude Opus ~750k heuristic on
// 1M window, 70% threshold): pre-send does not trust Gemini's smaller token
// count or inherit its wireRatio, and triggers a single clean compaction before
// sending an oversized uncompacted request (Discord: iamguantik).
func TestDecideTurnStartCrossModelFamilySwitch(t *testing.T) {
	if !turnprep.CrossModelFamily("google:gemini-2.5-pro", "anthropic:claude-opus-4-6") {
		t.Fatal("expected Gemini -> Claude to be cross-model family")
	}
	if turnprep.CrossModelFamily("anthropic:claude-sonnet-4-5", "anthropic:claude-opus-4-6") {
		t.Fatal("expected Claude -> Claude to stay same family")
	}

	// Build a conversation whose heuristic estimate is ~750k tokens (CJK/logs),
	// while Gemini's stored usage was only 510k (51% < 70%).
	bigCJK := strings.Repeat("日志记录检查上下文压缩", 136_000) // ~1.5M CJK chars -> ~750k heuristic tokens
	raw := `{
		"threadId": "th-cross-model",
		"rows": [
			{"id": "th--u1", "uiId": "u1", "role": "user", "metadata": {}},
			{"id": "th--a1", "uiId": "a1", "role": "assistant", "metadata": {"usage": {"inputTokens": 500000, "outputTokens": 10000}}},
			{"id": "th--u2", "uiId": "u2", "role": "user", "metadata": {}}
		],
		"messages": [
			{"id": "u1", "role": "user", "parts": [{"type": "text", "text": "` + bigCJK + `"}]},
			{"id": "a1", "role": "assistant", "parts": [{"type": "text", "text": "ok"}]},
			{"id": "u2", "role": "user", "parts": [{"type": "text", "text": "继续"}]}
		],
		"systemPrompt": "You are helpful.",
		"toolDefinitionTokens": 5000,
		"fixedOverheadTokens": 5010,
		"contextWindow": 1000000,
		"threshold": 70,
		"configuredKeepRecentMessages": 1,
		"wireRatio": 0.68,
		"thrash": null,
		"crossModelFamily": true
	}`
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	in, _ := jsonx.AsObject(v)
	d, err := DecideTurnStartCompaction(in)
	if err != nil {
		t.Fatal(err)
	}
	if !d.ShouldCompact {
		t.Fatalf("expected cross-model Gemini->Claude switch to trigger pre-send compact, got %+v", d)
	}
	if d.WireRatio != 1 || d.RememberWireRatio {
		t.Fatalf("expected wireRatio reset to 1 without remembering old ratio, got ratio=%v remember=%v", d.WireRatio, d.RememberWireRatio)
	}
}

func cachedToolHandoffStep() *ai.StepResult {
	one, zero := 1, 0
	handoff := &ai.StepResult{Usage: ai.Usage{InputTokens: &one, OutputTokens: &zero,
		InputTokenDetails: ai.InputTokenDetails{CacheReadTokens: &one}}}
	handoff.Response.Messages = []ai.ModelMessage{{Role: "tool", Parts: []ai.ModelPart{{Type: "tool-result", ToolCallID: "call"}}}}
	return handoff
}

func TestToolHandoffDoesNotConsumeCompactionVerification(t *testing.T) {
	handoff := cachedToolHandoffStep()
	high, one := 180_000, 1
	overhead := 100.0
	cw, last := 272_000.0, 1.0
	c := &midTurnCompaction{
		enabled:            true,
		gate:               newCompactGate(json.RawMessage(`{"enabled":true,"threshold":65}`), &cw, nil, false),
		overhead:           &overheadModel{systemTokens: overhead},
		rememberedOverhead: &overhead,
		state:              nodebridge.TurnCompactState{LastCompactionStep: &last, VerifyAfterCompaction: true},
	}
	msgs := []ai.ModelMessage{ai.UserMessage("short local history")}
	step := func(n int, result *ai.StepResult) {
		c.step(context.Background(), ai.PrepareStepOptions{StepNumber: n, Steps: []*ai.StepResult{result}}, msgs, nil, func() {})
	}
	step(2, handoff)
	if !c.state.VerifyAfterCompaction {
		t.Fatal("handoff consumed pending verification")
	}
	step(3, &ai.StepResult{Usage: ai.Usage{InputTokens: &high}})
	step(4, handoff)
	if !c.state.Suspended || c.state.SuspendedAtTokens != float64(high) {
		t.Fatal("handoff cleared suspension")
	}
	if *handoff.Usage.InputTokens != 1 {
		t.Fatal("changed accounting")
	}
	step(5, &ai.StepResult{Usage: ai.Usage{InputTokens: &one}})
	if c.state.Suspended {
		t.Fatal("ordinary small measurement did not re-arm")
	}
}
