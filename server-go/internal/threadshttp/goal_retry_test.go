package threadshttp

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Discord: Fu Hsi — with the evaluator down, a finished goal kept starting
// turns: every "unavailable" was read as "not met". No verdict starts no
// turn: the evaluator is asked again with backoff, then the goal pauses.
func TestGoalNoVerdictRetriesThenPauses(t *testing.T) {
	v, err := jsonx.Parse([]byte(`{"condition":"c","setAt":1,"turnsEvaluated":4}`))
	if err != nil {
		t.Fatal(err)
	}
	g, _ := jsonx.AsObject(v)
	_, unusable, ok := goalParseVerdict("Sure! The work {is} not finished.")
	if !ok {
		t.Fatal("parse")
	}
	for i, reason := range []string{goalUnavailable, unusable, "Evaluator unavailable: 502 Bad Gateway"} {
		d := goalDecide(g, 4, false, reason)
		if d.action != "retry" || d.attempt != i+1 {
			t.Fatalf("failure %d (%q): %+v, want retry %d", i+1, reason, d, i+1)
		}
		g = goalApply(g, 4, 0, d, 9)
		if got := jsonx.MarshalString(g); got != `{"condition":"c","setAt":1,"turnsEvaluated":4,"evalFailures":`+string(rune('1'+i))+`}` {
			t.Fatalf("after retry %d: %s", i+1, got)
		}
	}
	if got := []time.Duration{goalEvalRetryDelay(1), goalEvalRetryDelay(2), goalEvalRetryDelay(3)}; got[0] != 30*time.Second || got[1] != 2*time.Minute || got[2] != 8*time.Minute {
		t.Fatalf("delays %v", got)
	}
	d := goalDecide(g, 4, false, goalUnavailable)
	if d.action != "paused" || !strings.Contains(d.reason, "after 3 retries") {
		t.Fatalf("4th failure: %+v", d)
	}
	g = goalApply(g, 4, 0, d, 9)
	if goalRunning(g) || g.Has("evalFailures") || g.Val("pausedAt") != float64(9) {
		t.Fatalf("paused goal: %s", jsonx.MarshalString(g))
	}
}

func TestGoalRealVerdictClearsFailures(t *testing.T) {
	v, _ := jsonx.Parse([]byte(`{"condition":"c","setAt":1,"turnsEvaluated":0,"evalFailures":2}`))
	g, _ := jsonx.AsObject(v)
	d := goalDecide(g, 0, false, "one test left")
	if d.action != "continue" {
		t.Fatalf("not met: %+v", d)
	}
	next := goalApply(g, 0, 0, d, 9)
	if next.Has("evalFailures") || next.Val("turnsEvaluated") != float64(1) {
		t.Fatalf("after a real verdict: %s", jsonx.MarshalString(next))
	}
	if d := goalDecide(g, 0, true, "done"); d.action != "achieved" {
		t.Fatalf("met: %+v", d)
	}
}

func TestGoalVerdictReasonWithBraces(t *testing.T) {
	for _, c := range []struct {
		raw, reason string
		met         bool
	}{
		{`{"met": true, "reason": "config is {} as asked"}`, "config is {} as asked", true},
		{`{"met": false, "reason": "missing } in a.ts"} Hope {this} helps`, "missing } in a.ts", false},
	} {
		if met, reason, ok := goalParseVerdict(c.raw); !ok || met != c.met || reason != c.reason {
			t.Errorf("%s: met=%v reason=%q ok=%v", c.raw, met, reason, ok)
		}
	}
}
