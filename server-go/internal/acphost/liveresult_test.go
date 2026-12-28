package acphost

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/store"
)

// A result the running turn's stream carries is kept for that stream only: the
// turn sends it to the clients and saves the reply. Written into the stored row
// here too, it read, rewrote and re-sent the whole reply for every tool call
// (postmortem 709).
func TestLiveResultIsLeftToTheTurn(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, message TEXT, timestamp TEXT)`); err != nil {
		t.Fatal(err)
	}
	part := func(id string) string {
		return `{"id":"m","role":"assistant","parts":[{"type":"tool-Bash","toolCallId":"` + id + `","state":"input-available","input":{}}]}`
	}
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('m1','th',?,'1'), ('m2','th',?,'2'), ('m3','th','not json','3')`, part("c1"), part("c2_dup_1")); err != nil {
		t.Fatal(err)
	}
	h, hooks := newHost(t, &fakeAgent{}, db)
	live := true
	h.d.LiveTurn = func(id string) bool { return live && id == "th" }
	done := func(id string, inStream bool) {
		h.onToolResult(acpsession.ToolExecutionResult{ToolCallID: id, ToolName: "Bash", Status: "completed", ThreadID: "th", Output: "out", InStream: inStream})
	}

	done("c1", true)
	if n := len(hooks.ops()); n != 0 {
		t.Fatalf("a live turn's result went to the stored row: %+v", hooks.ops())
	}
	if r, ok := h.side.Get("c1"); !ok || r.Output != "out" {
		t.Fatalf("the turn can't look the result up: %+v %v", r, ok)
	}

	// One the stream doesn't hold, and one after the turn, go to the row that
	// has the call, whatever else the chat has.
	done("c1", false)
	live = false
	done("c2", true)
	ops := hooks.ops()
	if len(ops) != 2 || !strings.Contains(ops[0].body, `"messageId":"m1"`) || !strings.Contains(ops[1].body, `"messageId":"m2"`) {
		t.Fatalf("late results %+v", ops)
	}
}

func TestPlainID(t *testing.T) {
	for id, want := range map[string]bool{"call_1-a.b:c": true, "": false, `a"b`: false, "a b": false, "调用": false, "a/b": false} {
		if plainID(id) != want {
			t.Errorf("plainID(%q) = %v", id, !want)
		}
	}
}
