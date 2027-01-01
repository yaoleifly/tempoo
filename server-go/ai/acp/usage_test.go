package acp

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

func mustObj(t *testing.T, s string) *jsjson.Object {
	t.Helper()
	var o jsjson.Object
	if err := o.UnmarshalJSON([]byte(s)); err != nil {
		t.Fatal(err)
	}
	return &o
}

func iv(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// Discord: Xmegz — Claude Code turns recorded 0 tokens.
func TestPromptUsage(t *testing.T) {
	u := promptUsage(mustObj(t, `{"stopReason":"end_turn","usage":{"inputTokens":12,"outputTokens":340,"cachedReadTokens":20000,"cachedWriteTokens":1500,"totalTokens":21852}}`))
	if iv(u.InputTokens.Total) != 21512 || iv(u.InputTokens.NoCache) != 12 || iv(u.InputTokens.CacheRead) != 20000 || iv(u.InputTokens.CacheWrite) != 1500 || iv(u.OutputTokens.Total) != 340 || u.OutputTokens.Reasoning != nil {
		t.Fatalf("claude-agent-acp usage: %+v %+v", u.InputTokens, u.OutputTokens)
	}
	u = promptUsage(mustObj(t, `{"usage":{"inputTokens":1000,"outputTokens":50,"cachedReadTokens":800,"totalTokens":1050,"thoughtTokens":20}}`))
	if iv(u.InputTokens.Total) != 1000 || iv(u.InputTokens.NoCache) != 200 || iv(u.OutputTokens.Text) != 30 || iv(u.OutputTokens.Reasoning) != 20 {
		t.Fatalf("cache inside inputTokens: %+v %+v", u.InputTokens, u.OutputTokens)
	}
	for _, s := range []string{`{"stopReason":"end_turn"}`, `{"usage":null}`, `{"usage":{"totalTokens":3}}`} {
		if u := promptUsage(mustObj(t, s)); u.InputTokens.Total != nil || u.OutputTokens.Total != nil {
			t.Fatalf("%s: want empty usage, got %+v", s, u)
		}
	}
	if u := promptUsage(nil); u.InputTokens.Total != nil {
		t.Fatal("nil response")
	}
}

// Discord: tangcuyu — agy's PromptResponse sums every request of the turn
// (2,086,358 on a 1,048,576 window): the turn measures the latest used.
func TestWithContextUsed(t *testing.T) {
	sum := promptUsage(mustObj(t, `{"usage":{"inputTokens":2086358,"outputTokens":9000,"cachedReadTokens":1600000,"totalTokens":2095358}}`))
	u := withContextUsed(sum, 174000)
	if iv(u.InputTokens.Total) != 174000 || iv(u.OutputTokens.Total) != 9000 {
		t.Fatalf("scaled: %+v %+v", u.InputTokens, u.OutputTokens)
	}
	if *u.InputTokens.NoCache+*u.InputTokens.CacheRead+*u.InputTokens.CacheWrite != 174000 || *u.InputTokens.CacheRead != 133438 {
		t.Fatalf("cache split: %+v", u.InputTokens)
	}
	if iv(sum.InputTokens.Total) != 2086358 {
		t.Fatalf("the response's usage was changed in place")
	}
	if u.Spent != sum || sum.Spent != nil {
		t.Fatal("the turn's sum must go along with the scaled counts")
	}
	one := promptUsage(mustObj(t, `{"usage":{"inputTokens":80000,"outputTokens":500,"totalTokens":80500}}`))
	if withContextUsed(one, 90000) != one || withContextUsed(one, 0) != one {
		t.Fatal("a one-request turn keeps the response's counts")
	}
	alone := withContextUsed(emptyUsage(), 42000)
	if iv(alone.InputTokens.Total) != 42000 || iv(alone.OutputTokens.Total) != 0 {
		t.Fatalf("used alone: %+v %+v", alone.InputTokens, alone.OutputTokens)
	}
	n := mustObj(t, `{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":174000,"size":1048576}}`)
	if used, ok := contextUsedOf(n); !ok || used != 174000 {
		t.Fatalf("contextUsedOf = %d %v", used, ok)
	}
	if _, ok := contextUsedOf(mustObj(t, `{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk"}}`)); ok {
		t.Fatal("not a usage_update")
	}
}

// X: @Karmiator — a Codex turn of many tool calls was recorded at the size of
// its last request, a twentieth of what it had used. The step still measures
// the context, and carries the turn's sum for the usage records.
func TestTurnSumReachesTheStep(t *testing.T) {
	a := newFakeAgent()
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		sid := p.GetString("sessionId")
		for _, used := range []int{150000, 174000} {
			a.update(sid, jsjson.Obj("sessionUpdate", "usage_update", "used", used, "size", 258400))
		}
		a.update(sid, jsjson.Obj("sessionUpdate", "agent_message_chunk", "content", text("done")))
		return jsjson.Obj("stopReason", "end_turn", "usage", jsjson.Obj("inputTokens", 480000, "cachedReadTokens", 1600000,
			"cachedWriteTokens", 6358, "outputTokens", 9000, "thoughtTokens", 4000, "totalTokens", 2095358)), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true})
	defer m.ForceCleanup()
	prompt := "x"
	res := ai.StreamText(context.Background(), ai.StreamTextOptions{Model: m, PromptOptions: ai.PromptOptions{Prompt: &prompt}})
	steps, err := res.Steps()
	if err != nil || len(steps) != 1 {
		t.Fatalf("%d steps, %v", len(steps), err)
	}
	u := steps[0].Usage
	if iv(u.InputTokens) != 174000 || iv(u.OutputTokens) != 9000 {
		t.Fatalf("the step measures %v in, %v out", iv(u.InputTokens), iv(u.OutputTokens))
	}
	s := u.Spent()
	if iv(s.InputTokens) != 2086358 || iv(s.OutputTokens) != 9000 || iv(s.TotalTokens) != 2095358 ||
		iv(s.InputTokenDetails.CacheReadTokens) != 1600000 || iv(s.InputTokenDetails.CacheWriteTokens) != 6358 || iv(s.OutputTokenDetails.ReasoningTokens) != 4000 {
		t.Fatalf("spent %s", jsjson.MarshalString(s))
	}
	if got := jsjson.MarshalString(u); got != jsjson.MarshalString(ai.Usage{InputTokens: u.InputTokens, InputTokenDetails: u.InputTokenDetails,
		OutputTokens: u.OutputTokens, OutputTokenDetails: u.OutputTokenDetails, TotalTokens: u.TotalTokens, Raw: u.Raw}) {
		t.Fatalf("the sum shows in the step's JSON: %s", got)
	}
}
