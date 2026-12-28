package turns

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// retryBridge is a Bridge with /turn/retry (the embedded nil Bridge is
// never called by runRetry).
type retryBridge struct {
	Bridge
	calls []nodebridge.TurnRetryRequest
	reply func(op string) *nodebridge.TurnRetryResponse
	fail  func(op string) error
}

func (b *retryBridge) TurnRetry(_ context.Context, req nodebridge.TurnRetryRequest) (*nodebridge.TurnRetryResponse, error) {
	b.calls = append(b.calls, req)
	if b.fail != nil {
		if err := b.fail(req.Op); err != nil {
			return nil, err
		}
	}
	if b.reply != nil {
		if r := b.reply(req.Op); r != nil {
			return r, nil
		}
	}
	return &nodebridge.TurnRetryResponse{OK: true}, nil
}

func (b *retryBridge) ops() []string {
	var out []string
	for _, c := range b.calls {
		out = append(out, c.Op)
	}
	return out
}

func f64(v float64) *float64 { return &v }

func TestRetryBudgetMatchesNode(t *testing.T) {
	// GenerationRetryBudget: 1, 2, 4, 8, 16 s, then spent at the 6th failure.
	st := nodebridge.TurnRetryState{}
	var delays []float64
	for {
		if !budgetFail(&st) {
			break
		}
		delays = append(delays, retryDelayMs(st, f64(0)))
	}
	want := []float64{1000, 2000, 4000, 8000, 16000}
	if len(delays) != len(want) || st.Attempt != 6 || st.Failures != 6 {
		t.Fatalf("delays %v, state %+v", delays, st)
	}
	for i := range want {
		if delays[i] != want[i] {
			t.Fatalf("delays %v, want %v", delays, want)
		}
	}
	// The total cap (24) spends a budget whose streaks kept starting over.
	st = nodebridge.TurnRetryState{Failures: 23}
	if budgetFail(&st) {
		t.Fatal("the 24th failure of a turn must spend the budget")
	}
	// Retry-After: never under the backoff, capped at 60 s; the backoff caps at 30 s.
	if d := retryDelayMs(nodebridge.TurnRetryState{Attempt: 1}, f64(90000)); d != 60000 {
		t.Fatalf("Retry-After cap: %v", d)
	}
	if d := retryDelayMs(nodebridge.TurnRetryState{Attempt: 9}, nil); d != 30000 {
		t.Fatalf("backoff cap: %v", d)
	}
	if s := jsMs(1500); s != "1500" {
		t.Fatalf("jsMs %q", s)
	}
	if s := jsMs(2.5); s != "2.5" {
		t.Fatalf("jsMs %q", s)
	}
	// A retry attempt whose failed attempt progressed starts a new streak.
	got := retryStateFrom(&nodebridge.TurnPrepareResponse{Retry: &nodebridge.TurnRetryState{Empty: 1, Attempt: 3, Failures: 4, Progressed: true}})
	if !reflect.DeepEqual(got, nodebridge.TurnRetryState{Empty: 1, Attempt: 0, Failures: 4}) {
		t.Fatalf("retryStateFrom %+v", got)
	}
}

func TestRunRetrySteps(t *testing.T) {
	old := emptyRetryDelay
	emptyRetryDelay = time.Millisecond
	defer func() { emptyRetryDelay = old }()

	t.Run("empty", func(t *testing.T) {
		b := &retryBridge{}
		r := &Runner{Bridge: b}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryEmpty, RetryID: "r1"}, false, nil, false)
		if got := b.ops(); len(got) != 1 || got[0] != nodebridge.RetryOpAttempt || b.calls[0].RetryState.Empty != 1 {
			t.Fatalf("calls %+v", b.calls)
		}
	})
	t.Run("empty spent", func(t *testing.T) {
		b := &retryBridge{}
		r := &Runner{Bridge: b}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{Empty: 2}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryEmpty, RetryID: "r1"}, false, nil, false)
		if got := b.ops(); len(got) != 1 || got[0] != nodebridge.RetryOpGiveUp || b.calls[0].RetryState.Empty != 3 {
			t.Fatalf("calls %+v", b.calls)
		}
	})
	t.Run("retryable", func(t *testing.T) {
		b := &retryBridge{}
		r := &Runner{Bridge: b}
		start := time.Now()
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryRetryable, RetryID: "r1", ErrorType: "x"}, false, nil, false)
		got := b.ops()
		if len(got) != 2 || got[0] != nodebridge.RetryOpReset || got[1] != nodebridge.RetryOpAttempt {
			t.Fatalf("ops %v", got)
		}
		if st := b.calls[1].RetryState; st.Attempt != 1 || st.Failures != 1 {
			t.Fatalf("state %+v", st)
		}
		if el := time.Since(start); el < 900*time.Millisecond {
			t.Fatalf("backoff %v, want 1s", el)
		}
	})
	t.Run("retry attempt told", func(t *testing.T) {
		// A send Go entered: RetryAttempt gets the counts the attempt goes
		// on from, progressed when a retryable failure's row had parts.
		for _, c := range []struct {
			retry       string
			wrote, want bool
		}{{nodebridge.RetryRetryable, true, true}, {nodebridge.RetryRetryable, false, false}, {nodebridge.RetryEmpty, true, false}} {
			var got []nodebridge.TurnRetryState
			r := &Runner{Bridge: &retryBridge{}, RetryAttempt: func(_ string, st nodebridge.TurnRetryState) { got = append(got, st) }}
			r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1", GoEntered: &nodebridge.TurnEnteredFacts{}}, nodebridge.TurnRetryState{},
				&nodebridge.TurnFinishResponse{Retry: c.retry, RetryID: "r1"}, false, nil, c.wrote)
			if len(got) != 1 || got[0].Progressed != c.want || got[0].Attempt+got[0].Empty == 0 {
				t.Fatalf("%+v: %+v", c, got)
			}
		}
		// Not entered: not told.
		r := &Runner{Bridge: &retryBridge{}, RetryAttempt: func(string, nodebridge.TurnRetryState) { t.Fatal("told") }}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryEmpty, RetryID: "r1"}, false, nil, true)
	})
	t.Run("retryable stopped at reset", func(t *testing.T) {
		b := &retryBridge{reply: func(op string) *nodebridge.TurnRetryResponse {
			if op == nodebridge.RetryOpReset {
				return &nodebridge.TurnRetryResponse{OK: true, Stopped: true}
			}
			return nil
		}}
		r := &Runner{Bridge: b}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryRetryable, RetryID: "r1"}, false, nil, false)
		if got := b.ops(); len(got) != 1 {
			t.Fatalf("ops %v", got)
		}
	})
	t.Run("retryable reset failed", func(t *testing.T) {
		// A reset Node refused: the turn gives up now, not after Node's
		// two-minute retry hold with the thread still generating.
		b := &retryBridge{fail: func(op string) error {
			if op == nodebridge.RetryOpReset {
				return errors.New("nodebridge: turn_call retry: HTTP 400")
			}
			return nil
		}}
		r := &Runner{Bridge: b}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryRetryable, RetryID: "r1"}, false, nil, false)
		if got := b.ops(); len(got) != 2 || got[0] != nodebridge.RetryOpReset || got[1] != nodebridge.RetryOpGiveUp {
			t.Fatalf("ops %v", got)
		}
	})
	t.Run("retryable spent", func(t *testing.T) {
		b := &retryBridge{}
		r := &Runner{Bridge: b}
		r.runRetry(&nodebridge.TurnPrepareResponse{ThreadID: "t1"}, nodebridge.TurnRetryState{Attempt: 5, Failures: 5}, &nodebridge.TurnFinishResponse{Retry: nodebridge.RetryRetryable, RetryID: "r1"}, false, nil, false)
		if got := b.ops(); len(got) != 1 || got[0] != nodebridge.RetryOpGiveUp || b.calls[0].RetryState.Attempt != 6 {
			t.Fatalf("calls %+v", b.calls)
		}
	})
}
