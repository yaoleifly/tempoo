package herdr

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// jobsSession is a Claude Code session with n background tasks, each started,
// followed by pad bytes of other results and told of when done, and a message
// of the user's every tenth.
func jobsSession(tb testing.TB, n, pad int) (path, lastNotice string) {
	tb.Helper()
	path = filepath.Join(tb.TempDir(), "s.jsonl")
	f, err := os.Create(path)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	filler := strings.Repeat("some output of a command; ", pad/26/4+1)
	const at = `"timestamp":"2026-12-28T10:00:00Z"`
	for i := range n {
		if i%10 == 0 {
			fmt.Fprintf(w, `{"type":"user","uuid":"u%d",%s,"message":{"role":"user","content":"message %d"}}`+"\n", i, at, i)
		}
		fmt.Fprintf(w, `{"type":"assistant","uuid":"a%d",%s,"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%06d","name":"Bash","input":{"command":"make part %d"}}]}}`+"\n", i, at, i, i)
		fmt.Fprintf(w, `{"type":"user","uuid":"r%d",%s,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_%06d","content":"Command running in background with ID: job%06d. Output is being written to: /tmp/none"}]}}`+"\n", i, at, i, i)
		for k := range 4 {
			fmt.Fprintf(w, `{"type":"user","uuid":"p%d-%d",%s,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_p%d_%d","content":"%s"}]}}`+"\n", i, k, at, i, k, filler)
		}
		lastNotice = fmt.Sprintf(`{"type":"user","uuid":"n%d",%s,"message":{"role":"user","content":"<task-notification>\n<task-id>job%06d</task-id>\n<tool-use-id>toolu_%06d</tool-use-id>\n<status>completed</status>\n<summary>done</summary>\n</task-notification>"}}`, i, at, i, i)
		w.WriteString(lastNotice + "\n")
	}
	if err := w.Flush(); err != nil {
		tb.Fatal(err)
	}
	return path, lastNotice
}

// jobsKnown waits until the session's jobs are indexed: a notice shows its
// command.
func jobsKnown(tb testing.TB, t *herdrtranscript.Transcript, notice string) {
	tb.Helper()
	for range 1200 {
		items, err := t.Parse([]byte(notice), nil)
		if err != nil || len(items) != 1 || items[0].Kind != "notice" {
			tb.Fatalf("a notice read as %v, %v", items, err)
		}
		if items[0].Tool != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	tb.Fatal("the notice never showed its job")
}

// TestChatTurnsLookUpNoJobs: the marks of what the user said come without a
// look back through the session for each background task (8,544 of them read
// 124 GB of a 1.1 GB session).
func TestChatTurnsLookUpNoJobs(t *testing.T) {
	path, notice := jobsSession(t, 60, 40<<10)
	tr := &herdrtranscript.Transcript{Path: path, Format: herdrtranscript.Claude}
	jobsKnown(t, tr, notice)
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	turns, err := (&TurnIndexes{}).ChatTurns(tr)
	runtime.ReadMemStats(&b)
	if err != nil || len(turns) != 6 || turns[0].Text != "message 0" || turns[5].Text != "message 50" {
		t.Fatalf("turns %v, %v", turns, err)
	}
	// One read buffer and the few lines parsed; a look back took 8 MB a job.
	if got := (b.TotalAlloc - a.TotalAlloc) >> 20; got > 24 {
		t.Errorf("the marks took %d MB of memory", got)
	}
}
