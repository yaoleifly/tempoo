package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type launchFake struct {
	mu    sync.Mutex
	calls []string
	notes []string
	reply func(method string, p *jsonx.Object, n int) (any, *RPCError)
	count map[string]int
}

func (f *launchFake) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func launchSetup(t *testing.T, f *launchFake) (*router.Registry, *Service) {
	t.Helper()
	f.count = map[string]int{}
	s := &Service{DataDir: t.TempDir()}
	s.RPC = func(context.Context, string, any, bool) (*nodebridge.Answer, bool, error) {
		t.Fatal("launch went past its test hook")
		return nil, false, nil
	}
	s.sleep = func(int) {}
	s.randName = func() string { return "abcd1234" }
	s.launches.launchRPC = func(method string, p *jsonx.Object) (any, *RPCError) {
		f.mu.Lock()
		f.calls = append(f.calls, method+" "+js(p))
		f.count[method]++
		n := f.count[method]
		f.mu.Unlock()
		return f.reply(method, p, n)
	}
	s.launches.launchNote = func(msg *jsonx.Object) {
		f.mu.Lock()
		f.notes = append(f.notes, js(msg))
		f.mu.Unlock()
	}
	reg := router.New("")
	s.Register(reg)
	return reg, s
}

func tabMade(pane string) any {
	v, _ := jsonx.Parse([]byte(`{"tab":{"tab_id":"t9","panes":[{"pane_id":"` + pane + `"}]}}`))
	return v
}

// The whole launch runs here: the shell's slow start and the agent's
// warm-up are waited on by the computer, not the phone.
func TestLaunchRunsTheSteps(t *testing.T) {
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		switch method {
		case "tab.create":
			return tabMade("p9"), nil
		case "agent.start":
			if n < 3 {
				return nil, &RPCError{Code: "unavailable", Message: "pane p9 is not an available shell"}
			}
		case "agent.prompt":
			if n < 2 {
				return nil, &RPCError{Code: "agent_not_ready", Message: "claude is still starting"}
			}
		}
		return jsonx.NewObject(), nil
	}}
	reg, _ := launchSetup(t, f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L1","workspace_id":"w1","cwd":"~/app","agent":"claude","agent_name":"Claude","args":["--model","opus"],"prompt":"fix it"}`, 200),
		`{"state":"done","pane_id":"p9"}`)
	want := strings.Join([]string{
		`tab.create {"workspace_id":"w1","focus":false,"cwd":"~/app"}`,
		`agent.start {"name":"claude-abcd1234","kind":"claude","pane_id":"p9","args":["--model","opus"]}`,
		`agent.start {"name":"claude-abcd1234","kind":"claude","pane_id":"p9","args":["--model","opus"]}`,
		`agent.start {"name":"claude-abcd1234","kind":"claude","pane_id":"p9","args":["--model","opus"]}`,
		`agent.prompt {"target":"claude-abcd1234","text":"fix it"}`,
		`agent.prompt {"target":"claude-abcd1234","text":"fix it"}`,
	}, "\n")
	if got := f.log(); got != want {
		t.Fatalf("calls\n%s\nwant\n%s", got, want)
	}
	if got := strings.Join(f.notes, "\n"); got != strings.Join([]string{
		`{"type":"worktree_progress","id":"L1","step":"open","detail":""}`,
		`{"type":"worktree_progress","id":"L1","step":"agent","detail":"Claude"}`,
		`{"type":"worktree_progress","id":"L1","step":"send","detail":""}`,
	}, "\n") {
		t.Fatal(got)
	}
	// Asked again (the phone came back): the answer, not a second tab.
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L1","workspace_id":"w1","prompt":"fix it"}`, 200), `{"state":"done","pane_id":"p9"}`)
	if f.count["tab.create"] != 1 {
		t.Fatal(f.log())
	}
}

// The account chosen for a chat goes with its agent's start.
func TestLaunchOnAnAccount(t *testing.T) {
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		if method == "tab.create" {
			return tabMade("p9"), nil
		}
		return jsonx.NewObject(), nil
	}}
	reg, _ := launchSetup(t, f)
	routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L1","workspace_id":"w1","agent":"claude","account":" work ","prompt":"fix it"}`, 200)
	if got := f.log(); !strings.Contains(got, `"kind":"claude","pane_id":"p9","account":"work"}`) {
		t.Fatal(got)
	}
}

// A phone that left before the run ended finds it still going, then its
// end, under the same id; the run never waits on the phone.
func TestLaunchOutlivesThePhone(t *testing.T) {
	release := make(chan struct{})
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		if method == "tab.create" {
			<-release
			return tabMade("p7"), nil
		}
		return jsonx.NewObject(), nil
	}}
	reg, s := launchSetup(t, f)
	s.launches.launchWaitFor = 20 * time.Millisecond
	body := `{"id":"L2","workspace_id":"w1","worktree":true,"agent":"codex","prompt":"go"}`
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", body, 200), `{"state":"running"}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", body, 200), `{"state":"running"}`)
	close(release)
	s.launches.launchWaitFor = 5 * time.Second
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", body, 200), `{"state":"done","pane_id":"p7"}`)
	if f.count["tab.create"] != 1 || !strings.HasPrefix(f.log(), `tab.create {"workspace_id":"w1","focus":false,"worktree":{"progress":"L2"}}`) {
		t.Fatal(f.log())
	}
	// A worktree's own steps say it is being made: no "open" of ours.
	if strings.Contains(strings.Join(f.notes, "\n"), `"step":"open"`) {
		t.Fatal(f.notes)
	}
}

func TestLaunchFailures(t *testing.T) {
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		if method == "tab.create" {
			return nil, &RPCError{Code: "worktree_failed", Message: "not a git repository"}
		}
		return jsonx.NewObject(), nil
	}}
	reg, _ := launchSetup(t, f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L3","workspace_id":"w1","worktree":true,"prompt":"x"}`, 200),
		`{"state":"failed","error":{"code":"worktree_failed","message":"not a git repository"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"workspace_id":"w1"}`, 400), `{"error":{"code":"bad_request","message":"expected {id, workspace_id, prompt}"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L4","workspace_id":"w1","agent":"gemini"}`, 400),
		`{"error":{"code":"bad_request","message":"agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy"}}`)
}

// An agent that never says it is ready gets the message pasted in; an
// Enter that fails leaves it typed (the phone keeps no draft to resend),
// and an agent that would not start leaves the message with the phone.
func TestLaunchPromptFallbacks(t *testing.T) {
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		switch method {
		case "tab.create":
			return tabMade("p5"), nil
		case "agent.prompt":
			return nil, &RPCError{Code: "agent_not_ready", Message: "still starting"}
		case "pane.send_keys":
			return nil, &RPCError{Code: "herdr_unavailable", Message: "herdr went away"}
		}
		return jsonx.NewObject(), nil
	}}
	reg, s := launchSetup(t, f)
	s.launches.launchSettle = time.Nanosecond
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L5","workspace_id":"w1","agent":"pi","prompt":"hi"}`, 200),
		`{"state":"done","pane_id":"p5","prompt_error":"herdr went away","typed":true}`)
	if !strings.Contains(f.log(), `pane.send_text {"pane_id":"p5","text":"\u001b[200~hi\u001b[201~"}`) {
		t.Fatal(f.log())
	}

	g := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		switch method {
		case "tab.create":
			return tabMade("p6"), nil
		case "agent.start":
			return nil, &RPCError{Code: "unknown", Message: "unknown variant `agent.start`"}
		}
		return jsonx.NewObject(), nil
	}}
	reg, _ = launchSetup(t, g)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L6","workspace_id":"w1","agent":"claude","prompt":"hi"}`, 200),
		`{"state":"done","pane_id":"p6","prompt_error":"unknown variant `+"`agent.start`"+`","typed":false}`)
	if strings.Contains(g.log(), "agent.prompt") || !strings.Contains(g.log(), `pane.send_text {"pane_id":"p6","text":"claude"}`) {
		t.Fatal(g.log())
	}
}

func agyStartScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "desktop-native", "internal", "herdr", "testdata", "agy-screens", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Discord (Cerk): agy dropped a message typed while its pane still showed
// the shell; the message now waits for agy's input box, or for the wait to
// end, and no other agent is held back.
func TestLaunchAgyWaitsForInputBox(t *testing.T) {
	shell, box := agyStartScreen(t, "startup-shell.txt"), agyStartScreen(t, "startup-box.txt")
	for _, tc := range []struct {
		agent     string
		boxAt     int // the read that first shows the box; 0 never
		wantReads int
	}{
		{"agy", 4, 4},
		{"agy", 0, 100},
		{"claude", 1, 0},
	} {
		f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
			switch method {
			case "tab.create":
				return tabMade("p3"), nil
			case "pane.read":
				text := shell
				if tc.boxAt > 0 && n >= tc.boxAt {
					text = box
				}
				return obj("read", obj("text", text)), nil
			}
			return jsonx.NewObject(), nil
		}}
		reg, _ := launchSetup(t, f)
		wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L9","workspace_id":"w1","agent":"`+tc.agent+`","prompt":"hi"}`, 200),
			`{"state":"done","pane_id":"p3"}`)
		f.mu.Lock()
		reads, calls := f.count["pane.read"], f.calls
		f.mu.Unlock()
		if reads != tc.wantReads || !strings.HasPrefix(calls[len(calls)-1], "agent.prompt ") {
			t.Errorf("%s box at %d: %d reads, want %d\n%s", tc.agent, tc.boxAt, reads, tc.wantReads, f.log())
		}
	}
}

// Discord (HuanCheng Bai): agy in a folder new to it asks whether to trust
// it. The message is held for the phone, not sent into herdr-core's "t30 is
// blocked (permission)" at the end of the wait or typed into the question.
func TestLaunchAgyHeldByTrustQuestion(t *testing.T) {
	trust := agyStartScreen(t, "trust-folder.txt")
	if !DialogShows(trust) || InputBoxShows(trust) {
		t.Fatalf("DialogShows=%v InputBoxShows=%v", DialogShows(trust), InputBoxShows(trust))
	}
	for _, name := range []string{"startup-shell.txt", "startup-box.txt", "startup-ready.txt", "idle-list.txt"} {
		if DialogShows(agyStartScreen(t, name)) {
			t.Errorf("%s reads as a dialog", name)
		}
	}
	f := &launchFake{reply: func(method string, p *jsonx.Object, n int) (any, *RPCError) {
		switch method {
		case "tab.create":
			return tabMade("p7"), nil
		case "pane.read":
			return obj("read", obj("text", trust)), nil
		}
		return jsonx.NewObject(), nil
	}}
	reg, _ := launchSetup(t, f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/launch", `{"id":"L7","workspace_id":"w1","agent":"agy","prompt":"hi"}`, 200),
		`{"state":"done","pane_id":"p7","prompt_error":"`+AgentAsksFirst+`","typed":false}`)
	f.mu.Lock()
	reads := f.count["pane.read"]
	f.mu.Unlock()
	if reads != 2 || strings.Contains(f.log(), "agent.prompt") || strings.Contains(f.log(), "pane.send_text") {
		t.Errorf("%d reads\n%s", reads, f.log())
	}
}
