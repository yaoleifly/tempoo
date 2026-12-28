package turns

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func finalizeObj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("%s: not an object", s)
	}
	return o
}

// The expected texts are JSON.stringify(settleUnfinishedToolPart(part, sc)).
func TestFinalizeSettleToolPart(t *testing.T) {
	for _, c := range []struct{ part, sc, want string }{
		{`{"type":"tool-Bash","toolCallId":"a","state":"input-available","input":{}}`, ``,
			`{"type":"tool-Bash","toolCallId":"a","state":"output-error","input":{},"errorText":"` + noToolResultRecorded + `"}`},
		{`{"type":"tool-Bash","toolCallId":"a","state":"input-available","output":""}`, ``,
			`{"type":"tool-Bash","toolCallId":"a","state":"output-error","errorText":"` + noToolResultRecorded + `"}`},
		{`{"type":"tool-Bash","state":"input-streaming","output":"x"}`, ``, `{"type":"tool-Bash","state":"output-available","output":"x"}`},
		{`{"type":"dynamic-tool","state":"input-available"}`, `{"output":"boom","isError":true}`,
			`{"type":"dynamic-tool","state":"output-error","errorText":"boom"}`},
		{`{"type":"dynamic-tool","state":"input-available"}`, `{"output":"","isError":true}`,
			`{"type":"dynamic-tool","state":"output-error","errorText":"Tool execution failed"}`},
		{`{"type":"tool-X","state":"input-available"}`, `{"isError":false}`, `{"type":"tool-X","state":"output-available","output":""}`},
		{`{"type":"tool-X","state":"input-available","output":1}`, `{"output":{"a":1},"isError":false}`,
			`{"type":"tool-X","state":"output-available","output":{"a":1}}`},
	} {
		var sc *jsonx.Object
		if c.sc != "" {
			sc = finalizeObj(t, c.sc)
		}
		if got := string(jsonx.Marshal(settleToolPart(finalizeObj(t, c.part), sc))); got != c.want {
			t.Errorf("%s + %s:\n got %s\nwant %s", c.part, c.sc, got, c.want)
		}
	}
}

// The expected texts are updateMessageMetadata's merge of a
// postGenMetadata-shaped object, JSON.stringify'd.
func TestFinalizeMergeMetadata(t *testing.T) {
	post := func() *jsonx.Object {
		p := jsonx.NewObject()
		p.Set("usage", []usageField{{"inputTokens", 5.0}, {"outputTokens", nil}, {"tokensPerSecond", 1.5}})
		p.Set("turnEndReason", "stop")
		return p
	}
	for _, c := range []struct{ cur, want string }{
		{``, `{"usage":{"inputTokens":5,"tokensPerSecond":1.5},"turnEndReason":"stop"}`},
		{`{"a":1,"usage":{"outputTokens":9,"x":1},"turnEndReason":"old"}`, `{"a":1,"usage":{"x":1,"inputTokens":5,"tokensPerSecond":1.5},"turnEndReason":"stop"}`},
		{`{"turnEndReason":"old","usage":null}`, `{"turnEndReason":"stop","usage":{"inputTokens":5,"tokensPerSecond":1.5}}`},
	} {
		var cur *jsonx.Object
		if c.cur != "" {
			cur = finalizeObj(t, c.cur)
		}
		m, err := mergeMessageMetadata(cur, post())
		if err != nil {
			t.Fatalf("%s: %v", c.cur, err)
		}
		// An undefined usage value drops the key: JSON.stringify leaves it out.
		if got := string(jsonx.Marshal(m)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.cur, got, c.want)
		}
	}
	if _, err := mergeMessageMetadata(finalizeObj(t, `{"usage":"s"}`), post()); err == nil {
		t.Error("a string usage: want a decline")
	}
}

func TestFinalizeRoundAndFixed(t *testing.T) {
	for _, c := range []struct{ x, want float64 }{{2.5, 3}, {-2.5, -2}, {1.4999, 1}, {-0.4, 0}} {
		if got := mathRound(c.x); got != c.want {
			t.Errorf("Math.round(%v) = %v, want %v", c.x, got, c.want)
		}
	}
	// (30/(1234/1000)).toFixed(2), 1.005.toFixed(2), (2/3).toFixed(2)
	for _, c := range []struct {
		x    float64
		want string
	}{{30 / 1.234, "24.31"}, {1.005, "1.00"}, {2.0 / 3, "0.67"}} {
		if got := jsToFixed(c.x, 2); got != c.want {
			t.Errorf("toFixed(%v) = %s, want %s", c.x, got, c.want)
		}
	}
}

// loadedTools sits after the selections and before turnEndReason, as
// finalizeTurn assigns them (Object.assign order is the stored key order).
func TestFinalizePostGenLoadedTools(t *testing.T) {
	zero, reason := 0.0, "stop"
	resp := &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &zero, GenerationRequestedAt: &zero}
	sel := finalizeObj(t, `{"autoSelectedTools":["Grep"],"usedMemories":[]}`)
	o := &nodebridge.TurnOutcome{LoadedTools: []string{"ToolSearch", "Grep", "WebFetch"}, TurnEndReason: &reason}
	post, err := (&turn{}).postGenMetadata(o, resp, sel)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(jsonx.Marshal(post)), `{"autoSelectedTools":["Grep"],"usedMemories":[],"loadedTools":["ToolSearch","Grep","WebFetch"],"turnEndReason":"stop"}`; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	o.LoadedTools = nil
	post, _ = (&turn{}).postGenMetadata(o, resp, sel)
	if got := string(jsonx.Marshal(post)); strings.Contains(got, "loadedTools") {
		t.Fatalf("no loaded tools: %s", got)
	}
	// A backup model's reply (fallback.go) names it, last of the keys.
	post, _ = (&turn{p: &nodebridge.TurnPrepareResponse{Retry: &nodebridge.TurnRetryState{Model: "p:backup"}}}).postGenMetadata(o, resp, sel)
	if got := string(jsonx.Marshal(post)); !strings.HasSuffix(got, `"turnEndReason":"stop","fallbackModel":"p:backup"}`) {
		t.Fatalf("backup: %s", got)
	}
}

func TestFinalizePostGenACPContextTokens(t *testing.T) {
	zero := 0.0
	resp := &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &zero, GenerationRequestedAt: &zero}
	o := &nodebridge.TurnOutcome{
		TotalUsage:       json.RawMessage(`{"inputTokens":159870,"outputTokens":68108,"totalTokens":227978,"inputTokenDetails":{"cacheReadTokens":157280},"outputTokenDetails":{"reasoningTokens":7656}}`),
		ACPContextTokens: 159870,
	}
	post, err := (&turn{}).postGenMetadata(o, resp, finalizeObj(t, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := mergeMessageMetadata(nil, post)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(jsonx.Marshal(merged)); !strings.Contains(got, `"contextTokens":159870`) || !strings.Contains(got, `"outputTokens":68108`) {
		t.Fatalf("merged usage missing contextTokens or dropped outputTokens: %s", got)
	}
	o.ACPContextTokens = 0
	post, err = (&turn{}).postGenMetadata(o, resp, finalizeObj(t, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	merged, err = mergeMessageMetadata(nil, post)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(jsonx.Marshal(merged)); strings.Contains(got, `"contextTokens"`) {
		t.Fatalf("non-ACP usage should omit contextTokens: %s", got)
	}
}

// Regression (Discord 1582295335018176513): when stream row writes failed
// mid-turn leaving SQLite frozen at step 1, finalizeGo must adopt the latest
// in-memory snapshot instead of overwriting the completed multi-step reply with
// the stale step-1 row, and must settle streaming text parts to done.
func TestFinalizeNodeLessAdoptsDirtySnapshotAndSettlesText(t *testing.T) {
	db := routetest.DB(t, `
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT);
		CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, message TEXT, metadata TEXT, created_at TEXT, updated_at TEXT);
		CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, thread_id TEXT, thread_title TEXT, part_index INTEGER, media_type TEXT, filename TEXT, width INTEGER, height INTEGER, aspect_ratio REAL, file_path TEXT, created_at TEXT);
		CREATE TABLE gallery_hidden (id TEXT PRIMARY KEY);
		CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT);
	`)
	if _, err := db.Exec(`INSERT INTO chat_threads VALUES ('th', 'Math')`); err != nil {
		t.Fatal(err)
	}
	stale := `{"id":"a","role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"think","state":"done"},{"type":"text","text":"opening","state":"streaming"}]}`
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('th--a', 'th', ?, '{}', '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z')`, stale); err != nil {
		t.Fatal(err)
	}
	tr := nodeLessTurn(t, db, t.TempDir())
	tr.r.PublicPort = 23001
	tr.r.Threads = &recThreads{}
	zero := 0.0
	tr.p.FinalizeWindow = &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &zero, GenerationRequestedAt: &zero}

	// Simulate dirty in-memory snapshot after multi-step tool calls + widget + final text.
	tr.rowMu.Lock()
	tr.latestSnap = &ai.UIMessage{
		ID:   "a",
		Role: "assistant",
		Parts: []ai.UIMessagePart{
			{Type: "step-start"},
			{Type: "reasoning", Text: "think", State: "done"},
			{Type: "tool-widgetRender", ToolCallID: "c1", State: "output-available", Output: map[string]any{"ok": true, "x": -0.0}},
			{Type: "text", Text: "complete multi-step answer", State: "streaming"},
		},
	}
	tr.latestSnapStorageID = "th--a"
	tr.rowDirty = true
	tr.rowMu.Unlock()

	reason := "stop"
	out := &nodebridge.TurnOutcome{
		MessageStorageID: "th--a",
		UIMessageID:      "a",
		TraceByGo:        true,
		TurnEndReason:    &reason,
	}
	tr.finalizeGo(out, "")
	if out.FinalizeByGo == nil || !out.FinalizeByGo.Written {
		t.Fatalf("expected FinalizeByGo.Written=true, got %+v", out.FinalizeByGo)
	}
	var gotMsg, gotMeta string
	if err := db.QueryRow(`SELECT message, metadata FROM chat_messages WHERE id = 'th--a'`).Scan(&gotMsg, &gotMeta); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotMsg, `"complete multi-step answer"`) || !strings.Contains(gotMsg, `"tool-widgetRender"`) {
		t.Fatalf("finalize failed to persist full in-memory snapshot: %s", gotMsg)
	}
	if strings.Contains(gotMsg, `"state":"streaming"`) {
		t.Fatalf("streaming text part was not settled to done: %s", gotMsg)
	}
	if !strings.Contains(gotMeta, `"turnEndReason":"stop"`) {
		t.Fatalf("metadata not written: %s", gotMeta)
	}

	// Stopped rows must never be overwritten by overlayDirtySnapshot.
	if _, err := db.Exec(`UPDATE chat_messages SET message = ?, metadata = '{"stopped":true}' WHERE id = 'th--a'`, stale); err != nil {
		t.Fatal(err)
	}
	row, err := readFinalizeRowFor(context.Background(), db, "th--a", true)
	if err != nil {
		t.Fatal(err)
	}
	tr.overlayDirtySnapshot(row, "th--a")
	if row.fromMemory {
		t.Fatal("overlayDirtySnapshot must not overwrite a stopped row")
	}
}

// Node-less turns streaming and stopping rows with WebP images and [-0] text
// must persist completely in Go without touching noNodeBridge.
func TestNodeLessStreamAndStoppedImageRow(t *testing.T) {
	db := routetest.DB(t, `
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT);
		CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, message TEXT, metadata TEXT, created_at TEXT, updated_at TEXT);
		CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, thread_id TEXT, thread_title TEXT, part_index INTEGER, media_type TEXT, filename TEXT, width INTEGER, height INTEGER, aspect_ratio REAL, file_path TEXT, created_at TEXT);
		CREATE TABLE gallery_hidden (id TEXT PRIMARY KEY);
		CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT);
	`)
	if _, err := db.Exec(`INSERT INTO chat_threads VALUES ('th', 'T')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('th--a', 'th', '{"id":"a","role":"assistant","parts":[]}', '{}', '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	tr := nodeLessTurn(t, db, t.TempDir())
	tr.r.PublicPort = 23001
	tr.r.Threads = &recThreads{}
	tr.r.TurnRows = &fakeRowStore{}
	b64 := base64.StdEncoding.EncodeToString(riPNG)
	body := []byte(`{"id":"a","role":"assistant","parts":[` +
		`{"type":"tool-Read","toolCallId":"c1","state":"output-available","input":{"file_path":"/tmp/p.webp","n":-0},"output":{"is_image":true,"image_base64":"` + b64 + `","mime_type":"image/webp"}},` +
		`{"type":"text","text":"coords:[-0], after image","state":"streaming"}]}`)
	if !tr.streamRowGo("a", body, false) {
		t.Fatal("Node-less streamRowGo declined WebP + -0 row")
	}
	var stored string
	if err := db.QueryRow(`SELECT message FROM chat_messages WHERE id = 'th--a'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored, `"image_cache_file":"inline-`) || !strings.Contains(stored, `after image`) {
		t.Fatalf("unexpected stored stream row: %s", stored)
	}
	if !tr.stoppedRowGo(body) {
		t.Fatal("Node-less stoppedRowGo declined image row")
	}
	var stoppedMsg, stoppedMeta sql.NullString
	if err := db.QueryRow(`SELECT message, metadata FROM chat_messages WHERE id = 'th--a'`).Scan(&stoppedMsg, &stoppedMeta); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stoppedMsg.String, `"state":"done"`) || !strings.Contains(stoppedMeta.String, `"stopped":true`) || !strings.Contains(stoppedMeta.String, `"turnEndReason":"abort"`) {
		t.Fatalf("unexpected stopped row: msg=%s meta=%s", stoppedMsg.String, stoppedMeta.String)
	}
}
