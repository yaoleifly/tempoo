package lead

// lead_test.go ports lead.test.ts (the parts that are not Node's turn
// gate): core, the service with a fake host, and the lead mode hook.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatalf("parse %s: %v", s, err)
	}
	return v.(*jsonx.Object)
}

// at walks a dotted path (object keys, array indexes).
func at(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case *jsonx.Object:
			v = x.Val(k)
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func js(v any) string { return string(jsonx.Marshal(v)) }

func expectAt(t *testing.T, v any, want map[string]any) {
	t.Helper()
	for k, w := range want {
		if got := at(v, k); fmt.Sprint(got) != fmt.Sprint(w) {
			t.Errorf("%s = %v, want %v (in %s)", k, got, w, js(v))
		}
	}
}

func status(err error) int {
	var le *Error
	if errors.As(err, &le) {
		return le.Status
	}
	return 0
}

// ── core ─────────────────────────────────────────────────────────

func TestParseRef(t *testing.T) {
	cases := map[any]string{
		"alma:t1":                      "alma t1  ",
		"alma://thread/t1":             "alma t1  ",
		"herdr:w2:p7":                  "herdr  w2:p7 ",
		"herdr:0123456789abcdef/hc:t3": "herdr  hc:t3 0123456789abcdef",
		"herdr:":                       "nil",
		"thread:x":                     "nil",
		3.0:                            "nil",
	}
	for in, want := range cases {
		p := ParseRef(in)
		got := "nil"
		if p != nil {
			got = p.Kind + " " + p.ThreadID + " " + p.Pane + " " + p.ComputerID
		}
		if got != want {
			t.Errorf("ParseRef(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestRemoteCwd(t *testing.T) {
	for _, c := range [][3]string{
		{"/Users/me/code/app", "/Users/me", "~/code/app"},
		{"/Users/me/code/app/", "/Users/me/", "~/code/app"},
		{"/Users/me", "/Users/me", "~"},
		{"/Users/meg/app", "/Users/me", "/Users/meg/app"},
		{"/opt/src", "/Users/me", "/opt/src"},
		{`C:\Users\Me\code\app`, `c:\users\me`, "~/code/app"},
		{"~/code/app", "/Users/me", "~/code/app"},
	} {
		if got := remoteCwd(c[0], c[1]); got != c[2] {
			t.Errorf("remoteCwd(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestStates(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{almaState("running", false, false, false), "starting"},
		{almaState("running", true, true, false), "needs_you"},
		{almaState("done", false, true, false), "done"},
		{herdrState(&herdrPane{"claude", "blocked"}, true, false), "needs_you"},
		{herdrState(&herdrPane{"claude", "done"}, true, true), "starting"},
		{herdrState(nil, true, false), "missing"},
	} {
		if c.got != c.want {
			t.Errorf("state %q, want %q", c.got, c.want)
		}
	}
}

func TestBashRefusal(t *testing.T) {
	for _, c := range []string{
		"alma lead status",
		"alma lead read #2 --limit 40 | tail -n 50",
		"alma lead spawn --agent codex 'Fix it' --file - <<'EOF'\nrm -rf / > x\nEOF",
		"alma lead wait 2>&1 | head",
	} {
		if why := BashRefusal(c); why != "" {
			t.Errorf("BashRefusal(%q) = %q, want allowed", c, why)
		}
	}
	for _, c := range []string{"rm -rf build", "echo hi > notes.md", "alma lead status; npm test", "echo $(touch x)", "sed -i s/a/b/ f", `alma run "make it"`} {
		if BashRefusal(c) == "" {
			t.Errorf("BashRefusal(%q) allowed, want refused", c)
		}
	}
}

func TestReportAndContext(t *testing.T) {
	reply := "All green."
	r := reportText([]reportItem{{n: 2, title: "Tests", agent: "codex", computer: "mac1", state: "done", lastReply: &reply}}, 1)
	for _, w := range []string{`#2 "Tests" (Codex on mac1) finished.`, "All green.", "1 other thread is still working."} {
		if !strings.Contains(r, w) {
			t.Errorf("report lacks %q:\n%s", w, r)
		}
	}
	c := leadContext("alma:l", "Ship it", "", []contextChild{{n: 1, title: "A", agent: "alma", state: "working"}})
	for _, w := range []string{"Goal: Ship it", "#1 A — Alma, working"} {
		if !strings.Contains(c, w) {
			t.Errorf("context lacks %q:\n%s", w, c)
		}
	}
	// One digest by who has to act, and nothing is done without evidence.
	b := childBrief("L", "alma:l", "T", "Do it.", 3, false)
	for _, x := range []struct{ in, want string }{
		{c, "one digest of all the threads"}, {c, "- Needs you:"}, {c, "- Finished:"}, {c, "- Running:"},
		{c, "what was run and what that showed"},
		// More work has to be worth it to the user, and stopping drops nothing they asked for (Been).
		{c, "hold it against the goal and the user's latest instructions"},
		{c, "never drops something the user asked for"},
		{r, "without saying what it ran and what that showed goes back"},
		{b, "what you checked, as each command or step you ran and what it showed"},
		{b, "its options and what each one leads to"},
	} {
		if !strings.Contains(x.in, x.want) {
			t.Errorf("lacks %q:\n%s", x.want, x.in)
		}
	}
}

func TestReportKeepsItsEnd(t *testing.T) {
	long := "Changed a.ts. " + strings.Repeat("x", 8_000) + " Checked: 42 passed."
	r := reportText([]reportItem{{n: 2, title: "Tests", agent: "codex", state: "done", lastReply: &long}}, 0)
	for _, w := range []string{"Changed a.ts.", "Checked: 42 passed."} {
		if !strings.Contains(r, w) {
			t.Errorf("report lacks %q", w)
		}
	}
	if len16(r) >= 4_000 {
		t.Errorf("report is %d long", len16(r))
	}
	if got := clipEnds(" short ", 100); got != "short" {
		t.Errorf("clipEnds = %q", got)
	}
	cut := clipEnds(strings.Repeat("😀", 400), 100)
	if len16(cut) > 100 || strings.ContainsRune(cut, '\uFFFD') {
		t.Errorf("clipEnds cut through a character: %q", cut)
	}
}

// ── fake host ────────────────────────────────────────────────────

type fakeThread struct {
	title, projectID, cwd, state string
	effort                       string
	reply                        *string
	messages                     []Message
}

type sentAlma struct{ threadID, text, from string }

type fake struct {
	mu           sync.Mutex
	threads      map[string]*fakeThread
	panes        []Pane
	sent            []sentAlma
	sentEfforts     []string
	nextSendSteered bool
	leadTurns       []sentAlma
	notices      []sentAlma
	herdrStarts  []*jsonx.Object
	sentRemote   []*jsonx.Object
	remoteAgents map[string]string // computerID -> raw JSON response for GET agents
	remoteGets   []string          // computerID + ":" + path
	computersFn  func() []ComputerState
	nextID       int
	leadBusy     bool
	leadErr      error
	orders       string
	summarizeFn  func(context.Context, string) (string, error)
}

func newFake() *fake { return &fake{threads: map[string]*fakeThread{}, nextID: 1} }

func strp(s string) *string { return &s }

func (f *fake) Thread(_ context.Context, id string) *Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.threads[id]
	if t == nil {
		return nil
	}
	return &Thread{ID: id, Title: t.title, ProjectID: t.projectID, Cwd: t.cwd, Effort: t.effort}
}

func (f *fake) CreateThread(_ context.Context, title, projectID, _, effort string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "t" + strconv.Itoa(f.nextID)
	f.threads[id] = &fakeThread{title: title, projectID: projectID, state: "idle", effort: effort}
	return id, nil
}

func (f *fake) SendAlma(_ context.Context, id, text, from, _, effort string) (int, any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentAlma{id, text, from})
	f.sentEfforts = append(f.sentEfforts, effort)
	t := f.threads[id]
	t.state = "running"
	t.messages = append(t.messages, Message{Role: "user", Text: text})
	o := jsonx.NewObject()
	o.Set("ok", true)
	if f.nextSendSteered {
		f.nextSendSteered = false
		o.Set("steered", true)
	}
	return 202, o
}

func (f *fake) AlmaStatus(_ context.Context, id string) *AlmaStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.threads[id]
	if t == nil {
		return nil
	}
	return &AlmaStatus{State: t.state, Reply: t.reply, Answered: t.reply != nil && *t.reply != ""}
}

func (f *fake) WaitsOnUser(context.Context, string) (bool, error) { return false, nil }

func (f *fake) AlmaMessages(_ context.Context, id string, _ int) []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.threads[id]
	if t == nil {
		return nil
	}
	return append([]Message{}, t.messages...)
}

func (f *fake) LeadTurn(_ context.Context, id, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.leadBusy {
		return "busy", nil
	}
	if f.leadErr != nil {
		return "", f.leadErr
	}
	f.leadTurns = append(f.leadTurns, sentAlma{threadID: id, text: text})
	return "started", nil
}

func (f *fake) Notice(_ context.Context, id, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notices = append(f.notices, sentAlma{threadID: id, text: text})
}

func (f *fake) Herdr() Herdr { return fakeHerdr{f} }

func (f *fake) HerdrMessages(context.Context, string, int) ([]Message, error) {
	return []Message{{Role: "user", Text: "hello"}}, nil
}

var nonWord = regexp.MustCompile(`\W`)

func (f *fake) HerdrSessionFile(_ context.Context, pane string) (string, error) {
	return "/home/me/.claude/projects/-code-app/session-" + nonWord.ReplaceAllString(pane, "") + ".jsonl", nil
}

func (f *fake) Computers(context.Context) ([]ComputerState, error) {
	if f.computersFn != nil {
		return f.computersFn(), nil
	}
	return []ComputerState{{ID: "0123456789abcdef", Label: "mac1", State: "ready"}}, nil
}

func (f *fake) Remote(_ context.Context, computerID, method, p string, body any) (int, any, error) {
	parse := func(s string) any { v, _ := jsonx.Parse([]byte(s)); return v }
	if method == "GET" {
		f.mu.Lock()
		f.remoteGets = append(f.remoteGets, computerID+":"+p)
		raw := f.remoteAgents[computerID]
		f.mu.Unlock()
		if p == "agents" {
			if raw != "" {
				return 200, parse(raw), nil
			}
			return 200, parse(`{"installed":["claude","omp","opencode","grok"]}`), nil
		}
	}
	if method == "POST" && p == "task" {
		f.mu.Lock()
		f.sentRemote = append(f.sentRemote, body.(*jsonx.Object))
		f.mu.Unlock()
		return 200, parse(`{"result":{"pane_id":"w9:p1"}}`), nil
	}
	if p == "workspaces" {
		return 200, parse(`{"workspaces":[{"folder":"/Users/me/workspace/alma","chats":[{"pane_id":"w9:p1","agent":"codex","status":"working","title":"Remote","cwd":"/Users/me/workspace/alma"},{"pane_id":"w9:p2","agent":"pi","status":"idle","title":"Fallback"}]}]}`), nil
	}
	return 200, parse(`{"page":{"items":[]}}`), nil
}

func (f *fake) InstalledAgents(context.Context) ([]string, error) {
	return []string{"claude", "codex"}, nil
}
func (f *fake) DefaultAgent(context.Context) string { return "claude" }
func (f *fake) Summarize(ctx context.Context, transcript string) (string, error) {
	if f.summarizeFn != nil {
		return f.summarizeFn(ctx, transcript)
	}
	return "SUMMARY", nil
}
func (f *fake) Changed([]string) {}

func (f *fake) setPane(i int, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.panes[i].AgentStatus = status
}

func (f *fake) setThread(id, state string, reply *string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threads[id].state, f.threads[id].reply = state, reply
}

func (f *fake) turns() []sentAlma {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentAlma(nil), f.leadTurns...)
}

func (f *fake) starts() []*jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*jsonx.Object(nil), f.herdrStarts...)
}

type fakeHerdr struct{ f *fake }

func (h fakeHerdr) Online() bool                      { return true }
func (h fakeHerdr) EnsureOnline(context.Context) bool { return true }

func (h fakeHerdr) Panes() []Pane {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	return append([]Pane{}, h.f.panes...)
}

func (h fakeHerdr) Start(_ context.Context, body *jsonx.Object) (string, error) {
	f := h.f
	f.mu.Lock()
	defer f.mu.Unlock()
	f.herdrStarts = append(f.herdrStarts, body)
	agent := str(body.Val("agent"))
	if agent == "" {
		agent = "claude"
	}
	if body.Val("title") == "Blocked" {
		f.panes = append(f.panes, Pane{ID: "w1:p99", Agent: agent, AgentStatus: "blocked"})
		return "", errors.New("that chat is waiting on the user; answer it first, or open a new chat")
	}
	if body.Val("title") == "Trust" {
		// Another new chat opened meanwhile: only the message names this one.
		f.panes = append(f.panes, Pane{ID: "hc:t41", Agent: agent, AgentStatus: "idle"}, Pane{ID: "hc:t42", Agent: agent, AgentStatus: "blocked"})
		return "", errors.New("not_started: the agent didn't start on it. Look at that chat (`alma herdr read --pane hc:t42`): the task may still be sitting in its input box")
	}
	if p := str(body.Val("pane")); p != "" {
		return p, nil
	}
	f.nextID++
	pane := "w1:p" + strconv.Itoa(f.nextID)
	f.panes = append(f.panes, Pane{ID: pane, Agent: agent, AgentStatus: "idle", TurnTitle: str(body.Val("title")), Cwd: str(body.Val("cwd"))})
	return pane, nil
}

func (h fakeHerdr) LastReply(_ context.Context, pane string) (*string, error) {
	return strp("reply of " + pane), nil
}

// ── service ──────────────────────────────────────────────────────

type rig struct {
	f   *fake
	svc *Service
	now *atomic.Int64
	dir string
	ctx context.Context
}

func noSleep(context.Context, time.Duration) error { return nil }

func (r *rig) open(o Options) *Service {
	o.File = filepath.Join(r.dir, "leads.json")
	if o.Host == nil {
		o.Host = r.f
	}
	o.Now = r.now.Load
	o.Tick = time.Hour
	o.Home = "/home/me"
	o.Sleep = noSleep
	if o.APIURL == nil {
		o.NoHooks = true
	}
	s := New(o)
	return s
}

func newRig(t *testing.T) *rig {
	r := &rig{f: newFake(), now: &atomic.Int64{}, dir: t.TempDir(), ctx: context.Background()}
	r.now.Store(1_000_000)
	r.f.threads["lead1"] = &fakeThread{title: "Release 2.0", projectID: "ws1", cwd: "/code/app", state: "idle"}
	r.svc = r.open(Options{})
	t.Cleanup(r.svc.Stop)
	return r
}

// must is the call's value; a failing call panics (the test fails with it).
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestLeadModeAndContext(t *testing.T) {
	r := newRig(t)
	if r.svc.IsLeadThread("lead1") {
		t.Fatal("lead before start")
	}
	info := must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1","goal":"Ship 2.0"}`)))
	expectAt(t, info, map[string]any{"ref": "alma:lead1", "title": "Release 2.0", "goal": "Ship 2.0", "active": true, "open.threadId": "lead1"})
	if !r.svc.IsLeadThread("lead1") {
		t.Fatal("not a lead after start")
	}
	if c, ok := r.svc.ContextFor("lead1"); !ok || !strings.Contains(c, "Goal: Ship 2.0") {
		t.Fatalf("context %v %q", ok, c)
	}
	must(r.svc.StopLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	if _, ok := r.svc.ContextFor("lead1"); ok {
		t.Fatal("context after stop")
	}
}

func TestSpawnReportsOnceAndNotAfterWait(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	child := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","title":"Research","brief":"Find the docs"}`)))
	expectAt(t, child, map[string]any{"n": 1, "agent": "alma", "kind": "alma", "state": "starting", "origin": "spawn"})
	if r.f.sent[0].from != "lead1" || !strings.Contains(r.f.sent[0].text, "Find the docs") || !strings.Contains(r.f.sent[0].text, "thread #1") {
		t.Fatalf("sent %+v", r.f.sent[0])
	}
	id := str(at(child, "open.threadId"))
	if r.f.threads[id].projectID != "ws1" {
		t.Fatalf("project %q", r.f.threads[id].projectID)
	}
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 0 {
		t.Fatalf("turns %d before a stop", n)
	}
	r.f.setThread(id, "done", strp("Found them."))
	r.svc.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "Found them.") {
		t.Fatalf("turns %+v", ts)
	}
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatalf("reported twice: %d", n)
	}
	// A follow-up, then wait: what wait returned is not reported again.
	must(r.svc.Send(r.ctx, obj(t, `{"lead":"alma:lead1","child":"#1","text":"More"}`)))
	r.f.setThread(id, "done", strp("More found."))
	w := must(r.svc.Wait(r.ctx, obj(t, `{"lead":"alma:lead1","children":["#1"],"timeoutMs":1000}`)))
	expectAt(t, w, map[string]any{"timedOut": false, "children.0.state": "done", "children.0.lastReply": "More found."})
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatalf("reported after wait: %d", n)
	}
}

func TestReportHeldWhileLeadBusy(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	child := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","title":"A","brief":"a"}`)))
	r.svc.Sweep(r.ctx)
	r.f.setThread(str(at(child, "open.threadId")), "error", nil)
	r.f.leadBusy = true
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 0 {
		t.Fatalf("told a busy lead: %d", n)
	}
	r.f.mu.Lock()
	r.f.leadBusy = false
	r.f.mu.Unlock()
	r.svc.Sweep(r.ctx)
	if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "stopped with an error") {
		t.Fatalf("turns %+v", ts)
	}
}

func TestSpawnCodingAgentsHereAndThere(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	here := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Fix","brief":"fix it"}`)))
	expectAt(t, here, map[string]any{"agent": "codex", "kind": "herdr", "computer": nil, "state": "starting"})
	expectAt(t, r.f.starts()[0], map[string]any{"agent": "codex", "cwd": "/code/app", "title": "Fix"})
	there := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","computer":"mac1","cwd":"/home/me/code/gpu","title":"GPU","brief":"train"}`)))
	if cwd := r.f.sentRemote[len(r.f.sentRemote)-1].Val("cwd"); cwd != "~/code/gpu" {
		t.Fatalf("remote cwd %v", cwd)
	}
	expectAt(t, there, map[string]any{"ref": "herdr:0123456789abcdef/w9:p1", "computer.id": "0123456789abcdef", "computer.label": "mac1"})
	if _, err := r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"alma","computer":"mac1","title":"x","brief":"y"}`)); status(err) != 400 {
		t.Fatalf("alma on another computer: %v", err)
	}
	// The herdr chat works, then is done: one report with its last reply.
	r.f.setPane(0, "working")
	r.svc.Sweep(r.ctx)
	r.f.setPane(0, "done")
	r.now.Add(100_000)
	r.svc.Sweep(r.ctx)
	// The remote one still works: the report waits out the coalescing window.
	if n := len(r.f.turns()); n != 0 {
		t.Fatalf("reported inside the window: %d", n)
	}
	r.now.Add(10_000)
	r.svc.Sweep(r.ctx)
	ts := r.f.turns()
	if len(ts) != 1 || !strings.Contains(ts[0].text, "reply of "+r.f.panes[0].ID) || !strings.Contains(ts[0].text, "1 other thread is still working") {
		t.Fatalf("turns %+v", ts)
	}
}

// Discord: wawaa — after a restart, finished threads were told again as
// "was stopped".
func TestFinishedThreadNotReportedAgainWhenItsAgentGoes(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Fix","brief":"fix it"}`)))
	r.f.setPane(0, "working")
	r.svc.Sweep(r.ctx)
	r.f.setPane(0, "done")
	r.now.Add(100_000)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatalf("turns %d after done", n)
	}
	// Put to sleep, or Alma restarted before herdr brought it back: a
	// shell with no agent, then no pane at all.
	r.f.mu.Lock()
	r.f.panes[0].Agent, r.f.panes[0].AgentStatus = "", "idle"
	r.f.mu.Unlock()
	r.now.Add(100_000)
	r.svc.Sweep(r.ctx)
	r.f.mu.Lock()
	pane := r.f.panes[0]
	r.f.panes = r.f.panes[1:]
	r.f.mu.Unlock()
	r.now.Add(100_000)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatalf("told again: %d", n)
	}
	// Woken and at work again: its next stop is news.
	pane.Agent, pane.AgentStatus = "codex", "working"
	r.f.mu.Lock()
	r.f.panes = append(r.f.panes, pane)
	r.f.mu.Unlock()
	r.svc.Sweep(r.ctx)
	r.f.setPane(0, "done")
	r.now.Add(100_000)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 2 {
		t.Fatalf("turns %d after working again", n)
	}
}

func TestBlockedNewChatNeedsUser(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	c := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Blocked","brief":"b"}`)))
	expectAt(t, c, map[string]any{"ref": "herdr:w1:p99", "n": 1})
	r.svc.Sweep(r.ctx)
	l := must(r.svc.Links(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	expectAt(t, l, map[string]any{"children.0.state": "needs_you"})
}

func TestNewChatNamedInBackticks(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	c := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Trust","brief":"b"}`)))
	expectAt(t, c, map[string]any{"ref": "herdr:hc:t42", "n": 1})
}

func TestSendHerdrRefusedMidTurn(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"claude","title":"Fix","brief":"fix"}`)))
	r.f.setPane(0, "working")
	if _, err := r.svc.Send(r.ctx, obj(t, `{"lead":"alma:lead1","child":"#1","text":"also"}`)); status(err) != 409 {
		t.Fatalf("mid-turn send: %v", err)
	}
	r.f.setPane(0, "done")
	must(r.svc.Send(r.ctx, obj(t, `{"lead":"alma:lead1","child":"#1","text":"also"}`)))
	ss := r.f.starts()
	if got := js(ss[len(ss)-1]); got != `{"text":"also","pane":"`+r.f.panes[0].ID+`"}` {
		t.Fatalf("send body %s", got)
	}
}

func TestHandoffLinksBothEnds(t *testing.T) {
	r := newRig(t)
	r.f.threads["lead1"].messages = []Message{{"user", "Plan the release"}, {"assistant", "Here is the plan"}}
	res := must(r.svc.Handoff(r.ctx, obj(t, `{"from":"alma:lead1","to":{"agent":"claude"},"note":"Implement step 1"}`)))
	expectAt(t, res, map[string]any{"target.agent": "claude", "target.kind": "herdr", "target.title": "Release 2.0", "child": nil})
	brief := str(r.f.starts()[0].Val("text"))
	for _, w := range []string{"SUMMARY", "Implement step 1", "alma lead read alma:lead1"} {
		if !strings.Contains(brief, w) {
			t.Errorf("brief lacks %q:\n%s", w, brief)
		}
	}
	if len(r.f.notices) != 1 || r.f.notices[0].threadID != "lead1" {
		t.Fatalf("notices %+v", r.f.notices)
	}
	target := str(at(res, "target.ref"))
	src := must(r.svc.Links(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	if got := js(at(src, "handoffTo.0.ref")); got != `"`+target+`"` || len(at(src, "handoffTo").([]any)) != 1 {
		t.Fatalf("handoffTo %s", js(at(src, "handoffTo")))
	}
	dst := must(r.svc.Links(r.ctx, obj(t, `{"ref":"`+target+`"}`)))
	expectAt(t, dst, map[string]any{"handoffFrom.ref": "alma:lead1", "handoffFrom.title": "Release 2.0"})
	q := jsonx.NewObject()
	q.Set("ref", "alma:lead1")
	q.Set("etag", src.Val("etag"))
	if got := js(must(r.svc.Links(r.ctx, q))); got != `{"unchanged":true}` {
		t.Fatalf("same etag: %s", got)
	}
}

// folderHost is a host that knows the projects of folders.
type folderHost struct {
	*fake
	projects map[string]string
	asked    []string
}

func (f *folderHost) ProjectForFolder(_ context.Context, folder string) string {
	f.asked = append(f.asked, folder)
	return f.projects[folder]
}

// A Herdr task handed off to Alma goes on in its folder's project, unless a
// project is named; one from another computer has no folder here.
func TestHandoffToAlmaKeepsTheFolder(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle", Cwd: "/code/app"})
	fh := &folderHost{fake: r.f, projects: map[string]string{"/code/app": "p-app"}}
	svc := r.open(Options{Host: fh})
	project := func(body string) string {
		t.Helper()
		res := must(svc.Handoff(r.ctx, obj(t, body)))
		return r.f.threads[strings.TrimPrefix(str(at(res, "target.ref")), "alma:")].projectID
	}
	if got := project(`{"from":"herdr:w1:p5","to":{"agent":"alma"},"note":"Finish it"}`); got != "p-app" {
		t.Fatalf("project %q, want the folder's", got)
	}
	if got := project(`{"from":"herdr:w1:p5","to":{"agent":"alma","projectId":"other"},"note":"Finish it"}`); got != "other" {
		t.Fatalf("project %q, want the one named", got)
	}
	if got := project(`{"from":"herdr:0123456789abcdef/w9:p1","to":{"agent":"alma"},"note":"Finish it"}`); got != "" {
		t.Fatalf("project %q for a chat on another computer", got)
	}
	if len(fh.asked) != 1 {
		t.Fatalf("asked %v", fh.asked)
	}
}

func TestHandoffNamesSessionFile(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle", Cwd: "/code/app"})
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"herdr:w1:p5","to":{"agent":"codex"},"note":"Finish it"}`)))
	ss := r.f.starts()
	brief := str(ss[len(ss)-1].Val("text"))
	for _, w := range []string{"Its full session file: `/home/me/.claude/projects/-code-app/session-w1p5.jsonl`\n", "in that session file, or with `alma lead read herdr:w1:p5 --limit 40`"} {
		if !strings.Contains(brief, w) {
			t.Errorf("brief lacks %q:\n%s", w, brief)
		}
	}
	// Onto another computer: the file is named with the computer it is on.
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"herdr:w1:p5","to":{"agent":"claude","computer":"mac1","cwd":"~/app"},"note":"Go on there"}`)))
	remote := str(r.f.sentRemote[len(r.f.sentRemote)-1].Val("text"))
	if !strings.Contains(remote, "session-w1p5.jsonl` (on the computer it was handed off from)") || strings.Contains(remote, "in that session file") {
		t.Errorf("remote brief:\n%s", remote)
	}
	// An Alma chat has no session file.
	r.f.threads["lead1"].messages = append(r.f.threads["lead1"].messages, Message{"user", "Plan it"})
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"alma:lead1","to":{"agent":"claude"}}`)))
	ss = r.f.starts()
	if b := str(ss[len(ss)-1].Val("text")); strings.Contains(b, "session file") {
		t.Errorf("alma brief names a session file:\n%s", b)
	}
}

func TestHandoffNamesRemoteComputerLabel(t *testing.T) {
	r := newRig(t)
	// From a chat on mac1 to one here: the file is on mac1, named by its label,
	// and mac1's folder is not handed to this computer when to.cwd is empty.
	r.svc.computers(r.ctx)
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"herdr:0123456789abcdef/w9:p1","to":{"agent":"codex"},"note":"Here now"}`)))
	ss := r.f.starts()
	last := ss[len(ss)-1]
	if last.Val("cwd") != nil {
		t.Errorf("local handoff inherited remote cwd: %v", last.Val("cwd"))
	}
	if b := str(last.Val("text")); strings.Contains(b, "[object Object]") || strings.Contains(b, "session file") && !strings.Contains(b, "(on mac1)") {
		t.Errorf("brief:\n%s", b)
	}
}

func TestHandoffSameRemoteComputerAutofillsCwd(t *testing.T) {
	r := newRig(t)
	// Even when this computer's home happens to share the prefix /Users/me,
	// handing off on mac1 -> mac1 keeps mac1's exact folder verbatim and
	// auto-fills it when to.cwd is omitted.
	svc := r.open(Options{Home: "/Users/me"})
	must(svc.Handoff(r.ctx, obj(t, `{"from":"herdr:0123456789abcdef/w9:p1","to":{"agent":"pi","computer":"mac1"},"note":"Continue on mac1"}`)))
	if len(r.f.sentRemote) == 0 {
		t.Fatal("expected remote start on mac1")
	}
	last := r.f.sentRemote[len(r.f.sentRemote)-1]
	if got := str(last.Val("cwd")); got != "/Users/me/workspace/alma" {
		t.Fatalf("same-computer remote cwd = %q, want /Users/me/workspace/alma", got)
	}
	if got := str(last.Val("title")); got != "Remote" {
		t.Fatalf("remote source title = %q, want Remote", got)
	}
	if brief := str(last.Val("text")); !strings.Contains(brief, `handed off from Codex: "Remote"`) {
		t.Fatalf("brief did not describe remote source agent/title:\n%s", brief)
	}
}

func TestHandoffWithinLead(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	child := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","title":"Draft","brief":"draft it"}`)))
	id := str(at(child, "open.threadId"))
	r.f.mu.Lock()
	r.f.threads[id].messages = append(r.f.threads[id].messages, Message{"assistant", "Drafted"})
	r.f.mu.Unlock()
	res := must(r.svc.Handoff(r.ctx, obj(t, `{"from":"`+str(child.Val("ref"))+`","to":{"agent":"codex"}}`)))
	expectAt(t, res, map[string]any{"child.n": 2, "child.origin": "handoff", "child.agent": "codex"})
	links := must(r.svc.Links(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	expectAt(t, links, map[string]any{"children.0.n": 1, "children.0.archived": true, "children.1.n": 2, "children.1.archived": false})
	if n := len(at(links, "children").([]any)); n != 2 {
		t.Fatalf("children %d", n)
	}
	to := must(r.svc.Links(r.ctx, obj(t, `{"ref":"`+str(at(res, "target.ref"))+`"}`)))
	expectAt(t, to, map[string]any{"ledBy.ref": "alma:lead1"})
}

func TestAttachArchiveAndRestart(t *testing.T) {
	r := newRig(t)
	r.f.threads["old"] = &fakeThread{title: "Old chat", state: "done", reply: strp("old answer")}
	c := must(r.svc.Attach(r.ctx, obj(t, `{"lead":"alma:lead1","child":"alma:old"}`)))
	expectAt(t, c, map[string]any{"n": 1, "origin": "attach", "title": "Old chat", "state": "done"})
	// Already stopped when attached: not news.
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 0 {
		t.Fatalf("reported an attached stop: %d", n)
	}
	must(r.svc.Archive(r.ctx, obj(t, `{"lead":"alma:lead1","child":"#1"}`)))
	again := r.open(Options{})
	if !again.IsLeadThread("lead1") {
		t.Fatal("lead mode lost across restart")
	}
	if got := js(at(again.All(r.ctx), "leads.0.children")); got != `[]` {
		t.Fatalf("children %s", got)
	}
	expectAt(t, again.All(r.ctx), map[string]any{"leads.0.ref": "alma:lead1", "leads.0.counts.total": 0})
	// Archived, or of a lead that no longer shows: a thread still.
	if got := js(at(again.All(r.ctx), "childThreads")); got != `["old"]` {
		t.Fatalf("childThreads %s", got)
	}
	must(r.svc.StopLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	if got := js(r.svc.All(r.ctx)); got != `{"leads":[],"childThreads":["old"]}` {
		t.Fatalf("a lead at rest: %s", got)
	}
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	must(r.svc.Archive(r.ctx, obj(t, `{"lead":"alma:lead1","child":"#1","archived":false}`)))
	all := r.svc.All(r.ctx)
	if got := js(at(all, "leads.0.children")); got != `["alma:old"]` {
		t.Fatalf("children %s", got)
	}
	expectAt(t, all, map[string]any{
		"leads.0.childItems.0.ref":           "alma:old",
		"leads.0.childItems.0.kind":          "alma",
		"leads.0.childItems.0.title":         "Old chat",
		"leads.0.childItems.0.state":         "done",
		"leads.0.childItems.0.open.threadId": "old",
	})
	expectAt(t, must(again.Links(r.ctx, obj(t, `{"ref":"alma:lead1"}`))), map[string]any{"children.0.archived": true})
}

func TestReadAndTargets(t *testing.T) {
	r := newRig(t)
	r.f.threads["lead1"].messages = []Message{{"user", "hi"}, {"assistant", "hello"}}
	rd := must(r.svc.Read(r.ctx, obj(t, `{"child":"alma:lead1"}`)))
	if rd.Val("text") != "User: hi\n\nAssistant: hello" {
		t.Fatalf("text %q", rd.Val("text"))
	}
	tg := r.svc.Targets(r.ctx, obj(t, `{"ref":"alma:lead1"}`))
	if got := len(at(tg, "agents").([]any)); got != 12 {
		t.Fatalf("agents count = %d, want 12: %s", got, js(tg))
	}
	expectAt(t, tg, map[string]any{
		"agents.0.id": "alma", "agents.1.id": "claude", "agents.2.id": "codex", "agents.2.installed": true,
		"agents.3.id": "pi", "agents.3.installed": false,
		"agents.4.id": "omp", "agents.5.id": "amp", "agents.5.label": "Amp",
		"agents.6.id": "opencode", "agents.6.label": "OpenCode",
		"agents.7.id": "devin", "agents.7.label": "Devin",
		"agents.8.id": "hermes", "agents.8.label": "Hermes",
		"agents.9.id": "agy", "agents.9.label": "Antigravity",
		"agents.10.id": "grok", "agents.10.label": "Grok Build",
		"agents.11.id": "codebuddy", "agents.11.label": "CodeBuddy Code",
		"computer": nil, "cwd": "/code/app", "projectId": "ws1", "defaultAgent": "claude",
		"computers.0.label":       "mac1",
		"computers.0.agents.0.id": "claude", "computers.0.agents.0.installed": true,
		"computers.0.agents.1.id": "codex", "computers.0.agents.1.installed": false,
		"computers.0.agents.3.id": "omp", "computers.0.agents.3.installed": true,
		"computers.0.agents.5.id": "opencode", "computers.0.agents.5.installed": true,
		"computers.0.agents.9.id": "grok", "computers.0.agents.9.installed": true,
	})
	// Remote herdr chat: returns its computer id and its folder (pane cwd, or workspace folder fallback).
	rtg := r.svc.Targets(r.ctx, obj(t, `{"ref":"herdr:0123456789abcdef/w9:p1"}`))
	expectAt(t, rtg, map[string]any{"computer": "0123456789abcdef", "cwd": "/Users/me/workspace/alma"})
	rtg2 := r.svc.Targets(r.ctx, obj(t, `{"ref":"herdr:0123456789abcdef/w9:p2"}`))
	expectAt(t, rtg2, map[string]any{"computer": "0123456789abcdef", "cwd": "/Users/me/workspace/alma"})
}

func TestTargetsPerComputerProbeAndAllCodingAgents(t *testing.T) {
	r := newRig(t)
	idleID := "bbbbbbbbbbbbbbbb"
	nullID := "cccccccccccccccc"
	r.f.computersFn = func() []ComputerState {
		return []ComputerState{
			{ID: "0123456789abcdef", Label: "mac1", State: "ready"},
			{ID: idleID, Label: "studio", State: "idle"},
			{ID: nullID, Label: "box", State: "online"},
		}
	}
	r.f.remoteAgents = map[string]string{
		"0123456789abcdef": `{"installed":["amp","devin"]}`,
		idleID:             `{"installed":["opencode","grok"]}`,
		nullID:             `{"installed":null}`,
	}
	// Initial probe skips idle computers unless named by ref or ?computer=.
	tg := r.svc.Targets(r.ctx, obj(t, `{"ref":"alma:lead1"}`))
	if at(tg, "computers.1.agents") != nil {
		t.Fatalf("idle computer should not be probed eagerly: %s", js(at(tg, "computers.1")))
	}
	// Remote answering {"installed": null} treats all coding agents as available.
	expectAt(t, tg, map[string]any{
		"computers.0.agents.4.id": "amp", "computers.0.agents.4.installed": true,
		"computers.0.agents.6.id": "devin", "computers.0.agents.6.installed": true,
		"computers.0.agents.0.installed": false,
		"computers.2.agents.0.installed": true,
		"computers.2.agents.9.installed": true,
	})
	// Naming the idle computer probes it on demand.
	tgIdle := r.svc.Targets(r.ctx, obj(t, `{"ref":"alma:lead1","computer":"`+idleID+`"}`))
	expectAt(t, tgIdle, map[string]any{
		"computers.1.agents.5.id": "opencode", "computers.1.agents.5.installed": true,
		"computers.1.agents.9.id": "grok", "computers.1.agents.9.installed": true,
		"computers.1.agents.0.installed": false,
	})
	// All newly added Herdr coding agents can be spawned and handed off to.
	r.f.threads["lead1"].messages = []Message{{"user", "Ship it"}}
	for _, ag := range []string{"omp", "amp", "opencode", "devin", "hermes", "grok", "codebuddy"} {
		c := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"`+ag+`","title":"Task `+ag+`","brief":"do it"}`)))
		expectAt(t, c, map[string]any{"agent": ag, "kind": "herdr"})
		ho := must(r.svc.Handoff(r.ctx, obj(t, `{"from":"alma:lead1","to":{"agent":"`+ag+`"},"note":"go"}`)))
		expectAt(t, ho, map[string]any{"target.agent": ag, "target.kind": "herdr"})
	}
	if _, err := r.svc.Handoff(r.ctx, obj(t, `{"from":"alma:lead1","to":{"agent":"unknown"}}`)); status(err) != 400 || !strings.Contains(err.Error(), "grok") {
		t.Fatalf("bad agent err = %v", err)
	}
}

func TestSpawnWithoutLeadModeStillReports(t *testing.T) {
	r := newRig(t)
	child := must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","title":"Research","brief":"Find the docs"}`)))
	if r.svc.IsLeadThread("lead1") {
		t.Fatal("spawn put the chat in lead mode")
	}
	r.f.setThread(str(at(child, "open.threadId")), "done", nil)
	r.svc.Sweep(r.ctx)
	r.svc.Sweep(r.ctx)
	if n := len(r.f.turns()); n != 1 {
		t.Fatalf("turns %d", n)
	}
}

func readJSON(t *testing.T, file string) *jsonx.Object {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return obj(t, string(b))
}

func paneTexts(f *fake, pane string) []string {
	var out []string
	for _, b := range f.starts() {
		if b.Val("pane") == pane {
			out = append(out, str(b.Val("text")))
		}
	}
	return out
}

func TestHerdrLeadMode(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle"})
	home := filepath.Join(r.dir, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	other := `{"matcher":"*","hooks":[{"type":"command","command":"other-hook"}]}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"model":"x","hooks":{"PreToolUse":[`+other+`],"Stop":[`+other+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hookDir := filepath.Join(r.dir, "hooks")
	url := "http://127.0.0.1:1"
	svc := r.open(Options{APIURL: func() string { return url }, HookDir: hookDir, HookHome: home})
	t.Cleanup(svc.Stop)

	if _, err := svc.StartLead(r.ctx, obj(t, `{"ref":"herdr:0123456789abcdef/w9:p1"}`)); status(err) != 400 {
		t.Fatalf("remote lead mode: %v", err)
	}
	info := must(svc.StartLead(r.ctx, obj(t, `{"ref":"herdr:w1:p5"}`)))
	expectAt(t, info, map[string]any{"active": true})
	marker := filepath.Join(hookDir, "panes", PaneMarkerName("w1:p5"))
	if b, _ := os.ReadFile(marker); string(b) != "http://127.0.0.1:1\n" {
		t.Fatalf("marker %q", b)
	}
	claude := readJSON(t, filepath.Join(home, ".claude", "settings.json"))
	if claude.Val("model") != "x" || js(at(claude, "hooks.Stop")) != `[`+other+`]` || len(at(claude, "hooks.PreToolUse").([]any)) != 2 {
		t.Fatalf("claude settings %s", js(claude))
	}
	if cmd := str(at(claude, "hooks.PreToolUse.1.hooks.0.command")); !strings.Contains(cmd, "lead-gate.sh") || !strings.HasSuffix(cmd, " claude") {
		t.Fatalf("claude hook %q", cmd)
	}
	codex := readJSON(t, filepath.Join(home, ".codex", "hooks.json"))
	if cmd := str(at(codex, "hooks.PreToolUse.0.hooks.0.command")); !strings.HasSuffix(cmd, "lead-gate.sh' codex") {
		t.Fatalf("codex hook %q", cmd)
	}
	svc.Sweep(r.ctx)
	if ts := paneTexts(r.f, "w1:p5"); len(ts) != 1 || !strings.Contains(ts[0], "Lead mode is on") {
		t.Fatalf("notes %q", ts)
	}

	payload := func(s string) any { return obj(t, s) }
	if why := svc.Gate("w1:p5", payload(`{"tool_name":"Edit","tool_input":{"file_path":"/a"}}`)); !strings.Contains(why, "not available to a lead") {
		t.Errorf("Edit: %q", why)
	}
	if why := svc.Gate("w1:p5", payload(`{"tool_name":"Bash","tool_input":{"command":"rm -rf build"}}`)); !strings.Contains(why, "Refused") {
		t.Errorf("rm: %q", why)
	}
	if why := svc.Gate("w1:p5", payload(`{"tool_name":"Bash","tool_input":{"command":"alma lead status | head -5"}}`)); why != "" {
		t.Errorf("alma lead status: %q", why)
	}
	if why := svc.Gate("w1:p6", payload(`{"tool_name":"Edit"}`)); why != "" {
		t.Errorf("other pane: %q", why)
	}

	// Again after a restart: one hook entry each, the marker kept.
	url = "http://127.0.0.1:2"
	again := r.open(Options{APIURL: func() string { return "http://127.0.0.1:2" }, HookDir: hookDir, HookHome: home})
	again.Start()
	again.Stop()
	if n := len(at(readJSON(t, filepath.Join(home, ".claude", "settings.json")), "hooks.PreToolUse").([]any)); n != 2 {
		t.Fatalf("PreToolUse entries %d", n)
	}
	if b, _ := os.ReadFile(marker); string(b) != "http://127.0.0.1:2\n" {
		t.Fatalf("marker %q", b)
	}
	must(again.StopLead(r.ctx, obj(t, `{"ref":"herdr:w1:p5"}`)))
	if ents, _ := os.ReadDir(filepath.Join(hookDir, "panes")); len(ents) != 0 {
		t.Fatalf("markers left: %d", len(ents))
	}
	if why := again.Gate("w1:p5", payload(`{"tool_name":"Edit"}`)); why != "" {
		t.Errorf("after stop: %q", why)
	}
	again.Sweep(r.ctx)
	if ts := paneTexts(r.f, "w1:p5"); !strings.Contains(ts[len(ts)-1], "Lead mode is off") {
		t.Fatalf("notes %q", ts)
	}
	// The chat switching itself (alma lead start) needs no note.
	n := len(r.f.starts())
	must(again.StartLead(r.ctx, obj(t, `{"ref":"herdr:w1:p5","self":true}`)))
	again.Sweep(r.ctx)
	if got := len(r.f.starts()); got != n {
		t.Fatalf("starts %d, want %d", got, n)
	}
}

func TestVersion1StoreTakesHerdrOutOfLeadMode(t *testing.T) {
	r := newRig(t)
	lead := func(ref string) string {
		return `"` + ref + `":{"ref":"` + ref + `","title":"t","goal":"","active":true,"createdAt":1,"updatedAt":1,"children":[]}`
	}
	if err := os.WriteFile(filepath.Join(r.dir, "leads.json"), []byte(`{"version":1,"leads":{`+lead("herdr:w1:p1")+`,`+lead("alma:lead1")+`},"handoffs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := r.open(Options{})
	if !svc.IsLeadThread("lead1") {
		t.Fatal("alma lead lost")
	}
	if why := svc.Gate("w1:p1", obj(t, `{"tool_name":"Edit"}`)); why != "" {
		t.Fatalf("herdr lead still gated: %q", why)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	r := newRig(t)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1","goal":"G"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","computer":"mac1","cwd":"/x","title":"T","brief":"b"}`)))
	b, err := os.ReadFile(filepath.Join(r.dir, "leads.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"{\n \"version\": 2,\n \"leads\": {\n  \"alma:lead1\": {\n   \"ref\": \"alma:lead1\"", `"computer": {`, `"label": "mac1"`, `"reportedState": ""`} {
		if !strings.Contains(s, w) {
			t.Errorf("store lacks %q:\n%s", w, s)
		}
	}
	again := r.open(Options{})
	st := must(again.Status(r.ctx, obj(t, `{"lead":"alma:lead1"}`)))
	expectAt(t, st, map[string]any{"lead.goal": "G", "children.0.computer.label": "mac1", "children.0.ref": "herdr:0123456789abcdef/w9:p1"})
}

// ── hook ─────────────────────────────────────────────────────────

func TestHookRefusal(t *testing.T) {
	p := func(s string) any { return obj(t, s) }
	for _, c := range []struct{ in, want string }{
		{`{"tool_name":"Write","tool_input":{}}`, "`Write` is not available"},
		{`{"tool_name":"mcp__x__y","tool_input":{}}`, "not available"},
		{`{"tool_name":"Skill","tool_input":{"skill":"alma-lead"}}`, ""},
		{`{"tool_name":"WebSearch","tool_input":{}}`, ""},
		{`{"tool_name":"Bash","tool_input":{"command":"alma lead spawn \"Fix\" \"fix it\""}}`, ""},
		{`{"tool_name":"Bash","tool_input":{"command":"echo hi > a.txt"}}`, "Refused"},
		// Codex's shell, as an argv.
		{`{"tool_name":"shell","tool_input":{"command":["bash","-lc","alma lead wait"]}}`, ""},
		{`{"tool_name":"shell","tool_input":{"command":["bash","-lc","cargo build"]}}`, "`cargo`"},
		{`{"tool_name":"apply_patch","tool_input":{}}`, "not available"},
	} {
		got := HookRefusal(p(c.in))
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("HookRefusal(%s) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestGateScriptRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh hook")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	dir := filepath.Join(t.TempDir(), "lead hook")
	type seen struct{ pane, agent string }
	var mu sync.Mutex
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.Header.Get("x-lead-pane"), r.URL.Query().Get("agent")})
		mu.Unlock()
		if strings.Contains(string(b), `"Edit"`) {
			_, _ = io.WriteString(w, "deny\nRefused: no.\nSecond line.\n")
			return
		}
		_, _ = io.WriteString(w, "allow\n")
	}))
	inst, err := installHooks(dir, filepath.Join(dir, "nohome"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(inst.Script); string(b) != gateScript(dir) {
		t.Fatal("script differs")
	}
	run := func(env []string, payload string, args ...string) (int, string) {
		cmd := exec.Command("sh", append([]string{inst.Script}, args...)...)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
		cmd.Stdin = strings.NewReader(payload)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, stderr.String()
	}
	if code, e := run([]string{"HERDR_PANE_ID=w1:p5"}, `{"tool_name":"Edit"}`, "codex"); code != 0 || e != "" {
		t.Fatalf("no marker: %d %q", code, e)
	}
	if len(got) != 0 {
		t.Fatal("asked Alma without a marker")
	}
	if err := syncPaneMarkers(dir, map[string]string{"hc:t7": srv.URL}); err != nil {
		t.Fatal(err)
	}
	if code, e := run([]string{"HC_TERMINAL_ID=t7"}, `{"tool_name":"Edit"}`, "codex"); code != 2 || e != "Refused: no.\nSecond line.\n" {
		t.Fatalf("deny: %d %q", code, e)
	}
	if code, e := run([]string{"HC_TERMINAL_ID=t7"}, `{"tool_name":"Skill"}`, "codex"); code != 0 || e != "" {
		t.Fatalf("allow: %d %q", code, e)
	}
	mu.Lock()
	if len(got) == 0 || got[0] != (seen{"hc:t7", "codex"}) {
		t.Fatalf("seen %+v", got)
	}
	mu.Unlock()
	srv.Close()
	// Alma gone: the chat is not stuck.
	if code, _ := run([]string{"HC_TERMINAL_ID=t7"}, `{"tool_name":"Edit"}`); code != 0 {
		t.Fatalf("Alma gone: %d", code)
	}
}

func TestWindowsHookInstallPowerShellOnPath(t *testing.T) {
	root := t.TempDir()
	hookDir := filepath.Join(root, "小布 O'Brien", "leads")
	home := filepath.Join(root, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	psExe := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	he := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"Path": `C:\Tools;"C:\Windows\System32\WindowsPowerShell\v1.0"`},
		exists: func(p string) bool { return p == psExe },
	}

	inst, err := installHooks(hookDir, home, he)
	if err != nil {
		t.Fatal(err)
	}
	wantScript := filepath.Join(hookDir, WindowsGateScriptName)
	if inst.Script != wantScript || !inst.Claude || !inst.Codex {
		t.Fatalf("install result %+v, want script=%q claude=true codex=true", inst, wantScript)
	}
	bodyBytes, err := os.ReadFile(wantScript)
	if err != nil {
		t.Fatal(err)
	}
	body := string(bodyBytes)
	if body != gateScriptWindows() {
		t.Fatal("written script differs from gateScriptWindows()")
	}
	for i, b := range bodyBytes {
		if b >= 0x80 {
			t.Fatalf("non-ASCII byte 0x%02x at offset %d in lead-gate.ps1", b, i)
		}
	}
	if regexp.MustCompile(`(?i)\$input\b`).MatchString(body) {
		t.Fatal("lead-gate.ps1 must never reference PowerShell $input")
	}
	if !strings.Contains(body, "$PSScriptRoot") {
		t.Fatal("lead-gate.ps1 must use $PSScriptRoot")
	}

	slashScript := strings.ReplaceAll(wantScript, `\`, `/`)
	claude := readJSON(t, filepath.Join(home, ".claude", "settings.json"))
	codex := readJSON(t, filepath.Join(home, ".codex", "hooks.json"))
	wantClaude := `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "` + slashScript + `" claude`
	wantCodex := `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "` + slashScript + `" codex`
	if got := str(at(claude, "hooks.PreToolUse.0.hooks.0.command")); got != wantClaude {
		t.Fatalf("claude hook = %q, want %q", got, wantClaude)
	}
	if got := str(at(codex, "hooks.PreToolUse.0.hooks.0.command")); got != wantCodex {
		t.Fatalf("codex hook = %q, want %q", got, wantCodex)
	}
}

func TestWindowsHookUpgradeInstallAndStartupRepair(t *testing.T) {
	root := t.TempDir()
	psExe := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	he := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Windows\System32\WindowsPowerShell\v1.0`},
		exists: func(p string) bool { return p == psExe },
	}
	otherPre := `{"matcher":"*","hooks":[{"type":"command","command":"other-pre-hook"}]}`
	otherStop := `{"matcher":"*","hooks":[{"type":"command","command":"other-stop-hook"}]}`
	staleClaude := `{"matcher":"*","hooks":[{"type":"command","command":"sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' claude","timeout":15}]}`
	staleCodex := `{"matcher":"*","hooks":[{"type":"command","command":"sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' codex","timeout":15}]}`

	// 1. Direct installHooks upgrade.
	home1 := filepath.Join(root, "home1")
	hookDir1 := filepath.Join(root, "hooks1")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home1, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home1, ".claude", "settings.json"), []byte(`{"model":"opus","hooks":{"PreToolUse":[`+otherPre+`,`+staleClaude+`],"Stop":[`+otherStop+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home1, ".codex", "hooks.json"), []byte(`{"hooks":{"PreToolUse":[`+otherPre+`,`+staleCodex+`],"Stop":[`+otherStop+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	inst1, err := installHooks(hookDir1, home1, he)
	if err != nil {
		t.Fatal(err)
	}
	slash1 := strings.ReplaceAll(filepath.Join(hookDir1, WindowsGateScriptName), `\`, `/`)
	if !inst1.Claude || !inst1.Codex {
		t.Fatalf("unexpected install result %+v", inst1)
	}
	claude1 := readJSON(t, filepath.Join(home1, ".claude", "settings.json"))
	if claude1.Val("model") != "opus" || js(at(claude1, "hooks.Stop")) != `[`+otherStop+`]` || len(at(claude1, "hooks.PreToolUse").([]any)) != 2 {
		t.Fatalf("claude1 settings %s", js(claude1))
	}
	if js(at(claude1, "hooks.PreToolUse.0")) != otherPre {
		t.Fatalf("claude1 lost other PreToolUse: %s", js(claude1))
	}
	if got, want := str(at(claude1, "hooks.PreToolUse.1.hooks.0.command")), `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slash1+`" claude`; got != want {
		t.Fatalf("claude1 cmd = %q, want %q", got, want)
	}
	codex1 := readJSON(t, filepath.Join(home1, ".codex", "hooks.json"))
	if js(at(codex1, "hooks.Stop")) != `[`+otherStop+`]` || len(at(codex1, "hooks.PreToolUse").([]any)) != 2 {
		t.Fatalf("codex1 hooks %s", js(codex1))
	}
	if got, want := str(at(codex1, "hooks.PreToolUse.1.hooks.0.command")), `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slash1+`" codex`; got != want {
		t.Fatalf("codex1 cmd = %q, want %q", got, want)
	}

	// 2. Startup repair via Service.Start() when NO leads are active.
	home2 := filepath.Join(root, "home2")
	hookDir2 := filepath.Join(root, "hooks2")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home2, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home2, ".claude", "settings.json"), []byte(`{"model":"sonnet","hooks":{"PreToolUse":[`+otherPre+`,`+staleClaude+`],"Stop":[`+otherStop+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home2, ".codex", "hooks.json"), []byte(`{"hooks":{"PreToolUse":[`+staleCodex+`],"Stop":[`+otherStop+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := New(Options{
		File:     filepath.Join(root, "leads2.json"),
		Host:     newFake(),
		Tick:     time.Hour,
		APIURL:   func() string { return "http://127.0.0.1:23001" },
		HookDir:  hookDir2,
		HookHome: home2,
		hookEnv:  he,
		Sleep:    noSleep,
	})
	svc.Start()
	svc.Stop()

	slash2 := strings.ReplaceAll(filepath.Join(hookDir2, WindowsGateScriptName), `\`, `/`)
	if _, err := os.Stat(filepath.Join(hookDir2, WindowsGateScriptName)); err != nil {
		t.Fatalf("expected repaired lead-gate.ps1: %v", err)
	}
	claude2 := readJSON(t, filepath.Join(home2, ".claude", "settings.json"))
	if claude2.Val("model") != "sonnet" || js(at(claude2, "hooks.Stop")) != `[`+otherStop+`]` || len(at(claude2, "hooks.PreToolUse").([]any)) != 2 {
		t.Fatalf("claude2 settings %s", js(claude2))
	}
	if got, want := str(at(claude2, "hooks.PreToolUse.1.hooks.0.command")), `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slash2+`" claude`; got != want {
		t.Fatalf("claude2 cmd = %q, want %q", got, want)
	}
	codex2 := readJSON(t, filepath.Join(home2, ".codex", "hooks.json"))
	if js(at(codex2, "hooks.Stop")) != `[`+otherStop+`]` || len(at(codex2, "hooks.PreToolUse").([]any)) != 1 {
		t.Fatalf("codex2 hooks %s", js(codex2))
	}
	if got, want := str(at(codex2, "hooks.PreToolUse.0.hooks.0.command")), `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slash2+`" codex`; got != want {
		t.Fatalf("codex2 cmd = %q, want %q", got, want)
	}
}

func TestStartupRepairNoOpWithoutAlmaHook(t *testing.T) {
	root := t.TempDir()
	hookDir := filepath.Join(root, "hooks")
	home := filepath.Join(root, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	claudeFile := filepath.Join(home, ".claude", "settings.json")
	origBody := `{"model":"x","hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"user-hook"}]}]}}`
	if err := os.WriteFile(claudeFile, []byte(origBody), 0o644); err != nil {
		t.Fatal(err)
	}
	origTime := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(claudeFile, origTime, origTime); err != nil {
		t.Fatal(err)
	}
	he := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Windows\System32\WindowsPowerShell\v1.0`},
		exists: func(p string) bool { return p == `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` },
	}

	inst, err := repairHooks(hookDir, home, he)
	if err != nil {
		t.Fatal(err)
	}
	if inst != (HookInstall{}) {
		t.Fatalf("expected empty HookInstall, got %+v", inst)
	}
	if _, err := os.Stat(hookDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hookDir should not be created: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "hooks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("codex hooks.json should not be created: err=%v", err)
	}
	if st, err := os.Stat(claudeFile); err != nil || !st.ModTime().Equal(origTime) {
		t.Fatalf("claude settings modified: err=%v mod=%v want=%v", err, st.ModTime(), origTime)
	}

	svc := New(Options{
		File:     filepath.Join(root, "leads.json"),
		Host:     newFake(),
		Tick:     time.Hour,
		APIURL:   func() string { return "http://127.0.0.1:23001" },
		HookDir:  hookDir,
		HookHome: home,
		hookEnv:  he,
		Sleep:    noSleep,
	})
	svc.Start()
	svc.Stop()
	if _, err := os.Stat(hookDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Service.Start should not create hookDir without active leads/hooks: err=%v", err)
	}
	if st, err := os.Stat(claudeFile); err != nil || !st.ModTime().Equal(origTime) {
		t.Fatalf("Service.Start modified claude settings: err=%v mod=%v want=%v", err, st.ModTime(), origTime)
	}
}

func TestWindowsNoPowerShellSkipsAndCleansStaleHook(t *testing.T) {
	root := t.TempDir()
	hookDir := filepath.Join(root, "hooks")
	home := filepath.Join(root, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	otherPre := `{"matcher":"*","hooks":[{"type":"command","command":"other-hook"}]}`
	staleClaude := `{"matcher":"*","hooks":[{"type":"command","command":"sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' claude","timeout":15}]}`
	staleCodex := `{"matcher":"*","hooks":[{"type":"command","command":"sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' codex","timeout":15}]}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"model":"x","hooks":{"PreToolUse":[`+otherPre+`,`+staleClaude+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "hooks.json"), []byte(`{"hooks":{"PreToolUse":[`+staleCodex+`]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	noPs := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Tools`, "SystemRoot": `C:\Windows`},
		exists: func(string) bool { return false },
	}
	inst, err := installHooks(hookDir, home, noPs)
	if err != nil {
		t.Fatal(err)
	}
	if inst != (HookInstall{}) {
		t.Fatalf("expected empty HookInstall, got %+v", inst)
	}
	if _, err := os.Stat(filepath.Join(hookDir, WindowsGateScriptName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lead-gate.ps1 should not exist: err=%v", err)
	}
	claude := readJSON(t, filepath.Join(home, ".claude", "settings.json"))
	if js(claude) != `{"model":"x","hooks":{"PreToolUse":[`+otherPre+`]}}` {
		t.Fatalf("claude settings after cleanup = %s", js(claude))
	}
	codex := readJSON(t, filepath.Join(home, ".codex", "hooks.json"))
	if js(codex) != `{}` {
		t.Fatalf("codex hooks after cleanup = %s", js(codex))
	}
}

func TestWindowsPowerShellFallbacks(t *testing.T) {
	root := t.TempDir()
	hookDir := filepath.Join(root, "hooks")
	home := filepath.Join(root, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	slashScript := strings.ReplaceAll(filepath.Join(hookDir, WindowsGateScriptName), `\`, `/`)

	// 1. pwsh.exe on PATH.
	pwshEnv := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Program Files\PowerShell\7`},
		exists: func(p string) bool { return p == `C:\Program Files\PowerShell\7\pwsh.exe` },
	}
	if _, err := installHooks(hookDir, home, pwshEnv); err != nil {
		t.Fatal(err)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".claude", "settings.json")), "hooks.PreToolUse.0.hooks.0.command")), `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" claude`; got != want {
		t.Fatalf("pwsh claude = %q, want %q", got, want)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".codex", "hooks.json")), "hooks.PreToolUse.0.hooks.0.command")), `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" codex`; got != want {
		t.Fatalf("pwsh codex = %q, want %q", got, want)
	}

	// 2. SystemRoot fallback (unquoted standard path).
	sysExe := `D:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	sysEnv := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Empty`, "SystemRoot": `D:\Windows`},
		exists: func(p string) bool { return p == sysExe },
	}
	if _, err := installHooks(hookDir, home, sysEnv); err != nil {
		t.Fatal(err)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".claude", "settings.json")), "hooks.PreToolUse.0.hooks.0.command")), `D:/Windows/System32/WindowsPowerShell/v1.0/powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" claude`; got != want {
		t.Fatalf("sysroot claude = %q, want %q", got, want)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".codex", "hooks.json")), "hooks.PreToolUse.0.hooks.0.command")), `D:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" codex`; got != want {
		t.Fatalf("sysroot codex = %q, want %q", got, want)
	}

	// 3. SystemRoot fallback with space in path.
	spacedExe := `C:\Win Dir\System32\WindowsPowerShell\v1.0\powershell.exe`
	spacedEnv := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": "", "SystemRoot": `C:\Win Dir`},
		exists: func(p string) bool { return p == spacedExe },
	}
	if _, err := installHooks(hookDir, home, spacedEnv); err != nil {
		t.Fatal(err)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".claude", "settings.json")), "hooks.PreToolUse.0.hooks.0.command")), `"C:/Win Dir/System32/WindowsPowerShell/v1.0/powershell.exe" -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" claude`; got != want {
		t.Fatalf("spaced sysroot claude = %q, want %q", got, want)
	}
	if got, want := str(at(readJSON(t, filepath.Join(home, ".codex", "hooks.json")), "hooks.PreToolUse.0.hooks.0.command")), `& 'C:\Win Dir\System32\WindowsPowerShell\v1.0\powershell.exe' -NoProfile -ExecutionPolicy Bypass -File "`+slashScript+`" codex`; got != want {
		t.Fatalf("spaced sysroot codex = %q, want %q", got, want)
	}
}

func TestWindowsGatePathWithDollarQuotedPerAgent(t *testing.T) {
	root := t.TempDir()
	hookDir := filepath.Join(root, "user$1's")
	home := filepath.Join(root, "home")
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	he := &hookEnv{
		goos:   "windows",
		env:    map[string]string{"PATH": `C:\Windows\System32\WindowsPowerShell\v1.0`},
		exists: func(p string) bool { return p == `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` },
	}
	if _, err := installHooks(hookDir, home, he); err != nil {
		t.Fatal(err)
	}
	slashScript := strings.ReplaceAll(filepath.Join(hookDir, WindowsGateScriptName), `\`, `/`)
	wantClaude := `powershell.exe -NoProfile -ExecutionPolicy Bypass -File '` + strings.ReplaceAll(slashScript, "'", `'\''`) + `' claude`
	wantCodex := `powershell.exe -NoProfile -ExecutionPolicy Bypass -File '` + strings.ReplaceAll(slashScript, "'", "''") + `' codex`
	if got := str(at(readJSON(t, filepath.Join(home, ".claude", "settings.json")), "hooks.PreToolUse.0.hooks.0.command")); got != wantClaude {
		t.Fatalf("claude dollar path = %q, want %q", got, wantClaude)
	}
	if got := str(at(readJSON(t, filepath.Join(home, ".codex", "hooks.json")), "hooks.PreToolUse.0.hooks.0.command")); got != wantCodex {
		t.Fatalf("codex dollar path = %q, want %q", got, wantCodex)
	}
}

func TestGateRoute(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle"})
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"herdr:w1:p5","self":true}`)))
	reg := router.New("")
	r.svc.Register(reg, "herdr")
	for _, c := range []struct{ pane, body, want string }{
		{"w1:p5", `{"tool_name":"Edit"}`, "deny\n"},
		{" w1:p5 ", `{"tool_name":"Skill"}`, "allow\n"},
		{"w1:p6", `{"tool_name":"Edit"}`, "allow\n"},
		{"w1:p5", `{bad`, "allow\n"},
	} {
		req := httptest.NewRequest("POST", "/api/lead/gate?agent=claude", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Lead-Pane", c.pane)
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatal("no gate route")
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler(rec, req, []byte(c.body), false); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(rec.Body.String(), c.want) {
			t.Errorf("%q %s: %q", c.pane, c.body, rec.Body.String())
		}
	}
}

func TestRouteErrors(t *testing.T) {
	r := newRig(t)
	reg := router.New("")
	r.svc.Register(reg, "herdr")
	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatalf("no route %s %s", method, path)
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler(rec, req, []byte(body), false); err != nil {
			t.Fatal(err)
		}
		return rec.Code, rec.Body.String()
	}
	if code, b := do("POST", "/api/lead/start", `{"ref":"nope"}`); code != 400 || !strings.Contains(b, `"error"`) {
		t.Fatalf("bad ref: %d %s", code, b)
	}
	if code, b := do("POST", "/api/lead/spawn", `{"lead":"alma:lead1","title":"R","brief":"b"}`); code != 201 || !strings.Contains(b, `"n":1`) {
		t.Fatalf("spawn: %d %s", code, b)
	}
	if code, b := do("GET", "/api/lead/status?lead=alma:lead1", ""); code != 200 || !strings.Contains(b, `"children"`) {
		t.Fatalf("status: %d %s", code, b)
	}
}

func TestHandoffStopsOnCanceledContext(t *testing.T) {
	r := newRig(t)
	r.f.threads["lead1"].messages = []Message{{Role: "user", Text: "investigate the bug"}}
	ctx, cancel := context.WithCancel(r.ctx)
	r.f.summarizeFn = func(c context.Context, _ string) (string, error) {
		cancel()
		return "", c.Err()
	}
	_, err := r.svc.Handoff(ctx, obj(t, `{"from":"alma:lead1","to":{"agent":"claude"}}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got err=%v, want context.Canceled", err)
	}
	if len(r.f.starts()) != 0 {
		t.Fatalf("canceled handoff must not start a target agent, got %d start(s)", len(r.f.starts()))
	}
}

func TestSpawnAndHandoffForwardCallerWorkspaceAndNewWorkspace(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{
		ID:          "hc:p10",
		WorkspaceID: "hc:w2",
		Agent:       "claude",
		AgentStatus: "idle",
		TurnTitle:   "Lead Chat",
		Cwd:         "/Users/me/code/alma",
	})

	// 1. Same-computer spawn from a herdr pane forwards caller_workspace, and omits new_workspace by default.
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"herdr:hc:p10","agent":"codex","cwd":"/tmp/wt-1","title":"WT 1","brief":"work"}`)))
	s0 := r.f.starts()[0]
	if s0.Val("caller_workspace") != "hc:w2" {
		t.Fatalf("expected caller_workspace hc:w2, got %s", jsonx.MarshalString(s0))
	}
	if s0.Has("new_workspace") {
		t.Fatalf("expected no new_workspace by default, got %s", jsonx.MarshalString(s0))
	}

	// 2. Explicit newWorkspace:true forwards new_workspace:true.
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"herdr:hc:p10","agent":"codex","cwd":"/Users/me/new-proj","newWorkspace":true,"title":"New","brief":"work"}`)))
	s1 := r.f.starts()[1]
	if s1.Val("new_workspace") != true || s1.Val("caller_workspace") != "hc:w2" {
		t.Fatalf("expected new_workspace:true and caller_workspace:hc:w2, got %s", jsonx.MarshalString(s1))
	}

	// 3. Cross-computer spawn does NOT forward local caller_workspace.
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"herdr:hc:p10","agent":"codex","computer":"mac1","cwd":"/Users/me/code/alma","new_workspace":true,"title":"Remote","brief":"work"}`)))
	r0 := r.f.sentRemote[0]
	if r0.Has("caller_workspace") {
		t.Fatalf("must not forward local caller_workspace across computers: %s", jsonx.MarshalString(r0))
	}
	if r0.Val("new_workspace") != true {
		t.Fatalf("expected new_workspace:true on remote spawn: %s", jsonx.MarshalString(r0))
	}

	// 4. Same-computer handoff forwards caller_workspace, workspace, and new_workspace when set.
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"herdr:hc:p10","to":{"agent":"codex","workspace":"alma","cwd":"/tmp/wt-2","newWorkspace":true},"note":"continue"}`)))
	s2 := r.f.starts()[2]
	if s2.Val("caller_workspace") != "hc:w2" || s2.Val("workspace") != "alma" || s2.Val("new_workspace") != true {
		t.Fatalf("unexpected handoff body: %s", jsonx.MarshalString(s2))
	}

	// 5. Cross-computer handoff does NOT forward local caller_workspace.
	must(r.svc.Handoff(r.ctx, obj(t, `{"from":"herdr:hc:p10","to":{"agent":"codex","computer":"mac1","cwd":"/Users/me/code/alma"},"note":"continue"}`)))
	r1 := r.f.sentRemote[1]
	if r1.Has("caller_workspace") {
		t.Fatalf("must not forward local caller_workspace on cross-computer handoff: %s", jsonx.MarshalString(r1))
	}
}

type statusCall struct {
	id           string
	includeReply bool
}

type countingFake struct {
	*fake
	mu    sync.Mutex
	calls []statusCall
}

func (c *countingFake) AlmaStatus(ctx context.Context, id string) *AlmaStatus {
	c.mu.Lock()
	c.calls = append(c.calls, statusCall{id: id, includeReply: true})
	c.mu.Unlock()
	return c.fake.AlmaStatus(ctx, id)
}

func (c *countingFake) AlmaStatusOpt(ctx context.Context, id string, includeReply bool) *AlmaStatus {
	c.mu.Lock()
	c.calls = append(c.calls, statusCall{id: id, includeReply: includeReply})
	c.mu.Unlock()
	st := c.fake.AlmaStatus(ctx, id)
	if st == nil {
		return nil
	}
	if !includeReply {
		return &AlmaStatus{State: st.State}
	}
	return st
}

func (c *countingFake) takeCalls() []statusCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]statusCall(nil), c.calls...)
	c.calls = nil
	return out
}

func TestSweepSkipsSettledHistoricalChildrenAndWakesOnActivity(t *testing.T) {
	dir := t.TempDir()
	now := &atomic.Int64{}
	now.Store(100_000_000)
	cf := &countingFake{fake: newFake()}
	cf.threads["leadActive"] = &fakeThread{title: "Active", state: "idle"}
	cf.threads["leadInactive"] = &fakeThread{title: "Inactive", state: "idle"}
	cf.threads["leadOld"] = &fakeThread{title: "Old", state: "idle"}
	for _, id := range []string{"a1", "a2", "a3", "i1", "o1"} {
		cf.threads[id] = &fakeThread{title: id, state: "done", reply: strp("done " + id)}
	}

	// Pre-populate leads.json with settled historical threads across:
	// - a recent active lead (3 settled children: a1, a2, a3)
	// - an inactive lead (1 settled child: i1)
	// - a stale active lead updated > 24h ago (1 settled child: o1)
	store := fmt.Sprintf(`{
 "version": 2,
 "leads": {
  "alma:leadActive": {"ref":"alma:leadActive","title":"Active","goal":"","active":true,"createdAt":99000000,"updatedAt":99900000,"children":[
   {"ref":"alma:a1","agent":"alma","computer":null,"title":"a1","origin":"spawn","brief":"","n":1,"createdAt":99000000,"archived":false,"lastState":"done","reportedState":"done"},
   {"ref":"alma:a2","agent":"alma","computer":null,"title":"a2","origin":"spawn","brief":"","n":2,"createdAt":99000000,"archived":false,"lastState":"done","reportedState":"done"},
   {"ref":"alma:a3","agent":"alma","computer":null,"title":"a3","origin":"spawn","brief":"","n":3,"createdAt":99000000,"archived":false,"lastState":"done","reportedState":"done"}
  ]},
  "alma:leadInactive": {"ref":"alma:leadInactive","title":"Inactive","goal":"","active":false,"createdAt":99000000,"updatedAt":99900000,"children":[
   {"ref":"alma:i1","agent":"alma","computer":null,"title":"i1","origin":"spawn","brief":"","n":1,"createdAt":99000000,"archived":false,"lastState":"done","reportedState":"done"}
  ]},
  "alma:leadOld": {"ref":"alma:leadOld","title":"Old","goal":"","active":true,"createdAt":1000,"updatedAt":1000,"children":[
   {"ref":"alma:o1","agent":"alma","computer":null,"title":"o1","origin":"spawn","brief":"","n":1,"createdAt":1000,"archived":false,"lastState":"done","reportedState":"done"}
  ]}
 },
 "handoffs": []
}`)
	leadsFile := filepath.Join(dir, "leads.json")
	if err := os.WriteFile(leadsFile, []byte(store), 0o644); err != nil {
		t.Fatal(err)
	}
	origModTime := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(leadsFile, origModTime, origModTime); err != nil {
		t.Fatal(err)
	}

	svc := New(Options{File: leadsFile, Host: cf, Now: now.Load, Tick: time.Hour, NoHooks: true, Sleep: noSleep})
	defer svc.Stop()
	ctx := context.Background()

	// Fast 5s ticks right after startup: ZERO AlmaStatus calls across all 5 settled threads.
	for range 10 {
		now.Add(5_000)
		svc.Sweep(ctx)
	}
	if calls := cf.takeCalls(); len(calls) != 0 {
		t.Fatalf("settled children polled on fast ticks: %+v", calls)
	}
	if st, err := os.Stat(leadsFile); err != nil || !st.ModTime().Equal(origModTime) {
		t.Fatalf("idle sweeps rewrote leads.json: err=%v mod=%v want=%v", err, st.ModTime(), origModTime)
	}

	// After settledPollMs (5m), only the recent active lead gets safety-net reconciliation,
	// capped at settledPollBatch (2) per sweep and with includeReply=false.
	now.Add(settledPollMs)
	svc.Sweep(ctx)
	calls := cf.takeCalls()
	if len(calls) != settledPollBatch {
		t.Fatalf("expected %d safety-net polls, got %+v", settledPollBatch, calls)
	}
	for _, c := range calls {
		if c.id == "i1" || c.id == "o1" {
			t.Fatalf("inactive or stale lead child %q should never be safety-net polled", c.id)
		}
		if c.includeReply {
			t.Fatalf("unchanged settled poll for %q unexpectedly requested reply=1", c.id)
		}
	}

	// Next fast tick picks up the remaining 3rd settled child of the recent active lead, then quiets down again.
	now.Add(5_000)
	svc.Sweep(ctx)
	calls = cf.takeCalls()
	if len(calls) != 1 || calls[0].includeReply {
		t.Fatalf("expected 1 remaining settled poll without reply, got %+v", calls)
	}
	now.Add(5_000)
	svc.Sweep(ctx)
	if calls := cf.takeCalls(); len(calls) != 0 {
		t.Fatalf("expected 0 polls after settled batch caught up, got %+v", calls)
	}

	// User sends a new message directly in settled thread i1 on inactive lead ->
	// ObserveThreadEvent wakes it immediately, fast-polls while running, and reports completion.
	cf.setThread("i1", "running", strp("working..."))
	svc.ObserveThreadEvent([]byte(`{"type":"thread_generating","data":{"id":"i1","isGenerating":true}}`))
	now.Add(5_000)
	svc.Sweep(ctx)
	calls = cf.takeCalls()
	if len(calls) != 1 || calls[0].id != "i1" {
		t.Fatalf("expected immediate wake poll for i1, got %+v", calls)
	}
	// Still running in "working" state -> subsequent poll skips reply extraction (includeReply=false).
	now.Add(5_000)
	svc.Sweep(ctx)
	calls = cf.takeCalls()
	if len(calls) != 1 || calls[0].id != "i1" || calls[0].includeReply {
		t.Fatalf("expected lightweight poll while working, got %+v", calls)
	}
	// Transition to done -> fetches reply=1 and reports to leadInactive.
	cf.setThread("i1", "done", strp("fresh answer"))
	now.Add(5_000)
	svc.Sweep(ctx)
	calls = cf.takeCalls()
	if len(calls) != 2 || calls[0] != (statusCall{id: "i1", includeReply: false}) || calls[1] != (statusCall{id: "i1", includeReply: true}) {
		t.Fatalf("expected status probe then reply fetch on stop transition, got %+v", calls)
	}
	if ts := cf.turns(); len(ts) != 1 || ts[0].threadID != "leadInactive" || !strings.Contains(ts[0].text, "fresh answer") {
		t.Fatalf("unexpected lead report after wake: %+v", ts)
	}
	// Settled again -> next fast ticks do 0 polls.
	now.Add(5_000)
	svc.Sweep(ctx)
	if calls := cf.takeCalls(); len(calls) != 0 {
		t.Fatalf("re-settled child i1 still polled: %+v", calls)
	}
}

func TestSweepDeduplicatesSharedChildRef(t *testing.T) {
	dir := t.TempDir()
	now := &atomic.Int64{}
	now.Store(1_000_000)
	cf := &countingFake{fake: newFake()}
	cf.threads["l1"] = &fakeThread{title: "L1", state: "idle"}
	cf.threads["l2"] = &fakeThread{title: "L2", state: "idle"}
	cf.threads["shared"] = &fakeThread{title: "Shared", state: "running", reply: strp("working")}

	store := `{
 "version": 2,
 "leads": {
  "alma:l1": {"ref":"alma:l1","title":"L1","goal":"","active":true,"createdAt":1,"updatedAt":1000000,"children":[
   {"ref":"alma:shared","agent":"alma","computer":null,"title":"Shared","origin":"spawn","brief":"","n":1,"createdAt":1,"archived":false,"lastState":"working","reportedState":""}
  ]},
  "alma:l2": {"ref":"alma:l2","title":"L2","goal":"","active":true,"createdAt":1,"updatedAt":1000000,"children":[
   {"ref":"alma:shared","agent":"alma","computer":null,"title":"Shared","origin":"spawn","brief":"","n":1,"createdAt":1,"archived":false,"lastState":"working","reportedState":""}
  ]}
 },
 "handoffs": []
}`
	leadsFile := filepath.Join(dir, "leads.json")
	if err := os.WriteFile(leadsFile, []byte(store), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := New(Options{File: leadsFile, Host: cf, Now: now.Load, Tick: time.Hour, NoHooks: true, Sleep: noSleep})
	defer svc.Stop()
	svc.Sweep(context.Background())
	if calls := cf.takeCalls(); len(calls) != 1 || calls[0].id != "shared" {
		t.Fatalf("expected 1 deduplicated poll for shared ref, got %+v", calls)
	}
}

type isolatedFake struct {
	*fake
	created []struct {
		projectID         string
		leadParentID      string
		preserveNoProject bool
		isolated          bool
	}
	sent []struct {
		threadID     string
		text         string
		fromThreadID string
	}
}

func (f *isolatedFake) CreateLeadThread(ctx context.Context, title, projectID, model, effort, leadParentID string, preserveNoProject, isolated bool) (string, error) {
	f.created = append(f.created, struct {
		projectID         string
		leadParentID      string
		preserveNoProject bool
		isolated          bool
	}{projectID, leadParentID, preserveNoProject, isolated})
	return f.fake.CreateThread(ctx, title, projectID, model, effort)
}

func (f *isolatedFake) SendAlma(ctx context.Context, id, text, fromThreadID, model, effort string) (int, any) {
	f.sent = append(f.sent, struct {
		threadID     string
		text         string
		fromThreadID string
	}{id, text, fromThreadID})
	return f.fake.SendAlma(ctx, id, text, fromThreadID, model, effort)
}

func TestSpawnIsolatedBlindReview(t *testing.T) {
	dir := t.TempDir()
	f := &isolatedFake{fake: newFake()}
	f.threads["leadInvest"] = &fakeThread{title: "NVDA 持仓与估值研究", projectID: "proj-invest", cwd: "/invest", state: "idle"}
	svc := New(Options{File: filepath.Join(dir, "leads.json"), Host: f, Tick: time.Hour, NoHooks: true, Sleep: noSleep})
	defer svc.Stop()
	ctx := context.Background()

	start := jsonx.NewObject()
	start.Set("ref", "alma:leadInvest")
	if _, err := svc.StartLead(ctx, start); err != nil {
		t.Fatal(err)
	}

	// Coding agents reject --isolated.
	bad := jsonx.NewObject()
	bad.Set("lead", "alma:leadInvest")
	bad.Set("agent", "claude")
	bad.Set("isolated", true)
	bad.Set("title", "Bad")
	bad.Set("brief", "No")
	if _, err := svc.Spawn(ctx, bad); err == nil || !strings.Contains(err.Error(), "--isolated is only supported for Alma chats") {
		t.Fatalf("expected error for --agent claude --isolated, got %v", err)
	}

	sp := jsonx.NewObject()
	sp.Set("lead", "alma:leadInvest")
	sp.Set("isolated", true)
	sp.Set("title", "Independent Valuation")
	sp.Set("brief", "Value Company X from anonymous financials.")
	view, err := svc.Spawn(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	if view.Val("isolated") != true {
		t.Fatalf("expected view.isolated=true, got %v", view)
	}
	if len(f.created) != 1 || f.created[0].projectID != "" || f.created[0].leadParentID != "leadInvest" || !f.created[0].preserveNoProject || !f.created[0].isolated {
		t.Fatalf("unexpected CreateLeadThread args: %+v", f.created)
	}
	if len(f.sent) != 1 || f.sent[0].fromThreadID != "" {
		t.Fatalf("expected empty fromThreadID on isolated spawn, got %+v", f.sent)
	}
	if strings.Contains(f.sent[0].text, "NVDA") || strings.Contains(f.sent[0].text, "leadInvest") || !strings.Contains(f.sent[0].text, "isolated blind-review thread") {
		t.Fatalf("unexpected isolated child brief: %q", f.sent[0].text)
	}

	// Follow-up send also omits fromThreadID.
	snd := jsonx.NewObject()
	snd.Set("lead", "alma:leadInvest")
	snd.Set("child", "#1")
	snd.Set("text", "Check WACC sensitivity.")
	if _, err := svc.Send(ctx, snd); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 2 || f.sent[1].fromThreadID != "" {
		t.Fatalf("expected empty fromThreadID on isolated follow-up send, got %+v", f.sent)
	}

	lctx, ok := svc.ContextFor("leadInvest")
	if !ok || !strings.Contains(lctx, "Alma, isolated") || !strings.Contains(lctx, "--isolated") {
		t.Fatalf("lead context missing isolated indicator/docs: %q", lctx)
	}
}

func TestSpawnCodingAgentEffortForwardingAndValidation(t *testing.T) {
	dir := t.TempDir()
	f := newFake()
	f.threads["lead1"] = &fakeThread{title: "Lead", projectID: "p1", cwd: "/code/app", state: "idle"}
	svc := New(Options{File: filepath.Join(dir, "leads.json"), Host: f, Tick: time.Hour, NoHooks: true, Sleep: noSleep})
	defer svc.Stop()
	ctx := context.Background()

	st := jsonx.NewObject()
	st.Set("ref", "alma:lead1")
	if _, err := svc.StartLead(ctx, st); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		agent, model, effort string
		want                 []string
	}{
		{"claude", "opus", "high", []string{"--model", "opus", "--effort", "high"}},
		{"codex", "", "xhigh", []string{"-c", "model_reasoning_effort=xhigh"}},
		{"pi", "", "minimal", []string{"--thinking", "minimal"}},
		{"omp", "", "off", []string{"--thinking", "off"}},
		{"agy", "", "max", []string{"--effort", "max"}},
		{"grok", "", "high", []string{"--reasoning-effort", "high"}},
		{"codebuddy", "", "max", []string{"--effort", "max"}},
	}
	for _, tc := range cases {
		sp := jsonx.NewObject()
		sp.Set("lead", "alma:lead1")
		sp.Set("agent", tc.agent)
		if tc.model != "" {
			sp.Set("model", tc.model)
		}
		sp.Set("effort", tc.effort)
		sp.Set("title", "T-"+tc.agent)
		sp.Set("brief", "do it")
		if _, err := svc.Spawn(ctx, sp); err != nil {
			t.Fatalf("%s/%s: %v", tc.agent, tc.effort, err)
		}
		last := f.herdrStarts[len(f.herdrStarts)-1]
		rawArgs, _ := last.Val("args").([]any)
		var got []string
		for _, a := range rawArgs {
			s, _ := a.(string)
			got = append(got, s)
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Fatalf("%s/%s: args=%v want=%v", tc.agent, tc.effort, got, tc.want)
		}
	}

	badAgent := jsonx.NewObject()
	badAgent.Set("lead", "alma:lead1")
	badAgent.Set("agent", "opencode")
	badAgent.Set("effort", "high")
	badAgent.Set("title", "Bad1")
	badAgent.Set("brief", "x")
	if _, err := svc.Spawn(ctx, badAgent); err == nil || !strings.Contains(err.Error(), "--effort is not supported for --agent opencode") {
		t.Fatalf("expected unsupported agent error, got %v", err)
	}

	badLevel := jsonx.NewObject()
	badLevel.Set("lead", "alma:lead1")
	badLevel.Set("agent", "codex")
	badLevel.Set("effort", "max")
	badLevel.Set("title", "Bad2")
	badLevel.Set("brief", "x")
	if _, err := svc.Spawn(ctx, badLevel); err == nil || !strings.Contains(err.Error(), "effort for codex is") {
		t.Fatalf("expected unsupported level error, got %v", err)
	}
}

func TestLeadSendAndHandoffEffort(t *testing.T) {
	dir := t.TempDir()
	f := newFake()
	f.threads["lead1"] = &fakeThread{
		title:     "Lead",
		projectID: "p1",
		cwd:       "/code/app",
		state:     "idle",
		messages:  []Message{{Role: "user", Text: "Plan it"}},
	}
	svc := New(Options{File: filepath.Join(dir, "leads.json"), Host: f, Tick: time.Hour, NoHooks: true, Sleep: noSleep})
	defer svc.Stop()
	ctx := context.Background()

	st := jsonx.NewObject()
	st.Set("ref", "alma:lead1")
	if _, err := svc.StartLead(ctx, st); err != nil {
		t.Fatal(err)
	}

	sp := jsonx.NewObject()
	sp.Set("lead", "alma:lead1")
	sp.Set("title", "Alma Child")
	sp.Set("brief", "do it")
	sp.Set("effort", "low")
	child, err := svc.Spawn(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	childRef, _ := child.Val("ref").(string)

	// Explicit effort on Send overrides child default.
	sd1 := jsonx.NewObject()
	sd1.Set("lead", "alma:lead1")
	sd1.Set("child", childRef)
	sd1.Set("text", "dig deeper")
	sd1.Set("effort", "xhigh")
	if _, err := svc.Send(ctx, sd1); err != nil {
		t.Fatal(err)
	}
	if got := f.sentEfforts[len(f.sentEfforts)-1]; got != "xhigh" {
		t.Fatalf("send effort = %q, want xhigh", got)
	}

	// reasoningEffort alias works too.
	sd2 := jsonx.NewObject()
	sd2.Set("lead", "alma:lead1")
	sd2.Set("child", childRef)
	sd2.Set("text", "max it")
	sd2.Set("reasoningEffort", "max")
	if _, err := svc.Send(ctx, sd2); err != nil {
		t.Fatal(err)
	}
	if got := f.sentEfforts[len(f.sentEfforts)-1]; got != "max" {
		t.Fatalf("send reasoningEffort alias = %q, want max", got)
	}

	// Steered send with explicit effort returns ignored + warning; without explicit effort stays clean.
	f.nextSendSteered = true
	sdWarn := jsonx.NewObject()
	sdWarn.Set("lead", "alma:lead1")
	sdWarn.Set("child", childRef)
	sdWarn.Set("text", "mid")
	sdWarn.Set("effort", "high")
	outWarn, err := svc.Send(ctx, sdWarn)
	if err != nil {
		t.Fatal(err)
	}
	if outWarn.Val("steered") != true || !strings.Contains(jsonx.ToString(outWarn.Val("warning")), "steered") {
		t.Fatalf("expected steered warning, got %s", jsonx.MarshalString(outWarn))
	}
	f.nextSendSteered = true
	sdPlain := jsonx.NewObject()
	sdPlain.Set("lead", "alma:lead1")
	sdPlain.Set("child", childRef)
	sdPlain.Set("text", "mid2")
	outPlain, err := svc.Send(ctx, sdPlain)
	if err != nil {
		t.Fatal(err)
	}
	if outPlain.Val("steered") != true || outPlain.Has("warning") {
		t.Fatalf("plain steered send should not warn: %s", jsonx.MarshalString(outPlain))
	}

	// Invalid effort on Alma child returns 400.
	sdBad := jsonx.NewObject()
	sdBad.Set("lead", "alma:lead1")
	sdBad.Set("child", childRef)
	sdBad.Set("text", "oops")
	sdBad.Set("effort", "bogus")
	if _, err := svc.Send(ctx, sdBad); err == nil || !strings.Contains(err.Error(), "effort is") {
		t.Fatalf("expected invalid effort error, got %v", err)
	}

	// Explicit effort on existing coding-agent child returns 400.
	spCodex := jsonx.NewObject()
	spCodex.Set("lead", "alma:lead1")
	spCodex.Set("agent", "codex")
	spCodex.Set("title", "Codex Child")
	spCodex.Set("brief", "code")
	codexChild, err := svc.Spawn(ctx, spCodex)
	if err != nil {
		t.Fatal(err)
	}
	sdCodex := jsonx.NewObject()
	sdCodex.Set("lead", "alma:lead1")
	sdCodex.Set("child", codexChild.Val("ref"))
	sdCodex.Set("text", "more")
	sdCodex.Set("effort", "high")
	if _, err := svc.Send(ctx, sdCodex); err == nil || !strings.Contains(err.Error(), "--effort cannot be changed on an existing codex chat") {
		t.Fatalf("expected coding-agent send effort error, got %v", err)
	}

	// Handoff to Alma persists & sends effort.
	hoAlma := jsonx.NewObject()
	hoAlma.Set("from", "alma:lead1")
	toAlma := jsonx.NewObject()
	toAlma.Set("agent", "alma")
	toAlma.Set("effort", "xhigh")
	hoAlma.Set("to", toAlma)
	hoAlma.Set("note", "continue")
	hoOut, err := svc.Handoff(ctx, hoAlma)
	if err != nil {
		t.Fatal(err)
	}
	targetObj, _ := hoOut.Val("target").(*jsonx.Object)
	openObj, _ := targetObj.Val("open").(*jsonx.Object)
	hoTid, _ := openObj.Val("threadId").(string)
	if f.threads[hoTid].effort != "xhigh" || f.sentEfforts[len(f.sentEfforts)-1] != "xhigh" {
		t.Fatalf("handoff alma effort: thread=%q sent=%q", f.threads[hoTid].effort, f.sentEfforts[len(f.sentEfforts)-1])
	}

	// Handoff to coding agent forwards native effort args alongside --model.
	hoClaude := jsonx.NewObject()
	hoClaude.Set("from", "alma:lead1")
	toClaude := jsonx.NewObject()
	toClaude.Set("agent", "claude")
	toClaude.Set("model", "opus")
	toClaude.Set("effort", "high")
	hoClaude.Set("to", toClaude)
	hoClaude.Set("note", "go")
	if _, err := svc.Handoff(ctx, hoClaude); err != nil {
		t.Fatal(err)
	}
	last := f.herdrStarts[len(f.herdrStarts)-1]
	if got := jsonx.MarshalString(last.Val("args")); got != `["--model","opus","--effort","high"]` {
		t.Fatalf("handoff claude args = %s", got)
	}

	// Handoff rejects unsupported coding-agent effort / invalid level.
	hoBad := jsonx.NewObject()
	hoBad.Set("from", "alma:lead1")
	toBad := jsonx.NewObject()
	toBad.Set("agent", "codex")
	toBad.Set("effort", "max")
	hoBad.Set("to", toBad)
	hoBad.Set("note", "go")
	if _, err := svc.Handoff(ctx, hoBad); err == nil || !strings.Contains(err.Error(), "effort for codex is") {
		t.Fatalf("expected handoff invalid effort error, got %v", err)
	}
}

// A done Codex thread whose agent quit to a shell (disconnected) reads as
// stopped, not as needing the user, so it is not reported again
// (Discord: lzyleo.).
func TestDisconnectedPaneIsNotNeedsYou(t *testing.T) {
	p := &Pane{Agent: "codex", AgentStatus: "blocked", BlockedKind: "disconnected"}
	if got := herdrState(&herdrPane{agent: p.Agent, status: p.threadStatus()}, true, false); got != "idle" {
		t.Fatalf("disconnected pane: %q, want idle", got)
	}
	ask := &Pane{Agent: "codex", AgentStatus: "blocked", BlockedKind: "permission"}
	if got := herdrState(&herdrPane{agent: ask.Agent, status: ask.threadStatus()}, true, false); got != "needs_you" {
		t.Fatalf("a permission prompt: %q, want needs_you", got)
	}
}

// A shell script reads an unquoted #2 as a comment, so the command went out
// with no thread at all (Discord: Been).
func TestCommandsNameThreadsWithoutAHash(t *testing.T) {
	reply := "ok"
	r := reportText([]reportItem{{n: 2, title: "Tests", agent: "codex", state: "done", lastReply: &reply}}, 0)
	if !strings.Contains(r, "`alma lead read <n>`") || !strings.Contains(r, "`alma lead send <n>`") {
		t.Errorf("the report no longer names the commands: %s", r)
	}
	for _, f := range []string{"core.go", "pull.go", "../legion/core.go", "../legion/ops.go", "../herdr/skillinstall.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := regexp.MustCompile(`alma lead \w+ \[?#.{0,20}`).Find(b); m != nil {
			t.Errorf("%s: %s", f, m)
		}
	}
}

func TestAttachRejectsCycles(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c"} {
		r.f.threads[id] = &fakeThread{title: id, state: "idle"}
	}
	attach := func(lead, child string) error {
		_, err := r.svc.Attach(r.ctx, obj(t, `{"lead":"`+lead+`","child":"`+child+`"}`))
		return err
	}
	reject := func(lead, child string) {
		t.Helper()
		before := js(r.svc.storeJSON())
		if err := attach(lead, child); status(err) != 400 {
			t.Errorf("attach %s under %s: got %v, want 400", child, lead, err)
		}
		if js(r.svc.storeJSON()) != before {
			t.Errorf("rejecting %s under %s changed the lead store", child, lead)
		}
	}
	reject("alma:a", "alma://thread/a")
	must(r.svc.Attach(r.ctx, obj(t, `{"lead":"alma:a","child":"alma:b"}`)))
	reject("alma:b", "alma:a")
	must(r.svc.Attach(r.ctx, obj(t, `{"lead":"alma:b","child":"alma:c"}`)))
	reject("alma://thread/c", "alma:a")
	must(r.svc.Archive(r.ctx, obj(t, `{"lead":"alma:a","child":"#1"}`)))
	reject("alma:c", "alma://thread/a")
	// Restore b, then move c up a level. Neither creates a cycle.
	got := must(r.svc.Attach(r.ctx, obj(t, `{"lead":"alma:a","child":"alma:b"}`)))
	expectAt(t, got, map[string]any{"archived": false, "n": 1})
	if err := attach("alma:a", "alma:c"); err != nil || len(r.svc.AlmaChildren("b")) != 0 || len(r.svc.AlmaChildren("a")) != 2 {
		t.Fatalf("reparent c: %v", err)
	}
}

func TestAttachWithExistingCycle(t *testing.T) {
	r := newRig(t)
	store := `{"version":2,"leads":{
		"alma:a":{"children":[{"ref":"herdr:w1:p5"}]},
		"herdr:w1:p5":{"children":[{"ref":"alma://thread/a"},{"ref":"alma:b"}]}
	}}`
	if err := os.WriteFile(filepath.Join(r.dir, "leads.json"), []byte(store), 0600); err != nil {
		t.Fatal(err)
	}
	s := r.open(Options{})
	t.Cleanup(s.Stop)
	if _, err := s.Attach(r.ctx, obj(t, `{"lead":"alma:b","child":"alma:a"}`)); status(err) != 400 {
		t.Fatalf("closing another cycle: %v", err)
	}
	// Moving the pane under an unrelated lead breaks the old cycle.
	must(s.Attach(r.ctx, obj(t, `{"lead":"alma:lead1","child":"herdr:w1:p5"}`)))
}

type attachBarrier struct {
	*fake
	entered chan struct{}
	resume  chan struct{}
}

func (h *attachBarrier) AlmaStatus(ctx context.Context, id string) *AlmaStatus {
	if id == "other" {
		close(h.entered)
		<-h.resume
	}
	return h.fake.AlmaStatus(ctx, id)
}

func TestConcurrentOppositeAttaches(t *testing.T) {
	r := newRig(t)
	r.f.threads["other"] = &fakeThread{title: "Other", state: "idle"}
	h := &attachBarrier{r.f, make(chan struct{}), make(chan struct{})}
	s := r.open(Options{Host: h})
	t.Cleanup(s.Stop)
	first := obj(t, `{"lead":"alma:lead1","child":"alma:other"}`)
	result := make(chan error, 1)
	go func() {
		_, err := s.Attach(r.ctx, first)
		result <- err
	}()
	// Commit the opposite link while the first attachment refreshes its child.
	select {
	case <-h.entered:
	case err := <-result:
		t.Fatalf("attach returned before refresh: %v", err)
	}
	_, err := s.Attach(r.ctx, obj(t, `{"lead":"alma:other","child":"alma:lead1"}`))
	close(h.resume)
	if got := <-result; err != nil || status(got) != 400 {
		t.Fatalf("expected the interrupted attach to fail, got %v and %v", got, err)
	}
	if s.IsChild("alma:other") || !s.IsChild("alma:lead1") || s.leads["alma:lead1"] != nil {
		t.Fatal("rejected attach changed the hierarchy")
	}
}
