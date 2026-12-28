package turns

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// fallbackRig is a retry rig whose list of fallback models is list.
func fallbackRig(t *testing.T, list ...string) *localRetryRig {
	t.Helper()
	rig := localRetryTurn(t)
	rig.tr.r.NextModel = func(_ context.Context, threadID string, tried []string) string {
		if threadID != "th" {
			t.Errorf("thread %q", threadID)
		}
		for _, m := range list {
			if !slices.Contains(tried, m) {
				return m
			}
		}
		return ""
	}
	return rig
}

// TestFallbackError: which failures another model may mend.
func TestFallbackError(t *testing.T) {
	for _, c := range []struct {
		name string
		err  nodebridge.TurnError
		kind string
		want bool
	}{
		{"key refused", nodebridge.TurnError{Message: "invalid api key", StatusCode: 401}, "", true},
		{"no credit", nodebridge.TurnError{Message: "Payment Required", StatusCode: 402}, "", true},
		{"forbidden", nodebridge.TurnError{Message: "forbidden", StatusCode: 403}, "", true},
		{"unknown model", nodebridge.TurnError{Message: "Not Found", StatusCode: 404}, "", true},
		{"usage limit", nodebridge.TurnError{Message: "You've hit your usage limit", StatusCode: 429}, "", true},
		{"long cooldown", nodebridge.TurnError{Message: "429 rate limit", StatusCode: 429, ResponseHeaders: map[string]string{"retry-after": "7200"}}, "", true},
		{"unreachable", nodebridge.TurnError{Message: "connect ECONNREFUSED 127.0.0.1:1", Code: "ECONNREFUSED"}, "", true},
		{"retries spent", nodebridge.TurnError{Message: "503 overloaded"}, "retryable", true},
		{"empty stream", nodebridge.TurnError{Message: "LLM_EMPTY_STREAM"}, "empty", true},
		{"model name in a 400", nodebridge.TurnError{Message: "The model `x-9` does not exist", StatusCode: 400}, "", true},
		{"no channel for the model", nodebridge.TurnError{Message: "No available channel for model x-9 under group default", StatusCode: 400}, "", true},
		{"bad request", nodebridge.TurnError{Message: "messages.3: tool_use ids must be unique", StatusCode: 400}, "", false},
		{"too large", nodebridge.TurnError{Message: "Request Entity Too Large", StatusCode: 413}, "", false},
		{"stop", nodebridge.TurnError{Name: "AbortError", Message: "aborted"}, "", false},
		{"own turn limit", nodebridge.TurnError{Name: turnLimitErrorName, Message: "limit"}, "", false},
	} {
		if got := fallbackError(&c.err, c.kind); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if fallbackError(nil, "retryable") {
		t.Error("no error")
	}
}

// TestFallbackRefused: a refused key hands the turn to the next model: no
// error, no end state, the half-written reply gone, fresh counts.
func TestFallbackRefused(t *testing.T) {
	rig := fallbackRig(t, "p:m", "q:n", "r:o")
	rig.tr.retryState = nodebridge.TurnRetryState{Attempt: 2, Failures: 4, TokenLimitTried: true, ThinkingRetries: 1}
	resp := rig.finish(&nodebridge.TurnError{Message: "invalid api key", StatusCode: 401})
	if resp.EndState != "" || len(resp.GenerationError) > 0 {
		t.Fatal("the turn goes on", resp)
	}
	p := rig.tr.localRetry
	if p == nil || !p.switched || p.next.Model != "q:n" || strings.Join(p.next.Tried, ",") != "p:m" || p.wait != fallbackDelay {
		t.Fatalf("plan %+v", p)
	}
	if n := p.next; n.Attempt != 0 || n.Failures != 0 || n.TokenLimitTried || n.ThinkingRetries != 0 {
		t.Fatalf("counts are the new model's: %+v", n)
	}
	if strings.Join(rig.dropped, ",") != "th|th--a" {
		t.Fatal(rig.dropped)
	}

	// The second model fails too: the third, with both behind it.
	rig2 := fallbackRig(t, "q:n", "r:o")
	rig2.tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: "q:n"}
	rig2.tr.retryState = nodebridge.TurnRetryState{Model: "q:n", Tried: []string{"p:m"}}
	rig2.finish(&nodebridge.TurnError{Message: "nope", StatusCode: 403})
	if p := rig2.tr.localRetry; p == nil || p.next.Model != "r:o" || strings.Join(p.next.Tried, ",") != "p:m,q:n" {
		t.Fatalf("plan %+v", p)
	}

	// None left: the error ends it, naming the model that failed last.
	rig3 := fallbackRig(t, "q:n")
	rig3.tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: "q:n"}
	rig3.tr.retryState = nodebridge.TurnRetryState{Model: "q:n", Tried: []string{"p:m"}}
	resp = rig3.finish(&nodebridge.TurnError{Message: "nope", StatusCode: 403})
	if rig3.tr.localRetry != nil || resp.EndState != "local:tu" || !strings.Contains(string(resp.GenerationError), `"model":"q:n"`) {
		t.Fatal(string(resp.GenerationError), rig3.tr.localRetry)
	}
}

// TestFallbackKeepsToolWork: a row with tool work stays, for the next model
// to go on from.
func TestFallbackKeepsToolWork(t *testing.T) {
	rig := fallbackRig(t, "q:n")
	rig.tr.wroteStep.Store(true)
	rig.finish(&nodebridge.TurnError{Message: "invalid api key", StatusCode: 401})
	if p := rig.tr.localRetry; p == nil || p.next.Model != "q:n" || !p.next.Progressed {
		t.Fatalf("plan %+v", p)
	}
	if len(rig.dropped) != 0 {
		t.Fatal(rig.dropped)
	}
}

// TestFallbackAfterRetries: a passing failure is retried on the same model
// first; the third in a row moves on. With no list the budget is the old one.
func TestFallbackAfterRetries(t *testing.T) {
	busy := func() *nodebridge.TurnError { return &nodebridge.TurnError{Name: "Error", Message: "503 overloaded"} }
	rig := fallbackRig(t, "q:n")
	rig.tr.retryState = nodebridge.TurnRetryState{Attempt: 1, Failures: 1}
	rig.finish(busy())
	if p := rig.tr.localRetry; p == nil || p.switched || p.next.Model != "" || p.next.Attempt != 2 {
		t.Fatalf("second failure: %+v", p)
	}
	rig = fallbackRig(t, "q:n")
	rig.tr.retryState = nodebridge.TurnRetryState{Attempt: 2, Failures: 2}
	rig.finish(busy())
	if p := rig.tr.localRetry; p == nil || !p.switched || p.next.Model != "q:n" {
		t.Fatalf("third failure: %+v", p)
	}
	// A retry on the fallback model stays on it.
	rig = fallbackRig(t, "q:n")
	rig.tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: "q:n"}
	rig.tr.retryState = nodebridge.TurnRetryState{Model: "q:n", Tried: []string{"p:m"}}
	rig.finish(busy())
	if p := rig.tr.localRetry; p == nil || p.switched || p.next.Model != "q:n" || p.next.Attempt != 1 || strings.Join(p.next.Tried, ",") != "p:m" {
		t.Fatalf("a retry on the fallback model: %+v", p)
	}
	rig = fallbackRig(t)
	rig.tr.retryState = nodebridge.TurnRetryState{Attempt: 2, Failures: 2}
	rig.finish(busy())
	if p := rig.tr.localRetry; p == nil || p.switched || p.next.Attempt != 3 {
		t.Fatalf("no list: %+v", p)
	}
	rig = fallbackRig(t, "q:n")
	rig.tr.retryState = nodebridge.TurnRetryState{Empty: 2}
	rig.finish(&nodebridge.TurnError{Name: "Error", Message: "LLM_EMPTY_STREAM"})
	if p := rig.tr.localRetry; p == nil || !p.switched || p.next.Model != "q:n" || p.next.Empty != 0 || len(rig.dropped) != 1 {
		t.Fatalf("empty replies: %+v %v", p, rig.dropped)
	}
}

// TestFallbackNot: a taken-over turn, a stop and a request that is wrong on
// any model go nowhere.
func TestFallbackNot(t *testing.T) {
	refused := &nodebridge.TurnError{Message: "invalid api key", StatusCode: 401}
	rig := fallbackRig(t, "q:n")
	rig.tr.r.GenEntry = func(string) (string, string, bool) { return genreg.OwnerGo, "newer", true }
	if rig.finish(refused); rig.tr.localRetry != nil {
		t.Fatal("taken over")
	}
	rig = fallbackRig(t, "q:n")
	rig.tr.abort()
	if rig.tr.localFallback(context.Background(), "th--a", refused, "") {
		t.Fatal("stopped")
	}
	rig = fallbackRig(t, "q:n")
	resp := rig.finish(&nodebridge.TurnError{Message: "messages.3: bad", StatusCode: 400})
	if rig.tr.localRetry != nil || len(resp.GenerationError) == 0 {
		t.Fatal("a bad request")
	}
}

// TestFallbackCaptured: an error inside the stream that no retry mends moves
// on as well, before any generation_error.
func TestFallbackCaptured(t *testing.T) {
	rig := fallbackRig(t, "q:n")
	o := &nodebridge.TurnOutcome{MessageStorageID: "th--b", TotalUsage: usageJSON(100)}
	captured := &nodebridge.TurnError{Value: []byte(`{"error":{"message":"You exceeded your current quota","code":"insufficient_quota"}}`)}
	resp, err := (localBridge{rig.tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: o, CapturedError: captured})
	if err != nil || resp.EndState != "" || len(resp.Completed) > 0 {
		t.Fatal(resp, err)
	}
	if p := rig.tr.localRetry; p == nil || p.next.Model != "q:n" {
		t.Fatalf("plan %+v", p)
	}
	if ty := rig.th.types(); strings.Contains(ty, "generation_error") || strings.Contains(ty, "generation_completed") {
		t.Fatal(ty)
	}
}

// TestFallbackContinue: the notice names the model, a model that cannot be
// prepared is passed over, and with none left the first error ends the turn.
func TestFallbackContinue(t *testing.T) {
	rig := fallbackRig(t, "q:n", "r:o")
	rig.tr.r.EndGen = func(threadID, turnID string) bool { _, ok := rig.gen.EndGoTurn(threadID, turnID); return ok }
	if _, err := rig.tr.r.DB().Exec(`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER, updated_at TEXT); INSERT INTO chat_threads VALUES ('th', 1, '')`); err != nil {
		t.Fatal(err)
	}
	rig.finish(&nodebridge.TurnError{Message: "invalid api key", StatusCode: 401})
	rig.tr.localRetry.wait = time.Millisecond
	rig.tr.r.continueLocal(rig.tr)
	if len(rig.retries) != 2 || rig.retries[0].Model != "q:n" || rig.retries[1].Model != "r:o" || strings.Join(rig.retries[1].Tried, ",") != "p:m,q:n" {
		t.Fatalf("%+v", rig.retries)
	}
	var notice, last string
	for _, s := range rig.th.sent {
		switch s.typ {
		case "generation_retry":
			notice = s.data
		case "generation_error":
			last = s.data
		}
	}
	if !strings.Contains(notice, `"model":"q:n"`) || !strings.Contains(notice, "invalid api key") {
		t.Fatal(notice)
	}
	if !strings.Contains(last, "invalid api key") {
		t.Fatal(last)
	}
}

// TestFallbackAgent: an agent's failure comes in its own words and without a
// status, and hands the turn over all the same; a stop and the person's own
// turn limit do not.
func TestFallbackAgent(t *testing.T) {
	for _, msg := range []string{
		"Authentication required",
		"Internal error: the agent fell over",
		"ACP connection closed",
		`"/opt/agent" could not be started: "/opt/agent" was not found`,
	} {
		e := &nodebridge.TurnError{Name: "Error", Message: msg}
		rig := fallbackRig(t, "q:n")
		rig.tr.p.ACP = &nodebridge.TurnACP{}
		resp := rig.finish(e)
		if p := rig.tr.localRetry; p == nil || !p.switched || p.next.Model != "q:n" || len(resp.GenerationError) != 0 {
			t.Errorf("%s: plan %+v, error %s", msg, p, resp.GenerationError)
		}
		// The same words from a model's provider say nothing about the model.
		rig = fallbackRig(t, "q:n")
		if rig.tr.localFallback(context.Background(), "th--a", e, "") {
			t.Errorf("%s: a model's turn went on", msg)
		}
	}
	for _, name := range []string{"AbortError", turnLimitErrorName} {
		rig := fallbackRig(t, "q:n")
		rig.tr.p.ACP = &nodebridge.TurnACP{}
		if rig.tr.localFallback(context.Background(), "th--a", &nodebridge.TurnError{Name: name, Message: "stopped"}, "") {
			t.Errorf("%s went on", name)
		}
	}
}
