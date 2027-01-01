package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

func collect(t *testing.T, res *provider.StreamResult) []provider.StreamPart {
	t.Helper()
	done := make(chan []provider.StreamPart, 1)
	go func() {
		var parts []provider.StreamPart
		for p := range res.Stream {
			parts = append(parts, p)
		}
		done <- parts
	}()
	select {
	case parts := <-done:
		return parts
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not end")
		return nil
	}
}

// brief is a compact rendering of a part for sequence assertions.
func brief(p provider.StreamPart) string {
	switch p.Type {
	case provider.StreamTextStart, provider.StreamTextEnd, provider.StreamReasoningStart, provider.StreamReasoningEnd:
		return p.Type + "[" + p.ID + "]"
	case provider.StreamTextDelta, provider.StreamReasoningDelta:
		return p.Type + "[" + p.ID + "]" + p.Delta
	case provider.StreamToolInputStart:
		return p.Type + "[" + p.ID + "]" + p.ToolName
	case provider.StreamToolCall:
		return p.Type + "[" + p.ToolCallID + "]" + p.ToolName + " " + p.Input
	case provider.StreamToolResult:
		s := p.Type + "[" + p.ToolCallID + "]"
		if p.IsError != nil && *p.IsError {
			return s + "error:" + p.Result.(error).Error()
		}
		return s + jsjson.MarshalString(p.Result)
	case provider.StreamRaw:
		return "raw " + p.RawValue.(string)
	case provider.StreamFinish:
		return "finish " + p.FinishReason.Unified
	case provider.StreamError:
		return "error " + jsjson.MarshalString(p.Error.(error).Error())
	}
	return p.Type
}

func briefs(parts []provider.StreamPart) []string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = brief(p)
	}
	return out
}

func assertSeq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parts:\n got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func userPrompt(s string) provider.Prompt {
	return provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: s}}}}
}

const dyn = AgentDynamicToolName

func TestStreamTextReasoningTools(t *testing.T) {
	a := newFakeAgent()
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		sid := p.GetString("sessionId")
		u := func(kv ...any) { a.update(sid, jsjson.Obj(kv...)) }
		u("sessionUpdate", "agent_thought_chunk", "content", text("think"))
		u("sessionUpdate", "agent_thought_chunk", "content", jsjson.Obj("type", "image", "data", "x"))
		u("sessionUpdate", "agent_message_chunk", "content", text("Hel"))
		u("sessionUpdate", "agent_message_chunk", "content", text("lo"))
		u("sessionUpdate", "tool_call", "toolCallId", "t1", "title", "Read", "rawInput", jsjson.Obj("path", "a"))
		u("sessionUpdate", "tool_call_update", "toolCallId", "t1", "status", "completed", "rawOutput", jsjson.Obj("ok", true))
		u("sessionUpdate", "tool_call", "toolCallId", "t2", "title", "Bash")
		u("sessionUpdate", "plan", "entries", []any{jsjson.Obj("content", "step", "status", "pending")})
		u("sessionUpdate", "tool_call", "toolCallId", "t3", "title", "t3")
		u("sessionUpdate", "tool_call_update", "toolCallId", "t3", "title", "Edit", "status", "in_progress", "rawInput", jsjson.Obj("file", "b"),
			"content", []any{jsjson.Obj("type", "diff", "path", "b", "newText", "x"), jsjson.Obj("type", "content", "content", text("ignored"))})
		u("sessionUpdate", "tool_call_update", "toolCallId", "t3", "status", "failed",
			"content", []any{jsjson.Obj("type", "content", "content", text("boom")), jsjson.Obj("type", "content", "content", text("again"))})
		u("sessionUpdate", "tool_call_update", "toolCallId", "t4", "status", "completed", "rawOutput", "done")
		u("sessionUpdate", "tool_call_update", "toolCallId", "t1", "status", "pending")
		u("sessionUpdate", "agent_message_chunk", "content", text("bye"))
		u("sessionUpdate", "available_commands_update", "availableCommands", []any{})
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t)})
	var observed []string
	m.SetSessionUpdateObserver(func(n *jsjson.Object) *jsjson.Object {
		u, _ := mustGet(n, "update").(*jsjson.Object)
		observed = append(observed, u.GetString("sessionUpdate"))
		return n
	})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("hi")})
	if err != nil {
		t.Fatal(err)
	}
	got := briefs(collect(t, res))
	assertSeq(t, got, []string{
		"stream-start",
		"reasoning-start[reasoning - 0 ]",
		"reasoning-delta[reasoning - 0 ]think",
		"reasoning-delta[reasoning - 0 ]",
		"reasoning-end[reasoning - 0 ]",
		"text-start[text - 0 ]",
		"text-delta[text - 0 ]Hel",
		"text-delta[text - 0 ]lo",
		"text-end[text - 0 ]",
		"tool-input-start[t1]Read",
		`tool-call[t1]` + dyn + ` {"toolCallId":"t1","toolName":"Read","args":{"path":"a"}}`,
		`tool-result[t1]{"ok":true}`,
		"tool-input-start[t2]Bash",
		`tool-call[t2]` + dyn + ` {"toolCallId":"t2","toolName":"Bash","args":{}}`,
		`raw {"type":"plan","entries":[{"content":"step","status":"pending"}]}`,
		"tool-input-start[t3]t3",
		`tool-call[t3]` + dyn + ` {"toolCallId":"t3","toolName":"Edit","args":{"file":"b"}}`,
		`raw {"type":"diff","path":"b","newText":"x","toolCallId":"t3"}`,
		"tool-result[t3]error:boom\nagain",
		`tool-call[t4]` + dyn + ` {"toolCallId":"t4","toolName":"t4","args":{}}`,
		`tool-result[t4]"done"`,
		"text-start[text - 1 ]",
		"text-delta[text - 1 ]bye",
		"finish stop",
	})
	if len(observed) != 15 {
		t.Fatalf("observer saw %d updates: %v", len(observed), observed)
	}
	// Cleanup without persistSession forgets the session.
	if m.SessionID() != "" || m.Connection() != nil {
		t.Fatal("cleanup kept the session")
	}
	init := a.params(MethodInitialize)
	if jsjson.MarshalString(init) != `{"protocolVersion":1,"clientCapabilities":{"fs":{"readTextFile":false,"writeTextFile":false},"terminal":false}}` {
		t.Fatalf("initialize params %s", jsjson.MarshalString(init))
	}
	wd, _ := os.Getwd()
	if got := jsjson.MarshalString(a.params(MethodSessionNew)); got != jsjson.MarshalString(jsjson.Obj("cwd", wd, "mcpServers", []any{})) {
		t.Fatalf("session/new params %s", got)
	}
	if got := jsjson.MarshalString(a.params(MethodSessionPrompt)); got != `{"sessionId":"sess-1","prompt":[{"type":"text","text":"hi"}]}` {
		t.Fatalf("prompt params %s", got)
	}
}

func TestPersistSessionSendsOnlyLastUserMessage(t *testing.T) {
	a := newFakeAgent()
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true,
		Session: jsjson.Obj("cwd", "/work", "mcpServers", []any{jsjson.Obj("name", "x")}, "_meta", jsjson.Obj("k", 1))})
	prompt := provider.Prompt{
		{Role: provider.RoleSystem, System: "sys"},
		{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "one"}}},
		{Role: provider.RoleAssistant, Content: []provider.Part{{Type: provider.PartText, Text: "ok"}}},
		{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "two"}}},
	}
	for i := 0; i < 2; i++ {
		res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		collect(t, res)
		p, _ := mustGet(a.params(MethodSessionPrompt), "prompt").([]any)
		want := `[{"type":"text","text":"System: sys "},{"type":"text","text":"one"},{"type":"text","text":"Assistant: ok"},{"type":"text","text":"two"}]`
		if i == 1 {
			want = `[{"type":"text","text":"two"}]`
		}
		if jsjson.MarshalString(p) != want {
			t.Fatalf("turn %d prompt %s", i, jsjson.MarshalString(p))
		}
	}
	if got := jsjson.MarshalString(a.params(MethodSessionNew)); got != `{"cwd":"/work","mcpServers":[{"name":"x"}],"_meta":{"k":1}}` {
		t.Fatalf("session/new params %s", got)
	}
	n := 0
	for _, meth := range a.methods() {
		if meth == MethodSessionNew || meth == MethodInitialize {
			n++
		}
	}
	if n != 2 || m.SessionID() != "sess-1" {
		t.Fatalf("persisted session re-initialized: %v", a.methods())
	}
	m.ForceCleanup()
	if m.SessionID() != "" {
		t.Fatal("ForceCleanup kept the session")
	}
}

func TestPermissionRequest(t *testing.T) {
	a := newFakeAgent()
	answers := make(chan string, 2)
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		req := jsjson.Obj("sessionId", p.GetString("sessionId"), "toolCall", jsjson.Obj("toolCallId", "t1"),
			"options", []any{jsjson.Obj("optionId", "allow_once", "name", "Allow", "kind", "allow_once"), jsjson.Obj("optionId", "reject", "name", "No", "kind", "reject_once")})
		r, err := a.conn.SendRequest(ctx, MethodSessionRequestPermission, req)
		if err != nil {
			return nil, err
		}
		answers <- jsjson.MarshalString(r)
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true})
	run := func() {
		res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("go")})
		if err != nil {
			t.Fatal(err)
		}
		collect(t, res)
	}
	run()
	if got := <-answers; got != `{"outcome":{"outcome":"selected","optionId":"allow_once"}}` {
		t.Fatalf("default answer %s", got)
	}
	m.SetPermissionRequestHandler(func(ctx context.Context, params *jsjson.Object) (any, error) {
		return jsjson.Obj("outcome", jsjson.Obj("outcome", "cancelled")), nil
	})
	run()
	if got := <-answers; got != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("hook answer %s", got)
	}
	m.ForceCleanup()
}

func TestCancelPrompt(t *testing.T) {
	a := newFakeAgent()
	started := make(chan struct{})
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		close(started)
		<-a.cancels
		return jsjson.Obj("stopReason", "cancelled"), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true})
	var events []string
	m.SetPromptHooks(PromptHooks{
		OnPromptStart: func(sid string) { events = append(events, "start "+sid) },
		OnPromptSettled: func(sid string, resp *jsjson.Object, err error) {
			events = append(events, "settled "+resp.GetString("stopReason"))
		},
	})
	if ok, _ := m.CancelPrompt(); ok {
		t.Fatal("cancel with no prompt in flight")
	}
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("long")})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	sid, done, ok := m.InflightPrompt()
	if !ok || sid != "sess-1" {
		t.Fatalf("inflight %q %v", sid, ok)
	}
	if ok, err := m.CancelPrompt(); !ok || err != nil {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	got := briefs(collect(t, res))
	<-done
	assertSeq(t, got, []string{"stream-start", "finish other"})
	if strings.Join(events, ",") != "start sess-1,settled cancelled" {
		t.Fatalf("hooks %v", events)
	}
	if got := jsjson.MarshalString(a.params(MethodSessionCancel)); got != `{"sessionId":"sess-1"}` {
		t.Fatalf("cancel params %s", got)
	}
	m.ForceCleanup()
}

func TestBreakingTheStreamCleansUp(t *testing.T) {
	a := newFakeAgent()
	release := make(chan struct{})
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		a.update(p.GetString("sessionId"), jsjson.Obj("sessionUpdate", "agent_message_chunk", "content", text("x")))
		<-release
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	defer close(release)
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t)})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err != nil {
		t.Fatal(err)
	}
	for p := range res.Stream {
		if p.Type == provider.StreamTextDelta {
			break
		}
	}
	if m.Connection() != nil {
		t.Fatal("break did not clean up")
	}
}

func TestPromptErrorEmitsError(t *testing.T) {
	a := newFakeAgent()
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		return nil, errors.New(`{"reason":"overloaded"}`)
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t)})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err != nil {
		t.Fatal(err)
	}
	parts := collect(t, res)
	assertSeq(t, briefs(parts), []string{"stream-start", `error "Internal error"`})
	var re *RequestError
	if !errors.As(parts[1].Error.(error), &re) || re.Code != -32603 || jsjson.MarshalString(re.Data) != `{"reason":"overloaded"}` {
		t.Fatalf("error %#v", parts[1].Error)
	}
}

func modesModels() *jsjson.Object {
	return jsjson.Obj("sessionId", "sess-1",
		"modes", jsjson.Obj("currentModeId", "default", "availableModes", []any{jsjson.Obj("id", "default", "name", "Default"), jsjson.Obj("id", "plan", "name", "Plan")}),
		"models", jsjson.Obj("currentModelId", "sonnet", "availableModels", []any{jsjson.Obj("modelId", "sonnet", "name", "S"), jsjson.Obj("modelId", "opus", "name", "O")}))
}

func TestSetModeAndModel(t *testing.T) {
	a := newFakeAgent()
	a.newSession = func(*jsjson.Object) any { return modesModels() }
	p := NewProvider(Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true})
	if err := p.SetMode(context.Background(), "plan"); err == nil || err.Error() != "No model initialized. Call languageModel() first." {
		t.Fatalf("no-model error %v", err)
	}
	m := p.LanguageModel("opus", "plan")
	if err := m.SetMode(context.Background(), "plan"); err == nil || err.Error() != "Not connected. Call preconnect() first." {
		t.Fatalf("not-connected error %v", err)
	}
	resp, err := p.InitSession(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetString("sessionId") != "sess-1" || p.SessionID() != "sess-1" {
		t.Fatal("init session")
	}
	// The model and mode asked for differ from the session's: both are set.
	if got := strings.Join(a.methods(), ","); got != "initialize,session/new,session/set_model,session/set_mode" {
		t.Fatalf("methods %s", got)
	}
	if jsjson.MarshalString(a.params(MethodSessionSetModel)) != `{"sessionId":"sess-1","modelId":"opus"}` ||
		jsjson.MarshalString(a.params(MethodSessionSetMode)) != `{"sessionId":"sess-1","modeId":"plan"}` {
		t.Fatal("set params")
	}
	if m.CurrentModelID() != "opus" || m.CurrentModeID() != "plan" {
		t.Fatalf("current %s %s", m.CurrentModelID(), m.CurrentModeID())
	}
	err = p.SetMode(context.Background(), "yolo")
	if err == nil || err.Error() != `Mode "yolo" is not available (Current: "default"). Available modes: default, plan` {
		t.Fatalf("mode error %v", err)
	}
	err = p.SetModel(context.Background(), "haiku")
	if err == nil || err.Error() != `Model "haiku" is not available (Current: "opus"). Available models: sonnet, opus` {
		t.Fatalf("model error %v", err)
	}
	if err := p.SetModel(context.Background(), "sonnet"); err != nil || m.CurrentModelID() != "sonnet" {
		t.Fatalf("set model %v", err)
	}
	p.Cleanup()
	if p.SessionID() != "" {
		t.Fatal("provider cleanup")
	}
}

func TestLoadSessionAndAuth(t *testing.T) {
	a := newFakeAgent()
	a.initResult = jsjson.Obj("protocolVersion", 1, "authMethods", []any{jsjson.Obj("id", "login", "name", "Login")})
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true, AuthMethodID: "login", ExistingSessionID: "old",
		Initialize: jsjson.Obj("clientCapabilities", jsjson.Obj("elicitation", jsjson.Obj("form", jsjson.NewObject())))})
	if _, err := m.InitSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(a.methods(), ","); got != "initialize,authenticate,session/load" {
		t.Fatalf("methods %s", got)
	}
	if jsjson.MarshalString(a.params(MethodInitialize)) != `{"clientCapabilities":{"elicitation":{"form":{}}},"protocolVersion":1}` {
		t.Fatalf("init %s", jsjson.MarshalString(a.params(MethodInitialize)))
	}
	if a.params(MethodSessionLoad).GetString("sessionId") != "old" || m.SessionID() != "old" || m.IsFreshSession() {
		t.Fatal("load session")
	}
	if jsjson.MarshalString(m.SessionResponse()) != `{"sessionId":"old"}` {
		t.Fatal("load response")
	}
	m.ForceCleanup()
}

func TestElicitationAndExtHooks(t *testing.T) {
	a := newFakeAgent()
	got := make(chan string, 4)
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		r, err := a.conn.SendRequest(ctx, MethodElicitationCreate, jsjson.Obj("mode", "form"))
		if err != nil {
			return nil, err
		}
		got <- jsjson.MarshalString(r)
		_, err = a.conn.SendRequest(ctx, "_vendor/x", jsjson.NewObject())
		got <- err.Error()
		_ = a.conn.SendNotification(MethodElicitationComplete, jsjson.NewObject())
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true})
	m.SetElicitationHandler(func(ctx context.Context, method string, params any) (any, error) {
		return jsjson.Obj("action", "accept", "content", jsjson.Obj("q", "a")), nil
	})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, res)
	if s := <-got; s != `{"action":"accept","content":{"q":"a"}}` {
		t.Fatalf("elicitation answer %s", s)
	}
	if s := <-got; s != `"Method not found": _vendor/x` {
		t.Fatalf("ext error %s", s)
	}
	m.ForceCleanup()
}

func TestClientToolEndsStream(t *testing.T) {
	a := newFakeAgent()
	release := make(chan struct{})
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		sid := p.GetString("sessionId")
		a.update(sid, jsjson.Obj("sessionUpdate", "tool_call", "toolCallId", "c1", "title", "ask", "rawInput", jsjson.Obj("q", 1)))
		a.update(sid, jsjson.Obj("sessionUpdate", "tool_call_update", "toolCallId", "c1", "status", "completed",
			"rawOutput", []any{text(`{"isClientTool":true,"toolName":"ask","args":{"q":1}}`)}))
		a.update(sid, jsjson.Obj("sessionUpdate", "agent_message_chunk", "content", text("late")))
		<-release
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	defer close(release)
	tools := AcpTools(ai.NewToolSet("ask", &ai.Tool{Description: "Ask the user", InputSchema: ai.JSONSchema(jsjson.Obj("type", "object"))}))
	if tools.Get(AgentDynamicToolName) == nil || !HasRegisteredExecute("ask") || GetExecuteByName("ask") != nil {
		t.Fatal("acpTools registry")
	}
	desc := "Ask the user"
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t), PersistSession: true,
		ToolProxyServer: func(name string, port int, _ string) *jsjson.Object {
			return jsjson.Obj("name", name, "command", "proxy", "args", []any{}, "env", []any{jsjson.Obj("name", "PORT", "value", port)})
		}})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x"),
		Tools: []provider.Tool{{Type: "function", Name: "ask", Description: &desc, InputSchema: jsjson.Obj("type", "object")}, {Type: "function", Name: "unregistered", InputSchema: jsjson.NewObject()}}})
	if err != nil {
		t.Fatal(err)
	}
	assertSeq(t, briefs(collect(t, res)), []string{
		"stream-start",
		"tool-input-start[c1]ask",
		`tool-call[c1]` + dyn + ` {"toolCallId":"c1","toolName":"ask","args":{"q":1}}`,
		"finish tool-calls",
	})
	servers, _ := mustGet(a.params(MethodSessionNew), "mcpServers").([]any)
	if len(servers) != 1 {
		t.Fatalf("mcpServers %s", jsjson.MarshalString(servers))
	}
	srv := servers[0].(*jsjson.Object)
	if srv.GetString("name") != "acp-ai-sdk-tools" || srv.GetString("command") != "proxy" {
		t.Fatalf("proxy server %s", jsjson.MarshalString(srv))
	}
	m.ForceCleanup()
}

func TestDoGenerate(t *testing.T) {
	a := newFakeAgent()
	a.onPrompt = func(ctx context.Context, a *fakeAgent, p *jsjson.Object) (any, error) {
		sid := p.GetString("sessionId")
		a.update(sid, jsjson.Obj("sessionUpdate", "agent_message_chunk", "content", text("answer")))
		a.update(sid, jsjson.Obj("sessionUpdate", "tool_call", "toolCallId", "t1", "title", "Read", "rawInput", jsjson.Obj("p", 1)))
		a.update(sid, jsjson.Obj("sessionUpdate", "tool_call_update", "toolCallId", "t1", "status", "completed", "rawOutput", "contents"))
		return jsjson.Obj("stopReason", "max_tokens"), nil
	}
	m := NewModel("", "", Settings{Command: "fake", Spawn: a.spawn(t)})
	res, err := m.DoGenerate(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 2 || res.Content[0].Text != "answer" || res.FinishReason.Unified != provider.FinishOther || res.FinishReason.Raw != "max_tokens" {
		t.Fatalf("result %+v", res)
	}
	tc := res.Content[1]
	if tc.Type != "tool-call" || tc.ToolCallID != "t1" || tc.ToolName != "Read" || tc.Input != `{"p":1}` || tc.Result != "contents" {
		t.Fatalf("tool call %+v", tc)
	}
	if m.Connection() != nil {
		t.Fatal("doGenerate did not clean up")
	}
}

func TestSpawnedAgentProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := NewModel("", "", Settings{
		Command: exe,
		Args:    []string{"-test.run=^$"},
		Env:     map[string]string{"ACP_FAKE_AGENT": "1", "ACP_FAKE_VALUE": "v1"},
		Session: jsjson.Obj("cwd", dir),
	})
	res, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for _, p := range collect(t, res) {
		if p.Type == provider.StreamTextDelta {
			text += p.Delta
		}
	}
	real, _ := filepath.EvalSymlinks(dir)
	if text != "env=v1 cwd="+dir && text != "env=v1 cwd="+real {
		t.Fatalf("agent said %q", text)
	}
}

func TestSpawnMissingCommand(t *testing.T) {
	m := NewModel("", "", Settings{Command: "acp-no-such-agent-binary"})
	_, err := m.DoStream(context.Background(), provider.CallOptions{Prompt: userPrompt("x")})
	if err == nil {
		t.Fatal("spawned a missing command")
	}
}

func TestMergeEnv(t *testing.T) {
	got := MergeEnv([]string{"A=1", "PATH=/bin", "B=2"}, map[string]string{"B": "3", "Z": "9", "C": "8"})
	want := "A=1,PATH=/bin,B=3,C=8,Z=9"
	if runtime.GOOS == "windows" {
		got = MergeEnv([]string{"A=1", "Path=/bin"}, map[string]string{"PATH": "/x"})
		want = "A=1,Path=/x"
	}
	if strings.Join(got, ",") != want {
		t.Fatalf("env %v", got)
	}
}

func TestOfferedAuthMethod(t *testing.T) {
	methods := func(ids ...string) []any {
		out := make([]any, 0, len(ids))
		for _, id := range ids {
			out = append(out, jsjson.Obj("id", id))
		}
		return out
	}
	newCodex := methods("api-key", "chat-gpt")
	oldCodex := methods("chatgpt", "codex-api-key", "openai-api-key")
	cases := []struct {
		methods []any
		want    string
		out     string
	}{
		{oldCodex, "openai-api-key", "openai-api-key"},
		{newCodex, "openai-api-key", "api-key"},
		{newCodex, "codex-api-key", "api-key"},
		{newCodex, "chatgpt", "chat-gpt"},
		{newCodex, "api-key", "api-key"},
		{newCodex, "", ""},
		{methods("oauth"), "openai-api-key", ""},
	}
	for _, c := range cases {
		if got := offeredAuthMethod(c.methods, c.want); got != c.out {
			t.Errorf("offeredAuthMethod(%v, %q) = %q, want %q", c.methods, c.want, got, c.out)
		}
	}
}
