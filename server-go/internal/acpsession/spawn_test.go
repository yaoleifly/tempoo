package acpsession

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// pipeAgent is a minimal in-process ACP agent.
type pipeAgent struct {
	mu       sync.Mutex
	conn     *acp.Connection
	ready    chan struct{}
	params   map[string]*jsjson.Object
	cancels  chan string
	onPrompt func(a *pipeAgent, sid string) any
}

func (a *pipeAgent) got(method string) *jsjson.Object {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.params[method]
}

func (a *pipeAgent) update(sid string, kv ...any) {
	_ = a.conn.SendNotification(acp.MethodSessionUpdate, jsjson.Obj("sessionId", sid, "update", jsjson.Obj(kv...)))
}

func (a *pipeAgent) spawn(command string, args []string, cwd string, env []string, stderr io.Writer) (*acp.AgentProcess, error) {
	toR, toW := io.Pipe()
	fromR, fromW := io.Pipe()
	a.conn = acp.NewConnection(toR, fromW, func(ctx context.Context, method string, params any) (any, error) {
		<-a.ready
		p, _ := params.(*jsjson.Object)
		a.mu.Lock()
		a.params[method] = p
		a.mu.Unlock()
		switch method {
		case acp.MethodInitialize:
			return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
		case acp.MethodSessionNew:
			return jsjson.Obj("sessionId", "sess-9"), nil
		case acp.MethodSessionPrompt:
			return a.onPrompt(a, p.GetString("sessionId")), nil
		}
		return jsjson.NewObject(), nil
	}, func(ctx context.Context, method string, params any) error {
		if method == acp.MethodSessionCancel {
			a.cancels <- params.(*jsjson.Object).GetString("sessionId")
		}
		return nil
	})
	close(a.ready)
	var once sync.Once
	return &acp.AgentProcess{Stdout: fromR, Stdin: toW, PID: 0, Kill: func() error {
		once.Do(func() { toR.Close(); fromW.Close() })
		return nil
	}}, nil
}

func drain(t *testing.T, res *provider.StreamResult) []string {
	t.Helper()
	var types []string
	for p := range res.Stream {
		types = append(types, string(p.Type))
	}
	return types
}

func TestModelSpawnWiredSession(t *testing.T) {
	rig := newRig(t)
	a := &pipeAgent{ready: make(chan struct{}), params: map[string]*jsjson.Object{}, cancels: make(chan string, 4)}
	a.onPrompt = func(a *pipeAgent, sid string) any {
		a.update(sid, "sessionUpdate", "tool_call", "toolCallId", "c1", "title", "Read", "_meta", jsjson.Obj("claudeCode", jsjson.Obj("parentToolUseId", "task-1")))
		a.update(sid, "sessionUpdate", "tool_call_update", "toolCallId", "c1", "status", "completed", "rawOutput", "ok")
		a.update(sid, "sessionUpdate", "agent_message_chunk", "content", jsjson.Obj("type", "text", "text", "done"))
		return jsjson.Obj("stopReason", "end_turn")
	}
	rig.m.d.Spawn = ModelSpawn(ModelSpawnOptions{Spawn: a.spawn})
	cfg := SessionConfig{Command: "fake-agent", Cwd: "/work", AuthMethodID: "",
		MCPServers: ConvertMCPServers([]MCPServer{
			{Name: "fs", Enabled: true, Config: map[string]any{"command": "mcp-fs", "args": []any{"-v"}}},
			{Name: "off", Enabled: false, Config: map[string]any{"command": "x"}},
			{Name: "web", Enabled: true, Config: map[string]any{"url": "http://127.0.0.1:1/sse"}},
		})}
	s, err := rig.m.GetOrCreate("th", "prov", cfg)
	if err != nil {
		t.Fatal(err)
	}
	var results []ToolExecutionResult
	var mu sync.Mutex
	model := rig.m.Wire(s, UpdateHooks{OnToolResult: func(x ToolExecutionResult) { mu.Lock(); results = append(results, x); mu.Unlock() }})
	if model == nil {
		t.Fatal("Wire: not a ModelAgent")
	}
	res, err := model.DoStream(context.Background(), provider.CallOptions{Prompt: provider.Prompt{{Role: "user", Content: []provider.Part{{Type: provider.PartText, Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if types := strings.Join(drain(t, res), ","); !strings.Contains(types, "text-delta") {
		t.Fatalf("stream %s", types)
	}
	if got := jsjson.MarshalString(a.got(acp.MethodInitialize)); !strings.Contains(got, `"elicitation":{"form":{}}`) {
		t.Fatalf("initialize %s", got)
	}
	got := jsjson.MarshalString(a.got(acp.MethodSessionNew))
	for _, want := range []string{`"cwd":"/work"`, `{"name":"fs","command":"mcp-fs","args":["-v"],"env":[]}`, `{"type":"sse","name":"web","url":"http://127.0.0.1:1/sse","headers":[]}`} {
		if !strings.Contains(got, want) {
			t.Fatalf("session/new %s lacks %s", got, want)
		}
	}
	if strings.Contains(got, `"off"`) {
		t.Fatalf("disabled server sent: %s", got)
	}
	if rig.m.ToolParent("c1") != "task-1" || rig.m.TaskSession("task-1") != "sess-9" {
		t.Fatal("parentage not tracked through the wired model")
	}
	mu.Lock()
	if len(results) != 1 || results[0].ParentToolCallID != "task-1" || results[0].Output != "ok" {
		t.Fatalf("results %+v", results)
	}
	mu.Unlock()
	rig.mu.Lock()
	writes := len(rig.writes[s.TurnFile])
	rig.mu.Unlock()
	if writes < 3 { // create, prompt start, prompt settled
		t.Fatalf("turn file writes %d", writes)
	}

	// Stop: aborting the call sends session/cancel for the prompt in flight.
	started := make(chan struct{})
	a.onPrompt = func(a *pipeAgent, sid string) any {
		close(started)
		<-a.cancels
		return jsjson.Obj("stopReason", "cancelled")
	}
	ctx, cancel := context.WithCancel(context.Background())
	res, err = model.DoStream(ctx, provider.CallOptions{Prompt: provider.Prompt{{Role: "user", Content: []provider.Part{{Type: provider.PartText, Text: "long"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	done := make(chan struct{})
	go func() { drain(t, res); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not end the prompt")
	}
	rig.m.CleanupAll()
}

// session/new's stdio servers are ACP's McpServerStdio: no type, env a list
// of {name, value} (GitHub #308).
func TestConvertMCPServersEnvList(t *testing.T) {
	got := jsjson.MarshalString(ConvertMCPServers([]MCPServer{
		{Name: "fs", Enabled: true, Config: map[string]any{"command": "/bin/mcp", "env": map[string]any{"B": "2", "A": "1"}}},
	}))
	want := `[{"name":"fs","command":"/bin/mcp","args":[],"env":[{"name":"A","value":"1"},{"name":"B","value":"2"}]}]`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

// Every agent is offered Alma's system prompt as its own append; the model
// hands it over only to one whose initialize says how it takes one (agy:
// X: @Xezn_w; codex-acp, Claude: X: @yuhaijun), the rest keep the inline
// "System:" text.
func TestProviderSettingsSystemPromptAppend(t *testing.T) {
	for _, command := range []string{"agy", "/Users/me/.local/bin/agy", `C:\Users\me\bin\agy.cmd`, "agy-acp", "claude-code-acp", "codex-acp", "gemini"} {
		req := SpawnRequest{Command: command, Config: SessionConfig{Command: command}}
		if !ProviderSettings(req, ModelSpawnOptions{}).SystemPromptAppend {
			t.Errorf("%s: no SystemPromptAppend", command)
		}
	}
}
