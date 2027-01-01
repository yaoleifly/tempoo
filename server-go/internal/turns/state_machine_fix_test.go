package turns

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func TestTrackerStreamsDynamicToolDeltas(t *testing.T) {
	tr := &tracker{epoch: "ep-1"}
	in1 := jsjson.Obj("query", "hel")
	p1 := []ai.UIMessagePart{{
		Type:       "dynamic-tool",
		ToolName:   "mcp_search",
		ToolCallID: "call-1",
		State:      "input-streaming",
		Input:      in1,
	}}
	tr.init(p1)

	in2 := jsjson.Obj("query", "hello world")
	p2 := []ai.UIMessagePart{{
		Type:       "dynamic-tool",
		ToolName:   "mcp_search",
		ToolCallID: "call-1",
		State:      "input-streaming",
		Input:      in2,
	}}
	ds := tr.deltas("m1", "t1", p2)
	if len(ds) != 1 {
		t.Fatalf("expected 1 tool_input_append delta for dynamic-tool, got %d: %s", len(ds), ds)
	}
	var d1 struct {
		Type     string `json:"type"`
		InputKey string `json:"inputKey"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(ds[0], &d1); err != nil {
		t.Fatal(err)
	}
	if d1.Type != "tool_input_append" || d1.InputKey != "query" || d1.Text != "lo world" {
		t.Fatalf("unexpected dynamic-tool input delta: %+v", d1)
	}

	p3 := []ai.UIMessagePart{{
		Type:       "dynamic-tool",
		ToolName:   "mcp_search",
		ToolCallID: "call-1",
		State:      "output-available",
		Input:      in2,
		Output:     jsjson.Obj("hits", 3),
	}}
	ds2 := tr.deltas("m1", "t1", p3)
	if len(ds2) != 1 {
		t.Fatalf("expected 1 tool_output_set delta for dynamic-tool, got %d: %s", len(ds2), ds2)
	}
	var d2 struct {
		Type  string `json:"type"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(ds2[0], &d2); err != nil {
		t.Fatal(err)
	}
	if d2.Type != "tool_output_set" || d2.State != "output-available" {
		t.Fatalf("unexpected dynamic-tool output delta: %+v", d2)
	}
}

func TestSteerTurnRejectsOnceSettling(t *testing.T) {
	r := &Runner{turns: map[string]*turn{}}
	tr := &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "tu-1", ThreadID: "th-1"}}
	r.turns["tu-1"] = tr

	if live, _ := r.SteerTurn("tu-1"); !live {
		t.Fatal("expected SteerTurn=true before settling")
	}
	tr.settling.Store(true)
	if live, _ := r.SteerTurn("tu-1"); live {
		t.Fatal("expected SteerTurn=false once settling started")
	}
}
