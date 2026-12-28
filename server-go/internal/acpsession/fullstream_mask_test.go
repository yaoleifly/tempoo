package acpsession

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// What a tool answered is masked before it becomes part of the reply, text and
// objects alike, and an object keeps its key order.
func TestStreamMasksToolResults(t *testing.T) {
	parts := []ai.StreamPart{
		{Type: "tool-input-start", ID: "c1", ToolName: "Bash"},
		{Type: "tool-result", ToolCallID: "c1", Output: "token=s3cret"},
		{Type: "tool-input-start", ID: "c2", ToolName: "Bash"},
		{Type: "tool-result", ToolCallID: "c2", Output: jsjson.Obj("z", "s3cret", "a", 1.0)},
		{Type: "finish"},
	}
	run := func(redact func(string) string) string {
		var last ai.UIMessage
		if err := ProcessFullStream(slices.Values(parts), StreamDeps{SideChannel: NewSideChannel(), Redact: redact}, func(m ai.UIMessage) bool {
			last = m
			return true
		}); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(last.Parts)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got := run(func(s string) string { return strings.ReplaceAll(s, "s3cret", "***") })
	if strings.Contains(got, "s3cret") || !strings.Contains(got, `"token=***"`) || !strings.Contains(got, `{"z":"***","a":1}`) {
		t.Fatalf("masked: %s", got)
	}
	if plain := run(nil); strings.ReplaceAll(plain, "s3cret", "***") != got {
		t.Fatalf("masking changed more than the secret:\n%s\n%s", plain, got)
	}
}
