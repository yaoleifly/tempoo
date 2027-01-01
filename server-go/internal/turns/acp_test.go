package turns

import (
	"context"
	"encoding/json"
	"iter"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// fakeACP is an ACPHost whose agent answers each prompt with the next
// script entry; deny marks a permission denial during that prompt.
type fakeACP struct {
	mu       sync.Mutex
	models   int
	prompts  []provider.Prompt
	script   []string
	deny     []bool
	denied   bool
	resets   int
	resetFn  func()
	toolsSet []string
	turnCtx  [2]string
	// fail, when set, is the prompt's error: the stream starts, then ends
	// with it as the real model does (an error part, no finish).
	fail          error
	failAfterText bool
	// compactionEnds counts the turns that asked to close the agent's
	// own compaction.
	compactionEnds int
}

type acpModel struct{ h *fakeACP }

func (m acpModel) Provider() string                                          { return "acp" }
func (m acpModel) ModelID() string                                           { return "default" }
func (m acpModel) SupportedURLs(context.Context) map[string][]*regexp.Regexp { return nil }
func (m acpModel) DoGenerate(context.Context, provider.CallOptions) (*provider.GenerateResult, error) {
	panic("not used")
}
func (m acpModel) DoStream(ctx context.Context, o provider.CallOptions) (*provider.StreamResult, error) {
	h := m.h
	h.mu.Lock()
	n := len(h.prompts)
	h.prompts = append(h.prompts, o.Prompt)
	text := h.script[min(n, len(h.script)-1)]
	if n < len(h.deny) && h.deny[n] {
		h.denied = true
	}
	tid, mid := acpsession.TurnFromContext(ctx)
	h.turnCtx = [2]string{tid, mid}
	h.mu.Unlock()
	fail := h.fail
	seq := iter.Seq[provider.StreamPart](func(yield func(provider.StreamPart) bool) {
		if fail != nil {
			parts := []provider.StreamPart{{Type: "stream-start"}}
			if h.failAfterText {
				parts = append(parts, provider.StreamPart{Type: "text-start", ID: "1"}, provider.StreamPart{Type: "text-delta", ID: "1", Delta: text})
			}
			parts = append(parts, provider.StreamPart{Type: provider.StreamError, Error: fail})
			for _, p := range parts {
				if !yield(p) {
					return
				}
			}
			return
		}
		for _, p := range []provider.StreamPart{{Type: "stream-start"}, {Type: "text-start", ID: "1"}, {Type: "text-delta", ID: "1", Delta: text},
			{Type: "text-end", ID: "1"}, {Type: "finish", FinishReason: &provider.FinishReason{Unified: "stop"}}} {
			if !yield(p) {
				return
			}
		}
	})
	return &provider.StreamResult{Stream: seq}, nil
}

func (h *fakeACP) Model(ctx context.Context, p *nodebridge.TurnPrepareResponse, tools *ai.ToolSet) (provider.LanguageModel, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.models++
	if tools != nil {
		h.toolsSet = tools.Names()
	}
	return acpModel{h}, nil
}
func (h *fakeACP) StreamDeps(onError func(error)) acpsession.StreamDeps {
	return acpsession.StreamDeps{OnError: onError, Log: func(string, ...any) {}}
}
func (h *fakeACP) Denied(string, string) bool { return false }
func (h *fakeACP) TakeDenial(string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := h.denied
	h.denied = false
	return d
}
func (h *fakeACP) ClearDenial(string) {}
func (h *fakeACP) EndCompaction(string) {
	h.mu.Lock()
	h.compactionEnds++
	h.mu.Unlock()
}
func (h *fakeACP) SetTimerReset(_ string, f func()) {
	h.mu.Lock()
	h.resetFn = f
	h.mu.Unlock()
}

// acpFakeBridge adds the continuation row to fakeBridge.
type acpFakeBridge struct {
	*fakeBridge
	conts int
}

func (b *acpFakeBridge) TurnACPContinue(_ context.Context, turnID string) (*nodebridge.TurnACPContinueResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.conts++
	return &nodebridge.TurnACPContinueResponse{MessageStorageID: "t1--ui2", UIMessageID: "ui2"}, nil
}

func runACPTurn(t *testing.T, h *fakeACP) (*acpFakeBridge, nodebridge.TurnFinishRequest) {
	t.Helper()
	b := &acpFakeBridge{fakeBridge: newFakeBridge()}
	r := &Runner{Bridge: b, Threads: &fakeThreads{}}
	r.DB = func() *sqlDB { return nil }
	r.Model = func(*nodebridge.TurnPrepareResponse, providerutils.FetchFunc) (provider.LanguageModel, error) {
		t.Fatal("an ACP turn built a provider model")
		return nil, nil
	}
	r.ACP = func() ACPHost { return h }
	b.mu.Lock()
	b.runner = r
	b.mu.Unlock()
	p := map[string]any{
		"kind": "go", "turnId": "turn1", "threadId": "t1", "messageStorageId": "t1--ui1", "uiMessageId": "ui1",
		"providerId": "acp-1", "modelId": "default", "systemPrompt": "sys",
		"modelMessages":   []any{map[string]any{"role": "user", "content": "do it"}},
		"streamTimeoutMs": 5000, "toolTimeoutMs": 5000,
		"acp": map[string]any{"config": map[string]any{"command": "fake", "cwd": "/w"}, "source": "chat"},
	}
	raw, _ := json.Marshal(p)
	r.Run(raw)
	select {
	case fin := <-b.finish:
		return b, fin
	case <-time.After(20 * time.Second):
		t.Fatal("turn did not finish")
	}
	return nil, nodebridge.TurnFinishRequest{}
}

func lastUserText(p provider.Prompt) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i].Role == "user" {
			var sb strings.Builder
			for _, c := range p[i].Content {
				sb.WriteString(c.Text)
			}
			return sb.String()
		}
	}
	return ""
}

func TestACPTurnOneStep(t *testing.T) {
	h := &fakeACP{script: []string{"done"}}
	b, fin := runACPTurn(t, h)
	if fin.Error != nil || fin.Outcome == nil || fin.Outcome.MessageStorageID != "t1--ui1" {
		t.Fatalf("finish %+v", fin)
	}
	if h.models != 1 || len(h.prompts) != 1 || b.conts != 0 {
		t.Fatalf("models=%d prompts=%d conts=%d", h.models, len(h.prompts), b.conts)
	}
	if h.turnCtx != [2]string{"t1", "t1--ui1"} {
		t.Fatalf("turn context %v", h.turnCtx)
	}
	if h.resetFn != nil {
		t.Fatal("timer reset left bound after the turn")
	}
	if h.compactionEnds != 1 {
		t.Fatalf("an open agent compaction was closed %d times at the turn's end", h.compactionEnds)
	}
}

func TestACPDenialContinuesInANewBubble(t *testing.T) {
	h := &fakeACP{script: []string{"denied", "after"}, deny: []bool{true}}
	b, fin := runACPTurn(t, h)
	if fin.Error != nil || fin.Outcome == nil {
		t.Fatalf("finish %+v", fin)
	}
	if b.conts != 1 || len(h.prompts) != 2 {
		t.Fatalf("conts=%d prompts=%d", b.conts, len(h.prompts))
	}
	if got := lastUserText(h.prompts[1]); got != "continue" {
		t.Fatalf("continuation prompt ends with %q", got)
	}
	if got := sentToRunning(h.prompts[1]); got != "continue" {
		t.Fatalf("a running session is sent %q", got)
	}
	if fin.Outcome.MessageStorageID != "t1--ui2" || fin.Outcome.UIMessageID != "ui2" {
		t.Fatalf("outcome ids %s %s", fin.Outcome.MessageStorageID, fin.Outcome.UIMessageID)
	}
	if h.turnCtx != [2]string{"t1", "t1--ui2"} {
		t.Fatalf("continuation turn context %v", h.turnCtx)
	}
}

func TestACPDenialContinuationsAreCapped(t *testing.T) {
	h := &fakeACP{script: []string{"no"}, deny: []bool{true, true, true, true, true, true}}
	b, fin := runACPTurn(t, h)
	if fin.Outcome == nil {
		t.Fatalf("finish %+v", fin)
	}
	if b.conts != maxACPDenialContinuations || len(h.prompts) != maxACPDenialContinuations+1 {
		t.Fatalf("conts=%d prompts=%d", b.conts, len(h.prompts))
	}
	for i, p := range h.prompts[1:] {
		if got := sentToRunning(p); got != "continue" {
			t.Fatalf("continuation %d: a running session is sent %q", i+1, got)
		}
	}
}

// sentToRunning is the text an agent whose session already runs is sent.
func sentToRunning(p provider.Prompt) string {
	var out []string
	for _, b := range acp.ConvertMessagesToACP(p, false) {
		s, _ := b.(*jsjson.Object).Get("text")
		out = append(out, s.(string))
	}
	return strings.Join(out, "|")
}

// An agent whose session has to start over is sent the whole list: what it
// said before the refusal is in it.
func TestACPAfterDenialKeepsWhatTheAgentSaid(t *testing.T) {
	before := []ai.ModelMessage{{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "delete it"}}}}
	got := acpAfterDenial(before, &ai.UIMessage{Parts: []ai.UIMessagePart{{Type: "text", Text: "I will delete it."}}})
	if len(before) != 1 || len(got) != 3 || got[1].Role != "assistant" || !strings.HasPrefix(got[1].Parts[0].Text, "I will delete it.\n\n") || got[2].Parts[0].Text != "continue" {
		t.Fatalf("%+v", got)
	}
	if got := acpAfterDenial(before, nil); len(got) != 3 || got[1].Parts[0].Text == "" {
		t.Fatalf("nothing said: %+v", got)
	}
}

func TestToolPausedExcept(t *testing.T) {
	parts := []ai.UIMessagePart{{Type: "text"}, {Type: "tool-Bash", ToolCallID: "c1", State: ai.ToolStateInputAvailable}}
	if !toolPausedExcept(parts, func(string) bool { return false }) {
		t.Fatal("waiting tool pauses")
	}
	if toolPausedExcept(parts, func(id string) bool { return id == "c1" }) {
		t.Fatal("denied tool must not pause the timer")
	}
}

// #885: an agent that answers the prompt with -32603 and the cause in
// data.details. The turn fails with that text, at once, instead of
// LLM_EMPTY_STREAM (retried three times, then shown as an empty reply).
func TestACPPromptErrorIsTheTurnsError(t *testing.T) {
	h := &fakeACP{script: []string{""}, fail: &acp.RequestError{Code: -32603, Message: "Internal error", Data: jsjson.Obj("details", "pty.node: cannot open shared object file")}}
	_, fin := runACPTurn(t, h)
	if fin.Error == nil || fin.Error.Message != "Internal error: pty.node: cannot open shared object file" {
		t.Fatalf("finish %+v", fin)
	}
	if len(h.prompts) != 1 {
		t.Fatalf("prompts=%d", len(h.prompts))
	}
}

func TestACPPartialReplyCarriesDisconnectToFinalizer(t *testing.T) {
	h := &fakeACP{script: []string{"partial answer"}, fail: &acp.RequestError{Code: -32603, Message: "ACP connection closed"}, failAfterText: true}
	b, fin := runACPTurn(t, h)
	if fin.Outcome == nil || fin.CapturedError == nil || fin.CapturedError.Message != "ACP connection closed" {
		t.Fatalf("partial reply lost disconnect: %+v", fin)
	}
	b.mu.Lock()
	rows, _ := json.Marshal(b.rows)
	b.mu.Unlock()
	frames := b.runner.Threads.(*fakeThreads)
	frames.mu.Lock()
	deltas, _ := json.Marshal(frames.deltas)
	frames.mu.Unlock()
	if !strings.Contains(string(rows)+string(deltas), "partial answer") {
		t.Fatal("partial reply was not streamed")
	}
	if len(h.prompts) != 1 {
		t.Fatal("disconnected ACP work was replayed")
	}
}
