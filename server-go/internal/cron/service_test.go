package cron

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

// These port electron/services/cronService.test.ts. Node's half of a run
// (thread creation, the stored reply's text, delivery, posting) is a fake
// bridge here; the socket is an in-memory wsClient whose sends the test
// reads; time is a fake clock passed to the service and to the watchdog's
// check, since the Go timers run in real time.

func mustParse(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatalf("parse %s: %v", s, err)
	}
	return v
}

func mkObj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

type harness struct {
	t        *testing.T
	s        *Service
	dir      string
	clock    atomic.Int64
	notifies atomic.Int64
	threads  atomic.Int64

	mu       sync.Mutex
	ops      []*jsonx.Object
	on       map[string]func(b *jsonx.Object) (any, error)
	settings string
	sentMsgs []*jsonx.Object
	ws       *wsClient
}

var t0 = time.Date(2026, 9, 12, 16, 4, 27, 0, time.UTC).UnixMilli()

func newHarness(t *testing.T) *harness { return newHarnessIn(t, t.TempDir()) }

func newHarnessIn(t *testing.T, dir string) *harness { return newHarnessDB(t, dir, nil) }

// newHarnessDB is a harness whose service reads threads from db from its
// start (its load already looks threads up).
func newHarnessDB(t *testing.T, dir string, db *sql.DB) *harness {
	h := &harness{t: t, dir: dir, on: map[string]func(*jsonx.Object) (any, error){},
		settings: `{"chat":{"defaultModel":"test:model"}}`}
	h.clock.Store(t0)
	h.s = &Service{
		Now: func() time.Time { return time.UnixMilli(h.clock.Load()).UTC() },
		Settings: func(context.Context) (*jsonx.Object, error) {
			h.mu.Lock()
			raw := h.settings
			h.mu.Unlock()
			v, err := jsonx.Parse([]byte(raw))
			if err != nil {
				return nil, err
			}
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
		Node:   h.node,
		Notify: func() { h.notifies.Add(1) },
	}
	if db != nil {
		h.s.DB = func() *sql.DB { return db }
	}
	h.s.Start(dir, "UTC")
	h.s.run(func(*task) {
		h.s.watchdog.clear() // the tests run the check with their own clock
		h.s.ws.close()
		ctx, cancel := context.WithCancel(context.Background())
		h.ws = &wsClient{s: h.s, ctx: ctx, cancel: cancel, open: true, out: make(chan []byte, 256)}
		h.s.ws = h.ws
	})
	t.Cleanup(func() {
		h.s.Stop()
		if !h.s.Drain(5 * time.Second) {
			t.Errorf("cron tasks still running 5s after Stop")
		}
	})
	return h
}

func (h *harness) setSettings(s string) { h.mu.Lock(); h.settings = s; h.mu.Unlock() }
func (h *harness) advance(ms int64)     { h.clock.Add(ms) }

func (h *harness) handle(op string, fn func(b *jsonx.Object) (any, error)) {
	h.mu.Lock()
	h.on[op] = fn
	h.mu.Unlock()
}

func (h *harness) node(_ context.Context, body any, _ bool) (any, error) {
	b := body.(*jsonx.Object)
	op, _ := b.Val("op").(string)
	h.mu.Lock()
	h.ops = append(h.ops, b)
	fn := h.on[op]
	h.mu.Unlock()
	if fn != nil {
		return fn(b)
	}
	switch op {
	case "thread":
		return mkObj("id", "isolated-"+jsonx.FormatNumber(float64(h.threads.Add(1)))), nil
	case "main-prepare":
		return mkObj("found", true, "messageText", toStr(get(get(b.Val("job"), "payload"), "systemEvent"))+"\n\n[routine]",
			"model", "test:model", "workspaceId", "workspace"), nil
	case "response":
		return h.reply("Reminder delivered")(b)
	case "post":
		return mkObj("id", "posted-1"), nil
	}
	return jsonx.NewObject(), nil
}

// reply answers the "response" op with text as the stored reply of the
// thread the message id names ("reply:<thread>").
func (h *harness) reply(text string) func(b *jsonx.Object) (any, error) {
	return func(b *jsonx.Object) (any, error) {
		tid := strings.TrimPrefix(toStr(b.Val("messageId")), "reply:")
		parts := 0.0
		if text != "" {
			parts = 1
		}
		quiet := text == "(no output)"
		return mkObj("found", true, "threadId", tid, "role", "assistant", "responseText", text, "finalText", text,
			"partCount", parts, "quiet", quiet, "quietFinal", quiet), nil
	}
}

func (h *harness) opsOf(op string) []*jsonx.Object {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*jsonx.Object
	for _, b := range h.ops {
		if b.Val("op") == op {
			out = append(out, b)
		}
	}
	return out
}

// sent is every message the service wrote on its socket so far.
func (h *harness) sent() []*jsonx.Object {
	h.mu.Lock()
	defer h.mu.Unlock()
	for {
		select {
		case b := <-h.ws.out:
			v, _ := jsonx.Parse(b)
			o, _ := jsonx.AsObject(v)
			h.sentMsgs = append(h.sentMsgs, o)
			continue
		default:
		}
		break
	}
	return append([]*jsonx.Object{}, h.sentMsgs...)
}

func (h *harness) sentTypes() []string {
	var out []string
	for _, m := range h.sent() {
		out = append(out, toStr(m.Val("type")))
	}
	return out
}

func (h *harness) eventually(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) do(fn func(t *task)) { h.s.run(fn) }

func (h *harness) add(opts string) (*jsonx.Object, error) {
	var job *jsonx.Object
	var err error
	h.do(func(t *task) { job, err = h.s.addJob(t, mustParse(h.t, opts)) })
	return job, err
}

func (h *harness) mustAdd(opts string) *jsonx.Object {
	h.t.Helper()
	job, err := h.add(opts)
	if err != nil {
		h.t.Fatalf("addJob: %v", err)
	}
	return job
}

func (h *harness) update(id any, patch string) (*jsonx.Object, error) {
	var job *jsonx.Object
	var err error
	h.do(func(t *task) { job, err = h.s.updateJob(t, id, mustParse(h.t, patch)) })
	return job, err
}

// reminder is the vitest's add(mode, schedule): a one-shot for
// "current-thread".
func (h *harness) reminder(mode, schedule string) *jsonx.Object {
	return h.mustAdd(`{"name":"three-minute reminder","scheduleType":"at","schedule":"` + schedule + `","executionMode":"` + mode +
		`","payload":{"threadId":"current-thread","systemEvent":"Remind me"}}`)
}

// due runs a one-shot as its timer would (`void executeOneShot(job)`).
func (h *harness) due(job *jsonx.Object) {
	h.do(func(t *task) {
		j := h.s.getJob(job.Val("id"))
		h.s.spawn(func(t *task) { h.s.executeOneShot(t, j) })
	})
}

// runNow is runJobNow / POST /run.
func (h *harness) runNow(job *jsonx.Object) {
	h.do(func(t *task) {
		j := h.s.getJob(job.Val("id"))
		h.s.spawn(func(t *task) { h.s.executeJob(t, j) })
	})
}

func (h *harness) active(job *jsonx.Object) *activeGen {
	var a *activeGen
	h.do(func(*task) {
		if g := h.s.active[mapKey(job.Val("id"))]; g != nil {
			c := *g
			a = &c
		}
	})
	return a
}

func (h *harness) wsEvent(typ string, data *jsonx.Object) {
	h.do(func(t *task) { h.s.handleWsMessage(t, mkObj("type", typ, "data", data)) })
}

func (h *harness) complete(job *jsonx.Object) {
	h.t.Helper()
	info := h.active(job)
	if info == nil {
		h.t.Fatalf("no active run for %v", job.Val("id"))
	}
	h.wsEvent("generation_completed", mkObj("threadId", info.threadID, "source", "cron", "cronRunId", info.runID,
		"cronAttemptId", info.attemptID, "assistantMessageId", "reply:"+info.threadID))
}

func (h *harness) fail(info *activeGen, msg string) {
	h.wsEvent("generation_error", mkObj("threadId", info.threadID, "error", msg, "source", "cron", "cronRunId", info.runID, "cronAttemptId", info.attemptID))
}

// runs is getJobRuns(id) as JSON (a snapshot).
func (h *harness) runs(job *jsonx.Object) []map[string]any {
	var raw string
	h.do(func(*task) { raw = jsonx.MarshalString(h.s.getJobRuns(toStr(job.Val("id")), 20)) })
	var out []map[string]any
	for _, r := range mustParse(h.t, raw).([]any) {
		o := r.(*jsonx.Object)
		m := map[string]any{}
		for _, k := range o.Keys() {
			m[k] = o.Val(k)
		}
		out = append(out, m)
	}
	return out
}

func (h *harness) job(job *jsonx.Object) *jsonx.Object {
	var out *jsonx.Object
	h.do(func(*task) {
		if j, ok := jsonx.AsObject(h.s.getJob(job.Val("id"))); ok {
			out = mustParse(h.t, jsonx.MarshalString(j)).(*jsonx.Object)
		}
	})
	return out
}

func (h *harness) cleanup() {
	h.do(func(t *task) { h.s.cleanupStuckGenerations(t, h.s.nowMS()) })
}

func (h *harness) runError(job *jsonx.Object) any {
	h.t.Helper()
	runs := h.runs(job)
	if len(runs) == 0 {
		h.t.Fatalf("no runs")
	}
	return runs[0]["error"]
}

func eqStrings(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// ── pure functions ──

func TestRunTimeLimitSelection(t *testing.T) {
	settings := func(s string) any { return mustParse(t, s) }
	for _, c := range []struct {
		payload, settings string
		want              float64
	}{
		{`{}`, `null`, 600},
		{`{}`, `{"cron":{"defaultTimeoutSeconds":1800}}`, 1800},
		{`{"timeoutSeconds":3600}`, `{"cron":{"defaultTimeoutSeconds":1800}}`, 3600},
		{`{"timeoutSeconds":0}`, `{"cron":{"defaultTimeoutSeconds":1800}}`, 0},
		{`{"timeoutSeconds":null}`, `{"cron":{"defaultTimeoutSeconds":0}}`, 0},
		// an invalid value never disables the limit
		{`{"timeoutSeconds":-5}`, `null`, 600},
		{`{}`, `{"cron":{"defaultTimeoutSeconds":"30m"}}`, 600},
		{`{}`, `{"cron":{"defaultTimeoutSeconds":5}}`, 600},
	} {
		if got := resolveTimeoutSeconds(mustParse(t, c.payload), settings(c.settings)); got != c.want {
			t.Errorf("resolveTimeoutSeconds(%s, %s) = %v, want %v", c.payload, c.settings, got, c.want)
		}
	}
	for _, ok := range []any{0.0, 30.0, 600.0, 86_400.0, nil, undefined} {
		if err := validateTimeoutSeconds(ok, "timeoutSeconds"); err != nil {
			t.Errorf("validateTimeoutSeconds(%v): %v", ok, err)
		}
	}
	for _, bad := range []any{-1.0, 1.0, 29.0, 86_401.0, 90.5, "600", true} {
		err := validateTimeoutSeconds(bad, "timeoutSeconds")
		if err == nil || !strings.Contains(err.Error(), "timeoutSeconds") {
			t.Errorf("validateTimeoutSeconds(%v) = %v", bad, err)
		}
	}
}

func TestStuckRunDetection(t *testing.T) {
	const start = 1_000_000
	yes := func() bool { return true }
	no := func() bool { return false }
	info := &activeGen{startedAt: start, lastActivityAt: start + 599_000}
	if v := evaluateActiveGeneration(info, start+599_999, 600, yes); v != nil {
		t.Errorf("before the limit: %+v", v)
	}
	if v := evaluateActiveGeneration(info, start+600_000, 600, yes); v == nil || !v.timeout || v.limit != 600 {
		t.Errorf("at the limit, still streaming: %+v", v)
	}
	quiet := &activeGen{startedAt: start, lastActivityAt: start}
	if v := evaluateActiveGeneration(quiet, start+48*3600_000, 0, yes); v != nil {
		t.Errorf("no limit, generating: %+v", v)
	}
	ended := &activeGen{startedAt: start, lastActivityAt: start + 60_000}
	if v := evaluateActiveGeneration(ended, start+60_000+orphanedRunIdleMS-1, 0, no); v != nil {
		t.Errorf("inside the idle grace: %+v", v)
	}
	if v := evaluateActiveGeneration(ended, start+60_000+orphanedRunIdleMS, 0, no); v == nil || v.timeout || v.idleMS != orphanedRunIdleMS {
		t.Errorf("orphaned: %+v", v)
	}
	settling := &activeGen{startedAt: start, lastActivityAt: start, settling: true}
	if v := evaluateActiveGeneration(settling, start+10*3600_000, 600, no); v != nil {
		t.Errorf("settling: %+v", v)
	}
}

func TestIntervalsAndDurations(t *testing.T) {
	for in, want := range map[string]float64{"30s": 30_000, "5m": 300_000, "2h": 7_200_000, "1d": 86_400_000, "0s": 0} {
		if got, err := parseInterval(in); err != nil || got != want {
			t.Errorf("parseInterval(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []any{"5 m", "5w", "", "-1s"} {
		if _, err := parseInterval(bad); err == nil || !strings.HasPrefix(err.Error(), "Invalid interval") {
			t.Errorf("parseInterval(%q): %v", bad, err)
		}
	}
	if _, err := parseInterval(5.0); err == nil || err.Error() != "interval.match is not a function" {
		t.Errorf("parseInterval(5): %v", err)
	}
	if validateNativeInterval(0) == nil || validateNativeInterval(25*86_400_000) == nil || validateNativeInterval(300_000) != nil {
		t.Errorf("validateNativeInterval")
	}
	for in, want := range map[float64]string{0: "0s", 45: "45s", 600: "10m", 1800: "30m", 3661: "1h1m1s", 7200: "2h", -3: "0s", 59.6: "1m"} {
		if got := formatSeconds(in); got != want {
			t.Errorf("formatSeconds(%v) = %q, want %q", in, got, want)
		}
	}
	if p, err := getDeliveryPlatform(mustParse(t, `{}`)); err != nil || p != "telegram" {
		t.Errorf("default platform %q %v", p, err)
	}
	if _, err := getDeliveryPlatform(mustParse(t, `{"deliveryPlatform":null}`)); err == nil {
		t.Errorf("null platform accepted")
	}
	if p, err := getDeliveryPlatform(mustParse(t, `{"deliveryPlatform":"plugin:onebot:qq"}`)); err != nil || p != "plugin:onebot:qq" {
		t.Errorf("a plugin's channel: %q %v", p, err)
	}
}

func TestRunsNewestFirstAndSlice(t *testing.T) {
	var a []any
	for _, s := range []string{"2026-01-02T00:00:00.000Z", "2026-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z"} {
		a = append(a, mkObj("startedAt", s))
	}
	v8Sort(a, newestFirst)
	if get(a[0], "startedAt") != "2026-01-03T00:00:00.000Z" || get(a[2], "startedAt") != "2026-01-01T00:00:00.000Z" {
		t.Errorf("sort: %s", jsonx.MarshalString(a))
	}
	if n := len(jsSlice(a, 2)); n != 2 {
		t.Errorf("slice(0,2) = %d", n)
	}
	if n := len(jsSlice(a, -1)); n != 2 {
		t.Errorf("slice(0,-1) = %d", n)
	}
	if out := jsSlice(nil, 20); out == nil || len(out) != 0 {
		t.Errorf("empty slice must be [] not null")
	}
}

// ── jobs.json ──

func TestExistingJobsFileLoadsUnchanged(t *testing.T) {
	dir := t.TempDir()
	jobs := `[
  {
    "id": "j1",
    "name": "daily",
    "scheduleType": "cron",
    "schedule": "0 9 * * *",
    "executionMode": "isolated",
    "payload": {
      "agentTurn": "hi",
      "timezone": "Asia/Shanghai"
    },
    "enabled": false,
    "createdAt": "2026-01-01T00:00:00.000Z",
    "updatedAt": "2026-01-01T00:00:00.000Z",
    "lastRunAt": null,
    "lastRunResult": null,
    "runCount": 3,
    "extra": {
      "kept": [
        1,
        "two"
      ]
    }
  }
]`
	runs := `[
  {
    "id": "r1",
    "jobId": "j1",
    "startedAt": "2026-01-01T00:00:00.000Z",
    "completedAt": "2026-01-01T00:00:01.000Z",
    "result": "ok",
    "error": null
  }
]`
	if err := os.WriteFile(filepath.Join(dir, "jobs.json"), []byte(jobs), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runs.json"), []byte(runs), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarnessIn(t, dir)
	for name, want := range map[string]string{"jobs.json": jobs, "runs.json": runs} {
		got, _ := os.ReadFile(filepath.Join(dir, name))
		if string(got) != want {
			t.Errorf("%s rewritten on load:\n%s", name, got)
		}
	}
	// A mutation writes the same format back: JSON.stringify(v, null, 2).
	h.do(func(t *task) { h.s.toggleJob(t, "j1", false) })
	got, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
	want := strings.Replace(jobs, `"updatedAt": "2026-01-01T00:00:00.000Z"`, `"updatedAt": "2026-09-12T16:04:27.000Z"`, 1)
	if string(got) != want {
		t.Errorf("jobs.json after toggle:\n%s", got)
	}
}

func TestNotifiesAfterPersistedMutationsAndReceipts(t *testing.T) {
	h := newHarness(t)
	base := h.notifies.Load()
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	if n := h.notifies.Load() - base; n != 1 {
		t.Fatalf("after add: %d notifies", n)
	}
	h.do(func(t *task) { h.s.toggleJob(t, job.Val("id"), false) })
	if _, err := h.update(job.Val("id"), `{"name":"updated"}`); err != nil {
		t.Fatal(err)
	}
	if n := h.notifies.Load() - base; n != 3 {
		t.Fatalf("after toggle and update: %d notifies", n)
	}
	h.runNow(job)
	started := h.notifies.Load()
	h.complete(job)
	h.eventually("the receipt", func() bool { r := h.runs(job); return len(r) == 1 && r[0]["completedAt"] != nil })
	if h.notifies.Load() <= started {
		t.Errorf("no notify for the receipt")
	}
	if r := h.runs(job)[0]; r["result"] != "Reminder delivered" {
		t.Errorf("run: %v", r)
	}
}

func TestPublishesLiveIntervalPhase(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"interval phase","scheduleType":"every","schedule":"5m","executionMode":"main","payload":{"threadId":"current-thread"}}`)
	id := job.Val("id")
	h.eventually("the phase", func() bool { return len(h.opsOf("phase")) >= 2 })
	// unscheduleJob forgets before scheduling: forget, then observe.
	ph := h.opsOf("phase")
	last := ph[len(ph)-1].Val("phase").(*jsonx.Object)
	if last.Val("id") != id || last.Val("schedule") != "5m" || last.Val("intervalMs") != 300_000.0 || last.Val("nextTickAt") != float64(t0+300_000) {
		t.Fatalf("observed phase: %s", jsonx.MarshalString(last))
	}
	n := len(ph)
	h.do(func(t *task) { h.s.toggleJob(t, id, false) })
	h.eventually("the forget", func() bool { return len(h.opsOf("phase")) > n })
	forget := h.opsOf("phase")[n].Val("phase").(*jsonx.Object)
	if forget.Val("id") != id || forget.Has("intervalMs") {
		t.Fatalf("forget: %s", jsonx.MarshalString(forget))
	}
	h.advance(1000)
	h.do(func(t *task) { h.s.toggleJob(t, id, true) })
	h.eventually("the new phase", func() bool {
		ph := h.opsOf("phase")
		p := ph[len(ph)-1].Val("phase").(*jsonx.Object)
		return p.Val("nextTickAt") == float64(t0+1000+300_000)
	})
}

func TestRejectsInvalidChangesBeforePersisting(t *testing.T) {
	h := newHarness(t)
	for _, sch := range []string{"0s", "25d"} {
		if _, err := h.add(`{"name":"invalid","scheduleType":"every","schedule":"` + sch + `"}`); err == nil {
			t.Errorf("every %s accepted", sch)
		}
	}
	if _, err := h.add(`{"name":"invalid","scheduleType":"every","schedule":"5m","payload":{"deliveryPlatform":"unknown-channel"}}`); err == nil ||
		!strings.Contains(err.Error(), "deliveryPlatform") {
		t.Errorf("platform: %v", err)
	}
	if _, err := h.add(`{"name":"x","scheduleType":"every","schedule":"5m","payload":{"timeoutSeconds":10}}`); err == nil ||
		!strings.Contains(err.Error(), "timeoutSeconds") {
		t.Errorf("timeout: %v", err)
	}
	var n int
	h.do(func(*task) { n = len(h.s.listJobs()) })
	if n != 0 {
		t.Fatalf("%d jobs persisted", n)
	}
	job := h.mustAdd(`{"name":"valid","scheduleType":"every","schedule":"5m","payload":{"timeoutSeconds":900}}`)
	id := job.Val("id")
	for _, patch := range []string{
		`{"schedule":"0s","name":"must not overwrite"}`,
		`{"name":"must not persist","payload":{"deliveryPlatform":"unknown-channel"}}`,
		`{"name":"nope","payload":{"timeoutSeconds":100000}}`,
	} {
		if _, err := h.update(id, patch); err == nil {
			t.Errorf("update %s accepted", patch)
		}
	}
	got := h.job(job)
	if got.Val("name") != "valid" || got.Val("schedule") != "5m" || get(got.Val("payload"), "timeoutSeconds") != 900.0 || get(got.Val("payload"), "deliveryPlatform") != undefined {
		t.Fatalf("job changed: %s", jsonx.MarshalString(got))
	}
	var timer bool
	h.do(func(*task) { _, timer = h.s.activeJobs[mapKey(id)].(timerJob) })
	if !timer {
		t.Errorf("working timer destroyed")
	}
}

// ── one-shots ──

func TestOneShotDispatchKeepsItsReceipt(t *testing.T) {
	for _, mode := range []string{"main", "isolated"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			job := h.reminder(mode, "2026-09-12T16:07:27Z")
			h.due(job)
			if h.job(job).Val("enabled") != false {
				t.Fatalf("one-shot not consumed")
			}
			if r := h.runs(job); len(r) != 1 || r[0]["completedAt"] != nil {
				t.Fatalf("runs: %v", r)
			}
			if got := h.sentTypes(); !eqStrings(got, []string{"generate_response"}) {
				t.Fatalf("sent: %v", got)
			}
			sent := h.sent()[0].Val("data").(*jsonx.Object)
			info := h.active(job)
			if sent.Val("threadId") != info.threadID || sent.Val("source") != "cron" ||
				get(sent.Val("userMessageMetadata"), "cronRunId") != info.runID ||
				get(sent.Val("userMessageMetadata"), "sentAtTimeZone") != "UTC" {
				t.Fatalf("generate_response: %s", jsonx.MarshalString(sent))
			}
			if mode == "main" && (info.threadID == "current-thread" || info.deliverThreadID != "current-thread") {
				t.Fatalf("main routine ran in %s for %s", info.threadID, info.deliverThreadID)
			}
			if r := h.runs(job); r[0]["threadId"] != info.threadID { // the run's conversation can be opened from its history
				t.Fatalf("run threadId %v, ran in %s", r[0]["threadId"], info.threadID)
			}
			h.complete(job)
			h.wsEvent("generation_completed", mkObj("threadId", info.threadID, "source", "cron", "cronRunId", info.runID,
				"cronAttemptId", info.attemptID, "assistantMessageId", "reply:"+info.threadID))
			h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
			r := h.runs(job)
			var wantErr any
			if mode == "main" {
				wantErr = "[Delivery Success]"
			}
			if len(r) != 1 || r[0]["result"] != "Reminder delivered" || r[0]["error"] != wantErr {
				t.Fatalf("runs: %v", r)
			}
			if h.active(job) != nil || h.job(job).Val("runCount") != 1.0 {
				t.Fatalf("after completion: active %v job %s", h.active(job), jsonx.MarshalString(h.job(job)))
			}
		})
	}
}

func TestRetriesInTheSameModeAndRun(t *testing.T) {
	for _, mode := range []string{"main", "isolated"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			job := h.reminder(mode, "2026-09-12T16:07:27Z")
			h.due(job)
			first := h.active(job)
			h.fail(first, "temporary error")
			h.fail(first, "temporary error")
			h.eventually("the retry", func() bool { return len(h.sent()) == 2 })
			second := h.active(job)
			if second.retryCount != 1 || second.runID != first.runID || second.threadID == first.threadID {
				t.Fatalf("retry: %+v after %+v", second, first)
			}
			if (mode == "main") != (second.deliverThreadID == "current-thread") {
				t.Fatalf("deliverThreadId %q", second.deliverThreadID)
			}
			if r := h.runs(job); len(r) != 1 || r[0]["threadId"] != second.threadID {
				t.Fatalf("runs: %v", r)
			}
			h.fail(first, "temporary error") // a late duplicate from the prior attempt
			time.Sleep(200 * time.Millisecond)
			var retrying bool
			h.do(func(*task) { retrying = h.s.retry[mapKey(job.Val("id"))] != nil })
			if retrying || len(h.sent()) != 2 {
				t.Fatalf("the old attempt's error scheduled a retry")
			}
		})
	}
}

func TestDeletionCancelsRetryAndKeepsHistory(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	h.fail(h.active(job), "temporary")
	h.do(func(t *task) { _, _ = h.s.removeJob(t, job.Val("id")) })
	var pending int
	h.do(func(*task) { pending = len(h.s.retry) })
	if pending != 0 || !eqStrings(h.sentTypes(), []string{"generate_response"}) {
		t.Fatalf("retry left: %d, sent %v", pending, h.sentTypes())
	}
	if e := h.runError(job); e != "Job removed while running" {
		t.Fatalf("run error %v", e)
	}
	if h.job(job) != nil {
		t.Fatalf("job still there")
	}
}

func TestPastDueOneShotIsConsumedAndNotRefired(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:00:00Z")
	h.eventually("the dispatch", func() bool { return len(h.sent()) == 1 })
	if h.job(job).Val("enabled") != false {
		t.Fatalf("not consumed")
	}
	h.do(func(t *task) { h.s.loadAndScheduleAll(t) })
	time.Sleep(100 * time.Millisecond)
	if len(h.sent()) != 1 {
		t.Fatalf("refired: %v", h.sentTypes())
	}
}

func TestPastDueWithoutTargetThreadKeepsFailedReceipt(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"invalid target","scheduleType":"at","schedule":"2026-09-12T16:00:00Z","executionMode":"main","payload":{}}`)
	h.eventually("the failed receipt", func() bool { r := h.runs(job); return len(r) == 1 && r[0]["completedAt"] != nil })
	if h.job(job).Val("enabled") != false || !strings.Contains(toStr(h.runError(job)), "No threadId") {
		t.Fatalf("job %s runs %v", jsonx.MarshalString(h.job(job)), h.runs(job))
	}
}

func TestLongOneShotWaitsForItsDueTime(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-10-15T16:04:27Z")
	time.Sleep(100 * time.Millisecond)
	h.do(func(t *task) {
		h.s.toggleJob(t, job.Val("id"), false)
		h.s.toggleJob(t, job.Val("id"), true)
	})
	time.Sleep(100 * time.Millisecond)
	var lt *longTimeout
	h.do(func(*task) { lt, _ = h.s.activeJobs[mapKey(job.Val("id"))].(*longTimeout) })
	if len(h.sent()) != 0 || h.job(job).Val("enabled") != true || lt == nil {
		t.Fatalf("a 33-day one-shot fired or lost its timer: sent %v", h.sentTypes())
	}
}

func TestRelativeOneShotKeepsItsAbsoluteDueTime(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "3m")
	if job.Val("schedule") != "2026-09-12T16:07:27.000Z" {
		t.Fatalf("schedule %v", job.Val("schedule"))
	}
	h.advance(60_000)
	h.do(func(t *task) { h.s.loadAndScheduleAll(t) })
	if h.job(job).Val("schedule") != "2026-09-12T16:07:27.000Z" {
		t.Fatalf("schedule moved: %v", h.job(job).Val("schedule"))
	}
}

// threadsDB is a chat_threads table for the service's thread lookups.
func threadsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "threads.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER, metadata TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_threads VALUES ('current-thread', 0, NULL)`); err != nil {
		t.Fatal(err)
	}
	return db
}

// dispatched waits for a due job's run to reach its thread, and stores that
// thread as Node would have.
func (h *harness) dispatched(db *sql.DB, job *jsonx.Object, generating int, meta string) *activeGen {
	h.t.Helper()
	h.eventually("the dispatch", func() bool { return h.active(job) != nil && len(h.runs(job)) == 1 && h.runs(job)[0]["threadId"] != nil })
	info := h.active(job)
	if db != nil {
		if _, err := db.Exec(`INSERT INTO chat_threads VALUES (?, ?, ?)`, info.threadID, generating, meta); err != nil {
			h.t.Fatal(err)
		}
	}
	return info
}

// pseudoyu (11-26): an update restart cut a routine off mid-run; the
// thread's recovery turn finished it, but the run stayed failed with
// "Backend restarted before completion was verified" and its reply was
// never posted.
func TestRestartedRunFollowsItsResumedTurn(t *testing.T) {
	db := threadsDB(t)
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	info := h.dispatched(db, job, 1, `{"isCron":true,"cronFor":"current-thread"}`)
	h2 := newHarnessDB(t, h.dir, db)
	if h2.job(job).Val("enabled") != false {
		t.Fatalf("consumed one-shot re-enabled")
	}
	r := h2.runs(job)
	if len(r) != 1 || r[0]["completedAt"] != nil || r[0]["resumedAfterRestart"] != true || r[0]["threadId"] != info.threadID {
		t.Fatalf("runs after reload: %v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if len(h2.sent()) != 0 {
		t.Fatalf("refired after reload")
	}
	// Another thread's recovery is not this run's.
	h2.wsEvent("generation_completed", mkObj("threadId", "current-thread", "source", "recovery", "assistantMessageId", "reply:current-thread"))
	if h2.runs(job)[0]["completedAt"] != nil || len(h2.opsOf("response")) != 0 {
		t.Fatalf("closed by another thread's turn")
	}
	h2.wsEvent("generation_completed", mkObj("threadId", info.threadID, "source", "recovery", "assistantMessageId", "reply:"+info.threadID))
	h2.eventually("the resumed run's receipt", func() bool { return h2.runs(job)[0]["completedAt"] != nil })
	p := h2.opsOf("post")
	if len(p) != 1 || p[0].Val("threadId") != "current-thread" || p[0].Val("text") != "Reminder delivered" {
		t.Fatalf("posts: %d, run %v", len(p), h2.runs(job)[0])
	}
	if r := h2.runs(job)[0]; r["result"] != "Reminder delivered" || r["error"] != "[Delivery Success]" || r["id"] != info.runID {
		t.Fatalf("run %v", r)
	}
	if h2.active(job) != nil {
		t.Fatalf("still following the run")
	}
}

func TestResumedRunFailsWithItsRecoveryError(t *testing.T) {
	db := threadsDB(t)
	h := newHarness(t)
	job := h.reminder("isolated", "2026-09-12T16:05:27Z")
	h.due(job)
	info := h.dispatched(db, job, 1, `{"isCron":true}`)
	h2 := newHarnessDB(t, h.dir, db)
	h2.wsEvent("generation_error", mkObj("threadId", info.threadID, "source", "recovery", "error", "provider down"))
	h2.eventually("the failed receipt", func() bool { return h2.runs(job)[0]["completedAt"] != nil })
	if e := h2.runError(job); e != "Resumed after a restart, then failed: provider down" {
		t.Fatalf("run error %v", e)
	}
	time.Sleep(100 * time.Millisecond)
	if len(h2.sent()) != 0 {
		t.Fatalf("retried a resumed run: %v", h2.sentTypes())
	}
}

func TestCutOffRunIsClosedWhenNotResumedOrGone(t *testing.T) {
	db := threadsDB(t)
	h := newHarness(t)
	kept := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(kept)
	info := h.dispatched(db, kept, 0, `{"isCron":true,"cronFor":"current-thread"}`)
	gone := h.reminder("isolated", "2026-09-12T16:05:27Z")
	h.due(gone)
	h.dispatched(nil, gone, 0, "")
	h2 := newHarnessDB(t, h.dir, db)
	if r := h2.runs(gone)[0]; r["error"] != restartedRunError || r["completedAt"] == nil {
		t.Fatalf("run without a thread: %v", r)
	}
	if r := h2.runs(kept)[0]; r["completedAt"] != nil {
		t.Fatalf("cut-off run closed at load: %v", r)
	}
	h2.at(orphanedRunIdleMS - 1)
	if h2.active(kept) == nil {
		t.Fatalf("released inside the idle grace")
	}
	h2.at(orphanedRunIdleMS)
	if r := h2.runs(kept)[0]; r["error"] != restartedRunError || r["completedAt"] == nil {
		t.Fatalf("unresumed run: %v", r)
	}
	// The recovery turn carries no cron ids: the stop names only the run's own thread.
	sent := h2.sent()
	if len(sent) != 1 || sent[0].Val("type") != "stop_generation" || jsonx.MarshalString(sent[0].Val("data")) != `{"threadId":"`+info.threadID+`"}` {
		t.Fatalf("sent %v", h2.sentTypes())
	}
}

func TestWaitsForAnUnavailableSocket(t *testing.T) {
	h := newHarness(t)
	h.ws.mu.Lock()
	h.ws.open = false
	h.ws.mu.Unlock()
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	time.Sleep(300 * time.Millisecond)
	if len(h.sent()) != 0 || h.runs(job)[0]["completedAt"] != nil {
		t.Fatalf("dispatched or closed without a socket")
	}
	h.ws.mu.Lock()
	h.ws.open = true
	h.ws.mu.Unlock()
	h.eventually("the dispatch", func() bool { return len(h.sent()) == 1 })
	h.complete(job)
	h.eventually("the receipt", func() bool { return h.runs(job)[0]["result"] == "Reminder delivered" })
}

// ── delivery ──

func TestDeliveryRoutesOnlyByExplicitPlatform(t *testing.T) {
	for _, platform := range []string{"", "telegram", "discord"} {
		t.Run("platform="+platform, func(t *testing.T) {
			h := newHarness(t)
			job := h.reminder("isolated", "2026-09-12T16:07:27Z")
			patch := `{"payload":{"deliverTo":"123456789012345678"}}`
			if platform != "" {
				patch = `{"payload":{"deliverTo":"123456789012345678","deliveryPlatform":"` + platform + `"}}`
			}
			if _, err := h.update(job.Val("id"), patch); err != nil {
				t.Fatal(err)
			}
			h.due(job)
			text := strings.Repeat("r", 5000) + "😀尾部"
			h.handle("response", h.reply(text))
			h.complete(job)
			h.eventually("the delivery", func() bool { return h.runs(job)[0]["completedAt"] != nil })
			want := platform
			if want == "" {
				want = "telegram"
			}
			d := h.opsOf("deliver")
			if len(d) != 1 || d[0].Val("platform") != want || d[0].Val("target") != "123456789012345678" || d[0].Val("text") != text {
				t.Fatalf("deliveries: %v", len(d))
			}
			if r := h.runs(job)[0]; r["result"] != text || r["error"] != "[Delivery Success]" {
				t.Fatalf("run error %v", r["error"])
			}
			prompt := toStr(get(get(h.sent()[0].Val("data"), "userMessage"), "parts").([]any)[0].(*jsonx.Object).Val("text"))
			if !strings.Contains(prompt, want+" target") {
				t.Fatalf("prompt: %q", prompt)
			}
		})
	}
}

func TestDeliveryFailureIsRecorded(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	if _, err := h.update(job.Val("id"), `{"payload":{"deliverTo":"123","deliveryPlatform":"discord"}}`); err != nil {
		t.Fatal(err)
	}
	h.handle("deliver", func(*jsonx.Object) (any, error) { return nil, errors.New("not acknowledged") })
	h.due(job)
	h.complete(job)
	h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
	if e := h.runError(job); e != "[Delivery Failed] not acknowledged" {
		t.Fatalf("run error %v", e)
	}
}

func TestOnlyTheNoOutputSentinelSuppressesDelivery(t *testing.T) {
	for _, text := range []string{"无需重复操作，三分钟已到。", "(no output)"} {
		h := newHarness(t)
		job := h.reminder("main", "2026-09-12T16:07:27Z")
		if _, err := h.update(job.Val("id"), `{"payload":{"threadId":"current-thread","systemEvent":"Remind me","deliverTo":"test-chat"}}`); err != nil {
			t.Fatal(err)
		}
		h.handle("response", h.reply(text))
		h.due(job)
		h.complete(job)
		h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
		quiet := text == "(no output)"
		want := "[Delivery Success]"
		if quiet {
			want = "[Delivery Skipped] Nothing to report"
		}
		if n := len(h.opsOf("deliver")); (n == 0) != quiet || h.runError(job) != want {
			t.Fatalf("%q: %d deliveries, error %v", text, n, h.runError(job))
		}
	}
}

func TestExternalDeliveryUsesFinalTextAndFallsBack(t *testing.T) {
	t.Run("omits multi-step tool narration across external channels", func(t *testing.T) {
		for _, platform := range []string{"discord", "telegram", "weixin", "feishu", "lark"} {
			t.Run(platform, func(t *testing.T) {
				h := newHarness(t)
				job := h.reminder("isolated", "2026-09-12T16:07:27Z")
				patch := `{"payload":{"deliverTo":"target-1","deliveryPlatform":"` + platform + `"}}`
				if _, err := h.update(job.Val("id"), patch); err != nil {
					t.Fatal(err)
				}
				h.handle("response", func(b *jsonx.Object) (any, error) {
					tid := strings.TrimPrefix(toStr(b.Val("messageId")), "reply:")
					return mkObj(
						"found", true, "threadId", tid, "role", "assistant",
						"responseText", "我先查一下状态。\n再看下日志。\n每日巡检结果：一切正常。",
						"finalText", "每日巡检结果：一切正常。",
						"partCount", 5.0, "quiet", false, "quietFinal", false,
					), nil
				})
				h.due(job)
				h.complete(job)
				h.eventually("the delivery", func() bool { return h.runs(job)[0]["completedAt"] != nil })
				d := h.opsOf("deliver")
				if len(d) != 1 || d[0].Val("platform") != platform || d[0].Val("text") != "每日巡检结果：一切正常。" {
					t.Fatalf("deliveries: %v", d)
				}
				if r := h.runs(job)[0]; r["result"] != "每日巡检结果：一切正常。" || r["error"] != "[Delivery Success]" {
					t.Fatalf("run: %v", r)
				}
			})
		}
	})

	t.Run("falls back to full responseText when finalText is empty", func(t *testing.T) {
		h := newHarness(t)
		job := h.reminder("isolated", "2026-09-12T16:07:27Z")
		if _, err := h.update(job.Val("id"), `{"payload":{"deliverTo":"chan-1","deliveryPlatform":"discord"}}`); err != nil {
			t.Fatal(err)
		}
		h.handle("response", func(b *jsonx.Object) (any, error) {
			tid := strings.TrimPrefix(toStr(b.Val("messageId")), "reply:")
			return mkObj(
				"found", true, "threadId", tid, "role", "assistant",
				"responseText", "巡检完成，发现 1 条告警。",
				"finalText", "",
				"partCount", 2.0, "quiet", false, "quietFinal", false,
			), nil
		})
		h.due(job)
		h.complete(job)
		h.eventually("the delivery", func() bool { return h.runs(job)[0]["completedAt"] != nil })
		d := h.opsOf("deliver")
		if len(d) != 1 || d[0].Val("text") != "巡检完成，发现 1 条告警。" {
			t.Fatalf("deliveries: %v", d)
		}
		if r := h.runs(job)[0]; r["result"] != "巡检完成，发现 1 条告警。" || r["error"] != "[Delivery Success]" {
			t.Fatalf("run: %v", r)
		}
	})

	t.Run("skips delivery when finalText after tool narration is quiet sentinel", func(t *testing.T) {
		h := newHarness(t)
		job := h.reminder("isolated", "2026-09-12T16:07:27Z")
		if _, err := h.update(job.Val("id"), `{"payload":{"deliverTo":"chan-1","deliveryPlatform":"discord"}}`); err != nil {
			t.Fatal(err)
		}
		h.handle("response", func(b *jsonx.Object) (any, error) {
			tid := strings.TrimPrefix(toStr(b.Val("messageId")), "reply:")
			return mkObj(
				"found", true, "threadId", tid, "role", "assistant",
				"responseText", "我先检查一下有没有新版本。\n(no output)",
				"finalText", "(no output)",
				"partCount", 3.0, "quiet", false, "quietFinal", true,
			), nil
		})
		h.due(job)
		h.complete(job)
		h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
		if len(h.opsOf("deliver")) != 0 {
			t.Fatalf("expected no delivery, got %d", len(h.opsOf("deliver")))
		}
		if r := h.runs(job)[0]; r["result"] != "(no output)" || r["error"] != "[Delivery Skipped] Nothing to report" {
			t.Fatalf("run: %v", r)
		}
	})
}

func TestDeletingDuringDeliveryAddsNoSuccess(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	if _, err := h.update(job.Val("id"), `{"payload":{"threadId":"current-thread","systemEvent":"Remind me","deliverTo":"test-chat"}}`); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	h.handle("deliver", func(*jsonx.Object) (any, error) { <-release; return jsonx.NewObject(), nil })
	h.due(job)
	h.complete(job)
	h.eventually("the delivery to start", func() bool { return len(h.opsOf("deliver")) == 1 })
	h.do(func(t *task) { _, _ = h.s.removeJob(t, job.Val("id")) })
	close(release)
	time.Sleep(200 * time.Millisecond)
	if r := h.runs(job); len(r) != 1 || r[0]["error"] != "Job removed while running" {
		t.Fatalf("runs: %v", r)
	}
}

func TestIgnoresUnrelatedTurnsAndEmptyOutputFails(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	h.wsEvent("generation_completed", mkObj("threadId", "current-thread", "source", "app", "assistantMessageId", "old-reply"))
	if h.runs(job)[0]["completedAt"] != nil {
		t.Fatalf("an unrelated turn closed the run")
	}
	h.handle("response", h.reply(""))
	h.complete(job)
	h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
	// The failure goes into the conversation as a notice (#789), which
	// annotates the run a moment after it closes.
	h.eventually("the notice", func() bool { return strings.HasSuffix(toStr(h.runError(job)), "[Failure Notice Sent]") })
	if e := h.runError(job); e != "Generation completed without a text result [Failure Notice Sent]" {
		t.Fatalf("run error %v", e)
	}
}

func TestMainRoutinePostsOnlyItsReply(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	info := h.active(job)
	prompt := toStr(get(get(h.sent()[0].Val("data"), "userMessage"), "parts").([]any)[0].(*jsonx.Object).Val("text"))
	if strings.Contains(prompt, "[System Event") || !strings.HasPrefix(prompt, "Remind me") {
		t.Fatalf("prompt %q", prompt)
	}
	side := h.opsOf("thread")[0]
	if side.Val("title") != "⏰ Cron: three-minute reminder" || get(side.Val("metadata"), "cronFor") != "current-thread" || side.Val("workspaceId") != "workspace" {
		t.Fatalf("side thread: %s", jsonx.MarshalString(side))
	}
	h.complete(job)
	h.eventually("the post", func() bool { return h.runs(job)[0]["completedAt"] != nil })
	p := h.opsOf("post")
	if len(p) != 1 || p[0].Val("threadId") != "current-thread" || p[0].Val("text") != "Reminder delivered" {
		t.Fatalf("posts: %d", len(p))
	}
	wantMeta := `{"type":"routine","jobId":"` + toStr(job.Val("id")) + `","runId":"` + info.runID + `","title":"three-minute reminder","threadId":"` + info.threadID + `"}`
	if got := jsonx.MarshalString(p[0].Val("meta")); got != wantMeta || p[0].Has("replyTo") {
		t.Fatalf("post meta %s replyTo %v", got, p[0].Val("replyTo"))
	}
	if r := h.runs(job)[0]; r["result"] != "Reminder delivered" || r["error"] != "[Delivery Success]" {
		t.Fatalf("run %v", r)
	}
}

func TestRoutineReplyQuotesItsMessageInThatConversationOnly(t *testing.T) {
	h := newHarness(t)
	replyTo := `{"messageId":"u1","threadId":"current-thread","role":"user","excerpt":"remind me in 3 minutes"}`
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	if _, err := h.update(job.Val("id"), `{"payload":{"replyTo":`+replyTo+`}}`); err != nil {
		t.Fatal(err)
	}
	h.due(job)
	h.complete(job)
	h.eventually("the post", func() bool { return len(h.opsOf("post")) == 1 })
	if got := jsonx.MarshalString(h.opsOf("post")[0].Val("replyTo")); got != replyTo {
		t.Fatalf("replyTo %s", got)
	}
	other := h.reminder("main", "2026-09-12T16:07:27Z")
	if _, err := h.update(other.Val("id"), `{"payload":{"replyTo":{"messageId":"u1","threadId":"another-thread"}}}`); err != nil {
		t.Fatal(err)
	}
	h.due(other)
	h.complete(other)
	h.eventually("the second post", func() bool { return len(h.opsOf("post")) == 2 })
	if h.opsOf("post")[1].Has("replyTo") {
		t.Fatalf("quoted a message from another conversation")
	}
}

func TestQuietOrToolOnlyRoutinePostsNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		resp *jsonx.Object
	}{
		{"silent final answer", mkObj("found", true, "role", "assistant", "responseText", "I'll check the Slack tabs first.\n\n(no output)",
			"finalText", "(no output)", "partCount", 3.0, "quiet", false, "quietFinal", true)},
		{"tools only", mkObj("found", true, "role", "assistant", "responseText", "", "partCount", 1.0, "quiet", false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			job := h.reminder("main", "2026-09-12T16:07:27Z")
			h.handle("response", func(b *jsonx.Object) (any, error) {
				r := c.resp.Clone()
				r.Set("threadId", strings.TrimPrefix(toStr(b.Val("messageId")), "reply:"))
				return r, nil
			})
			h.due(job)
			h.complete(job)
			h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
			if len(h.opsOf("post")) != 0 || h.runError(job) != "[Delivery Skipped] Nothing to report" {
				t.Fatalf("posts %d, error %v", len(h.opsOf("post")), h.runError(job))
			}
		})
	}
}

// A run that drew a card posts it into its conversation, with the text or,
// when the run had nothing to say, alone (Discord: ogremagi).
func TestRoutinePostsTheCardsItDrew(t *testing.T) {
	card := mkObj("type", "tool-widgetRenderer", "toolCallId", "call-1", "state", "output-available",
		"input", mkObj("title", "test", "html", "<div>hello</div>"), "output", mkObj("rendered", true))
	for _, c := range []struct {
		name, text, body string
		quiet            bool
		parts            float64
	}{
		{"with its text", "done", "done", false, 2},
		{"silent final answer", "(no output)", "", true, 2},
		{"card only", "", "", false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			job := h.reminder("main", "2026-09-12T16:07:27Z")
			h.handle("response", func(b *jsonx.Object) (any, error) {
				return mkObj("found", true, "threadId", strings.TrimPrefix(toStr(b.Val("messageId")), "reply:"), "role", "assistant",
					"responseText", c.text, "finalText", c.text, "partCount", c.parts, "cards", []any{card},
					"quiet", c.quiet, "quietFinal", c.quiet), nil
			})
			h.due(job)
			h.complete(job)
			h.eventually("the receipt", func() bool { return h.runs(job)[0]["completedAt"] != nil })
			p := h.opsOf("post")
			if len(p) != 1 || p[0].Val("text") != c.body || h.runError(job) != "[Delivery Success]" {
				t.Fatalf("posts %d, error %v", len(p), h.runError(job))
			}
			if got := jsonx.MarshalString(p[0].Val("cards")); got != jsonx.MarshalString([]any{card}) {
				t.Fatalf("cards %s", got)
			}
		})
	}
}

func TestWaitsForABusyConversationBeforePosting(t *testing.T) {
	h := newHarness(t)
	var busy atomic.Bool
	busy.Store(true)
	h.handle("post", func(*jsonx.Object) (any, error) {
		if busy.Load() {
			return mkObj("id", nil), nil
		}
		return mkObj("id", "posted-1"), nil
	})
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	h.complete(job)
	h.eventually("the first post attempt", func() bool { return len(h.opsOf("post")) == 1 })
	if h.runs(job)[0]["completedAt"] != nil {
		t.Fatalf("closed while the conversation was busy")
	}
	busy.Store(false)
	h.eventually("the retried post", func() bool { return h.runs(job)[0]["completedAt"] != nil })
	if len(h.opsOf("post")) != 2 || h.runError(job) != "[Delivery Success]" {
		t.Fatalf("posts %d, error %v", len(h.opsOf("post")), h.runError(job))
	}
}

func TestSimultaneousRoutinesRunSideBySide(t *testing.T) {
	h := newHarness(t)
	first := h.reminder("main", "2026-09-12T16:07:27Z")
	second := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(first)
	h.due(second)
	if len(h.sent()) != 2 {
		t.Fatalf("sent %v", h.sentTypes())
	}
	h.complete(first)
	h.complete(second)
	h.eventually("both receipts", func() bool {
		return h.runs(first)[0]["error"] == "[Delivery Success]" && h.runs(second)[0]["error"] == "[Delivery Success]"
	})
}

func TestDeletingARunningReminderStopsOnlyItsOwnGeneration(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	h.due(job)
	info := h.active(job)
	h.do(func(t *task) { _, _ = h.s.removeJob(t, job.Val("id")) })
	sent := h.sent()
	if len(sent) != 2 || sent[1].Val("type") != "stop_generation" {
		t.Fatalf("sent %v", h.sentTypes())
	}
	want := `{"threadId":"` + info.threadID + `","expectedCronGeneration":{"cronRunId":"` + info.runID + `","cronAttemptId":"` + info.attemptID + `"}}`
	if got := jsonx.MarshalString(sent[1].Val("data")); got != want {
		t.Fatalf("stop_generation %s", got)
	}
	if r := h.runs(job); len(r) != 1 || r[0]["error"] != "Job removed while running" {
		t.Fatalf("runs %v", r)
	}
}

// ── run time limit and failure notices ──

func (h *harness) longResearch(payload string) *jsonx.Object {
	p := `"agentTurn":"Research","deliverTo":"42","deliveryPlatform":"discord"`
	if payload != "" {
		p += "," + payload
	}
	return h.mustAdd(`{"name":"long research","scheduleType":"cron","schedule":"0 3 * * *","executionMode":"isolated","payload":{` + p + `}}`)
}

func (h *harness) at(ms int64) { h.clock.Store(t0 + ms); h.cleanup() }

func TestTimeLimitStopsRunAndSendsNotice(t *testing.T) {
	h := newHarness(t)
	job := h.longResearch("")
	h.runNow(job)
	info := h.active(job)
	h.at(599_000)
	if h.active(job) == nil || len(h.opsOf("deliver")) != 0 {
		t.Fatalf("ended before its limit")
	}
	h.at(600_000)
	if h.active(job) != nil {
		t.Fatalf("still running at its limit")
	}
	sent := h.sent()
	if !eqStrings(h.sentTypes(), []string{"generate_response", "stop_generation"}) {
		t.Fatalf("sent %v", h.sentTypes())
	}
	want := `{"threadId":"` + info.threadID + `","expectedCronGeneration":{"cronRunId":"` + info.runID + `","cronAttemptId":"` + info.attemptID + `"}}`
	if got := jsonx.MarshalString(sent[1].Val("data")); got != want {
		t.Fatalf("stop_generation %s", got)
	}
	h.eventually("the failure notice", func() bool { return strings.HasSuffix(toStr(h.runError(job)), "[Failure Notice Sent]") })
	d := h.opsOf("deliver")
	if len(d) != 1 || d[0].Val("platform") != "discord" || d[0].Val("target") != "42" {
		t.Fatalf("deliveries %d", len(d))
	}
	text := toStr(d[0].Val("text"))
	if !strings.Contains(text, `Scheduled task "long research" failed: Timed out after 10m`) ||
		!strings.Contains(text, "alma cron update "+toStr(job.Val("id"))[:8]+" --timeout") {
		t.Fatalf("notice %q", text)
	}
	r := h.runs(job)[0]
	if r["id"] != info.runID || r["completedAt"] == nil || r["result"] != nil ||
		!regexp.MustCompile(`^Timed out after 10m \(time limit 10m;.*generation stopped \[Failure Notice Sent\]$`).MatchString(toStr(r["error"])) {
		t.Fatalf("run %v", r)
	}
	if h.job(job).Val("lastRunResult") != r["error"] {
		t.Fatalf("lastRunResult %v", h.job(job).Val("lastRunResult"))
	}
}

func TestPerJobLimitOverGlobalOverDefault(t *testing.T) {
	h := newHarness(t)
	h.setSettings(`{"chat":{"defaultModel":"test:model"},"cron":{"defaultTimeoutSeconds":1200}}`)
	own := h.longResearch(`"timeoutSeconds":1800`)
	global := h.longResearch("")
	h.runNow(own)
	h.runNow(global)
	h.at(1_199_000)
	if h.active(own) == nil || h.active(global) == nil {
		t.Fatalf("ended early")
	}
	h.at(1_200_000)
	if h.active(global) != nil || !strings.Contains(toStr(h.runError(global)), "Timed out after 20m") {
		t.Fatalf("global limit: %v", h.runError(global))
	}
	h.at(1_799_000)
	if h.active(own) == nil {
		t.Fatalf("own limit ended early")
	}
	h.at(1_800_000)
	if !strings.Contains(toStr(h.runError(own)), "Timed out after 30m") {
		t.Fatalf("own limit: %v", h.runError(own))
	}
}

func TestRaisingTheLimitExtendsARunningRun(t *testing.T) {
	h := newHarness(t)
	job := h.longResearch("")
	h.runNow(job)
	h.at(300_000)
	if _, err := h.update(job.Val("id"), `{"payload":{"timeoutSeconds":0}}`); err != nil {
		t.Fatal(err)
	}
	h.at(300_000 + 5*3600_000)
	if h.active(job) == nil || len(h.opsOf("deliver")) != 0 {
		t.Fatalf("a run without a limit ended")
	}
	if _, err := h.update(job.Val("id"), `{"payload":{"timeoutSeconds":null}}`); err != nil {
		t.Fatal(err)
	}
	if h.job(job).Val("payload").(*jsonx.Object).Has("timeoutSeconds") {
		t.Fatalf("timeoutSeconds: null kept")
	}
	h.cleanup()
	if !strings.Contains(toStr(h.runError(job)), "Timed out after 10m") {
		t.Fatalf("run error %v", h.runError(job))
	}
}

func TestReleasesARunWhoseCompletionWasLost(t *testing.T) {
	h := newHarness(t)
	db, err := store.Open(filepath.Join(t.TempDir(), "threads.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER)`); err != nil {
		t.Fatal(err)
	}
	h.s.DB = func() *sql.DB { return db }
	job := h.longResearch(`"timeoutSeconds":0`)
	h.runNow(job)
	info := h.active(job)
	if _, err := db.Exec(`INSERT INTO chat_threads VALUES (?, 1)`, info.threadID); err != nil {
		t.Fatal(err)
	}
	h.at(4 * 60_000)
	h.wsEvent("message_delta", mkObj("threadId", info.threadID, "messageId", "m", "deltas", []any{}))
	// The backend stopped generating; the end event was lost.
	if _, err := db.Exec(`UPDATE chat_threads SET is_generating = 0 WHERE id = ?`, info.threadID); err != nil {
		t.Fatal(err)
	}
	h.at(8 * 60_000)
	if h.active(job) == nil {
		t.Fatalf("released inside the idle grace after stream activity")
	}
	h.at(9 * 60_000)
	if h.active(job) != nil {
		t.Fatalf("not released")
	}
	h.eventually("the notice", func() bool { return len(h.opsOf("deliver")) == 1 })
	if e := toStr(h.runError(job)); !regexp.MustCompile(`^Generation ended without a completion event .*`).MatchString(e) {
		t.Fatalf("run error %v", e)
	}
	if text := toStr(h.opsOf("deliver")[0].Val("text")); !strings.Contains(text, "failed: Its generation ended without producing a result.") {
		t.Fatalf("notice %q", text)
	}
	h.eventually("the annotated receipt", func() bool { return strings.HasSuffix(toStr(h.runError(job)), "[Failure Notice Sent]") })
}

func TestANewTickEndsAnOverLimitRun(t *testing.T) {
	h := newHarness(t)
	job := h.longResearch("")
	h.runNow(job)
	h.clock.Store(t0 + 300_000)
	h.runNow(job)
	if !eqStrings(h.sentTypes(), []string{"generate_response"}) {
		t.Fatalf("a running job restarted: %v", h.sentTypes())
	}
	h.clock.Store(t0 + 600_000)
	h.runNow(job)
	if !eqStrings(h.sentTypes(), []string{"generate_response", "stop_generation", "generate_response"}) {
		t.Fatalf("sent %v", h.sentTypes())
	}
	runs := h.runs(job)
	if len(runs) != 2 {
		t.Fatalf("runs %v", runs)
	}
	var done, open int
	for _, r := range runs {
		if r["completedAt"] != nil && strings.Contains(toStr(r["error"]), "Timed out after 10m") {
			done++
		} else if r["completedAt"] == nil {
			open++
		}
	}
	if done != 1 || open != 1 {
		t.Fatalf("runs %v", runs)
	}
}

func TestFailureAfterRetriesSendsNotice(t *testing.T) {
	h := newHarness(t)
	job := h.longResearch("")
	h.runNow(job)
	// The three 5/10/15 s retries are TestRetriesInTheSameModeAndRun's;
	// here the run is on its last attempt.
	h.do(func(*task) { h.s.active[mapKey(job.Val("id"))].retryCount = 3 })
	h.fail(h.active(job), "rate limited")
	h.eventually("the notice", func() bool { return strings.HasSuffix(toStr(h.runError(job)), "[Failure Notice Sent]") })
	d := h.opsOf("deliver")
	if len(d) != 1 || d[0].Val("text") != `⚠️ Scheduled task "long research" failed: [Failed after 3 retries] rate limited` {
		t.Fatalf("deliveries %d", len(d))
	}
	if e := h.runError(job); e != "[Failed after 3 retries] rate limited [Failure Notice Sent]" {
		t.Fatalf("run error %v", e)
	}
}

func TestARunThatCannotStartSendsANotice(t *testing.T) {
	h := newHarness(t)
	h.setSettings(`{}`)
	h.handle("deliver", func(*jsonx.Object) (any, error) {
		return nil, errors.New("Telegram bot token not configured (Settings → Telegram)")
	})
	job := h.mustAdd(`{"name":"long research","scheduleType":"cron","schedule":"0 3 * * *","executionMode":"isolated","payload":{"agentTurn":"Research","deliverTo":"42","deliveryPlatform":"telegram"}}`)
	h.runNow(job)
	h.eventually("the notice outcome", func() bool { return strings.Contains(toStr(h.runError(job)), "[Failure Notice") })
	if e := h.runError(job); e != "No model configured [Failure Notice Failed] Telegram bot token not configured (Settings → Telegram)" {
		t.Fatalf("run error %v", e)
	}
	if d := h.opsOf("deliver"); len(d) != 1 || d[0].Val("platform") != "telegram" {
		t.Fatalf("deliveries %d", len(d))
	}
}

func TestAJobWithoutTargetOnlyRecordsTheFailure(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"long research","scheduleType":"cron","schedule":"0 3 * * *","executionMode":"isolated","payload":{"agentTurn":"Research"}}`)
	h.runNow(job)
	h.at(600_000)
	time.Sleep(100 * time.Millisecond)
	if len(h.opsOf("deliver")) != 0 {
		t.Fatalf("delivered a notice without a target")
	}
	if e := toStr(h.runError(job)); !regexp.MustCompile(`^Timed out after 10m .*generation stopped$`).MatchString(e) {
		t.Fatalf("run error %v", e)
	}
}

func TestSkippedByTheRunObserver(t *testing.T) {
	h := newHarness(t)
	h.handle("observe", func(b *jsonx.Object) (any, error) {
		if b.Val("hook") == "before" {
			return mkObj("skip", "quiet hours"), nil
		}
		return jsonx.NewObject(), nil
	})
	job := h.longResearch("")
	h.runNow(job)
	if len(h.sent()) != 0 || h.runError(job) != "[Skipped] quiet hours" {
		t.Fatalf("sent %v, error %v", h.sentTypes(), h.runError(job))
	}
	end := h.opsOf("observe")
	if last := end[len(end)-1]; last.Val("hook") != "end" || last.Val("error") != "[Skipped] quiet hours" {
		t.Fatalf("observer end: %s", jsonx.MarshalString(last))
	}
}

// A main job with no delivery target says it failed in its conversation,
// as a routine card; it used to fail silently (alma-releases#789).
func TestMainFailureNoticeGoesToItsConversation(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"monthly report","scheduleType":"cron","schedule":"0 3 1 * *","executionMode":"main","payload":{"systemEvent":"Report","threadId":"current-thread"}}`)
	h.runNow(job)
	h.do(func(*task) { h.s.active[mapKey(job.Val("id"))].retryCount = 3 })
	h.fail(h.active(job), "rate limited")
	h.eventually("the notice", func() bool { return strings.HasSuffix(toStr(h.runError(job)), "[Failure Notice Sent]") })
	var notice *jsonx.Object
	for _, p := range h.opsOf("post") {
		if strings.HasPrefix(toStr(p.Val("text")), "⚠️") {
			notice = p
		}
	}
	if notice == nil || notice.Val("threadId") != "current-thread" ||
		notice.Val("text") != `⚠️ Scheduled task "monthly report" failed: [Failed after 3 retries] rate limited` ||
		get(notice.Val("meta"), "type") != "routine" || get(notice.Val("meta"), "jobId") != job.Val("id") {
		t.Fatalf("notice %v", notice)
	}
	if d := h.opsOf("deliver"); len(d) != 0 {
		t.Fatalf("deliveries %d", len(d))
	}
}

// Check in is an internal silent proactive routine: its failures stay in
// cron_runs and must not spam error cards into Alma's personal chat.
func TestPersonalCheckInFailureStaysSilentInChat(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"Check in","scheduleType":"cron","schedule":"30 9,13,17,21 * * *","executionMode":"main","payload":{"systemEvent":"Check in","threadId":"personal-main","personalCheckIn":true}}`)
	h.runNow(job)
	h.do(func(*task) { h.s.active[mapKey(job.Val("id"))].retryCount = 3 })
	h.fail(h.active(job), "dial tcp: lookup zeusnorun.com: no such host")
	h.eventually("the failed run", func() bool { return strings.Contains(toStr(h.runError(job)), "no such host") })
	time.Sleep(50 * time.Millisecond)
	if posts := h.opsOf("post"); len(posts) != 0 {
		t.Fatalf("Check in failure posted to chat: %v", posts)
	}
	if strings.Contains(toStr(h.runError(job)), "[Failure Notice Sent]") {
		t.Fatalf("unexpected failure notice annotation: %v", h.runError(job))
	}
}

// A main-session job with no chat of its own posts in the personal agent's
// main chat, and a move to the main chat (threadId null) clears its chat
// so it follows whichever chat is main (Discord: humorce).
func TestMainJobWithoutChatFollowsMainChat(t *testing.T) {
	h := newHarness(t)
	h.s.MainThread = func(context.Context) string { return "main-chat" }
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	got, err := h.update(job.Val("id"), `{"payload":{"threadId":null}}`)
	if err != nil {
		t.Fatal(err)
	}
	if get(got, "payload").(*jsonx.Object).Has("threadId") {
		t.Fatalf("threadId kept: %s", jsonx.MarshalString(got))
	}
	h.due(job)
	h.eventually("the prepare", func() bool { return len(h.opsOf("main-prepare")) == 1 })
	if tid := h.opsOf("main-prepare")[0].Val("threadId"); tid != "main-chat" {
		t.Fatalf("ran in %v, want main-chat", tid)
	}
}

// TestDeliverTargetViaAgent: a job run via the personal agent is never
// pushed to its external target; the agent tells the user (Discord: Aice).
func TestDeliverTargetViaAgent(t *testing.T) {
	for raw, want := range map[string]any{
		`{"deliverTo":"123"}`:                 "123",
		`{"deliverTo":"123","viaAgent":true}`: nil,
		`{"viaAgent":true}`:                   nil,
		`{}`:                                  nil,
	} {
		p, err := jsonx.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got := deliverTarget(p); got != want && !(want == nil && !truthy(got)) {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

func TestReasoningEffortValidationAndExecution(t *testing.T) {
	// Validation accepts canonical levels (case/whitespace normalized) and empty/null clears.
	for in, want := range map[any]string{
		nil:            "",
		undefined:      "",
		"":             "",
		"   ":          "",
		"off":          "off",
		"low":          "low",
		"medium":       "medium",
		"high":         "high",
		"xhigh":        "xhigh",
		"max":          "max",
		"ultra":        "ultra",
		"persistent":   "persistent",
		"  HIGH \t":    "high",
		"XHigh":        "xhigh",
	} {
		got, err := validateReasoningEffort(in)
		if err != nil || got != want {
			t.Errorf("validateReasoningEffort(%#v) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	for _, bad := range []any{"bogus", "minimal", "auto", 123.0, true, []any{"high"}} {
		if _, err := validateReasoningEffort(bad); err == nil || !strings.Contains(err.Error(), "reasoningEffort") {
			t.Errorf("validateReasoningEffort(%#v) = %v, want reasoningEffort error", bad, err)
		}
	}

	h := newHarness(t)
	// Rejects invalid effort before persisting.
	if _, err := h.add(`{"name":"bad","scheduleType":"every","schedule":"5m","payload":{"agentTurn":"hi","reasoningEffort":"extreme"}}`); err == nil ||
		!strings.Contains(err.Error(), "reasoningEffort") {
		t.Fatalf("invalid add error = %v", err)
	}
	// Create with empty effort omits key; create with uppercase effort normalizes it.
	autoJob := h.mustAdd(`{"name":"auto","scheduleType":"every","schedule":"5m","payload":{"agentTurn":"hi","reasoningEffort":""}}`)
	if get(autoJob, "payload").(*jsonx.Object).Has("reasoningEffort") {
		t.Fatalf("empty reasoningEffort persisted: %s", jsonx.MarshalString(autoJob))
	}
	job := h.mustAdd(`{"name":"deep","scheduleType":"every","schedule":"5m","payload":{"agentTurn":"analyze","reasoningEffort":" HIGH "}}`)
	if got := get(get(job, "payload"), "reasoningEffort"); got != "high" {
		t.Fatalf("persisted effort = %v, want high", got)
	}
	// Invalid update leaves job unchanged.
	if _, err := h.update(job.Val("id"), `{"name":"mutated","payload":{"reasoningEffort":"invalid"}}`); err == nil {
		t.Fatal("invalid update accepted")
	}
	if h.job(job).Val("name") != "deep" || get(h.job(job).Val("payload"), "reasoningEffort") != "high" {
		t.Fatalf("job mutated on invalid update: %s", jsonx.MarshalString(h.job(job)))
	}

	// Isolated execution forwards reasoningEffort to both thread creation and generate_response.
	h.runNow(job)
	h.eventually("isolated thread + generate", func() bool { return len(h.opsOf("thread")) == 1 && len(h.sent()) == 1 })
	if got := h.opsOf("thread")[0].Val("reasoningEffort"); got != "high" {
		t.Fatalf("isolated thread op reasoningEffort = %v, want high", got)
	}
	if got := get(h.sent()[0].Val("data"), "reasoningEffort"); got != "high" {
		t.Fatalf("isolated generate_response reasoningEffort = %v, want high", got)
	}
	h.complete(job)
	h.eventually("isolated complete", func() bool { return len(h.runs(job)) == 1 && h.runs(job)[0]["completedAt"] != nil })

	// Update to xhigh, then clear with "" and null.
	upd, err := h.update(job.Val("id"), `{"payload":{"reasoningEffort":"XHigh"}}`)
	if err != nil || get(upd.Val("payload"), "reasoningEffort") != "xhigh" {
		t.Fatalf("update to xhigh: %v, %s", err, jsonx.MarshalString(upd))
	}
	upd, err = h.update(job.Val("id"), `{"payload":{"reasoningEffort":""}}`)
	if err != nil || upd.Val("payload").(*jsonx.Object).Has("reasoningEffort") {
		t.Fatalf("clear with empty string: %v, %s", err, jsonx.MarshalString(upd))
	}
	if _, err := h.update(job.Val("id"), `{"payload":{"reasoningEffort":"max"}}`); err != nil {
		t.Fatal(err)
	}
	upd, err = h.update(job.Val("id"), `{"payload":{"reasoningEffort":null}}`)
	if err != nil || upd.Val("payload").(*jsonx.Object).Has("reasoningEffort") {
		t.Fatalf("clear with null: %v, %s", err, jsonx.MarshalString(upd))
	}

	// Automatic isolated job omits reasoningEffort on thread creation and generate_response.
	h.runNow(autoJob)
	h.eventually("auto isolated", func() bool { return len(h.opsOf("thread")) == 2 && len(h.sent()) == 2 })
	if h.opsOf("thread")[1].Has("reasoningEffort") {
		t.Fatalf("auto isolated thread op carried reasoningEffort: %s", jsonx.MarshalString(h.opsOf("thread")[1]))
	}
	if h.sent()[1].Val("data").(*jsonx.Object).Has("reasoningEffort") {
		t.Fatalf("auto isolated generate_response carried reasoningEffort: %s", jsonx.MarshalString(h.sent()[1]))
	}

	// Main mode propagates reasoningEffort returned by main-prepare (inherited or explicit).
	h.on["main-prepare"] = func(b *jsonx.Object) (any, error) {
		return mkObj("found", true, "messageText", "run main", "model", "test:model", "workspaceId", "workspace", "reasoningEffort", "ultra"), nil
	}
	mainJob := h.mustAdd(`{"name":"main-auto","scheduleType":"at","schedule":"2026-09-12T16:07:27Z","executionMode":"main","payload":{"threadId":"current-thread","systemEvent":"ping"}}`)
	h.runNow(mainJob)
	h.eventually("main thread + generate", func() bool { return len(h.opsOf("thread")) == 3 && len(h.sent()) == 3 })
	if got := h.opsOf("thread")[2].Val("reasoningEffort"); got != "ultra" {
		t.Fatalf("main thread op reasoningEffort = %v, want ultra", got)
	}
	if got := get(h.sent()[2].Val("data"), "reasoningEffort"); got != "ultra" {
		t.Fatalf("main generate_response reasoningEffort = %v, want ultra", got)
	}
}

// A job's MCP servers ride its runs' generate_response as
// enabledMCPServerIds; a job with none sends no such key (Discord: dcca233).
func TestCronMCPServersReachTheRun(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"mail","scheduleType":"every","schedule":"5m","payload":{"agentTurn":"check mail","mcpServerIds":["magpie","",7,"computer-use"]}}`)
	h.runNow(job)
	h.eventually("isolated generate", func() bool { return len(h.sent()) == 1 })
	got := get(h.sent()[0].Val("data"), "enabledMCPServerIds")
	if jsonx.MarshalString(got) != `["magpie","computer-use"]` {
		t.Fatalf("enabledMCPServerIds = %s", jsonx.MarshalString(got))
	}
	h.complete(job)
	h.eventually("complete", func() bool { return len(h.runs(job)) == 1 && h.runs(job)[0]["completedAt"] != nil })

	plain := h.mustAdd(`{"name":"plain","scheduleType":"every","schedule":"5m","payload":{"agentTurn":"hi"}}`)
	h.runNow(plain)
	h.eventually("plain generate", func() bool { return len(h.sent()) == 2 })
	if h.sent()[1].Val("data").(*jsonx.Object).Has("enabledMCPServerIds") {
		t.Fatalf("a job without MCP servers sent some: %s", jsonx.MarshalString(h.sent()[1]))
	}
}
