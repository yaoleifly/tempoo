package herdr

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const (
	cbFirst  = "11111111-1111-4111-8111-111111111111"
	cbSecond = "22222222-2222-4222-8222-222222222222"
)

func cbLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "herdrtranscript", "testdata", "codebuddy", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestCodeBuddyEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:53335":         "http://127.0.0.1:53335",
		"http://127.0.0.1:53335/x?y=1":   "http://127.0.0.1:53335",
		"http://[::1]:80":                "http://[::1]:80",
		"http://127.0.0.1":               "",
		"https://127.0.0.1:53335":        "",
		"http://me:secret@127.0.0.1:533": "",
		"http://192.168.1.9:53335":       "",
		"http://localhost:53335":         "",
		"http://127.0.0.1.evil.test:80":  "",
		"file:///etc/passwd":             "",
		"":                               "",
	} {
		if got := codeBuddyEndpoint(in); got != want {
			t.Errorf("codeBuddyEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAskCodeBuddy(t *testing.T) {
	body, code := `{"data":{"status":"ok","busy":true,"activeSessionId":"`+cbSecond+`","runStatus":"model_streaming"}}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			t.Error("followed a redirect")
		}
		if r.Method != "GET" || r.URL.Path != "/api/v1/status" || r.Header.Get("X-CodeBuddy-Request") != "1" {
			w.WriteHeader(403)
			return
		}
		if code == 302 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	if st, ok := AskCodeBuddy(context.Background(), srv.URL); !ok || st != (CodeBuddyStatus{SessionID: cbSecond, Run: "model_streaming"}) {
		t.Fatalf("status = %+v %v", st, ok)
	}
	body = `{"data":{"activeSessionId":"../../etc","runStatus":"idle"}}`
	if st, ok := AskCodeBuddy(context.Background(), srv.URL); !ok || st != (CodeBuddyStatus{Run: "idle"}) {
		t.Fatalf("a session that is a path = %+v %v", st, ok)
	}
	for _, c := range []struct {
		code int
		body string
	}{{401, "{}"}, {302, body}, {200, "<html>"}, {200, "{}"}} {
		code, body = c.code, c.body
		if st, ok := AskCodeBuddy(context.Background(), srv.URL); ok {
			t.Fatalf("%d %s = %+v", c.code, c.body, st)
		}
	}
}

func TestCodeBuddyTurn(t *testing.T) {
	upTo := func(lines []string, mark string) []string {
		for i, l := range lines {
			if strings.Contains(l, mark) {
				return lines[:i+1]
			}
		}
		t.Fatalf("no line with %s", mark)
		return nil
	}
	question := cbLines(t, "question")
	for _, c := range []struct {
		name  string
		lines []string
		state string
		asks  bool
	}{
		{"a question waiting", upTo(question, `"type":"function_call"`), "working", true},
		{"a question answered", upTo(question, `"type":"function_call_result"`), "working", false},
		{"its turn over", upTo(question, `"turn-metrics"`), "done", false},
		{"a turn with tools", cbLines(t, "tools"), "done", false},
		{"a tool declined", cbLines(t, "declined"), "done", false},
		{"stopped", cbLines(t, "stopped"), "done", false},
	} {
		got := CodeBuddyTurn(c.lines)
		if got == nil || got.State != c.state || got.Asks != c.asks {
			t.Errorf("%s = %+v, want %s asks=%v", c.name, got, c.state, c.asks)
		}
	}
	if got := CodeBuddyTurn(nil); got != nil {
		t.Errorf("no lines = %+v", got)
	}
}

// cbRig is a CodeBuddy in one terminal: its folder, its answers and a clock.
type cbRig struct {
	t      *testing.T
	home   string
	now    float64
	cb     *CoreCodeBuddy
	asked  int
	say    *CodeBuddyStatus // nil: no answer
	screen string
	read   []string // screens asked for
	src    *CoreSessions
	st     *CoreStatus
}

func newCBRig(t *testing.T) *cbRig {
	r := &cbRig{t: t, home: t.TempDir(), now: 1_800_000_000_000}
	now := func() float64 { return r.now }
	r.cb = NewCoreCodeBuddy(filepath.Join(r.home, ".codebuddy"), now)
	r.cb.PidOf = pidOrFg
	r.cb.Ask = func(pid int, endpoint string) { r.asked++ }
	label := func(string, *jsonx.Object) {}
	cc := NewCoreClaude(CoreClaudeDeps{
		Home:         r.home,
		ConfigDirs:   func() []string { return nil },
		AskProcesses: func() {},
		ReadScreen:   func(string) {},
		Label:        label,
		Alive:        func(int) bool { return true },
		Now:          now,
	})
	r.src = NewCoreSessions(CoreSessionsDeps{
		Home:         r.home,
		Claude:       cc,
		CodeBuddy:    r.cb,
		Codex:        csCodex{answer: func() any { return nil }, calls: &[]any{}},
		Machines:     func() []NamedMachine { return nil },
		ReadPiScreen: func(string) {},
		AskStart:     func(float64) {},
		Label:        label,
		PidAlive:     func(float64) bool { return true },
		Now:          now,
	})
	r.st = NewCoreStatus(CoreStatusDeps{
		Home:       r.home,
		Claude:     cc,
		Sessions:   r.src,
		CodeBuddy:  r.cb,
		ReadScreen: func(address string) { r.read = append(r.read, address) },
		CodexHomes: func() []string { return nil },
		Now:        now,
	})
	return r
}

func (r *cbRig) write(path, text string) string {
	r.t.Helper()
	path = filepath.Join(r.home, ".codebuddy", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return path
}

// look is what Alma shows of the terminal: a look that asks CodeBuddy, its
// answer, and the look after it.
func (r *cbRig) look() (state, kind, session string) {
	r.t.Helper()
	var term *jsonx.Object
	for range 2 {
		term = objOf(must1(jsonx.Parse([]byte(`{"address":"t1","pid":10,"foreground":{"pid":100,"argv":["node","/usr/local/bin/codebuddy"],"cwd":"/w/a"}}`))))
		r.st.InferStatus([]*jsonx.Object{term})
		for _, a := range r.read {
			r.st.ScreenRead(a, r.screen)
		}
		r.read = nil
		if r.say != nil {
			r.cb.Answer(100, "http://127.0.0.1:9", *r.say, true)
		} else {
			r.cb.Answer(100, "http://127.0.0.1:9", CodeBuddyStatus{}, false)
		}
	}
	if s := r.src.SessionOf(term, "codebuddy"); s != nil {
		session, _ = strAt(s, "value")
	}
	st := objOf(term.Val("status"))
	if st == nil {
		return "", "", session
	}
	state, _ = strAt(st, "state")
	kind, _ = strAt(st, "kind")
	return state, kind, session
}

func must1[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func (r *cbRig) want(what, state, kind, session string) {
	r.t.Helper()
	if s, k, id := r.look(); s != state || k != kind || id != session {
		r.t.Fatalf("%s: %q/%q in %q, want %q/%q in %q", what, s, k, id, state, kind, session)
	}
}

// cbTrustScreen is what CodeBuddy Code 2.192.0 asks in a folder it doesn't
// know, before it takes a message.
var cbTrustScreen = strings.Join([]string{
	"╭──────────────────────────────────────────────────────────────────────────────────────────────╮",
	"│ Do you trust the files in this folder?                                                       │",
	"│                                                                                              │",
	"│ /w/plain                                                                                     │",
	"│                                                                                              │",
	"│ CodeBuddy Code may read, write, or execute files contained in this directory. This can pose  │",
	"│ security risks, so only use files and bash commands from trusted sources.                    │",
	"│                                                                                              │",
	"│ Learn more ( https://www.codebuddy.ai/docs/cli )                                             │",
	"│                                                                                              │",
	"│   > 1. Trust folder only (plain)                                                             │",
	"│     2. Trust parent folder (w/**)                                                            │",
	"│     3. Trust folder and all subdirectories (plain/**)                                        │",
	"│     4. No, exit (escape)                                                                     │",
	"│                                                                                              │",
	"│ Enter to confirm · Esc to exit                                                               │",
	"│                                                                                              │",
	"╰──────────────────────────────────────────────────────────────────────────────────────────────╯",
}, "\n")

func TestCodeBuddyTrustScreen(t *testing.T) {
	if q := trustPrompt(cbTrustScreen); !strings.HasPrefix(q, "Do you trust the files in this folder?") {
		t.Errorf("trustPrompt: %q", q)
	}
	if n := trustYes(cbTrustScreen); n != 1 {
		t.Errorf("trustYes: %d, want 1, this folder only", n)
	}
	if !WaitsOnPerson(cbTrustScreen) {
		t.Error("not seen to wait on the person")
	}
}

// Before its first session a CodeBuddy goes by its process.
func TestCodeBuddyStarting(t *testing.T) {
	r := newCBRig(t)
	r.write("sessions/100.json", `{"pid":100,"sessionId":"interactive-100","cwd":"/w/a","endpoint":"http://127.0.0.1:9"}`)
	r.want("starting", "", "", "")
	r.screen = cbTrustScreen
	r.now += 2_000
	r.want("asking to trust the folder", "blocked", "", "")
}

func TestCoreCodeBuddyStatus(t *testing.T) {
	r := newCBRig(t)
	r.write("sessions/100.json", `{"pid":100,"sessionId":"`+cbFirst+`","cwd":"/w/a","endpoint":"http://127.0.0.1:9"}`)
	r.say = &CodeBuddyStatus{SessionID: cbFirst, Run: "idle"}
	r.want("at its prompt, nothing said", "idle", "", cbFirst)
	// Its session's file is there, empty, before the first screen is answered.
	file := "projects/w-a/" + cbFirst + ".jsonl"
	r.write(file, "")
	r.want("at its prompt, its file still empty", "idle", "", cbFirst)
	r.screen = cbTrustScreen
	r.now += 2_000
	r.want("asking to trust the folder", "blocked", "", cbFirst)
	r.screen = "> "

	question := cbLines(t, "question")
	call := slices.IndexFunc(question, func(l string) bool { return strings.Contains(l, `"type":"function_call"`) })
	end := slices.IndexFunc(question, func(l string) bool { return strings.Contains(l, `"turn-metrics"`) })
	r.write(file, question[0]+"\n")
	r.say.Run = "model_requesting"
	r.now += 2_000
	r.want("a message sent", "working", "", cbFirst)
	r.write(file, strings.Join(question[:call+1], "\n")+"\n")
	r.now += 2_000
	r.want("a question asked", "blocked", "ask", cbFirst)
	r.say.Run = "waiting_for_permission"
	r.now += 2_000
	r.want("waiting for a yes", "blocked", "ask", cbFirst)
	r.write(file, strings.Join(question[:end+1], "\n")+"\n")
	r.say.Run = "idle"
	r.now += 2_000
	r.want("its turn over", "done", "", cbFirst)

	// /clear: another session at once, its file not there yet.
	r.say.SessionID = cbSecond
	r.now += 2_000
	r.want("cleared", "idle", "", cbSecond)
	r.write("projects/w-a/"+cbSecond+".jsonl", question[0]+"\n")
	r.say.Run = "model_streaming"
	r.now += 2_000
	r.want("a message in the new one", "working", "", cbSecond)
}

// One that doesn't answer (a password set on it) is read from its file.
func TestCoreCodeBuddyWithoutAnswers(t *testing.T) {
	r := newCBRig(t)
	r.write("sessions/100.json", `{"pid":100,"sessionId":"`+cbFirst+`","cwd":"/w/a","endpoint":"http://127.0.0.1:9"}`)
	question := cbLines(t, "question")
	end := slices.IndexFunc(question, func(l string) bool { return strings.Contains(l, `"turn-metrics"`) })
	file := "projects/w-a/" + cbFirst + ".jsonl"
	r.write(file, question[0]+"\n")
	r.want("a message sent", "working", "", cbFirst)
	r.write(file, strings.Join(question[:end+1], "\n")+"\n")
	r.now += 2_000
	r.want("its turn over", "done", "", cbFirst)
	if r.asked != 1 {
		t.Errorf("asked %d times in 2 s after no answer, want 1", r.asked)
	}
	r.now += codeBuddyRetryEvery
	r.want("still over", "done", "", cbFirst)
	if r.asked != 2 {
		t.Errorf("asked %d times, want 2", r.asked)
	}
	// Not CodeBuddy's: another machine's address is never asked.
	r.write("sessions/100.json", `{"pid":100,"sessionId":"`+cbFirst+`","cwd":"/w/a","endpoint":"http://10.0.0.9:9000"}`)
	later := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(r.home, ".codebuddy/sessions/100.json"), later, later)
	r.now += codeBuddyRetryEvery
	r.want("an endpoint elsewhere", "done", "", cbFirst)
	if r.asked != 2 {
		t.Errorf("asked an endpoint on another machine")
	}
}

func TestTranscriptForCodeBuddy(t *testing.T) {
	home, cwd := t.TempDir(), "/w/a"
	t.Setenv("TMPDIR", t.TempDir())
	if got := tfLookup(home, tfPane("codebuddy", "id", cbFirst, cwd), "").For("w1:p1"); got.Code != "transcript_not_found" {
		t.Fatalf("no file = %+v", got)
	}
	src := filepath.Join(home, ".codebuddy", "projects", "w-a", cbFirst+".jsonl")
	os.MkdirAll(filepath.Dir(src), 0o755)
	os.WriteFile(src, []byte(strings.Join(cbLines(t, "tools"), "\n")+"\n"), 0o600)
	l := tfLookup(home, tfPane("codebuddy", "id", cbFirst, cwd), "")
	got := l.For("w1:p1")
	if got.Code != "" || got.Format != herdrtranscript.CodeBuddy || got.SessionID != cbFirst || got.Path == src {
		t.Fatalf("for the pane = %+v", got)
	}
	if b, err := os.ReadFile(got.Path); err != nil || len(b) == 0 {
		t.Fatalf("the copy: %d bytes, %v", len(b), err)
	}
	if by := l.ForSession("codebuddy", cbFirst, cwd); by.Path != got.Path || by.Format != herdrtranscript.CodeBuddy {
		t.Fatalf("for the session = %+v", by)
	}
	if by := l.ForSession("codebuddy", "../../x", cwd); by.Code == "" {
		t.Fatalf("a session that is a path = %+v", by)
	}
}

func TestCodeBuddyListedModels(t *testing.T) {
	help := "Usage: codebuddy|cbc [options] [command] [prompt]\n\nOptions:\n  -m, --max-turns <n>   turns\n" +
		"  --model <model>                  Model for the current session. Please\n                                   provide the model ID. Currently supported: (default-model,\n                                   gpt-5.6-sol, custom-local:fake-1)\n  --effort <level>  x\n"
	ids := []string{}
	for _, m := range CodeBuddyListedModels(help) {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"default-model", "gpt-5.6-sol", "custom-local:fake-1"}) {
		t.Errorf("models = %q", ids)
	}
	// Signed out it names none; another option's list isn't the models'.
	signedOut := "  --model <model>    Model for the current session.\n  --agent <a>   Currently supported: (x, y)\n"
	if got := CodeBuddyListedModels(signedOut); len(got) != 0 {
		t.Errorf("signed out = %+v", got)
	}
}

// CodeBuddy stops only when Esc is pressed twice in a row: one Esc from Alma
// is sent twice to a CodeBuddy at work, once to an idle one, and other keys and
// other agents stay as they are.
func TestStopsCodeBuddyWithTwoEscs(t *testing.T) {
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	for _, c := range []struct {
		name, argv, state, key string
		want                   int
	}{
		{"codebuddy at work", "codebuddy", "working", "esc", 2},
		{"codebuddy idle", "codebuddy", "idle", "esc", 1},
		{"another key", "codebuddy", "working", "enter", 1},
		{"claude at work", "claude", "working", "esc", 1},
	} {
		hc := &ccall2HC{
			terminals: []any{obj("address", "t1", "cols", 100.0, "rows", 30.0, "foreground", obj("name", c.argv, "argv", []any{c.argv}))},
			screens:   obj("t1", []any{""}),
			gets:      map[string]int{},
		}
		src := NewCoreSource(hc, CoreSourceOptions{Home: t.TempDir(), Sleep: func(int) {}})
		src.Status.mu.Lock()
		src.Status.turns = map[string]*statusTurn{"t1": {state: c.state}}
		src.Status.mu.Unlock()
		if _, err := src.Call("pane.send_keys", obj("pane_id", "hc:t1", "keys", keysOf(c.key)), time.Second); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sent := 0
		for _, call := range hc.calls {
			if js(call.([]any)[0]) == `"keys"` {
				sent++
			}
		}
		if sent != c.want {
			t.Errorf("%s: sent %d times, want %d: %s", c.name, sent, c.want, js(hc.calls))
		}
	}
}

// Restarting a CodeBuddy resumes its session with the flags it had.
func TestRestartCodeBuddyKeepsItsSession(t *testing.T) {
	f := newHub()
	gets, procs := 0, 0
	f.calls["pane.get"] = func(*jsonx.Object) (any, *jsonx.Object) {
		gets++
		if gets == 2 {
			return map[string]any{"pane": map[string]any{"agent": nil, "foreground_cwd": "/w/plain"}}, nil
		}
		return map[string]any{"pane": map[string]any{"agent": "codebuddy", "agent_session": map[string]any{"agent": "codebuddy", "kind": "id", "value": cbFirst}, "foreground_cwd": "/w/plain"}}, nil
	}
	f.calls["pane.process_info"] = func(*jsonx.Object) (any, *jsonx.Object) {
		procs++
		if procs == 1 {
			return map[string]any{"process_info": map[string]any{"shell_pid": 50.0, "foreground_process_group_id": 100.0,
				"foreground_processes": []any{map[string]any{"pid": 100.0, "argv": []any{"node", "/opt/bin/codebuddy", "--model", "m1", "-y", "--session-id", cbSecond}, "cwd": "/w/plain"}}}}, nil
		}
		return map[string]any{"process_info": map[string]any{"shell_pid": 50.0, "foreground_process_group_id": 50.0, "foreground_processes": []any{}}}, nil
	}
	f.calls["pane.send_keys"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, nil }
	f.calls["pane.send_text"] = f.calls["pane.send_keys"]
	var start *jsonx.Object
	f.calls["agent.start"] = func(p *jsonx.Object) (any, *jsonx.Object) { start = p; return map[string]any{}, nil }
	reg, _ := hubReg(f)
	got := routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"p1"}`, 200)
	wantJSON(t, got, `{"result":{"session_id":"`+cbFirst+`"}}`)
	if start == nil {
		t.Fatal("not started")
	}
	if kind, args := js(start.Val("kind")), js(start.Val("args")); kind != `"codebuddy"` || args != `["--model","m1","-y","--resume","`+cbFirst+`"]` {
		t.Fatalf("start %s %s", kind, args)
	}
}
