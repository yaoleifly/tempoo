package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

var recapT0 = float64(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli())

func recapAt(min float64) string {
	return time.UnixMilli(int64(recapT0 + min*60_000)).UTC().Format("2006-01-02T15:04:05.000Z")
}

var recapLater = recapT0 + 60*60_000

func recapChat() []*herdrtranscript.Item {
	in := jsonx.NewObject()
	in.Set("command", "pnpm test login")
	return []*herdrtranscript.Item{
		{ID: "u1", Kind: "user", Time: recapAt(0), Text: "fix the flaky login test"},
		{ID: "t1", Kind: "tool", Time: recapAt(1), Tool: herdrtranscript.NewTool("id", "t1", "name", "Bash", "input", in, "done", true, "is_error", true)},
		{ID: "a1", Kind: "assistant", Time: recapAt(2), Text: "The test raced the session cookie; I added a wait and it passes now."},
	}
}

func idle(prev *Recap) RecapPlanOptions {
	return RecapPlanOptions{Now: recapLater, Status: "idle", Prev: prev}
}

func TestPlanRecap(t *testing.T) {
	// Due once the agent has been quiet a while, hung after the last item.
	plan := PlanRecap(recapChat(), idle(nil))
	if !plan.Due || plan.After != "a1" {
		t.Fatal(plan)
	}
	for _, want := range []string{"User: fix the flaky login test", "Tool Bash: pnpm test login (failed)", "Agent: The test raced"} {
		if !strings.Contains(plan.Conversation, want) {
			t.Errorf("conversation lacks %q: %q", want, plan.Conversation)
		}
	}
	// Waits while the agent works or was active just now.
	reason := func(items []*herdrtranscript.Item, o RecapPlanOptions) string {
		p := PlanRecap(items, o)
		if p.Due {
			return "due"
		}
		return p.Reason
	}
	if got := reason(recapChat(), RecapPlanOptions{Now: recapLater, Status: "working"}); got != "busy" {
		t.Error(got)
	}
	if got := reason(recapChat(), RecapPlanOptions{Now: recapT0 + 3*60_000, Status: "idle"}); got != "recent" {
		t.Error(got)
	}
	if got := reason(recapChat(), RecapPlanOptions{Now: recapLater, LastActivity: recapLater - RecapAwayMS + 1, Status: "idle"}); got != "recent" {
		t.Error(got)
	}
	// No second recap for the same spot, none with nothing new since.
	prev := &Recap{ID: "r", Text: "x", Time: recapAt(30), After: "a1", HasAsk: true}
	if got := reason(recapChat(), idle(prev)); got != "nothing_new" {
		t.Error(got)
	}
	more := append(recapChat(), &herdrtranscript.Item{ID: "u2", Kind: "user", Time: recapAt(40), Text: "thanks"})
	if got := reason(more, idle(prev)); got != "nothing_new" {
		t.Error(got)
	}
	answered := append(more, &herdrtranscript.Item{ID: "a2", Kind: "assistant", Time: recapAt(41), Text: "Anytime."})
	if p := PlanRecap(answered, idle(prev)); !p.Due || p.After != "a2" || !strings.HasPrefix(p.Conversation, "Earlier recap: x") {
		t.Error(p)
	}
	// One from before recaps said what the session is for is written again.
	askless := &Recap{ID: "r", Text: "x", Time: recapAt(30), After: "a1"}
	if p := PlanRecap(recapChat(), idle(askless)); !p.Due || p.After != "a1" || strings.Contains(p.Conversation, "Earlier recap") {
		t.Error(p)
	}
	// Claude Code's own recap.
	native := append(recapChat(), &herdrtranscript.Item{ID: "r1", Kind: "recap", Time: recapAt(30), Text: "Fixed the login test."})
	if got := reason(native, idle(nil)); got != "native" {
		t.Error(got)
	}
	// A one-line exchange.
	hi := []*herdrtranscript.Item{{ID: "u1", Kind: "user", Time: recapAt(0), Text: "hi"}, {ID: "a1", Kind: "assistant", Time: recapAt(0), Text: "Hello!"}}
	if got := reason(hi, idle(nil)); got != "nothing_new" {
		t.Error(got)
	}
	// Alma's lead-mode notes are left out of what the model reads.
	notes := append(recapChat(),
		&herdrtranscript.Item{ID: "n1", Kind: "user", Time: recapAt(3), Text: "Lead mode is off for this conversation: you can do things yourself."},
		&herdrtranscript.Item{ID: "a2", Kind: "assistant", Time: recapAt(3), Text: "Understood."})
	if text := RecapConversation(notes, nil); strings.Contains(text, "Lead mode") || strings.Contains(text, "Understood") {
		t.Error(text)
	}
}

func TestRecapConversationClipping(t *testing.T) {
	items := recapChat()
	items[0].Text = "Request: " + strings.Repeat("x", 1800) + " Check the final column."
	items[2].Text = "Completed: " + strings.Repeat("😀", 1000) + " All checks passed."
	plan := PlanRecap(items, idle(nil))
	if !plan.Due || plan.After != "a1" {
		t.Fatal(plan)
	}
	for _, want := range []string{"User: Request:", "Check the final column.", "Agent: Completed:", "All checks passed."} {
		if !strings.Contains(plan.Conversation, want) {
			t.Errorf("conversation lacks %q", want)
		}
	}
	if strings.Count(plan.Conversation, "[…excerpt clipped for recap…]") != 2 || strings.ContainsRune(plan.Conversation, 0xFFFD) {
		t.Error("expected two excerpt markers and intact Unicode")
	}
	if strings.Contains(plan.Conversation, "Interrupted") {
		t.Error("a completed reply should have no interruption notice")
	}
	items = append(items, &herdrtranscript.Item{ID: "n", Kind: "notice", Text: "Interrupted"})
	if interrupted := PlanRecap(items, idle(nil)); !interrupted.Due || !strings.Contains(interrupted.Conversation, "Notice: Interrupted") {
		t.Error("expected a real interruption notice to reach the model")
	}
	if !strings.Contains(RecapSystem, "explicit evidence") {
		t.Error("prompt must require evidence of interruption")
	}
}

func TestRecapConversationBudget(t *testing.T) {
	var items []*herdrtranscript.Item
	for range 20 {
		items = append(items, &herdrtranscript.Item{ID: "x", Kind: "assistant", Text: strings.Repeat("😀", 700) + " done."})
	}
	prev := &Recap{Text: "Previous work. " + strings.Repeat("😀", 6500)}
	text := RecapConversation(items, prev)
	if len(u16(text)) > 12_000 || !strings.HasPrefix(text, "Earlier recap: Previous work.") ||
		!strings.Contains(text, "[…excerpt clipped for recap…]") || !strings.HasSuffix(text, " done.") ||
		strings.ContainsRune(text, 0xFFFD) {
		t.Error("expected a bounded excerpt with the earlier recap, newest ending and intact Unicode")
	}
}

func TestCleanRecap(t *testing.T) {
	for raw, want := range map[string]string{
		"Recap: **Fixed** the test.\nNext I will ship it.": "Fixed the test. Next I will ship it.",
		"回顾：修好了登录测试，接下来发版。":                                "修好了登录测试，接下来发版。",
		"  ":                                    "",
		"":                                      "",
		"<p>SUMMARY :  done</p> `x`":            "done x",
		strings.Repeat("a", 599) + "  bbbbbbbb": strings.Repeat("a", 599) + "…",
		strings.Repeat("a", 599) + "😀 done":     strings.Repeat("a", 599) + "…",
	} {
		if got := CleanRecap(raw); got != want {
			t.Errorf("%q: %q, want %q", raw, got, want)
		}
	}
}

func TestRecapOpening(t *testing.T) {
	text := RecapOpening(recapChat())
	if text != "User: fix the flaky login test\n\nAgent: The test raced the session cookie; I added a wait and it passes now." {
		t.Error(text)
	}
	// A picture alone: the reply says what it was.
	pic := []*herdrtranscript.Item{
		{ID: "u1", Kind: "user", Images: make([]herdrtranscript.Image, 1)},
		{ID: "a1", Kind: "assistant", Text: "The page says why the model got worse; I will add that to the routes page."},
		{ID: "u2", Kind: "user", Text: "继续"},
		{ID: "u3", Kind: "user", Text: "把路由页的说明也改掉"},
	}
	if text := RecapOpening(pic); !strings.Contains(text, "User: (only a picture or a file, no words)\n\nAgent: The page says why") {
		t.Error(text)
	}
	// Three messages at most; a command with its task is one.
	many := []*herdrtranscript.Item{
		{ID: "n0", Kind: "notice", Text: "/model", Command: "input"},
		{ID: "n1", Kind: "notice", Text: "/loop 30m check the deploy", Command: "input"},
		{ID: "u2", Kind: "user", Text: "do two things"},
		{ID: "u3", Kind: "user", Text: "do three things"},
		{ID: "u4", Kind: "user", Text: "do four things"},
	}
	if text := RecapOpening(many); text != "User: /loop 30m check the deploy\n\nUser: do two things\n\nUser: do three things" {
		t.Error(text)
	}
}

func TestReadRecap(t *testing.T) {
	for raw, want := range map[string][2]string{
		"Ask: fix the flaky login test\nRecap: Fixed; next I will run the full suite.": {"fix the flaky login test", "Fixed; next I will run the full suite."},
		"**Ask:** 路由页说明降智的根源；后来又改了发版脚本\n\n**Recap:** 已随 v0.1.7404 发布。\n你可以更新后确认。":      {"路由页说明降智的根源；后来又改了发版脚本", "已随 v0.1.7404 发布。 你可以更新后确认。"},
		"原始需求：修登录测试\n回顾：修好了。":                                                          {"修登录测试", "修好了。"},
		"원래 요청: 로그인 테스트 수정\n요약: 고쳤어요.":                                                 {"로그인 테스트 수정", "고쳤어요."},
		"Ask: 없음\nRecap: 고쳤어요.":                                                        {"", "고쳤어요."},
		"Ask: fix the login test Recap: Fixed.":                                        {"fix the login test", "Fixed."},
		"Ask: fix the login test\nFixed; nothing is waiting on you.":                   {"fix the login test", "Fixed; nothing is waiting on you."},
		"Recap: Fixed the test.":             {"", "Fixed the test."},
		"Fixed the test. Ask me to ship it.": {"", "Fixed the test. Ask me to ship it."},
		"Ask: (unknown)\nRecap: Fixed.":      {"", "Fixed."},
		"Ask: 不明确。\nRecap: Fixed.":           {"", "Fixed."},
		"Ask:\nRecap: Fixed.":                {"", "Fixed."},
		"Ask: fix the login test":            {"", ""},
		"":                                   {"", ""},
	} {
		if ask, text := ReadRecap(raw); ask != want[0] || text != want[1] {
			t.Errorf("%q: %q %q, want %q", raw, ask, text, want)
		}
	}
}

// What the session was for is kept with the recap; one from before that is
// written again in its place, once.
func TestRecapAsk(t *testing.T) {
	file := filepath.Join(t.TempDir(), "recaps.json")
	os.WriteFile(file, []byte(`{"s1":[{"id":"r","text":"Fixed.","time":"2026-12-09T10:30:00.000Z","after":"a1"}]}`), 0o644)
	var asked []string
	x := NewRecaps(RecapsOptions{
		Write: func(c string) (string, error) {
			asked = append(asked, c)
			return "Ask: make the signup page load faster\nRecap: Fixed the login test too.", nil
		},
		File:  file,
		Now:   func() float64 { return recapLater },
		After: func(float64, func()) func() { return func() {} },
	})
	heads := 0
	head := func() []*herdrtranscript.Item {
		heads++
		return []*herdrtranscript.Item{{ID: "u0", Kind: "user", Text: "the signup page takes 8 s to load, make it fast"}}
	}
	if got := x.Ensure("s1", recapChat(), recapLater, 0, "idle", head); !got.Made {
		t.Fatal(got)
	}
	if got := x.Ensure("s1", recapChat(), recapLater, 0, "idle", head); got.Reason != "nothing_new" || heads != 1 {
		t.Fatal(got, heads)
	}
	list := x.Of("s1")
	if len(list) != 1 || list[0].Ask != "make the signup page load faster" || list[0].Text != "Fixed the login test too." {
		t.Fatal(list)
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "How the session began:\n\nUser: the signup page takes 8 s") ||
		!strings.Contains(asked[0], "\n\n----\n\nThe latest turns:\n\nUser: fix the flaky login test") {
		t.Fatal(asked)
	}
	x.Save()
	if got := NewRecaps(RecapsOptions{File: file}).Of("s1"); len(got) != 1 || got[0] != list[0] {
		t.Fatal(got)
	}
	// Never the user's own message: no line when the model gives none, or
	// makes it up; the summary from before when there is one.
	for _, raw := range []string{"Fixed the login test.", "Ask: 行乐\nRecap: Fixed the login test.", "Ask: none\nRecap: Fixed the login test."} {
		y := NewRecaps(RecapsOptions{Write: func(string) (string, error) { return raw, nil }})
		y.Ensure("s", recapChat(), recapLater, 0, "idle", nil)
		if r := y.Of("s")[0]; r.Ask != "" || !r.HasAsk {
			t.Error(raw, r)
		}
	}
	raw := "Ask: stop the login test failing at random\nRecap: Fixed."
	z := NewRecaps(RecapsOptions{Write: func(string) (string, error) { return raw, nil }})
	z.Ensure("s", recapChat(), recapLater, 0, "idle", nil)
	raw = "Recap: The signup form works too."
	z.Ensure("s", append(recapChat(),
		&herdrtranscript.Item{ID: "u2", Kind: "user", Text: "now the signup form"},
		&herdrtranscript.Item{ID: "a2", Kind: "assistant", Text: "The signup form works too."}), recapLater, 0, "idle", nil)
	if got := z.Of("s"); len(got) != 2 || got[1].After != "a2" || got[1].Ask != "stop the login test failing at random" {
		t.Error(got)
	}
}

func TestRecaps(t *testing.T) {
	file := filepath.Join(t.TempDir(), "recaps.json")
	release := make(chan string)
	var calls atomic.Int32
	x := NewRecaps(RecapsOptions{
		Write: func(string) (string, error) { calls.Add(1); return <-release, nil },
		File:  file,
		Now:   func() float64 { return recapLater },
		After: func(float64, func()) func() { return func() {} },
	})
	var wg sync.WaitGroup
	res := make([]RecapResult, 2)
	waiters := func() int {
		x.mu.Lock()
		defer x.mu.Unlock()
		if job := x.writing["s1"]; job != nil {
			return job.waiters
		}
		return -1
	}
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = x.Ensure("s1", recapChat(), recapLater, 0, "idle", nil)
		}()
		for want := i; waiters() < want || calls.Load() == 0; {
			time.Sleep(time.Millisecond)
		}
	}
	release <- "Recap: Fixed the flaky login test; next I will run the full suite."
	wg.Wait()
	if !res[0].Made || !res[1].Made || calls.Load() != 1 {
		t.Fatal(res, calls.Load())
	}
	if got := x.Ensure("s1", recapChat(), recapLater, 0, "idle", nil); got.Made || got.Reason != "nothing_new" {
		t.Fatal(got)
	}
	list := x.Of("s1")
	if len(list) != 1 || list[0].After != "a1" || list[0].Text != "Fixed the flaky login test; next I will run the full suite." ||
		list[0].Time != "2026-12-09T11:00:00.000Z" || !strings.HasPrefix(list[0].ID, "recap-") || len(list[0].ID) != 22 {
		t.Fatal(list)
	}
	x.Save()
	if got := NewRecaps(RecapsOptions{File: file}).Of("s1"); len(got) != 1 || got[0] != list[0] {
		t.Fatal(got)
	}
	// Why none was made.
	if got := NewRecaps(RecapsOptions{}).Ensure("s", recapChat(), recapLater, 0, "idle", nil); got.Reason != "no_model" {
		t.Error(got)
	}
	failing := NewRecaps(RecapsOptions{Write: func(string) (string, error) { return "", errors.New("boom") }, Warn: func(string, ...any) {}})
	if got := failing.Ensure("s", recapChat(), recapLater, 0, "idle", nil); got.Reason != "failed" {
		t.Error(got)
	}
	block := make(chan struct{})
	defer close(block)
	slow := NewRecaps(RecapsOptions{Write: func(string) (string, error) { <-block; return "x", nil }, TimeoutMS: 10})
	if got := slow.Ensure("s", recapChat(), recapLater, 0, "idle", nil); got.Reason != "failed" || len(slow.Of("s")) != 0 {
		t.Error(got)
	}
}

func TestRecapRoute(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	conf := filepath.Join(home, ".claude")
	transcript := filepath.Join(conf, "projects", "-w", rtSession+".jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	lines := `{"type":"user","uuid":"u1","timestamp":"2026-12-09T01:00:00.000Z","cwd":"/w","message":{"role":"user","content":"Fix the login bug"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-12-09T01:00:01.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Fixed it."}]}}
{"type":"user","uuid":"u2","timestamp":"2026-12-09T01:00:02.000Z","cwd":"/w","message":{"role":"user","content":"Now the signup form"}}
{"type":"assistant","uuid":"a2","timestamp":"2026-12-09T01:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"The signup form works too."}]}}
`
	if err := os.WriteFile(transcript, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 12, 9, 1, 0, 3, 0, time.UTC)
	os.Chtimes(transcript, old, old)
	snap := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w1:p2","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w"}]}`)
	clock := newFakeClock()
	timers := &runtimeTimers{}
	var asked []string
	recapsOff := false
	r := NewRuntime(RuntimeOptions{
		RecapsOn:        func() bool { return !recapsOff },
		DataDir:         dir,
		Old:             snapsClient(snap),
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return 1_800_000_000_000 },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
		WriteRecap: func(c string) (string, error) {
			asked = append(asked, c)
			return "Ask: fix the login bug\nSummary: I fixed login and signup; nothing is waiting on you.", nil
		},
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()
	reg := router.New("")
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: r}
	s.Register(reg)

	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/recap", "", 400), `{"error":{"code":"bad_request","message":"expected ?pane="}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/recap", `{}`, 400), `{"error":{"code":"bad_request","message":"expected {pane_id}"}}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/recap?pane=w1:p1", "", 200), `{"session_id":"`+rtSession+`","recaps":[]}`)
	id := "recap-" + func() string {
		x := NewRecaps(RecapsOptions{Write: func(string) (string, error) { return "y", nil }, Now: func() float64 { return 0 }})
		x.Ensure(rtSession, []*herdrtranscript.Item{{ID: "u", Kind: "user", Text: "a"}, {ID: "t", Kind: "tool", Tool: herdrtranscript.NewTool("name", "x")}, {ID: "a2", Kind: "assistant", Text: "b"}}, 1e13, 0, "idle", nil)
		return x.Of(rtSession)[0].ID[len("recap-"):]
	}()
	made := `{"session_id":"` + rtSession + `","recaps":[{"id":"` + id + `","text":"I fixed login and signup; nothing is waiting on you.","time":"2027-01-15T08:00:00.000Z","after":"a2","ask":"fix the login bug"}]`
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/recap", `{"pane_id":"w1:p1"}`, 200), made+`,"made":true}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/recap", `{"pane_id":"w1:p1"}`, 200), made+`,"made":false,"reason":"nothing_new"}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/recap?pane=w1:p1", "", 200), made+`}`)
	if len(asked) != 1 || !strings.Contains(asked[0], "User: Now the signup form\n\nAgent: The signup form works too.") {
		t.Fatal(asked)
	}
	if got := routetest.Obj(t, reg, "GET", "/api/herdr/recap?pane=w1:p2", "", 200); !strings.Contains(string(jsonx.Marshal(got)), `"message":"no chat transcript for this pane"`) {
		t.Fatal(got)
	}
	// Settings → General's recap switch off: none shown, none written (Discord: Ian).
	recapsOff = true
	off := `{"session_id":"` + rtSession + `","recaps":[],"made":false,"reason":"off"}`
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/recap?pane=w1:p1", "", 200), off)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/recap", `{"pane_id":"w1:p1"}`, 200), off)
	if len(asked) != 1 {
		t.Fatal("off, the model was asked:", asked)
	}
	recapsOff = false
	r.Recaps.Save()
	if b, _ := os.ReadFile(filepath.Join(dir, "recaps.json")); !strings.Contains(string(b), `"`+rtSession+`":[{"id":"`+id+`"`) {
		t.Fatal(string(b))
	}

	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"const pane = String((write ? req.body?.pane_id : req.query.pane) ?? '');",
		"if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: write ? 'expected {pane_id}' : 'expected ?pane=' } });",
		"if ('error' in out) return res.json({ error: { code: out.error, message: 'no chat transcript for this pane' } });",
		"res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });",
		"this.recaps = new HerdrRecaps(options.writeRecap ?? null, path.join(options.dataDir, 'recaps.json'));",
		"const items = found.transcript.readBefore(-1, RECAP_TAIL_ITEMS).items;",
		"const head = () => found.transcript.readHead(RECAP_HEAD_ITEMS, RECAP_HEAD_BYTES);",
		"if (this.options.recapsOn && !this.options.recapsOn()) return { session_id: session, recaps: [], made: false, reason: 'off' };",
		"return pane ? pane.agent_status || 'unknown' : null;",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
	rs := readNodeSource(t, "recap.ts")
	for _, line := range []string{
		"export const RECAP_AWAY_MS = 5 * 60_000;",
		"export const RECAP_TAIL_ITEMS = 160;",
		"const RECAP_TIMEOUT_MS = 45_000;",
		"const LOOKBACK_TURNS = 6;",
		"const INPUT_CHARS = 12_000;",
		"export const RECAP_HEAD_ITEMS = 40;",
		"export const RECAP_HEAD_BYTES = 16 * 1024 * 1024;",
		"const OPENING_CHARS = 4_000;",
		"const OPENING_ASKS = 3;",
		"const OPENING_REPLIES = 4;",
		"const ASK_CHARS = 200;",
		"const PER_SESSION = 20;",
		"const SESSIONS = 400;",
		"if (asks < 2 && tools < 1) return { due: false, reason: 'nothing_new' };",
		"const pick = ['command', 'cmd', 'file_path', 'path', 'pattern', 'query', 'url', 'description', 'prompt']",
		".replace(/^\\s*(recap|summary|回顾|总结|概要|振り返り|요약)\\s*[:：]\\s*/i, '')",
		"return t.length > 600 ? `${t.slice(0, splitsSurrogate(t, 600) ? 599 : 600).trimEnd()}…` : t;",
		"id: `recap-${crypto.createHash('sha1').update(`${session}\\u0000${after}`).digest('hex').slice(0, 16)}`,",
		strings.ReplaceAll(RecapSystem, "[…excerpt clipped for recap…]", "${EXCERPT_MARKER}"),
	} {
		if !strings.Contains(rs, line) {
			t.Errorf("recap.ts no longer has %q", line)
		}
	}
}
