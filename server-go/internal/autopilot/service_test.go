package autopilot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRunner struct {
	mu           sync.Mutex
	repo         string
	sentPrompts  []string
	interrupted  []string
	notifs       []string
	finished     []string
	reviewAnswer string
	paneStatus   map[string]string
}

func (f *fakeRunner) StartTrack(ctx context.Context, req StartTrackReq) (StartTrackRes, error) {
	wtDir := filepath.Join(filepath.Dir(f.repo), "wt-"+req.TrackID)
	branch := "alma/run/" + req.CardID + "/" + req.TrackID
	if _, err := CreateTrackWorktree(ctx, f.repo, wtDir, branch, "HEAD"); err != nil {
		return StartTrackRes{}, err
	}
	f.mu.Lock()
	if f.paneStatus == nil {
		f.paneStatus = map[string]string{}
	}
	pane := "hc:" + req.TrackID
	f.paneStatus[pane] = "working"
	f.mu.Unlock()
	return StartTrackRes{PaneID: pane, WorkspaceID: "ws1", Workspace: "test", Agent: req.Agent, WorktreePath: wtDir, Branch: branch}, nil
}

func (f *fakeRunner) SendPrompt(_ context.Context, _, text string) error {
	f.mu.Lock()
	f.sentPrompts = append(f.sentPrompts, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeRunner) Interrupt(_ context.Context, paneID string) error {
	f.mu.Lock()
	f.interrupted = append(f.interrupted, paneID)
	f.mu.Unlock()
	return nil
}

func (f *fakeRunner) PaneStatus(paneID string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.paneStatus[paneID]
	return st, ok
}

func (f *fakeRunner) PaneProgress(string) *ToolProgress { return nil }
func (f *fakeRunner) PickAccount(_ string, _ []string) string {
	return ""
}
func (f *fakeRunner) Review(_ context.Context, _, _, _ string) (string, error) {
	if f.reviewAnswer != "" {
		return f.reviewAnswer, nil
	}
	return `{"pass":true,"summary":"Clean improvement."}`, nil
}
func (f *fakeRunner) Notify(_ context.Context, _, _, title, body string, _ bool) {
	f.mu.Lock()
	f.notifs = append(f.notifs, title+": "+body)
	f.mu.Unlock()
}
func (f *fakeRunner) OnRunChanged(_, _, _, _ string) {}
func (f *fakeRunner) OnRunFinished(_, _, status, summary string) {
	f.mu.Lock()
	f.finished = append(f.finished, status+": "+summary)
	f.mu.Unlock()
}

func TestManagerFullKeepUndoAndLandFlow(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	// Write a tiny deterministic metric file `score.txt` (starts at 100).
	_ = os.WriteFile(filepath.Join(repo, "score.txt"), []byte("100\n"), 0o644)
	_, _ = gitRun(ctx, repo, "add", "score.txt")
	_, _ = gitRun(ctx, repo, "commit", "-m", "baseline score")

	runner := &fakeRunner{repo: repo}
	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	mgr := NewManager(t.TempDir(), runner, func() time.Time { return now })

	target := 50.0
	_, err := mgr.StartRun(ctx, StartInput{
		BoardID:      "b_1",
		CardID:       "c_1",
		CardTitle:    "Optimize frame latency",
		RepoRoot:     repo,
		DefaultAgent: "claude",
		Verify: VerifySpec{
			Command:     "cat score.txt | awk '{print \"score: \"$1}'",
			FrozenPaths: []string{"check_test.go"},
			Metric:      &MetricSpec{Name: "score", Unit: "ms", Parser: "regex", Pattern: `score:\s*([0-9.]+)`, Direction: "lower", Target: &target},
			ReviewGate:  &ReviewSpec{Enabled: true, MaxRework: 2},
		},
		Policy: Policy{Enabled: true, MaxAttempts: 10, AttemptTimeoutMin: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Wait()

	det, _ := mgr.GetRun("c_1", "", 50)
	if det == nil || det.Run.BaselineMetric == nil || *det.Run.BaselineMetric != 100 {
		t.Fatalf("baseline missing: %+v", det)
	}
	wt := det.Run.Tracks[0].WorktreePath

	// Queue an idea mid-run (like from phone).
	_, err = mgr.AddQueueIdea("c_1", "Try batching vertex buffers", "Renderer", "user")
	if err != nil {
		t.Fatal(err)
	}

	// Attempt 1: regression (120 > 100) -> undone + reverted!
	_ = os.WriteFile(filepath.Join(wt, "score.txt"), []byte("120\n"), 0o644)
	att1, err := mgr.CheckNow(ctx, "c_1", "t1", "bad experiment", "Perf")
	if err != nil || att1 == nil || att1.Status != "undone" {
		t.Fatalf("att1 = %+v err=%v", att1, err)
	}
	afterUndo, _ := os.ReadFile(filepath.Join(wt, "score.txt"))
	if strings.TrimSpace(string(afterUndo)) != "100" {
		t.Fatalf("expected auto-revert to 100, got %q", string(afterUndo))
	}
	// Undone attempt diff still inspectable!
	ad1, err := mgr.GetAttemptDetail(ctx, "c_1", att1.ID)
	if err != nil || !strings.Contains(ad1.Diff, "+120") {
		t.Fatalf("expected undone diff inspectable: err=%v diff=%s", err, ad1.Diff)
	}

	// Attempt 2: hits target (40 <= 50) + passes ReviewGate -> Kept + Completed!
	_ = os.WriteFile(filepath.Join(wt, "score.txt"), []byte("40\n"), 0o644)
	att2, err := mgr.CheckNow(ctx, "c_1", "t1", "batch vertex uploads", "Renderer")
	if err != nil || att2 == nil || att2.Status != "kept" {
		t.Fatalf("att2 = %+v err=%v", att2, err)
	}
	det2, _ := mgr.GetRun("c_1", "", 50)
	if det2.Run.Status != "completed" || det2.Run.KeptCount != 1 || det2.Run.UndoneCount != 1 || *det2.Run.BestMetric != 40 {
		t.Fatalf("unexpected final run state: %+v", det2.Run)
	}

	// Land winning branch back into main repo!
	landRes, err := mgr.LandRun(ctx, "c_1", "t1", "merge", true)
	if err != nil || landRes["ok"] != true {
		t.Fatalf("land failed: res=%+v err=%v", landRes, err)
	}
	mainScore, _ := os.ReadFile(filepath.Join(repo, "score.txt"))
	if strings.TrimSpace(string(mainScore)) != "40" {
		t.Fatalf("expected main repo score.txt=40 after land, got %q", string(mainScore))
	}
}

func TestWatchdogBusyTimeoutInterrupts(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	runner := &fakeRunner{repo: repo}
	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	mgr := NewManager(t.TempDir(), runner, func() time.Time { return now })

	_, err := mgr.StartRun(ctx, StartInput{
		BoardID:      "b_2",
		CardID:       "c_2",
		CardTitle:    "Fix tests",
		RepoRoot:     repo,
		DefaultAgent: "codex",
		Verify:       VerifySpec{Command: "true"},
		Policy:       Policy{Enabled: true, AttemptTimeoutMin: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Wait()

	// Advance clock past 10m busy timeout -> Watchdog sends hc interrupt!
	now = now.Add(12 * time.Minute)
	mgr.WatchdogTick(ctx)
	if len(runner.interrupted) != 1 || runner.interrupted[0] != "hc:t1" {
		t.Fatalf("expected busy timeout interrupt on hc:t1, got %v", runner.interrupted)
	}
}
