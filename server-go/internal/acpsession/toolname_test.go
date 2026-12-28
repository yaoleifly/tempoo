package acpsession

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// toolPartOf runs one call through the stream and gives the part it left.
func toolPartOf(t *testing.T, name string, input any) ai.UIMessagePart {
	t.Helper()
	var last ai.UIMessage
	parts := []ai.StreamPart{
		{Type: "tool-input-start", ID: "c1", ToolName: name},
		{Type: "tool-call", ToolCallID: "c1", ToolName: name, Input: input},
		{Type: "tool-result", ToolCallID: "c1", ToolName: name, Output: "ok"},
	}
	err := ProcessFullStream(func(yield func(ai.StreamPart) bool) {
		for _, p := range parts {
			if !yield(p) {
				return
			}
		}
	}, StreamDeps{
		ToolParent:    func(string) string { return "" },
		IsAsyncLaunch: func(string) bool { return false },
		TaskSession:   func(string) string { return "" },
		SideChannel:   NewSideChannel(),
	}, func(m ai.UIMessage) bool { last = m; return true })
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range last.Parts {
		if p.ToolCallID == "c1" {
			return p
		}
	}
	t.Fatal("no tool part")
	return ai.UIMessagePart{}
}

func nameOf(t *testing.T, p ai.UIMessagePart) string {
	t.Helper()
	n, _ := p.Extra.Get("toolName")
	s, _ := n.(string)
	if p.Type != "tool-"+s {
		t.Fatalf("type and toolName differ: %.40q %.40q", p.Type, s)
	}
	return s
}

// #814: a script given as the call's name is stored once, in the input.
func TestScriptAsToolNameIsStoredOnce(t *testing.T) {
	script := "cat <<'EOF' > notes.md\n" + strings.Repeat("一行文字 and more\n", 4000) + "EOF"
	for label, c := range map[string]struct {
		name string
		in   any
	}{
		"as it is":  {script, jsjson.Obj("command", script)},
		"in quotes": {"`" + script + "`", jsjson.Obj("command", script)},
		"in a list": {script, jsjson.Obj("command", []any{"bash", "-lc", script})},
	} {
		n := nameOf(t, toolPartOf(t, c.name, c.in))
		if len(n) > toolNameMax+len("…") || !utf8.ValidString(n) || !strings.HasPrefix(c.name, strings.TrimSuffix(n, "…")) {
			t.Errorf("%s: name of %d bytes: %.60q", label, len(n), n)
		}
	}
	// Nothing else has the words: they stay.
	if n := nameOf(t, toolPartOf(t, script, jsjson.Obj("path", "notes.md"))); n != script {
		t.Errorf("a title the input does not have was cut to %d bytes", len(n))
	}
	if n := nameOf(t, toolPartOf(t, "Read file", jsjson.Obj("path", "notes.md"))); n != "Read file" {
		t.Errorf("short name: %q", n)
	}
}
