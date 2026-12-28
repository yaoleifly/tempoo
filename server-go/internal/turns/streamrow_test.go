package turns

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func TestStreamRowBytes(t *testing.T) {
	big := strings.Repeat("x", storedToolOutputMax)
	cases := []struct {
		name, in, want string // want "" = Node's stream op writes it
	}{
		{"text is JSON.stringify'd", `{"id":"m","role":"assistant","parts":[{"type":"text","text":"<b>& 😀","state":"streaming"}]}`,
			"{\"id\":\"m\",\"role\":\"assistant\",\"parts\":[{\"type\":\"text\",\"text\":\"<b>& 😀\",\"state\":\"streaming\"}]}"},
		{"small tool output", `{"id":"m","parts":[{"type":"tool-Bash","output":{"stdout":"ok"}}]}`,
			`{"id":"m","parts":[{"type":"tool-Bash","output":{"stdout":"ok"}}]}`},
		{"file part", `{"id":"m","parts":[{"type":"file","url":"data:image/png;base64,AA"}]}`, ""},
		{"tool image", `{"id":"m","parts":[{"type":"tool-Read","output":{"image_base64":"AA"}}]}`, ""},
		{"tool image cache", `{"id":"m","parts":[{"type":"dynamic-tool","output":{"image_cache_file":"a.png"}}]}`, ""},
		{"big tool output", `{"id":"m","parts":[{"type":"tool-Bash","output":"` + big + `x"}]}`, ""},
		{"tool output at the bound", `{"id":"m","parts":[{"type":"tool-Bash","output":"` + big + `"}]}`,
			`{"id":"m","parts":[{"type":"tool-Bash","output":"` + big + `"}]}`},
		{"big field of another key", `{"id":"m","parts":[{"type":"tool-widgetReadme","output":{"guidelines":"` + big + `x"}}]}`,
			`{"id":"m","parts":[{"type":"tool-widgetReadme","output":{"guidelines":"` + big + `x"}}]}`},
		{"big stdout", `{"id":"m","parts":[{"type":"tool-Bash","output":{"stdout":"` + big + `x"}}]}`, ""},
		{"whole object over twice the bound", `{"id":"m","parts":[{"type":"tool-X","output":{"a":"` + big + `","b":"` + big + `"}}]}`, ""},
		{"big computer-use output", `{"id":"m","parts":[{"type":"tool-computer-use__shot","output":"` + big + `"}]}`,
			`{"id":"m","parts":[{"type":"tool-computer-use__shot","output":"` + big + `"}]}`},
		{"big dynamic-tool output", `{"id":"m","parts":[{"type":"dynamic-tool","output":"` + big + `"}]}`,
			`{"id":"m","parts":[{"type":"dynamic-tool","output":"` + big + `"}]}`},
		{"negative zero", `{"id":"m","parts":[{"type":"tool-X","input":{"n":-0}}]}`, ""},
		{"negative zero float", `{"id":"m","parts":[{"type":"tool-X","input":{"n":[-0.0e1]}}]}`, ""},
		{"string containing [-0] is not negative zero", `{"id":"m","parts":[{"type":"text","text":"coords:[-0],matrix:[-0.0,1],x:-0}"}]}`,
			`{"id":"m","parts":[{"type":"text","text":"coords:[-0],matrix:[-0.0,1],x:-0}"}]}`},
		{"negative number", `{"id":"m","parts":[{"type":"tool-X","input":{"n":-0.5}}]}`, `{"id":"m","parts":[{"type":"tool-X","input":{"n":-0.5}}]}`},
		{"not JSON", `{"id":`, ""},
	}
	for _, c := range cases {
		got := string(streamRowBytes([]byte(c.in)))
		if got != c.want {
			t.Errorf("%s: got %.200q, want %.200q", c.name, got, c.want)
		}
	}
}

func TestStreamRowKillSwitch(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_ROW", "1")
	if streamRowInGo() {
		t.Fatal("ALMA_NODE_TURN_ROW=1 keeps the stream row in Node")
	}
	t.Setenv("ALMA_NODE_TURN_ROW", "")
	if !streamRowInGo() {
		t.Fatal("Go writes the stream row by default")
	}
}

// A Node-less turn has no Node to write a row with a big tool output: Go
// cuts it as truncateMessageForStorage does (Discord: flydreamu2).
func TestRowPlanNodeLessCutsBigOutput(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", storedToolOutputMax+10)
	body := []byte(`{"id":"m","role":"assistant","parts":[{"type":"tool-Read","state":"output-available","output":{"content":"` + big + `"}},{"type":"text","text":"after"}]}`)

	withNode := &turn{p: &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th"}}
	if got, _ := withNode.rowPlan(body); got != nil {
		t.Fatal("a turn Node holds still hands the big row to Node")
	}
	nodeLess := &turn{p: &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th", NodeLess: true,
		NativeTools: &nodebridge.TurnNativeTools{TurnMCPDirect: nodebridge.TurnMCPDirect{Overflow: true}}, OverflowDir: dir}}
	got, images := nodeLess.rowPlan(body)
	if got == nil || images {
		t.Fatalf("Node-less row not planned: %v", images)
	}
	s := string(got)
	if !strings.Contains(s, strings.Repeat("x", storedToolOutputMax)+"\\n\\n[TRUNCATED for storage: 50010 → 50000 chars; full output saved to ") ||
		strings.Contains(s, strings.Repeat("x", storedToolOutputMax+1)) || !strings.Contains(s, `"text":"after"`) {
		t.Errorf("cut row %.300q", s[len(s)-300:])
	}
	small := []byte(`{"id":"m","role":"assistant","parts":[{"type":"text","text":"hi"}]}`)
	if got, _ := nodeLess.rowPlan(small); string(got) != string(small) {
		t.Errorf("small row %q", got)
	}
}

// widgetReadme's guidelines for the diagram module are 73 KB, which
// truncateFieldForStorage keeps whole ({guidelines} is none of its keys and
// the object is under twice the bound): Go writes the row as it is, and a
// Node-less turn keeps every write after it (email feedback 2026-12-13: a
// flowchart drawn with widgetReadme left only the thinking).
func TestRowPlanWidgetReadmeGuidelines(t *testing.T) {
	in := jsjson.NewObject()
	in.Set("modules", []any{"diagram"})
	out, err := genUIRun("widgetReadme", in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jsjson.Marshal(out)
	if len(b) <= storedToolOutputMax {
		t.Fatalf("diagram guidelines are %d bytes; the case needs them over the bound", len(b))
	}
	body := []byte(`{"id":"m","role":"assistant","parts":[{"type":"reasoning","text":"r","state":"done"},{"type":"tool-widgetReadme","toolCallId":"c0","state":"output-available","input":{"modules":["diagram"]},"output":` + string(b) + `},{"type":"text","text":"after"}]}`)
	for _, nodeLess := range []bool{false, true} {
		tr := &turn{p: &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th", NodeLess: nodeLess}}
		got, images := tr.rowPlan(body)
		if got == nil || images {
			t.Fatalf("nodeLess=%v: row declined", nodeLess)
		}
		if !strings.Contains(string(got), `"text":"after"`) || strings.Contains(string(got), "TRUNCATED") {
			t.Errorf("nodeLess=%v: row changed: %.200q", nodeLess, got)
		}
	}
}

// Node-less turns have no Node side: real JSON -0 (alone or combined with a
// >50 KB tool output) must be normalized to 0 in Go rather than declined.
func TestRowPlanNodeLessNormalizesNegZero(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", storedToolOutputMax+10)
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "standalone -0",
			body: `{"id":"m","role":"assistant","parts":[{"type":"tool-X","input":{"x":-0,"arr":[-0.0e2,1]}},{"type":"text","text":"done"}]}`,
			want: `{"id":"m","role":"assistant","parts":[{"type":"tool-X","input":{"x":0,"arr":[0,1]}},{"type":"text","text":"done"}]}`,
		},
		{
			name: "big output plus -0",
			body: `{"id":"m","role":"assistant","parts":[{"type":"tool-Read","state":"output-available","input":{"x":-0},"output":{"content":"` + big + `"}},{"type":"text","text":"after"}]}`,
			want: `"x":0`,
		},
	}
	for _, tc := range cases {
		tr := &turn{p: &nodebridge.TurnPrepareResponse{
			TurnID: "tu", ThreadID: "th", NodeLess: true,
			NativeTools: &nodebridge.TurnNativeTools{TurnMCPDirect: nodebridge.TurnMCPDirect{Overflow: true}},
			OverflowDir: dir,
		}}
		got, images := tr.rowPlan([]byte(tc.body))
		if got == nil || images {
			t.Fatalf("%s: Node-less row declined (images=%v)", tc.name, images)
		}
		if !strings.Contains(string(got), tc.want) || strings.Contains(string(got), "-0") {
			t.Errorf("%s: got %.300q, want %q without -0", tc.name, got, tc.want)
		}
	}
}

// A longer reply is saved less often: 512 KB a second, up to 5 s apart.
func TestRowInterval(t *testing.T) {
	for size, want := range map[int]time.Duration{
		0: time.Second, 100 << 10: time.Second, 512 << 10: time.Second,
		1 << 20: 2 * time.Second, 3 << 20: 5 * time.Second, 40 << 20: 5 * time.Second,
	} {
		if got := rowInterval(size); got != want {
			t.Errorf("a %d byte reply is saved every %v, want %v", size, got, want)
		}
	}
}
