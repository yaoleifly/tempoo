package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

type sqlDB = sql.DB

type fakeBridge struct {
	mu        sync.Mutex
	rows      []nodebridge.TurnRowRequest
	tools     []nodebridge.TurnToolRequest
	takes     int
	pending   int // steering messages waiting
	steers    string
	finish    chan nodebridge.TurnFinishRequest
	toolOut   string
	toolDelay time.Duration
	// keepAlive: while a tool waits, report Node-side activity every 100ms
	// (bash output / subagent events, turn_activity).
	keepAlive bool
	runner    *Runner
	// validateFail: tool name -> cause the Node validator reports.
	validateFail map[string]string
	validates    []nodebridge.TurnValidateRequest
	traces       []nodebridge.TurnTraceRequest
	aborts       []nodebridge.TurnAbortRequest
	// toolResults: B7's /turn/tool-result calls; toolResultOut answers them.
	toolResults   []nodebridge.TurnToolResultRequest
	toolResultOut *nodebridge.TurnToolResponse
	// mcp: the runner's MCP host (B7).
	mcp MCPHost
	// opens: B26's tool-context/open calls, with the tool calls made
	// before each; openErr fails them.
	opens   []string
	openErr error
	// B28: the registry's queue (Runner.SteerQueue) when set; peeks counts
	// the HTTP pending checks, takeQueues the queue each take carried.
	steerQueue func(threadID string) []string
	peeks      int
	takeQueues [][]string
	// B30: the registry's queue and bodies (Runner.SteerBodies) when set;
	// takeBodies the bodies each take carried.
	steerBodies func(threadID string) ([]string, []json.RawMessage)
	takeBodies  [][]json.RawMessage
	// setup adjusts the runner before the turn starts.
	setup func(r *Runner)
}

func (b *fakeBridge) TurnToolContextOpen(_ context.Context, turnID string) (*nodebridge.TurnToolContextOpenResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opens = append(b.opens, turnID+"@"+strconv.Itoa(len(b.tools)))
	if b.openErr != nil {
		return nil, b.openErr
	}
	return &nodebridge.TurnToolContextOpenResponse{Open: true}, nil
}

func (b *fakeBridge) TurnToolResult(_ context.Context, req nodebridge.TurnToolResultRequest) (*nodebridge.TurnToolResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.toolResults = append(b.toolResults, req)
	if b.toolResultOut != nil {
		return b.toolResultOut, nil
	}
	return &nodebridge.TurnToolResponse{Output: req.Result}, nil
}

func (b *fakeBridge) TurnValidate(_ context.Context, req nodebridge.TurnValidateRequest) (*nodebridge.TurnValidateResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.validates = append(b.validates, req)
	if cause, ok := b.validateFail[req.ToolName]; ok {
		return &nodebridge.TurnValidateResponse{Cause: cause}, nil
	}
	return &nodebridge.TurnValidateResponse{Success: true, Value: req.Input}, nil
}

func (b *fakeBridge) TurnTrace(_ context.Context, req nodebridge.TurnTraceRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.traces = append(b.traces, req)
	return nil
}

func (b *fakeBridge) TurnAbort(_ context.Context, req nodebridge.TurnAbortRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.aborts = append(b.aborts, req)
	return nil
}

// traceSteps: the steps posted live, in order.
func (b *fakeBridge) traceSteps(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, tr := range b.traces {
		if len(tr.Step) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(tr.Step, &m); err != nil {
			t.Fatalf("trace step %s: %v", tr.Step, err)
		}
		out = append(out, m)
	}
	return out
}

func newFakeBridge() *fakeBridge {
	return &fakeBridge{finish: make(chan nodebridge.TurnFinishRequest, 1), toolOut: `{"echoed":"hi"}`}
}

func (b *fakeBridge) TurnRow(_ context.Context, req nodebridge.TurnRowRequest) (*nodebridge.TurnRowResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rows = append(b.rows, req)
	if req.Op == nodebridge.RowFirst {
		var m struct {
			Parts json.RawMessage `json:"parts"`
		}
		_ = json.Unmarshal(req.Message, &m)
		return &nodebridge.TurnRowResponse{Parts: m.Parts}, nil
	}
	return &nodebridge.TurnRowResponse{}, nil
}

func (b *fakeBridge) TurnSteering(_ context.Context, req nodebridge.TurnSteeringRequest) (*nodebridge.TurnSteeringResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !req.Take {
		b.peeks++
		return &nodebridge.TurnSteeringResponse{Pending: b.pending}, nil
	}
	b.takes++
	b.takeQueues = append(b.takeQueues, req.Queue)
	b.takeBodies = append(b.takeBodies, req.Bodies)
	if b.pending == 0 {
		return &nodebridge.TurnSteeringResponse{}, nil
	}
	b.pending = 0
	return &nodebridge.TurnSteeringResponse{Steers: json.RawMessage(b.steers), UIMessageID: "ui2", MessageStorageID: "t1--ui2"}, nil
}

func (b *fakeBridge) TurnTool(ctx context.Context, req nodebridge.TurnToolRequest) (*nodebridge.TurnToolResponse, error) {
	b.mu.Lock()
	b.tools = append(b.tools, req)
	delay, keepAlive, r := b.toolDelay, b.keepAlive, b.runner
	b.mu.Unlock()
	if delay > 0 {
		done := time.After(delay)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
	wait:
		for {
			select {
			case <-done:
				break wait
			case <-tick.C:
				if keepAlive && r != nil {
					r.Activity("turn1")
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return &nodebridge.TurnToolResponse{Output: json.RawMessage(b.toolOut)}, nil
}

func (b *fakeBridge) TurnFinish(_ context.Context, req nodebridge.TurnFinishRequest) (*nodebridge.TurnFinishResponse, error) {
	b.finish <- req
	return &nodebridge.TurnFinishResponse{OK: true}, nil
}

func (b *fakeBridge) ops() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, r := range b.rows {
		out = append(out, r.Op)
	}
	return out
}

type fakeThreads struct {
	mu     sync.Mutex
	deltas []json.RawMessage
	fences int
}

func (f *fakeThreads) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	b, _ := json.Marshal(data)
	f.mu.Lock()
	defer f.mu.Unlock()
	if typ == "message_delta" {
		f.deltas = append(f.deltas, b)
	}
	return nil
}

func (f *fakeThreads) Fence(context.Context) error {
	f.mu.Lock()
	f.fences++
	f.mu.Unlock()
	return nil
}

func chunk(delta string, finish string) string {
	fr := "null"
	if finish != "" {
		fr = `"` + finish + `"`
	}
	return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + fr + `}]}` + "\n\n"
}

const usageChunk = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}` + "\n\n"

// llm serves one scripted SSE response per request (the last repeats).
type llm struct {
	mu     sync.Mutex
	bodies []string
	script []func(w http.ResponseWriter, f http.Flusher)
}

func (l *llm) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	l.mu.Lock()
	n := len(l.bodies)
	l.bodies = append(l.bodies, string(b))
	fn := l.script[min(n, len(l.script)-1)]
	l.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	f := w.(http.Flusher)
	fn(w, f)
}

func sse(parts ...string) func(w http.ResponseWriter, f http.Flusher) {
	return func(w http.ResponseWriter, f http.Flusher) {
		for _, p := range parts {
			io.WriteString(w, p)
			f.Flush()
		}
		io.WriteString(w, "data: [DONE]\n\n")
		f.Flush()
	}
}

func startTurn(t *testing.T, l *llm, b *fakeBridge, th *fakeThreads, mutate func(p map[string]any)) (*Runner, nodebridge.TurnFinishRequest) {
	t.Helper()
	return startTurnWithin(t, l, b, th, mutate, 20*time.Second)
}

func startTurnWithin(t *testing.T, l *llm, b *fakeBridge, th *fakeThreads, mutate func(p map[string]any), within time.Duration) (*Runner, nodebridge.TurnFinishRequest) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	t.Cleanup(srv.Close)
	r := &Runner{Bridge: b, Threads: th, DB: nil}
	r.Fetch = srv.Client().Do
	r.Model = func(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, APIKey: "k", Fetch: fetch, IncludeUsage: true}).ChatModel("m"), nil
	}
	r.DB = func() *sqlDB { return nil }
	if b.mcp != nil {
		h := b.mcp
		r.MCP = func() MCPHost { return h }
	}
	r.SteerQueue = b.steerQueue
	r.SteerBodies = b.steerBodies
	if b.setup != nil {
		b.setup(r)
	}
	b.mu.Lock()
	b.runner = r
	b.mu.Unlock()
	p := map[string]any{
		"kind": "go", "turnId": "turn1", "threadId": "t1", "messageStorageId": "t1--ui1", "uiMessageId": "ui1",
		"providerId": "p1", "modelId": "m", "systemPrompt": "be brief",
		"modelMessages":   []any{map[string]any{"role": "user", "content": "hi"}},
		"streamTimeoutMs": 5000, "toolTimeoutMs": 5000,
	}
	if mutate != nil {
		mutate(p)
	}
	raw, _ := json.Marshal(p)
	r.Run(raw)
	select {
	case fin := <-b.finish:
		return r, fin
	case <-time.After(within):
		t.Fatal("turn did not finish")
	}
	return nil, nodebridge.TurnFinishRequest{}
}

func TestRunTextTurn(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
		chunk(`{"role":"assistant","content":"Hel"}`, ""),
		chunk(`{"content":"lo there"}`, ""),
		chunk(`{}`, "stop"),
		usageChunk,
	)}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Error != nil || fin.Outcome == nil {
		t.Fatalf("finish = %+v, want an outcome", fin)
	}
	o := fin.Outcome
	if o.MessageStorageID != "t1--ui1" || o.UIMessageID != "ui1" || o.FirstTokenAtMs == nil {
		t.Fatalf("outcome = %+v", o)
	}
	if !strings.Contains(string(o.AllSteps), `"finishReason":"stop"`) || !strings.Contains(string(o.TotalUsage), `"inputTokens":5`) {
		t.Fatalf("steps %s usage %s", o.AllSteps, o.TotalUsage)
	}
	ops := b.ops()
	if len(ops) < 2 || ops[0] != nodebridge.RowFirst || ops[len(ops)-1] != nodebridge.RowReindex {
		t.Fatalf("row ops = %v", ops)
	}
	// The final row carries the whole text.
	var last string
	for _, r := range b.rows {
		if r.Op == nodebridge.RowStream || r.Op == nodebridge.RowFirst {
			last = string(r.Message)
		}
	}
	if !strings.Contains(last, "Hello there") {
		t.Fatalf("last row = %s", last)
	}
	if l.bodies[0] == "" || !strings.Contains(l.bodies[0], `"stream_options"`) || !strings.Contains(l.bodies[0], "be brief") {
		t.Fatalf("request = %s", l.bodies[0])
	}
}

// A relay accepting cache_control must still see the same assistant call
// and tool result after the next step moves the tail markers.
func TestGPTChatToolPrefix(t *testing.T) {
	t.Setenv("ALMA_NO_OPENAI_CACHE_CONTROL", "0")
	call := func(id string) func(http.ResponseWriter, http.Flusher) {
		delta := `{"role":"assistant","tool_calls":[{"index":0,"id":"` + id + `","type":"function","function":{"name":"echo","arguments":"{}"}}]}`
		return sse(chunk(delta, ""), chunk(`{}`, "tool_calls"))
	}
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		call("a"), call("b"), sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	defer srv.Close()
	b := newFakeBridge()
	b.toolOut = `{"cache_control":"data"}`
	r := &Runner{Bridge: b, Threads: &fakeThreads{}, DB: func() *sqlDB { return nil }, Fetch: srv.Client().Do}
	r.Model = func(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, Fetch: CacheControlFallback(fetch)}).ChatModel(p.ModelID), nil
	}
	r.Run(json.RawMessage(`{
		"kind":"go","turnId":"turn1","threadId":"t1","messageStorageId":"t1--ui1","uiMessageId":"ui1",
		"modelId":"gpt-6.3-astra","effectiveProviderType":"custom","promptCacheInGo":true,
		"systemPrompt":"be brief","modelMessages":[{"role":"user","content":"hi"}],
		"tools":[{"name":"echo","type":"function","inputSchema":{"type":"object"}}],"streamTimeoutMs":5000
	}`))
	select {
	case fin := <-b.finish:
		if fin.Outcome == nil {
			t.Fatalf("turn failed: %+v", fin.Error)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not finish")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bodies) != 3 {
		t.Fatalf("got %d requests, want 3", len(l.bodies))
	}
	var previous []json.RawMessage
	for i, body := range l.bodies {
		var req struct{ Messages []json.RawMessage }
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatal(err)
		}
		if len(req.Messages) != 2+2*i {
			t.Fatalf("step %d: %s", i, body)
		}
		for j, msg := range previous {
			if string(msg) != string(req.Messages[j]) {
				t.Fatalf("step %d changed message %d: %s -> %s", i, j, msg, req.Messages[j])
			}
		}
		previous = req.Messages
	}
}

func TestRunToolTurn(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{\"text\":\"hi\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{"name": "echo", "type": "function", "inputSchema": map[string]any{
			"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin)
	}
	// B26: Go opens the turn's tool contexts as it starts, before any tool.
	if strings.Join(b.opens, ",") != "turn1@0" {
		t.Fatalf("tool-context/open calls = %v", b.opens)
	}
	if len(b.tools) != 1 || b.tools[0].ToolName != "echo" || b.tools[0].ToolCallID != "call_1" || string(b.tools[0].Input) != `{"text":"hi"}` {
		t.Fatalf("tool calls = %+v", b.tools)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], `echoed`) {
		t.Fatalf("second request = %v", l.bodies)
	}
	// Step 1 moves the cache breakpoints to its tail (refreshCacheMarkers);
	// step 0 goes as Node prepared it.
	if strings.Contains(l.bodies[0], `cache_control`) || strings.Count(l.bodies[1], `"cache_control":{"type":"ephemeral"}`) != 2 {
		t.Fatalf("cache markers: %v", l.bodies)
	}
	// Every step reaches Node's trace ledger, tool names included.
	trace := b.traceSteps(t)
	if len(trace) != 2 || len(fin.TraceSteps) != 0 {
		t.Fatalf("trace steps = %v (finish carried %s)", trace, fin.TraceSteps)
	}
	if calls, _ := trace[0]["toolCalls"].([]any); len(calls) != 1 || calls[0].(map[string]any)["toolName"] != "echo" || trace[1]["text"] != "done" {
		t.Fatalf("trace steps = %v", trace)
	}
	if len(b.validates) != 1 || !b.tools[0].Validated {
		t.Fatalf("validates = %+v, tool = %+v", b.validates, b.tools[0])
	}
	if _, ok := fin.Outcome.ToolTimingTracker.Durations["call_1"]; !ok {
		t.Fatalf("tool timing = %+v", fin.Outcome.ToolTimingTracker)
	}
	th.mu.Lock()
	defer th.mu.Unlock()
	joined := ""
	for _, d := range th.deltas {
		joined += string(d)
	}
	if !strings.Contains(joined, `"messageId":"t1--ui1"`) || !strings.Contains(joined, "tool_output_set") {
		t.Fatalf("deltas = %s", joined)
	}
}

// B26: a failed tool-context/open leaves the turn running (Node opens the
// contexts at the first tool).
func TestRunToolContextOpenFails(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(chunk(`{"role":"assistant","content":"ok"}`, ""), chunk(`{}`, "stop"))}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.openErr = fmt.Errorf("bridge down")
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Error != nil || fin.Outcome == nil || len(b.opens) != 1 {
		t.Fatalf("finish = %+v, opens = %v", fin, b.opens)
	}
}

// go-bridge(tool-context-lazy): Node opens the contexts at its first tool
// (lazyContexts), so the runner does not call tool-context/open; the kill
// switch ALMA_NODE_TOOL_CONTEXT_OPEN=1 brings the call back.
func TestRunToolContextLazy(t *testing.T) {
	for _, tc := range []struct {
		kill  string
		opens int
	}{{"", 0}, {"1", 1}} {
		t.Setenv("ALMA_NODE_TOOL_CONTEXT_OPEN", tc.kill)
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(chunk(`{"role":"assistant","content":"ok"}`, ""), chunk(`{}`, "stop"))}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, func(p map[string]any) { p["lazyContexts"] = true })
		if fin.Error != nil || fin.Outcome == nil || len(b.opens) != tc.opens {
			t.Fatalf("kill=%q: finish = %+v, opens = %v", tc.kill, fin, b.opens)
		}
	}
}

func TestRunEmptyStream(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(chunk(`{"role":"assistant","content":""}`, ""), chunk(`{}`, "stop"))}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Error == nil || fin.Error.Message != "LLM_EMPTY_STREAM" {
		t.Fatalf("finish = %+v", fin)
	}
}

func TestRunChannelSilentNotificationOnly(t *testing.T) {
	const notifUsage = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","usage":{"prompt_tokens":100,"completion_tokens":32,"total_tokens":132}}` + "\n\n"
	const zeroUsage = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}` + "\n\n"
	setFeishuSource := func(p map[string]any) {
		p["personalGate"] = map[string]any{"source": "feishu"}
	}

	t.Run("NO_REPLY on channel turn completes cleanly with 0 retries", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
			chunk(`{"role":"assistant","content":"NO_REPLY\n<alma_notification>无需回复</alma_notification>"}`, ""),
			chunk(`{}`, "stop"),
			notifUsage,
		)}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, setFeishuSource)
		if fin.Error != nil || fin.Outcome == nil {
			t.Fatalf("finish = %+v, want clean outcome", fin)
		}
		if len(l.bodies) != 1 {
			t.Fatalf("expected 1 LLM call (0 retries), got %d", len(l.bodies))
		}
	})

	t.Run("notification-only stop turn on channel completes silently without LLM_EMPTY_STREAM", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
			chunk(`{"role":"assistant","content":"<alma_notification>群成员回复“好”，保持静默。</alma_notification>"}`, ""),
			chunk(`{}`, "stop"),
			notifUsage,
		)}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, setFeishuSource)
		if fin.Error != nil || fin.Outcome == nil {
			t.Fatalf("finish = %+v, want silent outcome", fin)
		}
		if fin.Outcome.AlmaNotificationOverview == nil || *fin.Outcome.AlmaNotificationOverview != "群成员回复“好”，保持静默。" {
			t.Fatalf("notification = %v", fin.Outcome.AlmaNotificationOverview)
		}
		if len(l.bodies) != 1 {
			t.Fatalf("expected 1 LLM call (0 retries), got %d", len(l.bodies))
		}
	})

	t.Run("empty closed notification tag on channel stop turn completes silently", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
			chunk(`{"role":"assistant","content":"<alma_notification></alma_notification>"}`, ""),
			chunk(`{}`, "stop"),
			notifUsage,
		)}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, setFeishuSource)
		if fin.Error != nil || fin.Outcome == nil {
			t.Fatalf("finish = %+v, want silent outcome", fin)
		}
	})

	t.Run("notification-only on non-channel turn still triggers LLM_EMPTY_STREAM", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
			chunk(`{"role":"assistant","content":"<alma_notification>done</alma_notification>"}`, ""),
			chunk(`{}`, "stop"),
			notifUsage,
		)}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, nil)
		if fin.Error == nil || fin.Error.Message != "LLM_EMPTY_STREAM" {
			t.Fatalf("finish = %+v, want LLM_EMPTY_STREAM", fin)
		}
	})

	t.Run("genuine empty upstream stream on channel turn still triggers LLM_EMPTY_STREAM", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){sse(
			chunk(`{"role":"assistant","content":""}`, ""),
			chunk(`{}`, "stop"),
			zeroUsage,
		)}}
		b, th := newFakeBridge(), &fakeThreads{}
		_, fin := startTurn(t, l, b, th, setFeishuSource)
		if fin.Error == nil || fin.Error.Message != "LLM_EMPTY_STREAM" {
			t.Fatalf("finish = %+v, want LLM_EMPTY_STREAM", fin)
		}
	})
}

func TestRunAPIError(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		io.WriteString(w, `{"error":{"message":"bad key"}}`)
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Error == nil || fin.Error.StatusCode != 401 || fin.Error.Name != "AI_APICallError" {
		t.Fatalf("finish = %+v", fin.Error)
	}
	// streamTurn's onError: Node records the error (recordRejection, recordError).
	b.mu.Lock()
	defer b.mu.Unlock()
	var errs []*nodebridge.TurnError
	for _, tr := range b.traces {
		if tr.Error != nil {
			errs = append(errs, tr.Error)
		}
	}
	if len(errs) != 1 || errs[0].StatusCode != 401 || b.traces[0].MessageStorageID != "t1--ui1" {
		t.Fatalf("trace errors = %+v", b.traces)
	}
	if fin.AbortReason != "" {
		t.Fatalf("abort reason = %q", fin.AbortReason)
	}
}

func TestRunInactivityTimeout(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		io.WriteString(w, chunk(`{"role":"assistant","content":"x"}`, ""))
		f.Flush()
		time.Sleep(2 * time.Second)
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) { p["streamTimeoutMs"] = 300 })
	if fin.Error == nil || fin.Error.Name != "StreamInactivityTimeoutError" || fin.Error.ThresholdMs == nil || *fin.Error.ThresholdMs != 300 {
		t.Fatalf("finish = %+v", fin.Error)
	}
	if !strings.HasPrefix(fin.Error.Reason, "No LLM streaming data for 300ms") {
		t.Fatalf("reason = %q", fin.Error.Reason)
	}
	if fin.AbortReason != "inactivity_timeout" {
		t.Fatalf("abort reason = %q", fin.AbortReason)
	}
}

// A gateway that keeps the connection open with keepalives while its upstream
// hangs (Magpie: ": keepalive" every few seconds, codex behind it silent) is
// not activity: the watchdog fires on the stream tier and the turn can retry,
// instead of "thinking" until Alma is restarted (Discord: tangcuyu).
func TestRunInactivityTimeoutThroughKeepalives(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		io.WriteString(w, chunk(`{"role":"assistant","content":"x"}`, ""))
		f.Flush()
		for i := 0; i < 60; i++ {
			pings := []string{": keepalive\n\n", "event: ping\ndata: {\"type\":\"ping\"}\n\n"}
			if _, err := io.WriteString(w, pings[i%2]); err != nil {
				return
			}
			f.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) { p["streamTimeoutMs"] = 300 })
	if fin.Error == nil || fin.Error.Name != "StreamInactivityTimeoutError" || fin.Error.ThresholdMs == nil || *fin.Error.ThresholdMs != 300 {
		t.Fatalf("finish = %+v", fin.Error)
	}
}

// The 4 h cap aborts the turn in Node first (its tools stop, the trace is
// finalized as max_generation_time), then in Go.
func TestRunMaxGenerationTime(t *testing.T) {
	old := maxGenerationTime
	maxGenerationTime = 300 * time.Millisecond
	defer func() { maxGenerationTime = old }()
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		io.WriteString(w, chunk(`{"role":"assistant","content":"x"}`, ""))
		f.Flush()
		time.Sleep(2 * time.Second)
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Error == nil || fin.Error.Message != "Generation stopped" {
		t.Fatalf("finish = %+v", fin.Error)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.aborts) != 1 || b.aborts[0].Reason != "max_generation_time" || b.aborts[0].TurnID != "turn1" {
		t.Fatalf("aborts = %+v", b.aborts)
	}
}

// A tool that runs past the tool tier fails the turn unless Node reports
// activity for it (turn_activity resets the watchdog, as externalResetRef does).
func TestRunToolInactivity(t *testing.T) {
	toolCall := []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}
	withTool := func(p map[string]any) {
		p["toolTimeoutMs"] = 400
		p["tools"] = []any{map[string]any{"name": "echo", "type": "function", "inputSchema": map[string]any{"type": "object"}}}
	}
	for _, keepAlive := range []bool{false, true} {
		b, th := newFakeBridge(), &fakeThreads{}
		b.toolDelay, b.keepAlive = 1200*time.Millisecond, keepAlive
		_, fin := startTurn(t, &llm{script: toolCall}, b, th, withTool)
		if keepAlive {
			if fin.Outcome == nil || fin.Error != nil {
				t.Fatalf("kept alive: finish = %+v / %+v", fin.Outcome, fin.Error)
			}
			continue
		}
		if fin.Error == nil || fin.Error.Name != "StreamInactivityTimeoutError" || fin.Error.DuringTool == nil || !*fin.Error.DuringTool {
			t.Fatalf("finish = %+v", fin.Error)
		}
		if !strings.HasPrefix(fin.Error.Reason, "Tool execution produced no output for 400ms") {
			t.Fatalf("reason = %q", fin.Error.Reason)
		}
		if fin.AbortReason != "tool_execution_timeout" {
			t.Fatalf("abort reason = %q", fin.AbortReason)
		}
	}
}

func TestRunAbort(t *testing.T) {
	started := make(chan struct{})
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		io.WriteString(w, chunk(`{"role":"assistant","content":"partial"}`, ""))
		f.Flush()
		close(started)
		time.Sleep(3 * time.Second)
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	defer srv.Close()
	r := &Runner{Bridge: b, Threads: th, DB: func() *sqlDB { return nil }, Fetch: srv.Client().Do}
	r.Model = func(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, Fetch: fetch}).ChatModel("m"), nil
	}
	r.Run(json.RawMessage(`{"kind":"go","turnId":"turn1","threadId":"t1","messageStorageId":"t1--ui1","uiMessageId":"ui1","modelMessages":[{"role":"user","content":"hi"}],"streamTimeoutMs":10000}`))
	<-started
	time.Sleep(200 * time.Millisecond)
	r.Abort("turn1")
	select {
	case fin := <-b.finish:
		if fin.Error == nil || fin.Error.Message != "Generation stopped" {
			t.Fatalf("finish = %+v", fin)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no finish after abort")
	}
	ops := fmt.Sprint(b.ops())
	if !strings.Contains(ops, "stopped") {
		t.Fatalf("row ops = %s", ops)
	}
}

func TestRunSteering(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","content":"first"}`, ""), chunk(`{}`, "stop")),
		sse(chunk(`{"role":"assistant","content":"second"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.pending = 1
	b.steers = `[{"role":"user","content":"also this"}]`
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Outcome == nil || fin.Outcome.MessageStorageID != "t1--ui2" || fin.Outcome.UIMessageID != "ui2" {
		t.Fatalf("finish = %+v", fin)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], "also this") || !strings.Contains(l.bodies[1], "first") {
		t.Fatalf("requests = %v", l.bodies)
	}
	firsts := 0
	for _, op := range b.ops() {
		if op == nodebridge.RowFirst {
			firsts++
		}
	}
	if firsts != 2 {
		t.Fatalf("row ops = %v (want a new bubble)", b.ops())
	}
}

// TestRunSteeringFromRegistry (B28): with the registry's queue the step
// check never asks Node; the take and the finish carry Go's queue, read after
// a fence.
func TestRunSteeringFromRegistry(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","content":"first"}`, ""), chunk(`{}`, "stop")),
		sse(chunk(`{"role":"assistant","content":"second"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.pending = 1
	b.steers = `[{"role":"user","content":"also this"}]`
	var asked []string
	b.steerQueue = func(threadID string) []string {
		// Called with b.mu free (the runner never holds it).
		b.mu.Lock()
		defer b.mu.Unlock()
		asked = append(asked, threadID)
		if b.pending > 0 {
			return []string{"steer-1"}
		}
		return nil
	}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Outcome == nil || fin.Outcome.MessageStorageID != "t1--ui2" {
		t.Fatalf("finish = %+v", fin)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], "also this") {
		t.Fatalf("requests = %v", l.bodies)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.peeks != 0 {
		t.Fatalf("%d HTTP steering peeks with the registry's queue", b.peeks)
	}
	if len(b.takeQueues) != 1 || len(b.takeQueues[0]) != 1 || b.takeQueues[0][0] != "steer-1" {
		t.Fatalf("take queues = %v", b.takeQueues)
	}
	if fin.SteerQueue == nil || len(*fin.SteerQueue) != 0 {
		t.Fatalf("finish steerQueue = %v, want []", fin.SteerQueue)
	}
	for _, id := range asked {
		if id != "t1" {
			t.Fatalf("asked for thread %q", id)
		}
	}
	th.mu.Lock()
	fences := th.fences
	th.mu.Unlock()
	// One per registry read at least (steps, the take, the finish).
	if fences < len(asked) {
		t.Fatalf("%d fences for %d registry reads", fences, len(asked))
	}
}

// TestRunSteeringBodiesFromRegistry (B30): the take carries the queue and
// its bodies from one registry read.
func TestRunSteeringBodiesFromRegistry(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","content":"first"}`, ""), chunk(`{}`, "stop")),
		sse(chunk(`{"role":"assistant","content":"second"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.pending = 1
	b.steers = `[{"role":"user","content":"also this"}]`
	body := json.RawMessage(`{"id":"steer-1","role":"user","parts":[{"type":"text","text":"also this"}]}`)
	b.steerQueue = func(string) []string {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending > 0 {
			return []string{"steer-1"}
		}
		return nil
	}
	b.steerBodies = func(string) ([]string, []json.RawMessage) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending > 0 {
			return []string{"steer-1"}, []json.RawMessage{body}
		}
		return nil, nil
	}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Outcome == nil || fin.Outcome.MessageStorageID != "t1--ui2" {
		t.Fatalf("finish = %+v", fin)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.takeQueues) != 1 || len(b.takeQueues[0]) != 1 || b.takeQueues[0][0] != "steer-1" {
		t.Fatalf("take queues = %v", b.takeQueues)
	}
	if len(b.takeBodies) != 1 || len(b.takeBodies[0]) != 1 || string(b.takeBodies[0][0]) != string(body) {
		t.Fatalf("take bodies = %s", b.takeBodies)
	}
}

func TestRunAutoContinueOnLength(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","content":"cut"}`, ""), chunk(`{}`, "length")),
		sse(chunk(`{"role":"assistant","content":" rest"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, nil)
	if fin.Outcome == nil || fin.Outcome.MessageStorageID != "t1--ui1" {
		t.Fatalf("finish = %+v", fin)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], "reached the output length limit") {
		t.Fatalf("requests = %v", l.bodies)
	}
	// Not an auto-selection turn: nothing kept for later turns.
	if fin.Outcome.LoadedTools != nil {
		t.Fatalf("loadedTools = %v", fin.Outcome.LoadedTools)
	}
}

// After its tools a reply that breaks off in the middle of the thinking (the
// stream closes, no finish reason) is asked for again; the turn used to end
// there without a word.
func TestRunAsksABrokenOffReplyAgain(t *testing.T) {
	call := sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]}`, ""),
		chunk(`{}`, "tool_calls"))
	broken := func(w http.ResponseWriter, f http.Flusher) {
		_, _ = w.Write([]byte(chunk(`{"role":"assistant","reasoning_content":"let me look at"}`, "")))
		f.Flush()
	}
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		call, broken, sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.toolOut = `"file contents"`
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{"name": "Read", "type": "function", "inputSchema": map[string]any{"type": "object"}}}
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin.Error)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bodies) != 3 || !strings.Contains(l.bodies[2], "file contents") || !strings.Contains(l.bodies[2], "ended before the task was finished") {
		t.Fatalf("%d requests, last = %s", len(l.bodies), l.bodies[len(l.bodies)-1])
	}
}

// A ToolSearch result activates the tools it found (plus their companions)
// for the next step; the rest of the catalog stays off the wire.
func TestRunToolSearchActivation(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ToolSearch","arguments":"{\"query\":\"shell\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.toolOut = `{"tools":[{"id":"Bash"},{"id":"NotInCatalog"}]}`
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		def := func(n string) map[string]any {
			return map[string]any{"name": n, "type": "function", "inputSchema": map[string]any{"type": "object"}}
		}
		p["tools"] = []any{def("ToolSearch"), def("Bash"), def("BashOutput"), def("KillShell"), def("WebFetch")}
		p["initialActiveTools"] = []string{"ToolSearch"}
		p["stickyTools"] = true
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin.Error)
	}
	// What the turn ended with active is kept for later turns (metadata.loadedTools).
	if got, want := fin.Outcome.LoadedTools, []string{"ToolSearch", "Bash", "BashOutput", "KillShell"}; !slices.Equal(got, want) {
		t.Fatalf("loadedTools = %v, want %v", got, want)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bodies) != 2 {
		t.Fatalf("requests = %d", len(l.bodies))
	}
	if strings.Contains(l.bodies[0], `"Bash"`) {
		t.Fatalf("first request already has Bash: %s", l.bodies[0])
	}
	for _, want := range []string{`"ToolSearch"`, `"Bash"`, `"BashOutput"`, `"KillShell"`} {
		if !strings.Contains(l.bodies[1], want) {
			t.Fatalf("second request lacks %s: %s", want, l.bodies[1])
		}
	}
	if strings.Contains(l.bodies[1], `"WebFetch"`) {
		t.Fatalf("second request has WebFetch: %s", l.bodies[1])
	}
}

// A direct call to a catalog tool the turn left out loads it (activeToolSet.ts
// deferredToolsCalled): the next step offers it, and its error result asks
// the model to call it again rather than reading "unavailable" as final.
func TestRunDeferredToolCalledDirectly(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"WebFetch","arguments":"{}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		def := func(n string) map[string]any {
			return map[string]any{"name": n, "type": "function", "inputSchema": map[string]any{"type": "object"}}
		}
		p["tools"] = []any{def("ToolSearch"), def("Bash"), def("WebFetch")}
		p["initialActiveTools"] = []string{"ToolSearch"}
		p["stickyTools"] = true
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin.Error)
	}
	if got, want := fin.Outcome.LoadedTools, []string{"ToolSearch", "WebFetch"}; !slices.Equal(got, want) {
		t.Fatalf("loadedTools = %v, want %v", got, want)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bodies) != 2 || len(b.tools) != 0 {
		t.Fatalf("requests = %d, tools = %+v", len(l.bodies), b.tools)
	}
	if strings.Contains(l.bodies[0], `WebFetch`) {
		t.Fatalf("first request offers WebFetch: %s", l.bodies[0])
	}
	// Once in the assistant's tool_calls, once in the tools offered.
	if n := strings.Count(l.bodies[1], `"name":"WebFetch"`); n != 2 {
		t.Fatalf("second request names WebFetch %d times: %s", n, l.bodies[1])
	}
	if !strings.Contains(l.bodies[1], `Tool 'WebFetch' was not loaded yet; it is loaded now. Call it again with the same input.`) {
		t.Fatalf("second request lacks the reworded result: %s", l.bodies[1])
	}
	if strings.Contains(l.bodies[1], `"name":"Bash"`) {
		t.Fatalf("second request offers Bash: %s", l.bodies[1])
	}
}

// turnLoadedTools is activeToolSet.ts turnLoadedTools: the initial set, the
// activated tools and their companions, in the catalog, less
// AttemptCompletion; nothing without ToolSearch (not auto selection).
func TestTurnLoadedTools(t *testing.T) {
	tools := func(names ...string) []nodebridge.TurnTool {
		out := make([]nodebridge.TurnTool, len(names))
		for i, n := range names {
			out[i] = nodebridge.TurnTool{Name: n}
		}
		return out
	}
	cat := tools("Bash", "BashOutput", "KillShell", "Task", "TaskOutput", "Read", "ToolSearch", "AttemptCompletion", "plugin_x")
	got := turnLoadedTools([]string{"ToolSearch", "Read", "AttemptCompletion"}, []string{"Bash", "plugin_x", "gone", "Read"}, cat)
	if want := []string{"ToolSearch", "Read", "Bash", "plugin_x", "BashOutput", "KillShell"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := turnLoadedTools([]string{"Read"}, nil, tools("Read")); got != nil {
		t.Fatalf("no ToolSearch: %v", got)
	}
}

func TestDeferredToolsCalled(t *testing.T) {
	catalog := map[string]bool{"Bash": true, "WebFetch": true, "Read": true}
	active := func(n string) bool { return n == "Read" }
	calls := []ai.StreamPart{
		{Type: "tool-call", ToolCallID: "a", ToolName: "WebFetch", Invalid: true, Error: &ai.NoSuchToolError{ToolName: "WebFetch"}},
		{Type: "tool-call", ToolCallID: "b", ToolName: "Bash"},                // valid
		{Type: "tool-call", ToolCallID: "c", ToolName: "Read", Invalid: true}, // already active
		{Type: "tool-call", ToolCallID: "d", ToolName: "Nope", Invalid: true}, // not in the catalog
		{Type: "tool-call", ToolCallID: "", ToolName: "Bash", Invalid: true},  // no id
		{Type: "tool-call", ToolCallID: "e", ToolName: "x", Invalid: true, Error: &ai.NoSuchToolError{ToolName: "Bash"}},
	}
	got := deferredToolsCalled(calls, catalog, active)
	if len(got) != 2 || got[0] != (deferredCall{"a", "WebFetch"}) || got[1] != (deferredCall{"e", "Bash"}) {
		t.Fatalf("got %+v", got)
	}
	msgs := []ai.ModelMessage{
		{Role: "user", Content: "hi"},
		{Role: "tool", Parts: []ai.ModelPart{
			{Type: "tool-result", ToolCallID: "a", ToolName: "WebFetch", Output: &provider.ToolResultOutput{Type: "error-text", Value: "Model tried to call unavailable tool 'WebFetch'."}},
			{Type: "tool-result", ToolCallID: "z", ToolName: "Read", Output: &provider.ToolResultOutput{Type: "text", Value: "ok"}},
		}},
	}
	out, changed := noteDeferredToolsLoaded(msgs, got)
	if !changed || out[1].Parts[0].Output.Value != "Tool 'WebFetch' was not loaded yet; it is loaded now. Call it again with the same input." || out[1].Parts[1].Output.Value != "ok" {
		t.Fatalf("out = %+v", out)
	}
	if msgs[1].Parts[0].Output.Value == out[1].Parts[0].Output.Value {
		t.Fatal("input messages were mutated")
	}
	if _, changed := noteDeferredToolsLoaded(msgs, nil); changed {
		t.Fatal("changed with nothing loaded")
	}
}

func TestMentionsOverflowArchive(t *testing.T) {
	var msgs []ai.ModelMessage
	raw := `[{"role":"tool","content":[{"type":"tool-result","toolCallId":"c","toolName":"Bash","output":{"type":"json","value":{"note":"full output in /home/u/.config/alma/tool-overflow/x.txt"}}}]}]`
	if err := json.Unmarshal([]byte(raw), &msgs); err != nil {
		t.Fatal(err)
	}
	if !mentionsOverflowArchive(msgs, "/home/u/.config/alma/tool-overflow") {
		t.Fatal("pointer not found")
	}
	if mentionsOverflowArchive(msgs, "/elsewhere") || mentionsOverflowArchive(msgs, "") {
		t.Fatal("false positive")
	}
	got := expandActiveToolCompanions([]string{"Task", "Bash"}, map[string]bool{"Task": true, "TaskOutput": true, "Bash": true, "BashOutput": true})
	if strings.Join(got, ",") != "Task,Bash,BashOutput,TaskOutput" {
		t.Fatalf("companions = %v", got)
	}
}

// Input validation runs where the SDK runs it (Node's validator over the
// bridge): a refused input is a tool-error the model sees, and the tool never runs.
func TestRunToolInputInvalid(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{\"text\":5}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"sorry"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.validateFail = map[string]string{"echo": "Expected string, received number"}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{"name": "echo", "type": "function", "inputSchema": map[string]any{
			"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin.Error)
	}
	// Refused, repaired (5 -> "5"), validated again, refused again: as the SDK does.
	if len(b.tools) != 0 || len(b.validates) != 2 || string(b.validates[0].Input) != `{"text":5}` || string(b.validates[1].Input) != `{"text":"5"}` {
		t.Fatalf("tools = %+v, validates = %+v", b.tools, b.validates)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], `Type validation failed`) || !strings.Contains(l.bodies[1], `Expected string, received number`) {
		t.Fatalf("second request = %v", l.bodies)
	}
}

// G165: a native tool's refused input gets zod's error text from Go;
// Node's validator is never asked.
func TestRunNativeToolInputInvalid(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"sorry"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{"name": "Read", "type": "function", "native": map[string]any{"kind": "Read", "safetyMode": "exact"},
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"file_path": map[string]any{"type": "string"}}}}}
	})
	if fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin.Error)
	}
	if len(b.tools) != 0 || len(b.validates) != 0 {
		t.Fatalf("tools = %+v, validates = %+v", b.tools, b.validates)
	}
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], `Type validation failed`) || !strings.Contains(l.bodies[1], `Invalid input: expected string, received undefined`) {
		t.Fatalf("second request = %v", l.bodies)
	}
}

// A call to a near-miss tool name is repaired (toolCallRepair.ts) and runs.
func TestRunToolNameRepaired(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"default_api:Echo","arguments":"{\"text\":\"hi\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{"name": "echo", "type": "function", "inputSchema": map[string]any{
			"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}
	})
	if fin.Outcome == nil || len(b.tools) != 1 || b.tools[0].ToolName != "echo" {
		t.Fatalf("finish = %+v, tools = %+v", fin.Error, b.tools)
	}
}

func TestCacheWriteTokens(t *testing.T) {
	md := func(s string) provider.ProviderMetadata {
		v, _ := jsjson.DecodeString(s)
		return provider.ProviderMetadata{"anthropic": v.(*jsjson.Object)}
	}
	if got := cacheWriteTokens(md(`{"cacheCreationInputTokens":120}`)); got == nil || *got != 120 {
		t.Fatalf("got %v", got)
	}
	for _, s := range []string{`{"cacheCreationInputTokens":0}`, `{"cacheCreationInputTokens":null}`, `{}`} {
		if got := cacheWriteTokens(md(s)); got != nil {
			t.Fatalf("%s: got %v", s, *got)
		}
	}
	if cacheWriteTokens(nil) != nil {
		t.Fatal("nil metadata")
	}
}

// TestRunHoldStop (B24): a stop Go serves holds the stopped turn — no stopped
// row, no finish — until every hold is released; OnEnd runs after finish.
func TestRunHoldStop(t *testing.T) {
	started := make(chan struct{})
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){func(w http.ResponseWriter, f http.Flusher) {
		io.WriteString(w, chunk(`{"role":"assistant","content":"partial"}`, ""))
		f.Flush()
		close(started)
		time.Sleep(3 * time.Second)
	}}}
	b, th := newFakeBridge(), &fakeThreads{}
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	defer srv.Close()
	ended := make(chan string, 1)
	r := &Runner{Bridge: b, Threads: th, DB: func() *sqlDB { return nil }, Fetch: srv.Client().Do,
		OnEnd: func(threadID, turnID string) { ended <- threadID + "/" + turnID }}
	r.Model = func(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, Fetch: fetch}).ChatModel("m"), nil
	}
	if _, ok := r.HoldStop("turn1"); ok {
		t.Fatal("HoldStop on a turn that is not running")
	}
	r.Run(json.RawMessage(`{"kind":"go","turnId":"turn1","threadId":"t1","messageStorageId":"t1--ui1","uiMessageId":"ui1","modelMessages":[{"role":"user","content":"hi"}],"streamTimeoutMs":10000}`))
	<-started
	time.Sleep(200 * time.Millisecond)
	rel1, ok1 := r.HoldStop("turn1")
	rel2, ok2 := r.HoldStop("turn1")
	if !ok1 || !ok2 {
		t.Fatal("HoldStop on a running turn failed")
	}
	r.Abort("turn1")
	time.Sleep(300 * time.Millisecond)
	if strings.Contains(fmt.Sprint(b.ops()), "stopped") {
		t.Fatalf("stopped row before the release: %v", b.ops())
	}
	rel1()
	rel1() // idempotent
	time.Sleep(200 * time.Millisecond)
	select {
	case fin := <-b.finish:
		t.Fatalf("finish while a hold remains: %+v", fin)
	default:
	}
	rel2()
	select {
	case fin := <-b.finish:
		if fin.Error == nil || fin.Error.Message != "Generation stopped" {
			t.Fatalf("finish = %+v", fin)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no finish after the release")
	}
	if !strings.Contains(fmt.Sprint(b.ops()), "stopped") {
		t.Fatalf("row ops = %v", b.ops())
	}
	select {
	case got := <-ended:
		if got != "t1/turn1" {
			t.Fatalf("OnEnd = %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no OnEnd")
	}
}
