package personal

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type textHost struct{ *fakeHost }

func (h textHost) MessageText(context.Context, string) string {
	return "All done: the report is shipped."
}

func newTurnAgent(t *testing.T, st string) (*Agent, *fakeHost, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(st), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{threads: map[string]bool{"main": true, "other": true}}
	a := New(dir, textHost{h})
	a.now = func() time.Time { return fixedNow }
	a.sleep = func(time.Duration) {}
	return a, h, dir
}

func waitFor(t *testing.T, h *fakeHost, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		h.mu.Lock()
		ok := cond()
		h.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestDispatchProgressAndReport(t *testing.T) {
	a, h, dir := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	s := &Service{Agent: a}
	if code, body := serve(t, s, "POST", "/api/personal/dispatch", `{"task":"  "}`); code != 400 || body != `{"error":"task is required"}` {
		t.Fatal(code, body)
	}
	code, body := serve(t, s, "POST", "/api/personal/dispatch", `{"title":"Write report","task":"Write the weekly report"}`)
	if code != 200 || !strings.Contains(body, `"status":"running","startedAt":"2026-11-12T10:00:00.000Z","costUsd":0,"kind":"dispatch","title":"Write report"`) || !strings.Contains(body, `"threadId":"bg1"`) {
		t.Fatal(code, body)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	// What Alma adds to the task is a system note, not words in the user bubble (X: Xezn_w).
	if !strings.HasPrefix(h.turns[0], "bg1|p:m|dispatch|Write the weekly report\n\n<system-reminder>\nDispatched from the user's main conversation.") ||
		!strings.Contains(h.turns[0], "never for routine steps.\n</system-reminder>|") {
		t.Fatal(h.turns[0])
	}
	if code, body := serve(t, s, "POST", "/api/personal/progress", `{"text":"x"}`); code != 400 || body != `{"error":"threadId is required (run this inside a background run)"}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "POST", "/api/personal/progress", `{"threadId":"other","text":"x"}`); code != 404 || body != `{"error":"This thread is not a running background run"}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "POST", "/api/personal/progress", `{"threadId":"bg1","text":"  found   the numbers "}`); code != 200 || !strings.Contains(body, `"milestone":"found the numbers"`) {
		t.Fatal(code, body)
	}
	if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], `main|found the numbers|{"type":"message","status":"progress"`) {
		t.Fatal(h.notices)
	}
	data := obj("threadId", "bg1", "assistantMessageId", "m9")
	a.ThreadEvent(context.Background(), "generation_completed", data)
	run := a.GetRun(sv(a.st.runs[0], "id"))
	if run.Val("status") != "done" || run.Val("summary") != "All done: the report is shipped." || run.Val("reportMessageId") != "n2" {
		t.Fatal(jsonx.MarshalString(run))
	}
	if len(h.notices) != 2 || !strings.HasPrefix(h.notices[1], "main|All done: the report is shipped.|") {
		t.Fatal(h.notices)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(raw), `"reportMessageId":"n2"`) {
		t.Fatal(string(raw))
	}
}

func TestNoticeWaitsForBusyThread(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	h.busy = true
	a.mu.Lock()
	a.notifyLocked(context.Background(), "hello", obj("type", "message"), nil, "", nil)
	queued := len(a.st.queue)
	a.mu.Unlock()
	if queued != 1 || len(h.notices) != 0 {
		t.Fatal(queued, h.notices)
	}
	h.mu.Lock()
	h.busy = false
	h.mu.Unlock()
	a.mu.Lock()
	a.flushLocked(context.Background())
	queued = len(a.st.queue)
	a.mu.Unlock()
	if queued != 0 || len(h.notices) != 1 {
		t.Fatal(queued, h.notices)
	}
}

// A notice whose post timed out is retried under the same key, so Node
// can answer the message it already saved instead of posting a copy
// (Discord: 顺子, one report posted 28 times); the retries back off while
// the host does not answer, and a legacy queued notice gets a key once.
func TestNoticeRetriesReuseKey(t *testing.T) {
	a, h, dir := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true},"queue":[{"text":"old","meta":{"type":"message"}}]}`)
	h.postErr = errors.New("context deadline exceeded (Client.Timeout exceeded while awaiting headers)")
	ctx := context.Background()
	a.mu.Lock()
	a.flushLocked(ctx)
	a.notifyLocked(ctx, "hello", obj("type", "message"), nil, "", nil)
	a.flushLocked(ctx)
	fails, queued := a.turns.flushFails, len(a.st.queue)
	if a.turns.flushTimer != nil {
		a.turns.flushTimer.Stop()
		a.turns.flushTimer = nil
	}
	a.mu.Unlock()
	h.mu.Lock()
	keys := append([]string(nil), h.noticeKeys...)
	h.mu.Unlock()
	if queued != 2 || fails != 3 || len(keys) != 3 {
		t.Fatal(queued, fails, keys)
	}
	if keys[0] == "" || keys[1] != keys[0] || keys[2] != keys[0] {
		t.Fatal("the head notice changed key between retries:", keys)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(raw), `"noticeId":"`+keys[0]+`"`) {
		t.Fatal(string(raw))
	}
	if d := flushDelay(fails); d != 32*time.Second {
		t.Fatal(d)
	}
	if flushDelay(0) != flushRetry || flushDelay(50) != flushRetryMax {
		t.Fatal(flushDelay(0), flushDelay(50))
	}

	h.mu.Lock()
	h.postErr = nil
	h.noticeKeys = nil
	h.mu.Unlock()
	a.mu.Lock()
	a.flushLocked(ctx)
	fails, queued = a.turns.flushFails, len(a.st.queue)
	a.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if queued != 0 || fails != 0 || len(h.notices) != 2 || len(h.noticeKeys) != 2 {
		t.Fatal(queued, fails, h.notices, h.noticeKeys)
	}
	if h.noticeKeys[0] != keys[0] || h.noticeKeys[1] == "" || h.noticeKeys[1] == keys[0] {
		t.Fatal(keys, h.noticeKeys)
	}
}

func TestGateHoldsForApproval(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","permissions":{"send":"ask","spend":"never"}}}`)
	ctx := context.Background()
	if got := a.Gate(ctx, "Bash", map[string]any{"command": "ls"}, "main", ""); got != "" {
		t.Fatal(got)
	}
	run, err := a.Dispatch(ctx, DispatchInput{Task: "do it"})
	if err != nil {
		t.Fatal(err)
	}
	th := sv(run, "threadId")
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	in := jsonx.NewObject()
	in.Set("command", "alma personal approve a1")
	if got := a.Gate(ctx, "Bash", in, th, "dispatch"); !strings.HasPrefix(got, "[Blocked] Background runs cannot approve") {
		t.Fatal(got)
	}
	if got, _ := a.ContextFor(ctx, th, "dispatch"); got == "" {
		t.Fatal("no background rules")
	}
	if _, ok := a.ContextFor(ctx, "other", ""); ok {
		t.Fatal("context for a plain thread")
	}
	if len(a.PendingApprovals()) != 0 {
		t.Fatal("approval without a send")
	}
}

func TestInboundRoute(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","routing":{"autoHandle":true}}}`)
	h.small = `{"action":"notify","interrupt":false,"summary":"Bob says hi","reason":"personal"}`
	s := &Service{Agent: a}
	code, body := serve(t, s, "POST", "/api/personal/inbound", `{"from":" bob ","text":"hi there"}`)
	if code != 200 || !strings.Contains(body, `"kind":"inbound"`) || !strings.Contains(body, `"decision":{"action":"notify"`) {
		t.Fatal(code, body)
	}
	if !strings.Contains(body, `"source":"external"`) {
		t.Fatal(body)
	}
}

// A notification's source keeps one conversation of its own: triage can't
// put it in a chat of the user's, or in another source's once it has one
// (Discord: tangcuyu).
func TestNotificationsKeepTheirSource(t *testing.T) {
	const on = `"settings":{"threadId":"main","routing":{"autoHandle":true,"notifications":true}}`
	send := func(a *Agent, key, title string) string {
		t.Helper()
		_, _, err := a.Inbound(context.Background(), InboundMessage{Source: "notification", From: "Chat", Subject: title, ThreadKey: key, Text: "do it"})
		if err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		return sv(a.st.routes, "notification:"+key)
	}
	pick := func(id string) string {
		return `{"action":"existing_thread","threadId":"` + id + `","interrupt":false,"summary":"s","reason":"r"}`
	}

	a, h, _ := newTurnAgent(t, `{`+on+`}`)
	h.recent = []TriageCandidate{{ID: "mine", Title: "My chat"}}
	h.threads["mine"] = true
	h.small = pick("mine")
	amy := send(a, "com.chat:amy", "Amy")
	if amy == "mine" || !strings.HasPrefix(amy, "bg") {
		t.Fatalf("a notification went to the user's own chat: %q", amy)
	}
	bob := send(a, "com.chat:bob", "Bob")
	if bob == amy || bob == "mine" {
		t.Fatalf("bob %q, amy %q", bob, amy)
	}
	// Bob's stay with Bob even when triage names Amy's.
	h.small = pick(amy)
	if got := send(a, "com.chat:bob", "Bob"); got != bob {
		t.Fatalf("bob moved to %q", got)
	}
	// A source without one may go on in one its app opened, not another app's.
	if got := send(a, "com.chat:carol", "Carol"); got != amy {
		t.Fatalf("carol %q, want amy's %q", got, amy)
	}
	if got := send(a, "com.other:x", "X"); got == amy || got == bob {
		t.Fatalf("another app went to %q", got)
	}

	// A route kept from before, into the user's chat, isn't followed.
	a, h, _ = newTurnAgent(t, `{`+on+`,"routes":{"notification:com.chat:amy":"mine"}}`)
	h.threads["mine"] = true
	h.small = pick("mine")
	if got := send(a, "com.chat:amy", "Amy"); got == "mine" {
		t.Fatal("an old route into the user's chat was followed")
	}
}

// Other sources may still go on in a recent chat, and stay there after.
func TestInboundStaysWhereItWent(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","routing":{"autoHandle":true}}}`)
	h.recent = []TriageCandidate{{ID: "one", Title: "One"}, {ID: "two", Title: "Two"}}
	h.threads["one"], h.threads["two"] = true, true
	for _, id := range []string{"one", "two"} {
		h.small = `{"action":"existing_thread","threadId":"` + id + `","summary":"s"}`
		if _, _, err := a.Inbound(context.Background(), InboundMessage{Source: "email", From: "amy@x.co", Subject: "Trip", Text: "hi"}); err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		got := sv(a.st.routes, InboundKey(InboundMessage{Source: "email", From: "amy@x.co", Subject: "Trip"}))
		a.mu.Unlock()
		if got != "one" {
			t.Fatalf("picked %s, routed to %q", id, got)
		}
	}
}

func TestCronObserver(t *testing.T) {
	a, _, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()
	if _, skip := a.BeforeRoutine(ctx); skip {
		t.Fatal("skipped under budget")
	}
	a.OnRoutineStart("j1", "Morning", "cr1", "t1")
	job := obj("id", "j1", "name", "Morning", "payload", obj("threadId", "main"))
	a.OnRoutineEnd(ctx, job, "cr1", sp("Weather is fine."), nil, "t1")
	runs := a.ListRuns(50, "routine")
	if len(runs) != 1 {
		t.Fatal(runs)
	}
	r := runs[0].(*jsonx.Object)
	if r.Val("status") != "done" || r.Val("summary") != "Weather is fine." || r.Val("cronRunId") != "cr1" {
		t.Fatal(jsonx.MarshalString(r))
	}
	a.OnRoutineEnd(ctx, job, "cr2", nil, sp("[Skipped] Busy"), "")
	if sv(a.runForCronLocked("cr2"), "status") != "skipped" || sv(a.runForCronLocked("cr2"), "summary") != "Busy" {
		t.Fatal(jsonx.MarshalString(a.runForCronLocked("cr2")))
	}
}

// TestRoutineReportWhole: a routine's report reaches the main conversation
// whole and marked with its routine; the run keeps the short summary
// (Discord: Taichi94).
func TestRoutineReportWhole(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()
	var b strings.Builder
	for i := 0; i < 40; i++ {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("第 " + strconv.Itoa(i+1) + " 段：" + strings.Repeat("今天的进展记录。", 8))
	}
	long := b.String()
	a.OnRoutineStart("j1", "Daily", "cr1", "t1")
	a.OnRoutineEnd(ctx, obj("id", "j1", "name", "Daily"), "cr1", sp(long), nil, "t1")
	if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], "main|"+long+"|") {
		t.Fatalf("%d notices, first %.200q", len(h.notices), h.notices)
	}
	if !strings.Contains(h.notices[0], `"kind":"routine","jobId":"j1"`) {
		t.Fatal(h.notices[0][len(long):])
	}
	if s := sv(a.runForCronLocked("cr1"), "summary"); len([]rune(s)) > 1500 || !strings.HasSuffix(s, "…") {
		t.Fatal(len([]rune(s)))
	}
}

func TestOnRoutineEndSkipsAlreadyDelivered(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	ctx := context.Background()

	// 1. Delivered to external channel (deliverTo).
	a.OnRoutineStart("j-ext", "Ext", "cr-ext", "side-1")
	a.OnRoutineEnd(ctx, obj("id", "j-ext", "name", "Ext", "payload", obj("deliverTo", "chat-1")), "cr-ext", sp("Sent to Telegram"), sp("[Delivery Success]"), "side-1")
	if len(h.notices) != 0 {
		t.Fatalf("external-delivered routine posted to main: %v", h.notices)
	}
	if r := a.runForCronLocked("cr-ext"); sv(r, "status") != "done" || sv(r, "summary") != "Sent to Telegram" {
		t.Fatalf("unexpected run state: %s", jsonx.MarshalString(r))
	}

	// 2. Main-session job with empty payload.threadId already delivered via fallback to main from a side thread.
	a.OnRoutineStart("j-main", "Check", "cr-main", "side-2")
	a.OnRoutineEnd(ctx, obj("id", "j-main", "name", "Check", "payload", obj()), "cr-main", sp("Already posted once"), sp("[Delivery Success]"), "side-2")
	if len(h.notices) != 0 {
		t.Fatalf("fallback-delivered main routine double-posted: %v", h.notices)
	}

	// 3. Other-thread main-session job already delivered to its own thread.
	a.OnRoutineStart("j-other", "Other", "cr-other", "side-3")
	a.OnRoutineEnd(ctx, obj("id", "j-other", "name", "Other", "payload", obj("threadId", "other-thread")), "cr-other", sp("Posted elsewhere"), sp("[Delivery Success]"), "side-3")
	if len(h.notices) != 0 {
		t.Fatalf("other-thread delivered routine posted to main: %v", h.notices)
	}

	// 4. Isolated job with no delivery target still reports to main when reportResults=true.
	a.OnRoutineStart("j-iso", "Iso", "cr-iso", "side-4")
	a.OnRoutineEnd(ctx, obj("id", "j-iso", "name", "Iso"), "cr-iso", sp("Isolated summary"), nil, "side-4")
	if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], "main|Isolated summary|") {
		t.Fatalf("isolated routine did not report: %v", h.notices)
	}

	// 5. Delivery failure still alerts main.
	a.OnRoutineStart("j-fail", "Fail", "cr-fail", "side-5")
	a.OnRoutineEnd(ctx, obj("id", "j-fail", "name", "Fail", "payload", obj("deliverTo", "chat-1")), "cr-fail", sp("body"), sp("[Delivery Failed] 500"), "side-5")
	if len(h.notices) != 2 {
		t.Fatalf("failed delivery did not alert main: %v", h.notices)
	}
}

// TestRoutineViaAgent: a routine run via the agent is told in the agent's
// own words, or not at all when the agent finds nothing for the user, even
// with Report results off; with no answer from the model it goes as it came
// (Discord: Aice).
func TestRoutineViaAgent(t *testing.T) {
	ctx := context.Background()
	job := obj("id", "j1", "name", "Mail check", "payload", obj("agentTurn", "Check my mail", "viaAgent", true))
	for _, c := range []struct{ small, want string }{
		{"Your landlord wrote about the rent.", "main|Your landlord wrote about the rent.|"},
		{"nothing to report", ""},
		{"", "main|3 new mails: landlord, newsletter, bank.|"},
	} {
		a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":false}}`)
		h.small = c.small
		a.OnRoutineStart("j1", "Mail check", "cr1", "t1")
		a.OnRoutineEnd(ctx, job, "cr1", sp("3 new mails: landlord, newsletter, bank."), nil, "t1")
		if c.want == "" {
			if len(h.notices) != 0 {
				t.Fatalf("%q: %q", c.small, h.notices)
			}
			if s := sv(a.runForCronLocked("cr1"), "summary"); s != "Nothing to report" {
				t.Fatalf("%q: summary %q", c.small, s)
			}
			continue
		}
		if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], c.want) {
			t.Fatalf("%q: %q", c.small, h.notices)
		}
		if s := sv(a.runForCronLocked("cr1"), "summary"); s != "3 new mails: landlord, newsletter, bank." {
			t.Fatalf("%q: summary %q", c.small, s)
		}
	}
	// Without the flag, Report results off still keeps it quiet.
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":false}}`)
	h.small = "should not be asked"
	a.OnRoutineEnd(ctx, obj("id", "j1", "name", "Mail check"), "cr2", sp("3 new mails."), nil, "t1")
	if len(h.notices) != 0 {
		t.Fatal(h.notices)
	}
}

func TestBuildRoutineDigestPrompt(t *testing.T) {
	sys, p := BuildRoutineDigestPrompt("Mail check", "Check my mail", "3 new mails", "I rent from Ms. Li.", []string{"Waiting on a visa letter"})
	for _, w := range []string{"nothing to report", "USER.md", "remember"} {
		if !strings.Contains(sys, w) {
			t.Fatalf("system lacks %q", w)
		}
	}
	for _, w := range []string{"Task: Mail check", "Check my mail", "3 new mails", "Ms. Li", "- Waiting on a visa letter"} {
		if !strings.Contains(p, w) {
			t.Fatalf("prompt lacks %q:\n%s", w, p)
		}
	}
	if sys, p := BuildRoutineDigestPrompt("x", "", "r", "", nil); strings.Contains(sys, "USER.md") || strings.Contains(p, "remember") {
		t.Fatal("empty profile and memories must not be mentioned")
	}
}

func TestCheckInSync(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","proactive":true}}`)
	a.AttachCron(context.Background())
	if strings.Join(h.cron, ",") == "" || h.cron[0] != "listJobs" {
		t.Fatal(h.cron)
	}
}

// A routine made by an older version gets today's words; one the user
// rewrote keeps its own.
func TestCheckInPromptBroughtUpToDate(t *testing.T) {
	if checkInPromptBefore == CheckInPrompt || strings.Contains(checkInPromptBefore, "startDay") {
		t.Fatal("the older prompt is not the older prompt")
	}
	for _, c := range []struct{ prompt, thread, want string }{
		{checkInPromptBefore, "main", `{"systemEvent":` + jsonx.MarshalString(CheckInPrompt) + `}`},
		{checkInPromptBefore, "other", `{"threadId":"main","systemEvent":` + jsonx.MarshalString(CheckInPrompt) + `}`},
		{CheckInPrompt, "main", ""},
		{"Only tell me about the weather.", "main", ""},
		{"Only tell me about the weather.", "other", `{"threadId":"main"}`},
	} {
		a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","proactive":true}}`)
		h.jobs = `[{"id":"job1","enabled":true,"payload":{"personalCheckIn":true,"threadId":"` + c.thread + `","systemEvent":` + jsonx.MarshalString(c.prompt) + `}}]`
		a.AttachCron(context.Background())
		got := ""
		for _, s := range h.cronSteps {
			if sv(s, "op") == "updateJob" {
				p, _ := jsonx.AsObject(s.Val("patch"))
				got += jsonx.MarshalString(p.Val("payload"))
			}
		}
		if got != c.want {
			t.Errorf("%.20q in %s: patch %s, want %s", c.prompt, c.thread, got, c.want)
		}
	}
}

func TestServeNode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"settings":{"threadId":"main","dailyBudgetUsd":2}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var ops []string
	host := &NodeHost{Call: func(_ context.Context, body any, long bool) (any, error) {
		o := body.(*jsonx.Object)
		op := sv(o, "op")
		mu.Lock()
		ops = append(ops, op)
		mu.Unlock()
		switch op {
		case "threadExists":
			return o.Val("threadId") == "main", nil
		case "threadMetadata":
			return obj("title", "Main"), nil
		case "pollNotifications":
			return obj("status", "on", "apps", []any{}), nil
		}
		return nil, nil
	}}
	s := &Service{Node: host}
	call := func(body string) string {
		w := httptest.NewRecorder()
		s.ServeNode(w, httptest.NewRequest("POST", NodeBridgePath, strings.NewReader(body)))
		return strings.TrimSpace(w.Body.String())
	}
	if got := call(`{"op":"contextFor","threadId":"main"}`); got != `{"result":null}` {
		t.Fatal(got)
	}
	if got := call(`{"op":"start","dir":` + jsonx.MarshalString(dir) + `}`); !strings.HasPrefix(got, `{"result":{"settings":{"threadId":"main"`) || !strings.Contains(got, `"overBudget":false,"budgetText":"2.00"`) {
		t.Fatal(got)
	}
	if got := call(`{"op":"contextFor","threadId":"main"}`); !strings.HasPrefix(got, `{"result":"`) {
		t.Fatal(got)
	}
	if got := call(`{"op":"inbound","text":"  "}`); !strings.Contains(got, `"status":400`) {
		t.Fatal(got)
	}
	if got := call(`{"op":"nope"}`); got != `{"error":"unknown op nope","status":400}` {
		t.Fatal(got)
	}
	if code, body := serve(t, s, "POST", "/api/personal/notifications/check", ""); code != 200 || !strings.Contains(body, `"notifications":{"status":"on","apps":[]}`) {
		t.Fatal(code, body)
	}
	goos = "linux"
	defer func() { goos = "darwin" }()
	if code, body := serve(t, s, "POST", "/api/personal/notifications/open-access", ""); code != 400 || body != `{"error":"Only on macOS"}` {
		t.Fatal(code, body)
	}
	goos = "darwin"
	if code, body := serve(t, s, "POST", "/api/personal/notifications/open-access", ""); code != 200 || body != `{"ok":true}` {
		t.Fatal(code, body)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(strings.Join(ops, ","), "openAccess") {
		t.Fatal(ops)
	}
}

// voiceReply: only a reply to the user in the main conversation.
func TestVoiceReplyHook(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main"}}`)
	for _, d := range []*jsonx.Object{
		obj("threadId", "main", "assistantMessageId", "m1"),
		obj("threadId", "main", "assistantMessageId", "m2", "source", "steering-followup"),
		obj("threadId", "main", "assistantMessageId", "m3", "source", "cron"),
		obj("threadId", "other", "assistantMessageId", "m4"),
		obj("threadId", "main"),
	} {
		a.ThreadEvent(context.Background(), "generation_completed", d)
	}
	a.ThreadEvent(context.Background(), "generation_error", obj("threadId", "main", "assistantMessageId", "m5"))
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.Join(h.voices, ",") != "main|m1,main|m2" {
		t.Fatal(h.voices)
	}
}

func TestSendSteersThenPicksUpAgain(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true},"runs":[{"id":"rmain0001","kind":"inbound","status":"running","threadId":"main","title":"Here"}]}`)
	s := &Service{Agent: a}
	ctx := context.Background()
	run, err := a.Dispatch(ctx, DispatchInput{Title: "Flights", Task: "Find flights to Tokyo"})
	if err != nil {
		t.Fatal(err)
	}
	id := sv(run, "id")
	waitFor(t, h, func() bool { return len(h.turns) == 1 })

	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"runId":"` + id + `","text":"  "}`, 400, `{"error":"text is required"}`},
		{`{"text":"x"}`, 400, `{"error":"run id is required (alma personal runs lists them)"}`},
		{`{"runId":"nope","text":"x"}`, 404, `{"error":"No such run"}`},
		{`{"runId":"rmain0001","text":"x"}`, 409, `{"error":"Run rmain0001 runs in the main conversation itself"}`},
	} {
		if code, body := serve(t, s, "POST", "/api/personal/send", c.body); code != c.code || body != c.want {
			t.Fatal(c.body, code, body)
		}
	}

	// Still working: the message goes into the turn it is on.
	h.mu.Lock()
	h.generating = 1
	h.mu.Unlock()
	code, body := serve(t, s, "POST", "/api/personal/send", `{"runId":"`+id[:4]+`","text":"Only nonstop ones"}`)
	if code != 200 || !strings.Contains(body, `"steered":true`) || !strings.Contains(body, `"status":"running"`) {
		t.Fatal(code, body)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	if !strings.HasPrefix(h.turns[1], "bg1|p:m|dispatch|<system-reminder>\nFrom the user's main conversation, about the job you are on. Take it into account and carry on.\n"+WrittenByAlma+"\n</system-reminder>\n\nOnly nonstop ones|{\"personalRunId\":\""+id+"\"}") {
		t.Fatal(h.turns[1])
	}
	if len(a.ListRuns(50, "")) != 2 {
		t.Fatal("send made a new run")
	}
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "bg1", "assistantMessageId", "m1"))
	if got := a.GetRun(id); got.Val("status") != "done" || len(h.notices) != 1 {
		t.Fatal(jsonx.MarshalString(got), h.notices)
	}

	// Finished: the same run picks the job up again and reports again.
	code, body = serve(t, s, "POST", "/api/personal/send", `{"runId":"`+id+`","text":"Now check hotels too","sourceThreadId":"main"}`)
	if code != 200 || !strings.Contains(body, `"steered":false`) || !strings.Contains(body, `"status":"running"`) || strings.Contains(body, `"completedAt"`) || strings.Contains(body, `"summary"`) {
		t.Fatal(code, body)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 3 })
	if !strings.HasPrefix(h.turns[2], "bg1|p:m|dispatch|Now check hotels too\n\n<system-reminder>\nSent from the user's main conversation about this job. Do what it asks, building on the work above; your conclusion is posted back to them.\n"+WrittenByAlma+"\n</system-reminder>|") {
		t.Fatal(h.turns[2])
	}
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "bg1", "assistantMessageId", "m2"))
	if got := a.GetRun(id); got.Val("status") != "done" || len(h.notices) != 2 || !strings.HasPrefix(h.notices[1], "main|All done: the report is shipped.|") {
		t.Fatal(jsonx.MarshalString(got), h.notices)
	}
	if len(a.ListRuns(50, "")) != 2 {
		t.Fatal("send made a new run")
	}
}

func TestStopRunsWithoutReporting(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true},
		"runs":[{"id":"rwait0001","kind":"dispatch","status":"waiting","threadId":"other","title":"Pay"},{"id":"rmain0001","kind":"inbound","status":"running","threadId":"main","title":"Here"},{"id":"rcron0001","kind":"routine","status":"running","threadId":"cr1","cronRunId":"c1","source":"cron","title":"Morning"}],
		"approvals":[{"id":"ap1","runId":"rwait0001","threadId":"other","status":"pending","category":"spend","action":"pay $5","messageId":"n7","createdAt":"2026-11-12T09:59:00.000Z"}]}`)
	s := &Service{Agent: a}
	ctx := context.Background()
	run, err := a.Dispatch(ctx, DispatchInput{Title: "Flights", Task: "Find flights"})
	if err != nil {
		t.Fatal(err)
	}
	id := sv(run, "id")
	waitFor(t, h, func() bool { return len(h.turns) == 1 })

	if code, body := serve(t, s, "POST", "/api/personal/stop", `{}`); code != 400 || body != `{"error":"runId or all is required"}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "POST", "/api/personal/stop", `{"runId":"rmain0001"}`); code != 409 {
		t.Fatal(code, body)
	}
	h.mu.Lock()
	h.generating = 1
	h.mu.Unlock()
	code, body := serve(t, s, "POST", "/api/personal/stop", `{"runId":"`+id+`"}`)
	if code != 200 || !strings.Contains(body, `"status":"failed"`) || !strings.Contains(body, `"error":"Stopped"`) || !strings.Contains(body, `"title":"Flights"`) {
		t.Fatal(code, body)
	}
	if len(h.stopped) != 1 || h.stopped[0] != "bg1" {
		t.Fatal(h.stopped)
	}
	// The abort's own event and a late completion change nothing and post nothing.
	a.ThreadEvent(ctx, "generation_stopped", obj("threadId", "bg1"))
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "bg1", "assistantMessageId", "m1"))
	if got := a.GetRun(id); got.Val("status") != "failed" || len(h.notices) != 0 {
		t.Fatal(jsonx.MarshalString(got), h.notices)
	}
	if code, body := serve(t, s, "POST", "/api/personal/stop", `{"runId":"`+id+`"}`); code != 409 || body != `{"error":"Run `+id+` is not running (it is failed)"}` {
		t.Fatal(code, body)
	}

	// --all: every running or waiting run but the main conversation's own.
	code, body = serve(t, s, "POST", "/api/personal/stop", `{"all":true}`)
	if code != 200 || !strings.Contains(body, `"id":"rwait0001"`) || !strings.Contains(body, `"id":"rcron0001"`) || strings.Contains(body, "rmain0001") {
		t.Fatal(code, body)
	}
	// A stopped routine's own end reports nothing either.
	a.OnRoutineEnd(ctx, obj("id", "j1", "name", "Morning"), "c1", sp("Good morning! Here is the news."), nil, "cr1")
	if got := a.GetRun("rcron0001"); got.Val("status") != "failed" || got.Val("error") != "Stopped" {
		t.Fatal(jsonx.MarshalString(got))
	}
	if got := a.GetRun("rwait0001"); got.Val("status") != "failed" {
		t.Fatal(jsonx.MarshalString(got))
	}
	if got := a.GetRun("rmain0001"); got.Val("status") != "running" {
		t.Fatal(jsonx.MarshalString(got))
	}
	if len(a.PendingApprovals()) != 0 || len(h.metas) != 1 || !strings.Contains(h.metas[0], `"status":"expired"`) {
		t.Fatal(a.PendingApprovals(), h.metas)
	}
	if code, body := serve(t, s, "POST", "/api/personal/stop", `{"all":true}`); code != 200 || body != `{"stopped":[]}` {
		t.Fatal(code, body)
	}
	if len(h.notices) != 0 {
		t.Fatal(h.notices)
	}
}

func TestMainThreadTextSendsToRuns(t *testing.T) {
	for _, herdr := range []bool{true, false} {
		got := MainThreadContextText(nil, herdr)
		for _, want := range []string{"`alma personal send <run id> \"<message>\"`", "`alma personal stop <run id>`", "`alma personal stop --all`", "do the whole job here, however long it is", "Never dispatch a new run to add to, ask about or stop one that exists."} {
			if !strings.Contains(got, want) {
				t.Fatal(herdr, want)
			}
		}
	}
}

// Every herdr chat a main-conversation reply mentions gets its card, busy or
// not (TS: personalAgent.test.ts 'gives every herdr chat it mentions a card').
func TestMainThreadTextCardsEveryHerdrChat(t *testing.T) {
	got := MainThreadContextText(nil, true)
	for _, want := range []string{"gets its card in that same turn, one per chat", "run `alma herdr card --pane <pane>`", "run it even while the chat is busy"} {
		if !strings.Contains(got, want) {
			t.Fatal(want)
		}
	}
	if strings.Contains(MainThreadContextText(nil, false), "alma herdr card") {
		t.Fatal("no herdr, no card rule")
	}
}

// Every stop of one herdr follow is looked at in one thread, in the project the
// follow named; another pane, or a later follow, gets its own (Discord: lioders).
func TestHerdrStoppedKeepsOneThreadPerFollow(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main"}}`)
	ctx := context.Background()
	w := HerdrWatch{ThreadID: "main", PaneID: "w1:p2", WorkspaceID: "w1", Workspace: "alma", Task: "Fix it",
		StartedAt: float64(fixedNow.Add(-time.Minute).UnixMilli()), ProjectID: "proj-1"}
	first := a.HerdrStopped(ctx, "stop one", w, "")
	if first == nil || sv(first, "threadId") != "bg1" {
		t.Fatalf("first: %v", jsonx.MarshalString(first))
	}
	if len(h.created) != 1 || !strings.Contains(h.created[0], `"projectId":"proj-1"`) {
		t.Fatalf("created: %v", h.created)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	second := a.HerdrStopped(ctx, "stop two", w, "")
	if second == nil || sv(second, "id") != sv(first, "id") || sv(second, "threadId") != "bg1" {
		t.Fatalf("second: %v", jsonx.MarshalString(second))
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	if !strings.HasPrefix(h.turns[1], "bg1|p:m|dispatch|<system-reminder>\nstop two\n</system-reminder>|") {
		t.Fatalf("turn: %q", h.turns[1])
	}
	other := w
	other.PaneID = "w1:p3"
	if r := a.HerdrStopped(ctx, "stop", other, ""); r == nil || sv(r, "threadId") == "bg1" {
		t.Fatalf("other pane: %v", jsonx.MarshalString(r))
	}
	later := w
	later.StartedAt = float64(fixedNow.Add(time.Minute).UnixMilli())
	if r := a.HerdrStopped(ctx, "stop", later, ""); r == nil || sv(r, "threadId") == "bg1" {
		t.Fatalf("later follow: %v", jsonx.MarshalString(r))
	}
}

func TestHerdrStoppedForBotAndRoomReportsBackToBotThread(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	h.threads["bot-dm"] = true
	h.threads["room-1"] = true
	ctx := context.Background()

	// 1. Bot DM Herdr watch runs follow-up under bot_dev and reports back to bot-dm (not main).
	w := HerdrWatch{
		ThreadID: "bot-dm", PaneID: "w1:p7", WorkspaceID: "w1", Workspace: "alma",
		Task: "Fix API", StartedAt: float64(fixedNow.Add(-time.Minute).UnixMilli()),
		BotID: "bot_dev", BotName: "Developer",
	}
	run := a.HerdrStopped(ctx, "done brief", w, "")
	if run == nil {
		t.Fatal("expected bot HerdrStopped run")
	}
	if sv(run, "botId") != "bot_dev" || sv(run, "reportThreadId") != "bot-dm" {
		t.Fatalf("unexpected run metadata: %s", jsonx.MarshalString(run))
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "assistantMessageId", "m1"))
	if len(h.notices) != 1 || !strings.HasPrefix(h.notices[0], "bot-dm|All done: the report is shipped.|") || !strings.Contains(h.notices[0], `"botId":"bot_dev"`) || !strings.Contains(h.notices[0], `"herdrPaneId":"w1:p7"`) {
		t.Fatalf("expected notice to bot-dm with botId and herdr card, got %v", h.notices)
	}
	if len(h.pushes) != 1 || h.pushes[0] != "bot-dm" {
		t.Fatalf("expected push to bot-dm, got %v", h.pushes)
	}

	// 2. Bot Room Herdr watch reports back to room-1 with botId + herdrPaneId (not skipped as goal task).
	rw := HerdrWatch{
		ThreadID: "room-1", PaneID: "w1:p8", WorkspaceID: "w1", Workspace: "alma",
		Task: "Build widget", StartedAt: float64(fixedNow.Add(-time.Minute).UnixMilli()),
		BotID: "bot_dev", BotName: "Developer", RoomThreadID: "room-1",
	}
	rrun := a.HerdrStopped(ctx, "room done", rw, "")
	if rrun == nil || sv(rrun, "roomThreadId") != "room-1" || sv(rrun, "reportThreadId") != "room-1" {
		t.Fatalf("unexpected room run: %s", jsonx.MarshalString(rrun))
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(rrun, "threadId"), "assistantMessageId", "m2"))
	if len(h.notices) != 2 || !strings.HasPrefix(h.notices[1], "room-1|All done: the report is shipped.|") || !strings.Contains(h.notices[1], `"botId":"bot_dev"`) || !strings.Contains(h.notices[1], `"herdrPaneId":"w1:p8"`) {
		t.Fatalf("expected notice to room-1 with botId and herdr card, got %v", h.notices)
	}
}

// A message sent while the main conversation is busy runs as its own job;
// only the user's words show as words in its thread (X: Xezn_w).
func TestDispatchWhileBusyWrapsItsNote(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main"}}`)
	ctx := context.Background()
	if r := a.DispatchWhileBusy(ctx, "main", "查一下明天的天气", "/tmp/snap/main-9.md", ""); r == nil {
		t.Fatal("no run")
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	turn := h.turns[0]
	if !strings.HasPrefix(turn, "bg1|p:m|dispatch|查一下明天的天气\n\n<system-reminder>\nThe user sent this in the main conversation") || !strings.Contains(turn, "/tmp/snap/main-9.md") {
		t.Fatalf("turn: %q", turn)
	}
	text := strings.SplitN(turn, "|", 4)[3]
	if got := strings.TrimSpace(regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`).ReplaceAllString(text[:strings.LastIndex(text, "|")], "")); got != "查一下明天的天气" {
		t.Fatalf("words left outside the notes: %q", got)
	}
}

// A run a restart cut off ends at launch whatever its age; one a turn still
// carries stays (Discord: SongRenShuo).
func TestAttachEndsRunsARestartCutOff(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main"},"runs":[`+
		`{"id":"rlive0001","kind":"dispatch","status":"running","threadId":"bg1","startedAt":"`+fixedNow.Add(-time.Minute).UTC().Format(time.RFC3339)+`","title":"Live"},`+
		`{"id":"rdead0001","kind":"dispatch","status":"running","threadId":"bg2","startedAt":"`+fixedNow.Add(-2*time.Hour).UTC().Format(time.RFC3339)+`","title":"Dead"},`+
		`{"id":"rwait0001","kind":"dispatch","status":"waiting","threadId":"bg3","title":"Pay"}]}`)
	h.generating = 1 // the first run asked about is still generating
	a.Attach(context.Background())
	if got := a.GetRun("rlive0001").Val("status"); got != "running" {
		t.Fatalf("live run: %v", got)
	}
	if got := a.GetRun("rdead0001"); got.Val("status") != "failed" || got.Val("error") != "Interrupted (Alma quit while it ran)" {
		t.Fatalf("cut-off run: %v %v", got.Val("status"), got.Val("error"))
	}
	if got := a.GetRun("rwait0001").Val("status"); got != "waiting" {
		t.Fatalf("waiting run: %v", got)
	}
}

type recoveringHost struct {
	textHost
	recovering map[string]bool
}

func (h recoveringHost) IsRecovering(_ context.Context, threadID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.recovering[threadID]
}

func TestAttachPreservesRecoveringRunUntilCompletionOrAbort(t *testing.T) {
	dir := t.TempDir()
	st := `{"settings":{"threadId":"main","reportResults":true},"runs":[` +
		`{"id":"rrec0001","kind":"dispatch","status":"running","threadId":"bg1","startedAt":"` + fixedNow.Add(-time.Minute).UTC().Format(time.RFC3339) + `","title":"Recoverable"},` +
		`{"id":"rabort01","kind":"dispatch","status":"running","threadId":"bg2","roomThreadId":"room1","goalTaskId":"gt1","startedAt":"` + fixedNow.Add(-time.Minute).UTC().Format(time.RFC3339) + `","title":"Abortable"},` +
		`{"id":"rdead002","kind":"dispatch","status":"running","threadId":"bg3","roomThreadId":"room1","goalTaskId":"gt2","startedAt":"` + fixedNow.Add(-2*time.Hour).UTC().Format(time.RFC3339) + `","title":"DeadGoal"}]}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(st), 0o644); err != nil {
		t.Fatal(err)
	}
	fh := &fakeHost{threads: map[string]bool{"main": true, "bg1": true, "bg2": true, "bg3": true}}
	rh := recoveringHost{textHost: textHost{fh}, recovering: map[string]bool{"bg1": true, "bg2": true}}
	a := New(dir, rh)
	a.now = func() time.Time { return fixedNow }
	a.sleep = func(time.Duration) {}

	var finMu sync.Mutex
	finished := map[string]int{}
	a.OnRunFinished = func(_ context.Context, run *jsonx.Object) {
		finMu.Lock()
		finished[sv(run, "id")+":"+sv(run, "status")]++
		finMu.Unlock()
	}

	ctx := context.Background()
	a.Attach(ctx)

	if got := a.GetRun("rrec0001").Val("status"); got != "running" {
		t.Fatalf("recoverable run failed during Attach: %v", got)
	}
	if got := a.GetRun("rabort01").Val("status"); got != "running" {
		t.Fatalf("abortable recoverable run failed during Attach: %v", got)
	}
	if got := a.GetRun("rdead002").Val("status"); got != "failed" {
		t.Fatalf("non-recoverable dead run should fail at Attach: %v", got)
	}

	// Recovered thread finishes and still delivers its completion report.
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "bg1", "source", "recovery", "assistantMessageId", "a1"))
	if got := a.GetRun("rrec0001"); got.Val("status") != "done" || sv(got, "reportMessageId") == "" {
		t.Fatalf("recovered run did not deliver completion report: %s", jsonx.MarshalString(got))
	}

	// Unrecovered thread aborts cleanly and fires OnRunFinished exactly once even if called twice.
	fh.mu.Lock()
	delete(rh.recovering, "bg2")
	fh.mu.Unlock()
	if !a.FailUnrecoveredRun(ctx, "bg2") {
		t.Fatal("expected FailUnrecoveredRun to fail bg2")
	}
	if a.FailUnrecoveredRun(ctx, "bg2") {
		t.Fatal("expected second FailUnrecoveredRun to be idempotent no-op")
	}
	if got := a.GetRun("rabort01"); got.Val("status") != "failed" || got.Val("error") != "Interrupted (Alma quit while it ran)" {
		t.Fatalf("aborted run state: %s", jsonx.MarshalString(got))
	}

	waitFor(t, fh, func() bool {
		finMu.Lock()
		defer finMu.Unlock()
		return finished["rdead002:failed"] == 1 && finished["rabort01:failed"] == 1 && finished["rrec0001:done"] == 1
	})
}

func TestFailStaleRunsNotifiesOnRunFinishedOnce(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main"},"runs":[`+
		`{"id":"rstale01","kind":"dispatch","status":"running","threadId":"bg1","roomThreadId":"room1","goalTaskId":"gt1","startedAt":"`+fixedNow.Add(-7*time.Hour).UTC().Format(time.RFC3339)+`","title":"StaleGoal"}]}`)
	var finMu sync.Mutex
	var got []*jsonx.Object
	a.OnRunFinished = func(_ context.Context, run *jsonx.Object) {
		finMu.Lock()
		got = append(got, run)
		finMu.Unlock()
	}
	a.failStaleRuns(context.Background())
	a.failStaleRuns(context.Background())
	if st := a.GetRun("rstale01").Val("status"); st != "failed" {
		t.Fatalf("expected failed, got %v", st)
	}
	waitFor(t, h, func() bool {
		finMu.Lock()
		defer finMu.Unlock()
		return len(got) == 1
	})
	finMu.Lock()
	defer finMu.Unlock()
	if sv(got[0], "goalTaskId") != "gt1" || sv(got[0], "status") != "failed" || sv(got[0], "error") != "Timed out" {
		t.Fatalf("unexpected callback payload: %s", jsonx.MarshalString(got[0]))
	}
}

// A herdr follow-up run always reports its result to the main conversation even
// when reportResults is off, records reportStatus/reportSkipReason so delivery
// state is visible, and flushes queued reports as soon as main finishes a turn
// (Discord: 南京最清纯).
func TestHerdrFollowAlwaysReportsAndTracksDelivery(t *testing.T) {
	ctx := context.Background()
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":false}}`)
	w := HerdrWatch{ThreadID: "main", PaneID: "hc:t6", WorkspaceID: "ws1", Workspace: "alma", Task: "push git"}
	run := a.HerdrStopped(ctx, "codex finished pushing", w, "")
	if run == nil {
		t.Fatal("expected herdr follow-up run")
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })

	// Simulate main thread busy when the follow-up completes: report is queued.
	h.mu.Lock()
	h.busy = true
	h.mu.Unlock()
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(run, "threadId"), "source", "dispatch", "assistantMessageId", "a1"))
	got := a.GetRun(sv(run, "id"))
	if got.Val("status") != "done" || got.Val("reportStatus") != "queued" || got.Val("reportMessageId") != nil {
		t.Fatalf("expected queued delivery while main is busy: %s", jsonx.MarshalString(got))
	}

	// Main finishes its turn: queued report flushes immediately without waiting for timer.
	h.mu.Lock()
	h.busy = false
	h.mu.Unlock()
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "main", "assistantMessageId", "m1"))
	got = a.GetRun(sv(run, "id"))
	if got.Val("reportStatus") != "delivered" || sv(got, "reportMessageId") == "" {
		t.Fatalf("expected delivered after main turn ends: %s", jsonx.MarshalString(got))
	}
	if len(h.notices) != 1 || !strings.Contains(h.notices[0], "All done: the report is shipped.") {
		t.Fatalf("notices: %v", h.notices)
	}

	// Control: a non-herdr dispatch run with reportResults:false records why it skipped.
	plain, err := a.Dispatch(ctx, DispatchInput{Title: "Side task", Task: "do something"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(plain, "threadId"), "source", "dispatch", "assistantMessageId", "a2"))
	gotPlain := a.GetRun(sv(plain, "id"))
	if gotPlain.Val("reportStatus") != "skipped" || gotPlain.Val("reportSkipReason") != "report_results_off" {
		t.Fatalf("expected skipped report_results_off: %s", jsonx.MarshalString(gotPlain))
	}
	if len(h.notices) != 1 {
		t.Fatalf("plain run should not have posted: %v", h.notices)
	}
}

// A bot ask from a project conversation reports there (reportThreadId), not
// into the main conversation; a report into a conversation that is gone
// still reaches the main one (Discord: jujuxia — done / delivered, the
// receipt in the main chat).
func TestReportGoesToTheAskingThread(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true},"runs":[]}`)
	ctx := context.Background()
	run, err := a.Dispatch(ctx, DispatchInput{Title: "Review", Task: "Review the diff", SourceThreadID: "proj1", ReportThreadID: "proj1"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 1 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", "bg1", "assistantMessageId", "m1"))
	got := a.GetRun(sv(run, "id"))
	h.mu.Lock()
	notices := append([]string(nil), h.notices...)
	h.mu.Unlock()
	if got.Val("reportStatus") != "delivered" || len(notices) != 1 || !strings.HasPrefix(notices[0], "proj1|") {
		t.Fatal(jsonx.MarshalString(got), notices)
	}

	h.mu.Lock()
	h.refuse = "gone1"
	h.mu.Unlock()
	run, err = a.Dispatch(ctx, DispatchInput{Title: "Review", Task: "Review it again", SourceThreadID: "gone1", ReportThreadID: "gone1"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, h, func() bool { return len(h.turns) == 2 })
	a.ThreadEvent(ctx, "generation_completed", obj("threadId", sv(a.GetRun(sv(run, "id")), "threadId"), "assistantMessageId", "m2"))
	got = a.GetRun(sv(run, "id"))
	h.mu.Lock()
	defer h.mu.Unlock()
	if got.Val("reportStatus") != "delivered" || len(h.notices) != 2 || !strings.HasPrefix(h.notices[1], "main|") {
		t.Fatal(jsonx.MarshalString(got), h.notices)
	}
}
