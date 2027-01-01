package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// TestBotDMHerdrCards: the main conversation is Alma's DM, drawn as the IM
// stream, which hides tool rows — and with them the card lines `alma herdr
// new|send|card` print. Each reply that handed work to a chat, or points at
// one, carries that chat's card under its bubble, as the chat list does
// (yetone, 12-22: hc:t1fx and hc:t1fy opened from the main conversation
// showed no card). A reply that only ran the tool still shows, as its cards;
// a report about a followed chat carries that chat's card; the user's own
// message never makes one.
func TestBotDMHerdrCards(t *testing.T) {
	dm := "th_bot_dm_herdr"
	a := New()
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{{ID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", DmThreadID: &dm, Enabled: true}}
	t.Cleanup(a.Close)
	st := &herdr.State{HerdrOnline: true, Live: true, Connected: true, Snapshot: herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w2", Label: "alma"}},
		Panes: []herdr.Pane{
			{ID: "hc:t1fx", WorkspaceID: "w2", Agent: "claude", TurnTitle: "SYSTEM_TEXT_BUBBLE_FIX", AgentStatus: "working"},
			{ID: "hc:t8n", WorkspaceID: "w2", Agent: "claude", TurnTitle: "CARD_FIX_CONTINUED", AgentStatus: "working"},
			{ID: "hc:t1fy", WorkspaceID: "w2", Agent: "claude", TurnTitle: "ROTATE_WHITE_SCREEN", AgentStatus: "working"},
			{ID: "hc:t9a", WorkspaceID: "w2", Agent: "codex", TurnTitle: "TOOL_ONLY_REPLY", AgentStatus: "done"},
			{ID: "hc:t9b", WorkspaceID: "w2", Agent: "claude", TurnTitle: "FOLLOWED_REPORT", AgentStatus: "done"},
		},
	}}
	z6CardState = func() *herdr.State { return st }
	t.Cleanup(func() { z6CardState = nil })

	bash := func(id, cmd, stdout string) map[string]any {
		return map[string]any{"type": "tool-Bash", "toolCallId": id, "state": "output-available",
			"input":  map[string]any{"command": cmd},
			"output": map[string]any{"stdout": stdout, "stderr": "", "exitCode": 0}}
	}
	base := time.Date(2026, 12, 22, 20, 34, 0, 0, time.UTC)
	ts := a.state(dm)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "Alma"}}
	report := botIMMsgAt(t, "b5", "assistant", base.Add(9*time.Minute), map[string]any{"type": "text", "text": "那个 chat 做完了"})
	if err := json.Unmarshal([]byte(`{"personal":{"type":"message","status":"done","herdrPaneId":"hc:t9b","herdrWorkspaceId":"w2"}}`), &report.Metadata); err != nil {
		t.Fatal(err)
	}
	ts.data.Messages = []api.Message{
		botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": "这个是不是不应该显示？ ✅ Herdr chat started: hc:u0 [claude] in \"alma\""}),
		// alma herdr new: the exact stdout of 12-22's hc:t1fx turn.
		botIMMsgAt(t, "b1", "assistant", base.Add(10*time.Second),
			bash("c1", `alma herdr new --workspace alma --title "x" "…"`, "The agent is working on it there. When it stops, you'll be told what it said: whether it finished or is waiting on an answer.\n✅ Herdr chat started: hc:t1fx [claude] in \"alma\"\n"),
			map[string]any{"type": "text", "text": "我已开 chat 去修了。"}),
		// alma herdr send, then alma herdr card for two more chats: three cards.
		botIMMsgAt(t, "b2", "assistant", base.Add(3*time.Minute),
			bash("c2", `alma herdr send --pane hc:t8n "…"`, "✅ Herdr chat continued: hc:t8n [claude] in \"alma\"\n"),
			bash("c3", "alma herdr card --pane hc:t1fx; alma herdr card --pane hc:t1fy", "✅ Herdr chat: hc:t1fx [claude] in \"alma\" — 重启注入\n✅ Herdr chat: hc:t1fy [claude] in \"alma\" — 白屏\n"),
			map[string]any{"type": "text", "text": "补了卡片。"}),
		// A reply that only ran the tool, with no words of its own.
		botIMMsgAt(t, "b3", "assistant", base.Add(6*time.Minute),
			bash("c4", "alma herdr new …", "✅ Herdr chat started: hc:t9a [codex] in \"alma\"\n")),
		report,
	}

	rows := a.botIMRows(ts, ts.data.Messages)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.msg.ID)
	}
	if strings.Join(ids, ",") != "u1,b1,b2,b3,b5" {
		t.Fatalf("rows %v, want the tool-only reply b3 kept", ids)
	}
	want := map[string][]string{"u1": nil, "b1": {"hc:t1fx"}, "b2": {"hc:t8n", "hc:t1fx", "hc:t1fy"}, "b3": {"hc:t9a"}, "b5": {"hc:t9b"}}
	for _, r := range rows {
		var got []string
		for _, ch := range botIMHerdrChats(r.msg) {
			got = append(got, ch.paneID)
		}
		if strings.Join(got, ",") != strings.Join(want[r.msg.ID], ",") {
			t.Errorf("%s: cards for %v, want %v", r.msg.ID, got, want[r.msg.ID])
		}
	}

	tt := botIMTester(t, a, ts, false, false, 1200)
	botIMPump(tt)
	botIMShot(t, tt, "bot-dm-herdr-cards.png")
	for title, n := range map[string]int{"SYSTEM_TEXT_BUBBLE_FIX": 2, "CARD_FIX_CONTINUED": 1, "ROTATE_WHITE_SCREEN": 1, "TOOL_ONLY_REPLY": 1, "FOLLOWED_REPORT": 1} {
		if got := len(tt.FindAll(title)); got != n {
			t.Errorf("%d cards for %s, want %d: %q", got, title, n, tt.Texts())
		}
	}
	for _, want := range []string{"alma", "Working", "Done"} {
		if !tt.HasText(want) {
			t.Errorf("no card says %q: %q", want, tt.Texts())
		}
	}
	cards := 0
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "Open ") && strings.HasSuffix(s, " in herdr") {
			cards++
		}
	}
	if cards != 6 { // b1 one, b2 three, b3 one, b5 one; the user's line none
		t.Errorf("%d cards, want 6: %q", cards, tt.Texts())
	}
	if tt.HasText("Bash") {
		t.Errorf("a tool row reached the stream: %q", tt.Texts())
	}

	// Tapping a card opens its chat.
	if err := tt.Click("ROTATE_WHITE_SCREEN"); err != nil {
		t.Fatal(err)
	}
	botIMPump(tt)
	if got, want := a.cvRoute(), herdr.PaneRoute(herdr.LocalHostID, "hc:t1fy"); got != want {
		t.Errorf("route %q, want %q", got, want)
	}
}
