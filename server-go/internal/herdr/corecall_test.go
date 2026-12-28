package herdr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestCoreCallGolden runs testdata/corecall-cases.json the way
// electron/herdr/corecall.golden.test.ts runs it through
// HerdrCoreSource.call, and compares the output to its golden, byte for
// byte.
func TestCoreCallGolden(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	raw, err := os.ReadFile("testdata/corecall-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases := asList(ccGet(doc, "cases"))
	goldenRaw, err := os.ReadFile("testdata/corecall-golden.jsonl")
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
	for i, raw := range cases {
		dir := filepath.Join(root, "c"+strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := jsonx.NewObject()
		line.Set("name", ccGet(raw, "name"))
		line.Set("out", ccallRun(dir, raw))
		esc := strings.Trim(jsonx.MarshalString(dir), `"`)
		got := strings.ReplaceAll(jsonx.MarshalString(line), esc, "@DIR@")
		if got != golden[i] {
			t.Errorf("case %d:\n go: %s\n ts: %s", i, got, golden[i])
		}
	}
}

// ccallHC is the test's hc: its terminals, machines and Herdr.app's layout
// doc, and the calls made.
type ccallHC struct {
	mu         sync.Mutex
	c          any
	step       any
	machines   any // []any, or "throw"
	addMachine bool
	terminals  []any
	doc        *jsonx.Object
	made       int
	conflicts  int
	calls      []any
	closed     []string
}

func ccRPC(e any) error {
	l := asList(e)
	return &RPCError{Code: ccStr(l[0]), Message: ccStr(l[1])}
}

func (h *ccallHC) find(address any) *jsonx.Object {
	for _, t := range h.terminals {
		if ccGet(t, "address") == address {
			return t.(*jsonx.Object)
		}
	}
	return nil
}

func (h *ccallHC) Call(method string, params any, timeout time.Duration) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := paramMap(params)
	ms := float64(timeout.Milliseconds())
	log := func(v ...any) { h.calls = append(h.calls, v) }
	switch method {
	case "hello":
		log("hello", ms)
		return obj("features", []any{"ansi"}), nil
	case "terminal.get":
		log("get", ms, p["terminal"])
		if e := ccGet(ccGet(h.c, "getErrors"), ccStr(p["terminal"])); e != nil {
			return nil, ccRPC(e)
		}
		if t := h.find(p["terminal"]); t != nil {
			return jsonx.DeepClone(t), nil
		}
		return nil, &RPCError{Code: "not_found", Message: "no terminal " + ccStr(p["terminal"])}
	case "terminal.list":
		log("list", ms)
		if e := ccGet(h.step, "listError"); e != nil {
			return nil, errors.New(ccStr(e))
		}
		if e := ccGet(h.step, "listErrorCode"); e != nil {
			return nil, ccRPC(e)
		}
		return obj("terminals", jsonx.DeepClone(h.terminals)), nil
	case "doc.get":
		log("doc.get", ms, p["name"])
		if e := ccGet(h.step, "docError"); e != nil {
			return nil, ccRPC(e)
		}
		return jsonx.DeepClone(h.doc), nil
	case "doc.set":
		v := p["version"]
		log("doc.set", ms, p["name"], v)
		if h.conflicts > 0 {
			h.conflicts--
			return nil, &RPCError{Code: "conflict", Message: "stale version"}
		}
		if e := ccGet(h.step, "docFail"); e != nil {
			return nil, ccRPC(e)
		}
		version := ccNum(h.doc.Val("version")) + 1
		h.doc = obj("value", jsonx.DeepClone(p["value"]), "version", version)
		return obj("version", version), nil
	case "machine.list":
		log("machines", ms)
		if h.machines == "throw" {
			return nil, errors.New("no machines")
		}
		return obj("machines", jsonx.DeepClone(h.machines)), nil
	case "machine.add":
		log("add", ms, p["name"], p["via"])
		if !h.addMachine || h.machines == "throw" {
			return nil, &RPCError{Code: "method_not_found", Message: "no machine.add"}
		}
		h.machines = append(asList(h.machines), obj("name", p["name"], "target", p["via"]))
		return obj("name", p["name"]), nil
	case "terminal.run":
		log("run", ms, p["cwd"], p["on"], p["labels"], p["keep"], p["argv"])
		on := "local"
		if s, ok := p["on"].(string); ok {
			on = s
		}
		for _, f := range asList(ccGet(h.step, "failRun")) {
			if f == on {
				return nil, &RPCError{Code: "spawn_failed", Message: "cannot start the shell"}
			}
		}
		address := "t" + strconv.Itoa(h.made)
		if on != "local" {
			address = on + "/" + address
		}
		h.made++
		t := obj("address", address, "state", "live", "cwd", p["cwd"], "labels", jsonx.DeepClone(p["labels"]))
		h.terminals = append(h.terminals, t)
		return jsonx.DeepClone(t), nil
	case "terminal.kill":
		h.closed = append(h.closed, jsonx.MarshalString([]any{"kill", ms, p["terminal"]}))
		t := h.find(p["terminal"])
		if t == nil {
			return nil, &RPCError{Code: "not_found", Message: "no terminal " + ccStr(p["terminal"])}
		}
		t.Set("state", "exited")
		return obj(), nil
	case "terminal.rm":
		h.closed = append(h.closed, jsonx.MarshalString([]any{"rm", ms, p["terminal"]}))
		kept := []any{}
		for _, t := range h.terminals {
			if ccGet(t, "address") != p["terminal"] {
				kept = append(kept, t)
			}
		}
		h.terminals = kept
		return obj(), nil
	case "terminal.read":
		log("read", ms, p["terminal"])
		return obj("text", ""), nil
	case "terminal.label":
		log("label", ms, p["terminal"], p["labels"])
		return obj(), nil
	}
	log("unexpected", method)
	return nil, errors.New("unexpected " + method)
}

func ccallRun(home string, c any) any {
	h := &ccallHC{c: c, addMachine: ccGet(c, "addMachine") == true, terminals: asList(jsonx.DeepClone(ccGet(c, "terminals"))), made: 100}
	h.machines = jsonx.DeepClone(ccGet(c, "machines"))
	if h.machines == nil {
		h.machines = []any{}
	}
	if l := ccGet(c, "layout"); l != nil {
		h.doc = jsonx.DeepClone(l).(*jsonx.Object)
	} else {
		h.doc = obj("value", nil, "version", 0.0)
	}
	app := ccGet(c, "app") == true
	var queue []func()
	var qmu sync.Mutex
	n := 0
	src := NewCoreSource(h, CoreSourceOptions{
		Home:             home,
		AppSocket:        filepath.Join(home, "app", "herdr-app.sock"),
		Windows:          ccGet(c, "windows") == true,
		ClaudeConfigDirs: func() []string { return []string{} },
		Processes:        func() (*Processes, error) { return ccProcesses(nil), nil },
		Codex:            csCodex{answer: func() any { return nil }, calls: &[]any{}},
		MachineExec:      func(string, string, int) (MachineResult, error) { return MachineResult{Code: 1}, nil },
		MirrorDir:        filepath.Join(home, "mirror"),
		AskStart:         func(bool, float64) (string, bool) { return "", true },
		Go: func(f func()) {
			qmu.Lock()
			queue = append(queue, f)
			qmu.Unlock()
		},
		Alive: func(float64) bool { return true },
		Now: func() float64 {
			h.mu.Lock()
			defer h.mu.Unlock()
			if v := ccGet(h.step, "now"); v != nil {
				return ccNum(v)
			}
			return 1_000_000_000_000
		},
		Hex: func() string {
			n++
			return strings.Repeat(fmt.Sprintf("%02x", n%256), 16)
		},
		AppRunning: func() bool { return app },
	})
	settle := func() {
		for {
			qmu.Lock()
			if len(queue) == 0 {
				qmu.Unlock()
				return
			}
			f := queue[0]
			queue = queue[1:]
			qmu.Unlock()
			f()
		}
	}
	out := []any{}
	for _, st := range asList(ccGet(c, "steps")) {
		h.mu.Lock()
		h.step = st
		if v := ccGet(st, "app"); v != nil {
			app = v == true
		}
		if v := ccGet(st, "machines"); v != nil {
			h.machines = jsonx.DeepClone(v)
		}
		if v := ccGet(st, "addMachine"); v != nil {
			h.addMachine = v == true
		}
		h.conflicts = int(ccNum(ccGet(st, "conflicts")))
		h.calls = []any{}
		h.closed = []string{}
		h.mu.Unlock()
		call := asList(ccGet(st, "call"))
		params, _ := jsonx.DeepClone(call[1]).(*jsonx.Object)
		r, err := src.Call(ccStr(call[0]), params, 7*time.Second)
		if err != nil {
			e := jsonx.NewObject()
			if re, ok := asRPCError(err); ok {
				e.Set("code", re.Code)
			}
			e.Set("message", err.Error())
			r = obj("error", e)
		}
		settle()
		h.mu.Lock()
		closed := append([]string{}, h.closed...)
		sort.Strings(closed)
		terms := []any{}
		for _, t := range h.terminals {
			terms = append(terms, []any{ccGet(t, "address"), ccGet(t, "state")})
		}
		o := obj("r", r, "calls", append([]any{}, h.calls...), "closed", closed, "doc", jsonx.DeepClone(h.doc), "terminals", terms)
		h.mu.Unlock()
		out = append(out, o)
	}
	return out
}

// TestCoreCallMirrorsNode: the parts of core-source.ts this port follows.
func TestCoreCallMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "core-source.ts")
	for _, want := range []string{
		"if (attempt >= 4 || !(err instanceof HerdrRpcError) || !/version|conflict|stale/.test(err.code + err.message)) throw err;",
		"return distro && cwd.startsWith('/') ? `\\\\\\\\wsl.localhost\\\\${distro}${cwd.replace(/\\//g, '\\\\')}` : cwd;",
		"const held = live.filter(t => (own !== null ? t.address === own && !t.labels?.[TAB_LABEL] : t.labels?.[TAB_LABEL] === want));",
		"const at = cwd.startsWith('~/') ? await this.farFolder(machine, cwd) : cwd;",
		"{ argv: [], keep: true, labels, on: machine, ...(at && at !== '~' ? { cwd: at } : {}) },",
		"await this.options.beforeLocalShell?.();",
		"run = (await this.client.call('terminal.run', { argv: [], cwd, keep: true, labels, ...more }, 15_000)) as CoreTerminal;",
		".call('machine.add', { name: `wsl-${distro.toLowerCase().replace(/[^\\w-]+/g, '-')}`, via }, 60_000)",
		".call('terminal.kill', { terminal: a }, 15_000)",
		"if (err instanceof HerdrRpcError && err.code === 'not_found' && (/terminal/i.test(err.message) || /^(pane|agent)\\./.test(method)))",
		"? await this.openShell(space.id, (asked && /^[/~]/.test(asked) ? asked : spaceDir || far.cwd) || '~', far.name)",
		"spaces.push({ id, folder: cwd, name: typeof params.label === 'string' ? params.label : '', tabs: [] });",
		"if (s?.tabs && from >= 0) s.tabs = moveTo(s.tabs, from, Number(params.insert_index) || 0);",
		"const to = Math.max(0, Math.min(out.length, offset > from ? offset - 1 : offset));",
		"throw new HerdrRpcError('method_not_found', `${method} is not available for Herdr.app panes`);",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("core-source.ts changed: %q gone", want)
		}
	}
}

func TestWslOpenShellNoWindowsFallback(t *testing.T) {
	// When Windows opens a WSL folder and hc cannot add/reach the WSL machine,
	// openShell must return wsl_unavailable instead of silently spawning a
	// native Windows shell with cwd = \\wsl.localhost\... (Discord: jym).
	h := &ccallHC{
		doc:        obj("value", obj("spaces", []any{}), "version", 1.0),
		terminals:  []any{},
		machines:   []any{},
		addMachine: false,
	}
	src := NewCoreSource(h, CoreSourceOptions{
		Home:       t.TempDir(),
		Windows:    true,
		AppRunning: func() bool { return true },
		Now:        func() float64 { return 1_000 },
		Hex:        func() string { return "0102" },
	})
	_, err := src.Call("workspace.create", obj("label", "proj", "cwd", `\\wsl.localhost\Ubuntu\home\joe\proj`), 5*time.Second)
	re, ok := asRPCError(err)
	if !ok || re.Code != "wsl_unavailable" {
		t.Fatalf("expected wsl_unavailable RPCError, got %v", err)
	}
	for _, c := range h.calls {
		if arr, ok := c.([]any); ok && len(arr) > 0 && arr[0] == "run" {
			t.Fatalf("must not fall back to Windows terminal.run on WSL failure; calls=%v", h.calls)
		}
	}
}
