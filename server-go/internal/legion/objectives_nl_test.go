package legion

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestNaturalLanguageObjectivesParsingAndExecution(t *testing.T) {
	// 1. Natural language strings are stored in Goal, while explicit shell commands keep Cmd.
	parsedGoalObj, err := jsonx.Parse([]byte(`{"goal":"路由 P99 延迟低于 40ms"}`))
	if err != nil {
		t.Fatal(err)
	}
	objs, err := objectivesFrom([]any{
		"全部单元测试通过且构建无报错",
		"Ensure all API tests pass",
		"go test ./...",
		parsedGoalObj,
		map[string]any{"cmd": "pnpm test", "dir": "web"},
	})
	if err != nil {
		t.Fatalf("objectivesFrom error: %v", err)
	}
	if len(objs) != 5 {
		t.Fatalf("len = %d, want 5", len(objs))
	}
	if objs[0].Goal != "全部单元测试通过且构建无报错" || objs[0].Cmd != "" {
		t.Fatalf("objs[0] = %+v", objs[0])
	}
	if objs[1].Goal != "Ensure all API tests pass" || objs[1].Cmd != "" {
		t.Fatalf("objs[1] = %+v", objs[1])
	}
	if objs[2].Cmd != "go test ./..." || objs[2].Goal != "" {
		t.Fatalf("objs[2] = %+v", objs[2])
	}
	if objs[3].Goal != "路由 P99 延迟低于 40ms" || objs[3].Cmd != "" {
		t.Fatalf("objs[3] = %+v", objs[3])
	}
	if objs[4].Cmd != "pnpm test" || objs[4].Dir != "web" {
		t.Fatalf("objs[4] = %+v", objs[4])
	}

	// 2. runObjective resolves natural-language Goal via AskLLM into an executable check.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(Options{
		File: filepath.Join(t.TempDir(), "legion.json"),
		AskLLM: func(_ context.Context, _, _ string) (string, error) {
			return `{"command":"cat ok.txt","summary":"Verify ok.txt exists"}`, nil
		},
	})
	run := s.runObjective(dir, Objective{Goal: "确认 ok.txt 存在且可读"})
	if !run.OK || run.Goal != "确认 ok.txt 存在且可读" || run.Cmd != "cat ok.txt" {
		t.Fatalf("unexpected resolved run: %+v", run)
	}

	// 3. Qualitative natural-language goal with no test runner falls back to LLM judgment.
	emptyDir := t.TempDir()
	s2 := New(Options{
		File: filepath.Join(t.TempDir(), "legion2.json"),
		AskLLM: func(_ context.Context, sys, _ string) (string, error) {
			if strings.Contains(sys, "acceptance goal") {
				return `{"pass":true,"reason":"Looks clean and matches goal"}`, nil
			}
			return `{"command":"true","reviewGate":true,"summary":"Qualitative review"}`, nil
		},
	})
	qrun := s2.runObjective(emptyDir, Objective{Goal: "界面布局清晰无多余边框"})
	if !qrun.OK || qrun.Goal != "界面布局清晰无多余边框" || qrun.Tail == "" {
		t.Fatalf("unexpected qualitative run: %+v", qrun)
	}
}
