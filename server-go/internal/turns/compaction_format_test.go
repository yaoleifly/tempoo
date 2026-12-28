package turns

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestJSPrefixUTF16(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
		ok   bool
	}{
		{"abc", 2, "ab", true},
		{"abc", 9, "abc", true},
		{"a😀b", 3, "a😀", true},
		{"a😀b", 2, "", false}, // inside the surrogate pair
		{"é😀", 1, "é", true},
	} {
		got, ok := jsPrefix(c.s, c.n)
		if got != c.want || ok != c.ok {
			t.Errorf("jsPrefix(%q, %d) = %q %v", c.s, c.n, got, ok)
		}
	}
	if s, ok := jsSuffix("a😀b", 3); s != "b" || !ok {
		t.Errorf("jsSuffix %q %v", s, ok)
	}
}

func c4Msgs(t *testing.T, raw string) []any {
	t.Helper()
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v.([]any)
}

func TestKeepIndexByTurns(t *testing.T) {
	msgs := c4Msgs(t, `[
		{"role":"user","content":"<context_summary>old</context_summary>"},
		{"role":"user","content":"one"},
		{"role":"assistant","content":"r1"},
		{"role":"user","content":"two"},
		{"role":"assistant","content":"r2"},
		{"role":"tool","content":[]},
		{"role":"user","content":"three"}
	]`)
	for _, c := range []struct {
		k    float64
		want int
	}{{0, 7}, {1, 6}, {2, 3}, {3, 1}, {9, 0}} {
		got, err := keepIndexByTurns(msgs, c.k)
		if err != nil || got != c.want {
			t.Errorf("keepIndexByTurns(k=%v) = %d %v, want %d", c.k, got, err, c.want)
		}
	}
}

func TestFirstToolCallIDOfKeptTail(t *testing.T) {
	if got := firstToolCallIDOfKeptTail(c4Msgs(t, `[{"role":"user","content":"x"}]`)); got != nil {
		t.Fatalf("no call: %v", got)
	}
	msgs := c4Msgs(t, `[{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"tool-call","toolCallId":"c1","toolName":"Bash","input":{}}]},
		{"role":"assistant","content":[{"type":"tool-call","toolCallId":"c2","toolName":"Bash","input":{}}]}]`)
	if got := firstToolCallIDOfKeptTail(msgs); got != "c1" {
		t.Fatalf("first call: %v", got)
	}
}

// After a compaction the model is told the task again: the user's words, not
// the context (date, mood, rules) their message was sent with.
func TestLatestUserObjectiveIsWhatTheUserWrote(t *testing.T) {
	context := "[Context: EMOTION SYSTEM — " + strings.Repeat("rule ", 500) + "]\n\n[Message sent-at: 2026-12-28 03:00:00 Mon]"
	user := func(texts ...string) any {
		parts := make([]any, len(texts))
		for i, s := range texts {
			p := jsonx.NewObject()
			p.Set("type", "text")
			p.Set("text", s)
			parts[i] = p
		}
		m := jsonx.NewObject()
		m.Set("role", "user")
		m.Set("content", parts)
		return m
	}
	for _, c := range []struct {
		name, want string
		msgs       []any
	}{
		{"words", "把第三章改完", []any{user(context, "an older ask"), user(context, "把第三章改完")}},
		{"pictures alone", "", []any{user(context, "an older ask"), user(context)}},
		{"long", "改" + strings.Repeat("长", 1199) + "...", []any{user(context, "改"+strings.Repeat("长", 3000))}},
		{"no context", "plain ask", []any{user("plain ask")}},
	} {
		got, err := latestUserObjective(c.msgs)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}
