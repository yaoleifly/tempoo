package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func hasTextMsg(t *testing.T, role string, parts ...map[string]any) *api.Message {
	t.Helper()
	m := benchMsgIn("t", "m1", role, "", 1)
	m.Message.Parts = nil
	for _, v := range parts {
		js, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var p api.Part
		if err := json.Unmarshal(js, &p); err != nil {
			t.Fatal(err)
		}
		m.Message.Parts = append(m.Message.Parts, p)
	}
	return &m
}

// The buttons under a reply show exactly when there are words to take.
func TestHasTextIsPlainTextNotBlank(t *testing.T) {
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	tool := func(name string, in, out any) map[string]any {
		return map[string]any{"type": "tool-" + name, "toolCallId": "c", "state": "output-available", "input": in, "output": out}
	}
	res := func(s string) any { return map[string]any{"result": s} }
	for name, c := range map[string]struct {
		role  string
		parts []map[string]any
		want  string
	}{
		"nothing":               {"assistant", nil, ""},
		"steps only":            {"assistant", []map[string]any{tool("Bash", map[string]any{"command": "ls"}, "x")}, ""},
		"blank words":           {"assistant", []map[string]any{text(" \n")}, ""},
		"words, then steps":     {"assistant", []map[string]any{text("Done."), tool("Bash", map[string]any{"command": "ls"}, "x")}, "Done."},
		"an answer":             {"assistant", []map[string]any{text("a"), tool("AttemptCompletion", res("the answer"), nil)}, "a\n\nthe answer"},
		"an answer by a server": {"assistant", []map[string]any{tool("mcp:alma.AttemptCompletion", res("b"), nil)}, "b"},
		"in its output":         {"assistant", []map[string]any{tool("attempt_completion", map[string]any{}, res("c"))}, "c"},
		"not that tool":         {"assistant", []map[string]any{tool("MyAttemptCompletion", res("d"), nil)}, ""},
		"only the sock":         {"assistant", []map[string]any{text("<span christmas></span>")}, ""},
		"a user's sock":         {"user", []map[string]any{text("<span christmas></span>")}, "<span christmas></span>"},
	} {
		m := hasTextMsg(t, c.role, c.parts...)
		if got := n3aPlainText(m); got != c.want && strings.TrimSpace(got) != c.want {
			t.Errorf("%s: text %q, want %q", name, got, c.want)
		}
		if got := n3aHasText(m); got != (c.want != "") {
			t.Errorf("%s: has text = %v", name, got)
		}
	}
}

// #814: a frame asks this of every step of every reply on screen; a name of
// 100 KB is answered from its end.
func TestIsCompletionLooksAtTheEnd(t *testing.T) {
	for n, want := range map[string]bool{"AttemptCompletion": true, "x:AttemptCompletion": true, "x.AttemptCompletion": true,
		"ATTEMPT_completion": true, "xAttemptCompletion": false, "AttemptCompletion ": false, "x:AttemptCompletion\n": false, "": false, "Bash": false} {
		if msgIsCompletion(n) != want {
			t.Errorf("%q: %v", n, !want)
		}
	}
	name := strings.Repeat("python3 -c 'load(a.b:c)'\n", 4000)
	t0 := time.Now()
	for i := 0; i < 1000; i++ {
		msgIsCompletion(name)
	}
	if d := time.Since(t0); d > 100*time.Millisecond { // the pattern took over a second
		t.Errorf("1000 looks at a 100 KB name took %v", d)
	}
}
