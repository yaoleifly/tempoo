package turns

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/toolapproval"
)

// The prompt is getBashAnalysisPrompt's template, character for character.
func TestBashAnalysisPromptMatchesNode(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "tools", "bash-analyzer.ts"))
	if err != nil {
		t.Skip("electron source not present:", err)
	}
	s := string(src)
	i := strings.Index(s, "return `You are a security analyzer")
	if i < 0 {
		t.Fatal("template not found")
	}
	i += len("return `")
	j := strings.Index(s[i:], "`;")
	want := strings.ReplaceAll(s[i:i+j], "${languageName}", "Japanese")
	if got := bashAnalysisPrompt("Japanese"); got != want {
		t.Fatalf("prompt differs from bash-analyzer.ts:\n%s", got)
	}
}

func TestBashParseAnalysis(t *testing.T) {
	cmd := " rm x "
	def := bashAnalysis{needsPermission: true, description: "Execute command:  rm x ", riskLevel: "medium", mightModifyFiles: true}
	for _, c := range []struct {
		text string
		want bashAnalysis
	}{
		{"Sure:\n```json\n{\"needsPermission\": true, \"description\": \"d\", \"riskLevel\": \"high\", \"mightModifyFiles\": false}\n```", bashAnalysis{true, "d", "high", false, true}},
		{`{"needsPermission": false}`, bashAnalysis{false, "Execute command:  rm x ", "medium", false, true}},
		{`{"needsPermission": true, "description": "", "riskLevel": "HIGH"}`, bashAnalysis{true, "Execute command:  rm x ", "medium", true, true}},
		{`{"needsPermission": true, "riskLevel": "safe"}`, bashAnalysis{true, "Execute command:  rm x ", "safe", false, true}},
		{`{"needsPermission": "yes"}`, def},
		{`no json here`, def},
		{`[1]`, def},
		{`{"a":1} and {"b":2}`, def}, // the greedy match is not JSON
		{`null`, def},
	} {
		if got := bashParseAnalysis(c.text, cmd); got != c.want {
			t.Errorf("%q: got %+v want %+v", c.text, got, c.want)
		}
	}
}

func TestBashMightModifyFiles(t *testing.T) {
	for cmd, want := range map[string]bool{
		"  MV a b": true, "sed -n p f": false, "sed 's/a/b/' -i f": true, "sed x\n-i": false, "go build ./...": true,
		"go vet": false, "make": true, "makefile": false, "tar xf a.tgz": true, "echo a > b": true, "curl x": false,
	} {
		if got := bashMightModifyFiles(cmd); got != want {
			t.Errorf("%q: got %v", cmd, got)
		}
	}
}

func TestBashApprovalMessage(t *testing.T) {
	got := bashApprovalMessage(bashAnalysis{true, "Removes x", "high", true, true}, "rm x")
	if want := "Removes x\nCommand:\nrm x\nRisk level: HIGH\nThis command may modify files."; got != want {
		t.Fatalf("%q", got)
	}
}

func TestBashAnalysisLanguageName(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
		node bool
	}{
		{nil, "English", false}, {"", "English", false}, {"zh", "Chinese (Simplified)", false}, {"ja", "Japanese", false},
		{"fr", "English", false}, {float64(1), "English", false}, {"constructor", "", true}, {[]any{"zh"}, "", true},
	} {
		got, err := bashAnalysisLanguageName(c.v)
		if (err != nil) != c.node || got != c.want {
			t.Errorf("%v: got %q %v", c.v, got, err)
		}
	}
}

func newGateTestTurn(t *testing.T) (*turn, *fakeBash, *toolapproval.Dispatcher) {
	t.Helper()
	t.Setenv("ALMA_TOOL_APPROVAL", "ask")
	tr, b, _ := newBashTestTurn(t)
	src := "chat"
	tr.p.NativeTools.BashGate = &nodebridge.TurnNativeAskUser{Source: &src}
	d := &toolapproval.Dispatcher{}
	tr.r.Approvals = d
	return tr, b, d
}

// answer responds to the next card with resp and returns its request.
func answer(t *testing.T, d *toolapproval.Dispatcher, resp any) chan *jsonx.Object {
	got := make(chan *jsonx.Object, 1)
	var stop func()
	stop = d.Subscribe(func(ev []byte) {
		v, _ := jsonx.Parse(ev)
		o, _ := jsonx.AsObject(v)
		if o.Val("type") != "show" {
			return
		}
		req, _ := jsonx.AsObject(o.Val("request"))
		go func() {
			d.Respond(req.Val("requestId").(string), resp)
			stop()
		}()
		got <- req
	})
	return got
}

func TestBashGateGoDenied(t *testing.T) {
	tr, b, d := newGateTestTurn(t)
	reason := jsonx.NewObject()
	reason.Set("action", "deny_with_reason")
	reason.Set("reason", "not now")
	reqs := answer(t, d, reason)
	err := tr.bashGate(tr.ctx, b, "rm -rf build", t.TempDir(), "call1")
	want := "[Bash Permission] Command denied by user: not now"
	if te, ok := err.(*nativeToolError); !ok || te.Msg != want || te.Aborted {
		t.Fatalf("err %v", err)
	}
	req := <-reqs
	if got := jsonx.MarshalString(req.Val("metadata")); got != `{"toolCallId":"call1","command":"rm -rf build","isSubagent":false,"source":"chat","riskLevel":"medium","description":"Execute: rm -rf build","mightModifyFiles":true,"basis":"rule"}` {
		t.Fatalf("metadata %s", got)
	}
	if req.Val("message") != "Execute: rm -rf build\nCommand:\nrm -rf build\nRisk level: MEDIUM\nThis command may modify files." || req.Val("type") != "warning" {
		t.Fatalf("request %s", jsonx.MarshalString(req))
	}
	if n := len(b.opsOf("gate")); n != 0 {
		t.Fatalf("Node's gate asked %d times", n)
	}
	parts := b.opsOf("part")
	if len(parts) != 2 {
		t.Fatalf("parts %d", len(parts))
	}
	if got := jsjson.MarshalString(parts[0].Updates); got != `{"state":"approval-requested"}` {
		t.Fatalf("first part %s", got)
	}
	last := parts[1].Updates.(*jsjson.Object)
	if last.GetString("state") != "permission-denied" || last.GetString("errorText") != want || parts[1].Stderr != want+"\n" {
		t.Fatalf("second part %s %q", jsjson.MarshalString(last), parts[1].Stderr)
	}
	ad, _ := last.Get("approvalDecision")
	if got := strings.Join(ad.(*jsjson.Object).Keys(), ","); got != "action,reason,decidedAt" {
		t.Fatalf("decision keys %s", got)
	}
	if tr.approvals["call1"] == nil || tr.approvals["call1"].GetString("reason") != "not now" {
		t.Fatal("decision not recorded")
	}
}

func TestBashGateGoAIAnalysisFallsBackWithoutDB(t *testing.T) {
	tr, b, _ := newGateTestTurn(t)
	tr.r.ToolText = func(ctx context.Context, providerID, modelID, instructions, prompt string) (string, bool, error) {
		t.Fatal("tool model called")
		return "", false, nil
	}
	if err := tr.bashGate(tr.ctx, b, "curl https://example.invalid", t.TempDir(), "call1"); err != nil {
		t.Fatal(err)
	}
	if n := len(b.opsOf("gate")); n != 1 {
		t.Fatalf("Node's gate asked %d times", n)
	}
}

func TestBashGateGoKillSwitch(t *testing.T) {
	tr, b, d := newGateTestTurn(t)
	t.Setenv("ALMA_NODE_BASH_GATE", "1")
	d.Subscribe(func([]byte) { t.Error("Go showed a card") })
	if err := tr.bashGate(tr.ctx, b, "rm x", t.TempDir(), "call1"); err != nil {
		t.Fatal(err)
	}
	if len(b.opsOf("gate")) != 1 || len(b.opsOf("part")) != 0 {
		t.Fatal("the kill switch did not leave the gate to Node")
	}
}

func TestBashGateGoAbortedWhileAsking(t *testing.T) {
	tr, b, d := newGateTestTurn(t)
	d.Subscribe(func(ev []byte) {
		if strings.Contains(string(ev), `"show"`) {
			go func() { time.Sleep(10 * time.Millisecond); tr.abort() }()
		}
	})
	err := tr.bashGate(tr.ctx, b, "rm x", t.TempDir(), "call1")
	if te, ok := err.(*nativeToolError); !ok || !te.Aborted {
		t.Fatalf("err %v", err)
	}
	parts := b.opsOf("part")
	if len(parts) != 2 || parts[1].Updates.(*jsjson.Object).GetString("errorText") != "[Bash Permission] Command denied by user." {
		t.Fatalf("parts %+v", parts)
	}
	if tr.approvals["call1"] != nil {
		t.Fatal("an aborted gate recorded its decision")
	}
}

func TestBashSkipsCardForRisk(t *testing.T) {
	model := func(risk string) bashAnalysis {
		return bashAnalysis{needsPermission: true, riskLevel: risk, byModel: true}
	}
	for _, c := range []struct {
		name string
		a    bashAnalysis
		on   bool
		want bool
	}{
		{"off", model("medium"), false, false},
		{"model low", model("low"), true, true},
		{"model medium", model("medium"), true, true},
		{"model high", model("high"), true, false},
		{"local danger rule", bashAnalysis{needsPermission: true, riskLevel: "medium"}, true, false},
		{"fallback", bashDefaultAnalysis("rm -rf x"), true, false},
	} {
		if got := bashSkipsCardForRisk(c.a, c.on); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// The card's metadata.basis says why it asks.
func TestBashAnalysisBasis(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct {
		name    string
		a       bashAnalysis
		command string
		want    string
	}{
		{"model", bashAnalysis{needsPermission: true, riskLevel: "medium", byModel: true}, "ffmpeg -i a.mov b.mp4", "model"},
		{"rule", bashAnalysis{needsPermission: true, riskLevel: "medium"}, "rm -rf /tmp/x", "rule"},
		{"unchecked", bashDefaultAnalysis("ffmpeg -i a.mov b.mp4"), "ffmpeg -i a.mov b.mp4", "unchecked"},
	} {
		if got := bashAnalysisBasis(c.a, c.command, root); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// A redirection that writes no file is no reason to ask, as in Node
// (bashAnalyzerRedirects.test.ts; Discord: flydreamu2).
func TestBashHarmlessRedirects(t *testing.T) {
	for _, c := range []string{"ls -la 2>&1", "git status 2>&1", "git log -3 2>/dev/null", "cat a.txt >&2", "grep -r foo . 2>&1 | head", "ls &>/dev/null", "git diff 2>&-"} {
		if !bashSkipsGate(c, "", nil) || bashMightModifyFiles(c) {
			t.Errorf("%q asks or counts as a write", c)
		}
	}
	for _, c := range []string{"ls -la > out.txt", "ls 2>&1 > out.txt", "echo x >> ~/.zshrc", "cat a 2>err.log", "ls >&file", "rm -rf build 2>&1", "ls 2>/dev/nullx"} {
		if bashSkipsGate(c, "", nil) {
			t.Errorf("%q runs without asking", c)
		}
		if a, ok := bashLocalAnalysis(c, "", nil); !ok || !a.needsPermission {
			t.Errorf("%q: %+v %v", c, a, ok)
		}
	}
	if got := bashWithoutHarmlessRedirects("a 2>/dev/null; b >&2"); got != "a  ; b  " {
		t.Errorf("got %q", got)
	}
}

// What runs without a card, what asks, and what the tool model decides; Node
// reads the same file (bashAnalyzerChained.test.ts).
func TestBashGateCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "bash_gate_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Cmd, Want string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	root := "/work/proj"
	if runtime.GOOS == "windows" {
		root = `C:\work\proj`
	}
	for _, c := range cases {
		got := [...]string{bashRuleModel: "model", bashRuleRun: "run", bashRuleAsk: "ask"}[bashLocalRule(c.Cmd, root, nil)]
		if runtime.GOOS == "windows" && got == "ask" && c.Want == "model" {
			continue // a backslash is a separator there: \/etc/x is plainly outside
		}
		if got != c.Want {
			t.Errorf("%q: %s, want %s", c.Cmd, got, c.Want)
		}
	}
}
