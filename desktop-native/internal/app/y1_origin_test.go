package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Cases from origin src/lib/toolOutputMarkers.test.ts.
const (
	y1Spill   = "\n...[alma compacted 48213 chars — INCOMPLETE MODEL-VISIBLE OUTPUT; source EOF/page counts are NOT read coverage. Full output (1200 lines, 51234 bytes) saved to /Users/me/.config/alma/tool-overflow/Bash-stdout-abc.log. For full coverage, Read this existing archive with offset/limit through every page; grep/sed only establishes excerpt coverage. Do not re-fetch]...\n"
	y1Plain   = "\n...[alma compacted 228 chars — INCOMPLETE MODEL-VISIBLE OUTPUT; no complete-read claim; rerun narrower commands or use BashOutput filter]...\n"
	y1Storage = "\n\n[TRUNCATED for storage: 2600000 → 50000 chars; full output saved to /tmp/tool-overflow/storage-output-x.log — read it with Read offset/limit or grep]"
)

func TestY1StripModelMarkers(t *testing.T) {
	odd := "\n...[alma compacted 9 chars — Full output saved to /x/[weird]/y.log. Do not re-fetch]...\n"
	for _, tc := range []struct{ in, want string }{
		{"head line" + y1Spill + "tail line", "head line\n…\ntail line"},
		{"a" + y1Plain + "b", "a\n…\nb"},
		{"a" + odd + "b", "a\n…\nb"},
		{"kept text" + y1Storage, "kept text\n…"},
		{"x\n\n[TRUNCATED for storage: 120000 chars]", "x\n…"},
		{"start" + y1Spill + "middle" + y1Storage, "start\n…\nmiddle\n…"},
		{"normal output [1/3] done\n[alma] is a word here", "normal output [1/3] done\n[alma] is a word here"},
	} {
		if got := y1StripModelMarkers(tc.in); got != tc.want {
			t.Errorf("strip(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestY1StripPart(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"stdout": "out" + y1Spill + "end", "stderr": "", "exitCode": 0, "nested": []any{map[string]any{"content": "c" + y1Storage}}})
	pt := &api.Part{ToolCallID: "t1", Output: raw}
	got := y1StripPart(pt)
	if got == pt || !strings.Contains(string(pt.Output), "tool-overflow") {
		t.Fatal("the stored part must stay untouched, the shown one a copy")
	}
	var v map[string]any
	if err := json.Unmarshal(got.Output, &v); err != nil {
		t.Fatal(err)
	}
	if v["stdout"] != "out\n…\nend" || v["nested"].([]any)[0].(map[string]any)["content"] != "c\n…" || v["exitCode"] != float64(0) {
		t.Errorf("stripped %s", got.Output)
	}
	plain := &api.Part{ToolCallID: "t2", Output: json.RawMessage(`{"stdout":"fine"}`)}
	if y1StripPart(plain) != plain {
		t.Error("nothing to strip: the same part")
	}
	if y1StripPart(&api.Part{}) == nil {
		t.Error("an empty part")
	}
}

func TestY1HiddenDuplicateReply(t *testing.T) {
	mk := func(role, meta string) *api.Message {
		var m api.Message
		if err := json.Unmarshal([]byte(`{"id":"m","role":"`+role+`","message":{"id":"m","role":"`+role+`","parts":[{"type":"text","text":"hi"}],"metadata":`+meta+`}}`), &m); err != nil {
			t.Fatal(err)
		}
		return &m
	}
	if !y1IsHiddenDuplicateReply(mk("assistant", `{"personalDuplicateOf":"m0"}`)) {
		t.Error("a marked assistant reply is hidden")
	}
	for _, m := range []*api.Message{mk("assistant", `{}`), mk("assistant", `{"personalDuplicateOf":""}`), mk("user", `{"personalDuplicateOf":"m0"}`), mk("assistant", `{"personalDuplicateOf":1}`)} {
		if y1IsHiddenDuplicateReply(m) {
			t.Errorf("hidden: %+v", m.Message.Metadata)
		}
	}
}

func TestY1HerdrChatANSI(t *testing.T) {
	out, _ := json.Marshal(map[string]any{"stdout": "$ \x1b[32m✅ Herdr chat started:\x1b[0m \x1b[1mw2:p22\x1b[22m [claude] in \"alma\"\x1b[0m\n✅ Herdr chat started: w2:p22 [claude] in \"alma\""})
	m := &api.Message{}
	m.Message.Parts = []api.Part{{Type: "tool-Bash", Output: out}}
	got := n3aHerdrChats(m)
	if len(got) != 1 || got[0].paneID != "w2:p22" || got[0].agent != "claude" || got[0].workspace != "alma" || got[0].reused {
		t.Errorf("chats %+v", got)
	}
}

// `alma herdr card` prints the line with no verb (a chat that may be busy,
// nothing sent to it), the tab after it: still one card, marked shown.
func TestY1HerdrChatShown(t *testing.T) {
	out, _ := json.Marshal(map[string]any{"stdout": "✅ Herdr chat: w2:p7J [claude] in \"alma\" — Fix login\nStatus: working\n\x1b[32m✅ Herdr chat:\x1b[0m w2:p7J [claude] in \"alma\" — Fix login"})
	m := &api.Message{}
	m.Message.Parts = []api.Part{{Type: "tool-Bash", Output: out}}
	got := n3aHerdrChats(m)
	if len(got) != 1 || got[0].paneID != "w2:p7J" || got[0].agent != "claude" || got[0].workspace != "alma" || !got[0].shown || !got[0].reused {
		t.Errorf("chats %+v", got)
	}
	out, _ = json.Marshal("✅ Herdr chat: w1:p3 [codex] in \"game\" on \"Home PC\" (aaaaaaaaaaaaaaaa) — Bake")
	m.Message.Parts = []api.Part{{Type: "tool-Bash", Output: out}}
	if got = n3aHerdrChats(m); len(got) != 1 || got[0].computer != "aaaaaaaaaaaaaaaa" || !got[0].shown {
		t.Errorf("remote shown %+v", got)
	}
	out, _ = json.Marshal("✅ Herdr chat started: w2:p22 [claude] in \"alma\"")
	m.Message.Parts = []api.Part{{Type: "tool-Bash", Output: out}}
	if got = n3aHerdrChats(m); len(got) != 1 || got[0].shown || got[0].reused {
		t.Errorf("started %+v", got)
	}
}

// A followed chat's follow-up posts its report into the main conversation as
// text, the chat named only in its metadata: the report still carries that
// chat's card, once, after the cards its own tool calls printed (2026-12-06:
// every reply about a herdr chat carries the chat's card).
func TestY1HerdrReportCarriesItsChatCard(t *testing.T) {
	mk := func(meta string, parts ...api.Part) *api.Message {
		m := &api.Message{}
		if err := json.Unmarshal([]byte(meta), &m.Metadata); err != nil {
			t.Fatal(err)
		}
		m.Message.Parts = parts
		return m
	}
	got := messageChats(mk(`{"personal":{"type":"message","status":"done","runId":"r1","kind":"dispatch","herdrPaneId":"w2:p9","herdrWorkspaceId":"w2"}}`))
	if len(got) != 1 || got[0].paneID != "w2:p9" || got[0].workspaceID != "w2" || !got[0].shown || got[0].workspace != "" {
		t.Fatalf("report %+v", got)
	}
	out, _ := json.Marshal("✅ Herdr chat: w2:p9 [claude] in \"alma\"\n✅ Herdr chat: w3:p1 [codex] in \"blog\"")
	got = messageChats(mk(`{"personal":{"type":"message","herdrPaneId":"w2:p9"}}`, api.Part{Type: "tool-Bash", Output: out}))
	if len(got) != 2 || got[0].workspace != "alma" || got[1].paneID != "w3:p1" {
		t.Fatalf("printed and reported once each %+v", got)
	}
	if got = messageChats(mk(`{"personal":{"type":"approval","herdrPaneId":"w2:p9"}}`)); len(got) != 0 {
		t.Fatalf("approval %+v", got)
	}
	if got = messageChats(mk(`{"personal":{"type":"message","runId":"r1"}}`)); len(got) != 0 {
		t.Fatalf("no chat %+v", got)
	}
	// Matched to the live pane by workspace id, labelled from herdr.
	snap := herdr.Snapshot{Workspaces: []herdr.Workspace{{ID: "w2", Label: "alma"}}, Panes: []herdr.Pane{{ID: "w2:p9", WorkspaceID: "w2"}}}
	if !n3aHoldsChat(snap, n3aHerdrChat{paneID: "w2:p9", workspaceID: "w2"}) || n3aHoldsChat(snap, n3aHerdrChat{paneID: "w2:p9", workspaceID: "w7"}) {
		t.Fatal("holds by workspace id")
	}
	if n3aWorkspaceOf(snap, "w2").Label != "alma" {
		t.Fatal("label")
	}
}

func messageChats(m *api.Message) []n3aHerdrChat { return n3aMessageChats(m, n3aHerdrChats(m)) }

// The cards are read from the outputs once, and again when one changes.
func TestHerdrChatsAreReadAgainWhenAnOutputChanges(t *testing.T) {
	m := benchMsgIn("t", "herdr-chats-kept", "assistant", "", 1)
	line := func(s string) json.RawMessage { js, _ := json.Marshal(s); return js }
	m.Message.Parts = []api.Part{{Type: "tool-Bash", ToolCallID: "c1", State: "output-available", Output: line("nothing yet")}}
	if got := n3aChatsOf(&m); len(got) != 0 {
		t.Fatalf("no card is printed: %+v", got)
	}
	m.Message.Parts[0].Output = line("✅ Herdr chat started: w2:p9 [codex] in \"site\"")
	want := n3aHerdrChats(&m)
	if got := n3aChatsOf(&m); len(want) != 1 || len(got) != 1 || got[0] != want[0] {
		t.Fatalf("after the output came: %+v, want %+v", got, want)
	}
	if n := testing.AllocsPerRun(20, func() { n3aChatsOf(&m) }); n > 0 {
		t.Errorf("a frame with nothing new allocates %v times", n)
	}
}
