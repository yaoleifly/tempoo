package acphost

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

// fakeHooks records Node's ACP hooks.
type fakeHooks struct {
	mu    sync.Mutex
	calls []hookCall
}

type hookCall struct {
	op   string
	body string
}

func (f *fakeHooks) ACPHook(_ context.Context, op string, body any, out any) error {
	b, _ := json.Marshal(body)
	f.mu.Lock()
	f.calls = append(f.calls, hookCall{op, string(b)})
	f.mu.Unlock()
	return nil
}

func (f *fakeHooks) ops() []hookCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]hookCall{}, f.calls...)
}

// fakeAgent is an in-process ACP agent; commands, when set, follow session/new
// as an available_commands_update.
type fakeAgent struct {
	mu       sync.Mutex
	spawns   int
	news     int
	commands []any
	conn     *acp.Connection
	// efforts, when set, makes session/new advertise Claude Code's model and
	// "effort" config options; sets records session/set_config_option.
	efforts []string
	model   string
	effort  string
	sets    []string
	// fastModel, when set, makes session/new advertise codex-acp's
	// "fast-mode" option while that model is current.
	fastModel string
	fast      string
	promptFn  func(context.Context, *acp.Connection) (any, error)
}

// configOptions is the agent's configOptions (a.mu held).
func (a *fakeAgent) configOptions() []any {
	vals := []any{}
	for _, v := range a.efforts {
		vals = append(vals, jsjson.Obj("value", v, "name", v))
	}
	opts := []any{
		jsjson.Obj("id", "model", "name", "Model", "category", "model", "type", "select", "currentValue", a.model,
			"options", []any{jsjson.Obj("value", "default"), jsjson.Obj("value", "opus")}),
		jsjson.Obj("id", "effort", "name", "Effort", "category", "thought_level", "type", "select", "currentValue", a.effort, "options", vals),
	}
	if a.fastModel != "" && a.model == a.fastModel {
		opts = append(opts, jsjson.Obj("id", "fast-mode", "name", "Fast mode", "category", "speed", "type", "select", "currentValue", a.fast,
			"options", []any{jsjson.Obj("value", "off", "name", "Off"), jsjson.Obj("value", "on", "name", "On")}))
	}
	return opts
}

func (a *fakeAgent) spawn(command string, args []string, cwd string, env []string, stderr io.Writer) (*acp.AgentProcess, error) {
	toR, toW := io.Pipe()
	fromR, fromW := io.Pipe()
	ready := make(chan struct{})
	a.mu.Lock()
	a.spawns++
	a.mu.Unlock()
	var conn *acp.Connection
	conn = acp.NewConnection(toR, fromW, func(ctx context.Context, method string, params any) (any, error) {
		<-ready
		switch method {
		case acp.MethodInitialize:
			return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
		case acp.MethodSessionNew:
			a.mu.Lock()
			a.news++
			cmds := a.commands
			a.mu.Unlock()
			if cmds != nil {
				go func() {
					time.Sleep(50 * time.Millisecond)
					_ = conn.SendNotification(acp.MethodSessionUpdate, jsjson.Obj("sessionId", "sess-1",
						"update", jsjson.Obj("sessionUpdate", "available_commands_update", "availableCommands", cmds)))
				}()
			}
			if a.efforts != nil {
				a.mu.Lock()
				a.model, a.effort, a.fast = "default", "default", "off"
				opts := a.configOptions()
				a.mu.Unlock()
				return jsjson.Obj("sessionId", "sess-1", "configOptions", opts), nil
			}
			return jsjson.Obj("sessionId", "sess-1"), nil
		case acp.MethodSessionPrompt:
			if a.promptFn != nil {
				return a.promptFn(ctx, conn)
			}
		case acp.MethodSessionSetConfigOption:
			b, _ := jsjson.Marshal(params)
			var req struct{ ConfigID, Value string }
			_ = json.Unmarshal(b, &req)
			a.mu.Lock()
			defer a.mu.Unlock()
			a.sets = append(a.sets, req.ConfigID+"="+req.Value)
			if req.ConfigID == "model" {
				a.model = req.Value
			} else if req.ConfigID == "fast-mode" {
				a.fast = req.Value
			} else {
				a.effort = req.Value
			}
			return jsjson.Obj("configOptions", a.configOptions()), nil
		}
		return jsjson.NewObject(), nil
	}, func(context.Context, string, any) error { return nil })
	a.conn = conn
	close(ready)
	var once sync.Once
	return &acp.AgentProcess{Stdout: fromR, Stdin: toW, Kill: func() error {
		once.Do(func() { toR.Close(); fromW.Close() })
		return nil
	}}, nil
}

func newHost(t *testing.T, a *fakeAgent, db *sql.DB) (*Host, *fakeHooks) {
	t.Helper()
	hooks := &fakeHooks{}
	h := New(Deps{
		Hooks:   hooks,
		DB:      func() *sql.DB { return db },
		APIPort: "23001",
		Spawn:   a.spawn,
		Stderr:  io.Discard,
		Log:     func(string, ...any) {},
		Manager: acpsession.ManagerDeps{
			Dispose:             func(*acpsession.Session, bool) {},
			ClaudeExecutableEnv: func(string, []string, map[string]*string) map[string]string { return nil },
			ListProcesses:       func() []acpsession.ProcessInfo { return nil },
			KillTurnCommands:    func(acpsession.TurnCommandPlan) int { return 0 },
			WriteTurnState:      func(string, acpsession.TurnState) {},
			RemoveTurnFile:      func(string) {},
			TurnDir:             filepath.Join(t.TempDir(), "turns"),
			CancelGrace:         10 * time.Millisecond,
			DisableAutoReaper:   true,
		},
	})
	t.Cleanup(h.CleanupAll)
	return h, hooks
}

var cfg = nodebridge.TurnACPConfig{Command: "fake-agent", Cwd: "/work"}

func TestCommandsWaitsForANewSessionsUpdate(t *testing.T) {
	a := &fakeAgent{commands: []any{jsjson.Obj("name", "compact", "description", "Compact the chat")}}
	h, _ := newHost(t, a, nil)
	got := h.Commands(context.Background(), "th", "prov", cfg, "chat")
	if len(got) != 1 || got[0].Name != "compact" || got[0].Description != "Compact the chat" {
		t.Fatalf("commands %+v", got)
	}
	// An existing session answers with what it has, without a new session.
	got = h.Commands(context.Background(), "th", "prov", cfg, "chat")
	if len(got) != 1 || a.news != 1 || a.spawns != 1 {
		t.Fatalf("second call %+v news=%d spawns=%d", got, a.news, a.spawns)
	}
}

func TestCommandsTimesOutEmpty(t *testing.T) {
	old := commandsWait
	commandsWait = 150 * time.Millisecond
	t.Cleanup(func() { commandsWait = old })
	a := &fakeAgent{}
	h, _ := newHost(t, a, nil)
	start := time.Now()
	got := h.Commands(context.Background(), "th", "prov", cfg, "")
	if got == nil || len(got) != 0 {
		t.Fatalf("commands %#v", got)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("returned before the wait")
	}
	// Existing session, still no commands: no second wait.
	start = time.Now()
	if got := h.Commands(context.Background(), "th", "prov", cfg, ""); len(got) != 0 || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("existing session waited or answered %v", got)
	}
}

func TestCommandsStopsTheThreadsOtherAgents(t *testing.T) {
	a := &fakeAgent{commands: []any{}}
	h, _ := newHost(t, a, nil)
	h.Commands(context.Background(), "th", "p1", cfg, "")
	h.Commands(context.Background(), "th", "p2", cfg, "")
	if h.mgr.Has("th", "p1") || !h.mgr.Has("th", "p2") {
		t.Fatal("cleanupOtherProvidersForThread not applied")
	}
}

func TestServeNodeOps(t *testing.T) {
	a := &fakeAgent{commands: []any{jsjson.Obj("name", "init", "description", "")}}
	h, _ := newHost(t, a, nil)
	call := func(body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeNode(w, httptest.NewRequest(http.MethodPost, NodeBridgePath, strings.NewReader(body)))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v (%s)", body, err, w.Body.String())
		}
		return out
	}
	out := call(`{"op":"commands","threadId":"th","providerId":"p","config":{"command":"fake-agent","cwd":"/w"}}`)
	cmds, _ := out["value"].([]any)
	if len(cmds) != 1 || cmds[0].(map[string]any)["name"] != "init" {
		t.Fatalf("commands %v", out)
	}
	h.mu.Lock()
	h.deniedThreads["th"] = true
	h.mu.Unlock()
	if out := call(`{"op":"cleanup-thread","threadId":"th"}`); out["value"] != true || h.mgr.Has("th", "p") || h.TakeDenial("th") {
		t.Fatalf("cleanup-thread %v", out)
	}
	call(`{"op":"commands","threadId":"t2","providerId":"p","config":{"command":"fake-agent","cwd":"/w"}}`)
	if out := call(`{"op":"cleanup-all"}`); out["value"] != true || h.mgr.Has("t2", "p") {
		t.Fatalf("cleanup-all %v", out)
	}
	if out := call(`{"op":"nope"}`); out["error"] == nil {
		t.Fatalf("unknown op %v", out)
	}
}

func TestDenialStateAndTimerReset(t *testing.T) {
	h, _ := newHost(t, &fakeAgent{}, nil)
	resets := 0
	h.SetTimerReset("th", func() { resets++ })
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "c1", Status: "permission-denied", ThreadID: "th", Output: "user said no"})
	if !h.Denied("th", "c1") || !h.Denied("th", "c1_dup_2") || h.Denied("th", "c2") || h.Denied("other", "c1") {
		t.Fatal("denied ids")
	}
	if resets != 1 {
		t.Fatalf("timer resets %d", resets)
	}
	if out, isErr, ok := h.SideChannelResult("c1_dup_2"); !ok || !isErr || out != "Permission denied (user said no)" {
		t.Fatalf("the running turn is told %v %v %v", out, isErr, ok)
	}
	if !h.TakeDenial("th") || h.TakeDenial("th") || h.Denied("th", "c1") {
		t.Fatal("TakeDenial clears the thread")
	}
	h.SetTimerReset("th", nil)
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "c3", Status: "permission-denied", ThreadID: "th"})
	if resets != 1 {
		t.Fatal("unbound reset still called")
	}
}

func TestToolResultUpdatesTheStoredPart(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, message TEXT, timestamp TEXT)`); err != nil {
		t.Fatal(err)
	}
	msg := `{"id":"ui-1","role":"assistant","parts":[{"type":"text","text":"hi"},{"type":"tool-Bash","toolCallId":"c1_dup_1","state":"input-available","input":{"command":"ls"}}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('m0','th','{"id":"u","role":"user","parts":[]}','1'), ('m1','th',?,'2')`, msg); err != nil {
		t.Fatal(err)
	}
	h, hooks := newHost(t, &fakeAgent{}, db)
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "c1", ToolName: "Bash", Status: "completed", ThreadID: "th",
		Output: map[string]any{"stdout": "a\nb"}, ParentToolCallID: "task-1"})
	calls := hooks.ops()
	if len(calls) != 1 || calls[0].op != "message-content" {
		t.Fatalf("hooks %+v", calls)
	}
	var got struct {
		MessageID string `json:"messageId"`
		Message   struct {
			Parts []map[string]any `json:"parts"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(calls[0].body), &got); err != nil {
		t.Fatal(err)
	}
	p := got.Message.Parts[1]
	if got.MessageID != "m1" || p["state"] != "output-available" || p["parentToolCallId"] != "task-1" ||
		p["output"].(map[string]any)["stdout"] != "a\nb" {
		t.Fatalf("update %s", calls[0].body)
	}
	// Key order of the stored message survives (JSON.parse / stringify).
	if !bytes.HasPrefix([]byte(calls[0].body), []byte(`{"message":{"id":"ui-1","role":"assistant","parts":[{"type":"text"`)) {
		t.Fatalf("order %s", calls[0].body)
	}

	// A denial: the state, the reason, the decision.
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "c1", Status: "permission-denied", ThreadID: "th", Output: "rejected",
		ApprovalDecision: &acpsession.ApprovalDecision{Action: "deny", DecidedAt: 5}})
	calls = hooks.ops()
	if len(calls) != 2 || !strings.Contains(calls[1].body, `"state":"permission-denied"`) ||
		!strings.Contains(calls[1].body, `"errorText":"Permission denied (rejected)"`) || !strings.Contains(calls[1].body, `"approvalDecision":{"action":"deny","decidedAt":5}`) {
		t.Fatalf("denial %+v", calls)
	}
	// An unknown call or a status that sets nothing writes nothing.
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "zz", Status: "completed", ThreadID: "th"})
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "c1", Status: "in_progress", ThreadID: "th"})
	if n := len(hooks.ops()); n != 2 {
		t.Fatalf("extra writes: %d", n)
	}
}

func TestModelAppliesTheAgentsEffortAfterTheModel(t *testing.T) {
	a := &fakeAgent{efforts: []string{"default", "low", "medium", "high", "xhigh", "max"}}
	h, hooks := newHost(t, a, nil)
	ctx := context.Background()
	turn := func(effort string) {
		t.Helper()
		p := &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "claude", ModelID: "opus",
			ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "claude-code-acp", ReasoningEffort: effort}}
		if _, err := h.Model(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	sets := func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return strings.Join(a.sets, ",")
	}
	turn("high")
	if got := sets(); got != "model=opus,effort=high" {
		t.Fatalf("first turn sets %q", got)
	}
	// The same level on the reused session sends nothing new.
	turn("high")
	if got := sets(); got != "model=opus,effort=high,model=opus" {
		t.Fatalf("second turn sets %q", got)
	}
	// Off is the agent's own default; a level it lacks snaps up.
	turn("off")
	turn("ultra")
	if got := sets(); !strings.HasSuffix(got, "effort=default,model=opus,effort=max") {
		t.Fatalf("off/ultra sets %q", got)
	}
	// The levels reach Node once.
	var reports []string
	for _, c := range hooks.ops() {
		if c.op == "effort-levels" {
			reports = append(reports, c.body)
		}
	}
	if len(reports) != 1 || reports[0] != `{"fast":false,"levels":["default","low","medium","high","xhigh","max"],"modelId":"opus","providerId":"claude","ultrafast":false}` {
		t.Fatalf("reports %v", reports)
	}
}

func TestModelAppliesCodexFastAfterTheEffort(t *testing.T) {
	a := &fakeAgent{efforts: []string{"none", "low", "medium", "high", "xhigh"}, fastModel: "opus"}
	h, hooks := newHost(t, a, nil)
	ctx := context.Background()
	turn := func(fast *bool) {
		t.Helper()
		p := &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "codex", ModelID: "opus",
			ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "codex-acp", ReasoningEffort: "high", FastMode: fast}}
		if _, err := h.Model(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	sets := func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return strings.Join(a.sets, ",")
	}
	on, off := true, false
	turn(&on)
	if got := sets(); got != "model=opus,effort=high,fast-mode=on" {
		t.Fatalf("first turn sets %q", got)
	}
	// Already on: nothing new; off turns it off; no choice leaves it.
	turn(&on)
	turn(&off)
	turn(nil)
	if got := sets(); got != "model=opus,effort=high,fast-mode=on,model=opus,model=opus,fast-mode=off,model=opus" {
		t.Fatalf("later turns set %q", got)
	}
	var reports []string
	for _, c := range hooks.ops() {
		if c.op == "effort-levels" {
			reports = append(reports, c.body)
		}
	}
	if len(reports) != 1 || reports[0] != `{"fast":true,"levels":["none","low","medium","high","xhigh"],"modelId":"opus","providerId":"codex","ultrafast":false}` {
		t.Fatalf("reports %v", reports)
	}
}

func TestModelLeavesTheAgentsEffortWhenNoneIsGiven(t *testing.T) {
	a := &fakeAgent{efforts: []string{"default", "low", "high"}}
	h, _ := newHost(t, a, nil)
	p := &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "claude", ModelID: "opus",
		ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "claude-code-acp"}}
	if _, err := h.Model(context.Background(), p, nil); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if strings.Join(a.sets, ",") != "model=opus" {
		t.Fatalf("sets %v", a.sets)
	}
}

// A result that arrives after the turn settled the part as "no result
// recorded" replaces that error (Discord: spaghetti311).
func TestLateToolResultReplacesNoResultError(t *testing.T) {
	stale := func(id string) string {
		return `{"parts":[{"type":"tool-Bash","toolCallId":"` + id + `","state":"output-error","errorText":"` + acpsession.NoToolResultRecorded + `"}]}`
	}
	m, st, ok := applyToolResult(stale("c1"), acpsession.ToolExecutionResult{ToolCallID: "c1", Status: "completed", Output: "done"})
	if !ok || st != "output-available" {
		t.Fatalf("state %q ok %v", st, ok)
	}
	if strings.Contains(jsjson.MarshalString(m), "errorText") {
		t.Fatalf("stale errorText kept: %s", jsjson.MarshalString(m))
	}
	m, st, _ = applyToolResult(stale("c2_dup_1"), acpsession.ToolExecutionResult{ToolCallID: "c2", Status: "failed", IsError: true, Output: "exit 1"})
	if got := jsjson.MarshalString(m); st != "output-error" || !strings.Contains(got, `"errorText":"exit 1"`) {
		t.Fatalf("failed result: %s", got)
	}
}

func TestApplyToolResultPropagatesAsyncAndIgnoresInProgress(t *testing.T) {
	raw := `{"parts":[{"type":"tool-Task","toolCallId":"task-1","state":"input-available"}]}`
	// An in_progress update must NOT mark the Task completed or touch the stored part.
	if m, st, ok := applyToolResult(raw, acpsession.ToolExecutionResult{ToolCallID: "task-1", Status: "in_progress"}); !ok || m != nil || st != "" {
		t.Fatalf("in_progress should be ignored: m=%v st=%q ok=%v", m, st, ok)
	}
	// A completed async launch must stamp asyncAgentLaunched so clients keep it running.
	m, st, ok := applyToolResult(raw, acpsession.ToolExecutionResult{
		ToolCallID:         "task-1",
		Status:             "completed",
		Output:             "Async agent launched successfully.",
		AsyncAgentLaunched: true,
	})
	if !ok || st != "output-available" || !strings.Contains(jsjson.MarshalString(m), `"asyncAgentLaunched":true`) {
		t.Fatalf("expected asyncAgentLaunched=true, got st=%q ok=%v msg=%s", st, ok, jsjson.MarshalString(m))
	}
	// onToolResult must not poison SideChannel on in_progress updates.
	h, _ := newHost(t, &fakeAgent{}, nil)
	h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: "task-ip", Status: "in_progress", Output: nil})
	if _, _, ok := h.SideChannelResult("task-ip"); ok {
		t.Fatal("in_progress update poisoned SideChannel")
	}
}

// agy-acp must not return early before syncing effort and reporting effort
// levels (Discord: tangcuyu).
func TestModelSyncsAndReportsEffortForAgyAcp(t *testing.T) {
	a := &fakeAgent{efforts: []string{"low", "medium", "high", "xhigh"}}
	h, hooks := newHost(t, a, nil)
	p := &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "agy", ModelID: "opus",
		ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "agy-acp", ReasoningEffort: "xhigh"}}
	if _, err := h.Model(context.Background(), p, nil); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	gotSets := strings.Join(a.sets, ",")
	a.mu.Unlock()
	if gotSets != "model=opus,effort=xhigh" {
		t.Fatalf("agy-acp sets %q, want model=opus,effort=xhigh", gotSets)
	}
	var reports []string
	for _, c := range hooks.ops() {
		if c.op == "effort-levels" {
			reports = append(reports, c.body)
		}
	}
	if len(reports) != 1 || reports[0] != `{"fast":false,"levels":["low","medium","high","xhigh"],"modelId":"opus","providerId":"agy","ultrafast":false}` {
		t.Fatalf("agy-acp reports %v", reports)
	}
}

// When startSession opens a fresh session later (e.g. a turn attaches client
// tools after slash-command discovery opened a toolless session), the pinned
// model and thinking effort are re-applied automatically.
func TestModelReappliesModelAndEffortWhenSessionIdChanges(t *testing.T) {
	var mu sync.Mutex
	var sets []string
	sessionSeq := 0
	modelVal, effortVal := "gemini-4-neon", "high"
	opts := func() []any {
		return []any{
			jsjson.Obj("id", "model", "name", "Model", "category", "model", "type", "select", "currentValue", modelVal,
				"options", []any{jsjson.Obj("value", "gemini-4-neon"), jsjson.Obj("value", "gemini-4-hydrogen")}),
			jsjson.Obj("id", "thought_level", "name", "Thinking Level", "category", "thought_level", "type", "select", "currentValue", effortVal,
				"options", []any{jsjson.Obj("value", "low"), jsjson.Obj("value", "medium"), jsjson.Obj("value", "high"), jsjson.Obj("value", "xhigh")}),
		}
	}
	spawn := func(_ string, _ []string, _ string, _ []string, _ io.Writer) (*acp.AgentProcess, error) {
		toR, toW := io.Pipe()
		fromR, fromW := io.Pipe()
		acp.NewConnection(toR, fromW, func(_ context.Context, method string, params any) (any, error) {
			switch method {
			case acp.MethodInitialize:
				return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
			case acp.MethodSessionNew:
				mu.Lock()
				sessionSeq++
				sid := "sess-" + string(rune('0'+sessionSeq))
				modelVal, effortVal = "gemini-4-neon", "high"
				o := opts()
				mu.Unlock()
				return jsjson.Obj("sessionId", sid, "configOptions", o), nil
			case acp.MethodSessionSetConfigOption:
				b, _ := jsjson.Marshal(params)
				var req struct{ SessionID, ConfigID, Value string }
				_ = json.Unmarshal(b, &req)
				mu.Lock()
				sets = append(sets, req.SessionID+":"+req.ConfigID+"="+req.Value)
				if req.ConfigID == "model" {
					modelVal = req.Value
				} else if req.ConfigID == "thought_level" {
					effortVal = req.Value
				}
				o := opts()
				mu.Unlock()
				return jsjson.Obj("configOptions", o), nil
			}
			return jsjson.NewObject(), nil
		}, func(context.Context, string, any) error { return nil })
		var once sync.Once
		return &acp.AgentProcess{Stdout: fromR, Stdin: toW, Kill: func() error {
			once.Do(func() { toR.Close(); fromW.Close() })
			return nil
		}}, nil
	}
	hooks := &fakeHooks{}
	h := New(Deps{
		Hooks:   hooks,
		DB:      func() *sql.DB { return nil },
		APIPort: "23001",
		Spawn:   spawn,
		Stderr:  io.Discard,
		Log:     func(string, ...any) {},
		Manager: acpsession.ManagerDeps{
			Dispose:             func(*acpsession.Session, bool) {},
			ClaudeExecutableEnv: func(string, []string, map[string]*string) map[string]string { return nil },
			ListProcesses:       func() []acpsession.ProcessInfo { return nil },
			KillTurnCommands:    func(acpsession.TurnCommandPlan) int { return 0 },
			WriteTurnState:      func(string, acpsession.TurnState) {},
			RemoveTurnFile:      func(string) {},
			TurnDir:             filepath.Join(t.TempDir(), "turns"),
			CancelGrace:         10 * time.Millisecond,
			DisableAutoReaper:   true,
		},
	})
	t.Cleanup(h.CleanupAll)
	ctx := context.Background()
	p := &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "agy", ModelID: "gemini-4-hydrogen",
		ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "agy", ReasoningEffort: "xhigh"}}
	lm, err := h.Model(ctx, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	first := strings.Join(sets, ",")
	sets = nil
	mu.Unlock()
	if first != "sess-1:model=gemini-4-hydrogen,sess-1:thought_level=xhigh" {
		t.Fatalf("first session sets %q", first)
	}
	// Adding client tools starts a fresh session (sess-2); AfterStartSession must
	// re-apply model + thought_level before any prompt runs.
	m := lm.(*acp.Model)
	if err := m.EnsureConnected(ctx, []acp.Tool{{Name: "Read"}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	second := strings.Join(sets, ",")
	mu.Unlock()
	if second != "sess-2:model=gemini-4-hydrogen,sess-2:thought_level=xhigh" {
		t.Fatalf("second session sets %q, want sess-2:model=gemini-4-hydrogen,sess-2:thought_level=xhigh", second)
	}
}

func TestHostForgetsSessionPinsOnDisposeAndCleanupAll(t *testing.T) {
	a := &fakeAgent{}
	h, _ := newHost(t, a, nil)
	ctx := context.Background()
	p := &nodebridge.TurnPrepareResponse{ThreadID: "th-1", ProviderID: "agy", ModelID: "m1",
		ACP: &nodebridge.TurnACP{Config: cfg, AcpCommand: "agy"}}
	lm, err := h.Model(ctx, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := lm.(*acp.Model)
	h.mu.Lock()
	_, hasPin := h.pins[m]
	_, hasTarget := h.targets[m]
	h.sources["th-1"] = "desktop"
	h.resets["th-1"] = func() {}
	h.mu.Unlock()
	if !hasPin || !hasTarget {
		t.Fatalf("expected pins/targets populated: pin=%v target=%v", hasPin, hasTarget)
	}

	h.mgr.CleanupThread("th-1")
	h.forgetThread("th-1")
	h.mu.Lock()
	_, stillPin := h.pins[m]
	_, stillTarget := h.targets[m]
	_, stillSrc := h.sources["th-1"]
	_, stillReset := h.resets["th-1"]
	h.mu.Unlock()
	if stillPin || stillTarget || stillSrc || stillReset {
		t.Fatalf("leaked host state after thread cleanup: pin=%v target=%v src=%v reset=%v", stillPin, stillTarget, stillSrc, stillReset)
	}

	h.mu.Lock()
	h.sources["th-2"] = "mobile"
	h.resets["th-2"] = func() {}
	h.mu.Unlock()
	h.CleanupAll()
	h.mu.Lock()
	left := len(h.sources) + len(h.resets) + len(h.deniedThreads) + len(h.deniedIDs) + len(h.pins) + len(h.targets)
	h.mu.Unlock()
	if left != 0 {
		t.Fatalf("CleanupAll left %d host entries", left)
	}
}

type liveUsageHub struct {
	mu     sync.Mutex
	events []string
}

func (g *liveUsageHub) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	if typ != "context_usage_update" {
		return nil
	}
	b, _ := json.Marshal(data)
	g.mu.Lock()
	g.events = append(g.events, string(b))
	g.mu.Unlock()
	return nil
}

func (g *liveUsageHub) got() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.events...)
}

func TestLiveContextUsageUpdatesAcrossCompactionOnlyForActiveSession(t *testing.T) {
	notify := func(conn *acp.Connection, sid string, used, size int) {
		_ = conn.SendNotification(acp.MethodSessionUpdate, jsjson.Obj(
			"sessionId", sid,
			"update", jsjson.Obj("sessionUpdate", "usage_update", "used", used, "size", size),
		))
	}
	var agentConn *acp.Connection
	a := &fakeAgent{
		promptFn: func(_ context.Context, conn *acp.Connection) (any, error) {
			agentConn = conn
			notify(conn, "sess-1", 244368, 258400)
			notify(conn, "child", 12000, 258400)
			notify(conn, "sess-1", 94125, 258400)
			notify(conn, "sess-1", 0, 258400)
			return jsjson.Obj("stopReason", "end_turn"), nil
		},
	}
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, metadata TEXT, created_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	h, _ := newHost(t, a, db)
	hub := &liveUsageHub{}
	h.d.Threads = hub
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	c := cfg
	c.Command = "codex-acp"
	c.Cwd = t.TempDir()
	pt := &nodebridge.TurnPrepareResponse{
		ThreadID: "live", ProviderID: "codex-acp", ModelID: "gpt-6.3-astra",
		ACP: &nodebridge.TurnACP{Config: c, AcpCommand: "codex-acp"},
	}
	m, err := h.Model(ctx, pt, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.DoStream(ctx, provider.CallOptions{
		Prompt: provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "probe"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for p := range res.Stream {
		if p.Type == provider.StreamError {
			t.Fatalf("stream error: %v", p.Error)
		}
	}
	// Late notification after the prompt has settled must be ignored.
	notify(agentConn, "sess-1", 50000, 258400)
	time.Sleep(50 * time.Millisecond)

	want := []string{
		`{"threadId":"live","totalTokens":244368,"contextWindow":258400,"usagePercent":94.6}`,
		`{"threadId":"live","totalTokens":94125,"contextWindow":258400,"usagePercent":36.4}`,
	}
	if got := hub.got(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events:\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if used, inf, ok := h.LiveContextUsage("live", "codex-acp", "gpt-6.3-astra"); !ok || inf || used != 94125 {
		t.Fatalf("LiveContextUsage after settle: used=%d inf=%v ok=%v, want 94125 false true", used, inf, ok)
	}
	if _, _, ok := h.LiveContextUsage("live", "codex-acp", "other-model"); ok {
		t.Fatal("LiveContextUsage must ignore mismatched model")
	}
	if got := h.TurnContextUsed("live", "codex-acp"); got != 94125 {
		t.Fatalf("TurnContextUsed = %d, want 94125", got)
	}
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('ind-1','live','{"isCompactionIndicator":true}','2026-12-27T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := h.LiveContextUsage("live", "codex-acp", "gpt-6.3-astra"); ok {
		t.Fatal("LiveContextUsage must drop after a newer compaction indicator")
	}

	// Configured CompactWindow overrides the agent's reported size.
	hub2 := &liveUsageHub{}
	h.d.Threads = hub2
	c.CompactWindow = 200000
	pt2 := &nodebridge.TurnPrepareResponse{
		ThreadID: "live-cap", ProviderID: "codex-acp", ModelID: "gpt-6.3-astra",
		ACP: &nodebridge.TurnACP{Config: c, AcpCommand: "codex-acp"},
	}
	a.promptFn = func(_ context.Context, conn *acp.Connection) (any, error) {
		notify(conn, "sess-1", 100000, 258400)
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
	m2, err := h.Model(ctx, pt2, nil)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := m2.DoStream(ctx, provider.CallOptions{
		Prompt: provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "probe"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for p := range res2.Stream {
		if p.Type == provider.StreamError {
			t.Fatalf("stream error: %v", p.Error)
		}
	}
	want2 := []string{
		`{"threadId":"live-cap","totalTokens":100000,"contextWindow":200000,"usagePercent":50}`,
	}
	if got := hub2.got(); strings.Join(got, "\n") != strings.Join(want2, "\n") {
		t.Fatalf("compact-window events:\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want2, "\n"))
	}
}
