package turnprep

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// TestG7BuildStream: goTurnStreamSettings' tiers, as exact bytes.
func TestG7BuildStream(t *testing.T) {
	for _, c := range []struct {
		in   StreamInputs
		want string
	}{
		{StreamInputs{ModelID: "gpt-4o", OverflowDir: "/o"},
			`{"modelSupportsReasoning":false,"modelServiceTiers":null,"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":60000,"requestHeaders":{},"overflowDir":"/o"}`},
		{StreamInputs{ModelID: "o3", Reasoning: true},
			`{"modelSupportsReasoning":true,"modelServiceTiers":null,"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":60000,"requestHeaders":{},"overflowDir":""}`},
		{StreamInputs{ModelID: "o3", Reasoning: true, Cron: true},
			`{"modelSupportsReasoning":true,"modelServiceTiers":null,"streamTimeoutMs":300000,"toolTimeoutMs":1200000,"chattyTimeoutMs":120000,"requestHeaders":{},"overflowDir":""}`},
		{StreamInputs{ModelID: "gemini-2.5-flash-image-nano-banana", Reasoning: true, IdleTimeout: 20000},
			`{"modelSupportsReasoning":true,"modelServiceTiers":null,"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":null,"requestHeaders":{},"overflowDir":""}`},
		{StreamInputs{ModelID: "Imagen-4", IdleTimeout: 900000},
			`{"modelSupportsReasoning":false,"modelServiceTiers":null,"streamTimeoutMs":900000,"toolTimeoutMs":600000,"chattyTimeoutMs":null,"requestHeaders":{},"overflowDir":""}`},
		{StreamInputs{ModelID: "gemini-4-hydrogen-high"},
			`{"modelSupportsReasoning":false,"modelServiceTiers":null,"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":60000,"requestHeaders":{},"overflowDir":""}`},
		{StreamInputs{ModelID: "o3", Reasoning: true, IdleTimeout: 20000},
			`{"modelSupportsReasoning":true,"modelServiceTiers":null,"streamTimeoutMs":20000,"toolTimeoutMs":600000,"chattyTimeoutMs":null,"requestHeaders":{},"overflowDir":""}`},
	} {
		if got := string(jsonx.Marshal(BuildStream(c.in))); got != c.want {
			t.Errorf("%+v:\n got %s\nwant %s", c.in, got, c.want)
		}
	}
	for id, want := range map[string]bool{"imagen-3": true, "x/imagen": true, "IMAGEN": true, "imagenx": false, "ximagen": false, "my_imagen_2": true, "nano-banana-pro": true, "Nano-Banana": false} {
		if imageGenModel(id) != want {
			t.Errorf("imageGenModel(%q) != %v", id, want)
		}
	}
}

// TestG7StreamIdleTimeout: normalizeLlmTimer of the stored value.
func TestG7StreamIdleTimeout(t *testing.T) {
	for raw, want := range map[string]float64{
		`{}`: 0, `{"network":1}`: 0, `{"network":{}}`: 0, `{"network":{"streamIdleTimeout":null}}`: 0,
		`{"network":{"streamIdleTimeout":"abc"}}`: 0, `{"network":{"streamIdleTimeout":-5}}`: 0,
		`{"network":{"streamIdleTimeout":5}}`: 10000, `{"network":{"streamIdleTimeout":"45000"}}`: 45000,
		`{"network":{"streamIdleTimeout":9e9}}`: 3600000,
	} {
		v, _ := jsonx.Parse([]byte(raw))
		o, _ := jsonx.AsObject(v)
		if got := StreamIdleTimeout(o); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
	if StreamIdleTimeout(nil) != 0 {
		t.Error("no row")
	}
}

// TestG7MCPDirect: toolTimeoutSettings' parseInt, the compare and adoption.
func TestG7MCPDirect(t *testing.T) {
	env := map[string]string{"ALMA_TOOL_TIMEOUT_MS": " 12abc", "ALMA_TOOL_TIMEOUT_LONG_MS": "-4", "ALMA_TOOL_TIMEOUT_MAX_MS": "0x10", "ALMA_TOOL_OVERFLOW": "0"}
	m := MCPDirectLimits(func(k string) string { return env[k] })
	if got := string(mcpDirectJSON(m)); got != `{"timeoutMs":12,"longTimeoutMs":14400000,"maxTimeoutMs":1800000,"overflow":false}` {
		t.Fatal(got)
	}
	d := MCPDirectLimits(func(string) string { return "" })
	if got := string(mcpDirectJSON(d)); got != `{"timeoutMs":300000,"longTimeoutMs":14400000,"maxTimeoutMs":1800000,"overflow":true}` {
		t.Fatal(got)
	}
	buf := captureLog(t)
	node := d
	p := &nodebridge.TurnPrepareResponse{ThreadID: "t", GoPrepare: &nodebridge.TurnGoPrepare{ID: "x"}, MCPDirect: &node}
	if o := checkMCPDirect(&Request{MCPDirect: &d}, p); !o.Agrees || p.MCPDirect == &node {
		t.Fatalf("%+v", o)
	}
	if o := checkMCPDirect(&Request{MCPDirect: &m}, p); o.Agrees || !strings.HasPrefix(o.Diff, "at 13:") {
		t.Fatalf("%+v", o)
	}
	// Node with no direct MCP: no part at all.
	p.MCPDirect = nil
	for _, o := range Check(&Request{MCPDirect: &d}, p) {
		if o.Part == "mcp direct" {
			t.Fatal("compared with no mcpDirect")
		}
	}
	_ = buf
}

// TestG7NodeStream: Node's wire fields read back in the same shape.
func TestG7NodeStream(t *testing.T) {
	var p nodebridge.TurnPrepareResponse
	if err := json.Unmarshal([]byte(`{"modelSupportsReasoning":true,"modelServiceTiers":["priority"],"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":null,"requestHeaders":{"x-b":"1","x-a":"2"},"overflowDir":"/o"}`), &p); err != nil {
		t.Fatal(err)
	}
	if got := string(jsonx.Marshal(nodeStream(&p))); got != `{"modelSupportsReasoning":true,"modelServiceTiers":["priority"],"streamTimeoutMs":240000,"toolTimeoutMs":600000,"chattyTimeoutMs":null,"requestHeaders":{"x-a":"2","x-b":"1"},"overflowDir":"/o"}` {
		t.Fatal(got)
	}
}

// TestG410StreamTiers: a gateway model's tiers and Fast's hint come out as
// Node's turn_run part has them.
func TestG410StreamTiers(t *testing.T) {
	chatty := 60000.0
	for _, c := range []struct {
		tiers []string
		fast  any
		hdr   map[string]string
	}{
		{[]string{"default", "priority"}, true, map[string]string{"x-alma-service-tier": "priority"}},
		{[]string{"default", "priority"}, false, map[string]string{"x-alma-service-tier": "default"}},
		{[]string{"default", "priority"}, nil, nil},
		{[]string{"flex"}, true, nil},
		{[]string{}, true, nil},
		{nil, true, nil},
	} {
		got := BuildStream(StreamInputs{ModelID: "gpt-6", Reasoning: true, ServiceTiers: c.tiers, Fast: c.fast, OverflowDir: "/o"})
		want := nodeStream(&nodebridge.TurnPrepareResponse{ModelSupportsReasoning: true, ModelServiceTiers: c.tiers,
			StreamTimeoutMs: 240000, ToolTimeoutMs: 600000, ChattyTimeoutMs: &chatty, RequestHeaders: c.hdr, OverflowDir: "/o"})
		if g, w := string(jsonx.Marshal(got)), string(jsonx.Marshal(want)); g != w {
			t.Errorf("%v %v:\n got %s\nwant %s", c.tiers, c.fast, g, w)
		}
	}
	if FastChoice("yes") != nil || FastChoice(nil) != nil || FastChoice(false) != false {
		t.Error("FastChoice")
	}
}
