package autopilot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMetrics(t *testing.T) {
	// Regex (val_bpb)
	out := "step 100\n---\nval_bpb:          0.969700\npeak_vram_mb:     44120.5\n"
	v, ok := ParseMetric(out, &MetricSpec{Name: "val_bpb", Parser: "regex", Pattern: `^val_bpb:\s*([0-9.]+)`, Direction: "lower"})
	if !ok || v != 0.9697 {
		t.Fatalf("val_bpb = %v, %v", v, ok)
	}

	// Go bench
	benchOut := "BenchmarkFrame-16   500   11420.5 ns/op   2048 B/op\nBenchmarkFrame2-16  500   12579.5 ns/op\n"
	v, ok = ParseMetric(benchOut, &MetricSpec{Name: "ns/op", Parser: "go-bench", Direction: "lower"})
	if !ok || v != 12000 {
		t.Fatalf("go-bench = %v, %v", v, ok)
	}

	// JSON nested key
	jsonOut := "log line\n{\"stats\":{\"p95_ms\":42.5}}\n"
	v, ok = ParseMetric(jsonOut, &MetricSpec{Name: "p95", Parser: "json", Pattern: "stats.p95_ms", Direction: "lower"})
	if !ok || v != 42.5 {
		t.Fatalf("json = %v, %v", v, ok)
	}

	// go-test-fail
	gtOut := "--- FAIL: TestA (0.01s)\n--- FAIL: TestB (0.02s)\nFAIL\n"
	v, ok = ParseMetric(gtOut, &MetricSpec{Name: "fails", Parser: "go-test-fail", Direction: "lower"})
	if !ok || v != 2 {
		t.Fatalf("go-test-fail = %v, %v", v, ok)
	}
}

func TestEvaluateAttemptAndSimplicity(t *testing.T) {
	best := 100.0
	verify := VerifySpec{
		Command:        "bench",
		SimplicityBias: true,
		Metric:         &MetricSpec{Name: "ms", Unit: "ms", Parser: "regex", Pattern: `ms:\s*([0-9.]+)`, Direction: "lower"},
	}
	pol := Policy{Enabled: true}

	// Clear improvement -> kept
	st, m, d, _ := EvaluateAttempt(verify, pol, &best, 0, "ms: 82.0\n", false, DiffStat{Files: 1, Insertions: 10, Deletions: 2})
	if st != "kept" || m == nil || *m != 82.0 || d == nil || *d != -18.0 {
		t.Fatalf("improvement: st=%s m=%v d=%v", st, m, d)
	}

	// Worse -> undone (since Metric != nil defaults KeepOrRevert=true)
	st, _, _, _ = EvaluateAttempt(verify, pol, &best, 0, "ms: 104.0\n", false, DiffStat{Files: 1, Insertions: 5, Deletions: 1})
	if st != "undone" {
		t.Fatalf("worse: got %s, want undone", st)
	}

	// Equal metric + net code deletion -> Simplicity win!
	st, _, _, reason := EvaluateAttempt(verify, pol, &best, 0, "ms: 100.05\n", false, DiffStat{Files: 1, Insertions: 4, Deletions: 25})
	if st != "kept" || !strings.Contains(reason, "Simplification") {
		t.Fatalf("simplicity: st=%s reason=%s", st, reason)
	}

	// Pass/Fail mode defaults to rework (not undone) on exit != 0
	pfVerify := VerifySpec{Command: "go test ./..."}
	st, _, _, _ = EvaluateAttempt(pfVerify, pol, nil, 1, "FAIL", false, DiffStat{})
	if st != "rework" {
		t.Fatalf("pass/fail exit 1: got %s, want rework", st)
	}
}

func TestScopeGuardGlobs(t *testing.T) {
	changed := []string{"internal/app/chat.go", "internal/app/chat_test.go", "prepare.py", "docs/readme.md"}
	v := CheckPathsAgainstScope(changed, []string{"internal/**"}, DefaultFrozenPaths())
	if len(v) != 3 {
		t.Fatalf("expected 3 violations (chat_test.go, prepare.py, docs/readme.md), got %v", v)
	}
}

func TestExpandEnvTemplate(t *testing.T) {
	tpl := map[string]string{
		"CUDA_VISIBLE_DEVICES": "${GPU_INDEX}",
		"PORT":                 "${3100 + TRACK_INDEX}",
		"DB":                   "test_${TRACK_INDEX}",
	}
	got := ExpandEnvTemplate(tpl, 2, 3)
	if got["CUDA_VISIBLE_DEVICES"] != "3" || got["PORT"] != "3102" || got["DB"] != "test_2" {
		t.Fatalf("unexpected expanded env: %+v", got)
	}
}

func TestParseProgramMDAndPresets(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "program.md"), []byte("# autoresearch\nRun `uv run train.py`\nGet lowest val_bpb.\nDo not modify constants.py or prepare.py. Only edit train.py. Simplicity criterion applies.\n"), 0o644)

	presets := DetectVerifyPresets(dir)
	if len(presets) < 3 {
		t.Fatalf("expected >=3 presets (go-test, go-bench, program-md), got %d", len(presets))
	}
	foundProg := false
	for _, p := range presets {
		if p.ID == "program-md" {
			foundProg = true
			if p.Verify.Metric == nil || p.Verify.Metric.Name != "val_bpb" || !p.Verify.SimplicityBias {
				t.Fatalf("bad program.md preset: %+v", p.Verify)
			}
		}
	}
	if !foundProg {
		t.Fatalf("program-md preset missing")
	}
}

func TestCircuitBreakers(t *testing.T) {
	target := 0.0
	best := 0.0
	start := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	r := &RunState{
		StartedAt:  start.Format(time.RFC3339),
		Verify:     VerifySpec{Metric: &MetricSpec{Name: "fails", Direction: "lower", Target: &target}},
		Policy:     Policy{MaxAttempts: 20, MaxWallMinutes: 60, MaxCostUSD: 10},
		BestMetric: &best,
	}
	stop, esc, _ := CheckStopReason(r, start.Add(5*time.Minute))
	if !stop || esc {
		t.Fatalf("expected target stop without escalation: stop=%v esc=%v", stop, esc)
	}
}
