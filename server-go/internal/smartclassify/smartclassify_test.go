package smartclassify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestReclusterIncrementalAndPersistence(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "smart.json")

	sessions := []SessionInput{
		{ID: "t1", Title: "Fix OAuth refresh loop", Workspace: "alma", Snippet: "Token expires after 1h"},
		{ID: "t2", Title: "Fix sidebar flickers on resize", Workspace: "alma", Snippet: "MyGo layout shift"},
		{ID: "t3", Title: "Release v0.4.3180 Android APK", Workspace: "alma", Snippet: "Build signed APK and update site"},
	}
	active := map[string]bool{"t1": true, "t2": true, "t3": true}

	var calls atomic.Int32
	var emitted []State
	now := time.UnixMilli(1_700_000_000_000)

	svc := &Service{
		Kind:      "alma",
		StateFile: file,
		Now:       func() time.Time { return now },
		Collect: func(context.Context) ([]SessionInput, map[string]bool, error) {
			return sessions, active, nil
		},
		Generate: func(_ context.Context, _ string, prompt string) (string, string, error) {
			n := calls.Add(1)
			if n == 1 {
				return "```json\n{\"categories\":[{\"id\":\"bug_fixes\",\"name\":\"Bug Fixes\",\"icon\":\"bug\",\"description\":\"Fixes\"},{\"id\":\"release\",\"name\":\"Releases\",\"icon\":\"rocket\",\"description\":\"Shipping\"}],\"assignments\":{\"t1\":\"bug_fixes\",\"t2\":\"bug_fixes\",\"t3\":\"release\"}}\n```", "openai:gpt-4o-mini", nil
			}
			// Incremental batch should only see t4!
			if strings.Contains(prompt, `"t1"`) || !strings.Contains(prompt, `"t4"`) {
				return "", "", fmt.Errorf("expected only dirty t4 in incremental prompt, got: %s", prompt)
			}
			return `{"categories":[],"assignments":{"t4":"bug_fixes"}}`, "openai:gpt-4o-mini", nil
		},
		OnChange: func(st State) {
			emitted = append(emitted, st)
		},
	}

	// 1. Initial classify (incremental auto-promotes to recluster when empty).
	st, err := svc.Classify(context.Background(), "incremental", "en")
	if err != nil {
		t.Fatalf("initial classify failed: %v", err)
	}
	if calls.Load() != 1 || st.Running || st.ErrorCode != "" {
		t.Fatalf("unexpected initial state: calls=%d state=%+v", calls.Load(), st)
	}
	if len(st.Categories) != 2 || st.Assignments["t1"].CategoryID != "bug_fixes" || st.Assignments["t3"].CategoryID != "release" {
		t.Fatalf("unexpected categories/assignments: %+v", st)
	}
	if len(emitted) < 2 || !emitted[0].Running || emitted[len(emitted)-1].Running {
		t.Fatalf("expected running->done emissions, got %d", len(emitted))
	}

	// 2. Second incremental run with nothing changed makes 0 LLM calls.
	st2, err := svc.Classify(context.Background(), "incremental", "en")
	if err != nil {
		t.Fatalf("noop incremental failed: %v", err)
	}
	if calls.Load() != 1 || len(st2.Assignments) != 3 {
		t.Fatalf("expected 0 extra LLM calls, got calls=%d", calls.Load())
	}

	// 3. Add a new session t4: incremental classifies only t4 into existing taxonomy.
	sessions = append(sessions, SessionInput{ID: "t4", Title: "Crash on empty prompt", Workspace: "alma"})
	active["t4"] = true
	st3, err := svc.Classify(context.Background(), "incremental", "en")
	if err != nil {
		t.Fatalf("incremental t4 failed: %v", err)
	}
	if calls.Load() != 2 || st3.Assignments["t4"].CategoryID != "bug_fixes" {
		t.Fatalf("expected t4 assigned to bug_fixes, got calls=%d state=%+v", calls.Load(), st3)
	}

	// 4. Reload from disk: categories and assignments persist cleanly.
	reloaded := &Service{Kind: "alma", StateFile: file}
	snap := reloaded.Snapshot()
	if len(snap.Categories) != 2 || snap.Assignments["t4"].CategoryID != "bug_fixes" || snap.Running {
		t.Fatalf("disk reload mismatch: %+v", snap)
	}
}

func TestLockedOverridePreservedAcrossRecluster(t *testing.T) {
	sessions := []SessionInput{
		{ID: "t1", Title: "Fix login"},
		{ID: "t2", Title: "Design landing page"},
	}
	active := map[string]bool{"t1": true, "t2": true}

	svc := &Service{
		Kind: "herdr",
		Collect: func(context.Context) ([]SessionInput, map[string]bool, error) {
			return sessions, active, nil
		},
		Generate: func(_ context.Context, _ string, prompt string) (string, string, error) {
			if strings.Contains(prompt, "Pinned categories") {
				// Recluster after t1 was manually locked into "design": t1 must NOT be sent as unlocked.
				if strings.Contains(prompt, `id="t1"`) {
					return "", "", errors.New("locked session t1 should not be reclustered")
				}
				return `{"categories":[{"id":"ui","name":"UI","icon":"palette"}],"assignments":{"t2":"ui"}}`, "mock:1", nil
			}
			return `{"categories":[{"id":"auth","name":"Auth","icon":"bug"},{"id":"design","name":"Design","icon":"palette"}],"assignments":{"t1":"auth","t2":"design"}}`, "mock:1", nil
		},
	}

	if _, err := svc.Classify(context.Background(), "recluster", "en"); err != nil {
		t.Fatal(err)
	}
	// Manually move t1 to "design" (locks it).
	st, err := svc.Assign("t1", "design")
	if err != nil || !st.Assignments["t1"].Locked || st.Assignments["t1"].CategoryID != "design" {
		t.Fatalf("assign failed: err=%v st=%+v", err, st)
	}
	// Recluster must keep t1 locked in "design".
	st, err = svc.Classify(context.Background(), "recluster", "en")
	if err != nil {
		t.Fatalf("recluster failed: %v", err)
	}
	if st.Assignments["t1"].CategoryID != "design" || !st.Assignments["t1"].Locked {
		t.Fatalf("locked assignment was lost: %+v", st.Assignments["t1"])
	}
	if st.Assignments["t2"].CategoryID != "ui" {
		t.Fatalf("unlocked t2 not updated: %+v", st.Assignments["t2"])
	}
}

func TestNoModelAndTransientErrorPreserveExisting(t *testing.T) {
	failErr := ErrNoModel
	svc := &Service{
		Kind: "alma",
		Collect: func(context.Context) ([]SessionInput, map[string]bool, error) {
			return []SessionInput{{ID: "t1", Title: "Hello"}}, map[string]bool{"t1": true}, nil
		},
		Generate: func(context.Context, string, string) (string, string, error) {
			if failErr != nil {
				return "", "", failErr
			}
			return `{"categories":[{"id":"gen","name":"General","icon":"message"}],"assignments":{"t1":"gen"}}`, "mock:1", nil
		},
	}

	st, _ := svc.Classify(context.Background(), "recluster", "en")
	if st.ErrorCode != "no_tool_model" {
		t.Fatalf("expected no_tool_model, got %+v", st)
	}

	failErr = nil
	st, err := svc.Classify(context.Background(), "recluster", "en")
	if err != nil || len(st.Categories) != 1 || st.ErrorCode != "" {
		t.Fatalf("expected recovery, got err=%v st=%+v", err, st)
	}

	failErr = errors.New("upstream 503")
	st, _ = svc.Classify(context.Background(), "recluster", "en")
	if st.ErrorCode != "failed" || len(st.Categories) != 1 || st.Assignments["t1"].CategoryID != "gen" {
		t.Fatalf("transient failure should preserve existing categories: %+v", st)
	}
}

func TestHTTPRoutes(t *testing.T) {
	reg := router.New("")
	svc := &Service{
		Kind: "alma",
		Collect: func(context.Context) ([]SessionInput, map[string]bool, error) {
			return []SessionInput{
				{ID: "t1", Title: "Build API"},
				{ID: "t2", Title: "Write docs"},
			}, map[string]bool{"t1": true, "t2": true}, nil
		},
		Generate: func(context.Context, string, string) (string, string, error) {
			return `{"categories":[{"id":"api","name":"API","icon":"code"},{"id":"docs","name":"Docs","icon":"book"}],"assignments":{"t1":"api","t2":"docs"}}`, "mock:1", nil
		},
	}
	svc.Register(reg, Group, "/api/smart-categories")

	// GET initially empty.
	got := routetest.Obj(t, reg, "GET", "/api/smart-categories", "", 200)
	if cats, _ := got.Val("categories").([]any); len(cats) != 0 {
		t.Fatalf("expected empty categories, got %v", got)
	}

	// POST /classify sync.
	res := routetest.Obj(t, reg, "POST", "/api/smart-categories/classify", `{"mode":"recluster","sync":true}`, 200)
	var st State
	if err := json.Unmarshal([]byte(res.String()), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Categories) != 2 || st.Assignments["t1"].CategoryID != "api" {
		t.Fatalf("unexpected sync classify response: %+v", st)
	}

	// PUT rename.
	res = routetest.Obj(t, reg, "PUT", "/api/smart-categories", `{"rename":{"id":"api","name":"Backend API"}}`, 200)
	if !strings.Contains(res.String(), `"Backend API"`) {
		t.Fatalf("rename did not apply: %s", res.String())
	}

	// PUT assign.
	res = routetest.Obj(t, reg, "PUT", "/api/smart-categories", `{"assign":{"id":"t2","categoryId":"api"}}`, 200)
	if err := json.Unmarshal([]byte(res.String()), &st); err != nil {
		t.Fatal(err)
	}
	if st.Assignments["t2"].CategoryID != "api" || !st.Assignments["t2"].Locked {
		t.Fatalf("assign did not lock t2: %+v", st.Assignments["t2"])
	}

	// PUT remove.
	res = routetest.Obj(t, reg, "PUT", "/api/smart-categories", `{"remove":{"id":"docs"}}`, 200)
	if err := json.Unmarshal([]byte(res.String()), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Categories) != 1 {
		t.Fatalf("remove did not drop docs: %+v", st.Categories)
	}
}
