package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

// A Node-less turn (the idle driver's: a plain send since G24) has no Node
// to answer /turn/compact or to take the overhead_remembered frame. Its
// mid-turn compaction must still compact: before, a step whose fixed
// overhead had moved (Read or a ToolSearch tool activated) or whose summary
// model was not the turn's asked Node, nothing answered, and the context
// grew past the window unchecked (X: @xueruiok, 170% and 300%).

// downNodeBridge is the bridge with no Node process behind it.
type downNodeBridge struct {
	noNodeBridge
	mu       sync.Mutex
	compacts int
}

func (b *downNodeBridge) TurnCompact(context.Context, nodebridge.TurnCompactRequest) (*nodebridge.TurnCompactResponse, error) {
	b.mu.Lock()
	b.compacts++
	b.mu.Unlock()
	return nil, errors.New("nodebridge: Node server is not running")
}

// downNodeHub is the threads hub with no Node on its upstream socket.
type downNodeHub struct {
	mu     sync.Mutex
	types  []string
	pushes int
}

func (h *downNodeHub) Broadcast(_ context.Context, typ string, _ any, _ []string) error {
	h.mu.Lock()
	h.types = append(h.types, typ)
	h.mu.Unlock()
	return nil
}
func (h *downNodeHub) Fence(context.Context) error { return nil }
func (h *downNodeHub) PushFrame(context.Context, []byte) error {
	h.mu.Lock()
	h.pushes++
	h.mu.Unlock()
	return errors.New("threads: upstream down")
}

var nodeLessOverheadTools = [][]any{{"Bash", 400.0, 0.0}, {"Grep", 300.0, 0.0}, {"Read", 200.0, 0.0}}

func nodeLessCompactTurn(t *testing.T, mut func(*nodebridge.TurnPrepareResponse)) (*turn, *downNodeBridge, *downNodeHub, *[]float64) {
	t.Helper()
	cw, outLimit := 100_000.0, 8_000.0
	tools := nodeLessOverheadTools
	initial := []string{"Bash", "Grep"}
	rem := newOverheadModel(&nodebridge.CompactOverhead{SystemPromptTokens: 1200, Tools: &tools}).tokens(initial)
	p := &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th", ProviderID: "p", ModelID: "m", NodeLess: true,
		AutoCompactSettings: json.RawMessage(`{"enabled":true,"threshold":50,"keepRecentMessages":4}`),
		ContextWindow:       &cw, CompactOutputLimit: &outLimit, HasSummaryModel: true, CompactSummaryInGo: true,
		CompactOverhead:    &nodebridge.CompactOverhead{SystemPromptTokens: 1200, Remembered: &rem, Tools: &tools},
		InitialActiveTools: &initial, CompactionArchive: &nodebridge.CompactionArchive{}}
	if mut != nil {
		mut(p)
	}
	b := &downNodeBridge{noNodeBridge: noNodeBridge{t}}
	hub := &downNodeHub{}
	var remembered []float64
	r := &Runner{Bridge: b, Threads: hub,
		RememberOverhead: func(_ context.Context, threadID string, tokens float64) error {
			remembered = append(remembered, tokens)
			return nil
		},
		Model: func(*nodebridge.TurnPrepareResponse, providerutils.FetchFunc) (provider.LanguageModel, error) {
			return &summaryModel{replies: []summaryReply{{text: "## Summary\nturn model summary", finish: "stop"}}}, nil
		},
		UsageTracking: func(m provider.LanguageModel, _, _ string, _ *string) provider.LanguageModel { return m },
		Fetch:         http.DefaultClient.Do,
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &turn{r: r, p: p, ctx: ctx, cancel: cancel, storageID: "th--a"}, b, hub, &remembered
}

// longToolLoop is a turn's messages: a long run of tool calls after the user's ask.
func longToolLoop() []ai.ModelMessage {
	msgs := []ai.ModelMessage{{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "Refactor the parser and keep the tests green."}}}}
	for i := range 12 {
		msgs = append(msgs,
			ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "text", Text: fmt.Sprintf("Step %d: reading more of the parser. %s", i, strings.Repeat("analysis ", 300))}}},
			ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: fmt.Sprintf("continue %d %s", i, strings.Repeat("output ", 300))}}})
	}
	return msgs
}

// overWindowStep is a step whose previous request measured 85% of the window (threshold 50%).
func overWindowStep(n int) ai.PrepareStepOptions {
	in := 85_000
	return ai.PrepareStepOptions{StepNumber: n, Steps: []*ai.StepResult{{Usage: ai.Usage{InputTokens: &in}}}}
}

// TestNodeLessCompactionWithoutArchive: a turn whose prepare names no place
// for the archive still compacts; it only keeps no archive.
func TestNodeLessCompactionWithoutArchive(t *testing.T) {
	for name, a := range map[string]*nodebridge.CompactionArchive{"none": nil, "no root": {Enabled: true}} {
		t.Run(name, func(t *testing.T) {
			tt, b, _, _ := nodeLessCompactTurn(t, func(p *nodebridge.TurnPrepareResponse) { p.CompactionArchive = a })
			c := tt.newCompaction(nil, nil)
			if c.apply == nil {
				t.Fatal("the turn has no apply")
			}
			c.startCall()
			out, _ := c.step(tt.ctx, overWindowStep(3), longToolLoop(), []string{"Bash", "Grep"}, func() {})
			if out == nil || b.compacts != 0 {
				t.Fatalf("not compacted in Go (Node calls %d)", b.compacts)
			}
		})
	}
}

// TestNodeLessCompactionOverheadMoved: Read was activated mid-turn, so the
// fixed overhead moved and the step remembers it. The thread row takes it;
// the frame no Node receives does not stop the compaction.
func TestNodeLessCompactionOverheadMoved(t *testing.T) {
	tt, b, hub, remembered := nodeLessCompactTurn(t, nil)
	c := tt.newCompaction(nil, nil)
	c.startCall()
	widened := []string{"Bash", "Grep", "Read"}
	out, _ := c.step(tt.ctx, overWindowStep(3), longToolLoop(), widened, func() {})
	if out == nil {
		t.Fatalf("the step over the threshold was not compacted (Node calls %d, frames %d, broadcasts %v)", b.compacts, hub.pushes, hub.types)
	}
	if b.compacts != 0 {
		t.Fatalf("%d /turn/compact calls for a Node-less turn", b.compacts)
	}
	want := c.overhead.tokens(widened)
	if len(*remembered) != 1 || (*remembered)[0] != want {
		t.Fatalf("remembered %v, want [%v]", *remembered, want)
	}
	if !slices.Contains(hub.types, "context_compacted") || !slices.Contains(hub.types, "context_usage_update") {
		t.Fatalf("broadcasts %v", hub.types)
	}
	// Step 4 reports the converged post-compaction usage (< 50k trigger),
	// clearing the convergence verification gate before context grows again.
	convergedIn := 20_000
	c.step(tt.ctx, ai.PrepareStepOptions{StepNumber: 4, Steps: []*ai.StepResult{{Usage: ai.Usage{InputTokens: &convergedIn}}}}, longToolLoop(), widened, func() {})
	// The overhead stays remembered: two steps on, nothing is written again.
	if out, _ = c.step(tt.ctx, overWindowStep(5), longToolLoop(), widened, func() {}); out == nil {
		t.Fatal("the next step over the threshold was not compacted")
	}
	if len(*remembered) != 1 || b.compacts != 0 {
		t.Fatalf("remembered %v, Node calls %d", *remembered, b.compacts)
	}
}

func TestNodeLessToolHandoffPricesFullHistory(t *testing.T) {
	tt, b, _, _ := nodeLessCompactTurn(t, nil)
	c := tt.newCompaction(nil, nil)
	c.startCall()
	opts := ai.PrepareStepOptions{StepNumber: 3, Steps: []*ai.StepResult{cachedToolHandoffStep()}}
	msgs := append(longToolLoop(), ai.UserMessage(strings.Repeat("large result ", 20000)))
	out, _ := c.step(tt.ctx, opts, msgs, nil, func() {})
	if out == nil || b.compacts != 0 {
		t.Fatalf("expected local compaction, got %d messages and %d bridge calls", len(out), b.compacts)
	}
}

// TestNodeLessCompactionSummaryModel: settings.chat.autoCompact.summaryModel
// is not the turn's model. The summary is made on it (presendInGo's summary
// model), not asked of Node.
func TestNodeLessCompactionSummaryModel(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"cheap","choices":[{"index":0,"delta":{"role":"assistant","content":"## Summary\nsummary by the summary model"},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"cheap","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table "providers" ("id" text primary key, "name" text, "api_key" text, "base_url" text, "custom_headers" text, "use_max_completion_tokens" integer, "is_response_api" integer, "api_format" text, "available_models" text)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into "providers" ("id","name","api_key","base_url") values (?,?,?,?)`, "sp", "Summary", "k", srv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}

	tt, b, hub, _ := nodeLessCompactTurn(t, func(p *nodebridge.TurnPrepareResponse) { p.CompactSummaryInGo = false })
	tt.r.DB = func() *sql.DB { return db }
	tt.r.Model = func(*nodebridge.TurnPrepareResponse, providerutils.FetchFunc) (provider.LanguageModel, error) {
		t.Error("the turn's model made the summary")
		return nil, errors.New("not the summary model")
	}
	tt.keepSummaryModel(json.RawMessage(`{"decide":{},"summary":{"providerId":"sp","modelId":"cheap","provider":{"id":"sp","type":"custom","enabled":true,"hasCustomHeaders":false}},"archive":{"root":"","enabled":false},"model":"p:m"}`))
	c := tt.newCompaction(nil, nil)
	c.startCall()
	out, _ := c.step(tt.ctx, overWindowStep(3), longToolLoop(), []string{"Bash", "Grep"}, func() {})
	if out == nil {
		t.Fatalf("the step over the threshold was not compacted (Node calls %d, broadcasts %v)", b.compacts, hub.types)
	}
	if b.compacts != 0 {
		t.Fatalf("%d /turn/compact calls for a Node-less turn", b.compacts)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) == 0 || !strings.Contains(bodies[0], `"model":"cheap"`) {
		t.Fatalf("summary requests %v", bodies)
	}
	found := false
	for _, m := range out {
		found = found || strings.Contains(m.Content, "summary by the summary model")
		for _, p := range m.Parts {
			found = found || strings.Contains(p.Text, "summary by the summary model")
		}
	}
	if !found {
		t.Fatalf("none of the %d compacted messages carries the summary", len(out))
	}
}

// TestNodeLessCompactionSummarizerGate: no summary model kept, no summary.
func TestNodeLessCompactionSummarizerGate(t *testing.T) {
	tt, _, _, _ := nodeLessCompactTurn(t, func(p *nodebridge.TurnPrepareResponse) { p.CompactSummaryInGo = false })
	if tt.compactionSummarizer(nil) != nil {
		t.Fatal("a summarizer with no summary model")
	}
	tt.keepSummaryModel(json.RawMessage(`{"summary":{"providerId":"sp","modelId":"cheap","provider":{"id":"sp","type":"custom","enabled":true}}}`))
	if tt.compactionSummarizer(nil) == nil {
		t.Fatal("no summarizer for the kept summary model")
	}
	tt.p.NodeLess = false // Node holds the turn: Node makes the call
	if tt.compactionSummarizer(nil) != nil {
		t.Fatal("a Node-held turn's summary model is Node's")
	}
}

// TestNodeLessMidTurnCompactionPersistsEarlierTurns reproduces the Discord
// infinite auto-compaction loop: on a Node-less Go turn, mid-turn compaction
// summarizes earlier turns (split=false, apply.Persist != nil). It must
// persist the marks + indicator (with liveTurnMessageId) in SQLite and run
// PresendPersisted so the next turn starts from the summary + post-compaction
// usage instead of re-sending all uncompacted messages and re-compacting.
func TestNodeLessMidTurnCompactionPersistsEarlierTurns(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "compact.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, metadata TEXT, updated_at TEXT);
		CREATE TABLE chat_messages (
			id TEXT PRIMARY KEY, thread_id TEXT, parent_id TEXT, slot_id TEXT, depth INTEGER,
			parent_tool_call_id TEXT, message TEXT, timestamp TEXT, metadata TEXT, created_at TEXT, updated_at TEXT
		);
	`); err != nil {
		t.Fatal(err)
	}

	// Build 12 earlier turns (24 UI messages) + current user turn (u12) + live streaming bubble (live-a).
	var activePath []string
	var uiMsgs []any
	var modelMsgs []ai.ModelMessage
	for i := range 12 {
		uid := fmt.Sprintf("u%d", i)
		aid := fmt.Sprintf("a%d", i)
		uText := fmt.Sprintf("User turn %d: %s", i, strings.Repeat("question ", 250))
		aText := fmt.Sprintf("Assistant turn %d: %s", i, strings.Repeat("analysis ", 250))
		uMsg := fmt.Sprintf(`{"id":%q,"role":"user","parts":[{"type":"text","text":%q}]}`, uid, uText)
		aMsg := fmt.Sprintf(`{"id":%q,"role":"assistant","parts":[{"type":"text","text":%q}]}`, aid, aText)
		tsU := fmt.Sprintf("2026-12-16T00:%02d:01.000Z", i)
		tsA := fmt.Sprintf("2026-12-16T00:%02d:02.000Z", i)
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			"th--"+uid, "th", "th--"+uid, i*2, uMsg, tsU, `{}`, tsU, tsU); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			"th--"+aid, "th", "th--"+aid, i*2+1, aMsg, tsA, `{}`, tsA, tsA); err != nil {
			t.Fatal(err)
		}
		activePath = append(activePath, "th--"+uid, "th--"+aid)
		uv, _ := jsonx.Parse([]byte(uMsg))
		av, _ := jsonx.Parse([]byte(aMsg))
		uiMsgs = append(uiMsgs, uv, av)
		modelMsgs = append(modelMsgs,
			ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: uText}}},
			ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "text", Text: aText}}},
		)
	}
	// Current turn user message + live streaming assistant bubble on activePath.
	curUMsg := `{"id":"u12","role":"user","parts":[{"type":"text","text":"Fix the parser bug."}]}`
	liveAMsg := `{"id":"live-a","role":"assistant","parts":[{"type":"step-start"},{"type":"text","text":"Working on it."}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		"th--u12", "th", "th--u12", 24, curUMsg, "2026-12-16T00:12:01.000Z", `{}`, "2026-12-16T00:12:01.000Z", "2026-12-16T00:12:01.000Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		"th--live-a", "th", "th--live-a", 25, liveAMsg, "2026-12-16T00:12:02.000Z", `{}`, "2026-12-16T00:12:02.000Z", "2026-12-16T00:12:02.000Z"); err != nil {
		t.Fatal(err)
	}
	// Off-path row must never be marked.
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		"th--off", "th", "th--off", 1, `{"id":"off","role":"user","parts":[{"type":"text","text":"branch"}]}`, "2026-12-16T00:00:05.000Z", `{}`, "2026-12-16T00:00:05.000Z", "2026-12-16T00:00:05.000Z"); err != nil {
		t.Fatal(err)
	}
	activePath = append(activePath, "th--u12", "th--live-a")
	curUV, _ := jsonx.Parse([]byte(curUMsg))
	uiMsgs = append(uiMsgs, curUV)
	modelMsgs = append(modelMsgs, ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "Fix the parser bug."}}})

	pathJSON, _ := json.Marshal(map[string]any{"activePath": activePath})
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, updated_at) VALUES ('th', 'T', ?, '2026-12-16T00:12:02.000Z')`, string(pathJSON)); err != nil {
		t.Fatal(err)
	}

	rawModelMsgs, _ := json.Marshal(modelMsgs)
	rawUIMsgs := jsonx.Marshal(uiMsgs)

	tt, b, hub, _ := nodeLessCompactTurn(t, func(p *nodebridge.TurnPrepareResponse) {
		p.ModelMessages = rawModelMsgs
		p.UIMessagesForCompaction = rawUIMsgs
	})
	tt.storageID = "th--live-a"
	tt.r.DB = func() *sql.DB { return db }

	type persistedBody struct {
		ThreadID string `json:"threadId"`
		Marks    []struct {
			ID    string          `json:"id"`
			Patch json.RawMessage `json:"patch"`
		} `json:"marks"`
		Indicator struct {
			ThreadID           string `json:"threadId"`
			AppendToActivePath bool   `json:"appendToActivePath"`
			Row                struct {
				ID       string `json:"id"`
				Message  string `json:"message"`
				Metadata string `json:"metadata"`
			} `json:"row"`
		} `json:"indicator"`
	}
	var gotBody persistedBody
	persistCalls := 0
	tt.r.PersistCompaction = func(_ context.Context, d *sql.DB, raw []byte) ([]string, error) {
		persistCalls++
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			return nil, err
		}
		// Apply marks and indicator to SQLite just as threadshttp.PersistCompactionBody does.
		for _, m := range gotBody.Marks {
			if _, err := d.Exec(`UPDATE chat_messages SET metadata = ? WHERE id = ?`, string(m.Patch), m.ID); err != nil {
				return nil, err
			}
		}
		if _, err := d.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			gotBody.Indicator.Row.ID, "th", gotBody.Indicator.Row.ID, 0, gotBody.Indicator.Row.Message,
			"2026-12-16T00:12:03.000Z", gotBody.Indicator.Row.Metadata, "2026-12-16T00:12:03.000Z", "2026-12-16T00:12:03.000Z"); err != nil {
			return nil, err
		}
		activePath = append(activePath, gotBody.Indicator.Row.ID)
		pJSON, _ := json.Marshal(map[string]any{"activePath": activePath})
		if _, err := d.Exec(`UPDATE chat_threads SET metadata = ? WHERE id = 'th'`, string(pJSON)); err != nil {
			return nil, err
		}
		return []string{"th--u0"}, nil
	}
	var presendIndicator string
	var presendCompacted, presendClues []string
	tt.r.PresendPersisted = func(_ context.Context, threadID, indicatorID string, compacted, clues []string) {
		if threadID != "th" {
			t.Errorf("PresendPersisted threadID = %q, want th", threadID)
		}
		presendIndicator = indicatorID
		presendCompacted = append([]string(nil), compacted...)
		presendClues = append([]string(nil), clues...)
	}

	c := tt.newCompaction(nil, nil)
	c.startCall()
	// Step 1 adds the current turn's first assistant tool step on top of history.
	stepMsgs := append(append([]ai.ModelMessage(nil), modelMsgs...),
		ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "text", Text: "Checking the parser files."}}},
		ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "Tool result: ok"}}},
	)
	out, _ := c.step(tt.ctx, overWindowStep(1), stepMsgs, []string{"Bash", "Grep"}, func() {})
	if out == nil {
		t.Fatalf("expected mid-turn compaction to run (Node calls %d, broadcasts %v)", b.compacts, hub.types)
	}
	if b.compacts != 0 {
		t.Fatalf("expected 0 Node bridge calls, got %d", b.compacts)
	}
	if c.liveCompaction() != nil {
		t.Fatalf("expected non-split earlier-turns compaction (liveCompaction == nil), got %s", c.liveCompaction())
	}
	if persistCalls != 1 {
		t.Fatalf("expected PersistCompaction to be called once, got %d", persistCalls)
	}
	if len(gotBody.Marks) == 0 {
		t.Fatal("expected earlier active-path messages to be marked compacted")
	}
	if !gotBody.Indicator.AppendToActivePath || !strings.HasPrefix(gotBody.Indicator.Row.ID, "th--compaction-") {
		t.Fatalf("unexpected indicator row: %+v", gotBody.Indicator)
	}
	var indMeta map[string]any
	if err := json.Unmarshal([]byte(gotBody.Indicator.Row.Metadata), &indMeta); err != nil {
		t.Fatalf("bad indicator metadata: %v", err)
	}
	if indMeta["isCompactionIndicator"] != true {
		t.Fatalf("indicator missing isCompactionIndicator: %v", indMeta)
	}
	if indMeta["liveTurnMessageId"] != "th--live-a" {
		t.Fatalf("indicator liveTurnMessageId = %v, want th--live-a", indMeta["liveTurnMessageId"])
	}
	if summary, _ := indMeta["compactionSummary"].(string); !strings.Contains(summary, "turn model summary") {
		t.Fatalf("indicator compactionSummary = %q", summary)
	}
	if presendIndicator != gotBody.Indicator.Row.ID || len(presendCompacted) != len(gotBody.Marks) || !slices.Equal(presendClues, []string{"th--u0"}) {
		t.Fatalf("PresendPersisted got (%q, %d ids, %v), want (%q, %d ids, [th--u0])",
			presendIndicator, len(presendCompacted), presendClues, gotBody.Indicator.Row.ID, len(gotBody.Marks))
	}
	// Verify off-path row was NOT marked compacted.
	var offMeta string
	if err := db.QueryRow(`SELECT metadata FROM chat_messages WHERE id = 'th--off'`).Scan(&offMeta); err != nil {
		t.Fatal(err)
	}
	if offMeta != `{}` {
		t.Fatalf("off-path row was modified: %s", offMeta)
	}

	// Simulate turn end (post-compaction usage ~16% of 100k = 16,000) and next turn's short user message.
	if _, err := db.Exec(`UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":15500,"outputTokens":500}}' WHERE id = 'th--live-a'`); err != nil {
		t.Fatal(err)
	}
	nextUMsg := `{"id":"u13","role":"user","parts":[{"type":"text","text":"Thanks, next step please."}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		"th--u13", "th", "th--u13", 27, nextUMsg, "2026-12-16T00:13:00.000Z", `{}`, "2026-12-16T00:13:00.000Z", "2026-12-16T00:13:00.000Z"); err != nil {
		t.Fatal(err)
	}
	activePath = append(activePath, "th--u13")

	// Reconstruct next turn's rows + effective messages from SQLite as turnprep/buildEffectiveMessages does.
	var decideRows []any
	var nextEffective []any
	summarySlot := -1
	for _, id := range activePath {
		var msgText, metaText string
		if err := db.QueryRow(`SELECT message, metadata FROM chat_messages WHERE id = ?`, id).Scan(&msgText, &metaText); err != nil {
			t.Fatal(err)
		}
		mv, _ := jsonx.Parse([]byte(msgText))
		mtv, _ := jsonx.Parse([]byte(metaText))
		mo, _ := jsonx.AsObject(mv)
		mto, _ := jsonx.AsObject(mtv)
		rowObj := jsonx.NewObject()
		rowObj.Set("id", id)
		rowObj.Set("uiId", mo.Val("id"))
		rowObj.Set("role", mo.Val("role"))
		rowObj.Set("metadata", mto)
		decideRows = append(decideRows, rowObj)

		if jsonx.Truthy(mto.Val("isCompacted")) {
			if summarySlot < 0 {
				summarySlot = len(nextEffective)
			}
			continue
		}
		if jsonx.Truthy(mto.Val("isCompactionIndicator")) {
			sumText, _ := mto.Val("compactionSummary").(string)
			sumMsg := uiTextMessage(mo.Val("id").(string), "user", "<context_from_earlier_conversation>\n"+sumText+"\n</context_from_earlier_conversation>")
			sumMeta := jsonx.NewObject()
			sumMeta.Set("isCompactionSummary", true)
			sumMsg.Set("metadata", sumMeta)
			slot := summarySlot
			if slot < 0 {
				slot = len(nextEffective)
			}
			nextEffective = slices.Insert(nextEffective, slot, any(sumMsg))
			summarySlot = -1
			continue
		}
		nextEffective = append(nextEffective, mv)
	}

	// Already-compacted early messages must be excluded from the next turn's effective messages.
	if len(nextEffective) >= len(uiMsgs) {
		t.Fatalf("next turn effective messages (%d) did not shrink from pre-compaction count (%d)", len(nextEffective), len(uiMsgs))
	}

	// Next turn's pre-send decision must NOT re-trigger compaction (usage ~16% << 50% threshold).
	in := jsonx.NewObject()
	in.Set("threadId", "th")
	in.Set("systemPrompt", "sys")
	in.Set("toolDefinitionTokens", 700.0)
	in.Set("fixedOverheadTokens", 1200.0)
	in.Set("contextWindow", 100_000.0)
	in.Set("threshold", 50.0)
	in.Set("configuredKeepRecentMessages", 4.0)
	in.Set("wireRatio", 1.0)
	in.Set("messages", nextEffective)
	in.Set("rows", decideRows)
	dec, err := DecideTurnStartCompaction(in)
	if err != nil {
		t.Fatalf("DecideTurnStartCompaction: %v", err)
	}
	if dec.ShouldCompact {
		t.Fatalf("next turn unexpectedly triggered compaction again (effectiveTokens=%.0f, logs=%+v)", dec.EffectiveTokens, dec.Logs)
	}
	if dec.EffectiveTokens > 25_000 {
		t.Fatalf("next turn effectiveTokens=%.0f, expected ~16k (post-compaction usage + short user message)", dec.EffectiveTokens)
	}
}

// TestActivePathPersistRowsLiveBubble verifies liveBubbleOnPath parity:
// liveTurnMessageId is set only when the bubble row exists and is on activePath.
func TestActivePathPersistRowsLiveBubble(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "path.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, metadata TEXT);
		CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, parent_tool_call_id TEXT, timestamp TEXT);
		INSERT INTO chat_threads VALUES ('t1', '{"activePath":["t1--u1","t1--a1"]}');
		INSERT INTO chat_messages VALUES ('t1--u1', 't1', NULL, '2026-12-16T00:00:01Z');
		INSERT INTO chat_messages VALUES ('t1--a1', 't1', NULL, '2026-12-16T00:00:02Z');
		INSERT INTO chat_messages VALUES ('t1--off', 't1', NULL, '2026-12-16T00:00:03Z');
	`); err != nil {
		t.Fatal(err)
	}

	rows, live, err := activePathPersistRows(context.Background(), db, "t1", "t1--a1")
	if err != nil || len(rows) != 2 || live != "t1--a1" {
		t.Fatalf("on-path bubble: rows=%d live=%q err=%v", len(rows), live, err)
	}
	_, live, err = activePathPersistRows(context.Background(), db, "t1", "t1--off")
	if err != nil || live != "" {
		t.Fatalf("off-path bubble should not set liveTurnMessageId: live=%q err=%v", live, err)
	}
	_, live, err = activePathPersistRows(context.Background(), db, "t1", "t1--missing")
	if err != nil || live != "" {
		t.Fatalf("missing bubble should not set liveTurnMessageId: live=%q err=%v", live, err)
	}
}
