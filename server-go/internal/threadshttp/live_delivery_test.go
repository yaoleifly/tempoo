package threadshttp

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func testWavBytes(ms int) []byte {
	const rate = 8000
	n := rate * ms / 1000
	var data bytes.Buffer
	for i := range n {
		amp := 0.1 + 0.8*float64(i)/float64(n)
		_ = binary.Write(&data, binary.LittleEndian, int16(amp*30000*math.Sin(2*math.Pi*440*float64(i)/rate)))
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	return b.Bytes()
}

func TestLiveSendDocumentNodeLessTurn(t *testing.T) {
	node, busy, svc, _, obj, _ := setupB97(t)
	db := svc.DB()
	var broadcasts []struct {
		typ  string
		data *jsonx.Object
	}
	svc.ThreadSync = func(_ context.Context, typ string, data any) error {
		o, _ := data.(*jsonx.Object)
		broadcasts = append(broadcasts, struct {
			typ  string
			data *jsonx.Object
		}{typ, o})
		return nil
	}
	// Create a live assistant message row as a Go turn's writeFirst does.
	exec(t, db, `INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at)
		VALUES ('t--live', 't', 'a', 't--live', 0, '{"id":"live","role":"assistant","parts":[{"type":"text","text":"working"}]}', ?, '{}', ?, ?)`, ts, ts, ts)
	exec(t, db, `UPDATE chat_threads SET metadata = '{"activePath":["u","a","t--live"],"_activePathRebuilt":true}' WHERE id = 't'`)

	dir := t.TempDir()
	md := filepath.Join(dir, "report.md")
	pdf := filepath.Join(dir, "summary.pdf")
	if err := os.WriteFile(md, []byte("# Hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}

	busy["t"] = true
	liveID, streaming, localGen := "t--live", true, true
	awaited := 0
	svc.NodeLessTurn = func(id string) (string, bool) {
		if id == "t" && streaming {
			return liveID, true
		}
		return "", false
	}
	svc.LocalGen = func(id string) bool { return id == "t" && localGen }
	svc.AwaitLiveRow = func(_ context.Context, threadID, storageID string) {
		if threadID == "t" && storageID == liveID {
			awaited++
		}
	}

	// 1. Mid-turn send-document with matching messageId succeeds in Go (200).
	got := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","caption":"  notes  ","messageId":"t--live"}`, 200)
	if got.Val("ok") != true || got.Val("messageId") != "t--live" || got.Val("injected") != true {
		t.Fatalf("answer = %s", jsonx.MarshalString(got))
	}
	if awaited != 1 || node.count() != 0 {
		t.Fatalf("awaited=%d node=%d", awaited, node.count())
	}
	r := b97Read(t, db, "t--live")
	wantMeta1 := `{"endResources":[{"type":"file","path":` + string(jsonx.Marshal(md)) + `,"title":"report.md","description":"notes"}]}`
	if r.metadata != wantMeta1 {
		t.Fatalf("metadata = %s\nwant %s", r.metadata, wantMeta1)
	}
	if len(broadcasts) != 1 || broadcasts[0].typ != "message_updated" || broadcasts[0].data.Val("id") != "t--live" {
		t.Fatalf("broadcasts = %+v", broadcasts)
	}

	// 2. Duplicate file path deduplicates; second distinct file merges in order.
	// Sent again with a caption, a file takes it in its old place.
	obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"t--live"}`, 200)
	if b97Read(t, db, "t--live").metadata != wantMeta1 {
		t.Fatalf("duplicate not deduped: %s", b97Read(t, db, "t--live").metadata)
	}
	obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","caption":"first","messageId":"t--live"}`, 200)
	obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(pdf)+`"}`, 200) // empty messageId attaches to live turn
	obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","caption":"notes","messageId":"t--live"}`, 200)
	wantMeta2 := `{"endResources":[{"type":"file","path":` + string(jsonx.Marshal(md)) + `,"title":"report.md","description":"notes"},{"type":"file","path":` + string(jsonx.Marshal(pdf)) + `,"title":"summary.pdf"}]}`
	if gotMeta := b97Read(t, db, "t--live").metadata; gotMeta != wantMeta2 {
		t.Fatalf("merged metadata = %s\nwant %s", gotMeta, wantMeta2)
	}

	// 3. Stale messageId during active Node-less turn returns exact 409.
	if errMsg := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"t--stale"}`, 409).Val("error"); errMsg != "File delivery turn is no longer active" {
		t.Fatalf("stale error = %v", errMsg)
	}

	// 4. Missing or non-assistant target row returns 409 unavailable.
	liveID = "t--missing"
	if errMsg := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"t--missing"}`, 409).Val("error"); errMsg != "File delivery message is unavailable" {
		t.Fatalf("missing row error = %v", errMsg)
	}
	liveID = "u" // user role
	if errMsg := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"u"}`, 409).Val("error"); errMsg != "File delivery message is unavailable" {
		t.Fatalf("user row error = %v", errMsg)
	}

	// 5. Node-less turn past stream (finalizing / retry backoff): exact 409s without waking Node.
	streaming = false
	if errMsg := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"t--live"}`, 409).Val("error"); errMsg != "File delivery turn is no longer active" {
		t.Fatalf("ending turn with messageId = %v", errMsg)
	}
	if errMsg := obj("POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`"}`, 409).Val("error"); errMsg != "Assistant message is not ready for delivery" {
		t.Fatalf("ending turn without messageId = %v", errMsg)
	}

	// 6. Non-Node-less active turn (Node / Node-prepared Go turn) defers to Node.
	localGen = false
	reg := svc.testRegistry(t)
	_, err := routetest.Do(t, reg, "POST", "/api/threads/t/send-document", `{"filePath":"`+esc(md)+`","messageId":"t--node"}`)
	if got := httpx.DeferWhy(err); got != "send-document: live turn not Go's" {
		t.Fatalf("node turn defer why = %q (%v)", got, err)
	}
}

func TestLiveSendVoiceNodeLessTurn(t *testing.T) {
	node, busy, svc, _, obj, _ := setupB97(t)
	db := svc.DB()
	var broadcasts []struct {
		typ  string
		data *jsonx.Object
	}
	svc.ThreadSync = func(_ context.Context, typ string, data any) error {
		o, _ := data.(*jsonx.Object)
		broadcasts = append(broadcasts, struct {
			typ  string
			data *jsonx.Object
		}{typ, o})
		return nil
	}
	exec(t, db, `INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at)
		VALUES ('t--live', 't', 'a', 't--live', 0, '{"id":"live","role":"assistant","parts":[{"type":"text","text":"speaking"}]}', ?, '{"endResources":[{"type":"file","path":"/tmp/a.md","title":"a.md"}]}', ?, ?)`, ts, ts, ts)
	exec(t, db, `UPDATE chat_threads SET metadata = '{"activePath":["u","a","t--live"],"_activePathRebuilt":true}' WHERE id = 't'`)

	dir := t.TempDir()
	wav := filepath.Join(dir, "reply.wav")
	txt := filepath.Join(dir, "not-audio.txt")
	if err := os.WriteFile(wav, testWavBytes(400), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txt, []byte("plain text"), 0o644); err != nil {
		t.Fatal(err)
	}

	busy["t"] = true
	liveID, streaming, localGen := "t--live", true, true
	svc.NodeLessTurn = func(id string) (string, bool) {
		if id == "t" && streaming {
			return liveID, true
		}
		return "", false
	}
	svc.LocalGen = func(id string) bool { return id == "t" && localGen }

	// 1. Mid-turn send-voice with matching messageId attaches voice capsule & preserves endResources.
	got := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--live"}`, 200)
	if got.Val("ok") != true || got.Val("messageId") != "t--live" || got.Val("injected") != true {
		t.Fatalf("answer = %s", jsonx.MarshalString(got))
	}
	if node.count() != 0 {
		t.Fatalf("Node called %d times", node.count())
	}
	r := b97Read(t, db, "t--live")
	v, err := jsonx.Parse([]byte(r.metadata))
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := jsonx.AsObject(v)
	voiceObj, ok := jsonx.AsObject(meta.Val("voice"))
	if !ok || !strings.HasPrefix(voiceObj.Val("url").(string), "/api/gallery/cache/attachment-") {
		t.Fatalf("voice metadata = %s", r.metadata)
	}
	if !meta.Has("endResources") {
		t.Fatalf("existing endResources lost: %s", r.metadata)
	}
	if len(broadcasts) != 1 || broadcasts[0].typ != "message_updated" || broadcasts[0].data.Val("id") != "t--live" {
		t.Fatalf("broadcasts = %+v", broadcasts)
	}
	bMeta, _ := jsonx.AsObject(broadcasts[0].data.Val("metadata"))
	if bMeta == nil || !bMeta.Has("voice") || !bMeta.Has("endResources") {
		t.Fatalf("broadcast metadata missing voice/endResources: %s", jsonx.MarshalString(broadcasts[0].data))
	}

	// 2. Empty messageId during active Node-less turn attaches to live message.
	got = obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`"}`, 200)
	if got.Val("ok") != true || got.Val("messageId") != "t--live" || got.Val("injected") != true {
		t.Fatalf("empty messageId answer = %s", jsonx.MarshalString(got))
	}

	// 3. Non-audio file still returns 400 before turn-ownership 409.
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(txt)+`","messageId":"t--stale"}`, 400).Val("error"); errMsg != "Not an audio file" {
		t.Fatalf("non-audio error = %v", errMsg)
	}

	// 4. Stale messageId returns 409.
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--stale"}`, 409).Val("error"); errMsg != "File delivery turn is no longer active" {
		t.Fatalf("stale voice error = %v", errMsg)
	}

	// 5. Missing target row returns 409 Voice delivery message is unavailable.
	liveID = "t--missing"
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--missing"}`, 409).Val("error"); errMsg != "Voice delivery message is unavailable" {
		t.Fatalf("missing voice row error = %v", errMsg)
	}

	// 6. Node-less turn past stream returns exact 409s.
	streaming = false
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--live"}`, 409).Val("error"); errMsg != "File delivery turn is no longer active" {
		t.Fatalf("ended voice error = %v", errMsg)
	}
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`"}`, 409).Val("error"); errMsg != "Assistant message is not ready for delivery" {
		t.Fatalf("not ready voice error = %v", errMsg)
	}

	// 7. TTS (text) defers to Node even during Node-less turn; Node turn also defers.
	reg := svc.testRegistry(t)
	streaming = true
	liveID = "t--live"
	_, err = routetest.Do(t, reg, "POST", "/api/threads/t/send-voice", `{"text":"hello","messageId":"t--live"}`)
	if got := httpx.DeferWhy(err); got != "send-voice: tts in Node" {
		t.Fatalf("tts defer why = %q (%v)", got, err)
	}
	streaming, localGen = false, false
	_, err = routetest.Do(t, reg, "POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--node"}`)
	if got := httpx.DeferWhy(err); got != "send-voice: live turn not Go's" {
		t.Fatalf("node turn voice defer why = %q (%v)", got, err)
	}

	// 8. After turn finishes (idle): stale messageId is 409, no messageId appends standalone row.
	busy["t"] = false
	if errMsg := obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`","messageId":"t--live"}`, 409).Val("error"); errMsg != "File delivery turn is no longer active" {
		t.Fatalf("idle stale error = %v", errMsg)
	}
	got = obj("POST", "/api/threads/t/send-voice", `{"filePath":"`+esc(wav)+`"}`, 200)
	if got.Val("ok") != true || got.Val("injected") != nil {
		t.Fatalf("idle standalone answer = %s", jsonx.MarshalString(got))
	}
}

func (s *Service) testRegistry(t *testing.T) *router.Registry {
	t.Helper()
	reg := router.New("")
	Register(reg, s)
	return reg
}
