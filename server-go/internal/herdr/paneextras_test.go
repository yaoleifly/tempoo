package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestPaneExtrasGolden: the snapshot's pane extras (index.ts
// setPaneExtras, core-ids.ts HerdrCoreIds) and their Go port read the same
// hooks in the same order and add the same fields, for every case in
// testdata/paneextras-cases.json (paneextras.golden.test.ts writes the
// golden).
func TestPaneExtrasGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	raw, err := os.ReadFile("testdata/paneextras-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := asList(ccGet(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/paneextras-golden.jsonl")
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
		line := obj("name", c.Val("name"), "out", runPaneExtrasCase(t, c, dir))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d %v:\n go: %s\n ts: %s", i, c.Val("name"), got, golden[i])
		}
	}
}

func runPaneExtrasCase(t *testing.T, c *jsonx.Object, dir string) any {
	shared := filepath.Join(dir, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if s, ok := c.Val("sleeping").(string); ok {
		if err := os.WriteFile(filepath.Join(shared, "sleeping.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clock := 1_000_000_000_000.0
	now := func() float64 { return clock }
	asleep := NewHerdrSleep(filepath.Join(shared, "sleeping.json"), nil)
	asleep.Now = now

	calls, core := []any{}, []any{}
	redecorates := 0
	env := jsonx.NewObject()
	if e := objOf(c.Val("env")); e != nil {
		env = e.Clone()
	}
	rec := func(r ...any) { calls = append(calls, r) }
	has := func(k, id string) bool { return swIn(env.Val(k), id) }
	at := func(k, id string) any { return routeField(env, k, id) }
	x := &PaneExtras{
		Asleep: asleep,
		HeldPi: func(id string) (string, bool) {
			s, ok := at("held", id).(string)
			return s, ok
		},
		AsksPerson: func(p *jsonx.Object) bool {
			rec("asksPerson", p)
			return has("asks", jsonx.ToString(p.Val("pane_id")))
		},
		PiAsksOnScreen: func(id string, _ *jsonx.Object) bool {
			rec("piAsks", id)
			return has("piAsks", id)
		},
		Agy: func(id string) (string, bool, bool) {
			rec("agy", id)
			f := objOf(at("agy", id))
			if f == nil {
				return "", false, false
			}
			s, _ := f.Val("id").(string)
			return s, jsonx.Truthy(f.Val("sure")), true
		},
		OpencodeSince: func(id string, agent any) float64 {
			rec("ocSince", id, agent)
			n, _ := at("ocSince", id).(float64)
			return n
		},
		OpencodeSession: func(cwd string, since float64) string {
			rec("ocSession", cwd, since)
			s, _ := at("oc", cwd).(string)
			return s
		},
		GrokSince: func(id string, agent any) float64 {
			rec("grokSince", id, agent)
			n, _ := at("grokSince", id).(float64)
			return n
		},
		GrokSession: func(cwd string, since float64) string {
			rec("grokSession", cwd, since)
			s, _ := at("grok", cwd).(string)
			return s
		},
		RemoteAddress: func(id string) string {
			rec("remote", id)
			if has("remote", id) {
				return fromCoreID(id)
			}
			return ""
		},
		AgyTurnOf: func(id string, _ *jsonx.Object, session any) AgyTurnState {
			rec("agyTurn", id, session)
			a := objOf(at("agyTurn", id))
			if a == nil {
				return AgyTurnState{}
			}
			return AgyTurnState{Asks: jsonx.Truthy(a.Val("asks")), Busy: jsonx.Truthy(a.Val("busy")), Pending: jsonx.Truthy(a.Val("pending"))}
		},
		AgyBoxOnScreen: func(id string, _ *jsonx.Object) bool {
			rec("agyBox", id)
			return has("agyBox", id)
		},
		PiRunsByTranscript: func(id string, _ *jsonx.Object) bool {
			rec("piRuns", id)
			return has("piRuns", id)
		},
		PiGoalGoesOn: func(id string, _ *jsonx.Object) bool { return has("piGoal", id) },
		PermissionMode: func(id string, _ *jsonx.Object) string {
			s, _ := at("perm", id).(string)
			return s
		},
		TurnTitle: func(id string, session any) string {
			rec("turn", id, session)
			tt := objOf(at("turns", id))
			if tt == nil || !jsonx.Truthy(session) || !jsSame(tt.Val("session"), session) {
				return ""
			}
			s, _ := tt.Val("title").(string)
			return s
		},
		LastActive: func(id string) (float64, bool) {
			rec("active", id)
			n, ok := at("active", id).(float64)
			return n, ok
		},
	}
	if c.Has("core") {
		ask := crAnswerer(c.Val("core"))
		x.CoreIds = NewHerdrCoreIds(func(method string, params any, timeout time.Duration) (any, error) {
			core = append(core, []any{method, params, float64(timeout.Milliseconds())})
			r, err := ask(method)
			var re *RPCError
			if errors.As(err, &re) {
				return nil, errors.New(re.Message)
			}
			return r, err
		}, func() { redecorates++ })
		x.CoreIds.Now = now
		x.CoreIds.Spawn = func(f func()) { f() }
	}

	steps := []any{}
	for _, st := range asList(c.Val("steps")) {
		if n, ok := ccGet(st, "now").(float64); ok {
			clock = n
			continue
		}
		if set := objOf(ccGet(st, "set")); set != nil {
			for _, k := range set.Keys() {
				env.Set(k, set.Val(k))
			}
			continue
		}
		calls, core = []any{}, []any{}
		step := jsonx.NewObject()
		switch {
		case objOf(ccGet(st, "pane")) != nil:
			p := objOf(ccGet(st, "pane"))
			var out any
			if more := x.Extras(jsonx.ToString(p.Val("pane_id")), p); more != nil {
				out = more
			}
			step.Set("out", out)
		case jsonx.Truthy(ccGet(st, "list")):
		default:
			t.Fatalf("unknown step %s", jsonx.MarshalString(st))
		}
		step.Set("calls", calls)
		step.Set("core", core)
		step.Set("redecorates", float64(redecorates))
		list := []any{}
		for _, e := range asleep.List() {
			list = append(list, e)
		}
		step.Set("sleeping", list)
		frozen, perr := jsonx.Parse([]byte(jsonx.MarshalString(step)))
		if perr != nil {
			t.Fatal(perr)
		}
		steps = append(steps, frozen)
	}
	return obj("steps", steps, "logs", []any{}, "shared", slFilesOf(t, shared))
}

// TestPaneExtrasMirrorsNode: the lines of index.ts and core-ids.ts this
// port follows are still there (a change to them is a change to port).
func TestPaneExtrasMirrorsNode(t *testing.T) {
	for name, wants := range map[string][]string{
		"index.ts": {
			"const zz = this.sleep.overlay(id, rawPane as { agent?: string | null });",
			"if (zz.woke) this.sleep.wake(id);",
			"const held = isPiAgent(pane.agent) ? this.heldPi.get(id) : undefined;",
			"const carried = this.sleep.carry(id, pane as Parameters<HerdrSleep['carry']>[1], !isPiAgent(pane.agent) || !!held);",
			"const agy = found && (found.sure || !(pane as unknown as PaneSession).agent_session?.value) ? found.id : undefined;",
			"const agyIdle = !agyAsking && !agyBusy && !agyNow.pending && this.agyBoxOnScreen(id, p);",
			"const asks = (claudeAsks || piAsks || agyAsking) && p.agent_status !== 'blocked';",
			"const mainRuns = !asks && (agyBusy || this.piRunsByTranscript(id, p) || this.piGoalGoesOn(id, p));",
			"const runs = mainRuns || subRuns;",
			"const machineId = isCoreId(id) ? (this.coreIds?.of(fromCoreId(id)) ?? null) : null;",
			"if (!title && !asks && !runs && !agyIdle && !staleBlocked && !heldSession && !kind && !agy && !omp && !oc && !grok && titleOverride === null && !zz.overlay && active === undefined && !machineId && !health.limit && !health.disc && !schedResume && !schedSend && !permMode)",
			"...(machineId ? { machine_id: machineId } : {}),",
			"...(grok ? { agent_session: { agent: 'grok', kind: 'id', value: grok } } : {}),",
		},
		"core-ids.ts": {
			"if (typeof m?.name === 'string' && m.name && typeof m.id === 'string' && m.id) machines.set(m.name, m.id);",
			"return name ? (ids.machines.get(name) ?? null) : ids.self;",
			"const KNOWN_MS = 60_000;",
			"const MISSING_MS = 10_000;",
			"if (!this.asking && this.now() - this.askedAt >= (id ? KNOWN_MS : MISSING_MS)) void this.refresh();",
			"const next: CoreIds = { self: read.self ?? this.ids.self, machines: listed ? read.machines : this.ids.machines };",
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
