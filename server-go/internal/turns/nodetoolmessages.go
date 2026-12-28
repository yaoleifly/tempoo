package turns

import (
	"encoding/json"

	"github.com/yetone/alma/server-go/ai"
)

// nodeToolMessages is what a tool that runs in Node is told of the
// conversation: how many results each earlier web search had, which is all
// any of them reads (webSearch.ts countPreviousWebSearchResults, for the
// numbers its citations go on from).
//
// The conversation itself stays here. It went along with every call once, so
// one 46 MB video in it was posted again for each `echo`, and past Node's
// 50 MB no tool ran in that chat any more (postmortem 604).
func nodeToolMessages(msgs []ai.ModelMessage) json.RawMessage {
	type output struct {
		Type  string `json:"type"`
		Value struct {
			Results []struct{} `json:"results"`
		} `json:"value"`
	}
	type part struct {
		Type       string `json:"type"`
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		Output     output `json:"output"`
	}
	type message struct {
		Role    string `json:"role"`
		Content []part `json:"content"`
	}
	told := []message{}
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		var parts []part
		for _, p := range m.Parts {
			if p.Type != "tool-result" || p.ToolName != "WebSearch" || p.Output == nil || p.Output.Type != "json" {
				continue
			}
			raw, err := json.Marshal(p.Output.Value)
			if err != nil {
				continue
			}
			told1 := part{Type: p.Type, ToolCallID: p.ToolCallID, ToolName: p.ToolName, Output: output{Type: "json"}}
			// Each result becomes {}: only their number is asked for.
			if json.Unmarshal(raw, &told1.Output.Value) != nil || len(told1.Output.Value.Results) == 0 {
				continue
			}
			parts = append(parts, told1)
		}
		if len(parts) > 0 {
			told = append(told, message{Role: m.Role, Content: parts})
		}
	}
	raw, _ := json.Marshal(told)
	return raw
}
