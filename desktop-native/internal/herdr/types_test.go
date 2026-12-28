package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func ids(l []string) []string { return l }

func TestRestartQuitTimeout(t *testing.T) {
	const want = "Timed out waiting for Codex to exit. Check the terminal before retrying."
	for _, message := range []func(string, string, string) string{RestartErrorMessage, ChatRestartErrorMessage} {
		if got := message("quit_timeout", "the agent didn't quit", "Codex"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestMoving(t *testing.T) {
	mv := func(id string, off int, items []string) []string {
		return Moving(id, off, items, func(x string) string { return x }, func(string) bool { return true })
	}
	if got := mv("a", 3, []string{"a", "b", "c", "d"}); !reflect.DeepEqual(got, []string{"b", "c", "a", "d"}) {
		t.Fatal(got)
	}
	if got := mv("a", 4, []string{"a", "b", "c", "d"}); !reflect.DeepEqual(got, []string{"b", "c", "d", "a"}) {
		t.Fatal(got)
	}
	if got := mv("d", 0, []string{"a", "b", "c", "d"}); !reflect.DeepEqual(got, []string{"d", "a", "b", "c"}) {
		t.Fatal(got)
	}
}

func TestTabMoveOffset(t *testing.T) {
	all := []string{"a", "b", "h", "c", "d"}
	lands := func(moved string, order []string) []string {
		off, ok := TabMoveOffset(all, moved, order)
		if !ok {
			t.Fatalf("no offset for %s %v", moved, order)
		}
		var out []string
		for _, x := range Moving(moved, off, all, func(x string) string { return x }, func(string) bool { return true }) {
			if indexOf(order, x) >= 0 {
				out = append(out, x)
			}
		}
		return out
	}
	for _, order := range [][]string{{"b", "c", "a", "d"}, {"d", "a", "b", "c"}, {"b", "c", "d", "a"}} {
		if got := lands(order[indexOf(order, order[0])], order); got == nil {
			t.Fatal(order)
		}
	}
	if got := lands("a", []string{"b", "c", "a", "d"}); !reflect.DeepEqual(got, ids([]string{"b", "c", "a", "d"})) {
		t.Fatal(got)
	}
	if got := lands("d", []string{"d", "a", "b", "c"}); !reflect.DeepEqual(got, []string{"d", "a", "b", "c"}) {
		t.Fatal(got)
	}
	if _, ok := TabMoveOffset(all, "b", []string{"a", "b", "c", "d"}); ok {
		t.Fatal("same order moved")
	}
	if _, ok := TabMoveOffset(all, "x", []string{"a", "b"}); ok {
		t.Fatal("unknown moved")
	}
}

func fixture() Snapshot {
	return ParseSnapshotJSON([]byte(`{"version":"0.7","workspaces":[{"workspace_id":"w1","label":"alma","tab_count":2}],
	"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1,"label":"1","agent_status":"done"},{"tab_id":"t2","workspace_id":"w1","number":2,"label":"watch discord","agent_status":"blocked"}],
	"panes":[{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","cwd":"/Users/me/src/alma","agent":"claude","terminal_title_stripped":"✳ Fix the toast","turn_title":"Sidebar shows the latest task","agent_status":"done","agent_session":{"agent":"claude","kind":"id","value":"s1"}},
	{"pane_id":"p2","workspace_id":"w1","tab_id":"t2","agent":"codex","terminal_title_stripped":"codex","agent_status":"blocked"}]}`))
}

func TestSnapshotHelpers(t *testing.T) {
	s := fixture()
	if len(s.Panes) != 2 || s.Panes[0].Scrollback != -1 || !PaneHasChat(s.Panes[0]) {
		t.Fatalf("%+v", s.Panes)
	}
	if got := ConversationTitle(s, s.Panes[0]); got != "Fix the toast" {
		t.Fatal(got)
	}
	if got := ConversationTitle(s, s.Panes[1]); got != "watch discord" {
		t.Fatal(got)
	}
	if got := LatestTask(s.Panes[0], "Fix the toast"); got != "Sidebar shows the latest task" {
		t.Fatal(got)
	}
	if got := ShortCwd("/Users/me/src/alma"); got != "~/src/alma" {
		t.Fatal(got)
	}
	if got := ShortCwd("/root"); got != "~" {
		t.Fatal(got)
	}
	if n := NeedsYou(s); len(n) != 2 || n[0].ID != "p2" {
		t.Fatal(n)
	}
	a := ActivityState{Times: map[string]int64{"p1": 200}, Seen: map[string]int64{}, Baseline: 100}
	if !IsUnread(&a, s.Panes[0]) || AttentionCount(s, &a) != 1 {
		t.Fatal("unread")
	}
	if FirstString("pane_id", map[string]any{"tab": map[string]any{"panes": []any{map[string]any{"pane_id": "x"}}}}) != "x" {
		t.Fatal("firstString")
	}
}

func TestRoutes(t *testing.T) {
	r := PaneRoute("local", "w1:p 2")
	h, p, ok := AgentsRoute(r)
	if !ok || h != "local" || p != "w1:p 2" || r != "/agents/local/w1%3Ap%202" {
		t.Fatal(r, h, p)
	}
	if !IsAgentsPath("/agents") || IsAgentsPath("/agentsx") {
		t.Fatal("isAgentsPath")
	}
}

func TestAlertWordsAndLastWords(t *testing.T) {
	s := fixture()
	w := AlertWordsFor(s, s.Panes[1], "hq")
	if w.Title != "watch discord" || w.Subtitle != "alma · hq" || w.Status != "Needs your input" {
		t.Fatalf("%+v", w)
	}
	w = AlertWordsFor(s, s.Panes[0], "")
	if w.Title != "Sidebar shows the latest task" || w.Subtitle != "1 · alma" {
		t.Fatalf("%+v", w)
	}
	items := []WordsItem{
		{Kind: "user", Text: "ship it"},
		{Kind: "assistant", Text: "Looking."},
		{Kind: "tool", HasTool: true, ToolName: "Bash", ToolSummary: "git push", ToolDone: true},
		{Kind: "assistant", Text: "## Done\n\n- Pushed **v0.4.322** to `main`\n- See [the release](https://x.y)\n\n```sh\nnpm version\n```"},
	}
	if got := LastWords(items); got != "Done Pushed v0.4.322 to main See the release" {
		t.Fatalf("%q", got)
	}
	if got := LastWords([]WordsItem{{Kind: "assistant", Text: "old"}, {Kind: "teammate", Text: "x"}}); got != "" {
		t.Fatal(got)
	}
	long := LastWords([]WordsItem{{Kind: "assistant", Text: strings.Repeat("word ", 100)}})
	if !strings.HasSuffix(long, "…") || len([]rune(long)) > 400 {
		t.Fatal(long)
	}
	before := map[string]AgentStatus{"p1": StatusWorking, "p2": StatusIdle}
	if got := NeedsYouBetween(before, s); len(got) != 2 {
		t.Fatal(got)
	}
}

// TestStoreLive runs the store against a fake host: info, the socket, an
// rpc and the optimistic move.
func TestStoreLive(t *testing.T) {
	var gotMethod string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/info", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"online":true}`)) })
	mux.HandleFunc("/api/herdr/mutes", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"workspaces":["w1"],"tabs":[]}`))
	})
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Method string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		gotMethod = b.Method
		_, _ = w.Write([]byte(`{"result":{}}`))
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		raw, _ := json.Marshal(map[string]any{"type": "snapshot", "snapshot": json.RawMessage(`{"workspaces":[{"workspace_id":"w1","label":"alma"}],"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1},{"tab_id":"t2","workspace_id":"w1","number":2}],"panes":[]}`)})
		_ = c.Write(r.Context(), websocket.MessageText, raw)
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	s.Start()
	defer s.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := s.State()
		if st.Live && len(st.Snapshot.Tabs) == 2 && st.Muted["w1"] {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := s.State()
	if !st.Connected || !st.Live || len(st.Snapshot.Tabs) != 2 || !st.Muted["w1"] {
		t.Fatalf("%+v", st)
	}
	if err := s.MoveTab(context.Background(), st.Snapshot.Tabs[1], 0); err != nil {
		t.Fatal(err)
	}
	if s.State().Snapshot.Tabs[0].ID != "t2" || gotMethod != "tab.move" {
		t.Fatal(s.State().Snapshot.Tabs, gotMethod)
	}
}

// A tab nobody named carries a number for a label; on Windows a pi run from
// PowerShell leaves the shell's title up. Neither is the conversation's
// title: the latest turn's topic is, else "Tab N" (X: funnymudpee_1).
func TestConversationTitleSkipsANumberLabelAndTheShellsTitle(t *testing.T) {
	s := ParseSnapshotJSON([]byte(`{"tabs":[{"tab_id":"t1","workspace_id":"w1","number":3,"label":"3"}],
	"panes":[{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","agent":"pi","terminal_title_stripped":"C:\\WINDOWS\\System32\\WindowsPowerShell\\v1.0\\powershell.exe","turn_title":"修复登录页样式"},
	{"pane_id":"p2","workspace_id":"w1","tab_id":"t1","agent":"pi","terminal_title_stripped":"π - alma"}]}`))
	if got := ConversationTitle(s, s.Panes[0]); got != "修复登录页样式" {
		t.Fatal(got)
	}
	if got := ChatPaneOf(s, s.Panes[0]).ConversationTitle(); got != "修复登录页样式" {
		t.Fatal(got)
	}
	if got := ConversationTitle(s, s.Panes[1]); got != "Tab 3" {
		t.Fatal(got)
	}
	if got := ChatPaneOf(s, s.Panes[1]).ConversationTitle(); got != "Tab 3" {
		t.Fatal(got)
	}
}

// A pane someone renamed in herdr goes by that name in the list and in its
// notification, not by what herdr's summary or the latest turn calls it
// (X: @Orz_C). A tab's own name still comes first.
func TestPaneLabelNamesTheConversationAndItsAlert(t *testing.T) {
	s := ParseSnapshotJSON([]byte(`{"workspaces":[{"workspace_id":"w1","label":"alma"}],
	"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1,"label":""},{"tab_id":"t2","workspace_id":"w1","number":2,"label":"release"}],
	"panes":[{"pane_id":"hc:t7","workspace_id":"w1","tab_id":"t1","agent":"omp","label":" reviewer ","terminal_title_stripped":"Fix the login page","turn_title":"Refactor auth","agent_status":"done"},
	{"pane_id":"hc:t8","workspace_id":"w1","tab_id":"t2","agent":"omp","label":"builder","terminal_title_stripped":"Ship it"}]}`))
	if s.Panes[0].Label != "reviewer" {
		t.Fatalf("%q", s.Panes[0].Label)
	}
	if got := ConversationTitle(s, s.Panes[0]); got != "reviewer" {
		t.Fatal(got)
	}
	if got := ChatPaneOf(s, s.Panes[0]).ConversationTitle(); got != "reviewer" {
		t.Fatal(got)
	}
	if got := ConversationTitle(s, s.Panes[1]); got != "release" {
		t.Fatal(got)
	}
	w := AlertWordsFor(s, s.Panes[0], "hq")
	if w.Title != "reviewer" || w.Subtitle != "Refactor auth · hq" || w.Status != "Finished" {
		t.Fatalf("%+v", w)
	}
}

// An Antigravity pane's terminal title is only "agy" (Discord: Lifesign):
// the turn's name, or the tab's number, says more.
func TestConversationTitleSkipsAnAgentNameTitle(t *testing.T) {
	s := ParseSnapshotJSON([]byte(`{"tabs":[{"tab_id":"t1","workspace_id":"w1","number":2,"label":"2"}],
	"panes":[{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","agent":"agy","terminal_title_stripped":"agy","turn_title":"整理发布脚本"},
	{"pane_id":"p2","workspace_id":"w1","tab_id":"t1","agent":"agy","terminal_title_stripped":"agy"},
	{"pane_id":"p3","workspace_id":"w1","tab_id":"t1","agent":"opencode","terminal_title_stripped":"OpenCode"}]}`))
	for i, want := range []string{"整理发布脚本", "Tab 2", "Tab 2"} {
		if got := ConversationTitle(s, s.Panes[i]); got != want {
			t.Fatalf("pane %d: %q, want %q", i, got, want)
		}
	}
}

// A terminal title an agent took from Alma's lead-mode note is not the
// conversation's topic (Discord: Lifesign).
func TestConversationTitleSkipsALeadModeNote(t *testing.T) {
	s := ParseSnapshotJSON([]byte(`{"tabs":[{"tab_id":"t1","workspace_id":"w1","number":4}],
	"panes":[{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","agent":"claude","terminal_title_stripped":"✳ Lead mode is on for this conversation. You lead…","turn_title":"修复更新下载"}]}`))
	if got := ConversationTitle(s, s.Panes[0]); got != "修复更新下载" {
		t.Fatalf("%q", got)
	}
}

// Leading emojis and punctuation in omp/agy session titles stay intact, while
// Claude Code's spinner glyphs are still stripped (X: @Orz_C).
func TestConversationTitleKeepsLeadingEmojiAndStripsSpinners(t *testing.T) {
	s := ParseSnapshotJSON([]byte(`{"tabs":[{"tab_id":"t1","workspace_id":"w1","number":1,"label":"1"}],
	"panes":[
		{"pane_id":"p1","workspace_id":"w1","tab_id":"t1","agent":"omp","terminal_title_stripped":"📡 MONIT: Monitor GitHub and Magpie Discord","turn_title":"检查日志"},
		{"pane_id":"p2","workspace_id":"w1","tab_id":"t1","agent":"omp","terminal_title_stripped":"[WIP] Fix reconnect","turn_title":"fallback"},
		{"pane_id":"p3","workspace_id":"w1","tab_id":"t1","agent":"claude","terminal_title_stripped":"⠋ Refactor auth","turn_title":"fallback"}
	]}`))
	wants := []string{
		"📡 MONIT: Monitor GitHub and Magpie Discord",
		"[WIP] Fix reconnect",
		"Refactor auth",
	}
	for i, want := range wants {
		if got := ConversationTitle(s, s.Panes[i]); got != want {
			t.Fatalf("pane %d: got %q, want %q", i, got, want)
		}
	}
	titles := SessionTitles(s, s.Tabs[0])
	if len(titles) == 0 || titles[0] != "📡 MONIT: Monitor GitHub and Magpie Discord" {
		t.Fatalf("SessionTitles = %v", titles)
	}
}

func TestSnoozedExcludedFromAttentionAndAlerts(t *testing.T) {
	future := time.Now().Add(30 * time.Minute).UnixMilli()
	past := time.Now().Add(-time.Minute).UnixMilli()
	s := Snapshot{
		Workspaces: []Workspace{{ID: "w1", Label: "alma"}},
		Tabs: []Tab{
			{ID: "t1", WorkspaceID: "w1", Number: 1, Label: "snoozed"},
			{ID: "t2", WorkspaceID: "w1", Number: 2, Label: "active"},
			{ID: "t3", WorkspaceID: "w1", Number: 3, Label: "expired"},
		},
		Panes: []Pane{
			{
				ID: "p1", WorkspaceID: "w1", TabID: "t1", Agent: "codex",
				AgentStatus: StatusBlocked, BlockedKind: "usage_limit",
				ScheduledResume: &PaneScheduledResume{SendAt: future, Text: "Continue", Auto: true, Reason: "usage_limit"},
			},
			{
				ID: "p2", WorkspaceID: "w1", TabID: "t2", Agent: "claude",
				AgentStatus: StatusBlocked, BlockedKind: "ask",
			},
			{
				ID: "p3", WorkspaceID: "w1", TabID: "t3", Agent: "codex",
				AgentStatus: StatusBlocked, BlockedKind: "usage_limit",
				ScheduledResume: &PaneScheduledResume{SendAt: past, Text: "Continue", Reason: "usage_limit"},
			},
		},
	}

	if got := NeedsYou(s); len(got) != 2 || got[0].ID == "p1" || got[1].ID == "p1" {
		t.Fatalf("NeedsYou should exclude snoozed p1, got %+v", got)
	}
	if got := AttentionCount(s, nil); got != 2 {
		t.Fatalf("AttentionCount = %d, want 2 (excluding snoozed p1)", got)
	}
	before := map[string]AgentStatus{"p1": StatusWorking, "p2": StatusWorking, "p3": StatusWorking}
	if got := NeedsYouBetween(before, s); len(got) != 2 || got[0].ID == "p1" || got[1].ID == "p1" {
		t.Fatalf("NeedsYouBetween should exclude snoozed p1, got %+v", got)
	}
}

// A turn named after a paste placeholder (`alma herdr new` wraps a long task
// in `<pasted_content id="…">`) is no title: the conversation is named by the
// next thing down, and a snapshot drops it as it comes in.
func TestPastePlaceholderTitlesFallThrough(t *testing.T) {
	for _, s := range []string{`<pasted content id="bb30"`, `<pasted_content id="bb30">`, `</pasted_content id="bb30">`, `<\pasted_content id="bb30">`, "[Pasted text #2 +31 lines]", " <PASTED_CONTENT> "} {
		if !IsPastePlaceholder(s) {
			t.Errorf("%q is a paste placeholder", s)
		}
	}
	for _, s := range []string{"房间聊天 DeepSeek reasoning_content 报错", "herdr 卡片标题显示 <pasted content> 占位符", "Fix pasted content parsing", ""} {
		if IsPastePlaceholder(s) {
			t.Errorf("%q is not a paste placeholder", s)
		}
	}
	if got := conversationTitle("3", 3, true, "", "claude", `<pasted content id="bb30"`, "Claude"); got != "Tab 3" {
		t.Errorf("placeholder turn: %q, want Tab 3", got)
	}
	if got := conversationTitle("房间聊天", 3, true, "", "", `<pasted content id="bb30"`, "Claude"); got != "房间聊天" {
		t.Errorf("--title tab: %q", got)
	}
	snap := ParseSnapshot(map[string]any{"panes": []any{map[string]any{"pane_id": "w1:p1", "workspace_id": "w1", "tab_id": "w1:t1", "turn_title": `<pasted content id="bb30"`}}})
	if len(snap.Panes) != 1 || snap.Panes[0].TurnTitle != "" {
		t.Errorf("snapshot kept the placeholder turn: %+v", snap.Panes)
	}
}
