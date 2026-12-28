package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A mid-turn compaction's context_usage_update carries the compacted size;
// refetching GET context-usage after context_compacted answered from the last
// saved reply (before the turn) and put the gauge back on a stale number
// (Discord: tangcuyu). Only a compaction between turns refetches.
func TestCVGaugeCompactedMidTurnKeepsBroadcast(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context-usage") {
			gets.Add(1)
			_, _ = w.Write([]byte(`{"threadId":"t1","usagePercent":64.7,"totalTokens":323411,"contextWindow":500000}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.current = "t1"
	ev := func(typ, data string) { a.handleEvent(api.Event{Type: typ, Data: json.RawMessage(data)}) }

	ev("context_compacted", `{"threadId":"t1","compactedMessageCount":2,"originalTokens":400000,"compactedTokens":160000,"success":true,"duringMultiTurn":true}`)
	ev("context_usage_update", `{"threadId":"t1","usagePercent":32,"totalTokens":160000,"contextWindow":500000}`)
	time.Sleep(300 * time.Millisecond)
	if n := gets.Load(); n != 0 {
		t.Fatalf("mid-turn compaction refetched context-usage %d times", n)
	}
	if u := a.ctxUsage["t1"]; u == nil || u.TotalTokens != 160000 {
		t.Fatalf("gauge %+v, want the compacted 160000", u)
	}

	ev("context_compacted", `{"threadId":"t1","compactedMessageCount":2,"originalTokens":400000,"compactedTokens":160000,"success":true}`)
	deadline := time.Now().Add(3 * time.Second)
	for gets.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if gets.Load() == 0 {
		t.Fatal("a compaction between turns did not refetch context-usage")
	}
}

// As a mid-turn compaction starts, the gauge keeps the measured size and the
// estimate of the step's tool results comes apart as pendingTokens; the next
// step's update (after compaction) has none, so the explanation goes away
// (Discord: tangcuyu — the gauge leapt from 80% to 136%).
func TestCVGaugePendingTokensKeptApart(t *testing.T) {
	a := New()
	a.current = "t1"
	ev := func(typ, data string) { a.handleEvent(api.Event{Type: typ, Data: json.RawMessage(data)}) }
	ev("context_usage_update", `{"threadId":"t1","usagePercent":80,"totalTokens":217600,"contextWindow":272000,"pendingTokens":151323}`)
	if u := a.ctxUsage["t1"]; u == nil || u.UsagePercent != 80 || u.TotalTokens != 217600 || u.PendingTokens != 151323 {
		t.Fatalf("gauge %+v, want 80%% of 217600 with 151323 pending", u)
	}
	ev("context_usage_update", `{"threadId":"t1","usagePercent":30,"totalTokens":81600,"contextWindow":272000}`)
	if u := a.ctxUsage["t1"]; u == nil || u.PendingTokens != 0 {
		t.Fatalf("gauge %+v, want nothing pending after the compacted step", u)
	}
}

func TestCVGaugeStaleFetchDoesNotOverwriteLiveBroadcast(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context-usage") {
			close(started)
			<-release
			_, _ = w.Write([]byte(`{"threadId":"t1","usagePercent":128,"totalTokens":329675,"contextWindow":258400}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.current = "t1"
	a.fetchContextUsage("t1", "codex-acp:gpt-6.3-astra")
	<-started
	a.handleEvent(api.Event{Type: "context_usage_update", Data: json.RawMessage(`{"threadId":"t1","usagePercent":53.9,"totalTokens":139282,"contextWindow":258400}`)})
	close(release)
	time.Sleep(150 * time.Millisecond)
	if u := a.ctxUsage["t1"]; u == nil || u.TotalTokens != 139282 || u.UsagePercent != 53.9 {
		t.Fatalf("stale GET overwrote live broadcast: %+v, want 139282 (53.9%%)", u)
	}
}
