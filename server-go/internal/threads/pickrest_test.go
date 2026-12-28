package threads

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// #878: a tool model that never answers in time held every reply for the
// full head start, and was asked again each time.
func TestSlowPicksAreGivenARest(t *testing.T) {
	const head = 60 * time.Millisecond
	oldHead, oldNow := analysisHeadStart, pickNow
	now := time.Now()
	analysisHeadStart, pickNow = head, func() time.Time { return now }
	t.Cleanup(func() { analysisHeadStart, pickNow = oldHead, oldNow })
	var asked atomic.Int32
	var fast atomic.Bool
	pick := func(ctx context.Context, raw []byte, emit func(*jsonx.Object)) {
		asked.Add(1)
		if !fast.Load() {
			<-ctx.Done()
			return
		}
		emit(analysesObj("type", "result", "result", analysesObj("x", 1.0)))
	}
	s := &Service{Analyses: &TurnAnalyses{Tools: pick, Skills: pick}}
	var said atomic.Int32
	turn := func(model string) (string, time.Duration) {
		t.Helper()
		in, _ := jsonx.Parse([]byte(`{"threadId":"t1","tools":{"model":"` + model + `"},"skills":{"model":"` + model + `"}}`))
		start := time.Now()
		out := s.runTurnAnalyses("t1", in.(*jsonx.Object), func(context.Context, string, *jsonx.Object) error {
			said.Add(1)
			return nil
		})
		return jsonx.MarshalString(out), time.Since(start)
	}
	const late, ok = `{"tools":{"timeout":true},"skills":{"timeout":true}}`, `{"tools":{"result":{"x":1}},"skills":{"result":{"x":1}}}`
	for i := range pickRestAfter {
		if a, d := turn("slow"); a != late || d < head {
			t.Fatalf("turn %d: %s after %s", i, a, d)
		}
	}
	if n := asked.Load(); n != 2*pickRestAfter {
		t.Fatalf("asked %d times", n)
	}
	// Resting: the same answer, with no wait, no request and no progress line.
	was := said.Load()
	for range 20 {
		if a, d := turn("slow"); a != late || d >= head {
			t.Fatalf("resting: %s after %s", a, d)
		}
	}
	if n := asked.Load(); n != 2*pickRestAfter {
		t.Fatalf("a resting model was asked: %d", n)
	}
	if said.Load() != was {
		t.Fatal("a resting pick told the apps something")
	}
	// Another tool model is not held to it.
	fast.Store(true)
	if a, _ := turn("quick"); a != ok {
		t.Fatalf("another model: %s", a)
	}
	// After the rest one pick is tried; late again rests again.
	fast.Store(false)
	now = now.Add(pickRestFor)
	if a, d := turn("slow"); a != late || d < head {
		t.Fatalf("after the rest: %s after %s", a, d)
	}
	if _, d := turn("slow"); d >= head {
		t.Fatalf("still late, but not rested again: %s", d)
	}
	// In time ends it: the next overrun starts counting from nothing.
	now = now.Add(pickRestFor)
	fast.Store(true)
	if a, _ := turn("slow"); a != ok {
		t.Fatalf("in time: %s", a)
	}
	fast.Store(false)
	if _, d := turn("slow"); d < head {
		t.Fatalf("one overrun after an answer in time already rests: %s", d)
	}
	if _, d := turn("slow"); d < head {
		t.Fatalf("two overruns after an answer in time already rest: %s", d)
	}
}

func TestPickRestKey(t *testing.T) {
	body := analysesObj("model", "p:m")
	if _, ok := pickRestKey("memory", body, time.Second); ok {
		t.Fatal("the memory search rests by its own rule")
	}
	if _, ok := pickRestKey("tools", analysesObj(), time.Second); ok {
		t.Fatal("a body with no model")
	}
	a, ok := pickRestKey("tools", body, time.Second)
	b, _ := pickRestKey("tools", body, 5*time.Second)
	c, _ := pickRestKey("skills", body, time.Second)
	if !ok || a == b || a == c {
		t.Fatal("a longer wait and the other section count on their own")
	}
}
