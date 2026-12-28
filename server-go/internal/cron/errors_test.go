package cron

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// A failure's text can quote a whole request: the history keeps its two ends
// (postmortem/546).
func TestLongErrorIsKeptByItsEnds(t *testing.T) {
	h := newHarness(t)
	job := h.reminder("main", "2026-09-12T16:07:27Z")
	long := "It broke: " + strings.Repeat("x", 60_000) + " (the reason)"
	h.do(func(t *task) { h.s.recordRun(t, job.Val("id"), nil, long, "") })
	e, _ := h.runError(job).(string)
	if len(e) > 4100 || !strings.HasPrefix(e, "It broke: xxx") || !strings.HasSuffix(e, "xxx (the reason)") || !strings.Contains(e, "characters left out") {
		t.Fatalf("kept %d characters: %.60q", len(e), e)
	}
	if keptError(e) != e {
		t.Fatal("a shortened error is shortened again")
	}
	for _, s := range []string{"", "short", strings.Repeat("错", 4000)} {
		if keptError(s) != s {
			t.Fatalf("%d characters were shortened", len([]rune(s)))
		}
	}
	zh := keptError(strings.Repeat("错误🙂", 9000))
	if n := len(utf16.Encode([]rune(zh))); n > 4064 || keptError(zh) != zh {
		t.Fatalf("kept %d units, or shortened twice", n)
	}
}

// An older history is brought down once, and nothing else in it changes.
func TestOldHistoryIsShortenedOnce(t *testing.T) {
	dir := t.TempDir()
	var runs []map[string]any
	for i := range 200 {
		runs = append(runs, map[string]any{
			"id": fmt.Sprintf("r%03d", i), "jobId": fmt.Sprintf("gone%d", i%2),
			"startedAt": fmt.Sprintf("2026-01-01T00:%02d:%02d.000Z", i/60, i%60), "completedAt": "2026-01-01T09:00:00.000Z",
			"result": nil, "error": fmt.Sprintf("run %d failed: ", i) + strings.Repeat("quoted request ", 4000),
		})
	}
	old, _ := json.Marshal(runs)
	for name, b := range map[string][]byte{"jobs.json": []byte("[]"), "runs.json": old} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []byte {
		b, err := os.ReadFile(filepath.Join(dir, "runs.json"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	newHarnessIn(t, dir)
	first := read()
	if len(first)*10 > len(old) {
		t.Fatalf("%d bytes became %d", len(old), len(first))
	}
	var now []map[string]any
	if err := json.Unmarshal(first, &now); err != nil || len(now) != 200 {
		t.Fatalf("%d runs left, %v", len(now), err)
	}
	by := map[any]map[string]any{}
	for _, r := range now {
		by[r["id"]] = r
	}
	for i, r := range runs {
		n := by[r["id"]]
		if n["jobId"] != r["jobId"] || n["startedAt"] != r["startedAt"] || !strings.HasPrefix(n["error"].(string), fmt.Sprintf("run %d failed: quoted", i)) {
			t.Fatalf("run %d changed", i)
		}
	}
	newHarnessIn(t, dir)
	if string(read()) != string(first) {
		t.Fatal("a second start changed the history again")
	}
}
