package turns

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

func anthropicSSE(text string) string {
	ev := func(typ, data string) string { return "event: " + typ + "\ndata: " + data + "\n\n" }
	return ev("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":1}}}`) +
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":`+jsonString(text)+`}}`) +
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`) +
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`) +
		ev("message_stop", `{"type":"message_stop"}`)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// An 'anthropic' provider turn goes through createAnthropic with the beta
// header, the key and base URL from the DB; the handed-off history loses its
// stale thinking (and, for the open tool loop, thinking itself).
func TestRunAnthropicTurn(t *testing.T) {
	fin, h, body := runStaleThinkingTurn(t, "anthropic")
	if !fin.ThinkingDisabled {
		t.Fatal("the open tool loop lost its thinking: thinking must be off and reported")
	}
	if h.Get("x-api-key") != "sk-ant" || h.Get("anthropic-beta") != anthropicBetaHeader || h.Get("anthropic-version") != "2023-06-01" {
		t.Fatalf("headers = %v", h)
	}
	if !strings.HasPrefix(body, "/v1/messages ") {
		t.Fatalf("path: %s", body)
	}
	if strings.Contains(body, "old-sig") || !strings.Contains(body, `"thinking":{"type":"disabled"}`) || strings.Contains(body, "budget_tokens") {
		t.Fatalf("stale thinking replayed or thinking left on: %s", body)
	}
	if !strings.Contains(body, `"tool_use"`) || !strings.Contains(body, "be brief") {
		t.Fatalf("body = %s", body)
	}
}

// Kimi's coding plan doesn't tie thinking to its prefix, and K3.2 Flash
// refuses a request with thinking off: both stay (Discord: cheer).
func TestRunKimiTurnKeepsThinking(t *testing.T) {
	fin, _, body := runStaleThinkingTurn(t, "kimi-coding-plan")
	if fin.ThinkingDisabled {
		t.Fatal("thinking turned off for Kimi")
	}
	if !strings.Contains(body, "old-sig") || strings.Contains(body, `"disabled"`) || !strings.Contains(body, "budget_tokens") {
		t.Fatalf("thinking dropped or off: %s", body)
	}
}

// runStaleThinkingTurn runs a turn of a providerType provider whose history
// ends on an open tool loop with stale thinking, and answers how it finished
// and the one request it sent.
func runStaleThinkingTurn(t *testing.T, providerType string) (nodebridge.TurnFinishRequest, http.Header, string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	var headers []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, r.URL.Path+" "+string(b))
		headers = append(headers, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthropicSSE("Hi from claude"))
	}))
	defer srv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table "providers" ("id" text primary key, "name" text, "api_key" text, "base_url" text, "custom_headers" text, "use_max_completion_tokens" integer, "is_response_api" integer, "api_format" text, "available_models" text)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into "providers" ("id","name","api_key","base_url") values ('p1','Claude','sk-ant',?)`, srv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}

	b, th := newFakeBridge(), &fakeThreads{}
	r := New(b, func() *sqlDB { return db }, th)
	r.Fetch = srv.Client().Do
	b.mu.Lock()
	b.runner = r
	b.mu.Unlock()
	// effectiveProviderType is the SDK family that speaks the wire, as Node's
	// goTurnSdkTypes computes it: kimi-coding-plan's is "anthropic", not its
	// own provider type.
	effectiveType := providerType
	if providerType == "kimi-coding-plan" {
		effectiveType = "anthropic"
	}
	p := map[string]any{
		"kind": "go", "turnId": "turn1", "threadId": "t1", "messageStorageId": "t1--ui1", "uiMessageId": "ui1",
		"providerId": "p1", "modelId": "claude-x", "systemPrompt": "be brief",
		"provider":              map[string]any{"id": "p1", "type": providerType, "enabled": true},
		"effectiveProviderType": effectiveType,
		"providerOptions":       map[string]any{"anthropic": map[string]any{"thinking": map[string]any{"type": "enabled", "budgetTokens": 1024}}},
		"modelMessages": []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "reasoning", "text": "thought", "providerOptions": map[string]any{"anthropic": map[string]any{"signature": "old-sig"}}},
				map[string]any{"type": "tool-call", "toolCallId": "c1", "toolName": "echo", "input": map[string]any{"text": "x"}},
			}},
			map[string]any{"role": "tool", "content": []any{
				map[string]any{"type": "tool-result", "toolCallId": "c1", "toolName": "echo", "output": map[string]any{"type": "text", "value": "x"}},
			}},
		},
		"staleThinkingSignatures": []string{"old-sig"},
		"streamTimeoutMs":         5000, "toolTimeoutMs": 5000,
	}
	raw, _ := json.Marshal(p)
	r.Run(raw)
	var fin nodebridge.TurnFinishRequest
	select {
	case fin = <-b.finish:
	case <-time.After(20 * time.Second):
		t.Fatal("turn did not finish")
	}
	if fin.Error != nil || fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("requests = %d", len(bodies))
	}
	var last string
	for _, row := range b.rows {
		if row.Op == nodebridge.RowStream || row.Op == nodebridge.RowFirst {
			last = string(row.Message)
		}
	}
	if !strings.Contains(last, "Hi from claude") {
		t.Fatalf("last row = %s", last)
	}
	return fin, headers[0], bodies[0]
}

func TestDropUnboundThinking(t *testing.T) {
	var msgs []ai.ModelMessage
	if err := json.Unmarshal([]byte(`[
		{"role":"user","content":"q"},
		{"role":"assistant","content":[{"type":"reasoning","text":"a","providerOptions":{"anthropic":{"signature":"s1"}}},{"type":"text","text":"one"}]},
		{"role":"user","content":"q2"},
		{"role":"assistant","content":[{"type":"reasoning","text":"b","providerOptions":{"anthropic":{"signature":"s2"}}},{"type":"text","text":"two"}]},
		{"role":"user","content":"q3"},
		{"role":"assistant","content":[{"type":"reasoning","text":"c","providerOptions":{"anthropic":{"redactedData":"r3"}}}]}
	]`), &msgs); err != nil {
		t.Fatal(err)
	}
	before := marshalMsgs(t, msgs)
	never := func(string) bool { return false }
	if out, n, off := dropUnboundThinking(msgs, never); n != 0 || off || &out[0] != &msgs[0] {
		t.Fatal("nothing stale: same slice")
	}
	out, n, off := dropUnboundThinking(msgs, func(s string) bool { return s == "s2" })
	if marshalMsgs(t, msgs) != before {
		t.Fatal("input mutated")
	}
	// s1 stays; s2 and every later block go; the reasoning-only message is hollow and dropped.
	if n != 2 || off || len(out) != 5 {
		t.Fatalf("n=%d off=%v out=%s", n, off, marshalMsgs(t, out))
	}
	got := marshalMsgs(t, out)
	if !strings.Contains(got, `"s1"`) || strings.Contains(got, `"s2"`) || strings.Contains(got, "r3") {
		t.Fatalf("out = %s", got)
	}
}

func TestPromoteToolResultImages(t *testing.T) {
	img := provider.ToolResultContent{Type: "file", MediaType: "image/png", Data: provider.DataFromBase64("AAA")}
	prompt := provider.Prompt{
		{Role: "user", Content: []provider.Part{{Type: "text", Text: "look"}}},
		{Role: "assistant", Content: []provider.Part{{Type: "tool-call", ToolCallID: "c1", ToolName: "shot", Input: map[string]any{}}}},
		{Role: "tool", Content: []provider.Part{{Type: "tool-result", ToolCallID: "c1", ToolName: "shot",
			Output: &provider.ToolResultOutput{Type: "content", Content: []provider.ToolResultContent{img}}}}},
		{Role: "user", Content: []provider.Part{{Type: "text", Text: "and?"}}},
	}
	out := promoteToolResultImages(prompt)
	if len(out) != 5 || out[3].Role != "user" || len(out[3].Content) != 2 || out[3].Content[0].Text != "Images returned by the preceding tool call:" || out[3].Content[1].Type != "file" {
		t.Fatalf("out = %+v", out)
	}
	if o := out[2].Content[0].Output; len(o.Content) != 1 || o.Content[0].Text != "[1 image attached below]" {
		t.Fatalf("tool output = %+v", o)
	}
	if prompt[2].Content[0].Output.Content[0].Type != "file" {
		t.Fatal("input mutated")
	}
}

func TestDedupeToolCallIds(t *testing.T) {
	call := func(id, in string) provider.Part {
		return provider.Part{Type: "tool-call", ToolCallID: id, ToolName: "Bash", Input: in}
	}
	result := func(id, v string) provider.Part {
		return provider.Part{Type: "tool-result", ToolCallID: id, ToolName: "Bash", Output: &provider.ToolResultOutput{Type: "text", Value: v}}
	}
	clean := provider.Prompt{{Role: "assistant", Content: []provider.Part{call("a", "1")}}, {Role: "tool", Content: []provider.Part{result("a", "r")}}}
	if out := dedupeToolCallIds(clean); &out[0] != &clean[0] {
		t.Fatal("no repeat: same slice")
	}
	prompt := provider.Prompt{
		// a re-emitted call (same message, same input) and a reused id (different input).
		{Role: "assistant", Content: []provider.Part{call("a", "1"), call("a", "1")}},
		{Role: "tool", Content: []provider.Part{result("a", "r1"), result("a", "r1-again")}},
		{Role: "assistant", Content: []provider.Part{call("a", "2")}},
		{Role: "tool", Content: []provider.Part{result("a", "r2")}},
	}
	out := dedupeToolCallIds(prompt)
	ids := func(m provider.Message) (s []string) {
		for _, p := range m.Content {
			s = append(s, p.ToolCallID)
		}
		return
	}
	if !slices.Equal(ids(out[0]), []string{"a"}) || !slices.Equal(ids(out[1]), []string{"a"}) ||
		!slices.Equal(ids(out[2]), []string{"a_dup_1"}) || !slices.Equal(ids(out[3]), []string{"a_dup_1"}) {
		t.Fatalf("out = %v %v %v %v", ids(out[0]), ids(out[1]), ids(out[2]), ids(out[3]))
	}
}

func TestDedupeToolCallStream(t *testing.T) {
	parts := []provider.StreamPart{
		{Type: "tool-input-start", ID: "a"}, {Type: "tool-input-delta", ID: "a", Delta: "{}"}, {Type: "tool-input-end", ID: "a"},
		{Type: "tool-call", ToolCallID: "a"},
		{Type: "tool-input-start", ID: "a"}, {Type: "tool-input-delta", ID: "a", Delta: "{}"}, {Type: "tool-input-end", ID: "a"},
		{Type: "tool-call", ToolCallID: "a"},
		{Type: "finish"},
	}
	var got []string
	for p := range dedupeToolCallStream(slices.Values(parts)) {
		got = append(got, p.Type)
	}
	want := []string{"tool-input-start", "tool-input-delta", "tool-input-end", "tool-call", "finish"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}
