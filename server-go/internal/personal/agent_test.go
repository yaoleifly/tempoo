package personal

import (
	"errors"
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type fakeHost struct {
	nopHost
	mu         sync.Mutex
	threads    map[string]bool
	generating int // polls left while "generating"
	turns       []string
	turnEfforts []string
	metas       []string
	notices    []string
	acks       []string
	cron       []string
	cronSteps  []*jsonx.Object
	jobs       string // the answer to listJobs, when set
	broadcasts int
	synced     int
	small      string
	recent     []TriageCandidate
	busy       bool
	nextID     int
	voices     []string
	stopped    []string
	created    []string
	noticeKeys []string // every PostNotice call's noticeID, retries included
	postErr    error    // PostNotice fails (no answer from the host)
	refuse     string   // PostNotice into this thread fails (it is gone)
	reportOf   string   // ReportRepeatOf's answer
	reportAsks []string // every ReportRepeatOf call
	hidden     []string // every HideRepeat call
	pushes     []string // every PushPhone call
}

func (h *fakeHost) StopGeneration(_ context.Context, threadID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = append(h.stopped, threadID)
}

func (h *fakeHost) VoiceReply(_ context.Context, threadID, messageID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.voices = append(h.voices, threadID+"|"+messageID)
}

func (h *fakeHost) ThreadExists(_ context.Context, id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.threads[id]
}
func (h *fakeHost) ThreadMetadata(_ context.Context, id string) *jsonx.Object {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.threads[id] {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("title", "T "+id)
	if strings.HasPrefix(id, "bg") {
		o.Set("personalRun", jsonx.NewObject())
	}
	return o
}
func (h *fakeHost) IsGenerating(context.Context, string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.generating > 0 {
		h.generating--
		return true
	}
	return false
}
func (h *fakeHost) DefaultModel(context.Context) string { return "p:m" }
func (h *fakeHost) StartTurn(_ context.Context, th, model, text, source string, meta *jsonx.Object, reasoningEffort string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.turns = append(h.turns, th+"|"+model+"|"+source+"|"+text+"|"+jsonx.MarshalString(meta))
	h.turnEfforts = append(h.turnEfforts, reasoningEffort)
	return nil
}
func (h *fakeHost) CreateThread(_ context.Context, title, model string, meta *jsonx.Object) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := "bg" + string(rune('0'+h.nextID))
	h.threads[id] = true
	h.created = append(h.created, id+"|"+jsonx.MarshalString(meta))
	return id, nil
}
func (h *fakeHost) PostNotice(_ context.Context, th, text, noticeID string, meta *jsonx.Object, _ any) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.noticeKeys = append(h.noticeKeys, noticeID)
	if h.postErr != nil {
		return "", h.postErr
	}
	if h.refuse != "" && th == h.refuse {
		return "", errors.New("no such thread")
	}
	if h.busy {
		return "", nil
	}
	h.notices = append(h.notices, th+"|"+text+"|"+jsonx.MarshalString(meta))
	return "n" + string(rune('0'+len(h.notices))), nil
}
func (h *fakeHost) UpdateNoticeMeta(_ context.Context, id string, meta *jsonx.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.metas = append(h.metas, id+" "+jsonx.MarshalString(meta))
}
func (h *fakeHost) SmallText(context.Context, string, string, string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.small
}
func (h *fakeHost) AckMessage(_ context.Context, id, emoji string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.acks = append(h.acks, id+emoji)
	return true
}
func (h *fakeHost) RecentThreads(context.Context) []TriageCandidate {
	if h.recent != nil {
		return h.recent
	}
	return []TriageCandidate{{ID: "other", Title: "Other"}}
}
func (h *fakeHost) StateChanged(*jsonx.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcasts++
}
func (h *fakeHost) Cron(_ context.Context, step *jsonx.Object) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	op := sv(step, "op")
	h.cron = append(h.cron, op)
	h.cronSteps = append(h.cronSteps, step)
	switch op {
	case "listJobs":
		h.synced++
		if h.jobs != "" {
			v, _ := jsonx.Parse([]byte(h.jobs))
			return v, nil
		}
		v, _ := jsonx.Parse([]byte(`[{"id":"job1","enabled":true,"payload":{"personalCheckIn":true,"threadId":"main"}}]`))
		return v, nil
	case "addJob":
		return obj("id", "job2"), nil
	}
	return true, nil
}
func (h *fakeHost) HerdrChats(context.Context) ([]any, error) {
	o := jsonx.NewObject()
	o.Set("paneId", "p1")
	o.Set("status", "working")
	return []any{o}, nil
}

var fixedNow = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

const stateFixture = `{"settings":{"threadId":"main","dailyBudgetUsd":1},
"runs":[{"id":"r1aaaaaaaa","kind":"dispatch","title":"Old","status":"done","source":"dispatch","startedAt":"2026-11-12T09:00:00.000Z","costUsd":0,"extra":{"kept":true}},
{"id":"r2bbbbbbbb","kind":"routine","title":"Waiting","status":"waiting","threadId":"w1","source":"cron","startedAt":"2026-11-12T09:30:00.000Z","costUsd":0.5}],
"approvals":[{"id":"a1cccccccc","runId":"r2bbbbbbbb","threadId":"w1","category":"send","action":"send mail","status":"pending","createdAt":"2026-11-12T09:31:00.000Z","messageId":"m1"},
{"id":"a2dddddddd","threadId":"w1","category":"spend","action":"buy","status":"pending","createdAt":"2026-11-10T09:31:00.000Z"}],
"spend":{"DAY":1.23456},"routes":{},"grants":[],"queue":[{"text":"x","meta":{"type":"progress"}},{"text":"y","meta":{"type":"report"}}],"checkInJobId":"job1"}`

func newAgent(t *testing.T) (*Agent, *fakeHost, string) {
	t.Helper()
	dir := t.TempDir()
	day := LocalDay(fixedNow)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(strings.Replace(stateFixture, "DAY", day, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{threads: map[string]bool{"main": true, "w1": true, "other": true}}
	a := New(dir, h)
	a.now = func() time.Time { return fixedNow }
	a.sleep = func(time.Duration) {}
	return a, h, dir
}

func serve(t *testing.T, s *Service, method, target, body string) (int, string) {
	t.Helper()
	reg := router.New("")
	s.Register(reg)
	w, err := routetest.Do(t, reg, method, target, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	return w.Code, strings.TrimSpace(w.Body.String())
}

func TestOverviewAndRuns(t *testing.T) {
	a, _, _ := newAgent(t)
	s := &Service{Agent: a}
	code, body := serve(t, s, "GET", "/api/personal", "")
	if code != 200 || !strings.Contains(body, `"threadId":"main"`) || !strings.Contains(body, `"today":{"spentUsd":1.2346,"budgetUsd":1,"over":true},"running":0,"pendingApprovals":1,"notifications":{"status":"off","apps":[]}`) {
		t.Fatal(code, body)
	}
	_, body = serve(t, s, "GET", "/api/personal/runs?limit=1", "")
	if !strings.HasPrefix(body, `{"runs":[{"id":"r2bbbbbbbb"`) || !strings.Contains(body, `"herdrChats":[{"paneId":"p1","status":"working"}]`) {
		t.Fatal(body)
	}
	_, body = serve(t, s, "GET", "/api/personal/runs?kind=dispatch&limit=x", "")
	if !strings.Contains(body, `"extra":{"kept":true}`) || !strings.HasSuffix(body, `"herdrChats":[]}`) {
		t.Fatal(body)
	}
	if code, body = serve(t, s, "GET", "/api/personal/runs/r1a", ""); code != 200 || !strings.Contains(body, `"title":"Old"`) {
		t.Fatal(code, body)
	}
	if code, body = serve(t, s, "GET", "/api/personal/runs/zz", ""); code != 404 || body != `{"error":"No such run"}` {
		t.Fatal(code, body)
	}
	// The two-day-old request expired on the read.
	if _, body = serve(t, s, "GET", "/api/personal/approvals", ""); !strings.HasPrefix(body, `{"approvals":[{"id":"a1cccccccc"`) || strings.Contains(body, "a2dd") {
		t.Fatal(body)
	}
	if code, body = serve(t, &Service{}, "GET", "/api/personal", ""); code != 503 || body != `{"error":"Personal agent is not ready"}` {
		t.Fatal(code, body)
	}
}

func TestMainAndSettings(t *testing.T) {
	a, h, dir := newAgent(t)
	s := &Service{Agent: a}
	if code, body := serve(t, s, "PUT", "/api/personal/main", `{}`); code != 400 || body != `{"error":"threadId is required"}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "PUT", "/api/personal/main", `{"threadId":"gone"}`); code != 404 || body != `{"error":"Thread not found"}` {
		t.Fatal(code, body)
	}
	a.turns.cronAttached = true
	if code, body := serve(t, s, "PUT", "/api/personal/main", `{"threadId":"other"}`); code != 200 || !strings.HasPrefix(body, `{"threadId":"other"`) {
		t.Fatal(code, body)
	}
	code, body := serve(t, s, "PUT", "/api/personal/settings", `{"threadId":"x","permissions":{"web":"never"},"routing":{"autoHandle":false},"dailyBudgetUsd":null}`)
	if code != 200 || !strings.Contains(body, `"threadId":"other"`) || !strings.Contains(body, `"web":"never","browser":"allow"`) || !strings.Contains(body, `"autoHandle":false}`) || !strings.Contains(body, `"budgetUsd":null,"over":false`) {
		t.Fatal(code, body)
	}
	// Every save pushes Node a snapshot too, so there are at least two.
	if h.synced != 2 || h.broadcasts < 2 {
		t.Fatal(h.synced, h.broadcasts)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	st := string(raw)
	if !strings.Contains(st, `"settings":{"threadId":"other"`) || strings.Contains(st, `"progress"`) || !strings.Contains(st, `"checkInJobId":"job1"`) || !strings.Contains(st, `"extra":{"kept":true}`) {
		t.Fatal(st)
	}
	// A fresh agent reads back what this one saved.
	if New(dir, h).Settings().Permissions["web"] != "never" {
		t.Fatal("not persisted")
	}
}

func TestDecideApproval(t *testing.T) {
	a, h, _ := newAgent(t)
	s := &Service{Agent: a}
	if code, body := serve(t, s, "POST", "/api/personal/approvals/a1", `{"decision":"maybe"}`); code != 400 || body != `{"error":"decision must be \"approve\" or \"deny\""}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "POST", "/api/personal/approvals/a2", `{"decision":"approve"}`); code != 409 || body != `{"error":"Already expired"}` {
		t.Fatal(code, body)
	}
	h.generating = 3
	code, body := serve(t, s, "POST", "/api/personal/approvals/a1", `{"decision":"approve"}`)
	if code != 200 || !strings.Contains(body, `"status":"approved","createdAt":"2026-11-12T09:31:00.000Z","messageId":"m1","decidedAt":"2026-11-12T10:00:00.000Z"`) {
		t.Fatal(code, body)
	}
	if len(h.turns) != 1 || h.turns[0] != `w1|p:m|cron|[The user approved request a1cccccccc] You may now send messages or email as you: send mail`+"\nDo exactly that, then finish with your conclusion."+`|{"personalApprovalId":"a1cccccccc"}` {
		t.Fatal(h.turns)
	}
	if len(h.metas) != 1 || h.metas[0] != `m1 {"type":"approval","approvalId":"a1cccccccc","runId":"r2bbbbbbbb","threadId":"w1","category":"send","status":"approved","title":"Waiting","action":"send mail"}` {
		t.Fatal(h.metas)
	}
	run := a.GetRun("r2")
	if run.Val("status") != "running" || run.Val("resumed") != true || len(a.st.grants) != 1 {
		t.Fatal(jsonx.MarshalString(run))
	}
	if code, body := serve(t, s, "POST", "/api/personal/approvals/a1", `{"decision":"deny"}`); code != 409 || body != `{"error":"Already approved"}` {
		t.Fatal(code, body)
	}
}

func TestDenyFinishesWaitingRun(t *testing.T) {
	a, h, _ := newAgent(t)
	s := &Service{Agent: a}
	code, body := serve(t, s, "POST", "/api/personal/approvals/a1cccccccc", `{"decision":"deny"}`)
	if code != 200 || !strings.Contains(body, `"status":"denied"`) || len(h.turns) != 0 {
		t.Fatal(code, body, h.turns)
	}
	run := a.GetRun("r2bbbbbbbb")
	if run.Val("status") != "done" || run.Val("summary") != "Declined: send mail" || run.Val("resumed") != false || run.Has("error") {
		t.Fatal(jsonx.MarshalString(run))
	}
}

func TestOddBodiesDefer(t *testing.T) {
	a, _, _ := newAgent(t)
	reg := router.New("")
	(&Service{Agent: a}).Register(reg)
	// limit[a]=1 is a qs object: Number({a:'1'}) is NaN, so the default 50.
	if w, err := routetest.Do(t, reg, "GET", "/api/personal/runs?limit[a]=1&limit[x]=2", ""); err != nil || w.Code != 200 {
		t.Fatal("qs object", err)
	}
	if n := numberQuery(mustQuery("limit[]=3"), "limit"); n != 3 {
		t.Fatal(n)
	}
	if n := numberQuery(mustQuery("limit=1&limit=2"), "limit"); n == n {
		t.Fatal(n)
	}
	req := httptest.NewRequest("PUT", "/api/personal/settings", strings.NewReader("x=1"))
	req.Header.Set("Content-Type", "text/plain")
	if err := reg.Lookup(req).Handler(httptest.NewRecorder(), req, []byte("x=1"), false); err == nil {
		t.Fatal("served a non-JSON body")
	}
}

func mustQuery(q string) url.Values {
	v, err := url.ParseQuery(q)
	if err != nil {
		panic(err)
	}
	return v
}

// A new main conversation keeps the ones it replaced reachable: newest
// first, the one made main again leaves the list, deleted ones are left
// out, and the list survives a restart (Lifesign).
func TestPastMainThreads(t *testing.T) {
	a, h, dir := newAgent(t)
	s := &Service{Agent: a}
	if code, body := serve(t, s, "GET", "/api/personal/past", ""); code != 200 || body != `{"threads":[]}` {
		t.Fatal(code, body)
	}
	h.mu.Lock()
	h.threads["second"] = true
	h.mu.Unlock()
	for _, id := range []string{"second", "second", "other"} {
		if code, body := serve(t, s, "PUT", "/api/personal/main", `{"threadId":"`+id+`"}`); code != 200 {
			t.Fatal(code, body)
		}
	}
	until := fixedNow.UTC().Format("2006-01-02T15:04:05.000Z")
	want := `{"threads":[{"threadId":"second","until":"` + until + `","title":"T second"},{"threadId":"main","until":"` + until + `","title":"T main"}]}`
	if _, body := serve(t, s, "GET", "/api/personal/past", ""); body != want {
		t.Fatal(body)
	}
	if code, _ := serve(t, s, "PUT", "/api/personal/main", `{"threadId":"main"}`); code != 200 {
		t.Fatal(code)
	}
	if _, body := serve(t, s, "GET", "/api/personal/past", ""); !strings.HasPrefix(body, `{"threads":[{"threadId":"other"`) || strings.Contains(body, `"main"`) {
		t.Fatal(body)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(raw), `"pastMain":[{"threadId":"second"`) {
		t.Fatal(string(raw))
	}
	h.mu.Lock()
	delete(h.threads, "second")
	h.mu.Unlock()
	b := New(dir, h)
	list, err := b.PastMainThreads(context.Background())
	if err != nil || len(list) != 1 || sv(list[0].(*jsonx.Object), "threadId") != "other" {
		t.Fatal(list, err)
	}
	if code, body := serve(t, &Service{}, "GET", "/api/personal/past", ""); code != 503 {
		t.Fatal(code, body)
	}
}

// G23: a lazy server's idle agent (no state, no host) answers the past
// main threads and a run by id as Node's fresh agent would.
func TestIdleAgentPastAndRun(t *testing.T) {
	s := &Service{Idle: func() *Agent { return New(t.TempDir(), nil) }}
	if code, body := serve(t, s, "GET", "/api/personal/past", ""); code != 200 || body != `{"threads":[]}` {
		t.Fatal(code, body)
	}
	if code, body := serve(t, s, "GET", "/api/personal/runs/r1", ""); code != 404 || body != `{"error":"No such run"}` {
		t.Fatal(code, body)
	}
	// An agent with past threads still needs its host to name them.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"pastMain":[{"threadId":"x","until":"2026-01-01T00:00:00.000Z"}]}`), 0o644)
	if _, err := New(dir, nil).PastMainThreads(context.Background()); err == nil {
		t.Fatal("past threads looked up without a host")
	}
}

func (h *fakeHost) ReportRepeatOf(_ context.Context, threadID, messageID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reportAsks = append(h.reportAsks, threadID+"|"+messageID)
	return h.reportOf
}

func (h *fakeHost) HideRepeat(_ context.Context, messageID, ofID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hidden = append(h.hidden, messageID+"|"+ofID)
}

func (h *fakeHost) PushPhone(_ context.Context, threadID, _, _ string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pushes = append(h.pushes, threadID)
}
