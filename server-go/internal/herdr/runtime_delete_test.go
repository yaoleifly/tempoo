package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// routeRuntime is a Go runtime over a fixed snapshot, with nothing real
// run: no finders, ps, lsof, kill or wait.
func routeRuntime(t *testing.T, dir, home string, snap *jsonx.Object, pause func(int)) (*Runtime, *archiveBackend) {
	t.Helper()
	clock := newFakeClock()
	timers := &runtimeTimers{}
	b := &archiveBackend{fakeBackend: snapsClient(snap), answer: func(string) (any, error) { return obj(), nil }}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             b,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return 1_800_000_000_000 },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = pause
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2 * time.Second)
	r.Listener.Wait()
	b.calls()
	return r, b
}

func TestDeleteChatRoute(t *testing.T) {
	defer func(h func(string) string) { hostDir = h }(hostDir)
	hostDir = func(string) string { return "" }
	dir, home := t.TempDir(), t.TempDir()
	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"app"}],
		"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"Fix"},{"tab_id":"w1:t2","workspace_id":"w1"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":"/code/app",
			"agent_session":{"agent":"claude","kind":"id","value":"sess-1"}},
		{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1","agent":null,"cwd":"/code/app"},
		{"pane_id":"w1:p3","tab_id":"w1:t2","workspace_id":"w1","agent":null,"cwd":"/code/app"}]}`)
	var paused []int
	r, b := routeRuntime(t, dir, home, snap, func(ms int) { paused = append(paused, ms) })
	reg := router.New("")
	var told [][]string
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: r, PinsChanged: func(_ context.Context, tabs, _ []string) error { told = append(told, tabs); return nil }}
	s.sleep = func(int) {}
	s.kill = func(float64, string) {}
	s.Register(reg)

	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/delete", `{"pane":" "}`, 400), `{"error":{"code":"bad_request","message":"expected {pane}"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/delete", `{"pane":"gone"}`, 200), `{"error":{"code":"not_found","message":"no herdr chat gone"}}`)

	// A pane beside another in its tab: only it closes.
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/delete", `{"pane":"w1:p3","session_record":true}`, 200), `{"ok":true,"removed":[]}`)
	if c := b.calls(); c != `pane.close {"pane_id":"w1:p3"}` {
		t.Fatal(c)
	}

	// The tab's last pane: the tab closes, its pin goes, and so does the
	// chat's archived copy and, asked to, its session's record.
	wantJSON(t, routetest.Obj(t, reg, "PUT", "/api/herdr/pins", `{"tabs":["w1:t1","w9:t1"]}`, 200), `{"tabs":["w1:t1","w9:t1"],"workspaces":[]}`)
	r.Archive.Add(obj("agent", "claude", "session", "sess-1"))
	r.Archive.Add(obj("agent", "claude", "session", "sess-2"))
	r.Use.Used("w1:p1")
	project := filepath.Join(home, ".claude", "projects", "-code-app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"sess-1.jsonl", "sess-2.jsonl"} {
		if err := os.WriteFile(filepath.Join(project, f), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/delete", `{"pane":"w1:p1","session_record":true}`, 200)
	wantJSON(t, got, `{"ok":true,"removed":[`+jsonx.MarshalString(filepath.Join(project, "sess-1.jsonl"))+`]}`)
	if c := b.calls(); c != `tab.close {"tab_id":"w1:t1"}` {
		t.Fatal(c)
	}
	if len(paused) != 1 || paused[0] != 1_500 {
		t.Fatal("waited", paused)
	}
	if _, err := os.Stat(filepath.Join(project, "sess-2.jsonl")); err != nil {
		t.Fatal("deleted another session")
	}
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/pins", "", 200), `{"tabs":["w9:t1"],"workspaces":[]}`)
	if len(told) != 2 || js(stringsAny(told[1])) != `["w9:t1"]` {
		t.Fatal("Node told", told)
	}
	if l := r.Archive.List(); len(l) != 1 || l[0].Val("session") != "sess-2" {
		t.Fatal(js(l))
	}
	if r.Use.LastUsed("w1:p1") != 0 {
		t.Fatal("still used")
	}
}

func TestDeleteChatRouteMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"const far = !!this.elsewhere(paneId);",
		"const agent = p.agent === 'omp' ? 'omp' : (p.agent_session?.agent ?? p.agent ?? null);",
		"const session = p.agent_session?.value || this.sleep.get(paneId)?.agent_session.value || '';",
		"const others = (snap?.panes ?? []).filter(q => q.tab_id === p.tab_id && q.pane_id !== paneId);",
		"if (!others.length) await this.keepWorkspace(p.tab_id, far);\n            await this.call(others.length ? 'pane.close' : 'tab.close', others.length ? { pane_id: paneId } : { tab_id: p.tab_id });",
		"if (!others.length && this.pins.list().includes(p.tab_id)) this.pins.set(p.tab_id, false);",
		"for (const c of this.archive.list()) if (c.agent === agent && c.session === session) this.archive.remove(c.id);\n            this.archive.hide(agent, session);",
		"if (sessionRecord && !far && session && hasSessionRecord(agent)) {",
		"await new Promise(r => setTimeout(r, 1_500));",
		"res.json({ ok: true, ...(await svc.deletePane(pane, req.body?.session_record === true)) });",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}

// X: @4swYgvF1v935664: Delete was offered for a chat on a computer added
// over SSH and refused, so its agent had to be killed there by hand. It
// closes on that computer, whose folder keeps the workspace open; asked for
// or not, no session's record is looked for on this one.
func TestDeleteChatOnAnotherComputer(t *testing.T) {
	defer func(h func(string) string) { hostDir = h }(hostDir)
	hostDir = func(string) string { t.Error("another computer's folder is not this one's"); return "" }
	dir, home := t.TempDir(), t.TempDir()
	snap := jobj(t, `{"workspaces":[{"workspace_id":"hc:sp1","label":"api"}],
		"tabs":[{"tab_id":"hc:tb1","workspace_id":"hc:sp1","label":"Fix"}],
		"panes":[{"pane_id":"hc:mini/t1","tab_id":"hc:tb1","workspace_id":"hc:sp1","agent":"claude","cwd":"/srv/api",
			"agent_session":{"agent":"claude","kind":"id","value":"sess-1"}}]}`)
	r, b := routeRuntime(t, dir, home, snap, func(int) { t.Error("waited for an agent of another computer") })
	var core []string
	answer := func(string) (any, error) { return obj(), nil }
	r.Router.Core = &crCore{c: obj(), answer: func(m string) (any, error) { return answer(m) }, record: func(a ...any) {
		core = append(core, a[1].(string)+" "+jsonx.MarshalString(a[2]))
	}}
	reg := router.New("")
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: r}
	s.sleep = func(int) {}
	s.kill = func(float64, string) { t.Error("killed a process of this computer") }
	s.Register(reg)

	record := filepath.Join(home, ".claude", "projects", "-srv-api", "sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const ask = `{"pane":"hc:mini/t1","session_record":true}`

	// The computer can't be reached: said so, not taken for done.
	answer = func(m string) (any, error) {
		if m == "tab.close" {
			return nil, &RPCError{Code: "unreachable", Message: "mini is unreachable"}
		}
		return obj(), nil
	}
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/delete", ask, 200), `{"error":{"code":"unreachable","message":"mini is unreachable"}}`)

	core, answer = nil, func(string) (any, error) { return obj(), nil }
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/delete", ask, 200), `{"ok":true,"removed":[]}`)
	want := `tab.create {"workspace_id":"hc:sp1","focus":false,"cwd":"/srv/api"}` + "\n" + `tab.close {"tab_id":"hc:tb1"}`
	if got := strings.Join(core, "\n"); got != want {
		t.Fatalf("asked Core for\n%s\nwant\n%s", got, want)
	}
	if c := b.calls(); c != "" {
		t.Fatal("asked the other herdr for", c)
	}
	if _, err := os.Stat(record); err != nil {
		t.Fatal("deleted a session of this computer")
	}
}
