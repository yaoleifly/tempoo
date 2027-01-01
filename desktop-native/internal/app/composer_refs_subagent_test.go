package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func testSubagentKinds() []api.CmpRefKind {
	return []api.CmpRefKind{
		{
			Kind:      "agent",
			Label:     "Subagent",
			Prefixes:  []string{"agent", "subagent", "sub", "a", "子代理", "子智能体", "子agent", "智能体", "サブエージェント", "エージェント", "субагент", "агент"},
			Order:     40,
			Scope:     "global",
			Available: true,
		},
		{
			Kind:      "task",
			Label:     "Task",
			Prefixes:  []string{"task", "run", "子任务", "タスク", "задача"},
			Order:     45,
			Scope:     "global",
			Available: true,
		},
		{
			Kind:      "file",
			Label:     "File",
			Prefixes:  []string{"file", "f", "path", "文件", "ファイル"},
			Order:     10,
			Scope:     "project",
			Available: true,
		},
	}
}

func TestCmpRefSubagentAnalyzeAndMaterialize(t *testing.T) {
	a := &App{draft: map[string]string{}}
	s := a.cmpRefS()
	s.kinds = testSubagentKinds()
	s.kindLabel = map[string]string{"agent": "Subagent", "task": "Task", "file": "File"}

	// @subagent:Explore, @sub:dev, @子代理：coder all resolve to kind "agent".
	for _, tc := range []struct {
		search, wantKind, wantQuery string
	}{
		{"subagent:Explore", "agent", "Explore"},
		{"sub:dev", "agent", "dev"},
		{"子代理：coder", "agent", "coder"},
		{"agent:Plan", "agent", "Plan"},
		{"task:run1", "task", "run1"},
	} {
		s.search = tc.search
		s.analyze()
		if s.kind != tc.wantKind || s.query != tc.wantQuery || s.invalid != "" {
			t.Errorf("analyze(%q) = kind=%q query=%q invalid=%q; want %q %q", tc.search, s.kind, s.query, s.invalid, tc.wantKind, tc.wantQuery)
		}
	}

	// Typing @sub without colon suggests the Subagent kind (not Task).
	s.search = "sub"
	s.analyze()
	if s.kind != "" || len(s.types) != 1 || s.types[0].Kind != "agent" {
		t.Fatalf("analyze(sub) = kind=%q types=%+v; want single agent kind", s.kind, s.types)
	}

	// Picking a subagent inserts "@Explore " and materialises to "@[Explore](alma://agent/Explore)".
	next, _, ok := a.cmpRefInsert("t1", api.CmpRefCandidate{URI: "alma://agent/Explore", Kind: "agent", Title: "Explore"}, "ask @subagent:Exp", len("ask @subagent:Exp"))
	if !ok || next != "ask @Explore " {
		t.Fatalf("cmpRefInsert = %q, %v", next, ok)
	}
	if mat := a.cmpRefMaterialize("t1", next+"find auth"); mat != "ask @[Explore](alma://agent/Explore) find auth" {
		t.Fatalf("materialize = %q", mat)
	}
}

func TestCmpRefEnterDoesNotHijackStaleQuery(t *testing.T) {
	a := &App{draft: map[string]string{}}
	s := a.cmpRefS()
	s.key = "t1"
	s.want = true
	s.p.open = true
	s.kinds = testSubagentKinds()
	s.kindLabel = map[string]string{"agent": "Subagent"}
	cand := api.CmpRefCandidate{URI: "alma://agent/Explore", Kind: "agent", Title: "Explore"}
	s.flat = []cmpRefRow{{cand: &cand}}
	s.sel = 0

	// Debounce hasn't fired yet (query != dq): Enter must NOT hijack "@hello".
	s.query, s.dq, s.loading = "hello", "", false
	if a.cmpRefKey("t1", ui.TextKey{Key: ui.KeyEnter}) {
		t.Fatal("Enter hijacked stale candidate while debounce pending")
	}

	// Search for current query still in flight (loading == true): Enter must NOT hijack.
	s.query, s.dq, s.loading = "hello", "hello", true
	if a.cmpRefKey("t1", ui.TextKey{Key: ui.KeyEnter}) {
		t.Fatal("Enter hijacked stale candidate while loading")
	}

	// Synchronous kind suggestion narrows "@sub" to "@agent:".
	s.flat = []cmpRefRow{{kind: &s.kinds[0]}}
	s.sel = 0
	gotText, caret, ok := a.cmpRefActivate("t1", s.flat[0], "@sub", 4)
	if !ok || gotText != "@agent:" || caret != len("@agent:") {
		t.Fatalf("kind suggestion activate = %q, %d, %v; want @agent:", gotText, caret, ok)
	}

	// Ordinary email address does not trigger @ picker at all.
	if _, _, ok := cmpRefRun("mail alice@example.com", false); ok {
		t.Fatal("email address should not open @ picker")
	}
}

func TestHerdrParseSlashCommandsPreservesAgentSourceAndAtNames(t *testing.T) {
	parsed := herdr.ParseSlashCommands([]any{
		map[string]any{"name": "sec:audit@v2", "description": "Audits auth", "source": "agent"},
		map[string]any{"name": "Explore", "description": "Fast search", "source": "agent"},
	})
	if len(parsed) != 2 {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed[0].Name != "sec:audit@v2" || parsed[0].Source != "agent" {
		t.Fatalf("parsed[0] = %+v", parsed[0])
	}
	if parsed[1].Name != "Explore" || parsed[1].Source != "agent" {
		t.Fatalf("parsed[1] = %+v", parsed[1])
	}
}
