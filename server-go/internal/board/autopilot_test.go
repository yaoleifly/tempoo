package board

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "score.txt"), []byte("100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir
}

func TestBoardAgentsUnlockedAndProjectRoundtrip(t *testing.T) {
	dir := initTestGitRepo(t)
	dataFile := filepath.Join(t.TempDir(), "boards.json")
	svc := New(Options{File: dataFile})
	defer svc.Stop()

	// All Herdr coding agents + alma + acp:* should be accepted.
	for _, ag := range []string{"claude", "codex", "pi", "omp", "amp", "opencode", "devin", "hermes", "agy", "grok", "codebuddy", "alma", "acp:custom-runner"} {
		in := jsonx.NewObject()
		in.Set("name", "B-"+ag)
		in.Set("cwd", dir)
		in.Set("agent", ag)
		in.Set("parallel", float64(0))
		b, err := svc.CreateBoard(in)
		if err != nil {
			t.Fatalf("agent %q rejected: %v", ag, err)
		}
		if b.Val("agent") != ag {
			t.Fatalf("got agent %v, want %s", b.Val("agent"), ag)
		}
	}

	// Unknown agent still rejected.
	badIn := jsonx.NewObject()
	badIn.Set("name", "Bad")
	badIn.Set("agent", "unknown-agent")
	if _, err := svc.CreateBoard(badIn); err == nil {
		t.Fatal("expected unknown agent to fail")
	}

	// Declarative verify + autopilot + worktreeBase round-trip cleanly through .alma/boards.json.
	bIn := jsonx.NewObject()
	bIn.Set("name", "AutopilotProj")
	bIn.Set("cwd", dir)
	bIn.Set("project", true)
	bIn.Set("parallel", float64(0))
	bIn.Set("worktreeBase", "origin/main")
	verifyObj := jsonx.NewObject()
	verifyObj.Set("command", "cat score.txt")
	bIn.Set("verify", verifyObj)
	polObj := jsonx.NewObject()
	polObj.Set("enabled", true)
	polObj.Set("maxAttempts", 12)
	bIn.Set("autopilot", polObj)
	if _, err := svc.CreateBoard(bIn); err != nil {
		t.Fatalf("CreateBoard project: %v", err)
	}

	raw, err := os.ReadFile(ProjectFile(dir))
	if err != nil {
		t.Fatalf("read .alma/boards.json: %v", err)
	}
	if !strings.Contains(string(raw), `"worktreeBase": "origin/main"`) || !strings.Contains(string(raw), `"maxAttempts": 12`) {
		t.Fatalf("missing autopilot/worktreeBase in project file:\n%s", string(raw))
	}
}

func TestBoardAutopilotHTTPRoutesEndToEnd(t *testing.T) {
	dir := initTestGitRepo(t)
	h := newFake()
	dataFile := filepath.Join(t.TempDir(), "boards.json")
	runEvents := 0
	svc := New(Options{
		File: dataFile,
		Host: func() Host { return h },
		RunChanged: func(_, _, _, _ string) {
			runEvents++
		},
	})
	defer svc.Stop()

	reg := router.New("")
	svc.Register(reg, "board")

	// 1. Auto-detect verify presets from repo folder.
	w, _ := routetest.Do(t, reg, http.MethodGet, "/api/boards/detect-verify?dir="+dir, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"go-test"`) {
		t.Fatalf("detect-verify failed (%d): %s", w.Code, w.Body.String())
	}

	// 2. Create board + import program.md.
	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards", `{"name":"Perf","cwd":"`+dir+`","parallel":0}`)
	if w.Code != 200 {
		t.Fatalf("create board (%d): %s", w.Code, w.Body.String())
	}
	bv, _ := jsonx.Parse(w.Body.Bytes())
	bo, _ := jsonx.AsObject(bv)
	boardObj, _ := jsonx.AsObject(bo.Val("board"))
	bid, _ := boardObj.Val("id").(string)

	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/"+bid+"/import-program",
		`{"content":"# Speedup\nRun `+"`uv run train.py`"+` and minimize val_bpb with simplicity criterion. Only edit train.py, never prepare.py."}`)
	if w.Code != 200 {
		t.Fatalf("import-program (%d): %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"val_bpb"`) || !strings.Contains(w.Body.String(), `"prepare.py"`) {
		t.Fatalf("import-program unexpected body: %s", w.Body.String())
	}

	// 3. Create card with real local verify command & start autopilot via HTTP.
	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/"+bid+"/cards",
		`{"title":"Optimize score","verify":{"command":"cat score.txt","metric":{"name":"score","parser":"regex","pattern":"([0-9.]+)","direction":"lower","target":50}},"autopilot":{"enabled":true,"maxAttempts":5}}`)
	if w.Code != 200 {
		t.Fatalf("add card (%d): %s", w.Code, w.Body.String())
	}
	cv, _ := jsonx.Parse(w.Body.Bytes())
	co, _ := jsonx.AsObject(cv)
	cardObj, _ := jsonx.AsObject(co.Val("card"))
	cid, _ := cardObj.Val("id").(string)

	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/cards/"+cid+"/run/start", `{}`)
	if w.Code != 200 {
		t.Fatalf("start run (%d): %s", w.Code, w.Body.String())
	}
	svc.Wait()

	// Verify run detail & overview & board runs routes.
	w, _ = routetest.Do(t, reg, http.MethodGet, "/api/boards/cards/"+cid+"/run", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"baselineMetric":100`) {
		t.Fatalf("get run (%d): %s", w.Code, w.Body.String())
	}

	// Queue an idea.
	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/cards/"+cid+"/run/queue", `{"text":"Try halving loop count","tag":"perf"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Try halving loop count") {
		t.Fatalf("queue idea (%d): %s", w.Code, w.Body.String())
	}

	// Simulate edit in track worktree -> checkpoint verify -> target reached (40 <= 50)!
	rw, _ := routetest.Do(t, reg, http.MethodGet, "/api/boards/cards/"+cid+"/run", "")
	runV, _ := jsonx.Parse(rw.Body.Bytes())
	runRoot, _ := jsonx.AsObject(runV)
	runState, _ := jsonx.AsObject(runRoot.Val("run"))
	tracks, _ := runState.Val("tracks").([]any)
	if len(tracks) == 0 {
		t.Fatalf("expected >= 1 track")
	}
	tr0, _ := jsonx.AsObject(tracks[0])
	wtPath, _ := tr0.Val("worktreePath").(string)
	if wtPath == "" {
		t.Fatalf("expected track worktreePath")
	}
	if err := os.WriteFile(filepath.Join(wtPath, "score.txt"), []byte("40\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/cards/"+cid+"/run/check", `{"hypothesis":"Drop score to 40","tag":"perf"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"kept"`) {
		t.Fatalf("check run (%d): %s", w.Code, w.Body.String())
	}

	// Inspect attempt diff.
	attV, _ := jsonx.Parse(w.Body.Bytes())
	attRoot, _ := jsonx.AsObject(attV)
	attObj, _ := jsonx.AsObject(attRoot.Val("attempt"))
	attID, _ := attObj.Val("id").(string)

	w, _ = routetest.Do(t, reg, http.MethodGet, "/api/boards/cards/"+cid+"/run/attempts/"+attID, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "-100") || !strings.Contains(w.Body.String(), "+40") {
		t.Fatalf("attempt detail diff (%d): %s", w.Code, w.Body.String())
	}

	// Overview & board runs endpoints.
	w, _ = routetest.Do(t, reg, http.MethodGet, "/api/boards/overview", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"Optimize score"`) {
		t.Fatalf("overview (%d): %s", w.Code, w.Body.String())
	}
	w, _ = routetest.Do(t, reg, http.MethodGet, "/api/boards/"+bid+"/runs", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"totalKept":1`) {
		t.Fatalf("board runs (%d): %s", w.Code, w.Body.String())
	}

	// Land winning branch back onto main and verify score.txt on main == 40.
	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/cards/"+cid+"/run/land", `{"strategy":"merge","markDone":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("land run (%d): %s", w.Code, w.Body.String())
	}
	gotMain, _ := os.ReadFile(filepath.Join(dir, "score.txt"))
	if strings.TrimSpace(string(gotMain)) != "40" {
		t.Fatalf("main score.txt after land = %q, want 40", string(gotMain))
	}
	if runEvents == 0 {
		t.Fatalf("expected RunChanged callbacks to fire")
	}
}

func TestBoardAutopilotZeroManualVerifyCommandWithLLM(t *testing.T) {
	dir := initTestGitRepo(t)
	h := newFake()
	dataFile := filepath.Join(t.TempDir(), "boards.json")
	llmCalls := 0
	svc := New(Options{
		File: dataFile,
		Host: func() Host { return h },
		Review: func(_ context.Context, _, _ string, _ string) (string, error) {
			llmCalls++
			return `{"command":"cat score.txt","metric":{"name":"score","parser":"regex","pattern":"([0-9.]+)","direction":"lower"},"summary":"Auto-detected score check"}`, nil
		},
	})
	defer svc.Stop()

	reg := router.New("")
	svc.Register(reg, "board")

	// 1. POST /api/boards/detect-verify previews & dry-runs via LLM.
	w, _ := routetest.Do(t, reg, http.MethodPost, "/api/boards/detect-verify",
		`{"dir":"`+dir+`","title":"Lower score","dryRun":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"source":"llm"`) || !strings.Contains(w.Body.String(), `"cat score.txt"`) {
		t.Fatalf("POST detect-verify failed (%d): %s", w.Code, w.Body.String())
	}

	// 2. Create a board and card with ZERO manual verify command, and start Autopilot directly!
	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards", `{"name":"AutoZero","cwd":"`+dir+`","parallel":0,"autopilot":{"enabled":true}}`)
	if w.Code != 200 {
		t.Fatalf("create board (%d): %s", w.Code, w.Body.String())
	}
	bv, _ := jsonx.Parse(w.Body.Bytes())
	bo, _ := jsonx.AsObject(bv)
	boardObj, _ := jsonx.AsObject(bo.Val("board"))
	bid, _ := boardObj.Val("id").(string)

	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/"+bid+"/cards", `{"title":"Speed up score"}`)
	if w.Code != 200 {
		t.Fatalf("add card (%d): %s", w.Code, w.Body.String())
	}
	cv, _ := jsonx.Parse(w.Body.Bytes())
	co, _ := jsonx.AsObject(cv)
	cardObj, _ := jsonx.AsObject(co.Val("card"))
	cid, _ := cardObj.Val("id").(string)

	w, _ = routetest.Do(t, reg, http.MethodPost, "/api/boards/cards/"+cid+"/run/start", `{}`)
	if w.Code != 200 {
		t.Fatalf("start run without manual verify failed (%d): %s", w.Code, w.Body.String())
	}
	svc.Wait()

	w, _ = routetest.Do(t, reg, http.MethodGet, "/api/boards/cards/"+cid+"/run", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"autoGenerated":true`) || !strings.Contains(w.Body.String(), `"baselineMetric":100`) {
		t.Fatalf("expected auto-resolved verify & baseline 100 (%d): %s", w.Code, w.Body.String())
	}
	if llmCalls < 2 {
		t.Fatalf("expected LLM resolver to run for preview and start, got %d calls", llmCalls)
	}
}
