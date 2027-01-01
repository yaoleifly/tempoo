package turnprep

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func parseArr(t *testing.T, s string) []any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v.([]any)
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// TestG7cCheck: each part agrees, mismatches or is not built, with its log
// line; agreeing messages and tail are adopted.
func TestG7cCheck(t *testing.T) {
	buf := captureLog(t)
	msgs := `[{"id":"u","role":"user","parts":[{"type":"text","text":"hi"}]}]`
	prov := jsonx.NewObject()
	pb := jsonx.NewObject()
	pb.Set("type", "openai")
	prov.Set("provider", pb)
	prov.Set("threadEffort", nil)
	q := &Request{ThreadID: "t", Messages: parseArr(t, msgs), Tail: &nodebridge.TurnSystemTail{QuickChat: true},
		Tools: []string{"Bash", "Read"}, Provider: prov, Stream: BuildStream(StreamInputs{ModelID: "m", OverflowDir: "/o"})}
	chatty := 60000.0
	p := &nodebridge.TurnPrepareResponse{ThreadID: "t", GoPrepare: &nodebridge.TurnGoPrepare{ID: "t:gp1"},
		StreamTimeoutMs: 240000, ToolTimeoutMs: 600000, ChattyTimeoutMs: &chatty, OverflowDir: "/o",
		HistoryInGo:    json.RawMessage(`{"messages":` + msgs + `,"readTools":[],"visionInput":null,"galleryCacheDir":"/g"}`),
		SystemTailInGo: &nodebridge.TurnSystemTail{QuickChat: true},
		Tools: []nodebridge.TurnTool{{Name: "Bash", Builtin: "Bash", Native: &nodebridge.TurnNativeTool{Kind: "Bash", SafetyMode: "compact"}},
			{Name: "Read", Builtin: "Read"}},
		ProviderOptionsInGo: json.RawMessage(`{"modelId":"m","provider":{"type":"openai"},"reasoning":{"modelEffort":"low","threadEffort":null},"z":1}`)}
	outs := Check(q, p)
	for _, o := range outs {
		// 4.2c on: the parts this request leaves out are not built (the log
		// check below names the ones that must agree).
		if !o.Agrees && o.Why == "" {
			t.Fatalf("%s: %+v", o.Part, o)
		}
	}
	if string(p.HistoryInGo) != `{"messages":[{"id":"u","role":"user","parts":[{"type":"text","text":"hi"}]}],"readTools":[],"visionInput":null,"galleryCacheDir":"/g"}` {
		t.Fatalf("adopted history: %s", p.HistoryInGo)
	}
	// G7 step 4.1: Go's tool list and provider inputs are the ones sent;
	// the entries keep Node's tags, the request its other keys in place.
	if got, _ := json.Marshal(p.Tools); string(got) != `[{"name":"Bash","type":"","inputSchema":null,"native":{"kind":"Bash","safetyMode":"compact"},"builtin":"Bash"},{"name":"Read","type":"","inputSchema":null,"builtin":"Read"}]` {
		t.Fatalf("adopted tools: %s", got)
	}
	if string(p.ProviderOptionsInGo) != `{"modelId":"m","provider":{"type":"openai"},"reasoning":{"modelEffort":"low","threadEffort":null},"z":1}` {
		t.Fatalf("adopted provider options: %s", p.ProviderOptionsInGo)
	}
	for _, part := range []string{"messages", "system tail", "tools", "provider options", "stream settings", "safety modes"} {
		if !strings.Contains(buf.String(), "[GoPrepare] thread t: "+part+" agrees with Go") {
			t.Fatalf("log for %s:\n%s", part, buf)
		}
	}

	buf.Reset()
	q.Messages = parseArr(t, `[{"id":"u","role":"user","parts":[]}]`)
	q.Tail = &nodebridge.TurnSystemTail{Activity: true}
	q.Tools = []string{"Bash"}
	pb.Set("type", "anthropic")
	q.Stream = BuildStream(StreamInputs{ModelID: "m", Cron: true, OverflowDir: "/o"})
	p.Tools[0].Native.SafetyMode = "exact"
	before := string(p.HistoryInGo)
	outs = Check(q, p)
	for _, o := range outs {
		if o.Why != "" && strings.Contains("used memories|skill ids|tool keys|selections|auto compact|context window|insert options|max output request|begin stream|lifecycle|model wire", o.Part) {
			continue // 4.2c on: not in this request
		}
		if o.Agrees || o.Why != "" || o.Diff == "" {
			t.Fatalf("%s: %+v", o.Part, o)
		}
	}
	if string(p.HistoryInGo) != before {
		t.Fatal("a mismatch adopted Go's messages")
	}
	if n := strings.Count(buf.String(), "[GoPrepare] mismatch "); n != 6 {
		t.Fatalf("%d mismatch lines:\n%s", n, buf)
	}

	buf.Reset()
	p.GoPrepare.Edited = "plugin message hook"
	q.ToolsWhy = "tools chosen by hand"
	q.StreamWhy = "no modelId"
	p.Tools = nil
	p.SystemTailInGo, p.ProviderOptionsInGo = nil, nil
	outs = Check(q, p)
	for _, o := range outs {
		if o.Why == "" {
			t.Fatalf("%s compared: %+v", o.Part, o)
		}
	}
	if !strings.Contains(buf.String(), "messages not built in Go (Node changed them after the build: plugin message hook)") {
		t.Fatal(buf.String())
	}
	if o := Check(nil, p); len(o) != 1 || o[0].Why != "no build for prepareId t:gp1" {
		t.Fatalf("no build: %+v", o)
	}
}

// TestG7cRequests: Update builds on one entry, Take forgets it.
func TestG7cRequests(t *testing.T) {
	var r Requests
	r.Update("a", func(q *Request) { q.ThreadID = "t" })
	r.Update("a", func(q *Request) { q.Tools = []string{"x"} })
	q := r.Take("a")
	if q == nil || q.ThreadID != "t" || len(q.Tools) != 1 {
		t.Fatalf("%+v", q)
	}
	if r.Take("a") != nil {
		t.Fatal("taken twice")
	}
}
