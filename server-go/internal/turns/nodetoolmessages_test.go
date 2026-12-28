package turns

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
)

// A tool call tells Node only what a tool there reads: not a video in the
// conversation, which once made each call too large for Node to take.
func TestNodeToolMessages(t *testing.T) {
	video := "data:video/mp4;base64," + strings.Repeat("A", 60<<20)
	search := func(id string, results ...any) ai.ModelPart {
		return ai.ModelPart{Type: "tool-result", ToolCallID: id, ToolName: "WebSearch",
			Output: &provider.ToolResultOutput{Type: "json", Value: map[string]any{"query": "bees", "results": results}}}
	}
	page := map[string]any{"title": "Bees", "content": strings.Repeat("buzz ", 1000)}
	msgs := []ai.ModelMessage{
		ai.UserMessage("look at bees"),
		{Role: "assistant", Parts: []ai.ModelPart{{Type: "file", MediaType: "video/mp4", Data: video}}},
		{Role: "tool", Parts: []ai.ModelPart{
			search("s1", page, page, page),
			{Type: "tool-result", ToolCallID: "b", ToolName: "Bash", Output: &provider.ToolResultOutput{Type: "json", Value: map[string]any{"results": []any{1}}}},
		}},
		{Role: "tool", Parts: []ai.ModelPart{
			{Type: "tool-result", ToolCallID: "e", ToolName: "WebSearch", Output: &provider.ToolResultOutput{Type: "error-text", Value: "timed out"}},
			search("s2"),
		}},
		{Role: "tool", Parts: []ai.ModelPart{search("s3", page)}},
	}
	result := func(id, results string) string {
		return `{"role":"tool","content":[{"type":"tool-result","toolCallId":"` + id + `","toolName":"WebSearch","output":{"type":"json","value":{"results":` + results + `}}}]}`
	}
	if got, want := string(nodeToolMessages(msgs)), "["+result("s1", "[{},{},{}]")+","+result("s3", "[{}]")+"]"; got != want {
		t.Fatalf("got  %s\nwant %s", got[:min(len(got), 600)], want)
	}
	if got := string(nodeToolMessages(nil)); got != "[]" || !json.Valid([]byte(got)) {
		t.Fatalf("nothing: %s", got)
	}
}
