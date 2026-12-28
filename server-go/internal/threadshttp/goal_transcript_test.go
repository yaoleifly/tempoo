package threadshttp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The evaluator reads what the tools returned, not only the worker's word
// for it. electron/goal.test.ts runs the same cases.
func TestGoalTranscriptCases(t *testing.T) {
	b, err := os.ReadFile("testdata/goal_transcript_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string
		Parts json.RawMessage
		Want  string
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		v, err := jsonx.Parse([]byte(`{"message":{"role":"assistant","parts":` + string(c.Parts) + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		m, _ := jsonx.AsObject(v)
		if _, got, ok := goalTranscriptLine(m); !ok || got != c.Want {
			t.Errorf("%s: ok=%v\n got %q\nwant %q", c.Name, ok, got, c.Want)
		}
	}
}

// A long turn is one message with all its tool calls; dropping it whole left
// the evaluator nothing to judge (electron/goal.test.ts has the same case).
func TestGoalTranscriptKeepsTheEndOfALongNewestMessage(t *testing.T) {
	out := goalTranscript([]string{"user", "assistant"}, []string{"go", strings.Repeat("x", 13000) + " exit code 0"})
	if !strings.HasPrefix(out, "[earlier turns omitted]\n\nassistant: …xxx") || !strings.HasSuffix(out, " exit code 0") || len(out) > 12100 {
		t.Fatalf("%d bytes: %.60q", len(out), out)
	}
}
