package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestPermissionPromptGolden: ParsePermissionPrompt reads screens as
// prompt.ts's permissionPrompt does (electron/herdr/alert.golden.test.ts).
func TestPermissionPromptGolden(t *testing.T) {
	cases, golden := goldenCases(t, "alert")
	for i, c := range cases {
		line := jsonx.MarshalString(obj("name", c.Val("name"), "out", ParsePermissionPrompt(strVal(c, "screen")).JS(), "ask", askJS(AlertAsk(strVal(c, "screen")))))
		if line != golden[i] {
			t.Errorf("case %d %v:\n go: %s\n ts: %s", i, c.Val("name"), line, golden[i])
		}
	}
}

// askJS is alertAsk's null for "".
func askJS(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// TestAlertAskScreens: the words on the lock screen for the screens the
// agents really drew.
func TestAlertAskScreens(t *testing.T) {
	raw, err := os.ReadFile("testdata/alertask-screens.json")
	if err != nil {
		t.Fatal(err)
	}
	var screens []struct {
		File, Ask string
		Buttons   bool
	}
	if err := json.Unmarshal(raw, &screens); err != nil {
		t.Fatal(err)
	}
	if len(screens) < 20 {
		t.Fatalf("%d screens", len(screens))
	}
	for _, s := range screens {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "desktop-native", "internal", "herdr", "testdata", s.File))
		if err != nil {
			t.Fatal(err)
		}
		if got := AlertAsk(string(b)); got != s.Ask {
			t.Errorf("%s:\n got %q\nwant %q", s.File, got, s.Ask)
		}
		if got := ParsePermissionPrompt(string(b)) != nil; got != s.Buttons {
			t.Errorf("%s: buttons %v", s.File, got)
		}
	}
}

func statusChange(id, from, to string) *jsonx.Object {
	return obj("pane_id", id, "tab_id", "t1", "workspace_id", "w1", "agent", "claude", "title", "Fix the bug", "from", from, "to", to, "at", 0.0)
}

type statusRig struct {
	mu     sync.Mutex
	calls  []string
	alerts []AgentAlert
	timers []func()
	now    float64
	seen   bool
	muted  bool
	screen string
	agy    AgyTurnState
	pane   *jsonx.Object
}

func (r *statusRig) log(s string) { r.mu.Lock(); r.calls = append(r.calls, s); r.mu.Unlock() }

func (r *statusRig) options() AgentStatusOptions {
	return AgentStatusOptions{
		Watched:             func(id string) bool { return id == "followed" },
		OnFollowedChange:    func() { r.log("followed") },
		NameTurnForActivity: func(id string, ms float64) { r.log("activity " + id + " " + jsonx.FormatNumber(ms)) },
		NamePaneTurn:        func(id string, ms float64) { r.log("pane " + id + " " + jsonx.FormatNumber(ms)) },
		FollowTask:          func(c *jsonx.Object) { r.log("follow " + strVal(c, "to")) },
		PhoneAlerts:         &PhoneAlertGate{},
		PhoneSeen:           func() bool { return r.seen },
		OnAgentNeedsYou: func(a AgentAlert) {
			r.mu.Lock()
			r.alerts = append(r.alerts, a)
			r.mu.Unlock()
		},
		Muted:     func(w, tab string) bool { return r.muted && w == "w1" && tab == "t1" },
		TurnTitle: func(string) string { return "" },
		Snapshot: func() any {
			v, _ := jsonx.Parse([]byte(`{"tabs":[{"tab_id":"t1","label":"api"}],"workspaces":[{"workspace_id":"w1","label":"alma"}]}`))
			return v
		},
		PaneSession: func(string) *jsonx.Object { return r.pane },
		AgyTurn:     func(string, *jsonx.Object) AgyTurnState { return r.agy },
		ReadScreen: func(string) (string, error) {
			if r.screen == "!" {
				return "", errors.New("pane.read timed out")
			}
			return r.screen, nil
		},
		Now:   func() float64 { return r.now },
		After: func(_ float64, f func()) { r.mu.Lock(); r.timers = append(r.timers, f); r.mu.Unlock() },
		Warn:  func(string, ...any) {},
	}
}

func (r *statusRig) waitAlerts(t *testing.T, n int) []AgentAlert {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		r.mu.Lock()
		got := append([]AgentAlert(nil), r.alerts...)
		r.mu.Unlock()
		if len(got) >= n {
			return got
		}
	}
	t.Fatalf("no %d alerts", n)
	return nil
}

// TestAgentStatusChanged: a status change names the turn for the Live
// Activity and the tab, follows the task, debounces the followed
// broadcast, and pushes only through the gate, to a phone seen, unmuted.
func TestAgentStatusChanged(t *testing.T) {
	r := &statusRig{seen: true}
	s := NewAgentStatus(r.options())
	s.Changed(statusChange("followed", "idle", "working"))
	s.Changed(statusChange("followed", "working", "blocked"))
	want := []string{"activity followed 1500", "pane followed 1500", "follow working", "activity followed 0", "pane followed 0", "follow blocked"}
	if strings.Join(r.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %q", r.calls)
	}
	// Two changes, one timer, one broadcast.
	if len(r.timers) != 1 {
		t.Fatalf("timers %d", len(r.timers))
	}
	r.timers[0]()
	if r.calls[len(r.calls)-1] != "followed" {
		t.Fatalf("calls %q", r.calls)
	}
	// Young panes are still starting: nothing pushed.
	if len(r.alerts) != 0 {
		t.Fatalf("alerts %v", r.alerts)
	}
	r.now = PhoneAlertStartupMS + 1
	r.Changed(s, "p1", "idle", "working")
	r.now += PhoneAlertStartupMS + 1
	r.screen = "Do you want to proceed?\n❯ 1. Yes\n  2. No\n"
	r.Changed(s, "p1", "working", "blocked")
	got := r.waitAlerts(t, 1)
	if j := jsonx.MarshalString(got[0].JS()); j != `{"paneId":"p1","title":"api · Fix the bug","body":"Do you want to proceed? · alma","actions":"blocked","screen":"Do you want to proceed?\n❯ 1. Yes\n  2. No"}` {
		t.Fatalf("alert %s", j)
	}
	// Muted, or no phone yet: none.
	r.muted = true
	r.now += 1000
	r.Changed(s, "p1", "blocked", "working")
	r.Changed(s, "p1", "working", "done")
	r.muted, r.seen = false, false
	r.Changed(s, "p2", "working", "done")
	time.Sleep(50 * time.Millisecond)
	if n := len(r.waitAlerts(t, 1)); n != 1 {
		t.Fatalf("alerts %d", n)
	}
}

func (r *statusRig) Changed(s *AgentStatus, id, from, to string) {
	s.Changed(statusChange(id, from, to))
}

// TestAgentStatusAlert: the push's words and actions.
func TestAgentStatusAlert(t *testing.T) {
	alertOf := func(r *statusRig, to string) []AgentAlert {
		var got []AgentAlert
		NewAgentStatus(r.options()).Alert(statusChange("p1", "working", to), func(a AgentAlert) { got = append(got, a) })
		return got
	}
	js := func(as []AgentAlert) string {
		var out []string
		for _, a := range as {
			out = append(out, jsonx.MarshalString(a.JS()))
		}
		return strings.Join(out, "\n")
	}
	if got := js(alertOf(&statusRig{}, "done")); got != `{"paneId":"p1","title":"api · Fix the bug","body":"Finished · alma","actions":"done"}` {
		t.Errorf("done: %s", got)
	}
	if got := js(alertOf(&statusRig{screen: "!"}, "blocked")); got != `{"paneId":"p1","title":"api · Fix the bug","body":"Needs your input · alma"}` {
		t.Errorf("read failed: %s", got)
	}
	agy := obj("pane_id", "p1", "agent", "agy")
	if got := alertOf(&statusRig{pane: agy, agy: AgyTurnState{Busy: true}}, "blocked"); len(got) != 0 {
		t.Errorf("busy agy: %s", js(got))
	}
	// A real idle agy screen, shared with every client.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "desktop-native", "internal", "herdr", "testdata", "agy-screens", "idle-list.txt"))
	if err != nil {
		t.Fatal(err)
	}
	box := string(raw)
	if !InputBoxShows(box) {
		t.Fatal("idle-list.txt no longer reads as agy at its input box")
	}
	if got := js(alertOf(&statusRig{pane: agy, screen: box}, "blocked")); got != `{"paneId":"p1","title":"api · Fix the bug","body":"Finished · alma","actions":"done"}` {
		t.Errorf("agy at its box: %s", got)
	}
	if got := js(alertOf(&statusRig{pane: agy, screen: box, agy: AgyTurnState{Pending: true}}, "blocked")); got != `{"paneId":"p1","title":"api · Fix the bug","body":"Needs your input · alma"}` {
		t.Errorf("agy pending: %s", got)
	}
	// X: @_Orion0o: a subagent's call waits in agy's approval panel over
	// the input box, which is no finished turn.
	raw, err = os.ReadFile(filepath.Join("..", "..", "..", "desktop-native", "internal", "herdr", "testdata", "agy-screens", "subagent-approval.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if InputBoxShows(string(raw)) {
		t.Error("subagent-approval.txt read as agy at its input box")
	}
	// Working agy with subagents / swarm / overflow under its input box and a
	// wrapped user message above it is at its input box, not asking a choice.
	rule := strings.Repeat("─", 80)
	workingSubagents := strings.Join([]string{
		strings.Repeat("─", 60),
		"> 选A，但是你要调整一下。首先，整个场景的质感还是没有像那个原推中那个视频的质感。",
		"  一定的动感在的，比如说他抽完烟进入汽车，然后发动汽车把车开走。",
		"",
		"⣻ Calling MCP tool... 3s",
		rule, ">", rule,
		"  ● Swarm(Cards)  coordinator: @desktop-ui … · 9 posts",
		"  ● Agent(worker: ui)  Running command · 1m06s",
		"  ↓ 1 more",
		rule,
		"esc to cancel                              accept-edits · Gemini Neon · xhigh",
	}, "\n")
	if !InputBoxShows(workingSubagents) {
		t.Error("working agy with subagents/swarm panel: InputBoxShows false")
	}
	if DialogShows(workingSubagents) || ShowsChoice(workingSubagents) || WaitsOnPerson(workingSubagents) {
		t.Error("working agy with subagents/swarm panel read as waiting on a choice")
	}
	// Even with an unfamiliar panel under the input box, a wrapped message
	// above the input box is never a bare choice.
	unknownPanel := strings.Join([]string{
		strings.Repeat("─", 60),
		"> 选A，但是你要调整一下。",
		"  一定的动感在的。",
		"",
		"⣻ Calling MCP tool... 3s",
		rule, ">", rule,
		"  Some future panel row",
		rule,
		"esc to cancel                              accept-edits · Gemini Neon · xhigh",
	}, "\n")
	if ShowsChoice(unknownPanel) || WaitsOnPerson(unknownPanel) {
		t.Error("wrapped message above input box read as a choice")
	}
	if got := js(alertOf(&statusRig{pane: agy, screen: string(raw)}, "blocked")); got != `{"paneId":"p1","title":"api · Fix the bug","body":"Allow: Bash(touch s5.txt) · alma"}` {
		t.Errorf("agy approval panel: %s", got)
	}
	r := &statusRig{}
	o := r.options()
	o.TurnTitle = func(string) string { return "Fix login" }
	var got []AgentAlert
	NewAgentStatus(o).Alert(statusChange("p1", "working", "done"), func(a AgentAlert) { got = append(got, a) })
	if j := js(got); j != `{"paneId":"p1","title":"Fix login","body":"Finished · api · alma","actions":"done"}` {
		t.Errorf("named turn: %s", j)
	}
}

// TestAgentStatusCheckpointAt: a local agent pane's folder is snapshotted
// at a turn's edges only.
func TestAgentStatusCheckpointAt(t *testing.T) {
	cwds := make(chan string, 8)
	git := func(_ context.Context, args []string, cwd string, _ []string) (string, error) {
		if args[0] == "rev-parse" {
			cwds <- cwd
		}
		return "", errors.New("not a git repository")
	}
	r := &statusRig{}
	o := r.options()
	remote := false
	o.Remote = func(string) bool { return remote }
	o.Checkpoints = NewCheckpoints(t.TempDir(), git, nil)
	s := NewAgentStatus(o)
	base := t.TempDir()
	dir := func(name string) string {
		d := filepath.Join(base, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-cwds:
			if want == "" || got != want {
				t.Fatalf("snapshot of %q, want %q", got, want)
			}
		case <-time.After(300 * time.Millisecond):
			if want != "" {
				t.Fatalf("no snapshot of %q", want)
			}
		}
	}
	r.pane = obj("pane_id", "p1", "agent", "claude", "cwd", dir("a"), "foreground_cwd", dir("b"))
	s.CheckpointAt(statusChange("p1", "idle", "working"))
	expect(filepath.Join(base, "b"))
	r.pane = obj("pane_id", "p2", "agent", "codex", "cwd", dir("c"), "foreground_cwd", "")
	s.CheckpointAt(statusChange("p2", "blocked", "done"))
	expect(filepath.Join(base, "c"))
	s.CheckpointAt(statusChange("p2", "blocked", "working"))
	expect("")
	r.pane = obj("pane_id", "p3", "cwd", dir("d"))
	s.CheckpointAt(statusChange("p3", "idle", "working"))
	expect("")
	remote = true
	r.pane = obj("pane_id", "p4", "agent", "claude", "cwd", dir("e"))
	s.CheckpointAt(statusChange("p4", "idle", "working"))
	expect("")
}

// TestMuted: the service's mutes as statusChanged asks them.
func TestMuted(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	if s.Muted("w1", "t1") {
		t.Fatal("muted with no file")
	}
	s.mutes.loaded, s.mutes.workspaces, s.mutes.tabs = true, map[string]bool{"w1": true}, map[string]bool{"t9": true}
	if !s.Muted("w1", "") || !s.Muted("", "t9") || s.Muted("w2", "t1") || s.Muted("", "") {
		t.Fatal("mutes")
	}
}

// TestAlertMirrorsNode: the parts of index.ts and prompt.ts this follows.
func TestAlertMirrorsNode(t *testing.T) {
	index := readNodeSource(t, "index.ts")
	for _, want := range []string{
		"if (change.from !== change.to && this.watches.get(change.pane_id)) this.followedChanged();",
		"if (change.to === 'working') this.nameTurnForActivity(change.pane_id, 1_500);",
		"else if (change.to === 'blocked') this.nameTurnForActivity(change.pane_id, 0);",
		"this.namePaneTurn(change.pane_id, change.to === 'working' ? 1_500 : 0);",
		"this.checkpointAt(change);\n        this.followTask(change);\n        const pushable = this.phoneAlerts.allow(change, Date.now());",
		"if (!this.phoneSeen || !this.options.onAgentNeedsYou) return;\n        if (!pushable) return;\n        if (this.mutes.has(change.workspace_id, change.tab_id)) return;",
		"send({ paneId: change.pane_id, ...alertText(change, snap, 'Finished', title), actions: 'done' });",
		"if (!t.asks && t.busy) return;",
		"if (change.to === 'blocked' && !t.asks && !t.pending) {",
		"const what = (screenText !== null && alertAsk(screenText)) || (prompt ? prompt.question : 'Needs your input');",
		"...(prompt ? { actions: 'blocked' as const, screen: prompt.screen } : {}),",
		"if (this.remoteAddress(change.pane_id)) return;",
		"const cwd = p?.foreground_cwd || p?.cwd;\n        if (!cwd || !p?.agent) return;",
		"this.options.onFollowedChange?.();\n        }, 1_000);",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.ts no longer has %q", want)
		}
	}
	prompt := readNodeSource(t, "prompt.ts")
	for _, want := range []string{
		"const SCREEN_MAX = 1_500;",
		"const OPTION = /^(?:❯\\s*)?(\\d+)\\.\\s+(.*)$/;",
		"const yes = rows.findIndex(r => OPTION.exec(r)?.[1] === '1' && /^Yes\\b/.test(OPTION.exec(r)?.[2] ?? ''));",
		"let from = Math.max(0, yes - 20);",
		"if (/^No\\b/.test(m[2])) no = i;",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt.ts no longer has %q", want)
		}
	}
}
