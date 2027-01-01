package herdr

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func slObj(v any) *jsonx.Object { o, _ := v.(*jsonx.Object); return o }

func slList(v any) []any { a, _ := v.([]any); return a }

func slNum(v any) float64 { f, _ := v.(float64); return f }

func slStr(v any) string { s, _ := v.(string); return s }

func slHas(o *jsonx.Object, k string) bool { _, ok := o.Get(k); return ok }

// slIncludes is Array.prototype.includes on JSON values.
func slIncludes(list any, v any) bool {
	for _, x := range slList(list) {
		if jsSame(x, v) {
			return true
		}
	}
	return false
}

func slNull(o *jsonx.Object) any {
	if o == nil {
		return nil
	}
	return o
}

func slOne(k string, v any) *jsonx.Object { o := jsonx.NewObject(); o.Set(k, v); return o }

// slFilesOf is every file under dir by its path in it (a .tmp left shows).
func slFilesOf(t *testing.T, dir string) *jsonx.Object {
	out := jsonx.NewObject()
	var walk func(d string)
	walk = func(d string) {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		isDir := map[string]bool{}
		for _, e := range entries {
			names = append(names, e.Name())
			isDir[e.Name()] = e.IsDir()
		}
		sort.Strings(names)
		for _, n := range names {
			p := filepath.Join(d, n)
			if isDir[n] {
				walk(p)
				continue
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(dir, p)
			out.Set(filepath.ToSlash(rel), string(raw))
		}
	}
	walk(dir)
	return out
}

// slPut writes whole and renames, as another server would.
func slPut(t *testing.T, file, text string) {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".w", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".w", file); err != nil {
		t.Fatal(err)
	}
}

func slProcs(ps []SleepProc) []any {
	out := []any{}
	for _, p := range ps {
		o := jsonx.NewObject()
		o.Set("pid", p.Pid)
		o.Set("ppid", p.Ppid)
		o.Set("age", p.Age)
		o.Set("command", p.Command)
		out = append(out, o)
	}
	return out
}

func slFloatPtr(v any) *float64 {
	if f, ok := v.(float64); ok {
		return &f
	}
	return nil
}

func runSleepCase(t *testing.T, c *jsonx.Object, dir string) any {
	clock := 1_000_000_000_000.0
	at := func(rel string) string { return filepath.Join(dir, rel) }
	res := jsonx.NewObject()
	switch c.Val("op") {
	case "sleep":
		if fs := slObj(c.Val("files")); fs != nil {
			for _, n := range fs.Keys() {
				slPut(t, at(n), slStr(fs.Val(n)))
			}
		}
		inst := map[string]*HerdrSleep{}
		out := []any{}
		for _, sv := range slList(c.Val("steps")) {
			st := slObj(sv)
			if slHas(st, "now") {
				clock = slNum(st.Val("now"))
				continue
			}
			arg := func(k string) []any { return slList(st.Val(k)) }
			in := func(k string) *HerdrSleep { return inst[slStr(arg(k)[0])] }
			switch {
			case jsonx.Truthy(st.Val("new")):
				file := ""
				if f := slStr(st.Val("file")); f != "" {
					file = at(f)
				}
				var legacy []string
				for _, l := range slList(st.Val("legacy")) {
					legacy = append(legacy, at(slStr(l)))
				}
				s := NewHerdrSleep(file, legacy)
				s.Now = func() float64 { return clock }
				inst[slStr(st.Val("new"))] = s
				out = append(out, slOne("new", st.Val("new")))
			case jsonx.Truthy(st.Val("write")):
				slPut(t, at(slStr(arg("write")[0])), slStr(arg("write")[1]))
				out = append(out, slOne("wrote", arg("write")[0]))
			case jsonx.Truthy(st.Val("get")):
				out = append(out, slOne("get", slNull(in("get").Get(slStr(arg("get")[1])))))
			case jsonx.Truthy(st.Val("has")):
				out = append(out, slOne("has", in("has").Has(slStr(arg("has")[1]))))
			case jsonx.Truthy(st.Val("list")):
				list := []any{}
				for _, p := range inst[slStr(st.Val("list"))].List() {
					list = append(list, p)
				}
				out = append(out, slOne("list", list))
			case jsonx.Truthy(st.Val("add")):
				p := jsonx.DeepClone(arg("add")[1]).(*jsonx.Object)
				in("add").Add(p)
				out = append(out, slOne("added", slObj(arg("add")[1]).Val("pane_id")))
			case jsonx.Truthy(st.Val("mark")):
				in("mark").MarkAsleep(slStr(arg("mark")[1]))
				out = append(out, slOne("marked", arg("mark")[1]))
			case jsonx.Truthy(st.Val("remove")):
				out = append(out, slOne("removed", in("remove").Remove(slStr(arg("remove")[1]))))
			case jsonx.Truthy(st.Val("wake")):
				a := arg("wake")
				now := -1.0
				if len(a) > 2 {
					now = slNum(a[2])
				}
				in("wake").Wake(slStr(a[1]), now)
				out = append(out, slOne("woke", a[1]))
			case jsonx.Truthy(st.Val("carry")):
				a := arg("carry")
				now := -1.0
				if len(a) > 4 {
					now = slNum(a[4])
				}
				out = append(out, slOne("carry", slNull(in("carry").Carry(slStr(a[1]), slObj(a[2]), a[3] == true, now))))
			case jsonx.Truthy(st.Val("prune")):
				ids := map[string]bool{}
				for _, id := range slList(arg("prune")[1]) {
					ids[slStr(id)] = true
				}
				out = append(out, slOne("pruned", in("prune").Prune(ids)))
			case jsonx.Truthy(st.Val("overlay")):
				a := arg("overlay")
				ov, woke := in("overlay").Overlay(slStr(a[1]), slObj(a[2]))
				r := jsonx.NewObject()
				r.Set("overlay", slNull(ov))
				r.Set("woke", woke)
				out = append(out, slOne("overlay", r))
			default:
				t.Fatalf("unknown step %s", jsonx.MarshalString(st))
			}
		}
		res.Set("out", out)
		res.Set("files", slFilesOf(t, dir))
	case "pick":
		calls := []any{}
		idleOf := slObj(c.Val("idleOf"))
		last := slObj(c.Val("last"))
		pol := SleepPolicy{
			IdleMS:   slNum(c.Val("idleMs")),
			Now:      slNum(c.Val("now")),
			PerSweep: int(slNum(c.Val("perSweep"))),
			LastActive: func(p *jsonx.Object) (float64, bool) {
				calls = append(calls, []any{"last", p.Val("pane_id")})
				v := last.Val(jsonx.ToString(p.Val("pane_id")))
				f, ok := v.(float64)
				return f, ok
			},
			Keep: func(p *jsonx.Object) bool {
				calls = append(calls, []any{"keep", p.Val("pane_id")})
				return slIncludes(c.Val("keep"), p.Val("pane_id"))
			},
		}
		if idleOf != nil {
			pol.IdleMSOf = func(p *jsonx.Object) (float64, bool) {
				calls = append(calls, []any{"idleOf", p.Val("pane_id")})
				f, ok := idleOf.Val(jsonx.ToString(p.Val("pane_id"))).(float64)
				return f, ok
			}
		}
		r := []any{}
		for _, s := range PickSleepable(c.Val("snapshot"), pol) {
			o := jsonx.NewObject()
			o.Set("pane", s.Pane)
			o.Set("lastActive", s.LastActive)
			r = append(r, o)
		}
		res.Set("r", r)
		res.Set("calls", calls)
	case "limit":
		spawned := map[string]bool{}
		for _, id := range slList(c.Val("spawned")) {
			spawned[slStr(id)] = true
		}
		got := SleepLimit(slStr(c.Val("id")), ReapRule{
			SleepMS:  slFloatPtr(c.Val("sleepMs")),
			ReapMS:   slFloatPtr(c.Val("reapMs")),
			Spawned:  spawned,
			Followed: func(id string) bool { return slIncludes(c.Val("followed"), id) },
		})
		if got == nil {
			res.Set("r", nil)
		} else {
			res.Set("r", *got)
		}
	case "follow":
		var w *FollowState
		if o := slObj(c.Val("w")); o != nil {
			w = &FollowState{StartedAt: slNum(o.Val("startedAt")), ActiveAt: slFloatPtr(o.Val("activeAt"))}
		}
		res.Set("r", FollowKeepsAwake(w, slNum(c.Val("now"))))
	case "wake":
		if s, ok := WakeTarget(slStr(c.Val("method")), c.Val("params")); ok {
			res.Set("r", s)
		} else {
			res.Set("r", nil)
		}
	case "side":
		for _, d := range slList(c.Val("dirs")) {
			if err := os.MkdirAll(at(slStr(d)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, fv := range slList(c.Val("files")) {
			f := slObj(fv)
			p := at(slStr(f.Val("p")))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			mt := time.Unix(int64(slNum(f.Val("mtime"))), 0)
			if err := os.Chtimes(p, mt, mt); err != nil {
				t.Fatal(err)
			}
		}
		depth := 2
		if slHas(c, "depth") {
			depth = int(slNum(c.Val("depth")))
		}
		res.Set("r", SideFolderMtime(at(slStr(c.Val("transcript"))), depth))
	case "ps":
		res.Set("r", slProcs(ParseSleepPs(slStr(c.Val("out")))))
	case "bg":
		var fg []float64
		for _, p := range slList(c.Val("foreground")) {
			fg = append(fg, slNum(p))
		}
		grace := 30.0
		if slHas(c, "grace") {
			grace = slNum(c.Val("grace"))
		}
		res.Set("r", slProcs(BackgroundWork(ParseSleepPs(slStr(c.Val("out"))), fg, grace)))
	case "shared":
		res.Set("r", HerdrSharedDir(slStr(c.Val("home"))))
	case "claim":
		file := at("state/sweep.json")
		if slHas(c, "file") {
			slPut(t, file, slStr(c.Val("file")))
		}
		calls := []any{}
		self := slObj(c.Val("self"))
		r := ClaimSweep(file, slNum(self.Val("pid")), self.Val("primary") == true, slNum(c.Val("now")), func(pid float64) bool {
			calls = append(calls, pid)
			return slIncludes(c.Val("alive"), pid)
		})
		res.Set("r", r)
		res.Set("calls", calls)
		res.Set("files", slFilesOf(t, dir))
	case "alive":
		r := []any{}
		for _, p := range slList(c.Val("pids")) {
			pid := slNum(p)
			if p == "$self" {
				pid = float64(os.Getpid())
			}
			r = append(r, SleepPidAlive(pid))
		}
		res.Set("r", r)
	case "exits":
		file := at("state/agents.json")
		if slHas(c, "file") {
			slPut(t, file, slStr(c.Val("file")))
		}
		if jsonx.Truthy(c.Val("noFile")) {
			file = ""
		}
		x := NewAgentExits(file)
		out := []any{}
		for _, sv := range slList(c.Val("steps")) {
			st := slObj(sv)
			switch {
			case jsonx.Truthy(st.Val("reload")):
				x = NewAgentExits(file)
				out = append(out, slOne("reloaded", true))
			case jsonx.Truthy(st.Val("observe")):
				a := slList(st.Val("observe"))
				var panes []*jsonx.Object
				for _, p := range slList(a[0]) {
					panes = append(panes, slObj(p))
				}
				calls := []any{}
				skip := func(id any) bool {
					calls = append(calls, []any{"skip", id})
					return len(a) > 2 && slIncludes(a[2], id)
				}
				var term func(id any) bool
				if len(a) > 3 {
					term = func(id any) bool {
						calls = append(calls, []any{"term", id})
						return slIncludes(a[3], id)
					}
				}
				exited, need := x.Observe(panes, slNum(a[1]), skip, term)
				ex := []any{}
				for _, e := range exited {
					ex = append(ex, e)
				}
				nl := []any{}
				for _, n := range need {
					o := jsonx.NewObject()
					o.Set("pane_id", n.PaneID)
					o.Set("session", n.Session)
					nl = append(nl, o)
				}
				r := jsonx.NewObject()
				r.Set("exited", ex)
				r.Set("needLaunch", nl)
				r.Set("calls", calls)
				out = append(out, r)
			case jsonx.Truthy(st.Val("launch")):
				a := slList(st.Val("launch"))
				var flags []string
				for _, f := range slList(a[2]) {
					flags = append(flags, slStr(f))
				}
				x.SetLaunch(slStr(a[0]), slStr(a[1]), flags, slStr(a[3]))
				out = append(out, slOne("launched", a[0]))
			case jsonx.Truthy(st.Val("get")):
				out = append(out, slOne("get", slNull(x.Get(slStr(st.Val("get"))))))
			default:
				t.Fatalf("unknown step %s", jsonx.MarshalString(st))
			}
		}
		res.Set("out", out)
		res.Set("files", slFilesOf(t, dir))
	default:
		t.Fatalf("unknown op %v", c.Val("op"))
	}
	return res
}

// TestSleepGolden: sleep.ts and its Go port give the same answers and
// leave the same files for every case in testdata/sleep-cases.json
// (sleep.golden.test.ts writes the golden).
func TestSleepGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths and signals")
	}
	raw, err := os.ReadFile("testdata/sleep-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := slList(slObj(doc).Val("cases"))
	goldenRaw, err := os.ReadFile("testdata/sleep-golden.jsonl")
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
		c := slObj(cv)
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := jsonx.NewObject()
		line.Set("name", c.Val("name"))
		line.Set("out", runSleepCase(t, c, dir))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d %v:\n go: %s\n ts: %s", i, c.Val("name"), got, golden[i])
		}
	}
}

// TestSleepWorkerProc: the hand-made lookahead of WORKER.
func TestSleepWorkerProc(t *testing.T) {
	for cmd, want := range map[string]bool{
		"bun __omp_worker_eval":                 true,
		"bun __omp_worker_subagent":             false,
		"__omp_worker_subagent __omp_worker_":   true,
		"__omp_worker___omp_worker_subagent":    true,
		"__omp_worker_subagentx":                false,
		"python -m ipykernel_launcher":          true,
		"plain":                                 false,
		"__omp_worker":                          false,
		"x __omp_worker_subagent__omp_worker_x": true,
	} {
		if got := workerProc(cmd); got != want {
			t.Errorf("workerProc(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// TestSleepMirrorsNode: the lines of sleep.ts this port follows are still
// there (a change to them is a change to port).
func TestSleepMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "sleep.ts")
	for _, want := range []string{
		"export const WOKEN_CARRY_MS = 60_000;",
		"const AGENT_ONLY_TITLE = /^(claude( code)?|codex|pi|omp|agy|antigravity|opencode|amp|devin|hermes|grok|codebuddy( code)?|π( - .*)?|zsh|bash|fish|sh|pwsh|powershell|cmd|~.*|\\/.*|[a-z]:\\\\.*|.*\\.exe( .*)?)$/i;",
		"if (!pane.agent || pane.agent !== w.agent || now - w.at > WOKEN_CARRY_MS) {",
		"if (w.agent_session.value && (!live || (!trustLive && live !== w.agent_session.value))) out.agent_session = { ...w.agent_session };",
		"if (w.terminal_title && (!title || AGENT_ONLY_TITLE.test(title))) out.terminal_title_stripped = w.terminal_title;",
		"if (pane.agent) return { overlay: null, woke: p.asleep };",
		"if (!force && now - this.checkedAt < 1_000) return;",
		"const going = [...this.panes.values()].filter(p => !p.asleep);",
		"if (perTab.get(p.tab_id) !== 1 || p.focused) continue;",
		"if (!p.agent || !resumableAgentOf(p) || !p.agent_session?.value) continue;",
		"return out.sort((a, b) => a.lastActive - b.lastActive).slice(0, policy.perSweep);",
		"export const FOLLOWED_AWAKE_MS = 60 * 60_000;",
		"const WAKING_METHODS = new Set(['agent.prompt', 'pane.send_text', 'pane.send_keys', 'pane.send_input', 'agent.send_keys', 'pane.run']);",
		"const m = /^\\s*(\\d+)\\s+(\\d+)\\s+([\\d:-]+)\\s+(.*)$/.exec(line);",
		"const HELPER = /\\bmcp\\b|mcp[-_]server|[-_]mcp\\b|language[-_]server|\\blsp\\b|caffeinate|statusline|code-mode-host|cua_node|fsmonitor--daemon run/i;",
		"const WORKER = /__omp_worker_(?!subagent)|ipykernel/;",
		"const SUBAGENT = /__omp_worker_subagent/;",
		"const helper = underHelper || HELPER.test(c.command) || c.age > agent.age - graceS;",
		"export const SWEEP_HOLD_MS = 10 * 60_000;",
		"export const EXIT_GRACE_MS = 30_000;",
		"cwd: sameSession && prev.cwd ? prev.cwd : p.foreground_cwd || p.cwd || null,",
		"terminal_title: title ?? (sameSession ? prev.terminal_title : null),",
		"else if (now - since > 5 * 60_000) {",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("sleep.ts no longer has %q", want)
		}
	}
}
