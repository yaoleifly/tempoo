package threadshttp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func turnObjs(t *testing.T, s string) []*jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	var out []*jsonx.Object
	for _, m := range v.([]any) {
		out = append(out, m.(*jsonx.Object))
	}
	return out
}

func asAny(ms []*jsonx.Object) []any {
	out := make([]any, len(ms))
	for i, m := range ms {
		out[i] = m
	}
	return out
}

const helloLine = `{"type":"text","text":"[Message sent-at: 2026-01-01 00:00:00 Thu (UTC, UTC+00:00) host local time; sender timezone not recorded (= 2026-01-01T00:00:00.000Z); message time is not event/due/completion time.]"}`

// TestG7cTurnMessages: the read, the sent-at stamps in Node's key order,
// the retry slice, the ephemeral context and QuickChat.
func TestG7cTurnMessages(t *testing.T) {
	db, _, _ := setupB26(t)
	settled(t, db)
	ctx := context.Background()
	got, err := TurnMessages(ctx, db, "t", TurnHistoryInput{HostZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"u","role":"user","parts":[` + helloLine + `,{"type":"text","text":"hello world"}],"metadata":{"sentAt":"2026-01-01T00:00:00.000Z"}},` +
		`{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"hm","state":"streaming"},{"type":"text","text":"hi"}],"metadata":{"sentAt":"2026-01-01T00:00:01.000Z"}}]`
	if s := string(jsonx.Marshal(got.Messages)); s != want {
		t.Fatalf("messages:\n%s\nwant\n%s", s, want)
	}
	if got.Thread.Val("id") != "t" {
		t.Fatalf("thread: %v", got.Thread.Val("id"))
	}

	got, err = TurnMessages(ctx, db, "t", TurnHistoryInput{HostZone: "UTC", RetryOf: "a", Ephemeral: "CTX"})
	if err != nil {
		t.Fatal(err)
	}
	want = `[{"id":"u","role":"user","parts":[{"type":"text","text":"CTX\n\n[Message sent-at: 2026-01-01 00:00:00 Thu (UTC, UTC+00:00) host local time; sender timezone not recorded (= 2026-01-01T00:00:00.000Z); message time is not event/due/completion time.]"},{"type":"text","text":"hello world"}],"metadata":{"sentAt":"2026-01-01T00:00:00.000Z"}}]`
	if s := string(jsonx.Marshal(got.Messages)); s != want {
		t.Fatalf("retry + ephemeral:\n%s", s)
	}
	// Retrying the first message keeps everything (sliceBeforeRetriedMessage).
	got, err = TurnMessages(ctx, db, "t", TurnHistoryInput{HostZone: "UTC", RetryOf: "u"})
	if err != nil || len(got.Messages) != 2 {
		t.Fatalf("retry of the first: %v %v", got, err)
	}

	// G27 slice 4: Go's QuickChat snippet goes before the ephemeral context.
	snip, none := "SNIP", ""
	got, err = TurnMessages(ctx, db, "t", TurnHistoryInput{HostZone: "UTC", RetryOf: "a", Ephemeral: "CTX", QuickChat: true, Snippet: &snip})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(jsonx.Marshal(got.Messages)); !strings.Contains(s, `{"type":"text","text":"SNIP\n\nCTX\n\n[Message sent-at: `) {
		t.Fatalf("quick chat snippet:\n%s", s)
	}
	got, err = TurnMessages(ctx, db, "t", TurnHistoryInput{HostZone: "UTC", RetryOf: "a", QuickChat: true, Snippet: &none})
	if err != nil || !strings.Contains(string(jsonx.Marshal(got.Messages)), `{"type":"text","text":"[Message sent-at: `) {
		t.Fatalf("quick chat, no snippet: %v", err)
	}
	for name, in := range map[string]TurnHistoryInput{
		"quick chat": {HostZone: "UTC", QuickChat: true},
	} {
		if _, err := TurnMessages(ctx, db, "t", in); !errors.Is(err, ErrTurnMessagesNode) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := TurnMessages(ctx, db, "none", TurnHistoryInput{HostZone: "UTC"}); err == nil || err.Error() != "no thread" {
		t.Fatalf("no thread: %v", err)
	}
}

// TestG7cUIMessage: a split row's metadata, notes on a message without
// parts or metadata, a summary.
func TestG7cUIMessage(t *testing.T) {
	src := func(s string) *jsonx.Object { return turnObjs(t, "["+s+"]")[0] }
	m := &effMsg{role: "assistant", sentAt: "S", zone: "Asia/Tokyo", before: 1, parts: []any{textPart("kept")}, hasParts: true,
		src: src(`{"id":"x","role":"assistant","metadata":{"k":1},"parts":[{"type":"text","text":"gone"},{"type":"text","text":"kept"}]}`)}
	o, err := uiMessage(m)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(jsonx.Marshal(o)); s != `{"id":"x","role":"assistant","metadata":{"k":1,"compactedPartsBefore":1,"sentAt":"S","sentAtTimeZone":"Asia/Tokyo"},"parts":[{"type":"text","text":"kept"}]}` {
		t.Fatal(s)
	}
	m = &effMsg{role: "user", sentAt: "S", notes: true, parts: []any{textPart("line"), textPart("note")}, hasParts: true, src: src(`{"role":"user"}`)}
	if o, _ = uiMessage(m); string(jsonx.Marshal(o)) != `{"role":"user","parts":[{"type":"text","text":"line"},{"type":"text","text":"note"}],"metadata":{"sentAt":"S"}}` {
		t.Fatal(string(jsonx.Marshal(o)))
	}
	m.notes = false
	if o, _ = uiMessage(m); string(jsonx.Marshal(o)) != `{"role":"user","metadata":{"sentAt":"S"},"parts":[{"type":"text","text":"line"},{"type":"text","text":"note"}]}` {
		t.Fatal(string(jsonx.Marshal(o)))
	}
	m = &effMsg{role: "assistant", sentAt: "S", src: src(`{"role":"assistant","metadata":"str"}`)}
	if _, err := uiMessage(m); !errors.Is(err, ErrTurnMessagesNode) {
		t.Fatalf("string metadata: %v", err)
	}
	m = &effMsg{role: "user", summary: true, parts: []any{textPart("sum")}, src: src(`{"id":"i","role":"assistant","parts":[]}`)}
	if o, _ = uiMessage(m); string(jsonx.Marshal(o)) != `{"id":"i","role":"user","parts":[{"type":"text","text":"sum"}],"metadata":{"isCompactionSummary":true}}` {
		t.Fatal(string(jsonx.Marshal(o)))
	}
}

// TestG7cChannelStrip: every user message but the last loses its embedded
// context; the text part is rebuilt as {type, text}.
func TestG7cChannelStrip(t *testing.T) {
	msgs := turnObjs(t, `[
		{"role":"user","parts":[{"type":"file"},{"type":"text","text":"[System: hint [x]]\n\n[From: bob] hi","extra":1}]},
		{"role":"user","parts":[{"type":"text","text":"a ⚠️ RECENT GROUP CHAT HISTORY\nx\n---END HISTORY---  b [SENDER PROFILE — z][/SENDER PROFILE] "}]},
		{"role":"user","parts":[{"type":"text","text":"[System: a]\n\nPEOPLE x"}]},
		{"role":"assistant","parts":[{"type":"text","text":"RECENT CHAT HISTORY ---END HISTORY---"}]},
		{"role":"user","parts":[{"type":"text","text":"RECENT CHAT HISTORY ---END HISTORY--- last"}]}
	]`)
	out, err := stripChannelContext(msgs)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"user","parts":[{"type":"file"},{"type":"text","text":"[From: bob] hi"}]},` +
		`{"role":"user","parts":[{"type":"text","text":"a b"}]},` +
		`{"role":"user","parts":[{"type":"text","text":"[System: a]\n\nPEOPLE x"}]},` +
		`{"role":"assistant","parts":[{"type":"text","text":"RECENT CHAT HISTORY ---END HISTORY---"}]},` +
		`{"role":"user","parts":[{"type":"text","text":"RECENT CHAT HISTORY ---END HISTORY--- last"}]}]`
	if s := string(jsonx.Marshal(asAny(out))); s != want {
		t.Fatalf("strip:\n%s", s)
	}
}

// TestG7cNotices: a marked notice becomes a user message of its own, or
// goes with noContext or no text.
func TestG7cNotices(t *testing.T) {
	msgs := turnObjs(t, `[
		{"id":"n1","role":"assistant","parts":[{"type":"text","text":"a"},{"type":"reasoning","text":"r"},{"type":"text","text":"b"}],"metadata":{"threadNotice":true,"sentAt":"S"}},
		{"id":"n2","role":"assistant","parts":[{"type":"text","text":"x"}],"metadata":{"threadNotice":true,"noContext":true}},
		{"id":"n3","role":"assistant","parts":[{"type":"text","text":""}],"metadata":{"threadNotice":true}},
		{"id":"n4","role":"user","parts":[],"metadata":{"threadNotice":true}}
	]`)
	out, err := noticesForModel(msgs)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"n1","role":"user","parts":[{"type":"text","text":"` + ThreadNoticePrefix + `\n\na\n\nb"}]},{"id":"n4","role":"user","parts":[],"metadata":{"threadNotice":true}}]`
	if s := string(jsonx.Marshal(out)); s != want {
		t.Fatalf("notices:\n%s", s)
	}
}

// TestWithoutUnfinishedReplyTail verifies Go parity with electron/retryResume.ts
// withoutUnfinishedReplyTail on localRetry: completed tool steps stay while
// trailing unfinished prose/reasoning and incomplete input-streaming tool args
// are stripped; text-only failed attempts are dropped; earlier known replies
// and compaction summaries/notices stay untouched.
func TestWithoutUnfinishedReplyTail(t *testing.T) {
	// 1. Completed tool step + trailing unfinished text: trims trailing prose, keeps tool step.
	msgs := turnObjs(t, `[
		{"id":"u1","role":"user","parts":[{"type":"text","text":"make excel"}]},
		{"id":"a1","role":"assistant","parts":[
			{"type":"text","text":"Checking data."},
			{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"command":"ls"},"output":"ok"},
			{"type":"step-start"},
			{"type":"reasoning","text":"writing workbook"},
			{"type":"text","text":"正在生成 Excel..."}
		]}
	]`)
	out := WithoutUnfinishedReplyTail(msgs, map[string]bool{"u1": true})
	if len(out) != 2 {
		t.Fatalf("len=%d", len(out))
	}
	parts, _ := out[1].Val("parts").([]any)
	if len(parts) != 2 {
		t.Fatalf("trimmed parts=%s", jsonx.Marshal(parts))
	}
	if orig, _ := msgs[1].Val("parts").([]any); len(orig) != 5 {
		t.Fatalf("original message must not be mutated: len=%d", len(orig))
	}

	// 2. Completed tool step + trailing incomplete input-streaming tool call: trims past input-streaming too.
	msgsStreaming := turnObjs(t, `[
		{"id":"u1","role":"user","parts":[{"type":"text","text":"make excel"}]},
		{"id":"a1","role":"assistant","parts":[
			{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"command":"ls"},"output":"ok"},
			{"type":"text","text":"正在生成 Excel..."},
			{"type":"tool-Write","toolCallId":"c2","state":"input-streaming","input":{"file_path":"out.py"}}
		]}
	]`)
	outStreaming := WithoutUnfinishedReplyTail(msgsStreaming, map[string]bool{"u1": true})
	partsStreaming, _ := outStreaming[1].Val("parts").([]any)
	if len(partsStreaming) != 1 {
		t.Fatalf("expected input-streaming tool trimmed, got %s", jsonx.Marshal(partsStreaming))
	}

	// 3. Text-only failed attempt: drops the trailing assistant message completely.
	textOnly := turnObjs(t, `[
		{"id":"u1","role":"user","parts":[{"type":"text","text":"make excel"}]},
		{"id":"a1","role":"assistant","parts":[{"type":"reasoning","text":"hmm"},{"type":"text","text":"正在生成 Excel..."}]}
	]`)
	outTextOnly := WithoutUnfinishedReplyTail(textOnly, map[string]bool{"u1": true})
	if len(outTextOnly) != 1 || outTextOnly[0].Val("id") != "u1" {
		t.Fatalf("expected text-only failed attempt dropped, got %s", jsonx.Marshal(asAny(outTextOnly)))
	}

	// 4. Known earlier assistant reply is left untouched.
	earlier := turnObjs(t, `[
		{"id":"u0","role":"user","parts":[{"type":"text","text":"hi"}]},
		{"id":"a0","role":"assistant","parts":[{"type":"text","text":"hello"}]}
	]`)
	outEarlier := WithoutUnfinishedReplyTail(earlier, map[string]bool{"u0": true, "a0": true})
	if len(outEarlier) != 2 || outEarlier[1] != earlier[1] {
		t.Fatalf("known assistant message must not be trimmed: %s", jsonx.Marshal(asAny(outEarlier)))
	}

	// 5. Thread notice is left untouched.
	notice := turnObjs(t, `[
		{"id":"u1","role":"user","parts":[{"type":"text","text":"hi"}]},
		{"id":"n1","role":"assistant","parts":[{"type":"text","text":"bg done"}],"metadata":{"threadNotice":true}}
	]`)
	outNotice := WithoutUnfinishedReplyTail(notice, map[string]bool{"u1": true})
	if len(outNotice) != 2 || outNotice[1] != notice[1] {
		t.Fatalf("thread notice must not be trimmed: %s", jsonx.Marshal(asAny(outNotice)))
	}

	// 6. End-to-end TurnMessages with TrimUnfinishedTail against SQLite rows.
	db, _, _ := setupB26(t)
	thread(t, db, "tr", "T", `{"activePath":["u1","a1"],"_activePathRebuilt":true,"chronology":`+chron0+`}`)
	message(t, db, "u1", "tr", "", "2026-01-01T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	message(t, db, "a1", "tr", "", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
	exec(t, db, `UPDATE chat_messages SET message = '{"id":"u1","role":"user","parts":[{"type":"text","text":"build excel"}]}' WHERE id = 'u1'`)
	exec(t, db, `UPDATE chat_messages SET message = '{"id":"a1","role":"assistant","parts":[{"type":"text","text":"Cleaning data."},{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"command":"python clean.py"},"output":"done"},{"type":"step-start"},{"type":"text","text":"正在生成 Excel..."}]}' WHERE id = 'a1'`)
	got, err := TurnMessages(context.Background(), db, "tr", TurnHistoryInput{
		HostZone:           "UTC",
		TrimUnfinishedTail: true,
		RetryKnownIDs:      map[string]bool{"u1": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(got.Messages))
	}
	a1Out, _ := jsonx.AsObject(got.Messages[1])
	a1Parts, _ := a1Out.Val("parts").([]any)
	if len(a1Parts) != 2 || strings.Contains(string(jsonx.Marshal(a1Out)), "正在生成 Excel") {
		t.Fatalf("expected trailing unfinished prose trimmed from retry prompt, got %s", jsonx.Marshal(a1Out))
	}
	// Stored DB row itself must stay intact.
	var stored string
	db.QueryRow(`SELECT message FROM chat_messages WHERE id = 'a1'`).Scan(&stored)
	if !strings.Contains(stored, "正在生成 Excel") {
		t.Fatalf("stored DB row must not be mutated: %s", stored)
	}
}

func TestTurnMessagesRawPromptExcludesEphemeralAndQuickChat(t *testing.T) {
	db, _, _ := setupB26(t)
	thread(t, db, "t-raw", "T", `{"activePath":["u1"],"_activePathRebuilt":true,"chronology":`+chron0+`}`)
	message(t, db, "u1", "t-raw", "", "2026-01-01T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	exec(t, db, `UPDATE chat_messages SET message = '{"id":"u1","role":"user","parts":[{"type":"text","text":"check my calendar"}]}' WHERE id = 'u1'`)

	snip := "[Screen context] Finder"
	got, err := TurnMessages(context.Background(), db, "t-raw", TurnHistoryInput{
		HostZone:  "UTC",
		Ephemeral: "[How to talk here] This is a chat on the user's phone",
		QuickChat: true,
		Snippet:   &snip,
	})
	if err != nil {
		t.Fatal(err)
	}
	promptJSON := string(jsonx.Marshal(asAny(got.Prompt)))
	rawJSON := string(jsonx.Marshal(asAny(got.RawPrompt)))

	if !strings.Contains(promptJSON, "[How to talk here]") || !strings.Contains(promptJSON, "[Screen context]") {
		t.Fatalf("Prompt should carry injected contexts, got %s", promptJSON)
	}
	if strings.Contains(rawJSON, "[How to talk here]") || strings.Contains(rawJSON, "[Screen context]") {
		t.Fatalf("RawPrompt must exclude ephemeral/QuickChat boilerplate, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, "check my calendar") {
		t.Fatalf("RawPrompt missing user text, got %s", rawJSON)
	}

	// Bot room perspective appends BotTurnCue to Prompt; RawPrompt must not include it.
	roomGot, err := TurnMessages(context.Background(), db, "t-raw", TurnHistoryInput{
		HostZone:         "UTC",
		Ephemeral:        "<bot_room_context>",
		PerspectiveBotID: "alma",
		OwnerName:        "Owner",
		TagUserSpeaker:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(roomGot.Prompt) != len(roomGot.RawPrompt)+1 {
		t.Fatalf("expected Prompt to append BotTurnCue (len %d vs RawPrompt %d)", len(roomGot.Prompt), len(roomGot.RawPrompt))
	}
	if strings.Contains(string(jsonx.Marshal(asAny(roomGot.RawPrompt))), "<bot_room_context>") {
		t.Fatalf("RawPrompt must not include bot turn cue")
	}
}

// TestTurnMessagesKeepClearedOutputs: a reply a compaction kept whole goes to
// the model with its old tool outputs as notes, not as stored (GitHub #889).
func TestTurnMessagesKeepClearedOutputs(t *testing.T) {
	db, _, _ := setupB26(t)
	thread(t, db, "t-clr", "T", `{"activePath":["u1","a1","i1","u2"],"_activePathRebuilt":true,"chronology":{"firstUserMessageAt":"2026-01-01T00:00:00.000Z","lastUserMessageAt":"2026-01-01T00:00:03.000Z","coverage":"active-path"}}`)
	big := strings.Repeat("x", 20000)
	tool := func(id string) string {
		return `{"type":"tool-Bash","toolCallId":"` + id + `","state":"output-available","input":{"command":"ls"},"output":{"stdout":"` + big + `","exitCode":0}}`
	}
	at := "2026-01-01T00:00:0"
	for i, r := range [][3]string{
		{"u1", `{"id":"u1","role":"user","parts":[{"type":"text","text":"go"}]}`, `{}`},
		{"a1", `{"id":"a1","role":"assistant","parts":[` + tool("c0") + `,` + tool("c1") + `,` + tool("c2") + `,{"type":"text","text":"done"}]}`, `{}`},
		{"i1", `{"id":"i1","role":"assistant","parts":[{"type":"text","text":"Compacted"}]}`, `{"isCompactionIndicator":true,"compactionSummary":"earlier","toolOutputsClearedThrough":"c1"}`},
		{"u2", `{"id":"u2","role":"user","parts":[{"type":"text","text":"and now?"}]}`, `{}`},
	} {
		ts := at + string(rune('0'+i)) + ".000Z"
		message(t, db, r[0], "t-clr", "", ts, ts)
		exec(t, db, `UPDATE chat_messages SET message = '`+r[1]+`', metadata = '`+r[2]+`' WHERE id = '`+r[0]+`'`)
	}
	got, err := TurnMessages(context.Background(), db, "t-clr", TurnHistoryInput{HostZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	sent := string(jsonx.Marshal(asAny(got.Prompt)))
	if n := strings.Count(sent, "[Output cleared to save context"); n != 2 {
		t.Errorf("%d outputs cleared, want 2", n)
	}
	if n := strings.Count(sent, big); n != 1 {
		t.Errorf("%d outputs sent whole, want 1", n)
	}
}
