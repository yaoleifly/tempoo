package turns

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

type subEvent struct {
	Type   string          `json:"type"`
	CallID string          `json:"callId"`
	Op     string          `json:"op"`
	Req    json.RawMessage `json:"req"`
	Text   string          `json:"text"`
	Error  json.RawMessage `json:"error"`
	Steps  struct {
		Count        int      `json:"count"`
		ToolNames    []string `json:"toolNames"`
		FinishReason string   `json:"finishReason"`
	} `json:"steps"`
	Deltas       []map[string]any `json:"deltas"`
	Message      json.RawMessage  `json:"message"`
	FinalMessage json.RawMessage  `json:"finalMessage"`
	Name         string           `json:"name"`
	State        string           `json:"state"`
	Output       any              `json:"output"`
}

// runSub posts a run and plays Node: it answers each call with answer.
func runSub(t *testing.T, l *llm, req map[string]any, answer func(op string, raw json.RawMessage) any) []subEvent {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	t.Cleanup(srv.Close)
	r := &Runner{}
	r.Fetch = srv.Client().Do
	r.SubagentModel = func(*SubagentRequest) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, APIKey: "k", Fetch: srv.Client().Do, IncludeUsage: true}).ChatModel("m"), nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc(SubagentRunPath, r.ServeSubagent)
	mux.HandleFunc(SubagentReplyPath, r.ServeSubagentReply)
	gs := httptest.NewServer(mux)
	t.Cleanup(gs.Close)
	body, _ := json.Marshal(req)
	resp, err := http.Post(gs.URL+SubagentRunPath, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []subEvent
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev subEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad event %q: %v", line, err)
		}
		out = append(out, ev)
		if ev.Type == "call" {
			res, _ := json.Marshal(answer(ev.Op, ev.Req))
			rb, _ := json.Marshal(map[string]any{"runId": req["runId"], "callId": ev.CallID, "result": json.RawMessage(res)})
			go func() {
				r2, err := http.Post(gs.URL+SubagentReplyPath, "application/json", bytes.NewReader(rb))
				if err == nil {
					r2.Body.Close()
				}
			}()
		}
	}
	return out
}

func echoTool() map[string]any {
	return map[string]any{"name": "echo", "description": "echo", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}
}

func TestSubagentRun(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{\"text\":\"hi\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"), usageChunk),
		sse(chunk(`{"role":"assistant","content":"all "}`, ""), chunk(`{"content":"done"}`, ""), chunk(`{}`, "stop"), usageChunk),
	}}
	var toolReq nodebridge.TurnToolRequest
	events := runSub(t, l, map[string]any{
		"runId": "r1", "threadId": "t1", "providerId": "p1", "modelId": "m", "systemPrompt": "be a subagent", "prompt": "do it",
		"tools": []any{echoTool()}, "maxSteps": 2, "progress": true, "deltaThreadId": "t1", "deltaMessageId": "m1",
	}, func(op string, raw json.RawMessage) any {
		switch op {
		case "validate":
			var v nodebridge.TurnValidateRequest
			_ = json.Unmarshal(raw, &v)
			return map[string]any{"success": true, "value": v.Input}
		case "tool":
			_ = json.Unmarshal(raw, &toolReq)
			return map[string]any{"output": "echoed hi"}
		}
		return map[string]any{}
	})
	if toolReq.ToolName != "echo" || toolReq.ToolCallID != "call_1" || !strings.Contains(string(toolReq.Input), `"hi"`) {
		t.Fatalf("tool call %+v", toolReq)
	}
	var end *subEvent
	var added, deltas, steps, settled int
	for i := range events {
		switch events[i].Type {
		case "end":
			end = &events[i]
		case "added":
			added++
		case "delta":
			deltas += len(events[i].Deltas)
		case "step":
			steps++
		case "tool":
			settled++
			if events[i].Name != "echo" || events[i].State != "output-available" || events[i].Output != "echoed hi" {
				t.Errorf("tool event %+v", events[i])
			}
		}
	}
	if end == nil || len(end.Error) > 0 {
		t.Fatalf("end %+v", end)
	}
	if end.Text != "all done" || end.Steps.Count != 2 || len(end.Steps.ToolNames) != 1 || end.Steps.FinishReason != "stop" {
		t.Fatalf("end %+v", end)
	}
	if added != 1 || deltas == 0 || steps != 2 || settled != 1 {
		t.Fatalf("added %d deltas %d steps %d settled %d", added, deltas, steps, settled)
	}
	if !strings.Contains(string(end.FinalMessage), `"text":"all done"`) {
		t.Fatalf("final message %s", end.FinalMessage)
	}
	// The last allowed step is the final report: no tool calls, the nudge.
	if len(l.bodies) != 2 || !strings.Contains(l.bodies[1], `"tool_choice":"none"`) || !strings.Contains(l.bodies[1], "You have reached the step limit") {
		t.Fatalf("second request %s", l.bodies[1])
	}
	if strings.Contains(l.bodies[0], "step limit") || !strings.Contains(l.bodies[0], "be a subagent") {
		t.Fatalf("first request %s", l.bodies[0])
	}
}

func TestSubagentToolErrorAndNoProgress(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{}"}}]}`, ""),
			chunk(`{}`, "tool_calls")),
		sse(chunk(`{"role":"assistant","content":"failed"}`, ""), chunk(`{}`, "stop")),
	}}
	events := runSub(t, l, map[string]any{
		"runId": "r2", "prompt": "x", "tools": []any{echoTool()}, "maxSteps": 5,
	}, func(op string, raw json.RawMessage) any {
		if op == "validate" {
			return map[string]any{"success": true, "value": map[string]any{}}
		}
		return map[string]any{"error": "boom"}
	})
	for _, ev := range events {
		if ev.Type == "added" || ev.Type == "delta" || ev.Type == "tool" {
			t.Fatalf("progress event without progress: %+v", ev)
		}
	}
	last := events[len(events)-1]
	if last.Type != "end" || last.Text != "failed" || len(last.Error) > 0 {
		t.Fatalf("end %+v", last)
	}
	if !strings.Contains(l.bodies[1], "boom") || strings.Contains(l.bodies[1], `"tool_choice":"none"`) {
		t.Fatalf("second request %s", l.bodies[1])
	}
}

func TestSubagentModelError(t *testing.T) {
	r := &Runner{SubagentModel: func(*SubagentRequest) (provider.LanguageModel, error) { return nil, errNoModel }}
	rec := httptest.NewRecorder()
	r.ServeSubagent(rec, httptest.NewRequest("POST", SubagentRunPath, strings.NewReader(`{"runId":"r3"}`)))
	if !strings.Contains(rec.Body.String(), `"type":"fallback"`) {
		t.Fatalf("%s", rec.Body.String())
	}
}

var errNoModel = &ai.TypeError{Message: "no model"}

func TestFinalReportStep(t *testing.T) {
	if _, ok := finalReportStep(0, 1, nil); ok {
		t.Fatal("maxSteps 1")
	}
	if _, ok := finalReportStep(1, 3, nil); ok {
		t.Fatal("not last")
	}
	msgs, ok := finalReportStep(2, 3, []ai.ModelMessage{ai.UserMessage("a")})
	if !ok || len(msgs) != 2 {
		t.Fatal("last step")
	}
}

func TestBudgetNote(t *testing.T) {
	// emptySubagentResult.test.ts's budgetNote cases.
	if budgetNote(79, 100) != "" || budgetNote(99, 100) != "" || budgetNote(5, 9) != "" {
		t.Fatal("outside the last fifth / report step / small budget")
	}
	want := "Step budget: this is step 81 of 100. 19 more step(s) may call tools; after that you must write your final answer. " +
		"Lock in finished work first — for code, run the checks and save (or commit, if your task asks for commits) what is done — before starting anything new."
	if got := budgetNote(80, 100); got != want {
		t.Fatalf("budgetNote(80, 100) = %q", got)
	}
	if !strings.Contains(budgetNote(98, 100), "1 more step(s)") {
		t.Fatal("step 99 of 100")
	}
	if budgetNote(8, 11) == "" || budgetNote(7, 11) != "" {
		t.Fatal("ceil(11/5) = 3: steps 8 and 9 warn")
	}
}

func TestTaskSetupSteps(t *testing.T) {
	rec, tpl := jsjson.NewObject(), jsjson.NewObject()
	if taskSetupSteps(rec, tpl) != 100 {
		t.Fatal("default")
	}
	tpl.Set("maxSteps", float64(200))
	if taskSetupSteps(rec, tpl) != 200 {
		t.Fatal("settings")
	}
	rec.Set("maxSteps", float64(40))
	if taskSetupSteps(rec, tpl) != 40 {
		t.Fatal("the Task call's own")
	}
	rec.Set("maxSteps", float64(9000))
	if taskSetupSteps(rec, nil) != 500 {
		t.Fatal("clamped")
	}
}

func TestSubagentTrackerDeltas(t *testing.T) {
	tr := &subagentTracker{}
	tr.init([]ai.UIMessagePart{{Type: "text", Text: "he", State: "streaming"}})
	d := tr.deltas("t", "m", []ai.UIMessagePart{{Type: "text", Text: "hello", State: "done"}})
	if len(d) != 2 {
		t.Fatalf("%d deltas", len(d))
	}
	b, _ := json.Marshal(d)
	if !strings.Contains(string(b), `"type":"text_append","messageId":"m","threadId":"t","seq":1,"partIndex":0,"partType":"text","text":"llo"`) ||
		!strings.Contains(string(b), `"type":"text_done"`) {
		t.Fatalf("%s", b)
	}
	if d := tr.deltas("t", "m", []ai.UIMessagePart{{Type: "text", Text: "hello", State: "done"}}); len(d) != 0 {
		t.Fatalf("unchanged: %v", d)
	}
	d = tr.deltas("t", "m", []ai.UIMessagePart{{Type: "text", Text: "hello", State: "done"}, {Type: "tool-echo", ToolCallID: "c", State: "input-streaming"}})
	if len(d) != 1 {
		t.Fatalf("part add %v", d)
	}
	d = tr.deltas("t", "m", []ai.UIMessagePart{{Type: "text", Text: "hello", State: "done"}, {Type: "tool-echo", ToolCallID: "c", State: "output-available", Output: "ok"}})
	b, _ = json.Marshal(d)
	if len(d) != 1 || !strings.Contains(string(b), `"type":"tool_output_set"`) || !strings.Contains(string(b), `"output":"ok","state":"output-available"`) {
		t.Fatalf("%s", b)
	}
}

func TestSubagentCancel(t *testing.T) {
	block := make(chan struct{})
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		func(w http.ResponseWriter, f http.Flusher) {
			io.WriteString(w, chunk(`{"role":"assistant","content":"partial"}`, ""))
			f.Flush()
			<-block
		},
	}}
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) }) // runs before srv.Close
	r := &Runner{Fetch: srv.Client().Do}
	r.SubagentModel = func(*SubagentRequest) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, APIKey: "k", Fetch: srv.Client().Do}).ChatModel("m"), nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc(SubagentRunPath, r.ServeSubagent)
	mux.HandleFunc(SubagentReplyPath, r.ServeSubagentReply)
	gs := httptest.NewServer(mux)
	t.Cleanup(gs.Close)
	resp, err := http.Post(gs.URL+SubagentRunPath, "application/json", strings.NewReader(`{"runId":"rc","prompt":"x","maxSteps":3,"progress":true,"deltaThreadId":"t","deltaMessageId":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var end subEvent
	for sc.Scan() {
		var ev subEvent
		if strings.TrimSpace(sc.Text()) == "" || json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Type == "added" {
			r2, err := http.Post(gs.URL+SubagentReplyPath, "application/json", strings.NewReader(`{"runId":"rc","cancel":true}`))
			if err != nil {
				t.Fatal(err)
			}
			r2.Body.Close()
		}
		if ev.Type == "end" {
			end = ev
		}
	}
	if !strings.Contains(string(end.Error), "AbortError") || !strings.Contains(string(end.FinalMessage), "partial") {
		t.Fatalf("end %+v %s", end, end.FinalMessage)
	}
}

// With nativeTools, Go runs the subagent's Read itself; Bash (tagged too)
// still goes to Node, and the visits Go owes Node arrive with the next call
// or the end.
func TestSubagentNativeTools(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello native\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"file_path": map[string]any{"type": "string"}, "command": map[string]any{"type": "string"}}}
	tools := []any{
		map[string]any{"name": "Read", "description": "read", "inputSchema": schema, "native": map[string]any{"kind": "Read", "safetyMode": "exact"}},
		map[string]any{"name": "Bash", "description": "bash", "inputSchema": schema, "native": map[string]any{"kind": "Bash", "safetyMode": "exact"}},
	}
	script := func() *llm {
		return &llm{script: []func(http.ResponseWriter, http.Flusher){
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_r","type":"function","function":{"name":"Read","arguments":"{\"file_path\":\"a.txt\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"true\",\"description\":\"d\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			sse(chunk(`{"role":"assistant","content":"ok"}`, ""), chunk(`{}`, "stop"), usageChunk),
		}}
	}
	run := func(native any) (*llm, []nodebridge.TurnToolRequest, []subEvent) {
		l := script()
		var mu sync.Mutex
		var calls []nodebridge.TurnToolRequest
		req := map[string]any{"runId": "rn", "threadId": "t1", "prompt": "x", "tools": tools, "maxSteps": 4}
		if native != nil {
			req["nativeTools"] = native
		}
		events := runSub(t, l, req, func(op string, raw json.RawMessage) any {
			switch op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(raw, &v)
				return map[string]any{"success": true, "value": v.Input}
			case "tool":
				var r nodebridge.TurnToolRequest
				_ = json.Unmarshal(raw, &r)
				mu.Lock()
				calls = append(calls, r)
				mu.Unlock()
				return map[string]any{"output": "from node"}
			}
			return map[string]any{}
		})
		return l, calls, events
	}

	l, calls, events := run(map[string]any{"root": dir, "timeoutMs": 60000, "longTimeoutMs": 60000, "maxTimeoutMs": 60000})
	if len(calls) != 1 || calls[0].ToolName != "Bash" {
		t.Fatalf("node calls %+v", calls)
	}
	if len(calls[0].Rearview) != 1 || calls[0].Rearview[0] != (nodebridge.RearviewVisit{Tool: "Read", Mark: rearviewOK}) {
		t.Fatalf("rearview %+v", calls[0].Rearview)
	}
	if !strings.Contains(l.bodies[1], "hello native") {
		t.Fatalf("second request %s", l.bodies[1])
	}
	if end := events[len(events)-1]; end.Type != "end" || end.Text != "ok" {
		t.Fatalf("end %+v", end)
	}

	// Without nativeTools every tool is Node's.
	_, calls, _ = run(nil)
	if len(calls) != 2 || calls[0].ToolName != "Read" || calls[1].ToolName != "Bash" {
		t.Fatalf("node calls %+v", calls)
	}
}

func TestSubagentNativeBash(t *testing.T) {
	if !bashNativeSupported {
		t.Skip("no native bash here")
	}
	dir := t.TempDir()
	schema := map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}}
	tools := []any{map[string]any{"name": "Bash", "description": "bash", "inputSchema": schema, "native": map[string]any{"kind": "Bash", "safetyMode": "exact"}}}
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"echo \\\"$ALMA_THREAD_ID/$ALMA_MESSAGE_ID/$ALMA_TOOL_CALL_ID\\\"\",\"description\":\"d\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"), usageChunk),
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_d","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"sudo touch x # DENY\",\"description\":\"d\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"), usageChunk),
		sse(chunk(`{"role":"assistant","content":"ok"}`, ""), chunk(`{}`, "stop"), usageChunk),
	}}
	var mu sync.Mutex
	var bash []nodebridge.TurnBashRequest
	var tool int
	native := map[string]any{"root": dir, "timeoutMs": 60000, "longTimeoutMs": 60000, "maxTimeoutMs": 60000,
		"bash": map[string]any{"shell": "/bin/bash", "shellArgs": []string{"-c"}, "env": map[string]string{"PATH": os.Getenv("PATH"), "HOME": dir}, "scratchDir": dir}}
	req := map[string]any{"runId": "rb", "threadId": "t1", "prompt": "x", "tools": tools, "maxSteps": 4, "nativeTools": native,
		"bashContext": map[string]any{"threadId": "t1", "messageId": "m9"}}
	events := runSub(t, l, req, func(op string, raw json.RawMessage) any {
		mu.Lock()
		defer mu.Unlock()
		switch op {
		case "validate":
			var v nodebridge.TurnValidateRequest
			_ = json.Unmarshal(raw, &v)
			return map[string]any{"success": true, "value": v.Input}
		case "bash":
			var r nodebridge.TurnBashRequest
			_ = json.Unmarshal(raw, &r)
			bash = append(bash, r)
			if r.Op == "gate" {
				if strings.Contains(r.Command, "DENY") {
					return map[string]any{"error": "[Bash Permission] Command denied by user.", "approvalDecision": map[string]any{"approved": false}}
				}
				return map[string]any{"allowed": true}
			}
			return map[string]any{}
		case "tool":
			tool++
		}
		return map[string]any{"output": "from node"}
	})
	if tool != 0 {
		t.Fatalf("%d tool calls reached Node", tool)
	}
	var gates, streamed []string
	for _, b := range bash {
		switch b.Op {
		case "gate":
			gates = append(gates, b.Command)
		case "stream":
			streamed = append(streamed, b.Stdout)
		default:
			t.Fatalf("op %q went to the run's channel", b.Op)
		}
	}
	if len(gates) != 1 || !strings.Contains(gates[0], "DENY") {
		t.Fatalf("gates %q", gates)
	}
	if strings.Join(streamed, "") != "t1/m9/call_b\n" {
		t.Fatalf("streamed %q", streamed)
	}
	if !strings.Contains(l.bodies[1], `t1/m9/call_b\\n`) || !strings.Contains(l.bodies[2], "Command denied by user") {
		t.Fatalf("requests\n%s\n%s", l.bodies[1], l.bodies[2])
	}
	if end := events[len(events)-1]; end.Type != "end" || end.Text != "ok" {
		t.Fatalf("end %+v", end)
	}
}

func TestSubagentNativeSkill(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: notes\ndescription: d\n---\nUse the notes CLI.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"skill": map[string]any{"type": "string"}}}
	tools := []any{map[string]any{"name": "Skill", "description": "skill", "inputSchema": schema, "native": map[string]any{"kind": "Skill", "safetyMode": "exact"}}}
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_s","type":"function","function":{"name":"Skill","arguments":"{\"skill\":\" Notes \"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"), usageChunk),
		sse(chunk(`{"role":"assistant","content":"ok"}`, ""), chunk(`{}`, "stop"), usageChunk),
	}}
	var calls int
	req := map[string]any{"runId": "rs", "threadId": "t1", "prompt": "x", "tools": tools, "maxSteps": 4,
		"nativeTools": map[string]any{"timeoutMs": 60000, "longTimeoutMs": 60000, "maxTimeoutMs": 60000, "skills": map[string]any{
			"list":      []any{map[string]any{"id": "s1", "name": "notes", "path": dir, "enabled": true}},
			"available": []any{"notes"},
		}}}
	runSub(t, l, req, func(op string, raw json.RawMessage) any {
		switch op {
		case "validate":
			var v nodebridge.TurnValidateRequest
			_ = json.Unmarshal(raw, &v)
			return map[string]any{"success": true, "value": v.Input}
		case "tool":
			calls++
			return map[string]any{"output": "from node"}
		}
		return map[string]any{}
	})
	if calls != 0 {
		t.Fatalf("%d tool calls reached node", calls)
	}
	if !strings.Contains(l.bodies[1], "# Skill: notes") || !strings.Contains(l.bodies[1], "Use the notes CLI.") {
		t.Fatalf("second request %s", l.bodies[1])
	}
}

// Regression for Discord: tangcuyu — subagent steering previously re-inserted
// previously delivered steers by saved index on every subsequent step, even
// though ai.StreamText persists PrepareStepResult.Messages across steps. On a
// second steer or after mid-turn compaction that inserted a user message right
// between an assistant tool-call and its tool result, failing with
// AI_MissingToolResultsError.
func TestSubagentSteerDoesNotSplitToolCallPairs(t *testing.T) {
	t.Run("two_steers_with_parallel_tool_calls", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){
			// Step 0: single tool call; steer #1 arrives while it runs.
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"echo","arguments":"{\"text\":\"step0\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 1: two parallel tool calls; steer #2 arrives while they run.
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call8d837afa9151435590251b16","type":"function","function":{"name":"echo","arguments":"{\"text\":\"p1\"}"}},{"index":1,"id":"calld615426850be46b2b9a877a1","type":"function","function":{"name":"echo","arguments":"{\"text\":\"p2\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 2: another tool call so step 3 runs with both steers in history.
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"echo","arguments":"{\"text\":\"step2\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 3: final answer (used to fail with MissingToolResultsError).
			sse(chunk(`{"role":"assistant","content":"all done"}`, ""), chunk(`{}`, "stop"), usageChunk),
		}}
		const runID = "steer-two-parallel"
		var mu sync.Mutex
		sentTwo := false
		events := runSub(t, l, map[string]any{
			"runId": runID, "threadId": "t1", "prompt": "investigate", "tools": []any{echoTool()}, "maxSteps": 6,
		}, func(op string, raw json.RawMessage) any {
			switch op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(raw, &v)
				return map[string]any{"success": true, "value": v.Input}
			case "tool":
				var tr nodebridge.TurnToolRequest
				_ = json.Unmarshal(raw, &tr)
				mu.Lock()
				switch tr.ToolCallID {
				case "call_0":
					ControlSubagent("send", runID, "first steer")
				case "call8d837afa9151435590251b16":
					if !sentTwo {
						sentTwo = true
						ControlSubagent("send", runID, "second steer")
					}
				}
				mu.Unlock()
				return map[string]any{"output": "ok:" + tr.ToolCallID}
			}
			return map[string]any{}
		})
		end := events[len(events)-1]
		if end.Type != "end" || len(end.Error) > 0 || end.Text != "all done" {
			t.Fatalf("end = %+v, error = %s", end, string(end.Error))
		}
		if len(l.bodies) != 4 {
			t.Fatalf("expected 4 model requests, got %d", len(l.bodies))
		}
		// Each steer must appear exactly once in the final request, never duplicated.
		if c := strings.Count(l.bodies[3], "first steer"); c != 1 {
			t.Fatalf("first steer count in final request = %d, want 1\n%s", c, l.bodies[3])
		}
		if c := strings.Count(l.bodies[3], "second steer"); c != 1 {
			t.Fatalf("second steer count in final request = %d, want 1\n%s", c, l.bodies[3])
		}
	})

	t.Run("steer_then_mid_turn_compaction", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){
			// Step 0: tool call; steer arrives during execution.
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"echo","arguments":"{\"text\":\"step0\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 1: parallel tool calls after steer.
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"echo","arguments":"{\"text\":\"a\"}"}},{"index":1,"id":"call_b","type":"function","function":{"name":"echo","arguments":"{\"text\":\"b\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 2: runs after compaction prepends [summary, continuation] before [asst(a,b), tool(a,b)].
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_c","type":"function","function":{"name":"echo","arguments":"{\"text\":\"c\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			// Step 3: final answer (used to fail when old steer re-inserted at odd index 3 between asst(a,b) and tool(a,b)).
			sse(chunk(`{"role":"assistant","content":"survived compaction"}`, ""), chunk(`{}`, "stop"), usageChunk),
		}}
		const runID = "steer-then-compact"
		compactedOnce := false
		events := runSub(t, l, map[string]any{
			"runId": runID, "threadId": "t1", "prompt": "investigate", "tools": []any{echoTool()}, "maxSteps": 6, "compaction": true,
		}, func(op string, raw json.RawMessage) any {
			switch op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(raw, &v)
				return map[string]any{"success": true, "value": v.Input}
			case "tool":
				var tr nodebridge.TurnToolRequest
				_ = json.Unmarshal(raw, &tr)
				if tr.ToolCallID == "call_0" {
					ControlSubagent("send", runID, "stay focused")
				}
				return map[string]any{"output": "ok:" + tr.ToolCallID}
			case "compact":
				var req struct {
					StepNumber int               `json:"stepNumber"`
					Messages   []ai.ModelMessage `json:"messages"`
				}
				_ = json.Unmarshal(raw, &req)
				if req.StepNumber == 2 && !compactedOnce && len(req.Messages) >= 2 {
					compactedOnce = true
					tail := req.Messages[len(req.Messages)-2:]
					return map[string]any{
						"messages": append([]ai.ModelMessage{
							ai.UserMessage("<context_summary>\nsummary\n</context_summary>"),
							ai.UserMessage("<system-reminder>\ncontinue\n</system-reminder>"),
						}, tail...),
					}
				}
				return map[string]any{}
			}
			return map[string]any{}
		})
		end := events[len(events)-1]
		if end.Type != "end" || len(end.Error) > 0 || end.Text != "survived compaction" {
			t.Fatalf("end = %+v, error = %s", end, string(end.Error))
		}
		if !compactedOnce {
			t.Fatal("expected compaction to run on step 2")
		}
		if len(l.bodies) != 4 {
			t.Fatalf("expected 4 model requests, got %d", len(l.bodies))
		}
	})

	t.Run("steer_and_compaction_same_step", func(t *testing.T) {
		l := &llm{script: []func(http.ResponseWriter, http.Flusher){
			sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"echo","arguments":"{\"text\":\"step0\"}"}}]}`, ""),
				chunk(`{}`, "tool_calls"), usageChunk),
			sse(chunk(`{"role":"assistant","content":"got urgent redirect"}`, ""), chunk(`{}`, "stop"), usageChunk),
		}}
		const runID = "steer-and-compact-same"
		sawSteerInCompact := false
		events := runSub(t, l, map[string]any{
			"runId": runID, "threadId": "t1", "prompt": "investigate", "tools": []any{echoTool()}, "maxSteps": 4, "compaction": true,
		}, func(op string, raw json.RawMessage) any {
			switch op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(raw, &v)
				return map[string]any{"success": true, "value": v.Input}
			case "tool":
				ControlSubagent("send", runID, "urgent redirect")
				return map[string]any{"output": "ok"}
			case "compact":
				var req struct {
					StepNumber int               `json:"stepNumber"`
					Messages   []ai.ModelMessage `json:"messages"`
				}
				_ = json.Unmarshal(raw, &req)
				if len(req.Messages) > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Content, "urgent redirect") {
					sawSteerInCompact = true
					return map[string]any{
						"messages": []ai.ModelMessage{
							ai.UserMessage("<context_summary>\nsummary\n</context_summary>"),
							ai.UserMessage("<system-reminder>\ncontinue\n</system-reminder>"),
							req.Messages[len(req.Messages)-1],
						},
					}
				}
				return map[string]any{}
			}
			return map[string]any{}
		})
		end := events[len(events)-1]
		if end.Type != "end" || len(end.Error) > 0 || end.Text != "got urgent redirect" {
			t.Fatalf("end = %+v, error = %s", end, string(end.Error))
		}
		if !sawSteerInCompact {
			t.Fatal("expected compaction to see the newly appended steer")
		}
		if c := strings.Count(l.bodies[1], "urgent redirect"); c != 1 {
			t.Fatalf("urgent redirect count = %d, want 1\n%s", c, l.bodies[1])
		}
	})
}

func TestSubagentCompactVerifySuspendStaysInLockstep(t *testing.T) {
	const highUsage = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","usage":{"prompt_tokens":8500,"completion_tokens":50,"total_tokens":8550}}` + "\n\n"
	toolStep := func(id string, extra ...string) func(http.ResponseWriter, http.Flusher) {
		parts := []string{
			chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"`+id+`","type":"function","function":{"name":"echo","arguments":"{\"text\":\"`+id+`\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"),
		}
		parts = append(parts, extra...)
		return sse(parts...)
	}
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		toolStep("call_0", highUsage), // step 0 -> triggers compaction on step 1
		toolStep("call_1"),            // step 1 -> omits usage so verify is deferred past cooldown
		toolStep("call_2", highUsage), // step 2 -> returns >= trigger alongside a huge tool output
		toolStep("call_3", highUsage), // step 3 -> must stay suspended on step 4
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop"), highUsage),
	}}
	var compactSteps []int
	events := runSub(t, l, map[string]any{
		"runId": "verify-suspend-lockstep", "threadId": "t1", "prompt": "investigate",
		"tools": []any{echoTool()}, "maxSteps": 8, "compaction": true,
		"compactGate": map[string]any{"contextWindow": 10000, "outputLimit": 1000, "threshold": 80, "overhead": 100},
	}, func(op string, raw json.RawMessage) any {
		switch op {
		case "validate":
			var v nodebridge.TurnValidateRequest
			_ = json.Unmarshal(raw, &v)
			return map[string]any{"success": true, "value": v.Input}
		case "tool":
			var tr nodebridge.TurnToolRequest
			_ = json.Unmarshal(raw, &tr)
			if tr.ToolCallID == "call_2" {
				return map[string]any{"output": strings.Repeat("token ", 2500)}
			}
			return map[string]any{"output": "ok"}
		case "compact":
			var req struct {
				StepNumber int               `json:"stepNumber"`
				Messages   []ai.ModelMessage `json:"messages"`
			}
			_ = json.Unmarshal(raw, &req)
			compactSteps = append(compactSteps, req.StepNumber)
			if req.StepNumber == 1 {
				return map[string]any{"messages": append([]ai.ModelMessage{ai.UserMessage("<context_summary>s</context_summary>")}, req.Messages...)}
			}
			return map[string]any{}
		}
		return map[string]any{}
	})
	end := events[len(events)-1]
	if end.Type != "end" || len(end.Error) > 0 || end.Text != "done" {
		t.Fatalf("end = %+v, error = %s", end, string(end.Error))
	}
	if len(compactSteps) != 2 || compactSteps[0] != 1 || compactSteps[1] != 3 {
		t.Fatalf("compactSteps = %v, want [1 3] (step 3 verify must suspend without immediately re-arming for step 4)", compactSteps)
	}
}

func TestSubagentReactiveCompactionOnContextOverflow(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		// Step 0: tool call succeeds.
		sse(
			chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"echo","arguments":"{\"text\":\"big\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"),
			usageChunk,
		),
		// Step 1: provider refuses with Chinese context-overflow error.
		func(w http.ResponseWriter, _ http.Flusher) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"上下文约 131755 tokens，已超过该模型 256K（262144）窗口。请将客户端上下文窗口设为 256000 并开启自动压缩，或新开会话后继续"}}`))
		},
		// After reactive forced compaction, resumed stream completes cleanly.
		sse(chunk(`{"role":"assistant","content":"recovered after overflow"}`, ""), chunk(`{}`, "stop"), usageChunk),
	}}

	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	t.Cleanup(srv.Close)
	dataDir := t.TempDir()
	r := &Runner{DataDir: dataDir}
	r.Fetch = srv.Client().Do
	r.SubagentModel = func(*SubagentRequest) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, APIKey: "k", Fetch: srv.Client().Do, IncludeUsage: true}).ChatModel("glm-5"), nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc(SubagentRunPath, r.ServeSubagent)
	mux.HandleFunc(SubagentReplyPath, r.ServeSubagentReply)
	gs := httptest.NewServer(mux)
	t.Cleanup(gs.Close)

	body, _ := json.Marshal(map[string]any{
		"runId": "reactive-overflow", "threadId": "t1", "providerId": "zai", "modelId": "glm-5",
		"prompt": "sync files", "tools": []any{echoTool()}, "maxSteps": 6, "compaction": true,
		"compactGate": map[string]any{"contextWindow": 262144, "outputLimit": 8192, "threshold": 80, "overhead": 100},
	})
	resp, err := http.Post(gs.URL+SubagentRunPath, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var (
		events           []subEvent
		sawForceCompact  bool
		compactWin       float64
		sawStreamError   bool
	)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev subEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad event %q: %v", line, err)
		}
		events = append(events, ev)
		if ev.Type == "stream_error" {
			sawStreamError = true
		}
		if ev.Type == "call" {
			var ans any = map[string]any{}
			switch ev.Op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(ev.Req, &v)
				ans = map[string]any{"success": true, "value": v.Input}
			case "tool":
				ans = map[string]any{"output": "file contents"}
			case "compact":
				var req struct {
					Force         bool              `json:"force"`
					ContextWindow float64           `json:"contextWindow"`
					Messages      []ai.ModelMessage `json:"messages"`
				}
				_ = json.Unmarshal(ev.Req, &req)
				if req.Force {
					sawForceCompact = true
					compactWin = req.ContextWindow
					ans = map[string]any{"messages": []ai.ModelMessage{ai.UserMessage("<context_summary>compacted</context_summary>"), ai.UserMessage("continue")}}
				}
			}
			res, _ := json.Marshal(ans)
			rb, _ := json.Marshal(map[string]any{"runId": "reactive-overflow", "callId": ev.CallID, "result": json.RawMessage(res)})
			go func() {
				r2, err := http.Post(gs.URL+SubagentReplyPath, "application/json", bytes.NewReader(rb))
				if err == nil {
					r2.Body.Close()
				}
			}()
		}
	}

	if sawStreamError {
		t.Fatal("expected no stream_error event when reactive compaction recovers cleanly")
	}
	if !sawForceCompact {
		t.Fatal("expected reactive forced compaction call on context overflow")
	}
	if compactWin != 111991 {
		t.Fatalf("forced compact contextWindow = %v, want 111991 (floor(131755 * 0.85))", compactWin)
	}
	end := events[len(events)-1]
	if end.Type != "end" || len(end.Error) > 0 || end.Text != "recovered after overflow" {
		t.Fatalf("end = %+v, error = %s", end, string(end.Error))
	}
	// Context rejection must be persisted in context-limits.json for sibling subagents / future turns.
	rawLimits, err := os.ReadFile(filepath.Join(dataDir, "context-limits.json"))
	if err != nil {
		t.Fatalf("context-limits.json not written: %v", err)
	}
	if !strings.Contains(string(rawLimits), `"zai:glm-5"`) || !strings.Contains(string(rawLimits), `131755`) {
		t.Fatalf("context-limits.json = %s, want zai:glm-5 rejectedAt 131755", string(rawLimits))
	}
}

// A reply that breaks off while the model is still thinking (the stream just
// closes, no finish reason) is asked for again; it used to end the run with
// "finished without writing a final answer … Finish reason: other" (Discord:
// xiaoyumuxi).
func TestSubagentAsksACutReplyAgain(t *testing.T) {
	call := sse(chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{\"text\":\"hi\"}"}}]}`, ""),
		chunk(`{}`, "tool_calls"), usageChunk)
	cut := func(w http.ResponseWriter, f http.Flusher) { // and the connection closes
		_, _ = w.Write([]byte(chunk(`{"role":"assistant","reasoning_content":"let me look at"}`, "")))
		f.Flush()
	}
	answer := sse(chunk(`{"role":"assistant","content":"all done"}`, ""), chunk(`{}`, "stop"), usageChunk)
	run := func(t *testing.T, maxSteps int, script ...func(http.ResponseWriter, http.Flusher)) (*llm, subEvent) {
		l := &llm{script: script}
		events := runSub(t, l, map[string]any{
			"runId": "cut-" + t.Name(), "threadId": "t1", "providerId": "p1", "modelId": "m", "prompt": "do it",
			"tools": []any{echoTool()}, "maxSteps": maxSteps, "progress": true, "deltaThreadId": "t1", "deltaMessageId": "m1",
		}, func(op string, raw json.RawMessage) any {
			switch op {
			case "validate":
				var v nodebridge.TurnValidateRequest
				_ = json.Unmarshal(raw, &v)
				return map[string]any{"success": true, "value": v.Input}
			case "tool":
				return map[string]any{"output": "echoed hi"}
			}
			return map[string]any{}
		})
		end := events[len(events)-1]
		if end.Type != "end" || len(end.Error) > 0 {
			t.Fatalf("end = %+v, error = %s", end, end.Error)
		}
		return l, end
	}
	t.Run("the run goes on", func(t *testing.T) {
		l, end := run(t, 20, call, cut, answer)
		if end.Text != "all done" || end.Steps.FinishReason != "stop" || len(end.Steps.ToolNames) != 1 {
			t.Fatalf("end = %+v", end)
		}
		if len(l.bodies) != 3 {
			t.Fatalf("%d requests, want 3", len(l.bodies))
		}
		// The same question, tool result and all, and nothing added to it.
		if a, b := l.bodies[1], l.bodies[2]; a != b || !strings.Contains(b, "echoed hi") {
			t.Fatalf("asked again with\n%s\nnot\n%s", b, a)
		}
		if n := strings.Count(string(end.FinalMessage), `"tool-echo"`); n != 1 {
			t.Fatalf("the call is shown %d times: %s", n, end.FinalMessage)
		}
	})
	t.Run("not for ever", func(t *testing.T) {
		l, end := run(t, 20, call, cut, cut, cut, cut, answer)
		if end.Text != "" || end.Steps.FinishReason != "other" || len(l.bodies) != 2+maxBrokenOffReasks {
			t.Fatalf("%d requests, end = %+v", len(l.bodies), end)
		}
	})
	t.Run("a whole reply without a finish reason stands", func(t *testing.T) {
		l, end := run(t, 20, sse(chunk(`{"role":"assistant","content":"all done"}`, "")), answer)
		if end.Text != "all done" || len(l.bodies) != 1 {
			t.Fatalf("%d requests, end = %+v", len(l.bodies), end)
		}
	})
}
