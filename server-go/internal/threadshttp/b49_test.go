package threadshttp

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestB49TextTokens(t *testing.T) {
	for s, want := range map[string]int{"": 0, "abcd": 1, "abcde": 2, "中文": 1, "中": 1, "a中": 2, "😀": 1, "こんにちは": 3} {
		if got := textTokens(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

func TestB49SentAtLocal(t *testing.T) {
	const at = "2026-01-01T00:00:00.000Z"
	for _, c := range []struct{ zone, host, want string }{
		{"Asia/Shanghai", "UTC", "2026-01-01 08:00:00 Thu (Asia/Shanghai, UTC+08:00) sender local time"},
		{"Asia/Kolkata", "UTC", "2026-01-01 05:30:00 Thu (Asia/Kolkata, UTC+05:30) sender local time"},
		{"", "America/New_York", "2025-12-31 19:00:00 Wed (America/New_York, UTC-05:00) host local time; sender timezone not recorded"},
		{"", "UTC", "2026-01-01 00:00:00 Thu (UTC, UTC+00:00) host local time; sender timezone not recorded"},
		{"unknown", "UTC", "2026-01-01 00:00:00 Thu (UTC, UTC+00:00) host local time; sender timezone not recorded"},
		{"Unknown", "Asia/Shanghai", "2026-01-01 08:00:00 Thu (Asia/Shanghai, UTC+08:00) host local time; sender timezone not recorded"},
	} {
		got, err := sentAtLocal(at, c.zone, c.host)
		if err != nil || got != c.want {
			t.Errorf("%s/%s: %q %v", c.zone, c.host, got, err)
		}
	}
	for _, z := range []string{"Nope/Zone", "Local", "../etc", "Asia/Shanghai "} {
		if _, err := sentAtLocal(at, z, "UTC"); !errors.Is(err, errDefer) {
			t.Errorf("%q: %v, want defer", z, err)
		}
	}
}

func TestB49PartText(t *testing.T) {
	obj := func(s string) any {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	big := strings.Repeat("A", 5000)
	for in, want := range map[string]string{
		`null`:                            "",
		`{"type":"text","text":"x"}`:      "x",
		`{"type":"text","text":0}`:        "",
		`{"type":"reasoning","text":"r"}`: "r",
		`{"type":"step-start"}`:           "",
		`{"type":"tool-Read","toolCallId":"c","input":{"a":1},"output":"o"}`:      `c  {"a":1} o`,
		`{"type":"dynamic-tool","toolName":"n","rawInput":"raw","errorText":"e"}`: ` n raw e`,
		`{"type":"tool-X","output":{"image_base64":"` + big + `","n":[1]}}`:       `   {"image_base64":"` + imagePlaceholder + `","n":[1]}`,
		`{"type":"tool-X","output":{"text":"` + big + `"}}`:                       `   {"text":"` + big + `"}`,
		`{"type":"file","data":"abcde"}`:                                          "FF",
		`{"type":"file","file":{},"data":"abcde"}`:                                "",
		`{"type":"source-url","source":{"url":"u"}}`:                              "u",
		`{"type":"source-url","source":"s"}`:                                      "",
	} {
		got, err := partText(obj(in))
		if err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for _, in := range []string{`"x"`, `5`, `{}`, `{"type":1}`, `{"type":"text","text":5}`, `{"type":"tool-X","toolCallId":{}}`, `{"type":"source","source":{"title":1}}`} {
		if _, err := partText(obj(in)); !errors.Is(err, errDefer) {
			t.Errorf("%s: %v, want defer", in, err)
		}
	}
}

func TestB49ReplyNote(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
		def  bool
	}{
		{`null`, "", false},
		{`[1]`, "", false},
		{`{"messageId":"optimistic-1"}`, "", false},
		{`{"messageId":" m ","role":"user","excerpt":"hi there"}`, "[The user is replying to their own earlier message (message id m). Quoted excerpt:\n> hi there\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		{`{"messageId":"m"}`, "[The user is replying to your (the assistant’s) earlier message (message id m). Quoted excerpt:\n> (no text — an attachment or tool output)\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		// G455: replyExcerpt cleans in Go
		{`{"messageId":"m","excerpt":"a  b"}`, "[The user is replying to your (the assistant’s) earlier message (message id m). Quoted excerpt:\n> a b\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		{`{"messageId":"m","excerpt":"- item"}`, "[The user is replying to your (the assistant’s) earlier message (message id m). Quoted excerpt:\n> item\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		{`{"messageId":"m","excerpt":"<quote>x</quote>"}`, "[The user is replying to your (the assistant’s) earlier message (message id m). Quoted excerpt:\n> (no text — an attachment or tool output)\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		{`{"messageId":"m","excerpt":"a\nb"}`, "[The user is replying to your (the assistant’s) earlier message (message id m). Quoted excerpt:\n> a b\n\"This\"/\"that\" in their message refers to the quoted message.]", false},
		{`{"messageId":"m","excerpt":"a\ufffd"}`, "", true},
	} {
		v, _ := jsonx.Parse([]byte(c.in))
		got, err := replyNote(v)
		if c.def != errors.Is(err, errDefer) || got != c.want {
			t.Errorf("%s: %q %v", c.in, got, err)
		}
	}
}

func TestB49ReplyOrCitesNote(t *testing.T) {
	v, _ := jsonx.Parse([]byte(`{"replyTo":{"messageId":"a1","threadId":"t1","role":"assistant","excerpt":"First point"},"cites":[{"messageId":"a1","role":"assistant","text":"First point"},{"messageId":"u1","role":"user","text":"Second point"}]}`))
	got, err := replyOrCitesNote(v.(*jsonx.Object))
	if err != nil {
		t.Fatal(err)
	}
	want := "[The user is quoting 2 passages from earlier messages:\n1. your (the assistant’s) earlier message (message id a1):\n> First point\n2. their own earlier message (message id u1):\n> Second point\n\"This\"/\"that\" in their message refers to these quoted passages.]"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// A cite's note is the user's reply to that passage; the model reads each
// passage with its reply, one passage too (Discord: 一个喷嚏是思念).
func TestB49CiteNotes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"cites":[{"messageId":"a1","role":"assistant","text":"Which language?","note":"  Python "},{"messageId":"a1","role":"assistant","text":"A database?","note":"yes, SQLite"}]}`, "[The user is quoting 2 passages from earlier messages, with a reply under each one they answered:\n1. your (the assistant’s) earlier message (message id a1):\n> Which language?\nThe user's reply to this passage: Python\n2. your (the assistant’s) earlier message (message id a1):\n> A database?\nThe user's reply to this passage: yes, SQLite\nEach reply is about the passage above it; answer them one by one. Their message may repeat the replies as numbered lines.]"},
		{`{"cites":[{"messageId":"a1","role":"assistant","text":"Which language?","note":"Go"}]}`, "[The user is quoting a passage from earlier messages, with a reply under each one they answered:\n1. your (the assistant’s) earlier message (message id a1):\n> Which language?\nThe user's reply to this passage: Go\nEach reply is about the passage above it; answer them one by one. Their message may repeat the replies as numbered lines.]"},
	} {
		v, _ := jsonx.Parse([]byte(c.in))
		got, err := replyOrCitesNote(v.(*jsonx.Object))
		if err != nil || got != c.want {
			t.Fatalf("got:\n%s\nwant:\n%s (%v)", got, c.want, err)
		}
	}
}

// TestB49Effective: compaction's rules — dead rows, the summary, a re-run
// replacing it, a partial row's live tail, a hollow assistant tail.
func TestB49Effective(t *testing.T) {
	meta := func(s string) *jsonx.Object {
		v, _ := jsonx.Parse([]byte(s))
		return v.(*jsonx.Object)
	}
	p := func(s string) []any {
		v, _ := jsonx.Parse([]byte(s))
		return v.([]any)
	}
	at := "2026-01-01T00:00:00.000Z"
	rows := []effRow{
		{id: "c1", role: "user", createdAt: at, meta: meta(`{"isCompacted":true}`), parts: p(`[{"type":"text","text":"old"}]`), hasParts: true},
		{id: "i1", role: "assistant", createdAt: at, meta: meta(`{"isCompactionIndicator":true,"compactionSummary":"S1","compactedMessageIds":["c1"]}`), hasParts: true},
		{id: "i2", role: "assistant", createdAt: at, meta: meta(`{"isCompactionIndicator":true,"compactionSummary":"S2","compactedMessageIds":["c1"]}`), hasParts: true},
		{id: "p1", role: "assistant", createdAt: at, meta: meta(`{"compactedPartsBefore":1.5}`), parts: p(`[{"type":"text","text":"gone"},{"type":"text","text":"kept"}]`), hasParts: true},
		{id: "p2", role: "assistant", createdAt: at, meta: meta(`{"compactedPartsBefore":1}`), parts: p(`[{"type":"text","text":"gone"},{"type":"reasoning","text":"r"}]`), hasParts: true},
		{id: "a", role: "assistant", createdAt: at, meta: meta(`{}`)},
	}
	msgs, err := buildEffective(rows, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, string(jsonx.Marshal(m.parts))+"/"+map[bool]string{true: "a", false: "-"}[m.hasParts])
	}
	want := []string{
		`[{"type":"text","text":"<context_from_earlier_conversation>\nS2\n</context_from_earlier_conversation>"}]/a`,
		`[{"type":"text","text":"kept"}]/a`,
		`[]/-`,
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("effective:\n%s", strings.Join(got, "\n"))
	}
}

// TestB49ContextUsage: Node's checks in its order, the estimate, the stored
// usage and when it is stale, and the defers.
func TestB49ContextUsage(t *testing.T) {
	db, reg, svc := setupB26(t)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("contextWindow", 1000.0)
		o.Set("fixedOverhead", 0.0)
		o.Set("wireRatio", 1.0)
		o.Set("hostZone", "UTC")
		return o
	}}
	svc.Node = node.call
	get := func(target string, status int) string {
		t.Helper()
		return string(jsonx.Marshal(routetest.Obj(t, reg, "GET", target, "", status)))
	}
	const p = "/api/threads/t/context-usage"
	if got := get(p, 400); got != `{"error":"Model parameter is required"}` {
		t.Fatal(got)
	}
	if got := get("/api/threads/none/context-usage?model=a:b", 404); got != `{"error":"Thread not found"}` {
		t.Fatal(got)
	}
	thread(t, db, "e", "E", `{"activePath":[],"_activePathRebuilt":true,"chronology":{"firstUserMessageAt":null,"lastUserMessageAt":null,"coverage":"active-path"}}`)
	if got := get("/api/threads/e/context-usage?model=nocolon", 200); got != `{"threadId":"e","usagePercent":0,"totalTokens":0,"contextWindow":128000}` {
		t.Fatal(got)
	}
	settled(t, db)
	if got := get(p+"?model=nocolon", 400); got != `{"error":"Invalid model format"}` {
		t.Fatal(got)
	}
	if node.count() != 0 {
		t.Fatalf("Node asked %d times before the model was parsed", node.count())
	}

	// u: the sent-at line + "hello world"; a: "hm" + "hi".
	line := "[Message sent-at: 2026-01-01 00:00:00 Thu (UTC, UTC+00:00) host local time; sender timezone not recorded (= 2026-01-01T00:00:00.000Z); message time is not event/due/completion time.]"
	want := 50 + textTokens(line+" hello world ") + 10 + textTokens("hm hi ") + 10
	got := routetest.Obj(t, reg, "GET", p+"?model=a:b", "", 200)
	if got.Val("totalTokens") != float64(want) || got.Val("contextWindow") != 1000.0 {
		t.Fatalf("estimate: %s, want %d", jsonx.Marshal(got), want)
	}
	if op := node.last(t); op.Val("op") != "context-gauge" || op.Val("providerId") != "a" || op.Val("modelId") != "b" || op.Val("threadId") != "t" {
		t.Fatalf("op: %s", jsonx.Marshal(op))
	}

	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":100,"outputTokens":20,"cachedInputTokens":300}}' WHERE id = 'a'`)
	if got := get(p+"?model=a:b", 200); got != `{"threadId":"t","usagePercent":42,"totalTokens":420,"contextWindow":1000}` {
		t.Fatalf("usage: %s", got)
	}
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":123,"outputTokens":0}}' WHERE id = 'a'`)
	if got := get(p+"?model=a:b", 200); got != `{"threadId":"t","usagePercent":12.3,"totalTokens":123,"contextWindow":1000}` {
		t.Fatalf("usage: %s", got)
	}

	const asst = `UPDATE chat_messages SET metadata = NULL, message = '` + asstMsg + `' WHERE id = 'a'`
	for _, q := range []string{
		`UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":"5"}}' WHERE id = 'a'`,
		`UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":5,"outputTokens":"1"}}' WHERE id = 'a'`,
		`UPDATE chat_messages SET metadata = NULL, message = '{"role":"assistant","parts":[{"type":3}]}' WHERE id = 'a'`,
		`UPDATE chat_messages SET message = '{"role":"assistant","parts":{"type":"text"}}' WHERE id = 'a'`,
		`UPDATE chat_messages SET message = '{"role":"assistant","parts":[{"type":"text","text":5}]}' WHERE id = 'a'`,
		`UPDATE chat_messages SET metadata = '{"sentAtTimeZone":"Nowhere/Land"}' WHERE id = 'u'`,
		`UPDATE chat_messages SET metadata = '{"replyTo":{"messageId":"m","excerpt":"\ufffd"}}' WHERE id = 'u'`,
	} {
		exec(t, db, q)
		isDefer(t, reg, "GET", p+"?model=a:b", "")
		exec(t, db, asst)
		exec(t, db, `UPDATE chat_messages SET metadata = NULL WHERE id = 'u'`)
	}
	exec(t, db, `UPDATE chat_messages SET metadata = '{"sentAtTimeZone":"Asia/Kolkata","replyTo":{"messageId":"m","excerpt":"hi"},"personalBusy":true}' WHERE id = 'u'`)
	got = routetest.Obj(t, reg, "GET", p+"?model=a:b", "", 200)
	line = "[Message sent-at: 2026-01-01 05:30:00 Thu (Asia/Kolkata, UTC+05:30) sender local time (= 2026-01-01T00:00:00.000Z); message time is not event/due/completion time.]"
	rt, _ := jsonx.Parse([]byte(`{"messageId":"m","excerpt":"hi"}`))
	reply, _ := replyNote(rt)
	want = 50 + textTokens(line+" "+busyNote+" "+reply+" hello world ") + 10 + textTokens("hm hi ") + 10
	if got.Val("totalTokens") != float64(want) {
		t.Fatalf("notes: %s, want %d", jsonx.Marshal(got), want)
	}
	exec(t, db, `UPDATE chat_messages SET metadata = NULL WHERE id = 'u'`)
	get(p+"?model=a:b", 200)
	isDefer(t, reg, "GET", p+"?model=a:b&model=c:d", "")

	// A stale stored chronology: getThreadWithMessages' refresh, written in
	// Go with skipUpdatedAt (G23: a lazy launch's gauge no longer wakes Node).
	stale := `UPDATE chat_threads SET metadata = json_set(metadata, '$.chronology', json('{"coverage":"stale"}')) WHERE id = 't'`
	readMeta := func() (cov, updated string) {
		t.Helper()
		if err := db.QueryRow(`SELECT coalesce(json_extract(metadata, '$.chronology.coverage'), ''), updated_at FROM chat_threads WHERE id = 't'`).Scan(&cov, &updated); err != nil {
			t.Fatal(err)
		}
		return cov, updated
	}
	exec(t, db, stale)
	_, before := readMeta()
	if got := get(p+"?model=a:b", 200); !strings.Contains(got, `"threadId":"t"`) {
		t.Fatalf("stale chronology: %s", got)
	}
	if cov, after := readMeta(); cov != "active-path" || after != before {
		t.Fatalf("refresh: coverage %q, updated_at %s -> %s", cov, before, after)
	}
	exec(t, db, stale)
	t.Setenv("ALMA_NODE_GEN_THREAD_REFRESH", "1")
	isDefer(t, reg, "GET", p+"?model=a:b", "")
	if cov, _ := readMeta(); cov != "stale" {
		t.Fatalf("kill switch wrote: %q", cov)
	}
	svc.Node = nil
	isDefer(t, reg, "GET", p+"?model=a:b", "")
}

// TestB49ToolOutputsCleared: the boundary the newest indicator row carries
// clears every clearable tool output up to it (Discord: kenton).
func TestB49ToolOutputsCleared(t *testing.T) {
	meta := func(s string) *jsonx.Object {
		v, _ := jsonx.Parse([]byte(s))
		return v.(*jsonx.Object)
	}
	var parts []any
	for i := 0; i < 6; i++ {
		p := jsonx.NewObject()
		p.Set("type", "tool-Bash")
		p.Set("toolCallId", "c"+string(rune('0'+i)))
		p.Set("state", "output-available")
		p.Set("output", strings.Repeat("x", 20000))
		parts = append(parts, p)
	}
	at := "2026-01-01T00:00:00.000Z"
	text := func(s string) []any { return []any{textPart(s)} }
	rows := []effRow{
		{id: "u", role: "user", createdAt: at, meta: meta(`{}`), parts: text("go"), hasParts: true},
		{id: "a", role: "assistant", createdAt: at, meta: meta(`{}`), parts: parts, hasParts: true},
		{id: "i", role: "assistant", createdAt: at, meta: meta(`{"isCompactionIndicator":true,"compactionSummary":"earlier","toolOutputsClearedThrough":"c2"}`), parts: text("Compacted"), hasParts: true},
	}
	// A newer boundary whose call is gone leaves the older one in force.
	gone := effRow{id: "g", role: "assistant", createdAt: at, meta: meta(`{"toolOutputsClearedThrough":"c1_dup_4"}`), parts: text("on"), hasParts: true}
	for _, rows := range [][]effRow{rows, append(slices.Clone(rows), gone)} {
		b49ToolOutputsCleared(t, rows, parts)
	}
}

func b49ToolOutputsCleared(t *testing.T, rows []effRow, parts []any) {
	t.Helper()
	msgs, err := buildEffective(rows, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	var got []bool
	for _, m := range msgs {
		for _, p := range m.parts {
			o := p.(*jsonx.Object)
			if _, ok := o.Val("toolCallId").(string); ok {
				got = append(got, strings.HasPrefix(o.Val("output").(string), "[Output cleared"))
			}
		}
	}
	if want := []bool{true, true, true, false, false, false}; len(got) != 6 || got[0] != want[0] || got[2] != want[2] || got[3] != want[3] || got[5] != want[5] {
		t.Fatalf("cleared %v", got)
	}
	if parts[0].(*jsonx.Object).Val("output") != strings.Repeat("x", 20000) {
		t.Fatal("stored parts changed")
	}
}

// TestB49ContextUsageTimingsOnly: a newer turn whose usage holds no input
// tokens (an ACP agent records only timings) ends the scan, so the gauge
// estimates instead of keeping an older turn's count frozen under every
// later one (Discord: Ling_Ruilin). A turn with no usage at all (one still
// streaming, or stopped) is still passed over.
func TestB49ContextUsageTimingsOnly(t *testing.T) {
	db, reg, svc := setupB26(t)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("contextWindow", 100000.0)
		o.Set("fixedOverhead", 0.0)
		o.Set("wireRatio", 1.0)
		o.Set("hostZone", "UTC")
		return o
	}}
	svc.Node = node.call
	settled(t, db)
	exec(t, db, `UPDATE chat_threads SET metadata = json_set(metadata, '$.activePath', json('["u","a","u2","a2"]')) WHERE id = 't'`)
	row(t, db, "u2", "t", "a", "2026-01-01T00:00:02.000Z", `{"id":"u2","role":"user","parts":[{"type":"text","text":"more"}]}`)
	row(t, db, "a2", "t", "u2", "2026-01-01T00:00:03.000Z", `{"id":"a2","role":"assistant","parts":[{"type":"text","text":"ok"}]}`)
	const p = "/api/threads/t/context-usage?model=a:b"
	total := func() float64 {
		t.Helper()
		return routetest.Obj(t, reg, "GET", p, "", 200).Val("totalTokens").(float64)
	}
	estimate := total()
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":90000,"outputTokens":10}}' WHERE id = 'a'`)
	if got := total(); got != 90010 {
		t.Fatalf("a2 without usage is passed over: %v, want 90010", got)
	}
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"durationMs":1200}}' WHERE id = 'a2'`)
	if got := total(); got != estimate {
		t.Fatalf("a2 with timings only: %v, want the estimate %v", got, estimate)
	}
}

// A long agent reply cut off before it recorded its usage is estimated, and
// only from what followed the agent's own last compaction: the rest has left
// its context (GitHub #652: 503%). A plain model is sent the whole reply.
func TestB49ContextUsageAfterAgentCompaction(t *testing.T) {
	db, reg, svc := setupB26(t)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("contextWindow", 100000.0)
		o.Set("fixedOverhead", 0.0)
		o.Set("wireRatio", 1.0)
		o.Set("hostZone", "UTC")
		return o
	}}
	svc.Node = node.call
	settled(t, db)
	exec(t, db, `CREATE TABLE IF NOT EXISTS providers (id TEXT PRIMARY KEY, type TEXT)`)
	exec(t, db, `INSERT INTO providers (id, type) VALUES ('agent', 'acp'), ('plain', 'openai')`)
	big := `{"type":"text","text":"` + strings.Repeat("word ", 40_000) + `"}`
	compact := func(more string) string {
		return `{"type":"tool-Compact conversation","toolCallId":"c","state":"output-available","input":{},"output":""` + more + `}`
	}
	total := func(provider string, parts ...string) float64 {
		t.Helper()
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`, `{"id":"a","role":"assistant","parts":[`+strings.Join(parts, ",")+`]}`)
		return routetest.Obj(t, reg, "GET", "/api/threads/t/context-usage?model="+provider+":m", "", 200).Val("totalTokens").(float64)
	}
	tail := `{"type":"text","text":"after"}`
	if got := total("agent", big, compact(""), big, compact(""), tail); got > 200 {
		t.Fatalf("an agent's compacted reply counts %v tokens", got)
	}
	if got := total("agent", big, compact(""), big); got < 30_000 || got > 60_000 {
		t.Fatalf("what followed the compaction counts %v tokens", got)
	}
	if got := total("agent", big, compact(`,"parentToolCallId":"task"`), tail); got < 30_000 {
		t.Fatalf("a subagent's compaction dropped the main context: %v", got)
	}
	if got := total("plain", big, compact(""), tail); got < 30_000 {
		t.Fatalf("a plain model gets the whole reply, counted %v", got)
	}
}

// TestB49ContextUsageImagesAndExclusions reproduces tangcuyu's report:
// 4 large (~250KB) base64 PNG screenshots in user messages and tool outputs
// must price at ~6.4k tokens (not 250k+/101%), real stored provider usage must
// not be inflated, and removing/restoring images via PUT /context-images must
// immediately update GET /context-usage on both estimate and stored-usage paths.
func TestB49ContextUsageImagesAndExclusions(t *testing.T) {
	db, reg, svc := setupB26(t)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("contextWindow", 272000.0)
		o.Set("fixedOverhead", 1500.0)
		o.Set("wireRatio", 1.0)
		o.Set("hostZone", "UTC")
		return o
	}}
	svc.Node = node.call
	settled(t, db)

	// ~248KB raw PNG -> 330k base64 chars each.
	bigBase64 := strings.Repeat("iVBORw0KGgoAAAANSUhEUg", 15_000)
	dataURL1 := "data:image/png;base64," + bigBase64
	dataURL2 := "data:image/png;base64,BBBB" + bigBase64[4:]
	toolB64 := "CCCC" + bigBase64[4:]

	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`,
		`{"id":"u","role":"user","parts":[`+
			`{"type":"text","text":"Check these screenshots"},`+
			`{"type":"file","mediaType":"image/png","url":"`+dataURL1+`"},`+
			`{"type":"file","mediaType":"image/png","url":"`+dataURL2+`"}`+
			`]}`)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`,
		`{"id":"a","role":"assistant","parts":[`+
			`{"type":"tool-Screenshot","toolCallId":"s1","state":"output-available","input":{},"output":{"success":true,"image_base64":"`+toolB64+`","mime_type":"image/png"}},`+
			`{"type":"tool-Read","toolCallId":"s2","state":"output-available","input":{"file_path":"/tmp/s4.png"},"output":{"is_image":true,"image_cache_file":"inline-s4.png","mime_type":"image/png","content":"Image"}},`+
			`{"type":"text","text":"Inspected all four screenshots."}`+
			`]}`)

	const usagePath = "/api/threads/t/context-usage?model=a:b"
	const imgsPath = "/api/threads/t/context-images"
	readUsage := func() (float64, float64) {
		t.Helper()
		o := routetest.Obj(t, reg, "GET", usagePath, "", 200)
		return o.Val("totalTokens").(float64), o.Val("usagePercent").(float64)
	}

	// 1) Estimate path (no stored usage): 4 screenshots (~6.4k) + fixedOverhead (1.5k) ~= 8k, NOT 273k / 101%!
	estAll, pctAll := readUsage()
	if estAll < 7500 || estAll > 10000 || pctAll > 5 {
		t.Fatalf("4 screenshots estimate: tokens=%v pct=%v%%, want ~8000 (<5%%)", estAll, pctAll)
	}

	// 2) Excluding 3 of 4 images via PUT /context-images immediately reduces estimate by ~4,800 tokens.
	routetest.Obj(t, reg, "PUT", imgsPath, `{"keepRecent":1}`, 200)
	estOne, _ := readUsage()
	if diff := estAll - estOne; diff < 4500 || diff > 5100 {
		t.Fatalf("excluding 3 images on estimate path dropped %v tokens (from %v to %v), want ~4800", diff, estAll, estOne)
	}
	// Restore all 4 images before testing stored usage.
	routetest.Obj(t, reg, "PUT", imgsPath, `{"excluded":[]}`, 200)
	if estRestored, _ := readUsage(); estRestored != estAll {
		t.Fatalf("restoring all images: got %v, want %v", estRestored, estAll)
	}

	// 3) Stored-usage path: provider reported 184,318 tokens on a (exact truth).
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":184000,"outputTokens":318}}' WHERE id = 'a'`)
	if got, pct := readUsage(); got != 184318 || pct != 67.8 {
		t.Fatalf("stored usage with 4 images: tokens=%v pct=%v%%, want 184318 / 67.8%%", got, pct)
	}

	// 4) Excluding 3 of 4 images after a immediately drops gauge by 3*1600 = 4800 tokens.
	routetest.Obj(t, reg, "PUT", imgsPath, `{"keepRecent":1}`, 200)
	if got, _ := readUsage(); got != 184318-3*1600 {
		t.Fatalf("stored usage after keepRecent=1: got %v, want %d", got, 184318-3*1600)
	}
	// Keeping latest 3 (1 excluded) adjusts relative to the original baseline (-1600).
	routetest.Obj(t, reg, "PUT", imgsPath, `{"keepRecent":3}`, 200)
	if got, _ := readUsage(); got != 184318-1600 {
		t.Fatalf("stored usage after keepRecent=3: got %v, want %d", got, 184318-1600)
	}
	// Putting all back restores the exact 184,318 provider measurement.
	routetest.Obj(t, reg, "PUT", imgsPath, `{"excluded":[]}`, 200)
	if got, _ := readUsage(); got != 184318 {
		t.Fatalf("stored usage after restore all: got %v, want 184318", got)
	}

	// 5) After a new turn finishes (a2 with its own usage), the old baseline for a is ignored.
	routetest.Obj(t, reg, "PUT", imgsPath, `{"keepRecent":1}`, 200)
	row(t, db, "u2", "t", "a", "2026-01-01T00:00:02.000Z", `{"id":"u2","role":"user","parts":[{"type":"text","text":"next"}]}`)
	row(t, db, "a2", "t", "u2", "2026-01-01T00:00:03.000Z", `{"id":"a2","role":"assistant","parts":[{"type":"text","text":"done"}]}`)
	exec(t, db, `UPDATE chat_threads SET metadata = json_set(metadata, '$.activePath', json('["u","a","u2","a2"]'), '$.chronology', json('{"firstUserMessageAt":"`+t0+`","lastUserMessageAt":"2026-01-01T00:00:02.000Z","coverage":"active-path"}')) WHERE id = 't'`)
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":180000,"outputTokens":200}}' WHERE id = 'a2'`)
	if got, _ := readUsage(); got != 180200 {
		t.Fatalf("new turn usage must ignore stale a baseline: got %v, want 180200", got)
	}
}

func TestB49ACPContextUsageOverridesEstimateAndCumulativeOutput(t *testing.T) {
	db, reg, svc := setupB26(t)
	gaugeObj := `{"contextWindow":258400,"fixedOverhead":5359,"wireRatio":1.35,"hostZone":"UTC","outputReserve":32000}`
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object {
		v, err := jsonx.Parse([]byte(gaugeObj))
		if err != nil {
			t.Fatal(err)
		}
		return v.(*jsonx.Object)
	}}
	svc.Node = node.call
	settled(t, db)
	big := strings.Repeat("x", 400_000)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`, `{"id":"a","role":"assistant","parts":[{"type":"text","text":"`+big+`"}]}`)

	var liveUsed int
	var liveInflight, liveOK bool
	svc.ACPLiveContext = func(_, _, _ string) (int, bool, bool) {
		return liveUsed, liveInflight, liveOK
	}
	read := func() (float64, float64) {
		t.Helper()
		o := routetest.Obj(t, reg, "GET", "/api/threads/t/context-usage?model=codex-acp:gpt-6.3-astra", "", 200)
		return o.Val("totalTokens").(float64), o.Val("usagePercent").(float64)
	}

	// Mid-turn without saved usage: live ACP measurement beats the inflated estimate.
	liveUsed, liveInflight, liveOK = 139282, true, true
	if got, pct := read(); got != 139282 || pct != 53.9 {
		t.Fatalf("inflight Go ACP: got %v (%v%%), want 139282 (53.9%%)", got, pct)
	}
	// Node-hosted ACP fallback via context-gauge response.
	liveOK = false
	gaugeObj = `{"contextWindow":258400,"fixedOverhead":5359,"wireRatio":1.35,"hostZone":"UTC","outputReserve":32000,"acpContextUsed":144542,"acpContextInflight":true}`
	if got, pct := read(); got != 144542 || pct != 55.9 {
		t.Fatalf("inflight Node ACP: got %v (%v%%), want 144542 (55.9%%)", got, pct)
	}
	// Finished turn with contextTokens: ignores cumulative outputTokens (68,108).
	gaugeObj = `{"contextWindow":258400,"fixedOverhead":5359,"wireRatio":1.35,"hostZone":"UTC","outputReserve":32000}`
	exec(t, db, `UPDATE chat_messages SET metadata = '{"usage":{"inputTokens":159870,"outputTokens":68108,"contextTokens":159870}}' WHERE id = 'a'`)
	if got, pct := read(); got != 159870 || pct != 61.9 {
		t.Fatalf("stored contextTokens: got %v (%v%%), want 159870 (61.9%%)", got, pct)
	}
	// While a new turn is in flight, live inflight reading overrides older stored usage.
	liveUsed, liveInflight, liveOK = 65261, true, true
	if got, pct := read(); got != 65261 || pct != 25.3 {
		t.Fatalf("inflight post-compact overrides stale stored: got %v (%v%%), want 65261 (25.3%%)", got, pct)
	}
}
