package herdr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// rbOld is the old herdr's client with calls: each one is kept, and
// answer decides what it returns.
type rbOld struct {
	*fakeBackend
	mu     sync.Mutex
	got    []string
	answer func(method string, params any) (any, error)
}

func (o *rbOld) Call(method string, params any, _ time.Duration) (any, error) {
	o.mu.Lock()
	o.got = append(o.got, method+" "+jsonx.MarshalString(params))
	f := o.answer
	o.mu.Unlock()
	if f == nil {
		return nil, errors.New("no answer to " + method)
	}
	return f(method, params)
}

func (o *rbOld) calls() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.got...)
}

func TestTypedFolder(t *testing.T) {
	p := func(js string) any { return scrParse(js) }
	same := func(method string, params any) {
		t.Helper()
		if got := typedFolder(method, params, "/home/u", pathStyle{}, nil); got != params {
			t.Errorf("%s %v became %v", method, params, got)
		}
	}
	same("pane.send_text", p(`{"cwd":"~/app"}`))
	same("tab.create", nil)
	same("tab.create", p(`{"cwd":"  "}`))
	same("tab.create", p(`{"cwd":3}`))
	same("workspace.create", p(`{"cwd":"app"}`)) // not a path this computer takes
	in := p(`{"cwd":"~/app","label":"x"}`)
	wantJSON(t, typedFolder("workspace.create", in, "/home/u", pathStyle{}, nil), `{"cwd":"/home/u/app","label":"x"}`)
	wantJSON(t, in, `{"cwd":"~/app","label":"x"}`)
	wantJSON(t, typedFolder("tab.create", p(`{"cwd":"D:"}`), `C:\Users\u`, pathStyle{win: true, lower: true}, nil), `{"cwd":"D:\\"}`)
	wsl := func(posix string) string {
		if posix == "/home/u/app" {
			return `\\wsl.localhost\Ubuntu\home\u\app`
		}
		return ""
	}
	wantJSON(t, typedFolder("tab.create", p(`{"cwd":" /home/u/app "}`), `C:\Users\u`, pathStyle{win: true, lower: true}, wsl), `{"cwd":"\\\\wsl.localhost\\Ubuntu\\home\\u\\app"}`)
	// Off Windows a Linux folder is a folder.
	wantJSON(t, typedFolder("tab.create", p(`{"cwd":"/home/u/app"}`), "/home/u", pathStyle{}, wsl), `{"cwd":"/home/u/app"}`)
}

// The runtime answers what Node's herdr service answered over the bridge:
// the phone's calls (with what runs after them), a pane's folder and its
// session file, the mutes and the pins.
func TestRuntimeBridge(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	conf := filepath.Join(home, ".claude")
	transcript := filepath.Join(conf, "projects", "-w", rtSession+".jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	if err := os.WriteFile(transcript, []byte(`{"type":"user","uuid":"u1","timestamp":"2027-01-15T08:00:00.000Z","cwd":"/w","message":{"role":"user","content":"hi"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/w","agent_session":{"agent":"claude","kind":"id","value":"`+rtSession+`"}},
		{"pane_id":"w1:p3","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w3"}]}`)
	old := &rbOld{fakeBackend: snapsClient(snap)}
	old.answer = func(method string, params any) (any, error) {
		switch method {
		case "pane.send_text", "tab.create":
			return obj("ok", true), nil
		case "pane.get":
			return nil, nil
		case "pane.close":
			return nil, &RPCError{Code: "pane_not_found", Message: "no such pane"}
		}
		return nil, errors.New("connect ENOENT")
	}
	const now = 1_800_000_000_000
	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             old,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return now },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return []string{conf} },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()
	var heard []string
	var heardMu sync.Mutex
	_, leave := r.Hub.Join(func(m *jsonx.Object) {
		heardMu.Lock()
		heard = append(heard, m.String())
		heardMu.Unlock()
	})
	defer leave()
	ctx := context.Background()

	// Typing: the answer, then the pane is used, typed into and its screens nudged.
	rpc := r.PhoneRPC()
	ans, found, err := rpc(ctx, "pane.send_text", scrParse(`{"pane_id":"w1:p1","text":"hi"}`), true)
	if err != nil || !found || ans.Status != 200 || ans.Body != `{"result":{"ok":true}}` {
		t.Fatal(ans, found, err)
	}
	if r.Use.LastUsed("w1:p1") != now || !r.Use.AtTerminal("w1:p1", now) {
		t.Fatal("not used and typed", r.Use.LastUsed("w1:p1"))
	}
	before := old.snapshotCalls()
	clock.Advance(time.Second)
	r.Listener.Wait()
	if old.snapshotCalls() == before {
		t.Fatal("no kick after a call that changes things")
	}
	// A read leaves the hub be, and is no typing.
	status, body, after := r.PhoneCall("pane.get", scrParse(`{"pane_id":"w1:p3"}`))
	if status != 200 || body.String() != `{"result":null}` {
		t.Fatal(status, body)
	}
	before = old.snapshotCalls()
	after()
	clock.Advance(time.Second)
	r.Listener.Wait()
	if old.snapshotCalls() != before || r.Use.LastUsed("w1:p3") != 0 {
		t.Fatal("a read kicked or used", old.snapshotCalls(), before)
	}
	// herdr's own error is the answer; anything else is herdr_unavailable.
	status, body, after = r.PhoneCall("pane.close", scrParse(`{"pane_id":"w1:p9"}`))
	if status != 200 || body.String() != `{"error":{"code":"pane_not_found","message":"no such pane"}}` || after != nil {
		t.Fatal(status, body)
	}
	ans, _, _ = rpc(ctx, "pane.resize", nil, false)
	if ans.Status != 502 || ans.Body != `{"error":{"code":"herdr_unavailable","message":"Error: connect ENOENT"}}` {
		t.Fatal(ans)
	}
	// The folder a phone typed is this computer's.
	rpc(ctx, "tab.create", scrParse(`{"cwd":"~/app","workspace_id":"w1"}`), true)
	calls := old.calls()
	if c := calls[len(calls)-2]; c != `pane.resize {}` {
		t.Error(c)
	}
	if c := calls[len(calls)-1]; !strings.HasPrefix(c, `tab.create {"cwd":`+jsonx.MarshalString(filepath.Join(home, "app"))) {
		t.Error(c)
	}

	// A pane's folder; none for a pane herdr doesn't have.
	cwdOf := r.PaneCwd()
	if cwd, found, err := cwdOf(ctx, "w1:p3"); cwd != "/w3" || !found || err != nil {
		t.Fatal(cwd, found, err)
	}
	if cwd, found, _ := cwdOf(ctx, "w9:p9"); cwd != "" || !found {
		t.Fatal(cwd)
	}

	// The session file a pane's agent writes, or why there is none.
	tf := r.TranscriptFor()
	path, format, session, code, found, err := tf(ctx, "w1:p1")
	if path != transcript || format != "claude" || session != rtSession || code != "" || !found || err != nil {
		t.Fatal(path, format, session, code, found, err)
	}
	if _, _, _, code, found, _ = tf(ctx, "w1:p3"); code == "" || !found {
		t.Fatal("no code for a pane with no agent", code)
	}

	// Mutes and pins are the Go lists; the clients hear the pins.
	s := &Service{DataDir: dir, Runtime: r}
	if s.Muted("w1", "w1:t1") || len(s.PinnedTabs()) != 0 {
		t.Fatal("muted or pinned with no files")
	}
	os.MkdirAll(s.dir(), 0o755)
	os.WriteFile(s.mutesFile(), []byte(`{"workspaces":["w2"],"tabs":["w1:t1"]}`), 0o644)
	os.WriteFile(s.pinsFile(), []byte(`["w1:t1"]`), 0o644)
	os.WriteFile(s.wsPinsFile(), []byte(`["w2"]`), 0o644)
	s = &Service{DataDir: dir, Runtime: r}
	if !s.Muted("w9", "w1:t1") || !s.Muted("w2", "") || s.Muted("w1", "w1:t2") || s.Muted("", "") {
		t.Fatal("Muted")
	}
	wantJSON(t, s.PinnedTabs(), `["w1:t1"]`)
	wantJSON(t, s.PinnedWorkspaces(), `["w2"]`)
	if RuntimeMutes(ctx, nil, nil) != nil {
		t.Fatal("RuntimeMutes")
	}
	if err := r.RuntimePins()(ctx, []string{"w1:t1", "w2:t1"}, []string{"w2"}); err != nil {
		t.Fatal(err)
	}
	heardMu.Lock()
	defer heardMu.Unlock()
	if len(heard) == 0 || heard[len(heard)-1] != `{"type":"pins","tabs":["w1:t1","w2:t1"],"workspaces":["w2"]}` {
		t.Fatal(heard)
	}
}

func TestRuntimeBridgeNodeSource(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"const result = await svc.call(method, withTypedFolder(method, params) ?? {}, 10 * 60_000);",
		"body: { result: result ?? null },",
		"if (!/\\.(read|get|list)$/.test(method)) svc.hub.kick();",
		"svc.used(pane);",
		"svc.typed(pane);",
		"nudgeScreens(pane);",
		"const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));",
		"return { status: e.code === 'herdr_unavailable' ? 502 : 200, body: { error: { code: e.code, message: e.message } } };",
		"return { cwd: service.cwdOf(pane) };",
		"service.hub.notify({ type: 'pins', tabs: service.pins.list(), workspaces: service.pins.listWorkspaces() });",
		"error: { code: found.error, message: 'no chat transcript for this pane', ...(found.detail ? { detail: found.detail } : {}) },",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
	files := readNodeSource(t, "files.ts")
	for _, line := range []string{
		"if (method !== 'workspace.create' && method !== 'tab.create') return params;",
		"if (!p || typeof p.cwd !== 'string' || !p.cwd.trim()) return params;",
		"const inWsl = pathMod.sep === '\\\\' && wsl ? wsl(p.cwd.trim()) : null;",
		"if (inWsl) return { ...p, cwd: inWsl };",
		"const cwd = folderFromInput(p.cwd, home, pathMod);",
		"return cwd === null ? params : { ...p, cwd };",
	} {
		if !strings.Contains(files, line) {
			t.Errorf("files.ts no longer has %q", line)
		}
	}
}
