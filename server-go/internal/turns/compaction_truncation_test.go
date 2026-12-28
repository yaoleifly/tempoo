package turns

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The divider text and the truncation markers mirror compaction-truncation.ts (X: @Xezn_w).
func TestCompactionTruncationMirrorsNode(t *testing.T) {
	src, err := os.ReadFile("../../../electron/compaction-truncation.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"were removed without an AI summary", "Automatic AI summarization failed", "truncation-notice-",
		"earlier messages were removed without an AI summary to save context space.",
		"earlier messages were summarized to save context space."} {
		if !strings.Contains(string(src), s) {
			t.Errorf("compaction-truncation.ts no longer has %q", s)
		}
	}
	res := &UICompactResult{Head: []json.RawMessage{json.RawMessage(`{"id":"truncation-notice-1","role":"user"}`)}}
	if !isTruncationResult(res) {
		t.Error("a truncation notice head is a truncation")
	}
	if isTruncationResult(&UICompactResult{Summary: "## Active work\n- x", Head: []json.RawMessage{json.RawMessage(`{"id":"summary-1"}`)}}) {
		t.Error("a summary is not a truncation")
	}
	if got := compactionIndicatorText(8, 10000, 2000, true); !strings.Contains(got, "8 earlier messages were removed without an AI summary") || !strings.Contains(got, "10,000 → 2,000 (saved ~8,000)") {
		t.Errorf("divider: %q", got)
	}
}
