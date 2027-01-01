package herdr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// Node's task tests pass no codexNoDaemon: no Codex here gets --no-daemon.
func init() { codexNoDaemon = func() bool { return false } }

// fakeHub is Node's herdr service as electron/go-b88-bridge.ts answers.
type fakeHub struct {
	mu       sync.Mutex
	found    bool
	online   bool
	why      any
	snap     any
	followed []any
	host     any
	stops    bool
	follower map[string]string
	attach   *jsonx.Object // the attachments answer, without found
	// calls answers a hub call: a result (nil for undefined) or an error.
	calls map[string]func(p *jsonx.Object) (any, *jsonx.Object)
	fail  map[string]error // op or "call <method>" → bridge error
	log   []string
	args  []*jsonx.Object
}

func newHub() *fakeHub {
	return &fakeHub{found: true, online: true, why: nil, snap: nil, calls: map[string]func(*jsonx.Object) (any, *jsonx.Object){}, fail: map[string]error{}, follower: map[string]string{}}
}

func rpcE(code, msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("rpc", true)
	o.Set("code", code)
	o.Set("message", msg)
	o.Set("text", "HerdrRpcError: "+msg)
	return o
}

func (f *fakeHub) hub(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := op
	if op == "call" {
		key = "call " + args.Val("method").(string)
	}
	f.log = append(f.log, key)
	f.args = append(f.args, args)
	if err := f.fail[key]; err != nil {
		return nil, false, err
	}
	if !f.found {
		return nil, false, nil
	}
	o := jsonx.NewObject()
	o.Set("found", true)
	switch op {
	case "state":
		o.Set("online", f.online)
		o.Set("why", f.why)
		if args.Val("snapshot") == true {
			o.Set("snapshot", jsonx.MarshalString(f.snap))
		}
		if args.Val("followed") == true {
			o.Set("followed", append([]any{}, f.followed...))
		}
		if args.Val("host") == true {
			o.Set("host", f.host)
		}
	case "snapshot":
		o.Set("snapshot", jsonx.MarshalString(f.snap))
	case "call":
		fn := f.calls[args.Val("method").(string)]
		if fn == nil {
			o.Set("error", rpcE("unknown_method", "no "+args.Val("method").(string)))
			break
		}
		p, _ := jsonx.AsObject(args.Val("params"))
		res, e := fn(p)
		if e != nil {
			o.Set("error", e)
		} else if res != nil {
			o.Set("result", jsonx.MarshalString(res))
		}
	case "follower":
		o.Set("stops", f.stops)
		if fl, ok := f.follower[args.Val("thread").(string)]; ok {
			o.Set("follower", fl)
		} else {
			o.Set("follower", nil)
		}
	case "attachments":
		if f.attach == nil {
			o.Set("has", false)
		} else {
			for _, k := range f.attach.Keys() {
				o.Set(k, f.attach.Val(k))
			}
		}
	}
	return o, true, nil
}

func (f *fakeHub) ops() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, ",")
}

func (f *fakeHub) argsOf(key string) *jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, k := range f.log {
		if k == key {
			return f.args[i]
		}
	}
	return nil
}

func hubReg(f *fakeHub) (*router.Registry, *Service) {
	reg := router.New("")
	// A folder of its own: a new chat with a task is written down (spawned.go).
	dir, _ := os.MkdirTemp("", "herdr-b88-")
	s := &Service{DataDir: dir, Hub: f.hub}
	s.sleep = func(int) {}
	s.randName = func() string { return "1a2b3c4d" }
	s.kill = func(float64, string) {}
	s.Register(reg)
	return reg, s
}

func js(v any) string { return jsonx.MarshalString(v) }

func wantJSON(t *testing.T, got any, want string) {
	t.Helper()
	if s := js(got); s != want {
		t.Fatalf("got  %s\nwant %s", s, want)
	}
}

func wantDefer(t *testing.T, reg *router.Registry, method, target, body string) {
	t.Helper()
	if _, err := routetest.Do(t, reg, method, target, body); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("%s %s %s: %v, want ErrDefer", method, target, body, err)
	}
}

var dialErr = &net.OpError{Op: "dial", Err: errors.New("connection refused")}

func testSnap() any {
	v, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"w1","label":"Alma","worktree":{"checkout_path":"/u/alma"}}],
		"tabs":[{"tab_id":"t1","label":"Main","number":1}],
		"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/u/alma"},
		{"pane_id":"p2","tab_id":"t1","workspace_id":"w1","agent":"codex","agent_status":"working","cwd":"/u/alma"}]}`))
	return v
}

func TestB88NotRegisteredWithoutHub(t *testing.T) {
	reg := router.New("")
	(&Service{DataDir: "unused"}).Register(reg)
	if reg.Lookup(httptest.NewRequest("GET", "/api/herdr/info", nil)) != nil {
		t.Fatal("info registered without a Hub")
	}
}

func TestB88Info(t *testing.T) {
	f := newHub()
	f.host = "mac"
	f.calls["ping"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"version": "1.2"}, nil }
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/info", "", 200), `{"online":true,"host":"mac","herdr":{"version":"1.2"}}`)
	if a := f.argsOf("call ping"); js(a) != `{"method":"ping","params":{},"timeoutMs":3000}` {
		t.Fatalf("ping args %s", js(a))
	}
	f.online, f.why = false, "socket gone"
	f.calls["ping"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return nil, rpcE("herdr_unavailable", "herdr is not running")
	}
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/info", "", 200), `{"online":false,"host":"mac","offline_reason":"socket gone","herdr_error":"herdr is not running"}`)
	f.calls["ping"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, nil }
	f.why = nil
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/info", "", 200), `{"online":false,"host":"mac"}`)
	f.fail["call ping"] = dialErr
	wantDefer(t, reg, "GET", "/api/herdr/info", "")
	f.found = false
	wantDefer(t, reg, "GET", "/api/herdr/info", "")
}

func TestB88Workspaces(t *testing.T) {
	f := newHub()
	reg, _ := hubReg(f)
	f.online = false
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/workspaces", "", 502), `{"error":{"code":"herdr_unavailable","message":"herdr is not running"}}`)
	f.online, f.snap, f.followed = true, testSnap(), []any{"p2"}
	got := routetest.Obj(t, reg, "GET", "/api/herdr/workspaces", "", 200)
	wantJSON(t, got, `{"workspaces":[{"workspace_id":"w1","label":"Alma","folder":"/u/alma","chats":[`+
		`{"pane_id":"p1","tab_id":"t1","tab":"Main","agent":"claude","status":"idle","title":"","cwd":"/u/alma"},`+
		`{"pane_id":"p2","tab_id":"t1","tab":"Main","agent":"codex","status":"working","title":"","cwd":"/u/alma","followed":true}]}]}`)
	f.snap = map[string]any{"workspaces": "nope"}
	wantDefer(t, reg, "GET", "/api/herdr/workspaces", "")
}

func TestB88LiveActivity(t *testing.T) {
	f := newHub()
	reg, _ := hubReg(f)
	for _, body := range []string{"", "{}", `{"token":"abc"}`, `{"token":12}`, `{"token":"` + strings.Repeat("g", 64) + `"}`} {
		wantJSON(t, routetest.Obj(t, reg, "PUT", "/api/herdr/live-activity", body, 400), `{"error":{"code":"bad_request","message":"token is required"}}`)
	}
	tok := strings.Repeat("AB", 32)
	wantJSON(t, routetest.Obj(t, reg, "PUT", "/api/herdr/live-activity", `{"token":"`+tok+`","environment":"development"}`, 200), `{"ok":true}`)
	if a := f.argsOf("activity"); js(a) != `{"token":"`+strings.ToLower(tok)+`","environment":"development"}` {
		t.Fatalf("activity %s", js(a))
	}
	wantJSON(t, routetest.Obj(t, reg, "DELETE", "/api/herdr/live-activity?token=ABC", "", 200), `{"ok":true}`)
	if a := f.argsOf("activity-off"); js(a) != `{"token":"abc"}` {
		t.Fatalf("activity-off %s", js(a))
	}
	wantDefer(t, reg, "DELETE", "/api/herdr/live-activity?token=a&token=b", "")
	wantDefer(t, reg, "PUT", "/api/herdr/live-activity", `{"token":"\ud800"}`)
	f.fail["activity"] = errors.New("node: 500")
	wantJSON(t, routetest.Obj(t, reg, "PUT", "/api/herdr/live-activity", `{"token":"`+tok+`"}`, 502), `{"error":{"code":"herdr_unavailable","message":"Alma's server could not reach herdr"}}`)
	f.fail["activity"] = dialErr
	wantDefer(t, reg, "PUT", "/api/herdr/live-activity", `{"token":"`+tok+`"}`)
}

func TestB88Follow(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"  "}`, 400), `{"error":{"code":"bad_request","message":"expected {pane, task?, stop?, thread_id}"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","stop":true}`, 200), `{"ok":true,"followed":false}`)
	if js(f.argsOf("unwatch")) != `{"pane":"p1"}` {
		t.Fatal(js(f.argsOf("unwatch")))
	}
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"x"}`, 200),
		`{"error":{"code":"missing_thread","message":"missing ALMA_THREAD_ID: this command was not run from an Alma conversation, so no conversation can follow the chat"}}`)
	f.stops = true
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"x","thread_id":"t9"}`, 200),
		`{"error":{"code":"not_followed","message":"only the personal agent's conversations follow herdr chats (this is t9)"}}`)
	f.follower["t9"] = "main"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"  ","thread_id":"t9"}`, 400), `{"error":{"code":"bad_request","message":"say what the chat is doing and what done means"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p7","task":"x","thread_id":"t9"}`, 200), `{"error":{"code":"pane_not_found","message":"no chat p7; see alma herdr chats"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":" p1 ","task":" fix it ","thread_id":"t9"}`, 200), `{"ok":true,"followed":true}`)
	if a := f.argsOf("watch"); js(a) != `{"watch":{"paneId":"p1","threadId":"main","task":"fix it","workspace":"Alma","workspaceId":"w1","agent":"claude"}}` {
		t.Fatal(js(a))
	}
}

const permScreen = `╭──────────────────────────────╮
│ Do you want to proceed?      │
│ ❯ 1. Yes                     │
│   2. No                      │
╰──────────────────────────────╯`

func TestB88Answer(t *testing.T) {
	f := newHub()
	screen := permScreen
	f.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"read": map[string]any{"text": screen}}, nil
	}
	var sent []string
	f.calls["pane.send_keys"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		sent = append(sent, js(p.Val("keys")))
		screen = "done"
		return map[string]any{}, nil
	}
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{}`, 400), `{"error":{"code":"bad_request","message":"expected {pane, option?, text?, submit?}"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":5}`, 200),
		`{"error":{"code":"bad_answer","message":"pick an option from 1 to 2"},"prompt":{"question":"Do you want to proceed?","options":[{"number":"1","label":"Yes","selected":true,"checked":null},{"number":"2","label":"No","selected":false,"checked":null}],"context":null,"submit":null,"cursor":0}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":"2"}`, 200), `{"ok":true,"chosen":"No","next":null}`)
	if strings.Join(sent, " ") != `["down","enter"]` {
		t.Fatal(sent)
	}
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":1}`, 200),
		`{"error":{"code":"no_prompt","message":"no choice is waiting on p1's screen; to answer what it asked in its reply, use alma herdr send"}}`)
	wantDefer(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":1.5}`)
	screen = permScreen
	f.fail["call pane.read"] = dialErr
	wantDefer(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":1}`)
	delete(f.fail, "call pane.read")
	f.fail["call pane.send_keys"] = errors.New("node: 500")
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":1}`, 502), `{"error":{"code":"herdr_unavailable","message":"Alma's server could not reach herdr"}}`)
	delete(f.fail, "call pane.send_keys")
	f.calls["pane.send_keys"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, rpcE("pane_not_found", "no pane p1") }
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":1}`, 200), `{"error":{"code":"pane_not_found","message":"no pane p1"}}`)
	f.online = false
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1"}`, 502), `{"error":{"code":"herdr_unavailable","message":"herdr is not running"}}`)
}

const agyAsk = "Question 1/1: Which colour?\n\n%s 1. Red\n  2. Blue\n%s 3. %s\n\n  ↑/↓ Navigate · enter Select · esc Skip\n"

// agy's write-in row drops letters until Enter has opened its field, and a
// digit picks another row: the words wait until the field shows (X:
// @EonLeehhhh).
func TestB88AnswerAgyWriteIn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opens int // reads after Enter before the field shows; -1 never
		sent  string
		want  string
	}{
		{"opens", 3, `["down","down","enter"] teal 2 ["enter"]`, `{"ok":true,"chosen":"Write-in...","next":null}`},
		{"stays shut", -1, `["down","down","enter"]`, ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHub()
			reads, state := 0, "shut"
			f.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) {
				screen := fmt.Sprintf(agyAsk, ">", " ", "Write-in...")
				if state == "entered" {
					if reads++; tc.opens >= 0 && reads > tc.opens {
						state = "open"
					}
				}
				switch state {
				case "open":
					screen = fmt.Sprintf(agyAsk, " ", ">", "Write-in reply...")
				case "done":
					screen = "done"
				}
				return map[string]any{"read": map[string]any{"text": screen}}, nil
			}
			var sent []string
			f.calls["pane.send_keys"] = func(p *jsonx.Object) (any, *jsonx.Object) {
				sent = append(sent, js(p.Val("keys")))
				if state == "shut" {
					state = "entered"
				} else if state == "open" {
					state = "done"
				}
				return map[string]any{}, nil
			}
			f.calls["pane.send_text"] = func(p *jsonx.Object) (any, *jsonx.Object) {
				if state != "open" {
					t.Errorf("typed %v while the field was %s", p.Val("text"), state)
				}
				sent = append(sent, p.Val("text").(string))
				return map[string]any{}, nil
			}
			reg, _ := hubReg(f)
			got := routetest.Obj(t, reg, "POST", "/api/herdr/answer", `{"pane":"p1","option":3,"text":"teal 2"}`, 200)
			if s := strings.Join(sent, " "); s != tc.sent {
				t.Errorf("sent %s, want %s", s, tc.sent)
			}
			if tc.want != "" {
				wantJSON(t, got, tc.want)
			} else if s := js(got); !strings.Contains(s, `"code":"bad_answer"`) || !strings.Contains(s, "nothing was typed") {
				t.Errorf("answer %s", s)
			}
		})
	}
}

func TestB88Task(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	f.stops = true
	f.follower["t1"] = "main"
	var prompted string
	f.calls["agent.prompt"] = func(p *jsonx.Object) (any, *jsonx.Object) { prompted = js(p); return map[string]any{}, nil }
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"agent":"gemini"}`, 400), `{"error":{"code":"bad_request","message":"agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p2","text":"go"}`, 200), `{"error":{"code":"busy","message":"p2 is in the middle of a turn, so it can't take a task now. To only show the user where it is, run `+"`alma herdr card --pane p2`"+` (its card, nothing sent); to hand work over, wait until it is free, pick a free chat or open a new one"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"  "}`, 200), `{"error":{"code":"bad_request","message":"the task is empty"}}`)
	f.attach = jsonx.NewObject()
	f.attach.Set("has", true)
	a, _ := jsonx.Parse([]byte(`[{"path":"/u/a.png","mediaType":"image/png","size":2048}]`))
	f.attach.Set("attachments", a)
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"fix it","thread_id":"t1","message_id":"m1"}`, 200)
	wantJSON(t, got, `{"result":{"pane_id":"p1","tab_id":"t1","workspace_id":"w1","workspace":"Alma","agent":"claude","reused":true,"cwd":"/u/alma"},`+
		`"line":"Herdr chat continued: p1 [claude] in \"Alma\"","followed":true}`)
	if js(f.argsOf("attachments")) != `{"thread":"t1","message":"m1"}` {
		t.Fatal(js(f.argsOf("attachments")))
	}
	if !strings.Contains(prompted, `"text":"fix it\n\n`) || !strings.Contains(prompted, "/u/a.png") {
		t.Fatalf("prompt %s", prompted)
	}
	if w := f.argsOf("watch"); !strings.HasPrefix(js(w), `{"watch":{"paneId":"p1","threadId":"main","task":"fix it`) {
		t.Fatal(js(w))
	}
	f.attach = nil
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go","thread_id":"t2"}`, 200)
	if js(got.Val("notFollowed")) != `{"code":"not_followed","message":"only the personal agent's conversations follow herdr chats (this is t2)"}` || got.Val("followed") != false {
		t.Fatal(js(got))
	}
	// A failed write after the snapshot: 502, never Node a second time.
	f.fail["call agent.prompt"] = errors.New("node: 500")
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 502), `{"error":{"code":"herdr_unavailable","message":"Alma's server could not reach herdr"}}`)
	f.fail["call agent.prompt"] = dialErr
	wantDefer(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`)
	f.fail = map[string]error{}
	wantDefer(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go","title":"`+strings.Repeat("a", 59)+`😀"}`)
	f.snap = map[string]any{"panes": 3}
	wantDefer(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`)
}

// A herdr before 0.7.5 has no agent.prompt ("unknown variant"): the task
// is pasted in and Enter pressed, as for an agent herdr never saw ready.
func TestB88TaskOldHerdrPastes(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return nil, rpcE("invalid_request", "invalid request: unknown variant `agent.prompt`, expected one of `ping`, `agent.send`")
	}
	var texts, keys []string
	f.calls["pane.send_text"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		texts = append(texts, p.Val("text").(string))
		return nil, nil
	}
	f.calls["pane.send_keys"] = func(p *jsonx.Object) (any, *jsonx.Object) { keys = append(keys, js(p.Val("keys"))); return nil, nil }
	reg, _ := hubReg(f)
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if got.Val("error") != nil {
		t.Fatal(js(got))
	}
	if strings.Join(texts, "|") != "\x1b[200~go\x1b[201~" || strings.Join(keys, " ") != `["enter"]` {
		t.Fatalf("texts %q keys %v", texts, keys)
	}
}

func TestB88Restart(t *testing.T) {
	f := newHub()
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":3}`, 400), `{"error":{"code":"bad_request","message":"expected {pane_id, then_prompt?}"}}`)
	f.fail["call pane.get"] = dialErr
	wantDefer(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"p1"}`)
	delete(f.fail, "call pane.get")
	f.calls["pane.get"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, rpcE("pane_not_found", "no pane p1") }
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"p1"}`, 200), `{"error":{"code":"pane_not_found","message":"no pane p1"}}`)
	// Node's svc.restarting holds the pane for the run (noteAgentExits).
	if !strings.HasSuffix(f.ops(), "restarting,call pane.get,restarting,kick") {
		t.Fatal(f.ops())
	}
	var marks []string
	f.mu.Lock()
	for i, k := range f.log {
		if k == "restarting" {
			marks = append(marks, js(f.args[i]))
		}
	}
	f.mu.Unlock()
	if n := len(marks); n < 2 || marks[n-2] != `{"pane":"p1","on":true}` || marks[n-1] != `{"pane":"p1","on":false}` {
		t.Fatalf("restarting %v", marks)
	}
}

func TestB88RestartRuns(t *testing.T) {
	f := newHub()
	gets, procs := 0, 0
	f.calls["pane.get"] = func(*jsonx.Object) (any, *jsonx.Object) {
		gets++
		switch gets {
		case 1:
			return map[string]any{"pane": map[string]any{"agent": "claude", "agent_session": map[string]any{"agent": "claude", "value": "s1"}, "foreground_cwd": "/u/alma"}}, nil
		case 2:
			return map[string]any{"pane": map[string]any{"agent": nil, "foreground_cwd": "/u"}}, nil
		}
		return map[string]any{"pane": map[string]any{"agent": "claude", "agent_session": map[string]any{"agent": "claude", "value": "s2"}}}, nil
	}
	f.calls["pane.process_info"] = func(*jsonx.Object) (any, *jsonx.Object) {
		procs++
		if procs == 1 {
			return map[string]any{"process_info": map[string]any{"shell_pid": 50.0, "foreground_process_group_id": 100.0,
				"foreground_processes": []any{map[string]any{"pid": 100.0, "argv": []any{"claude", "--model", "opus", "-r", "s0"}, "cwd": "/u/alma"}}}}, nil
		}
		return map[string]any{"process_info": map[string]any{"shell_pid": 50.0, "foreground_process_group_id": 50.0, "foreground_processes": []any{}}}, nil
	}
	var keys, texts []string
	f.calls["pane.send_keys"] = func(p *jsonx.Object) (any, *jsonx.Object) { keys = append(keys, js(p.Val("keys"))); return nil, nil }
	f.calls["pane.send_text"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		texts = append(texts, p.Val("text").(string))
		return nil, nil
	}
	var start, prompt string
	f.calls["agent.start"] = func(p *jsonx.Object) (any, *jsonx.Object) { start = js(p); return map[string]any{}, nil }
	f.calls["agent.prompt"] = func(p *jsonx.Object) (any, *jsonx.Object) { prompt = js(p); return map[string]any{}, nil }
	reg, _ := hubReg(f)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"p1","then_prompt":" go on "}`, 200), `{"result":{"session_id":"s2"}}`)
	if strings.Join(keys, " ") != `["esc"] ["ctrl+c"] ["ctrl+c"] ["enter"]` {
		t.Fatalf("keys %v", keys)
	}
	if strings.Join(texts, "|") != `cd -- '/u/alma'` {
		t.Fatalf("texts %q", texts)
	}
	if start != `{"name":"claude-1a2b3c4d","kind":"claude","pane_id":"p1","args":["--model","opus","--resume","s1"],"timeout_ms":60000}` {
		t.Fatalf("start %s", start)
	}
	if prompt != `{"target":"claude-1a2b3c4d","text":" go on "}` {
		t.Fatalf("prompt %s", prompt)
	}
}

// A pasted task the agent didn't start on (Herdr Core's started: false, an
// Enter swallowed into a long paste on Windows) gets Enter again until it
// starts; one it never starts on is an error, not a started chat (Discord: lwaay).
func TestB88TaskConfirmsStart(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"status": "idle", "turn": 0, "started": false}, nil
	}
	enters := 0
	working := 2
	f.calls["pane.send_keys"] = func(*jsonx.Object) (any, *jsonx.Object) {
		enters++
		if enters == working {
			v, _ := jsonx.Parse([]byte(strings.Replace(js(testSnap()), `"agent_status":"idle"`, `"agent_status":"working"`, 1)))
			f.snap = v
		}
		return map[string]any{"ok": true}, nil
	}
	reg, _ := hubReg(f)
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if got.Val("result") == nil || enters != 2 {
		t.Fatalf("enters %d, %s", enters, js(got))
	}
	f.snap, enters, working = testSnap(), 0, 0
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if e, _ := jsonx.AsObject(got.Val("error")); e == nil || e.Val("code") != "not_started" || enters != submitRetries {
		t.Fatalf("enters %d, %s", enters, js(got))
	}
	f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"started": true}, nil }
	enters = 0
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if enters != 0 {
		t.Fatal(enters)
	}
}

// A new chat whose start fails with only a shell left in its pane closes
// the tab it opened, instead of leaving one more empty "Tab N" in the
// agents list (Discord: xiaoyumuxi); one in a tab with another pane stays.
func TestB88TaskDropsBlankTab(t *testing.T) {
	f := newHub()
	withPane := func(extra string) {
		v, _ := jsonx.Parse([]byte(strings.Replace(js(testSnap()), `"agent_status":"working","cwd":"/u/alma"}`,
			`"agent_status":"working","cwd":"/u/alma"},{"pane_id":"p9","tab_id":"t9","workspace_id":"w1","cwd":"/u/alma"}`+extra, 1)))
		f.snap = v
	}
	f.snap = testSnap()
	extra := ""
	f.calls["tab.create"] = func(*jsonx.Object) (any, *jsonx.Object) {
		withPane(extra)
		return map[string]any{"tab": map[string]any{"tab_id": "t9"}, "root_pane": map[string]any{"pane_id": "p9"}}, nil
	}
	f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"status": "idle", "turn": 0, "started": false}, nil
	}
	ok := func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"ok": true}, nil }
	for _, m := range []string{"agent.start", "tab.close", "tab.rename", "pane.send_keys", "pane.send_text"} {
		f.calls[m] = ok
	}
	f.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"read": map[string]any{"text": ""}}, nil
	}
	reg, _ := hubReg(f)
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"workspace":"Alma","text":"go"}`, 200)
	if e, _ := jsonx.AsObject(got.Val("error")); e == nil || e.Val("code") != "not_started" {
		t.Fatal(js(got))
	}
	if a := f.argsOf("call tab.close"); a == nil || !strings.Contains(js(a), `"params":{"tab_id":"t9"}`) {
		t.Fatalf("tab.close %s", js(a))
	}
	f.log, f.args = nil, nil
	f.snap = testSnap()
	extra = `,{"pane_id":"p10","tab_id":"t9","workspace_id":"w1"}`
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"workspace":"Alma","text":"go"}`, 200)
	if a := f.argsOf("call tab.close"); a != nil {
		t.Fatalf("closed a tab with another pane: %s", js(a))
	}
}

// A task in a worktree of its own (a board's card) is a tab of the
// repository's workspace; one opened for it loses its first, empty tab.
func TestTaskInItsOwnWorktree(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	fresh := t.TempDir()
	var tabs []string
	f.calls["tab.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		tabs = append(tabs, js(p))
		r := map[string]any{"tab": map[string]any{"tab_id": "t9"}, "root_pane": map[string]any{"pane_id": "p9"}}
		if p.Has("worktree") {
			r["worktree"] = map[string]any{"path": "/wt/red-fox", "branch": "red-fox"}
		}
		return r, nil
	}
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		if p.Has("worktree") {
			t.Errorf("the workspace is in the worktree: %s", js(p))
		}
		v, _ := jsonx.Parse([]byte(strings.Replace(js(testSnap()), `"agent_status":"working","cwd":"/u/alma"}`,
			`"agent_status":"working","cwd":"/u/alma"},{"pane_id":"p8","tab_id":"t8","workspace_id":"w8","cwd":`+js(fresh)+`}`, 1)))
		f.snap = v
		return map[string]any{"workspace": map[string]any{"workspace_id": "w8"}, "root_pane": map[string]any{"pane_id": "p8"}}, nil
	}
	f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"started": true}, nil }
	for _, m := range []string{"agent.start", "tab.close", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"ok": true}, nil }
	}
	reg, _ := hubReg(f)
	task := func(body string) *jsonx.Object {
		r := routetest.Obj(t, reg, "POST", "/api/herdr/task", body, 200)
		if r.Has("error") {
			t.Fatalf("%s: %s", body, js(r))
		}
		return objOf(r.Val("result"))
	}
	got := task(`{"workspace":"Alma","text":"go","worktree":true}`)
	if got.Val("branch") != "red-fox" || got.Val("cwd") != "/wt/red-fox" || len(tabs) != 1 || !strings.Contains(tabs[0], `"worktree":{"once":true}`) {
		t.Fatalf("%s\n%v", js(got), tabs)
	}
	if a := f.argsOf("call tab.close"); a != nil {
		t.Fatalf("closed %s", js(a))
	}
	got = task(`{"cwd":` + js(fresh) + `,"text":"go","new_workspace":true,"worktree":true}`)
	if got.Val("pane_id") != "p9" || got.Val("workspace_id") != "w8" || got.Val("branch") != "red-fox" || len(tabs) != 2 || !strings.Contains(tabs[1], `"workspace_id":"w8"`) {
		t.Fatalf("%s\n%v", js(got), tabs)
	}
	if a := f.argsOf("call tab.close"); a == nil || !strings.Contains(js(a), `"tab_id":"t8"`) {
		t.Fatalf("the blank tab: %s", js(a))
	}
}

func TestFindWorkspaceWslAndWindows(t *testing.T) {
	all := []workspaceSummary{
		{id: "hc:sp1", label: "proj", folder: `\\wsl.localhost\Ubuntu\home\joe\proj`},
		{id: "hc:sp2", label: "posix-ws", folder: "/home/joe/other"},
		{id: "hc:sp3", label: "win-app", folder: `C:\Users\joe\app`},
		{id: "hc:sp4", label: "debian-proj", folder: `\\wsl.localhost\Debian\home\joe\deb`},
	}
	cases := []struct {
		query string
		want  string
	}{
		{"/home/joe/proj", "hc:sp1"},
		{"/home/joe/proj/sub/dir", "hc:sp1"},
		{`\\wsl$\Ubuntu\home\joe\proj`, "hc:sp1"},
		{`\\wsl.localhost\Ubuntu\home\joe\proj\`, "hc:sp1"},
		{`\\wsl.localhost\Ubuntu\home\joe\other`, "hc:sp2"},
		{`\\wsl$\Ubuntu\home\joe\other\sub`, "hc:sp2"},
		{"C:/Users/joe/app", "hc:sp3"},
		{`C:\Users\joe\app\src`, "hc:sp3"},
		// Different WSL distros must not cross-match each other.
		{`\\wsl.localhost\Ubuntu\home\joe\deb`, ""},
	}
	for _, tc := range cases {
		ws, ok := findWorkspace(all, tc.query)
		if !ok {
			t.Fatalf("findWorkspace(%q) deferred", tc.query)
		}
		got := ""
		if ws != nil {
			got = ws.id
		}
		if got != tc.want {
			t.Errorf("findWorkspace(%q) = %q, want %q", tc.query, got, tc.want)
		}
	}
	if got := baseLabel(`\\wsl.localhost\Ubuntu\home\joe\proj\`); got != "proj" {
		t.Errorf("baseLabel UNC = %q, want proj", got)
	}
	if got := baseLabel(`C:\Users\joe\my-app`); got != "my-app" {
		t.Errorf("baseLabel Windows = %q, want my-app", got)
	}
}

func TestTaskWslCodexNoDaemonAndCoreStartError(t *testing.T) {
	// 1. Host codexNoDaemon must not inject --no-daemon on WSL/remote panes, but must on local panes.
	orig := codexNoDaemon
	codexNoDaemon = func() bool { return true }
	defer func() { codexNoDaemon = orig }()
	origIsDir := isDir
	isDir = func(string) bool { return true }
	defer func() { isDir = origIsDir }()

	runStart := func(paneID string, startErr *jsonx.Object) (*jsonx.Object, []string, *jsonx.Object) {
		f := newHub()
		f.snap = map[string]any{
			"workspaces": []any{map[string]any{"workspace_id": "hc:sp1", "label": "proj", "folder": `\\wsl.localhost\Ubuntu\home\joe\proj`}},
			"tabs":       []any{},
			"panes":      []any{},
		}
		var startParams *jsonx.Object
		var called []string
		f.calls["tab.create"] = func(*jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "tab.create")
			f.snap = map[string]any{
				"workspaces": []any{map[string]any{"workspace_id": "hc:sp1", "label": "proj", "folder": `\\wsl.localhost\Ubuntu\home\joe\proj`}},
				"tabs":       []any{map[string]any{"tab_id": "hc:tb1", "workspace_id": "hc:sp1"}},
				"panes":      []any{map[string]any{"pane_id": paneID, "tab_id": "hc:tb1", "workspace_id": "hc:sp1", "cwd": "/home/joe/proj"}},
			}
			return map[string]any{"tab": map[string]any{"tab_id": "hc:tb1"}, "root_pane": map[string]any{"pane_id": paneID}}, nil
		}
		f.calls["agent.start"] = func(p *jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "agent.start")
			startParams = p
			if startErr != nil {
				return nil, startErr
			}
			return map[string]any{"agent": map[string]any{"name": p.Val("name"), "pane_id": paneID}}, nil
		}
		f.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "agent.prompt")
			return map[string]any{"started": true}, nil
		}
		f.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) {
			return map[string]any{"read": map[string]any{"text": ""}}, nil
		}
		f.calls["pane.send_text"] = func(*jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "pane.send_text")
			return map[string]any{"ok": true}, nil
		}
		f.calls["pane.send_keys"] = func(*jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "pane.send_keys")
			return map[string]any{"ok": true}, nil
		}
		f.calls["tab.close"] = func(*jsonx.Object) (any, *jsonx.Object) {
			called = append(called, "tab.close")
			return map[string]any{"ok": true}, nil
		}
		reg, _ := hubReg(f)
		got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/home/joe/proj","agent":"codex","text":"run tests"}`, 200)
		return startParams, called, got
	}

	wslArgs, _, gotWsl := runStart("hc:wsl-ubuntu/t1", nil)
	if gotWsl.Val("error") != nil {
		t.Fatalf("unexpected error on wsl codex start: %s", js(gotWsl))
	}
	if wslArgs.Val("args") != nil {
		t.Fatalf("expected no host --no-daemon on WSL pane, got args=%s", js(wslArgs.Val("args")))
	}

	herdrtranscript.ForgetCodexPrompts()
	defer herdrtranscript.ForgetCodexPrompts()
	localArgs, _, gotLocal := runStart("hc:t1", nil)
	if gotLocal.Val("error") != nil {
		t.Fatalf("unexpected error on local codex start: %s", js(gotLocal))
	}
	// Its first message is noted for the pane, so the thread it begins is
	// its own with other Codex panes in the folder and no process to say
	// whose is whose, as on Windows (X: @lingran7031).
	if !herdrtranscript.CodexPromptNoted("t1") {
		t.Fatal("a Codex task start did not note its first message for the session finder")
	}
	if js(localArgs.Val("args")) != `["--no-daemon"]` {
		t.Fatalf("expected --no-daemon on local pane, got %s", js(localArgs.Val("args")))
	}

	// 2. Real agent.start failure on Herdr Core pane must propagate and drop the blank tab without raw shell paste.
	_, calledErr, gotErr := runStart("hc:wsl-ubuntu/t2", rpcE("agent_not_found", "codex isn't installed there"))
	if e, _ := jsonx.AsObject(gotErr.Val("error")); e == nil || e.Val("code") != "agent_not_found" {
		t.Fatalf("expected agent_not_found error, got %s", js(gotErr))
	}
	for _, m := range calledErr {
		if m == "pane.send_text" || m == "pane.send_keys" || m == "agent.prompt" {
			t.Fatalf("must not fall back to raw shell paste on hc: agent.start failure; calls=%v", calledErr)
		}
	}
	if !strings.Contains(strings.Join(calledErr, ","), "tab.close") {
		t.Fatalf("expected dropBlank to close empty tab on failure; calls=%v", calledErr)
	}

	// 3. workspace.create label splits on backslashes too.
	f3 := newHub()
	f3.snap = map[string]any{"workspaces": []any{}, "tabs": []any{}, "panes": []any{}}
	var createdLabel string
	f3.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		createdLabel, _ = p.Val("label").(string)
		return map[string]any{"workspace": map[string]any{"workspace_id": "hc:sp9"}, "root_pane": map[string]any{"pane_id": "hc:wsl-ubuntu/t9"}}, nil
	}
	f3.calls["agent.start"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"ok": true}, nil }
	f3.calls["agent.prompt"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"started": true}, nil }
	f3.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"read": map[string]any{"text": ""}}, nil }
	reg3, _ := hubReg(f3)
	got3 := routetest.Obj(t, reg3, "POST", "/api/herdr/task", `{"cwd":"\\\\wsl.localhost\\Ubuntu\\home\\joe\\my-proj\\","agent":"claude","text":"hi","new_workspace":true}`, 200)
	if got3.Val("error") != nil {
		t.Fatalf("workspace.create failed: %s", js(got3))
	}
	if createdLabel != "my-proj" {
		t.Fatalf("workspace.create label = %q, want my-proj", createdLabel)
	}
}

// TestCodexOpensItsSessionOnce: `codex --no-daemon resume <id>` woke as
// `codex --no-daemon resume resume <id>`, which finds no session and leaves
// a bare shell (X: @Xiao_mig). Flags an earlier Alma saved that way open
// the session too.
func TestCodexOpensItsSessionOnce(t *testing.T) {
	argv := []string{"codex", "--no-daemon"}
	for round := range 3 {
		argv = append([]string{"codex"}, resumeArgs("codex", keptFlags("codex", argv), "s1")...)
		if got := strings.Join(argv, " "); got != "codex --no-daemon resume s1" {
			t.Fatalf("start %d: %s", round+2, got)
		}
	}
	for _, c := range []struct{ saved, want string }{
		{"--no-daemon resume", "--no-daemon resume s1"},
		{"--approve-for-me --add-dir /a resume", "--approve-for-me resume s1"},
		{"--brand-new fork", "--brand-new resume s1"},
		{"", "resume s1"},
	} {
		if got := strings.Join(resumeArgs("codex", strings.Fields(c.saved), "s1"), " "); got != c.want {
			t.Errorf("saved %q: %s, want %s", c.saved, got, c.want)
		}
	}
}
