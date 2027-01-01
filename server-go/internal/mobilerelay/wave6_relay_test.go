package mobilerelay

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestThreadDeltaCoalescerPreservesSeqAndOrder(t *testing.T) {
	var (
		mu   sync.Mutex
		sent []string
	)
	c := newThreadDeltaCoalescer(deltaCoalesceWindow, func(data []byte) {
		mu.Lock()
		sent = append(sent, string(data))
		mu.Unlock()
	})
	defer c.close()

	c.push([]byte(`{"type":"message_delta","timestamp":"2026-12-07T00:00:01Z","data":{"threadId":"t1","messageId":"m1","deltas":[{"seq":1,"type":"text_append","text":"a"}]}}`))
	c.push([]byte(`{"type":"message_delta","timestamp":"2026-12-07T00:00:02Z","data":{"threadId":"t1","messageId":"m1","deltas":[{"seq":2,"type":"text_append","text":"b"},{"seq":3,"type":"text_append","text":"c"}]}}`))
	// Non-delta frame flushes immediately before itself.
	c.push([]byte(`{"type":"generation_completed","data":{"threadId":"t1","messageId":"m1"}}`))
	// Single delta flushed by flush() uses zero-reencode fast path.
	single := `{"type":"message_delta","timestamp":"2026-12-07T00:00:03Z","data":{"threadId":"t2","messageId":"m2","deltas":[{"seq":1,"type":"text_append","text":"x"}]}}`
	c.push([]byte(single))
	c.flush()

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 3 {
		t.Fatalf("expected 3 emitted frames, got %d: %v", len(sent), sent)
	}
	var merged struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Data      struct {
			ThreadID  string `json:"threadId"`
			MessageID string `json:"messageId"`
			Deltas    []struct {
				Seq  int    `json:"seq"`
				Text string `json:"text"`
			} `json:"deltas"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(sent[0]), &merged); err != nil {
		t.Fatal(err)
	}
	if merged.Type != "message_delta" || merged.Data.ThreadID != "t1" || merged.Data.MessageID != "m1" || len(merged.Data.Deltas) != 3 {
		t.Fatalf("unexpected merged frame: %s", sent[0])
	}
	for i, want := range []struct {
		seq  int
		text string
	}{{1, "a"}, {2, "b"}, {3, "c"}} {
		if merged.Data.Deltas[i].Seq != want.seq || merged.Data.Deltas[i].Text != want.text {
			t.Fatalf("delta[%d] = %+v, want %+v", i, merged.Data.Deltas[i], want)
		}
	}
	if sent[1] != `{"type":"generation_completed","data":{"threadId":"t1","messageId":"m1"}}` {
		t.Fatalf("unexpected second frame: %s", sent[1])
	}
	if sent[2] != single {
		t.Fatalf("single frame fast path altered payload: %s", sent[2])
	}
}

func TestThreadDeltaCoalescerTimerFlush(t *testing.T) {
	ch := make(chan string, 2)
	c := newThreadDeltaCoalescer(20*time.Millisecond, func(data []byte) { ch <- string(data) })
	defer c.close()
	c.push([]byte(`{"type":"message_delta","data":{"threadId":"t1","messageId":"m1","deltas":[{"seq":1,"type":"text_append","text":"hi"}]}}`))
	select {
	case got := <-ch:
		if got == "" {
			t.Fatal("empty flush")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected timer flush within 500ms")
	}
}

func TestThreadDeltaCoalescerNeverReordersFlushBehindCompleted(t *testing.T) {
	// Deterministic race test: timer flush enters emit (slow) while push sends
	// generation_completed concurrently. generation_completed MUST wait for
	// the timer's delta emission to finish so the mobile client never finalizes
	// the accumulator before receiving the trailing deltas.
	var (
		mu      sync.Mutex
		order   []string
		inEmit  = make(chan struct{})
		release = make(chan struct{})
	)
	var firstOnce sync.Once
	c := newThreadDeltaCoalescer(5*time.Millisecond, func(data []byte) {
		var env struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(data, &env)
		if env.Type == "message_delta" {
			firstOnce.Do(func() {
				close(inEmit)
				<-release
			})
		}
		mu.Lock()
		order = append(order, env.Type)
		mu.Unlock()
	})
	defer c.close()

	c.push([]byte(`{"type":"message_delta","data":{"threadId":"t1","messageId":"m1","deltas":[{"seq":1,"type":"text_append","text":"tail"}]}}`))
	select {
	case <-inEmit:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timer flush did not enter emit")
	}

	done := make(chan struct{})
	go func() {
		c.push([]byte(`{"type":"generation_completed","data":{"threadId":"t1","messageId":"m1"}}`))
		close(done)
	}()

	// Give push a moment to attempt overtaking while emit is blocked.
	time.Sleep(15 * time.Millisecond)
	close(release)
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "message_delta" || order[1] != "generation_completed" {
		t.Fatalf("expected [message_delta generation_completed], got %v", order)
	}
}
