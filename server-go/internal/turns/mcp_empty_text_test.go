package turns

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

func countEmptyToolResultText(msgs []ai.ModelMessage) int {
	n := 0
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		for _, p := range m.Parts {
			if p.Type != "tool-result" || p.Output == nil || p.Output.Type != "content" {
				continue
			}
			for _, c := range p.Output.Content {
				if c.Type == "text" && c.Text == "" {
					n++
				}
			}
		}
	}
	return n
}

// Captured from a real thread wedged on Kimi k3.2-flash: the MCP server
// returned a non-empty text item followed by an empty text item.
func TestMCPModelOutputEmptyTextBlocks(t *testing.T) {
	mo := mcpModelOutput(decodeJS(t, `{"content":[{"type":"text","text":"{\"ok\":true,\"value\":true}"},{"type":"text","text":""}],"isError":false}`))
	b, _ := json.Marshal(mo)
	gotNorm, _ := jsjson.Normalize(b)
	wantNorm, _ := jsjson.Normalize([]byte(`{"type":"content","value":[{"type":"text","text":"{\"ok\":true,\"value\":true}"}]}`))
	if string(gotNorm) != string(wantNorm) {
		t.Errorf("got %s\nwant %s", gotNorm, wantNorm)
	}
}

func TestMCPModelOutputEmptyTextEdgeCases(t *testing.T) {
	// Only empty text -> non-empty JSON text value.
	raw := `{"content":[{"type":"text","text":""}],"isError":false}`
	mo := mcpModelOutput(decodeJS(t, raw))
	b, _ := json.Marshal(mo)
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	s, ok := decoded["value"].(string)
	if decoded["type"] != "text" || !ok || s == "" {
		t.Errorf("expected non-empty JSON text fallback, got %s", b)
	}

	// Whitespace-only text stays.
	moWS := mcpModelOutput(decodeJS(t, `{"content":[{"type":"text","text":" "},{"type":"text","text":"\n"},{"type":"text","text":""}]}`))
	if moWS.Type != "content" || len(moWS.Content) != 2 || moWS.Content[0].Text != " " || moWS.Content[1].Text != "\n" {
		t.Errorf("whitespace text should be preserved, got %+v", moWS)
	}

	// Embedded text resource with empty text and a uri -> uri reference, no empty text.
	moRes := mcpModelOutput(decodeJS(t, `{"content":[{"type":"resource","resource":{"uri":"file:///x","text":""}}]}`))
	if moRes.Type != "content" || len(moRes.Content) != 1 || moRes.Content[0].Text == "" {
		t.Errorf("resource with empty text should not emit empty text block, got %+v", moRes)
	}
}

func TestConvertHistoryMCPStripsEmptyTextBlocks(t *testing.T) {
	ui := `{"id":"a1","role":"assistant","parts":[{"type":"step-start"},{"type":"tool-opencli-mcp__js","toolCallId":"tool_eF4i7pJcxfwQowe3dhWQvttz","state":"output-available","input":{"code":"nodeRepl.write(1)"},"output":{"content":[{"type":"text","text":"{\"ok\":true,\"value\":true}"},{"type":"text","text":""}],"isError":false}}]}`
	msgs, err := ConvertHistory(&TurnHistoryRequest{
		Messages:        []json.RawMessage{json.RawMessage(ui)},
		MCPTools:        []string{"opencli-mcp__js"},
		GalleryCacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("ConvertHistory: %v", err)
	}
	if n := countEmptyToolResultText(msgs); n != 0 {
		t.Fatalf("expected 0 empty tool-result text blocks, got %d", n)
	}
}

func TestSanitizeModelMessagesEmptyTextBlocks(t *testing.T) {
	msgs := []ai.ModelMessage{
		{
			Role: "tool",
			Parts: []ai.ModelPart{{
				Type:       "tool-result",
				ToolCallID: "c1",
				ToolName:   "opencli-mcp__js",
				Output: &provider.ToolResultOutput{
					Type: "content",
					Content: []provider.ToolResultContent{
						{Type: "text", Text: `{"ok":true,"value":true}`},
						{Type: "text", Text: ""},
					},
				},
			}},
		},
		{
			Role: "tool",
			Parts: []ai.ModelPart{{
				Type:       "tool-result",
				ToolCallID: "c2",
				ToolName:   "srv__noop",
				Output: &provider.ToolResultOutput{
					Type: "content",
					Content: []provider.ToolResultContent{
						{Type: "text", Text: ""},
					},
				},
			}},
		},
	}
	out := sanitizeModelMessages(msgs)
	if n := countEmptyToolResultText(out); n != 0 {
		t.Fatalf("sanitizeModelMessages left %d empty text blocks", n)
	}
	// Second tool result must still carry a non-empty body.
	o2 := out[1].Parts[0].Output
	if o2.Type != "text" {
		t.Fatalf("expected fallback text output for all-empty content, got %+v", o2)
	}
	b, _ := json.Marshal(o2)
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	s, ok := decoded["value"].(string)
	if !ok || s == "" {
		t.Fatalf("fallback output value should be a non-empty string: %s", b)
	}
}

func TestStripEmptyToolResultTextsPrepareStepPath(t *testing.T) {
	clean := []ai.ModelMessage{
		{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "hi"}}},
	}
	if got, n := stripEmptyToolResultTexts(clean); n != 0 || &got[0] != &clean[0] {
		t.Fatalf("clean input should come back unchanged without allocation")
	}

	poisoned := []ai.ModelMessage{
		{
			Role: "tool",
			Parts: []ai.ModelPart{{
				Type:       "tool-result",
				ToolCallID: "c1",
				ToolName:   "opencli-mcp__js",
				Output: &provider.ToolResultOutput{
					Type: "content",
					Content: []provider.ToolResultContent{
						{Type: "text", Text: "ok"},
						{Type: "text", Text: ""},
					},
				},
			}},
		},
	}
	origJSON, _ := json.Marshal(poisoned)
	out, n := stripEmptyToolResultTexts(poisoned)
	if n != 1 {
		t.Fatalf("expected 1 dropped empty block, got %d", n)
	}
	if countEmptyToolResultText(out) != 0 || len(out[0].Parts[0].Output.Content) != 1 {
		t.Fatalf("unexpected stripped output: %+v", out)
	}
	// Input slice must not be mutated in place (shared with step history).
	afterJSON, _ := json.Marshal(poisoned)
	if string(origJSON) != string(afterJSON) {
		t.Fatalf("input messages mutated in place: before %s after %s", origJSON, afterJSON)
	}
}
