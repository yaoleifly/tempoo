package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestBdRunsViewRendersStripCurveAndDiff(t *testing.T) {
	fxWithLang(t, "en")
	a := New()
	t.Cleanup(a.Close)
	a.post = func(func()) {}
	st := a.bdSt()
	st.probed, st.avail = true, true
	st.boards = []bdBoard{{ID: "b1", Name: "Perf", Cwd: "/tmp/repo", Parallel: 5}}
	st.boardID = "b1"
	st.view = "runs"
	st.runCardID = "c1"
	base := 1.042
	best := 0.991
	tgt := 0.95
	st.runsOv = &bdBoardRunsOverview{
		BoardID:       "b1",
		ActiveRuns:    1,
		TotalAttempts: 3,
		TotalKept:     2,
		TotalUndone:   1,
		Runs: []bdRunSummary{{
			RunID: "run_1", CardID: "c1", BoardID: "b1", CardTitle: "Speed up parser",
			Status: "running", MetricName: "val_bpb", Direction: "lower",
			BaselineMetric: &base, BestMetric: &best, TotalAttempts: 3, KeptCount: 2, UndoneCount: 1,
		}},
	}
	v0, v1, v2 := 1.042, 1.055, 0.991
	st.runDetail = &bdRunDetail{
		Run: &bdRunState{
			ID: "run_1", BoardID: "b1", CardID: "c1", CardTitle: "Speed up parser",
			Status: "running",
			Verify: bdVerifySpec{
				Command: "uv run train.py",
				Metric:  &bdMetricSpec{Name: "val_bpb", Parser: "regex", Direction: "lower", Target: &tgt},
			},
			BaselineMetric: &base,
			BestMetric:     &best,
			BestTrackID:    "t1",
			TotalAttempts:  3,
			KeptCount:      2,
			UndoneCount:    1,
			CostUSD:        1.25,
			Tracks: []bdTrackState{{
				ID: "t1", Label: "Track 1 · claude", Agent: "claude", State: "editing", Branch: "alma/c1-t1",
				Progress: &bdToolProgress{Tool: "Bash", Target: "go test ./...", Step: 3},
			}},
			NextQueue: []bdNextIdea{{ID: "q1", Text: "Try batch norm fusion"}},
		},
		Attempts: []bdAttemptRecord{
			{ID: "att_0", Seq: 0, TrackID: "baseline", Status: "baseline", Metric: &v0, Hypothesis: "Baseline"},
			{ID: "att_1", Seq: 1, TrackID: "t1", Status: "undone", Metric: &v1, Hypothesis: "Higher LR", Reason: "Regressed"},
			{ID: "att_2", Seq: 2, TrackID: "t1", Status: "kept", Metric: &v2, Hypothesis: "Cosine decay", DiffStat: bdDiffStat{Files: 1, Insertions: 8, Deletions: 3}},
		},
	}
	st.runSelAttempt = "att_2"

	p := theme.For(false)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).FillWidth().FillHeight().Background(p.Background).Children(func() {
			a.bdRunsView(c, p, 1200)
			a.bdRunDiffDialog(c, p)
		})
	}, 1200, 800)

	for range 10 {
		tt.Frame()
		tt.Advance(16 * time.Millisecond)
	}
	texts := tt.Texts()
	joined := ""
	for _, s := range texts {
		joined += s + " | "
	}
	for _, want := range []string{"Running", "Attempt timeline", "Cosine decay", "Try batch norm fusion", "Bash · go test ./..."} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected %q in Runs view texts: %s", want, joined)
		}
	}

	// Verify active runs keep awake hook returns true.
	if !a.bdHasActiveRuns() {
		t.Fatal("expected bdHasActiveRuns() to be true")
	}

	// Verify Replay slicing works deterministically.
	if got := len(bdAttemptVisible(st.runDetail.Attempts, true, 2)); got != 2 {
		t.Fatalf("replay slice len = %d, want 2", got)
	}
}

func TestBdVerifyFormRoundtripAndLegionPlainTerms(t *testing.T) {
	f := bdForm{
		verifyCmd:      "go test ./...",
		metricName:     "ns/op",
		metricUnit:     "ns",
		metricParser:   "go-bench",
		metricDir:      "lower",
		metricTarget:   "1200",
		frozenPaths:    "*_test.go, eval/**",
		simplicityBias: true,
		reviewGate:     true,
		autopilotOn:    true,
		keepOrRevert:   true,
		tracksCount:    3,
		maxAttempts:    "25",
		maxCostUSD:     "12.5",
	}
	v := bdFormVerifySpec(&f)
	if v == nil || v.Command != "go test ./..." || v.Metric == nil || v.Metric.Target == nil || *v.Metric.Target != 1200 || len(v.FrozenPaths) != 2 || v.ReviewGate == nil || !v.ReviewGate.Enabled {
		t.Fatalf("unexpected verify spec: %+v", v)
	}
	pol := bdFormAutopilotPolicy(&f)
	if pol == nil || !pol.Enabled || pol.KeepOrRevert == nil || !*pol.KeepOrRevert || len(pol.Tracks) != 3 || pol.MaxAttempts != 25 || pol.MaxCostUSD != 12.5 {
		t.Fatalf("unexpected policy: %+v", pol)
	}

	// AI Auto verify mode clears manual command while keeping review gate + autopilot enabled.
	autoF := bdForm{verifyMode: "auto", verifyCmd: "should-be-ignored", reviewGate: true, autopilotOn: true}
	av := bdFormVerifySpec(&autoF)
	if av == nil || av.Command != "" || av.ReviewGate == nil || !av.ReviewGate.Enabled {
		t.Fatalf("expected auto verify spec preserving review gate, got %+v", av)
	}
	apol := bdFormAutopilotPolicy(&autoF)
	if apol == nil || !apol.Enabled {
		t.Fatalf("expected autopilot enabled without manual command, got %+v", apol)
	}

	// Legion plain terminology toggle (#13).
	lgSetPlainTerms(false)
	if got := lgRole("cmd"); got != "Commander" {
		t.Fatalf("default role cmd = %q, want Commander", got)
	}
	lgSetPlainTerms(true)
	t.Cleanup(func() { lgSetPlainTerms(false) })
	if got := lgRole("cmd"); got != "Lead" {
		t.Fatalf("plain role cmd = %q, want Lead", got)
	}
	if got := lgRole("eng"); got != "Builder" {
		t.Fatalf("plain role eng = %q, want Builder", got)
	}
	if got := lgRole("sco"); got != "Explorer" {
		t.Fatalf("plain role sco = %q, want Explorer", got)
	}
}
