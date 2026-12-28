package herdr

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestSleepCallGolden: HerdrService's call path with sleeping chats
// (index.ts call, wakePane, callAwake, pruneSleep; restart.ts startSession)
// and its Go port make the same calls, waits and kicks, and keep the same
// sleeping chats, for every case in testdata/sleepcall-cases.json
// (sleepcall.golden.test.ts writes the golden).
func TestSleepCallGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	raw, err := os.ReadFile("testdata/sleepcall-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := asList(ccGet(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/sleepcall-golden.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden := strings.Split(strings.TrimSuffix(string(goldenRaw), "\n"), "\n")
	if len(golden) != len(cases) {
		t.Fatalf("golden has %d lines, cases %d", len(golden), len(cases))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, cv := range cases {
		c := objOf(cv)
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := obj("name", c.Val("name"), "out", runSleepCallCase(t, c, dir))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d %v:\n go: %s\n ts: %s", i, c.Val("name"), got, golden[i])
		}
	}
}

func runSleepCallCase(t *testing.T, c *jsonx.Object, dir string) any {
	home := filepath.Join(dir, "home")
	t.Setenv("HOME", home)
	t.Setenv("ALMA_WORKTREES_DIR", filepath.Join(dir, "worktrees"))
	shared := filepath.Join(dir, "shared")
	dataDir := filepath.Join(dir, "data")
	for _, d := range []string{home, shared, dataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if s, ok := c.Val("sleeping").(string); ok {
		if err := os.WriteFile(filepath.Join(shared, "sleeping.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if s, ok := c.Val("legacy").(string); ok {
		if err := os.WriteFile(filepath.Join(dataDir, "sleeping.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clock := 1_000_000_000_000.0
	now := func() float64 { return clock }
	logs := []any{}
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	asleep := NewHerdrSleep(filepath.Join(shared, "sleeping.json"), []string{filepath.Join(dataDir, "sleeping.json")})
	asleep.Now = now

	calls, sleeps := []any{}, []any{}
	old := crAnswerer(c.Val("old"))
	snaps := asList(c.Val("snaps"))
	if len(snaps) == 0 {
		snaps = []any{obj("workspaces", []any{}, "panes", []any{})}
	}
	at, kicks := 0, 0
	r := NewCallRouter(dataDir,
		func(method string, params any, timeout time.Duration) (any, error) {
			calls = append(calls, []any{"old", method, params, float64(timeout.Milliseconds())})
			return old(method)
		},
		nil,
		func() (bool, bool) { return true, false },
		func() *jsonx.Object { return objOf(snaps[at]) },
		func() {},
	)
	r.Logf = logf
	lastUsed := jsonx.NewObject()
	s := &SleepCalls{
		Router: r,
		Asleep: asleep,
		Kick: func() {
			kicks++
			at = min(at+1, len(snaps)-1)
		},
		LastUsed: func(id string, when float64) { lastUsed.Set(id, when) },
		Now:      now,
		RandHex:  func() string { return "8" },
		Pause:    func(ms int) { sleeps = append(sleeps, float64(ms)) },
		Logf:     logf,
	}

	steps := []any{}
	for _, st := range asList(c.Val("steps")) {
		if n, ok := ccGet(st, "now").(float64); ok {
			clock = n
			continue
		}
		calls, sleeps = []any{}, []any{}
		step := jsonx.NewObject()
		var err error
		switch {
		case asList(ccGet(st, "call")) != nil:
			call := asList(ccGet(st, "call"))
			timeout := 10 * time.Second
			if len(call) > 2 {
				timeout = time.Duration(call[2].(float64)) * time.Millisecond
			}
			var res any
			if res, err = s.Call(ccStr(call[0]), call[1], timeout); err == nil {
				step.Set("r", res)
			}
		case ccGet(st, "wake") != nil:
			if err = s.WakePane(ccStr(ccGet(st, "wake"))); err == nil {
				step.Set("woke", ccGet(st, "wake"))
			}
		case ccGet(st, "prune") != nil:
			ids := map[string]bool{}
			for _, id := range asList(ccGet(st, "prune")) {
				ids[ccStr(id)] = true
			}
			s.PruneSleep(ids)
			step.Set("pruned", ccGet(st, "prune"))
		case jsonx.Truthy(ccGet(st, "list")):
		default:
			t.Fatalf("unknown step %s", jsonx.MarshalString(st))
		}
		if err != nil {
			step = crFailure(err)
		}
		step.Set("calls", calls)
		step.Set("sleeps", sleeps)
		step.Set("kicks", float64(kicks))
		step.Set("lastUsed", lastUsed)
		list := []any{}
		for _, e := range asleep.List() {
			list = append(list, e)
		}
		step.Set("sleeping", list)
		// as it was at this step, not as later steps change it
		frozen, perr := jsonx.Parse([]byte(jsonx.MarshalString(step)))
		if perr != nil {
			t.Fatal(perr)
		}
		steps = append(steps, frozen)
	}
	return obj("steps", steps, "logs", logs, "shared", slFilesOf(t, shared))
}

// TestSleepCallWakeOnce: callers typing into one sleeping chat at once
// share one wake, and a wake waits for the pane's sleep under way.
func TestSleepCallWakeOnce(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sleeping.json")
	entry := `{"panes":[{"pane_id":"p1","agent":"claude","agent_session":{"value":"s1"},"cwd":null,"asleep":true}]}`
	if err := os.WriteFile(file, []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	starts := 0
	ready := obj("workspaces", []any{}, "panes", []any{obj("pane_id", "p1", "agent", "claude", "agent_status", "idle")})
	r := NewCallRouter(dir, func(method string, _ any, _ time.Duration) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.start":
			starts++
		case "pane.get":
			return obj("pane", obj("pane_id", "p1", "agent", nil)), nil
		}
		return obj("ok", true), nil
	}, nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return ready }, func() {})
	gate := make(chan struct{})
	c := &SleepCalls{Router: r, Asleep: NewHerdrSleep(file, nil), Pause: func(int) { <-gate }, Logf: func(string, ...any) {}}

	end := c.BeginSleepOp("p1")
	errs := make(chan error, 2)
	go func() { errs <- c.WakePane("p1") }()
	for !c.Waking("p1") {
		time.Sleep(time.Millisecond)
	}
	go func() { errs <- c.WakePane("p1") }()
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if starts != 0 {
		t.Fatalf("woke during the sleep under way: %d starts", starts)
	}
	mu.Unlock()
	end(nil)
	close(gate)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if starts != 1 {
		t.Fatalf("starts = %d, want 1", starts)
	}
	if c.Asleep.Has("p1") || c.Waking("p1") || c.SleepOp("p1") {
		t.Fatal("p1 still asleep or waking")
	}
}

// TestSleepCallWakePreservesAccount: waking a sleeping chat forwards the
// pane's account id to agent.start when its agent matches, and omits it when
// it does not.
func TestSleepCallWakePreservesAccount(t *testing.T) {
	cases := []struct {
		name    string
		account AgentAccount
		want    string
	}{
		{name: "matching agent", account: AgentAccount{ID: "acct-a", Agent: "claude"}, want: "acct-a"},
		{name: "different agent", account: AgentAccount{ID: "acct-codex", Agent: "codex"}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "sleeping.json")
			entry := `{"panes":[{"pane_id":"hc:p1","agent":"claude","agent_session":{"value":"s1"},"cwd":null,"asleep":true}]}`
			if err := os.WriteFile(file, []byte(entry), 0o644); err != nil {
				t.Fatal(err)
			}
			var gotAccount any
			var hasAccount bool
			ready := obj("workspaces", []any{}, "panes", []any{obj("pane_id", "hc:p1", "agent", "claude", "agent_status", "idle")})
			r := NewCallRouter(dir, func(method string, params any, _ time.Duration) (any, error) {
				switch method {
				case "agent.start":
					if p := objOf(params); p != nil {
						gotAccount, hasAccount = p.Get("account")
					}
				case "pane.get":
					return obj("pane", obj("pane_id", "hc:p1", "agent", nil)), nil
				}
				return obj("ok", true), nil
			}, nil, func() (bool, bool) { return true, false }, func() *jsonx.Object { return ready }, func() {})
			c := &SleepCalls{
				Router:      r,
				Asleep:      NewHerdrSleep(file, nil),
				PaneAccount: func(string) AgentAccount { return tc.account },
				Pause:       func(int) {},
				Logf:        func(string, ...any) {},
			}
			if err := c.WakePane("hc:p1"); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if hasAccount {
					t.Fatalf("unexpected account %v passed to agent.start", gotAccount)
				}
				return
			}
			if !hasAccount || gotAccount != tc.want {
				t.Fatalf("agent.start account = %v (present=%v), want %q", gotAccount, hasAccount, tc.want)
			}
		})
	}
}

// TestSleepCallMirrorsNode: the lines of index.ts and restart.ts this port
// follows are still there (a change to them is a change to port).
func TestSleepCallMirrorsNode(t *testing.T) {
	for name, wants := range map[string][]string{
		"index.ts": {
			"if (target && this.sleep.has(target)) return this.wakePane(target).then(() => this.callAwake(method, params, timeoutMs));",
			"if (method === 'pane.get' && this.sleep.list().length) {",
			"const zz = pane?.pane_id ? this.sleep.overlay(pane.pane_id, pane) : null;",
			"return zz?.overlay ? { ...(r as object), pane: { ...pane, ...zz.overlay } } : r;",
			"await this.sleepOps.get(paneId)?.catch(() => {});",
			"if (!e?.asleep || !e.agent_session.value) return;",
			"const now = ((await this.callDirect('pane.get', { pane_id: paneId })) as { pane?: { agent?: string | null } })?.pane;",
			"await startSession(deps, paneId, {",
			"    ...(e.permission_mode ? { permissionMode: e.permission_mode } : {}),",
			"for (let waited = 0; waited < 15_000; waited += 500) {",
			"if (p?.agent && !p.sleeping && (p.agent_status === 'idle' || p.agent_status === 'done')) break;",
			"this.lastUsed.set(paneId, Date.now());",
			"if (!(err instanceof HerdrRpcError && err.code === 'agent_not_ready') || waited >= 30_000) throw err;",
			"else if (now - since > 5 * 60_000) {",
		},
		"restart.ts": {
			"if (!now?.agent || waited >= SETTLE_MS) break;",
			"if (cwd && now?.foreground_cwd && now.foreground_cwd !== cwd) {",
			"name: `${launch.agent}-${Math.random().toString(16).slice(2, 10)}`,",
			"await deps.call('agent.start', start, START_TIMEOUT_MS + 10_000);",
			"if (attempt < 4 && /not an available shell/.test(message)) {",
			"throw new HerdrRpcError('start_failed', message);",
		},
	} {
		src := readNodeSource(t, name)
		for _, want := range wants {
			if !strings.Contains(src, want) {
				t.Errorf("%s no longer has %q", name, want)
			}
		}
	}
}
