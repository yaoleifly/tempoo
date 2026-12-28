package turns

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/bun"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/ptchost"
	"github.com/yetone/alma/server-go/internal/toolapproval"
)

// ptcNoNode is a Node-less turn's bridge: Node's /turn/ptc must not be
// reached.
type ptcNoNode struct{ noNodeBridge }

func (b ptcNoNode) TurnPTC(context.Context, nodebridge.TurnPTCRequest) (*nodebridge.TurnPTCResponse, error) {
	b.fail("ptc")
	return nil, errors.New("no")
}

type fakeBunHost struct {
	mu  sync.Mutex
	got []bun.RunConfig
}

func (f *fakeBunHost) Path(context.Context) (string, error) { return "/opt/bun/bin/bun", nil }
func (f *fakeBunHost) Run(_ context.Context, cfg bun.RunConfig) (*jsonx.Object, error) {
	f.mu.Lock()
	f.got = append(f.got, cfg)
	f.mu.Unlock()
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("stdout", "hi\n")
	o.Set("stderr", "")
	o.Set("exitCode", 0.0)
	return o, nil
}

func nodeLessRunScriptTurn(t *testing.T) (*turn, *fakeBunHost, *toolapproval.Dispatcher) {
	t.Helper()
	t.Setenv("ALMA_TOOL_APPROVAL", "ask")
	tr := nodeLessTurn(t, nil, t.TempDir())
	root := t.TempDir()
	fb := &fakeBunHost{}
	d := &toolapproval.Dispatcher{}
	tr.r.Bridge = ptcNoNode{noNodeBridge{t}}
	tr.r.Approvals = d
	tr.r.Bun = func() BunHost { return fb }
	tr.r.PTC = ptchost.New(func() string { return "" }, "s", nil)
	tr.p.OverflowDir = t.TempDir()
	tr.p.NativeTools = &nodebridge.TurnNativeTools{Root: root, TurnMCPDirect: nodebridge.TurnMCPDirect{TimeoutMs: 60000, LongTimeoutMs: 600000, MaxTimeoutMs: 600000}, RunScript: &nodebridge.TurnNativeRunScript{
		PTC: &nodebridge.TurnNativePTC{Preamble: "// pre", APIBaseURL: "http://localhost:23005", AlmaBin: "/b/alma", WorkingDirectory: root}}}
	return tr, fb, d
}

func runScriptCall(tr *turn) (any, bool, error) {
	return tr.execNative(nodebridge.TurnTool{Name: "run_script", Native: &nodebridge.TurnNativeTool{Kind: "run_script"}},
		jsjson.Obj("code", "console.log('hi')"), ai.ToolExecutionOptions{ToolCallID: "call1", Ctx: tr.ctx})
}

// G33: a Node-less turn's run_script runs in Go with Go's setup and
// session host; Node is not reached.
func TestNodeLessRunScript(t *testing.T) {
	if !localBridgeInGo() {
		t.Skip("Node-less turns are off here")
	}
	tr, fb, d := nodeLessRunScriptTurn(t)
	reqs := answer(t, d, true)
	out, handled, err := runScriptCall(tr)
	if err != nil || !handled {
		t.Fatalf("handled %v err %v", handled, err)
	}
	select { // a card, when the policy asks (it may decide alone)
	case req := <-reqs:
		if req.Val("source") != "ptc" {
			t.Errorf("card %s", jsonx.MarshalString(req))
		}
	default:
	}
	ans := jsText(out)
	if !strings.Contains(ans, `"success":true`) || !strings.Contains(ans, `"stdout":"hi\n"`) || !strings.Contains(ans, `"savedTokens":`) {
		t.Fatalf("answer %s", ans)
	}
	if len(fb.got) != 1 {
		t.Fatalf("%d sandbox runs", len(fb.got))
	}
	c := fb.got[0]
	root := tr.p.NativeTools.Root
	if !strings.HasPrefix(c.Code, "// pre\n") || c.WorkDir != root || c.Env["ALMA_API_URL"] != "http://localhost:23005" || c.Env["ALMA_BIN"] != "/b/alma" ||
		!strings.HasPrefix(c.Env["ALMA_PTC_SESSION"], "ptc-") || c.Env["ALMA_PTC_TOKEN"] == "" {
		t.Fatalf("sandbox %+v", c)
	}
	if tr.shellOpen {
		t.Error("Node's tool shell opened")
	}
}

func TestNodeLessRunScriptFallsBack(t *testing.T) {
	if !localBridgeInGo() {
		t.Skip("Node-less turns are off here")
	}
	cases := []struct {
		name string
		mod  func(*testing.T, *turn)
	}{
		{name: "Node's setup", mod: func(_ *testing.T, tr *turn) { tr.p.NativeTools.RunScript.PTC = nil }},
		{name: "no session host", mod: func(_ *testing.T, tr *turn) { tr.r.PTC = nil }},
		{name: "kill switch", mod: func(t *testing.T, _ *turn) { t.Setenv("ALMA_NODE_NODELESS_RUN_SCRIPT", "1") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr, fb, _ := nodeLessRunScriptTurn(t)
			c.mod(t, tr)
			if _, handled, err := runScriptCall(tr); handled || err != nil {
				t.Fatalf("handled %v err %v, want Node's tool shell", handled, err)
			}
			if len(fb.got) != 0 {
				t.Error("the sandbox ran")
			}
		})
	}
}

// A subagent's run_script is approved like its Bash calls: the metadata
// marks it isSubagent, so Decide approves it without a card and no grant
// or pending approval is left behind while the Subagent row runs elsewhere.
func TestSubagentRunScriptSkipsApproval(t *testing.T) {
	if !localBridgeInGo() {
		t.Skip("Node-less turns are off here")
	}
	tr, fb, d := nodeLessRunScriptTurn(t)
	tr.bashCtx = &subagentBashCtx{ThreadID: tr.p.ThreadID, Local: true}
	reqs := answer(t, d, true)
	if _, handled, err := runScriptCall(tr); err != nil || !handled || len(fb.got) != 1 {
		t.Fatalf("handled %v err %v, %d sandbox runs", handled, err, len(fb.got))
	}
	select {
	case req := <-reqs:
		t.Fatalf("subagent run_script raised an approval card: %s", jsonx.MarshalString(req))
	default:
	}
}

// The main thread's run_script still asks; its card carries isSubagent
// false so Decide does not treat it as a subagent's call.
func TestMainRunScriptStillAsks(t *testing.T) {
	if !localBridgeInGo() {
		t.Skip("Node-less turns are off here")
	}
	tr, fb, d := nodeLessRunScriptTurn(t)
	reqs := answer(t, d, true)
	if _, handled, err := runScriptCall(tr); err != nil || !handled || len(fb.got) != 1 {
		t.Fatalf("handled %v err %v, %d sandbox runs", handled, err, len(fb.got))
	}
	var req *jsonx.Object
	select {
	case req = <-reqs:
	case <-time.After(5 * time.Second):
		t.Fatal("main-thread run_script raised no approval card")
	}
	meta, ok := jsonx.AsObject(req.Val("metadata"))
	if !ok || meta.Val("isSubagent") != false || meta.Val("toolCallId") != "call1" {
		t.Fatalf("metadata %s", jsonx.MarshalString(meta))
	}
}

// PM-502: a background run's script stays in Go from the call to the
// sandbox, and what the script calls is held to the agent's rules.
func TestHeldRunScriptStaysInGo(t *testing.T) {
	if !localBridgeInGo() {
		t.Skip("Node-less turns are off here")
	}
	tr, fb, d := nodeLessRunScriptTurn(t)
	answer(t, d, true)
	g, src := &gateHook{}, "cron"
	tr.r.PersonalGate = g.gate
	tr.r.PersonalHeld = func(context.Context, string, string) bool { return true }
	tr.p.PersonalGate = &nodebridge.TurnPersonalGate{Source: &src}
	def := nodebridge.TurnTool{Name: "run_script", Native: &nodebridge.TurnNativeTool{Kind: "run_script"}}
	if tr.personalKeepsInNode(def, ai.ToolExecutionOptions{ToolCallID: "call1", Ctx: tr.ctx}) {
		t.Fatal("kept in Node")
	}
	if _, handled, err := runScriptCall(tr); err != nil || !handled || len(fb.got) != 1 || tr.shellOpen {
		t.Fatalf("handled %v err %v, %d sandbox runs, shell %v", handled, err, len(fb.got), tr.shellOpen)
	}
	g.block = "not in the background"
	ans, _, ok := tr.ptcNative(ptchost.Context{ThreadID: tr.p.ThreadID})(tr.ctx, []byte(`{"name":"Bash","args":{"command":"rm x"}}`))
	if !ok || string(ans) != `{"result":"not in the background"}` || len(g.calls) != 1 || g.calls[0].source != "cron" {
		t.Fatalf("inner call: %v %s %+v", ok, ans, g.calls)
	}
}
