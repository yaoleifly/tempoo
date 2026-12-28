package threadshttp

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestTurnInsertRequest(t *testing.T) {
	req, ok := turnInsertRequest("t", "t--m", []byte(`{}`), []byte(`{"parentId":"u1","slotId":null,"depth":2,"appendToActivePath":true}`))
	if !ok || req.Row.ParentID == nil || *req.Row.ParentID != "u1" || req.Row.SlotID != "t--m" || req.Row.Depth != 2 || !req.AppendToActivePath || req.ReplaceAt != "" || req.Role != "assistant" {
		t.Fatalf("append: %+v %v", req, ok)
	}
	req, ok = turnInsertRequest("t", "t--m", []byte(`{}`), []byte(`{"parentId":null,"slotId":"s","depth":0,"replaceAtMessageId":"t--old"}`))
	if !ok || req.Row.ParentID != nil || req.Row.SlotID != "s" || req.AppendToActivePath || req.ReplaceAt != "t--old" {
		t.Fatalf("retry: %+v %v", req, ok)
	}
	if req, ok = turnInsertRequest("t", "t--m", []byte(`{}`), []byte(`{}`)); !ok || req.Row.SlotID != "t--m" || req.Row.ParentID != nil {
		t.Fatalf("none: %+v %v", req, ok)
	}
	for _, bad := range []string{`{"metadata":{}}`, `{"parentToolCallId":"x"}`, `{"depth":"1"}`, `{"parentId":1}`, `[]`, `x`} {
		if _, ok := turnInsertRequest("t", "t--m", []byte(`{}`), []byte(bad)); ok {
			t.Errorf("%s: want Node's op", bad)
		}
	}
}

func TestInsertAndStopTurnAssistant(t *testing.T) {
	db, _, svc := setupB26(t)
	thread(t, db, "t", "T", `{"activePath":["t--u1"]}`)
	message(t, db, "t--u1", "t", "t--u1", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
	ctx := context.Background()
	stored := []byte(`{"id":"m","role":"assistant","parts":[{"type":"text","text":"hi","state":"streaming"}]}`)

	// No Reindex: nothing is written.
	if row, written := svc.InsertTurnAssistant(ctx, "t", "t--m", stored, []byte(`{"parentId":"t--u1","slotId":null,"depth":1,"appendToActivePath":true}`), nil); row != nil || written {
		t.Fatalf("no reindex: %v %v", row, written)
	}
	var reindexed []string
	svc.Reindex = func(_ context.Context, _ *sql.DB, id string) (bool, error) {
		reindexed = append(reindexed, id)
		return true, nil
	}
	exec(t, db, `INSERT INTO gallery_images (id, message_id) VALUES ('g', 't--m')`)
	secs := 1.5
	row, written := svc.InsertTurnAssistant(ctx, "t", "t--m", stored, []byte(`{"parentId":"t--u1","slotId":null,"depth":1,"appendToActivePath":true}`), &secs)
	if row == nil || !written {
		t.Fatalf("insert: %v %v", row, written)
	}
	got := string(jsonx.Marshal(row))
	for _, want := range []string{`"id":"t--m"`, `"threadId":"t"`, `"parentId":"t--u1"`, `"slotId":"t--m"`, `"depth":1`, `"reasoningDuration":1.5`, `"text":"hi"`} {
		if !strings.Contains(got, want) {
			t.Errorf("message_added row lacks %s: %s", want, got)
		}
	}
	var meta string
	if err := db.QueryRow(`SELECT metadata FROM chat_threads WHERE id = 't'`).Scan(&meta); err != nil || !strings.Contains(meta, `"activePath":["t--u1","t--m"]`) {
		t.Fatalf("path: %s %v", meta, err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM gallery_images WHERE message_id = 't--m'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("gallery sync: %d %v", n, err)
	}
	if strings.Join(reindexed, ",") != "t--m" {
		t.Fatalf("reindexed %v", reindexed)
	}
	// An existing row is Node's op (its update path).
	if row, written := svc.InsertTurnAssistant(ctx, "t", "t--m", stored, []byte(`{"parentId":"t--u1","slotId":null,"depth":1,"appendToActivePath":true}`), nil); row != nil || written {
		t.Fatalf("again: %v %v", row, written)
	}
	// Options Go does not reproduce: Node's op.
	if row, written := svc.InsertTurnAssistant(ctx, "t", "t--m2", stored, []byte(`{"metadata":{}}`), nil); row != nil || written {
		t.Fatalf("metadata option: %v %v", row, written)
	}

	settled := []byte(`{"id":"m","role":"assistant","parts":[{"type":"text","text":"hi","state":"done"}]}`)
	out := svc.StopTurnAssistant(ctx, "t--m", settled)
	if out == nil {
		t.Fatal("stopped: nil")
	}
	got = string(jsonx.Marshal(out))
	for _, want := range []string{`"id":"t--m"`, `"stopped":true`, `"turnEndReason":"abort"`, `"reasoningDuration":1.5`, `"state":"done"`} {
		if !strings.Contains(got, want) {
			t.Errorf("message_updated row lacks %s: %s", want, got)
		}
	}
	// A turn that already ended another way keeps its reason.
	message(t, db, "t--m9", "t", "t--m9", "2026-01-01T00:00:02.000Z", "2026-01-01T00:00:02.000Z")
	exec(t, db, `UPDATE chat_messages SET metadata = '{"turnEndReason":"error"}' WHERE id = 't--m9'`)
	if out := svc.StopTurnAssistant(ctx, "t--m9", settled); out == nil || !strings.Contains(string(jsonx.Marshal(out)), `"turnEndReason":"error"`) {
		t.Fatalf("an earlier reason was replaced: %s", jsonx.Marshal(out))
	}
	if svc.StopTurnAssistant(ctx, "t--gone", settled) != nil {
		t.Fatal("a missing row is Node's op")
	}
	if len(reindexed) != 1 {
		t.Fatalf("stopped reindexed (skipFtsIndex): %v", reindexed)
	}

	// The stream op's reasoning-end metadata: merged, not broadcast.
	if !svc.MarkReasoningDuration(ctx, "t--m", 2.25) {
		t.Fatal("reasoningDuration: not written")
	}
	if err := db.QueryRow(`SELECT metadata FROM chat_messages WHERE id = 't--m'`).Scan(&meta); err != nil ||
		!strings.Contains(meta, `"reasoningDuration":2.25`) || !strings.Contains(meta, `"stopped":true`) {
		t.Fatalf("reasoningDuration metadata: %s %v", meta, err)
	}
	if svc.MarkReasoningDuration(ctx, "t--gone", 1) {
		t.Fatal("a missing row writes nothing")
	}
	// The tools the reply runs with, the same way (GitHub #670).
	if !svc.MarkLoadedTools(ctx, "t--m", []string{"Read", "ToolSearch"}) || svc.MarkLoadedTools(ctx, "t--gone", []string{"Read"}) {
		t.Fatal("loadedTools")
	}
	if err := db.QueryRow(`SELECT metadata FROM chat_messages WHERE id = 't--m'`).Scan(&meta); err != nil ||
		!strings.Contains(meta, `"loadedTools":["Read","ToolSearch"]`) || !strings.Contains(meta, `"stopped":true`) {
		t.Fatalf("loadedTools metadata: %s %v", meta, err)
	}
	if len(reindexed) != 1 {
		t.Fatalf("reasoningDuration reindexed: %v", reindexed)
	}
}
