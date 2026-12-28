package providers

import (
	"context"
	"strings"
	"testing"
)

// TestG279ACPEffortLevels: recordAcpEffortLevels in Go — the agent's levels
// and Fast stored on the model's capabilities, the Alma levels as
// reasoningLevels, nothing written when they are the same.
func TestG279ACPEffortLevels(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{"id": "acp1", "type": "acp",
		"availableModels": `[{"id":"gpt-5","name":"G","capabilities":{"vision":true,"reasoningLevels":["x"],"acpEffortLevels":["x"]}},{"id":"other"}]`})
	ctx := context.Background()
	stored := func() string {
		var s string
		if err := r.db.QueryRow(`SELECT available_models FROM providers WHERE id = 'acp1'`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	yes, no := true, false
	if !r.svc.RecordACPEffortLevels(ctx, "acp1", "gpt-5", []string{"low", "medium", "high", "xhigh", "none"}, &yes, false) {
		t.Fatal("not handled")
	}
	want := `[{"id":"gpt-5","name":"G","capabilities":{"vision":true,"reasoning":true,"reasoningLevels":["low","medium","high","xhigh"],"acpEffortLevels":["low","medium","high","xhigh","none"],"acpFastMode":true}},{"id":"other"}]`
	if got := stored(); got != want {
		t.Fatalf("stored\n%s\nwant\n%s", got, want)
	}
	// Same levels, Fast not looked at: no write.
	if _, err := r.db.Exec(`UPDATE providers SET available_models = replace(available_models, '"name":"G"', '"name":"H"') WHERE id = 'acp1'`); err != nil {
		t.Fatal(err)
	}
	r.svc.RecordACPEffortLevels(ctx, "acp1", "gpt-5", []string{"low", "medium", "high", "xhigh", "none"}, nil, false)
	if got := stored(); got[:30] != `[{"id":"gpt-5","name":"H","cap` {
		t.Fatalf("rewritten: %s", got)
	}
	// No Alma level: the agent's levels and the picker go; Fast off.
	r.svc.RecordACPEffortLevels(ctx, "acp1", "gpt-5", []string{"turbo"}, &no, false)
	want = `[{"id":"gpt-5","name":"H","capabilities":{"vision":true,"reasoning":true}},{"id":"other"}]`
	if got := stored(); got != want {
		t.Fatalf("no levels\n%s\nwant\n%s", got, want)
	}
	// An unknown model or provider: nothing.
	r.svc.RecordACPEffortLevels(ctx, "acp1", "nope", []string{"low"}, &yes, false)
	r.svc.RecordACPEffortLevels(ctx, "gone", "gpt-5", []string{"low"}, &yes, false)
	if got := stored(); got != want {
		t.Fatalf("unknown model wrote: %s", got)
	}

	// Stored model whose acpEffortLevels already had persistent (from an older Alma)
	// refreshes reasoningLevels when recorded again.
	r.insert(t, map[string]any{"id": "acp2", "type": "acp",
		"availableModels": `[{"id":"gpt-6.3-astra","capabilities":{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra"],"acpEffortLevels":["low","medium","high","xhigh","max","ultra","persistent"]}}]`})
	r.svc.RecordACPEffortLevels(ctx, "acp2", "gpt-6.3-astra", []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, nil, false)
	var astraStored string
	if err := r.db.QueryRow(`SELECT available_models FROM providers WHERE id = 'acp2'`).Scan(&astraStored); err != nil {
		t.Fatal(err)
	}
	wantAstra := `[{"id":"gpt-6.3-astra","capabilities":{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra","persistent"],"acpEffortLevels":["low","medium","high","xhigh","max","ultra","persistent"]}}]`
	if astraStored != wantAstra {
		t.Fatalf("astraStored\n%s\nwant\n%s", astraStored, wantAstra)
	}
}

// Ultrafast is stored when a session offers it. One that doesn't, after the
// catalog said yes, leaves a no the catalog can't undo.
func TestRecordACPUltrafast(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{"id": "acp1", "type": "acp", "availableModels": `[{"id":"sol","capabilities":{}}]`})
	yes := true
	for _, step := range []struct {
		ultra bool
		want  string
	}{
		{false, `"acpFastMode":true}`},
		{true, `"acpFastMode":true,"acpUltrafast":true}`},
		{false, `"acpFastMode":true,"acpUltrafast":false}`},
		{true, `"acpFastMode":true,"acpUltrafast":true}`},
	} {
		r.svc.RecordACPEffortLevels(context.Background(), "acp1", "sol", []string{"low"}, &yes, step.ultra)
		var got string
		if err := r.db.QueryRow(`SELECT available_models FROM providers WHERE id = 'acp1'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, step.want) {
			t.Fatalf("ultra %v stored %s, want …%s", step.ultra, got, step.want)
		}
	}
}
