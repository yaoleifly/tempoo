package herdrtranscript

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLastIndexBeforeAcrossChunks(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "scan")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	needle := []byte("NEEDLE-123")
	body := bytes.Repeat([]byte("x"), 3*scanChunk)
	// Across the boundary of the last chunk read.
	at := len(body) - scanChunk - 4
	copy(body[at:], needle)
	if _, err := f.Write(body); err != nil {
		t.Fatal(err)
	}
	got, err := lastIndexBefore(f, needle, int64(len(body)))
	if err != nil || got != int64(at) {
		t.Fatalf("got %d, %v; want %d", got, err, at)
	}
	if got, _ := lastIndexBefore(f, needle, int64(at+len(needle)-1)); got != -1 {
		t.Fatalf("a needle past the limit was found at %d", got)
	}
}

func TestBackgroundCallFarBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"assistant","timestamp":"2026-11-29T10:00:00Z","message":{"content":[{"type":"tool_use","id":"toolu_far","name":"Bash","input":{"command":"sleep 99"}}]}}` + "\n")
	b.WriteString(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_far","content":"Command running in background with ID: job42"}]}}` + "\n")
	pad := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("y", 1<<20) + `"}]}}` + "\n"
	for range 6 {
		b.WriteString(pad)
	}
	// A later mention of the id in text, not a result: skipped.
	b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"started with ID: job42"}]}}` + "\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{Path: path}
	c := tr.backgroundCall("job42", "", -1)
	if c == nil || c.name != "Bash" || !c.hasTime || c.time != "2026-11-29T10:00:00Z" {
		t.Fatalf("call = %+v", c)
	}
	if c := tr.backgroundCall("job42", "toolu_far", -1); c == nil || c.name != "Bash" {
		t.Fatalf("known use: call = %+v", c)
	}
	// Another call named as the job's: none.
	if c := tr.backgroundCall("job42", "toolu_other", -1); c != nil {
		t.Fatalf("other use: call = %+v", c)
	}
	if c := tr.backgroundCall("nope", "", -1); c != nil {
		t.Fatalf("missing job: call = %+v", c)
	}
	// Named before the result: the result is later than the notice.
	if c := tr.backgroundCall("job42", "", 100); c != nil {
		t.Fatalf("notice before the launch: call = %+v", c)
	}
}

// The index never saw a call whose line came before the scan started; it is
// looked for back from the result that named the job.
func TestBackgroundCallUnseenByIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	call := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"make"}}]}}` + "\n"
	result := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"Command running in background with ID: j1"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(call+result), 0o600); err != nil {
		t.Fatal(err)
	}
	s := freshJobIndex()
	indexJobLine(s, []byte(strings.TrimSuffix(result, "\n")), int64(len(call)))
	e := s.jobs["j1"]
	if len(e) != 1 || e[0].use != "tu1" || e[0].callAt != -1 || e[0].at != int64(len(call)) {
		t.Fatalf("%+v", e)
	}
	c := (&Transcript{Path: path}).findBackgroundCall("tu1", &e[0], -1)
	if c == nil || c.name != "Bash" || get(c.input, "command") != "make" {
		t.Fatalf("%+v", c)
	}
}

func TestIndexJobLine(t *testing.T) {
	s := freshJobIndex()
	indexJobLine(s, []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Bash"},{"type":"tool_use","id":"b","name":"Agent"}]}}`), 0)
	if s.calls["a"] != 0 || s.calls["b"] != 0 || len(s.calls) != 2 {
		t.Fatal(s.calls)
	}
	// One result naming two jobs, one of them twice; both calls answered.
	indexJobLine(s, []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"agentId: x1 (ID: x2) agentId: x1"},{"type":"tool_result","tool_use_id":"a","content":""}]}}`), 50)
	if len(s.calls) != 0 {
		t.Fatal(s.calls)
	}
	for _, id := range []string{"x1", "x2"} {
		if e := s.jobs[id]; len(e) != 1 || e[0] != (jobEntry{at: 50, use: "b", callAt: 0}) {
			t.Fatal(id, e)
		}
	}
	// Not JSON, or no result: nothing filed, though the ids are let go.
	s.calls["c"] = 9
	indexJobLine(s, []byte(`{"tool_use_id":"c" with ID: x3`), 60)
	if len(s.jobs) != 2 || len(s.calls) != 0 {
		t.Fatal(s.jobs, s.calls)
	}
}

// TestIndexJobResultHoldsNoLine: a job's name is kept, not the result line
// it was read from.
func TestIndexJobResultHoldsNoLine(t *testing.T) {
	held := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	s := &jobIndex{calls: map[string]int64{}, jobs: map[string][]jobEntry{}}
	was := held()
	for i := range 40 {
		line := fmt.Sprintf(`{"message":{"content":[{"type":"tool_result","tool_use_id":"toolu_%d","content":"Command running in background with ID: b%06d. %s"}]}}`, i, i, strings.Repeat("x", 500_000))
		indexJobResult(s, []byte(line), int64(i))
	}
	if len(s.jobs) != 40 {
		t.Fatalf("%d jobs", len(s.jobs))
	}
	if now := held(); now > was+2<<20 {
		t.Errorf("40 jobs hold %d KB", (now-was)>>10)
	}
	runtime.KeepAlive(s)
}
