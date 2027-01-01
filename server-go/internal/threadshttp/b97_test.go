package threadshttp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const b97Providers = `CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT, type TEXT, models TEXT, available_models TEXT, api_key TEXT,
 base_url TEXT, api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT,
 image_generation_mode TEXT, api_format TEXT, acp_command TEXT, acp_args TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT,
 acp_api_provider_id TEXT, acp_model_mapping TEXT, acp_env TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT, enabled INTEGER, created_at TEXT, updated_at TEXT);`

// setupB97 is B29's rig (thread t: activePath [u, a]) with the write gate,
// a data dir and a port.
func setupB97(t *testing.T) (*b29Node, map[string]bool, *Service, *b30Gate, func(method, target, body string, status int) *jsonx.Object, func(method, target, body string)) {
	t.Helper()
	node, busy, svc, obj, def := setupB29(t)
	exec(t, svc.DB(), b97Providers)
	gate := &b30Gate{}
	svc.BeginWrite = gate.begin
	svc.DataDir = t.TempDir()
	svc.PublicPort = 23001
	return node, busy, svc, gate, obj, def
}

type b97Row struct {
	message, metadata, slot string
	parent                  sql.NullString
	depth                   int
}

func b97Read(t *testing.T, db *sql.DB, id string) b97Row {
	t.Helper()
	var r b97Row
	if err := db.QueryRow(`SELECT message, metadata, parent_id, slot_id, depth FROM chat_messages WHERE id = ?`, id).
		Scan(&r.message, &r.metadata, &r.parent, &r.slot, &r.depth); err != nil {
		t.Fatal(err)
	}
	return r
}

func b97Path(t *testing.T, db *sql.DB) string {
	t.Helper()
	var meta string
	if err := db.QueryRow(`SELECT metadata FROM chat_threads WHERE id = 't'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	v, _ := jsonx.Parse([]byte(meta))
	o, _ := jsonx.AsObject(v)
	return string(jsonx.Marshal(o.Val("activePath")))
}

func b97Count(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM chat_messages`).Scan(&n)
	return n
}

// TestB97Inject: the dev route writes addMessage's row (no parent, depth
// 0, appended to the path) and asks Node to index and broadcast it on
// /ws/memory; production, no gate, a busy thread and the inputs whose
// isUserParticipation would throw are Node's.
func TestB97Inject(t *testing.T) {
	node, busy, svc, gate, obj, def := setupB97(t)
	db := svc.DB()

	got := obj("POST", "/api/threads/t/inject-test-message", `{"parts":[{"type":"text","text":"x"}]}`, 200)
	if strings.Join(got.Keys(), ",") != "success,messageId" || got.Val("success") != true {
		t.Fatalf("answer = %s", jsonx.Marshal(got))
	}
	id := got.Val("messageId").(string)
	ui, ok := strings.CutPrefix(id, "t--test-")
	if !ok || len(ui) < 15 {
		t.Fatalf("id = %q", id)
	}
	r := b97Read(t, db, id)
	msg, _ := jsonx.Parse([]byte(r.message))
	mo, _ := jsonx.AsObject(msg)
	if strings.Join(mo.Keys(), ",") != "id,role,content,parts,createdAt" || mo.Val("role") != "assistant" || mo.Val("content") != "" ||
		!strictISO.MatchString(mo.Val("createdAt").(string)) || "t--"+mo.Val("id").(string) != id {
		t.Fatalf("message = %s", r.message)
	}
	if r.parent.Valid || r.depth != 0 || r.slot != id || r.metadata != "{}" {
		t.Fatalf("row = %+v", r)
	}
	if p := b97Path(t, db); p != `["u","a","`+id+`"]` {
		t.Fatalf("path = %s", p)
	}
	if op := node.last(t); op.Val("op") != "inject-added" || op.Val("messageId") != id || op.Val("threadId") != "t" {
		t.Fatalf("op = %s", jsonx.Marshal(op))
	}
	if gate.opened != 1 || gate.ended != 1 {
		t.Fatalf("gate %d/%d", gate.opened, gate.ended)
	}

	// A user row counts as participation (chronology); its parts default.
	got = obj("POST", "/api/threads/t/inject-test-message", `{"role":"user","parts":[1,{"type":"text","text":"yo"},null]}`, 200)
	r = b97Read(t, db, got.Val("messageId").(string))
	if !strings.Contains(r.message, `"role":"user"`) {
		t.Fatalf("user row = %s", r.message)
	}
	var meta string
	_ = db.QueryRow(`SELECT metadata FROM chat_threads WHERE id = 't'`).Scan(&meta)
	if !strings.Contains(meta, `"lastUserMessageAt"`) {
		t.Fatalf("chronology not updated: %s", meta)
	}

	n := b97Count(t, db)
	def("POST", "/api/threads/t/inject-test-message", `{"role":"user","parts":"x"}`)     // parts.find throws
	def("POST", "/api/threads/t/inject-test-message", `{"role":"user","parts":[null]}`)  // part.type throws
	def("POST", "/api/threads/t/inject-test-message", `{"role":"user","parts":{"a":1}}`) // not an array
	def("POST", "/api/threads/missing/inject-test-message", `{}`)                        // FK: Node's 500
	def("POST", "/api/threads/t/inject-test-message", "")                                // empty body
	busy["t"] = true
	gate.busy = true
	def("POST", "/api/threads/t/inject-test-message", `{}`)
	gate.busy = false
	busy["t"] = false
	exec(t, db, `UPDATE chat_threads SET is_generating = 1`)
	def("POST", "/api/threads/t/inject-test-message", `{}`)
	exec(t, db, `UPDATE chat_threads SET is_generating = 0`)
	svc.Production = true
	def("POST", "/api/threads/t/inject-test-message", `{}`)
	svc.Production = false
	svc.BeginWrite = nil
	def("POST", "/api/threads/t/inject-test-message", `{}`)
	if b97Count(t, db) != n {
		t.Fatal("a deferred request wrote a row")
	}
}

// TestB97SendDocument: parseThreadFileDelivery's and
// prepareThreadFileResource's answers, the stale-turn 409, and the idle
// row with its endResources; a generating thread is Node's.
func TestB97SendDocument(t *testing.T) {
	node, busy, svc, _, obj, def := setupB97(t)
	db := svc.DB()
	dir := t.TempDir()
	file := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(file, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	url := "/api/threads/t/send-document"
	errOf := func(body string, status int) string {
		t.Helper()
		return obj("POST", url, body, status).Val("error").(string)
	}
	cases := []struct {
		body   string
		status int
		err    string
	}{
		{`{}`, 400, "filePath required"},
		{"{\"filePath\":\" \u00a0\ufeff\"}", 400, "filePath required"},
		{`{"filePath":"a\u0000b"}`, 400, "filePath required"},
		{`{"filePath":"/x","caption":3}`, 400, "caption must be a string of at most 2000 characters"},
		{`{"filePath":"/x","caption":"` + strings.Repeat("é", 2001) + `"}`, 400, "caption must be a string of at most 2000 characters"},
		{`{"filePath":"/x","messageId":" "}`, 400, "Invalid messageId"},
		{`{"filePath":"/x","messageId":null}`, 400, "Invalid messageId"},
		{`{"filePath":"` + esc(filepath.Join(dir, "nope")) + `"}`, 404, "File not found"},
		{`{"filePath":"` + esc(dir) + `"}`, 400, "Not a file"},
		{`{"filePath":"` + esc(file) + `","messageId":"old"}`, 409, "File delivery turn is no longer active"},
	}
	for _, c := range cases {
		if got := errOf(c.body, c.status); got != c.err {
			t.Errorf("%s: error %q, want %q", c.body, got, c.err)
		}
	}
	def("POST", url, `[]`) // an array body: Node's
	if obj("POST", "/api/threads/missing/send-document", `{"filePath":"`+esc(file)+`"}`, 404).Val("error") != "Thread not found" {
		t.Fatal("missing thread")
	}
	if b97Count(t, db) != 2 || node.count() != 0 {
		t.Fatal("a refusal wrote")
	}

	got := obj("POST", url, `{"filePath":"`+esc(dir)+`/./report.pdf","caption":"  the report \n"}`, 200)
	if strings.Join(got.Keys(), ",") != "ok,messageId" {
		t.Fatalf("answer = %s", jsonx.Marshal(got))
	}
	id := got.Val("messageId").(string)
	r := b97Read(t, db, id)
	ui := strings.TrimPrefix(id, "t--")
	if r.message != `{"id":"`+ui+`","role":"assistant","parts":[]}` || r.parent.String != "a" || r.depth != 0 {
		t.Fatalf("row = %+v", r)
	}
	wantMeta := `{"endResources":[{"type":"file","path":` + string(jsonx.Marshal(file)) + `,"title":"report.pdf","description":"the report"}]}`
	if r.metadata != wantMeta {
		t.Fatalf("metadata = %s\nwant %s", r.metadata, wantMeta)
	}
	if p := b97Path(t, db); p != `["u","a","`+id+`"]` {
		t.Fatalf("path = %s", p)
	}
	if op := node.last(t); op.Val("op") != "notice-added" || op.Val("messageId") != id {
		t.Fatalf("op = %s", jsonx.Marshal(op))
	}

	n := b97Count(t, db)
	def("POST", url, `{"filePath":"rel/report.pdf"}`) // path.resolve against Node's cwd
	busy["t"] = true
	def("POST", url, `{"filePath":"`+esc(file)+`"}`) // the live turn's target
	def("POST", url, `{"filePath":"`+esc(file)+`","messageId":"m"}`)
	busy["t"] = false
	exec(t, db, `UPDATE chat_threads SET is_generating = 1`)
	def("POST", url, `{"filePath":"`+esc(file)+`"}`)
	exec(t, db, `UPDATE chat_threads SET is_generating = 0`)
	svc.BeginWrite = nil
	def("POST", url, `{"filePath":"`+esc(file)+`"}`)
	if b97Count(t, db) != n {
		t.Fatal("a deferred request wrote")
	}
}

// TestB97SendPhoto: appendPhotoMessageToThread's refusals and row, the
// image copied into gallery_cache under its content hash.
func TestB97SendPhoto(t *testing.T) {
	node, busy, svc, _, obj, def := setupB97(t)
	db := svc.DB()
	dir := t.TempDir()
	png := filepath.Join(dir, "Shot.PNG")
	data := []byte("\x89PNG fake")
	if err := os.WriteFile(png, data, 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.txt")
	noext := filepath.Join(dir, ".hidden")
	for _, f := range []string{txt, noext} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	url := "/api/threads/t/send-photo"
	cases := []struct {
		target, body string
		status       int
		err          string
	}{
		{url, `{}`, 400, "filePath required"},
		{url, `{"filePath":""}`, 400, "filePath required"},
		{"/api/threads/nope/send-photo", `{"filePath":"` + esc(png) + `"}`, 404, "Thread not found: nope"},
		{url, `{"filePath":"` + esc(dir) + `/gone.png"}`, 404, "File not found: " + filepath.Join(dir, "gone.png")},
		{url, `{"filePath":"` + esc(dir) + `"}`, 400, "Not a file: " + dir},
		{url, `{"filePath":"` + esc(txt) + `"}`, 400, "Unsupported image type: .txt"},
		{url, `{"filePath":"` + esc(noext) + `"}`, 400, "Unsupported image type: unknown"},
	}
	for _, c := range cases {
		if got := obj("POST", c.target, c.body, c.status).Val("error"); got != c.err {
			t.Errorf("%s: error %v, want %q", c.body, got, c.err)
		}
	}

	got := obj("POST", url, `{"filePath":"`+esc(png)+`","caption":"  look  "}`, 200)
	id := got.Val("messageId").(string)
	sum := sha256.Sum256(data)
	name := "inline-" + hex.EncodeToString(sum[:])[:16] + ".png"
	if b, err := os.ReadFile(filepath.Join(svc.DataDir, "gallery_cache", name)); err != nil || string(b) != string(data) {
		t.Fatalf("cache file: %v", err)
	}
	r := b97Read(t, db, id)
	ui := strings.TrimPrefix(id, "t--")
	want := `{"id":"` + ui + `","role":"assistant","parts":[{"type":"file","filename":"Shot.PNG","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/` + name + `"},{"type":"text","text":"look"}]}`
	if r.message != want || r.metadata != "{}" || r.parent.String != "a" || r.depth != 0 {
		t.Fatalf("row = %+v\nwant %s", r, want)
	}
	if op := node.last(t); op.Val("op") != "notice-added" || op.Val("messageId") != id {
		t.Fatalf("op = %s", jsonx.Marshal(op))
	}
	// Same bytes again: the cache file is kept, no caption part; an idle
	// thread's messageId is ignored (no in-flight message to join).
	got = obj("POST", url, `{"filePath":"`+esc(png)+`","caption":"   ","messageId":"m"}`, 200)
	r = b97Read(t, db, got.Val("messageId").(string))
	if strings.Contains(r.message, `"text"`) || r.parent.String != id {
		t.Fatalf("second row = %+v", r)
	}

	// `alma send video` in an Alma chat: a clip goes in as a playable file
	// part, cached under a video extension (Discord: NIZIX).
	mov := filepath.Join(dir, "clip.MOV")
	vdata := []byte("\x00\x00\x00\x14ftypqt  fake")
	if err := os.WriteFile(mov, vdata, 0o644); err != nil {
		t.Fatal(err)
	}
	got = obj("POST", url, `{"filePath":"`+esc(mov)+`"}`, 200)
	vsum := sha256.Sum256(vdata)
	vname := "inline-" + hex.EncodeToString(vsum[:])[:16] + ".mov"
	if _, err := os.Stat(filepath.Join(svc.DataDir, "gallery_cache", vname)); err != nil {
		t.Fatalf("video cache file: %v", err)
	}
	r = b97Read(t, db, got.Val("messageId").(string))
	if !strings.Contains(r.message, `"filename":"clip.MOV","mediaType":"video/quicktime","url":"http://localhost:23001/api/gallery/cache/`+vname+`"`) {
		t.Fatalf("video row = %s", r.message)
	}

	n := b97Count(t, db)
	def("POST", url, `{"filePath":7}`)                           // path.resolve throws
	def("POST", url, `{"filePath":"rel.png"}`)                   // Node's cwd
	def("POST", url, `{"filePath":"`+esc(png)+`","caption":{}}`) // caption.trim throws
	busy["t"] = true
	def("POST", url, `{"filePath":"`+esc(png)+`","messageId":"m"}`) // the in-flight message may take it
	busy["t"] = false
	svc.BeginWrite = nil
	def("POST", url, `{"filePath":"`+esc(png)+`"}`)
	if b97Count(t, db) != n {
		t.Fatal("a deferred request wrote")
	}
}

// TestB97ACPCommands: the provider checks and the agents without slash
// commands; any other agent's session is Node's.
func TestB97ACPCommands(t *testing.T) {
	_, _, svc, _, obj, def := setupB97(t)
	db := svc.DB()
	ins := func(id, typ string, cmd any) {
		exec(t, db, `INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, enabled, created_at, updated_at)
			VALUES (?, 'p', ?, '[]', '[]', '', ?, 1, ?, ?)`, id, typ, cmd, ts, ts)
	}
	ins("oa", "openai", nil)
	ins("empty", "acp", "")
	ins("gem", "acp", "gemini")
	ins("agy", "acp", "agy-acp")
	ins("claude", "acp", "claude-code-acp")
	u := func(p string) string { return "/api/threads/t/providers/" + p + "/acp-commands" }
	for p, want := range map[string]struct {
		status int
		err    string
	}{
		"nope":  {404, "Provider not found"},
		"oa":    {400, "Provider is not an ACP provider"},
		"empty": {400, "ACP command is not configured"},
	} {
		if got := obj("GET", u(p), "", want.status).Val("error"); got != want.err {
			t.Errorf("%s: %v", p, got)
		}
	}
	for _, p := range []string{"gem", "agy"} {
		got := obj("GET", u(p), "", 200)
		if string(jsonx.Marshal(got)) != `{"commands":[],"threadId":"t","providerId":"`+p+`"}` {
			t.Errorf("%s: %s", p, jsonx.Marshal(got))
		}
	}
	def("GET", u("claude"), "")
}

// TestB97Compact: Go answers the missing thread; compaction is Node's.
func TestB97Compact(t *testing.T) {
	_, _, _, _, obj, def := setupB97(t)
	if obj("POST", "/api/threads/nope/compact", "", 404).Val("error") != "Thread not found" {
		t.Fatal("404")
	}
	def("POST", "/api/threads/t/compact", "")
}

// TestG454CompactRoute: with the server's Go compaction the route answers
// what it answers, passes the body's model, and defers on its why or a bad
// body; a missing thread is still 404 before it runs.
func TestG454CompactRoute(t *testing.T) {
	_, _, svc, _, obj, def := setupB97(t)
	var asked []string
	why := ""
	svc.CompactManual = func(_ context.Context, threadID, model string) (int, *jsonx.Object, string) {
		asked = append(asked, threadID+"|"+model)
		if why != "" {
			return 0, nil, why
		}
		o := jsonx.NewObject()
		o.Set("success", true)
		o.Set("compactedCount", 3)
		return 200, o, ""
	}
	if o := obj("POST", "/api/threads/t/compact", `{"model":"p:m"}`, 200); o.Val("success") != true || jsonx.MarshalString(o.Val("compactedCount")) != "3" {
		t.Fatalf("answer %s", jsonx.MarshalString(o))
	}
	obj("POST", "/api/threads/t/compact", "", 200)
	if strings.Join(asked, ",") != "t|p:m,t|" {
		t.Fatalf("asked %v", asked)
	}
	obj("POST", "/api/threads/nope/compact", "", 404)
	def("POST", "/api/threads/t/compact", `{"model":`)
	why = "compact: Node up"
	def("POST", "/api/threads/t/compact", "")
	if len(asked) != 3 {
		t.Fatalf("asked %v", asked)
	}
}

// TestB97SendWidget verifies standalone append, live Go turn injection, and
// busy/missing refusals for POST /api/threads/:threadId/send-widget.
func TestB97SendWidget(t *testing.T) {
	node, busy, svc, gate, obj, _ := setupB97(t)
	db := svc.DB()
	dir := t.TempDir()
	htmlFile := filepath.Join(dir, "card.html")
	if err := os.WriteFile(htmlFile, []byte("<div>hello</div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ver := 0
	svc.SnapshotWidget = func(_ context.Context, threadID, existingCardID, fp, title, desc string, extraAssets []string) (string, int, string, string, string, error) {
		ver++
		cid := existingCardID
		if cid == "" {
			cid = "card_test_1"
		}
		if title == "" {
			title = "My Card"
		}
		return cid, ver, title, desc, "<div>rewritten:" + filepath.Base(fp) + "</div>", nil
	}

	url := "/api/threads/t/send-widget"
	if got := obj("POST", "/api/threads/nope/send-widget", `{"filePath":"`+esc(htmlFile)+`"}`, 404).Val("error"); got != "Thread not found: nope" {
		t.Fatalf("missing thread: %v", got)
	}
	if got := obj("POST", url, `{}`, 400).Val("error"); got != "filePath required" {
		t.Fatalf("missing path: %v", got)
	}

	// Standalone append on idle thread.
	got := obj("POST", url, `{"filePath":"`+esc(htmlFile)+`","title":"Demo","description":"Sub"}`, 200)
	if got.Val("ok") != true || got.Val("cardId") != "card_test_1" || jsonx.MarshalString(got.Val("version")) != "1" {
		t.Fatalf("standalone answer = %s", jsonx.Marshal(got))
	}
	id := got.Val("messageId").(string)
	r := b97Read(t, db, id)
	if !strings.Contains(r.message, `"type":"tool-widgetRenderer"`) ||
		!strings.Contains(r.message, `"cardId":"card_test_1"`) ||
		!strings.Contains(r.message, `"html":"<div>rewritten:card.html</div>"`) {
		t.Fatalf("standalone row = %s", r.message)
	}
	if op := node.last(t); op.Val("op") != "notice-added" || op.Val("messageId") != id {
		t.Fatalf("op = %s", jsonx.Marshal(op))
	}

	// Live Go turn injection.
	busy["t"] = true
	svc.NodeLessTurn = func(threadID string) (string, bool) { return "t--live-1", threadID == "t" }
	var injectedRaw string
	svc.InjectParts = func(threadID, msgID string, raw []byte) bool {
		injectedRaw = threadID + "|" + msgID + "|" + string(raw)
		return true
	}
	got = obj("POST", url, `{"filePath":"`+esc(htmlFile)+`","cardId":"card_test_1","messageId":"t--live-1","toolCallId":"tc_1"}`, 200)
	if got.Val("injected") != true || got.Val("messageId") != "t--live-1" || jsonx.MarshalString(got.Val("version")) != "2" {
		t.Fatalf("injected answer = %s", jsonx.Marshal(got))
	}
	if !strings.Contains(injectedRaw, `"afterToolCallId":"tc_1"`) || !strings.Contains(injectedRaw, `"cardId":"card_test_1"`) {
		t.Fatalf("injected payload = %s", injectedRaw)
	}

	// Live Node-managed turn injection (when Go does not own the live turn).
	svc.NodeLessTurn = nil
	origResp := node.resp
	node.resp = func(op *jsonx.Object) *jsonx.Object {
		if op.Val("op") == "inject-part" {
			o := jsonx.NewObject()
			o.Set("injected", true)
			o.Set("messageId", "t--node-live-1")
			return o
		}
		return origResp(op)
	}
	got = obj("POST", url, `{"filePath":"`+esc(htmlFile)+`","cardId":"card_test_1","messageId":"t--node-live-1","toolCallId":"tc_node_1"}`, 200)
	if got.Val("injected") != true || got.Val("messageId") != "t--node-live-1" || jsonx.MarshalString(got.Val("version")) != "3" {
		t.Fatalf("node-injected answer = %s", jsonx.Marshal(got))
	}
	op := node.last(t)
	if op.Val("op") != "inject-part" || op.Val("threadId") != "t" || op.Val("messageId") != "t--node-live-1" || op.Val("toolCallId") != "tc_node_1" {
		t.Fatalf("node inject-part op = %s", jsonx.Marshal(op))
	}
	partObj, ok := jsonx.AsObject(op.Val("part"))
	if !ok || partObj.Val("type") != "tool-widgetRenderer" {
		t.Fatalf("node inject-part part = %s", jsonx.Marshal(op.Val("part")))
	}

	// Live Node-managed turn with mismatched stale messageId returns 409.
	node.resp = func(op *jsonx.Object) *jsonx.Object {
		if op.Val("op") == "inject-part" {
			o := jsonx.NewObject()
			o.Set("injected", false)
			o.Set("mismatch", true)
			return o
		}
		return origResp(op)
	}
	if errMsg := obj("POST", url, `{"filePath":"`+esc(htmlFile)+`","messageId":"t--stale"}`, 409).Val("error"); errMsg != "Thread is currently generating" {
		t.Fatalf("node mismatch conflict = %v", errMsg)
	}

	// Busy thread where neither Go nor Node claims the live turn rejects cleanly with 409.
	node.resp = origResp
	gate.busy = true
	if errMsg := obj("POST", url, `{"filePath":"`+esc(htmlFile)+`"}`, 409).Val("error"); errMsg != "Thread is currently generating" {
		t.Fatalf("busy conflict = %v", errMsg)
	}
	gate.busy = false
	busy["t"] = false
}

// esc is s as the inside of a JSON string, so a Windows path keeps its
// backslashes in a hand-written body.
func esc(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
