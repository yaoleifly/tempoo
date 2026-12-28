package toolgroupsummary

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE tool_group_summaries (
			segment_key TEXT PRIMARY KEY,
			thread_id TEXT NOT NULL,
			message_id TEXT NOT NULL,
			tool_signature TEXT,
			summaries TEXT NOT NULL,
			model TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE chat_messages (
			id TEXT PRIMARY KEY,
			thread_id TEXT NOT NULL,
			message TEXT NOT NULL
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestSegmentKeyDeterministic(t *testing.T) {
	k1 := SegmentKey("herdr", []string{"agy:1:0", "agy:2:0"})
	k2 := SegmentKey("herdr", []string{" agy:1:0 ", "", "agy:2:0"})
	if k1 != "herdr:e43acf8b7131a4a5" {
		t.Fatalf("unexpected herdr vector: %q", k1)
	}
	if k1 != k2 {
		t.Fatalf("keys mismatch: %q vs %q", k1, k2)
	}
	if got := SegmentKey("alma", []string{"call-1", "call-2"}); got != "alma:2ed1c6d10b2a82e1" {
		t.Fatalf("unexpected alma vector: %q", got)
	}
	if !strings.HasPrefix(k1, "herdr:") || len(k1) != len("herdr:")+16 {
		t.Fatalf("unexpected format: %q", k1)
	}
	if k3 := SegmentKey("alma", []string{"agy:1:0", "agy:2:0"}); k3 == k1 || !strings.HasPrefix(k3, "alma:") {
		t.Fatalf("scope did not isolate key: %q", k3)
	}
	if got := SegmentKey("herdr", nil); got != "" {
		t.Fatalf("expected empty key, got %q", got)
	}
}

func TestNormalizeToolName(t *testing.T) {
	cases := map[string]string{
		"mcp_tools_bash":          "Bash",
		"mcp_tools_read":          "Read",
		"mcp_tools_edit":          "Edit",
		"mcp_tools_write":         "Write",
		"mcp_tools_codemode":      "Codemode",
		"default_api:run_command": "Bash",
		"default_api:read_file":   "Read",
		"mcp__magpie__search":     "magpie/search",
		"grep_search":             "Grep",
		"find_by_name":            "Glob",
		"read_url_content":        "WebFetch",
	}
	for in, want := range cases {
		if got := NormalizeToolName(in); got != want {
			t.Errorf("NormalizeToolName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanSummary(t *testing.T) {
	raw := "```json\n{\"en\": \"\\\"Inspect **step folding** logic.\\\"\", \"zh\": \"标题：排查折叠行分组逻辑。\", \"ja\": \"折りたたみ表示のロジックを確認\"}\n```"
	got := CleanSummary(raw)
	if got == nil {
		t.Fatal("expected parsed summary")
	}
	if got.En != "Inspect step folding logic" {
		t.Fatalf("en = %q", got.En)
	}
	if got.Zh != "排查折叠行分组逻辑" {
		t.Fatalf("zh = %q", got.Zh)
	}
	if got.Ja != "折りたたみ表示のロジックを確認" {
		t.Fatalf("ja = %q", got.Ja)
	}
	if got.Ru != got.En {
		t.Fatalf("ru fallback = %q, want %q", got.Ru, got.En)
	}
	if got.Ko != got.En {
		t.Fatalf("ko fallback = %q, want %q", got.Ko, got.En)
	}
	if ko := CleanSummary(`{"en":"Inspect git history","ko":"커밋 기록 확인."}`); ko == nil || ko.Object().Val("ko") != "커밋 기록 확인" {
		t.Fatalf("ko = %+v", ko)
	}

	// Generic filler must be rejected.
	if filler := CleanSummary(`{"en": "1 other step", "zh": "工具调用"}`); filler != nil {
		t.Fatalf("expected nil for filler, got %+v", filler)
	}
}

func TestHerdrBatchPersistReuseAndBroadcast(t *testing.T) {
	db := openTestDB(t)
	var calls atomic.Int32
	var mu sync.Mutex
	var events []string

	svc := &Service{
		DB: func() *sql.DB { return db },
		Generate: func(ctx context.Context, system, prompt string) (string, string, error) {
			calls.Add(1)
			return `{"en":"Inspect git history and step grouping","zh":"排查提交历史与步骤分组","ja":"履歴とステップ分類を確認","ru":"Проверить историю git и группировку шагов"}`, "openai:gpt-mini", nil
		},
		OnHerdrSummary: func(paneID, sessionID, segmentKey string, summaries *SummaryText) {
			mu.Lock()
			events = append(events, paneID+"|"+sessionID+"|"+segmentKey+"|"+summaries.Zh)
			mu.Unlock()
		},
	}

	key := SegmentKey("herdr", []string{"agy:10:0", "agy:11:0"})
	groups := []HerdrGroupReq{{
		SegmentKey:  key,
		FirstItemID: "agy:10:thinking",
		Tools: []ToolCall{
			{ID: "agy:10:0", Name: "mcp_tools_bash", Summary: "Git status check", Arg: "git status"},
			{ID: "agy:11:0", Name: "mcp_tools_codemode", Summary: "Inspect step grouping"},
		},
		Thinking: []string{"Let's check why 1 other step shows up."},
	}}

	// First call: cache miss → returns immediately with pending, generates asynchronously.
	found, pending, err := svc.ResolveHerdrBatch(context.Background(), "w1:p1", "s1", groups, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 || len(pending) != 1 || pending[0] != key {
		t.Fatalf("first resolve = found:%v pending:%v", found, pending)
	}
	if !svc.WaitIdle(5 * time.Second) {
		t.Fatal("timed out waiting for worker")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	mu.Lock()
	if len(events) != 1 || !strings.Contains(events[0], "排查提交历史与步骤分组") {
		t.Fatalf("events = %v", events)
	}
	mu.Unlock()

	// Second call (including after a fresh Service / app restart): instant cache hit, 0 LLM calls.
	svc2 := &Service{
		DB: func() *sql.DB { return db },
		Generate: func(ctx context.Context, system, prompt string) (string, string, error) {
			calls.Add(1)
			return "", "", errors.New("must not be called on cache hit")
		},
	}
	found2, pending2, err := svc2.ResolveHerdrBatch(context.Background(), "w1:p1", "s1", groups, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending2) != 0 || found2[key] == nil || found2[key].Zh != "排查提交历史与步骤分组" {
		t.Fatalf("second resolve = found:%+v pending:%v", found2, pending2)
	}
	if calls.Load() != 1 {
		t.Fatalf("unexpected extra model call: %d", calls.Load())
	}
}

func TestCircuitBreakerAndCooldown(t *testing.T) {
	db := openTestDB(t)
	var calls atomic.Int32
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)

	svc := &Service{
		DB:          func() *sql.DB { return db },
		Concurrency: 1,
		Now:         func() time.Time { return now },
		Generate: func(ctx context.Context, system, prompt string) (string, string, error) {
			calls.Add(1)
			return "", "", errors.New("429 rate limited")
		},
	}

	var groups []HerdrGroupReq
	for i := 0; i < 6; i++ {
		id := "t" + string(rune('a'+i))
		groups = append(groups, HerdrGroupReq{
			SegmentKey: SegmentKey("herdr", []string{id}),
			Tools:      []ToolCall{{ID: id, Name: "Bash", Arg: "ls"}},
		})
	}
	// Enqueue 3 failures -> trips circuit breaker.
	for i := 0; i < breakerThreshold; i++ {
		svc.Enqueue(GroupInput{
			Scope:      "herdr",
			SegmentKey: groups[i].SegmentKey,
			Tools:      groups[i].Tools,
		})
		if !svc.WaitIdle(5 * time.Second) {
			t.Fatal("timeout")
		}
	}
	if calls.Load() != breakerThreshold {
		t.Fatalf("calls = %d, want %d", calls.Load(), breakerThreshold)
	}
	// While breaker is open, ResolveHerdrBatch must not enqueue anything.
	_, pending, err := svc.ResolveHerdrBatch(context.Background(), "p1", "s1", groups[breakerThreshold:], true)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected breaker pause, got pending=%v err=%v", pending, err)
	}
	// Even after breaker expires, the earlier failed key stays cooled down for failCooldown.
	now = now.Add(breakerPause + time.Second)
	if svc.Enqueue(GroupInput{Scope: "herdr", SegmentKey: groups[0].SegmentKey, Tools: groups[0].Tools}) {
		t.Fatal("expected failed key to remain in cooldown")
	}
}

func TestAlmaEnqueueMessageAndHTTPRoutes(t *testing.T) {
	db := openTestDB(t)
	msgJSON := `{
		"role": "assistant",
		"parts": [
			{"type": "reasoning", "text": "Need to inspect routes and schema"},
			{"type": "tool-Read", "toolCallId": "tc1", "input": {"file_path": "/repo/server.go"}, "state": "output-available"},
			{"type": "tool-Bash", "toolCallId": "tc2", "input": {"command": "go test ./..."}, "state": "output-available"},
			{"type": "text", "text": "Here is what I found."},
			{"type": "tool-Task", "toolCallId": "tc-sub", "input": {"prompt": "subagent"}, "state": "output-available"},
			{"type": "reasoning", "text": "Pure thinking with no tools"},
			{"type": "text", "text": "Done."}
		]
	}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message) VALUES ('m1', 'th1', ?)`, msgJSON); err != nil {
		t.Fatal(err)
	}

	var gotPrompt, gotSession string
	var almaEvents []string
	var mu sync.Mutex
	svc := &Service{
		DB: func() *sql.DB { return db },
		Generate: func(ctx context.Context, system, prompt string) (string, string, error) {
			mu.Lock()
			gotPrompt = prompt
			gotSession = llmsession.From(ctx)
			mu.Unlock()
			return `{"en":"Read server.go and run Go tests","zh":"阅读 server.go 并运行 Go 测试","ja":"server.goを読みGoテストを実行","ru":"Прочитать server.go и запустить тесты Go"}`, "test:mini", nil
		},
		OnAlmaSummary: func(threadID, messageID, segmentKey string, summaries *SummaryText) {
			mu.Lock()
			almaEvents = append(almaEvents, threadID+"|"+messageID+"|"+segmentKey+"|"+summaries.En)
			mu.Unlock()
		},
	}

	svc.EnqueueMessage("th1", "m1")
	if !svc.WaitIdle(5 * time.Second) {
		t.Fatal("timeout waiting for EnqueueMessage")
	}
	wantKey := SegmentKey("alma", []string{"tc1", "tc2"})
	mu.Lock()
	if len(almaEvents) != 1 || !strings.Contains(almaEvents[0], wantKey) {
		t.Fatalf("almaEvents = %v, want key %s", almaEvents, wantKey)
	}
	if !strings.Contains(gotPrompt, "server.go") || !strings.Contains(gotPrompt, "Need to inspect routes") {
		t.Fatalf("prompt missing expected context: %s", gotPrompt)
	}
	// The call names its chat, for a gateway to file it there (Discord: xinmm).
	if gotSession != "th1" {
		t.Fatalf("summary call session = %q, want th1", gotSession)
	}
	mu.Unlock()

	// Verify both HTTP routes.
	reg := router.New("")
	svc.Register(reg)

	// Compatibility single route.
	o := routetest.Obj(t, reg, "POST", "/api/tool-group-summary", `{"messageId":"m1","toolCallIds":["tc1","tc2"],"segmentKey":"`+wantKey+`"}`, 200)
	sums, _ := jsonx.AsObject(o.Val("summaries"))
	if sums == nil || sums.Val("zh") != "阅读 server.go 并运行 Go 测试" {
		t.Fatalf("unexpected single response: %s", jsonx.MarshalString(o))
	}

	// Batch route returns cached summary immediately with empty pending.
	o2 := routetest.Obj(t, reg, "POST", "/api/tool-group-summary/batch", `{"threadId":"th1","segments":[{"messageId":"m1","toolCallIds":["tc1","tc2"],"segmentKey":"`+wantKey+`"}]}`, 200)
	body2 := jsonx.MarshalString(o2)
	if !strings.Contains(body2, "阅读 server.go 并运行 Go 测试") || !strings.Contains(body2, `"pending":[]`) {
		t.Fatalf("unexpected batch response: %s", body2)
	}
}
