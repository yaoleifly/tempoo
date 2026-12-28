package herdr

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const (
	ompUser   = `{"type":"message","id":"u","timestamp":"2026-12-27T00:00:00.000Z","message":{"role":"user","content":"fix it"}}`
	ompDone   = `{"type":"message","id":"a","timestamp":"2026-12-27T00:00:10.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Fixed."}],"stopReason":"stop"}}`
	ompTool   = `{"type":"message","id":"b","timestamp":"2026-12-27T00:00:10.000Z","message":{"role":"assistant","content":[],"stopReason":"toolUse"}}`
	ompTodo   = `{"type":"custom","customType":"todo_hud_state","timestamp":"2026-12-27T00:00:10.500Z","data":{}}`
	ompAdvise = `{"type":"custom_message","customType":"advisor","timestamp":"2026-12-27T00:00:10.500Z","content":"x"}`
	ompTitle  = `{"type":"model_usage","purpose":"title","timestamp":"2026-12-27T00:00:10.600Z","stopReason":"stop","completion":{"reply":"A title"}}`
)

func ompRow(rest string) string {
	return `{"type":"model_usage","purpose":"composer-prediction","timestamp":"2026-12-27T00:00:15.000Z",` + rest + `}`
}

func ompSays(reply string) string {
	return ompRow(`"stopReason":"stop","completion":{"reply":` + js(reply) + `,"offered":true}`)
}

func TestReadOmpPrediction(t *testing.T) {
	at := float64(time.Date(2026, 12, 27, 0, 0, 10, 0, time.UTC).UnixMilli())
	own := func(s ...string) OmpPrediction { return OmpPrediction{Replies: s, Row: true} }
	cases := map[string]struct {
		lines []string
		want  OmpPrediction
	}{
		"its own":            {[]string{ompUser, ompDone, ompSays("Run the tests")}, own("Run the tests")},
		"rows between":       {[]string{ompUser, ompDone, ompTodo, ompAdvise, ompTitle, ompSays("继续"), ompTodo}, own("继续")},
		"quoted":             {[]string{ompDone, ompSays(" “提交并  推送” ")}, own("提交并 推送")},
		"a list":             {[]string{ompDone, ompSays("Options:\n1. Push it\n- `Tag it`\n* push it\n2) Ship it\n3. Drop it")}, own("Push it", "Tag it", "Ship it")},
		"declined":           {[]string{ompDone, ompSays("NO_PREDICTION")}, own()},
		"declined, then one": {[]string{ompDone, ompSays("Push it\nNO_PREDICTION")}, own("Push it")},
		"rambling":           {[]string{ompDone, ompSays(strings.Repeat("a", 501))}, own()},
		"not offered":        {[]string{ompDone, ompRow(`"stopReason":"stop","completion":{"reply":"Push it","offered":false}`)}, own()},
		"moved on":           {[]string{ompDone, ompRow(`"stopReason":"stop","activeLeafId":"x","completion":{"reply":"Push it"}`)}, own()},
		"timed out":          {[]string{ompDone, ompRow(`"stopReason":"aborted","completion":{"reply":""}`)}, own()},
		"no completion":      {[]string{ompDone, ompRow(`"stopReason":"stop"`)}, own()},
		"at work":            {[]string{ompDone, ompSays("Push it"), ompUser}, OmpPrediction{}},
		"a tool runs":        {[]string{ompDone, ompSays("Push it"), ompUser, ompTool}, OmpPrediction{}},
		"compacted":          {[]string{ompDone, ompSays("Push it"), `{"type":"compaction","timestamp":"2026-12-27T00:00:20.000Z"}`}, OmpPrediction{}},
		"a note of a tool":   {[]string{ompDone, ompSays("Push it"), `{"type":"custom_message","customType":"async-result"}`}, OmpPrediction{}},
		"writing it":         {[]string{ompDone, ompSays("Push it"), ompUser, ompDone, ompTodo}, OmpPrediction{Pending: true, At: at}},
		"declined before":    {[]string{ompDone, ompSays("NO_PREDICTION"), ompUser, ompDone}, OmpPrediction{Pending: true, At: at}},
		"switched off since": {[]string{ompDone, ompSays("Push it"), ompUser, ompDone, ompUser, ompDone, ompUser, ompDone}, OmpPrediction{}},
		"its first turn":     {[]string{ompUser, ompDone, ompTodo}, OmpPrediction{Unknown: true, At: at}},
		"half a row":         {[]string{ompDone, ompSays("Push it"), `{"type":"custom","cus`}, own("Push it")},
		"nothing":            {nil, OmpPrediction{}},
	}
	for name, c := range cases {
		if got := ReadOmpPrediction(c.lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// ompTurn is a finished turn that ended ago.
func ompTurn(ago time.Duration) string {
	return strings.Replace(ompDone, "2026-12-27T00:00:10.000Z", time.Now().Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z"), 1)
}

func writeLines(t *testing.T, file string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(strings.Join(lines, "\n") + "\n")
	f.Close()
}

// The turn's prediction comes some seconds after its last message: it is
// waited for where omp does write them, and not where it doesn't.
func TestOmpRepliesWaits(t *testing.T) {
	dir := t.TempDir()
	quick := func(name, file string, predicts *atomic.Bool, want []string) {
		t.Helper()
		from := time.Now()
		if got := OmpReplies(context.Background(), file, predicts); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		if d := time.Since(from); d > 250*time.Millisecond {
			t.Errorf("%s took %v", name, d)
		}
	}
	var known atomic.Bool
	first := filepath.Join(dir, "first.jsonl")
	writeLines(t, first, ompUser, ompTurn(0))
	quick("omp never seen predicting", first, &known, nil)
	quick("no such file", filepath.Join(dir, "none.jsonl"), &known, nil)

	file := filepath.Join(dir, "s.jsonl")
	writeLines(t, file, ompUser, ompDone, ompSays("Push it"))
	quick("ready", file, &known, []string{"Push it"})
	if !known.Load() {
		t.Error("omp was seen predicting")
	}
	writeLines(t, file, ompUser, ompTurn(0))
	go func() {
		time.Sleep(400 * time.Millisecond)
		writeLines(t, file, ompTodo, ompSays("Run the tests"))
	}()
	if got := OmpReplies(context.Background(), file, &known); !reflect.DeepEqual(got, []string{"Run the tests"}) {
		t.Errorf("waited for: %q", got)
	}
	// Seen predicting, so the first turn of another chat is waited for too.
	ctx, stop := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer stop()
	from := time.Now()
	if got := OmpReplies(ctx, first, &known); got != nil || time.Since(from) < 300*time.Millisecond {
		t.Errorf("first turn: %q after %v", got, time.Since(from))
	}
	// Past omp's own limit there is nothing to wait for.
	writeLines(t, file, ompUser, ompTurn(ompPredictionWait+time.Second))
	quick("late", file, &known, nil)
	if !known.Load() {
		t.Error("one missed turn doesn't tell omp off")
	}
	old := filepath.Join(dir, "old.jsonl")
	writeLines(t, old, ompUser, ompTurn(ompPredictionWait+time.Second))
	quick("old", old, &known, nil)
}

// POST /api/herdr/replies in an omp chat: omp's own first, the tool model
// for a turn omp offers nothing for.
func TestRepliesRouteOmpFirst(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	const id = "019b5d6e-0000-7000-8000-000000000001"
	file := filepath.Join(home, ".omp", "agent", "sessions", "-w", "2026-12-27T00-00-00-000Z_"+id+".jsonl")
	os.MkdirAll(filepath.Dir(file), 0o755)
	writeLines(t, file, `{"type":"session","version":3,"id":"`+id+`","timestamp":"2026-12-27T00:00:00.000Z","cwd":"/w"}`, ompUser, ompDone, ompSays("Run the tests"))
	snap := jobj(t, `{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"omp","agent_status":"idle","cwd":"/w","agent_session":{"agent":"omp","kind":"id","value":"`+id+`"}}]}`)
	clock, timers := newFakeClock(), &runtimeTimers{}
	var on atomic.Bool
	on.Store(true)
	asked := 0
	r := NewRuntime(RuntimeOptions{
		DataDir: dir, Old: snapsClient(snap), NoCore: true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
		RepliesOn:       on.Load,
		WriteReplies: func(context.Context, string) (string, bool, error) {
			asked++
			return `{"replies":["From the tool model"]}`, true, nil
		},
	})
	r.Start()
	t.Cleanup(r.Stop)
	clock.Advance(2e9)
	r.Listener.Wait()
	reg := router.New("")
	(&Service{DataDir: dir, Hub: newHub().hub, Runtime: r}).Register(reg)
	const reply = "The login is fixed in all three clients and the tests pass. Shall I open the pull request now?"
	ask := func(agent string) any {
		return routetest.Obj(t, reg, "POST", "/api/herdr/replies", `{"reply":`+js(reply)+`,"ask":"fix it","pane_id":"w1:p1","agent":"`+agent+`"}`, 200)
	}
	wantJSON(t, ask("omp"), `{"replies":["Run the tests"],"made":true}`)
	if asked != 0 {
		t.Errorf("the tool model was asked %d times", asked)
	}
	writeLines(t, file, ompUser, ompDone, ompSays("NO_PREDICTION"))
	wantJSON(t, ask("omp"), `{"replies":["From the tool model"],"made":true}`)
	writeLines(t, file, ompUser, ompDone, ompSays("Ship it"))
	wantJSON(t, ask("omp"), `{"replies":["Ship it"],"made":true}`)
	on.Store(false)
	wantJSON(t, ask("omp"), `{"replies":[],"made":false,"reason":"off"}`)
	if asked != 1 {
		t.Errorf("the tool model was asked %d times", asked)
	}
}
