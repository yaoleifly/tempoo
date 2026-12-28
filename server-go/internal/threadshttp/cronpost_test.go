package threadshttp

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestCronPost(t *testing.T) {
	db, _, svc := setupB26(t)
	thread(t, db, "t", "T", `{"activePath":["a1"]}`)
	message(t, db, "a1", "t", "", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
	busy := map[string]bool{}
	svc.Busy = func(id string) bool { return busy[id] }
	gate := true
	var opened, ended int
	svc.BeginWrite = func(string) (func(), bool) {
		if !gate {
			return nil, false
		}
		opened++
		return func() { ended++ }, true
	}
	var reindexed []string
	svc.Reindex = func(_ context.Context, _ *sql.DB, id string) (bool, error) {
		reindexed = append(reindexed, id)
		return true, nil
	}
	var log []string
	push := func(_ context.Context, typ string, data any) error {
		log = append(log, typ+" "+string(jsonx.Marshal(data)))
		return nil
	}
	notify := func(_ context.Context, thread, id string) error {
		log = append(log, "notify "+thread+" "+id)
		return nil
	}
	meta := func(s string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	routine := `{"type":"routine","jobId":"j1","runId":"r1","title":"Daily","threadId":"side"}`
	reply := parseAny(t, `{"messageId":" m0 ","threadId":"t","role":"user","excerpt":"hi"}`)

	id, err := svc.CronPost(context.Background(), "t", "  the reply ", meta(routine), reply, nil, push, notify)
	if err != nil {
		t.Fatal(err)
	}
	rowID, _ := id.(string)
	if !strings.HasPrefix(rowID, "t--") || opened != 1 || ended != 1 {
		t.Fatalf("id %v opened %d ended %d", id, opened, ended)
	}
	uiID := strings.TrimPrefix(rowID, "t--")
	var msg, md, slot, parent string
	var depth float64
	if err := db.QueryRow(`SELECT message, metadata, slot_id, parent_id, depth FROM chat_messages WHERE id = ?`, rowID).Scan(&msg, &md, &slot, &parent, &depth); err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"` + uiID + `","role":"assistant","parts":[{"type":"text","text":"  the reply "}]}`; msg != want {
		t.Fatalf("message\n got %s\nwant %s", msg, want)
	}
	if want := `{"personal":` + routine + `,"replyTo":{"messageId":"m0","threadId":"t","role":"user","excerpt":"hi"}}`; md != want {
		t.Fatalf("metadata\n got %s\nwant %s", md, want)
	}
	if slot != rowID || parent != "a1" || depth != 0 {
		t.Fatalf("slot %s parent %s depth %v", slot, parent, depth)
	}
	var tmeta string
	db.QueryRow(`SELECT metadata FROM chat_threads WHERE id = 't'`).Scan(&tmeta)
	if tmeta != `{"activePath":["a1","`+rowID+`"]}` {
		t.Fatalf("thread metadata %s", tmeta)
	}
	if len(reindexed) != 1 || reindexed[0] != rowID || len(log) != 2 ||
		!strings.HasPrefix(log[0], `message_added {"id":"`+rowID+`","threadId":"t",`) ||
		!strings.Contains(log[0], `"metadata":{"personal":`+routine+`,"replyTo":{"messageId":"m0","threadId":"t","role":"user","excerpt":"hi"},"slotId":"`+rowID+`","depth":0,"versionIndex":0,"versionCount":1}`) ||
		log[1] != "notify t "+rowID {
		t.Fatalf("after the write: reindexed %v log %q", reindexed, log)
	}

	// A check-in is a plain message: no card, no quote.
	log = nil
	id2, err := svc.CronPost(context.Background(), "t", "hey", meta(`{"type":"routine","jobId":"j2","title":"x","threadId":"s","checkIn":true}`), reply, nil, push, notify)
	if err != nil {
		t.Fatal(err)
	}
	db.QueryRow(`SELECT metadata, parent_id FROM chat_messages WHERE id = ?`, id2).Scan(&md, &parent)
	if md != `{"personal":{"type":"message","jobId":"j2"}}` || parent != rowID {
		t.Fatalf("check-in: metadata %s parent %s", md, parent)
	}

	// Busy, generating, gone: null, nothing written.
	count := func() (n int) {
		db.QueryRow(`SELECT COUNT(*) FROM chat_messages`).Scan(&n)
		return
	}
	before := count()
	busy["t"] = true
	if id, err := svc.CronPost(context.Background(), "t", "x", meta(routine), nil, nil, push, notify); id != nil || err != nil {
		t.Fatalf("busy: %v %v", id, err)
	}
	busy["t"] = false
	gate = false
	if id, err := svc.CronPost(context.Background(), "t", "x", meta(routine), nil, nil, push, notify); id != nil || err != nil {
		t.Fatalf("gate closed: %v %v", id, err)
	}
	gate = true
	exec(t, db, `UPDATE chat_threads SET is_generating = 1 WHERE id = 't'`)
	if id, err := svc.CronPost(context.Background(), "t", "x", meta(routine), nil, nil, push, notify); id != nil || err != nil {
		t.Fatalf("generating: %v %v", id, err)
	}
	exec(t, db, `UPDATE chat_threads SET is_generating = 0 WHERE id = 't'`)
	if id, err := svc.CronPost(context.Background(), "gone", "x", meta(routine), nil, nil, push, notify); id != nil || err != nil {
		t.Fatalf("gone: %v %v", id, err)
	}
	// An excerpt Go cannot clean as JavaScript does is Node's.
	if _, err := svc.CronPost(context.Background(), "t", "x", meta(routine), parseAny(t, `{"messageId":"m","excerpt":"a\ufffd"}`), nil, push, notify); !errors.Is(err, ErrCronPostDefer) {
		t.Fatalf("excerpt: %v", err)
	}
	if n := count(); n != before {
		t.Fatalf("rows %d, want %d", n, before)
	}
	// Without Go's registry (no Go turns) Node posts.
	svc.BeginWrite = nil
	if _, err := svc.CronPost(context.Background(), "t", "x", meta(routine), nil, nil, push, notify); !errors.Is(err, ErrCronPostDefer) {
		t.Fatalf("no registry: %v", err)
	}
}

func TestCronPostReleasesWriteLockBeforeNotifyAndKeepsRowOnNotifyError(t *testing.T) {
	db, _, svc := setupB26(t)
	thread(t, db, "t", "T", `{"activePath":["a1"]}`)
	message(t, db, "a1", "t", "", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
	svc.Busy = func(string) bool { return false }
	var opened, ended int
	svc.BeginWrite = func(string) (func(), bool) {
		opened++
		return func() { ended++ }, true
	}
	svc.Reindex = func(context.Context, *sql.DB, string) (bool, error) { return true, nil }
	push := func(context.Context, string, any) error { return nil }

	var endedBeforeNotify int
	var notifyCalls int
	notify := func(_ context.Context, threadID, messageID string) error {
		notifyCalls++
		endedBeforeNotify = ended
		if threadID != "t" || !strings.HasPrefix(messageID, "t--") {
			t.Errorf("unexpected notify args: %s %s", threadID, messageID)
		}
		return errors.New("upstream down")
	}

	routine := parseAny(t, `{"type":"routine","jobId":"j1","runId":"r1","title":"Reminder","threadId":"side"}`).(*jsonx.Object)
	id, err := svc.CronPost(context.Background(), "t", "take a break", routine, nil, nil, push, notify)
	if err != nil {
		t.Fatalf("CronPost returned error on notify failure: %v", err)
	}
	rowID, _ := id.(string)
	if !strings.HasPrefix(rowID, "t--") {
		t.Fatalf("expected persisted row id, got %v", id)
	}
	if opened != 1 || ended != 1 || endedBeforeNotify != 1 {
		t.Fatalf("write lock lifecycle: opened=%d ended=%d endedBeforeNotify=%d", opened, ended, endedBeforeNotify)
	}
	if notifyCalls != 1 {
		t.Fatalf("notifyCalls = %d, want 1", notifyCalls)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM chat_messages WHERE id = ?`, rowID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("persisted row count = %d, err = %v", count, err)
	}
}

func parseAny(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRoutineCardParts(t *testing.T) {
	v, err := jsonx.Parse([]byte(`[
		{"type":"tool-widgetReadme","toolCallId":"c0","state":"output-available","input":{},"output":"guide"},
		{"type":"tool-widgetRenderer","toolCallId":"c1","state":"output-available","input":{"title":"t","html":"<b>x</b>"},"output":{"rendered":true},"callProviderMetadata":{"openai":{"itemId":"fc_x"}}},
		{"type":"tool-pieChart","toolCallId":"c2","state":"input-streaming","input":{}},
		{"type":"text","text":"done"}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	cards := RoutineCardParts(v.([]any))
	want := `[{"type":"tool-widgetRenderer","toolCallId":"c1","state":"output-available","input":{"title":"t","html":"<b>x</b>"},"output":{"rendered":true}}]`
	if got := jsonx.MarshalString(cards); got != want {
		t.Fatalf("cards %s", got)
	}
	if got := jsonx.MarshalString(RoutineReplyParts("", cards)); got != want {
		t.Fatalf("card only %s", got)
	}
	if got := jsonx.MarshalString(RoutineReplyParts("done", cards)); got != want[:len(want)-1]+`,{"type":"text","text":"done"}]` {
		t.Fatalf("card and text %s", got)
	}
	if got := jsonx.MarshalString(RoutineReplyParts("hi", nil)); got != `[{"type":"text","text":"hi"}]` {
		t.Fatalf("text %s", got)
	}
}
