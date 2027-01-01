package herdr

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// keep-workspace.test.ts
func TestKeepWorkspaceParams(t *testing.T) {
	snap := jobj(t, `{"tabs":[{"tab_id":"t1","workspace_id":"w1"},{"tab_id":"t2","workspace_id":"w1"},{"tab_id":"t3","workspace_id":"w2"}],
		"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"w1"},{"pane_id":"p2","tab_id":"t2","workspace_id":"w1"},
		{"pane_id":"p3","tab_id":"t3","workspace_id":"w2"},{"pane_id":"p4","tab_id":"t3","workspace_id":"w2"}]}`)
	str := func(o *jsonx.Object) string {
		if o == nil {
			return "null"
		}
		return jsonx.MarshalString(o)
	}
	for _, c := range []struct {
		snap        any
		tab, folder string
		want        string
	}{
		{snap, "t1", "/code/app", "null"},
		{snap, "t3", "/code/site", `{"workspace_id":"w2","focus":false,"cwd":"/code/site"}`},
		{snap, "t3", "", `{"workspace_id":"w2","focus":false}`},
		{jobj(t, `{"panes":[{"tab_id":"t9","workspace_id":"w9"}]}`), "t9", "", `{"workspace_id":"w9","focus":false}`},
		// A tab listed without its workspace: the panes say where it is.
		{jobj(t, `{"tabs":[{"tab_id":"t9"}],"panes":[{"tab_id":"t9","workspace_id":"w9"}]}`), "t9", "", `{"workspace_id":"w9","focus":false}`},
		{snap, "nope", "", "null"},
		{nil, "t1", "", "null"},
	} {
		if got := str(KeepWorkspaceParams(c.snap, c.tab, c.folder)); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.tab, c.folder, got, c.want)
		}
	}
}

// archiveBackend answers the runtime's calls with answer.
type archiveBackend struct {
	*fakeBackend
	callMu sync.Mutex
	called []string
	answer func(method string) (any, error)
}

func (b *archiveBackend) Call(method string, params any, _ time.Duration) (any, error) {
	b.callMu.Lock()
	b.called = append(b.called, method+" "+jsonx.MarshalString(params))
	answer := b.answer
	b.callMu.Unlock()
	return answer(method)
}

func (b *archiveBackend) calls() string {
	b.callMu.Lock()
	defer b.callMu.Unlock()
	out := strings.Join(b.called, "\n")
	b.called = nil
	return out
}

func TestRuntimeArchivePane(t *testing.T) {
	defer func(h func(string) string) { hostDir = h }(hostDir)
	hostDir = func(string) string { return "" }
	dir, home := t.TempDir(), t.TempDir()
	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"app"},{"workspace_id":"w2","label":""}],
		"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"Fix"},{"tab_id":"w2:t1","workspace_id":"w2"},{"tab_id":"w2:t2","workspace_id":"w2"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":"/code/app","turn_title":"Fix it",
			"agent_session":{"agent":"claude","kind":"id","value":"sess-1"}},
		{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","agent":null,"cwd":"/code/two"},
		{"pane_id":"w2:p2","tab_id":"w2:t2","workspace_id":"w2","agent":"codex","cwd":"/code/two","foreground_cwd":"/code/two/sub"},
		{"pane_id":"w2:p3","tab_id":"w2:t2","workspace_id":"w2","agent":"codex","cwd":"/code/two","terminal_title_stripped":"Codex here",
			"agent_session":{"agent":"codex","kind":"id","value":"c-1"}}]}`)
	clock := newFakeClock()
	timers := &runtimeTimers{}
	b := &archiveBackend{fakeBackend: snapsClient(snap), answer: func(m string) (any, error) {
		if m == "pane.process_info" {
			return nil, errors.New("no such process")
		}
		return obj(), nil
	}}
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
	r.Start()
	defer r.Stop()
	clock.Advance(2 * time.Second)
	r.Listener.Wait()
	b.calls()
	var told []string
	_, leave := r.Hub.Join(func(m *jsonx.Object) {
		if m.Val("type") == "archived" {
			told = append(told, jsonx.MarshalString(m))
		}
	})
	defer leave()

	code := func(err error) string {
		var re *RPCError
		if errors.As(err, &re) {
			return re.Code + ": " + re.Message
		}
		return "?"
	}
	for id, want := range map[string]string{
		"gone":  "not_found: no herdr chat gone",
		"w2:p1": "unsupported_agent: a shell can't be opened again later, so it can't be archived",
		"w2:p2": "no_agent_session: the agent has no session to open again",
	} {
		if _, err := r.ArchivePane(id); code(err) != want {
			t.Errorf("%s: %v", id, err)
		}
	}
	if c := b.calls(); c != "" {
		t.Fatalf("calls for a refused chat: %s", c)
	}

	// The workspace's last tab: a terminal opens there first, in its folder.
	r.Use.Used("w1:p1")
	entry, err := r.ArchivePane("w1:p1")
	if err != nil {
		t.Fatal(err)
	}
	id := jsonx.ToString(entry.Val("id"))
	entry = entry.Clone() // the list's own
	entry.Delete("id")
	if got := jsonx.MarshalString(entry); got != `{"archived_at":1800000000000,"reason":"manual","workspace_id":"w1","workspace":"app","folder":"/code/app","tab":"Fix","title":"Fix it","agent":"claude","session":"sess-1","cwd":"/code/app","args":[],"last_active_at":null}` {
		t.Fatalf("entry %s", got)
	}
	if !strings.HasPrefix(id, "mywpiww0-") {
		t.Fatalf("id %s", id)
	}
	if got := b.calls(); got != `pane.process_info {"pane_id":"w1:p1"}
tab.create {"workspace_id":"w1","focus":false,"cwd":"/code/app"}
tab.close {"tab_id":"w1:t1"}` {
		t.Fatalf("calls\n%s", got)
	}
	if r.Archive.Get(id) == nil || r.Use.LastUsed("w1:p1") != 0 || !r.Use.Closing("w1:p1") {
		t.Fatal("after archiving: not on the list, still used, or not closing")
	}
	if strings.Join(told, " ") != `{"type":"archived","count":1}` {
		t.Fatalf("told %v", told)
	}
	if n := timers.fire(30_000); n != 1 || r.Use.Closing("w1:p1") {
		t.Fatalf("closing after 30s: %d timers, %v", n, r.Use.Closing("w1:p1"))
	}

	// Another tab in the workspace: no terminal. A failed close takes the
	// chat off the list again; a sleeping one keeps its launch.
	r.Sleep.Add(obj("pane_id", "w2:p3", "asleep", true, "agent", "codex", "args", []any{"--yolo"}, "cwd", "/code/two/kept",
		"agent_session", obj("agent", "codex", "kind", "id", "value", "c-1")))
	b.answer = func(m string) (any, error) {
		if m == "tab.close" {
			return nil, &RPCError{Code: "tab_not_found", Message: "no tab"}
		}
		return obj(), nil
	}
	told = nil
	if _, err := r.ArchivePane("w2:p3"); code(err) != "tab_not_found: no tab" {
		t.Fatalf("failed close: %v", err)
	}
	if got := b.calls(); got != `tab.close {"tab_id":"w2:t2"}` {
		t.Fatalf("calls\n%s", got)
	}
	if r.Archive.Count() != 1 || len(told) != 0 {
		t.Fatalf("after a failed close: %d archived, told %v", r.Archive.Count(), told)
	}
	b.answer = func(string) (any, error) { return obj(), nil }
	entry, err = r.ArchivePane("w2:p3")
	if err != nil {
		t.Fatal(err)
	}
	entry = entry.Clone()
	entry.Delete("id")
	if got := jsonx.MarshalString(entry); got != `{"archived_at":1800000000000,"reason":"manual","workspace_id":"w2","workspace":"w2","folder":"/code/two","tab":"","title":"Codex here","agent":"codex","session":"c-1","cwd":"/code/two/kept","args":["--yolo"],"last_active_at":null}` {
		t.Fatalf("sleeping entry %s", got)
	}

	// Forgetting: one on the list, then one not.
	if !r.ForgetArchived(id) || r.ForgetArchived(id) || r.ForgetArchived("past:claude:nope") {
		t.Fatal("forget")
	}
	if r.Archive.Count() != 1 {
		t.Fatalf("left %d", r.Archive.Count())
	}
}

// A past session forgotten stays off the list.
func TestRuntimeForgetPast(t *testing.T) {
	dir, home, conf := t.TempDir(), t.TempDir(), t.TempDir()
	folder := t.TempDir()
	proj := filepath.Join(conf, "projects", strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, folder))
	nowMs := float64(1_800_000_000_000)
	writeSession(t, filepath.Join(proj, "s-past.jsonl"), "past", time.UnixMilli(int64(nowMs-2000)))
	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"w"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","cwd":"`+filepath.ToSlash(folder)+`"}]}`)
	clock := newFakeClock()
	timers := &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             snapsClient(snap),
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return nowMs },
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
	r.Start()
	defer r.Stop()
	clock.Advance(2 * time.Second)
	r.Listener.Wait()
	nowMs += 30_000
	if n := r.ArchivedCount(); n != 1 {
		t.Fatalf("past %d", n)
	}
	var told []string
	_, leave := r.Hub.Join(func(m *jsonx.Object) {
		if m.Val("type") == "archived" {
			told = append(told, jsonx.MarshalString(m))
		}
	})
	defer leave()
	if !r.ForgetArchived("past:claude:s-past") {
		t.Fatal("not forgotten")
	}
	if n := r.ArchivedCount(); n != 0 || strings.Join(told, " ") != `{"type":"archived","count":0}` {
		t.Fatalf("after: %d, told %v", n, told)
	}
	if r.ForgetArchived("past:claude:s-past") {
		t.Fatal("forgotten twice")
	}
}

func TestArchivePaneMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"if (!agent || !isResumable(agent))\n            throw new HerdrRpcError('unsupported_agent', `${p.agent ?? 'a shell'} can't be opened again later, so it can't be archived`);",
		"const launch = slept?.asleep ? { flags: slept.args, cwd: slept.cwd } : await launchOf((m, q, t) => this.call(m, q, t), paneId, agent);",
		"cwd: launch.cwd || p.foreground_cwd || p.cwd || null,",
		"await this.keepWorkspace(p.tab_id);\n            await this.call('tab.close', { tab_id: p.tab_id });\n        } catch (err) {\n            this.archive.remove(entry.id);\n            throw err;\n        } finally {\n            setTimeout(() => this.closing.delete(paneId), 30_000).unref();",
		"this.lastUsed.delete(paneId);\n        this.hub.kick();\n        this.archiveChanged();\n        return entry;",
		"const keep = keepWorkspaceParams(snap, tabId, null);",
		"if (folder) keep.cwd = (!far && wslFolderHere(folder)) || folder;",
		"if (past) svc.archive.hide(past.agent, past.session);\n        const removed = svc.archive.remove(id) || !!past;\n        if (removed) svc.archiveChanged();",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
	kw := readNodeSource(t, "keep-workspace.ts")
	for _, line := range []string{
		"const wid = tabs.find(t => t.tab_id === tabId)?.workspace_id ?? panes.find(p => p.tab_id === tabId)?.workspace_id;",
		"const params: Record<string, unknown> = { workspace_id: wid, focus: false };",
	} {
		if !strings.Contains(kw, line) {
			t.Errorf("keep-workspace.ts no longer has %q", line)
		}
	}
}
