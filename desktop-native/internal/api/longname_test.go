package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// An ACP agent's title for a shell call is the whole script (#814). The
// part keeps the first line's worth of it; what goes back to the server,
// and an export, have it whole.
func TestLongToolNameIsCut(t *testing.T) {
	script := "python3 -c '" + strings.Repeat("打印 print(1)\n", 4000) + "'"
	for _, c := range []struct {
		what string
		part map[string]any
	}{
		{"tool-", map[string]any{"type": "tool-" + script, "toolName": script, "toolCallId": "a", "state": "input-available", "input": map[string]any{"command": script}}},
		{"dynamic", map[string]any{"type": "dynamic-tool", "toolName": script, "toolCallId": "a", "state": "input-available", "input": map[string]any{"command": script}}},
		{"no toolName", map[string]any{"type": "tool-" + script, "toolCallId": "a", "state": "input-available"}},
	} {
		js, _ := json.Marshal(c.part)
		var p Part
		if err := json.Unmarshal(js, &p); err != nil {
			t.Fatal(err)
		}
		check := func(when string, want map[string]any) {
			t.Helper()
			if len(p.Type) > toolNameMax+4 || len(p.ToolName) > toolNameMax+4 {
				t.Errorf("%s, %s: type %d bytes, name %d bytes", c.what, when, len(p.Type), len(p.ToolName))
			}
			if !p.IsTool() || !strings.HasPrefix(p.Tool(), "python3 -c '打印") || !strings.HasSuffix(p.Tool(), "…") {
				t.Errorf("%s, %s: tool %.40q", c.what, when, p.Tool())
			}
			if p.WholeToolName() != script {
				t.Errorf("%s, %s: whole name is %d bytes, want %d", c.what, when, len(p.WholeToolName()), len(script))
			}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			_ = json.Unmarshal(b, &got)
			w, _ := json.Marshal(want)
			g, _ := json.Marshal(got)
			if string(w) != string(g) {
				t.Errorf("%s, %s: written back as %d bytes, want %d", c.what, when, len(g), len(w))
			}
		}
		check("read", c.part)
		if err := p.Merge(map[string]json.RawMessage{"state": json.RawMessage(`"output-available"`), "output": json.RawMessage(`"ok"`)}); err != nil {
			t.Fatal(err)
		}
		c.part["state"], c.part["output"] = "output-available", "ok"
		check("merged", c.part)
		if err := p.Merge(map[string]json.RawMessage{"streamingOutput": json.RawMessage(`{"stdout":"a","stderr":""}`)}); err != nil {
			t.Fatal(err)
		}
		c.part["streamingOutput"] = map[string]any{"stdout": "a", "stderr": ""}
		check("merged whole", c.part)
	}
}

// A name of any ordinary length is left alone, and so is one that is
// renamed after it was cut.
func TestToolNameAfterACut(t *testing.T) {
	long := strings.Repeat("x", 3000)
	var p Part
	if err := json.Unmarshal([]byte(`{"type":"dynamic-tool","toolName":"`+long+`","toolCallId":"a","state":"input-available"}`), &p); err != nil {
		t.Fatal(err)
	}
	p.ToolName = "Bash"
	b, _ := json.Marshal(p)
	if !strings.Contains(string(b), `"toolName":"Bash"`) || p.WholeToolName() != "Bash" {
		t.Errorf("renamed: %.80s, %q", b, p.WholeToolName())
	}
	for _, n := range []int{1, 994, 995, 996, 1000} {
		q := Part{Type: "tool-" + strings.Repeat("y", n-1) + "z"}
		js, _ := json.Marshal(q)
		var got Part
		if err := json.Unmarshal(js, &got); err != nil {
			t.Fatal(err)
		}
		if got.WholeToolName() != q.Type[5:] {
			t.Errorf("a name of %d bytes came back as %d", n, len(got.WholeToolName()))
		}
	}
}
