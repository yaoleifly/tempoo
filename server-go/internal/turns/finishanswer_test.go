package turns

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func fptr(v float64) *float64 { return &v }

func TestFinishAnswerCompleted(t *testing.T) {
	reason := "stop"
	overview := ""
	p := &nodebridge.TurnPrepareResponse{ThreadID: "th1", ProviderID: "pv", ModelID: "m1",
		AutoCompactSettings: json.RawMessage(`{"enabled":true,"threshold":80}`),
		GoEntered:           &nodebridge.TurnEnteredFacts{Source: "feishu", HasSource: true, CronRunID: nil, HasCronRunID: true}}
	tr := &turn{r: &Runner{}, p: p, finIngredients: &nodebridge.TurnFinalizeResponse{PerfOffsetMs: fptr(1000), GenerationRequestedAt: fptr(500)}}
	o := &nodebridge.TurnOutcome{MessageStorageID: "a1", TraceByGo: true, TurnEndReason: &reason, AlmaNotificationOverview: &overview,
		TotalUsage:        json.RawMessage(`{"inputTokens":120000,"outputTokens":4,"totalTokens":120004,"inputTokenDetails":{"cacheReadTokens":null},"outputTokenDetails":{}}`),
		LastStreamAtMs:    fptr(2000.6),
		ToolTimingTracker: nodebridge.TurnToolTiming{Durations: map[string]float64{"x": 1}},
		AfterTurnByGo:     []string{"skill", "memory", "didReceive"}}
	a := tr.buildFinishAnswer(o, false, &FinishFacts{ChannelMapped: true, Window: 128000, MaxOut: fptr(8192)})
	if a.completedWhy != "" {
		t.Fatal(a.completedWhy)
	}
	want := `{"threadId":"th1","assistantMessageId":"a1","source":"feishu","channelMapped":true,"cronRunId":null,"model":"m1","providerId":"pv",` +
		`"usage":{"inputTokens":120000,"outputTokens":4,"totalTokens":120004},"toolCallsCount":1,"durationMs":501,"turnEndReason":"stop"}`
	if got := string(jsonx.Marshal(a.completed)); got != want {
		t.Fatalf("completed\n got %s\nwant %s", got, want)
	}
	if got := string(jsonx.Marshal(a.usageUpdate)); got != `{"threadId":"th1","usagePercent":93.8,"totalTokens":120004,"contextWindow":128000}` {
		t.Fatalf("usage %s", got)
	}
	// 120004 > 128000 - 8192
	if a.usageOverflow == nil {
		t.Fatal("no overflow")
	}
	if len(a.afterTurnSteps) != 3 || a.afterTurnSteps[0] != "didReceive" || a.afterTurnSteps[1] != "memory" || a.afterTurnSteps[2] != "skill" {
		t.Fatalf("steps %v", a.afterTurnSteps)
	}
	// A captured stream error: no completion; no usage: no didReceive.
	o.TotalUsage = nil
	a = tr.buildFinishAnswer(o, true, &FinishFacts{Window: 128000})
	if a.completed != nil || a.completedWhy != "" || a.usageWhy == "" || len(a.afterTurnSteps) != 2 {
		t.Fatalf("captured: %+v", a)
	}
}

func TestIsOverflowJS(t *testing.T) {
	if isOverflowJS(90000, 0, 0, 128000, nil) { // reserve 32000: usable 96000
		t.Fatal("90000 overflows")
	}
	if !isOverflowJS(97000, 0, 0, 128000, fptr(0)) { // 0 || OUTPUT_TOKEN_MAX
		t.Fatal("97000 does not overflow")
	}
	if isOverflowJS(1e9, 0, 0, 0, nil) {
		t.Fatal("no window overflows")
	}
}

// TestUsagePercentRoundsLikeJS: Math.round(tokens/window*100*10)/10 as JS
// rounds it — 148.5 and 239.5 after the product's own rounding, no fused
// multiply-subtract (the wide set's two mismatches).
func TestUsagePercentRoundsLikeJS(t *testing.T) {
	for _, c := range []struct{ tokens, window, want float64 }{
		{19008, 128000, 14.9}, {30656, 128000, 24}, {120004, 128000, 93.8},
	} {
		tokens, window := c.tokens, c.window
		pct := tokens / window * 100
		if got := mathRound(pct*10) / 10; got != c.want {
			t.Errorf("%v/%v: %v, want %v", tokens, window, got, c.want)
		}
	}
}

func TestFinishAnswerUsesACPContextTokens(t *testing.T) {
	reason := "stop"
	p := &nodebridge.TurnPrepareResponse{
		ThreadID:            "th1",
		ProviderID:          "codex-acp",
		ModelID:             "gpt-6.3-astra",
		AutoCompactSettings: json.RawMessage(`{"enabled":true,"threshold":80}`),
		GoEntered:           &nodebridge.TurnEnteredFacts{Source: "chat", HasSource: true},
	}
	tr := &turn{r: &Runner{}, p: p, finIngredients: &nodebridge.TurnFinalizeResponse{PerfOffsetMs: fptr(0), GenerationRequestedAt: fptr(0)}}
	// Cumulative outputTokens (68,108) on top of inputTokens (159,870) would falsely overflow 258,400 - 32,000 = 226,400.
	o := &nodebridge.TurnOutcome{
		MessageStorageID: "a1",
		TraceByGo:        true,
		TurnEndReason:    &reason,
		TotalUsage:       json.RawMessage(`{"inputTokens":159870,"outputTokens":68108,"totalTokens":227978,"inputTokenDetails":{"cacheReadTokens":157280},"outputTokenDetails":{"reasoningTokens":7656}}`),
		ACPContextTokens: 159870,
		LastStreamAtMs:   fptr(1000),
	}
	a := tr.buildFinishAnswer(o, false, &FinishFacts{Window: 258400, MaxOut: fptr(32000)})
	if got := string(jsonx.Marshal(a.usageUpdate)); got != `{"threadId":"th1","usagePercent":61.9,"totalTokens":159870,"contextWindow":258400}` {
		t.Fatalf("usageUpdate = %s, want 159870 (61.9%%)", got)
	}
	if a.usageOverflow != nil {
		t.Fatalf("unexpected overflow with ACPContextTokens=159870: %s", jsonx.Marshal(a.usageOverflow))
	}
}
